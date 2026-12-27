package workspace

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	chatmodel "spool/internal/model"
)

const desktopThemeLibraryKey = "ui:desktop:theme-library"
const maximumThemeFileBytes = 65536
const maximumThemeRevision = 9007199254740991

var ErrDesktopThemeLibraryReadOnly = errors.New("desktop theme library version is read-only")
var ErrDesktopThemeConflict = errors.New("theme was changed or removed; refresh before retrying")

type ThemeFile struct {
	Version int                       `json:"version"`
	Name    string                    `json:"name"`
	Base    string                    `json:"base"`
	Light   *AppearanceColorOverrides `json:"light,omitempty"`
	Dark    *AppearanceColorOverrides `json:"dark,omitempty"`
}
type ThemeLibraryRecord struct {
	ID       string    `json:"id"`
	Theme    ThemeFile `json:"theme"`
	Revision uint64    `json:"revision"`
}
type desktopThemeLibraryData struct {
	Version int                  `json:"version"`
	Themes  []ThemeLibraryRecord `json:"themes"`
}

// 与 Web 专用 parser 保持同一白名单、字节、名称、重复键与 Unicode 边界。
func ParseThemeFile(raw json.RawMessage) (ThemeFile, error) {
	var theme ThemeFile
	if len(raw) > maximumThemeFileBytes || !utf8.Valid(raw) {
		return theme, errors.New("invalid theme file size or Unicode")
	}
	// encoding/json 会替换未配对代理项；在解码前拒绝，不能悄悄改变名称和键。
	inString := false
	for i := 0; i < len(raw); i++ {
		if raw[i] == '"' {
			inString = !inString
			continue
		}
		if !inString || raw[i] != '\\' {
			continue
		}
		i++
		if i >= len(raw) {
			return theme, errors.New("invalid theme JSON escape")
		}
		if raw[i] != 'u' {
			continue
		}
		unit := func(index int) (uint16, bool) {
			if index+4 > len(raw) {
				return 0, false
			}
			var value uint16
			for _, b := range raw[index : index+4] {
				value <<= 4
				switch {
				case b >= '0' && b <= '9':
					value += uint16(b - '0')
				case b >= 'a' && b <= 'f':
					value += uint16(b - 'a' + 10)
				case b >= 'A' && b <= 'F':
					value += uint16(b - 'A' + 10)
				default:
					return 0, false
				}
			}
			return value, true
		}
		value, ok := unit(i + 1)
		if !ok {
			return theme, errors.New("invalid theme Unicode escape")
		}
		i += 4
		if value >= 0xDC00 && value <= 0xDFFF {
			return theme, errors.New("unpaired theme surrogate")
		}
		if value >= 0xD800 && value <= 0xDBFF {
			if i+6 >= len(raw) || raw[i+1] != '\\' || raw[i+2] != 'u' {
				return theme, errors.New("unpaired theme surrogate")
			}
			low, ok := unit(i + 3)
			if !ok || low < 0xDC00 || low > 0xDFFF {
				return theme, errors.New("unpaired theme surrogate")
			}
			i += 6
		}
	}
	fields, err := appearanceObject(raw)
	if err != nil {
		return theme, err
	}
	for key := range fields {
		if key != "version" && key != "name" && key != "base" && key != "light" && key != "dark" {
			return theme, fmt.Errorf("unknown theme field %q", key)
		}
	}
	if !themeVersionOne(fields["version"]) {
		return theme, errors.New("unsupported theme file version")
	}
	if err := json.Unmarshal(fields["name"], &theme.Name); err != nil {
		return theme, errors.New("invalid theme name")
	}
	if strings.IndexFunc(theme.Name, unicode.IsControl) >= 0 {
		return theme, errors.New("theme name contains control characters")
	}
	theme.Name = strings.TrimFunc(theme.Name, func(r rune) bool { return unicode.IsSpace(r) || r == '\uFEFF' })
	if n := utf8.RuneCountInString(theme.Name); n < 1 || n > 64 {
		return theme, errors.New("theme name must contain 1 to 64 Unicode code points")
	}
	colors := map[string]json.RawMessage{}
	for _, key := range []string{"base", "light", "dark"} {
		if value, ok := fields[key]; ok {
			colors[key] = value
		}
	}
	if _, ok := colors["base"]; !ok {
		return theme, errors.New("theme base is required")
	}
	body, _ := json.Marshal(colors)
	clean, err := mergeAppearanceField(body, nil, appearanceGroups["palette"].fields["custom_colors"], true)
	if err != nil {
		return theme, err
	}
	var parsed AppearanceCustomColors
	if err := json.Unmarshal(clean, &parsed); err != nil {
		return theme, err
	}
	theme.Version, theme.Base, theme.Light, theme.Dark = 1, parsed.Base, parsed.Light, parsed.Dark
	return theme, nil
}

// 用十进制位数精确比较 1，不让浮点舍入或巨大指数改变版本边界。
func themeVersionOne(raw json.RawMessage) bool {
	token := string(bytes.TrimSpace(raw))
	mantissa, exponent, found := strings.Cut(strings.ToLower(token), "e")
	power := 0
	if found {
		parsed, err := strconv.Atoi(exponent)
		if err != nil {
			return false
		}
		power = parsed
	}
	fraction := 0
	if dot := strings.IndexByte(mantissa, '.'); dot >= 0 {
		fraction = len(mantissa) - dot - 1
	}
	digits := strings.ReplaceAll(mantissa, ".", "")
	significant := strings.TrimRight(digits, "0")
	return strings.TrimLeft(significant, "0") == "1" && power == fraction-(len(digits)-len(significant))
}

func validThemeRecordID(id string) bool {
	if len(id) == 0 || len(id) > 128 {
		return false
	}
	for _, r := range id {
		if !(r >= 'A' && r <= 'Z' || r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '_' || r == '-') {
			return false
		}
	}
	return true
}
func (s *Store) readDesktopThemeLibrary() ([]ThemeLibraryRecord, bool, sql.NullString, error) {
	var stored sql.NullString
	err := s.db.QueryRow(`SELECT value FROM settings WHERE key=?`, desktopThemeLibraryKey).Scan(&stored)
	if errors.Is(err, sql.ErrNoRows) {
		return []ThemeLibraryRecord{}, false, stored, nil
	}
	if err != nil {
		return nil, false, stored, err
	}
	fields, err := appearanceObject(json.RawMessage(stored.String))
	if err != nil {
		return nil, false, stored, err
	}
	if !themeVersionOne(fields["version"]) {
		return []ThemeLibraryRecord{}, true, stored, nil
	}
	if len(fields) != 2 || fields["themes"] == nil {
		return nil, false, stored, errors.New("invalid theme library fields")
	}
	var records []json.RawMessage
	if err := json.Unmarshal(fields["themes"], &records); err != nil || bytes.Equal(bytes.TrimSpace(fields["themes"]), []byte("null")) {
		return nil, false, stored, errors.New("invalid theme library records")
	}
	themes := make([]ThemeLibraryRecord, 0, len(records))
	ids := map[string]bool{}
	for _, raw := range records {
		object, err := appearanceObject(raw)
		if err != nil || len(object) != 3 {
			return nil, false, stored, errors.New("invalid theme record")
		}
		var record ThemeLibraryRecord
		if json.Unmarshal(object["id"], &record.ID) != nil || json.Unmarshal(object["revision"], &record.Revision) != nil || !validThemeRecordID(record.ID) || ids[record.ID] || record.Revision == 0 || record.Revision > maximumThemeRevision {
			return nil, false, stored, errors.New("invalid theme identity or revision")
		}
		themeFields, themeErr := appearanceObject(object["theme"])
		if themeErr == nil && themeFields["version"] != nil && !themeVersionOne(themeFields["version"]) {
			return []ThemeLibraryRecord{}, true, stored, nil
		}
		record.Theme, err = ParseThemeFile(object["theme"])
		if err != nil {
			return nil, false, stored, err
		}
		ids[record.ID] = true
		themes = append(themes, record)
	}
	return themes, false, stored, nil
}
func (s *Store) DesktopThemeLibrary() ([]ThemeLibraryRecord, bool, error) {
	themes, readOnly, _, err := s.readDesktopThemeLibrary()
	return themes, readOnly, err
}

func (s *Store) changeDesktopThemeLibrary(change func([]ThemeLibraryRecord) ([]ThemeLibraryRecord, *ThemeLibraryRecord, error)) ([]ThemeLibraryRecord, *ThemeLibraryRecord, error) {
	s.settingsMu.Lock()
	defer s.settingsMu.Unlock()
	for {
		themes, readOnly, stored, err := s.readDesktopThemeLibrary()
		if err != nil {
			return themes, nil, err
		}
		if readOnly {
			return themes, nil, ErrDesktopThemeLibraryReadOnly
		}
		next, record, err := change(themes)
		if err != nil {
			return themes, nil, err
		}
		body, err := json.Marshal(desktopThemeLibraryData{1, next})
		if err != nil {
			return themes, nil, err
		}
		var result sql.Result
		if stored.Valid {
			result, err = s.db.Exec(`UPDATE settings SET value=? WHERE key=? AND value=?`, string(body), desktopThemeLibraryKey, stored.String)
		} else {
			result, err = s.db.Exec(`INSERT INTO settings(key,value) VALUES(?,?) ON CONFLICT(key) DO NOTHING`, desktopThemeLibraryKey, string(body))
		}
		if err != nil {
			return themes, nil, err
		}
		count, err := result.RowsAffected()
		if err != nil {
			return themes, nil, err
		}
		if count != 0 {
			return next, record, nil
		}
		// 其他连接先修改了库；重读后合并不同项，同项 revision 必须冲突。
	}
}
func (s *Store) CreateDesktopTheme(raw json.RawMessage) ([]ThemeLibraryRecord, *ThemeLibraryRecord, error) {
	theme, err := ParseThemeFile(raw)
	if err != nil {
		return nil, nil, err
	}
	id := chatmodel.NewID()
	return s.changeDesktopThemeLibrary(func(themes []ThemeLibraryRecord) ([]ThemeLibraryRecord, *ThemeLibraryRecord, error) {
		record := ThemeLibraryRecord{id, theme, 1}
		return append(themes, record), &record, nil
	})
}
func (s *Store) ChangeDesktopTheme(kind, id, name string, expectedRevision uint64) ([]ThemeLibraryRecord, *ThemeLibraryRecord, error) {
	duplicateID := ""
	if kind == "duplicate" {
		duplicateID = chatmodel.NewID()
	}
	return s.changeDesktopThemeLibrary(func(themes []ThemeLibraryRecord) ([]ThemeLibraryRecord, *ThemeLibraryRecord, error) {
		index := -1
		for i := range themes {
			if themes[i].ID == id {
				index = i
				break
			}
		}
		if index < 0 || expectedRevision == 0 || themes[index].Revision != expectedRevision {
			return themes, nil, ErrDesktopThemeConflict
		}
		record := themes[index]
		switch kind {
		case "rename":
			if record.Revision >= maximumThemeRevision {
				return themes, nil, errors.New("theme revision limit reached")
			}
			record.Theme.Name = name
			raw, _ := json.Marshal(record.Theme)
			theme, err := ParseThemeFile(raw)
			if err != nil {
				return themes, nil, err
			}
			record.Theme, record.Revision = theme, record.Revision+1
			themes[index] = record
		case "duplicate":
			record.ID, record.Revision = duplicateID, 1
			themes = append(themes, record)
		case "remove":
			return append(themes[:index], themes[index+1:]...), nil, nil
		default:
			return themes, nil, errors.New("unknown theme operation")
		}
		return themes, &record, nil
	})
}

// 选择必须读取权威库，并把配色副本与稳定 ID 在同一个 palette 提交中保存。
// 比较库原文使跨 Store 删除和选择具有明确先后，不放松普通 patch 的互斥规则。
func (s *Store) ApplyDesktopSavedTheme(id string) (AppearancePreferences, error) {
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
		themes, libraryReadOnly, libraryStored, err := s.readDesktopThemeLibrary()
		if err != nil {
			return current, err
		}
		if libraryReadOnly {
			return current, ErrDesktopThemeLibraryReadOnly
		}
		var record *ThemeLibraryRecord
		for i := range themes {
			if themes[i].ID == id {
				record = &themes[i]
				break
			}
		}
		if record == nil {
			return current, ErrDesktopThemeConflict
		}
		next := current
		next.Palette = AppearancePalette{"custom", &AppearanceCustomColors{record.Theme.Base, record.Theme.Light, record.Theme.Dark}, record.ID}
		if reflect.DeepEqual(next, current) {
			return current, nil
		}
		body, _ := json.Marshal(next)
		var result sql.Result
		if stored.Valid {
			result, err = s.db.Exec(`UPDATE settings SET value=? WHERE key=? AND value=? AND EXISTS(SELECT 1 FROM settings WHERE key=? AND value=?)`, string(body), desktopAppearanceKey, stored.String, desktopThemeLibraryKey, libraryStored.String)
		} else {
			result, err = s.db.Exec(`INSERT INTO settings(key,value) SELECT ?,? WHERE EXISTS(SELECT 1 FROM settings WHERE key=? AND value=?) ON CONFLICT(key) DO NOTHING`, desktopAppearanceKey, string(body), desktopThemeLibraryKey, libraryStored.String)
		}
		if err != nil {
			return current, err
		}
		count, err := result.RowsAffected()
		if err != nil {
			return current, err
		}
		if count != 0 {
			return next, nil
		}
	}
}
