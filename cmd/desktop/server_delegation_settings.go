package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/egoist/mygo"
	"spool/internal/workspace"
)

type desktopServerDelegationSnapshot struct {
	Supported   bool                             `json:"supported"`
	User        *workspace.User                  `json:"user,omitempty"`
	Preferences *workspace.DelegationPreferences `json:"preferences,omitempty"`
}

// 只在 UI 线程复制目标；worker 不能重新选择线路、账号或原生会话。
type desktopServerDelegationTarget struct {
	server     desktopServer
	generation uint64
	chat       *desktopServerChat
	session    *mygo.Session
	site       desktopFederationSite
	gateway    *desktopServerGateway
	networks   *desktopServerNetworks
	ready      bool
}

func (p *panel) serverDelegationTarget(id string) (desktopServerDelegationTarget, error) {
	var target desktopServerDelegationTarget
	if p.quitting || p.serverDialogFailed || !p.serverDialogRequested || !p.serverDialogOpen || p.serverDialogID != id || id == "" || id == localDesktopServer {
		return target, errors.New("Desktop settings are unavailable.")
	}
	server, ok := p.servers.find(id)
	if !ok {
		return target, errors.New("Desktop settings are unavailable.")
	}
	target.server, target.chat = server, p.serverChats[id]
	target.generation = p.serverDialogGeneration
	target.gateway, target.networks = p.serverGateway, p.serverNetworks
	if target.chat != nil {
		if server.Enabled && (target.chat.failed || target.chat.status == "error") {
			return desktopServerDelegationTarget{}, errors.New("Could not load server information")
		}
		target.session = target.chat.session
		target.site = p.desktopFederationSite(server, target.chat)
		// 消息 WebSocket 状态不代表 HTTP 登录；账号和能力只能由本线路的 Cookie 与 /api/me 验证。
		target.ready = server.Enabled && target.chat.sessionReady && target.session != nil
	}
	if target.ready && (target.gateway == nil || target.networks == nil || target.networks.ctx == nil || target.site.base != target.gateway.url+desktopServerMount(server)) {
		return desktopServerDelegationTarget{}, errors.New("Desktop settings are unavailable.")
	}
	return target, nil
}

func (target desktopServerDelegationTarget) current(p *panel) error {
	current, err := p.serverDelegationTarget(target.server.ID)
	if err != nil {
		return err
	}
	// 即使关闭后重开同一服务器，也不能重新授权旧 opening 中尚未提交的保存。
	if current.generation != target.generation || desktopNetworkKey(current.server) != desktopNetworkKey(target.server) || desktopServerMount(current.server) != desktopServerMount(target.server) || current.chat != target.chat || current.session != target.session || current.site != target.site || current.gateway != target.gateway || current.networks != target.networks || current.ready != target.ready {
		return errors.New("Desktop settings are unavailable.")
	}
	return nil
}

type desktopServerDelegationSource struct {
	site      desktopFederationSite
	cookies   desktopFederationCookies
	lifetime  context.Context
	authorize func(context.Context) error
}

func (s *desktopServerSettings) serverDelegationSource(ctx context.Context, id string) (desktopServerDelegationSource, error) {
	p := s.panel
	target, err := serverDialogUI(ctx, p, func() (desktopServerDelegationTarget, error) {
		return p.serverDelegationTarget(id)
	})
	if err != nil || !target.ready {
		return desktopServerDelegationSource{}, err
	}
	return serverDialogUI(ctx, p, func() (desktopServerDelegationSource, error) {
		if err := target.current(p); err != nil {
			return desktopServerDelegationSource{}, err
		}
		return desktopServerDelegationSource{
			site: target.site, cookies: p.desktopFederationCookies(), lifetime: target.networks.ctx,
			authorize: func(ctx context.Context) error {
				_, err := serverDialogUI(ctx, p, func() (bool, error) { return true, target.current(p) })
				return err
			},
		}, nil
	})
}

func (s *desktopServerSettings) DelegationPreferences(ctx context.Context, id string) (desktopServerDelegationSnapshot, error) {
	source, err := s.serverDelegationSource(ctx, id)
	if err != nil || source.cookies == nil {
		return desktopServerDelegationSnapshot{}, err
	}
	return source.preferences(ctx, "", nil)
}

func (s *desktopServerSettings) SaveDelegationPreferences(ctx context.Context, id, expectedAccount string, change json.RawMessage) (desktopServerDelegationSnapshot, error) {
	source, err := s.serverDelegationSource(ctx, id)
	if err != nil || source.cookies == nil {
		return desktopServerDelegationSnapshot{}, err
	}
	return source.save(ctx, expectedAccount, change)
}

func (source desktopServerDelegationSource) save(ctx context.Context, expectedAccount string, raw json.RawMessage) (desktopServerDelegationSnapshot, error) {
	if len(raw) > 64<<10 {
		return desktopServerDelegationSnapshot{}, errors.New("Expected a delegation preferences object containing only boolean fields")
	}
	change, err := decodeDesktopDelegationChange(raw)
	if err != nil {
		return desktopServerDelegationSnapshot{}, err
	}
	return source.preferences(ctx, expectedAccount, &change)
}

// 原生 Cookie 可能等待 WebKit；取消只读请求不必等到原生查询结束。
// 查询完成仅投递自己的结果，不能更新面板或发起写入。
func (source desktopServerDelegationSource) sessions(ctx context.Context) ([]mygo.Cookie, error) {
	type result struct {
		cookies []mygo.Cookie
		err     error
	}
	reply := make(chan result, 1)
	go func() {
		cookies, err := source.site.sessions(source.cookies)
		reply <- result{cookies, err}
	}()
	select {
	case value := <-reply:
		return value.cookies, value.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (source desktopServerDelegationSource) check(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return source.authorize(ctx)
}

func desktopServerDelegationRequestError(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	// 不透传 URL、远端错误正文或原生 Cookie 错误，避免泄漏凭据。
	return errors.New("Could not load server information")
}

func (source desktopServerDelegationSource) sameSession(ctx context.Context, fingerprint string) error {
	cookies, err := source.sessions(ctx)
	if gateErr := source.check(ctx); gateErr != nil {
		return gateErr
	}
	if err != nil {
		return desktopServerDelegationRequestError(ctx)
	}
	if desktopFederationFingerprint(cookies) != fingerprint {
		return errors.New("The signed-in account changed. Reload delegation settings.")
	}
	return nil
}

func (source desktopServerDelegationSource) preferences(ctx context.Context, expectedAccount string, change *workspace.DelegationPreferencesChange) (desktopServerDelegationSnapshot, error) {
	var empty desktopServerDelegationSnapshot
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	stop := context.AfterFunc(source.lifetime, cancel)
	defer stop()
	if err := source.check(ctx); err != nil {
		return empty, err
	}
	cookies, err := source.sessions(ctx)
	if gateErr := source.check(ctx); gateErr != nil {
		return empty, gateErr
	}
	if err != nil {
		return empty, desktopServerDelegationRequestError(ctx)
	}
	if len(cookies) == 0 {
		return empty, nil
	}
	fingerprint := desktopFederationFingerprint(cookies)
	client := desktopFederationClient()
	defer client.CloseIdleConnections()
	response, err := source.site.do(ctx, client, http.MethodGet, "/api/me", nil, cookies, "")
	if err != nil {
		if gateErr := source.check(ctx); gateErr != nil {
			return empty, gateErr
		}
		return empty, desktopServerDelegationRequestError(ctx)
	}
	var me struct {
		User      *workspace.User `json:"user"`
		CSRF      string          `json:"csrf"`
		Supported bool            `json:"delegation_preferences_api"`
	}
	signedOut := response.StatusCode == http.StatusUnauthorized
	valid := desktopFederationJSON(response, &me)
	if err := source.check(ctx); err != nil {
		return empty, err
	}
	if signedOut {
		if err := source.sameSession(ctx, fingerprint); err != nil {
			return empty, err
		}
		return empty, nil
	}
	if !valid || me.User == nil || me.User.ID == "" || me.User.Disabled {
		return empty, errors.New("The server returned an invalid response")
	}
	if err := source.sameSession(ctx, fingerprint); err != nil {
		return empty, err
	}
	if !me.Supported {
		return empty, nil
	}
	if me.CSRF == "" {
		return empty, errors.New("The server returned an invalid response")
	}
	method := http.MethodGet
	var body any
	if change != nil {
		if expectedAccount != me.User.ID {
			return empty, errors.New("The signed-in account changed. Reload delegation settings.")
		}
		method, body = http.MethodPost, change
	}
	// 提交前已复核 Cookie 和私有页/线路；只发送本次 patch（含显式 false），
	// 失败或界面改变后不重试，也不改用新账号或另一条线路。
	response, err = source.site.do(ctx, client, method, "/api/delegation-preferences", body, cookies, me.CSRF)
	if err != nil {
		if gateErr := source.check(ctx); gateErr != nil {
			return empty, gateErr
		}
		return empty, desktopServerDelegationRequestError(ctx)
	}
	var preferences workspace.DelegationPreferencesChange
	valid = desktopFederationJSON(response, &preferences)
	if err := source.check(ctx); err != nil {
		return empty, err
	}
	if !valid || preferences.AutoDelegate == nil || preferences.AutoSend == nil || preferences.ParentReview == nil || preferences.IncludeRemote == nil {
		return empty, errors.New("The server returned an invalid response")
	}
	if err := source.sameSession(ctx, fingerprint); err != nil {
		return empty, err
	}
	return desktopServerDelegationSnapshot{Supported: true, User: me.User, Preferences: &workspace.DelegationPreferences{
		AutoDelegate: *preferences.AutoDelegate, AutoSend: *preferences.AutoSend,
		ParentReview: *preferences.ParentReview, IncludeRemote: *preferences.IncludeRemote,
	}}, nil
}
