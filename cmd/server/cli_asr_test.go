package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"spool/internal/workspace"
)

func TestCLIASRInstallConfigAndUninstall(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell script helper test is POSIX-only")
	}
	root := t.TempDir()
	srcBin := t.TempDir()
	srcModel := t.TempDir()
	if err := os.WriteFile(filepath.Join(srcBin, "sherpa-onnx-offline"), []byte("#!/bin/sh\necho '{}'\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcModel, "model.int8.onnx"), []byte("model"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcModel, "tokens.txt"), []byte("0 <blk>\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	// Enabling before install fails.
	if _, err := invoke(t, root, "config", "set", "--asr=true"); err == nil {
		t.Fatal("expected config set --asr=true to fail before install")
	}

	// Offline install + enable.
	out := cliOK(t, root, "asr", "install", "--binary-dir", srcBin, "--model-dir", srcModel, "--enable")
	var st localASR
	if err := json.Unmarshal([]byte(out), &st); err != nil {
		t.Fatalf("decode asr install output: %v\n%s", err, out)
	}
	if !st.Installed || !st.Enabled || st.DialogueInstalled {
		t.Fatalf("expected only basic ASR installed & enabled, got %+v", st)
	}

	// The optional installer accepts a model directory without SenseVoice files.
	dialogueModels := t.TempDir()
	if err := os.WriteFile(filepath.Join(srcBin, "sherpa-onnx-offline-speaker-diarization"), []byte("diarizer"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := invoke(t, root, "asr", "install-dialogue", "--binary-dir", srcBin, "--model-dir", dialogueModels); err == nil {
		t.Fatal("expected incomplete optional install to fail")
	}
	for _, model := range []string{"segmentation.onnx", "embedding.onnx"} {
		if err := os.WriteFile(filepath.Join(dialogueModels, model), []byte("model"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	dOut := cliOK(t, root, "asr", "install-dialogue", "--binary-dir", srcBin, "--model-dir", dialogueModels)
	if err := json.Unmarshal([]byte(dOut), &st); err != nil {
		t.Fatal(err)
	}
	if !st.Installed || !st.Enabled || !st.DialogueInstalled || st.DialogueLongInstalled {
		t.Fatalf("expected basic ASR and short dialogue resources after retry, got %+v", st)
	}
	var capabilities struct {
		DialogueOnlineInstallAvailable *bool `json:"dialogue_online_install_available"`
	}
	if err := json.Unmarshal([]byte(dOut), &capabilities); err != nil || capabilities.DialogueOnlineInstallAvailable == nil {
		t.Fatalf("expected explicit online dialogue installer capability, got %s (%v)", dOut, err)
	}

	// Config set --asr=false persists.
	cfgOut := cliOK(t, root, "config", "set", "--asr=false")
	var cfg workspace.Settings
	if err := json.Unmarshal([]byte(cfgOut), &cfg); err != nil {
		t.Fatal(err)
	}
	if cfg.ASREnabled {
		t.Fatal("expected ASREnabled=false after config set")
	}

	// Uninstall cleans up.
	uOut := cliOK(t, root, "asr", "uninstall")
	var uSt localASR
	if err := json.Unmarshal([]byte(uOut), &uSt); err != nil {
		t.Fatal(err)
	}
	if uSt.Installed || uSt.Enabled || uSt.DialogueInstalled {
		t.Fatalf("expected uninstalled & disabled, got %+v", uSt)
	}
}
