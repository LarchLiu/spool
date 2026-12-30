package workspace

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	chatmodel "spool/internal/model"
)

func TestAgentDelegationStopRecordSurvivesRestart(t *testing.T) {
	t.Parallel()
	store, err := OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	user := testUser(t, store, "delegation-stop-journal")
	project := testProject(t, store, user)
	chat, err := store.CreateChat(user.ID, project.ID, chatmodel.BackendCodex)
	if err != nil {
		t.Fatal(err)
	}
	grant := agentMCPGrant{identity: authIdentity{User: user}, chat: chat.ID, turn: chatmodel.NewID()}
	ref := agentTaskPeerRef{Server: chatmodel.NewID(), TaskID: chatmodel.NewID()}
	task := remoteAgentTask{ID: ref.TaskID, RequestID: chatmodel.NewID(), TurnID: chatmodel.NewID(), Conversation: chatmodel.NewID(), Status: "running"}
	if bound, err := store.bindDelegationExecution(ref, grant, task); err != nil || !bound {
		t.Fatalf("bind admitted task: %t %v", bound, err)
	}
	if err := saveRemoteAgentCall(store.db, user.ID, ref.Server, chat.ID, task.RequestID, "test", task); err != nil {
		t.Fatal(err)
	}
	owner := agentDelegationOwnedTask{grant: grant, turn: task.TurnID}
	if err := store.recordDelegationStop(ref, owner, chatmodel.NewID(), "requested", ""); err != nil {
		t.Fatal(err)
	}
	root := store.Root()
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	store, err = OpenStore(root)
	if err != nil {
		t.Fatal(err)
	}
	app := NewApp(store, nil, "", "")
	t.Cleanup(func() { _ = app.Close() })
	status := func() string {
		t.Helper()
		raw, err := app.remoteAgentCalls(t.Context(), user.ID, chat.ID, true)
		var calls []remoteAgentCall
		if err != nil || json.Unmarshal(raw, &calls) != nil || len(calls) != 1 || calls[0].Task.TurnID != task.TurnID {
			t.Fatalf("unexpected persisted call: %s %v", raw, err)
		}
		return calls[0].ExecutionIssue
	}
	if issue := status(); issue != "cleanup_unconfirmed" {
		t.Fatalf("crash during stop lost verification obligation: %s", issue)
	}
	for _, observed := range []remoteAgentTask{
		{ID: task.ID, TurnID: chatmodel.NewID(), Status: "stopped"},
		{ID: task.ID, TurnID: task.TurnID, Status: "interrupted"},
	} {
		if err := store.recordDelegationObservation(t.Context(), user.ID, chat.ID, ref.Server, observed); err != nil {
			t.Fatal(err)
		}
		if status() != "cleanup_unconfirmed" {
			t.Fatal("replacement or interruption incorrectly confirmed stop")
		}
	}
	task.Status = "stopped"
	if err := store.recordDelegationObservation(t.Context(), user.ID, chat.ID, ref.Server, task); err != nil {
		t.Fatal(err)
	}
	if issue := status(); issue == "cleanup_unconfirmed" {
		t.Fatalf("exact terminal fact did not clear stop obligation: %s", issue)
	}
}

func TestAgentDelegationWaitIsolatesRemoteWorker(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"handback", "recovery"} {
		t.Run(name, func(t *testing.T) {
			f := newDelegationWaitFixture(t, chatmodel.BackendCodex, true)
			testAgent(t, f.a.store)
			f.runner.children = 3
			f.runner.childDestinations = []struct{ server, project string }{
				{f.runner.server, f.runner.project}, {localAgentServer, f.chat.ProjectID}, {localAgentServer, f.chat.ProjectID},
			}
			release := []chan struct{}{make(chan struct{}), make(chan struct{}), make(chan struct{})}
			f.runner.childReleases = release
			var offline atomic.Bool
			var queries, cancels atomic.Int32
			offline.Store(true)
			dial := f.a.federationDial
			f.a.federationDial = func(ctx context.Context, peer FederationPeer, body []byte) ([]byte, error) {
				var req federationMessage
				if json.Unmarshal(body, &req) == nil && req.Agent != nil {
					switch req.Agent.Operation {
					case "task":
						if offline.Load() {
							queries.Add(1)
							return nil, errors.New("test route offline")
						}
					case "cancel":
						cancels.Add(1)
					}
				}
				return dial(ctx, peer, body)
			}
			for _, gate := range release {
				t.Cleanup(func() {
					select {
					case <-gate:
					default:
						close(gate)
					}
				})
			}
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			done := f.start(t, ctx)
			for range 3 {
				waitDelegationSignal(t, f.runner.childStarted)
			}
			waitDelegationSignal(t, f.runner.parentReturned)
			first := waitDelegationSignal(t, f.runner.continued)
			if !strings.Contains(first.Prompt, `"state":"unreachable"`) || queries.Load() != 1 {
				t.Fatalf("expected one failure notification before retry: %s (%d)", first.Prompt, queries.Load())
			}
			seen := map[string]int{}
			events := map[string]int{}
			consume := func() {
				t.Helper()
				next := waitDelegationSignal(t, f.runner.continued)
				if next.TurnID != first.TurnID {
					t.Fatal("continuation opened a new application turn")
				}
				var items []agentDelegationResult
				index := strings.LastIndex(next.Prompt, "\n[")
				if index < 0 || json.Unmarshal([]byte(next.Prompt[index+1:]), &items) != nil {
					t.Fatalf("invalid continuation: %s", next.Prompt)
				}
				for _, item := range items {
					if item.Task.ID != "" {
						if item.Task.Status != "completed" {
							t.Fatalf("health replaced the true execution status: %+v", item)
						}
						seen[item.Task.ID]++
					}
					if item.Health != nil {
						events[item.Health.State]++
					}
				}
			}
			for _, index := range []int{1, 2} {
				close(release[index])
				for seen[f.runner.tasks[index].ID] == 0 {
					consume()
				}
			}
			if name == "recovery" {
				offline.Store(false)
				close(release[0])
				for seen[f.runner.tasks[0].ID] == 0 || events["recovered"] == 0 {
					consume()
				}
				if err := waitDelegationSignal(t, done); err != nil || events["recovered"] != 1 {
					t.Fatalf("recovery did not settle once: %v %v", events, err)
				}
			} else {
				for events["handed_back"] == 0 {
					consume()
				}
				if err := waitDelegationSignal(t, done); !errors.Is(err, errDelegationPartialDelivery) || events["needs_verification"] != 1 || queries.Load() != 3 || seen[f.runner.tasks[0].ID] != 0 {
					t.Fatalf("unexpected handback: %v %v queries=%d receipts=%v", err, events, queries.Load(), seen)
				}
			}
			if seen[f.runner.tasks[1].ID] != 1 || seen[f.runner.tasks[2].ID] != 1 || cancels.Load() != 0 {
				t.Fatalf("healthy sibling results were lost, duplicated or canceled: %v cancels=%d", seen, cancels.Load())
			}
		})
	}
}
