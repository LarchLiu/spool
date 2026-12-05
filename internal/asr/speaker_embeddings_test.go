package asr

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"spool/internal/asr/asrwire"
)

func buildEmbeddingHelper(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), speakerEmbeddingHelperName())
	cmd := exec.CommandContext(t.Context(), "go", "build", "-o", path, "../../cmd/asr-helper")
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build helper: %v (%s)", err, out)
	}
	return path
}

func writeEmbeddingProbeFixture(t *testing.T, extract string) string {
	t.Helper()
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		t.Skip("requires a POSIX helper fixture")
	}
	path := filepath.Join(t.TempDir(), speakerEmbeddingHelperName())
	script := "#!/bin/sh\nif [ \"$1\" = probe ]; then\n  if [ -n \"${SPOOL_TEST_EMBEDDING_PROBES:-}\" ]; then printf x >> \"$SPOOL_TEST_EMBEDDING_PROBES\"; fi\n  printf '%s' '" + asrwire.ProbeOK + "'\n  exit 0\nfi\n" + extract + "\nexit 3\n"
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestSpeakerEmbeddingsOfflineCapability(t *testing.T) {
	if speakerEmbeddingLibraryName() == "" {
		t.Skip("unsupported native platform")
	}
	helper := buildEmbeddingHelper(t)
	for _, flat := range []bool{false, true} {
		name := "archive layout"
		if flat {
			name = "flat binaries"
		}
		t.Run(name, func(t *testing.T) {
			mgr := New(t.TempDir(), nil)
			mgr.embeddingHelper = helper
			binDir, modelDir := t.TempDir(), t.TempDir()
			writeASRTestFiles(t, binDir, map[string]string{
				filepath.Base(mgr.speechFiles().offlineBinary()): "offline",
				diarizerExecutableName():                         "diarizer",
			})
			writeASRTestFiles(t, modelDir, map[string]string{
				"model.int8.onnx": "asr", "tokens.txt": "tokens", "silero_vad.onnx": "vad",
				"segmentation.onnx": "segmentation", "embedding.onnx": "embedding",
			})
			opts := InstallOptions{BinaryDir: binDir, ModelDir: modelDir}
			if err := mgr.Install(t.Context(), opts); err != nil {
				t.Fatal(err)
			}
			if err := mgr.InstallDialogue(t.Context(), opts); err != nil {
				t.Fatal(err)
			}
			mgr.SetEnabled(true)
			if !mgr.DiarizationAvailable() || !mgr.Status().DialogueInstalled || mgr.SpeakerEmbeddingsAvailable() || mgr.Status().DialogueLongInstalled {
				t.Fatal("an offline short-dialogue installation must work without the C API")
			}

			if !flat {
				writeASRTestFiles(t, filepath.Join(binDir, "bin"), map[string]string{diarizerExecutableName(): "diarizer"})
				binDir = filepath.Join(binDir, "lib")
			}
			writeASRTestFiles(t, binDir, map[string]string{speakerEmbeddingLibraryName(): "fixture library"})
			if err := mgr.InstallDialogue(t.Context(), opts); err != nil {
				t.Fatal(err)
			}
			if mgr.diarizationFiles().speakerEmbeddingLibrary() == "" {
				t.Fatal("offline refresh must import the C API")
			}
			if !mgr.DiarizationAvailable() || mgr.SpeakerEmbeddingsAvailable() || mgr.Status().DialogueLongInstalled {
				t.Fatal("an unloadable C API must leave only short dialogue available")
			}
		})
	}
}

func TestSpeakerEmbeddingsUseManagedDialogueRuntime(t *testing.T) {
	mgr := New(t.TempDir(), nil)
	mgr.embeddingHelper = writeEmbeddingProbeFixture(t, "")
	count := filepath.Join(t.TempDir(), "probe-count")
	t.Setenv("SPOOL_TEST_EMBEDDING_PROBES", count)
	writeASRTestFiles(t, mgr.root, map[string]string{
		"bin/" + filepath.Base(mgr.speechFiles().offlineBinary()): "offline",
		"lib/" + speakerEmbeddingLibraryName():                    "ASR library",
		"models/sensevoice-small-int8/model.int8.onnx":            "asr",
		"models/sensevoice-small-int8/tokens.txt":                 "tokens",
	})
	mgr.SetEnabled(true)
	writeASRTestFiles(t, filepath.Join(mgr.root, dialogueInstallDir), map[string]string{
		"bin/" + diarizerExecutableName(): "managed diarizer",
		"segmentation.onnx":               "managed segmentation",
		"embedding.onnx":                  "managed embedding",
	})
	if !mgr.DiarizationAvailable() || mgr.SpeakerEmbeddingsAvailable() || mgr.Status().DialogueLongInstalled {
		t.Fatal("managed diarization must not borrow a C API from a different release")
	}
	if vectors, err := mgr.SpeakerEmbeddings(t.Context(), []string{"unused.wav"}); !errors.Is(err, ErrUnavailable) || vectors != nil {
		t.Fatalf("got %v, %v with missing C API", vectors, err)
	}
	// Local Windows-style installs can put the library next to the executable.
	writeASRTestFiles(t, filepath.Join(mgr.root, dialogueInstallDir, "bin"), map[string]string{speakerEmbeddingLibraryName(): "managed library"})
	if !mgr.BaseStatus().DialogueInstalled || isRegularFile(count) {
		t.Fatal("base status must report short support without probing")
	}
	if status, err := mgr.MeetingTranscriptionStatus(t.Context()); err != nil || !status.Installed || isRegularFile(count) {
		t.Fatalf("meeting transcription status started an unrelated embedding probe: %+v, %v", status, err)
	}
	if !mgr.SpeakerEmbeddingsAvailable() || !mgr.Status().DialogueLongInstalled {
		t.Fatal("managed bin/ layouts should also support embeddings")
	}
	if got, err := os.ReadFile(count); err != nil || string(got) != "x" {
		t.Fatalf("status and inference availability must share one probe, got %q, %v", got, err)
	}
	if vectors, err := mgr.SpeakerEmbeddings(t.Context(), []string{"unused.wav"}); !errors.Is(err, ErrUnavailable) || vectors != nil {
		t.Fatalf("got %v, %v for a helper that cannot extract", vectors, err)
	}
}

func TestSpeakerEmbeddingsValidateBatch(t *testing.T) {
	mgr := New(t.TempDir(), nil)
	for _, count := range []int{0, SpeakerEmbeddingMaxBatch + 1} {
		if vectors, err := mgr.SpeakerEmbeddings(t.Context(), make([]string, count)); !errors.Is(err, ErrInputPreparation) || vectors != nil {
			t.Fatalf("count %d returned %v, %v", count, vectors, err)
		}
	}
}

func TestSpeakerEmbeddingsDecode(t *testing.T) {
	encode := func(dim int, values ...float32) []byte {
		t.Helper()
		var b bytes.Buffer
		if err := binary.Write(&b, binary.LittleEndian, uint32(dim)); err != nil {
			t.Fatal(err)
		}
		if err := binary.Write(&b, binary.LittleEndian, values); err != nil {
			t.Fatal(err)
		}
		return b.Bytes()
	}
	vectors, err := decodeSpeakerEmbeddings(encode(2, 3, 4, -2, 0), 2)
	if err != nil || len(vectors) != 2 || vectors[0][0] != 0.6 || vectors[0][1] != 0.8 || vectors[1][0] != -1 || vectors[1][1] != 0 {
		t.Fatalf("normalized vectors = %v, %v", vectors, err)
	}
	for _, invalid := range [][]byte{
		nil, encode(0), encode(asrwire.MaxDim + 1), encode(2, 1, 0), encode(1, 1, 2, 3),
		encode(1, 1, 0), encode(1, 1, float32(math.NaN())), encode(1, 1, float32(math.Inf(1))),
	} {
		if vectors, err := decodeSpeakerEmbeddings(invalid, 2); !errors.Is(err, errSpeakerEmbedding) || vectors != nil {
			t.Fatalf("invalid response returned %v, %v", vectors, err)
		}
	}
}

func TestSpeakerEmbeddingsYieldToMeeting(t *testing.T) {
	mgr := New(t.TempDir(), nil)
	writeASRTestFiles(t, mgr.root, map[string]string{
		"bin/" + filepath.Base(mgr.speechFiles().offlineBinary()):    "offline",
		"bin/" + filepath.Base(mgr.speechFiles().vadOfflineBinary()): "#!/bin/sh\nexit 0\n",
		"models/sensevoice-small-int8/model.int8.onnx":               "model",
		"models/sensevoice-small-int8/tokens.txt":                    "tokens",
		"models/silero_vad.onnx":                                     "vad model",
	})
	if err := os.Chmod(mgr.speechFiles().vadOfflineBinary(), 0o700); err != nil {
		t.Fatal(err)
	}
	writeASRTestFiles(t, filepath.Join(mgr.root, dialogueInstallDir), map[string]string{
		"bin/" + diarizerExecutableName():      "diarizer",
		"lib/" + speakerEmbeddingLibraryName(): "fixture library",
		"segmentation.onnx":                    "segmentation",
		"embedding.onnx":                       "embedding",
	})
	mgr.SetEnabled(true)
	marker := filepath.Join(t.TempDir(), "helper-ready")
	mgr.embeddingHelper = writeEmbeddingProbeFixture(t, `touch "$SPOOL_TEST_EMBEDDING_BLOCK"; exec sleep 60`)
	t.Setenv("SPOOL_TEST_EMBEDDING_BLOCK", marker)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	done := make(chan struct{})
	var vectors [][]float32
	var err error
	go func() {
		defer close(done)
		vectors, err = mgr.SpeakerEmbeddings(ctx, []string{"unused.wav"})
	}()
	defer func() {
		cancel()
		<-done
	}()
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for !isRegularFile(marker) {
		select {
		case <-done:
			t.Fatalf("helper exited before starting: %v", err)
		case <-ctx.Done():
			t.Fatal("helper failed to start before the test deadline")
		case <-ticker.C:
		}
	}
	if err := mgr.beginMeetingTranscription(ctx); err != nil {
		t.Fatalf("meeting transcription could not preempt the helper: %v", err)
	}
	<-done
	if vectors != nil || !errors.Is(err, ErrDiarizationDeferred) || mgr.Status().Running {
		t.Fatalf("preempted helper returned %v, %v, running = %v", vectors, err, mgr.Status().Running)
	}
	if _, err := mgr.SpeakerEmbeddings(ctx, []string{"unused.wav"}); !errors.Is(err, ErrDiarizationDeferred) {
		t.Fatalf("embedding should defer while meeting transcription is active: %v", err)
	}
}

// This opt-in test takes an extracted official archive and the existing model.
// It exercises offline import and a real isolated batch using only synthetic audio.
func TestSpeakerEmbeddingsNative(t *testing.T) {
	runtimeDir, modelFile := os.Getenv("SPOOL_TEST_EMBEDDING_RUNTIME"), os.Getenv("SPOOL_TEST_EMBEDDING_MODEL")
	if runtimeDir == "" || modelFile == "" {
		t.Skip("set SPOOL_TEST_EMBEDDING_RUNTIME and SPOOL_TEST_EMBEDDING_MODEL for native inference")
	}
	mgr := New(t.TempDir(), nil)
	mgr.embeddingHelper = buildEmbeddingHelper(t)
	modelDir, wavDir := t.TempDir(), t.TempDir()
	writeASRTestFiles(t, modelDir, map[string]string{"model.int8.onnx": "asr", "tokens.txt": "tokens", "segmentation.onnx": "segmentation"})
	if err := copyDiarizationModel(modelFile, filepath.Join(modelDir, "embedding.onnx")); err != nil {
		t.Fatal(err)
	}
	opts := InstallOptions{BinaryDir: runtimeDir, ModelDir: modelDir}
	if err := mgr.Install(t.Context(), opts); err != nil {
		t.Fatal(err)
	}
	if err := mgr.InstallDialogue(t.Context(), opts); err != nil {
		t.Fatal(err)
	}
	mgr.SetEnabled(true)
	if !mgr.SpeakerEmbeddingsAvailable() {
		t.Fatal("official runtime archive is missing the speaker embedding extractor")
	}
	wav := func(name string, frequency, count int) string {
		t.Helper()
		path := filepath.Join(wavDir, name)
		samples := make([]int16, count)
		for i := range samples {
			time := float64(i) / RequiredSampleRate
			samples[i] = int16(9000 * math.Sin(2*math.Pi*float64(frequency)*time) * (0.75 + 0.25*math.Sin(7*time)))
		}
		if err := os.WriteFile(path, EncodePCM16WAV(samples, RequiredSampleRate), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	first := wav("first snippet.wav", 321, RequiredSampleRate/2)
	second := wav("second snippet.wav", 654, 3*RequiredSampleRate)
	vectors, err := mgr.SpeakerEmbeddings(t.Context(), []string{first, second, first})
	if err != nil || len(vectors) != 3 {
		t.Fatalf("native batch returned %d vectors, %v", len(vectors), err)
	}
	for i, vector := range vectors {
		if len(vector) != 512 {
			t.Fatalf("ERes2Net vector %d had %d dimensions", i, len(vector))
		}
		var squaredNorm float64
		for _, value := range vector {
			squaredNorm += float64(value) * float64(value)
		}
		if math.Abs(squaredNorm-1) > 1e-6 {
			t.Fatalf("vector %d had squared norm %g", i, squaredNorm)
		}
	}
	dot := func(a, b []float32) float64 {
		var sum float64
		for i := range a {
			sum += float64(a[i]) * float64(b[i])
		}
		return sum
	}
	if dot(vectors[0], vectors[2]) < 0.99999 || dot(vectors[0], vectors[1]) > 0.999 {
		t.Fatal("the native batch did not produce consistent vectors in input order")
	}
	if vectors, err := mgr.SpeakerEmbeddings(t.Context(), []string{first, filepath.Join(wavDir, "missing.wav")}); !errors.Is(err, ErrInputPreparation) || vectors != nil {
		t.Fatalf("partially invalid batch returned %d vectors, %v", len(vectors), err)
	}
}
