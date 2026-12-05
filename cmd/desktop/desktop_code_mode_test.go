package main

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"spool/internal/i18n"
	"spool/internal/workspace"
)

func TestDesktopCodeModeDialogShowsOnlyApprovedChanges(t *testing.T) {
	localized := func(key string, values ...string) string { return i18n.Translate("zh-CN", key, values...) }
	before := workspace.DesktopCodeModeSettings{UIPreferences: workspace.DefaultUIPreferences(), IdleMinutes: 15, HistoryCacheMiB: 64}
	after := before
	after.Theme, after.Language, after.HistoryCacheMiB = "dark", "ja", 96
	opts := desktopCodeModeDialog(workspace.DesktopCodeModeChange{Before: before, After: after}, localized)
	for _, want := range []string{localized("Theme"), localized("Dark"), localized("Language"), "日本語", "64 → 96"} {
		if !strings.Contains(opts.Message, want) {
			t.Errorf("确认文案缺少 %q: %s", want, opts.Message)
		}
	}
	if strings.Contains(opts.Message, localized("Release completed agents after idle minutes")) {
		t.Errorf("确认框包含未修改的设置: %s", opts.Message)
	}
	if opts.CancelButton != 0 || opts.DefaultButton != 0 || !slices.Equal(opts.Buttons, []string{localized("Cancel"), localized("Apply changes")}) {
		t.Fatalf("错误的确认按钮: %+v", opts)
	}
	repair := desktopCodeModeDialog(workspace.DesktopCodeModeChange{RepairMeetingTranscription: true}, localized)
	if repair.Title != localized("Repair meeting transcription resources") || repair.CancelButton != 0 || !slices.Equal(repair.Buttons, []string{localized("Cancel"), repair.Title}) {
		t.Fatalf("ASR 原生确认被改成通用设置: %+v", repair)
	}
	for _, want := range []string{"重新安装", "SenseVoiceSmall", "Silero VAD", "语音输入"} {
		if !strings.Contains(repair.Message, want) {
			t.Errorf("ASR 确认未披露 %q: %s", want, repair.Message)
		}
	}
}

func TestDesktopCodeModePromptCancellationClosesOnlyItsWindow(t *testing.T) {
	ui := make(chan func(), 4)
	dispatch := func(work func()) { ui <- work }
	for _, tc := range []struct {
		name           string
		cancelBeforeUI bool
		deadline       bool
	}{
		{"canceled before display", true, false},
		{"canceled while open", false, false},
		{"deadline while open", false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, stop := context.WithCancel(t.Context())
			if tc.deadline {
				stop()
				ctx, stop = context.WithTimeout(t.Context(), 100*time.Millisecond)
			}
			defer stop()
			opened, closed := 0, 0
			result := make(chan bool, 1)
			go func() {
				result <- waitDesktopCodeModePrompt(ctx, dispatch, func(done func(bool)) func() {
					opened++
					return func() {
						closed++
						done(false)
					}
				})
			}()
			if tc.cancelBeforeUI {
				stop()
			}
			(<-ui)()
			if !tc.deadline {
				stop()
			}
			if <-result {
				t.Fatal("canceled prompt was approved")
			}
			(<-ui)()
			if tc.cancelBeforeUI && (opened != 0 || closed != 0) || !tc.cancelBeforeUI && (opened != 1 || closed != 1) {
				t.Fatalf("unexpected prompt lifecycle: opened=%d closed=%d", opened, closed)
			}
		})
	}
}
