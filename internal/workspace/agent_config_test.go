package workspace

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	chatmodel "spool/internal/model"
)

func TestAgentConfigReconciliationPreservesValidSavedAndExplicitEmpty(t *testing.T) {
	for _, test := range []struct {
		name      string
		requested chatmodel.AgentConfigSettings
		want      string
	}{
		{name: "普通回合只清理失效覆盖", want: `{"fast":false}`},
		{name: "Prepare保存明确新选择", requested: chatmodel.AgentConfigSettings{"fast": json.RawMessage(`true`)}, want: `{"fast":true}`},
		{name: "显式空对象取消全部已保存覆盖", requested: chatmodel.AgentConfigSettings{}, want: `{}`},
	} {
		t.Run(test.name, func(t *testing.T) {
			s := testStore(t)
			chat := acpStoreChat(t, s)
			initial := chatmodel.AgentConfigSettings{"gone": json.RawMessage(`"old"`), "fast": json.RawMessage(`false`)}
			if err := s.saveAgentConfigChoices(chat.ID, initial); err != nil {
				t.Fatal(err)
			}
			before, err := s.agentConfigChoices(chat.ID)
			if err != nil {
				t.Fatal(err)
			}
			if err := s.reconcileAgentConfigChoices(t.Context(), chat.ID, before, test.requested, []string{"gone"}); err != nil {
				t.Fatal(err)
			}
			actual, err := s.agentConfigChoices(chat.ID)
			body, marshalErr := json.Marshal(actual)
			if err != nil || marshalErr != nil || string(body) != test.want {
				t.Fatalf("settings=%s want=%s err=%v", body, test.want, err)
			}
		})
	}
}

func TestAgentConfigReconciliationCannotOverwriteNewerChoices(t *testing.T) {
	s := testStore(t)
	chat := acpStoreChat(t, s)
	before := chatmodel.AgentConfigSettings{"fast": json.RawMessage(`false`), "gone": json.RawMessage(`"old"`)}
	if err := s.saveAgentConfigChoices(chat.ID, before); err != nil {
		t.Fatal(err)
	}
	newer := chatmodel.AgentConfigSettings{"fast": json.RawMessage(`true`), "gone": json.RawMessage(`"new"`)}
	if err := s.saveAgentConfigChoices(chat.ID, newer); err != nil {
		t.Fatal(err)
	}
	if err := s.reconcileAgentConfigChoices(t.Context(), chat.ID, before, nil, []string{"gone"}); err == nil || !strings.Contains(err.Error(), "changed during preparation") {
		t.Fatal("旧快照覆盖了较新选择", err)
	}
	actual, err := s.agentConfigChoices(chat.ID)
	body, _ := json.Marshal(actual)
	if err != nil || string(body) != `{"fast":true,"gone":"new"}` {
		t.Fatal(string(body), err)
	}
}

func TestAgentConfigReconciliationStorageFailureAndCancellationAreAtomic(t *testing.T) {
	for _, cancel := range []bool{false, true} {
		t.Run(map[bool]string{false: "落库失败", true: "取消"}[cancel], func(t *testing.T) {
			s := testStore(t)
			chat := acpStoreChat(t, s)
			before := chatmodel.AgentConfigSettings{"gone": json.RawMessage(`false`)}
			if err := s.saveAgentConfigChoices(chat.ID, before); err != nil {
				t.Fatal(err)
			}
			ctx, stop := context.WithCancel(t.Context())
			defer stop()
			if cancel {
				stop()
			} else if _, err := s.db.Exec(`CREATE TRIGGER reject_agent_config BEFORE INSERT ON agent_chat_config BEGIN SELECT RAISE(ABORT,'fixture configuration failure'); END`); err != nil {
				t.Fatal(err)
			}
			if err := s.reconcileAgentConfigChoices(ctx, chat.ID, before, nil, []string{"gone"}); err == nil {
				t.Fatal("失败仍提交了协调结果")
			}
			actual, err := s.agentConfigChoices(chat.ID)
			if err != nil || string(actual["gone"]) != `false` {
				t.Fatal(actual, err)
			}
		})
	}
}

func TestACPConfigReconcilerRechecksSourceBeforeSaving(t *testing.T) {
	s := testStore(t)
	chat := acpStoreChat(t, s)
	a := NewApp(s, &publicACPRunner{}, "", "")
	t.Cleanup(func() { _ = a.Close() })
	cookie, _ := loginRequest(t, a, "acp-owner")
	identity, err := s.authenticate(cookie.Value)
	if err != nil {
		t.Fatal(err)
	}
	before := chatmodel.AgentConfigSettings{"gone": json.RawMessage(`false`)}
	if err := s.saveAgentConfigChoices(chat.ID, before); err != nil {
		t.Fatal(err)
	}
	identity.TokenHash = "expired-source"
	if err := a.acpConfigReconciler(identity, chat, before, nil)(t.Context(), []string{"gone"}); err == nil {
		t.Fatal("失效登录来源仍可保存配置")
	}
	actual, err := s.agentConfigChoices(chat.ID)
	if err != nil || string(actual["gone"]) != `false` {
		t.Fatal(actual, err)
	}
}
