package workspace

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
)

const desktopTypographyKey = "ui:desktop:typography"

// DesktopTypography 是本机选择，与账户界面偏好独立。
// 不保存解析后的字号和宿主通知序号。
type DesktopTypography struct {
	TextSize string `json:"text_size"`
}

func DefaultDesktopTypography() DesktopTypography {
	return DesktopTypography{TextSize: "normal"}
}

func (p DesktopTypography) Validate() error {
	switch p.TextSize {
	case "small", "normal", "large":
		return nil
	default:
		return fmt.Errorf("invalid desktop text size")
	}
}

func (s *Store) DesktopTypography() (DesktopTypography, error) {
	fallback := DefaultDesktopTypography()
	var body string
	err := s.db.QueryRow(`SELECT value FROM settings WHERE key=?`, desktopTypographyKey).Scan(&body)
	if errors.Is(err, sql.ErrNoRows) {
		return fallback, nil
	}
	if err != nil {
		return fallback, err
	}
	var p DesktopTypography
	if json.Unmarshal([]byte(body), &p) != nil || p.Validate() != nil {
		// 读取旧数据、损坏数据或未来数据时，不修复或覆写原值。
		return fallback, nil
	}
	return p, nil
}

func (s *Store) SaveDesktopTypography(p DesktopTypography) error {
	if err := p.Validate(); err != nil {
		return err
	}
	s.settingsMu.Lock()
	defer s.settingsMu.Unlock()
	body, err := json.Marshal(p)
	if err != nil {
		return err
	}
	_, err = s.db.Exec(`INSERT INTO settings(key,value) VALUES(?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`, desktopTypographyKey, string(body))
	return err
}
