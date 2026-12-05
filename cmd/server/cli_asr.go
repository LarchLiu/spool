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
	c := root.add("asr", "Install and manage local SenseVoice speech recognition", "Run locally as the service OS user while other instances using this data directory are stopped.\nInstall speech recognition with 'asr install' and optional speaker diarization with 'asr install-dialogue'.\nEnable with 'config set --asr=true' or pass --enable to 'asr install'.")
	status := c.add("status", "Inspect the local ASR installation and saved enablement", "")
	status.run = func(_ context.Context, s *workspace.Service) error { return writeASRStatus(out, s) }

	install := c.add("install", "Install basic speech recognition locally, then exit", "Installs the sherpa-onnx ASR runtime, SenseVoiceSmall INT8, and Silero VAD.\nUse --binary-dir and/or --model-dir to import local files offline.")
	baseOptions := addASRInstallFlags(install, "Absolute path to local model directory containing model.int8.onnx, tokens.txt, and optional silero_vad.onnx")
	install.flags.BoolVar(&baseOptions.RequireMeetingTranscription, "require-meeting-transcription", false, "Reject installation unless the Silero VAD model and its companion executable both work")
	enable := install.flags.Bool("enable", false, "Enable voice input after installation completes")
	install.run = func(ctx context.Context, s *workspace.Service) error {
		if err := s.InstallASR(ctx, *baseOptions); err != nil {
			return err
		}
		if *enable {
			if err := s.SetASREnabled(true); err != nil {
				return err
			}
		}
		return writeASRStatus(out, s)
	}

	dialogue := c.add("install-dialogue", "Install resources for meeting dialogue drafts, then exit", "Requires an existing basic ASR installation.\nUse --binary-dir and/or --model-dir to import the diarizer and its models offline.")
	dialogueOptions := addASRInstallFlags(dialogue, "Absolute path to local directory containing segmentation.onnx and embedding.onnx (optionally in a diarization/ subdirectory)")
	dialogue.run = func(ctx context.Context, s *workspace.Service) error {
		if err := s.InstallASRDialogue(ctx, *dialogueOptions); err != nil {
			return err
		}
		return writeASRStatus(out, s)
	}

	uninstall := c.add("uninstall", "Remove managed speech recognition and dialogue resources and disable voice input", "")
	uninstall.run = func(ctx context.Context, s *workspace.Service) error {
		if err := s.UninstallASR(ctx); err != nil {
			return err
		}
		return writeASRStatus(out, s)
	}
}

func addASRInstallFlags(c *command, modelHelp string) *asr.InstallOptions {
	var opts asr.InstallOptions
	c.flags.StringVar(&opts.BinaryDir, "binary-dir", "", "Absolute path to local sherpa-onnx binary directory (or root containing bin/ and lib/)")
	c.flags.StringVar(&opts.ModelDir, "model-dir", "", modelHelp)
	c.validate = func() error {
		if opts.BinaryDir != "" && !filepath.IsAbs(opts.BinaryDir) {
			return usage("--binary-dir must be an absolute path")
		}
		if opts.ModelDir != "" && !filepath.IsAbs(opts.ModelDir) {
			return usage("--model-dir must be an absolute path")
		}
		return nil
	}
	return &opts
}
