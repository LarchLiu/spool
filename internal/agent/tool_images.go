package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"io"

	chatmodel "spool/internal/model"
)

// ReadCodexToolImages recovers pixels omitted by app-server's imageView item.
// Only the requested call's output is decoded; other bodies are not unmarshalled.
func ReadCodexToolImages(ctx context.Context, path, turnID, callID string) ([]string, error) {
	file, err := openResolvedTranscript(chatmodel.BackendCodex, path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	return file.ReadCodexToolImages(ctx, turnID, callID)
}

func (t *SessionTranscript) ReadCodexToolImages(ctx context.Context, turnID, callID string) ([]string, error) {
	needle, _ := json.Marshal(callID)
	currentTurn := ""
	var images []string
	var outputErr error
	// A single image is bounded by the same 16 MiB decoded budget as the
	// image endpoint. Leave room for its base64 and record metadata.
	const maxRecordBytes = 32 << 20
	err := t.WithDecodedRecords(ctx, func(input io.Reader) error {
		return visitDecodedRecords(input, maxRecordBytes, func(line []byte, _ int64, _ bool) bool {
			if !(currentTurn == turnID && bytes.Contains(line, needle)) && !codexMetadataCandidate(line) {
				return false
			}
			var record struct {
				Type    string `json:"type"`
				Payload struct {
					Type   string          `json:"type"`
					TurnID string          `json:"turn_id"`
					CallID string          `json:"call_id"`
					Output json.RawMessage `json:"output"`
				} `json:"payload"`
			}
			if json.Unmarshal(line, &record) != nil {
				return false
			}
			payload := record.Payload
			if payload.TurnID != "" && (record.Type == "turn_context" || record.Type == "event_msg" && payload.Type == "task_started") {
				currentTurn = payload.TurnID
			}
			if currentTurn != turnID || record.Type != "response_item" || payload.CallID != callID || payload.Type != "function_call_output" && payload.Type != "custom_tool_call_output" {
				return false
			}
			var output any
			outputErr = json.Unmarshal(payload.Output, &output)
			if outputErr == nil {
				images = codexToolImages(output)
			}
			return true
		})
	})
	if err != nil {
		return nil, err
	}
	return images, outputErr
}
