package workspace

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

type adminStartupState struct {
	Supported  bool   `json:"supported"`
	Enabled    bool   `json:"enabled"`
	Generation uint64 `json:"generation"`
}

func adminStartupSupported(host AdminHost) bool {
	return host.StartupGet != nil && host.StartupSet != nil
}

func (s *Service) readAdminStartup(ctx context.Context) (adminStartupState, error) {
	return s.readAdminStartupFromHost(ctx, s.adminHostSnapshot())
}

func (s *Service) readAdminStartupFromHost(ctx context.Context, host AdminHost) (adminStartupState, error) {
	state := adminStartupState{Supported: adminStartupSupported(host), Generation: host.generation}
	if state.Supported {
		var err error
		state.Enabled, err = host.StartupGet(ctx)
		if err != nil {
			return state, err
		}
	}
	if s.adminHostSnapshot().generation != host.generation {
		return state, errors.New("settings_changed")
	}
	return state, ctx.Err()
}

// 原生读取可能等待 UI；只能在数据库事务和 Service 锁之外调用。
// 启动项使用独立 revision，不改变其他管理员设置的摘要契约。
func (s *Service) readAdminOperationSettings(ctx context.Context, kind string) (adminSettingsState, error) {
	state, err := s.readAdminSettings(ctx)
	if err != nil || kind != "startup.set" {
		return state, err
	}
	startup, err := s.readAdminStartup(ctx)
	state.Startup = &startup
	return state, err
}

func adminStartupResult(state adminSettingsState) map[string]any {
	return map[string]any{"supported": state.Startup.Supported, "enabled": state.Startup.Enabled, "scope": "host_desktop", "revision": adminDigest(state)}
}

func (s *Service) adminStartup(ctx context.Context) (any, error) {
	state, err := s.readAdminOperationSettings(ctx, "startup.set")
	if err != nil {
		return nil, err
	}
	return adminStartupResult(state), nil
}

const adminStartupValidationTimeout = 50 * time.Millisecond

// 只能在已到达 UI 的回调中取得资源，不能持锁或连接排队等待 UI。
// TryLock 和短查询期限使锁/单连接繁忙时快速拒绝，而非阻塞整个 Desktop。
func (s *Service) applyAdminStartup(ctx context.Context, identity authIdentity, before adminSettingsState, host AdminHost, apply func() error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if !s.Store.settingsMu.TryLock() {
		return errors.New("Host settings are busy; retry the startup operation")
	}
	defer s.Store.settingsMu.Unlock()
	if !s.adminHostMu.TryRLock() {
		return errors.New("Native host is busy; retry the startup operation")
	}
	defer s.adminHostMu.RUnlock()
	if before.Startup == nil || host.generation != before.Startup.Generation || s.adminHost.generation != host.generation {
		return errors.New("settings_changed")
	}
	validation, cancel := context.WithTimeout(ctx, adminStartupValidationTimeout)
	defer cancel()
	conn, err := s.Store.db.Conn(validation)
	if err != nil {
		return err
	}
	defer conn.Close()
	// 事务由保护区显式结束；context 取消不能在系统修改期间提前释放连接。
	tx, err := conn.BeginTx(context.WithoutCancel(ctx), &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := authorizeAdminQuery(validation, tx.QueryRowContext, identity); err != nil {
		return err
	}
	current, err := readAdminSettings(tx.QueryRowContext, validation)
	if err != nil {
		return err
	}
	config := before
	config.Startup = nil
	if adminDigest(current) != adminDigest(config) {
		return errors.New("settings_changed")
	}
	// 与配置检查共用同一事务和唯一连接，授权写入不能穿透系统修改。
	if err := authorizeAdminQuery(validation, tx.QueryRowContext, identity); err != nil {
		return err
	}
	if err := validation.Err(); err != nil {
		return err
	}
	return apply()
}

func (s *Service) setAdminStartup(ctx context.Context, identity authIdentity, input adminOperationInput, before adminSettingsState, host AdminHost) (any, error) {
	if !adminStartupSupported(host) || before.Startup == nil || !before.Startup.Supported {
		return nil, errors.New("Native startup is unavailable on this host")
	}
	apply := func(write func() error) error { return s.applyAdminStartup(ctx, identity, before, host, write) }
	if err := host.StartupSet(ctx, input.Enabled, before.Startup.Enabled, apply); err != nil {
		return nil, err
	}
	state, err := s.readAdminSettings(ctx)
	if err != nil {
		return nil, err
	}
	startup, err := s.readAdminStartupFromHost(ctx, host)
	if err != nil {
		return nil, err
	}
	state.Startup = &startup
	if !startup.Supported || startup.Enabled != input.Enabled {
		return nil, errors.New("The system did not apply the startup setting")
	}
	return adminStartupResult(state), nil
}
