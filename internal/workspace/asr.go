package workspace

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"spool/internal/asr"
	chatmodel "spool/internal/model"
)

type ASRCapability struct {
	Enabled           bool `json:"enabled"`
	Installed         bool `json:"installed"`
	Ready             bool `json:"ready"`
	DialogueInstalled bool `json:"dialogue_installed"`
	DialogueReady     bool `json:"dialogue_ready"`
	MaxDurationMs     int  `json:"max_duration_ms"`
	MaxBytes          int  `json:"max_bytes"`
}

func (a *App) asrCapability() ASRCapability {
	cap := ASRCapability{
		MaxDurationMs: chatmodel.MaxVoiceDurationMs,
		MaxBytes:      chatmodel.MaxVoiceBytes,
	}
	if a.asr == nil {
		return cap
	}
	status := a.asr.BaseStatus()
	cap.Enabled = a.asr.Enabled()
	cap.Installed = status.Installed
	cap.Ready = a.asrAvailable()
	cap.DialogueInstalled = status.DialogueInstalled
	cap.DialogueReady = a.asr.DiarizationAvailable()
	return cap
}

func (a *App) asrAvailable() bool {
	return !a.voiceStorageUnavailable && a.asr != nil && a.asr.Available()
}

func (a *App) asrStatusResponse(w http.ResponseWriter, _ *http.Request) {
	apiJSON(w, http.StatusOK, a.asrCapability())
}

// Local host management operations, analogous to voxl in remote_desktop.go.
// Never exposed as remote HTTP endpoints.
func (s *Service) ASRStatus() asr.Status {
	status := s.localASRStatus()
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.withVoiceStorageStatusLocked(status)
}

func (s *Service) localASRStatus() asr.Status {
	// A cold capability check may launch the helper. Do not hold the service
	// lock while waiting for it, so stop and settings operations can proceed.
	if s.asr != nil {
		return s.asr.Status()
	}
	return asr.Status{}
}

func (s *Service) withVoiceStorageStatusLocked(status asr.Status) asr.Status {
	if s.voiceStorageErr != nil {
		status.StorageUnavailable = true
		warning := fmt.Errorf("Voice input is unavailable: could not clean up voice storage: %w", s.voiceStorageErr)
		if status.Error != "" {
			warning = errors.Join(errors.New(status.Error), warning)
		}
		status.Error = warning.Error()
	}
	return status
}

func (s *Service) InstallASR(ctx context.Context, opts asr.InstallOptions) error {
	return s.installASR(ctx, opts, s.asr.Install)
}

func (s *Service) InstallASRDialogue(ctx context.Context, opts asr.InstallOptions) error {
	return s.installASR(ctx, opts, s.asr.InstallDialogue)
}

func (s *Service) installASR(ctx context.Context, opts asr.InstallOptions, install func(context.Context, asr.InstallOptions) error) error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return fmt.Errorf("service is closed")
	}
	s.workers.Add(1)
	s.mu.Unlock()
	defer s.workers.Done()
	installCtx, cancel := context.WithCancel(s.ctx)
	defer cancel()
	stop := context.AfterFunc(ctx, cancel)
	defer stop()
	return install(installCtx, opts)
}

func (s *Service) BeginASRInstall(opts asr.InstallOptions) error {
	return s.beginASRInstall(opts, s.asr.BeginInstall)
}

func (s *Service) BeginASRDialogueInstall(opts asr.InstallOptions) error {
	return s.beginASRInstall(opts, s.asr.BeginInstallDialogue)
}

func (s *Service) beginASRInstall(opts asr.InstallOptions, begin func(context.Context, asr.InstallOptions, func()) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.beginASRInstallLocked(opts, begin)
}

func (s *Service) beginASRInstallLocked(opts asr.InstallOptions, begin func(context.Context, asr.InstallOptions, func()) error) error {
	if s.closed {
		return fmt.Errorf("service is closed")
	}
	s.workers.Add(1)
	if err := begin(s.ctx, opts, s.workers.Done); err != nil {
		s.workers.Done()
		return err
	}
	return nil
}

func (s *Service) UninstallASR(ctx context.Context) error {
	return s.uninstallASR(ctx, nil)
}

func (s *Service) uninstallASR(ctx context.Context, check func() error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return fmt.Errorf("service is closed")
	}
	if check != nil {
		if err := check(); err != nil {
			return err
		}
	}
	settings, err := s.Store.Settings()
	if err != nil {
		return err
	}
	if err = s.asr.Uninstall(ctx); err != nil {
		return err
	}
	// Stop advertising ASR even if writing the updated setting fails.
	s.asr.SetEnabled(false)
	if settings.ASREnabled {
		settings.ASREnabled = false
		if err = s.Store.SaveSettings(settings); err != nil {
			return err
		}
	}
	s.activeSettings.ASREnabled = false
	if s.app != nil {
		s.app.configMu.Lock()
		s.app.settings.ASREnabled = false
		s.app.configMu.Unlock()
	}
	s.Store.changes.publish(changeASR)
	return nil
}

func (s *Service) SetASREnabled(enabled bool) error {
	return s.setASREnabled(enabled, nil)
}

func (s *Service) setASREnabled(enabled bool, check func() error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return fmt.Errorf("service is closed")
	}
	if check != nil {
		if err := check(); err != nil {
			return err
		}
	}
	if enabled && !s.asr.BaseStatus().Installed {
		return fmt.Errorf("Install ASR locally before enabling voice input.")
	}
	settings, err := s.Store.Settings()
	if err != nil {
		return err
	}
	settings.ASREnabled = enabled
	if err = s.Store.SaveSettings(settings); err != nil {
		return err
	}
	s.asr.SetEnabled(enabled)
	s.activeSettings.ASREnabled = enabled
	if s.app != nil {
		s.app.configMu.Lock()
		s.app.settings.ASREnabled = enabled
		s.app.configMu.Unlock()
	}
	s.Store.changes.publish(changeASR)
	return nil
}
