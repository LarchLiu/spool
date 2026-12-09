package agent

import (
	"path"
	"regexp"
	"sort"
	"strconv"
	"strings"

	chatmodel "spool/internal/model"
)

// This projection is display-only. In particular, attachment-only input still
// owns a native turn even though it has no text to render.
type userTextProjection struct {
	Text           string
	HasAttachments bool
	Files          []chatmodel.Part
}

func (p userTextProjection) genuine() bool {
	return p.HasAttachments || strings.TrimSpace(p.Text) != ""
}

func cleanUserText(text string, hasImages bool) userTextProjection {
	result := userTextProjection{Text: text}
	for {
		before := result.Text
		result.Text = stripAgentNotifications(result.Text)
		lines := userMarkdownLines(result.Text)
		if prefix, files := attachedFilesPrefix(result.Text, lines); len(files) > 0 {
			result.Text, result.HasAttachments = prefix, true
			result.Files = append(result.Files, files...)
		}
		context := stripUserContext(result.Text)
		result.Text = context.Text
		result.Files = append(result.Files, context.Files...)
		result.HasAttachments = result.HasAttachments || context.HasAttachments
		if hasImages {
			result.Text = stripImageLabels(result.Text)
		}
		if result.Text == before {
			return result
		}
	}
}

func cleanUserTextBlocks(texts []string, hasImages bool) userTextProjection {
	text := strings.Join(texts, "\n")
	if len(texts) < 2 {
		return cleanUserText(text, hasImages)
	}
	// Only discard complete native blocks, using the whole message's Markdown
	// state so a literal example spanning several text blocks remains opaque.
	lines := userMarkdownLines(text)
	kept := make([]string, 0, len(texts))
	var files []chatmodel.Part
	leadingContext, hasBody := false, false
	envelopeEnd := 0
	discardEnvelope := false
	at := 0
	for i, block := range texts {
		blockStart := at
		blockEnd := at + len(block)
		start := at + len(block) - len(strings.TrimLeft(block, " \t\r\n"))
		at = blockEnd + 1
		if blockStart < envelopeEnd {
			if !discardEnvelope {
				kept = append(kept, block)
			}
			continue
		}
		if userMarkdownOutside(text, lines, start) && block != "" {
			if end := claudeCommandBlockEnd(text, lines, start); end > blockEnd {
				envelopeEnd = end
				discardEnvelope = endsAtBlockBoundary(text, texts, i, blockStart, end)
				if discardEnvelope {
					leadingContext = leadingContext || !hasBody
				} else {
					kept = append(kept, block)
				}
				continue
			}
			context := stripUserContext(block)
			if context.Text == "" {
				files = append(files, context.Files...)
				leadingContext = leadingContext || !hasBody
				continue
			}
		}
		kept = append(kept, block)
		hasBody = hasBody || strings.TrimSpace(block) != ""
	}
	text = strings.Join(kept, "\n")
	if leadingContext {
		context := stripUserContextAfter(text, true)
		text = context.Text
		files = append(files, context.Files...)
	}
	result := cleanUserText(text, hasImages)
	result.Files = append(files, result.Files...)
	result.HasAttachments = result.HasAttachments || len(files) > 0
	return result
}

func attachedFilesPrefix(text string, lines []userMarkdownLine) (string, []chatmodel.Part) {
	for _, line := range lines {
		if !line.plain || line.inline != 0 || text[line.start:line.end] != attachedFilesMarker {
			continue
		}
		start := line.start
		if start > 0 && !strings.HasSuffix(text[:start], "\n\n") {
			continue
		}
		entries := text[line.next:]
		if entries == "" {
			continue
		}
		valid := true
		var files []chatmodel.Part
		// Native image labels can follow the list in separate text blocks.
		// Removing those labels leaves only their separating blank lines.
		for _, entry := range strings.Split(strings.TrimRight(entries, "\n"), "\n") {
			if !validAttachedFileEntry(entry) {
				valid = false
				break
			}
			quotedName, _ := strconv.QuotedPrefix(entry[2:])
			name, _ := strconv.Unquote(quotedName)
			filePath, _ := strconv.Unquote(entry[2+len(quotedName)+2:])
			files = append(files, chatmodel.Part{Role: "user", Kind: "context", Name: name, Text: name, FilePath: filePath})
		}
		if valid {
			if start > 0 {
				start -= 2 // Only remove the separator added by agentTextInput.
			}
			return text[:start], files
		}
	}
	return text, nil
}

func validAttachedFileEntry(line string) bool {
	if !strings.HasPrefix(line, "- \"") {
		return false
	}
	name, err := strconv.QuotedPrefix(line[2:])
	if err != nil || !strings.HasPrefix(line[2+len(name):], ": \"") {
		return false
	}
	quotedPath := line[2+len(name)+2:]
	filename, nameErr := strconv.Unquote(name)
	value, pathErr := strconv.Unquote(quotedPath)
	// Require exactly the generator's Go-quoted strings, not arbitrary bullets,
	// Markdown links, JSON objects or a truncated list followed by a request.
	return nameErr == nil && pathErr == nil && validUserFile(filename, value) &&
		strconv.Quote(filename) == name && strconv.Quote(value) == quotedPath
}

func validUserFile(name, filePath string) bool {
	normalPath := strings.ReplaceAll(filePath, "\\", "/")
	absolute := strings.HasPrefix(normalPath, "/") || (len(normalPath) > 3 &&
		((normalPath[0] >= 'a' && normalPath[0] <= 'z') || (normalPath[0] >= 'A' && normalPath[0] <= 'Z')) && normalPath[1:3] == ":/")
	return name != "" && name != "." && name != ".." && absolute &&
		!strings.ContainsAny(name, "/\\\x00\r\n") && !strings.ContainsAny(filePath, "\x00\r\n") && path.Base(normalPath) == name
}

// Native Codex file mentions precede the request as Markdown headings. Read
// only that preamble; ordinary paths in the request are not attachments.
func mentionedUserFiles(text string) []chatmodel.Part {
	var files []chatmodel.Part
	for _, line := range userMarkdownLines(text) {
		if !line.plain || line.inline != 0 {
			continue
		}
		entry, ok := strings.CutPrefix(text[line.start:line.end], "## ")
		if !ok {
			continue
		}
		name, filePath, ok := strings.Cut(entry, ": ")
		if ok && validUserFile(name, filePath) {
			files = append(files, chatmodel.Part{Role: "user", Kind: "context", Name: name, Text: name, FilePath: filePath})
		}
	}
	return files
}

var nativeUserTags = map[string]bool{
	"environment_context": true, "permissions instructions": true,
	"system-reminder": true, "app-context": true, "skills_instructions": true,
	"collaboration_mode": true, "multi_agent_mode": true, "tools": true,
	"codex_apps_client_time_context": true, "user_instructions": true,
	"turn_aborted": true, "image_resize_notice": true, "user_shell_command": true,
	"bash-input": true, "bash-stdout": true, "bash-stderr": true, "user-memory-input": true,
	"command-name": true, "command-message": true, "command-args": true,
	"local-command-stdout": true, "local-command-stderr": true, "local-command-caveat": true,
	"codex_internal_context": true, "subagent_notification": true, "task-notification": true,
}

// Unlike general XML examples, these standalone blocks are provider-owned
// notifications and can also be appended after the user's request.
func stripAgentNotifications(text string) string {
	lines := userMarkdownLines(text)
	var out strings.Builder
	cursor := 0
	for _, line := range lines {
		start := line.start + len(text[line.start:line.end]) - len(strings.TrimLeft(text[line.start:line.end], " "))
		if line.start < cursor || !userMarkdownOutside(text, lines, start) {
			continue
		}
		for _, tag := range []string{"codex_internal_context", "subagent_notification", "task-notification"} {
			if !strings.HasPrefix(text[start:], "<"+tag) {
				continue
			}
			end := completeUserTagEnd(text, lines, start, tag)
			if end <= start {
				continue
			}
			next := len(text)
			if at := strings.IndexByte(text[end:], '\n'); at >= 0 {
				next = end + at + 1
			}
			if strings.TrimSpace(text[end:next]) != "" {
				continue
			}
			out.WriteString(text[cursor:line.start])
			cursor = next
			break
		}
	}
	if cursor == 0 {
		return text
	}
	if strings.TrimSpace(text[cursor:]) == "" {
		return strings.TrimRight(out.String(), "\r\n")
	}
	out.WriteString(text[cursor:])
	return out.String()
}

func stripUserContext(text string) userTextProjection {
	return stripUserContextAfter(text, false)
}

func stripUserContextAfter(text string, recognized bool) userTextProjection {
	result := userTextProjection{Text: text}
	remaining := text
	for {
		start := len(remaining) - len(strings.TrimLeft(remaining, " \t\r\n"))
		lines := userMarkdownLines(remaining)
		if !userMarkdownOutside(remaining, lines, start) {
			break
		}
		end := nativeUserBlockEnd(remaining, lines, start)
		if end == start {
			break
		}
		remaining, recognized = remaining[end:], true
	}
	// The IDE extension's Markdown preamble has no closing tag. Only a known
	// context header before an out-of-code request heading can delimit it.
	lines := userMarkdownLines(remaining)
	trimmed := strings.TrimLeft(remaining, " \t\r\n")
	firstLine, _, _ := strings.Cut(trimmed, "\n")
	firstLine = strings.TrimSuffix(firstLine, "\r")
	ideContext := userMarkdownOutside(remaining, lines, len(remaining)-len(trimmed)) &&
		(firstLine == "# Context from my IDE setup:" || firstLine == "# Files mentioned by the user:")
	if ideContext || (recognized && requestHeading(firstLine)) {
		for _, line := range lines {
			if line.plain && line.inline == 0 && requestHeading(remaining[line.start:line.end]) {
				if firstLine == "# Files mentioned by the user:" {
					result.Files = mentionedUserFiles(remaining[:line.start])
					result.HasAttachments = len(result.Files) > 0
				}
				result.Text = strings.TrimLeft(remaining[line.next:], "\r\n")
				return result
			}
		}
	}
	if recognized {
		if strings.TrimSpace(remaining) == "" {
			result.Text = ""
		} else {
			result.Text = strings.TrimLeft(remaining, "\r\n")
		}
	}
	return result
}

func requestHeading(line string) bool {
	return line == "## My request for Codex:" || line == "## My request:"
}

const localCommandCaveat = "Caveat: The messages below were generated by the user while running local commands. DO NOT respond to these messages or otherwise consider them in your response unless the user explicitly asks you to."

func nativeUserBlockEnd(text string, lines []userMarkdownLine, start int) int {
	rest := text[start:]
	if end := codexSkillBlockEnd(text, lines, start); end > start {
		return end
	}
	if end := claudeCommandEnvelopeEnd(text, lines, start); end > start {
		return end
	}
	if strings.HasPrefix(rest, "# AGENTS.md instructions for ") {
		if newline := strings.IndexByte(rest, '\n'); newline >= 0 {
			body := newline + len(rest[newline:]) - len(strings.TrimLeft(rest[newline:], "\r\n"))
			if strings.HasPrefix(rest[body:], "<INSTRUCTIONS>") {
				if end := completeUserTagEnd(text, lines, start+body, "INSTRUCTIONS"); end > start+body {
					return end
				}
			}
		}
	}
	if end := userInterruptionEnd(rest); end > 0 {
		return start + end
	}
	const patchWarning = "Warning: apply_patch was requested via exec_command. Use the apply_patch tool instead of exec_command."
	if strings.HasPrefix(rest, patchWarning) && (len(rest) == len(patchWarning) || rest[len(patchWarning)] == '\n' || rest[len(patchWarning)] == '\r') {
		return start + len(patchWarning)
	}
	if strings.HasPrefix(rest, localCommandCaveat) {
		next := start + len(localCommandCaveat)
		next += len(text[next:]) - len(strings.TrimLeft(text[next:], " \t\r\n"))
		if userMarkdownOutside(text, lines, next) && (strings.HasPrefix(text[next:], "<command-") || strings.HasPrefix(text[next:], "<local-command-")) {
			if end := nativeUserBlockEnd(text, lines, next); end > next {
				return end
			}
		}
	}
	const summary = "This session is being continued from a previous conversation that ran out of context."
	if strings.HasPrefix(rest, summary) {
		for _, line := range lines {
			if line.start <= start || !line.plain || line.inline != 0 {
				continue
			}
			if text[line.start:line.end] == "Summary:" {
				return len(text)
			}
			if text[line.start:line.end] == "<summary>" {
				if end := completeUserTagEnd(text, lines, line.start, "summary"); end > line.start {
					return end
				}
			}
		}
	}
	if !strings.HasPrefix(rest, "<") {
		return start
	}
	if end := strings.IndexByte(rest, '>'); end > 1 {
		tag := rest[1:end]
		if !nativeUserTags[tag] {
			if at := strings.IndexAny(tag, " \t\r\n"); at >= 0 {
				tag = tag[:at]
			}
		}
		if nativeUserTags[tag] || (strings.HasPrefix(tag, "ide_") && validIDETag(tag)) {
			return completeUserTagEnd(text, lines, start, tag)
		}
	}
	return start
}

// Codex injects a selected skill as a separate user-role message after the
// actual request. Only recognize its complete native name/path envelope;
// ordinary XML examples and incomplete skill records remain user text.
func codexSkillBlockEnd(text string, lines []userMarkdownLine, start int) int {
	rest, ok := strings.CutPrefix(text[start:], "<skill>")
	if !ok {
		return start
	}
	rest, ok = strings.CutPrefix(strings.TrimLeft(rest, " \t\r\n"), "<name>")
	if !ok {
		return start
	}
	name, rest, ok := strings.Cut(rest, "</name>")
	if !ok || strings.TrimSpace(name) == "" || strings.ContainsAny(name, "<>\x00\r\n") {
		return start
	}
	rest, ok = strings.CutPrefix(strings.TrimLeft(rest, " \t\r\n"), "<path>")
	if !ok {
		return start
	}
	filePath, _, ok := strings.Cut(rest, "</path>")
	if !ok || !validUserFile("SKILL.md", filePath) {
		return start
	}
	return completeUserTagEnd(text, lines, start, "skill")
}

func claudeCommandBlockEnd(text string, lines []userMarkdownLine, start int) int {
	if end := claudeCommandEnvelopeEnd(text, lines, start); end > start {
		return end
	}
	if strings.HasPrefix(text[start:], localCommandCaveat) {
		next := start + len(localCommandCaveat)
		next += len(text[next:]) - len(strings.TrimLeft(text[next:], " \t\r\n"))
		if userMarkdownOutside(text, lines, next) && (strings.HasPrefix(text[next:], "<command-") || strings.HasPrefix(text[next:], "<local-command-")) {
			if end := nativeUserBlockEnd(text, lines, next); end > next {
				return end
			}
		}
	}
	return start
}

func endsAtBlockBoundary(text string, texts []string, idx, blockStart, end int) bool {
	at := blockStart
	for i := idx; i < len(texts); i++ {
		blockEnd := at + len(texts[i])
		if end <= blockEnd {
			return strings.TrimSpace(text[end:blockEnd]) == ""
		}
		at = blockEnd + 1
	}
	return true
}

// Claude CLI writes local command envelopes from an indented template literal,
// placing <command-message> and <command-args> on indented continuation lines
// after <command-name>. Parse the complete envelope before Markdown indentation
// rules treat those continuation lines as an indented code block.
func claudeCommandEnvelopeEnd(text string, lines []userMarkdownLine, start int) int {
	if !strings.HasPrefix(text[start:], "<command-") {
		return start
	}
	pos := start
	var seenName, seenMessage, seenArgs bool
	end := start
	for !(seenName && seenMessage && seenArgs) {
		matched := ""
		for _, name := range []string{"command-name", "command-message", "command-args"} {
			switch name {
			case "command-name":
				if seenName {
					continue
				}
			case "command-message":
				if seenMessage {
					continue
				}
			case "command-args":
				if seenArgs || (!seenName && !seenMessage) {
					continue
				}
			}
			openEnd, empty := userTagOpeningEnd(text, pos, name)
			if openEnd == pos {
				continue
			}
			var tagEnd int
			if name != "command-args" {
				if empty {
					return start
				}
				closeTag := "</" + name + ">"
				closeIdx := strings.Index(text[openEnd:], closeTag)
				if closeIdx < 0 {
					return start
				}
				value := text[openEnd : openEnd+closeIdx]
				if strings.TrimSpace(value) == "" || strings.ContainsAny(value, "<>`\x00\r\n") {
					return start
				}
				tagEnd = openEnd + closeIdx + len(closeTag)
			} else {
				tagEnd = completeEnvelopeTagEnd(text, lines, pos, name)
				if tagEnd == pos {
					if seenName && seenMessage {
						return end
					}
					return start
				}
			}
			switch name {
			case "command-name":
				seenName = true
			case "command-message":
				seenMessage = true
			case "command-args":
				seenArgs = true
			}
			end = tagEnd
			matched = name
			break
		}
		if matched == "" {
			break
		}
		next, ok := skipSingleLineGap(text, end)
		if !ok {
			break
		}
		pos = next
	}
	if !seenName || !seenMessage {
		return start
	}
	// Consume any local command output tags that immediately continue the same
	// envelope without a blank line, even if indented like the envelope body.
	for {
		next, ok := skipSingleLineGap(text, end)
		if !ok {
			break
		}
		consumed := false
		for _, name := range []string{"local-command-stdout", "local-command-stderr"} {
			if openEnd, _ := userTagOpeningEnd(text, next, name); openEnd == next {
				continue
			}
			tagEnd := completeEnvelopeTagEnd(text, lines, next, name)
			if tagEnd == next {
				return end
			}
			end = tagEnd
			consumed = true
			break
		}
		if !consumed {
			break
		}
	}
	return end
}

func completeEnvelopeTagEnd(text string, lines []userMarkdownLine, start int, tag string) int {
	if userMarkdownOutside(text, lines, start) {
		return completeUserTagEnd(text, lines, start, tag)
	}
	return completeIndentedEnvelopeTagEnd(text, start, tag)
}

func completeIndentedEnvelopeTagEnd(text string, start int, tag string) int {
	openEnd, empty := userTagOpeningEnd(text, start, tag)
	if openEnd == start || empty {
		return openEnd
	}
	closeTag := "</" + tag + ">"
	depth := 1
	var fence byte
	fenceSize, inline := 0, 0
	at := openEnd
	firstLine := true
	for at < len(text) {
		lineEnd := strings.IndexByte(text[at:], '\n')
		nextLine := len(text)
		if lineEnd < 0 {
			lineEnd = len(text)
		} else {
			lineEnd += at
			nextLine = lineEnd + 1
		}
		line := strings.TrimSuffix(text[at:lineEnd], "\r")
		skip := false
		if !firstLine {
			trimmed := strings.TrimLeft(line, " ")
			indent := len(line) - len(trimmed)
			if fence != 0 {
				skip = true
				run := len(trimmed) - len(strings.TrimLeft(trimmed, string(fence)))
				if indent <= 3 && run >= fenceSize && strings.Trim(trimmed[run:], " \t") == "" {
					fence, fenceSize = 0, 0
				}
			} else if strings.HasPrefix(trimmed, ">") {
				skip = true
			} else if inline == 0 && indent <= 3 && (strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~")) {
				fence = trimmed[0]
				fenceSize = len(trimmed) - len(strings.TrimLeft(trimmed, string(fence)))
				skip = true
			}
		}
		firstLine = false
		if !skip {
			for i := 0; i < len(line); {
				ch := line[i]
				if ch == '\\' && inline == 0 && i+1 < len(line) {
					i += 2
					continue
				}
				if ch == '`' {
					n := 1
					for i+n < len(line) && line[i+n] == '`' {
						n++
					}
					if inline == 0 {
						inline = n
					} else if inline == n {
						inline = 0
					}
					i += n
					continue
				}
				if ch == '<' && inline == 0 {
					pos := at + i
					if strings.HasPrefix(text[pos:], closeTag) {
						depth--
						if depth == 0 {
							return pos + len(closeTag)
						}
						i += len(closeTag)
						continue
					}
					if end, selfClosing := userTagOpeningEnd(text, pos, tag); end > pos {
						if !selfClosing {
							depth++
						}
						if end <= at+len(line) {
							i = end - at
							continue
						}
						at = end
						nextLine = end
						firstLine = true
						break
					}
				}
				i++
			}
		}
		at = nextLine
	}
	return start
}

func skipSingleLineGap(text string, pos int) (int, bool) {
	newline := false
	for pos < len(text) {
		switch text[pos] {
		case ' ', '\t':
			pos++
		case '\r':
			if newline {
				return pos, false
			}
			newline = true
			if pos+1 < len(text) && text[pos+1] == '\n' {
				pos += 2
			} else {
				pos++
			}
		case '\n':
			if newline {
				return pos, false
			}
			newline = true
			pos++
		default:
			return pos, true
		}
	}
	return pos, true
}

func userInterruptionEnd(text string) int {
	for _, notice := range []string{"[Request interrupted by user]", "[Request interrupted by user for tool use]"} {
		if strings.HasPrefix(text, notice) && (len(text) == len(notice) || text[len(notice)] == '\n' || text[len(notice)] == '\r') {
			return len(notice)
		}
	}
	return 0
}

func validIDETag(tag string) bool {
	for _, ch := range tag {
		if ch != '_' && (ch < 'a' || ch > 'z') {
			return false
		}
	}
	return len(tag) > len("ide_")
}

func completeUserTagEnd(text string, lines []userMarkdownLine, start int, tag string) int {
	openEnd, empty := userTagOpeningEnd(text, start, tag)
	if openEnd == start || empty {
		return openEnd
	}
	close := "</" + tag + ">"
	depth := 1
	for at := openEnd; at < len(text); {
		index := strings.IndexByte(text[at:], '<')
		if index < 0 {
			break
		}
		at += index
		if userMarkdownOutside(text, lines, at) {
			if strings.HasPrefix(text[at:], close) {
				depth--
				if depth == 0 {
					return at + len(close)
				}
			} else if end, empty := userTagOpeningEnd(text, at, tag); end > at {
				if !empty {
					depth++
				}
				at = end
				continue
			}
		}
		at++
	}
	return start
}

// Parse only complete, quoted attributes, not arbitrary angle-bracket text.
func userTagOpeningEnd(text string, start int, tag string) (int, bool) {
	open := "<" + tag
	if !strings.HasPrefix(text[start:], open) {
		return start, false
	}
	at := start + len(open)
	for at < len(text) {
		if text[at] == '>' {
			return at + 1, false
		}
		if strings.HasPrefix(text[at:], "/>") {
			return at + 2, true
		}
		if !strings.ContainsRune(" \t\r\n", rune(text[at])) {
			return start, false
		}
		for at < len(text) && strings.ContainsRune(" \t\r\n", rune(text[at])) {
			at++
		}
		if at == len(text) {
			break
		}
		if text[at] == '>' || strings.HasPrefix(text[at:], "/>") {
			continue
		}
		name := at
		for at < len(text) && (text[at] >= 'a' && text[at] <= 'z' || text[at] >= 'A' && text[at] <= 'Z' || text[at] >= '0' && text[at] <= '9' || strings.ContainsRune("_:-", rune(text[at]))) {
			at++
		}
		if at == name {
			break
		}
		for at < len(text) && strings.ContainsRune(" \t\r\n", rune(text[at])) {
			at++
		}
		if at == len(text) || text[at] != '=' {
			break
		}
		at++
		for at < len(text) && strings.ContainsRune(" \t\r\n", rune(text[at])) {
			at++
		}
		if at == len(text) || text[at] != '"' && text[at] != '\'' {
			break
		}
		quote := text[at]
		at++
		end := strings.IndexByte(text[at:], quote)
		if end < 0 {
			break
		}
		at += end + 1
	}
	return start, false
}

var imageLabel = regexp.MustCompile(`^<image(?:[ \t]+[^<>]+)?>$|^</image>$`)

func stripImageLabels(text string) string {
	var out strings.Builder
	start := 0
	for _, line := range userMarkdownLines(text) {
		if line.plain && line.inline == 0 && imageLabel.MatchString(text[line.start:line.end]) {
			out.WriteString(text[start:line.start])
			start = line.next
		}
	}
	if start == 0 {
		return text
	}
	out.WriteString(text[start:])
	return out.String()
}

// Keep Markdown examples opaque without reformatting the user's text. Offsets
// let block delimiters on the same line work as well as multiline wrappers.
type userMarkdownLine struct {
	start, end, next int
	plain            bool
	inline           int
}

func userMarkdownLines(text string) []userMarkdownLine {
	var lines []userMarkdownLine
	var fence byte
	fenceSize, inline := 0, 0
	for start := 0; start < len(text); {
		end := strings.IndexByte(text[start:], '\n')
		next := len(text)
		if end < 0 {
			end = len(text)
		} else {
			end += start
			next = end + 1
		}
		line := strings.TrimSuffix(text[start:end], "\r")
		trimmed := strings.TrimLeft(line, " ")
		indent := len(line) - len(trimmed)
		entry := userMarkdownLine{start: start, end: start + len(line), next: next, plain: true, inline: inline}
		if fence != 0 {
			entry.plain = false
			run := len(trimmed) - len(strings.TrimLeft(trimmed, string(fence)))
			if indent <= 3 && run >= fenceSize && strings.Trim(trimmed[run:], " \t") == "" {
				fence, fenceSize = 0, 0
			}
		} else if indent >= 4 || strings.HasPrefix(trimmed, ">") || strings.HasPrefix(trimmed, "\t") {
			entry.plain = false
		} else if inline == 0 && (strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~")) {
			fence = trimmed[0]
			fenceSize = len(trimmed) - len(strings.TrimLeft(trimmed, string(fence)))
			entry.plain = false
		} else {
			inline = userInlineState(line, inline)
		}
		lines = append(lines, entry)
		start = next
	}
	return lines
}

func userInlineState(text string, inline int) int {
	for i := 0; i < len(text); i++ {
		if text[i] == '\\' && inline == 0 && i+1 < len(text) {
			i++
		} else if text[i] == '`' {
			n := 1
			for i+1 < len(text) && text[i+1] == '`' {
				n++
				i++
			}
			if inline == 0 {
				inline = n
			} else if inline == n {
				inline = 0
			}
		}
	}
	return inline
}

func userMarkdownOutside(text string, lines []userMarkdownLine, at int) bool {
	i := sort.Search(len(lines), func(i int) bool { return lines[i].next > at })
	return i < len(lines) && lines[i].plain && userInlineState(text[lines[i].start:at], lines[i].inline) == 0
}

func userContentTexts(content any) ([]string, bool) {
	if text, ok := content.(string); ok {
		return []string{text}, false
	}
	blocks, _ := content.([]any)
	var texts []string
	images := false
	for _, raw := range blocks {
		block, _ := raw.(map[string]any)
		switch stringValue(block["type"]) {
		case "text", "input_text":
			if text := stringValue(block["text"]); text != "" {
				texts = append(texts, text)
			}
		case "image", "input_image":
			images = true
		}
	}
	return texts, images
}

func projectUserParts(parts []chatmodel.Part) []chatmodel.Part {
	var texts []string
	images := false
	for _, part := range parts {
		if part.Role == "user" {
			if part.Kind == "text" {
				texts = append(texts, part.Text)
			}
			images = images || part.Kind == "image"
		}
	}
	text := strings.Join(texts, "\n")
	clean := cleanUserTextBlocks(texts, images)
	if clean.Text == text {
		return parts
	}
	out := make([]chatmodel.Part, 0, len(parts))
	emitted := false
	for _, part := range parts {
		if part.Role == "user" && part.Kind == "text" {
			if !emitted && clean.Text != "" {
				part.Text = clean.Text
				out = append(out, part)
			}
			emitted = true
		} else {
			out = append(out, part)
		}
	}
	// Keep native attachment identities out of the user prose, while retaining
	// file cards after the process-local upload list has gone away.
	for _, file := range clean.Files {
		ext := strings.ToLower(path.Ext(file.Name))
		paired := false
		for _, part := range out {
			if part.Role == "user" && part.Kind == "image" && part.FilePath == file.FilePath {
				paired = true
				break
			}
		}
		if !paired && images && (ext == ".png" || ext == ".jpg" || ext == ".jpeg" || ext == ".gif" || ext == ".webp") {
			for i := range out {
				if out[i].Role == "user" && out[i].Kind == "image" && out[i].Name == "" && out[i].ImageURL != "" {
					out[i].Name = file.Name
					out[i].FilePath = file.FilePath
					paired = true
					break
				}
			}
		}
		if !paired {
			out = append(out, file)
		}
	}
	return out
}
