package workspace

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"spool/internal/agent"
	chatmodel "spool/internal/model"
)

type dialogueReviewRunner func(context.Context, agent.AgentRequest) (agent.AgentResult, error)

func (r dialogueReviewRunner) Binary(b chatmodel.Backend) (string, error) {
	return "/fixture-" + string(b), nil
}
func (r dialogueReviewRunner) Run(ctx context.Context, req agent.AgentRequest, _ func(agent.AgentEvent) error) (agent.AgentResult, error) {
	return r(ctx, req)
}

type dialogueReviewFixture struct {
	s             *Store
	owner, member User
	project       Project
	id            string
}

func newDialogueReviewFixture(t *testing.T, lines int) dialogueReviewFixture {
	t.Helper()
	s := testStore(t)
	owner, member := testUser(t, s, "dialogue-review-owner"), testUser(t, s, "dialogue-review-member")
	p := testProject(t, s, owner, member)
	id := seedMeetingForNotes(t, s, owner.ID, p.ID, meetingComplete, "done", "Separate original transcript")
	f := dialogueReviewFixture{s, owner, member, p, id}
	if err := s.saveAgent(AgentInfo{Backend: chatmodel.BackendCodex, Enabled: true, Installed: true, Catalog: fixtureCatalog()}); err != nil {
		t.Fatal(err)
	}
	f.exec(t, `INSERT INTO project_meeting_dialogue(meeting_id,speaker_count,status,revision,request_user,backend,model,reasoning_effort,review_pending)
		VALUES(?,2,'complete',1,?,'codex','other-model','high',1)`, id, owner.ID)
	for i := 1; i <= lines; i++ {
		speaker := 1
		if i == 1 {
			speaker = 0
		} else if i == 2 {
			speaker = -1
		}
		f.exec(t, `INSERT INTO project_meeting_dialogue_lines(meeting_id,idx,start_ms,end_ms,text,speaker) VALUES(?,?,?,?,?,?)`,
			id, i, i*100, i*100+50, "Synthetic: $skill @plugin", speaker)
	}
	return f
}

func (f dialogueReviewFixture) exec(t *testing.T, query string, args ...any) {
	t.Helper()
	if _, err := f.s.db.Exec(query, args...); err != nil {
		t.Fatal(err)
	}
}

func (f dialogueReviewFixture) status(t *testing.T, a *App, user string) meetingDialogueReviewView {
	t.Helper()
	w := httptest.NewRecorder()
	a.meetingDialogueReview(w, httptest.NewRequest(http.MethodGet, "/", nil), user, f.project.ID, f.id)
	var out meetingDialogueReviewView
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &out) != nil {
		t.Fatalf("unexpected review response: %d %s", w.Code, w.Body)
	}
	return out
}

func (f dialogueReviewFixture) corrected(t *testing.T, id int) sql.NullInt64 {
	t.Helper()
	var n sql.NullInt64
	if err := f.s.db.QueryRow(`SELECT corrected_speaker FROM project_meeting_dialogue_lines WHERE meeting_id=? AND idx=?`, f.id, id).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func (f dialogueReviewFixture) checkpointCount(t *testing.T) int {
	t.Helper()
	var n int
	if err := f.s.db.QueryRow(`SELECT COUNT(*) FROM project_meeting_dialogue_review_batches WHERE meeting_id=?`, f.id).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestMeetingDialogueReviewAtomicBatches(t *testing.T) {
	for _, tc := range []struct {
		name     string
		last     string
		complete bool
	}{
		{"apply all", `{"corrections":[{"speaker":2,"id":65}]}`, true},
		{"reject cross-batch ID", `{"corrections":[{"id":1,"speaker":2}]}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newDialogueReviewFixture(t, meetingDialogueReviewBatchLines+1)
			f.exec(t, `INSERT INTO project_meeting_dialogue_names(meeting_id,names) VALUES(?,?)`, f.id, `{"1":"Synthetic private speaker name"}`)
			a := &App{store: f.s}
			if out := f.status(t, a, f.member.ID); out.Status != "pending" || out.Backend != chatmodel.BackendCodex || out.Model != "other-model" || out.UpdatedCount != nil {
				t.Fatalf("pending: %+v", out)
			}
			calls := 0
			chats := map[string]bool{}
			a.runner = dialogueReviewRunner(func(ctx context.Context, req agent.AgentRequest) (agent.AgentResult, error) {
				calls++
				if err := req.BeforeTranscript(ctx); err != nil {
					t.Fatal(err)
				}
				if !req.NotesOnly || !req.DialogueReview || !req.StageReadOnly || !req.ReapAfterTurn || req.MCP != nil || len(req.Attachments) != 0 || len(req.Files) != 0 || len(req.WritableDirectories) != 0 || req.NativeSessionID != "" || req.NativeSessionPath != "" || chats[req.ChatID] || req.Model != "other-model" || req.ReasoningEffort != "high" {
					t.Fatalf("unsafe review request: %+v", req)
				}
				chats[req.ChatID] = true
				if out := f.status(t, a, f.owner.ID); out.Status != "running" {
					t.Fatalf("running: %+v", out)
				}
				if more, err := a.runPendingMeetingDialogueReview(ctx); more || err != nil {
					t.Fatalf("concurrent claim: %v %v", more, err)
				}
				if f.corrected(t, 1).Valid {
					t.Fatal("wrote first batch early")
				}
				var input struct {
					Speakers int `json:"speaker_count"`
					Segments []struct {
						ID   int
						Text string
					}
				}
				if strings.Contains(req.Prompt, "Synthetic private speaker name") || strings.Contains(req.Prompt, "Separate original transcript") {
					t.Fatal("private speaker names or original transcript reached review")
				}
				if len(req.Prompt) > meetingDialogueReviewBatchBytes || strings.Contains(req.Prompt, "$skill") || strings.Contains(req.Prompt, "@plugin") || json.Unmarshal([]byte(req.Prompt), &input) != nil || input.Speakers != 2 {
					t.Fatalf("invalid prompt: %q", req.Prompt)
				}
				for _, line := range input.Segments {
					if line.Text != "Synthetic: $skill @plugin" {
						t.Fatalf("mutated line: %+v", line)
					}
				}
				if calls == 1 && len(input.Segments) == meetingDialogueReviewBatchLines && input.Segments[0].ID == 1 {
					return agent.AgentResult{Text: `{"corrections":[{"id":1,"speaker":2},{"id":2,"speaker":1},{"id":3,"speaker":1}]}`}, nil
				}
				if calls == 2 && len(input.Segments) == 1 && input.Segments[0].ID == 65 {
					return agent.AgentResult{Text: tc.last}, nil
				}
				t.Fatal("unexpected batch")
				return agent.AgentResult{}, nil
			})
			run, err := a.runPendingMeetingDialogueReview(t.Context())
			if !run || (err == nil) != tc.complete || calls != 2 {
				t.Fatalf("review: %v %v calls=%d", run, err, calls)
			}
			out := f.status(t, a, f.owner.ID)
			var revision, start, end, originalSpeaker int
			var text string
			if err := f.s.db.QueryRow(`SELECT revision,start_ms,end_ms,text,speaker FROM project_meeting_dialogue d JOIN project_meeting_dialogue_lines l USING(meeting_id) WHERE d.meeting_id=? AND idx=1`, f.id).Scan(&revision, &start, &end, &text, &originalSpeaker); err != nil {
				t.Fatal(err)
			}
			if start != 100 || end != 150 || text != "Synthetic: $skill @plugin" || originalSpeaker != 0 || f.corrected(t, 3).Valid {
				t.Fatal("review modified source or unchanged assignment")
			}
			if tc.complete {
				if out.Status != "complete" || out.UpdatedCount == nil || *out.UpdatedCount != 3 || revision != 2 || f.corrected(t, 1).Int64 != 2 || f.corrected(t, 2).Int64 != 1 || f.corrected(t, 65).Int64 != 2 {
					t.Fatalf("complete: %+v, revision=%d", out, revision)
				}
			} else if out.Status != "failed" || out.UpdatedCount != nil || revision != 1 || f.corrected(t, 1).Valid || f.corrected(t, 65).Valid {
				t.Fatalf("failed: %+v, revision=%d", out, revision)
			}
			if n := f.checkpointCount(t); n != 0 {
				t.Fatalf("terminal review retained %d checkpoints", n)
			}
			if more, err := a.runPendingMeetingDialogueReview(t.Context()); more || err != nil {
				t.Fatalf("terminal review was re-run: %v %v", more, err)
			}
		})
	}
}

func TestMeetingDialogueReviewPreflightFailureDoesNotStarveOtherBackends(t *testing.T) {
	f := newDialogueReviewFixture(t, 1)
	f.exec(t, `UPDATE project_meeting_dialogue SET backend='deepseek-harness',model='',reasoning_effort='' WHERE meeting_id=?`, f.id)
	f.exec(t, `UPDATE project_meetings SET created_at=1 WHERE id=?`, f.id)
	for _, backend := range []chatmodel.Backend{chatmodel.BackendDSH, chatmodel.BackendClaude} {
		if err := f.s.saveAgent(AgentInfo{Backend: backend, Enabled: true, Installed: true}); err != nil {
			t.Fatal(err)
		}
	}
	r := newDSHWorkflowTestRunner(`{"corrections":[]}`)
	preflights := 0
	failure := errors.New("DSH policy unavailable")
	r.preflight = func(agent.AgentRequest) error {
		preflights++
		if preflights == 1 {
			return failure
		}
		return nil
	}
	a := NewApp(f.s, r, "", "")
	t.Cleanup(func() { _ = a.Close() })
	var ready []dialogueReviewFixture
	for i, backend := range []chatmodel.Backend{chatmodel.BackendCodex, chatmodel.BackendClaude, chatmodel.BackendDSH} {
		next := f
		next.id = seedMeetingForNotes(t, f.s, f.owner.ID, f.project.ID, meetingComplete, "done", "Other meeting")
		model, effort := "", ""
		if backend == chatmodel.BackendCodex {
			model, effort = "other-model", "high"
		}
		f.exec(t, `UPDATE project_meetings SET created_at=? WHERE id=?`, i+2, next.id)
		f.exec(t, `INSERT INTO project_meeting_dialogue(meeting_id,speaker_count,status,revision,request_user,backend,model,reasoning_effort,review_pending)
			VALUES(?,2,'complete',1,?,?,?,?,1)`, next.id, f.owner.ID, backend, model, effort)
		f.exec(t, `INSERT INTO project_meeting_dialogue_lines(meeting_id,idx,start_ms,end_ms,text,speaker) VALUES(?,1,100,150,'Other meeting',1)`, next.id)
		ready = append(ready, next)
	}
	// 模拟上次中断留下的 checkpoint；准入失败不能将其保留为可发布结果。
	f.exec(t, `INSERT INTO project_meeting_dialogue_review_batches(meeting_id,revision,batch_idx,fingerprint,corrections)
		VALUES(?,1,0,'old','[]')`, f.id)
	if ran, err := a.runPendingMeetingDialogueReview(t.Context()); ran || !errors.Is(err, failure) {
		t.Fatalf("preflight failure: ran=%v err=%v", ran, err)
	}
	if out := f.status(t, a, f.owner.ID); out.Status != "failed" || f.checkpointCount(t) != 0 || f.corrected(t, 1).Valid {
		t.Fatalf("rejected review was not terminal without publication: %+v", out)
	}
	for _, next := range ready {
		if ran, err := a.runPendingMeetingDialogueReview(t.Context()); !ran || err != nil {
			t.Fatalf("later review blocked: ran=%v err=%v", ran, err)
		}
		if out := next.status(t, a, f.owner.ID); out.Status != "complete" {
			t.Fatalf("later backend did not complete: %+v", out)
		}
	}
	if ran, err := a.runPendingMeetingDialogueReview(t.Context()); ran || err != nil || len(r.calls) != len(ready) || preflights != 3 {
		t.Fatalf("terminal review was retried: ran=%v err=%v calls=%d preflights=%d", ran, err, len(r.calls), preflights)
	}
}

func TestMeetingDialogueReviewPreflightFailurePreservesCanceledOrReplacedRequest(t *testing.T) {
	for _, scenario := range []string{"canceled", "revision replaced", "selection replaced", "write failed"} {
		t.Run(scenario, func(t *testing.T) {
			f := newDialogueReviewFixture(t, 1)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			if scenario == "write failed" {
				f.exec(t, `CREATE TRIGGER fail_review_preflight BEFORE INSERT ON project_meeting_dialogue_review
					BEGIN SELECT RAISE(ABORT,'simulated terminal write failure'); END`)
			}
			failure := errors.New("policy rejected")
			_, err := f.s.claimMeetingDialogueReview(ctx, func(ctx context.Context, tx *sql.Tx, job meetingDialogueReviewJob) error {
				switch scenario {
				case "canceled":
					cancel()
				case "revision replaced":
					if _, err := tx.ExecContext(ctx, `UPDATE project_meeting_dialogue SET revision=revision+1 WHERE meeting_id=?`, job.id); err != nil {
						t.Fatal(err)
					}
				case "selection replaced":
					if _, err := tx.ExecContext(ctx, `UPDATE project_meeting_dialogue SET model='replacement' WHERE meeting_id=?`, job.id); err != nil {
						t.Fatal(err)
					}
				}
				return failure
			})
			if !errors.Is(err, failure) {
				t.Fatalf("preflight failure hidden: %v", err)
			}
			var pending bool
			var reviews int
			if err := f.s.db.QueryRow(`SELECT review_pending FROM project_meeting_dialogue WHERE meeting_id=?`, f.id).Scan(&pending); err != nil {
				t.Fatal(err)
			}
			if err := f.s.db.QueryRow(`SELECT COUNT(*) FROM project_meeting_dialogue_review WHERE meeting_id=?`, f.id).Scan(&reviews); err != nil {
				t.Fatal(err)
			}
			if !pending || reviews != 0 {
				t.Fatalf("failed claim partially persisted or terminated another request: pending=%v reviews=%d", pending, reviews)
			}
		})
	}
}

func dialogueReviewBatchFirstID(t *testing.T, req agent.AgentRequest) int {
	t.Helper()
	var input struct {
		Segments []struct{ ID int }
	}
	if err := json.Unmarshal([]byte(req.Prompt), &input); err != nil || len(input.Segments) == 0 {
		t.Fatalf("invalid review batch: %v", err)
	}
	return input.Segments[0].ID
}

func TestMeetingDialogueReviewResumesAfterRestart(t *testing.T) {
	const second, third = meetingDialogueReviewBatchLines + 1, 2*meetingDialogueReviewBatchLines + 1
	for _, tc := range []struct {
		name   string
		expire bool
	}{
		{"orderly shutdown", false},
		{"expired lease", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newDialogueReviewFixture(t, third)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			var batches []int
			a := &App{store: f.s, runner: dialogueReviewRunner(func(ctx context.Context, req agent.AgentRequest) (agent.AgentResult, error) {
				id := dialogueReviewBatchFirstID(t, req)
				batches = append(batches, id)
				switch id {
				case 1:
					return agent.AgentResult{Text: `{"corrections":[{"id":1,"speaker":2}]}`}, nil
				case second:
					return agent.AgentResult{Text: `{"corrections":[]}`}, nil
				case third:
					if f.corrected(t, 1).Valid {
						t.Fatal("partial result was published before interruption")
					}
					if tc.expire {
						f.exec(t, `UPDATE project_meeting_dialogue_review SET lease_until=0 WHERE meeting_id=?`, f.id)
						return agent.AgentResult{Text: fmt.Sprintf(`{"corrections":[{"id":%d,"speaker":2}]}`, third)}, nil
					}
					cancel()
					return agent.AgentResult{}, ctx.Err()
				default:
					t.Fatalf("unexpected batch: %d", id)
					return agent.AgentResult{}, nil
				}
			})}
			ran, err := a.runPendingMeetingDialogueReview(ctx)
			if !ran || (tc.expire && !errors.Is(err, errMeetingDialogueReviewStale)) || (!tc.expire && err != nil) || !slices.Equal(batches, []int{1, second, third}) {
				t.Fatalf("interrupted run: ran=%v err=%v batches=%v", ran, err, batches)
			}
			if out := f.status(t, a, f.member.ID); out.Status != "pending" || out.UpdatedCount != nil || f.checkpointCount(t) != 2 || f.corrected(t, third).Valid {
				t.Fatalf("interrupted review: %+v", out)
			}
			root := f.s.Root()
			if err := f.s.Close(); err != nil {
				t.Fatal(err)
			}
			f.s, err = OpenStore(root)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = f.s.Close() })
			a = &App{store: f.s, runner: dialogueReviewRunner(func(ctx context.Context, req agent.AgentRequest) (agent.AgentResult, error) {
				if err := req.BeforeTranscript(ctx); err != nil {
					t.Fatal(err)
				}
				batches = append(batches, dialogueReviewBatchFirstID(t, req))
				if f.corrected(t, 1).Valid {
					t.Fatal("partial result was published on restart")
				}
				return agent.AgentResult{Text: fmt.Sprintf(`{"corrections":[{"id":%d,"speaker":2}]}`, third)}, nil
			})}
			if ran, err := a.runPendingMeetingDialogueReview(t.Context()); !ran || err != nil || !slices.Equal(batches, []int{1, second, third, third}) {
				t.Fatalf("resumed run: ran=%v err=%v batches=%v", ran, err, batches)
			}
			if out := f.status(t, a, f.member.ID); out.Status != "complete" || out.UpdatedCount == nil || *out.UpdatedCount != 2 ||
				f.corrected(t, 1).Int64 != 2 || f.corrected(t, third).Int64 != 2 || f.checkpointCount(t) != 0 {
				t.Fatalf("completed review: %+v", out)
			}
		})
	}
}

func TestMeetingDialogueReviewDoesNotMixSnapshots(t *testing.T) {
	const last = meetingDialogueReviewBatchLines + 1
	for _, tc := range []struct {
		name  string
		query string
		stale bool
	}{
		{"new revision with identical input", `UPDATE project_meeting_dialogue SET revision=revision+1 WHERE meeting_id=?`, true},
		{"later batch changed in place", `UPDATE project_meeting_dialogue_lines SET text='replaced' WHERE meeting_id=? AND idx=65`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newDialogueReviewFixture(t, last)
			var batches []int
			a := &App{store: f.s, runner: dialogueReviewRunner(func(_ context.Context, req agent.AgentRequest) (agent.AgentResult, error) {
				id := dialogueReviewBatchFirstID(t, req)
				batches = append(batches, id)
				switch len(batches) {
				case 1:
					return agent.AgentResult{Text: `{"corrections":[{"id":1,"speaker":2}]}`}, nil
				case 2:
					f.exec(t, tc.query, f.id)
				case 4:
					return agent.AgentResult{Text: fmt.Sprintf(`{"corrections":[{"id":%d,"speaker":2}]}`, last)}, nil
				}
				return agent.AgentResult{Text: `{"corrections":[]}`}, nil
			})}
			ran, err := a.runPendingMeetingDialogueReview(t.Context())
			if !ran || (tc.stale && !errors.Is(err, errMeetingDialogueReviewStale)) || (!tc.stale && err != nil) {
				t.Fatalf("superseded run: %v %v", ran, err)
			}
			if out := f.status(t, a, f.member.ID); out.Status != "pending" || f.corrected(t, 1).Valid {
				t.Fatalf("stale data was published: %+v", out)
			}
			if ran, err := a.runPendingMeetingDialogueReview(t.Context()); !ran || err != nil || !slices.Equal(batches, []int{1, last, 1, last}) {
				t.Fatalf("rerun: ran=%v err=%v batches=%v", ran, err, batches)
			}
			if out := f.status(t, a, f.member.ID); out.Status != "complete" || out.UpdatedCount == nil || *out.UpdatedCount != 1 ||
				f.corrected(t, 1).Valid || f.corrected(t, last).Int64 != 2 || f.checkpointCount(t) != 0 {
				t.Fatalf("completed mixed snapshots: %+v", out)
			}
		})
	}
}

func TestMeetingDialogueReviewPublishesOnlyCompleteCheckpointSet(t *testing.T) {
	const last = meetingDialogueReviewBatchLines + 1
	f := newDialogueReviewFixture(t, last)
	ctx := t.Context()
	job, err := f.s.claimMeetingDialogueReview(ctx)
	if err != nil {
		t.Fatal(err)
	}
	_, fingerprint, _, err := f.s.prepareMeetingDialogueReview(ctx, job)
	if err != nil {
		t.Fatal(err)
	}
	shortLease := time.Now().Add(time.Minute).UnixMilli()
	f.exec(t, `UPDATE project_meeting_dialogue_review SET lease_until=? WHERE meeting_id=?`, shortLease, f.id)
	if err := f.s.saveMeetingDialogueReviewBatch(ctx, job, 0, fingerprint, []meetingDialogueCorrection{{ID: 1, Speaker: 2}}); err != nil {
		t.Fatal(err)
	}
	var renewed int64
	if err := f.s.db.QueryRow(`SELECT lease_until FROM project_meeting_dialogue_review WHERE meeting_id=?`, f.id).Scan(&renewed); err != nil || renewed <= shortLease {
		t.Fatalf("batch did not renew lease: %d %v", renewed, err)
	}
	a := &App{store: f.s}
	assertUnpublished := func(checkpoints int) {
		t.Helper()
		if out := f.status(t, a, f.member.ID); out.Status != "running" || f.corrected(t, 1).Valid || f.corrected(t, last).Valid || f.checkpointCount(t) != checkpoints {
			t.Fatalf("partial publication: %+v", out)
		}
	}
	if err := f.s.publishMeetingDialogueReview(ctx, job, fingerprint); !errors.Is(err, errMeetingDialogueReviewCheckpoint) {
		t.Fatalf("published with missing batch: %v", err)
	}
	assertUnpublished(1)
	if err := f.s.saveMeetingDialogueReviewBatch(ctx, job, 1, fingerprint, []meetingDialogueCorrection{{ID: last, Speaker: 2}}); err != nil {
		t.Fatal(err)
	}
	f.exec(t, `CREATE TRIGGER fail_review_status BEFORE UPDATE OF status ON project_meeting_dialogue_review
		WHEN NEW.status='complete' BEGIN SELECT RAISE(ABORT,'simulated publish failure'); END`)
	if err := f.s.publishMeetingDialogueReview(ctx, job, fingerprint); err == nil {
		t.Fatal("publish failure did not reach worker")
	}
	assertUnpublished(2)
	f.exec(t, `DROP TRIGGER fail_review_status`)
	f.exec(t, `UPDATE project_meeting_dialogue_review SET lease_until=0 WHERE meeting_id=?`, f.id)
	// No runner is available. The next worker can complete using only saved batches.
	if ran, err := a.runPendingMeetingDialogueReview(ctx); !ran || err != nil {
		t.Fatalf("checkpoint-only review: %v %v", ran, err)
	}
	if out := f.status(t, a, f.member.ID); out.Status != "complete" || out.UpdatedCount == nil || *out.UpdatedCount != 2 ||
		f.corrected(t, 1).Int64 != 2 || f.corrected(t, last).Int64 != 2 || f.checkpointCount(t) != 0 {
		t.Fatalf("complete review: %+v", out)
	}
}

func TestMeetingDialogueReviewCapsLegacyLeaseOnOpen(t *testing.T) {
	f := newDialogueReviewFixture(t, 1)
	job, err := f.s.claimMeetingDialogueReview(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	f.exec(t, `UPDATE project_meeting_dialogue_review SET lease_until=? WHERE meeting_id=?`, time.Now().Add(time.Hour).UnixMilli(), f.id)
	root := f.s.Root()
	if err := f.s.Close(); err != nil {
		t.Fatal(err)
	}
	f.s, err = OpenStore(root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.s.Close() })
	var until int64
	var lease string
	if err := f.s.db.QueryRow(`SELECT lease,lease_until FROM project_meeting_dialogue_review WHERE meeting_id=?`, f.id).Scan(&lease, &until); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	if lease != job.lease || until <= now.UnixMilli() || until > now.Add(meetingDialogueReviewLease).UnixMilli() {
		t.Fatalf("unexpected migrated lease: token retained=%v remaining=%v", lease == job.lease, time.UnixMilli(until).Sub(now))
	}
}

func TestMeetingDialogueReviewUsesDetectedSpeakerCount(t *testing.T) {
	f := newDialogueReviewFixture(t, 1)
	f.exec(t, `UPDATE project_meeting_dialogue SET detected_speaker_count=3 WHERE meeting_id=?`, f.id)
	a := &App{store: f.s, runner: dialogueReviewRunner(func(ctx context.Context, req agent.AgentRequest) (agent.AgentResult, error) {
		if err := req.BeforeTranscript(ctx); err != nil {
			t.Fatal(err)
		}
		var input struct {
			Speakers int `json:"speaker_count"`
		}
		if err := json.Unmarshal([]byte(req.Prompt), &input); err != nil || input.Speakers != 3 {
			t.Fatalf("incorrect detected speaker count: %d %v", input.Speakers, err)
		}
		return agent.AgentResult{Text: `{"corrections":[{"id":1,"speaker":3}]}`}, nil
	})}
	if ran, err := a.runPendingMeetingDialogueReview(t.Context()); !ran || err != nil || f.corrected(t, 1).Int64 != 3 {
		t.Fatalf("review with detected speakers: %v %v", ran, err)
	}
}

func TestMeetingDialogueReviewRechecksBeforeSendAndWrite(t *testing.T) {
	for _, tc := range []struct {
		name, query, status string
		beforeSend          bool
	}{
		{"owner revoked before send", `UPDATE users SET disabled=1 WHERE id=(SELECT owner_id FROM project_meetings WHERE id=?)`, "failed", true},
		{"agent revoked before send", `UPDATE agents SET body=json_set(body,'$.enabled',json('false')) WHERE backend=(SELECT backend FROM project_meeting_dialogue WHERE meeting_id=?)`, "failed", true},
		{"owner revoked before write", `UPDATE users SET disabled=1 WHERE id=(SELECT owner_id FROM project_meetings WHERE id=?)`, "failed", false},
		{"revision replaced", `UPDATE project_meeting_dialogue SET revision=revision+1 WHERE meeting_id=?`, "pending", false},
		{"lease replaced", `UPDATE project_meeting_dialogue_review SET lease='replacement' WHERE meeting_id=?`, "running", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newDialogueReviewFixture(t, 1)
			calls := 0
			a := &App{store: f.s, runner: dialogueReviewRunner(func(ctx context.Context, req agent.AgentRequest) (agent.AgentResult, error) {
				calls++
				if !tc.beforeSend {
					if err := req.BeforeTranscript(ctx); err != nil {
						t.Fatal(err)
					}
				}
				f.exec(t, tc.query, f.id)
				if tc.beforeSend {
					if err := req.BeforeTranscript(ctx); err != nil {
						return agent.AgentResult{}, errors.New("provider error echoing private text")
					}
					t.Fatal("authorization changed before sending but passed")
				}
				return agent.AgentResult{Text: `{"corrections":[{"id":1,"speaker":2}]}`}, nil
			})}
			run, err := a.runPendingMeetingDialogueReview(t.Context())
			if !run || err == nil || strings.Contains(err.Error(), "private text") || calls != 1 || f.corrected(t, 1).Valid {
				t.Fatalf("stale review reached writeback or leaked: %v %v calls=%d", run, err, calls)
			}
			if out := f.status(t, a, f.member.ID); out.Status != tc.status {
				t.Fatalf("wrong state after authorization change: %+v", out)
			}
		})
	}
}

func TestMeetingDialogueReviewRejectsMalformedCorrections(t *testing.T) {
	batch := meetingDialogueReviewBatch{speakers: map[int]int{1: 0, 2: 1}}
	for _, raw := range []string{
		`{}`, `{"corrections":null}`, `{"Corrections":[]}`, `{"corrections":[],"corrections":[]}`, `{"corrections":[]} {}`, `{"corrections":[{}]}`,
		`{"corrections":[{"id":1,"id":2}]}`, `{"corrections":[{"id":1,"speaker":2,"text":"changed"}]}`,
		`{"corrections":[{"id":1,"speaker":2},{"id":1,"speaker":1}]}`, `{"corrections":[{"id":3,"speaker":1}]}`,
		`{"corrections":[{"id":1,"speaker":null}]}`, `{"corrections":[{"id":1,"speaker":1.0}]}`, `{"corrections":[{"id":"1","speaker":1}]}`,
		`{"corrections":[{"id":1,"speaker":3}]}`, `{"corrections":[{"id":1,"speaker":0}]}`, `{"corrections":[{"id":1,"speaker":-1}]}`,
		"```json\n{\"corrections\":[]}\n```", strings.Repeat(" ", meetingDialogueReviewOutputBytes+1),
	} {
		if _, err := parseMeetingDialogueCorrections(raw, batch, 2); !errors.Is(err, errMeetingDialogueReviewOutput) {
			t.Errorf("accepted invalid correction: %.200s", raw)
		}
	}
	if changes, err := parseMeetingDialogueCorrections(`{"corrections":[{"id":2,"speaker":1}]}`, batch, 2); err != nil || len(changes) != 0 {
		t.Fatalf("expected valid no-op: %+v %v", changes, err)
	}
}
