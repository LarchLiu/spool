package agent

import (
	"context"
	"errors"
	"strings"
	"time"

	chatmodel "spool/internal/model"
)

// CodexModelProvider reads the effective project provider without creating a
// thread or sending a model request. It honors the runner's configured binary.
func (r *CLIRunner) CodexModelProvider(ctx context.Context, directory string) (string, error) {
	binary, err := r.Binary(chatmodel.BackendCodex)
	if err != nil {
		return "", err
	}
	directory, err = WorkingDirectory(directory)
	if err != nil {
		return "", err
	}
	request := AgentRequest{Backend: chatmodel.BackendCodex, Binary: binary, WorkingDirectory: directory, ChatID: chatmodel.NewID()}
	chat, err := r.reserve(request)
	if err != nil {
		return "", err
	}
	defer r.release(request.ChatID, chat, false)
	stop := context.AfterFunc(ctx, chat.cancel)
	defer stop()
	if err := r.startReservedProcess(ctx, chat, request); err != nil {
		return "", err
	}
	if err := chat.process.initializeCodex(ctx); err != nil {
		return "", err
	}
	return chat.process.codexModelProvider(ctx, directory)
}

const (
	codexOpenAIProvider = "openai"
	codexOpenAIReceiver = "https://api.openai.com/v1"
)

var errCodexMeetingReceiver = errors.New("could not verify the confirmed Codex meeting receiver; no message was sent")

func ValidCodexMeetingReceiver(receiver string) bool {
	return receiver == codexOpenAIReceiver
}

func codexThreadModelProvider(response map[string]any) string {
	// Both fields describe the actual new or resumed thread, not its cwd default.
	p := stringValue(response["modelProvider"])
	if p == nestedString(response, "thread", "modelProvider") {
		return p
	}
	return ""
}

// Only an explicit built-in OpenAI API URL is predictable. Without it, the
// authentication mode can select another API origin (including FedRAMP), and
// ChatGPT workspace routing can rewrite the backend at inference time. Do not
// inspect credentials or assume that a route absent from account/read is stable.
func (p *agentProcess) codexMeetingReceiver(ctx context.Context, directory, provider string) string {
	if provider != codexOpenAIProvider || p.cmd == nil {
		return ""
	}
	for _, entry := range p.cmd.Env {
		key, value, _ := strings.Cut(entry, "=")
		if value == "" {
			continue
		}
		switch strings.ToUpper(key) {
		case "OPENAI_BASE_URL", "CODEX_OPENAI_BASE_URL", "CHATGPT_BASE_URL", "CODEX_CHATGPT_BASE_URL":
			return ""
		}
	}
	// This is optional metadata for ordinary chat; never hang a turn waiting on it.
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	response, err := p.codexRPC(ctx, "config/read", map[string]any{"includeLayers": false, "cwd": directory})
	if err != nil {
		return ""
	}
	settings, ok := response["config"].(map[string]any)
	if !ok {
		return ""
	}
	providers, ok := settings["model_providers"].(map[string]any)
	if !ok || providers[codexOpenAIProvider] != nil || settings["openai_base_url"] != codexOpenAIReceiver {
		return ""
	}
	return codexOpenAIReceiver
}
