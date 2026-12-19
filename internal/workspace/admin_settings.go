package workspace

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
)

// Include native appearance in the revision so a remote approval cannot
// overwrite a newer manual edit, even when the service settings stayed equal.
type adminSettingsState struct {
	Settings
	Desktop UIPreferences      `json:"desktop"`
	Startup *adminStartupState `json:"startup,omitempty"`
}

func readAdminSettings(query func(context.Context, string, ...any) *sql.Row, ctx context.Context) (adminSettingsState, error) {
	row := func(q string, args ...any) *sql.Row { return query(ctx, q, args...) }
	settings, err := readSettings(row)
	if err != nil {
		return adminSettingsState{}, err
	}
	prefs, err := readUIPreferences(row, "")
	return adminSettingsState{Settings: settings, Desktop: prefs}, err
}

func (s *Service) readAdminSettings(ctx context.Context) (adminSettingsState, error) {
	tx, err := s.Store.db.BeginTx(ctx, nil)
	if err != nil {
		return adminSettingsState{}, err
	}
	defer tx.Rollback()
	return readAdminSettings(tx.QueryRowContext, ctx)
}

func applyAdminSettingsStatePatch(current *adminSettingsState, patch map[string]json.RawMessage) error {
	if err := applyAdminSettingsPatch(&current.Settings, patch); err != nil {
		return err
	}
	body, _ := json.Marshal(patch)
	if err := json.Unmarshal(body, &current.Desktop); err != nil {
		return err
	}
	return current.Desktop.Validate()
}

func (s *Service) updateAdminSettings(ctx context.Context, identity authIdentity, input adminOperationInput) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.updating {
		return errors.New("Host is stopping or updating")
	}
	s.Store.settingsMu.Lock()
	defer s.Store.settingsMu.Unlock()
	before, err := s.readAdminSettings(ctx)
	if err != nil {
		return err
	}
	if adminDigest(before) != input.Revision {
		return errors.New("settings_changed")
	}
	next := before
	patch := make(map[string]json.RawMessage, len(input.Patch))
	for k, v := range input.Patch {
		patch[k] = v
	}
	// The only credential-bearing URL was assembled from the private form.
	if input.ProxyCredentials {
		delete(patch, "proxy_url")
	}
	if len(patch) > 0 {
		if err := applyAdminSettingsStatePatch(&next, patch); err != nil {
			return err
		}
	}
	if input.ProxyCredentials {
		if err := json.Unmarshal(input.Patch["proxy_url"], &next.ProxyURL); err != nil {
			return err
		}
	}
	if next.Desktop != before.Desktop && !s.adminHostSnapshot().DesktopSettings {
		return errors.New("Desktop appearance is unavailable on this host")
	}
	return s.saveSettingsUsingLocked(next.Settings, before.Settings, func(settings Settings) error {
		settings, err := normalizeSettings(settings)
		if err != nil {
			return err
		}
		tx, err := s.Store.db.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		defer tx.Rollback()
		if err := authorizeAdminQuery(ctx, tx.QueryRowContext, identity); err != nil {
			return err
		}
		current, err := readAdminSettings(tx.QueryRowContext, ctx)
		if err != nil {
			return err
		}
		if adminDigest(current) != input.Revision {
			return errors.New("settings_changed")
		}
		settings.RelayEgressOrigin = current.RelayEgressOrigin
		settings.normalizeRelayEgressOrigin()
		settings.DSHMCPBridgeEnabled = current.DSHMCPBridgeEnabled
		body, _ := json.Marshal(settings)
		if _, err := tx.ExecContext(ctx, `INSERT INTO settings(key,value) VALUES('server',?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`, string(body)); err != nil {
			return err
		}
		if current.Desktop != next.Desktop {
			body, _ = json.Marshal(next.Desktop)
			if _, err := tx.ExecContext(ctx, `INSERT INTO settings(key,value) VALUES(?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`, uiPreferenceKey(""), string(body)); err != nil {
				return err
			}
		}
		if err := tx.Commit(); err != nil {
			return err
		}
		s.Store.setHistoryCacheMiB(settings.HistoryCacheMiB)
		s.Store.changes.publish(changeServer)
		return nil
	})
}
