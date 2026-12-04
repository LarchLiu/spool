package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"spool/internal/workspace"
)

const meetingSmokeAccount = "meeting-smoke"
const meetingSmokePassword = "unused-outside-meeting-smoke"
const meetingSmokeTranscript = "Synthetic Box meeting transcript."

// The native probe must not open a host microphone. The Box runner owns the
// audio server, default input, display, and temporary app data for this run.
func prepareDesktopMeetingSmoke(service *workspace.Service) (workspace.Project, error) {
	root := os.Getenv("SPOOL_RUN_ROOT")
	server := os.Getenv("PULSE_SERVER")
	socket := strings.TrimPrefix(server, "unix:")
	rel, err := filepath.Rel(root, socket)
	if runtime.GOOS != "linux" || !filepath.IsAbs(root) || !strings.HasPrefix(server, "unix:") || err != nil || !filepath.IsLocal(rel) || rel == "." || os.Getenv("PULSE_SOURCE") != "" {
		return workspace.Project{}, fmt.Errorf("the meeting smoke probe requires an isolated PulseAudio socket inside SPOOL_RUN_ROOT")
	}
	resolved, err := filepath.EvalSymlinks(socket)
	if err != nil || resolved != socket {
		return workspace.Project{}, fmt.Errorf("the meeting smoke probe requires a private PulseAudio socket, not a symlink")
	}
	if info, err := os.Stat(socket); err != nil || info.Mode()&os.ModeSocket == 0 {
		return workspace.Project{}, fmt.Errorf("the meeting smoke probe requires a running isolated PulseAudio server")
	}
	store := service.Store
	user, err := store.SaveUser(workspace.UserInput{Username: meetingSmokeAccount, Password: meetingSmokePassword, Nickname: "Meeting Smoke"})
	if err != nil {
		return workspace.Project{}, err
	}
	preferences := workspace.UIPreferences{Theme: "dark", Language: "zh-CN"}
	for _, account := range []string{"", user.ID} {
		if err := store.SaveUIPreferences(account, preferences); err != nil {
			return workspace.Project{}, err
		}
	}
	projectDir := filepath.Join(store.Root(), "fixture-project")
	if err := os.Mkdir(projectDir, 0700); err != nil {
		return workspace.Project{}, err
	}
	project, err := store.SaveProject(workspace.Project{Name: "Box Meeting Fixture", Path: projectDir, Members: []string{user.ID}})
	if err != nil {
		return project, err
	}
	// Keep the real server's upload and transcript worker, but substitute a
	// deterministic local recognizer so the check needs no model or provider.
	for name, body := range map[string]string{
		"bin/sherpa-onnx-offline":                      "#!/bin/sh\nexit 1\n",
		"bin/sherpa-onnx-vad-with-offline-asr":         "#!/bin/sh\nprintf '%s\\n' '0.100 -- 0.500: " + meetingSmokeTranscript + "'\n",
		"models/sensevoice-small-int8/model.int8.onnx": "fixture",
		"models/sensevoice-small-int8/tokens.txt":      "fixture",
		"models/silero_vad.onnx":                       "fixture",
	} {
		path := filepath.Join(store.Root(), "asr", name)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			return project, err
		}
		mode := os.FileMode(0600)
		if strings.HasPrefix(name, "bin/") {
			mode = 0700
		}
		if err := os.WriteFile(path, []byte(body), mode); err != nil {
			return project, err
		}
	}
	return project, service.SetASREnabled(true)
}

func (p *panel) smokeMeetingsOnly(report string, project workspace.Project, result chan<- error) {
	ctx, cancel := context.WithTimeout(context.Background(), 125*time.Second)
	defer cancel()
	checks, err := p.probeDesktopMeeting(ctx, report, project)
	if err == nil {
		body, _ := json.Marshal(checks)
		err = os.WriteFile(report, body, 0600)
	}
	result <- err
	mygo.App.Quit()
}

func (p *panel) probeDesktopMeeting(ctx context.Context, report string, project workspace.Project) (map[string]any, error) {
	var chat *desktopServerChat
	if err := p.rendererSmokeUI(ctx, func() error {
		chat = p.serverChats[localDesktopServer]
		if chat == nil || chat.view == nil || p.meetingRecorder == nil {
			return fmt.Errorf("native chat or meeting recorder is unavailable")
		}
		return nil
	}); err != nil {
		return nil, err
	}
	main := chat.view.Page()
	wait := func(page *mygo.Page, timeout time.Duration, step, script string) error {
		stepCtx, cancel := context.WithTimeout(ctx, timeout)
		defer cancel()
		if err := waitChatScript(stepCtx, page, script); err != nil {
			return fmt.Errorf("%s: %w", step, err)
		}
		return nil
	}
	if err := openSmokeLogin(ctx, main); err != nil {
		return nil, err
	}
	if _, err := main.EvalContext(ctx, fmt.Sprintf(`
		const form = document.querySelector('input[name="username"]').form;
		const set = Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value').set;
		for (const [name, value] of Object.entries({username: %q, password: %q})) {
			const input = form.elements.namedItem(name);
			set.call(input, value);
			input.dispatchEvent(new Event('input', {bubbles:true}));
		}
		form.requestSubmit();`, meetingSmokeAccount, meetingSmokePassword)); err != nil {
		return nil, err
	}
	link := `a[href*="meetings.html"]`
	if err := wait(main, 12*time.Second, "workspace sign-in", fmt.Sprintf(`return !!document.querySelector(%q);`, link)); err != nil {
		return nil, err
	}
	open := func(selector string, previous *mygo.Window) (*mygo.Window, error) {
		if _, err := main.EvalContext(ctx, fmt.Sprintf(`
			const links = [...document.querySelectorAll(%q)];
			const link = links.find(a => a.getClientRects().length) || links.find(a => a.closest('details'));
			if (!link) throw new Error('meeting entry not found');
			const menu = link.closest('details');
			if (menu) menu.open = true;
			link.click();`, selector)); err != nil {
			return nil, err
		}
		var meeting *mygo.Window
		stepCtx, cancel := context.WithTimeout(ctx, 12*time.Second)
		defer cancel()
		err := p.waitDesktopServerUI(stepCtx, func() bool {
			for _, window := range chat.projectPlugins {
				if window != previous && !window.IsDestroyed() {
					meeting = window
					return true
				}
			}
			return false
		})
		if err != nil {
			return nil, fmt.Errorf("project meeting window: %w", err)
		}
		return meeting, nil
	}
	meeting, err := open(link, nil)
	if err != nil {
		return nil, err
	}
	page := meeting.Page()
	if err := p.rendererSmokeUI(ctx, func() error { meeting.Focus(); return nil }); err != nil {
		return nil, err
	}
	focus, cancelFocus := context.WithTimeout(ctx, 5*time.Second)
	err = p.waitDesktopServerUI(focus, meeting.IsFocused)
	cancelFocus()
	if err != nil {
		return nil, fmt.Errorf("meeting window could not take keyboard focus: %w", err)
	}
	if err := wait(page, 10*time.Second, "meeting archive with no active take", `
		return !!document.querySelector('.meeting-toolbar .meeting-record:not(:disabled)') &&
			!document.querySelector('.meeting-capture') && !document.querySelector('.meeting-archive button');`); err != nil {
		captureErr := saveSmokeMeetingPage(meeting, report+"-meeting.png")
		return nil, fmt.Errorf("%w (meeting status: %s; screenshot: %v)", err, smokeMeetingUIStatus(ctx, page), captureErr)
	}
	click := func(page *mygo.Page, selector string) error {
		_, err := page.EvalContext(ctx, fmt.Sprintf(`const button = document.querySelector(%q); if (!button || button.disabled) throw new Error('control unavailable'); button.click();`, selector))
		return err
	}
	if err := click(page, ".meeting-toolbar .meeting-record"); err != nil {
		return nil, err
	}
	if err := wait(page, 10*time.Second, "start native recording", `
		return !!document.querySelector('.meeting-capture-controls .lucide-pause') &&
			document.querySelector('.meeting-capture time')?.textContent !== '00:00';`); err != nil {
		return nil, fmt.Errorf("%w (meeting status: %s)", err, smokeMeetingUIStatus(ctx, page))
	}
	state, err := p.smokeDesktopMeetingState(ctx, page, project.ID)
	id := state.ID
	if err != nil || id == "" || state.ElapsedMS < 1000 {
		return nil, fmt.Errorf("missing live meeting ID or elapsed audio: %v", err)
	}
	if err := p.rendererSmokeUI(ctx, func() error { meeting.Close(); return nil }); err != nil {
		return nil, err
	}
	closed, cancelClosed := context.WithTimeout(ctx, 5*time.Second)
	err = p.waitDesktopServerUI(closed, meeting.IsDestroyed)
	cancelClosed()
	if err != nil {
		return nil, fmt.Errorf("meeting window did not close: %w", err)
	}
	indicator := ".project-row-name .meeting-indicator"
	if err := wait(main, 9*time.Second, "recording indicator after closing the window", `return !!document.querySelector('.project-row-name .meeting-indicator i');`); err != nil {
		return nil, err
	}
	// Wait for the real thirty-second chunk on the server without a meeting
	// window. The same check assures capture is not just a ticking UI timer.
	if err := wait(main, 39*time.Second, "first chunk uploaded while meeting window is closed", fmt.Sprintf(`
		const r = await fetch('/api/project-plugins/%s/meetings/%s');
		if (!r.ok) return false;
		const m = await r.json();
		return m.status === 'recording' && m.chunks?.length === 1 && m.chunks[0].duration_ms === 30000;
	`, project.ID, id)); err != nil {
		return nil, err
	}
	reopened, err := open(indicator, meeting)
	if err != nil {
		return nil, err
	}
	page = reopened.Page()
	if err := wait(page, 10*time.Second, "reopen the same recording", fmt.Sprintf(`
		const q = new URLSearchParams(location.search);
		return (q.get('meeting') || q.get('conversation')) === %q &&
			document.querySelector('.meeting-capture time')?.textContent >= '00:30' &&
			!!document.querySelector('.meeting-capture-controls .lucide-pause');`, id)); err != nil {
		return nil, err
	}
	// The first transcript becomes available once the next continuous chunk
	// arrives as lookahead. Capture the real recording UI before pausing it.
	if err := wait(page, 44*time.Second, "live transcript and waveform while still recording", `
		const bars = [...document.querySelectorAll('.meeting-microphone-bars i')];
		return !!document.querySelector('.meeting-capture-controls .lucide-pause') &&
			document.querySelector('.meeting-capture time')?.textContent >= '01:00' &&
			bars.some(bar => bar.getBoundingClientRect().height > 5) &&
			!document.querySelector('.meeting-player, .meeting-transcript button.meeting-timestamp') &&
			!!document.querySelector('.meeting-transcript li');`); err != nil {
		return nil, fmt.Errorf("%w (meeting status: %s)", err, smokeMeetingUIStatus(ctx, page))
	}
	if err := saveSmokeMeetingPage(reopened, report+"-recording.png"); err != nil {
		return nil, fmt.Errorf("recording screenshot: %w", err)
	}
	if err := click(page, ".meeting-capture-controls button:first-child"); err != nil {
		return nil, err
	}
	if err := wait(page, 8*time.Second, "pause the recording", `return !!document.querySelector('.meeting-capture-controls .lucide-play');`); err != nil {
		return nil, err
	}
	if err := wait(main, 6*time.Second, "static paused indicator", `return !!document.querySelector('.project-row-name .meeting-indicator .lucide-pause');`); err != nil {
		return nil, err
	}
	paused, err := p.smokeDesktopMeetingState(ctx, page, project.ID)
	if err != nil || paused.Status != "paused" || paused.ElapsedMS < 30000 {
		return nil, fmt.Errorf("paused meeting did not retain its duration: %v", err)
	}
	if err := click(page, ".meeting-capture-controls button:first-child"); err != nil {
		return nil, err
	}
	if err := wait(page, 8*time.Second, "resume and capture more audio", fmt.Sprintf(`
		const seconds = document.querySelector('.meeting-capture time')?.textContent.split(':').map(Number);
		return !!document.querySelector('.meeting-capture-controls .lucide-pause') &&
			seconds?.reduce((total, n) => total * 60 + n, 0) >= %d;`, (paused.ElapsedMS+1499)/1000)); err != nil {
		return nil, err
	}
	if err := click(page, ".meeting-capture-controls .meeting-record"); err != nil {
		return nil, err
	}
	if err := wait(main, 8*time.Second, "clear the red recording indicator", `return !document.querySelector('.project-row-name .meeting-indicator');`); err != nil {
		return nil, err
	}
	var completeLabel string
	if err := p.rendererSmokeUI(ctx, func() error {
		completeLabel = p.tr("meetings.statusComplete")
		return nil
	}); err != nil {
		return nil, err
	}
	if err := wait(page, 15*time.Second, "finish, upload the tail, and render a transcript", fmt.Sprintf(`
		const r = await fetch('/api/project-plugins/%s/meetings/%s');
		if (!r.ok) return false;
		const m = await r.json();
		return m.status === 'complete' && m.chunks?.length >= 2 && m.uploaded_ms > 30000 &&
			!document.querySelector('.meeting-capture') && !!document.querySelector('.meeting-play:not(:disabled)') &&
			document.querySelector('.meeting-detail')?.textContent.includes(%q) &&
			document.querySelector('.meeting-title-row p')?.textContent.endsWith(%q) &&
			document.querySelector('.meeting-archive button[aria-current="true"] small')?.textContent === %q;
	`, project.ID, id, meetingSmokeTranscript, completeLabel, completeLabel)); err != nil {
		return nil, fmt.Errorf("%w (meeting status: %s)", err, smokeMeetingUIStatus(ctx, page))
	}
	// Verify what the server actually saved, not just the local UI state. A
	// nonzero PCM peak excludes an empty stream or synthesized silence.
	value, err := page.EvalContext(ctx, fmt.Sprintf(`
		const base = '/api/project-plugins/%s/meetings';
		const list = await (await fetch(base)).json();
		const detail = await (await fetch(base + '/%s')).json();
		const chunks = detail.chunks;
		const r = await fetch(base + '/%s/audio/1');
		if (!r.ok) throw new Error('audio did not download');
		const data = new DataView(await r.arrayBuffer());
		let peak = 0, crossings = 0, previous = 0;
		for (let offset = 44; offset < data.byteLength; offset += 2) {
			const sample = data.getInt16(offset, true);
			peak = Math.max(peak, Math.abs(sample));
			if (sample > 0 && previous <= 0) crossings++;
			previous = sample;
		}
		return {scope:'meetings', native:true, one_meeting:list.meetings.length === 1,
			background_upload:true, resumed_same_meeting:true, paused_and_resumed:true,
			state:detail.status, chunk_count:chunks.length, duration_ms:detail.duration_ms,
			contiguous:chunks.every((c,i)=>c.seq===i+1 && c.offset_ms===(i ? chunks[i-1].offset_ms+chunks[i-1].duration_ms : 0)),
			pcm_rate:data.getUint32(24,true), pcm_channels:data.getUint16(22,true), pcm_bits:data.getUint16(34,true),
			pcm_peak:peak, approximate_tone_hz:Math.round(crossings/30), recognizer:'fixture'};
	`, project.ID, id, id))
	checks, ok := value.(map[string]any)
	if err != nil || !ok {
		return nil, fmt.Errorf("capture verification: %v", err)
	}
	hz, _ := checks["approximate_tone_hz"].(float64)
	peak, _ := checks["pcm_peak"].(float64)
	if checks["one_meeting"] != true || checks["contiguous"] != true || checks["pcm_rate"] != float64(16000) ||
		checks["pcm_channels"] != float64(1) || checks["pcm_bits"] != float64(16) || hz < 428 || hz > 452 || peak < 5000 {
		return nil, fmt.Errorf("unexpected recorded WAV: %v", checks)
	}
	return checks, saveSmokeMeetingPage(reopened, report+"-meeting.png")
}

func saveSmokeMeetingPage(window *mygo.Window, filename string) error {
	image, err := window.CapturePage()
	if err != nil {
		return err
	}
	return os.WriteFile(filename, image, 0600)
}

func (p *panel) smokeDesktopMeetingState(ctx context.Context, page *mygo.Page, project string) (desktopMeetingState, error) {
	var account string
	if err := p.rendererSmokeUI(ctx, func() error {
		address, err := url.Parse(page.URL())
		if err == nil {
			account = address.Query().Get("account")
		}
		return err
	}); err != nil {
		return desktopMeetingState{}, err
	}
	return p.meetingRecorder.snapshot(desktopMeetingScope{localDesktopServer, account, project})
}

func smokeMeetingUIStatus(ctx context.Context, page *mygo.Page) string {
	stepCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	value, err := page.EvalContext(stepCtx, `return JSON.stringify({page:location.pathname, hidden:document.hidden,
		desktop:window.spoolDesktop, text:document.body?.innerText?.slice(0, 300)});`)
	if err != nil {
		return err.Error()
	}
	text, _ := value.(string)
	return text
}
