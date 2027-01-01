package workspace

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	resources "spool"
	"spool/internal/adbbridge"
	"spool/internal/agent"
	"spool/internal/asr"
	"spool/internal/avatar"
	"spool/internal/i18n"
	"spool/internal/issues"
	chatmodel "spool/internal/model"
	"spool/internal/voxl"
	"spool/internal/websecurity"
	"spool/relay"
)

type App struct {
	relayWebPrefix          string
	relayWebOrigin          string
	store                   *Store
	runner                  agent.AgentRunner
	settings                Settings
	configMu                sync.RWMutex
	webProxyMu              sync.Mutex
	webProxyProbe           *webProxyProbe
	streamHeartbeat         time.Duration
	realtimePing            time.Duration
	realtimeTimeout         time.Duration
	turnMu                  sync.Mutex
	metadataMu              sync.Mutex
	queueMu                 sync.Mutex
	queues                  map[string][]*queuedMessage
	drainingQueues          map[string]int                        // guarded by queueMu until queued admission settles
	commandResults          map[string][]chatmodel.CommandResult  // guarded by queueMu
	commandOperations       map[string]chatmodel.CommandOperation // guarded by queueMu
	closing                 bool
	updating                bool
	runningTurns            int
	turns                   sync.WaitGroup
	streams                 sync.WaitGroup
	activeTurns             map[string]*turnControl
	workMandates            *workMandateRuntime
	workMandatePreparations map[*workMandatePreparation]struct{}
	// 普通 stop 后可开始后续回合，但被替代的控制须保留到真实退出。
	retiringTurns    map[string]map[*turnControl]struct{}
	directMessages   directMessageHub
	attentionChanges changeHub
	liveMu           sync.Mutex
	live             map[string]chatmodel.Turn
	// 仅宿主在原生响应退出后的 Attention 等待期间登记；不持久化或恢复。
	workWaiting map[string]string // chat -> turn，受 liveMu 保护。
	// liveBase keeps the hydrated provider transcript that existed before the
	// current turn. SQLite intentionally omits transcript bodies, so a running
	// resumed chat needs this base while its provider is streaming new parts.
	liveBase            map[string]chatmodel.Transcript
	liveBasePath        map[string]string
	liveTurns           map[string][]chatmodel.Turn
	liveHistory         map[string]*chatmodel.HistoryState
	liveNativeHistory   map[string]*chatmodel.NativeHistorySource
	completed           map[string]completedTurn
	steering            map[string]*turnSteering
	presence            *Presence
	limiter             loginLimiter
	assets              http.Handler
	filesMu             sync.Mutex
	gitMu               sync.Mutex
	gitBusy             map[string]*workspaceGitLock
	filesRoot           string
	uploads             map[string]temporaryAttachment
	agentMu             sync.Mutex
	acpHooked           map[string]bool
	acpAdmissions       map[string]authIdentity
	acpSources          map[string]map[string]authIdentity
	nativeSessionOwners map[string]*nativeSessionOwner // guarded by agentMu
	nativeSessionByChat map[string]string              // chatID -> sourceKey, guarded by agentMu
	approvals           map[string]*pendingApproval
	shutdown            chan struct{}
	closeOnce           sync.Once
	automation          *issueScheduler
	push                pushDispatcher
	androidPushHost     atomic.Pointer[relay.Host]
	androidPush         pushDispatcher
	pushClient          *http.Client
	avatars             *avatar.Renderer
	desktop             *voxl.Manager
	desktopMu           sync.Mutex
	desktopViews        map[string]*remoteDesktopView
	asr                 *asr.Manager
	adminService        *Service
	meetingStop         context.CancelFunc
	meetingDone         chan struct{}
	adb                 *adbbridge.Manager
	adbEpoch            uint64 // guarded by configMu
	adbPairingMu        sync.Mutex
	adbPairings         map[adbPairingDevice]adbPairing

	voiceStorageUnavailable bool // immutable after the App starts serving

	federationLimiter      loginLimiter
	federationTrustLimiter loginLimiter
	trustDial              func(context.Context, FederationPeer, string, []byte) ([]byte, error)
	federationRejected     federationFailures
	federationDial         func(context.Context, FederationPeer, []byte) ([]byte, error)
	federationStop         context.CancelFunc
	federationDone         chan struct{}
	federationTailnet      atomic.Pointer[tailnetRuntime]
	federationAgentLocks   keyedMutex
	attentionInputLocks    keyedMutex
	agentMCP               agentMCPRuntime
}

type completedTurn struct {
	turn chatmodel.Turn
	// A provider may record a steering message as a turn of its own, so the
	// native session can hold this many turns for the one that ran here.
	spans int
	// DSH 的完整历史版本变化后，已完成回合不能恢复替换前的正文。
	nativeHistory *chatmodel.NativeHistorySource
	// 已确认未提交的失败输入不属于原生历史，只在同一来源和原生尾部上短暂展示。
	dshUnsubmittedSource *string
	dshUnsubmittedTail   string
}

type chatMetadata struct {
	CommandOperation    *chatmodel.CommandOperation    `json:"command_operation"`
	CommandResults      []chatmodel.CommandResult      `json:"command_results"`
	LibraryMCPSelection *chatmodel.LibraryMCPSelection `json:"library_mcp_selection"`
	// Always send the complete list so deleting the last item clears clients.
	KanbanThreadIDs []string                    `json:"kanban_item_ids"`
	CanControl      *bool                       `json:"can_control,omitempty"`
	CanEdit         *bool                       `json:"can_edit,omitempty"`
	CanStop         *bool                       `json:"can_stop,omitempty"`
	CanDelete       *bool                       `json:"can_delete,omitempty"`
	Participants    []chatmodel.ChatParticipant `json:"participants,omitempty"`
	ID              string                      `json:"id"`
	ProjectID       string                      `json:"project_id"`
	LocalSession    bool                        `json:"local_session,omitempty"`
	Archived        *bool                       `json:"archived,omitempty"`
	Status          chatmodel.SessionStatus     `json:"status"`
	// 空值表示恢复 CLI 默认设置，必须显式发送以清除客户端的旧选择。
	Backend         chatmodel.Backend              `json:"backend"`
	Model           string                         `json:"model"`
	ReasoningEffort string                         `json:"reasoning_effort"`
	PermissionMode  string                         `json:"permission_mode"`
	AgentState      *chatmodel.AgentState          `json:"agent_state,omitempty"`
	NativeHistory   *chatmodel.NativeHistorySource `json:"native_history"`
	Title           string                         `json:"title"`
	UpdatedAt       int64                          `json:"updated_at"`
	AutomationChat  bool                           `json:"automation_chat,omitempty"`
	ProjectPlugin   string                         `json:"project_plugin,omitempty"`
	CollaboratorIDs []string                       `json:"collaborator_ids,omitempty"`
	Artifacts       []chatmodel.Artifact           `json:"artifacts,omitempty"`
	OriginKind      string                         `json:"origin_kind,omitempty"`
}

func sessionMetadata(chat chatmodel.Session) chatMetadata {
	return chatMetadata{
		CommandResults:      append([]chatmodel.CommandResult{}, chat.CommandResults...),
		CommandOperation:    chat.CommandOperation,
		LibraryMCPSelection: chat.LibraryMCPSelection,
		CanControl:          chat.CanControl, CanEdit: chat.CanEdit, CanStop: chat.CanStop, CanDelete: chat.CanDelete,
		Participants: chat.Participants, ID: chat.ID, ProjectID: chat.ProjectID, LocalSession: chat.LocalSession, Archived: chat.Archived, Status: chat.Status, Title: chat.Title, UpdatedAt: max(chat.UpdatedAt, chat.SnapshotUpdatedAt),
		AgentState: chat.AgentState, NativeHistory: chat.NativeHistory,
		Backend: chat.Backend, Model: chat.Model, ReasoningEffort: chat.ReasoningEffort, PermissionMode: chat.PermissionMode,
		AutomationChat: chat.AutomationChat, ProjectPlugin: chat.ProjectPlugin, CollaboratorIDs: chat.CollaboratorIDs,
		Artifacts: chat.Artifacts, OriginKind: chat.OriginKind, KanbanThreadIDs: append([]string{}, chat.KanbanThreadIDs...),
	}
}

// Chat capabilities layer session-specific restrictions on top of live account
// and project permissions. Legacy control also permits project-task approvals.
type chatCapabilities struct {
	control, edit, stop, delete bool
}

func sessionCapabilities(chat chatmodel.Session, user string, allowed bool) chatCapabilities {
	switch {
	case isMeetingNotesChat(chat):
		return chatCapabilities{stop: allowed && chat.UserID == user}
	case chat.OriginKind == localAgentOrigin:
		return chatCapabilities{control: allowed, stop: allowed, delete: allowed && chat.UserID == user}
	case chat.Backend == chatmodel.BackendAntigravity && chat.LocalSession:
		return chatCapabilities{control: allowed, edit: allowed, stop: allowed}
	case chat.Backend == chatmodel.BackendDSH:
		if chat.LocalSession {
			return chatCapabilities{}
		}
		return chatCapabilities{control: allowed, edit: allowed, stop: allowed}
	case chat.Backend.IsACP():
		return chatCapabilities{control: allowed, edit: allowed, stop: allowed, delete: allowed && chat.UserID == user}
	default:
		return chatCapabilities{control: allowed, edit: allowed, stop: allowed, delete: allowed}
	}
}

func (c chatCapabilities) apply(chat *chatmodel.Session) {
	chat.CanControl, chat.CanEdit, chat.CanStop, chat.CanDelete = &c.control, &c.edit, &c.stop, &c.delete
}

func (s *Store) setChatCapabilities(chat *chatmodel.Session, user string) {
	sessionCapabilities(*chat, user, s.CanControlChat(user, chat.ID)).apply(chat)
}

func NewApp(store *Store, runner agent.AgentRunner, _, _ string) *App {
	settings, _ := store.Settings()
	assets, _ := fs.Sub(resources.Frontend(), "frontend")
	prefix := ""
	if settings.RelayEnabled && settings.RelayWebEnabled {
		if id, err := relay.LoadIdentity(filepath.Join(store.Root(), "relay")); err == nil {
			prefix = relay.WebPath(id.ID())
		}
	}
	app := &App{relayWebPrefix: prefix, store: store, runner: runner, settings: settings, streamHeartbeat: 15 * time.Second, realtimePing: 15 * time.Second, realtimeTimeout: 45 * time.Second, live: map[string]chatmodel.Turn{}, liveBase: map[string]chatmodel.Transcript{}, liveTurns: map[string][]chatmodel.Turn{}, completed: map[string]completedTurn{}, approvals: map[string]*pendingApproval{}, shutdown: make(chan struct{}), presence: &Presence{changed: func() { store.changes.publish(changePresence) }}, assets: http.FileServer(http.FS(assets)), pushClient: newPushHTTPClient(), avatars: avatar.NewRenderer()}
	store.dshMu.Lock()
	store.dshHost, _ = runner.(dshHostRunner)
	store.dshMu.Unlock()
	if dshCache, ok := runner.(interface{ SetDSHHistoryCacheBytes(int) }); ok && settings.HistoryCacheMiB > 0 {
		dshCache.SetDSHHistoryCacheBytes(settings.HistoryCacheMiB * 1024 * 1024)
	}
	app.federationDial = app.dialFederation
	app.trustDial = app.dialFederationPath
	app.initWorkMandateRuntime()
	return app
}

func (a *App) activeSettings() Settings {
	a.configMu.RLock()
	defer a.configMu.RUnlock()
	return a.settings
}
func (a *App) publicURL() string { return a.activeSettings().PublicURL }

func (a *App) configureRelayWeb(settings Settings) {
	prefix := ""
	if settings.RelayEnabled && settings.RelayWebEnabled {
		if id, err := relay.LoadIdentity(filepath.Join(a.store.Root(), "relay")); err == nil {
			prefix = relay.WebPath(id.ID())
		}
	}
	a.configMu.Lock()
	defer a.configMu.Unlock()
	a.settings.RelayURL, a.settings.RelayEnabled, a.settings.RelayWebEnabled = settings.RelayURL, settings.RelayEnabled, settings.RelayWebEnabled
	a.relayWebPrefix = prefix
	a.relayWebOrigin = ""
}
func apiJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
func apiError(w http.ResponseWriter, status int, message string) {
	if status >= 500 {
		log.Printf("event=http_request_failed status=%d message=%q", status, message)
	}
	apiJSON(w, status, map[string]string{"error": i18n.Translate(w.Header().Get("Content-Language"), message)})
}
func (a *App) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == FederationTrustPath {
		w.Header().Set("Cache-Control", "no-store")
		if r.Method != http.MethodPost || r.URL.EscapedPath() != FederationTrustPath || r.URL.RawQuery != "" || r.URL.ForceQuery || !a.allowFederationControl(r) {
			http.NotFound(w, r)
			return
		}
		a.serveFederationTrust(w, r)
		return
	}
	if r.URL.Path == FederationControlPath {
		w.Header().Set("Cache-Control", "no-store")
		if r.URL.EscapedPath() != FederationControlPath || r.URL.RawQuery != "" || !a.allowFederationControl(r) {
			http.NotFound(w, r)
			return
		}
		a.federationControl(w, r)
		return
	}
	if strings.HasPrefix(r.URL.Path, "/web/") {
		var ok bool
		r, ok = a.relayWebRequest(w, r)
		if !ok {
			return
		}
	}
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("X-Frame-Options", "DENY")
	websecurity.SetMicrophonePolicy(w.Header())
	scriptSrc := "'self'"
	if strings.HasPrefix(r.URL.Path, "/assets/intelligent-ui.worker-") && strings.HasSuffix(r.URL.Path, ".js") {
		scriptSrc = "'self' 'wasm-unsafe-eval'"
	}
	w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src "+scriptSrc+"; style-src 'self' 'unsafe-inline'; img-src 'self' data: blob:; media-src 'self' blob:; connect-src "+a.realtimeConnectSources(r)+"; frame-src 'self' http: https:; worker-src 'self'; manifest-src 'self'; base-uri 'none'; frame-ancestors 'none'; form-action 'self'")
	if strings.HasPrefix(r.URL.Path, webProxyProbePath) {
		a.serveWebProxyProbe(w, r)
		return
	}
	if r.URL.Path != "/healthz" && !a.allowWebTransport(r) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Language", i18n.ResolveLanguage(r.Header.Get("X-UI-Language"), r.Header.Get("Accept-Language")))
		apiError(w, http.StatusForbidden, remoteHTTPSRequired)
		return
	}
	if strings.HasPrefix(r.URL.Path, "/api/") {
		w.Header().Set("Cache-Control", "no-store")
		preferred := []string{}
		for _, tag := range strings.Split(r.Header.Get("Accept-Language"), ",") {
			parts := strings.Split(strings.TrimSpace(tag), ";")
			if len(parts) == 1 || strings.TrimSpace(parts[1]) != "q=0" {
				preferred = append(preferred, parts[0])
			}
		}
		w.Header().Set("Content-Language", i18n.ResolveLanguage(r.Header.Get("X-UI-Language"), preferred...))
		a.api(w, r)
		return
	}
	if r.URL.Path == "/healthz" {
		apiJSON(w, 200, map[string]bool{"ok": true})
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.NotFound(w, r)
		return
	}
	if strings.Contains(r.URL.Path, "..") || strings.HasPrefix(r.URL.Path, "/api") {
		http.NotFound(w, r)
		return
	}
	if r.URL.Path == "/sw.js" {
		w.Header().Set("Service-Worker-Allowed", requestWebPath(r))
		w.Header().Set("Cache-Control", "no-cache")
	} else if strings.HasPrefix(r.URL.Path, "/assets/") {
		w.Header().Set("Cache-Control", "public,max-age=31536000,immutable")
	} else {
		w.Header().Set("Cache-Control", "no-cache")
	}
	a.assets.ServeHTTP(w, r)
}
func (a *App) api(w http.ResponseWriter, r *http.Request) {
	path := strings.TrimSuffix(r.URL.Path, "/")
	if path == "/api/version" && r.Method == http.MethodGet {
		settings, err := a.store.Settings()
		if err != nil {
			apiError(w, http.StatusInternalServerError, "Could not load server information")
			return
		}
		response := map[string]string{"version": resources.Version(), "server_name": settings.ServerName}
		if identity, err := a.store.federationIdentityIfConfigured(); err == nil && identity != "" {
			response["server_id"] = identity
		}
		apiJSON(w, http.StatusOK, response)
		return
	}
	if path == "/api/federation/exchange" && r.Method == http.MethodPost {
		a.federationExchange(w, r)
		return
	}
	if path == "/api/login" && r.Method == "POST" {
		if !a.sameOrigin(r) {
			apiError(w, 403, "跨域登录被拒绝")
			return
		}
		if !a.limiter.allow(a.loginClientIP(r)) {
			apiError(w, 429, "登录尝试过多，请稍后重试")
			return
		}
		var input struct {
			Username string `json:"username"`
			Password string `json:"password"`
		}
		if !decodeJSON(w, r, &input) {
			return
		}
		if len(input.Username) > 64 || len(input.Password) > 72 {
			apiError(w, 401, "用户名或密码不正确")
			return
		}
		token, id, err := a.store.login(input.Username, input.Password)
		if err != nil {
			apiError(w, 401, "用户名或密码不正确")
			return
		}
		http.SetCookie(w, &http.Cookie{Name: requestAuthCookie(r), Value: token, Path: requestWebPath(r), HttpOnly: true, Secure: a.secureCookie(r), SameSite: http.SameSiteStrictMode, MaxAge: 7 * 24 * 3600})
		a.signedInResponse(w, id)
		return
	}
	id, err := a.identity(r)
	if err != nil {
		apiError(w, 401, "请先登录")
		return
	}
	if r.Method != "GET" && r.Method != "HEAD" && !a.authorizeMutation(w, r, id) {
		return
	}
	switch {
	case path == "/api/federation/targets" && r.Method == http.MethodGet:
		a.federationTargets(w, id)
	case path == "/api/federation/issue" && r.Method == http.MethodPost:
		a.federationIssue(w, r, id)
	case path == "/api/federation/relay-route" && r.Method == http.MethodPost:
		a.federationRelayRoute(w, r, id)
	case path == "/api/federation/agents" && r.Method == http.MethodPost:
		a.federationAgentResponse(w, r, id)
	case path == "/api/federation/attention" && r.Method == http.MethodPost:
		a.agentAttentionResponse(w, r, id)
	case path == "/api/work/acceptance" && r.Method == http.MethodPost:
		a.agentWorkHumanResponse(w, r, id)
	case path == "/api/desktop" && r.Method == http.MethodGet:
		apiJSON(w, http.StatusOK, map[string]bool{"available": a.remoteDesktopViewAvailable(id, r.URL.Query().Get("token"))})
	case path == "/api/desktop/connect" && r.Method == http.MethodPost:
		a.createRemoteDesktopView(w, r, id)
	case path == "/api/desktop/disconnect" && r.Method == http.MethodPost:
		a.closeRemoteDesktopView(id, r.URL.Query().Get("token"))
		apiJSON(w, http.StatusOK, map[string]bool{"ok": true})
	case strings.HasPrefix(path, "/api/desktop/"):
		a.remoteDesktopRoute(w, r, id)
	case path == "/api/adb" && r.Method == http.MethodGet:
		a.adbBridgeStatus(w, id)
	case path == "/api/adb/bridge" && r.Method == http.MethodGet:
		a.adbBridgeStream(w, r, id)
	case path == "/api/adb/pairings" || strings.HasPrefix(path, "/api/adb/pairings/"):
		a.adbPairingRoute(w, r, id, strings.TrimPrefix(path, "/api/adb/pairings"))
	case path == "/api/asr" && r.Method == http.MethodGet:
		a.asrStatusResponse(w, r)
	case path == "/api/avatars.svg" && (r.Method == http.MethodGet || r.Method == http.MethodHead):
		a.avatarImage(w, r)
	case strings.HasPrefix(path, "/api/push/"):
		if strings.HasPrefix(path, "/api/push/android/") {
			a.androidPushRoute(w, r, id, path)
		} else {
			a.pushRoute(w, r, id, path)
		}
	case path == "/api/events" && r.Method == "GET":
		a.realtimeStream(w, r, id)
	case path == "/api/session-notifications" && r.Method == http.MethodGet:
		a.pollSessionNotifications(w, r, id, sessionNotificationPollWait)
	case strings.HasPrefix(path, "/api/session-notifications/") && r.Method == http.MethodGet:
		a.sessionNotification(w, r, id, strings.TrimPrefix(path, "/api/session-notifications/"))
	case path == "/api/me" && r.Method == "GET":
		a.signedInResponse(w, id)
	case path == "/api/profiles" && r.Method == "GET":
		profiles, err := a.store.userProfiles(id.User.ID, a.presence.List(a.store))
		if err != nil {
			apiError(w, 500, "Could not load user profiles")
			return
		}
		apiJSON(w, 200, profiles)
	case path == "/api/me/avatar" && r.Method == "POST":
		var avatar Avatar
		if !decodeJSON(w, r, &avatar) {
			return
		}
		if err := avatar.Validate(); err != nil {
			apiError(w, 400, err.Error())
			return
		}
		if err := a.store.SaveAvatar(id.User.ID, avatar); err != nil {
			apiError(w, 500, "Could not save avatar")
			return
		}
		id.User.Avatar = avatar
		profiles, err := a.store.userProfiles(id.User.ID, a.presence.List(a.store))
		if err != nil {
			apiError(w, 500, "Could not load user profiles")
			return
		}
		apiJSON(w, 200, struct {
			User
			Profiles ProfileSnapshot `json:"profiles"`
		}{id.User, profiles})
	case path == "/api/preferences" && r.Method == "GET":
		preferences, err := a.store.UIPreferences(id.User.ID)
		if err != nil {
			apiError(w, 500, "Could not save preferences")
			return
		}
		apiJSON(w, 200, preferences)
	case path == "/api/preferences" && r.Method == "POST":
		var preferences UIPreferences
		if !decodeJSON(w, r, &preferences) {
			return
		}
		if err := preferences.Validate(); err != nil {
			apiError(w, 400, err.Error())
			return
		}
		if err := a.store.SaveUIPreferences(id.User.ID, preferences); err != nil {
			apiError(w, 500, "Could not save preferences")
			return
		}
		apiJSON(w, 200, preferences)
	case path == "/api/delegation-preferences" && r.Method == "GET":
		preferences, err := a.store.DelegationPreferences(id.User.ID)
		if err != nil {
			apiError(w, 500, "Could not load delegation preferences")
			return
		}
		apiJSON(w, 200, preferences)
	case path == "/api/delegation-preferences" && r.Method == "POST":
		var change DelegationPreferencesChange
		if !decodeJSON(w, r, &change) {
			return
		}
		preferences, err := a.store.UpdateDelegationPreferences(r.Context(), id.User.ID, change)
		if err != nil {
			apiError(w, 500, "Could not save delegation preferences")
			return
		}
		apiJSON(w, 200, preferences)
	case path == "/api/sidebar-preferences" && r.Method == "POST":
		var change SidebarPreferenceChange
		if !decodeJSON(w, r, &change) {
			return
		}
		if err := change.Validate(); err != nil {
			apiError(w, 400, err.Error())
			return
		}
		preferences, err := a.store.changeSidebarPreferencesContext(r.Context(), id.User.ID, change)
		if errors.Is(err, errNativePinProjection) {
			apiError(w, 500, errNativePinProjection.Error())
			return
		}
		if errors.Is(err, errSidebarChatAccess) {
			apiError(w, 403, "chat access denied")
			return
		}
		if err != nil {
			apiError(w, 500, "Could not save preferences")
			return
		}
		apiJSON(w, 200, preferences)
	case path == "/api/navigation" && r.Method == "GET":
		navigation, err := a.store.UserNavigation(id.User.ID)
		if err != nil {
			apiError(w, 500, "Could not load navigation")
			return
		}
		varyAgentProfiles(w)
		apiJSON(w, 200, navigationForClient(r, navigation))
	case path == "/api/logout" && r.Method == "POST":
		if err = a.store.logout(id.TokenHash); err != nil {
			apiError(w, 500, "退出失败")
			return
		}
		a.presence.Remove(id.TokenHash)
		a.store.changes.publish(changePresence)
		http.SetCookie(w, &http.Cookie{Name: requestAuthCookie(r), Path: requestWebPath(r), MaxAge: -1, HttpOnly: true, Secure: a.secureCookie(r), SameSite: http.SameSiteStrictMode})
		apiJSON(w, 200, map[string]bool{"ok": true})
	case path == "/api/projects" && r.Method == "GET":
		projects, err := a.store.UserProjects(id.User.ID)
		if err != nil {
			apiError(w, 500, "读取项目失败")
			return
		}
		apiJSON(w, 200, projects)
	case strings.HasPrefix(path, "/api/project-plugins/"):
		a.projectPluginRoute(w, r, id, path)
	case strings.HasPrefix(path, "/api/projects/") && strings.HasSuffix(path, "/archived-chats"):
		a.dshArchivedChatsResponse(w, r, id, path)
	case strings.HasPrefix(path, "/api/projects/"):
		a.projectFileRoute(w, r, id.User.ID, path)
	case path == "/api/permissions" && (r.Method == "GET" || r.Method == "POST"):
		a.permissionResponse(w, r, id.User.ID, r.URL.Query().Get("project_id"), "")
	case path == "/api/agents/config" && r.Method == "GET":
		a.agentConfigCatalogResponse(w, r, id)
	case path == "/api/agents" && r.Method == "GET":
		agents, err := a.store.Agents()
		if err != nil {
			apiError(w, 500, "读取 agents 失败")
			return
		}
		for i := range agents {
			if agents[i].Error != "" {
				agents[i].Error = i18n.Translate(w.Header().Get("Content-Language"), "Model discovery failed. The last successful list is retained. Contact your administrator.")
			}
		}
		varyAgentProfiles(w)
		apiJSON(w, 200, agentsForClient(r, agents))
	case path == "/api/presence" && r.Method == "POST":
		var input struct {
			ClientID string `json:"client_id"`
			Visible  bool   `json:"visible"`
		}
		if !decodeJSON(w, r, &input) {
			return
		}
		if !chatmodel.ValidID(input.ClientID) {
			apiError(w, 400, "invalid client ID")
			return
		}
		a.presence.Touch(id, input.ClientID, input.Visible)
		apiJSON(w, 200, a.presence.List(a.store))
	case path == "/api/presence/events" && r.Method == "GET":
		a.presenceStream(w, r)
	case path == "/api/chats/native-bind":
		a.antigravityBindResponse(w, r, id)
	case path == "/api/chats" && r.Method == "GET":
		sessions, err := a.store.UserSessions(id.User.ID, r.URL.Query().Get("project_id"))
		if err != nil {
			apiError(w, 403, "无权访问该项目")
			return
		}
		for i := range sessions {
			sessions[i].NativeSessionID = ""
		}
		varyAgentProfiles(w)
		apiJSON(w, 200, chatsForClient(r, sessions))
	case path == "/api/chats" && r.Method == "POST":
		var input struct {
			ProjectID      string            `json:"project_id"`
			KanbanThreadID string            `json:"kanban_item_id"`
			LibraryMCPIDs  []string          `json:"library_mcp_ids"`
			Backend        chatmodel.Backend `json:"backend"`
		}
		if !decodeJSON(w, r, &input) {
			return
		}
		if input.Backend == "" {
			input.Backend = chatmodel.BackendCodex
		}
		if !requireClientBackend(w, r, input.Backend) {
			return
		}
		chat, err := a.store.CreateKanbanChatWithLibrary(id.User.ID, input.ProjectID, input.Backend, input.KanbanThreadID, input.LibraryMCPIDs)
		if err != nil {
			if input.KanbanThreadID != "" {
				kanbanResponse(w, nil, err)
				return
			}
			apiError(w, 403, "无权在该项目创建聊天")
			return
		}
		a.store.setChatCapabilities(&chat, id.User.ID)
		apiJSON(w, 201, chat)
	case strings.HasPrefix(path, "/api/chats/"):
		a.chatRoute(w, r, id, path)
	default:
		apiError(w, 404, "接口不存在")
	}
}

func (a *App) signedInResponse(w http.ResponseWriter, id authIdentity) {
	preferences, err := a.store.UIPreferences(id.User.ID)
	if err != nil {
		apiError(w, 500, "Could not save preferences")
		return
	}
	settings, err := a.store.Settings()
	if err != nil {
		apiError(w, 500, "Could not load server information")
		return
	}
	response := map[string]any{"user": id.User, "csrf": id.CSRF, "preferences": preferences, "server_name": settings.ServerName, "asr": a.asrCapability(), "meetings_api": true, "delegation_preferences_api": true}
	// Android can remove a saved push route through another authenticated
	// ingress even when this server's Relay is currently stopped.
	if pushID := a.pushServerID(); pushID != "" {
		response["push_server_id"] = pushID
	}
	if targets, err := a.store.federationTargets(id); err == nil && len(targets) > 0 {
		response["federation_targets"] = targets
	}
	apiJSON(w, 200, response)
}
func (a *App) enabled(backend chatmodel.Backend) bool {
	all, err := a.store.Agents()
	if err != nil {
		return false
	}
	for _, v := range all {
		if v.Backend == backend {
			return v.Enabled && v.Installed
		}
	}
	return false
}
func (a *App) accessibleChat(user, id string) (chatmodel.Session, bool) {
	return a.accessibleChatContext(context.Background(), user, id)
}

func (a *App) accessibleChatContext(ctx context.Context, user, id string) (chatmodel.Session, bool) {
	if !a.store.CanAccessChat(user, id) {
		return chatmodel.Session{}, false
	}
	chat, ok := a.store.getContext(ctx, id)
	if ok {
		a.store.setChatCapabilities(&chat, user)
	}
	return chat, ok
}

// The caller has authorized this chat. Native locators resolve one item even
// after a restart, independently of the pages a viewer has scrolled through.
func (a *App) snapshotWithTool(ctx context.Context, chat chatmodel.Session, ref string) chatmodel.Session {
	snapshot := a.snapshot(chat)
	for _, turn := range snapshot.Turns {
		for i := max(0, turn.PartStart); i < min(turn.PartEnd, len(snapshot.Transcript.Parts)); i++ {
			if part := snapshot.Transcript.Parts[i]; toolPart(part) && toolPartRef(snapshot.ID, turn, i, part) == ref {
				return snapshot
			}
		}
	}
	if strings.HasPrefix(ref, "native-tool-") {
		located, err := a.store.codexToolSnapshot(ctx, chat, ref)
		if err == nil {
			return located
		}
		if !errors.Is(err, errHistoryCursor) {
			snapshot.History = &chatmodel.HistoryState{Error: "Native session history is unavailable"}
		}
	}
	return snapshot
}

func (a *App) snapshot(chat chatmodel.Session) chatmodel.Session {
	return a.chatSnapshot(chat, "", false)
}

func (a *App) snapshotForViewer(chat chatmodel.Session, viewer string) chatmodel.Session {
	return a.chatSnapshot(chat, viewer, true)
}

func (a *App) chatSnapshot(chat chatmodel.Session, viewer string, projectApprovals bool) chatmodel.Session {
	a.liveMu.Lock()
	if finished, ok := a.completed[chat.ID]; ok && chat.Backend == chatmodel.BackendDSH && finished.dshUnsubmittedSource != nil && chat.UpdatedAt < finished.turn.FinishedAt {
		// 在途读取可能尚未看到首发绑定；重新读取来源，不用旧元数据撤销失败输入。
		// 原生历史读取不持有 liveMu，避免阻塞其他会话的事件与结算。
		a.liveMu.Unlock()
		if latest, exists := a.store.Get(chat.ID); exists {
			if viewer != "" {
				a.store.setChatCapabilities(&latest, viewer)
			} else {
				latest.CanControl, latest.CanEdit, latest.CanStop, latest.CanDelete = chat.CanControl, chat.CanEdit, chat.CanStop, chat.CanDelete
			}
			chat = latest
		}
		a.liveMu.Lock()
	}
	defer a.liveMu.Unlock()
	if chat.Backend == chatmodel.BackendDSH {
		var state *chatmodel.AgentState
		if host := a.store.dshRunner(); host != nil {
			state = host.DSHSnapshot(chat.ID)
		}
		chat.AgentState = dshSnapshotWithHistory(chat, state, a.dshSessionCapabilities())
	}
	if chat.Backend.IsACP() {
		chat = a.acpSnapshotLocked(chat, viewer)
		chat.NativeSessionID = ""
		chat.Queued = a.queuedMessages(chat.ID)
		a.setCommandSnapshot(&chat)
		return chat
	}
	if t, ok := a.live[chat.ID]; ok && chat.Status == chatmodel.StatusRunning {
		t = a.refreshLiveBaseLocked(chat, t)
		t = a.withSteeringLocked(chat.ID, t)
		base := a.liveBase[chat.ID]
		chat.Transcript = runningTranscript(base, t)
		chat.History = a.liveHistory[chat.ID]
		if chat.Backend == chatmodel.BackendDSH {
			chat.NativeHistory = a.liveNativeHistory[chat.ID]
		}
		chat.Turns = append(append([]chatmodel.Turn(nil), a.liveTurns[chat.ID]...), t)
		start := max(0, min(t.PartStart, len(chat.Transcript.Parts)))
		t.PartStart = start
		t.InputEnd = max(start, min(t.InputEnd, len(chat.Transcript.Parts)))
		t.Parts = append([]chatmodel.Part(nil), chat.Transcript.Parts[start:]...)
		t.PartEnd = len(chat.Transcript.Parts)
		chat.Turns[len(chat.Turns)-1] = t
		chat.Status = t.Status
	} else if finished, exists := a.completed[chat.ID]; exists {
		var used bool
		chat, used = mergeCompletedTurn(chat, finished)
		if !used {
			delete(a.completed, chat.ID)
		}
	}
	chat = a.withDSHPendingSteeringLocked(chat)
	if projectApprovals {
		for i, turn := range chat.Turns {
			chat.Turns[i] = a.projectApprovalLocked(chat.ID, viewer, turn)
		}
	}
	chat.NativeSessionID = ""
	chat.Queued = a.queuedMessages(chat.ID)
	a.setCommandSnapshot(&chat)
	return chat
}

// refreshLiveBaseLocked adopts changed native history without duplicating the
// running request's input/output, which already comes from the live overlay.
func (a *App) refreshLiveBaseLocked(chat chatmodel.Session, live chatmodel.Turn) chatmodel.Turn {
	if chat.Backend == chatmodel.BackendDSH || chat.NativeSessionPath == "" || chat.NativeSessionPath == a.liveBasePath[chat.ID] || chat.History != nil && chat.History.Error != "" {
		return live
	}
	end := len(chat.Turns)
	for i, turn := range chat.Turns {
		if turn.ID == live.ID || turn.StartedAt >= live.StartedAt && live.StartedAt > 0 {
			end = i
			break
		}
	}
	base := chat.Transcript
	if end < len(chat.Turns) {
		base.Parts = base.Parts[:chat.Turns[end].PartStart]
	}
	inputs := max(0, live.InputEnd-live.PartStart)
	live.PartStart = len(base.Parts)
	live.InputEnd = live.PartStart + inputs
	live.PartEnd = live.PartStart + len(live.Parts)
	a.liveBasePath[chat.ID] = chat.NativeSessionPath
	a.liveBase[chat.ID], a.liveHistory[chat.ID] = base, chat.History
	a.liveTurns[chat.ID] = append([]chatmodel.Turn(nil), chat.Turns[:end]...)
	a.live[chat.ID] = live
	return live
}

// mergeCompletedTurn bridges the short interval between a provider finishing
// and its native session file containing the final assistant message. The
// response stays in memory only; once native history catches up, callers use
// that source of truth instead.
func mergeCompletedTurn(chat chatmodel.Session, finished completedTurn) (chatmodel.Session, bool) {
	if chat.Backend == chatmodel.BackendDSH && finished.dshUnsubmittedSource != nil {
		return mergeDSHUnsubmittedTurn(chat, finished)
	}
	if chat.Backend == chatmodel.BackendDSH && len(finished.turn.NativeTurnIDs) > 0 {
		return mergeDSHCompletedTurns(chat, finished)
	}
	if chat.Backend == chatmodel.BackendDSH && chat.NativeHistory != nil && chat.NativeHistory.Status == "available" && nativeHistoryRevisionChanged(finished.nativeHistory, chat.NativeHistory) {
		return chat, false
	}
	index := -1
	for i := len(chat.Turns) - 1; i >= 0 && i >= len(chat.Turns)-max(1, finished.spans); i-- {
		if chat.Turns[i].ID == finished.turn.ID {
			index = i
			break
		}
	}
	if index < 0 {
		return chat, false
	}
	native := chat.Turns[index]
	start := max(0, min(native.PartStart, len(chat.Transcript.Parts)))
	if index < len(chat.Turns)-1 {
		// The provider answered steering messages in turns of its own. The
		// turn that ran here holds them all, so it is compared with them all.
		native.Parts = chat.Transcript.Parts[start:]
		populateTurnContent(&native)
	}
	replyCaughtUp := strings.HasPrefix(native.Reply, finished.turn.Reply)
	inputCaughtUp := len(native.Parts) > 0 && strings.Contains(native.Prompt, finished.turn.Prompt)
	// A turn still marked running was read before it finished: that is this
	// process's own earlier state, not native history that has caught up.
	caughtUp := native.Status != chatmodel.StatusRunning && inputCaughtUp && replyCaughtUp && nativeOutputCovers(native.Parts, finished.turn.Parts)
	if len(finished.turn.Parts) == 0 || caughtUp {
		return chat, false
	}
	// Native normalization can use different part boundaries than the live
	// stream. Replace only this turn, leaving preceding turn ranges unchanged.
	turn := finished.turn
	inputs := max(0, min(turn.InputEnd-turn.PartStart, len(turn.Parts)))
	turn.PartStart, turn.InputEnd = start, start+inputs
	turn.Parts = append([]chatmodel.Part(nil), finished.turn.Parts...)
	if replyCaughtUp && len(native.Reply) > len(turn.Reply) {
		appendAssistantTextSuffix(&turn, native.Parts, len(turn.Reply))
		turn.Reply = native.Reply
	}
	chat.Transcript.Parts = append(append([]chatmodel.Part(nil), chat.Transcript.Parts[:start]...), turn.Parts...)
	turn.PartEnd = turn.PartStart + len(turn.Parts)
	chat.Turns = append(chat.Turns[:index:index], turn)
	chat.Transcript.Captured = len(chat.Transcript.Parts)
	chat.Status = turn.Status
	return chat, true
}

// Preserve provenance per native part: a flattened reply suffix may cross
// model, local-command and unattributed text boundaries.
func appendAssistantTextSuffix(turn *chatmodel.Turn, parts []chatmodel.Part, offset int) {
	for _, part := range parts {
		if part.Role != "assistant" || part.Kind != "text" {
			continue
		}
		if offset >= len(part.Text) {
			offset -= len(part.Text)
			continue
		}
		part.Text = part.Text[offset:]
		part.Replace = false
		offset = 0
		appendTurnText(turn, part)
	}
}

func nativeOutputCovers(native, live []chatmodel.Part) bool {
	type outputKind struct{ role, kind string }
	content := make(map[outputKind]*strings.Builder)
	for _, part := range native {
		if part.Kind != "tool_result" && part.Kind != "thinking" {
			continue
		}
		key := outputKind{part.Role, part.Kind}
		if content[key] == nil {
			content[key] = &strings.Builder{}
		}
		content[key].WriteString(part.Text)
	}
	remaining := make(map[outputKind]string, len(content))
	for key, text := range content {
		remaining[key] = text.String()
	}
	// Native normalization can split or join parts and change tool/model labels.
	// Require the streamed content in order, not matching part counts or labels.
	uses := native
	for _, part := range live {
		if part.Kind == "tool_use" {
			found := false
			for len(uses) > 0 {
				candidate := uses[0]
				uses = uses[1:]
				// Codex streams a file-change title but can persist a raw patch
				// call instead. Its actual diff is checked as a result below.
				fileChange := part.Name == "fileChange" && (candidate.Name == "fileChange" || candidate.Name == "apply_patch")
				if candidate.Kind == part.Kind && candidate.Role == part.Role && (fileChange || strings.TrimSpace(candidate.Text) == strings.TrimSpace(part.Text)) {
					found = true
					break
				}
			}
			if !found {
				return false
			}
			continue
		}
		if part.Kind != "tool_result" && part.Kind != "thinking" {
			continue
		}
		key := outputKind{part.Role, part.Kind}
		at := strings.Index(remaining[key], part.Text)
		if at < 0 {
			return false
		}
		remaining[key] = remaining[key][at+len(part.Text):]
	}
	return true
}

func (a *App) chatRoute(w http.ResponseWriter, r *http.Request, id authIdentity, path string) {
	started := time.Now()
	chatID, action, hasAction := strings.Cut(strings.TrimPrefix(path, "/api/chats/"), "/")
	if hasAction && (action == "" || strings.Contains(action, "/") && action != "agent/config" && !strings.HasPrefix(action, "subagents/")) || !chatmodel.ValidID(chatID) {
		apiError(w, 404, "聊天不存在")
		return
	}
	if action == "unarchive" {
		chat, ok := a.store.getSession(chatID)
		if !ok || chat.Backend != chatmodel.BackendDSH {
			apiError(w, 404, "聊天不存在")
			return
		}
		a.dshArchiveResponse(w, r, id, chat, true)
		return
	}
	if action == "kanban-items" && r.Method == http.MethodGet {
		a.kanbanChatThreadsResponse(w, r, id.User.ID, chatID)
		return
	}
	if meta, exists := a.store.getSession(chatID); exists && a.store.CanAccessChat(id.User.ID, chatID) {
		if !isBrowserMediaAction(r, action) && !requireClientBackend(w, r, meta.Backend) {
			return
		}
		if meta.Backend == chatmodel.BackendDSH {
			if action == "subagents" || strings.HasPrefix(action, "subagents/") {
				varyAgentProfiles(w)
				a.dshSubagentResponse(w, r, id, meta, action)
				return
			}
			if action == "agent" || action == "agent/config" {
				a.dshAgentResponse(w, r, id, meta, action)
				return
			}
			if action == "attachments" && (r.Method == http.MethodGet || r.Method == http.MethodHead) && strings.HasPrefix(r.URL.Query().Get("id"), "dsh:") {
				a.dshAttachmentResponse(w, r, meta)
				return
			}
		}
		if a.canSkipChatHydration(r, meta, action) {
			varyAgentProfiles(w)
			a.store.setChatCapabilities(&meta, id.User.ID)
			a.chatAction(w, r, id, meta, action, started)
			return
		}
	}
	chat, ok := a.accessibleChatContext(r.Context(), id.User.ID, chatID)
	if !ok {
		apiError(w, 404, "聊天不存在")
		return
	}
	varyAgentProfiles(w)
	if !isBrowserMediaAction(r, action) && !requireClientBackend(w, r, chat.Backend) {
		return
	}
	a.chatAction(w, r, id, chat, action, started)
}

// canSkipChatHydration identifies chat sub-routes that only inspect session
// metadata or hydrate history themselves (for example SSE startup or explicit
// native history reloads). Action "file" is excluded because external file
// authorization inspects hydrated transcript parts.
func (a *App) canSkipChatHydration(r *http.Request, meta chatmodel.Session, action string) bool {
	switch action {
	case "events":
		return r.Method == http.MethodGet
	case "workspace", "files", "git":
		if r.Method != http.MethodGet && r.Method != http.MethodHead && !(action == "git" && r.Method == http.MethodPost) {
			return false
		}
		return meta.Backend == chatmodel.BackendDSH || meta.Backend.IsACP() || meta.NativeSessionPath != "" || meta.NativeSessionID == ""
	case "upload":
		if r.Method != http.MethodPost {
			return false
		}
		return meta.Backend == chatmodel.BackendDSH || meta.Backend.IsACP() || meta.NativeSessionPath != "" || meta.NativeSessionID == ""
	case "history":
		if r.Method != http.MethodGet {
			return false
		}
		before := r.URL.Query().Get("before")
		if before == "" && meta.Backend == chatmodel.BackendAntigravity && meta.Status != chatmodel.StatusRunning {
			return true
		}
		return strings.HasPrefix(before, "native-") && meta.Backend == chatmodel.BackendCodex && meta.NativeSessionPath != ""
	case "tool-detail":
		return r.Method == http.MethodGet && meta.Backend == chatmodel.BackendCodex && !meta.LocalSession && meta.NativeSessionPath != "" && strings.HasPrefix(r.URL.Query().Get("ref"), "native-tool-") && a.store.codexHistory.currentReader() != nil
	case "tool-image":
		return (r.Method == http.MethodGet || r.Method == http.MethodHead) && meta.Backend == chatmodel.BackendCodex && !meta.LocalSession && meta.NativeSessionPath != "" && strings.HasPrefix(r.URL.Query().Get("ref"), "native-tool-") && a.store.codexHistory.currentReader() != nil
	case "agent", "agent/config":
		return meta.Backend.IsACP()
	case "library-mcps":
		return r.Method == http.MethodPut || r.Method == http.MethodDelete
	default:
		return false
	}
}

// 浏览器 <img>/<audio>/<a download> 无法附带自定义能力头；这些只读资源路由已通过会话成员授权，且不返回 ACP JSON 结构。
func isBrowserMediaAction(r *http.Request, action string) bool {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		return false
	}
	switch action {
	case "attachments", "tool-image", "voice":
		return true
	case "file":
		q := r.URL.Query()
		return q.Get("image") == "1" || q.Get("download") == "1" || q.Get("preview") == "1"
	}
	return false
}

// Both the ordinary chat route and project-plugin routes dispatch an already
// authorized chat here. Plugins must allowlist their supported actions first.
func (a *App) chatAction(w http.ResponseWriter, r *http.Request, id authIdentity, chat chatmodel.Session, action string, started time.Time) {
	if chat.Backend == chatmodel.BackendDSH && (action == "agent" || action == "agent/config") {
		a.dshAgentResponse(w, r, id, chat, action)
		return
	}
	if chat.Backend == chatmodel.BackendDSH && chat.LocalSession && r.Method != http.MethodGet && r.Method != http.MethodHead {
		apiError(w, 409, "Import this DeepSeek Harness session before continuing")
		return
	}
	if chat.Backend == chatmodel.BackendDSH && (action == "subagents" || strings.HasPrefix(action, "subagents/")) {
		a.dshSubagentResponse(w, r, id, chat, action)
		return
	}
	if chat.Backend == chatmodel.BackendDSH && action == "delete" {
		apiError(w, 409, "DeepSeek Harness session management is unavailable")
		return
	}
	if chat.Backend.IsACP() && (action == "agent" || action == "agent/config") {
		a.acpAgentResponse(w, r, id, chat, action)
		return
	}
	if chat.Backend.IsACP() && (action == "rename" || action == "delete" || action == "archive" || action == "fork") {
		a.acpManageResponse(w, r, id, chat, action)
		return
	}
	if isMeetingNotesChat(chat) {
		read := (r.Method == http.MethodGet || r.Method == http.MethodHead) && (action == "" || action == "history" || action == "events")
		if !read && !(r.Method == http.MethodPost && action == "stop" && chat.UserID == id.User.ID) {
			apiError(w, http.StatusConflict, "Meeting notes are read-only")
			return
		}
	}
	if chat.OriginKind == localAgentOrigin && (!chat.LocalSession || chat.Delegated) && r.Method != http.MethodGet && r.Method != http.MethodHead && action != "approvals" && action != "stop" && action != "delete" {
		apiError(w, http.StatusConflict, "Continue a child agent through its parent conversation")
		return
	}
	if action == "library-mcps" && (r.Method == http.MethodPut || r.Method == http.MethodDelete) {
		a.chatLibraryMCPResponse(w, r, id.User.ID, chat)
		return
	}
	if action == "" && r.Method == "GET" {
		apiJSON(w, 200, transportWindow(r, a.snapshotForViewer(chat, id.User.ID)))
		return
	}
	if action == "upload" && r.Method == http.MethodPost {
		if !a.store.CanUploadProject(id.User.ID, chat.ProjectID) {
			apiError(w, 403, "File upload permission is disabled")
			return
		}
		a.sessionFilesResponse(w, r, chat, "upload")
		return
	}
	if (action == "workspace" || action == "files" || action == "file" || action == "git") && (r.Method == "GET" || r.Method == "HEAD" || action == "git" && r.Method == "POST") {
		if r.Method == "POST" && !a.store.CanControlChat(id.User.ID, chat.ID) {
			apiError(w, 403, "Chat is read-only")
			return
		}
		a.sessionFilesResponse(w, r, chat, action)
		return
	}
	if action == "tool-detail" && r.Method == "GET" {
		a.toolDetailResponse(w, r, a.snapshotWithTool(r.Context(), chat, r.URL.Query().Get("ref")), started)
		return
	}
	if action == "tool-image" && (r.Method == "GET" || r.Method == "HEAD") {
		a.toolImageResponse(w, r, a.snapshotWithTool(r.Context(), chat, r.URL.Query().Get("ref")))
		return
	}
	if action == "history" && r.Method == "GET" {
		before := r.URL.Query().Get("before")
		if strings.HasPrefix(before, "native-") && chat.Backend == chatmodel.BackendCodex {
			// Codex continues from its own cursor; no loaded window is involved.
			page, err := a.store.codexHistoryPage(r.Context(), chat, before)
			if errors.Is(err, errHistoryCursor) {
				apiError(w, 400, "Invalid history cursor")
			} else if err != nil {
				apiError(w, 503, "Native session history is unavailable")
			} else {
				apiJSON(w, 200, transportSession(r, page))
			}
			return
		}
		if before == "" && chat.Backend == chatmodel.BackendAntigravity && chat.Status != chatmodel.StatusRunning {
			// 完整原生重载是独立视图，不把未确认的实时尾部当成原生正文。
			ctx := context.WithValue(r.Context(), antigravityNativeViewKey{}, true)
			var err error
			chat, err = a.store.readHistoryContext(ctx, chat)
			if err != nil {
				apiError(w, 503, "Native session history is unavailable")
				return
			}
		}
		current := a.snapshotForViewer(chat, id.User.ID)
		if current.History != nil && current.History.Error != "" {
			apiError(w, 503, "Native session history is unavailable")
			return
		}
		page, err := historyPage(current, before)
		if err != nil {
			if errors.Is(err, errHistoryCursor) {
				apiError(w, 400, "Invalid history cursor")
			} else {
				apiError(w, 503, "Native session history is unavailable")
			}
			return
		}
		apiJSON(w, 200, transportSession(r, page))
		return
	}
	if action == "events" && r.Method == "GET" {
		a.chatStream(w, r, id.User.ID, chat.ID)
		return
	}
	if action == "attachments" && (r.Method == "GET" || r.Method == "HEAD") {
		a.attachmentResponse(w, r, chat)
		return
	}
	if action == "voice" && (r.Method == "GET" || r.Method == "HEAD") {
		a.voiceResponse(w, r, chat)
		return
	}
	// Recheck permissions on mutation; neither the browser nor capability fields
	// on an earlier snapshot can authorize a write.
	allowed := a.store.CanControlChat(id.User.ID, chat.ID)
	if action == "stop" && r.Method == "POST" {
		if !sessionCapabilities(chat, id.User.ID, allowed).stop {
			apiError(w, 404, "聊天不存在")
			return
		}
		a.stopTurnResponse(w, r, chat, id.User.ID)
		return
	}
	if !allowed {
		apiError(w, 404, "聊天不存在")
		return
	}
	if action == "rename" && r.Method == "POST" {
		a.renameChatResponse(w, r, id.User.ID, chat)
		return
	}
	if action == "archive" && r.Method == "POST" {
		if chat.Backend == chatmodel.BackendDSH {
			a.dshArchiveResponse(w, r, id, chat, false)
			return
		}
		a.archiveChatResponse(w, r, id.User.ID, chat)
		return
	}
	if action == "delete" && r.Method == "POST" {
		a.deleteChatResponse(w, r, id.User.ID, chat)
		return
	}
	if action == "fork" && r.Method == "POST" {
		if !a.store.CanCreateChat(id.User.ID, chat.ProjectID) {
			apiError(w, 403, "无权在该项目创建聊天")
			return
		}
		var input struct {
			Backend       chatmodel.Backend             `json:"backend"`
			Model         string                        `json:"model"`
			Effort        string                        `json:"reasoning_effort"`
			TurnID        string                        `json:"turn_id"`
			ConfigOptions chatmodel.AgentConfigSettings `json:"config_options,omitempty"`
		}
		if !decodeJSON(w, r, &input) {
			return
		}
		if input.TurnID != "" && (input.Backend != chat.Backend || !chatmodel.ValidID(input.TurnID)) {
			apiError(w, 400, "invalid native fork turn")
			return
		}
		selection := chat
		selection.Backend = input.Backend
		options := chatmodel.CodexOptions{Model: input.Model, ReasoningEffort: input.Effort}
		if !requireClientBackend(w, r, input.Backend) {
			return
		}
		if chat.Backend == chatmodel.BackendDSH || input.Backend == chatmodel.BackendDSH {
			if chat.Backend != input.Backend || input.Model != "" || input.Effort != "" {
				apiError(w, 409, "DeepSeek Harness conversion is unavailable")
				return
			}
			options.ConfigOptions = input.ConfigOptions
			fork, err := a.forkDSHChat(r.Context(), chat, options, id, input.TurnID)
			if err != nil {
				var partial dshForkPartialError
				if errors.As(err, &partial) {
					apiJSON(w, 502, map[string]any{"error": partial.Error(), "code": "dsh_fork_partial", "recovery_id": partial.RecoveryID})
				} else {
					apiError(w, 409, "DeepSeek Harness fork failed; refresh the conversation and retry")
				}
				return
			}
			fork.NativeSessionID = ""
			a.store.setChatCapabilities(&fork, id.User.ID)
			apiJSON(w, 201, transportWindow(r, fork))
			return
		}
		if len(input.ConfigOptions) > 0 {
			apiError(w, 400, "Agent configuration is unavailable")
			return
		}
		if input.Backend.HasAgentConfig() {
			apiError(w, 409, "Agent conversion is unavailable")
			return
		}
		if !a.enabled(input.Backend) {
			apiError(w, 409, "agent 未启用或尚未安装")
			return
		}
		if err := a.validateSelection(r.Context(), selection, options); err != nil {
			apiError(w, 400, err.Error())
			return
		}
		var fork chatmodel.Session
		var err error
		if input.Backend == chat.Backend {
			fork, err = a.forkNativeChat(r.Context(), chat, options, id.User.ID, input.TurnID)
		} else {
			fork, err = a.forkChat(r.Context(), chat.ID, input.Backend, options, id.User.ID)
		}
		if err != nil {
			apiError(w, 409, err.Error())
			return
		}
		fork.NativeSessionID = ""
		a.store.setChatCapabilities(&fork, id.User.ID)
		apiJSON(w, 201, transportWindow(r, fork))
		return
	}
	if action == "approvals" && r.Method == "POST" {
		a.approvalResponse(w, r, chat, id.User.ID)
		return
	}
	if action == "queue" && r.Method == "POST" {
		a.queueResponse(w, r, chat, id)
		return
	}
	if action == "goal" && r.Method == "POST" {
		a.goalCommandResponse(w, r, chat, id)
		return
	}
	if action == "commands" && r.Method == "POST" {
		if chat.Backend == chatmodel.BackendDSH {
			a.dshCommandResponse(w, r, chat, id)
		} else {
			a.agentCommandResponse(w, r, chat, id)
		}
		return
	}
	if action != "messages" || r.Method != "POST" {
		apiError(w, 404, "接口不存在")
		return
	}
	input, valid := readMessageInput(w, r)
	if !valid {
		return
	}
	a.submitChatMessage(w, r, id, chat, input)
}

// Shared submission path for the main composer and authorized project plugins.
func (a *App) submitChatMessage(w http.ResponseWriter, r *http.Request, id authIdentity, chat chatmodel.Session, input messageInput) {
	if !a.store.CanControlChat(id.User.ID, chat.ID) {
		apiError(w, http.StatusForbidden, "Chat is read-only")
		return
	}
	input.kanbanReferences = chat.ProjectPlugin == "" && !chat.AutomationChat
	input.userID = id.User.ID
	input.agentIdentity = &id
	if len(input.ClientMessageID) > 128 {
		apiError(w, 400, "Invalid client message ID")
		return
	}
	voiceSubmission := input.voice != nil
	if voiceSubmission && input.ClientMessageID != "" {
		key := voiceSubmissionKey{chat: chat.ID, user: id.User.ID, clientID: input.ClientMessageID}
		unlock := key.lock(a.store)
		defer unlock()
		if r.Context().Err() != nil {
			return
		}
		// A retry can have waited for the original upload. Recheck access before
		// returning its result or admitting a replacement.
		current, err := a.identity(r)
		if err != nil || current.User.ID != id.User.ID {
			apiError(w, http.StatusUnauthorized, "请先登录")
			return
		}
		if !a.store.CanControlChat(id.User.ID, chat.ID) {
			apiError(w, http.StatusForbidden, "Chat is read-only")
			return
		}
		target, err := a.store.voiceReceipt(key)
		if err != nil {
			apiError(w, http.StatusInternalServerError, "Could not check voice submission")
			return
		}
		if target != "" {
			a.acceptedMessage(w, r, id.User.ID, target)
			return
		}
		input.voiceReceipt = &key
	}
	if voiceSubmission && !input.wikiQuestion {
		if err := validateVoicePrompt(input.Message); err != nil {
			apiError(w, http.StatusBadRequest, err.Error())
			return
		}
	} else if chat.Backend != chatmodel.BackendDSH && input.Backend != chatmodel.BackendDSH && !chat.Backend.IsACP() && !input.Backend.IsACP() {
		if err := validateGoalInput(input); err != nil {
			apiError(w, 400, err.Error())
			return
		}
	}
	source := chat
	if input.Backend != "" && !requireClientBackend(w, r, input.Backend) {
		return
	}
	if input.Backend != "" && input.Backend != chat.Backend && (input.Backend.HasAgentConfig() || chat.Backend.HasAgentConfig()) {
		apiError(w, 409, "Agent conversion is unavailable; create a separate chat")
		return
	}
	if input.Backend != "" {
		if input.Backend != chat.Backend {
			chat.PermissionMode = ""
		}
		chat.Backend = input.Backend
	}
	if !a.enabled(chat.Backend) {
		apiError(w, 409, "agent 未启用或尚未安装")
		return
	}
	options := chatmodel.CodexOptions{Model: input.Model, ReasoningEffort: input.Effort, ConfigOptions: input.ConfigOptions}
	if err := a.validateSelection(r.Context(), chat, options); err != nil {
		apiError(w, 400, err.Error())
		return
	}
	if err := chatmodel.ValidatePermissionMode(chat.Backend, input.PermissionMode); err != nil {
		apiError(w, 400, err.Error())
		return
	}
	if input.PermissionMode != "" {
		catalog, err := a.permissionCatalog(r.Context(), chat)
		if err != nil {
			permissionDiscoveryUnavailable(w)
			return
		}
		if err := catalog.Validate(input.PermissionMode); err != nil {
			apiError(w, 400, err.Error())
			return
		}
	}
	if input.Delivery != "" && input.Delivery != "queue" && input.Delivery != "steer" {
		apiError(w, 400, "Invalid message delivery")
		return
	}
	if voiceSubmission {
		if !a.prepareVoiceMessage(w, r, &input) || r.Context().Err() != nil {
			return
		}
		if !input.wikiQuestion {
			if err := validateVoicePrompt(input.Message); err != nil {
				apiError(w, http.StatusBadRequest, err.Error())
				return
			}
		}
		// Transcription can outlive a sign-out or revocation. A completed
		// inference does not authorize persisting or submitting the recording.
		current, err := a.identity(r)
		if err != nil || current.User.ID != id.User.ID {
			apiError(w, http.StatusUnauthorized, "请先登录")
			return
		}
		if !a.store.CanControlChat(current.User.ID, source.ID) {
			apiError(w, http.StatusForbidden, "Chat is read-only")
			return
		}
		// An HTTP submission is not yet an active turn. Keep shutdown from
		// reclaiming its audio or receipt before queue/turn admission completes.
		a.turnMu.Lock()
		if a.closing {
			a.turnMu.Unlock()
			apiError(w, http.StatusServiceUnavailable, "agent service is stopping")
			return
		}
		a.turns.Add(1)
		a.turnMu.Unlock()
		defer a.turns.Done()
	}
	if chat.Backend == chatmodel.BackendDSH {
		if err := a.validateDSHInput(chat, input, options, r.Context()); err != nil {
			if errors.Is(err, agent.ErrDSHRecovering) {
				apiJSON(w, http.StatusConflict, map[string]string{"code": "dsh_recovering", "error": err.Error()})
			} else {
				apiError(w, http.StatusBadRequest, err.Error())
			}
			return
		}
	}
	if input.kanbanReferences {
		if err := a.store.validateKanbanReferences(r.Context(), source.ProjectID, source.ID, input.KanbanThreadIDs); err != nil {
			kanbanResponse(w, nil, err)
			return
		}
	}
	cleanupVoice := func(targetChatID string) {
		a.store.deleteVoiceReceipt(input.voiceReceipt, targetChatID)
		if input.voice != nil && input.voice.Saved != nil && input.voice.persisted {
			a.store.deleteVoiceRecord(targetChatID, input.voice.Saved.ID)
			input.voice.persisted = false
		}
	}
	if takeover, err := a.takeOverWorkMandateInput(r.Context(), source.ID, input); err != nil {
		apiError(w, http.StatusConflict, err.Error())
		return
	} else if takeover && input.Delivery == "" {
		// Human input starts a separate ordinary turn after exact owned cleanup.
		input.Delivery = "queue"
	}
	// A busy chat keeps the message for later or passes it to the running
	// turn. Switching agents and automation follow-ups still need an idle chat.
	if input.Delivery != "" && chat.Backend == source.Backend && !chat.AutomationChat {
		if err := a.persistUploadedVoice(chat.ID, id.User.ID, input.voice); err != nil {
			apiError(w, http.StatusInternalServerError, "Could not save voice recording")
			return
		}
		delivered, err := a.deliverWhileRunning(r.Context(), chat, input, options)
		var inputErr agentInputError
		if errors.Is(err, errInvalidMessage) || errors.As(err, &inputErr) {
			cleanupVoice(chat.ID)
			apiError(w, 400, err.Error())
			return
		}
		if err != nil {
			cleanupVoice(chat.ID)
			if errors.Is(err, agent.ErrDSHRecovering) {
				apiJSON(w, http.StatusConflict, map[string]string{"code": "dsh_recovering", "error": err.Error()})
			} else {
				apiError(w, 409, err.Error())
			}
			return
		}
		if delivered {
			a.acceptedMessage(w, r, id.User.ID, chat.ID)
			return
		}
	}
	if chat.Backend != source.Backend && (source.NativeSessionID != "" || source.Status != chatmodel.StatusReady) {
		if !a.store.CanCreateChat(id.User.ID, source.ProjectID) {
			apiError(w, 403, "无权在该项目创建聊天")
			return
		}
		forked, err := a.forkChat(r.Context(), source.ID, chat.Backend, options, id.User.ID)
		if err != nil {
			apiError(w, 409, err.Error())
			return
		}
		chat = forked
	}
	if err := a.persistUploadedVoice(chat.ID, id.User.ID, input.voice); err != nil {
		if chat.ID != source.ID {
			a.store.discardFork(chat)
		}
		apiError(w, http.StatusInternalServerError, "Could not save voice recording")
		return
	}
	if err := a.startTurnWithInput(chat, input, options); err != nil {
		cleanupVoice(chat.ID)
		status := 400
		if strings.Contains(err.Error(), "running turn") || errors.Is(err, errNativeSessionBusy) || errors.Is(err, errSessionConversion) || errors.Is(err, issues.ErrLocked) || errors.Is(err, issues.ErrLockOwnerUnknown) {
			status = 409
		}
		if errors.Is(err, ErrUpdateInProgress) {
			status = http.StatusServiceUnavailable
			w.Header().Set("Retry-After", "30")
		}
		if chat.ID != source.ID {
			a.store.discardFork(chat)
		}
		if errors.Is(err, agent.ErrDSHRecovering) {
			apiJSON(w, http.StatusConflict, map[string]string{"code": "dsh_recovering", "error": err.Error()})
		} else {
			apiError(w, status, err.Error())
		}
		return
	}
	a.acceptedMessage(w, r, id.User.ID, chat.ID)
}
func (a *App) validateSelection(ctx context.Context, chat chatmodel.Session, options chatmodel.CodexOptions) error {
	if chat.Backend.HasAgentConfig() {
		return chatmodel.ValidateAgentConfigOptions(options)
	}
	if err := chatmodel.ValidateCodexOptions(options); err != nil {
		return err
	}
	if chat.Backend == chatmodel.BackendClaude {
		if err := chatmodel.ValidateClaudeEffort(options.ReasoningEffort); err != nil {
			return err
		}
		if options.ReasoningEffort == "" {
			return nil
		}
	}
	all, err := a.store.Agents()
	if err != nil {
		return err
	}
	for _, v := range all {
		if v.Backend == chat.Backend && len(v.Catalog.Models) > 0 {
			if chat.Backend == chatmodel.BackendClaude {
				model := options.Model
				if model == "" {
					model = v.Catalog.DefaultModel
					if model == "" {
						model = "default"
					}
				}
				entry, known := v.Catalog.Find(model)
				if !known || len(entry.Efforts) == 0 {
					return fmt.Errorf("This model has no adjustable reasoning level.")
				}
				options.Model = model
			}
			return v.Catalog.Validate(options)
		}
	}
	if chat.Backend == chatmodel.BackendClaude {
		return fmt.Errorf("This model has no adjustable reasoning level.")
	}
	return nil
}
func (a *App) startTurn(chat chatmodel.Session, prompt string, options chatmodel.CodexOptions) error {
	return a.startTurnWithInput(chat, messageInput{Message: prompt}, options)
}
func (a *App) startTurnWithInput(chat chatmodel.Session, input messageInput, options chatmodel.CodexOptions) error {
	return a.startMessageWithQueue(chat, input, options, nil)
}

func (a *App) startMessageWithQueue(chat chatmodel.Session, input messageInput, options chatmodel.CodexOptions, entry *queuedMessage) error {
	if err := a.validateAgentInput(chat, input, options); err != nil {
		return err
	}
	if (input.Delivery == "queue" || input.Delivery == "steer") && runningMessageIsCommand(input.Message) {
		if err := validateMessage(input.Message, len(input.files)); err != nil {
			return queuedCommandAdmissionError(err)
		}
		if chat.Backend != chatmodel.BackendDSH && !chat.Backend.IsACP() {
			if err := validateGoalInput(input); err != nil {
				return queuedCommandAdmissionError(err)
			}
		}
		if len(input.files) > 0 && chat.Backend != chatmodel.BackendDSH {
			return queuedCommandAdmissionError(fmt.Errorf("Agent commands do not accept attachments"))
		}
		// 目录发现不持有 turnMu；原生控制不能伪造模型回合，
		// 但带任务的 plan、goal set 和 prompt/Skill 仍走真实回合。
		command, err := a.queuedSlashCommand(context.Background(), chat, input.Message, len(input.files) > 0)
		if err != nil {
			return err
		}
		slash := chatmodel.ParseSlashCommand(input.Message)
		control := command.Kind == "control" && !(command.Name == "plan" && slash.Arguments != "")
		// DSH 与 ACP 排队的原生命令不走 Spool 本地 ParseGoalCommand。
		if chat.Backend != chatmodel.BackendDSH && !chat.Backend.IsACP() {
			if goal, _ := chatmodel.ParseGoalCommand(input.Message); goal != nil {
				control = goal.Action != "set"
			}
		}
		if control {
			if entry == nil {
				entry = &queuedMessage{id: chatmodel.NewID(), input: input, options: options, createdAt: time.Now().UnixMilli()}
			}
			return a.startQueuedNativeCommand(chat, input, options, entry)
		}
	}
	if chat.AutomationChat {
		return a.startIssueFollowup(chat, input, options)
	}
	return a.startTurnWithCallback(chat, input, options, nil)
}
func (a *App) startTurnWithCallback(chat chatmodel.Session, input messageInput, options chatmodel.CodexOptions, finished func(error)) error {
	return a.startTurnWithContext(context.Background(), chat, input, options, finished)
}

func (a *App) startTurnWithContext(parent context.Context, chat chatmodel.Session, input messageInput, options chatmodel.CodexOptions, finished func(error)) error {
	if isMeetingNotesChat(chat) {
		return errors.New("Meeting notes are read-only")
	}
	if err := validateMCPSelection(input.MCPServers); err != nil {
		return err
	}
	if chat.Backend != chatmodel.BackendDSH && !chat.Backend.IsACP() {
		if err := validateGoalInput(input); err != nil {
			return err
		}
	}
	if chat.Backend == chatmodel.BackendDSH && input.dshWiki != nil {
		if err := a.validateDSHInput(chat, input, options, parent); err != nil {
			return err
		}
		parent = context.WithValue(parent, dshWikiQuestionKey{}, input.dshWiki)
	}
	if chat.Backend.IsACP() && !input.freshNativeSession {
		if input.agentIdentity != nil {
			if err := a.checkACPSource(parent, *input.agentIdentity, chat.ID); err != nil {
				return err
			}
		} else if err := a.store.checkAntigravityBinding(parent, chat.ID); err != nil {
			return err
		}
		chat, _ = a.store.getSession(chat.ID)
	}
	a.turnMu.Lock()
	defer a.turnMu.Unlock()
	_, remoteDelegation := parent.Value(federationDelegationGuardKey{}).(federationDelegationGuard)
	if a.nativeCommandRunning(chat.ID) || (chat.OriginKind == localAgentOrigin || remoteDelegation || input.freshNativeSession) && a.activeTurns[chat.ID] != nil {
		return fmt.Errorf("this chat already has a running turn")
	}
	if a.closing {
		return fmt.Errorf("agent service is stopping")
	}
	if a.updating {
		return ErrUpdateInProgress
	}
	if input.workMandate != nil {
		p, _ := parent.Value(workMandatePreparationKey{}).(*workMandatePreparation)
		if p == nil || p.app != a || p.authority != *input.workMandate || p.released || p.transferred || p.ctx.Err() != nil {
			return os.ErrPermission
		}
	}
	if input.freshNativeSession {
		if err := a.prepareWorkRecoveryNativeTurn(parent, chat); err != nil {
			return err
		}
	}
	directory, err := a.store.sessionDirectory(chat)
	if err != nil {
		return err
	}
	if _, err = agent.WorkingDirectory(directory); err != nil {
		return fmt.Errorf("project directory is unavailable")
	}
	if err := parent.Err(); err != nil {
		return err
	}
	if chat.Backend.IsACP() || chat.Backend == chatmodel.BackendDSH {
		if latest, ok := a.store.getSession(chat.ID); ok {
			chat.NativeSessionID = latest.NativeSessionID
			chat.NativeSessionPath = latest.NativeSessionPath
		}
	}
	releaseSource, err := a.acquireNativeSessionLease(chat)
	if err != nil {
		return err
	}
	turn, err := a.store.beginSubmittedTurn(parent, chat.ID, chat.Backend, input, options)
	if err != nil {
		releaseSource()
		return err
	}
	for i := range turn.Parts {
		if turn.Parts[i].Role == "user" {
			turn.Parts[i].ClientMessageID = input.ClientMessageID
		}
	}
	if input.freshNativeSession {
		// 事务成功后才切换实时窗口；旧原生正文不会成为新会话的上下文。
		chat.NativeSessionID, chat.NativeSessionPath = "", ""
		chat.Transcript, chat.Turns, chat.History, chat.NativeHistory = chatmodel.Transcript{}, nil, nil, nil
		// HTTP 请求结束不取消已准入的新用户回合，与普通 composer 生命周期一致。
		if input.workMandate == nil {
			parent = context.WithValue(context.WithoutCancel(parent), workRecoveryUserTurnKey{}, true)
		}
	}
	turn = a.seedLiveTurn(chat, turn)
	if input.agentStarted != nil {
		input.agentStarted(turn.ID)
	}
	if input.workMandate != nil {
		if execution, ok := parent.Value(workMandateExecutionContextKey{}).(context.Context); ok {
			preparation := parent.Value(workMandatePreparationKey{})
			dshSource := parent.Value(workRecoveryDSHSourceKey{})
			parent = context.WithValue(execution, workMandatePreparationKey{}, preparation)
			if dshSource != nil {
				parent = context.WithValue(parent, workRecoveryDSHSourceKey{}, dshSource)
			}
		}
		parent = context.WithValue(parent, workMandateSourceKey{}, workMandateSource{*input.workMandate, turn.ID})
	}
	ctx, control := a.registerTurn(parent, chat.ID, turn.ID)
	if input.workMandate != nil {
		control.mandate = input.workMandate
		preparation := parent.Value(workMandatePreparationKey{}).(*workMandatePreparation)
		preparation.transferred = true
		delete(a.workMandatePreparations, preparation)
		if a.workMandates != nil {
			delete(a.workMandates.preparing, preparation.authority.AttemptID)
		}
		// Preparation already owns this execution's running/WaitGroup slot.
		a.runningTurns--
	}
	if input.agentIdentity != nil {
		ctx = context.WithValue(ctx, agentIdentityKey{}, *input.agentIdentity)
	}
	if input.agentTaskMessages != nil {
		ctx = context.WithValue(ctx, agentTaskMessagesKey{}, *input.agentTaskMessages)
	}
	if input.workMandate == nil {
		a.turns.Add(1)
	}
	go func() {
		defer a.turns.Done()
		defer releaseSource()
		result, err := a.executeTurn(ctx, chat.ID, input.Message, turn, nil, input.files, input.writableDirectories)
		if input.agentFinished != nil {
			input.agentFinished(result, err)
		}
		releaseSource()
		if input.workMandate != nil {
			if settleErr := a.settleWorkMandateAttempt(context.Background(), *input.workMandate, turn.ID); settleErr != nil {
				log.Printf("event=work_mandate_settlement_failed turn=%s error=%q", turn.ID, settleErr)
			}
		}
		if exitErr := a.recordWorkMandateParentExit(context.Background(), chat.ID, turn.ID); exitErr != nil {
			log.Printf("event=work_mandate_parent_exit_failed turn=%s error=%q", turn.ID, exitErr)
		}
		a.releaseTurn(chat.ID, control)
		if finished != nil {
			finished(err)
		}
		if err != nil {
			log.Printf("chat %s: %v", chat.ID, err)
			// An ordinary stop/failure still leaves its queue for the user. An
			// explicit human takeover runs its separate message only after cleanup.
			if input.workMandate == nil || !a.workMandateHumanTakeover(*input.workMandate, turn.ID) {
				return
			}
		}
		if err := a.startQueued(chat.ID); err != nil {
			log.Printf("chat %s: queued message: %v", chat.ID, err)
		}
	}()
	return nil
}

func (a *App) seedLiveTurn(chat chatmodel.Session, turn chatmodel.Turn) chatmodel.Turn {
	base := cloneTranscript(chat.Transcript)
	inputParts := max(0, turn.InputEnd-turn.PartStart)
	turn.PartStart = len(base.Parts)
	turn.InputEnd = turn.PartStart + inputParts
	turn.PartEnd = turn.PartStart + len(turn.Parts)
	a.liveMu.Lock()
	delete(a.completed, chat.ID)
	a.liveBase[chat.ID] = base
	if a.liveBasePath == nil {
		a.liveBasePath = map[string]string{}
	}
	a.liveBasePath[chat.ID] = chat.NativeSessionPath
	if a.liveHistory == nil {
		a.liveHistory = map[string]*chatmodel.HistoryState{}
	}
	a.liveHistory[chat.ID] = chat.History
	if a.liveNativeHistory == nil {
		a.liveNativeHistory = map[string]*chatmodel.NativeHistorySource{}
	}
	a.liveNativeHistory[chat.ID] = chat.NativeHistory
	a.liveTurns[chat.ID] = append([]chatmodel.Turn(nil), chat.Turns...)
	a.live[chat.ID] = turn
	a.liveMu.Unlock()
	return turn
}

// runTurn is the synchronous core used by process lifecycle tests and local callers.
func (a *App) runTurn(ctx context.Context, id, prompt string, emit func(agent.AgentEvent) error, options ...chatmodel.CodexOptions) (agent.AgentResult, error) {
	skipLocalGoal := false
	if a.store != nil {
		if meta, ok := a.store.getSession(id); ok && (meta.Backend == chatmodel.BackendDSH || meta.Backend.IsACP()) {
			skipLocalGoal = true
		}
	}
	if !skipLocalGoal {
		if err := validateGoalInput(messageInput{Message: prompt}); err != nil {
			return agent.AgentResult{}, err
		}
	}
	a.turnMu.Lock()
	if a.nativeCommandRunning(id) {
		a.turnMu.Unlock()
		return agent.AgentResult{}, fmt.Errorf("this chat already has a running turn")
	}
	if a.closing {
		a.turnMu.Unlock()
		return agent.AgentResult{}, fmt.Errorf("agent service is stopping")
	}
	if a.updating {
		a.turnMu.Unlock()
		return agent.AgentResult{}, ErrUpdateInProgress
	}
	a.turnMu.Unlock()
	if meta, ok := a.store.getSession(id); ok && meta.Backend.IsACP() {
		identity, authenticated := ctx.Value(agentIdentityKey{}).(authIdentity)
		if authenticated {
			if err := a.checkACPSource(ctx, identity, id); err != nil {
				return agent.AgentResult{}, err
			}
		} else if err := a.store.checkAntigravityBinding(ctx, id); err != nil {
			return agent.AgentResult{}, err
		}
	}
	chat, _ := a.store.getContext(ctx, id)
	if chat.Backend == chatmodel.BackendDSH && !isMeetingNotesChat(chat) {
		var opts chatmodel.CodexOptions
		if len(options) > 0 {
			opts = options[0]
		}
		input := messageInput{Message: prompt}
		if scope, ok := ctx.Value(dshWikiQuestionKey{}).(*dshWikiQuestionScope); ok {
			input.wikiQuestion, input.dshWiki = true, scope
		}
		if err := a.validateDSHInput(chat, input, opts, ctx); err != nil {
			return agent.AgentResult{}, err
		}
	}
	a.turnMu.Lock()
	if a.nativeCommandRunning(id) {
		a.turnMu.Unlock()
		return agent.AgentResult{}, fmt.Errorf("this chat already has a running turn")
	}
	if a.closing {
		a.turnMu.Unlock()
		return agent.AgentResult{}, fmt.Errorf("agent service is stopping")
	}
	if a.updating {
		a.turnMu.Unlock()
		return agent.AgentResult{}, ErrUpdateInProgress
	}
	if chat.Backend.IsACP() || chat.Backend == chatmodel.BackendDSH {
		if latest, ok := a.store.getSession(id); ok {
			chat.NativeSessionID = latest.NativeSessionID
			chat.NativeSessionPath = latest.NativeSessionPath
		}
	}
	releaseSource, err := a.acquireNativeSessionLease(chat)
	if err != nil {
		a.turnMu.Unlock()
		return agent.AgentResult{}, err
	}
	defer releaseSource()
	turn, err := a.store.BeginTurn(id, prompt, options...)
	if err != nil {
		a.turnMu.Unlock()
		return agent.AgentResult{}, err
	}
	turn = a.seedLiveTurn(chat, turn)
	ctx, control := a.registerTurn(ctx, id, turn.ID)
	a.turns.Add(1)
	a.turnMu.Unlock()
	defer a.turns.Done()
	defer a.releaseTurn(id, control)
	return a.executeTurn(ctx, id, prompt, turn, emit, nil, nil)
}
func (a *App) executeTurn(ctx context.Context, id, prompt string, turn chatmodel.Turn, emit func(agent.AgentEvent) error, files []uploadedAttachment, writableDirectories []string) (agent.AgentResult, error) {
	ctx = context.WithValue(ctx, agentDelegationWaitKey{}, &agentDelegationWait{store: a.store})
	chat, _ := a.store.Get(id)
	if chat.Backend.IsACP() {
		return a.executeACPTurn(ctx, chat, turn, emit, files, writableDirectories)
	}
	isNotes := isMeetingNotesChat(chat)
	dshSourceEnvironment := ""
	if chat.Backend == chatmodel.BackendDSH {
		dshSourceEnvironment = a.store.dshSourceEnvironment()
	}
	beforeRun := true
	finish := func(result agent.AgentResult, runErr error) (agent.AgentResult, error) {
		if isNotes || chat.OriginKind == localAgentOrigin {
			// Internal runs never change the normal project chat permission preference.
			result.PermissionMode = ""
		}
		if isNotes {
			if runErr == nil && strings.HasPrefix(turn.Prompt, meetingNotesSynthesisPrefix) {
				runErr = a.store.validateMeetingNotesSynthesis(ctx, id, result)
			}
			if runErr != nil && !errors.Is(runErr, context.Canceled) {
				runErr = errors.New("Meeting notes generation failed. Check the configured Agent.")
			}
		}
		runErr = errors.Join(runErr, a.workMandateExecutionStop(ctx, id, turn.ID))
		settledQueue := false
		a.liveMu.Lock()
		if chat.Backend == chatmodel.BackendDSH {
			var settleErr error
			settledQueue, settleErr = a.settleDSHRunSteeringLocked(id, turn, result)
			if settleErr == nil {
				result.Parts = ownedParts(result.Parts)
				settleErr = a.store.hydrateDSHSteeringReceipts(id, result.SessionID, result.Parts)
			}
			if settleErr != nil {
				runErr = errors.Join(runErr, settleErr)
			}
		}
		if current, ok := a.live[id]; ok && current.ID == turn.ID {
			if runErr != nil {
				status := chatmodel.ToolFailed
				if errors.Is(runErr, context.Canceled) {
					status = "stopped"
				}
				finishLiveTasks(&current, status)
				a.live[id] = current
			}
			inputCount := max(0, min(current.InputEnd-current.PartStart, len(current.Parts)))
			if !result.PartsFinal && len(current.Parts) > inputCount {
				result.Parts = append([]chatmodel.Part(nil), current.Parts[inputCount:]...)
			}
		}
		// DSH 的终态持久化只访问数据库与运行回合缓存，不调用 Host 或 App。
		// 持有 liveMu 直到 completed 安装，使 SSE 的终态通知与失败输入原子可见。
		if chat.Backend != chatmodel.BackendDSH {
			a.liveMu.Unlock()
		}
		err := a.store.FinishTurn(id, turn.ID, result, runErr, statusForAgentError(runErr))
		pushStatus := chatmodel.StatusFailed
		publishedCommandResult := false
		if chat.Backend != chatmodel.BackendDSH {
			a.liveMu.Lock()
		}
		requeued := a.endSteeringLocked(id, turn.ID, runErr != nil) || settledQueue
		if err == nil {
			terminal := turn
			spans := 1 + result.Steered
			if current, ok := a.live[id]; ok && current.ID == turn.ID {
				terminal = current
			} else if stopped, ok := a.completed[id]; ok && stopped.turn.ID == turn.ID {
				terminal, spans = stopped.turn, max(spans, stopped.spans)
			}
			if persisted, ok := a.store.runtimeTurn(id); ok && persisted.ID == turn.ID {
				terminal.NativeTurnID = persisted.NativeTurnID
			}
			if chat.Backend == chatmodel.BackendDSH {
				terminal.NativeTurnIDs = append([]string(nil), result.NativeTurnIDs...)
			}
			terminal.Status = statusForAgentError(runErr)
			terminal.Compacting = false
			terminal.PendingApproval = nil
			terminal.FinishedAt = time.Now().UnixMilli()
			if saved, ok := a.store.runtimeTurn(id); ok && saved.ID == turn.ID {
				terminal.Status, terminal.FinishedAt, terminal.Error = saved.Status, saved.FinishedAt, saved.Error
			}
			if runErr != nil {
				terminal.Error = chatmodel.Clip(runErr.Error(), 8192)
			}
			if result.PartsFinal {
				// 即使取消导致实时回调拒收末尾事件，runner 也已结算完整输出。
				// 保留本回合的输入前缀，只替换 provider 提供的输出。
				inputCount := max(0, min(terminal.InputEnd-terminal.PartStart, len(terminal.Parts)))
				terminal.Parts = append(append([]chatmodel.Part(nil), terminal.Parts[:inputCount]...), result.Parts...)
				for i := inputCount; i < len(terminal.Parts); i++ {
					if chat.Backend == chatmodel.BackendDSH {
						decorateDSHAttachment(id, &terminal.Parts[i])
					}
					if toolPart(terminal.Parts[i]) {
						terminal.Parts[i].Tool = summarizeTool(terminal.Parts[i])
					}
				}
				terminal.PartEnd = terminal.PartStart + len(terminal.Parts)
				terminal.Reply = result.Text
			} else if result.Text != "" {
				missing := result.Text
				if strings.HasPrefix(result.Text, terminal.Reply) {
					missing = result.Text[len(terminal.Reply):]
				} else if strings.HasSuffix(terminal.Reply, result.Text) {
					// Steering providers may return only the latest answer, which
					// is already covered by the live transcript's attributed text.
					missing = ""
				}
				if missing != "" {
					// Result-only recovery has no per-byte provenance. Do not infer
					// model origin from an earlier, potentially unrelated message.
					appendTurnText(&terminal, chatmodel.Part{Role: "assistant", Kind: "text", Model: result.Model, Text: missing})
				}
				terminal.Reply = result.Text
			}
			if chat.Backend == chatmodel.BackendDSH && result.CommandResult != nil {
				cmdStatus := result.CommandResult.Status
				if cmdStatus == "" {
					cmdStatus = "completed"
				}
				historyStatus := result.CommandResult.HistoryStatus
				if historyStatus == "" {
					historyStatus = "unverified"
				}
				a.queueMu.Lock()
				a.appendCommandResultLocked(id, chatmodel.CommandResult{
					ID:            turn.ID,
					Kind:          "goal",
					Command:       strings.TrimSpace(turn.Prompt),
					Message:       result.CommandResult.Text,
					Status:        cmdStatus,
					HistoryStatus: historyStatus,
					CreatedAt:     time.Now().UnixMilli(),
				})
				a.queueMu.Unlock()
				publishedCommandResult = true
			}
			noNativeTurnReceipt := chat.Backend == chatmodel.BackendDSH && result.CommandResult != nil && runErr == nil && len(result.NativeTurnIDs) == 0 && terminal.NativeTurnID == "" && result.Text == "" && len(result.Parts) == 0
			if noNativeTurnReceipt {
				if stopped, ok := a.completed[id]; ok && stopped.turn.ID == turn.ID {
					delete(a.completed, id)
				}
			} else {
				finished := completedTurn{turn: terminal, spans: spans, nativeHistory: a.liveNativeHistory[id]}
				if chat.Backend == chatmodel.BackendDSH {
					finished.nativeHistory = a.store.dshCompletionHistory(id, result, finished.nativeHistory)
					if (beforeRun || result.DSHInputNotSubmitted) && runErr != nil && terminal.Status != chatmodel.StatusStopped {
						finished.dshUnsubmittedSource = new(a.store.dshUnsubmittedSource(chat, result, dshSourceEnvironment))
						finished.dshUnsubmittedTail = dshHistoryTailID(a.liveTurns[id])
					}
				}
				a.completed[id] = finished
			}
			pushStatus = terminal.Status
			delete(a.live, id)
			delete(a.liveBase, id)
			delete(a.liveBasePath, id)
			delete(a.liveHistory, id)
			delete(a.liveNativeHistory, id)
			delete(a.liveTurns, id)
			if !noNativeTurnReceipt {
				finishedID := terminal.ID
				finishedAt := terminal.FinishedAt
				time.AfterFunc(30*time.Second, func() {
					a.liveMu.Lock()
					if value, ok := a.completed[id]; ok && value.turn.ID == finishedID && value.turn.FinishedAt == finishedAt {
						delete(a.completed, id)
					}
					a.liveMu.Unlock()
				})
			}
		} else if errors.Is(err, errTurnChanged) {
			// A stopped turn may finish after the user has already submitted a
			// follow-up turn. Never replace that newer live turn with the old
			// provider result or an obsolete failure marker.
		} else {
			failed := turn
			failed.Reply, failed.Model, failed.Activities = result.Text, result.Model, result.Activities
			failed.Status, failed.FinishedAt, failed.Error = chatmodel.StatusFailed, time.Now().UnixMilli(), "Could not persist this response: "+err.Error()
			failed.Compacting = false
			a.live[id] = failed
		}
		a.liveMu.Unlock()
		if publishedCommandResult {
			a.notifyCommandChange(id)
		}
		if requeued {
			a.queueChanged(id)
		}
		if !isWorkMandateRootTurn(ctx, id, turn.ID) && !errors.Is(err, errTurnChanged) && (pushStatus == chatmodel.StatusCompleted || pushStatus == chatmodel.StatusFailed) {
			kind := "completed"
			if pushStatus == chatmodel.StatusFailed {
				kind = "failed"
			}
			a.enqueuePush(pushJob{chatID: id, turnID: turn.ID, kind: kind})
		}
		if err != nil {
			return result, fmt.Errorf("could not save response: %w", err)
		}
		return result, runErr
	}
	if err := ctx.Err(); err != nil {
		return finish(agent.AgentResult{}, err)
	}
	var binary string
	if !isNotes {
		var err error
		binary, err = a.runner.Binary(chat.Backend)
		if err != nil {
			return finish(agent.AgentResult{}, err)
		}
	}
	directory, err := a.store.sessionDirectory(chat)
	if err != nil {
		return finish(agent.AgentResult{}, err)
	}
	request := agent.AgentRequest{ChatID: id, TurnID: turn.ID, Backend: chat.Backend, Binary: binary, WorkingDirectory: directory, NativeSessionID: chat.NativeSessionID, Prompt: prompt, Model: turn.RequestedModel, ReasoningEffort: turn.ReasoningEffort}
	request.FreshSession, _ = ctx.Value(workRecoveryUserTurnKey{}).(bool)
	if source, ok := ctx.Value(workMandateSourceKey{}).(workMandateSource); ok {
		request.FreshSession, request.ReapAfterTurn = true, true
		request.BeforeTranscript = func(ctx context.Context) error {
			tx, err := a.store.db.BeginTx(ctx, nil)
			if err != nil {
				return err
			}
			defer tx.Rollback()
			return a.checkWorkMandateSourceTx(ctx, tx, source.authority, turn.ID, false)
		}
	}
	if guard, ok := ctx.Value(federationDelegationGuardKey{}).(federationDelegationGuard); ok {
		// Code Mode delegates ordinary prompts. Direct remote chats can also use
		// native commands and keep the provider process as in a normal chat.
		_, scoped := ctx.Value(agentTaskMessagesKey{}).(agentTaskMessageScope)
		request.ReapAfterTurn = scoped || chat.Backend == chatmodel.BackendDSH
		request.BeforeTranscript = func(ctx context.Context) error { return guard(ctx, directory) }
		if err := request.BeforeTranscript(ctx); err != nil {
			return finish(agent.AgentResult{}, err)
		}
	}
	if !isNotes && !(chat.Backend == chatmodel.BackendDSH && chat.ProjectPlugin == "wiki") {
		request.Library, err = a.store.ChatLibrary(chat.ProjectID, chat.ID, prompt)
		if err != nil {
			return finish(agent.AgentResult{}, err)
		}
	}
	if chat.ProjectPlugin == "" && !chat.AutomationChat {
		request.SystemPrompt, err = a.store.kanbanSystemPrompt(ctx, chat)
		if err != nil {
			return finish(agent.AgentResult{}, err)
		}
	}
	if chat.Backend == chatmodel.BackendDSH && !isNotes {
		input := messageInput{Message: prompt, files: files, writableDirectories: writableDirectories}
		if scope, ok := ctx.Value(dshWikiQuestionKey{}).(*dshWikiQuestionScope); ok {
			input.wikiQuestion, input.dshWiki = true, scope
		}
		if err := a.validateDSHInput(chat, input, chatmodel.CodexOptions{Model: turn.RequestedModel, ReasoningEffort: turn.ReasoningEffort, ConfigOptions: turn.ConfigOptions}, ctx); err != nil {
			return finish(agent.AgentResult{}, err)
		}
		// 关联的 Kanban JSON 是引用数据，不是可信系统策略；
		// 保留原始用户文本，并使用同一原生输入标识。
		kanbanReference := request.SystemPrompt
		request.SystemPrompt = ""
		if kanbanReference != "" {
			request.Prompt = prompt + "\n\n<project-thread-reference-data>\n" + kanbanReference + "</project-thread-reference-data>"
		}
		saved, err := a.store.agentConfigChoices(chat.ID)
		if err != nil {
			return finish(agent.AgentResult{}, err)
		}
		request.ConfigOptions, request.ConfigDefaults = turn.ConfigOptions, saved
		request.PermissionMode = turn.PermissionMode
		if err := a.configureDSHRequest(ctx, &request); err != nil {
			return finish(agent.AgentResult{}, err)
		}
		previousBeforeTranscript := request.BeforeTranscript
		request.BeforeTranscript = func(ctx context.Context) error {
			if previousBeforeTranscript != nil {
				if err := previousBeforeTranscript(ctx); err != nil {
					return err
				}
			}
			current, exists := a.store.getSession(chat.ID)
			if !exists || current.Backend != chatmodel.BackendDSH || !a.enabled(current.Backend) || chat.NativeSessionID != "" && current.NativeSessionID != chat.NativeSessionID {
				return errors.New("DeepSeek Harness conversation changed")
			}
			if err := a.store.checkDSHBinding(current); err != nil {
				return err
			}
			if identity, authenticated := ctx.Value(agentIdentityKey{}).(authIdentity); authenticated {
				user, err := a.store.authenticateHash(identity.TokenHash)
				if err != nil || user.User.ID != identity.User.ID || !a.store.CanControlChat(identity.User.ID, chat.ID) {
					return errors.New("Conversation access denied")
				}
			}
			if current.ProjectID != chat.ProjectID || current.ProjectPlugin != chat.ProjectPlugin {
				return errors.New("DeepSeek Harness workflow changed")
			}
			if kanbanReference != "" {
				latest, err := a.store.kanbanSystemPrompt(ctx, current)
				if err != nil || latest != kanbanReference {
					return errors.New("Project thread reference data changed before input")
				}
			}
			if current.ProjectPlugin == "wiki" {
				return ctx.Err() // Wiki 的无工具快照会在下方独立重验。
			}
			return a.recheckDSHLibrary(current, prompt, request.Library)
		}
		request.ReconcileConfig = func(ctx context.Context, invalid []string) error {
			if err := request.BeforeTranscript(ctx); err != nil {
				return err
			}
			return a.store.reconcileAgentConfigChoices(ctx, chat.ID, saved, nil, invalid)
		}
	}
	request.NativeSessionPath = chat.NativeSessionPath
	if chat.Backend != chatmodel.BackendDSH {
		request.PermissionMode = turn.PermissionMode
	}
	request.WritableDirectories = writableDirectories
	scope, hasMessageScope := ctx.Value(agentTaskMessagesKey{}).(agentTaskMessageScope)
	if chat.OriginKind == localAgentOrigin {
		if !hasMessageScope || scope.peer != localAgentServer {
			return finish(agent.AgentResult{}, errors.New("The local child turn is not authorized"))
		}
		execution, ok := ctx.Value(localDelegationExecutionKey{}).(localDelegationExecution)
		if !ok || !sameCleanPath(execution.directory, directory) {
			return finish(agent.AgentResult{}, errDelegationWorkspaceUnavailable)
		}
		request.ReapAfterTurn = true
		request.BeforeTranscript = func(ctx context.Context) error {
			if err := execution.check(ctx); err != nil {
				return err
			}
			if err := execution.checkMode(ctx); err != nil {
				return err
			}
			tx, err := a.store.db.BeginTx(ctx, nil)
			if err != nil {
				return err
			}
			defer tx.Rollback()
			var allowed bool
			if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM session_workspaces w JOIN projects p ON p.id=?
				WHERE w.session_id=? AND w.directory=? AND p.archived=0 AND EXISTS(SELECT 1 FROM project_members m
				WHERE m.project_id=p.id AND m.user_id=? AND COALESCE((SELECT access FROM project_member_own_access
				WHERE project_id=p.id AND user_id=m.user_id),'create')='create'))`, chat.ProjectID, chat.ID, execution.directory, chat.UserID).Scan(&allowed); err != nil {
				return err
			}
			if !allowed {
				return os.ErrPermission
			}
			grant := agentMCPGrant{chat: chat.ID, turn: turn.ID, messageTask: &scope}
			grant.identity.User.ID = chat.UserID
			return a.checkChildAgentMessageScope(ctx, tx, grant)
		}
	}
	request.Files, err = a.materializeAttachments(id, files)
	if err != nil {
		return finish(agent.AgentResult{}, err)
	}
	for _, file := range request.Files {
		for _, current := range turn.Attachments {
			if current.ID == file.ID {
				request.Attachments = append(request.Attachments, file)
				break
			}
		}
	}
	request.Approve = func(ctx context.Context, request chatmodel.ApprovalRequest) (chatmodel.ApprovalResponse, error) {
		if chat.OriginKind == localAgentOrigin {
			return a.requestScopedApproval(ctx, id, turn.ID, scope.user, request)
		}
		return a.requestApproval(ctx, id, turn.ID, request)
	}
	releaseMCP := func() {}
	if hasMessageScope {
		mcp, release, err := a.agentTaskMessageMCPGrant(ctx, scope, id, turn.ID)
		if err != nil {
			return finish(agent.AgentResult{}, err)
		}
		releaseMCP = release
		defer releaseMCP()
		request.MCP = mcp
	} else if source, ok := ctx.Value(workMandateSourceKey{}).(workMandateSource); ok && a.allowsAgentCodeMode(chat) {
		identity := authIdentity{User: User{ID: source.authority.UserID}}
		mcp, release, err := a.agentMCPGrant(ctx, identity, id, turn.ID)
		if err != nil {
			return finish(agent.AgentResult{}, err)
		}
		releaseMCP, request.MCP = release, mcp
		defer releaseMCP()
		if mcp != nil {
			request.RestrictHostWrites = func() { a.restrictAgentMCPWrites(mcp, turn.ID) }
			request.SetHostPlanning = a.agentMCPPlanningCallback(mcp, turn.ID)
		}
	} else if identity, ok := ctx.Value(agentIdentityKey{}).(authIdentity); ok && a.allowsAgentCodeMode(chat) {
		mcp, release, err := a.agentMCPGrant(ctx, identity, id, turn.ID)
		if err != nil {
			return finish(agent.AgentResult{}, err)
		}
		releaseMCP = release
		defer releaseMCP()
		request.MCP = mcp
		if mcp != nil {
			request.RestrictHostWrites = func() { a.restrictAgentMCPWrites(mcp, turn.ID) }
			request.SetHostPlanning = a.agentMCPPlanningCallback(mcp, turn.ID)
		}
	}
	if chat.Backend == chatmodel.BackendDSH && chat.ProjectPlugin == "wiki" {
		scope, _ := ctx.Value(dshWikiQuestionKey{}).(*dshWikiQuestionScope)
		if err := a.configureDSHWikiQuestion(ctx, chat, scope, &request); err != nil {
			return finish(agent.AgentResult{}, err)
		}
	}
	if isNotes {
		if err := a.configureMeetingNotesTurn(ctx, chat, &request); err != nil {
			return finish(agent.AgentResult{}, err)
		}
		if err := a.runMeetingNotesBatches(ctx, chat, &turn, &request); err != nil {
			return finish(agent.AgentResult{}, err)
		}
	}
	if err := ctx.Err(); err != nil {
		return finish(agent.AgentResult{}, err)
	}
	if chat.OriginKind == localAgentOrigin {
		if err := request.BeforeTranscript(ctx); err != nil {
			return finish(agent.AgentResult{}, err)
		}
	}
	beforeRun = false
	result, runErr := a.runAgentWithDelegations(ctx, request, func(event agent.AgentEvent) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if event.AgentState != nil && chat.Backend == chatmodel.BackendDSH {
			if err := a.store.touchSession(id); err != nil {
				return err
			}
		}
		if event.Type == "session" {
			if err := a.store.setTurnNativeSession(id, turn.ID, event.SessionID, event.WorkingDirectory); err != nil {
				return err
			}
		}
		if event.Part != nil && chat.Backend == chatmodel.BackendDSH {
			part := *event.Part
			decorateDSHAttachment(id, &part)
			event.Part = &part
		}
		var replacement *chatmodel.Session
		if event.Type == "history" && chat.Backend == chatmodel.BackendDSH {
			if event.History == nil {
				return errors.New("DSH history replacement is missing")
			}
			latest, exists := a.store.getSession(id)
			if !exists {
				return errTurnChanged
			}
			projected, err := a.store.projectDSHHistory(latest, *event.History)
			if err != nil {
				return err
			}
			if err := a.store.attributeTurnsContext(ctx, &projected); err != nil {
				return err
			}
			replacement = &projected
		}
		a.liveMu.Lock()
		current, ok := a.live[id]
		if !ok {
			current = turn
		} else if current.ID != turn.ID {
			a.liveMu.Unlock()
			return errTurnChanged
		}
		requeued := false
		switch event.Type {
		case "history":
			if replacement != nil {
				var err error
				current, err = a.replaceDSHHistoryLocked(*replacement, current, event.TurnID)
				if err != nil {
					a.liveMu.Unlock()
					return err
				}
			}
		case "steered", "unsteered":
			nativeID, nativeTurn := "", ""
			if event.Part != nil {
				nativeID, nativeTurn = event.Part.InputID, event.Part.NativeTurnID
			}
			var err error
			requeued, err = a.settleSteeringLocked(id, &current, event.SteerID, nativeID, event.Type == "steered", nativeTurn)
			if err != nil {
				a.liveMu.Unlock()
				return err
			}
		case "session":
			current.MeetingReceiver = event.MeetingReceiver
		case "compaction":
			current.Compacting = event.Compacting
		case "turn":
			current.NativeTurnID = event.TurnID
			if chat.Backend == chatmodel.BackendDSH && !slices.Contains(current.NativeTurnIDs, event.TurnID) {
				current.NativeTurnIDs = append(append([]string(nil), current.NativeTurnIDs...), event.TurnID)
			}
		case "delta":
			current.Reply += event.Text
			part := chatmodel.Part{Role: "assistant", Kind: "text", Model: current.Model, Text: event.Text}
			if event.Part != nil {
				part.ID, part.Phase, part.TextOrigin = event.Part.ID, event.Part.Phase, event.Part.TextOrigin
			}
			appendTurnText(&current, part)
		case "message":
			if event.Part != nil && event.Part.ID != "" {
				for i := range current.Parts {
					if current.Parts[i].Role == "assistant" && current.Parts[i].Kind == "text" && current.Parts[i].ID == event.Part.ID {
						current.Parts[i].Phase = event.Part.Phase
					}
				}
			}
		case "retract":
			removed := map[string]bool{}
			for _, id := range event.RetractedIDs {
				removed[id] = true
			}
			parts := make([]chatmodel.Part, 0, len(current.Parts))
			current.Reply = ""
			for _, part := range current.Parts {
				if part.Role == "assistant" && removed[part.ID] {
					continue
				}
				parts = append(parts, part)
				if part.Role == "assistant" && part.Kind == "text" {
					current.Reply += part.Text
				}
			}
			current.Parts = parts
		case "part":
			if event.Part != nil {
				if chat.Backend == chatmodel.BackendDSH && event.Part.Replace {
					part := *event.Part
					part.Replace = false
					replaced := false
					for i := range current.Parts {
						if part.ID != "" && current.Parts[i].ID == part.ID && current.Parts[i].Role == part.Role && current.Parts[i].Kind == part.Kind {
							current.Parts[i] = part
							replaced = true
							break
						}
					}
					if !replaced {
						appendTurnPart(&current, part)
					}
					current.Reply = ""
					for _, part := range current.Parts {
						if part.Role == "assistant" && part.Kind == "text" {
							current.Reply += part.Text
						}
					}
				} else if event.Part.Kind == "thinking" {
					appendTurnText(&current, *event.Part)
				} else {
					appendTurnPart(&current, *event.Part)
				}
			}
		case "model":
			current.Model = event.Model
			current.ReasoningEffort = event.ReasoningEffort
			// A provider may announce the model after the first reasoning or
			// tool event. Backfill every assistant part from this turn so live
			// parts have the same model metadata as the native transcript.
			for i := range current.Parts {
				if current.Parts[i].Role == "assistant" && current.Parts[i].Model == "" {
					current.Parts[i].Model = event.Model
				}
			}
		case "activity":
			current.Activities = boundedActivities(append(current.Activities, event.Text))
			part := chatmodel.Part{Role: "assistant", Kind: "context", Model: current.Model, Text: event.Text}
			if event.Part != nil {
				part = *event.Part
			}
			appendTurnPart(&current, part)
		case "tool":
			// A call announced earlier has finished; if it was never announced
			// (an item that only completes), show it now.
			if event.Part != nil && !updateTurnTool(&current, *event.Part) {
				appendTurnPart(&current, *event.Part)
			}
		}
		current.PartEnd = current.PartStart + len(current.Parts)
		a.live[id] = current
		a.liveMu.Unlock()
		if requeued {
			a.queueChanged(id)
		}
		if err := a.store.SaveRunningTurn(id, current); err != nil {
			return err
		}
		if replacement != nil {
			if err := a.store.touchSession(id); err != nil {
				return err
			}
		}
		if emit != nil {
			return emit(event)
		}
		return nil
	})
	releaseMCP()
	return finish(result, runErr)
}
func (a *App) Close() error {
	a.closeOnce.Do(func() { close(a.shutdown) })
	if a.meetingStop != nil {
		a.meetingStop()
		<-a.meetingDone
	}
	if a.federationStop != nil {
		a.federationStop()
		<-a.federationDone
	}
	a.turnMu.Lock()
	a.closing = true
	for preparation := range a.workMandatePreparations {
		preparation.cancel()
	}
	for chat, control := range a.activeTurns {
		if err := a.store.recordWorkMandateTurnCause(chat, control.id, "host_shutdown"); err != nil {
			log.Printf("event=work_mandate_cause_failed turn=%s error=%q", control.id, err)
		}
		control.cancel()
	}
	for chat, retiring := range a.retiringTurns {
		for control := range retiring {
			if err := a.store.recordWorkMandateTurnCause(chat, control.id, "host_shutdown"); err != nil {
				log.Printf("event=work_mandate_cause_failed turn=%s error=%q", control.id, err)
			}
			control.cancel()
		}
	}
	a.turnMu.Unlock()
	a.closeWorkMandateRuntime()
	a.disconnectRemoteDesktopUser("")
	var err error
	if closer, ok := a.runner.(interface{ Close() error }); ok {
		err = closer.Close()
	}
	a.turns.Wait()
	a.closeAgentMCP()
	a.streams.Wait()
	a.closePush()
	a.filesMu.Lock()
	if a.filesRoot != "" {
		_ = os.RemoveAll(a.filesRoot)
		a.filesRoot = ""
	}
	a.uploads = nil
	a.filesMu.Unlock()
	return err
}
func statusForAgentError(err error) chatmodel.SessionStatus {
	if err == nil {
		return chatmodel.StatusCompleted
	}
	if errors.Is(err, context.Canceled) || strings.Contains(strings.ToLower(err.Error()), "agent stopped") {
		return chatmodel.StatusStopped
	}
	return chatmodel.StatusFailed
}
func startSSE(w http.ResponseWriter) bool {
	if _, ok := w.(http.Flusher); !ok {
		apiError(w, 500, "streaming unavailable")
		return false
	}
	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Accel-Buffering", "no")
	return true
}
func writeSSE(w http.ResponseWriter, event string, v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	controller := http.NewResponseController(w)
	_ = controller.SetWriteDeadline(time.Now().Add(15 * time.Second))
	if _, err = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, data); err != nil {
		return err
	}
	return controller.Flush()
}

type chatStreamForkMode struct {
	ID   string `json:"id"`
	Mode string `json:"mode,omitempty"`
}

func chatStreamForkModes(turns []chatmodel.Turn) []chatStreamForkMode {
	var modes []chatStreamForkMode
	for _, turn := range turns {
		if turn.ForkMode != "" {
			modes = append(modes, chatStreamForkMode{ID: turn.ID, Mode: turn.ForkMode})
		}
	}
	return modes
}

func (s *Store) acpAgentCapabilitiesMap() map[chatmodel.Backend]chatmodel.AgentCapabilities {
	caps := map[chatmodel.Backend]chatmodel.AgentCapabilities{}
	if infos, err := s.Agents(); err == nil {
		for _, info := range infos {
			if info.Backend.HasAgentConfig() && info.Capabilities != nil {
				caps[info.Backend] = *info.Capabilities
			}
		}
	}
	return caps
}

func (s *Store) acpAgentCapabilities(backend chatmodel.Backend) chatmodel.AgentCapabilities {
	if !backend.HasAgentConfig() {
		return chatmodel.AgentCapabilities{}
	}
	return s.acpAgentCapabilitiesMap()[backend]
}

func chatStreamSignature(turn chatmodel.Turn, turns []chatmodel.Turn, history *chatmodel.HistoryState, status chatmodel.SessionStatus, transcript chatmodel.Transcript, nativeHistory *chatmodel.NativeHistorySource, updated int64, queued ...chatmodel.QueuedMessage) [sha256.Size]byte {
	data, _ := json.Marshal(struct {
		Turn          chatmodel.Turn
		Turns         []chatmodel.Turn        `json:",omitempty"`
		History       *chatmodel.HistoryState `json:",omitempty"`
		Status        chatmodel.SessionStatus
		Transcript    chatmodel.Transcript
		NativeHistory *chatmodel.NativeHistorySource `json:",omitempty"`
		UpdatedAt     int64
		Queued        []chatmodel.QueuedMessage `json:",omitempty"`
	}{turn, turns, history, status, transcript, nativeHistory, updated, queued})
	return sha256.Sum256(data)
}

func chatStreamTurn(chat chatmodel.Session) chatmodel.Turn {
	if chat.Backend.IsACP() {
		for _, turn := range chat.Turns {
			if turn.Status == chatmodel.StatusRunning {
				return turn
			}
		}
	}
	if len(chat.Turns) > 0 {
		return chat.Turns[len(chat.Turns)-1]
	}
	return chatmodel.Turn{}
}

func chatStreamWindow(r *http.Request, chat chatmodel.Session) chatmodel.Session {
	if chat.Backend.IsACP() {
		// 原生历史与有界实时叠加层均可更新；窗口不能遮蔽旧回合或实际前台回合。
		return transportSession(r, chat)
	}
	return transportWindow(r, chat)
}

func (a *App) chatStream(w http.ResponseWriter, r *http.Request, user, id string) {
	// Subscribe and capture agent capabilities before the snapshot so neither a
	// turn start nor a discovery refresh during initialization can be missed.
	sub := a.store.changes.subscribe()
	defer sub.close()
	initialAgentCaps := a.store.acpAgentCapabilitiesMap()
	initialCommandState := chatmodel.Session{ID: id}
	a.setCommandSnapshot(&initialCommandState)
	var nativeProbe nativeStreamProbe
	initialMeta, initialMetaErr := scanSession(a.store.db.QueryRow(`SELECT `+sessionColumns+` FROM sessions WHERE id=?`, id))
	if initialMetaErr == nil && probeIdleNative(initialMeta) {
		// 在读取初始快照前采集文件版本：既覆盖首帧期间并发写入，也避免建连 1 秒后无条件二次全量重读。
		nativeProbe.changed(initialMeta.Backend, initialMeta.NativeSessionPath)
	}
	chat, ok := a.accessibleChatContext(r.Context(), user, id)
	if !ok {
		apiError(w, 404, "聊天不存在")
		return
	}
	if !startSSE(w) {
		return
	}
	chat = a.snapshotForViewer(chat, user)
	initial := chatStreamWindow(r, chat)
	if err := writeSSE(w, "snapshot", initial); err != nil {
		return
	}
	transcriptSnapshot := chat.Transcript
	streamTurns := chat.Turns
	streamHistory := chat.History
	streamNativeHistory := chat.NativeHistory
	baseTranscript := chat.Transcript
	a.liveMu.Lock()
	if hydrated, exists := a.liveBase[id]; exists && !chat.Backend.IsACP() {
		baseTranscript = hydrated
	}
	a.liveMu.Unlock()
	var ticker, nativeTicker *time.Ticker
	var frames, nativeFrames <-chan time.Time
	var nativeChanged bool
	defer func() {
		if ticker != nil {
			ticker.Stop()
		}
		if nativeTicker != nil {
			nativeTicker.Stop()
		}
	}()
	heart := time.NewTicker(a.streamHeartbeat)
	defer heart.Stop()
	previous := chatStreamSignature(chatStreamTurn(initial), initial.Turns, initial.History, initial.Status, initial.Transcript, initial.NativeHistory, max(initial.UpdatedAt, initial.SnapshotUpdatedAt), initial.Queued...)
	cached := chatStreamTurn(chat)
	// 缓存历史读取前的命令状态；若读取期间操作完成，即使数据库版本未变，
	// 下一次检查仍会重读历史。
	cachedCommandResults := initialCommandState.CommandResults
	cachedCommandOperation := initialCommandState.CommandOperation
	cachedUpdated := chat.UpdatedAt
	cachedPath := chat.NativeSessionPath
	if cachedPath == "" && initialMetaErr == nil {
		cachedPath = initialMeta.NativeSessionPath
	}
	var nextTranscriptProbe time.Time
	cachedTitle := chat.Title
	cachedCapabilities := chatCapabilities{control: *chat.CanControl, edit: *chat.CanEdit, stop: *chat.CanStop, delete: *chat.CanDelete}
	cachedAgentCaps := initialAgentCaps[chat.Backend]
	previousMetadata, _ := json.Marshal(sessionMetadata(dshCommandsForClient(r, chat)))
	woke := false
	for {
		// Poll only indexed metadata. Never decode an entire conversation on every
		// streaming frame; live replies are already available in memory.
		meta, err := scanSession(a.store.db.QueryRow(`SELECT `+sessionColumns+` FROM sessions WHERE id=?`, id))
		if err != nil || !a.store.CanAccessChat(user, id) {
			return
		}
		allowed := a.store.CanControlChat(user, id)
		capabilities := sessionCapabilities(meta, user, allowed)
		// 运行中的回合沿用帧轮询；空闲流只在数据变更、原生文件变化或心跳时唤醒。
		if meta.Status == chatmodel.StatusRunning && ticker == nil {
			ticker = time.NewTicker(100 * time.Millisecond)
			frames = ticker.C
		} else if meta.Status != chatmodel.StatusRunning && ticker != nil {
			ticker.Stop()
			ticker, frames = nil, nil
		}
		// A provider can announce its cwd before writing a file. Retry the
		// filename-only lookup periodically even when this SSE is the only
		// viewer; never parse full native history on every frame.
		if meta.Status == chatmodel.StatusRunning && meta.Backend == chatmodel.BackendClaude && meta.NativeSessionID != "" && !time.Now().Before(nextTranscriptProbe) {
			nextTranscriptProbe = time.Now().Add(time.Second)
			if path, err := a.store.refreshTranscriptPath(meta, false); err == nil {
				meta.NativeSessionPath = path
			}
		}
		// 来源定位保留数据库地址；补读失败可能清空响应路径，不能因此停止探测恢复或触发无限重读。
		nativeBackend, nativePath := meta.Backend, meta.NativeSessionPath
		revisionChanged := cachedUpdated != meta.UpdatedAt
		pathChanged := cachedPath != meta.NativeSessionPath
		currentAgentCaps := a.store.acpAgentCapabilities(meta.Backend)
		agentCapsChanged := meta.Backend.HasAgentConfig() && cachedAgentCaps != currentAgentCaps
		forkModesChanged := false
		commandState := chatmodel.Session{ID: id}
		a.setCommandSnapshot(&commandState)
		commandChanged := !slices.Equal(cachedCommandResults, commandState.CommandResults) ||
			(cachedCommandOperation == nil) != (commandState.CommandOperation == nil) ||
			cachedCommandOperation != nil && commandState.CommandOperation != nil && *cachedCommandOperation != *commandState.CommandOperation
		needContext := revisionChanged || nativeChanged || pathChanged || agentCapsChanged || commandChanged || (meta.LocalSession && woke) || cachedTitle != meta.Title || cachedCapabilities != capabilities
		if probeIdleNative(meta) && nativeTicker == nil {
			if !nativeProbe.tracks(nativeBackend, nativePath) {
				if needContext {
					// 本轮即将补读历史（如从运行转空闲），先采集读取前文件版本。
					nativeProbe.changed(nativeBackend, nativePath)
				} else {
					nativeProbe.known = false
				}
			}
			nativeTicker = time.NewTicker(nativeStreamProbeInterval)
			nativeFrames = nativeTicker.C
		} else if !probeIdleNative(meta) && nativeTicker != nil {
			nativeTicker.Stop()
			nativeTicker, nativeFrames = nil, nil
			nativeProbe.known = false
		}
		// 命令状态保存在内存中，即使 SQLite 版本更新失败，也必须刷新原生历史。
		// 共享历史也可能在元数据未变时失效，心跳时仍需复查。
		if needContext {
			latest, ok := a.store.getContext(r.Context(), id)
			if !ok {
				return
			}
			latest = a.snapshotForViewer(latest, user)
			capabilities = sessionCapabilities(latest, user, allowed)
			capabilities.apply(&latest)
			sourceChanged := transcriptSnapshot.SourceID != latest.Transcript.SourceID || meta.Backend == chatmodel.BackendDSH && nativeHistoryRevisionChanged(streamNativeHistory, latest.NativeHistory)
			forkModesChanged = !slices.Equal(chatStreamForkModes(streamTurns), chatStreamForkModes(latest.Turns))
			meta = latest
			if (sourceChanged || nativeChanged) && len(latest.Turns) == 0 {
				// 空回合不能用 turn 帧撤回；首次补读未变的空文件也不能重复发送。
				window := chatStreamWindow(r, latest)
				signature := chatStreamSignature(chatStreamTurn(window), window.Turns, window.History, window.Status, window.Transcript, window.NativeHistory, max(window.UpdatedAt, window.SnapshotUpdatedAt), window.Queued...)
				if signature != previous {
					if err := writeSSE(w, "snapshot", window); err != nil {
						return
					}
					previous = signature
				}
			}
			pathChanged = pathChanged || sourceChanged
			streamTurns = latest.Turns
			streamHistory = latest.History
			streamNativeHistory = latest.NativeHistory
			metadata := sessionMetadata(dshCommandsForClient(r, latest))
			encoded, _ := json.Marshal(metadata)
			if string(encoded) != string(previousMetadata) {
				// Task metadata can change even when no turn is running or present.
				if err := writeSSE(w, "metadata", metadata); err != nil {
					return
				}
				previousMetadata = encoded
			}
			transcriptSnapshot = latest.Transcript
			baseTranscript = latest.Transcript
			cached = chatStreamTurn(latest)
			cachedCommandResults = commandState.CommandResults
			cachedCommandOperation = commandState.CommandOperation
			cachedUpdated = meta.UpdatedAt
			cachedPath = latest.NativeSessionPath
			if cachedPath == "" {
				cachedPath = nativePath
			}
			cachedTitle = meta.Title
			cachedCapabilities = capabilities
			cachedAgentCaps = currentAgentCaps
		}
		a.liveMu.Lock()
		current, live := a.live[id]
		// ACP 已由原生历史与 OnEvent 内存投影合并；再次叠加前台缓存会覆盖迟到更新。
		live = live && !meta.Backend.IsACP()
		if live {
			// Read the overlay and its matching base together. A GET may have
			// rebased the live turn since the previous streaming frame.
			current.Parts = ownedParts(current.Parts)
			current = a.withSteeringLocked(id, current)
			current = a.projectApprovalLocked(id, user, current)
			baseTranscript = a.liveBase[id]
			streamHistory = a.liveHistory[id]
			if meta.Backend == chatmodel.BackendDSH {
				streamNativeHistory = a.liveNativeHistory[id]
			}
			streamTurns = append(append([]chatmodel.Turn(nil), a.liveTurns[id]...), current)
		}
		a.liveMu.Unlock()
		if !live || meta.Status != chatmodel.StatusRunning {
			current = cached
		} else {
			transcriptSnapshot = runningTranscript(baseTranscript, current)
		}
		// Idle history already went out in the snapshot. Only live or revised
		// state needs a window/signature; do not serialize it every 100 ms.
		if current.ID != "" && (revisionChanged || nativeChanged || pathChanged || agentCapsChanged || forkModesChanged || (live && meta.Status == chatmodel.StatusRunning)) {
			status := meta.Status
			if live && meta.Status == chatmodel.StatusRunning {
				status = current.Status
			}
			window := chatmodel.Session{ID: id, Backend: meta.Backend, NativeHistory: streamNativeHistory, History: streamHistory, Turns: append([]chatmodel.Turn(nil), streamTurns...), Transcript: transcriptSnapshot}
			if len(window.Turns) > 0 && window.Turns[len(window.Turns)-1].ID == current.ID {
				window.Turns[len(window.Turns)-1] = current
			}
			window = chatStreamWindow(r, window)
			if len(window.Turns) > 0 {
				current = chatStreamTurn(window)
			}
			// Resend at the new revision if metadata overtook an older turn event.
			queued := a.queuedMessages(id)
			if queued == nil {
				queued = []chatmodel.QueuedMessage{}
			}
			updatedAt := max(meta.UpdatedAt, meta.SnapshotUpdatedAt)
			signature := chatStreamSignature(current, window.Turns, window.History, status, window.Transcript, window.NativeHistory, updatedAt, queued...)
			if signature != previous {
				commandState := chatmodel.Session{ID: id}
				a.setCommandSnapshot(&commandState)
				commandState = dshCommandsForClient(r, commandState)
				value := struct {
					Turn          chatmodel.Turn                 `json:"turn"`
					Turns         []chatmodel.Turn               `json:"turns"`
					History       *chatmodel.HistoryState        `json:"history,omitempty"`
					NativeHistory *chatmodel.NativeHistorySource `json:"native_history,omitempty"`
					Transcript    chatmodel.Transcript           `json:"transcript"`
					Status        chatmodel.SessionStatus        `json:"status"`
					Title         string                         `json:"title"`
					UpdatedAt     int64                          `json:"updated_at"`
					Backend       chatmodel.Backend              `json:"backend"`
					Model         string                         `json:"model,omitempty"`
					Effort        string                         `json:"reasoning_effort,omitempty"`
					Permission    string                         `json:"permission_mode,omitempty"`
					// Always present, so an emptied queue clears the copy a client holds.
					Queued           []chatmodel.QueuedMessage   `json:"queued_messages"`
					CommandResults   []chatmodel.CommandResult   `json:"command_results"`
					CommandOperation *chatmodel.CommandOperation `json:"command_operation"`
				}{current, window.Turns, window.History, window.NativeHistory, window.Transcript, status, meta.Title, updatedAt, meta.Backend, meta.Model, meta.ReasoningEffort, meta.PermissionMode, queued, commandState.CommandResults, commandState.CommandOperation}
				if err := writeSSE(w, "turn", value); err != nil {
					return
				}
				previous = signature
			}
		}
		nativeChanged = false
		for waiting := true; waiting; {
			select {
			case <-r.Context().Done():
				return
			case <-a.shutdown:
				return
			case <-frames:
				waiting = false
			case <-nativeFrames:
				// 未变时留在等待分支，不轮询数据库或重新解析整段历史。
				if nativeProbe.changed(nativeBackend, nativePath) {
					nativeChanged, waiting = true, false
				}
			case <-sub.wake:
				changes := sub.take()
				if changes&changeAuth != 0 {
					if _, err := a.identity(r); err != nil {
						return
					}
				}
				waiting = changes&(changeNavigation|changeAuth|changeAgents) == 0
			case <-heart.C:
				if _, err := a.identity(r); err != nil {
					return
				}
				if err := writeSSE(w, "ping", map[string]bool{"ok": true}); err != nil {
					return
				}
				waiting = false
			}
		}
		woke = true
	}
}
func (a *App) presenceStream(w http.ResponseWriter, r *http.Request) {
	if !startSSE(w) {
		return
	}
	ticker := time.NewTicker(3 * time.Second)
	defer ticker.Stop()
	for {
		if _, err := a.identity(r); err != nil {
			return
		}
		if err := writeSSE(w, "presence", a.presence.List(a.store)); err != nil {
			return
		}
		select {
		case <-r.Context().Done():
			return
		case <-ticker.C:
		}
	}
}
