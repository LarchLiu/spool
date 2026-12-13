package acp

import (
	"bytes"
	"encoding/json"
	"errors"
)

// ConfigValue 是 select string 或 boolean，不将 false 当作缺失值。
type ConfigValue struct {
	Type    string
	String  string
	Boolean bool
	Raw     json.RawMessage
}

func SelectValue(v string) ConfigValue { return ConfigValue{Type: "select", String: v} }
func BooleanValue(v bool) ConfigValue  { return ConfigValue{Type: "boolean", Boolean: v} }
func (v ConfigValue) MarshalJSON() ([]byte, error) {
	switch v.Type {
	case "select":
		return json.Marshal(v.String)
	case "boolean":
		return json.Marshal(v.Boolean)
	}
	if len(v.Raw) != 0 {
		return bytes.Clone(v.Raw), nil
	}
	return nil, errors.New("invalid ACP config value")
}
func (v *ConfigValue) UnmarshalJSON(b []byte) error {
	*v = ConfigValue{}
	b = bytes.TrimSpace(b)
	if len(b) == 0 {
		return errors.New("invalid ACP config value")
	}
	if b[0] == '"' {
		v.Type = "select"
		return json.Unmarshal(b, &v.String)
	}
	if bytes.Equal(b, []byte("true")) || bytes.Equal(b, []byte("false")) {
		v.Type = "boolean"
		return json.Unmarshal(b, &v.Boolean)
	}
	if !json.Valid(b) {
		return errors.New("invalid ACP config value")
	}
	v.Raw = bytes.Clone(b)
	return nil
}

type SelectOption struct {
	Value string          `json:"value"`
	Name  string          `json:"name"`
	Meta  json.RawMessage `json:"_meta,omitempty"`
}
type SelectGroup struct {
	Group   string          `json:"group"`
	Name    string          `json:"name"`
	Options []SelectOption  `json:"options"`
	Meta    json.RawMessage `json:"_meta,omitempty"`
}
type SelectOptions struct {
	Values []SelectOption
	Groups []SelectGroup
}

func (s SelectOptions) MarshalJSON() ([]byte, error) {
	if s.Groups != nil {
		return json.Marshal(s.Groups)
	}
	v := s.Values
	if v == nil {
		v = []SelectOption{}
	}
	return json.Marshal(v)
}
func (s *SelectOptions) UnmarshalJSON(b []byte) error {
	*s = SelectOptions{}
	var entries []json.RawMessage
	if json.Unmarshal(b, &entries) != nil || bytes.Equal(bytes.TrimSpace(b), []byte("null")) {
		return errors.New("invalid ACP select options")
	}
	grouped := false
	for i, raw := range entries {
		var f map[string]json.RawMessage
		if json.Unmarshal(raw, &f) != nil {
			return errors.New("invalid ACP select options")
		}
		_, isGroup := f["group"]
		if i == 0 {
			grouped = isGroup
		}
		if grouped != isGroup {
			return errors.New("mixed ACP select options")
		}
		if grouped {
			var g SelectGroup
			if json.Unmarshal(raw, &g) != nil || g.Group == "" || g.Name == "" || g.Options == nil {
				return errors.New("invalid ACP select group")
			}
			for _, v := range g.Options {
				if v.Value == "" || v.Name == "" {
					return errors.New("invalid ACP select option")
				}
			}
			s.Groups = append(s.Groups, g)
		} else {
			var v SelectOption
			if json.Unmarshal(raw, &v) != nil || v.Value == "" || v.Name == "" {
				return errors.New("invalid ACP select option")
			}
			s.Values = append(s.Values, v)
		}
	}
	if len(entries) == 0 {
		s.Values = []SelectOption{}
	}
	return nil
}

type ConfigOption struct {
	ID           string          `json:"id"`
	Name         string          `json:"name"`
	Description  string          `json:"description,omitempty"`
	Category     string          `json:"category,omitempty"`
	Type         string          `json:"type"`
	CurrentValue ConfigValue     `json:"currentValue"`
	Options      *SelectOptions  `json:"options,omitempty"`
	Meta         json.RawMessage `json:"_meta,omitempty"`
}

func (o *ConfigOption) UnmarshalJSON(b []byte) error {
	type plain ConfigOption
	var p plain
	if json.Unmarshal(b, &p) != nil || p.ID == "" || p.Name == "" || p.Type == "" {
		return errors.New("invalid ACP config option")
	}
	if p.Type == "select" && (p.CurrentValue.Type != "select" || p.Options == nil) || p.Type == "boolean" && p.CurrentValue.Type != "boolean" {
		return errors.New("invalid ACP config option")
	}
	*o = ConfigOption(p)
	return nil
}

func DecodeConfigOptions(raw []json.RawMessage) ([]ConfigOption, error) {
	options := make([]ConfigOption, 0, len(raw))
	for _, b := range raw {
		var o ConfigOption
		if json.Unmarshal(b, &o) != nil || o.ID == "" || o.Name == "" {
			return nil, errors.New("invalid ACP config option")
		}
		if (o.Type == "select" && (o.CurrentValue.Type != "select" || o.Options == nil)) || (o.Type == "boolean" && o.CurrentValue.Type != "boolean") {
			return nil, errors.New("invalid ACP config option")
		}
		options = append(options, o)
	}
	return options, nil
}
func (o ConfigOption) Accepts(v ConfigValue) bool {
	if o.Type != v.Type {
		return false
	}
	if o.Type == "boolean" {
		return true
	}
	if o.Type != "select" || o.Options == nil {
		return false
	}
	for _, x := range o.Options.Values {
		if x.Value == v.String {
			return true
		}
	}
	for _, g := range o.Options.Groups {
		for _, x := range g.Options {
			if x.Value == v.String {
				return true
			}
		}
	}
	return false
}

type ConfigSetting struct {
	ConfigID string      `json:"configId"`
	Value    ConfigValue `json:"value"`
}
type SetSessionConfigOptionParams struct {
	SessionID string
	ConfigID  string
	Value     ConfigValue
}

func (p SetSessionConfigOptionParams) MarshalJSON() ([]byte, error) {
	if p.Value.Type != "select" && p.Value.Type != "boolean" {
		return nil, errors.New("invalid ACP config setting")
	}
	m := map[string]any{"sessionId": p.SessionID, "configId": p.ConfigID, "value": p.Value}
	if p.Value.Type == "boolean" {
		m["type"] = "boolean"
	}
	return json.Marshal(m)
}

type SetSessionConfigOptionResult struct {
	ConfigOptions []ConfigOption  `json:"configOptions"`
	Meta          json.RawMessage `json:"_meta,omitempty"`
}
