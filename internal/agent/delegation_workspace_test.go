package agent

import (
	"context"
	"errors"
	"testing"

	chatmodel "spool/internal/model"
)

func TestNativeTurnRechecksAuthorizationBeforeSendingPrompt(t *testing.T) {
	for _, backend := range []chatmodel.Backend{chatmodel.BackendCodex, chatmodel.BackendClaude} {
		t.Run(string(backend), func(t *testing.T) {
			request := newAgentFixture(t, backend)
			request.ReapAfterTurn = true
			refusal := errors.New("the approved workspace is no longer available")
			request.BeforeTranscript = func(context.Context) error { return refusal }
			if _, err := newTestRunner(t).Run(t.Context(), request, nil); !errors.Is(err, refusal) {
				t.Fatalf("launch error = %v, want %v", err, refusal)
			}
			method := "turn/start"
			if backend == chatmodel.BackendClaude {
				method = "user"
			}
			if n := fixtureCount(t, request, method); n != 0 {
				t.Fatalf("provider received %d prompts after authorization was withdrawn", n)
			}
		})
	}
}
