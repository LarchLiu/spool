package workspace

import (
	"context"
	"database/sql"
	"strings"
	"testing"
	"time"

	chatmodel "spool/internal/model"
)

func requireNoWorkMandateNotificationForTest(t *testing.T, sub *DesktopNotificationSubscription) {
	t.Helper()
	select {
	case event := <-sub.Events():
		t.Fatal("unexpected duplicate or premature work notification", event.job.kind)
	default:
	}
}

func TestWorkMandateNotificationsBlockedAttemptUsesAuthorizedHumanEntry(t *testing.T) {
	f, item := newWorkMandateHTTPFixture(t)
	m := workMandateHTTPResultForTest(t, f, workMandateAuthorizeInputForTest(f, recoveryDetailsForTest(t, f, item.WorkID, 1))).Mandate
	finishWorkMandatePredecessorForTest(t, f, false)
	if err := f.m.a.processWorkMandateEvent(t.Context(), workMandateEventForTest(t, f, m.ID)); err == nil {
		t.Fatal("unproven predecessor was admitted")
	}
	sub := (&Service{Store: f.m.a.store}).SubscribeDesktopNotifications()
	t.Cleanup(sub.Close)
	f.m.a.publishWorkMandateNotifications(t.Context())
	event := nextDesktopEvent(t, sub)
	if event.job.kind != "work_recovery" || !chatmodel.ValidID(event.id) || event.job.chatID != f.m.origin || !event.authorized(f.m.identity.User.ID) {
		t.Fatal("blocked attempt lost exact authorized notification", event)
	}
	note := event.notification(f.m.identity.User.ID, "en")
	if note.Kind != "work_recovery" || !strings.Contains(note.URL, f.m.origin) || strings.Contains(note.Title, "succeeded") || strings.Contains(note.Title, "Approval") {
		t.Fatal("informational handoff became success or native approval", note)
	}
	f.m.a.publishWorkMandateNotifications(t.Context())
	requireNoWorkMandateNotificationForTest(t, sub)
	other := testUser(t, f.m.a.store, "work-notification-other")
	if _, err := f.m.a.store.db.Exec(`INSERT INTO project_members(project_id,user_id) VALUES(?,?)`, f.m.project, other.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.m.a.store.db.Exec(`INSERT INTO chat_collaborators VALUES(?,?)`, f.m.origin, other.ID); err != nil {
		t.Fatal(err)
	}
	if !f.m.a.store.CanAccessChat(other.ID, f.m.origin) {
		t.Fatal("notification isolation fixture lacks ordinary chat access")
	}
	if event.authorized(other.ID) {
		t.Fatal("work notification leaked to another user")
	}
	if _, err := f.m.a.store.db.Exec(`DELETE FROM project_members WHERE project_id=? AND user_id=?`, f.m.project, f.m.identity.User.ID); err != nil {
		t.Fatal(err)
	}
	if event.authorized(f.m.identity.User.ID) {
		t.Fatal("lost project access still resolved the work notification")
	}
}

func TestWorkMandateNotificationsActualExitAndRestartDeduplicate(t *testing.T) {
	f, item := newWorkMandateHTTPFixture(t)
	runner := recoveryRunnerForTest(t, f)
	m := workMandateHTTPResultForTest(t, f, workMandateAuthorizeInputForTest(f, recoveryDetailsForTest(t, f, item.WorkID, 1))).Mandate
	finishWorkMandatePredecessorForTest(t, f, true)
	if err := f.m.a.processWorkMandateEvent(t.Context(), workMandateEventForTest(t, f, m.ID)); err != nil {
		t.Fatal(err)
	}
	run := waitRecoveryRun(t, runner)
	f.m.a.publishWorkMandateNotifications(t.Context())
	var count int
	if err := f.m.a.store.db.QueryRow(`SELECT COUNT(*) FROM agent_work_mandate_notifications`).Scan(&count); err != nil || count != 0 {
		t.Fatal("running execution notified completion", count, err)
	}
	f.m.a.turnMu.Lock()
	control := f.m.a.activeTurns[f.m.origin]
	f.m.a.turnMu.Unlock()
	if control == nil || control.id != run.request.TurnID {
		t.Fatal("missing exact automatic control")
	}
	select {
	case runner.release <- struct{}{}:
	case <-time.After(3 * time.Second):
		t.Fatal("controlled execution did not release")
	}
	select {
	case <-control.done:
	case <-time.After(5 * time.Second):
		t.Fatal("actual execution cleanup did not finish")
	}
	sub := (&Service{Store: f.m.a.store}).SubscribeDesktopNotifications()
	t.Cleanup(sub.Close)
	f.m.a.publishWorkMandateNotifications(t.Context())
	event := nextDesktopEvent(t, sub)
	if !event.authorized(f.m.identity.User.ID) || event.job.turnID != run.request.TurnID {
		t.Fatal("exit notification lost exact execution", event.job)
	}
	f = reopenRecoveryFixtureForTest(t, f, runner)
	next := (&Service{Store: f.m.a.store}).SubscribeDesktopNotifications()
	t.Cleanup(next.Close)
	f.m.a.publishWorkMandateNotifications(t.Context())
	requireNoWorkMandateNotificationForTest(t, next)
	if err := f.m.a.store.db.QueryRow(`SELECT COUNT(*) FROM agent_work_mandate_notifications WHERE mandate_id=?`, m.ID).Scan(&count); err != nil || count != 1 {
		t.Fatal("OpenStore replayed the notification receipt", count, err)
	}
	// Expiry is a new mandate-level update even after an attempt was notified.
	current := readWorkMandateForTest(t, f, m.ID)
	current.ExpiresAt = workRecoveryNow() - 1
	workMandateTxForTest(t, f, func(tx *sql.Tx) error { return writeWorkMandate(t.Context(), tx, current) })
	f.m.a.publishWorkMandateNotifications(t.Context())
	expired := nextDesktopEvent(t, next)
	if expired.job.kind != "work_recovery" || expired.id == event.id || !expired.authorized(f.m.identity.User.ID) {
		t.Fatal("previous attempt suppressed authorization expiry", expired)
	}
	f.m.a.publishWorkMandateNotifications(t.Context())
	requireNoWorkMandateNotificationForTest(t, next)
}

func TestWorkMandateNotificationsExpiryAndRevocationInvalidateOldReceipt(t *testing.T) {
	f, item := newWorkMandateHTTPFixture(t)
	m := workMandateHTTPResultForTest(t, f, workMandateAuthorizeInputForTest(f, recoveryDetailsForTest(t, f, item.WorkID, 1))).Mandate
	current := readWorkMandateForTest(t, f, m.ID)
	current.ExpiresAt = workRecoveryNow() - 1
	workMandateTxForTest(t, f, func(tx *sql.Tx) error { return writeWorkMandate(context.Background(), tx, current) })
	sub := (&Service{Store: f.m.a.store}).SubscribeDesktopNotifications()
	t.Cleanup(sub.Close)
	f.m.a.publishWorkMandateNotifications(t.Context())
	event := nextDesktopEvent(t, sub)
	if event.job.kind != "work_recovery" || !event.authorized(f.m.identity.User.ID) {
		t.Fatal("expired unused authorization lost the manual entry")
	}
	workMandateHTTPResultForTest(t, f, workMandateRevokeInputForTest(f, item.WorkID, m))
	if event.authorized(f.m.identity.User.ID) {
		t.Fatal("revoked authorization retained old notification access")
	}
	f.m.a.publishWorkMandateNotifications(t.Context())
	requireNoWorkMandateNotificationForTest(t, sub)
}
