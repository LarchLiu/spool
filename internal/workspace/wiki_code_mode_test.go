package workspace

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"spool/internal/builtinskills"
	"spool/internal/model"
	"spool/internal/taskflow"
)

func TestWikiSkillCodeModeReturnsBundledInstructionsOnly(t *testing.T) {
	s := testStore(t)
	u := testUser(t, s, "wiki-skill")
	p := testProject(t, s, u)
	grant := codeModeProjectTestGrant(t, s, u, p)
	a := &App{store: s}
	a.agentMCP.executing = map[string]bool{}
	const projectContent = "A repository file cannot replace the bundled Wiki skill."
	fakeSkill := filepath.Join(p.Path, "SKILL.md")
	if err := os.WriteFile(fakeSkill, []byte(projectContent), 0600); err != nil {
		t.Fatal(err)
	}

	for _, action := range []string{"ask", "assess", "create", "update", "revise", "regenerate"} {
		t.Run(action, func(t *testing.T) {
			args := json.RawMessage(fmt.Sprintf(`{"action":%q}`, action))
			out, err := a.wikiSkillCodeModeCapability(grant).Call(t.Context(), args)
			if err != nil {
				t.Fatal(err)
			}
			encoded, err := json.Marshal(out)
			if err != nil || len(encoded) > 64<<10 {
				t.Fatalf("Wiki skill bridge response is %d bytes (limit 64 KiB): %v", len(encoded), err)
			}
			// The full payload must survive the bounded JavaScript bridge and be
			// returned to the agent in a normal execute result, not just fit in Go.
			code, err := json.Marshal(map[string]string{"code": `return await api.call("wiki.skill", ` + string(args) + `);`})
			if err != nil {
				t.Fatal(err)
			}
			result, err := a.executeCodeMode(t.Context(), grant, code)
			if err != nil {
				t.Fatal(err)
			}
			var got codeModeWikiSkill
			if err := json.Unmarshal(result, &got); err != nil {
				t.Fatal(err)
			}
			bundled, err := builtinskills.WikiInstructions(action)
			if err != nil {
				t.Fatal(err)
			}
			if got.Action != action || !strings.HasSuffix(got.Instructions, bundled) || strings.Contains(got.Instructions, projectContent) {
				t.Fatal("execute did not return the bundled instructions for the selected action")
			}
		})
	}

	files, err := os.ReadDir(p.Path)
	if err != nil || len(files) != 1 || files[0].Name() != "SKILL.md" {
		t.Fatalf("loading instructions changed project files: %v, %v", files, err)
	}
	if got, err := os.ReadFile(fakeSkill); err != nil || string(got) != projectContent {
		t.Fatalf("loading instructions modified the project skill file: %q, %v", got, err)
	}
	if chats, err := s.UserSessions(u.ID, p.ID); err != nil || len(chats) != 1 || chats[0].ID != grant.chat {
		t.Fatalf("loading instructions started another project chat: %v, %v", chats, err)
	}
}

func TestWikiSkillCodeModePlanAndProjectScope(t *testing.T) {
	s := testStore(t)
	owner := testUser(t, s, "wiki-owner")
	u := testUser(t, s, "wiki-member")
	p := testProject(t, s, owner, u)
	grant := codeModeProjectTestGrant(t, s, u, p)
	a := &App{store: s}
	a.agentMCP.executing = map[string]bool{}
	const query = `{"query":"wiki.skill","include_schema":true}`
	assertActions := func(grant agentMCPGrant, want []string) {
		t.Helper()
		found, err := a.searchCodeMode(grant, json.RawMessage(query))
		if err != nil || found.Total != 1 {
			t.Fatalf("discovering wiki.skill: %+v, %v", found, err)
		}
		entry := found.Capabilities[0]
		if entry.ID != "wiki.skill" || entry.Menu != codeModeWikiMenu || entry.Access != "read" {
			t.Fatalf("unexpected capability: %+v", entry)
		}
		for _, action := range []string{"ask", "assess", "create", "update", "revise", "regenerate"} {
			args := json.RawMessage(fmt.Sprintf(`{"action":%q}`, action))
			if err := validateCodeModeArguments(args, entry.InputSchema); (err == nil) != slices.Contains(want, action) {
				t.Fatalf("discovered schema accepts %q incorrectly: %v", action, err)
			}
		}
	}
	assertActions(grant, []string{"ask", "assess", "create", "update", "revise", "regenerate"})
	plan := grant
	plan.plan = true
	assertActions(plan, []string{"ask", "assess"})

	call := a.wikiSkillCodeModeCapability(plan).Call
	for _, args := range []string{
		`{}`, `{"action":"delete"}`, `{"action":"create"}`, `{"action":"update"}`, `{"action":"revise"}`, `{"action":"regenerate"}`,
		`{"action":"ask","project":"other"}`, `{"action":"ask","path":"SKILL.md"}`, `{"action":"ask","task":"user text"}`,
	} {
		if value, err := call(t.Context(), json.RawMessage(args)); err == nil || value != nil {
			t.Fatalf("Wiki skill accepted %s in plan mode", args)
		}
	}
	planCode, err := json.Marshal(map[string]string{"code": `
		const ask = await api.call('wiki.skill', {action: 'ask'});
		const assess = await api.call('wiki.skill', {action: 'assess'});
		try { await api.call('wiki.skill', {action: 'update'}); return false; }
		catch (_) { return ask.action === 'ask' && assess.action === 'assess'; }`})
	if err != nil {
		t.Fatal(err)
	}
	if result, err := a.executeCodeMode(t.Context(), plan, planCode); err != nil || string(result) != "true" {
		t.Fatalf("plan mode execute did not restrict Wiki actions: %s, %v", result, err)
	}

	plugin, err := s.createProjectPluginChat(u.ID, p.ID, model.BackendCodex, "wiki")
	if err != nil {
		t.Fatal(err)
	}
	pluginGrant := grant
	pluginGrant.chat = plugin.ID
	if got, err := a.searchCodeMode(pluginGrant, json.RawMessage(query)); err == nil || got.Total != 0 {
		t.Fatalf("Wiki plugin chat discovered the ordinary-project capability: %+v, %v", got, err)
	}
	stale := a.wikiSkillCodeModeCapability(grant)
	p.Members = []string{owner.ID}
	if _, err := s.SaveProject(p); err != nil {
		t.Fatal(err)
	}
	if got, err := a.searchCodeMode(grant, json.RawMessage(query)); err == nil || got.Total != 0 {
		t.Fatalf("removed project member discovered the capability: %+v, %v", got, err)
	}
	if _, err := stale.Call(t.Context(), json.RawMessage(`{"action":"ask"}`)); !errors.Is(err, taskflow.ErrPermission) {
		t.Fatalf("stale capability ignored project revocation: %v", err)
	}
}
