package agent

import (
	"context"
	"encoding/json"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	chatmodel "spool/internal/model"
)

type dshApprovalIdentityKey struct{}

// Exercise the event dispatcher, not answerDSHEvent directly: child ownership is
// discovered from the Host context before the original turn context is resolved.
func TestDSHEventsApprovalPreservesTurnContext(t *testing.T) {
	for _, route := range []string{"root", "child"} {
		for _, action := range []string{"allow", "event-cancel", "host-cancel", "turn-cancel", "revoked-before", "revoked-after"} {
			if route == "root" && (action == "revoked-before" || action == "revoked-after") {
				continue // Source rechecks belong to the child ownership wrapper.
			}
			t.Run(route+"/"+action, func(t *testing.T) {
				f := newDSHSubagentFixture(t)
				f.child("root", "child", true)
				r := f.base.runner(t)
				identity := &struct{ token string }{token: "original-turn-token"}
				turnCtx, cancelTurn := context.WithCancel(context.WithValue(t.Context(), dshApprovalIdentityKey{}, identity))
				t.Cleanup(cancelTurn)
				shown := make(chan context.Context, 1)
				submit := make(chan struct{})
				var revoked atomic.Bool
				var identityChecks atomic.Int32
				q := AgentRequest{
					ChatID: chatmodel.NewID(), Backend: chatmodel.BackendDSH, WorkingDirectory: f.base.cwd,
					BeforeTranscript: func(ctx context.Context) error {
						// Match the production guard's authenticated-context gate. Losing
						// the value would silently skip the source-token recheck.
						if ctx.Value(dshApprovalIdentityKey{}) == identity {
							identityChecks.Add(1)
							if revoked.Load() {
								return errors.New("source authorization revoked")
							}
						}
						return nil
					},
					Approve: func(ctx context.Context, _ chatmodel.ApprovalRequest) (chatmodel.ApprovalResponse, error) {
						shown <- ctx
						select {
						case <-submit:
							return chatmodel.ApprovalResponse{Decision: "allow"}, nil
						case <-ctx.Done():
							return chatmodel.ApprovalResponse{}, ctx.Err()
						}
					},
				}
				chat, _, release, err := r.reserve(turnCtx, q)
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(release)
				if err = r.bind(q, chat, "root"); err != nil {
					t.Fatal(err)
				}
				done := startDSHApprovalContextEvents(t, f, r)
				if action == "revoked-before" {
					revoked.Store(true)
				}
				f.event(dshRemoteEvent{Type: "waterfall", Event: "approval/request", EventID: "approval", AgentID: route, Request: json.RawMessage(`{"toolName":"shell"}`)})
				if action == "revoked-before" {
					requireDSHApprovalContextOutcome(t, f.base, "rejected", "")
					select {
					case <-shown:
						t.Fatal("revoked source displayed an approval")
					default:
					}
					if identityChecks.Load() == 0 {
						t.Fatal("source authorization was not checked with the original identity")
					}
					return
				}
				var approvalCtx context.Context
				select {
				case approvalCtx = <-shown:
				case <-time.After(5 * time.Second):
					t.Fatal("approval was not displayed")
				}
				if approvalCtx.Value(dshApprovalIdentityKey{}) != identity {
					t.Fatal("approval lost the original turn identity value")
				}
				switch action {
				case "allow", "revoked-after":
					if action == "revoked-after" {
						revoked.Store(true)
					}
					close(submit)
					kind, value := "result", "allowed-once"
					if action == "revoked-after" {
						kind, value = "rejected", ""
					}
					requireDSHApprovalContextOutcome(t, f.base, kind, value)
					if route == "child" && identityChecks.Load() < 3 {
						t.Fatalf("missing original-identity checks around approval: %d", identityChecks.Load())
					}
					return
				case "event-cancel":
					f.event(dshRemoteEvent{Type: "cancel", EventID: "approval"})
				case "host-cancel":
					r.host.client.Close()
				case "turn-cancel":
					cancelTurn()
				}
				select {
				case <-approvalCtx.Done():
					if !errors.Is(approvalCtx.Err(), context.Canceled) {
						t.Fatal(approvalCtx.Err())
					}
				case <-time.After(5 * time.Second):
					t.Fatalf("%s did not cancel the approval", action)
				}
				// Drain owned event tasks before checking that no cancelled answer
				// was sent back to the Host.
				r.host.client.Close()
				select {
				case <-done:
				case <-time.After(5 * time.Second):
					t.Fatal("event dispatcher did not settle")
				}
				select {
				case result := <-f.base.eventResults:
					t.Fatalf("cancelled approval sent a result: %s", result["outcome"])
				default:
				}
			})
		}
	}
}

func startDSHApprovalContextEvents(t *testing.T, f *dshSubagentFixture, r *DSHRunner) <-chan struct{} {
	t.Helper()
	c := r.host.client
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	stream, err := c.open(ctx, "$events", map[string]any{})
	if err != nil {
		t.Fatal(err)
	}
	var opening dshRemoteEvent
	if err = stream.next(ctx, &opening); err != nil || opening.Type != "ready" {
		t.Fatalf("event opening=%+v error=%v", opening, err)
	}
	done := make(chan struct{})
	go func() { defer close(done); r.events(nil, stream, "generation-1") }()
	t.Cleanup(func() {
		c.Close()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Error("event dispatcher cleanup did not settle")
		}
	})
	// The fixture registers the target immediately after writing the ready item.
	for {
		f.base.mu.Lock()
		ready := len(f.base.streams) > 0
		f.base.mu.Unlock()
		if ready {
			return done
		}
		select {
		case <-ctx.Done():
			t.Fatal("event stream was not registered")
		case <-time.After(time.Millisecond):
		}
	}
}

func requireDSHApprovalContextOutcome(t *testing.T, f *dshFixture, kind, value string) {
	t.Helper()
	select {
	case result := <-f.eventResults:
		var eventID string
		var outcome struct{ Kind, Value string }
		if err := json.Unmarshal(result["eventId"], &eventID); err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(result["outcome"], &outcome); err != nil {
			t.Fatal(err)
		}
		if eventID != "approval" || outcome.Kind != kind || outcome.Value != value {
			t.Fatalf("event=%s outcome=%+v want=%s/%s", eventID, outcome, kind, value)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("approval outcome was not returned")
	}
}
