package asr

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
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
