package spoolnet

import (
	"context"
	"net/http"
	"time"
)

// ReadRequest 是可单独取消的只读请求，不影响同一客户端的其他连接或写入。
type ReadRequest interface {
	Run() (string, error)
	Cancel()
}

type apiRead struct {
	client               *Client
	ctx                  context.Context
	cancel               context.CancelFunc
	path, csrf, language string
}

// NewRead 在排队前创建取消句柄，使用与 Web 权限发现一致的 25 秒期限。
func (c *Client) NewRead(path, csrf, language string) ReadRequest {
	ctx, cancel := context.WithTimeout(c.ctx, 25*time.Second)
	return &apiRead{client: c, ctx: ctx, cancel: cancel, path: path, csrf: csrf, language: language}
}

func (r *apiRead) Cancel() { r.cancel() }

func (r *apiRead) Run() (string, error) {
	defer r.cancel()
	if err := r.ctx.Err(); err != nil {
		return "", err
	}
	resp, err := r.client.request(r.ctx, http.MethodGet, r.path, nil, "", r.csrf, r.language)
	if err != nil {
		return "", err
	}
	return r.client.encodeResponse(resp)
}
