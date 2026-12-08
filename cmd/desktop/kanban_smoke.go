package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/egoist/mygo"
	"spool/internal/workspace"
)

// Exercise both board-window actions in the system WebView, with smoke-owned
// accounts, threads and sessions. No provider is started by opening a draft.
func (p *panel) smokeKanbanOnly(report string, result chan<- error) {
	ctx, cancel := context.WithTimeout(context.Background(), 65*time.Second)
	defer cancel()
	err := p.probeDesktopKanban(ctx)
	if err == nil {
		body, _ := json.Marshal(map[string]any{"scope": "kanban", "native": true, "board_opens_local_draft": true,
			"draft_can_remove_item": true, "opening_draft_does_not_persist": true, "board_opens_existing_chat": true})
		err = os.WriteFile(report, body, 0600)
	}
	result <- err
	mygo.App.Quit()
}

func (p *panel) probeDesktopKanban(ctx context.Context) error {
	store := p.service.Store
	user, err := store.SaveUser(workspace.UserInput{Username: "kanban-smoke", Password: "kanban-smoke-password", Nickname: "Kanban Smoke"})
	if err != nil {
		return err
	}
	if err := store.SaveUIPreferences(user.ID, workspace.UIPreferences{Theme: "light", Language: "en"}); err != nil {
		return err
	}
	directory := filepath.Join(store.Root(), "kanban-project")
	if err := os.Mkdir(directory, 0700); err != nil {
		return err
	}
	project, err := store.SaveProject(workspace.Project{Name: "Kanban Fixture", Path: directory, Members: []string{user.ID}})
	if err != nil {
		return err
	}
	var chat *desktopServerChat
	if err := p.rendererSmokeUI(ctx, func() error {
		chat = p.serverChats[localDesktopServer]
		if chat == nil || chat.view == nil {
			return fmt.Errorf("missing main chat WebView")
		}
		return nil
	}); err != nil {
		return err
	}
	main := chat.view.Page()
	if err := openSmokeLogin(ctx, main); err != nil {
		return err
	}
	if _, err := main.EvalContext(ctx, `
		const form = document.querySelector('input[name="username"]').form;
		const set = Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value').set;
		for (const [name, value] of Object.entries({username:'kanban-smoke', password:'kanban-smoke-password'})) {
			const input = form.elements.namedItem(name); set.call(input, value);
			input.dispatchEvent(new Event('input', {bubbles:true}));
		}
		form.requestSubmit();`); err != nil {
		return err
	}
	if err := waitChatScript(ctx, main, `return !!document.querySelector('.composer textarea');`); err != nil {
		return err
	}
	value, err := main.EvalContext(ctx, fmt.Sprintf(`
		const me = await (await fetch('/api/me')).json();
		const post = async (path, body) => {
			const response = await fetch('/api'+path, {method:'POST', headers:{'Content-Type':'application/json','X-CSRF-Token':me.csrf},body:JSON.stringify(body)});
			if (!response.ok) throw new Error(await response.text());
			return response.json();
		};
		const thread = await post('/project-plugins/%s/kanban/items', {title:'Native board requirement', status:'ready'});
		const chat = await post('/chats', {project_id:%q, backend:'codex', kanban_item_id:thread.id});
		return JSON.stringify({thread:thread.id, chat:chat.id});`, project.ID, project.ID))
	if err != nil {
		return err
	}
	var fixture struct{ Thread, Chat string }
	if err := json.Unmarshal([]byte(fmt.Sprint(value)), &fixture); err != nil {
		return err
	}
	var board *mygo.Window
	if err := p.rendererSmokeUI(ctx, func() error {
		p.openProjectPlugin(localDesktopServer, chat, projectPluginRequest{ID: "kanban", Project: project.ID, Account: user.ID, Thread: fixture.Thread})
		board = chat.projectPlugins["kanban:"+user.ID+":"+project.ID]
		if board == nil {
			return fmt.Errorf("missing board window")
		}
		return nil
	}); err != nil {
		return err
	}
	page := board.Page()
	boardReady, cancelReady := context.WithTimeout(ctx, 12*time.Second)
	err = waitChatScript(boardReady, page, fmt.Sprintf(`return !!document.querySelector('section a[href*=%q]');`, fixture.Chat))
	cancelReady()
	if err != nil {
		detail, _ := page.EvalContext(ctx, `return document.body.innerText.slice(-5000);`)
		return fmt.Errorf("board details: %w; page=%v", err, detail)
	}
	clickNew := func() error {
		_, err := page.EvalContext(ctx, fmt.Sprintf(`const section = document.querySelector('section a[href*=%q]').closest('section'); [...section.querySelectorAll('button')].at(-1).click();`, fixture.Chat))
		return err
	}
	if err := clickNew(); err != nil {
		return err
	}
	if err := waitChatScript(ctx, main, `return document.querySelector('.kanban-reference-chip')?.textContent.includes('#1 Native board requirement') && !!document.querySelector('.kanban-reference-chip button') && document.querySelector('.composer textarea').value === '';`); err != nil {
		return fmt.Errorf("board new-chat action: %w", err)
	}
	if _, err := main.EvalContext(ctx, `document.querySelector('.kanban-reference-chip button').click();`); err != nil {
		return err
	}
	if err := waitChatScript(ctx, main, `return !document.querySelector('.kanban-reference-header');`); err != nil {
		return fmt.Errorf("remove draft context: %w", err)
	}
	if err := waitChatScript(ctx, main, `const navigation = await (await fetch('/api/navigation')).json(); return navigation.chats.length === 1;`); err != nil {
		return fmt.Errorf("opening a draft persisted an empty chat: %w", err)
	}
	// The same still-open board must be able to open an established chat after
	// the draft was cancelled, and open another draft after that chat.
	if _, err := page.EvalContext(ctx, fmt.Sprintf(`document.querySelector('a[href*=%q]').click();`, fixture.Chat)); err != nil {
		return err
	}
	if err := waitChatScript(ctx, main, `return document.querySelector('.kanban-reference-chip')?.textContent.includes('#1 Native board requirement') && !document.querySelector('.kanban-reference-chip button');`); err != nil {
		return fmt.Errorf("board existing-chat action: %w", err)
	}
	if err := clickNew(); err != nil {
		return err
	}
	if err := waitChatScript(ctx, main, `return !!document.querySelector('.kanban-reference-chip button');`); err != nil {
		return fmt.Errorf("repeat board new-chat action: %w", err)
	}
	return nil
}
