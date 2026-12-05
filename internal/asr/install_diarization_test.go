package asr

import (
	"archive/tar"
	"bytes"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// Tiny tar.bz2 archives containing dummy files, not upstream resources. Go's
// standard library only decompresses bzip2, so keep the compressed bytes here.
const testRuntimeArchive = `QlpoOTFBWSZTWdE0+iYAARX9kdMQgMBoA/+EACh3b9/wBAAABAMIMAEYKDUgAAAAAADQAYAaaNBpiAAABkAFUSnpommUnqGyR6aPVNDaQaYjynTQ9Dl+fr+NxtMDO1tQj12RBEceHdTWGBiWIhMI8aQbTvJO8ajz0NjTXx/vwz39U+MVp5U08uB1mQTnQHvGhJu+/LlU3XihrKazgUIu+nYUsVdpN04E5VmGF5wKlxjJQvvqiy0LGJh4KlTCI849e433FDUT5dna5+fHixK6kDptbnAnQGxQFgCgGgdvmE0CRDsyhT9c/kxh0+fXkb+qRJ03m3svlaY25Rc45k1opHupmc8NXMzNmInO7LoYMi6JmtngQf8XckU4UJDRNPom`
const testSenseVoiceArchive = `QlpoOTFBWSZTWRPn3cYAAPp/kNOAAcBAAf/AAQgCAG8vn0AEAAgIMADYUMqPVMNJoYJphMANMQxo0aAZMhoxGmgaYCKhMKajZR6mmNTT0gxPUD+0fwNcMd0MWp7QFdb1Ed28oDq2ZqJBCC4N7BokZG9y433deW3FwNoIUHgwfXTnJmMGj3ujch4ucZTYk+eVnyayoxZEsm8ubFHZFrUJ7OVm6xcxiGfcMGLB6Br0Dr2OAGb7vZqG7wvQ6IgPla2AfApRgDVvOQBhcWpQDDNI4zEw+uKIf4u5IpwoSAnz7uMA`
const testSegmentationArchive = `QlpoOTFBWSZTWdXQkqcAAR7/kNOAQMBAA/+QCiUIAG/n3mAEAAEIMAD40GMhkNBoNGgDQANDCNUyGmQJowADQjTTEwIqCmTTTU9J6mg8o0Gmho9TZT1NPZyC+3cdtrScYCvPYojRR4UoTg4upkIkEILY0MG9IyO9uw1Twdrxbnc87G0qiDgwAdg3sAjXwkyGDS8N7Q6kKmd9DNkQpbq2PYzCQ2CSSDHCiaCTnCGx5ZcCCOKTESrl34V2LQPw3CnNiuPTKTAMccgyfV+3k+4a2dQSm/2Yb7AmwD6aEgG20MuTNxYutpZ1zekdM3RuGkOp2Bo1swwfFEP8XckU4UJDV0JKnA==`

type asrInstallTransportFunc func(*http.Request) (*http.Response, error)

func (f asrInstallTransportFunc) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func TestInstallPublishesASRBeforeOptionalDialogue(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("使用 POSIX 转写替身")
	}
	root := t.TempDir()
	mgr := New(root, nil)
	mgr.runtimeURL = "https://example.test/runtime.tar.bz2"
	mgr.SetEnabled(true)
	var requests []string
	failEmbedding, emptyVAD := true, false
	client := &http.Client{Transport: asrInstallTransportFunc(func(req *http.Request) (*http.Response, error) {
		var encoded, body string
		statusCode := http.StatusOK
		url := req.URL.String()
		requests = append(requests, url)
		switch url {
		case mgr.runtimeURL:
			encoded = testRuntimeArchive
		case defaultModelArchiveURL:
			encoded = testSenseVoiceArchive
		case defaultVADModelURL:
			if !emptyVAD {
				body = "vad model"
			}
			if status := mgr.BaseStatus(); status.Installed && !mgr.Available() {
				t.Fatalf("repair download interrupted voice input: %+v", status)
			}
		case defaultSegmentationArchiveURL:
			if status := mgr.Status(); !status.Installed || status.Installing || !status.DialogueInstalling || status.DialogueInstallStep == "" || !mgr.Available() || !mgr.SegmentsAvailable() {
				t.Fatalf("basic ASR interrupted during optional download: %+v", status)
			}
			if err := mgr.Uninstall(t.Context()); !errors.Is(err, ErrBusy) {
				t.Fatalf("Uninstall during dialogue download = %v", err)
			}
			encoded = testSegmentationArchive
		case defaultEmbeddingModelURL:
			body = "embedding model"
			if failEmbedding {
				statusCode = http.StatusServiceUnavailable
			}
		default:
			return nil, fmt.Errorf("unexpected test download: %s", req.URL)
		}
		if encoded != "" {
			data, err := base64.StdEncoding.DecodeString(encoded)
			if err != nil {
				return nil, err
			}
			body = string(data)
		}
		return &http.Response{StatusCode: statusCode, Body: io.NopCloser(strings.NewReader(body)), ContentLength: int64(len(body))}, nil
	})}
	if err := mgr.InstallDialogue(t.Context(), InstallOptions{}); err == nil {
		t.Fatal("dialogue install accepted without basic ASR")
	}
	if err := mgr.beginMutation(true); err != nil {
		t.Fatal(err)
	}
	if err := mgr.installWithClient(t.Context(), InstallOptions{}, client); err != nil {
		t.Fatal(err)
	}
	if len(requests) != 3 || statusDialogueRequested(requests) {
		t.Fatalf("unexpected first-install requests: %v", requests)
	}
	if status := mgr.Status(); !status.Installed || status.DialogueInstalled || !mgr.SegmentsAvailable() || mgr.DiarizationAvailable() {
		t.Fatalf("unexpected status after first install: %+v", status)
	}
	manifest, err := os.ReadFile(filepath.Join(root, "manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	baseFiles := map[string]string{
		"bin/" + filepath.Base(mgr.speechFiles().offlineBinary()):    "offline",
		"bin/" + filepath.Base(mgr.speechFiles().vadOfflineBinary()): "#!/bin/sh\nexit 0\n",
		"lib/libonnxruntime.so":                        "library",
		"models/sensevoice-small-int8/model.int8.onnx": "sensevoice",
		"models/sensevoice-small-int8/tokens.txt":      "tokens",
		"models/silero_vad.onnx":                       "vad model",
		"manifest.json":                                string(manifest),
	}
	installDialogue := func() error {
		t.Helper()
		requests = nil
		if err := mgr.beginDialogueInstall(); err != nil {
			return err
		}
		err := mgr.installDialogue(t.Context(), InstallOptions{}, client)
		if len(requests) != 3 || !statusDialogueRequested(requests) {
			t.Fatalf("unexpected dialogue-install requests: %v", requests)
		}
		assertASRTestFiles(t, root, baseFiles)
		return err
	}
	if err := installDialogue(); err == nil || !strings.Contains(err.Error(), "download speaker embedding model") {
		t.Fatalf("optional install = %v, want embedding download failure", err)
	}
	if status := mgr.Status(); !status.Installed || status.Installing || status.Error != "" || status.DialogueInstalled || status.DialogueInstalling || status.DialogueInstallStep != "" || status.DialogueError == "" || !mgr.Available() {
		t.Fatalf("unexpected status after failed optional install: %+v", status)
	}
	if _, err := os.Stat(filepath.Join(root, dialogueInstallDir)); !os.IsNotExist(err) {
		t.Fatalf("failed download published incomplete dialogue resources: %v", err)
	}

	failEmbedding = false
	if err := installDialogue(); err != nil {
		t.Fatal(err)
	}
	if status := mgr.Status(); !status.DialogueInstalled || status.DialogueInstalling || status.DialogueError != "" || !mgr.DiarizationAvailable() {
		t.Fatalf("unexpected status after successful retry: %+v", status)
	}
	managed := filepath.Join(root, dialogueInstallDir)
	dialogueFiles := map[string]string{"bin/" + diarizerExecutableName(): "diarizer", "lib/libonnxruntime.so": "library", "segmentation.onnx": "segmentation", "embedding.onnx": "embedding model"}
	assertASRTestFiles(t, managed, dialogueFiles)
	if runtime.GOOS != "windows" {
		info, err := os.Stat(filepath.Join(managed, "bin", diarizerExecutableName()))
		if err != nil || info.Mode().Perm()&0o100 == 0 {
			t.Fatalf("diarizer is not executable: %v, %v", info, err)
		}
	}
	failEmbedding = true
	if err := installDialogue(); err == nil || !mgr.DiarizationAvailable() {
		t.Fatalf("failed upgrade displaced existing dialogue resources: %v", err)
	}
	assertASRTestFiles(t, managed, dialogueFiles)

	emptyVAD = true
	if err := mgr.beginMutation(true); err != nil {
		t.Fatal(err)
	}
	if err := mgr.installWithClient(t.Context(), InstallOptions{}, client); err == nil || !strings.Contains(err.Error(), "silero_vad.onnx must be a non-empty") {
		t.Fatalf("empty HTTP 200 VAD download should fail: %v", err)
	}
	assertASRTestFiles(t, root, baseFiles)
	assertASRTestFiles(t, managed, dialogueFiles)
	emptyVAD = false

	// 补齐会议转写时，不重新下载或替换独立的对话稿资源。
	if err := os.Remove(mgr.speechFiles().vadModelPath()); err != nil {
		t.Fatal(err)
	}
	if status := mgr.BaseStatus(); !status.Installed || status.MeetingTranscriptionInstalled || !status.DialogueInstalled {
		t.Fatalf("unexpected status with a missing VAD model: %+v", status)
	}
	requests = nil
	if err := mgr.beginMutation(true); err != nil {
		t.Fatal(err)
	}
	if err := mgr.installWithClient(t.Context(), InstallOptions{}, client); err != nil {
		t.Fatal(err)
	}
	if len(requests) != 3 || statusDialogueRequested(requests) {
		t.Fatalf("unexpected repair downloads: %v", requests)
	}
	if status := mgr.BaseStatus(); !status.MeetingTranscriptionInstalled || !status.DialogueInstalled || !mgr.SegmentsAvailable() {
		t.Fatalf("unexpected status after repair: %+v", status)
	}
	assertASRTestFiles(t, managed, dialogueFiles)
	if err := mgr.Uninstall(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(managed); !os.IsNotExist(err) {
		t.Errorf("uninstall left managed dialogue resources: %v", err)
	}
}

func statusDialogueRequested(requests []string) bool {
	for _, url := range requests {
		if url == defaultEmbeddingModelURL || url == defaultSegmentationArchiveURL {
			return true
		}
	}
	return false
}

func TestInstallLocalDiarization(t *testing.T) {
	for _, tc := range []struct {
		name, prefix string
		models       map[string]string
		oversized    bool
		wantErr      bool
	}{
		{name: "missing pair", wantErr: true},
		{name: "nested pair", prefix: "diarization", models: map[string]string{"segmentation.onnx": "local segmentation", "embedding.onnx": "local embedding"}},
		{name: "flat pair", models: map[string]string{"segmentation.onnx": "local segmentation", "embedding.onnx": "local embedding"}},
		{name: "partial pair", prefix: "diarization", models: map[string]string{"segmentation.onnx": "local segmentation"}, wantErr: true},
		{name: "empty model", models: map[string]string{"segmentation.onnx": "", "embedding.onnx": "local embedding"}, wantErr: true},
		{name: "oversized model", models: map[string]string{"segmentation.onnx": "local segmentation", "embedding.onnx": "local embedding"}, oversized: true, wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root, binDir, modelDir := t.TempDir(), t.TempDir(), t.TempDir()
			mgr := New(root, nil)
			binFiles := map[string]string{filepath.Base(mgr.speechFiles().offlineBinary()): "local offline", diarizerExecutableName(): "local diarizer"}
			baseModels := map[string]string{"model.int8.onnx": "local ASR", "tokens.txt": "local tokens"}
			writeASRTestFiles(t, binDir, binFiles)
			writeASRTestFiles(t, modelDir, baseModels)
			writeASRTestFiles(t, filepath.Join(modelDir, tc.prefix), tc.models)
			if tc.oversized {
				if err := os.Truncate(filepath.Join(modelDir, tc.prefix, "embedding.onnx"), diarizationMaxModelBytes+1); err != nil {
					t.Fatal(err)
				}
			}
			opts := InstallOptions{BinaryDir: binDir, ModelDir: modelDir}
			if err := mgr.Install(t.Context(), opts); err != nil || !mgr.Status().Installed || mgr.Status().DialogueInstalled {
				t.Fatalf("basic install read optional speaker resources: %+v, %v", mgr.Status(), err)
			}
			if err := mgr.InstallDialogue(t.Context(), opts); (err != nil) != tc.wantErr {
				t.Fatalf("InstallDialogue = %v, want error: %t", err, tc.wantErr)
			}
			if status := mgr.Status(); !status.Installed || status.DialogueInstalled == tc.wantErr {
				t.Fatalf("unexpected local install status: %+v", status)
			}
			if !tc.wantErr {
				assertASRTestFiles(t, filepath.Join(root, dialogueInstallDir), tc.models)
			}
		})
	}
}

func TestExtractSegmentationTarRejectsInvalidModel(t *testing.T) {
	regular := tar.Header{Name: "fixture/model.onnx", Typeflag: tar.TypeReg, Size: 1}
	for _, tc := range []struct {
		name    string
		headers []tar.Header
		want    string
	}{
		{"missing", []tar.Header{{Name: "fixture/LICENSE", Typeflag: tar.TypeReg, Size: 1}}, "missing model.onnx"},
		{"duplicate", []tar.Header{regular, {Name: "other/model.onnx", Typeflag: tar.TypeReg, Size: 1}}, "multiple model.onnx"},
		{"traversal", []tar.Header{{Name: "../model.onnx", Typeflag: tar.TypeReg, Size: 1}}, "relative path"},
		{"link", []tar.Header{{Name: "fixture/model.onnx", Typeflag: tar.TypeSymlink, Linkname: "other.onnx"}}, "regular model.onnx"},
		{"empty", []tar.Header{{Name: "fixture/model.onnx", Typeflag: tar.TypeReg}}, "segmentation model size"},
		{"oversized", []tar.Header{{Name: "fixture/model.onnx", Typeflag: tar.TypeReg, Size: diarizationMaxModelBytes + 1}}, "segmentation model size"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var archive bytes.Buffer
			w := tar.NewWriter(&archive)
			for _, header := range tc.headers {
				if err := w.WriteHeader(&header); err != nil {
					t.Fatal(err)
				}
				if header.Size == 1 {
					if _, err := w.Write([]byte{0}); err != nil {
						t.Fatal(err)
					}
				}
			}
			// For the oversized case, only the header is needed for rejection.
			if err := w.Close(); err != nil && tc.name != "oversized" {
				t.Fatal(err)
			}
			if err := extractSegmentationTar(&archive, filepath.Join(t.TempDir(), "segmentation.onnx")); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("extract = %v, want %q", err, tc.want)
			}
		})
	}
}

func TestDownloadDiarizationResourceSize(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		length     int64
		wantErr    bool
	}{
		{"stated size exceeds limit", "", 5, true},
		{"stream exceeds limit", "12345", -1, true},
		{"empty stream", "", -1, true},
		{"at limit", "1234", -1, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := &http.Client{Transport: asrInstallTransportFunc(func(*http.Request) (*http.Response, error) {
				return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(tc.body)), ContentLength: tc.length}, nil
			})}
			dst := filepath.Join(t.TempDir(), "resource.onnx")
			err := downloadFile(t.Context(), client, "https://example.test/resource.onnx", dst, 4)
			if (err != nil) != tc.wantErr {
				t.Fatalf("download = %v, want error: %t", err, tc.wantErr)
			}
			if !tc.wantErr {
				assertASRTestFiles(t, filepath.Dir(dst), map[string]string{filepath.Base(dst): tc.body})
			}
		})
	}
}
