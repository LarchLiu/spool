package asr

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"time"
)

const (
	vadProbeTimeout = 15 * time.Second
	vadProbeTTL     = time.Minute
)

type vadProbe struct {
	assets  []dialogueAsset
	checked time.Time
	ok      bool
}

func validateVADFile(path string, info os.FileInfo, executable bool) error {
	if !info.Mode().IsRegular() || info.Size() == 0 {
		return fmt.Errorf("%s must be a non-empty regular file", filepath.Base(path))
	}
	if executable && runtime.GOOS != "windows" && info.Mode().Perm()&0o111 == 0 {
		return fmt.Errorf("%s is not executable", filepath.Base(path))
	}
	return nil
}

func validateStagedVAD(ctx context.Context, files speechFiles, opts InstallOptions) error {
	complete := true
	for i, path := range []string{files.vadOfflineBinary(), files.vadModelPath()} {
		info, err := os.Stat(path)
		optional := !opts.RequireMeetingTranscription && (i == 0 && opts.BinaryDir != "" || i == 1 && opts.ModelDir != "")
		if errors.Is(err, os.ErrNotExist) && optional {
			complete = false
			continue
		}
		if err != nil {
			return fmt.Errorf("meeting transcription requires %s: %w", filepath.Base(path), err)
		}
		if err := validateVADFile(path, info, i == 0); err != nil {
			return err
		}
	}
	if !complete {
		return nil
	}
	if _, err := files.vadAssets(); err != nil {
		return fmt.Errorf("invalid meeting transcription resources: %w", err)
	}
	return files.probeVAD(ctx)
}

func (files speechFiles) vadAssets() ([]dialogueAsset, error) {
	var assets []dialogueAsset
	for i, path := range []string{files.vadOfflineBinary(), files.vadModelPath(), files.modelPath(), files.tokensPath()} {
		info, change, err := dialogueFileInfo(path)
		if err != nil {
			return nil, err
		}
		if err := validateVADFile(path, info, i == 0); err != nil {
			return nil, err
		}
		assets = append(assets, dialogueAsset{path: path, info: info, change: change})
	}
	return assets, nil
}

func (files speechFiles) probeVAD(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, vadProbeTimeout)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return err
	}
	wav, err := os.CreateTemp("", "spool-asr-check-*.wav")
	if err != nil {
		return err
	}
	defer os.Remove(wav.Name())
	// 静音应能正常加载模型并退出，无需真实录音或转写结果。
	_, writeErr := wav.Write(EncodePCM16WAV(make([]int16, RequiredSampleRate), RequiredSampleRate))
	if err := errors.Join(writeErr, wav.Close()); err != nil {
		return err
	}
	cmd := files.sherpaCommand(ctx, wav.Name(), true, 1)
	cmd.WaitDelay = 2 * time.Second
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			err = ctx.Err()
		}
		return fmt.Errorf("could not load meeting transcription resources: %w", err)
	}
	return nil
}

func (m *Manager) vadResourcesInstalledLocked(files speechFiles) bool {
	assets, err := files.vadAssets()
	return err == nil && (!sameDialogueAssets(assets, m.vadProbe.assets) || m.vadProbe.ok)
}

// Validate existing resources only on explicit status checks, not capability broadcasts.
func (m *Manager) checkInstalledVAD(ctx context.Context, wait bool) {
	if !takeProbeSlot(ctx, m.vadProbeSlot, wait) {
		return
	}
	defer func() { <-m.vadProbeSlot }()
	m.mu.Lock()
	if ctx.Err() != nil || m.transcriber != nil || !m.installedOnDisk() || m.mutating {
		m.mu.Unlock()
		return
	}
	files := m.speechFiles()
	assets, err := files.vadAssets()
	if err != nil || (time.Since(m.vadProbe.checked) < vadProbeTTL && sameDialogueAssets(assets, m.vadProbe.assets)) {
		m.mu.Unlock()
		return
	}
	m.active++ // 发布、卸载必须等当前探测释放运行库。
	m.mu.Unlock()

	ok := files.probeVAD(ctx) == nil
	m.mu.Lock()
	defer m.mu.Unlock()
	defer m.finishInferenceLocked()
	if ctx.Err() != nil {
		return // A canceled caller does not make known files unusable.
	}
	if after, err := files.vadAssets(); err == nil && sameDialogueAssets(assets, after) {
		m.vadProbe = vadProbe{assets: assets, checked: time.Now(), ok: ok}
	}
}
