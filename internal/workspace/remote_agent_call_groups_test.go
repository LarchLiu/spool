package workspace

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	chatmodel "spool/internal/model"
)

func TestRemoteAgentCallGroupsKeepFullLedgerMetadataBeyondWindow(t *testing.T) {
	t.Parallel()
	f := remoteFixtureForTest(t, &fakeRunner{})
	save := func(number int, stamp int) {
		t.Helper()
		task := remoteAgentTask{ID: fmt.Sprintf("round-%02d", number), RequestID: fmt.Sprintf("request-%02d", number), Conversation: "long-conversation", Status: "completed", UpdatedAt: int64(stamp)}
		title := fmt.Sprintf("Follow-up %d", number)
		if number == 1 {
			title = "Original delegation"
		}
		if err := f.a.saveRemoteAgentCall(f.identity.User.ID, f.peer, f.origin, task.RequestID, "Round instructions", task, title); err != nil {
			t.Fatal(err)
		}
		if _, err := f.a.store.db.Exec(`UPDATE federation_agent_calls SET updated_at=? WHERE user_id=? AND peer_id=? AND request_id=?`, stamp, f.identity.User.ID, f.peer, task.RequestID); err != nil {
			t.Fatal(err)
		}
	}
	for i := 1; i <= 25; i++ {
		save(i, i)
	}
	cookie, csrf := loginRequest(t, f.a, f.identity.User.Username)
	read := func(total int, missingRoot bool) {
		t.Helper()
		w := apiRequest(f.a, http.MethodPost, "/api/federation/agents", fmt.Sprintf(`{"operation":"calls","origin_chat":%q}`, f.origin), cookie, csrf)
		var calls []remoteAgentCall
		if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &calls) != nil || len(calls) != recentAgentCallsLimit {
			t.Fatalf("calls response: %d %s", w.Code, w.Body.String())
		}
		root := false
		for _, call := range calls {
			var number int
			if _, err := fmt.Sscanf(call.Task.ID, "round-%02d", &number); err != nil {
				t.Fatal(err)
			}
			if call.GroupTitle != "Original delegation" || call.RoundNumber != number || call.TotalRounds != total || !call.HistoryTruncated {
				t.Fatalf("metadata was inferred from the recent window: %+v", call)
			}
			root = root || number == 1
		}
		if root == missingRoot {
			t.Fatalf("unexpected root visibility: %v", root)
		}
	}
	read(25, true)
	read(25, true) // 重新加载同一个窗口，元数据不依赖客户端缓存。
	save(1, 1000)  // 旧任务的状态刷新不能改变其首次回执序号。
	read(25, false)
	save(26, 1001)
	read(26, false)
}

func TestRemoteAgentCallGroupMetadataScopesDeduplicatesAndReportsHoles(t *testing.T) {
	t.Parallel()
	s := testStore(t)
	user, other := testUser(t, s, "caller"), testUser(t, s, "other")
	project := testProject(t, s, user, other)
	parent, err := s.CreateChat(user.ID, project.ID, chatmodel.BackendCodex)
	if err != nil {
		t.Fatal(err)
	}
	otherParent, err := s.CreateChat(user.ID, project.ID, chatmodel.BackendCodex)
	if err != nil {
		t.Fatal(err)
	}
	save := func(who, origin, server, request, id, conversation, title, message string) remoteAgentCall {
		t.Helper()
		task := remoteAgentTask{ID: id, RequestID: request, Conversation: conversation, Status: "completed"}
		if err := saveRemoteAgentCall(s.db, who, server, origin, request, message, task, title); err != nil {
			t.Fatal(err)
		}
		return remoteAgentCall{Server: server, Task: task}
	}
	save(user.ID, parent.ID, "peer", "first", "first-task", "group", "", "Initial   instructions. More text")
	save(user.ID, parent.ID, "peer", "duplicate", "first-task", "group", "Duplicate alias", "")
	middle := save(user.ID, parent.ID, "peer", "middle", "middle-task", "group", "Follow-up title", "")
	last := save(user.ID, parent.ID, "peer", "last", "last-task", "group", "Later title", "")
	save(other.ID, parent.ID, "peer", "other-user", "other-task", "group", "Private other user title", "")
	save(user.ID, otherParent.ID, "peer", "other-parent", "other-parent-task", "group", "Private other parent title", "")
	separate := save(user.ID, parent.ID, "local", "separate", "separate-task", "group", "Separate server", "")
	emptyOne := save(user.ID, parent.ID, "peer", "empty-one", "empty-one-task", "", "No conversation one", "")
	emptyTwo := save(user.ID, parent.ID, "peer", "empty-two", "empty-two-task", "", "No conversation two", "")
	calls := []remoteAgentCall{last, separate, emptyOne, emptyTwo, {Server: "imported", HistoryOnly: true, Task: remoteAgentTask{ID: "snapshot", Conversation: "group"}}}
	if err := s.decorateRemoteAgentCalls(t.Context(), user.ID, parent.ID, calls); err != nil {
		t.Fatal(err)
	}
	if call := calls[0]; call.GroupTitle != "Initial instructions." || call.RoundNumber != 3 || call.TotalRounds != 3 || !call.HistoryTruncated {
		t.Fatalf("duplicate, missing middle or caller scope changed group: %+v", call)
	}
	for _, call := range calls[1:4] {
		if call.RoundNumber != 1 || call.TotalRounds != 1 || call.HistoryTruncated {
			t.Fatalf("server or empty-conversation groups were merged: %+v", call)
		}
	}
	if calls[4].RoundNumber != 0 || calls[4].TotalRounds != 0 {
		t.Fatalf("imported snapshot claimed complete ledger metadata: %+v", calls[4])
	}
	// 选中首轮与末轮但漏掉中间轮，也必须报告窗口缺失。
	first := remoteAgentCall{Server: "peer", Task: remoteAgentTask{ID: "first-task", Conversation: "group"}}
	calls = []remoteAgentCall{first, last}
	if err := s.decorateRemoteAgentCalls(t.Context(), user.ID, parent.ID, calls); err != nil {
		t.Fatal(err)
	}
	if !calls[0].HistoryTruncated || !calls[1].HistoryTruncated || calls[1].RoundNumber != 3 {
		t.Fatalf("middle hole was not reported: %+v", calls)
	}
	calls = append(calls, middle)
	if err := s.decorateRemoteAgentCalls(t.Context(), user.ID, parent.ID, calls); err != nil {
		t.Fatal(err)
	}
	for _, call := range calls {
		if call.HistoryTruncated {
			t.Fatalf("complete group still reports missing rounds: %+v", call)
		}
	}
}

func TestRemoteAgentGroupTitleMatchesClients(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ input, want string }{
		{" First   instructions. Next sentence\nNext line", "First instructions."},
		{"First instructions. Next sentence", "First instructions."},
		{"第一句。后续内容", "第一句。"},
		{" First line\nNext line", "First line"},
		{strings.Repeat("😀", 90), strings.Repeat("😀", 79) + "…"},
		{"", ""},
	} {
		if got := remoteAgentGroupTitle(tc.input); got != tc.want {
			t.Errorf("title %q: %q, want %q", tc.input, got, tc.want)
		}
	}
}
