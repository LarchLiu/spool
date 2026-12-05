package asr

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestVADRepairRejectsAndReportsBrokenResources(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("使用 POSIX 转写替身")
	}
	root, binaries, models := t.TempDir(), t.TempDir(), t.TempDir()
	m := New(root, nil)
	files := m.speechFiles()
	writeASRTestFiles(t, binaries, map[string]string{
		filepath.Base(files.offlineBinary()): "#!/bin/sh\nprintf '%s\\n' '{\"text\":\"voice still works\"}'\n",
		filepath.Base(files.vadOfflineBinary()): `#!/bin/sh
for arg do
  case "$arg" in
    --silero-vad-model=*) test "$(cat "${arg#*=}")" = valid || exit 1;;
  esac
done
`,
	})
	writeASRTestFiles(t, models, map[string]string{"model.int8.onnx": "model", "tokens.txt": "tokens", "silero_vad.onnx": "valid"})
	opts := InstallOptions{BinaryDir: binaries, ModelDir: models, RequireMeetingTranscription: true}
	if err := m.Install(t.Context(), opts); err != nil {
		t.Fatal(err)
	}
	m.SetEnabled(true)
	if err := os.Chmod(files.vadOfflineBinary(), 0o600); err != nil {
		t.Fatal(err)
	}
	if m.Status().MeetingTranscriptionInstalled || !m.Available() {
		t.Fatal("a non-executable VAD program must not hide repair or disable basic voice")
	}
	if err := os.Chmod(files.vadOfflineBinary(), 0o700); err != nil {
		t.Fatal(err)
	}
	writeASRTestFiles(t, models, map[string]string{"silero_vad.onnx": "not a model"})
	if err := m.Install(t.Context(), opts); err == nil || !strings.Contains(err.Error(), "could not load meeting transcription resources") {
		t.Fatalf("corrupt staging was not rejected: %v", err)
	}
	if !m.Status().MeetingTranscriptionInstalled {
		t.Fatal("an invalid replacement displaced the working model")
	}
	writeASRTestFiles(t, filepath.Dir(files.vadModelPath()), map[string]string{"silero_vad.onnx": "not a model"})
	if m.Status().MeetingTranscriptionInstalled || m.SegmentsAvailable() {
		t.Fatal("existing unloadable model was reported usable")
	}
	result, err := m.Transcribe(t.Context(), "unused.wav", vadThresholdMs+1)
	if err != nil || result.Text != "voice still works" {
		t.Fatalf("long voice input should fall back to basic ASR when VAD is known broken: %+v, %v", result, err)
	}
	writeASRTestFiles(t, models, map[string]string{"silero_vad.onnx": "valid"})
	if err := m.Install(t.Context(), opts); err != nil {
		t.Fatal(err)
	}
	if !m.Status().MeetingTranscriptionInstalled || !m.SegmentsAvailable() {
		t.Fatal("repair did not restore meeting transcription")
	}
}

func TestMeetingTranscriptionStatusCancelsProbeWithoutCachingFailure(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires a POSIX transcription fixture")
	}
	root := t.TempDir()
	m := New(root, nil)
	files := m.speechFiles()
	started := filepath.Join(root, "probe-started")
	t.Setenv("SPOOL_TEST_VAD_STARTED", started)
	writeASRTestFiles(t, root, map[string]string{
		"bin/" + filepath.Base(files.offlineBinary()): "offline",
		"bin/" + filepath.Base(files.vadOfflineBinary()): `#!/bin/sh
			if [ ! -f "$SPOOL_TEST_VAD_STARTED" ]; then
				: > "$SPOOL_TEST_VAD_STARTED"
				exec sleep 60
			fi
		`,
		"models/sensevoice-small-int8/model.int8.onnx": "model",
		"models/sensevoice-small-int8/tokens.txt":      "tokens",
		"models/silero_vad.onnx":                       "vad",
	})
	if err := os.Chmod(files.vadOfflineBinary(), 0o700); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	result := make(chan error, 1)
	go func() { _, err := m.MeetingTranscriptionStatus(ctx); result <- err }()
	for deadline := time.Now().Add(5 * time.Second); !isRegularFile(started); {
		if time.Now().After(deadline) {
			cancel()
			t.Fatalf("VAD probe never ran: %v", <-result)
		}
		time.Sleep(10 * time.Millisecond)
	}
	statusResult := make(chan Status, 1)
	go func() { statusResult <- m.Status() }()
	select {
	case status := <-statusResult:
		if !status.Installed || !status.Running {
			t.Fatalf("ordinary status did not return the current snapshot: %+v", status)
		}
	case <-time.After(time.Second):
		cancel()
		<-statusResult
		t.Fatal("ordinary status blocked behind a busy VAD probe")
	}
	// An explicit check waits for the current probe, but still honors its own
	// deadline without interfering with the caller that owns the probe.
	queued, stopQueued := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer stopQueued()
	if _, err := m.MeetingTranscriptionStatus(queued); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("queued VAD probe returned %v, want context.DeadlineExceeded", err)
	}
	cancel()
	select {
	case err := <-result:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("probe returned %v, want context.Canceled", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("canceled VAD probe did not stop")
	}
	if status, err := m.MeetingTranscriptionStatus(t.Context()); err != nil || !status.MeetingTranscriptionInstalled || status.Running {
		t.Fatalf("canceled probe poisoned the next check: %+v, %v", status, err)
	}
}

func TestInstallCancellationDoesNotWaitForInference(t *testing.T) {
	root := t.TempDir()
	var m *Manager
	finalizing := make(chan struct{}, 1)
	m = New(root, func() {
		if m.BaseStatus().InstallStep == "Finalizing ASR installation" {
			select {
			case finalizing <- struct{}{}:
			default:
			}
		}
	})
	transcriber := &blockingTranscriber{started: make(chan struct{}, 1), release: make(chan struct{}), res: Result{Text: "voice"}}
	m.SetTranscriber(transcriber)
	m.SetEnabled(true)
	binaries, models := t.TempDir(), t.TempDir()
	writeASRTestFiles(t, binaries, map[string]string{filepath.Base(m.speechFiles().offlineBinary()): "new offline"})
	writeASRTestFiles(t, models, map[string]string{"model.int8.onnx": "new model", "tokens.txt": "tokens"})
	writeASRTestFiles(t, root, map[string]string{"manifest.json": "old manifest"})

	voiceCtx, stopVoice := context.WithCancel(t.Context())
	voice := make(chan error, 1)
	go func() { _, err := m.Transcribe(voiceCtx, "unused.wav", 1000); voice <- err }()
	defer func() { stopVoice(); <-voice }()
	<-transcriber.started

	// 安装与已有推理并行暂存；取消在真正发布前立即返回。
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	install := make(chan error, 1)
	go func() { install <- m.Install(ctx, InstallOptions{BinaryDir: binaries, ModelDir: models}) }()
	select {
	case <-finalizing:
	case err := <-install:
		t.Fatalf("repair did not stage during inference: %v", err)
	}
	if !m.Available() {
		t.Error("staging or waiting for publication advertised ASR as unavailable")
	}
	if err := m.Uninstall(t.Context()); !errors.Is(err, ErrBusy) {
		t.Errorf("concurrent uninstall = %v, want ErrBusy", err)
	}
	cancel()
	if err := <-install; !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled install = %v, want context.Canceled", err)
	}
	assertASRTestFiles(t, root, map[string]string{"manifest.json": "old manifest"})
	if status := m.BaseStatus(); status.Installing || !status.Running || !m.Available() {
		t.Fatalf("cancelled install changed voice inference: %+v", status)
	}
}
