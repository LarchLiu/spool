package workspace

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
)

// DesktopCodeModeSettings 只投影本机设置中允许 Agent 访问的字段。
type DesktopCodeModeSettings struct {
	UIPreferences
	IdleMinutes     int `json:"idle_minutes"`
	HistoryCacheMiB int `json:"history_cache_mib"`
}

type desktopCodeModeSettingsPatch struct {
	Theme           *string `json:"theme"`
	Language        *string `json:"language"`
	IdleMinutes     *int    `json:"idle_minutes"`
	HistoryCacheMiB *int    `json:"history_cache_mib"`
}

const desktopCodeModeMaxCacheMiB = 1024

func (a *App) desktopSettingsCodeModeCapabilities(grant agentMCPGrant) []codeModeCapability {
	if grant.ctx == nil || a.applyDesktopSettings == nil || a.authorizeDesktopCodeMode(grant.ctx, grant) != nil {
		return nil
	}
	const menu = "settings / Desktop / 本机设置 / 主题 / 语言 / 版本 / 缓存"
	return []codeModeCapability{
		{ID: "settings.get", Menu: menu,
			Summary: "Read this Desktop app's installed version, theme, interface language, agent idle timeout and history cache limit. This does not check for updates or expose network settings.",
			Access:  "read", Signature: "{}", InputSchema: codeModeSchema(nil),
			Call: func(ctx context.Context, raw json.RawMessage) (any, error) {
				if err := decodeCodeModeArgs(raw, &struct{}{}); err != nil {
					return nil, err
				}
				if err := a.authorizeDesktopCodeMode(ctx, grant); err != nil {
					return nil, err
				}
				settings, err := readDesktopCodeModeSettings(a.store.db.QueryRowContext, ctx)
				if err != nil {
					return nil, err
				}
				host := a.desktopCodeMode
				host.mu.Lock()
				defer host.mu.Unlock()
				if !host.matchesLocked(grant.identity) || ctx.Err() != nil {
					return nil, errDesktopCodeModeDenied
				}
				return struct {
					DesktopCodeModeSettings
					Version string `json:"version"`
				}{settings, host.version}, nil
			}},
		{ID: "settings.update", Menu: menu,
			Summary: "Ask for native confirmation before changing local Desktop theme, interface language, agent idle timeout (minutes), or history cache limit (MiB). Omitted fields are preserved. No restart.",
			Access:  "write", Signature: "settings.update({theme?, language?, idle_minutes?, history_cache_mib?})",
			InputSchema: codeModeSchema(map[string]any{
				"theme":             map[string]any{"type": "string", "enum": []string{"system", "light", "dark"}},
				"language":          map[string]any{"type": "string", "enum": []string{"system", "zh-CN", "en", "ja"}},
				"idle_minutes":      map[string]any{"type": "integer", "minimum": 1, "maximum": 10080},
				"history_cache_mib": map[string]any{"type": "integer", "minimum": 1, "maximum": desktopCodeModeMaxCacheMiB},
			}), Call: func(ctx context.Context, raw json.RawMessage) (any, error) {
				return a.updateDesktopCodeModeSettings(ctx, grant, raw)
			}},
	}
}

func readDesktopCodeModeSettings(query func(context.Context, string, ...any) *sql.Row, ctx context.Context) (DesktopCodeModeSettings, error) {
	var result DesktopCodeModeSettings
	prefs, err := readUIPreferences(func(sql string, args ...any) *sql.Row { return query(ctx, sql, args...) }, "")
	if err != nil {
		return result, errors.New("Could not read local Desktop appearance")
	}
	settings, err := readSettings(func(sql string, args ...any) *sql.Row { return query(ctx, sql, args...) })
	if err != nil {
		return result, errors.New("Could not read local Desktop runtime settings")
	}
	return DesktopCodeModeSettings{prefs, settings.IdleMinutes, settings.HistoryCacheMiB}, nil
}

func (a *App) updateDesktopCodeModeSettings(ctx context.Context, grant agentMCPGrant, raw json.RawMessage) (any, error) {
	if !a.agentMCP.writesAllowed(grant) || a.authorizeDesktopCodeMode(ctx, grant) != nil {
		return nil, errDesktopCodeModeDenied
	}
	var patch desktopCodeModeSettingsPatch
	if err := decodeCodeModeArgs(raw, &patch); err != nil {
		return nil, err
	}
	if patch == (desktopCodeModeSettingsPatch{}) {
		return nil, errors.New("Provide at least one local setting to update")
	}
	before, err := readDesktopCodeModeSettings(a.store.db.QueryRowContext, ctx)
	if err != nil {
		return nil, err
	}
	after := before
	if patch.Theme != nil {
		after.Theme = *patch.Theme
	}
	if patch.Language != nil {
		after.Language = *patch.Language
	}
	if err := after.UIPreferences.Validate(); err != nil {
		return nil, err
	}
	if patch.IdleMinutes != nil {
		if *patch.IdleMinutes < 1 || *patch.IdleMinutes > 10080 {
			return nil, errors.New("idle minutes must be between 1 and 10080")
		}
		after.IdleMinutes = *patch.IdleMinutes
	}
	if patch.HistoryCacheMiB != nil {
		if *patch.HistoryCacheMiB > desktopCodeModeMaxCacheMiB || validateHistoryCacheMiB(*patch.HistoryCacheMiB) != nil {
			return nil, errors.New("History cache size in Code Mode must be between 1 and 1024 MiB")
		}
		after.HistoryCacheMiB = *patch.HistoryCacheMiB
	}
	if before != after {
		change := DesktopCodeModeChange{Before: before, After: after}
		if err := a.confirmDesktopChange(ctx, grant, change, func(ctx context.Context, commit desktopCodeModeCommit) error {
			return a.applyDesktopSettings(ctx, a, grant.identity, change, commit)
		}); err != nil {
			return nil, err
		}
	}
	return struct {
		DesktopCodeModeSettings
		Changed bool `json:"changed"`
	}{after, before != after}, nil
}

func (s *Service) applyDesktopCodeModeSettings(ctx context.Context, app *App, identity authIdentity, change DesktopCodeModeChange, commit desktopCodeModeCommit) error {
	// 停止或重启服务时会持有 Service.mu 等待 MCP 工作完成，此处不能等待该锁。
	if !s.mu.TryLock() {
		return errors.New("Local service is busy; check settings.get and try again")
	}
	defer s.mu.Unlock()
	if s.closed || s.updating || s.app != app || s.runner == nil {
		return errors.New("Local service is not available")
	}
	store := s.Store
	store.settingsMu.Lock()
	defer store.settingsMu.Unlock()
	tx, err := store.db.BeginTx(ctx, nil)
	if err != nil {
		return errors.New("Could not save local Desktop settings")
	}
	defer tx.Rollback()
	if err := authorizeDesktopCodeModeWrite(ctx, tx, identity); err != nil {
		return err
	}
	current, err := readDesktopCodeModeSettings(tx.QueryRowContext, ctx)
	if err != nil {
		return err
	}
	if current != change.Before {
		return errors.New("Local settings changed while awaiting confirmation; read settings.get and retry")
	}
	if current.UIPreferences != change.After.UIPreferences {
		body, _ := json.Marshal(change.After.UIPreferences)
		if _, err := tx.ExecContext(ctx, `INSERT INTO settings(key,value) VALUES(?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`, uiPreferenceKey(""), string(body)); err != nil {
			return errors.New("Could not save local Desktop appearance")
		}
	}
	runtimeChanged := current.IdleMinutes != change.After.IdleMinutes || current.HistoryCacheMiB != change.After.HistoryCacheMiB
	if runtimeChanged {
		// 只更新名单中的两个键，保留尚未应用的网络设置及其它字段。
		defaults := DefaultSettings()
		defaults.IdleMinutes, defaults.HistoryCacheMiB = change.After.IdleMinutes, change.After.HistoryCacheMiB
		body, _ := json.Marshal(defaults)
		if _, err := tx.ExecContext(ctx, `INSERT INTO settings(key,value) VALUES('server',?)
			ON CONFLICT(key) DO UPDATE SET value=json_set(settings.value,'$.idle_minutes',?,'$.history_cache_mib',?)`,
			string(body), defaults.IdleMinutes, defaults.HistoryCacheMiB); err != nil {
			return errors.New("Could not save local Desktop runtime settings")
		}
	}
	if err := commit(func() error {
		if err := tx.Commit(); err != nil {
			return errors.New("Could not save local Desktop settings")
		}
		return nil
	}); err != nil {
		return err
	}
	if current.IdleMinutes != change.After.IdleMinutes {
		s.applyAgentIdleMinutesLocked(change.After.IdleMinutes)
	}
	if current.HistoryCacheMiB != change.After.HistoryCacheMiB {
		store.setHistoryCacheMiB(change.After.HistoryCacheMiB)
		s.activeSettings.HistoryCacheMiB = change.After.HistoryCacheMiB
	}
	if runtimeChanged {
		store.changes.publish(changeServer)
	}
	return nil
}
