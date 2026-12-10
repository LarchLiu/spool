package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"

	"github.com/egoist/mygo"
)

// 通过真实设置页面和原生桥验证 Library，不启动 MCP 或模型推理。
func (p *panel) probeLibrarySettings(ctx context.Context, view *mygo.WebView, report string) error {
	page := view.Page()
	// 显式表达式避免 MyGo 先试编译语句为表达式，产生驱动器自身的 SyntaxError 事件。
	expression := func(script string) string { return "(async () => {\n" + script + "\n})()" }
	eval := func(script string) (any, error) { return page.EvalContext(ctx, expression(script)) }
	wait := func(script string) error { return waitChatScript(ctx, page, expression(script)) }
	directory := filepath.Join(filepath.Dir(p.service.Store.DatabasePath()), "smoke-skill")
	if err := os.MkdirAll(filepath.Join(directory, "scripts"), 0700); err != nil {
		return err
	}
	for name, body := range map[string]string{
		"SKILL.md":         "---\nname: imported-check\ndescription: Inspect only when needed\n---\nImported instructions\n",
		"scripts/check.sh": "#!/bin/sh\nexit 0\n",
	} {
		if err := os.WriteFile(filepath.Join(directory, name), []byte(body), 0700); err != nil {
			return err
		}
	}
	steps := []struct{ name, script, ready string }{
		{"打开 Library", `document.querySelector('[data-section="Library"]').click();
			window.smokeLibraryErrors = [];
			const originalError = console.error.bind(console);
			console.error = (...args) => { smokeLibraryErrors.push('console.error'); originalError(...args); };
			window.addEventListener('error', event => smokeLibraryErrors.push(event.message));
			window.addEventListener('unhandledrejection', () => smokeLibraryErrors.push('unhandled rejection'));
			window.smokeSetTextarea = (input, value) => { Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, 'value').set.call(input, value); input.dispatchEvent(new Event('input', {bubbles: true})); };`, `return smokeSettingsReady('Library');`},
		{"新增 MCP", `document.querySelector('[data-page="Library"] [data-new-entity]').click();`, `return !!document.querySelector('[data-page="Library"] textarea');`},
		{"填写 MCP", `const section = document.querySelector('[data-page="Library"]'); smokeSetInput(section.querySelector('input'), 'Smoke MCP'); smokeSetTextarea(section.querySelector('textarea'), '{"transport":"stdio","command":"spool-smoke-no-mcp"}');`, `return document.querySelector('[data-page="Library"] input').value === 'Smoke MCP';`},
		{"保存 MCP", `document.querySelector('[data-page="Library"] form').requestSubmit();`, `return (await mygo.call('DesktopSettings.Snapshot')).library.length === 1 && smokeSettingsReady('Library', '.settings-back');`},
		{"新增 Skill", `const section = document.querySelector('[data-page="Library"]'); section.querySelector('.settings-back').click();`, `return !!document.querySelector('[data-page="Library"] .settings-list');`},
		{"切换 Skills", `document.querySelectorAll('[data-page="Library"] .settings-actions button')[1].click();`, `return document.querySelectorAll('[data-page="Library"] .settings-actions button')[1].getAttribute('aria-pressed') === 'true';`},
		{"打开 Skill 编辑器", `document.querySelector('[data-page="Library"] [data-new-entity]').click();`, `return !!document.querySelector('[data-page="Library"] textarea');`},
		{"填写不同的显示名", `const section = document.querySelector('[data-page="Library"]'); smokeSetInput(section.querySelector('input'), '项目检查'); smokeSetInput(section.querySelectorAll('input')[1], '显示描述'); smokeSetTextarea(section.querySelector('textarea'), '---\nname: project-check\ndescription: Native description\n---\nOn-demand instructions\n');`, `return document.querySelector('[data-page="Library"] input').value === '项目检查';`},
		{"保存 Skill", `document.querySelector('[data-page="Library"] form').requestSubmit();`, `return (await mygo.call('DesktopSettings.Snapshot')).library.length === 2 && smokeSettingsReady('Library', '.settings-back');`},
		{"导入完整目录", fmt.Sprintf(`smokeSetInput(document.querySelectorAll('[data-page="Library"] input')[2], %q);`, directory), `return document.querySelector('[data-page="Library"] textarea').disabled;`},
		{"保存导入", `document.querySelector('[data-page="Library"] form').requestSubmit();`, `const snapshot = await mygo.call('DesktopSettings.Snapshot'); const id = snapshot.library.find(item => item.kind === 'skill').id; const detail = (await mygo.call('DesktopSettings.Execute', {kind: 'read-library', target: id})).library_detail; return detail.skill.name === 'imported-check' && detail.skill.files.some(file => file.path === 'scripts/check.sh' && file.executable) && !document.querySelector('[data-page="Library"] textarea').disabled && smokeSettingsReady('Library', '.settings-back');`},
		{"编辑导入正文", `smokeSetTextarea(document.querySelector('[data-page="Library"] textarea'), '---\nname: imported-check\ndescription: Inspect only when needed\n---\nUpdated on-demand instructions\n');`, `return document.querySelector('[data-page="Library"] textarea').value.includes('Updated');`},
		{"保存并保留其他资源", `document.querySelector('[data-page="Library"] form').requestSubmit();`, `const snapshot = await mygo.call('DesktopSettings.Snapshot'); const id = snapshot.library.find(item => item.kind === 'skill').id; const detail = (await mygo.call('DesktopSettings.Execute', {kind: 'read-library', target: id})).library_detail; return detail.skill.files.some(file => file.path === 'scripts/check.sh' && file.executable) && atob(detail.skill.files.find(file => file.path === 'SKILL.md').content).includes('Updated') && smokeSettingsReady('Library', '.settings-back');`},
		{"打开项目", `document.querySelector('[data-section="Projects"]').click();`, `return smokeSettingsReady('Projects');`},
		{"重开项目编辑器", `const section = document.querySelector('[data-page="Projects"]'); section.querySelector('.settings-back')?.click();`, `return !!document.querySelector('[data-page="Projects"] .settings-list-item');`},
		{"选择项目", `document.querySelector('[data-page="Projects"] .settings-list-item').click();`, `return document.querySelectorAll('[data-page="Projects"] .settings-check-list input').length === 2;`},
		{"绑定两类资源", `document.querySelectorAll('[data-page="Projects"] .settings-check-list input').forEach(input => input.click());`, `return [...document.querySelectorAll('[data-page="Projects"] .settings-check-list input')].every(input => input.checked);`},
		{"保存项目绑定", `document.querySelector('[data-page="Projects"] form').requestSubmit();`, `const project = (await mygo.call('DesktopSettings.Snapshot')).projects[0]; return project.library_bindings.mcps.length === 1 && project.library_bindings.skills.length === 1 && smokeSettingsReady('Projects', '.settings-back');`},
	}
	for _, step := range steps {
		if _, err := eval(step.script); err != nil {
			return fmt.Errorf("%s: %w", step.name, err)
		}
		if err := wait(step.ready); err != nil {
			return fmt.Errorf("%s: %w", step.name, err)
		}
	}
	if image, err := view.CapturePage(); err != nil {
		return err
	} else if err := os.WriteFile(report+"-library-project.png", image, 0600); err != nil {
		return err
	}
	// 保存后重新打开，确认绑定不是仅存在于前端草稿。
	for _, script := range []string{
		`document.querySelector('[data-page="Projects"] .settings-back').click();`,
		`document.querySelector('[data-page="Projects"] .settings-list-item').click();`,
	} {
		if _, err := eval(script); err != nil {
			return err
		}
	}
	if err := wait(`return [...document.querySelectorAll('[data-page="Projects"] .settings-check-list input')].filter(input => input.checked).length === 2;`); err != nil {
		return err
	}
	if _, err := eval(`document.querySelectorAll('[data-page="Projects"] .settings-check-list input').forEach(input => input.click());`); err != nil {
		return err
	}
	if _, err := eval(`document.querySelector('[data-page="Projects"] form').requestSubmit();`); err != nil {
		return err
	}
	if err := wait(`const bindings = (await mygo.call('DesktopSettings.Snapshot')).projects[0].library_bindings; return bindings.mcps.length === 0 && bindings.skills.length === 0 && smokeSettingsReady('Projects', '.settings-back');`); err != nil {
		return err
	}
	if _, err := eval(`document.querySelector('[data-section="Library"]').click();`); err != nil {
		return err
	}
	if err := wait(`return smokeSettingsReady('Library', '.settings-back');`); err != nil {
		return err
	}
	if image, err := view.CapturePage(); err != nil {
		return err
	} else if err := os.WriteFile(report+"-library-skill.png", image, 0600); err != nil {
		return err
	}
	for _, kind := range []string{"skill", "mcp"} {
		if kind == "mcp" {
			if _, err := eval(`document.querySelectorAll('[data-page="Library"] .settings-actions button')[0].click();`); err != nil {
				return err
			}
			if err := wait(`return !!document.querySelector('[data-page="Library"] .settings-list-item');`); err != nil {
				return err
			}
			if _, err := eval(`document.querySelector('[data-page="Library"] .settings-list-item').click();`); err != nil {
				return err
			}
			if err := wait(`return smokeSettingsReady('Library', '.settings-back');`); err != nil {
				return err
			}
		}
		if _, err := eval(`document.querySelector('[data-page="Library"] form > button[type="button"]').click();`); err != nil {
			return err
		}
		if err := wait(fmt.Sprintf(`return !(await mygo.call('DesktopSettings.Snapshot')).library.some(item => item.kind === %q) && smokeSettingsReady('Library');`, kind)); err != nil {
			return err
		}
	}
	_, err := eval(`const visibleErrors = [...document.querySelectorAll('.settings-error')].filter(element => element.getClientRects().length).map(element => element.textContent.slice(0, 512)); if (window.smokeLibraryErrors.length || visibleErrors.length) throw new Error('Library 页面出现错误: ' + JSON.stringify({events: window.smokeLibraryErrors, visibleErrors}));`)
	return err
}
