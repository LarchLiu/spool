package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/transfer"

	"spool"
	"spool/internal/appupdate"
	"spool/internal/asr"
	"spool/internal/issues"
	"spool/internal/library"
	chatmodel "spool/internal/model"
	"spool/internal/tailnet"
	"spool/internal/workspace"
	"spool/relay"
)

const settingsPageURL = "mygo://localhost/desktop.html"

var settingsSection = mygo.NewEvent[string]("spool:settings-section")
var settingsVisibility = mygo.NewEvent[bool]("spool:settings-visible")
var settingsStartup = mygo.NewEvent[bool]("spool:settings-startup")

func desktopVersion() string {
	if version := mygo.App.Version(); version != "" {
		return strings.TrimPrefix(version, "v")
	}
	return spool.Version()
}

type desktopSettings struct {
	panel      *panel
	mu         sync.Mutex
	loginMu    sync.Mutex
	registerMu sync.Mutex
}

type settingsProject struct {
	workspace.Project
	LibraryBindings *library.Bindings          `json:"library_bindings,omitempty"`
	Path            string                     `json:"path"`
	Members         []string                   `json:"members"`
	MemberAccess    map[string]string          `json:"member_access"`
	MemberOwnAccess map[string]string          `json:"member_own_access"`
	MemberUpload    map[string]bool            `json:"member_upload"`
	Issues          workspace.IssuesAutomation `json:"issues"`
	NextRun         int64                      `json:"next_run"`
	LastError       string                     `json:"last_error"`
	LastChat        string                     `json:"last_chat"`
}

// 详情仅按需读取；周期快照只包含摘要，不携带资源内容或凭据。
type settingsLibraryDetail struct {
	library.Entry
	EnvKeys    []string                   `json:"env_keys,omitempty"`
	HeaderKeys []string                   `json:"header_keys,omitempty"`
	References []settingsLibraryReference `json:"references"`
}

type settingsLibraryReference struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

func libraryDetail(entry library.Entry, projects []workspace.Project) settingsLibraryDetail {
	detail := settingsLibraryDetail{Entry: entry, References: []settingsLibraryReference{}}
	if entry.MCP != nil {
		config := *entry.MCP
		for key := range config.Env {
			detail.EnvKeys = append(detail.EnvKeys, key)
		}
		for key := range config.Headers {
			detail.HeaderKeys = append(detail.HeaderKeys, key)
		}
		sort.Strings(detail.EnvKeys)
		sort.Strings(detail.HeaderKeys)
		config.Env, config.Headers = nil, nil
		detail.MCP = &config
	}
	for _, project := range projects {
		for _, item := range project.Library {
			if item.ID == entry.ID {
				detail.References = append(detail.References, settingsLibraryReference{project.ID, project.Name})
				break
			}
		}
	}
	return detail
}

// 省略凭据字段保持 nil，由 Store 在事务内保留最新值；正文编辑保留其余 Skill 文件。
func decodeSettingsLibraryItem(raw json.RawMessage, previous *library.Entry) (library.Entry, error) {
	var entry library.Entry
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&entry); err != nil {
		return entry, err
	}
	if previous == nil {
		return entry, nil
	}
	if entry.Skill != nil && previous.Skill != nil {
		paths := map[string]bool{}
		for _, file := range entry.Skill.Files {
			paths[file.Path] = true
		}
		for _, file := range previous.Skill.Files {
			if file.Path != "SKILL.md" && !paths[file.Path] {
				entry.Skill.Files = append(entry.Skill.Files, file)
			}
		}
	}
	return entry, nil
}

type settingsAgent struct {
	workspace.AgentInfo
	Executable   string                       `json:"executable"`
	ResolvedPath string                       `json:"resolved_path"`
	CachedModels []workspace.CachedAgentModel `json:"cached_models,omitempty"`
}

type settingsPerson struct {
	ID            string `json:"id"`
	Username      string `json:"username"`
	Nickname      string `json:"nickname"`
	Password      string `json:"password"`
	Disabled      bool   `json:"disabled"`
	Admin         *bool  `json:"admin,omitempty"`
	RemoteDesktop bool   `json:"remote_desktop"`
	ADBBridge     bool   `json:"adb_bridge"`
}

type settingsSnapshot struct {
	Section                string                                 `json:"section"`
	PersonalizationSmoke   bool                                   `json:"personalization_smoke,omitempty"`
	Message                string                                 `json:"message"`
	Settings               workspace.Settings                     `json:"settings"`
	Preferences            workspace.UIPreferences                `json:"preferences"`
	OpenAtLogin            bool                                   `json:"open_at_login"`
	OpenAtLoginLoading     bool                                   `json:"open_at_login_loading,omitempty"`
	NotificationsEnabled   bool                                   `json:"notifications_enabled"`
	NotificationsSupported bool                                   `json:"notifications_supported"`
	UpdatePreferences      workspace.UpdatePreferences            `json:"update_preferences"`
	Status                 workspace.ServiceStatus                `json:"status"`
	Users                  []workspace.User                       `json:"users"`
	NewPersonAdmin         bool                                   `json:"new_person_admin"`
	Projects               []settingsProject                      `json:"projects"`
	Library                []library.Summary                      `json:"library"`
	LibraryDetail          *settingsLibraryDetail                 `json:"library_detail,omitempty"`
	Agents                 []settingsAgent                        `json:"agents"`
	Updates                appupdate.State                        `json:"updates"`
	Version                string                                 `json:"version"`
	Database               string                                 `json:"database"`
	ApplicationLog         string                                 `json:"application_log"`
	CrashLog               string                                 `json:"crash_log"`
	UpdateLog              string                                 `json:"update_log"`
	GitHubPath             string                                 `json:"github_path"`
	GitHubState            string                                 `json:"github_state"`
	GitHubMessage          string                                 `json:"github_message"`
	GitHubLogin            string                                 `json:"github_login"`
	SavedID                string                                 `json:"saved_id,omitempty"`
	Repository             string                                 `json:"repository,omitempty"`
	DescriptionPrompts     map[string]workspace.DescriptionPrompt `json:"description_prompts"`
}

type settingsCommand struct {
	Kind              string                            `json:"kind"`
	Section           string                            `json:"section"`
	Settings          workspace.Settings                `json:"settings"`
	SettingsPatch     json.RawMessage                   `json:"settings_patch,omitempty"`
	Preferences       workspace.UIPreferences           `json:"preferences"`
	PreferencesPatch  json.RawMessage                   `json:"preferences_patch,omitempty"`
	UpdatePreferences workspace.UpdatePreferences       `json:"update_preferences"`
	Person            settingsPerson                    `json:"person"`
	Project           settingsProject                   `json:"project"`
	LibraryItem       json.RawMessage                   `json:"item,omitempty"`
	Credentials       *workspace.LibraryCredentialPatch `json:"credentials,omitempty"`
	Backend           chatmodel.Backend                 `json:"backend"`
	Enabled           bool                              `json:"enabled"`
	Path              string                            `json:"path"`
	Target            string                            `json:"target"`
	AuthKey           string                            `json:"auth_key,omitempty"`
	Text              string                            `json:"text,omitempty"`
	Address           string                            `json:"address,omitempty"`
	Descriptions      workspace.DescriptionUpdate       `json:"descriptions"`
}

// MyGo 默认忽略未知字段；单独严格解码 credentials，且不在错误中回显凭据。
func (command *settingsCommand) UnmarshalJSON(data []byte) error {
	type plain settingsCommand
	var decoded struct {
		plain
		Credentials json.RawMessage `json:"credentials"`
	}
	if err := json.Unmarshal(data, &decoded); err != nil {
		return err
	}
	if len(decoded.Credentials) != 0 {
		raw := bytes.TrimSpace(decoded.Credentials)
		if len(raw) == 0 || raw[0] != '{' {
			return errors.New("MCP credentials 必须为有效 patch 对象")
		}
		var patch workspace.LibraryCredentialPatch
		decoder := json.NewDecoder(bytes.NewReader(raw))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&patch); err != nil {
			return errors.New("MCP credentials 包含未知字段或无效 patch")
		}
		decoded.plain.Credentials = &patch
	}
	*command = settingsCommand(decoded.plain)
	return nil
}

func saveSettingsLibraryItem(store *workspace.Store, command settingsCommand) (library.Entry, error) {
	if command.Credentials != nil && command.Kind != "save-library" {
		return library.Entry{}, errors.New("凭据 patch 只能用于保存 MCP 条目")
	}
	var identity struct {
		ID   string       `json:"id"`
		Kind library.Kind `json:"kind"`
	}
	if err := json.Unmarshal(command.LibraryItem, &identity); err != nil {
		return library.Entry{}, err
	}
	if command.Credentials != nil && identity.Kind != library.KindMCP {
		return library.Entry{}, errors.New("凭据 patch 只能用于保存 MCP 条目")
	}
	var previous *library.Entry
	if identity.ID != "" && identity.Kind == library.KindSkill && command.Kind == "save-library" {
		old, err := store.LibraryItem(identity.ID)
		if err != nil {
			return library.Entry{}, err
		}
		previous = &old
	}
	entry, err := decodeSettingsLibraryItem(command.LibraryItem, previous)
	if err != nil {
		return entry, err
	}
	if command.Kind == "import-library-skill" {
		return store.ImportLibrarySkill(entry, command.Path)
	}
	if command.Credentials != nil {
		return store.SaveLibraryItemWithCredentials(entry, *command.Credentials)
	}
	return store.SaveLibraryItem(entry)
}

// A Desktop autosave submits only the edited fields. Merge them into a current
// value under the persistence lock, keeping false, zero and empty strings as
// explicit values while rejecting null and misspelled or non-editable fields.
func applySettingsPatch(patch json.RawMessage, current any, editable func(string) bool) error {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(patch, &fields); err != nil || len(fields) == 0 {
		return errors.New("Expected a non-empty settings patch")
	}
	for key, value := range fields {
		if !editable(key) || bytes.Equal(bytes.TrimSpace(value), []byte("null")) {
			return fmt.Errorf("Invalid settings patch field %q", key)
		}
	}
	return json.Unmarshal(patch, current)
}

func editableServiceSetting(key string) bool {
	switch key {
	case "server_name", "web_enabled", "host", "port", "public_url", "web_trusted_proxies",
		"idle_minutes", "history_cache_mib", "auto_start", "tsnet_enabled", "tsnet_hostname", "tsnet_port",
		"relay_enabled", "relay_web_enabled", "relay_url", "relay_lan_port",
		"proxy_enabled", "use_system_proxy", "proxy_url", "no_proxy":
		return true
	}
	return false
}

func settingsDocumentAllowed(address string) bool {
	return address == settingsPageURL || address == "http://mygo.localhost/desktop.html"
}

func settingsAssets() (http.Handler, error) {
	assets, err := fs.Sub(spool.Frontend(), "frontend")
	if err != nil {
		return nil, err
	}
	files := mygo.FileServer(assets)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; font-src 'self'; connect-src 'none'; frame-src 'none'; object-src 'none'; base-uri 'none'; form-action 'none'")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		files.ServeHTTP(w, r)
	}), nil
}

func (p *panel) loadSettingsView() error {
	if !mygo.WebViewAvailable() {
		return fmt.Errorf("Desktop chat requires a system WebView. Install WebView2 (Windows) or WebKitGTK (Linux), or use Open in Browser.")
	}
	view, err := p.window.NewWebView(p.privateWebViewOptions())
	if err != nil {
		return err
	}
	p.settingsView = view
	page := view.Page()
	p.trackDesktopTypographyPage(page)
	page.OnWillNavigate(func(e *mygo.NavigateEvent) {
		if failure, ok := desktopRenderErrorNavigation(p.settingsURL(), e.URL); ok {
			e.PreventDefault()
			logDesktopRenderFailure("settings", failure)
			return
		}
		if p.settingsDocumentAllowed(e.URL) {
			return
		}
		e.PreventDefault()
		if e.UserInitiated {
			p.openChatLink(e.URL)
		}
	})
	page.SetWindowOpenHandler(func(req mygo.WindowOpenRequest) *mygo.WindowOptions {
		p.openChatLink(req.URL)
		return nil
	})
	fail := func(err error) {
		p.window.Update(func() {
			p.settingsFailed = true
			p.message = err.Error()
		})
	}
	page.OnDidFailLoad(func(err *mygo.LoadError) { fail(err) })
	recovery := &desktopRendererRecovery{}
	page.OnRenderProcessGone(func(reason string) {
		if p.quitting || p.settingsView != view {
			return
		}
		if !p.recoverDesktopRenderer(page, recovery, "settings", reason) {
			fail(fmt.Errorf("settings renderer stopped: %s", reason))
		}
	})
	page.OnDidFinishLoad(func() {
		if p.quitting || p.settingsView != view {
			return
		}
		p.settingsFailed = false
		p.sendWindowChrome(view)
		p.sendDesktopAppearance(view)
		_ = settingsVisibility.EmitPage(page, p.tab != "Chat")
		if p.tab != "Chat" {
			view.Focus()
		}
	})
	return page.LoadURL(p.settingsURL())
}

// Bound calls run on worker goroutines. All panel state stays on the UI thread;
// the page identity check also denies local chat pages in development builds.
func settingsUI[T any](ctx context.Context, p *panel, fn func() (T, error)) (T, error) {
	type result struct {
		value T
		err   error
	}
	var zero T
	if p == nil || p.window == nil {
		return zero, errors.New("desktop settings are unavailable")
	}
	reply := make(chan result, 1)
	p.window.Update(func() {
		if err := ctx.Err(); err != nil {
			reply <- result{err: err}
			return
		}
		value, err := settingsPageUIRequest(ctx, p, fn)
		reply <- result{value, err}
	})
	select {
	case r := <-reply:
		return r.value, r.err
	case <-ctx.Done():
		return zero, ctx.Err()
	}
}

// 在 UI 线程解析页面身份，排队的字号操作同样重新核对。
func settingsPageUIRequest[T any](ctx context.Context, p *panel, fn func() (T, error)) (T, error) {
	caller := mygo.CallerPage(ctx)
	var current *mygo.Page
	if p != nil && p.settingsView != nil {
		current = p.settingsView.Page()
	}
	address := ""
	if p != nil && !p.quitting && !p.settingsFailed && caller != nil && caller == current {
		address = caller.URL()
	}
	return settingsUIRequest(ctx, p, caller, current, address, fn)
}

// 在 UI 线程执行设置操作前立即核对请求状态和私有页面。
func settingsUIRequest[T any](ctx context.Context, p *panel, caller, current *mygo.Page, address string, fn func() (T, error)) (T, error) {
	var zero T
	if err := ctx.Err(); err != nil {
		return zero, err
	}
	if p == nil || p.quitting || p.settingsFailed || caller == nil || current == nil ||
		caller != current || !p.settingsDocumentAllowed(address) {
		return zero, errors.New("only the desktop settings page may manage this workspace")
	}
	return fn()
}

func (s *desktopSettings) Snapshot(ctx context.Context) (settingsSnapshot, error) {
	p := s.panel
	v, err := settingsUI(ctx, p, func() (settingsSnapshot, error) {
		if p.tab == "Appearance" && !p.startupLoaded() {
			p.refreshStartupAsync()
		}
		v := settingsSnapshot{Section: p.tab, PersonalizationSmoke: p.personalizationSmoke, Message: p.message, Updates: p.updates.State(), Version: desktopVersion(), NotificationsSupported: p.notificationsSupported}
		v.GitHubState, v.GitHubLogin = string(p.github.status.State), p.github.status.Login
		v.GitHubMessage = p.tr(p.github.message(), "user", p.github.status.Login)
		if p.runtimeDiagnostics != nil {
			v.ApplicationLog, v.CrashLog = p.runtimeDiagnostics.Path, p.runtimeDiagnostics.PreviousCrashPath
		}
		if p.updateDiagnostics != nil {
			v.UpdateLog = p.updateDiagnostics.Path
		}
		return v, nil
	})
	if err != nil {
		return v, err
	}
	store := p.service.Store
	if v.Settings, err = store.Settings(); err != nil {
		return v, err
	}
	if v.Preferences, err = store.UIPreferences(""); err != nil {
		return v, err
	}
	if v.NotificationsEnabled, err = store.DesktopNotificationsEnabled(); err != nil {
		return v, err
	}
	if v.UpdatePreferences, err = store.UpdatePreferences(); err != nil {
		return v, err
	}
	if v.Users, err = store.Users(); err != nil {
		return v, err
	}
	if v.NewPersonAdmin, err = store.DefaultNewUserAdmin(); err != nil {
		return v, err
	}
	projects, err := store.Projects()
	if err != nil {
		return v, err
	}
	v.Projects = []settingsProject{}
	for _, project := range projects {
		v.Projects = append(v.Projects, settingsProject{Project: project, LibraryBindings: project.LibraryBindings, Path: project.Path, Members: project.Members, MemberAccess: project.MemberAccess, MemberOwnAccess: project.MemberOwnAccess, MemberUpload: project.MemberUpload, Issues: project.Issues, NextRun: project.Issues.NextRunAt, LastError: project.Issues.LastError, LastChat: project.Issues.LastChatID})
	}
	if v.Library, err = store.LibraryItems(); err != nil {
		return v, err
	}
	if v.Library == nil {
		v.Library = []library.Summary{}
	}
	agents, err := store.Agents()
	if err != nil {
		return v, err
	}
	cachedModels, err := store.AgentCachedModelsForHost()
	if err != nil {
		return v, err
	}
	v.Agents = []settingsAgent{}
	for _, agent := range agents {
		v.Agents = append(v.Agents, settingsAgent{AgentInfo: agent, Executable: agent.Executable, ResolvedPath: agent.ResolvedPath, CachedModels: cachedModels[agent.Backend]})
	}
	if v.DescriptionPrompts, err = store.DescriptionPrompts(); err != nil {
		return v, err
	}
	v.GitHubPath, err = store.GitHubCLIPath()
	v.Status, v.Database = p.service.Status(), store.DatabasePath()
	v.OpenAtLogin, v.OpenAtLoginLoading = p.startupSnapshot()
	return v, err
}

// FederationTrust 只管理本机服务，远端聊天页不能调用此绑定。
func (s *desktopSettings) PreviewFederationTrust(ctx context.Context, transport, address string) (workspace.FederationTrustPreview, error) {
	if _, err := settingsUI(ctx, s.panel, func() (bool, error) { return true, nil }); err != nil {
		return workspace.FederationTrustPreview{}, err
	}
	return s.panel.service.PreviewFederationTrust(ctx, transport, address)
}

func (s *desktopSettings) SubmitFederationTrust(ctx context.Context, transport, address, expected string, reverse *workspace.FederationTrustReturnRoute) (workspace.FederationTrustSnapshot, error) {
	if _, err := settingsUI(ctx, s.panel, func() (bool, error) { return true, nil }); err != nil {
		return workspace.FederationTrustSnapshot{}, err
	}
	if err := s.panel.service.SubmitFederationTrustWithReturnRoute(ctx, transport, address, expected, reverse); err != nil {
		return workspace.FederationTrustSnapshot{}, err
	}
	return s.panel.service.Store.FederationTrustSnapshot()
}

func (s *desktopSettings) ApproveFederationTrust(ctx context.Context, id string, settings workspace.FederationTrustApproval) (workspace.FederationTrustSnapshot, error) {
	if _, err := settingsUI(ctx, s.panel, func() (bool, error) { return true, nil }); err != nil {
		return workspace.FederationTrustSnapshot{}, err
	}
	store := s.panel.service.Store
	if err := store.DecideFederationTrust(id, true, settings); err != nil {
		return workspace.FederationTrustSnapshot{}, err
	}
	if settings.Transport == "tailscale" {
		s.panel.service.EnsureFederationTailnet()
	}
	return store.FederationTrustSnapshot()
}

func (s *desktopSettings) UpdateFederationTrustReturnRoute(ctx context.Context, target, transport, address string) (workspace.FederationTrustSnapshot, error) {
	if _, err := settingsUI(ctx, s.panel, func() (bool, error) { return true, nil }); err != nil {
		return workspace.FederationTrustSnapshot{}, err
	}
	service := s.panel.service
	if err := service.Store.UpdateFederationTrustReturnRoute(target, transport, address); err != nil {
		return workspace.FederationTrustSnapshot{}, err
	}
	if transport == "tailscale" {
		service.EnsureFederationTailnet()
	}
	return service.Store.FederationTrustSnapshot()
}

func (s *desktopSettings) SetFederationTrustProjects(ctx context.Context, target string, projects []workspace.FederationProject) (workspace.FederationTrustSnapshot, error) {
	if _, err := settingsUI(ctx, s.panel, func() (bool, error) { return true, nil }); err != nil {
		return workspace.FederationTrustSnapshot{}, err
	}
	store := s.panel.service.Store
	if err := store.SetFederationTrustProjects(target, projects); err != nil {
		return workspace.FederationTrustSnapshot{}, err
	}
	return store.FederationTrustSnapshot()
}

func (s *desktopSettings) SetFederationTrustUsers(ctx context.Context, target string, allUsers bool, users []string) (workspace.FederationTrustSnapshot, error) {
	if _, err := settingsUI(ctx, s.panel, func() (bool, error) { return true, nil }); err != nil {
		return workspace.FederationTrustSnapshot{}, err
	}
	store := s.panel.service.Store
	if err := store.SetFederationTrustUsers(target, allUsers, users); err != nil {
		return workspace.FederationTrustSnapshot{}, err
	}
	return store.FederationTrustSnapshot()
}

func (s *desktopSettings) FederationTrust(ctx context.Context, action, value string) (workspace.FederationTrustSnapshot, error) {
	p := s.panel
	if _, err := settingsUI(ctx, p, func() (bool, error) { return true, nil }); err != nil {
		return workspace.FederationTrustSnapshot{}, err
	}
	store := p.service.Store
	var err error
	switch action {
	case "list":
	case "open-inbox", "close-inbox":
		err = store.SetFederationTrustInbox(action == "open-inbox")
	case "check":
		err = p.service.CheckFederationTrust(ctx, value)
	case "reject":
		err = store.DecideFederationTrust(value, false, workspace.FederationTrustApproval{})
	case "revoke":
		err = p.service.RevokeFederationTrust(ctx, value, "incoming")
	case "withdraw":
		err = p.service.RevokeFederationTrust(ctx, value, "outgoing")
	default:
		err = errors.New("unknown server trust action")
	}
	if err != nil {
		return workspace.FederationTrustSnapshot{}, err
	}
	return store.FederationTrustSnapshot()
}

func settingsTabAllowed(tab string) bool {
	switch tab {
	case "Service", "Server trust", "People", "Projects", "Library", "Agents", "Online", "Network", "Appearance", "About":
		return true
	}
	return false
}

// Generation bypasses the settings mutation queue; the result is an editable
// draft. Saving descriptions is a separate, version-checked settings command.
func (s *desktopSettings) SummarizeDescriptions(ctx context.Context, request workspace.DescriptionRequest) (workspace.DescriptionResult, error) {
	if _, err := settingsUI(ctx, s.panel, func() (bool, error) { return true, nil }); err != nil {
		return workspace.DescriptionResult{}, err
	}
	return s.panel.service.SummarizeDescriptions(ctx, request)
}

func (s *desktopSettings) CancelDescriptionSummary(ctx context.Context, id string) (bool, error) {
	if _, err := settingsUI(ctx, s.panel, func() (bool, error) { return true, nil }); err != nil {
		return false, err
	}
	s.panel.service.CancelDescriptionSummary(id)
	return true, nil
}

func (s *desktopSettings) ReleaseNotes(ctx context.Context) (appupdate.ReleaseHistory, error) {
	type source struct {
		updates *appupdate.Controller
		version string
	}
	v, err := settingsUI(ctx, s.panel, func() (source, error) {
		return source{updates: s.panel.updates, version: desktopVersion()}, nil
	})
	if err != nil {
		return appupdate.ReleaseHistory{}, err
	}
	if v.updates == nil {
		return appupdate.ReleaseHistory{}, errors.New("No update release information is available")
	}
	history, err := v.updates.ReleaseNotes(ctx, v.version)
	if err != nil {
		return appupdate.ReleaseHistory{}, errors.New(appupdate.SafeError(err))
	}
	return history, nil
}

// TSNetLogin deliberately bypasses the settings mutation lock. Waiting for the
// control plane must not block navigation, autosaves, or stopping the service.
// It returns no settings snapshot that could overwrite newer concurrent edits.
func (s *desktopSettings) TSNetLogin(ctx context.Context) (bool, error) {
	p := s.panel
	if _, err := settingsUI(ctx, p, func() (bool, error) { return true, nil }); err != nil {
		return false, err
	}
	if !s.loginMu.TryLock() {
		return false, errors.New("Getting login link...")
	}
	defer s.loginMu.Unlock()
	loginCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	address, err := p.service.TSNetLoginURL(loginCtx)
	if err != nil {
		return false, err
	}
	return settingsUI(ctx, p, func() (bool, error) {
		if !tailnet.IsLoginURL(address) {
			return false, errors.New("Tailscale returned an invalid login link.")
		}
		p.openChatLink(address)
		return true, nil
	})
}

func (s *desktopSettings) RelayPairing(ctx context.Context) (workspace.RelayPairingInfo, error) {
	if _, err := settingsUI(ctx, s.panel, func() (bool, error) { return true, nil }); err != nil {
		return workspace.RelayPairingInfo{}, err
	}
	return s.panel.service.RelayPairingInfo()
}

func (s *desktopSettings) AddressQRCode(ctx context.Context, address string) (string, error) {
	if _, err := settingsUI(ctx, s.panel, func() (bool, error) { return true, nil }); err != nil {
		return "", err
	}
	return workspace.AddressQRCode(address)
}

// Editing must cancel a probe immediately, without waiting behind a settings
// command or returning a snapshot that could overwrite a newer draft.
func (s *desktopSettings) CancelWebProxyDetection(ctx context.Context, id string) (bool, error) {
	if _, err := settingsUI(ctx, s.panel, func() (bool, error) { return true, nil }); err != nil {
		return false, err
	}
	s.panel.service.CancelWebProxyDetection(id)
	return true, nil
}

func (s *desktopSettings) RelayDevices(ctx context.Context) (relay.DeviceSnapshot, error) {
	if _, err := settingsUI(ctx, s.panel, func() (bool, error) { return true, nil }); err != nil {
		return relay.DeviceSnapshot{}, err
	}
	return s.panel.service.RelayDevices()
}
func (s *desktopSettings) DecideRelayDevice(ctx context.Context, requestID string, approve bool) (bool, error) {
	if _, err := settingsUI(ctx, s.panel, func() (bool, error) { return true, nil }); err != nil {
		return false, err
	}
	err := s.panel.service.DecideRelayDevice(requestID, approve)
	return err == nil, err
}
func (s *desktopSettings) RevokeRelayDevice(ctx context.Context, id string) (bool, error) {
	if _, err := settingsUI(ctx, s.panel, func() (bool, error) { return true, nil }); err != nil {
		return false, err
	}
	err := s.panel.service.RevokeRelayDevice(id)
	return err == nil, err
}
func (s *desktopSettings) CancelRelayPairing(ctx context.Context, code string) (bool, error) {
	if _, err := settingsUI(ctx, s.panel, func() (bool, error) { return true, nil }); err != nil {
		return false, err
	}
	err := s.panel.service.CancelRelayPairing(code)
	return err == nil, err
}

func (s *desktopSettings) RegisterRelay(ctx context.Context, address, token, name string) (workspace.RelayStatus, error) {
	if _, err := settingsUI(ctx, s.panel, func() (bool, error) { return true, nil }); err != nil {
		return workspace.RelayStatus{}, err
	}
	if err := s.panel.service.RegisterRelayNamed(ctx, address, token, name); err != nil {
		return workspace.RelayStatus{}, err
	}
	return s.panel.service.Status().Relay, nil
}

func (s *desktopSettings) TSNetRegister(ctx context.Context, key string) (bool, error) {
	if _, err := settingsUI(ctx, s.panel, func() (bool, error) { return true, nil }); err != nil {
		return false, err
	}
	if !s.registerMu.TryLock() {
		return false, errors.New("Tailscale registration is already in progress.")
	}
	defer s.registerMu.Unlock()
	registerCtx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	if err := s.panel.service.RegisterTSNetAuthKey(registerCtx, key); err != nil {
		return false, err
	}
	return true, nil
}

func settingsActionAllowed(kind string) bool {
	switch kind {
	case "navigate", "open-chat", "open-browser", "show-file", "copy-tsnet-url", "copy-relay-web-url", "copy-relay-pairing-code", "copy-server-trust-id", "copy-server-trust-relay-route":
		return true
	}
	return false
}

// Action performs UI-only side effects, with the same caller-page checks but
// without reloading settings, returning full DTOs, or blocking mutation workers.
func (s *desktopSettings) Action(ctx context.Context, command settingsCommand) (bool, error) {
	return settingsUI(ctx, s.panel, func() (bool, error) {
		p := s.panel
		switch command.Kind {
		case "navigate":
			if !settingsTabAllowed(command.Section) {
				return false, errors.New("invalid settings section")
			}
			p.selectTab(command.Section)
		case "open-chat":
			p.openChat()
		case "open-browser":
			p.openBrowser()
		case "copy-tsnet-url":
			address := p.service.Status().TSNet.URL
			if address == "" {
				return false, errors.New("Tailscale HTTPS address is unavailable")
			}
			mygo.Clipboard.WriteText(address)
		case "copy-relay-web-url":
			address := p.service.Status().Relay.WebURL
			if address == "" {
				return false, errors.New("Public Web address is unavailable")
			}
			mygo.Clipboard.WriteText(address)
		case "copy-relay-pairing-code":
			if command.Text == "" {
				return false, errors.New("Could not copy code")
			}
			if err := mygo.Clipboard.Write(transfer.TextData(command.Text), mygo.ClipboardOptions{Concealed: true}); err != nil {
				return false, err
			}
		case "copy-server-trust-relay-route":
			code, err := p.service.Store.FederationRelayRoute()
			if err != nil {
				return false, err
			}
			if err := mygo.Clipboard.Write(transfer.TextData(code), mygo.ClipboardOptions{Concealed: true}); err != nil {
				return false, err
			}
		case "copy-server-trust-id":
			id, err := p.service.Store.FederationIdentity()
			if err != nil {
				return false, err
			}
			mygo.Clipboard.WriteText(id.ID)
		case "show-file":
			path := ""
			switch command.Target {
			case "database":
				path = p.service.Store.DatabasePath()
			case "application":
				if p.runtimeDiagnostics != nil {
					path = p.runtimeDiagnostics.Path
				}
			case "crash":
				if p.runtimeDiagnostics != nil {
					path = p.runtimeDiagnostics.PreviousCrashPath
				}
			case "update":
				if p.updateDiagnostics != nil {
					path = p.updateDiagnostics.Path
				}
			}
			if path == "" {
				return false, errors.New("file is unavailable")
			}
			mygo.Shell.ShowItemInFolder(path)
		default:
			return false, errors.New("unknown desktop settings action")
		}
		return true, nil
	})
}

// 写入前已验证调用权限。提交后的应用级状态更新不应依赖渲染器仍可读取快照。
func saveDesktopNotificationPreference(enabled bool, commit func(bool) error, dispatch func(func()), apply func(bool)) error {
	if err := commit(enabled); err != nil {
		return err
	}
	dispatch(func() { apply(enabled) })
	return nil
}

func (s *desktopSettings) Execute(ctx context.Context, command settingsCommand) (settingsSnapshot, error) {
	if command.Credentials != nil && command.Kind != "save-library" {
		return settingsSnapshot{}, errors.New("凭据 patch 只能用于保存 MCP 条目")
	}
	p := s.panel
	if settingsActionAllowed(command.Kind) {
		if _, err := s.Action(ctx, command); err != nil {
			return settingsSnapshot{}, err
		}
		return s.Snapshot(ctx)
	}
	if command.Kind == "tsnet-login" {
		if _, err := s.TSNetLogin(ctx); err != nil {
			return settingsSnapshot{}, err
		}
		return s.Snapshot(ctx)
	}
	if command.Kind == "save-tsnet-auth-key" && strings.TrimSpace(command.AuthKey) != "" {
		if _, err := s.TSNetRegister(ctx, command.AuthKey); err != nil {
			return settingsSnapshot{}, err
		}
		return s.Snapshot(ctx)
	}
	if _, err := settingsUI(ctx, p, func() (bool, error) { return true, nil }); err != nil {
		return settingsSnapshot{}, err
	}
	if command.Kind == "read-library" {
		entry, err := p.service.Store.LibraryItem(command.Target)
		if err != nil {
			return settingsSnapshot{}, err
		}
		projects, err := p.service.Store.Projects()
		if err != nil {
			return settingsSnapshot{}, err
		}
		detail := libraryDetail(entry, projects)
		v, err := s.Snapshot(ctx)
		v.LibraryDetail = &detail
		return v, err
	}
	if !s.mu.TryLock() {
		return settingsSnapshot{}, errors.New("Working…")
	}
	defer s.mu.Unlock()
	store := p.service.Store
	var err error
	var savedID, repository string
	switch command.Kind {
	case "install-voxl":
		// Installation belongs to the local service lifetime, not the settings
		// tab. Polling reports progress without locking the management UI.
		err = p.service.BeginVoxlInstall(command.Path)
	case "set-remote-desktop":
		err = p.service.SetRemoteDesktopEnabled(command.Enabled)
	case "install-asr":
		err = p.service.BeginASRInstall(asr.InstallOptions{RequireMeetingTranscription: true})
	case "install-asr-dialogue":
		err = p.service.BeginASRDialogueInstall(asr.InstallOptions{})
	case "uninstall-asr":
		err = p.service.UninstallASR(ctx)
	case "set-asr":
		err = p.service.SetASREnabled(command.Enabled)
	case "disconnect-remote-desktop":
		err = p.service.DisconnectRemoteDesktopUser(command.Target)
	case "set-adb-bridge":
		err = p.service.SetADBBridgeEnabled(command.Enabled)
	case "set-relay-egress":
		err = p.service.SetRelayEgress(command.Address, command.Enabled)
	case "restart-update":
		_, err = settingsUI(ctx, p, func() (bool, error) { return true, p.restartForUpdate() })
	case "start-service":
		err = p.service.Start()
	case "stop-service":
		err = p.service.Stop()
	case "restart-service":
		err = p.service.Restart()
	case "apply-service-changes":
		err = p.service.ApplyServiceChanges(command.Target)
	case "cancel-service-changes":
		err = p.service.CancelServiceChanges(command.Target)
	case "save-settings":
		if len(command.SettingsPatch) != 0 {
			err = p.service.UpdateSettings(func(current *workspace.Settings) error {
				return applySettingsPatch(command.SettingsPatch, current, editableServiceSetting)
			})
		} else {
			err = p.service.SaveSettings(command.Settings) // legacy full replacement
		}
	case "detect-web-proxy":
		err = p.service.BeginWebProxyDetection(command.Address)
	case "unregister-relay":
		err = p.service.UnregisterRelay(ctx, command.Target)
	case "save-tsnet-auth-key":
		err = p.service.SetTSNetAuthKey(command.AuthKey)
	case "save-appearance":
		if len(command.PreferencesPatch) != 0 {
			err = store.UpdateDesktopUIPreferences(func(current *workspace.UIPreferences) error {
				return applySettingsPatch(command.PreferencesPatch, current, func(key string) bool { return key == "theme" || key == "language" })
			})
		} else {
			err = store.SaveUIPreferences("", command.Preferences) // legacy full replacement
		}
	case "save-open-at-login":
		var item desktopLoginItem
		item, err = settingsUI(ctx, p, func() (desktopLoginItem, error) { return p.loginItem(), nil })
		if err == nil {
			err = p.setSettingsOpenAtLogin(ctx, item, command.Enabled, func(run func() error) error {
				_, e := settingsUI(ctx, p, func() (bool, error) { return true, run() })
				return e
			})
		}
	case "save-notifications":
		if command.Enabled {
			err = p.testSystemNotification(ctx)
		}
		if err == nil {
			err = saveDesktopNotificationPreference(command.Enabled, store.SaveDesktopNotificationsEnabled, mygo.RunOnMain, p.applyDesktopNotificationsPreference)
		}
	case "test-notification":
		err = p.testSystemNotification(ctx)
	case "save-updates":
		err = store.SaveUpdatePreferences(command.UpdatePreferences)
	case "save-person":
		person := command.Person
		var saved workspace.User
		saved, err = store.SaveUser(workspace.UserInput{ID: person.ID, Username: person.Username, Nickname: person.Nickname, Password: person.Password, Disabled: person.Disabled, Admin: person.Admin, RemoteDesktop: person.RemoteDesktop, ADBBridge: person.ADBBridge})
		savedID = saved.ID
	case "delete-person":
		err = store.RemoveDisabledUser(command.Target)
	case "save-library", "import-library-skill":
		var saved library.Entry
		saved, err = saveSettingsLibraryItem(store, command)
		savedID = saved.ID
	case "delete-library":
		err = store.DeleteLibraryItem(command.Target)
	case "save-project":
		project := command.Project.Project
		project.LibraryBindings = command.Project.LibraryBindings
		project.Path, project.Members, project.MemberAccess, project.MemberOwnAccess, project.Issues = command.Project.Path, command.Project.Members, command.Project.MemberAccess, command.Project.MemberOwnAccess, command.Project.Issues
		project.MemberUpload = command.Project.MemberUpload
		// Preserve the original enablement gate: an existing schedule may be
		// edited offline, but a new one requires a successful GitHub CLI check.
		wasEnabled := false
		projects, e := store.Projects()
		if e != nil {
			err = e
			break
		}
		for _, old := range projects {
			if old.ID == project.ID {
				wasEnabled = old.Issues.Enabled
			}
		}
		if project.Issues.Enabled && !wasEnabled {
			status := issues.CheckCLI(ctx, store.RunIssueCommand)
			if status.State != issues.CLIReady {
				err = errors.New("Issue automation cannot be enabled until the GitHub CLI check succeeds.")
				break
			}
		}
		var saved workspace.Project
		saved, err = store.SaveProject(project)
		savedID = saved.ID
	case "save-agent":
		err = p.service.SaveAgent(command.Backend, command.Enabled, command.Path)
	case "save-descriptions":
		err = store.SaveDescriptions(command.Descriptions)
	case "save-description-prompt":
		err = store.SaveDescriptionPrompt(command.Target, command.Text)
	case "refresh-agents":
		err = p.service.Registry.Refresh(ctx)
	case "save-github", "check-github":
		if command.Kind == "save-github" {
			err = store.SaveGitHubCLIPath(strings.TrimSpace(command.Path))
		}
		if err == nil {
			status := issues.CheckCLI(ctx, store.RunIssueCommand)
			_, err = settingsUI(ctx, p, func() (bool, error) { p.github.status, p.github.pending = status, false; return true, nil })
		}
	case "check-repository":
		repository, err = issues.DetectRepository(ctx, issues.Run, command.Path)
	case "check-updates":
		go p.updates.Check()
	case "install-update":
		go p.updates.Install()
	default:
		err = errors.New("unknown desktop settings command")
	}
	if err != nil {
		return settingsSnapshot{}, err
	}
	_, err = settingsUI(ctx, p, func() (bool, error) {
		p.load()
		p.applyPresentation()
		switch command.Kind {
		case "start-service", "restart-service":
			p.refreshDesktopNotificationSession()
		}
		return true, nil
	})
	if err != nil {
		return settingsSnapshot{}, err
	}
	v, err := s.Snapshot(ctx)
	v.SavedID, v.Repository = savedID, repository
	return v, err
}

func (s *desktopSettings) ChoosePath(ctx context.Context, kind, current string) (string, error) {
	if _, err := settingsUI(ctx, s.panel, func() (bool, error) { return true, nil }); err != nil {
		return "", err
	}
	if kind != "directory" && kind != "executable" {
		return "", errors.New("invalid path picker")
	}
	if !s.mu.TryLock() {
		return "", errors.New("Working…")
	}
	defer s.mu.Unlock()
	paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{Parent: mygo.CallerWindow(ctx), Directory: kind == "directory", DefaultPath: current})
	if err != nil || len(paths) == 0 {
		return "", err
	}
	return paths[0], nil
}
