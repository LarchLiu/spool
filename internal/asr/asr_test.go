package asr

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	chatmodel "spool/internal/model"
)

func TestParseOutputsAndCleanTranscript(t *testing.T) {
	res, err := parseOfflineOutput("some log line\n{\"lang\": \"<|zh|>\", \"emotion\": \"<|NEUTRAL|>\", \"text\": \"<|zh|><|NEUTRAL|> 帮我把超时改成 10 秒。 \"}\n")
	if err != nil {
		t.Fatalf("parseOfflineOutput error: %v", err)
	}
	if CleanTranscript(res.Text) != "帮我把超时改成 10 秒。" {
		t.Fatalf("cleaned text = %q", CleanTranscript(res.Text))
	}
	if NormalizeLanguage(res.Language) != "zh" {
		t.Fatalf("lang = %q", NormalizeLanguage(res.Language))
	}

	vad := parseVADOutput("0.120 -- 3.450: 第一段话。\n4.000 -- 7.800: Second sentence.\n")
	if vad.Text != "第一段话。 Second sentence." {
		t.Fatalf("vad text = %q", vad.Text)
	}
}

func TestInstallOfflineTranscribeAndUninstall(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell script helper test is POSIX-only")
	}
	root := filepath.Join(t.TempDir(), "asr")
	srcBin := filepath.Join(t.TempDir(), "src-bin")
	srcModel := filepath.Join(t.TempDir(), "src-model")
	if err := os.MkdirAll(srcBin, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(srcModel, 0o755); err != nil {
		t.Fatal(err)
	}

	// Fake sherpa-onnx-offline script.
	offlineScript := "#!/bin/sh\necho '{\"lang\":\"<|zh|>\",\"text\":\"<|zh|> 帮我跑一下测试\"}'\n"
	if err := os.WriteFile(filepath.Join(srcBin, "sherpa-onnx-offline"), []byte(offlineScript), 0o755); err != nil {
		t.Fatal(err)
	}
	// Fake sherpa-onnx-vad-with-offline-asr reports the input used by the
	// runner and returns a long clip's segments, including the one at EOF.
	vadInput := filepath.Join(t.TempDir(), "seen-vad.wav")
	vadPath := filepath.Join(t.TempDir(), "seen-vad-path")
	t.Setenv("SPOOL_TEST_VAD_INPUT", vadInput)
	t.Setenv("SPOOL_TEST_VAD_PATH", vadPath)
	vadScript := `#!/bin/sh
set -eu
for wav do :; done
cp "$wav" "$SPOOL_TEST_VAD_INPUT"
printf '%s' "$wav" > "$SPOOL_TEST_VAD_PATH"
printf '%s\n' '0.000 -- 12.000: 第一段' '118.500 -- 120.000: 第二段'
`
	if err := os.WriteFile(filepath.Join(srcBin, "sherpa-onnx-vad-with-offline-asr"), []byte(vadScript), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcModel, "model.int8.onnx"), []byte("dummy-model"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcModel, "tokens.txt"), []byte("0 <blk>\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcModel, "silero_vad.onnx"), []byte("dummy-vad"), 0o600); err != nil {
		t.Fatal(err)
	}

	changes := 0
	mgr := New(root, func() { changes++ })
	if mgr.Status().Installed {
		t.Fatal("expected not installed initially")
	}
	if _, err := mgr.Transcribe(context.Background(), "unused.wav", 1000); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("expected ErrUnavailable before install, got %v", err)
	}

	if err := mgr.Install(context.Background(), InstallOptions{BinaryDir: srcBin, ModelDir: srcModel}); err != nil {
		t.Fatalf("Install failed: %v", err)
	}
	if !mgr.Status().Installed {
		t.Fatal("expected installed after Install")
	}
	if mgr.Available() {
		t.Fatal("expected not available until enabled")
	}
	mgr.SetEnabled(true)
	if !mgr.Available() {
		t.Fatal("expected available once installed and enabled")
	}

	wavPath := filepath.Join(t.TempDir(), "clip.wav")
	if err := os.WriteFile(wavPath, EncodePCM16WAV(make([]int16, 16000), 16000), 0o600); err != nil {
		t.Fatal(err)
	}

	// Short audio -> sherpa-onnx-offline JSON output.
	res, err := mgr.Transcribe(context.Background(), wavPath, 5000)
	if err != nil {
		t.Fatalf("Transcribe short failed: %v", err)
	}
	if res.Text != "帮我跑一下测试" || res.Language != "zh" {
		t.Fatalf("unexpected short result: %+v", res)
	}

	// Long audio -> VAD copy feeds the original tail to the pinned runner
	// and still forces Flush, whether or not the original PCM is aligned.
	for _, test := range []struct {
		name    string
		samples int
	}{
		{"aligned", chatmodel.MaxVoiceDurationMs * RequiredSampleRate / 1000},
		{"partial", 30*RequiredSampleRate + 17},
	} {
		t.Run(test.name, func(t *testing.T) {
			samples := make([]int16, test.samples)
			samples[len(samples)-1] = -12345
			original := EncodePCM16WAV(samples, RequiredSampleRate)
			// Include a word-aligned RIFF metadata chunk before the PCM data.
			pcmData := original[44:]
			original = bytes.Join([][]byte{original[:36], {'J', 'U', 'N', 'K', 1, 0, 0, 0, 42, 0}, original[36:]}, nil)
			binary.LittleEndian.PutUint32(original[4:8], uint32(len(original)-8))
			if err := os.WriteFile(wavPath, original, 0o600); err != nil {
				t.Fatal(err)
			}
			info, err := ParseWAV(original)
			if err != nil {
				t.Fatal(err)
			}
			resLong, err := mgr.Transcribe(t.Context(), wavPath, info.DurationMs)
			if err != nil || resLong.Text != "第一段 第二段" {
				t.Fatalf("Transcribe long = %+v, %v", resLong, err)
			}
			seen, err := os.ReadFile(vadInput)
			if err != nil {
				t.Fatal(err)
			}
			if len(seen) < 44+len(pcmData) || binary.LittleEndian.Uint32(seen[4:8]) != uint32(len(seen)-8) ||
				string(seen[36:40]) != "data" || binary.LittleEndian.Uint32(seen[40:44]) != uint32(len(seen)-44) ||
				!bytes.Equal(seen[44:44+len(pcmData)], pcmData) {
				t.Fatal("VAD input does not contain the complete original PCM data")
			}
			padding := seen[44+len(pcmData):]
			if count := len(padding) / 2; count < 513 || count > 1024 || (len(seen)-44)/2%512 != 1 || len(bytes.Trim(padding, "\x00")) != 0 {
				t.Fatalf("unexpected VAD tail padding: %d samples", len(padding)/2)
			}
			if after, err := os.ReadFile(wavPath); err != nil || !bytes.Equal(after, original) {
				t.Fatalf("original WAV changed: %v", err)
			}
			if path, err := os.ReadFile(vadPath); err != nil || string(path) == wavPath {
				t.Fatalf("expected a separate VAD input file, got %q, %v", path, err)
			} else if _, err := os.Stat(string(path)); !os.IsNotExist(err) {
				t.Fatalf("VAD input file was not cleaned up: %v", err)
			}
		})
	}

	if status := mgr.Status(); status.Runtime != RuntimeName || status.RuntimeVersion != Version {
		t.Fatalf("unexpected runtime metadata: %+v", status)
	}
	if err := mgr.Install(t.Context(), InstallOptions{BinaryDir: filepath.Join(t.TempDir(), "missing")}); err == nil {
		t.Fatal("expected failed install to set status error")
	}
	if mgr.Status().Error == "" {
		t.Fatal("expected failed install error in status")
	}
	if err := mgr.Uninstall(context.Background()); err != nil {
		t.Fatalf("Uninstall failed: %v", err)
	}
	if status := mgr.Status(); status.Installed || status.Error != "" {
		t.Fatalf("expected uninstalled with cleared error after Uninstall, got %+v", status)
	}
	if changes == 0 {
		t.Fatal("expected change notifications")
	}
}

func TestMeetingTranscriptionResourcesCanBeRepairedInPlace(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("使用 POSIX 转写替身")
	}
	for _, missing := range []string{"model", "program"} {
		t.Run(missing, func(t *testing.T) {
			root, binDir, modelDir := t.TempDir(), t.TempDir(), t.TempDir()
			mgr := New(root, nil)
			offlineName := filepath.Base(mgr.speechFiles().offlineBinary())
			vadName := filepath.Base(mgr.speechFiles().vadOfflineBinary())
			binaries := map[string]string{offlineName: "offline", vadName: "#!/bin/sh\nexit 0\n"}
			models := map[string]string{"model.int8.onnx": "model", "tokens.txt": "tokens", "silero_vad.onnx": "vad model"}
			if missing == "model" {
				delete(models, "silero_vad.onnx")
			} else {
				delete(binaries, vadName)
			}
			writeASRTestFiles(t, binDir, binaries)
			writeASRTestFiles(t, modelDir, models)
			opts := InstallOptions{BinaryDir: binDir, ModelDir: modelDir}
			if err := mgr.Install(t.Context(), opts); err != nil {
				t.Fatal(err)
			}
			mgr.SetEnabled(true)
			if status := mgr.BaseStatus(); !status.Installed || status.MeetingTranscriptionInstalled || !mgr.Available() || mgr.SegmentsAvailable() {
				t.Fatalf("incomplete meeting resources should not prevent voice input: %+v", status)
			}

			writeASRTestFiles(t, binDir, map[string]string{vadName: "#!/bin/sh\nexit 0\n"})
			writeASRTestFiles(t, modelDir, map[string]string{"silero_vad.onnx": "vad model"})
			if err := mgr.Install(t.Context(), opts); err != nil {
				t.Fatal(err)
			}
			if status := mgr.BaseStatus(); !status.Installed || !status.MeetingTranscriptionInstalled || !mgr.SegmentsAvailable() {
				t.Fatalf("reinstall should restore meeting transcription and preserve enablement: %+v", status)
			}
			mgr.SetEnabled(false)
			if status := mgr.BaseStatus(); !status.MeetingTranscriptionInstalled || mgr.SegmentsAvailable() {
				t.Fatalf("disabling ASR should not change which resources are installed: %+v", status)
			}
		})
	}
}

func TestWriteExtractedFileReplacesExistingSymlink(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink test is POSIX-only")
	}
	dir := t.TempDir()
	outside := filepath.Join(t.TempDir(), "target.txt")
	if err := os.WriteFile(outside, []byte("original"), 0o600); err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(dir, "entry")
	if err := os.Symlink(outside, dst); err != nil {
		t.Fatal(err)
	}
	if err := writeExtractedFile(dst, strings.NewReader("extracted"), 0o600); err != nil {
		t.Fatalf("writeExtractedFile failed: %v", err)
	}
	gotOutside, err := os.ReadFile(outside)
	if err != nil || string(gotOutside) != "original" {
		t.Fatalf("symlink target was overwritten: %q, %v", gotOutside, err)
	}
	gotDst, err := os.ReadFile(dst)
	if err != nil || string(gotDst) != "extracted" {
		t.Fatalf("extracted file = %q, %v", gotDst, err)
	}
}

func writeASRTestFiles(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for rel, content := range files {
		dst := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(dst, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func assertASRTestFiles(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for rel, want := range files {
		got, err := os.ReadFile(filepath.Join(root, rel))
		if err != nil || string(got) != want {
			t.Errorf("%s = %q, %v; want %q", rel, got, err, want)
		}
	}
}

func TestInstallRollsBackAllEntriesOnLatePublishFailure(t *testing.T) {
	for _, existing := range []bool{false, true} {
		name := "first install"
		if existing {
			name = "legacy upgrade"
		}
		t.Run(name, func(t *testing.T) {
			root := filepath.Join(t.TempDir(), "asr")
			var mgr *Manager
			failPublish := true
			mgr = New(root, func() {
				if !failPublish {
					return
				}
				manifests, err := filepath.Glob(filepath.Join(root, ".install-*", "manifest.json"))
				if err != nil {
					t.Fatal(err)
				}
				for _, manifest := range manifests {
					// Force the last rename to fail after the runtime and models move.
					if err := os.Remove(manifest); err != nil {
						t.Fatal(err)
					}
				}
			})
			mgr.SetEnabled(true)
			binName := filepath.Base(mgr.speechFiles().offlineBinary())
			old := map[string]string{
				"bin/" + binName: "old binary",
				"lib/runtime.so": "old library",
				"models/sensevoice-small-int8/model.int8.onnx": "old model",
				"models/sensevoice-small-int8/tokens.txt":      "old tokens",
				"models/silero_vad.onnx":                       "old VAD",
				"manifest.json":                                "old manifest",
			}
			if existing {
				writeASRTestFiles(t, root, old)
			}
			writeASRTestFiles(t, root, map[string]string{"local-note": "preserve me"})
			if mgr.Status().Installed != existing {
				t.Fatal("legacy files must be recognized without migration")
			}
			binDir, modelDir := t.TempDir(), t.TempDir()
			writeASRTestFiles(t, binDir, map[string]string{binName: "new binary", "runtime.so": "new library"})
			writeASRTestFiles(t, modelDir, map[string]string{"model.int8.onnx": "new model", "tokens.txt": "new tokens"})
			opts := InstallOptions{BinaryDir: binDir, ModelDir: modelDir}
			if err := mgr.Install(t.Context(), opts); err == nil || !strings.Contains(err.Error(), "publish ASR manifest.json") {
				t.Fatalf("Install = %v, want manifest publish failure", err)
			}
			if status := mgr.Status(); status.Installing || status.Installed != existing || status.Error == "" || mgr.Available() != existing {
				t.Errorf("unexpected status after rollback: %+v", status)
			}
			if existing {
				assertASRTestFiles(t, root, old)
			} else if entries, err := os.ReadDir(root); err != nil || len(entries) != 1 || entries[0].Name() != "local-note" {
				t.Fatalf("failed first install left entries: %v, %v", entries, err)
			}
			if _, err := os.Lstat(filepath.Join(root, installBackupDir)); !os.IsNotExist(err) {
				t.Errorf("completed rollback left a backup: %v", err)
			}

			failPublish = false
			if err := mgr.Install(t.Context(), opts); err != nil {
				t.Fatalf("retry Install = %v", err)
			}
			if status := mgr.Status(); !status.Installed || status.Error != "" || status.Directory != root {
				t.Errorf("unexpected status after successful retry: %+v", status)
			}
			assertASRTestFiles(t, root, map[string]string{
				"bin/" + binName: "new binary",
				"lib/runtime.so": "new library",
				"models/sensevoice-small-int8/model.int8.onnx": "new model",
				"models/sensevoice-small-int8/tokens.txt":      "new tokens",
				"local-note": "preserve me",
			})
			if _, err := os.Stat(mgr.speechFiles().vadModelPath()); !os.IsNotExist(err) {
				t.Errorf("optional VAD from previous release was retained: %v", err)
			}
			if manifest, err := os.ReadFile(filepath.Join(root, "manifest.json")); err != nil || !bytes.Contains(manifest, []byte(Version)) {
				t.Errorf("new manifest = %s, %v", manifest, err)
			}
		})
	}
}

func TestInstallRestoresBackupOnNextAttempt(t *testing.T) {
	root := t.TempDir()
	mgr := New(root, nil)
	backup := filepath.Join(root, installBackupDir)
	binName := filepath.Base(mgr.speechFiles().offlineBinary())
	old := map[string]string{
		"bin/" + binName: "old binary",
		"lib/runtime.so": "old library",
		"models/sensevoice-small-int8/model.int8.onnx": "old model",
		"models/sensevoice-small-int8/tokens.txt":      "old tokens",
	}
	writeASRTestFiles(t, backup, old)
	if err := os.Mkdir(filepath.Join(backup, installPublishMarker), 0o700); err != nil {
		t.Fatal(err)
	}
	writeASRTestFiles(t, root, map[string]string{
		"bin/" + binName: "new binary",
		"models/sensevoice-small-int8/model.int8.onnx": "new model",
		"models/sensevoice-small-int8/tokens.txt":      "new tokens",
	})
	mgr.SetEnabled(true)
	if mgr.Status().Installed || mgr.Available() {
		t.Fatal("interrupted installation must not be reported installed or available")
	}
	// Even if the next install fails to stage, it must first restore the old release.
	if err := mgr.Install(t.Context(), InstallOptions{BinaryDir: filepath.Join(root, "missing")}); err == nil {
		t.Fatal("expected local import failure")
	}
	if !mgr.Status().Installed || !mgr.Available() {
		t.Fatal("previous release should be available again after recovery")
	}
	assertASRTestFiles(t, root, old)
	if _, err := os.Lstat(backup); !os.IsNotExist(err) {
		t.Errorf("completed recovery left a backup: %v", err)
	}
}

type blockingTranscriber struct {
	started chan struct{}
	release chan struct{}
	res     Result
	err     error
}

func (b *blockingTranscriber) Transcribe(ctx context.Context, _ string, _ int) (Result, error) {
	select {
	case b.started <- struct{}{}:
	default:
	}
	select {
	case <-b.release:
		return b.res, b.err
	case <-ctx.Done():
		return Result{}, ctx.Err()
	}
}

func TestTranscribeBusyAndEmpty(t *testing.T) {
	mgr := New(t.TempDir(), nil)
	mgr.sem = make(chan struct{}, 1)
	bt := &blockingTranscriber{
		started: make(chan struct{}, 1),
		release: make(chan struct{}),
		res:     Result{Text: "<|zh|><|NEUTRAL|>   "},
	}
	mgr.SetTranscriber(bt)
	mgr.SetEnabled(true)

	errCh := make(chan error, 1)
	go func() {
		_, err := mgr.Transcribe(context.Background(), "a.wav", 1000)
		errCh <- err
	}()
	<-bt.started

	if err := mgr.Uninstall(t.Context()); !errors.Is(err, ErrBusy) {
		t.Fatalf("Uninstall while transcribing = %v, want ErrBusy", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if _, err := mgr.Transcribe(ctx, "b.wav", 1000); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected context.DeadlineExceeded when caller context times out, got %v", err)
	}

	synctest.Test(t, func(t *testing.T) {
		busyMgr := New(t.TempDir(), nil)
		busyMgr.sem = make(chan struct{}, 1)
		busyMgr.sem <- struct{}{}
		busyMgr.SetTranscriber(&blockingTranscriber{started: make(chan struct{}, 1), release: make(chan struct{})})
		busyMgr.SetEnabled(true)
		if _, err := busyMgr.Transcribe(context.Background(), "c.wav", 1000); !errors.Is(err, ErrBusy) {
			t.Fatalf("expected ErrBusy after semaphore wait timeout, got %v", err)
		}
	})

	close(bt.release)
	if err := <-errCh; !errors.Is(err, ErrEmptyTranscript) {
		t.Fatalf("expected ErrEmptyTranscript for tag-only output, got %v", err)
	}
}

func TestWaitingTranscriptionRechecksAvailability(t *testing.T) {
	for _, change := range []string{"disable", "uninstall", "cancel"} {
		t.Run(change, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var mgr *Manager
				mutating := make(chan struct{}, 1)
				resume := make(chan struct{})
				mgr = New(t.TempDir(), func() {
					// Pause after reserving a mutation but before touching disk.
					if mgr.Enabled() && !mgr.Available() {
						select {
						case mutating <- struct{}{}:
							<-resume
						default:
						}
					}
				})
				bt := &blockingTranscriber{
					started: make(chan struct{}, 1),
					release: make(chan struct{}),
					res:     Result{Text: "should not start"},
				}
				mgr.SetTranscriber(bt)
				mgr.SetEnabled(true)
				for range cap(mgr.sem) {
					mgr.sem <- struct{}{}
				}

				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				result := make(chan error, 1)
				go func() {
					_, err := mgr.Transcribe(ctx, "unused.wav", 1000)
					result <- err
				}()
				synctest.Wait() // Transcribe passed the first availability check.

				want := ErrUnavailable
				switch change {
				case "disable":
					mgr.SetEnabled(false)
				case "cancel":
					cancel()
					want = context.Canceled
				case "uninstall":
					done := make(chan error, 1)
					go func() { done <- mgr.Uninstall(t.Context()) }()
					defer func() {
						close(resume)
						if err := <-done; err != nil {
							t.Fatal(err)
						}
						if !mgr.Available() {
							t.Error("uninstall did not release its mutation reservation")
						}
					}()
					// Wait until mutation's notification locks out inference. Fail
					// promptly if a mutation did not mark itself unavailable.
					synctest.Wait()
					select {
					case <-mutating:
					default:
						t.Fatal("mutation did not make transcription unavailable")
					}
					if err := mgr.Install(t.Context(), InstallOptions{}); !errors.Is(err, ErrBusy) {
						t.Errorf("competing Install = %v, want ErrBusy", err)
					}
					if err := mgr.Uninstall(t.Context()); !errors.Is(err, ErrBusy) {
						t.Errorf("competing Uninstall = %v, want ErrBusy", err)
					}
				}
				defer close(bt.release)
				<-mgr.sem
				synctest.Wait()
				select {
				case err := <-result:
					if !errors.Is(err, want) {
						t.Errorf("waiting Transcribe = %v, want %v", err, want)
					}
				default:
					t.Error("waiting Transcribe should have returned without inference")
				}
				select {
				case <-bt.started:
					t.Error("waiting request started inference after becoming unavailable")
				default:
				}
			})
		})
	}
}

func TestPrependEnvPath(t *testing.T) {
	env := prependEnvPath([]string{"FOO=1", "LD_LIBRARY_PATH=/usr/lib"}, "LD_LIBRARY_PATH", "/opt/asr/lib")
	found := false
	for _, e := range env {
		if strings.HasPrefix(e, "LD_LIBRARY_PATH=") {
			found = true
			if !strings.HasPrefix(e, "LD_LIBRARY_PATH=/opt/asr/lib") || !strings.Contains(e, "/usr/lib") {
				t.Fatalf("unexpected LD_LIBRARY_PATH: %s", e)
			}
		}
	}
	if !found {
		t.Fatal("LD_LIBRARY_PATH missing")
	}
}
