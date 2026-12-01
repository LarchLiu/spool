package avatar

import (
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Config stores local DiceBear options. An empty seed follows the display name.
type Config struct {
	Style string `json:"style"`
	Seed  string `json:"seed"`
}

func (v Config) Validate() error {
	switch v.Style {
	case "bottts", "bottts-neutral", "pixelbot", "voxel-bot":
		return fmt.Errorf("Invalid avatar style")
	}
	return v.validate()
}

func (v Config) ValidateBot() error {
	switch v.Style {
	case "bottts", "bottts-neutral", "pixelbot", "voxel-bot":
		return v.validate()
	}
	return fmt.Errorf("Invalid assistant avatar style")
}

func (v Config) validate() error {
	if _, ok := definitions[v.Style]; !ok {
		return fmt.Errorf("Invalid avatar style")
	}
	if len(v.Seed) > 128 || !utf8.ValidString(v.Seed) || strings.IndexFunc(v.Seed, unicode.IsControl) >= 0 || (v.Seed != "" && strings.TrimSpace(v.Seed) == "") {
		return fmt.Errorf("Invalid avatar seed")
	}
	return nil
}
