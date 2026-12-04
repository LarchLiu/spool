//go:build linux && !android

package chatwebview

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ebitengine/purego"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"spool/internal/websecurity"
)

func TestMain(m *testing.M) {
	if os.Getenv("SPOOL_CHAT_VOICE_HELPER") == "1" {
		// runNativeVoiceProbe returns after its servers and native loop stop.
		if err := runNativeVoiceProbe(); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func TestLinuxChatMediaFallback(t *testing.T) {
	for _, tc := range []struct {
		name       string
		loadError  bool
		addedViews int
		settings   uintptr
		enabled    bool
		createErr  error
		wantWidget uintptr
	}{
		{name: "missing media symbol", loadError: true},
		{name: "widget not found"},
		{name: "ambiguous widget", addedViews: 2},
		{name: "settings unavailable", addedViews: 1},
		{name: "media stays disabled", addedViews: 1, settings: 10},
		{name: "media enabled", addedViews: 1, settings: 10, enabled: true, wantWidget: 3},
		{name: "base WebView creation failed", loadError: true, createErr: errors.New("base creation failure")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			started, set := false, false
			api := linuxMediaAPI{
				containerType: func() uintptr { return 20 },
				webViewType:   func() uintptr { return 30 },
				isType: func(widget, kind uintptr) bool {
					return (widget == 1 && kind == 20) || (widget >= 2 && kind == 30)
				},
				children: func(uintptr) *gtkWidgetList {
					list := &gtkWidgetList{widget: 2}
					if started {
						for i := 0; i < tc.addedViews; i++ {
							list = &gtkWidgetList{widget: uintptr(i + 3), next: list}
						}
					}
					return list
				},
				freeList: func(*gtkWidgetList) {},
				settings: func(widget uintptr) uintptr {
					if widget != 3 {
						t.Fatalf("touched an unrelated widget: %d", widget)
					}
					return tc.settings
				},
				setMedia: func(settings uintptr, enable bool) {
					if settings != tc.settings || !enable || settings == 0 {
						t.Fatalf("unexpected media settings call: %d, %t", settings, enable)
					}
					set = true
				},
				mediaEnabled: func(uintptr) bool { return set && tc.enabled },
			}
			api.once.Do(func() {
				if tc.loadError {
					api.err = errors.New("cannot load optional symbols")
				}
			})
			base := new(mygo.WebView)
			if tc.createErr != nil {
				base = nil
			}
			view, widget, err := api.newChatWebView(func() uintptr { return 1 }, func() (*mygo.WebView, error) {
				if started {
					t.Fatal("created more than one WebView")
				}
				started = true
				return base, tc.createErr
			})
			if !started || view != base || widget != tc.wantWidget || err != tc.createErr {
				t.Fatalf("view=%p widget=%d err=%v; want view=%p widget=%d err=%v", view, widget, err, base, tc.wantWidget, tc.createErr)
			}
		})
	}
}

func TestLinuxChatVoiceNative(t *testing.T) {
	if os.Getenv("SPOOL_CHAT_VOICE_NATIVE") != "1" {
		t.Skip("set SPOOL_CHAT_VOICE_NATIVE=1 and SPOOL_CHAT_VOICE_FIXTURE to run the system WebView test")
	}
	if os.Getenv("SPOOL_CHAT_VOICE_FIXTURE") == "" {
		t.Fatal("bundle web/test/native-voice-fixture.ts and set SPOOL_CHAT_VOICE_FIXTURE to its absolute path")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 40*time.Second)
	defer cancel()
	profile := t.TempDir()
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	command := exec.CommandContext(ctx, executable, "-test.run=^$")
	command.Env = append(os.Environ(), "SPOOL_CHAT_VOICE_HELPER=1",
		"XDG_CONFIG_HOME="+filepath.Join(profile, "config"),
		"XDG_CACHE_HOME="+filepath.Join(profile, "cache"),
		"XDG_DATA_HOME="+filepath.Join(profile, "data"))
	output, err := command.CombinedOutput()
	if err != nil {
		t.Fatalf("Linux chat voice: %v\n%s", err, output)
	}
	t.Log(string(output))
}

func runNativeVoiceProbe() error {
	fixture, err := os.ReadFile(os.Getenv("SPOOL_CHAT_VOICE_FIXTURE"))
	if err != nil {
		return err
	}
	foreign := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		fmt.Fprint(w, `<!doctype html><script>
(async () => {
 parent.postMessage('iframe-ready', '*');
 try {
  const stream = await navigator.mediaDevices.getUserMedia({audio:true});
  stream.getTracks().forEach(track => track.stop());
  parent.postMessage('microphone-granted', '*');
 } catch (error) { parent.postMessage(error.name, '*'); }
})();
</script>`)
	}))
	defer foreign.Close()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		websecurity.SetMicrophonePolicy(w.Header())
		if r.URL.Path == "/recorder.js" {
			w.Header().Set("Content-Type", "application/javascript")
			_, _ = w.Write(fixture)
			return
		}
		w.Header().Set("Content-Type", "text/html")
		fmt.Fprint(w, `<!doctype html><button>Record voice</button><script src="/recorder.js"></script>`)
	}))
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	result := make(chan error, 1)
	mygo.App.SetName("Spool microphone test")
	mygo.App.WhenReady(func() {
		var view *mygo.WebView
		window := mygo.NewWindow(mygo.WindowOptions{Title: "Spool microphone test", Width: 640, Height: 480,
			Content: ui.View(func(c *ui.Context) {
				if view != nil {
					ui.WebView(c, view).Fill()
				}
			})})
		var widget uintptr
		view, widget, err = newLinuxChatWebView(window, mygo.WebViewOptions{Page: mygo.PageOptions{Session: mygo.NewEphemeralSession(), Untrusted: true}})
		if err != nil {
			result <- err
			mygo.App.Quit()
			return
		}
		// This test never opens a physical device or grants another application's
		// permission. WebKit supplies audio through its own mock microphone.
		if widget == 0 {
			result <- errors.New("optional native microphone setup failed")
			mygo.App.Quit()
			return
		}
		handle, openErr := purego.Dlopen("libgobject-2.0.so.0", purego.RTLD_NOW|purego.RTLD_LOCAL)
		if openErr != nil {
			result <- openErr
			mygo.App.Quit()
			return
		}
		defer purego.Dlclose(handle)
		var setBool func(uintptr, string, bool, uintptr)
		purego.RegisterLibFunc(&setBool, handle, "g_object_set")
		setBool(linuxMedia.settings(widget), "enable-mock-capture-devices", true, 0)
		var grants atomic.Int32
		view.Page().SetPermissionHandler(func(request mygo.PermissionRequest) bool {
			allowed := request.Origin == server.URL && len(request.Permissions) == 1 && request.Permissions[0] == mygo.PermissionMicrophone
			if allowed {
				grants.Add(1)
			}
			return allowed
		})
		// Older WebKitGTK reports iframe navigations as main-frame navigations.
		// Allow the foreign fixture to load so this tests the engine's media
		// policy, independently of MyGo's default untrusted-navigation guard.
		view.Page().OnWillNavigate(func(*mygo.NavigateEvent) {})
		view.Page().LoadURL(server.URL)
		window.Show()
		window.Invalidate()
		go func() {
			defer mygo.App.Quit()
			result <- probeNativeVoice(ctx, view.Page(), foreign.URL, &grants)
		}()
	})
	if err := mygo.App.Run(); err != nil {
		return err
	}
	return <-result
}

func probeNativeVoice(ctx context.Context, page *mygo.Page, foreign string, grants *atomic.Int32) error {
	for {
		ready, err := page.EvalContext(ctx, `return typeof window.captureVoice === 'function';`)
		if err != nil {
			return err
		}
		if ready == true {
			break
		}
		select {
		case <-time.After(50 * time.Millisecond):
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	value, err := page.EvalContext(ctx, `return JSON.stringify(await window.captureVoice());`)
	if err != nil {
		return fmt.Errorf("recording: %w", err)
	}
	var recording struct {
		Duration int    `json:"duration_ms"`
		Bytes    int    `json:"bytes"`
		Rate     int    `json:"sample_rate"`
		Channels int    `json:"channels"`
		WAV      string `json:"wav"`
		Signal   bool   `json:"signal"`
		Stopped  bool   `json:"stopped"`
	}
	text, _ := value.(string)
	if err := json.Unmarshal([]byte(text), &recording); err != nil {
		return fmt.Errorf("recording result %v: %w", value, err)
	}
	if recording.Duration != 1000 || recording.Bytes != 32044 || recording.Rate != 16000 || recording.Channels != 1 || recording.WAV != "RIFF" || !recording.Signal || !recording.Stopped {
		return fmt.Errorf("invalid recording: %+v", recording)
	}
	if grants.Load() == 0 {
		return fmt.Errorf("recording bypassed the native microphone permission handler")
	}
	// WebKitGTK does not consistently honor media policy response headers.
	// Exercise the explicit iframe policy, with and without the web-panel
	// sandbox. The application never delegates microphone to a frame.
	for _, sandboxed := range []bool{false, true} {
		if err := probeForeignMicrophone(ctx, page, foreign, grants, sandboxed); err != nil {
			return err
		}
	}
	fmt.Println(`{"native_webkitgtk":true,"recorded_wav":true,"non_silent_audio":true,"tracks_stopped":true,"cross_origin_microphone_denied":true,"sandbox_microphone_denied":true}`)
	return nil
}

func probeForeignMicrophone(ctx context.Context, page *mygo.Page, foreign string, grants *atomic.Int32, sandboxed bool) error {
	before := grants.Load()
	url, _ := json.Marshal(foreign)
	value, err := page.EvalContext(ctx, fmt.Sprintf(`return await new Promise(resolve => {
 const frame = document.createElement('iframe');
 let lastMessage = 'no message';
 const timer = setTimeout(() => { frame.remove(); resolve('timeout: '+lastMessage); }, 5000);
 frame.allow = "microphone 'none'";
 if (%t) {
  frame.sandbox = 'allow-scripts allow-forms allow-popups allow-popups-to-escape-sandbox allow-downloads';
 }
 frame.src = %s;
 window.addEventListener('message', event => {
  if (event.source === frame.contentWindow) {
   lastMessage = event.data;
   if (event.data !== 'iframe-ready') { clearTimeout(timer); frame.remove(); resolve(event.data); }
  }
 });
 document.body.append(frame);
});`, sandboxed, url))
	if err != nil || value != "NotAllowedError" || grants.Load() != before {
		return fmt.Errorf("foreign frame microphone (sandbox=%t): result=%v, new grants=%d, error=%v", sandboxed, value, grants.Load()-before, err)
	}
	return nil
}
