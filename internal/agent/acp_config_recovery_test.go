package agent

import (
	"encoding/json"
	"errors"
	"io"
	"slices"
	"testing"
	"time"

	chatmodel "spool/internal/model"
	"spool/sdk/acp"
)

// 复用生产 SDK 的有序响应和 Registry，peer 仅返回协议配置快照。
func configRecoveryPeer(t *testing.T, p *acpProcess, respond func(string) any) <-chan string {
	t.Helper()
	p.client.Capabilities = acp.ClientCapabilities{Session: &acp.ClientSessionCapabilities{ConfigOptions: &acp.ConfigOptionsCapabilities{Boolean: &acp.Capability{}}}}
	cr, pw := io.Pipe()
	pr, cw := io.Pipe()
	p.connection = acp.NewConnection(cr, cw, p.client.NotificationHandler(acp.Handler{Notification: p.notification}), acp.Limits{})
	p.client.Connection = p.connection
	requests := make(chan string, 8)
	done := make(chan struct{})
	go func() {
		defer close(done)
		dec, enc := json.NewDecoder(pr), json.NewEncoder(pw)
		for {
			var message struct {
				ID     json.RawMessage `json:"id"`
				Method string          `json:"method"`
				Params struct {
					ConfigID string `json:"configId"`
				} `json:"params"`
			}
			if dec.Decode(&message) != nil {
				return
			}
			requests <- message.Params.ConfigID
			response := map[string]any{"jsonrpc": "2.0", "id": message.ID}
			value := respond(message.Params.ConfigID)
			if rpc, ok := value.(*acp.RPCError); ok {
				response["error"] = rpc
			} else {
				response["result"] = value
			}
			if enc.Encode(response) != nil {
				return
			}
		}
	}()
	t.Cleanup(func() {
		_ = p.connection.Close()
		_ = pr.Close()
		_ = pw.Close()
		select {
		case <-done:
		case <-time.After(time.Second):
			t.Error("配置 peer 未停止")
		}
	})
	return requests
}

func TestACPInheritedConfigurationUsesSchemaAfterModelChange(t *testing.T) {
	p := stateProcess(t)
	model := acp.ConfigOption{ID: "z-model", Name: "Model", Category: "model", Type: "select", CurrentValue: acp.SelectValue("alpha"), Options: &acp.SelectOptions{Values: []acp.SelectOption{{Value: "alpha", Name: "Alpha"}, {Value: "beta", Name: "Beta"}}}}
	thought := acp.ConfigOption{ID: "a-thought", Name: "Thinking", Category: "thought_level", Type: "select", CurrentValue: acp.SelectValue("low"), Options: &acp.SelectOptions{Values: []acp.SelectOption{{Value: "low", Name: "Low"}}}}
	if err := p.client.Registry.SetConfig("root", []acp.ConfigOption{model, thought}); err != nil {
		t.Fatal(err)
	}
	requests := configRecoveryPeer(t, p, func(id string) any {
		model.CurrentValue = acp.SelectValue("beta")
		thought.Options = &acp.SelectOptions{Values: []acp.SelectOption{{Value: "high", Name: "High"}}}
		if id == "a-thought" {
			thought.CurrentValue = acp.SelectValue("high")
		}
		return acp.SetSessionConfigOptionResult{ConfigOptions: []acp.ConfigOption{model, thought}}
	})
	invalid, err := p.applyRequestConfig(t.Context(), AgentRequest{ConfigDefaults: chatmodel.AgentConfigSettings{"z-model": json.RawMessage(`"beta"`), "a-thought": json.RawMessage(`"high"`)}})
	if err != nil || len(invalid) != 0 {
		t.Fatal("使用初始 schema 误删后续合法设置", invalid, err)
	}
	if first, second := <-requests, <-requests; first != "z-model" || second != "a-thought" {
		t.Fatal("配置顺序错误", first, second)
	}
	if p.state.ConfigOptions[1].CurrentValue.String != "high" {
		t.Fatal("未保留响应后的最新 schema", p.state)
	}
}

func TestACPInheritedConfigurationModelOverridesReconcileSavedDependencies(t *testing.T) {
	for _, initial := range []string{"alpha", "beta"} {
		for _, kind := range []string{"config", "persist", "legacy", "prepare", "legacy-prepare"} {
			legacy, prepare, persist := kind == "legacy" || kind == "legacy-prepare", kind == "prepare" || kind == "legacy-prepare", kind == "persist"
			t.Run(initial+"/"+kind, func(t *testing.T) {
				p := stateProcess(t)
				model := acp.ConfigOption{ID: "z-model", Name: "Model", Category: "model", Type: "select", CurrentValue: acp.SelectValue(initial), Options: &acp.SelectOptions{Values: []acp.SelectOption{{Value: "alpha", Name: "Alpha"}, {Value: "beta", Name: "Beta"}}}}
				level := map[string]string{"alpha": "low", "beta": "high"}[initial]
				thought := acp.ConfigOption{ID: "a-thought", Name: "Thinking", Category: "thought_level", Type: "select", CurrentValue: acp.SelectValue(level), Options: &acp.SelectOptions{Values: []acp.SelectOption{{Value: level, Name: level}}}}
				if err := p.client.Registry.SetConfig("root", []acp.ConfigOption{model, thought}); err != nil {
					t.Fatal(err)
				}
				requests := configRecoveryPeer(t, p, func(string) any {
					model.CurrentValue = acp.SelectValue("beta")
					thought.CurrentValue = acp.SelectValue("high")
					thought.Options = &acp.SelectOptions{Values: []acp.SelectOption{{Value: "high", Name: "High"}}}
					return acp.SetSessionConfigOptionResult{ConfigOptions: []acp.ConfigOption{model, thought}}
				})
				request := AgentRequest{prepareOnly: prepare, PersistConfig: persist, ConfigDefaults: chatmodel.AgentConfigSettings{"z-model": json.RawMessage(`"alpha"`), "a-thought": json.RawMessage(`"low"`), "gone": json.RawMessage(`false`)}}
				if legacy {
					request.Model = "beta"
				} else {
					request.ConfigOptions = chatmodel.AgentConfigSettings{"z-model": json.RawMessage(`"beta"`)}
				}
				invalid, err := p.applyRequestConfig(t.Context(), request)
				var want []string
				if prepare || persist {
					want = []string{"a-thought", "gone"}
				} else if initial == "alpha" {
					want = []string{"gone"}
				}
				if err != nil || !slices.Equal(invalid, want) {
					t.Fatal("模型覆盖对已保存依赖项的协调结果错误", invalid, want, err)
				}
				if len(requests) != map[string]int{"alpha": 1, "beta": 0}[initial] {
					t.Fatal("不兼容的继承项不应应用于新模型", len(requests))
				}
			})
		}
	}
}

func TestACPInheritedConfigurationTemporarySettingPreservesSavedDependencies(t *testing.T) {
	p := stateProcess(t)
	speed := acp.ConfigOption{ID: "a-speed", Name: "Speed", Type: "boolean", CurrentValue: acp.BooleanValue(true)}
	thought := acp.ConfigOption{ID: "z-thought", Name: "Thinking", Type: "select", CurrentValue: acp.SelectValue("low"), Options: &acp.SelectOptions{Values: []acp.SelectOption{{Value: "low", Name: "Low"}}}}
	if err := p.client.Registry.SetConfig("root", []acp.ConfigOption{speed, thought}); err != nil {
		t.Fatal(err)
	}
	requests := configRecoveryPeer(t, p, func(string) any {
		speed.CurrentValue = acp.BooleanValue(false)
		thought.CurrentValue = acp.SelectValue("high")
		thought.Options = &acp.SelectOptions{Values: []acp.SelectOption{{Value: "high", Name: "High"}}}
		return acp.SetSessionConfigOptionResult{ConfigOptions: []acp.ConfigOption{speed, thought}}
	})
	invalid, err := p.applyRequestConfig(t.Context(), AgentRequest{ConfigDefaults: chatmodel.AgentConfigSettings{"a-speed": json.RawMessage(`true`), "z-thought": json.RawMessage(`"low"`)}, ConfigOptions: chatmodel.AgentConfigSettings{"a-speed": json.RawMessage(`false`)}})
	if err != nil || len(invalid) != 0 || len(requests) != 1 {
		t.Fatal("非模型的临时设置删除了有效聊天依赖项", invalid, err, len(requests))
	}
}

func TestACPConfigurationRechecksEarlierChoicesAgainstFinalSchema(t *testing.T) {
	for _, explicit := range []bool{false, true} {
		t.Run(map[bool]string{false: "inherited", true: "explicit"}[explicit], func(t *testing.T) {
			p := stateProcess(t)
			thought := acp.ConfigOption{ID: "a-thought", Name: "Thinking", Type: "select", CurrentValue: acp.SelectValue("low"), Options: &acp.SelectOptions{Values: []acp.SelectOption{{Value: "low", Name: "Low"}}}}
			mode := acp.ConfigOption{ID: "z-mode", Name: "Mode", Type: "select", CurrentValue: acp.SelectValue("default"), Options: &acp.SelectOptions{Values: []acp.SelectOption{{Value: "default", Name: "Default"}, {Value: "review", Name: "Review"}}}}
			if err := p.client.Registry.SetConfig("root", []acp.ConfigOption{thought, mode}); err != nil {
				t.Fatal(err)
			}
			requests := configRecoveryPeer(t, p, func(string) any {
				mode.CurrentValue = acp.SelectValue("review")
				thought.CurrentValue = acp.SelectValue("high")
				thought.Options = &acp.SelectOptions{Values: []acp.SelectOption{{Value: "high", Name: "High"}}}
				return acp.SetSessionConfigOptionResult{ConfigOptions: []acp.ConfigOption{thought, mode}}
			})
			request := AgentRequest{PersistConfig: true, ConfigOptions: chatmodel.AgentConfigSettings{"z-mode": json.RawMessage(`"review"`)}}
			if explicit {
				request.ConfigOptions["a-thought"] = json.RawMessage(`"low"`)
			} else {
				request.ConfigDefaults = chatmodel.AgentConfigSettings{"a-thought": json.RawMessage(`"low"`)}
			}
			invalid, err := p.applyRequestConfig(t.Context(), request)
			if explicit {
				if err == nil {
					t.Fatal("explicit choice invalidated by a later setting was accepted")
				}
			} else if err != nil || !slices.Equal(invalid, []string{"a-thought"}) {
				t.Fatal("invalidated inherited choice was not reconciled", invalid, err)
			}
			if len(requests) != 1 {
				t.Fatal("unexpected configuration requests", len(requests))
			}
		})
	}
}

func TestACPInheritedConfigurationRecognizesCompleteEmptySchema(t *testing.T) {
	p := stateProcess(t)
	if err := p.client.Registry.SetConfig("root", []acp.ConfigOption{}); err != nil {
		t.Fatal(err)
	}
	invalid, err := p.applyRequestConfig(t.Context(), AgentRequest{ConfigDefaults: chatmodel.AgentConfigSettings{"guard": json.RawMessage(`false`)}})
	if err != nil || !slices.Equal(invalid, []string{"guard"}) {
		t.Fatal(invalid, err)
	}
}

func TestACPInheritedConfigurationRPCFailuresAreNotInvalidChoices(t *testing.T) {
	for _, code := range []int{acp.AuthRequired, acp.InvalidParams} {
		t.Run(map[int]string{acp.AuthRequired: "认证失败", acp.InvalidParams: "远端拒绝"}[code], func(t *testing.T) {
			p := stateProcess(t)
			if err := p.client.Registry.SetConfig("root", []acp.ConfigOption{{ID: "guard", Name: "Guard", Type: "boolean", CurrentValue: acp.BooleanValue(true)}}); err != nil {
				t.Fatal(err)
			}
			requests := configRecoveryPeer(t, p, func(string) any { return &acp.RPCError{Code: code, Message: "fixture RPC failure"} })
			invalid, err := p.applyRequestConfig(t.Context(), AgentRequest{ConfigDefaults: chatmodel.AgentConfigSettings{"guard": json.RawMessage(`false`)}})
			var rpc *acp.RPCError
			if !errors.As(err, &rpc) || rpc.Code != code || len(invalid) != 0 || len(requests) != 1 {
				t.Fatal("RPC 错误被误当旧配置失效", invalid, err)
			}
		})
	}
}
