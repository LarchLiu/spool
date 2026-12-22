package agent

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	chatmodel "spool/internal/model"
	"spool/sdk/acp"
)

const (
	acpInitialCommandsWait       = 150 * time.Millisecond
	acpMaxAvailableCommands      = 512
	acpMaxCommandNameBytes       = 128
	acpMaxCommandDescriptionSize = 512
	acpMaxCommandHintSize        = 240
)

func IsReservedACPSlashCommand(name string) bool {
	lower := strings.ToLower(strings.TrimSpace(name))
	if lower == "" {
		return true
	}
	if lower == "wiki" || lower == "mcps" || lower == "mcp" || strings.HasPrefix(lower, "library:") {
		return true
	}
	return false
}

func cleanACPCommandText(value string, limit int) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return ""
	}
	var b strings.Builder
	b.Grow(min(len(value), limit))
	space := false
	for _, r := range value {
		if r == '\r' || r == '\n' || r == '\t' {
			r = ' '
		}
		if unicode.IsControl(r) {
			continue
		}
		if unicode.IsSpace(r) {
			if space {
				continue
			}
			space = true
			b.WriteByte(' ')
			continue
		}
		space = false
		b.WriteRune(r)
	}
	return chatmodel.Clip(strings.TrimSpace(b.String()), limit)
}

func normalizeACPAvailableCommandName(raw string) (string, bool) {
	name := strings.TrimSpace(raw)
	if name == "" || len(name) > acpMaxCommandNameBytes || !utf8.ValidString(name) {
		return "", false
	}
	if strings.HasPrefix(name, "/") {
		return "", false
	}
	for _, r := range name {
		if unicode.IsControl(r) || unicode.IsSpace(r) {
			return "", false
		}
	}
	parsed := chatmodel.ParseSlashCommand("/" + name)
	if parsed == nil || parsed.Name != name || parsed.Arguments != "" {
		return "", false
	}
	if IsReservedACPSlashCommand(name) {
		return "", false
	}
	return name, true
}

// ProjectACPAvailableCommands 将 ACP available_commands_update 投影为公共 SlashCommand 目录。
// 跳过保留命名空间、非法 token 及重复命令，不伪造未广告的条目。
func ProjectACPAvailableCommands(commands []acp.AvailableCommand) []chatmodel.SlashCommand {
	if len(commands) == 0 {
		return []chatmodel.SlashCommand{}
	}
	result := make([]chatmodel.SlashCommand, 0, min(len(commands), acpMaxAvailableCommands))
	seen := make(map[string]bool, min(len(commands), acpMaxAvailableCommands))
	for _, item := range commands {
		if len(result) >= acpMaxAvailableCommands {
			break
		}
		name, ok := normalizeACPAvailableCommandName(item.Name)
		if !ok {
			continue
		}
		key := strings.ToLower(name)
		if seen[key] {
			continue
		}
		seen[key] = true
		hint := ""
		if item.Input != nil {
			hint = cleanACPCommandText(item.Input.Hint, acpMaxCommandHintSize)
		}
		result = append(result, chatmodel.SlashCommand{
			Name:         name,
			Description:  cleanACPCommandText(item.Description, acpMaxCommandDescriptionSize),
			ArgumentHint: hint,
			Kind:         "prompt",
			Scope:        "native",
		})
	}
	return result
}

// ACPCommandsRevision 为已发现的命令快照生成稳定修订号（空列表也会返回非空修订号）。
func ACPCommandsRevision(known bool, commands []acp.AvailableCommand) string {
	if !known {
		return ""
	}
	projected := ProjectACPAvailableCommands(commands)
	body, err := json.Marshal(projected)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(body)
	return fmt.Sprintf("%x", sum[:8])
}

func FindACPAvailableCommand(commands []acp.AvailableCommand, name string) (chatmodel.SlashCommand, bool) {
	if name == "" || IsReservedACPSlashCommand(name) {
		return chatmodel.SlashCommand{}, false
	}
	projected := ProjectACPAvailableCommands(commands)
	return chatmodel.FindSlashCommand(projected, name)
}
