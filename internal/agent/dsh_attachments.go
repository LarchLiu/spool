package agent

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"time"
	"unicode"

	chatmodel "spool/internal/model"
)

// session/attachment 通过 HTTP 返回 base64；为 16 MiB 原始图片及有界 JSON 元数据预留空间。
const dshMaxAttachmentResponse = (maxAgentTotalAttachmentBytes+2)/3*4 + 65536

// commands/execute 携带内联 base64 图片附件与用户命令正文；为总附件上限、最大消息正文及 JSON 元数据预留空间。
const dshMaxCommandRequest = dshMaxAttachmentResponse + chatmodel.MaxMessageBytes*6

type dshUpload struct {
	file chatmodel.AgentAttachment
	data []byte
}

func validateDSHAttachments(q AgentRequest) error {
	if len(q.Files) == 0 && len(q.Attachments) == 0 {
		return nil
	}
	if q.prepareOnly {
		return errors.New("DeepSeek Harness preparation does not accept attachments")
	}
	if len(q.Files) == 0 || len(q.Files) > maxAgentAttachments || len(q.Attachments) > maxAgentAttachments {
		return errors.New("Invalid DeepSeek Harness attachment count; no message was sent")
	}
	total := 0
	for _, f := range q.Files {
		if f.Name == "" || f.Name == "." || f.Name == ".." || len(f.Name) > 240 || strings.TrimSpace(f.Name) != f.Name || strings.ContainsAny(f.Name, "/\\") || strings.IndexFunc(f.Name, unicode.IsControl) >= 0 || !filepath.IsAbs(f.Path) || filepath.Clean(f.Path) != f.Path || strings.ContainsAny(f.Path, "\x00\r\n") || f.Size <= 0 || f.Size > maxAgentAttachmentBytes {
			return errors.New("Invalid DeepSeek Harness attachment; no message was sent")
		}
		total += f.Size
		if total > maxAgentTotalAttachmentBytes {
			return errors.New("Attachments exceed total size limit; no message was sent")
		}
	}
	for _, selected := range q.Attachments {
		found := false
		for _, f := range q.Files {
			if selected == f {
				found = true
				break
			}
		}
		if !found {
			return errors.New("Attachment is missing its materialized file; no message was sent")
		}
	}
	return nil
}

// 所有成员先读取和校验；任何失败都不能产生部分原生 prompt。
func readDSHAttachments(q AgentRequest) ([]dshUpload, error) {
	if err := validateDSHAttachments(q); err != nil {
		return nil, err
	}
	uploads := make([]dshUpload, 0, len(q.Files))
	for _, f := range q.Files {
		data, err := readAgentAttachment(f)
		if err != nil {
			return nil, err
		}
		if len(data) != f.Size {
			return nil, errors.New("Attachment changed before sending; no message was sent")
		}
		if f.Image() {
			mediaType, err := validateSafeImageBytes(f.MediaType, data)
			if err != nil {
				return nil, err
			}
			f.MediaType = mediaType
		} else if strings.HasPrefix(http.DetectContentType(data), "image/") {
			return nil, errors.New("Attachment image type is inconsistent; no message was sent")
		}
		uploads = append(uploads, dshUpload{f, data})
	}
	return uploads, nil
}

func validateDSHNativeAttachment(kind string, ref chatmodel.AttachmentNative) error {
	if !strings.HasPrefix(ref.ID, "sha256:") || len(ref.ID) != 71 {
		return errors.New("DSH attachment identity is invalid")
	}
	digest, err := hex.DecodeString(ref.ID[7:])
	if err != nil || len(digest) != sha256.Size || strings.ToLower(ref.ID) != ref.ID || ref.Bytes < 0 || ref.Bytes > maxAgentTotalAttachmentBytes {
		return errors.New("DSH attachment metadata is invalid")
	}
	if ref.Name != "" && (ref.Name == "." || ref.Name == ".." || len(ref.Name) > 255 || strings.TrimSpace(ref.Name) != ref.Name || strings.ContainsAny(ref.Name, "/\\") || strings.IndexFunc(ref.Name, unicode.IsControl) >= 0) {
		return errors.New("DSH attachment name is invalid")
	}
	switch kind {
	case "image":
		if ref.Bytes == 0 || ref.Width <= 0 || ref.Height <= 0 || ref.Width > maxAgentImagePixels || ref.Height > maxAgentImagePixels || int64(ref.Width)*int64(ref.Height) > maxAgentImagePixels {
			return errors.New("DSH image metadata is invalid")
		}
		switch ref.MediaType {
		case "image/png", "image/jpeg", "image/webp", "image/gif":
		default:
			return errors.New("DSH image type is invalid")
		}
	case "file":
		if ref.Name == "" {
			return errors.New("DSH file name is missing")
		}
	default:
		return errors.New("DSH attachment type is invalid")
	}
	return nil
}

func (c *dshClient) uploadAttachment(ctx context.Context, id string, upload dshUpload) (string, error) {
	endpoint := c.origin.ResolveReference(&url.URL{Path: "/api/session/uploadFileBinary"})
	query := url.Values{"sessionId": {id}, "name": {upload.file.Name}}
	kind := "file"
	if upload.file.Image() {
		query.Set("mediaType", upload.file.MediaType)
		kind = "image"
	}
	endpoint.RawQuery = query.Encode()
	requestCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	stop := context.AfterFunc(c.ctx, cancel)
	defer stop()
	request, err := http.NewRequestWithContext(requestCtx, http.MethodPost, endpoint.String(), bytes.NewReader(upload.data))
	if err != nil {
		return "", err
	}
	request.Header.Set("Content-Type", "application/octet-stream")
	response, err := c.http.Do(request)
	if err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		if c.ctx.Err() != nil {
			return "", c.failure()
		}
		return "", errors.New("DSH attachment upload failed; no message was sent")
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return "", fmt.Errorf("DSH attachment upload rejected (%d); no message was sent", response.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, 65537))
	if err != nil || len(body) > 65536 {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		if c.ctx.Err() != nil {
			return "", c.failure()
		}
		return "", errors.New("DSH attachment receipt is unavailable")
	}
	var result struct {
		OK    bool `json:"ok"`
		Value struct {
			ReceiptID string                      `json:"receiptId"`
			File      *chatmodel.AttachmentNative `json:"file"`
			Image     *chatmodel.AttachmentNative `json:"image"`
		} `json:"value"`
		Error *dshRemoteError `json:"error"`
	}
	if json.Unmarshal(body, &result) != nil {
		return "", errors.New("DSH attachment receipt is invalid")
	}
	if !result.OK {
		if result.Error != nil {
			return "", result.Error
		}
		return "", errors.New("DSH attachment upload failed; no message was sent")
	}
	ref := result.Value.File
	if kind == "image" {
		ref = result.Value.Image
	}
	// 原生文件名会作跨平台规范化；以已验证的持久引用为准，不要求与本地名字逐字相同。
	if !validDSHID(result.Value.ReceiptID) || ref == nil || validateDSHNativeAttachment(kind, *ref) != nil {
		return "", errors.New("DSH attachment receipt is invalid")
	}
	if kind == "file" {
		digest := sha256.Sum256(upload.data)
		if ref.Bytes != int64(len(upload.data)) || ref.ID != fmt.Sprintf("sha256:%x", digest) {
			return "", errors.New("DSH attachment receipt does not match uploaded bytes")
		}
	}
	return result.Value.ReceiptID, nil
}

func dshPromptContent(ctx context.Context, c *dshClient, id, text string, uploads []dshUpload) ([]any, error) {
	content := make([]any, 0, 1+len(uploads))
	if strings.TrimSpace(text) != "" {
		content = append(content, map[string]any{"type": "text", "text": text})
	}
	seen := make(map[string]bool, len(uploads))
	for _, upload := range uploads {
		receipt, err := c.uploadAttachment(ctx, id, upload)
		if err != nil {
			return nil, err
		}
		if seen[receipt] {
			return nil, errors.New("DSH returned a duplicate attachment receipt")
		}
		seen[receipt] = true
		content = append(content, map[string]any{"type": "file", "receiptId": receipt})
	}
	if len(content) == 0 {
		return nil, errors.New("DeepSeek Harness input is empty; no message was sent")
	}
	return content, nil
}

// dshCommandAttachments builds the native commands/execute submittedAttachments
// array in original submission order. In rc.3, commands accept inline encoded
// images and staged file upload receipts (image receipts are rejected by the
// command file-receipt resolver).
func dshCommandAttachments(ctx context.Context, c *dshClient, id string, uploads []dshUpload) ([]any, error) {
	if len(uploads) == 0 {
		return []any{}, nil
	}
	submitted := make([]any, 0, len(uploads))
	seenReceipts := make(map[string]bool, len(uploads))
	for _, upload := range uploads {
		if upload.file.Image() {
			item := map[string]any{
				"type":      "image",
				"mediaType": upload.file.MediaType,
				"data":      base64.StdEncoding.EncodeToString(upload.data),
			}
			if upload.file.Name != "" {
				item["name"] = upload.file.Name
			}
			submitted = append(submitted, item)
			continue
		}
		receipt, err := c.uploadAttachment(ctx, id, upload)
		if err != nil {
			return nil, err
		}
		if seenReceipts[receipt] {
			return nil, errors.New("DSH returned a duplicate attachment receipt")
		}
		seenReceipts[receipt] = true
		submitted = append(submitted, map[string]any{"type": "file", "receiptId": receipt})
	}
	return submitted, nil
}

// Attachment 在同一 Host 内重新验证 session 与 part 归属，然后读取原生对象。
// 调用者必须已校验 chat 授权及 home 来源绑定；输入不是原生 ID 或任意路径。
func (r *DSHRunner) Attachment(ctx context.Context, id, partID, cwd string) (chatmodel.Part, []byte, error) {
	if !validDSHID(id) || partID == "" {
		return chatmodel.Part{}, nil, errors.New("Invalid DSH attachment request")
	}
	h, release, err := r.acquire(ctx)
	if err != nil {
		return chatmodel.Part{}, nil, err
	}
	defer release()
	check := r.metadataHostCheck(h)
	if err := check(ctx); err != nil {
		return chatmodel.Part{}, nil, err
	}
	history, err := dshHistoryWithCache(ctx, h.client, id, &r.historyCache, check)
	if err != nil {
		return chatmodel.Part{}, nil, err
	}
	if err := check(ctx); err != nil {
		return chatmodel.Part{}, nil, err
	}
	if history.Status != "available" || !sameCleanDSHDirectory(history.WorkingDirectory, cwd) {
		return chatmodel.Part{}, nil, errors.New("DSH attachment source is unavailable")
	}
	for _, part := range history.Parts {
		if part.ID != partID || part.NativeAttachment == nil {
			continue
		}
		ref := *part.NativeAttachment
		if err := validateDSHNativeAttachment(part.Kind, ref); err != nil {
			return chatmodel.Part{}, nil, err
		}
		var data []byte
		if part.Kind == "image" {
			var result struct {
				Attachment chatmodel.AttachmentNative `json:"attachment"`
				Data       string                     `json:"data"`
			}
			if err := h.client.call(ctx, "session/attachment", dshArgs(map[string]any{"sessionId": id, "attachment": ref}), &result); err != nil {
				return chatmodel.Part{}, nil, err
			}
			if !reflect.DeepEqual(result.Attachment, ref) || len(result.Data) > (maxAgentTotalAttachmentBytes+2)/3*4 {
				return chatmodel.Part{}, nil, errors.New("DSH image reference changed")
			}
			data, err = base64.StdEncoding.Strict().DecodeString(result.Data)
			if err == nil {
				var mediaType string
				mediaType, err = validateSafeImageBytesLimit(ref.MediaType, data, maxAgentTotalAttachmentBytes)
				if err == nil && mediaType != ref.MediaType {
					err = errors.New("DSH image content type changed")
				}
			}
		} else {
			data, err = readDSHStoredFile(ctx, h.home, ref)
		}
		if err != nil {
			return chatmodel.Part{}, nil, err
		}
		digest := sha256.Sum256(data)
		if int64(len(data)) != ref.Bytes || ref.ID != fmt.Sprintf("sha256:%x", digest) {
			return chatmodel.Part{}, nil, errors.New("DSH attachment failed integrity verification")
		}
		return part, data, nil
	}
	return chatmodel.Part{}, nil, os.ErrNotExist
}

func sameCleanDSHDirectory(a, b string) bool {
	left, e1 := WorkingDirectory(a)
	right, e2 := WorkingDirectory(b)
	return e1 == nil && e2 == nil && left == right
}

// 此 storage codec 仅用于当前钉住的 rc.3，不能扩展成任意 home 文件读取。
func readDSHStoredFile(ctx context.Context, home string, ref chatmodel.AttachmentNative) ([]byte, error) {
	if err := validateDSHNativeAttachment("file", ref); err != nil {
		return nil, err
	}
	if !filepath.IsAbs(home) || strings.ContainsAny(home, "\x00\r\n") {
		return nil, errors.New("DSH attachment storage is unavailable")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(filepath.Join(home, "attachments", "v1", "files"))
	if err != nil {
		return nil, errors.New("DSH attachment storage is unavailable")
	}
	defer root.Close()
	digest := ref.ID[7:]
	path := filepath.Join(digest[:2], digest, ref.Name)
	info, err := root.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() != ref.Bytes {
		return nil, errors.New("DSH file attachment is unavailable")
	}
	file, err := root.Open(path)
	if err != nil {
		return nil, errors.New("DSH file attachment is unavailable")
	}
	defer file.Close()
	opened, err := file.Stat()
	if err != nil || !opened.Mode().IsRegular() || !os.SameFile(info, opened) {
		return nil, errors.New("DSH file attachment changed")
	}
	data, err := io.ReadAll(io.LimitReader(file, maxAgentTotalAttachmentBytes+1))
	if err != nil || int64(len(data)) != ref.Bytes {
		return nil, errors.New("DSH file attachment changed")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	hash := sha256.Sum256(data)
	if fmt.Sprintf("%x", hash) != digest {
		return nil, errors.New("DSH file attachment failed integrity verification")
	}
	return data, nil
}
