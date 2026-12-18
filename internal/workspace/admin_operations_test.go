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

type adminCallResult struct {
	value any
	err   error
}

func startAdminCall(ctx context.Context, f adminCodeModeFixture, name string, args any) <-chan adminCallResult {
	done := make(chan adminCallResult, 1)
	go func() {
		value, err := f.call(ctx, name, args)
		done <- adminCallResult{value, err}
	}()
	return done
}

func waitAdminApproval(t *testing.T, f adminCodeModeFixture) *chatmodel.ApprovalRequest {
	t.Helper()
	deadline := time.NewTimer(3 * time.Second)
	defer deadline.Stop()
	ticker := time.NewTicker(time.Millisecond)
	defer ticker.Stop()
	for {
		f.app.liveMu.Lock()
		pending := f.app.live[f.grant.chat].PendingApproval
		f.app.liveMu.Unlock()
		if pending != nil {
			return pending
		}
		select {
		case <-deadline.C:
			t.Fatal("administrator confirmation did not appear")
		case <-ticker.C:
		}
	}
}

func answerAdminApproval(t *testing.T, f adminCodeModeFixture, pending *chatmodel.ApprovalRequest) {
	t.Helper()
	chat, ok := f.app.store.getSession(f.grant.chat)
	if !ok {
		t.Fatal("requesting chat was not found")
	}
	status, err := f.app.resolveChatApproval(chat, f.user.ID, approvalInput{ID: pending.ID, TurnID: f.grant.turn, Allow: true})
	if err != nil {
		t.Fatalf("approval failed: %d %v", status, err)
	}
}

func awaitAdminCall(t *testing.T, done <-chan adminCallResult) adminCallResult {
	t.Helper()
	select {
	case result := <-done:
		return result
	case <-time.After(3 * time.Second):
		t.Fatal("administrator call did not return")
		return adminCallResult{}
	}
}

func TestAdminOperationConcurrentRequestCoalescesApprovalAndEffect(t *testing.T) {
	t.Parallel()
	f := newAdminCodeModeFixture(t)
	var effects atomic.Int32
	f.service.ConfigureAdminHost(AdminHost{NotificationsSupported: true, NotificationsChanged: func(bool) {}, TestNotification: func(context.Context) error {
		effects.Add(1)
		return nil
	}})
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	args := map[string]any{"request_id": "concurrent-notification", "enabled": true}
	first := startAdminCall(ctx, f, "notifications.set", args)
	pending := waitAdminApproval(t, f)
	second := startAdminCall(ctx, f, "notifications.set", args)
	select {
	case result := <-second:
		t.Fatalf("duplicate returned before the only approval: %+v", result)
	case <-time.After(25 * time.Millisecond):
	}
	if _, err := f.call(ctx, "notifications.set", map[string]any{"request_id": "concurrent-notification", "enabled": false}); err == nil || !strings.Contains(err.Error(), "different arguments") {
		t.Fatalf("different operation reused an in-flight request: %v", err)
	}
	f.app.liveMu.Lock()
	current := f.app.live[f.grant.chat].PendingApproval
	f.app.liveMu.Unlock()
	if current == nil || current.ID != pending.ID {
		t.Fatal("duplicate changed the originating approval")
	}
	answerAdminApproval(t, f, pending)
	one, two := awaitAdminCall(t, first), awaitAdminCall(t, second)
	if one.err != nil || two.err != nil {
		t.Fatalf("concurrent request failed: %v / %v", one.err, two.err)
	}
	id := adminOperationID(t, one.value)
	if adminOperationID(t, two.value) != id || f.wait(t, id).Status != "succeeded" || effects.Load() != 1 {
		t.Fatal("duplicate operation or side effect")
	}
	var approvals, operations int
	if err := f.service.Store.db.QueryRow(`SELECT count(*) FROM turn_actions WHERE approval_id<>''`).Scan(&approvals); err != nil {
		t.Fatal(err)
	}
	if err := f.service.Store.db.QueryRow(`SELECT count(*) FROM admin_operations`).Scan(&operations); err != nil {
		t.Fatal(err)
	}
	if approvals != 1 || operations != 1 {
		t.Fatalf("expected one approval and operation, got %d / %d", approvals, operations)
	}
}

func TestAdminOperationStopUnwindsCoalescedApproval(t *testing.T) {
	t.Parallel()
	f := newAdminCodeModeFixture(t)
	var effects atomic.Int32
	f.service.ConfigureAdminHost(AdminHost{NotificationsSupported: true, NotificationsChanged: func(bool) {}, TestNotification: func(context.Context) error { effects.Add(1); return nil }})
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	args := map[string]any{"request_id": "stop-pending-duplicates"}
	first := startAdminCall(ctx, f, "notifications.test", args)
	waitAdminApproval(t, f)
	second := startAdminCall(ctx, f, "notifications.test", args)
	select {
	case result := <-second:
		t.Fatalf("duplicate returned before stop: %+v", result)
	case <-time.After(25 * time.Millisecond):
	}
	stopped := make(chan error, 1)
	go func() { stopped <- f.service.Stop() }()
	select {
	case err := <-stopped:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("stop deadlocked with coalesced approval")
	}
	if one, two := awaitAdminCall(t, first), awaitAdminCall(t, second); one.err == nil || two.err == nil {
		t.Fatalf("stopped approval succeeded: %v / %v", one.err, two.err)
	}
	var operations int
	if err := f.service.Store.db.QueryRow(`SELECT count(*) FROM admin_operations`).Scan(&operations); err != nil {
		t.Fatal(err)
	}
	if operations != 0 || effects.Load() != 0 {
		t.Fatal("stop reserved or executed unapproved work")
	}
}

func TestAdminOperationTransactionRecoversBeforeRevisionAndActiveChecks(t *testing.T) {
	t.Parallel()
	f := newAdminCodeModeFixture(t)
	settings, err := f.service.adminSettings()
	if err != nil {
		t.Fatal(err)
	}
	args := map[string]any{"request_id": "reserved-during-approval", "revision": settings["revision"], "patch": map[string]any{"idle_minutes": 29}}
	raw, _ := json.Marshal(args)
	var input adminOperationInput
	if err := json.Unmarshal(raw, &input); err != nil {
		t.Fatal(err)
	}
	digest := adminDigest(struct {
		Kind  string
		Input adminOperationInput
	}{"update", input})
	id := chatmodel.NewID()
	value, err := f.execute(t, "update", args, func(*chatmodel.ApprovalRequest) approvalInput {
		if err := f.service.UpdateSettings(func(v *Settings) error { v.ServerName = "Changed during approval"; return nil }); err != nil {
			t.Fatal(err)
		}
		if _, err := f.service.Store.db.Exec(`INSERT INTO admin_operations(id,user_id,request_id,digest,kind,status,created_at) VALUES(?,?,?,?,?,'running',?)`, id, f.user.ID, input.RequestID, digest, "update", time.Now().UnixMilli()); err != nil {
			t.Fatal(err)
		}
		return approvalInput{Allow: true}
	}, false)
	if err != nil || adminOperationID(t, value) != id {
		t.Fatalf("transaction did not recover the existing operation: %v", err)
	}
	saved, err := f.service.Store.Settings()
	if err != nil || saved.IdleMinutes == 29 {
		t.Fatalf("recovered request replayed settings: %+v %v", saved, err)
	}
}

func rejectAdminTerminalUpdates(t *testing.T, f adminCodeModeFixture, count int, fail bool) {
	t.Helper()
	failure := "RAISE(IGNORE)"
	if fail {
		failure = "RAISE(FAIL, 'private-trigger-diagnostic')"
	}
	_, err := f.service.Store.db.Exec(`CREATE TABLE admin_terminal_gate(reject_until INTEGER,attempts INTEGER);
		INSERT INTO admin_terminal_gate VALUES(?,0);
		CREATE TRIGGER reject_admin_terminal BEFORE UPDATE OF status ON admin_operations
		WHEN NEW.status IN ('succeeded','failed') BEGIN
			UPDATE admin_terminal_gate SET attempts=attempts+1;
			SELECT `+failure+` WHERE (SELECT attempts<=reject_until FROM admin_terminal_gate);
		END`, count)
	if err != nil {
		t.Fatal(err)
	}
}

func waitAdminTerminalAttempts(t *testing.T, f adminCodeModeFixture, want int) {
	t.Helper()
	deadline := time.NewTimer(3 * time.Second)
	defer deadline.Stop()
	ticker := time.NewTicker(time.Millisecond)
	defer ticker.Stop()
	for {
		var attempts int
		if err := f.service.Store.db.QueryRow(`SELECT attempts FROM admin_terminal_gate`).Scan(&attempts); err != nil {
			t.Fatal(err)
		}
		if attempts >= want {
			return
		}
		select {
		case <-deadline.C:
			t.Fatalf("terminal update retries missing: %d, want %d", attempts, want)
		case <-ticker.C:
		}
	}
}

func TestAdminOperationTerminalRetriesDoNotRepeatEffect(t *testing.T) {
	t.Parallel()
	f := newAdminCodeModeFixture(t)
	rejectAdminTerminalUpdates(t, f, 2, false)
	var effects atomic.Int32
	f.service.ConfigureAdminHost(AdminHost{NotificationsSupported: true, NotificationsChanged: func(bool) {}, TestNotification: func(context.Context) error { effects.Add(1); return nil }})
	value, err := f.execute(t, "notifications.test", map[string]any{"request_id": "terminal-retry"}, func(*chatmodel.ApprovalRequest) approvalInput { return approvalInput{Allow: true} }, false)
	if err != nil {
		t.Fatal(err)
	}
	if operation := f.wait(t, adminOperationID(t, value)); operation.Status != "succeeded" || effects.Load() != 1 {
		t.Fatalf("terminal retry repeated or lost the effect: %+v effects=%d", operation, effects.Load())
	}
	waitAdminTerminalAttempts(t, f, 3)
}

func TestAdminOperationTerminalExhaustionRecoversViaCapabilities(t *testing.T) {
	t.Parallel()
	for _, recovery := range []string{"operations.get", "operations.list", "new-request"} {
		t.Run(recovery, func(t *testing.T) {
			f := newAdminCodeModeFixture(t)
			rejectAdminTerminalUpdates(t, f, 100, true)
			var effects atomic.Int32
			f.service.ConfigureAdminHost(AdminHost{NotificationsSupported: true, NotificationsChanged: func(bool) {}, TestNotification: func(context.Context) error { effects.Add(1); return nil }})
			args := map[string]any{"request_id": "terminal-exhaustion"}
			value, err := f.execute(t, "notifications.test", args, func(*chatmodel.ApprovalRequest) approvalInput { return approvalInput{Allow: true} }, false)
			if err != nil {
				t.Fatal(err)
			}
			id := adminOperationID(t, value)
			waitAdminTerminalAttempts(t, f, 4)
			blockedCapability, blockedArgs := recovery, map[string]any{}
			if recovery == "operations.get" {
				blockedArgs["id"] = id
			} else if recovery == "new-request" {
				blockedCapability = "notifications.test"
				blockedArgs["request_id"] = "blocked-by-terminal-exhaustion"
			}
			if _, err := f.call(t.Context(), blockedCapability, blockedArgs); !errors.Is(err, errAdminOperationStatusPending) {
				t.Fatalf("unpersisted terminal status was not safely reported: %v", err)
			}
			if _, err := f.service.Store.db.Exec(`UPDATE admin_terminal_gate SET reject_until=0`); err != nil {
				t.Fatal(err)
			}
			var result any
			if recovery == "new-request" {
				result, err = f.execute(t, "notifications.test", map[string]any{"request_id": "after-terminal-exhaustion"}, func(*chatmodel.ApprovalRequest) approvalInput { return approvalInput{Allow: true} }, false)
				if err == nil && f.wait(t, adminOperationID(t, result)).Status != "succeeded" {
					t.Fatal("recovered terminal still blocked new work")
				}
			} else {
				readArgs := map[string]any{}
				if recovery == "operations.get" {
					readArgs["id"] = id
				}
				result, err = f.call(t.Context(), recovery, readArgs)
				if err == nil {
					body, _ := json.Marshal(result)
					if !strings.Contains(string(body), `"status":"succeeded"`) {
						t.Fatalf("read did not return the recovered terminal: %s", body)
					}
				}
			}
			if err != nil {
				t.Fatal(err)
			}
			if f.wait(t, id).Status != "succeeded" {
				t.Fatal("pending terminal was not recovered")
			}
			value, err = f.call(t.Context(), "notifications.test", args)
			if err != nil || adminOperationID(t, value) != id {
				t.Fatalf("recovered request did not remain idempotent: %v", err)
			}
			want := int32(1)
			if recovery == "new-request" {
				want = 2
			}
			if effects.Load() != want {
				t.Fatalf("terminal recovery replayed a side effect: %d, want %d", effects.Load(), want)
			}
		})
	}
}

func TestAdminOperationShutdownReportsUnpersistedTerminalSafely(t *testing.T) {
	t.Parallel()
	f := newAdminCodeModeFixture(t)
	rejectAdminTerminalUpdates(t, f, 100, true)
	f.service.ConfigureAdminHost(AdminHost{NotificationsSupported: true, NotificationsChanged: func(bool) {}, TestNotification: func(context.Context) error { return nil }})
	value, err := f.execute(t, "notifications.test", map[string]any{"request_id": "shutdown-unpersisted-terminal"}, func(*chatmodel.ApprovalRequest) approvalInput { return approvalInput{Allow: true} }, false)
	if err != nil {
		t.Fatal(err)
	}
	id := adminOperationID(t, value)
	waitAdminTerminalAttempts(t, f, 4)
	f.m.release()
	root := f.service.Store.Root()
	if err := f.service.Close(); !errors.Is(err, errAdminOperationStatusPending) || strings.Contains(err.Error(), "private-trigger-diagnostic") {
		t.Fatalf("shutdown did not report a safe persistence failure: %v", err)
	}
	reopened, err := OpenAdministration(root)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	operation, err := scanAdminOperation(reopened.Store.db.QueryRow(`SELECT `+adminOperationColumns+` FROM admin_operations WHERE id=?`, id))
	if err != nil || operation.Status != "interrupted" {
		t.Fatalf("restart replayed or hid an unpersisted operation: %+v %v", operation, err)
	}
}

func TestAdminOperationShutdownFlushesExhaustedTerminal(t *testing.T) {
	t.Parallel()
	f := newAdminCodeModeFixture(t)
	rejectAdminTerminalUpdates(t, f, 4, true)
	f.service.ConfigureAdminHost(AdminHost{NotificationsSupported: true, NotificationsChanged: func(bool) {}, TestNotification: func(context.Context) error { return nil }})
	value, err := f.execute(t, "notifications.test", map[string]any{"request_id": "shutdown-terminal"}, func(*chatmodel.ApprovalRequest) approvalInput { return approvalInput{Allow: true} }, false)
	if err != nil {
		t.Fatal(err)
	}
	id := adminOperationID(t, value)
	waitAdminTerminalAttempts(t, f, 4)
	f.m.release()
	root := f.service.Store.Root()
	if err := f.service.Close(); err != nil {
		t.Fatal(err)
	}
	store, err := OpenStore(root)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	operation, err := scanAdminOperation(store.db.QueryRow(`SELECT `+adminOperationColumns+` FROM admin_operations WHERE id=?`, id))
	if err != nil || operation.Status != "succeeded" {
		t.Fatalf("shutdown did not flush the terminal: %+v %v", operation, err)
	}
}
