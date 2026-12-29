package workspace

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"reflect"
	"strings"
	"unicode"
	"unicode/utf8"
)

const desktopAppearanceKey = "ui:desktop:appearance"

var ErrDesktopAppearanceReadOnly = errors.New("desktop appearance version is read-only")

// AppearancePreferences 只保存本机选择，不包含字号、账户偏好、派生值或宿主序号。
type AppearancePreferences struct {
	Version       int                     `json:"version"`
	Palette       AppearancePalette       `json:"palette"`
	Reading       AppearanceReading       `json:"reading"`
	Code          AppearanceCode          `json:"code"`
	Layout        AppearanceLayout        `json:"layout"`
	Accessibility AppearanceAccessibility `json:"accessibility"`
}

type AppearancePalette struct {
	ThemeStyle    string                  `json:"theme_style"`
	CustomColors  *AppearanceCustomColors `json:"custom_colors,omitempty"`
	ActiveThemeID string                  `json:"active_theme_id,omitempty"`
}

type AppearanceCustomColors struct {
	Base  string                    `json:"base"`
	Light *AppearanceColorOverrides `json:"light,omitempty"`
	Dark  *AppearanceColorOverrides `json:"dark,omitempty"`
}

type AppearanceColorOverrides struct {
	Accent     string `json:"accent,omitempty"`
	Background string `json:"background,omitempty"`
	Sidebar    string `json:"sidebar,omitempty"`
	Elevated   string `json:"elevated,omitempty"`
	Input      string `json:"input,omitempty"`
	Text       string `json:"text,omitempty"`
	Muted      string `json:"muted,omitempty"`
	Border     string `json:"border,omitempty"`
}

type AppearanceReading struct {
	ReadingFont    string `json:"reading_font"`
	ReadingSpacing string `json:"reading_spacing"`
	ReadingWidth   string `json:"reading_width"`
}

type AppearanceCode struct {
	CodeSize  string `json:"code_size"`
	CodeTheme string `json:"code_theme"`
}

type AppearanceLayout struct {
	Density     string `json:"density"`
	BubbleStyle string `json:"bubble_style"`
	CornerStyle string `json:"corner_style"`
}

type AppearanceAccessibility struct {
	Contrast     string `json:"contrast"`
	Motion       string `json:"motion"`
	Transparency string `json:"transparency"`
}

func DefaultAppearancePreferences() AppearancePreferences {
	return AppearancePreferences{
		Version: 1, Palette: AppearancePalette{ThemeStyle: "spool"},
		Reading: AppearanceReading{"system", "normal", "normal"},
		Code:    AppearanceCode{"inherit", "auto"}, Layout: AppearanceLayout{"normal", "auto", "normal"},
		Accessibility: AppearanceAccessibility{"system", "system", "system"},
	}
}

// 同一字段规则用于严格写入与逐字段恢复；读取失败只丢弃最小损坏范围。
type appearanceField struct {
	choices   []string
	fields    map[string]appearanceField
	seed      json.RawMessage
	clearable bool
	color     bool
	identity  bool
	replace   bool
	required  bool
}

func appearanceEnum(choices ...string) appearanceField { return appearanceField{choices: choices} }

var appearanceGroups = func() map[string]appearanceField {
	colors := map[string]appearanceField{}
	for _, key := range []string{"accent", "background", "sidebar", "elevated", "input", "text", "muted", "border"} {
		colors[key] = appearanceField{color: true}
	}
	return map[string]appearanceField{
		"palette": {fields: map[string]appearanceField{
			"theme_style":     appearanceEnum("spool", "paper", "mist", "forest", "graphite", "custom"),
			"active_theme_id": {identity: true, clearable: true},
			"custom_colors": {clearable: true, replace: true, seed: json.RawMessage(`{"base":"spool"}`), fields: map[string]appearanceField{
				"base":  {choices: []string{"spool", "paper", "mist", "forest", "graphite"}, required: true},
				"light": {fields: colors}, "dark": {fields: colors},
			}},
		}},
		"reading": {fields: map[string]appearanceField{
			"reading_font": appearanceEnum("system", "serif"), "reading_spacing": appearanceEnum("compact", "normal", "relaxed"),
			"reading_width": appearanceEnum("narrow", "normal", "wide"),
		}},
		"code": {fields: map[string]appearanceField{
			"code_size": appearanceEnum("smaller", "inherit", "larger"), "code_theme": appearanceEnum("auto", "theme", "light", "dark"),
		}},
		"layout": {fields: map[string]appearanceField{
			"density": appearanceEnum("compact", "normal", "comfortable"), "bubble_style": appearanceEnum("auto", "neutral", "tinted"),
			"corner_style": appearanceEnum("subtle", "normal", "rounded"),
		}},
		"accessibility": {fields: map[string]appearanceField{
			"contrast": appearanceEnum("system", "more"), "motion": appearanceEnum("system", "reduce"), "transparency": appearanceEnum("system", "reduce"),
		}},
	}
}()

// 保留字段存在性，并拒绝重复键、非对象和尾随 JSON。
func appearanceObject(raw json.RawMessage) (map[string]json.RawMessage, error) {
	d := json.NewDecoder(bytes.NewReader(raw))
	token, err := d.Token()
	if err != nil || token != json.Delim('{') {
		return nil, errors.New("appearance patch must be a JSON object")
	}
	fields := map[string]json.RawMessage{}
	for d.More() {
		token, err = d.Token()
		if err != nil {
			return nil, err
		}
		key, ok := token.(string)
		if !ok {
			return nil, errors.New("invalid appearance field")
		}
		if _, exists := fields[key]; exists {
			return nil, fmt.Errorf("duplicate appearance field %q", key)
		}
		var value json.RawMessage
		if err := d.Decode(&value); err != nil {
			return nil, err
		}
		fields[key] = value
	}
	if _, err := d.Token(); err != nil {
		return nil, err
	}
	if err := d.Decode(new(any)); err != io.EOF {
		return nil, errors.New("trailing appearance JSON")
	}
	return fields, nil
}

func mergeAppearanceField(raw, current json.RawMessage, rule appearanceField, strict bool) (json.RawMessage, error) {
	invalid := func() (json.RawMessage, error) {
		if strict {
			return nil, errors.New("invalid appearance field value")
		}
		return current, nil
	}
	if bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		if strict && rule.clearable {
			return nil, nil
		}
		return invalid()
	}
	if rule.fields != nil {
		patch, err := appearanceObject(raw)
		if err != nil {
			return invalid()
		}
		if strict && rule.replace {
			// 自定义配色是一次提交的完整覆盖；省略角色可清除旧覆盖。
			current = nil
			for key, child := range rule.fields {
				if _, present := patch[key]; child.required && !present {
					return nil, fmt.Errorf("missing appearance field %q", key)
				}
			}
		} else if len(current) == 0 {
			current = rule.seed
		}
		merged, _ := appearanceObject(current)
		if merged == nil {
			merged = map[string]json.RawMessage{}
		}
		for key, value := range patch {
			child, ok := rule.fields[key]
			if !ok {
				if strict {
					return nil, fmt.Errorf("unknown appearance field %q", key)
				}
				continue
			}
			next, err := mergeAppearanceField(value, merged[key], child, strict)
			if err != nil {
				return nil, fmt.Errorf("%s: %w", key, err)
			}
			if next == nil {
				delete(merged, key)
			} else {
				merged[key] = next
			}
		}
		return json.Marshal(merged)
	}
	var value string
	if err := json.Unmarshal(raw, &value); err != nil {
		return invalid()
	}
	if rule.color {
		if len(value) != 7 || value[0] != '#' || strings.IndexFunc(value[1:], func(r rune) bool {
			return !('0' <= r && r <= '9' || 'a' <= r && r <= 'f' || 'A' <= r && r <= 'F')
		}) >= 0 {
			return invalid()
		}
		return json.Marshal(strings.ToUpper(value))
	}
	if rule.identity {
		// 与 Web 的 trim 一致，把 BOM 也视为空白；判断后仍保存合法 ID 原文。
		if strings.TrimFunc(value, func(r rune) bool { return unicode.IsSpace(r) || r == '\uFEFF' }) == "" || utf8.RuneCountInString(value) > 128 || strings.IndexFunc(value, unicode.IsControl) >= 0 {
			return invalid()
		}
		return json.Marshal(value)
	}
	for _, choice := range rule.choices {
		if value == choice {
			return json.Marshal(value)
		}
	}
	return invalid()
}

func decodeDesktopAppearance(body string) (AppearancePreferences, bool) {
	fallback := DefaultAppearancePreferences()
	fields, err := appearanceObject(json.RawMessage(body))
	if err != nil {
		return fallback, false
	}
	if raw, exists := fields["version"]; exists {
		var version float64
		if err := json.Unmarshal(raw, &version); err != nil || version != 1 {
			// 缺失版本兼容 v1；未知或损坏的显式版本只读，不覆盖原始数据。
			return fallback, true
		}
	}
	defaults, _ := json.Marshal(fallback)
	merged, _ := appearanceObject(defaults)
	for group, rule := range appearanceGroups {
		if raw, ok := fields[group]; ok {
			merged[group], _ = mergeAppearanceField(raw, merged[group], rule, false)
		}
	}
	raw, _ := json.Marshal(merged)
	_ = json.Unmarshal(raw, &fallback)
	return fallback, false
}

func (s *Store) DesktopAppearance() (AppearancePreferences, bool, error) {
	p, readOnly, _, err := s.readDesktopAppearance()
	return p, readOnly, err
}

func (s *Store) readDesktopAppearance() (AppearancePreferences, bool, sql.NullString, error) {
	var body sql.NullString
	err := s.db.QueryRow(`SELECT value FROM settings WHERE key=?`, desktopAppearanceKey).Scan(&body)
	if errors.Is(err, sql.ErrNoRows) {
		return DefaultAppearancePreferences(), false, body, nil
	}
	if err != nil {
		return DefaultAppearancePreferences(), false, body, err
	}
	p, readOnly := decodeDesktopAppearance(body.String)
	return p, readOnly, body, nil
}

func (s *Store) UpdateDesktopAppearance(group string, patch json.RawMessage) (AppearancePreferences, error) {
	return s.updateDesktopAppearance(group, patch, false)
}

func (s *Store) ResetDesktopAppearance(group string) (AppearancePreferences, error) {
	return s.updateDesktopAppearance(group, nil, true)
}

func (s *Store) updateDesktopAppearance(group string, patch json.RawMessage, reset bool) (AppearancePreferences, error) {
	s.settingsMu.Lock()
	defer s.settingsMu.Unlock()
	for {
		current, readOnly, stored, err := s.readDesktopAppearance()
		if err != nil {
			return current, err
		}
		if readOnly {
			return current, ErrDesktopAppearanceReadOnly
		}
		rule, ok := appearanceGroups[group]
		if !ok {
			return current, errors.New("unknown appearance group")
		}
		body, _ := json.Marshal(current)
		fields, _ := appearanceObject(body)
		if reset {
			defaults, _ := json.Marshal(DefaultAppearancePreferences())
			defaultFields, _ := appearanceObject(defaults)
			fields[group] = defaultFields[group]
		} else {
			object, err := appearanceObject(patch)
			if err != nil {
				return current, err
			}
			if group == "palette" {
				if _, colors := object["custom_colors"]; colors {
					if id, explicit := object["active_theme_id"]; explicit && !bytes.Equal(bytes.TrimSpace(id), []byte("null")) {
						return current, errors.New("custom colors conflict with active theme ID")
					}
					palette, _ := appearanceObject(fields[group])
					delete(palette, "active_theme_id")
					fields[group], _ = json.Marshal(palette)
				}
			}
			next, err := mergeAppearanceField(patch, fields[group], rule, true)
			if err != nil {
				return current, err
			}
			fields[group] = next
		}
		body, _ = json.Marshal(fields)
		var next AppearancePreferences
		if err := json.Unmarshal(body, &next); err != nil {
			return current, err
		}
		if reflect.DeepEqual(current, next) {
			return current, nil
		}
		body, err = json.Marshal(next)
		if err != nil {
			return current, err
		}
		// settingsMu 只串行化当前 Store；原子比较存储的原始 JSON，
		// 防止其他连接保存的配置组或字段被覆盖。
		var result sql.Result
		if stored.Valid {
			result, err = s.db.Exec(`UPDATE settings SET value=? WHERE key=? AND value=?`, string(body), desktopAppearanceKey, stored.String)
		} else {
			result, err = s.db.Exec(`INSERT INTO settings(key,value) VALUES(?,?) ON CONFLICT(key) DO NOTHING`, desktopAppearanceKey, string(body))
		}
		if err != nil {
			return current, err
		}
		n, err := result.RowsAffected()
		if err != nil {
			return current, err
		}
		if n != 0 {
			return next, nil
		}
		// 其他保存先提交了；重读、检查版本并重新合并。
		// 重试之前序列化的整份数据仍会造成丢失更新。
	}
}
