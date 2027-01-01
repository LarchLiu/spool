package workspace

import (
	"database/sql"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	chatmodel "spool/internal/model"
)

// Keep HTTP tests on the human entry and real work dispatcher; do not mint a
// runtime source, reuse a temporary grant, or start a provider to authorize work.
type workMandateHTTPResult = agentWorkMandateResponse
type workMandateHTTPSummary = agentWorkAutoRecovery

func newWorkMandateHTTPFixture(t *testing.T) (workHumanFixture, agentWorkItem) {
	t.Helper()
	f := newWorkDelegationFixture(t)
	callWorkTest(t, f.m, f.m.config, "bind_parent", f.item.agentWorkAssignmentRef).data(t)
	return f.workHumanFixture, f.item
}

func TestWorkMandateCascadeAndLegacyOrphans(t *testing.T) {
	for _, legacy := range []bool{false, true} {
		t.Run(map[bool]string{false: "delete", true: "upgrade"}[legacy], func(t *testing.T) {
			f, item := newWorkMandateHTTPFixture(t)
			runner := recoveryRunnerForTest(t, f)
			d := recoveryDetailsForTest(t, f, item.WorkID, 1)
			m := workMandateHTTPResultForTest(t, f, workMandateAuthorizeInputForTest(f, d)).Mandate
			finishWorkMandatePredecessorForTest(t, f, true)
			if err := f.m.a.processWorkMandateEvent(t.Context(), workMandateEventForTest(t, f, m.ID)); err != nil {
				t.Fatal(err)
			}
			waitRecoveryRun(t, runner)
			runner.release <- struct{}{}
			f.m.a.turns.Wait()
			if legacy {
				if _, err := f.m.a.store.db.Exec(`DROP TRIGGER delete_session_work_mandates; DROP TRIGGER delete_work_mandate_history`); err != nil {
					t.Fatal(err)
				}
			}
			chat, _ := f.m.a.store.getSession(f.m.origin)
			if err := f.m.a.store.removeDeletedSession(chat); err != nil {
				t.Fatal(err)
			}
			if legacy {
				if old := readWorkMandateForTest(t, f, m.ID); old.Scope.Spec.Input == "" {
					t.Fatal("missing legacy input excerpt")
				}
				f = reopenRecoveryFixtureForTest(t, f, runner)
			}
			for _, table := range []string{"agent_work_mandates", "agent_work_mandate_requests", "agent_work_mandate_interruptions", "agent_work_mandate_parent_exits", "agent_work_mandate_events", "agent_work_mandate_attempts", "agent_work_mandate_turn_sources"} {
				var count int
				if err := f.m.a.store.db.QueryRow(`SELECT COUNT(*) FROM ` + table).Scan(&count); err != nil || count != 0 {
					t.Fatal("deleted chat retained recovery data", table, count, err)
				}
			}
		})
	}
}

func workMandateSummaryForTest(t *testing.T, d agentWorkRecoveryDetails) workMandateHTTPSummary {
	t.Helper()
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(mustJSON(t, d), &fields); err != nil {
		t.Fatal(err)
	}
	var summary workMandateHTTPSummary
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(fields["auto_recovery"], &raw); err != nil {
		t.Fatal("missing auto recovery summary", err)
	}
	for _, key := range []string{"can_authorize", "can_revoke", "complete", "limits", "attempts"} {
		if _, ok := raw[key]; !ok {
			t.Fatal("auto recovery summary omitted contract", key)
		}
	}
	if err := json.Unmarshal(fields["auto_recovery"], &summary); err != nil {
		t.Fatal(err)
	}
	return summary
}

func workMandateAuthorizeInputForTest(f workHumanFixture, d agentWorkRecoveryDetails) map[string]any {
	return map[string]any{
		"origin_chat": f.m.origin, "operation": "authorize_auto_recovery",
		"work_id": d.Spec.WorkID, "spec_revision": d.Spec.Revision,
		"recovery_version": d.RecoveryVersion, "request_id": chatmodel.NewID(),
		"max_attempts": 1, "max_active_seconds": 1800, "expires_in_seconds": 86400,
	}
}

func workMandateRevokeInputForTest(f workHumanFixture, work string, m agentWorkMandateSummary) map[string]any {
	return map[string]any{
		"origin_chat": f.m.origin, "operation": "revoke_auto_recovery", "work_id": work,
		"mandate_id": m.ID, "mandate_version": m.Version, "request_id": chatmodel.NewID(),
	}
}

func workMandateHTTPResultForTest(t *testing.T, f workHumanFixture, in map[string]any) workMandateHTTPResult {
	t.Helper()
	w := f.request(in, true)
	var result workMandateHTTPResult
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &result) != nil {
		t.Fatalf("work mandate %s: %d %s", in["operation"], w.Code, w.Body.String())
	}
	mandate := readWorkMandateForTest(t, f, result.Mandate.ID)
	if !chatmodel.ValidID(result.Mandate.ID) || mandate.UserID != f.m.identity.User.ID || mandate.OriginChat != f.m.origin || mandate.WorkID != in["work_id"] {
		t.Fatalf("mandate lost exact human authority/scope: %+v", result)
	}
	if expected := map[string]string{"authorize_auto_recovery": "authorized", "revoke_auto_recovery": "revoked"}[in["operation"].(string)]; result.State != expected {
		t.Fatal("authorization mutation was presented as execution state", result.State, expected)
	}
	return result
}

func readWorkMandateForTest(t *testing.T, f workHumanFixture, id string) agentWorkMandate {
	t.Helper()
	tx, err := f.m.a.store.db.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	mandate, err := readWorkMandate(t.Context(), tx, agentMCPGrant{identity: f.m.identity, chat: f.m.origin}, id)
	if err != nil {
		t.Fatal("read exact persistent mandate", err)
	}
	return mandate
}

func TestWorkMandateScopeTracksOnlyCurrentRequiredRemotePeers(t *testing.T) {
	f, item := newWorkMandateHTTPFixture(t)
	currentPeer, excludedPeer := chatmodel.NewID(), chatmodel.NewID()
	remote := item
	remote.ItemID, remote.Server = chatmodel.NewID(), currentPeer
	optional := remote
	optional.ItemID, optional.Server, optional.Required = chatmodel.NewID(), excludedPeer, false
	historical := remote
	historical.ItemID, historical.Server = chatmodel.NewID(), excludedPeer
	replacement := historical
	replacement.ItemRevision, replacement.Server = 2, localAgentServer
	workMandateTxForTest(t, f, func(tx *sql.Tx) error {
		for _, peer := range []string{currentPeer, excludedPeer} {
			if _, err := tx.Exec(`INSERT INTO federation_peers VALUES(?,'{}','initial')`, peer); err != nil {
				return err
			}
		}
		for _, saved := range []agentWorkItem{remote, optional, historical, replacement} {
			if _, err := tx.Exec(`INSERT INTO agent_work_items VALUES(?,?,?,?,?)`, saved.ItemID, saved.ItemRevision, saved.WorkID, saved.SpecRevision, string(mustJSON(t, saved))); err != nil {
				return err
			}
		}
		return nil
	})
	readScope := func() workMandateScope {
		var result workMandateScope
		workMandateTxForTest(t, f, func(tx *sql.Tx) error {
			grant := agentMCPGrant{identity: f.m.identity, chat: f.m.origin}
			spec, err := readWorkSpec(t.Context(), tx, grant, item.WorkID, item.SpecRevision)
			if err == nil {
				result, err = workMandateScopeTx(t.Context(), tx, grant, spec)
			}
			return err
		})
		return result
	}
	before := readScope()
	if _, err := f.m.a.store.db.Exec(`UPDATE federation_peers SET generation='changed' WHERE id=?`, excludedPeer); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(before, readScope()) {
		t.Fatal("optional or superseded peer changed current finite authority")
	}
	if _, err := f.m.a.store.db.Exec(`UPDATE federation_peers SET generation='changed' WHERE id=?`, currentPeer); err != nil {
		t.Fatal(err)
	}
	if reflect.DeepEqual(before, readScope()) {
		t.Fatal("current required peer generation was omitted from finite authority")
	}
}

func TestWorkMandateScopeTracksOnlyRelevantRevocationEpochs(t *testing.T) {
	f, item := newWorkMandateHTTPFixture(t)
	target, excluded := testProject(t, f.m.a.store, f.m.identity.User), testProject(t, f.m.a.store, f.m.identity.User)
	required := item
	required.ItemID, required.Project, required.Backend = chatmodel.NewID(), target.ID, chatmodel.BackendAntigravity
	optional := item
	optional.ItemID, optional.Project, optional.Backend, optional.Required = chatmodel.NewID(), excluded.ID, chatmodel.BackendDSH, false
	workMandateTxForTest(t, f, func(tx *sql.Tx) error {
		for _, saved := range []agentWorkItem{required, optional} {
			if _, err := tx.Exec(`INSERT INTO agent_work_items VALUES(?,?,?,?,?)`, saved.ItemID, saved.ItemRevision, saved.WorkID, saved.SpecRevision, string(mustJSON(t, saved))); err != nil {
				return err
			}
		}
		return nil
	})
	readScope := func() workMandateScope {
		var scope workMandateScope
		workMandateTxForTest(t, f, func(tx *sql.Tx) error {
			grant := agentMCPGrant{identity: f.m.identity, chat: f.m.origin}
			spec, err := readWorkSpec(t.Context(), tx, grant, item.WorkID, item.SpecRevision)
			if err == nil {
				scope, err = workMandateScopeTx(t.Context(), tx, grant, spec)
			}
			return err
		})
		return scope
	}
	before := readScope()
	for _, key := range []string{"project:" + excluded.ID, "permission:" + excluded.ID + ":" + string(optional.Backend), "agent:" + string(optional.Backend)} {
		if _, err := f.m.a.store.db.Exec(`INSERT INTO agent_work_delegation_epochs VALUES(?,1) ON CONFLICT(scope) DO UPDATE SET revision=revision+1`, key); err != nil {
			t.Fatal(err)
		}
	}
	if !reflect.DeepEqual(before, readScope()) {
		t.Fatal("optional target or executor revoked an unrelated finite authority")
	}
	for _, key := range []string{"project:" + target.ID, "permission:" + target.ID + ":" + string(required.Backend), "agent:" + string(required.Backend)} {
		before = readScope()
		if _, err := f.m.a.store.db.Exec(`INSERT INTO agent_work_delegation_epochs VALUES(?,1) ON CONFLICT(scope) DO UPDATE SET revision=revision+1`, key); err != nil {
			t.Fatal(err)
		}
		if current := readScope(); current.AuthorityRevision != before.AuthorityRevision+1 || workTestDigest(current) == workTestDigest(before) {
			t.Fatal("required target revocation generation omitted from finite authority", key)
		}
	}
}

func TestWorkMandateLegacyScopeCannotAcquireRevocationProofOnReopen(t *testing.T) {
	f, item := newWorkMandateHTTPFixture(t)
	if _, err := f.m.a.store.db.Exec(`DELETE FROM agent_work_delegation_epochs`); err != nil {
		t.Fatal(err)
	}
	f, _, m, authority := authorizeWorkMandateSourceFixture(t, f, item)
	var legacyScope string
	if err := f.m.a.store.db.QueryRow(`SELECT json_remove(?,'$.authority_revision')`, string(mustJSON(t, m.Scope))).Scan(&legacyScope); err != nil {
		t.Fatal(err)
	}
	m.ScopeDigest = workTestDigest(json.RawMessage(legacyScope))
	if _, err := f.m.a.store.db.Exec(`UPDATE agent_work_mandates SET body=json_remove(json_set(body,'$.scope_digest',?),'$.scope.authority_revision') WHERE mandate_id=?`, m.ScopeDigest, m.ID); err != nil {
		t.Fatal(err)
	}
	f = reopenRecoveryFixtureForTest(t, f, nil)
	if reopened := readWorkMandateForTest(t, f, m.ID); !reflect.DeepEqual(reopened, m) || reopened.Scope.AuthorityRevision != 0 {
		t.Fatal("migration changed legacy authorization identity, budget or scope", reopened)
	}
	if _, err := f.m.a.withWorkMandateOperation(t.Context(), authority, func(*sql.Tx, agentMCPGrant) (any, error) { return nil, nil }); !errors.Is(err, errWorkMandateChanged) {
		t.Fatal("legacy scope acquired absent revocation proof on reopen", err)
	}
	workMandateHTTPResultForTest(t, f, workMandateRevokeInputForTest(f, item.WorkID, m.summary()))
}

func TestWorkMandateDefaultOffPreferencesAndTemporaryGrantDoNotAuthorize(t *testing.T) {
	f := newWorkDelegationFixture(t)
	callWorkTest(t, f.m, f.m.config, "bind_parent", f.item.agentWorkAssignmentRef).data(t)
	// A journal's working label is not proof of a live execution. Register the
	// exact predecessor control so this fixture represents a healthy parent.
	f.m.a.turnMu.Lock()
	_, parent := f.m.a.registerTurn(t.Context(), f.m.origin, f.m.turn)
	f.m.a.turnMu.Unlock()
	t.Cleanup(func() {
		parent.cancel()
		f.m.a.releaseTurn(f.m.origin, parent)
		select {
		case <-parent.done:
		case <-time.After(3 * time.Second):
			t.Error("fixture parent control did not exit")
		}
	})
	before := recoveryDetailsForTest(t, f.workHumanFixture, f.item.WorkID, 1)
	if summary := workMandateSummaryForTest(t, before); !summary.CanAuthorize || summary.CanRevoke || summary.Mandate != nil || len(summary.Attempts) != 0 || !summary.Complete || before.CanContinue {
		t.Fatal("normal running parent must permit advance authorization, not imply recovery", before, summary)
	}
	f.m.direct = false
	f.authorize(t)
	f.worker(t)
	if summary := workMandateSummaryForTest(t, recoveryDetailsForTest(t, f.workHumanFixture, f.item.WorkID, 1)); summary.CanRevoke || summary.Mandate != nil || len(summary.Attempts) != 0 {
		t.Fatal("temporary work-turn delegation became a persistent mandate", summary)
	}
	if err := f.m.a.store.SaveDelegationPreferences(f.m.identity.User.ID, DelegationPreferences{AutoDelegate: true, AutoSend: true, ParentReview: true, IncludeRemote: true}); err != nil {
		t.Fatal(err)
	}
	for range 3 {
		d := recoveryDetailsForTest(t, f.workHumanFixture, f.item.WorkID, 1)
		if summary := workMandateSummaryForTest(t, d); summary.CanRevoke || summary.Mandate != nil || len(summary.Attempts) != 0 || d.Overview.Counters["done"] != 0 {
			t.Fatal("preferences/detail refresh implicitly authorized execution or acceptance", d, summary)
		}
	}
}

func TestWorkMandateHTTPNegotiationStrictFieldsAndFiniteLimits(t *testing.T) {
	f, item := newWorkMandateHTTPFixture(t)
	page := humanWorkResult[map[string]json.RawMessage](t, f, agentWorkHumanRequest{OriginChat: f.m.origin, Operation: "list"})
	if string(page["work_auto_recovery"]) != "true" {
		t.Fatal("first page did not negotiate automatic work recovery", page)
	}
	more := humanWorkResult[map[string]json.RawMessage](t, f, agentWorkHumanRequest{OriginChat: f.m.origin, Operation: "list", After: 1})
	if _, ok := more["work_auto_recovery"]; ok {
		t.Fatal("continuation page repeated negotiation")
	}
	legacy := mustJSON(t, agentWorkHumanRequest{OriginChat: f.m.origin, Operation: "list"})
	for _, key := range []string{"mandate_id", "mandate_version", "max_attempts", "max_active_seconds", "expires_in_seconds"} {
		if strings.Contains(string(legacy), key) {
			t.Fatal("legacy request did not omit optional mandate field", key)
		}
		bad := map[string]any{"origin_chat": f.m.origin, "operation": "list", key: 1}
		if key == "mandate_id" {
			bad[key] = chatmodel.NewID()
		}
		requireHumanWorkDenied(t, f, bad)
	}
	d := recoveryDetailsForTest(t, f, item.WorkID, 1)
	in := workMandateAuthorizeInputForTest(f, d)
	if w := f.request(in, false); w.Code != http.StatusForbidden {
		t.Fatal("authorization bypassed CSRF", w.Code)
	}
	for _, field := range []string{"source", "source_ref", "user_id", "turn_id", "state", "scope_digest", "expires_at", "attempts_used", "spent_active_seconds", "unknown"} {
		bad := maps.Clone(in)
		bad[field] = "forged"
		requireHumanWorkDenied(t, f, bad)
	}
	for field, values := range map[string][]any{
		"request_id": {"", "invalid id!"}, "recovery_version": {"", strings.Repeat("x", 129)},
		"spec_revision": {0, 2}, "max_attempts": {0, -1, 11, 1.5, "1"},
		"max_active_seconds": {0, 299, 21601, 1800.5, "1800"},
		"expires_in_seconds": {0, 3599, 604801, 86400.5, "86400"},
		"origin_turn":        {f.m.turn}, "approval_id": {chatmodel.NewID()}, "accept_unverified_risk": {true},
		"mandate_id": {chatmodel.NewID()}, "mandate_version": {1},
		"origin_chat": {chatmodel.NewID()}, "work_id": {chatmodel.NewID()},
	} {
		for _, value := range values {
			bad := maps.Clone(in)
			bad[field] = value
			requireHumanWorkDenied(t, f, bad)
		}
	}
	for _, operation := range []string{"authorize_auto_recovery", "revoke_auto_recovery"} {
		if !remoteWorkCall(t, f.m.a, f.m.config, operation, in).Result.IsError {
			t.Fatal("model obtained human-only persistent authorization", operation)
		}
	}
	for _, limits := range []struct {
		name                      string
		attempts, active, expires int
	}{{"minimum", 1, 300, 3600}, {"maximum", 10, 21600, 604800}} {
		t.Run(limits.name, func(t *testing.T) {
			f, item := newWorkMandateHTTPFixture(t)
			d := recoveryDetailsForTest(t, f, item.WorkID, 1)
			in := workMandateAuthorizeInputForTest(f, d)
			in["max_attempts"], in["max_active_seconds"], in["expires_in_seconds"] = limits.attempts, limits.active, limits.expires
			start := time.Now().UnixMilli()
			result := workMandateHTTPResultForTest(t, f, in)
			m := readWorkMandateForTest(t, f, result.Mandate.ID)
			if m.State != "active" || m.SpecRevision != 1 || m.MaxAttempts != limits.attempts || m.MaxActiveSeconds != int64(limits.active) || m.AttemptsUsed != 0 || m.SpentActiveSeconds != 0 || m.ExpiresAt < start+1000*int64(limits.expires) || m.ExpiresAt > time.Now().UnixMilli()+1000*int64(limits.expires) || m.ScopeDigest == "" || m.SourceTurn != f.m.turn {
				t.Fatal("explicit finite mandate lost server-calculated bounds or exact source", result)
			}
		})
	}
}

func TestWorkMandateAuthorizeStableIDReopenAndExactRevoke(t *testing.T) {
	f, item := newWorkMandateHTTPFixture(t)
	runner := recoveryRunnerForTest(t, f)
	d := recoveryDetailsForTest(t, f, item.WorkID, 1)
	in := workMandateAuthorizeInputForTest(f, d)
	first := workMandateHTTPResultForTest(t, f, in)
	if retry := workMandateHTTPResultForTest(t, f, in); !reflect.DeepEqual(retry.Mandate, first.Mandate) {
		t.Fatal("stable request rewrote mandate identity/version/budget", first, retry)
	}
	bad := maps.Clone(in)
	bad["max_attempts"] = 2
	requireHumanWorkDenied(t, f, bad)
	latest := recoveryDetailsForTest(t, f, item.WorkID, 1)
	if summary := workMandateSummaryForTest(t, latest); !summary.CanRevoke || len(summary.Attempts) != 0 || latest.Overview.Counters["done"] != 0 || len(runner.started) != 0 {
		t.Fatal("authorization implicitly executed or accepted work", latest, summary)
	}
	if p, err := f.m.a.store.DelegationPreferences(f.m.identity.User.ID); err != nil || p != (DelegationPreferences{}) {
		t.Fatal("mandate changed user delegation preferences", p, err)
	}
	f = reopenRecoveryFixtureForTest(t, f, runner)
	if retry := workMandateHTTPResultForTest(t, f, in); !reflect.DeepEqual(retry.Mandate, first.Mandate) || len(runner.started) != 0 {
		t.Fatal("real OpenStore lost authority or replayed execution", retry)
	}
	// Read/check metadata can change independently: protective revoke uses only
	// the exact mandate ID/version, never a constantly changing recovery digest.
	revoke := workMandateRevokeInputForTest(f, item.WorkID, first.Mandate)
	for field, value := range map[string]any{"mandate_id": chatmodel.NewID(), "mandate_version": first.Mandate.Version + 1, "work_id": chatmodel.NewID(), "recovery_version": latest.RecoveryVersion, "max_attempts": 1} {
		bad := maps.Clone(revoke)
		bad[field] = value
		requireHumanWorkDenied(t, f, bad)
	}
	last := workMandateHTTPResultForTest(t, f, revoke)
	if last.Mandate.ID != first.Mandate.ID || last.Mandate.State != "revoked" || last.Mandate.Version <= first.Mandate.Version || last.Mandate.AttemptsUsed != 0 || len(runner.started) != 0 {
		t.Fatal("revocation lost exact identity/generation or implicitly executed", last)
	}
	if retry := workMandateHTTPResultForTest(t, f, revoke); !reflect.DeepEqual(retry.Mandate, last.Mandate) {
		t.Fatal("revoke retry advanced generation again", retry, last)
	}
	current := recoveryDetailsForTest(t, f, item.WorkID, 1)
	next := workMandateHTTPResultForTest(t, f, workMandateAuthorizeInputForTest(f, current))
	stale := workMandateRevokeInputForTest(f, item.WorkID, first.Mandate)
	requireHumanWorkDenied(t, f, stale)
	beforeReplay := readWorkMandateForTest(t, f, next.Mandate.ID)
	workMandateHTTPResultForTest(t, f, revoke)
	if afterReplay := readWorkMandateForTest(t, f, next.Mandate.ID); !reflect.DeepEqual(afterReplay, beforeReplay) || afterReplay.State != "active" {
		t.Fatal("old revocation replay mutated a later authorization", beforeReplay, afterReplay)
	}
}

func TestWorkMandateConcurrentAuthorizationHasOnePersistentWinner(t *testing.T) {
	for _, sameRequest := range []bool{true, false} {
		t.Run(map[bool]string{true: "same-request", false: "different-devices"}[sameRequest], func(t *testing.T) {
			f, item := newWorkMandateHTTPFixture(t)
			d := recoveryDetailsForTest(t, f, item.WorkID, 1)
			in, other := workMandateAuthorizeInputForTest(f, d), workMandateAuthorizeInputForTest(f, d)
			if sameRequest {
				other = maps.Clone(in)
			}
			second := f
			var err error
			second.token, second.m.identity, err = f.m.a.store.login(f.m.identity.User.Username, "test-password-2026")
			if err != nil {
				t.Fatal(err)
			}
			type outcome struct {
				code int
				body []byte
			}
			start, results := make(chan struct{}), make(chan outcome, 2)
			var wg sync.WaitGroup
			for _, request := range []struct {
				f  workHumanFixture
				in map[string]any
			}{{f, in}, {second, other}} {
				wg.Add(1)
				go func() {
					defer wg.Done()
					<-start
					w := request.f.request(request.in, true)
					results <- outcome{w.Code, append([]byte(nil), w.Body.Bytes()...)}
				}()
			}
			close(start)
			finished := make(chan struct{})
			go func() { wg.Wait(); close(finished) }()
			select {
			case <-finished:
			case <-time.After(5 * time.Second):
				t.Fatal("concurrent mandate authorization did not finish")
			}
			close(results)
			var winner agentWorkMandateSummary
			for result := range results {
				if result.code != http.StatusOK {
					if result.code != http.StatusConflict {
						t.Fatalf("concurrent result is neither receipt nor conflict: %d %s", result.code, result.body)
					}
					continue
				}
				var receipt workMandateHTTPResult
				if err := json.Unmarshal(result.body, &receipt); err != nil {
					t.Fatal(err)
				}
				if winner.ID != "" && !reflect.DeepEqual(winner, receipt.Mandate) {
					t.Fatal("same expected facts produced two mandates", winner, receipt)
				}
				winner = receipt.Mandate
			}
			if winner.ID == "" || winner.AttemptsUsed != 0 {
				t.Fatal("no persistent winner or authorization spent execution budget", winner)
			}
			f = reopenRecoveryFixtureForTest(t, f, &fakeRunner{})
			if summary := workMandateSummaryForTest(t, recoveryDetailsForTest(t, f, item.WorkID, 1)); !summary.CanRevoke || len(summary.Attempts) != 0 {
				t.Fatal("winner disappeared on reopen", summary)
			}
		})
	}
}

func TestWorkMandateCurrentAuthAndProtectiveSelfRevokeDoNotLeakDetails(t *testing.T) {
	for _, change := range []string{"membership", "archive", "disabled", "logout"} {
		t.Run(change, func(t *testing.T) {
			f, item := newWorkMandateHTTPFixture(t)
			d := recoveryDetailsForTest(t, f, item.WorkID, 1)
			in := workMandateAuthorizeInputForTest(f, d)
			first := workMandateHTTPResultForTest(t, f, in)
			outsider := testUser(t, f.m.a.store, "mandate-outsider")
			foreign := f
			var err error
			foreign.token, foreign.m.identity, err = f.m.a.store.login(outsider.Username, "test-password-2026")
			if err != nil {
				t.Fatal(err)
			}
			revoke := workMandateRevokeInputForTest(f, item.WorkID, first.Mandate)
			requireHumanWorkDenied(t, foreign, in)
			requireHumanWorkDenied(t, foreign, revoke)
			switch change {
			case "membership":
				_, err = f.m.a.store.db.Exec(`DELETE FROM project_members WHERE project_id=? AND user_id=?`, f.m.project, f.m.identity.User.ID)
			case "archive":
				_, err = f.m.a.store.db.Exec(`UPDATE projects SET archived=1 WHERE id=?`, f.m.project)
			case "disabled":
				_, err = f.m.a.store.db.Exec(`UPDATE users SET disabled=1 WHERE id=?`, f.m.identity.User.ID)
			case "logout":
				err = f.m.a.store.logout(f.m.identity.TokenHash)
			}
			if err != nil {
				t.Fatal(err)
			}
			requireHumanWorkDenied(t, f, agentWorkHumanRequest{OriginChat: f.m.origin, Operation: "details", WorkID: item.WorkID, SpecRevision: 1})
			// Stable IDs never bypass current authentication, including old success receipts.
			requireHumanWorkDenied(t, f, in)
			fresh := maps.Clone(in)
			fresh["request_id"] = chatmodel.NewID()
			requireHumanWorkDenied(t, f, fresh)
			if change == "disabled" || change == "logout" {
				requireHumanWorkDenied(t, f, revoke)
				return
			}
			w := f.request(revoke, true)
			var result workMandateHTTPResult
			if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &result) != nil || result.Mandate.State != "revoked" || result.Mandate.ID != first.Mandate.ID || result.Details != nil {
				t.Fatalf("authenticated owner cannot protectively revoke without work read authority: %d %s", w.Code, w.Body.String())
			}
			var fields map[string]json.RawMessage
			if err := json.Unmarshal(w.Body.Bytes(), &fields); err != nil {
				t.Fatal(err)
			}
			if _, ok := fields["details"]; ok || strings.Contains(w.Body.String(), item.Deliverable) || strings.Contains(w.Body.String(), f.directory) && f.directory != "" {
				t.Fatal("protective revoke leaked inaccessible work facts", w.Body.String())
			}
		})
	}
}

func TestWorkMandateHTTPDoesNotBorrowAnotherWorkOrChatAuthority(t *testing.T) {
	f, item := newWorkMandateHTTPFixture(t)
	var other agentWorkSpec
	if err := json.Unmarshal(callWorkTest(t, f.m, f.m.config, "save_spec", map[string]any{"goal": "Independent work", "scope": "Separate contract", "acceptance": "Independent human acceptance", "input_excerpt": "Review the remote project"}).data(t), &other); err != nil {
		t.Fatal(err)
	}
	addOverviewItem(t, f.m, other.WorkID, other.Revision, true, "Do not borrow the first authorization")
	chat, err := f.m.a.store.CreateChat(f.m.identity.User.ID, f.m.project, chatmodel.BackendCodex)
	if err != nil {
		t.Fatal(err)
	}
	d := recoveryDetailsForTest(t, f, item.WorkID, 1)
	in := workMandateAuthorizeInputForTest(f, d)
	for field, value := range map[string]any{"work_id": other.WorkID, "origin_chat": chat.ID} {
		bad := maps.Clone(in)
		bad[field] = value
		requireHumanWorkDenied(t, f, bad)
	}
	result := workMandateHTTPResultForTest(t, f, in)
	otherDetails := recoveryDetailsForTest(t, f, other.WorkID, other.Revision)
	if summary := workMandateSummaryForTest(t, otherDetails); summary.Mandate != nil || summary.CanRevoke || len(summary.Attempts) != 0 {
		t.Fatal("authorization leaked across work scope", summary)
	}
	revoke := workMandateRevokeInputForTest(f, item.WorkID, result.Mandate)
	for field, value := range map[string]any{"work_id": other.WorkID, "origin_chat": chat.ID} {
		bad := maps.Clone(revoke)
		bad[field] = value
		requireHumanWorkDenied(t, f, bad)
	}
	if persisted := readWorkMandateForTest(t, f, result.Mandate.ID); persisted.State != "active" || persisted.Version != result.Mandate.Version {
		t.Fatal("cross-scope rejection mutated the original mandate", persisted)
	}
}

func TestWorkMandateExpiredAndExhaustedSummaryKeepsWorkUnfinished(t *testing.T) {
	for _, state := range []string{"expired", "attempts", "active-time"} {
		t.Run(state, func(t *testing.T) {
			f, item := newWorkMandateHTTPFixture(t)
			runner := recoveryRunnerForTest(t, f)
			d := recoveryDetailsForTest(t, f, item.WorkID, 1)
			result := workMandateHTTPResultForTest(t, f, workMandateAuthorizeInputForTest(f, d))
			m := readWorkMandateForTest(t, f, result.Mandate.ID)
			version := m.Version
			want := "exhausted"
			switch state {
			case "expired":
				m.ExpiresAt = time.Now().UnixMilli() - 1
				want = "expired"
			case "attempts":
				m.AttemptsUsed = m.MaxAttempts
			case "active-time":
				m.SpentActiveSeconds = m.MaxActiveSeconds
			}
			// Seed only the persisted budget boundary with the production writer;
			// the read must not infer an actor, settle an attempt, or accept work.
			tx, err := f.m.a.store.db.BeginTx(t.Context(), nil)
			if err != nil {
				t.Fatal(err)
			}
			defer tx.Rollback()
			if err := writeWorkMandate(t.Context(), tx, m); err != nil {
				t.Fatal(err)
			}
			if err := tx.Commit(); err != nil {
				t.Fatal(err)
			}
			latest := recoveryDetailsForTest(t, f, item.WorkID, 1)
			summary := workMandateSummaryForTest(t, latest)
			if summary.Mandate == nil || summary.Mandate.State != want || summary.Mandate.Version != version || len(summary.Attempts) != 0 || latest.Lifecycle != d.Lifecycle || latest.Overview.Counters["done"] != 0 || len(runner.started) != 0 {
				t.Fatal("budget projection reset generation/phase or invented execution", latest)
			}
			if len(mustJSON(t, latest)) > workRecoveryDetailLimit || summary.Limits != (agentWorkMandateLimits{MinAttempts: 1, MaxAttempts: 10, MinActiveSeconds: 300, MaxActiveSeconds: 21600, MinExpiresSeconds: 3600, MaxExpiresSeconds: 604800}) {
				t.Fatal("new authorization summary escaped the detail budget or advertised unbounded limits", summary)
			}
		})
	}
}

func TestWorkMandatePausedEndedAndReadOnlyCannotBeReactivatedByAuthorization(t *testing.T) {
	for _, state := range []string{"paused", "ended", "plan"} {
		t.Run(state, func(t *testing.T) {
			f, item := newWorkMandateHTTPFixture(t)
			finishRecoveryParentForTest(t, f)
			runner := recoveryRunnerForTest(t, f)
			d := recoveryDetailsForTest(t, f, item.WorkID, 1)
			if state == "plan" {
				if _, err := f.m.a.store.db.Exec(`UPDATE sessions SET permission_mode='plan' WHERE id=?`, f.m.origin); err != nil {
					t.Fatal(err)
				}
			} else {
				op := map[string]string{"paused": "pause", "ended": "end"}[state]
				input := recoveryInputForTest(f, d, op)
				input.Reason = "Human lifecycle decision must win over advance authorization"
				humanWorkResult[agentWorkRecoveryResponse](t, f, input)
			}
			d = recoveryDetailsForTest(t, f, item.WorkID, 1)
			if summary := workMandateSummaryForTest(t, d); summary.CanAuthorize || summary.CanRevoke {
				t.Fatal("stopped/read-only work permits authorization", d, summary)
			}
			requireHumanWorkDenied(t, f, workMandateAuthorizeInputForTest(f, d))
			latest := recoveryDetailsForTest(t, f, item.WorkID, 1)
			if latest.Lifecycle != d.Lifecycle || latest.Overview.Counters["done"] != 0 || len(runner.started) != 0 {
				t.Fatal("authorization rejection changed phase or claimed completion", latest)
			}
		})
	}
}
