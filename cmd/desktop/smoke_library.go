package main

import (
	"context"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"

	"github.com/egoist/mygo"

	"spool/internal/library"
)

// Library retains inactive editors to preserve their drafts. Scope native smoke
// actions to the rendered editor, including Back outside its form.
const smokeLibraryEditorScript = `
	window.smokeLibraryEditor = () => [...document.querySelectorAll('[data-page="Library"] form')]
		.find(form => form.getClientRects().length)?.parentElement;
	window.smokeLibraryReady = () => smokeSettingsReady('Library') &&
		!!smokeLibraryEditor()?.querySelector('.settings-back:not(:disabled)');
`

// 保存后的原生快照可能早于 React 解除控件禁用；在同次评估中检查并点击，
// 避免系统 WebView 静默忽略继承了 fieldset 禁用状态的删除按钮。
const smokeLibraryDeleteScript = `
	const button = smokeLibraryEditor()?.querySelector('form > button[type="button"]');
	if (!smokeLibraryReady() || !button || button.matches(':disabled')) return false;
	button.click();
	return true;
`

// 通过真实设置页面和原生桥验证 Library，不启动 MCP 或模型推理。
func (p *panel) probeLibrarySettings(ctx context.Context, view *mygo.WebView, report string) error {
	page := view.Page()
	// 显式表达式避免 MyGo 先试编译语句为表达式，产生驱动器自身的 SyntaxError 事件。
	expression := func(script string) string { return "(async () => {\n" + script + "\n})()" }
	eval := func(script string) (any, error) { return page.EvalContext(ctx, expression(script)) }
	wait := func(script string) error { return waitChatScript(ctx, page, expression(script)) }
	if _, err := eval(smokeLibraryEditorScript); err != nil {
		return err
	}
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
	script, err := os.Stat(filepath.Join(directory, "scripts", "check.sh"))
	if err != nil {
		return err
	}
	// Windows does not expose POSIX executable bits. Import must preserve the
	// fixture's actual file mode, then keep that marker when SKILL.md is edited.
	executable := script.Mode()&0111 != 0
	steps := []struct{ name, script, ready string }{
		{"打开 Library", `document.querySelector('[data-section="Library"]').click();
			window.smokeLibraryErrors = [];
			const originalError = console.error.bind(console);
			console.error = (...args) => { smokeLibraryErrors.push('console.error'); originalError(...args); };
			window.addEventListener('error', event => smokeLibraryErrors.push(event.message));
			window.addEventListener('unhandledrejection', () => smokeLibraryErrors.push('unhandled rejection'));
			window.smokeSetTextarea = (input, value) => { Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, 'value').set.call(input, value); input.dispatchEvent(new Event('input', {bubbles: true})); };`, `return smokeSettingsReady('Library');`},
		{"新增 MCP", `document.querySelector('[data-page="Library"] [data-new-entity]').click();`, `return !!smokeLibraryEditor()?.querySelector('input[aria-label="MCP 启动命令"]');`},
		{"填写 MCP", `const section = smokeLibraryEditor(); smokeSetInput(section.querySelector('input'), 'Smoke MCP'); smokeSetInput(section.querySelector('input[aria-label="MCP 启动命令"]'), 'spool-smoke-no-mcp');`, `return smokeLibraryEditor().querySelector('input').value === 'Smoke MCP' && !smokeLibraryEditor().querySelector('details').open;`},
		{"保存 MCP", `smokeLibraryEditor().querySelector('form').requestSubmit();`, `return (await mygo.call('DesktopSettings.Snapshot')).library.length === 1 && smokeLibraryReady();`},
		{"新增 Skill", `smokeLibraryEditor().querySelector('.settings-back').click();`, `return !!document.querySelector('[data-page="Library"] .settings-list');`},
		{"切换 Skills", `document.querySelectorAll('[data-page="Library"] [role="tab"]')[1].click();`, `return document.querySelectorAll('[data-page="Library"] [role="tab"]')[1].getAttribute('aria-selected') === 'true';`},
		{"打开 Skill 编辑器", `document.querySelector('[data-page="Library"] [data-new-entity]').click();`, `return !!smokeLibraryEditor()?.querySelector('textarea[required]');`},
		{"填写不同的显示名", `const section = smokeLibraryEditor(); smokeSetInput(section.querySelector('input'), '项目检查'); smokeSetInput(section.querySelectorAll('input')[1], '显示描述'); smokeSetTextarea(section.querySelector('textarea'), '---\nname: project-check\ndescription: Native description\n---\nOn-demand instructions\n');`, `return smokeLibraryEditor().querySelector('input').value === '项目检查';`},
		{"保存 Skill", `smokeLibraryEditor().querySelector('form').requestSubmit();`, `return (await mygo.call('DesktopSettings.Snapshot')).library.length === 2 && smokeLibraryReady();`},
		{"导入完整目录", fmt.Sprintf(`smokeSetInput(smokeLibraryEditor().querySelectorAll('input')[2], %q);`, directory), `return smokeLibraryEditor().querySelector('textarea').disabled;`},
		{"保存导入", `smokeLibraryEditor().querySelector('form').requestSubmit();`, fmt.Sprintf(`const snapshot = await mygo.call('DesktopSettings.Snapshot'); const id = snapshot.library.find(item => item.kind === 'skill').id; const detail = (await mygo.call('DesktopSettings.Execute', {kind: 'read-library', target: id})).library_detail; return detail.skill.name === 'imported-check' && detail.skill.files.some(file => file.path === 'scripts/check.sh' && !!file.executable === %t) && !smokeLibraryEditor().querySelector('textarea').disabled && smokeLibraryReady();`, executable)},
		{"编辑导入正文", `smokeSetTextarea(smokeLibraryEditor().querySelector('textarea'), '---\nname: imported-check\ndescription: Inspect only when needed\n---\nUpdated on-demand instructions\n');`, `return smokeLibraryEditor().querySelector('textarea').value.includes('Updated');`},
		{"保存并保留其他资源", `smokeLibraryEditor().querySelector('form').requestSubmit();`, fmt.Sprintf(`const snapshot = await mygo.call('DesktopSettings.Snapshot'); const id = snapshot.library.find(item => item.kind === 'skill').id; const detail = (await mygo.call('DesktopSettings.Execute', {kind: 'read-library', target: id})).library_detail; return detail.skill.files.some(file => file.path === 'scripts/check.sh' && !!file.executable === %t) && atob(detail.skill.files.find(file => file.path === 'SKILL.md').content).includes('Updated') && smokeLibraryReady();`, executable)},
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
	if err := wait(`return smokeLibraryReady();`); err != nil {
		return err
	}
	if image, err := view.CapturePage(); err != nil {
		return err
	} else if err := os.WriteFile(report+"-library-skill.png", image, 0600); err != nil {
		return err
	}
	for _, kind := range []string{"skill", "mcp"} {
		if kind == "mcp" {
			if _, err := eval(`document.querySelectorAll('[data-page="Library"] [role="tab"]')[0].click();`); err != nil {
				return err
			}
			if err := wait(`return !!document.querySelector('[data-page="Library"] .settings-list-item');`); err != nil {
				return err
			}
			if _, err := eval(`document.querySelector('[data-page="Library"] .settings-list-item').click();`); err != nil {
				return err
			}
			if err := wait(`return smokeLibraryReady();`); err != nil {
				return err
			}
		}
		if err := wait(smokeLibraryDeleteScript); err != nil {
			return err
		}
		if err := wait(fmt.Sprintf(`return !(await mygo.call('DesktopSettings.Snapshot')).library.some(item => item.kind === %q) && smokeSettingsReady('Library');`, kind)); err != nil {
			return err
		}
	}
	if err := p.probeMCPSettingsForms(ctx, view, report); err != nil {
		return err
	}
	_, err = eval(`const visibleErrors = [...document.querySelectorAll('.settings-error')].filter(element => element.getClientRects().length).map(element => element.textContent.slice(0, 512)); if (window.smokeLibraryErrors.length || visibleErrors.length) throw new Error('Library 页面出现错误: ' + JSON.stringify({events: window.smokeLibraryErrors, visibleErrors}));`)
	return err
}

// 仅使用合成凭据驱动真实密码框；断言失败时不输出值，截图只在重开后拍摄。
func (p *panel) probeMCPSettingsForms(ctx context.Context, view *mygo.WebView, report string) error {
	page := view.Page()
	expression := func(script string) string { return "(async () => {\n" + script + "\n})()" }
	assertStored := func(expected library.MCPConfig) error {
		items, err := p.service.Store.LibraryItems()
		if err != nil {
			return err
		}
		for _, item := range items {
			if item.Name != "Form MCP" {
				continue
			}
			entry, err := p.service.Store.LibraryItem(item.ID)
			if err != nil {
				return err
			}
			actual := entry.MCP
			if actual == nil {
				return fmt.Errorf("MCP 表单未保存连接配置")
			}
			connectionMatches := actual.Transport == expected.Transport && actual.Command == expected.Command && actual.URL == expected.URL
			if !connectionMatches || !slices.Equal(actual.Args, expected.Args) || !maps.Equal(actual.Env, expected.Env) || !maps.Equal(actual.Headers, expected.Headers) {
				return fmt.Errorf("MCP 表单保存结果不匹配，凭据值已省略（连接=%t，参数=%t，环境变量=%t，请求头=%t，请求头数量=%d/%d）", connectionMatches, slices.Equal(actual.Args, expected.Args), maps.Equal(actual.Env, expected.Env), maps.Equal(actual.Headers, expected.Headers), len(actual.Headers), len(expected.Headers))
			}
			return nil
		}
		return fmt.Errorf("MCP 表单条目未保存")
	}
	httpConfig := func(token string, api, keep bool) *library.MCPConfig {
		config := &library.MCPConfig{Transport: "http", URL: "https://example.test/mcp", Headers: map[string]string{}}
		if token != "" {
			config.Headers["Authorization"] = "Bearer " + token
		}
		if api {
			config.Headers["X-API-Key"] = "fixture-api"
		}
		if keep {
			config.Headers["X-Keep"] = "fixture-keep"
		}
		return config
	}
	stdioConfig := func(token string, keep bool) *library.MCPConfig {
		config := &library.MCPConfig{Transport: "stdio", Command: "spool-smoke-no-mcp", Args: []string{"two words", ""}, Env: map[string]string{"TOKEN": token}}
		if keep {
			config.Env["KEEP"] = "fixture-keep"
		}
		return config
	}
	const saved = `return smokeLibraryReady() && [...smokeLibraryEditor().querySelectorAll('input[type="password"]')].every(input => input.value === '');`
	steps := []struct {
		name, script, ready string
		expected            *library.MCPConfig
	}{
		{"准备表单驱动", `window.smokeMCPSection = smokeLibraryEditor;
			window.smokeMCPInput = (label, value) => { const input = smokeMCPSection().querySelector('input[aria-label="' + label + '"]'); if (!input) throw new Error('MCP input missing: ' + label); smokeSetInput(input, value); };
			window.smokeMCPClick = text => { const button = [...smokeMCPSection().querySelectorAll('button')].find(button => button.textContent.trim() === text); if (!button) throw new Error('MCP button missing: ' + text); button.click(); };
			window.smokeMCPRow = key => [...smokeMCPSection().querySelectorAll('.settings-mcp-row')].find(row => row.querySelector('input')?.value === key);
			// 将修改和提交分到不同浏览器事件周期，等待 React 的按钮更新先提交。
			window.smokeMCPSubmit = async () => { await new Promise(resolve => setTimeout(resolve, 0)); smokeMCPSection().querySelector('form').requestSubmit(); await new Promise(resolve => setTimeout(resolve, 0)); };`, `return !!document.querySelector('[data-page="Library"] [data-new-entity]');`, nil},
		{"新增 HTTP MCP", `document.querySelector('[data-page="Library"] [data-new-entity]').click();`, `return !!smokeMCPSection()?.querySelector('input[aria-label="MCP 启动命令"]');`, nil},
		{"选择 HTTP", `smokeMCPSection().querySelector('button[aria-label="连接方式"]').click();`, `return !!document.querySelector('[role="option"][data-value="http"]');`, nil},
		{"应用 HTTP 方式", `document.querySelector('[role="option"][data-value="http"]').click();`, `return !!smokeMCPSection().querySelector('input[aria-label="Bearer Token"]');`, nil},
		{"填写 HTTP Token", `smokeSetInput(smokeMCPSection().querySelector('input'), 'Form MCP'); smokeMCPInput('MCP 服务地址', 'https://example.test/mcp'); smokeMCPInput('Bearer Token', 'Bearer fixture-token'); smokeMCPClick('添加请求头');`, `return !!smokeMCPSection().querySelector('input[aria-label="请求头名称 1"]');`, nil},
		{"填写请求头", `smokeMCPInput('请求头名称 1', 'X-API-Key'); smokeMCPInput('请求头值 1', 'fixture-api'); smokeMCPClick('添加请求头');`, `return !!smokeMCPSection().querySelector('input[aria-label="请求头名称 2"]');`, nil},
		{"保存表单凭据", `smokeMCPInput('请求头名称 2', 'X-Keep'); smokeMCPInput('请求头值 2', 'fixture-keep'); await smokeMCPSubmit();`, saved, httpConfig("fixture-token", true, true)},
		{"返回 MCP 列表", `smokeMCPSection().querySelector('.settings-back').click();`, `return !!document.querySelector('[data-page="Library"] .settings-list-item');`, nil},
		{"重开并确认不回显", `document.querySelector('[data-page="Library"] .settings-list-item').click();`, saved, httpConfig("fixture-token", true, true)},
		{"截取已清空的密码框", `if (smokeMCPSection().querySelector('details').open || smokeMCPSection().querySelector('textarea').value || smokeMCPSection().querySelector('input[aria-label="Bearer Token"]').type !== 'password') throw new Error('MCP form did not reopen safely'); smokeMCPSection().querySelector('input[aria-label="MCP 服务地址"]').scrollIntoView({block: 'center'});`, saved, nil},
		{"单项替换 Token", `smokeMCPInput('Bearer Token', 'fixture-updated'); await smokeMCPSubmit();`, saved, httpConfig("fixture-updated", true, true)},
		{"清除 Token 保留其他请求头", `smokeMCPClick('清除已保存 Token'); await smokeMCPSubmit();`, saved, httpConfig("", true, true)},
		{"删除单个请求头", `smokeMCPSection().querySelector('button[aria-label="移除凭据 X-API-Key"]').click(); await smokeMCPSubmit();`, saved, httpConfig("", false, true)},
		{"非法 JSON 保留草稿", `smokeMCPSection().querySelector('summary').click(); smokeSetTextarea(smokeMCPSection().querySelector('textarea'), 'broken-json'); smokeMCPClick('应用到表单');`, `return smokeMCPSection().querySelector('textarea').value === 'broken-json' && smokeMCPSection().querySelector('.settings-error')?.textContent.includes('MCP 配置无效');`, httpConfig("", false, true)},
		{"丢弃非法 JSON", `smokeMCPClick('丢弃 JSON');`, `return smokeMCPSection().querySelector('textarea').value === '' && !smokeMCPSection().querySelector('.settings-error');`, nil},
		{"确认高级 JSON 替换", `smokeMCPInput('MCP 服务地址', 'https://example.test/unsaved'); smokeSetTextarea(smokeMCPSection().querySelector('textarea'), '{"transport":"http","url":"https://example.test/json","headers":{}}'); smokeMCPClick('应用到表单');`, `return [...smokeMCPSection().querySelectorAll('button')].some(button => button.textContent.trim() === '确认 JSON 替换');`, nil},
		{"取消 JSON 替换保留表单", `smokeMCPClick('取消');`, `return smokeMCPSection().querySelector('input[aria-label="MCP 服务地址"]').value === 'https://example.test/unsaved' && smokeMCPSection().querySelector('textarea').value.includes('headers') && ![...smokeMCPSection().querySelectorAll('button')].some(button => button.textContent.trim() === '确认 JSON 替换');`, httpConfig("", false, true)},
		{"再次请求 JSON 替换", `smokeMCPClick('应用到表单');`, `return [...smokeMCPSection().querySelectorAll('button')].some(button => button.textContent.trim() === '确认 JSON 替换');`, nil},
		{"明确应用 JSON", `smokeMCPClick('确认 JSON 替换');`, `return smokeMCPSection().querySelector('textarea').value === '' && smokeMCPSection().querySelector('input[aria-label="MCP 服务地址"]').value === 'https://example.test/json';`, nil},
		{"保存 JSON 整组清除", `await smokeMCPSubmit();`, saved, &library.MCPConfig{Transport: "http", URL: "https://example.test/json"}},
		{"准备传输切换的已保存 Token", `smokeMCPInput('MCP 服务地址', 'https://example.test/mcp'); smokeMCPInput('Bearer Token', 'fixture-switch'); await smokeMCPSubmit();`, saved, httpConfig("fixture-switch", false, false)},
		{"切换为本机命令", `smokeMCPSection().querySelector('button[aria-label="连接方式"]').click();`, `return !!document.querySelector('[role="option"][data-value="stdio"]');`, nil},
		{"填写本机命令", `document.querySelector('[role="option"][data-value="stdio"]').click();`, `return !!smokeMCPSection().querySelector('input[aria-label="MCP 启动命令"]');`, nil},
		{"添加参数", `smokeMCPInput('MCP 启动命令', 'spool-smoke-no-mcp'); smokeMCPClick('添加参数');`, `return !!smokeMCPSection().querySelector('input[aria-label="参数 1"]');`, nil},
		{"保留空参数", `smokeMCPInput('参数 1', 'two words'); smokeMCPClick('添加参数');`, `return !!smokeMCPSection().querySelector('input[aria-label="参数 2"]');`, nil},
		{"添加环境变量", `smokeMCPClick('添加环境变量');`, `return !!smokeMCPSection().querySelector('input[aria-label="环境变量名称 1"]');`, nil},
		{"填写环境变量 Token", `smokeMCPInput('环境变量名称 1', 'TOKEN'); smokeMCPInput('环境变量值 1', 'fixture-env'); smokeMCPClick('添加环境变量');`, `return !!smokeMCPSection().querySelector('input[aria-label="环境变量名称 2"]');`, nil},
		{"填完环境变量草稿", `smokeMCPInput('环境变量名称 2', 'KEEP'); smokeMCPInput('环境变量值 2', 'fixture-keep'); smokeMCPSection().querySelector('button[aria-label="连接方式"]').click();`, `return !!document.querySelector('[role="option"][data-value="http"]');`, nil},
		{"切回 HTTP 恢复原配置", `document.querySelector('[role="option"][data-value="http"]').click();`, `return smokeMCPSection().querySelector('input[aria-label="MCP 服务地址"]')?.value === 'https://example.test/mcp' && !!smokeMCPRow('Authorization');`, httpConfig("fixture-switch", false, false)},
		{"重新选择 stdio", `smokeMCPSection().querySelector('button[aria-label="连接方式"]').click();`, `return !!document.querySelector('[role="option"][data-value="stdio"]');`, nil},
		{"恢复 stdio 的未保存草稿", `document.querySelector('[role="option"][data-value="stdio"]').click();`, `return smokeMCPSection().querySelector('input[aria-label="参数 1"]')?.value === 'two words' && smokeMCPSection().querySelector('input[aria-label="参数 2"]').value === '' && smokeMCPRow('TOKEN').querySelector('input[type="password"]').value === 'fixture-env' && smokeMCPRow('KEEP').querySelector('input[type="password"]').value === 'fixture-keep';`, nil},
		{"保存 stdio 并清除 HTTP 凭据", `await smokeMCPSubmit();`, saved, stdioConfig("fixture-env", true)},
		{"单项替换环境变量", `smokeSetInput(smokeMCPRow('TOKEN').querySelector('input[type="password"]'), 'fixture-env-updated'); await smokeMCPSubmit();`, saved, stdioConfig("fixture-env-updated", true)},
		{"明确设置空环境变量", `const row = smokeMCPRow('TOKEN'); [...row.querySelectorAll('button')].find(button => button.textContent.trim() === '空值').click(); await smokeMCPSubmit();`, saved, stdioConfig("", true)},
		{"删除单个环境变量", `smokeMCPSection().querySelector('button[aria-label="移除凭据 KEEP"]').click(); await smokeMCPSubmit();`, saved, stdioConfig("", false)},
	}
	for _, step := range steps {
		if _, err := page.EvalContext(ctx, expression(step.script)); err != nil {
			return fmt.Errorf("%s: %w", step.name, err)
		}
		if err := waitChatScript(ctx, page, expression(step.ready)); err != nil {
			return fmt.Errorf("%s: %w", step.name, err)
		}
		if step.expected != nil {
			if err := assertStored(*step.expected); err != nil {
				return fmt.Errorf("%s: %w", step.name, err)
			}
		}
		if step.name == "截取已清空的密码框" {
			image, err := view.CapturePage()
			if err != nil {
				return err
			}
			if err := os.WriteFile(report+"-library-mcp.png", image, 0600); err != nil {
				return err
			}
		}
	}
	if err := waitChatScript(ctx, page, expression(smokeLibraryDeleteScript)); err != nil {
		return fmt.Errorf("清理表单条目，等待删除控件: %w", err)
	}
	if err := waitChatChecks(ctx, page, expression(`
		const snapshot = await mygo.call('DesktopSettings.Snapshot');
		const checks = {empty: !snapshot.library.length, idle: smokeSettingsReady('Library')};
		return {ready: Object.values(checks).every(Boolean), checks, remaining: snapshot.library.length};
	`)); err != nil {
		return fmt.Errorf("清理表单条目，等待删除结果: %w", err)
	}
	return nil
}
