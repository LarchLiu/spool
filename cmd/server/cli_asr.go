package main

import (
	"context"
	"io"
	"path/filepath"

	"spool/internal/asr"
	"spool/internal/workspace"
)

type localASR struct {
	asr.Status
	Enabled bool `json:"enabled"`
}

func writeASRStatus(out io.Writer, s *workspace.Service) error {
	settings, err := s.Store.Settings()
	if err != nil {
		return err
	}
	return writeJSON(out, localASR{Status: s.ASRStatus(), Enabled: settings.ASREnabled})
}

func addASR(root *command, out io.Writer) {
	c := root.add("asr", "Install and manage local SenseVoice speech recognition", "Run locally as the service OS user while other instances using this data directory are stopped.\nDownloads the sherpa-onnx runtime, SenseVoiceSmall INT8 model, and Silero VAD model under <data-dir>/asr/.\nEnable with 'config set --asr=true' or pass --enable to 'asr install'.")
	status := c.add("status", "Inspect the local ASR installation and saved enablement", "")
	status.run = func(_ context.Context, s *workspace.Service) error { return writeASRStatus(out, s) }

	install := c.add("install", "Install sherpa-onnx and SenseVoiceSmall INT8 locally, then exit", "Downloads prebuilt sherpa-onnx binaries and SenseVoiceSmall INT8 + Silero VAD models by default.\nUse --binary-dir and/or --model-dir to import local files offline.")
	binaryDir := install.flags.String("binary-dir", "", "Absolute path to local sherpa-onnx binary directory (or root containing bin/ and lib/)")
	modelDir := install.flags.String("model-dir", "", "Absolute path to local model directory containing model.int8.onnx, tokens.txt, and optional silero_vad.onnx")
	enable := install.flags.Bool("enable", false, "Enable voice input after installation completes")
	install.validate = func() error {
		if *binaryDir != "" && !filepath.IsAbs(*binaryDir) {
			return usage("--binary-dir must be an absolute path")
		}
		if *modelDir != "" && !filepath.IsAbs(*modelDir) {
			return usage("--model-dir must be an absolute path")
		}
		return nil
	}
	install.run = func(ctx context.Context, s *workspace.Service) error {
		if err := s.InstallASR(ctx, asr.InstallOptions{BinaryDir: *binaryDir, ModelDir: *modelDir}); err != nil {
			return err
		}
		if *enable {
			if err := s.SetASREnabled(true); err != nil {
				return err
			}
		}
		return writeASRStatus(out, s)
	}

	uninstall := c.add("uninstall", "Remove local ASR runtime and models and disable voice input", "")
	uninstall.run = func(ctx context.Context, s *workspace.Service) error {
		if err := s.UninstallASR(ctx); err != nil {
			return err
		}
		return writeASRStatus(out, s)
	}
}
