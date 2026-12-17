package model

import "strings"

type Attachment struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	MediaType   string `json:"media_type"`
	Size        int    `json:"size"`
	PreviewURL  string `json:"preview_url,omitempty"`
	DownloadURL string `json:"download_url,omitempty"`
}

// AttachmentNative 仅供原生适配器校验持久引用，不向客户端公开。
// 这些字段对应 DSH 的固定版本附件契约，而非可请求的文件路径。
type AttachmentNative struct {
	ID                 string `json:"attachmentId"`
	Name               string `json:"name,omitempty"`
	MediaType          string `json:"mediaType,omitempty"`
	Bytes              int64  `json:"bytes"`
	Width              int    `json:"width,omitempty"`
	Height             int    `json:"height,omitempty"`
	OriginalDimensions *struct {
		Width  int `json:"width"`
		Height int `json:"height"`
	} `json:"originalDimensions,omitempty"`
}

type AgentAttachment struct {
	Attachment
	Path string
}

func (a Attachment) Image() bool { return strings.HasPrefix(a.MediaType, "image/") }
