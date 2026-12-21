package agent

import (
	"os"
	"path/filepath"
	"testing"
)

func TestClaudeFollowupsTaskReadSurvivesRunIdentity(t *testing.T) {
	for _, beforeResult := range []bool{false, true} {
		t.Run(map[bool]string{false: "identity-after-read", true: "identity-before-read-result"}[beforeResult], func(t *testing.T) {
			var f claudeFollowups
			f.track("task", "")
			f.complete("task", "", false)
			f.output("task", "", "/tasks/task.output")
			f.call(map[string]any{"id": "read", "name": "Read", "input": map[string]any{"file_path": "/tasks/task.output"}}, []string{"main"})
			if beforeResult {
				f.track("task", "1")
			}
			f.result(map[string]any{"tool_use_id": "read"}, nil)
			if !beforeResult {
				f.track("task", "1")
			}
			f.complete("task", "1", false)
			f.settle([]string{"main"})
			if f.waiting() {
				t.Fatal("filling in the same task's run identity lost its successful read")
			}
		})
	}
}

func TestClaudeFollowupsObservedReadSurvivesRunIdentity(t *testing.T) {
	var f claudeFollowups
	f.track("task", "")
	f.complete("task", "", false)
	f.output("task", "", "/tasks/task.output")
	call := map[string]any{"id": "read", "name": "Read", "input": map[string]any{"file_path": "/tasks/task.output"}}
	f.observeCall(call)
	f.track("task", "1")
	f.call(call, []string{"main"})
	f.result(map[string]any{"tool_use_id": "read"}, nil)
	f.settle([]string{"main"})
	if f.waiting() {
		t.Fatal("filling in a run identity lost the read captured before replay")
	}
}

func TestClaudeFollowupsOldReadCannotSettleNewRun(t *testing.T) {
	var f claudeFollowups
	f.track("task", "1")
	f.complete("task", "1", false)
	f.call(map[string]any{"id": "old-read", "name": "TaskOutput", "input": map[string]any{"task_id": "task"}}, []string{"main"})
	f.track("task", "2")
	f.complete("task", "2", false)
	f.result(map[string]any{"tool_use_id": "old-read"}, claudeCompletionTaskOutputResult("old-read", "task", "1", "completed", "success"))
	f.settle([]string{"main"})
	if !f.waiting() {
		t.Fatal("a late read from the old run consumed the new run's notification")
	}
	f.call(map[string]any{"id": "new-read", "name": "TaskOutput", "input": map[string]any{"task_id": "task"}}, []string{"next"})
	f.result(map[string]any{"tool_use_id": "new-read"}, claudeCompletionTaskOutputResult("new-read", "task", "2", "completed", "success"))
	f.settle([]string{"next"})
	if f.waiting() {
		t.Fatal("the new run's own read did not settle its notification")
	}
}

func TestClaudeFollowupsTaskReadNeedsOwningResult(t *testing.T) {
	for _, abort := range []bool{false, true} {
		t.Run(map[bool]string{false: "other-input-result", true: "aborted-reply"}[abort], func(t *testing.T) {
			var f claudeFollowups
			f.track("task", "1")
			f.complete("task", "1", false)
			call := map[string]any{"id": "read", "name": "TaskOutput", "input": map[string]any{"task_id": "task"}}
			f.call(call, []string{"main"})
			f.result(map[string]any{"tool_use_id": "read"}, claudeCompletionTaskOutputResult("read", "task", "1", "completed", "success"))
			if abort {
				f.abort()
				f.settle([]string{"main"})
			} else {
				f.settle([]string{"steer"})
			}
			if !f.waiting() {
				t.Fatal("an unrelated or aborted reply consumed the task notification")
			}
			if abort {
				f.call(call, []string{"main"})
				f.result(map[string]any{"tool_use_id": "read"}, claudeCompletionTaskOutputResult("read", "task", "1", "completed", "success"))
			}
			f.settle([]string{"main"})
			if f.waiting() {
				t.Fatal("the owning successful reply could not settle its task read")
			}
		})
	}
}

func TestClaudeFollowupsReadMatchesSymlinkedOutputPath(t *testing.T) {
	dir := t.TempDir()
	realDir := filepath.Join(dir, "real")
	linkDir := filepath.Join(dir, "link")
	if err := os.Mkdir(realDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(realDir, linkDir); err != nil {
		t.Fatal(err)
	}
	realFile := filepath.Join(realDir, "task.output")
	if err := os.WriteFile(realFile, []byte("done\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var f claudeFollowups
	f.track("task", "1")
	f.complete("task", "1", false)
	f.output("task", "1", realFile)
	f.call(map[string]any{"id": "read", "name": "Read", "input": map[string]any{"file_path": filepath.Join(linkDir, "task.output")}}, []string{"main"})
	f.result(map[string]any{"tool_use_id": "read"}, nil)
	f.settle([]string{"main"})
	if f.waiting() {
		t.Fatal("reading a symlinked alias of the output path did not settle the task notification")
	}
}

func TestClaudeFollowupsMidTurnAbsorptionMatchesOwningResult(t *testing.T) {
	for _, abort := range []bool{false, true} {
		t.Run(map[bool]string{false: "other-input-result", true: "aborted-reply"}[abort], func(t *testing.T) {
			var f claudeFollowups
			f.track("task", "1")
			f.complete("task", "1", false)
			f.toolResult(map[string]any{"tool_use_id": "tool-1"}, "msg-1", []string{"main"})
			f.absorb("msg-2", []string{"main"})
			if abort {
				f.abort()
				f.settle([]string{"main"})
			} else {
				f.settle([]string{"steer"})
			}
			if !f.waiting() {
				t.Fatal("an unrelated or aborted reply settled a mid-turn absorbed notification")
			}
			if abort {
				f.toolResult(map[string]any{"tool_use_id": "tool-2"}, "msg-3", []string{"main"})
				f.absorbRequest(f.sequence, []string{"main"})
			}
			f.settle([]string{"main"})
			if f.waiting() {
				t.Fatal("the owning reply did not settle its mid-turn absorbed notification")
			}
		})
	}
}
