package asr

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

// 测试程序以 Sherpa 的文件名启动时充当推理替身，无需下载模型。
func TestMain(m *testing.M) {
	if os.Getenv("SPOOL_TEST_ASR_PROCESS") != "1" {
		os.Exit(m.Run())
	}
	// 无窗口的进程仍有可能拥有控制台，因此检查窗口句柄，而不是代码页。
	getConsoleWindow := windows.NewLazySystemDLL("kernel32.dll").NewProc("GetConsoleWindow")
	if hwnd, _, _ := getConsoleWindow.Call(); hwnd != 0 {
		fmt.Fprintln(os.Stderr, "ASR process has a console window")
		os.Exit(1)
	}
	switch filepath.Base(os.Args[0]) {
	case "sherpa-onnx-offline.exe":
		fmt.Println(`{"lang":"en","text":"hello","tokens":["hello"],"timestamps":[0.1]}`)
	case "sherpa-onnx-vad-with-offline-asr.exe":
		fmt.Println("0.100 -- 0.800: hello")
	case diarizerExecutableName():
		fmt.Println("Started\n0.100 -- 0.800 speaker_00")
	default:
		os.Exit(2)
	}
	os.Exit(0)
}

func TestWindowsASRBackgroundCommands(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	binary, err := os.ReadFile(exe)
	if err != nil {
		t.Fatal(err)
	}
	m := New(t.TempDir(), nil)
	speech, diarizer := m.speechFiles(), m.diarizationFiles()
	write := func(path string, data []byte) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, path := range []string{speech.offlineBinary(), speech.vadOfflineBinary(), diarizer.bin} {
		write(path, binary)
	}
	for _, path := range []string{speech.modelPath(), speech.tokensPath(), speech.vadModelPath(), diarizer.segmentation, diarizer.embedding} {
		write(path, []byte("fixture"))
	}
	wav := filepath.Join(m.root, "voice sample.wav")
	write(wav, EncodePCM16WAV(make([]int16, RequiredSampleRate), RequiredSampleRate))
	m.SetEnabled(true)
	t.Setenv("SPOOL_TEST_ASR_PROCESS", "1")
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()

	t.Run("offline transcription", func(t *testing.T) {
		if got, err := m.Transcribe(ctx, wav, 1000); err != nil || got != (Result{Text: "hello", Language: "en"}) {
			t.Fatalf("transcription = %+v, %v", got, err)
		}
	})
	t.Run("meeting transcription", func(t *testing.T) {
		if got, err := m.TranscribeSegments(ctx, wav, 1000); err != nil || !slices.Equal(got, []Segment{{StartMs: 100, EndMs: 800, Text: "hello"}}) {
			t.Fatalf("segments = %v, %v", got, err)
		}
	})
	t.Run("dialogue transcription", func(t *testing.T) {
		if got, err := m.TranscribeDialogueBatch(ctx, []DialogueWindow{{Path: wav, DurationMs: 1000}}); err != nil || len(got) != 1 || !slices.Equal(got[0], []DialogueToken{{StartMs: 100, EndMs: 240, Text: "hello"}}) {
			t.Fatalf("tokens = %v, %v", got, err)
		}
	})
	t.Run("speaker diarization", func(t *testing.T) {
		if got, err := m.Diarize(ctx, wav, 1000); err != nil || !slices.Equal(got, []SpeakerTurn{{StartMs: 100, EndMs: 800}}) {
			t.Fatalf("turns = %v, %v", got, err)
		}
	})
	// 最后运行探测，避免探测失败缓存使会议转写提前退出。
	t.Run("VAD probe", func(t *testing.T) {
		if status, err := m.MeetingTranscriptionStatus(ctx); err != nil || !status.MeetingTranscriptionInstalled {
			t.Fatalf("VAD probe = installed %v, %v", status.MeetingTranscriptionInstalled, err)
		}
	})
}
