package workspace

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	chatmodel "spool/internal/model"
)

func projectSearchResult(t *testing.T, m federationCodeModeFixture, args map[string]any) federationProjectSearchResult {
	t.Helper()
	body := m.execute(t, "projects", args, nil).data(t)
	var result federationProjectSearchResult
	if err := json.Unmarshal(body, &result); err != nil || result.Items == nil || len(body) > federationCodeModeMaxResult {
		t.Fatalf("invalid search page: %s (%v)", body, err)
	}
	return result
}

func TestFederationCodeModeProjectSearch(t *testing.T) {
	t.Parallel()
	f := remoteFixtureForTest(t, &fakeRunner{text: "target confirmed"})
	m := newFederationCodeModeFixture(t, f)
	root, ok := f.a.store.getSession(f.origin)
	if !ok {
		t.Fatal("parent chat not found")
	}
	save := func(s *Store, p Project) Project {
		t.Helper()
		p, err := s.SaveProject(p)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	local, err := f.a.store.Project(root.ProjectID)
	if err != nil {
		t.Fatal(err)
	}
	local.Name, local.Members = "Atlas docs", []string{f.identity.User.ID}
	local = save(f.a.store, local)
	remote, err := f.b.store.Project(f.project)
	if err != nil {
		t.Fatal(err)
	}
	remote.Name = "Atlas"
	remote = save(f.b.store, remote)
	hidden := save(f.b.store, Project{Name: "Atlas", Path: t.TempDir()})
	readOnly := save(f.b.store, Project{Name: "Manual", Path: t.TempDir()})
	peer := mustFederationPeer(t, f.b.store, mustFederationServerID(t, f.a.store))
	peer.Projects = append(peer.Projects, FederationProject{ID: readOnly.ID, Access: "read-only", OwnAccess: "read-only"})
	if err := f.b.store.UpdateFederationPeer(peer); err != nil {
		t.Fatal(err)
	}
	// 找不到控制路线的跳转目标和未获授权的对端不属于搜索范围。
	navigation := federationPairForTest(t, f.a.store, testStore(t), "https://navigation.example.test", false, []string{f.identity.User.ID}, nil)
	navigation.Transport, navigation.Address = "", ""
	navigation.ClientURL = "https://navigation.example.test/"
	if err := f.a.store.UpdateFederationPeer(navigation); err != nil {
		t.Fatal(err)
	}
	other := testUser(t, f.a.store, "unrelated-search-user")
	denied := federationPairForTest(t, f.a.store, testStore(t), "https://unauthorized.example.test", false, []string{other.ID}, nil)
	dial := f.a.federationDial
	queryOnWire, unauthorized := atomic.Bool{}, atomic.Bool{}
	f.a.federationDial = func(ctx context.Context, peer FederationPeer, body []byte) ([]byte, error) {
		if peer.ID == denied.ID || peer.ID == navigation.ID {
			unauthorized.Store(true)
			return nil, errors.New("unexpected discovery target")
		}
		if bytes.Contains(body, []byte(`"query"`)) || bytes.Contains(body, []byte("AtLaS")) {
			queryOnWire.Store(true)
		}
		return dial(ctx, peer, body)
	}

	found := projectSearchResult(t, m, map[string]any{"query": "  AtLaS  ", "limit": 1})
	if !found.Complete || found.Resolution != "unique" || found.Selection == nil || found.Selection.ID != remote.ID || found.Selection.Server != f.peer || len(found.Items) != 1 || found.Items[0].Match != "exact" || found.Next == "" {
		t.Fatalf("expected unique exact remote match before fuzzy local match: %+v", found)
	}
	second := projectSearchResult(t, m, map[string]any{"query": "  AtLaS  ", "limit": 1, "before": found.Next})
	if !second.Complete || second.Resolution != "unique" || len(second.Items) != 1 || second.Items[0].ID != local.ID || second.Items[0].Match != "fuzzy" || second.Next != "" {
		t.Fatalf("unexpected second candidate page: %+v", second)
	}
	if queryOnWire.Load() || unauthorized.Load() || found.Items[0].ID == hidden.ID || second.Items[0].ID == hidden.ID {
		t.Fatal("project search leaked a name or an unauthorized project or server")
	}

	ref := found.Selection
	body := m.execute(t, "delegate", map[string]any{"server": ref.Server, "project": ref.ID, "agent": "codex", "request_id": chatmodel.NewID(), "message": "Check the selected project", "wait_seconds": 2}, func(approval chatmodel.ApprovalRequest) bool {
		if !strings.Contains(approval.Detail, `Project: "Atlas" (`+ref.ID+`)`) || !strings.Contains(approval.Detail, ref.Server) {
			t.Fatalf("approval did not identify the chosen server and project: %s", approval.Detail)
		}
		return true
	}).data(t)
	if !bytes.Contains(body, []byte("target confirmed")) {
		t.Fatalf("selected target did not run: %s", body)
	}

	local.Name = remote.Name
	save(f.a.store, local)
	ambiguous := projectSearchResult(t, m, map[string]any{"query": "Atlas", "limit": 1})
	if !ambiguous.Complete || ambiguous.Resolution != "ambiguous" || ambiguous.Selection != nil || ambiguous.Next == "" {
		t.Fatalf("first page incorrectly resolved same-name projects: %+v", ambiguous)
	}
	remaining := projectSearchResult(t, m, map[string]any{"query": "Atlas", "limit": 1, "before": ambiguous.Next})
	if remaining.Resolution != "ambiguous" || len(remaining.Items) != 1 || ambiguous.Items[0].Server == remaining.Items[0].Server {
		t.Fatalf("same-name projects were not separately addressable: %+v / %+v", ambiguous, remaining)
	}
	for _, tc := range []struct{ query, server, resolution string }{
		{"Atlas", "local", "unique"},
		{"Atla", "", "fuzzy"},
		{"Manual", "", "read_only"},
		{"Missing", "", "not_found"},
	} {
		target := projectSearchResult(t, m, map[string]any{"query": tc.query, "server": tc.server})
		if !target.Complete || target.Resolution != tc.resolution || (target.Selection != nil) != (tc.resolution == "unique") {
			t.Fatalf("%s on %s: %+v", tc.query, tc.server, target)
		}
	}
}

func TestFederationCodeModeProjectSearchReportsPartialDirectories(t *testing.T) {
	t.Parallel()
	f := remoteFixtureForTest(t, &fakeRunner{})
	m := newFederationCodeModeFixture(t, f)
	unavailable := federationPairForTest(t, f.a.store, testStore(t), "https://offline.example.test", false, []string{f.identity.User.ID}, nil)
	notReady := federationPairForTest(t, f.a.store, testStore(t), "https://tailnet.example.test", false, []string{f.identity.User.ID}, nil)
	notReady.Transport = "tailscale"
	if err := f.a.store.UpdateFederationPeer(notReady); err != nil {
		t.Fatal(err)
	}
	// 老端不认识分页请求时降级到同一条经签名的旧查询。
	dial := f.a.federationDial
	key, err := f.b.store.federationKey()
	if err != nil {
		t.Fatal(err)
	}
	var legacyCalls atomic.Int32
	f.a.federationDial = func(ctx context.Context, peer FederationPeer, wire []byte) ([]byte, error) {
		if peer.ID == unavailable.ID {
			return nil, errors.New("fixture offline")
		}
		var request federationMessage
		if err := json.Unmarshal(wire, &request); err != nil {
			return nil, err
		}
		if request.Agent != nil {
			switch request.Agent.Operation {
			case federationProjectsPage:
				return (federationMessage{Version: request.Version, From: request.To, To: request.From, Action: request.Action,
					Nonce: request.Nonce, SentAt: time.Now().UnixMilli(), Active: true, Response: true,
					Agent: &federationAgentPayload{Operation: request.Agent.Operation, Error: federationUnknownOperation}}).encode(key)
			case "projects":
				legacyCalls.Add(1)
			}
		}
		return dial(ctx, peer, wire)
	}

	query := map[string]any{"query": "Example"}
	result := projectSearchResult(t, m, query)
	if result.Complete || result.Resolution != "incomplete" || result.Selection != nil || len(result.Items) != 2 || result.IssueCount != 2 || legacyCalls.Load() != 1 {
		t.Fatalf("unexpected partial results: %+v", result)
	}
	issues := map[string]string{}
	for _, issue := range result.Issues {
		issues[issue.Server] = issue.Reason
	}
	if issues[unavailable.ID] != "directory_unavailable" || issues[notReady.ID] != "route_unavailable" {
		t.Fatalf("failures were not attributed to their servers: %+v", result.Issues)
	}
	list := projectSearchResult(t, m, map[string]any{})
	if list.Complete || len(list.Items) != 2 || list.Resolution != "" || list.Selection != nil {
		t.Fatalf("unfiltered directory has incorrect completeness: %+v", list)
	}
	query["server"] = f.peer
	scoped := projectSearchResult(t, m, query)
	if !scoped.Complete || scoped.Selection == nil || scoped.Selection.Server != f.peer || len(scoped.Items) != 1 {
		t.Fatalf("single server search included unrelated failures: %+v", scoped)
	}
}

func TestFederationCodeModeProjectSearchDoesNotResolveWhenDirectoryAdded(t *testing.T) {
	t.Parallel()
	f := remoteFixtureForTest(t, &fakeRunner{})
	root, ok := f.a.store.getSession(f.origin)
	if !ok {
		t.Fatal("parent chat not found")
	}
	local, err := f.a.store.Project(root.ProjectID)
	if err != nil {
		t.Fatal(err)
	}
	local.Name, local.Members = "Different project", []string{f.identity.User.ID}
	if _, err := f.a.store.SaveProject(local); err != nil {
		t.Fatal(err)
	}
	other := testUser(t, f.a.store, "new-directory-test-user")
	added := federationPairForTest(t, f.a.store, testStore(t), "https://new-directory.example.test", false, []string{other.ID}, nil)
	m := newFederationCodeModeFixture(t, f)
	dial := f.a.federationDial
	var changed atomic.Bool
	f.a.federationDial = func(ctx context.Context, peer FederationPeer, wire []byte) ([]byte, error) {
		if peer.ID == added.ID {
			t.Error("new directory was not in the authorized scope at search start")
			return nil, errors.New("unexpected discovery target")
		}
		result, err := dial(ctx, peer, wire)
		if err == nil && changed.CompareAndSwap(false, true) {
			added.Users = []string{f.identity.User.ID}
			err = f.a.store.UpdateFederationPeer(added)
		}
		return result, err
	}
	result := projectSearchResult(t, m, map[string]any{"query": "Example"})
	if result.Complete || result.Resolution != "incomplete" || result.Selection != nil || len(result.Items) != 1 || result.Items[0].Server != f.peer || result.IssueCount != 1 || len(result.Issues) != 1 || result.Issues[0].Server != added.ID {
		t.Fatalf("search resolved against an obsolete set of directories: %+v", result)
	}
	result = projectSearchResult(t, m, map[string]any{"query": "Example", "server": f.peer})
	if !result.Complete || result.Resolution != "unique" || result.Selection == nil || result.Selection.Server != f.peer {
		t.Fatalf("the newly authorized directory is outside scoped search: %+v", result)
	}
}

func TestFederationCodeModeProjectSearchDiscardsRevokedDirectory(t *testing.T) {
	t.Parallel()
	f := remoteFixtureForTest(t, &fakeRunner{})
	m := newFederationCodeModeFixture(t, f)
	other := testUser(t, f.a.store, "revocation-search-user")
	dial := f.a.federationDial
	f.a.federationDial = func(ctx context.Context, peer FederationPeer, wire []byte) ([]byte, error) {
		result, err := dial(ctx, peer, wire)
		if err == nil {
			peer.Users = []string{other.ID}
			err = f.a.store.UpdateFederationPeer(peer)
		}
		return result, err
	}
	result := projectSearchResult(t, m, map[string]any{"query": "Example"})
	if result.Complete || result.Resolution != "incomplete" || result.Selection != nil || result.IssueCount != 1 || len(result.Issues) != 0 || len(result.Items) != 1 || result.Items[0].Server != localAgentServer {
		t.Fatalf("revoked search yielded a selection or exposed the remote directory: %+v", result)
	}
}
