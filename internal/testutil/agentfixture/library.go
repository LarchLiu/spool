package agentfixture

import (
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"

	"spool/internal/library"
)

// 模拟原生 CLI 发现独立资源目录，不把 Skill 正文作为用户输入。
func libraryFixtureSkills(roots []string, plugins bool) []any {
	var result []any
	for _, root := range roots {
		plugin := ""
		if plugins {
			var manifest struct {
				Name string `json:"name"`
			}
			body, _ := os.ReadFile(filepath.Join(root, ".claude-plugin", "plugin.json"))
			_ = json.Unmarshal(body, &manifest)
			plugin = manifest.Name
		}
		_ = filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
			if err != nil || entry.IsDir() || entry.Name() != "SKILL.md" {
				return nil
			}
			body, err := os.ReadFile(path)
			if err != nil {
				return nil
			}
			skill, err := library.NormalizeSkill(library.Skill{Files: []library.File{{Path: "SKILL.md", Content: body}}})
			if err != nil {
				return nil
			}
			name := skill.Name
			if plugin != "" {
				name = plugin + ":" + name
			}
			result = append(result, map[string]any{"name": name, "display_name": name, "description": skill.Description,
				"path": path, "enabled": true, "scope": "user", "source": "plugin", "state": "on", "advertised": true,
				"plugin": plugin, "builtin": false})
			return nil
		})
	}
	return result
}
