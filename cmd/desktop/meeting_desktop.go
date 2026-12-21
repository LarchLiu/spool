package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo"
	chatmodel "spool/internal/model"
)

const (
	desktopMeetingPath           = "/__desktop/meeting"
	desktopMeetingControlTimeout = 20 * time.Second
	// Leave time for session verification, server preflight, and the macOS prompt.
	desktopMeetingStartupTimeout = 90 * time.Second
	// Allow for the server's 75-second WAV read budget plus connection and response time.
	desktopMeetingUploadTimeout = 90 * time.Second
)

var desktopMeetingReply = mygo.NewEvent[desktopMeetingResponse]("spool:meeting-reply")

type desktopMeetingPageRequest struct {
	ID, Action, Project, Account, Title, LocalID string
}

type desktopMeetingResponse struct {
	ID       string                 `json:"id"`
	Snapshot desktopMeetingSnapshot `json:"snapshot"`
	Error    string                 `json:"error,omitempty"`
}

func desktopMeetingNavigation(address, target string) (desktopMeetingPageRequest, bool, bool) {
	var request desktopMeetingPageRequest
	if !chatNavigationAllowed(address, target) {
		return request, false, false
	}
	u, _ := url.Parse(target)
	if u.Path != desktopMeetingPath {
		return request, false, false
	}
	q, err := url.ParseQuery(u.RawQuery)
	if err != nil || u.RawPath != "" || u.Fragment != "" || len(u.RawQuery) > 1600 {
		return request, true, false
	}
	for key, values := range q {
		if len(values) != 1 || key != "id" && key != "action" && key != "project" && key != "account" && key != "title" && key != "local_id" {
			return request, true, false
		}
	}
	request = desktopMeetingPageRequest{q.Get("id"), q.Get("action"), q.Get("project"), q.Get("account"), q.Get("title"), q.Get("local_id")}
	if q.Has("local_id") && (request.Action != "discard" || !chatmodel.ValidID(request.LocalID)) {
		return request, true, false
	}
	if !chatmodel.ValidID(request.ID) || !chatmodel.ValidID(request.Account) || request.Project != "" && !chatmodel.ValidID(request.Project) ||
		q.Has("title") && (request.Action != "start" || len(request.Title) > 256) {
		return request, true, false
	}
	switch request.Action {
	case "status":
		return request, true, true
	case "discard":
		return request, true, request.LocalID != ""
	case "start", "pause", "resume", "stop", "retry":
		return request, true, request.Project != ""
	default:
		return request, true, false
	}
}

// HTTP pages keep MyGo's default IPC restrictions. Consume only the dedicated
// same-origin navigation and reply to the registered source page, never the
// service or another webview. The server mount, account and focus are checked
// again after reading and verifying the native session cookie.
func (p *panel) handleDesktopMeetingNavigation(pageCtx context.Context, address string, page *mygo.Page, plugin bool, event *mygo.NavigateEvent) bool {
	request, reserved, ok := desktopMeetingNavigation(address, event.URL)
	if !reserved {
		return false
	}
	event.PreventDefault()
	if !ok || plugin != (request.Project != "") || !desktopMeetingPageAllowed(address, page.URL(), request.Project, request.Account, plugin) {
		return true
	}
	go func() {
		timeout := desktopMeetingControlTimeout
		if request.Action == "start" || request.Action == "resume" {
			timeout = desktopMeetingStartupTimeout
		}
		ctx, cancel := context.WithTimeout(pageCtx, timeout)
		defer cancel()
		response := desktopMeetingResponse{ID: request.ID}
		var err error
		if request.Action == "status" {
			response.Snapshot, err = p.desktopMeetingStatus(ctx, page, request.Project, request.Account)
		} else {
			response.Snapshot, err = p.desktopMeetingControl(ctx, page, request)
		}
		if err != nil {
			response.Error = err.Error()
		}
		p.window.Update(func() {
			if !p.quitting && desktopMeetingPageAllowed(address, page.URL(), request.Project, request.Account, plugin) {
				_ = desktopMeetingReply.EmitPage(page, response)
			}
		})
	}()
	return true
}

type desktopMeetingSnapshot struct {
	Supported bool                 `json:"supported"`
	State     *desktopMeetingState `json:"state,omitempty"`
}

type desktopMeetingLogin struct {
	account string
	token   [32]byte
	csrf    string
}

type desktopMeetingCaller struct {
	scope   desktopMeetingScope
	address string
	relay   bool
	session *mygo.Session
	ctx     context.Context
	login   desktopMeetingLogin
}

func (p *panel) meetingServerKey(id string) string {
	if id == localDesktopServer {
		return localDesktopServer
	}
	if profile, ok := p.servers.find(id); ok {
		return desktopServerMount(profile)
	}
	return ""
}

// 统一等待截图和录音退出，避免两个独立的回调把更新重启降级为普通退出。
func (p *panel) prepareDesktopQuit(event *mygo.QuitEvent, runOnMain func(func()), quit, relaunch func()) {
	p.quitting = true
	p.quittingAtomic.Store(true)
	p.systemSessionEnding = p.systemSessionEnding || event.SessionEnding
	screenshot := p.cancelScreenshotForQuit()
	var meeting <-chan struct{}
	if p.meetingRecorder != nil {
		meeting = p.meetingRecorder.beginShutdown()
	}
	if p.systemSessionEnding {
		return // OnQuit 给录音一次有界刷盘机会；系统不允许延后退出。
	}
	if p.quitWaiting {
		event.PreventDefault()
		return
	}
	pending := func(done <-chan struct{}) bool {
		if done == nil {
			return false
		}
		select {
		case <-done:
			return false
		default:
			return true
		}
	}
	if !pending(screenshot) && !pending(meeting) {
		return
	}
	event.PreventDefault()
	p.quitWaiting = true
	go func() {
		for _, done := range []<-chan struct{}{screenshot, meeting} {
			if done != nil {
				<-done
			}
		}
		runOnMain(func() {
			p.quitWaiting = false
			if !p.systemSessionEnding {
				if p.updateRelease != nil {
					relaunch()
				} else {
					quit()
				}
			}
		})
	}()
}

// 等待本地音频写盘，但系统注销/关机不应因设备驱动或磁盘停滞而无限等待。
func (p *panel) finishMeetingShutdown() {
	if p.meetingRecorder == nil {
		return
	}
	timer := time.NewTimer(time.Second)
	defer timer.Stop()
	select {
	case <-p.meetingRecorder.beginShutdown():
	case <-timer.C:
	}
}

// 页面重载也会发出会话变更提示。只有冻结的 Cookie 确实发生变化，
// 才中断录音；不依赖远端在线即可辨别本机换号或退出登录。
func (p *panel) checkDesktopMeetingLogin(id string, chat *desktopServerChat) {
	login, loginCtx := chat.meetingLogin, chat.meetingCtx
	if p.meetingRecorder == nil || login.token == ([32]byte{}) || chat.session == nil {
		return
	}
	profile, _ := p.servers.find(id)
	caller := desktopMeetingCaller{scope: desktopMeetingScope{Server: p.meetingServerKey(id)}, address: chat.address,
		relay: desktopMeetingUsesRelayCookie(id, profile), session: chat.session}
	go func() {
		_, cookie, err := caller.cookie()
		if err == nil && sha256.Sum256([]byte(cookie.Value)) == login.token {
			return
		}
		p.window.Update(func() {
			if p.serverChats[id] == chat && chat.meetingCtx == loginCtx && chat.meetingLogin.token == login.token {
				p.invalidateDesktopMeetingLogin(id, chat)
			}
		})
	}()
}

func desktopMeetingUsesRelayCookie(id string, profile desktopServer) bool {
	upstream, _ := url.Parse(profile.Address)
	return id != localDesktopServer && profile.ConnectionID != localDesktopServer && upstream != nil && strings.HasPrefix(upstream.Path, "/web/")
}

// 登录上下文也是 Cookie 的版本号。先在 UI 线程接纳新观察到的
// Cookie，再异步鉴权。已经在途的旧鉴权只能提交到旧版本，不能覆盖新凭据。
func (p *panel) observeDesktopMeetingCookie(id string, chat *desktopServerChat, expected context.Context, observed *[32]byte) bool {
	if expected != nil && chat.meetingCtx != expected {
		return false
	}
	if observed != nil && chat.meetingLogin.token != *observed && chat.meetingLogin.token != ([32]byte{}) {
		p.invalidateDesktopMeetingLogin(id, chat)
	}
	if chat.meetingCtx == nil {
		chat.meetingCtx, chat.meetingCancel = context.WithCancel(context.Background())
	}
	if observed != nil {
		chat.meetingLogin.token = *observed
	}
	return true
}

func (p *panel) invalidateDesktopMeetingLogin(id string, chat *desktopServerChat) {
	if chat.meetingCancel != nil {
		chat.meetingCancel()
		chat.meetingCtx, chat.meetingCancel = nil, nil
	}
	chat.meetingLogin = desktopMeetingLogin{}
	if p.meetingRecorder != nil {
		p.meetingRecorder.detachServer(p.meetingServerKey(id))
	}
}

// 不依据 JS 提供的地址挑选服务器。主聊天只读状态；只有已注册、
// 项目和账号完全匹配的会议窗口可以控制录音。
func desktopMeetingPageAllowed(address, current, project, account string, plugin bool) bool {
	if !chatNavigationAllowed(address, current) {
		return false
	}
	base, _ := url.Parse(address)
	page, _ := url.Parse(current)
	root := strings.TrimRight(base.Path, "/") + "/"
	if page.RawPath != "" {
		return false
	}
	if !plugin {
		return page.Path == root || page.Path == root+"index.html"
	}
	q, err := url.ParseQuery(page.RawQuery)
	return err == nil && page.Path == root+"meetings.html" && len(q["project"]) == 1 && len(q["account"]) == 1 &&
		q.Get("project") == project && q.Get("account") == account
}

func (p *panel) desktopMeetingCaller(ctx context.Context, page *mygo.Page, project, account string, control, focused bool, previous *desktopMeetingCaller, observed *[32]byte, verified *desktopMeetingLogin) (desktopMeetingCaller, error) {
	var zero desktopMeetingCaller
	if p == nil || p.window == nil || !chatmodel.ValidID(account) || project == "" && control || project != "" && !chatmodel.ValidID(project) {
		return zero, errDesktopMeetingAuthorization
	}
	reply := make(chan desktopMeetingCaller, 1)
	p.window.Update(func() {
		if ctx.Err() != nil || p.quitting || page == nil {
			reply <- zero
			return
		}
		for id, chat := range p.serverChats {
			if !chat.authenticated || chat.session == nil {
				continue
			}
			var allowed bool
			if w := chat.projectPlugins["meetings:"+account+":"+project]; w != nil && !w.IsDestroyed() && w.Page() == page {
				allowed = desktopMeetingPageAllowed(chat.address, page.URL(), project, account, true) && (!focused || w.IsFocused())
			} else if !control && project == "" && chat.view != nil && chat.view.Page() == page {
				allowed = desktopMeetingPageAllowed(chat.address, page.URL(), project, account, false)
			}
			if !allowed {
				continue
			}
			key := p.meetingServerKey(id)
			var expected context.Context
			if previous != nil {
				if chat.address != previous.address || key != previous.scope.Server || chat.session != previous.session {
					break
				}
				expected = previous.ctx
			}
			if key == "" || !p.observeDesktopMeetingCookie(id, chat, expected, observed) {
				break
			}
			if verified != nil {
				if verified.account != account || verified.token != chat.meetingLogin.token || verified.csrf == "" {
					break
				}
				chat.meetingLogin = *verified
			}
			profile, _ := p.servers.find(id)
			relayCookie := desktopMeetingUsesRelayCookie(id, profile)
			reply <- desktopMeetingCaller{desktopMeetingScope{key, account, project}, chat.address, relayCookie, chat.session, chat.meetingCtx, chat.meetingLogin}
			return
		}
		reply <- zero
	})
	select {
	case value := <-reply:
		if value.ctx != nil {
			return value, nil
		}
		return zero, errDesktopMeetingAuthorization
	case <-ctx.Done():
		return zero, ctx.Err()
	}
}

func (caller desktopMeetingCaller) cookie() (*url.URL, *http.Cookie, error) {
	base, err := url.Parse(caller.address)
	if err != nil {
		return nil, nil, errDesktopMeetingAuthorization
	}
	root := strings.TrimRight(base.Path, "/") + "/"
	name := "spool_session"
	if root != "/" {
		mount := strings.Split(strings.Trim(root, "/"), "/")
		if len(mount) != 2 || mount[0] != "web" || caller.scope.Server != root {
			return nil, nil, errDesktopMeetingAuthorization
		}
		name = "spool_remote_" + mount[1] + "_spool_session"
		if caller.relay {
			name = "spool_remote_" + mount[1] + "___Host-spool_session"
		}
	}
	// MyGo filters by host/path and reads the HTTP-only cookie without exposing
	// it to JS. A relay mount can use a differently named auth cookie.
	cookies, err := caller.session.Cookies.List(mygo.CookieFilter{URL: base.String(), Path: root})
	if err != nil {
		return nil, nil, errDesktopMeetingAuthorization
	}
	cookie, err := selectDesktopMeetingCookie(cookies, name, root)
	return base, cookie, err
}

func (p *panel) desktopMeetingTransport(ctx context.Context, page *mygo.Page, caller desktopMeetingCaller, control, focused bool) (*desktopMeetingHTTP, error) {
	base, cookie, err := caller.cookie()
	if err != nil {
		// Cookie 消失也属于换代。即便没有收到网页的退出登录提示，
		// 已冻结的旧 Cookie 也不能继续让录音采集或上传。
		missing := [32]byte{}
		_, _ = p.desktopMeetingCaller(ctx, page, caller.scope.Project, caller.scope.Account, control, focused, &caller, &missing, nil)
		return nil, err
	}
	fingerprint := sha256.Sum256([]byte(cookie.Value))
	// 先更新登录代际，再验证账号。即使请求仍是旧账号页面，也必须
	// 让它观察到的 Cookie 变化立即终止旧采集，而不是等远程检查。
	current, err := p.desktopMeetingCaller(ctx, page, caller.scope.Project, caller.scope.Account, control, focused, &caller, &fingerprint, nil)
	if err != nil {
		return nil, err
	}
	transport := &desktopMeetingHTTP{base: *base, cookie: cookie, loginCtx: current.ctx, account: caller.scope.Account, project: caller.scope.Project}
	login := current.login
	if login.account != "" && login.account != caller.scope.Account {
		return nil, errDesktopMeetingAuthorization
	}
	if login.csrf == "" {
		csrf, err := transport.authenticate(ctx)
		if err != nil {
			return nil, err
		}
		login = desktopMeetingLogin{caller.scope.Account, fingerprint, csrf}
		if _, err := p.desktopMeetingCaller(ctx, page, caller.scope.Project, caller.scope.Account, control, focused, &current, nil, &login); err != nil {
			return nil, err
		}
	}
	transport.csrf = login.csrf
	return transport, nil
}

func selectDesktopMeetingCookie(cookies []mygo.Cookie, name, root string) (*http.Cookie, error) {
	var match *http.Cookie
	for _, cookie := range cookies {
		if cookie.Name != name || cookie.Path != root || !cookie.HTTPOnly || !cookie.Expires.IsZero() && !cookie.Expires.After(time.Now()) {
			continue
		}
		if match != nil || cookie.Value == "" || len(cookie.Value) > 128 {
			return nil, errDesktopMeetingAuthorization
		}
		match = &http.Cookie{Name: cookie.Name, Value: cookie.Value}
	}
	if match == nil {
		return nil, errDesktopMeetingAuthorization
	}
	return match, nil
}

func (p *panel) desktopMeetingStatus(ctx context.Context, page *mygo.Page, project, account string) (desktopMeetingSnapshot, error) {
	caller, err := p.desktopMeetingCaller(ctx, page, project, account, false, false, nil, nil, nil)
	if err != nil {
		return desktopMeetingSnapshot{}, err
	}
	r := p.meetingRecorder
	if r == nil || !desktopMeetingCaptureSupported() {
		return desktopMeetingSnapshot{}, nil
	}
	result := desktopMeetingSnapshot{Supported: true}
	state, err := r.snapshot(caller.scope)
	if err != nil || state.Status == "" {
		return result, err
	}
	transport, err := p.desktopMeetingTransport(ctx, page, caller, false, false)
	if err != nil {
		return result, err
	}
	if state.NeedsAttach && !state.Frozen {
		state, err = recoverDesktopMeetingForStatus(r, caller.scope, transport, state)
	} else {
		state, err = r.snapshot(caller.scope)
	}
	if transport.loginCtx.Err() != nil {
		return result, errDesktopMeetingAuthorization
	}
	if err == nil && state.Status != "" {
		result.State = &state
	}
	return result, err
}

// The authenticated chat page supplies only the server and account. The project
// is taken from the matched local spool, never from a projectless page request.
func recoverDesktopMeetingForStatus(r *desktopMeetingRecorder, scope desktopMeetingScope, transport *desktopMeetingHTTP, state desktopMeetingState) (desktopMeetingState, error) {
	if scope.Project == "" {
		scope.Project = state.Project
	}
	if !chatmodel.ValidID(scope.Project) || transport.loginCtx.Err() != nil {
		return desktopMeetingState{}, errDesktopMeetingAuthorization
	}
	bound := *transport
	bound.project = scope.Project
	return r.attach(scope, &bound, true)
}

func (p *panel) desktopMeetingControl(ctx context.Context, page *mygo.Page, input desktopMeetingPageRequest) (desktopMeetingSnapshot, error) {
	focused := input.Action == "start"
	projectControl := input.Project != ""
	if !projectControl && (input.Action != "discard" || input.LocalID == "") {
		return desktopMeetingSnapshot{}, errDesktopMeetingAuthorization
	}
	caller, err := p.desktopMeetingCaller(ctx, page, input.Project, input.Account, projectControl, focused, nil, nil, nil)
	if err != nil {
		return desktopMeetingSnapshot{}, err
	}
	r := p.meetingRecorder
	if r == nil || !desktopMeetingCaptureSupported() {
		return desktopMeetingSnapshot{}, nil
	}
	transport, err := p.desktopMeetingTransport(ctx, page, caller, projectControl, focused)
	if err != nil {
		return desktopMeetingSnapshot{}, err
	}
	result := desktopMeetingSnapshot{Supported: true}
	controlCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	defer context.AfterFunc(transport.loginCtx, cancel)()
	if transport.loginCtx.Err() != nil {
		return result, errDesktopMeetingAuthorization
	}
	var state desktopMeetingState
	switch input.Action {
	case "start":
		state, err = r.start(controlCtx, caller.scope, transport, input.Title)
	case "retry":
		if _, err = r.attach(caller.scope, transport, false); err == nil {
			state, err = r.actionForLogin(controlCtx, transport.loginCtx, caller.scope, input.Action, "")
		}
	case "discard":
		// 删除只校验当前账号，项目权限撤销后仍可清理本地文件。
		if _, err = transport.authenticate(controlCtx); err == nil {
			state, err = r.actionForLogin(controlCtx, transport.loginCtx, caller.scope, input.Action, input.LocalID)
		}
	default:
		state, err = r.actionForLogin(controlCtx, transport.loginCtx, caller.scope, input.Action, "")
	}
	if transport.loginCtx.Err() != nil {
		return result, errDesktopMeetingAuthorization
	}
	if err == nil && state.Status != "" {
		result.State = &state
	}
	return result, err
}

// 目标是宿主确定的本机端口或带上游绑定的本机网关挂载点。
// 每个录音只持有启动时冻结的 Cookie；禁止 HTTP 重定向和环境代理。
var desktopMeetingClient = &http.Client{
	Transport: &http.Transport{MaxIdleConnsPerHost: 2, IdleConnTimeout: 30 * time.Second},
	CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	},
}

type desktopMeetingHTTP struct {
	base             url.URL
	cookie           *http.Cookie
	loginCtx         context.Context
	account, project string
	csrf             string
}

func (t *desktopMeetingHTTP) loginContext() context.Context { return t.loginCtx }

func (t *desktopMeetingHTTP) request(ctx context.Context, method, route string, query url.Values, kind string, body []byte, result any) error {
	if t.loginCtx.Err() != nil {
		return errDesktopMeetingAuthorization
	}
	timeout := desktopMeetingRequestTimeout
	if kind == "audio/wav" {
		timeout = desktopMeetingUploadTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	defer context.AfterFunc(t.loginCtx, cancel)()
	endpoint := t.base
	endpoint.Path = strings.TrimRight(endpoint.Path, "/") + "/api/" + route
	endpoint.RawQuery = query.Encode()
	req, err := http.NewRequestWithContext(ctx, method, endpoint.String(), bytes.NewReader(body))
	if err != nil {
		return errors.New("invalid meeting server request")
	}
	req.AddCookie(t.cookie)
	if method != http.MethodGet && method != http.MethodHead {
		req.Header.Set("X-CSRF-Token", t.csrf)
		req.Header.Set("Content-Type", kind)
	}
	res, err := desktopMeetingClient.Do(req)
	if err != nil {
		return errors.New("could not connect to the meeting server")
	}
	defer res.Body.Close()
	if err := desktopMeetingHTTPError(res.StatusCode); err != nil {
		return err
	}
	if result != nil {
		if err := json.NewDecoder(io.LimitReader(res.Body, 32<<20)).Decode(result); err != nil {
			return errors.New("invalid response from the meeting server")
		}
	}
	return nil
}

func desktopMeetingHTTPError(status int) error {
	switch {
	case status >= 200 && status < 300:
		return nil
	case status == http.StatusUnauthorized || status == http.StatusForbidden || status == http.StatusNotFound:
		return errDesktopMeetingAuthorization
	case status >= 400 && status < 500 && status != http.StatusRequestTimeout && status != http.StatusTooEarly && status != http.StatusTooManyRequests:
		return fmt.Errorf("%w (HTTP %d)", errDesktopMeetingRejected, status)
	default:
		return fmt.Errorf("meeting server returned HTTP %d", status)
	}
}

func (t *desktopMeetingHTTP) authenticate(ctx context.Context) (string, error) {
	var response struct {
		User struct{ ID string } `json:"user"`
		CSRF string              `json:"csrf"`
	}
	if err := t.request(ctx, http.MethodGet, "me", nil, "", nil, &response); err != nil {
		return "", err
	}
	if response.User.ID != t.account || response.CSRF == "" {
		return "", errDesktopMeetingAuthorization
	}
	return response.CSRF, nil
}

func (t *desktopMeetingHTTP) route(id, action string) string {
	path := "project-plugins/" + t.project + "/meetings"
	if id != "" {
		path += "/" + id
	}
	if action != "" {
		path += "/" + action
	}
	return path
}

func (t *desktopMeetingHTTP) Check(ctx context.Context) error {
	var reply struct {
		CanRecord bool `json:"can_record"`
	}
	if err := t.request(ctx, http.MethodGet, t.route("", ""), url.Values{"account": {t.account}}, "", nil, &reply); err != nil {
		return err
	}
	if !reply.CanRecord {
		return errors.New("meeting recording is not available on this project")
	}
	return nil
}

func (t *desktopMeetingHTTP) CheckMeeting(ctx context.Context, id string) error {
	if !chatmodel.ValidID(id) {
		return errDesktopMeetingAuthorization
	}
	// 只检查录音归属和当前权限，不反复下载整场转录。
	return t.request(ctx, http.MethodHead, t.route(id, ""), url.Values{"account": {t.account}}, "", nil, nil)
}

func (t *desktopMeetingHTTP) Create(ctx context.Context, title, clientID string) (string, error) {
	body, _ := json.Marshal(map[string]string{"title": title, "client_id": clientID, "device": "Desktop"})
	var response struct{ ID string }
	if err := t.request(ctx, http.MethodPost, t.route("", ""), url.Values{"account": {t.account}}, "application/json", body, &response); err != nil {
		return "", err
	}
	if !chatmodel.ValidID(response.ID) {
		return "", errors.New("the meeting server did not return a valid ID")
	}
	return response.ID, nil
}

func (t *desktopMeetingHTTP) Upload(ctx context.Context, id string, seq int, offsetMs int64, wav []byte) error {
	if !chatmodel.ValidID(id) {
		return errDesktopMeetingAuthorization
	}
	query := url.Values{"account": {t.account}, "seq": {strconv.Itoa(seq)}, "offset_ms": {strconv.FormatInt(offsetMs, 10)}}
	return t.request(ctx, http.MethodPost, t.route(id, "chunks"), query, "audio/wav", wav, nil)
}

func (t *desktopMeetingHTTP) Finish(ctx context.Context, id string, lastSeq int, interrupted bool) error {
	if !chatmodel.ValidID(id) {
		return errDesktopMeetingAuthorization
	}
	body, _ := json.Marshal(map[string]any{"last_seq": lastSeq, "interrupted": interrupted})
	return t.request(ctx, http.MethodPost, t.route(id, "finish"), url.Values{"account": {t.account}}, "application/json", body, nil)
}
