package asr

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestDialogueOnlineInstallCapability(t *testing.T) {
	for _, tc := range []struct {
		os, arch string
		online   bool
	}{
		{"linux", "amd64", true}, {"linux", "arm64", true},
		{"darwin", "amd64", true}, {"darwin", "arm64", true},
		{"windows", "amd64", true}, {"windows", "arm64", false},
		{"linux", "386", false},
	} {
		url, err := defaultRuntimeArchiveURL(tc.os, tc.arch)
		if (err == nil && url != "") != tc.online || (!tc.online && (err == nil || !strings.Contains(err.Error(), "--binary-dir"))) {
			t.Errorf("runtime %s/%s: %q, %v", tc.os, tc.arch, url, err)
		}
	}
	mgr := New(t.TempDir(), nil)
	_, wantErr := defaultRuntimeArchiveURL(runtime.GOOS, runtime.GOARCH)
	status := mgr.BaseStatus()
	data, err := json.Marshal(status)
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]any
	if err := json.Unmarshal(data, &fields); err != nil {
		t.Fatal(err)
	}
	if got, want := fields["dialogue_online_install_available"], wantErr == nil; got != want {
		t.Fatalf("online capability = %v, want %v", got, want)
	}
	if got := mgr.checkDialogueInstallOptions(InstallOptions{}); (got == nil) != (wantErr == nil) {
		t.Fatalf("online install acceptance mismatch: %v", got)
	}
	if err := mgr.checkDialogueInstallOptions(InstallOptions{BinaryDir: "offline"}); err != nil {
		t.Fatalf("offline import must not require downloads: %v", err)
	}
	data, err = json.Marshal(Status{})
	if err != nil || !strings.Contains(string(data), `"dialogue_online_install_available":false`) {
		t.Fatalf("false capability must not be omitted: %s, %v", data, err)
	}
}

func TestSpeakerEmbeddingRealProbeAndAcousticFingerprint(t *testing.T) {
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		t.Skip("test fixture uses a Darwin/Linux C compiler")
	}
	cc, err := exec.LookPath("cc")
	if err != nil {
		t.Skip("cc is required for the native loader fixture")
	}
	helper := buildEmbeddingHelper(t)
	mgr := New(t.TempDir(), nil)
	writeASRTestFiles(t, mgr.root, map[string]string{
		"bin/" + filepath.Base(mgr.speechFiles().offlineBinary()): "offline",
		"models/sensevoice-small-int8/model.int8.onnx":            "asr",
		"models/sensevoice-small-int8/tokens.txt":                 "tokens",
	})
	root := filepath.Join(mgr.root, dialogueInstallDir)
	writeASRTestFiles(t, root, map[string]string{
		"bin/" + diarizerExecutableName(): "diarizer",
		"segmentation.onnx":               "segmentation",
		"embedding.onnx":                  "embedding",
	})
	libDir := filepath.Join(root, "lib")
	if err := os.Mkdir(libDir, 0o700); err != nil {
		t.Fatal(err)
	}
	lib := filepath.Join(libDir, speakerEmbeddingLibraryName())
	fixture := t.TempDir()
	build := func(path, source string, extra ...string) {
		t.Helper()
		c := filepath.Join(fixture, "fixture.c")
		if err := os.WriteFile(c, []byte(source), 0o600); err != nil {
			t.Fatal(err)
		}
		args := []string{"-shared", "-fPIC", "-o", path, c}
		cmd := exec.CommandContext(t.Context(), cc, append(args, extra...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("compile fixture: %v (%s)", err, out)
		}
	}
	assertCapability := func(want bool) {
		t.Helper()
		short, long := mgr.DialogueCapabilities()
		if !short || long != want || mgr.Status().DialogueLongInstalled != want {
			t.Fatalf("got short=%t long=%t settings=%t; want short=true long=%t", short, long, mgr.Status().DialogueLongInstalled, want)
		}
	}
	mgr.SetEnabled(true)
	mgr.embeddingHelper = filepath.Join(fixture, "missing-helper")
	build(lib, `int unrelated(void) { return 1; }`)
	assertCapability(false)
	mgr.embeddingHelper = helper
	assertCapability(false) // loadable, but none of the required symbols

	depName, link := "libspool_fixture.so", []string{"-Wl,-rpath,$ORIGIN"}
	if runtime.GOOS == "darwin" {
		depName, link = "libspool_fixture.dylib", []string{"-Wl,-rpath,@loader_path"}
	}
	dep := filepath.Join(fixture, depName)
	var depFlags []string
	if runtime.GOOS == "darwin" {
		depFlags = []string{"-install_name", "@rpath/" + depName}
	} else {
		depFlags = []string{"-Wl,-soname," + depName}
	}
	build(dep, `int fixture_dimension(void) { return 2; }`, depFlags...)
	build(lib, fixtureEmbeddingAPI, append(link, dep)...)
	assertCapability(false) // required dynamic dependency not installed
	installedDep := filepath.Join(libDir, depName)
	if err := copyFile(dep, installedDep, 0o755); err != nil {
		t.Fatal(err)
	}
	assertCapability(true) // adding the dependency invalidates the failed probe

	// A busy native probe must not block settings or turn an already-validated
	// installation into an apparent downgrade.
	mgr.probeSlot <- struct{}{}
	statusResult := make(chan Status, 1)
	go func() { statusResult <- mgr.Status() }()
	select {
	case status := <-statusResult:
		<-mgr.probeSlot
		if !status.DialogueInstalled || !status.DialogueLongInstalled {
			t.Fatalf("busy probe discarded current embedding capability: %+v", status)
		}
	case <-time.After(time.Second):
		<-mgr.probeSlot
		<-statusResult
		t.Fatal("ordinary status waited for the embedding probe")
	}

	mgr.SetEnabled(false)
	if mgr.SpeakerEmbeddingsAvailable() || !mgr.Status().DialogueLongInstalled {
		t.Fatal("the settings installation status must be independent of enablement")
	}
	mgr.SetEnabled(true)
	fingerprint, err := mgr.DialogueAcousticFingerprint(t.Context())
	if err != nil || len(fingerprint) != 64 {
		t.Fatalf("initial fingerprint: %q, %v", fingerprint, err)
	}
	mgr2 := New(mgr.root, nil)
	mgr2.embeddingHelper = helper
	mgr2.SetEnabled(true)
	if got, err := mgr2.DialogueAcousticFingerprint(t.Context()); got != fingerprint || err != nil {
		t.Fatalf("fingerprint after restart = %q, %v", got, err)
	}
	file := filepath.Join(root, "embedding.onnx")
	info, err := os.Stat(file)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte("different"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(file, info.ModTime(), info.ModTime()); err != nil {
		t.Fatal(err)
	}
	if got, err := mgr.DialogueAcousticFingerprint(t.Context()); got == fingerprint || err != nil {
		t.Fatalf("same-size model rewrite with original mtime did not change fingerprint: %q, %v", got, err)
	}
	wav := filepath.Join(fixture, "test.wav")
	if err := os.WriteFile(wav, EncodePCM16WAV(make([]int16, RequiredSampleRate), RequiredSampleRate), 0o600); err != nil {
		t.Fatal(err)
	}
	vectors, err := mgr.SpeakerEmbeddings(t.Context(), []string{wav, wav})
	if err != nil || len(vectors) != 2 || len(vectors[0]) != 2 || vectors[0][0] != 0.6 || vectors[1][1] != 0.8 {
		t.Fatalf("real helper batch returned %v, %v", vectors, err)
	}
	if err := os.Remove(installedDep); err != nil {
		t.Fatal(err)
	}
	assertCapability(false)
	if _, err := mgr.SpeakerEmbeddings(t.Context(), []string{wav}); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("inference did not share probe result: %v", err)
	}
}

const fixtureEmbeddingAPI = `
#include <stdint.h>
extern int fixture_dimension(void);
uintptr_t SherpaOnnxCreateSpeakerEmbeddingExtractor(void *config) { return config != 0; }
void SherpaOnnxDestroySpeakerEmbeddingExtractor(uintptr_t p) {}
int32_t SherpaOnnxSpeakerEmbeddingExtractorDim(uintptr_t p) { return fixture_dimension(); }
uintptr_t SherpaOnnxSpeakerEmbeddingExtractorCreateStream(uintptr_t p) { return p; }
void SherpaOnnxDestroyOnlineStream(uintptr_t p) {}
void SherpaOnnxOnlineStreamAcceptWaveform(uintptr_t p, int32_t rate, float *samples, int32_t n) {}
void SherpaOnnxOnlineStreamInputFinished(uintptr_t p) {}
int32_t SherpaOnnxSpeakerEmbeddingExtractorIsReady(uintptr_t p, uintptr_t stream) { return stream != 0; }
float *SherpaOnnxSpeakerEmbeddingExtractorComputeEmbedding(uintptr_t p, uintptr_t stream) {
  static float result[] = { 3.f, 4.f };
  return result;
}
void SherpaOnnxSpeakerEmbeddingExtractorDestroyEmbedding(float *embedding) {}
`
