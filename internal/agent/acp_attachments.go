package agent

import (
	"bytes"
	"encoding/base64"
	"errors"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"unicode"

	_ "golang.org/x/image/webp"

	chatmodel "spool/internal/model"
	"spool/sdk/acp"
)

const (
	acpMaxAttachments          = 6
	acpMaxAttachmentBytes      = 4 << 20
	acpMaxTotalAttachmentBytes = 16 << 20
	acpMaxImagePixels          = 25_000_000
)

func validateACPAttachmentFile(file chatmodel.AgentAttachment) error {
	if file.Name == "" || strings.TrimSpace(file.Name) != file.Name || strings.IndexFunc(file.Name, unicode.IsControl) >= 0 {
		return errors.New("ACP attachment filename is invalid; no message was sent")
	}
	name := strings.ReplaceAll(file.Name, "\\", "/")
	if name == "." || name == ".." || len(name) > 240 || strings.Contains(name, "/") || filepath.Base(name) != name {
		return errors.New("ACP attachment filename is invalid; no message was sent")
	}
	if file.Path == "" || !filepath.IsAbs(file.Path) || strings.ContainsAny(file.Path, "\x00\r\n") || filepath.Clean(file.Path) != file.Path {
		return errors.New("ACP attachment path is invalid; no message was sent")
	}
	if file.Size < 0 || file.Size > acpMaxAttachmentBytes {
		return errors.New("ACP attachment exceeds size limit; no message was sent")
	}
	return nil
}

func validateACPAttachments(request AgentRequest) error {
	if len(request.Attachments) == 0 && len(request.Files) == 0 {
		return nil
	}
	if request.prepareOnly {
		return errors.New("ACP prepare does not accept attachments; no message was sent")
	}
	if chatmodel.ParseSlashCommand(request.Prompt) != nil {
		return errors.New("Agent commands do not accept attachments")
	}
	if len(request.Attachments) > 0 && len(request.Files) == 0 {
		return errors.New("ACP attachments are missing materialized files; no message was sent")
	}
	if len(request.Files) > acpMaxAttachments || len(request.Attachments) > acpMaxAttachments {
		return errors.New("ACP request exceeds maximum attachment count; no message was sent")
	}
	total := 0
	for _, file := range request.Files {
		if err := validateACPAttachmentFile(file); err != nil {
			return err
		}
		total += file.Size
		if total > acpMaxTotalAttachmentBytes {
			return errors.New("ACP attachments exceed total size limit; no message was sent")
		}
	}
	for _, file := range request.Attachments {
		if err := validateACPAttachmentFile(file); err != nil {
			return err
		}
	}
	return nil
}

func acpFileURI(path string) string {
	slashed := filepath.ToSlash(filepath.Clean(path))
	if !strings.HasPrefix(slashed, "/") {
		slashed = "/" + slashed
	}
	return (&url.URL{Scheme: "file", Path: slashed}).String()
}

func validateSafeImageBytes(claimedType string, data []byte) (string, error) {
	if len(data) == 0 || len(data) > acpMaxAttachmentBytes {
		return "", errors.New("ACP image attachment must be nonempty and at most 4 MB; no message was sent")
	}
	detected := http.DetectContentType(data)
	if !strings.HasPrefix(detected, "image/") && !strings.HasPrefix(claimedType, "image/") {
		return "", errors.New("ACP image attachment has invalid content type; no message was sent")
	}
	config, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || config.Width <= 0 || config.Height <= 0 || int64(config.Width)*int64(config.Height) > acpMaxImagePixels {
		return "", errors.New("Images must be valid PNG, JPEG, GIF or WebP, up to 25 megapixels")
	}
	switch format {
	case "png", "jpeg", "gif", "webp":
		return "image/" + format, nil
	default:
		return "", errors.New("Images must be valid PNG, JPEG, GIF or WebP, up to 25 megapixels")
	}
}

func readACPImageAttachment(file chatmodel.AgentAttachment) (string, []byte, error) {
	lstat, err := os.Lstat(file.Path)
	if err != nil || !lstat.Mode().IsRegular() {
		return "", nil, errors.New("ACP image attachment is unavailable; no message was sent")
	}
	f, err := os.Open(file.Path)
	if err != nil {
		return "", nil, errors.New("ACP image attachment is unavailable; no message was sent")
	}
	defer f.Close()
	if fstat, err := f.Stat(); err != nil || !fstat.Mode().IsRegular() || !os.SameFile(lstat, fstat) {
		return "", nil, errors.New("ACP image attachment is unavailable; no message was sent")
	}
	data, err := io.ReadAll(io.LimitReader(f, acpMaxAttachmentBytes+1))
	if err != nil {
		return "", nil, errors.New("ACP image attachment could not be read; no message was sent")
	}
	mediaType, err := validateSafeImageBytes(file.MediaType, data)
	if err != nil {
		return "", nil, err
	}
	return mediaType, data, nil
}

// acpPromptBlocks 将用户文本、Library Skills 目录与附件统一编码为标准 ACP ContentBlock 列表。
func acpPromptBlocks(request AgentRequest, caps acp.PromptCapabilities) ([]acp.ContentBlock, error) {
	if err := validateACPAttachments(request); err != nil {
		return nil, err
	}
	promptText, err := acpLibraryPrompt(request)
	if err != nil {
		return nil, err
	}
	textRequest := request
	textRequest.Prompt = promptText
	text := agentTextInput(textRequest)

	files := request.Attachments
	if len(files) == 0 {
		files = request.Files
	}

	blocks := make([]acp.ContentBlock, 0, 1+len(files))
	if text != "" {
		blocks = append(blocks, acp.TextBlock(text))
	}

	totalImageBytes := 0
	for _, file := range files {
		uri := acpFileURI(file.Path)
		if file.Image() {
			if !caps.Image {
				return nil, errors.New("This Agent does not support image attachments; no message was sent")
			}
			mediaType, data, err := readACPImageAttachment(file)
			if err != nil {
				return nil, err
			}
			totalImageBytes += len(data)
			if totalImageBytes > acpMaxTotalAttachmentBytes {
				return nil, errors.New("ACP attachments exceed total size limit; no message was sent")
			}
			blocks = append(blocks, acp.ImageBlock(mediaType, base64.StdEncoding.EncodeToString(data), uri))
			continue
		}
		blocks = append(blocks, acp.ResourceLinkBlock(uri, file.Name, file.MediaType, int64(file.Size)))
	}
	if len(blocks) == 0 {
		return nil, errors.New("ACP message must be nonempty and at most 128 KB")
	}
	return blocks, nil
}
