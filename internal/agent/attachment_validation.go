package agent

import (
	"bytes"
	"errors"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"net/http"
	"os"
	"strings"

	_ "golang.org/x/image/webp"

	chatmodel "spool/internal/model"
)

const (
	maxAgentAttachments          = 6
	maxAgentAttachmentBytes      = 4 << 20
	maxAgentTotalAttachmentBytes = 16 << 20
	maxAgentImagePixels          = 25_000_000
)

// readAgentAttachment 只从经身份核对的普通文件句柄读取有界字节。
func readAgentAttachment(file chatmodel.AgentAttachment) ([]byte, error) {
	info, err := os.Lstat(file.Path)
	if err != nil || !info.Mode().IsRegular() {
		return nil, errors.New("Attachment is unavailable; no message was sent")
	}
	f, err := os.Open(file.Path)
	if err != nil {
		return nil, errors.New("Attachment is unavailable; no message was sent")
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil || !opened.Mode().IsRegular() || !os.SameFile(info, opened) {
		return nil, errors.New("Attachment is unavailable; no message was sent")
	}
	data, err := io.ReadAll(io.LimitReader(f, maxAgentAttachmentBytes+1))
	if err != nil {
		return nil, errors.New("Attachment could not be read; no message was sent")
	}
	if len(data) > maxAgentAttachmentBytes {
		return nil, errors.New("Attachment exceeds size limit; no message was sent")
	}
	return data, nil
}

func validateSafeImageBytes(claimedType string, data []byte) (string, error) {
	if len(data) == 0 || len(data) > maxAgentAttachmentBytes {
		return "", errors.New("Image attachment must be nonempty and at most 4 MB; no message was sent")
	}
	return validateSafeImageBytesLimit(claimedType, data, maxAgentAttachmentBytes)
}

// 历史原生资源与新上传分别使用读取上限和上传上限，图像格式及像素校验保持一致。
func validateSafeImageBytesLimit(claimedType string, data []byte, maxBytes int) (string, error) {
	if len(data) == 0 || len(data) > maxBytes {
		return "", errors.New("Image attachment is empty or exceeds the size limit")
	}
	detected := http.DetectContentType(data)
	if !strings.HasPrefix(detected, "image/") && !strings.HasPrefix(claimedType, "image/") {
		return "", errors.New("Image attachment has invalid content type; no message was sent")
	}
	config, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || config.Width <= 0 || config.Height <= 0 || int64(config.Width)*int64(config.Height) > maxAgentImagePixels {
		return "", errors.New("Images must be valid PNG, JPEG, GIF or WebP, up to 25 megapixels")
	}
	switch format {
	case "png", "jpeg", "gif", "webp":
		return "image/" + format, nil
	default:
		return "", errors.New("Images must be valid PNG, JPEG, GIF or WebP, up to 25 megapixels")
	}
}
