package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"

	"github.com/egoist/mygo"

	"spool/internal/workspace"
)

type desktopDelegationPreferencesSnapshot struct {
	User        workspace.User                  `json:"user"`
	Preferences workspace.DelegationPreferences `json:"preferences"`
}

// 仅复制后的数据源跨越 UI 边界；原生 Cookie 读取和 Store 认证在绑定调用的
// worker 中执行，不能阻塞 WebKit 的 UI 回调。
type desktopDelegationSource struct {
	service   *workspace.Service
	cookies   func(string) ([]mygo.Cookie, error)
	authorize func() error
}

func desktopDelegationError(err error) error {
	if err == nil {
		return nil
	}
	switch err.Error() {
	case "desktop settings are unavailable":
		return errors.New("Desktop settings are unavailable.")
	case "chat service is not running":
		return errors.New("The local service is not running. Start the service first.")
	default:
		return err
	}
}

func (s *desktopSettings) delegationSource(ctx context.Context) (desktopDelegationSource, error) {
	source, err := settingsUI(ctx, s.panel, func() (desktopDelegationSource, error) {
		p := s.panel
		if p.service == nil || p.service.Store == nil {
			return desktopDelegationSource{}, errors.New("Desktop settings are unavailable.")
		}
		cookies := p.notificationCookies
		if cookies == nil {
			cookies = desktopSessionCookies
		}
		return desktopDelegationSource{
			service: p.service,
			cookies: cookies,
			authorize: func() error {
				_, err := settingsUI(ctx, p, func() (bool, error) { return true, nil })
				return desktopDelegationError(err)
			},
		}, nil
	})
	return source, desktopDelegationError(err)
}

func (s *desktopSettings) DelegationPreferences(ctx context.Context) (desktopDelegationPreferencesSnapshot, error) {
	source, err := s.delegationSource(ctx)
	if err != nil {
		return desktopDelegationPreferencesSnapshot{}, err
	}
	return source.preferences(ctx, "", nil)
}

func (s *desktopSettings) SaveDelegationPreferences(ctx context.Context, expectedAccount string, change json.RawMessage) (desktopDelegationPreferencesSnapshot, error) {
	source, err := s.delegationSource(ctx)
	if err != nil {
		return desktopDelegationPreferencesSnapshot{}, err
	}
	return source.save(ctx, expectedAccount, change)
}

func (source desktopDelegationSource) save(ctx context.Context, expectedAccount string, raw json.RawMessage) (desktopDelegationPreferencesSnapshot, error) {
	change, err := decodeDesktopDelegationChange(raw)
	if err != nil {
		return desktopDelegationPreferencesSnapshot{}, err
	}
	return source.preferences(ctx, expectedAccount, &change)
}

func (source desktopDelegationSource) preferences(ctx context.Context, expectedAccount string, change *workspace.DelegationPreferencesChange) (desktopDelegationPreferencesSnapshot, error) {
	var snapshot desktopDelegationPreferencesSnapshot
	if err := ctx.Err(); err != nil {
		return snapshot, err
	}
	address, err := source.service.LocalWebURL()
	if err != nil {
		return snapshot, desktopDelegationError(err)
	}
	session := lookupDesktopNotificationSession(address, source.cookies, source.service.DesktopNotificationAccount)
	// Cookie 查询可能等待 WebKit；等待结束后，在读取账号数据或提交偏好前
	// 再次校验调用方仍为私有设置页。
	if err := source.authorize(); err != nil {
		return snapshot, err
	}
	if session.account == "" || source.service.DesktopNotificationAccount(session.token) != session.account {
		return snapshot, errors.New("Sign in to your workspace")
	}
	if change != nil && expectedAccount != session.account {
		return snapshot, errors.New("The signed-in account changed. Reload delegation settings.")
	}
	users, err := source.service.Store.Users()
	if err != nil {
		return snapshot, err
	}
	for _, user := range users {
		if user.ID == session.account && !user.Disabled {
			snapshot.User = user
			break
		}
	}
	if snapshot.User.ID == "" {
		return desktopDelegationPreferencesSnapshot{}, errors.New("Sign in to your workspace")
	}
	if change == nil {
		snapshot.Preferences, err = source.service.Store.DelegationPreferences(session.account)
	} else {
		// 渲染器的预期账号仅用于防止过期界面写入；实际目标只能是原生认证账号，
		// 由 Store 原子合并修改字段。
		snapshot.Preferences, err = source.service.Store.UpdateDelegationPreferences(ctx, session.account, *change)
	}
	if err != nil {
		return desktopDelegationPreferencesSnapshot{}, err
	}
	return snapshot, nil
}

// 按 token 解码而非直接使用 bool 指针结构，避免 null 被视为省略字段；
// 字段名必须精确匹配，并拒绝可能掩盖错误的重复字段。
func decodeDesktopDelegationChange(raw json.RawMessage) (workspace.DelegationPreferencesChange, error) {
	var change workspace.DelegationPreferencesChange
	invalid := errors.New("Expected a delegation preferences object containing only boolean fields")
	decoder := json.NewDecoder(bytes.NewReader(raw))
	token, err := decoder.Token()
	if err != nil || token != json.Delim('{') {
		return change, invalid
	}
	seen := map[string]bool{}
	for decoder.More() {
		token, err := decoder.Token()
		key, ok := token.(string)
		if err != nil || !ok || seen[key] {
			return workspace.DelegationPreferencesChange{}, invalid
		}
		seen[key] = true
		token, err = decoder.Token()
		enabled, ok := token.(bool)
		if err != nil || !ok {
			return workspace.DelegationPreferencesChange{}, invalid
		}
		switch key {
		case "auto_delegate":
			change.AutoDelegate = &enabled
		case "auto_send":
			change.AutoSend = &enabled
		case "parent_review":
			change.ParentReview = &enabled
		case "include_remote":
			change.IncludeRemote = &enabled
		default:
			return workspace.DelegationPreferencesChange{}, invalid
		}
	}
	if token, err = decoder.Token(); err != nil || token != json.Delim('}') {
		return workspace.DelegationPreferencesChange{}, invalid
	}
	if _, err = decoder.Token(); err != io.EOF {
		return workspace.DelegationPreferencesChange{}, invalid
	}
	return change, nil
}
