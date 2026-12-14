package agent

import (
	"encoding/binary"
	"errors"
	"strings"
	"unicode/utf8"
)

// 字段号对齐 agy gemini_coder.Step 子集；未知字段按 protobuf wire type 跳过。
// 不对原始 payload 做递归字符串搜索，避免将凭据和内部元信息当作正文。
type antigravityProtoField struct {
	wire   int
	number uint64
	bytes  []byte
}
type antigravityProto map[int][]antigravityProtoField

func antigravityDecodeProto(data []byte) (antigravityProto, error) {
	fields := make(antigravityProto)
	count := 0
	for len(data) != 0 {
		count++
		if count > 65536 {
			return nil, errors.New("too many protobuf fields")
		}
		tag, n := binary.Uvarint(data)
		if n <= 0 || tag>>3 == 0 || tag>>3 > 536870911 {
			return nil, errors.New("invalid protobuf tag")
		}
		data = data[n:]
		field := antigravityProtoField{wire: int(tag & 7)}
		switch field.wire {
		case 0:
			value, n := binary.Uvarint(data)
			if n <= 0 {
				return nil, errors.New("invalid protobuf integer")
			}
			field.number, data = value, data[n:]
		case 1:
			if len(data) < 8 {
				return nil, errors.New("short protobuf fixed64")
			}
			data = data[8:]
		case 2:
			size, n := binary.Uvarint(data)
			if n <= 0 || size > uint64(len(data)-n) {
				return nil, errors.New("invalid protobuf length")
			}
			data = data[n:]
			field.bytes, data = data[:int(size)], data[int(size):]
		case 5:
			if len(data) < 4 {
				return nil, errors.New("short protobuf fixed32")
			}
			data = data[4:]
		default:
			return nil, errors.New("unsupported protobuf group")
		}
		fields[int(tag>>3)] = append(fields[int(tag>>3)], field)
	}
	return fields, nil
}

func (p antigravityProto) integer(tag int) uint64 {
	for i := len(p[tag]) - 1; i >= 0; i-- {
		if p[tag][i].wire == 0 {
			return p[tag][i].number
		}
	}
	return 0
}

func (p antigravityProto) strings(tag int) ([]string, error) {
	values := make([]string, 0, len(p[tag]))
	for _, field := range p[tag] {
		if field.wire != 2 || !utf8.Valid(field.bytes) {
			return nil, errors.New("invalid protobuf string")
		}
		values = append(values, string(field.bytes))
	}
	return values, nil
}

func (p antigravityProto) text(tag int) (string, error) {
	values, err := p.strings(tag)
	if err != nil || len(values) == 0 {
		return "", err
	}
	return values[len(values)-1], nil
}

// protobuf 的 singular message 合并重复字段，不只保留最后一个片段。
func (p antigravityProto) message(tag int) (antigravityProto, error) {
	fields := p[tag]
	if len(fields) == 0 {
		return nil, nil
	}
	if len(fields) == 1 {
		if fields[0].wire != 2 {
			return nil, errors.New("invalid protobuf message")
		}
		return antigravityDecodeProto(fields[0].bytes)
	}
	var joined []byte
	for _, field := range fields {
		if field.wire != 2 {
			return nil, errors.New("invalid protobuf message")
		}
		joined = append(joined, field.bytes...)
	}
	return antigravityDecodeProto(joined)
}

func (p antigravityProto) messages(tag int) ([]antigravityProto, error) {
	fields := p[tag]
	values := make([]antigravityProto, 0, len(fields))
	for _, field := range fields {
		if field.wire != 2 {
			return nil, errors.New("invalid protobuf message")
		}
		item, err := antigravityDecodeProto(field.bytes)
		if err != nil {
			return nil, err
		}
		values = append(values, item)
	}
	return values, nil
}

type antigravityChild struct{ ID, Summary, AgentType string }

type antigravityMedia struct {
	MIMEType string
	Data     []byte
	Skipped  bool
}

type antigravityCall struct{ id, name, input string }
type antigravityStep struct {
	status                                               int
	started, finished                                    int64
	user, reply, thinking, errorText                     string
	userPresent                                          bool
	media                                                []antigravityMedia
	call                                                 *antigravityCall
	announced                                            []antigravityCall
	toolName, toolInput, toolOutput, toolPath, toolQuery string
	exitCode                                             *int
	child                                                *antigravityChild
	unknown                                              bool
}

func decodeAntigravityUserMedia(fields []antigravityProtoField) ([]antigravityMedia, bool) {
	if len(fields) == 0 {
		return nil, false
	}
	media := make([]antigravityMedia, 0, len(fields))
	total := 0
	unknown := false
	for _, field := range fields {
		if field.wire != 2 || len(field.bytes) == 0 {
			unknown = true
			media = append(media, antigravityMedia{Skipped: true})
			continue
		}
		item, err := antigravityDecodeProto(field.bytes)
		if err != nil {
			unknown = true
			media = append(media, antigravityMedia{Skipped: true})
			continue
		}
		mimeType, err := item.text(1)
		if err != nil {
			unknown = true
			media = append(media, antigravityMedia{Skipped: true})
			continue
		}
		var data []byte
		dataValid := true
		for _, chunk := range item[2] {
			if chunk.wire != 2 {
				dataValid = false
				break
			}
			data = chunk.bytes
		}
		if !dataValid || len(data) == 0 || len(data) > acpMaxAttachmentBytes || total+len(data) > acpMaxTotalAttachmentBytes {
			unknown = true
			media = append(media, antigravityMedia{Skipped: true})
			continue
		}
		normalizedMIME, err := validateSafeImageBytes(mimeType, data)
		if err != nil {
			unknown = true
			media = append(media, antigravityMedia{Skipped: true})
			continue
		}
		total += len(data)
		media = append(media, antigravityMedia{MIMEType: normalizedMIME, Data: append([]byte(nil), data...)})
	}
	return media, unknown
}

func decodeAntigravityCall(p antigravityProto) (antigravityCall, error) {
	var call antigravityCall
	var err error
	if call.id, err = p.text(1); err != nil {
		return call, err
	}
	if call.name, err = p.text(2); err != nil {
		return call, err
	}
	if call.input, err = p.text(3); err != nil {
		return call, err
	}
	return call, nil
}

func antigravityTimestamp(p antigravityProto) int64 {
	seconds, nanos := int64(p.integer(1)), int64(p.integer(2))
	if seconds < 0 || seconds > 253402300799 || nanos < 0 || nanos > 999999999 {
		return 0
	}
	return seconds*1000 + nanos/1000000
}

func decodeAntigravityStep(data []byte) (antigravityStep, error) {
	p, err := antigravityDecodeProto(data)
	if err != nil {
		return antigravityStep{}, err
	}
	step := antigravityStep{status: int(p.integer(4))}
	metadata, err := p.message(5)
	if err != nil {
		return step, err
	}
	started, err := metadata.message(1)
	if err != nil {
		return step, err
	}
	finished, err := metadata.message(8)
	if err != nil {
		return step, err
	}
	step.started, step.finished = antigravityTimestamp(started), antigravityTimestamp(finished)
	if len(metadata[4]) != 0 {
		call, err := metadata.message(4)
		if err != nil {
			return step, err
		}
		value, err := decodeAntigravityCall(call)
		if err != nil {
			return step, err
		}
		step.call = &value
	}
	known := false
	if len(p[19]) != 0 {
		known, step.userPresent = true, true
		input, err := p.message(19)
		if err != nil {
			return step, err
		}
		step.user, err = input.text(1)
		if err != nil {
			return step, err
		}
		if step.user == "" {
			step.user, err = input.text(2)
			if err != nil {
				return step, err
			}
		}
		if step.user == "" {
			items, err := input.messages(3)
			if err != nil {
				return step, err
			}
			var texts []string
			for _, item := range items {
				text, err := item.text(1)
				if err != nil {
					return step, err
				}
				texts = append(texts, text)
			}
			step.user = strings.Join(texts, "")
		}
		// 解码 UserInput.media（tag 9）中已校验的安全图片；畸形、非图片或超限媒体保持部分读取标记。
		step.media, step.unknown = decodeAntigravityUserMedia(input[9])
	}
	if len(p[20]) != 0 {
		known = true
		planner, err := p.message(20)
		if err != nil {
			return step, err
		}
		step.reply, err = planner.text(1)
		if err != nil {
			return step, err
		}
		step.thinking, err = planner.text(3)
		if err != nil {
			return step, err
		}
		calls, err := planner.messages(7)
		if err != nil {
			return step, err
		}
		for _, call := range calls {
			value, err := decodeAntigravityCall(call)
			if err != nil {
				return step, err
			}
			step.announced = append(step.announced, value)
		}
	}
	for _, tag := range []int{13, 14, 15, 23, 28, 40, 42, 47, 98, 116, 140, 148, 154} {
		if len(p[tag]) == 0 {
			continue
		}
		known = true
		tool, err := p.message(tag)
		if err != nil {
			return step, err
		}
		if err := decodeAntigravityTool(&step, tag, tool); err != nil {
			return step, err
		}
	}
	if len(p[30]) != 0 {
		known = true
		step.toolName, step.toolOutput = "compact", "Context compacted"
	}
	if len(p[31]) != 0 {
		failure, err := p.message(31)
		if err != nil {
			return step, err
		}
		step.errorText, err = antigravityErrorText(failure)
		if err != nil {
			return step, err
		}
		known = true
	}
	if len(p[24]) != 0 {
		failure, err := p.message(24)
		if err != nil {
			return step, err
		}
		details, err := failure.message(3)
		if err != nil {
			return step, err
		}
		step.errorText, err = antigravityErrorText(details)
		if err != nil {
			return step, err
		}
		known = true
	}
	if len(p[114]) != 0 {
		known = true
		message, err := p.message(114)
		if err != nil {
			return step, err
		}
		kind, err := message.text(3)
		if err != nil {
			return step, err
		}
		display, err := message.message(2)
		if err != nil {
			return step, err
		}
		body, err := display.message(10)
		if err != nil {
			return step, err
		}
		step.toolOutput, err = body.text(1)
		if err != nil {
			return step, err
		}
		step.toolName = kind
	}
	if !known {
		// 单纯状态／metadata 更新没有正文，不算坏记录；未知 oneof body 则不可静默忽略。
		for tag, fields := range p {
			if tag > 5 && len(fields) != 0 {
				step.unknown = true
			}
		}
	}
	return step, nil
}

func antigravityErrorText(p antigravityProto) (string, error) {
	for _, tag := range []int{1, 2, 3} {
		text, err := p.text(tag)
		if err != nil {
			return "", err
		}
		if text != "" {
			return text, nil
		}
	}
	return "", nil
}

type protoReader struct{ err error }

func (r *protoReader) text(p antigravityProto, tag int) string {
	if r.err != nil {
		return ""
	}
	value, err := p.text(tag)
	r.err = err
	return value
}

func (r *protoReader) msg(p antigravityProto, tag int) antigravityProto {
	if r.err != nil {
		return nil
	}
	value, err := p.message(tag)
	r.err = err
	return value
}

type antigravitySimpleTool struct {
	name                   string
	pathTag, queryTag, out int
}

var antigravitySimpleTools = map[int]antigravitySimpleTool{
	13: {name: "grep_search", queryTag: 1, out: 3},
	14: {name: "view_file", pathTag: 1, out: 4},
	23: {name: "write_to_file", pathTag: 1},
	40: {name: "read_url_content", pathTag: 1, out: 3},
	42: {name: "search_web", queryTag: 1, out: 5},
	98: {name: "file_change", pathTag: 1, out: 5},
}

func decodeAntigravityTool(step *antigravityStep, tag int, p antigravityProto) error {
	var r protoReader
	if simple, ok := antigravitySimpleTools[tag]; ok {
		step.toolName = simple.name
		if simple.pathTag != 0 {
			step.toolPath = r.text(p, simple.pathTag)
		}
		if simple.queryTag != 0 {
			step.toolQuery = r.text(p, simple.queryTag)
		}
		if simple.out != 0 {
			step.toolOutput = r.text(p, simple.out)
		}
		return r.err
	}
	switch tag {
	case 15:
		step.toolName = "list_directory"
		step.toolPath = r.text(p, 1)
		if r.err != nil {
			return r.err
		}
		children, err := p.strings(2)
		step.toolOutput = strings.Join(children, "\n")
		return err
	case 28:
		step.toolName = "run_command"
		step.toolInput = r.text(p, 23)
		if step.toolInput == "" {
			step.toolInput = r.text(p, 1)
		}
		if len(p[6]) != 0 {
			code := int(int32(p.integer(6)))
			step.exitCode = &code
		}
		combined := r.msg(p, 21)
		step.toolOutput = r.text(combined, 1)
		if step.toolOutput == "" {
			step.toolOutput = r.text(combined, 2)
		}
		if step.toolOutput == "" {
			stdout, stderr := r.text(p, 4), r.text(p, 5)
			step.toolOutput = stdout
			if stderr != "" {
				if step.toolOutput != "" {
					step.toolOutput += "\n"
				}
				step.toolOutput += stderr
			}
		}
	case 47:
		server := r.text(p, 1)
		call := r.msg(p, 2)
		if r.err != nil {
			return r.err
		}
		value, err := decodeAntigravityCall(call)
		if err != nil {
			return err
		}
		step.call = &value
		step.toolName = value.name
		if step.toolName == "" {
			step.toolName = server
		}
		if p.integer(7) != 0 {
			step.status = 6
		}
		step.toolOutput = r.text(p, 3)
	case 116:
		step.toolName = r.text(p, 2)
		var outputs []string
		items, err := p.messages(4)
		if err != nil {
			return err
		}
		for _, any := range items {
			if r.err != nil {
				break
			}
			name := r.text(any, 1)
			if r.err != nil {
				return r.err
			}
			if name[strings.LastIndex(name, "/")+1:] != "antigravity.localharness.ToolResponse" {
				step.unknown = true
				continue
			}
			response, err := any.message(2)
			if err != nil {
				return err
			}
			body, failure := r.text(response, 2), r.text(response, 5)
			if failure != "" {
				step.status = 7
				outputs = append(outputs, failure)
			} else {
				outputs = append(outputs, body)
			}
		}
		step.toolOutput = strings.Join(outputs, "\n")
	case 140:
		result := r.msg(p, 2)
		step.toolOutput = r.text(result, 1)
		render := r.msg(result, 3)
		command := r.msg(r.msg(render, 10), 3)
		if len(command[3]) != 0 {
			code := int(int32(command.integer(3)))
			step.exitCode = &code
		}
		if step.toolOutput == "" {
			step.toolOutput = r.text(command, 4)
		}
		child := r.msg(r.msg(render, 9), 5)
		id := r.text(child, 1)
		if id != "" {
			if !safeAntigravityNativeID(id) {
				step.unknown = true
			} else {
				step.child = &antigravityChild{ID: id, Summary: r.text(child, 2), AgentType: r.text(child, 3)}
			}
		}
		step.toolName = "tool"
	case 148:
		// NativeTask.id is an opaque background-task ID (session/task-N),
		// not a child conversation. The task can accompany a GenericTool;
		// preserve that command's result and use the title only as a fallback.
		title := r.text(p, 7)
		if step.toolName == "" {
			step.toolName, step.toolOutput = "task", title
		}
	case 154:
		step.toolName = "ask_question"
		// 问题表单不伪装成普通工具正文；后续独立交互适配才能完整展示。
		step.unknown = true
	}
	return r.err
}
