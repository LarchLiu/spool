package agent

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"strconv"
	"strings"

	"spool/internal/library"
	chatmodel "spool/internal/model"
)

// RedactACPText 复用运行时的文本脱敏，不通过 JSON 往返处理纯字符串。
func RedactACPText(text string, resources library.Runtime) string {
	return cleanACPVisible(text, protectedACPValues(ACPProfile{Env: os.Environ()}, MCPServer{}, resources))
}

// RedactACPHistoryJSON 复用运行时的结构化脱敏，不发布原始历史中的已知凭据。
func RedactACPHistoryJSON(body string, resources library.Runtime) string {
	return cleanACPJSON([]byte(body), protectedACPValues(ACPProfile{Env: os.Environ()}, MCPServer{}, resources))
}

// rawInput/rawOutput 和审批详情中的 JSON 转义不能绕过凭据匹配。
func (t *acpTurn) cleanJSON(raw json.RawMessage) string {
	return cleanACPJSON(raw, t.protected)
}

func cleanACPJSON(raw json.RawMessage, protected []string) string {
	cleanText := func(value string) string { return cleanACPVisible(value, protected) }
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return "[Invalid ACP JSON]"
	}
	var clean func(any) any
	clean = func(value any) any {
		switch value := value.(type) {
		case string:
			return cleanText(value)
		case json.Number:
			// 命中凭据的数值改为安全字符串；其余数值保留原始表示和精度。
			if cleaned := cleanText(value.String()); cleaned != value.String() {
				return cleaned
			}
		case []any:
			for i := range value {
				value[i] = clean(value[i])
			}
		case map[string]any:
			result := make(map[string]any, len(value))
			for key, item := range value {
				result[cleanText(key)] = clean(item)
			}
			return result
		}
		return value
	}
	body, err := json.Marshal(clean(value))
	if err != nil {
		return "[Invalid ACP JSON]"
	}
	return string(body)
}

// 只保留仍可能成为凭据的后缀，普通文字不等待下一个 chunk。
// 分段或回合结束时遮蔽残留前缀，不能把它作为原始 delta 发布。
type acpTextStream struct {
	part      chatmodel.Part
	messageID string
	pending   string
}

func (s *acpTextStream) redact(text string, protected []string) string {
	text = s.pending + text
	s.pending = ""
	if len(protected) == 0 {
		return text
	}
	var output strings.Builder
	for len(text) != 0 {
		// 完整短凭据可能仍是更长凭据的前缀，先等待以免泄露后缀。
		for _, secret := range protected {
			if len(secret) > len(text) && strings.HasPrefix(secret, text) {
				s.pending = text
				return output.String()
			}
		}
		matched := false
		for _, secret := range protected {
			if strings.HasPrefix(text, secret) {
				output.WriteString("[redacted]")
				text = text[len(secret):]
				matched = true
				break
			}
		}
		if matched {
			continue
		}
		output.WriteByte(text[0])
		text = text[1:]
	}
	return output.String()
}

// 每段诊断独立脱敏，避免拼接 stderr 后把被截断的凭据前缀当作普通文本。
func redactACPDiagnostic(text string, protected []string) string {
	stream := acpTextStream{}
	cleaned := stream.redact(text, protected)
	if stream.pending != "" {
		cleaned += "[redacted]"
	}
	return cleaned
}

// 以下方法与 update/preparePermission 一样由 turn.mu 保护。
func (t *acpTurn) streamText(kind, messageID, text string) error {
	stream := t.textStream
	if stream == nil || stream.part.Kind != kind || stream.messageID != messageID {
		if err := t.flushText(); err != nil {
			return err
		}
		nativeID := "message:" + messageID
		if messageID == "" {
			t.textSequence++
			nativeID = "segment:" + strconv.FormatUint(t.textSequence, 10)
		}
		stream = &acpTextStream{part: acpTextPart(t.id(kind, nativeID), "assistant", kind, t.result.Model), messageID: messageID}
		t.textStream = stream
	}
	return t.emitText(stream, stream.redact(text, t.protected))
}

// 调用方持 turn.mu；新匿名 Part 继承同 session 的未决脱敏前缀，不 flush／丢弃它。
func (t *acpTurn) beginAnonymousPart(previous *acpTextStream) {
	t.textSequence++
	part := previous.part
	part.ID = t.id(part.Kind, "segment:"+strconv.FormatUint(t.textSequence, 10))
	part.Model = t.result.Model
	t.textStream = &acpTextStream{part: part, pending: previous.pending}
}

func (t *acpTurn) emitText(stream *acpTextStream, text string) error {
	if text == "" {
		return nil
	}
	part := stream.part
	part.Text = text
	found := false
	for i := range t.result.Parts {
		if t.result.Parts[i].ID == part.ID && t.result.Parts[i].Kind == part.Kind {
			t.result.Parts[i].Text += text
			found = true
			break
		}
	}
	if !found {
		if len(t.result.Parts) >= 4096 {
			return errors.New("too many ACP transcript parts")
		}
		t.result.Parts = append(t.result.Parts, part)
	}
	event := AgentEvent{Type: "part", Part: &part}
	if part.Kind == "text" {
		t.result.Text += text
		event.Type, event.Text = "delta", text
	}
	return t.emit(event)
}

func (t *acpTurn) flushText() error {
	stream := t.textStream
	t.textStream = nil
	if stream == nil || stream.pending == "" {
		return nil
	}
	stream.pending = ""
	return t.emitText(stream, "[redacted]")
}
