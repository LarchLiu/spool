package agent

import (
	"encoding/json"
	"testing"

	"spool/sdk/acp"
)

func TestACPProjectionMarksUnavailableOutputStructurally(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name, content string
		incomplete    bool
	}{
		{"text", `{"type":"content","content":{"type":"text","text":"PASS"}}`, false},
		{"terminal", `{"type":"terminal","terminalId":"owned-terminal"}`, true},
		{"image", `{"type":"content","content":{"type":"image","data":"data","mimeType":"image/png"}}`, true},
		{"unknown", `{"type":"unsupported"}`, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			var call acp.ToolCall
			if err := json.Unmarshal([]byte(`{"toolCallId":"tool","status":"completed","content":[`+test.content+`]}`), &call); err != nil {
				t.Fatal(err)
			}
			parts, err := projectACPTool(call, "tool", "", nil)
			if err != nil || len(parts) != 2 || parts[1].Kind != "tool_result" || parts[1].Native == nil || parts[1].Native.OutputIncomplete != test.incomplete {
				t.Fatalf("output completeness was not preserved as a structured fact: %+v (%v)", parts, err)
			}
		})
	}
}
