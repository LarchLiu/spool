package workspace

import (
	"context"
	"errors"

	"spool/internal/asr"
)

type asrCodeModeStatus struct {
	Enabled                       bool   `json:"enabled"`
	Installed                     bool   `json:"installed"`
	Ready                         bool   `json:"ready"`
	Installing                    bool   `json:"installing"`
	InstallStep                   string `json:"install_step,omitempty"`
	MeetingTranscriptionInstalled bool   `json:"meeting_transcription_installed"`
	RepairAvailable               bool   `json:"repair_available"`
	StorageUnavailable            bool   `json:"storage_unavailable"`
	RepairError                   string `json:"repair_error,omitempty"`
	OnlineInstallAvailable        bool   `json:"online_install_available"`
	DialogueInstalled             bool   `json:"dialogue_installed"`
	DialogueLongInstalled         bool   `json:"dialogue_long_installed"`
	DialogueInstalling            bool   `json:"dialogue_installing"`
	DialogueInstallStep           string `json:"dialogue_install_step,omitempty"`
	DialogueError                 string `json:"dialogue_error,omitempty"`
}

func (a *App) asrCodeModeStatus(status asr.Status) asrCodeModeStatus {
	result := asrCodeModeStatus{
		Enabled: a.asr.Enabled(), Installed: status.Installed, Ready: a.asrAvailable(),
		Installing: status.Installing, InstallStep: status.InstallStep,
		MeetingTranscriptionInstalled: status.MeetingTranscriptionInstalled,
		RepairAvailable:               canRepairASR(status), StorageUnavailable: a.voiceStorageUnavailable,
		OnlineInstallAvailable: status.DialogueOnlineInstallAvailable,
		DialogueInstalled:      status.DialogueInstalled, DialogueLongInstalled: status.DialogueLongInstalled,
		DialogueInstalling: status.DialogueInstalling, DialogueInstallStep: status.DialogueInstallStep,
	}
	if status.Error != "" {
		// Raw installer errors may contain local paths. See native Settings for
		// diagnostics; the conversation only needs to know the operation failed.
		result.RepairError = "ASR installation failed. See Desktop Settings for details."
	}
	if status.DialogueError != "" {
		result.DialogueError = "ASR dialogue installation failed. See host settings for details."
	}
	return result
}

// Mirror the existing Settings repair action: only already-installed ASR with
// missing/unusable meeting transcription resources and online support.
func canRepairASR(status asr.Status) bool {
	return status.Installed && !status.MeetingTranscriptionInstalled &&
		!status.Installing && !status.DialogueInstalling && status.DialogueOnlineInstallAvailable
}

// Host settings use the same administrator gate and chat approval as network
// and update management, independent of the client's login transport.
func (a *App) adminASRStatus(ctx context.Context) (asrCodeModeStatus, error) {
	if a.asr == nil {
		return asrCodeModeStatus{}, errors.New("Speech recognition is unavailable on this host")
	}
	status, err := a.asr.MeetingTranscriptionStatus(ctx)
	if err != nil {
		return asrCodeModeStatus{}, errors.New("Could not read host speech recognition status")
	}
	return a.asrCodeModeStatus(status), nil
}

func (s *Service) installAdminASR(ctx context.Context, kind string) error {
	s.mu.Lock()
	if s.closed || s.updating || s.asr == nil {
		s.mu.Unlock()
		return errors.New("Host speech recognition is unavailable")
	}
	status := s.asr.BaseStatus()
	if kind == "asr.request_repair" && !canRepairASR(status) {
		s.mu.Unlock()
		return errors.New("Meeting transcription repair is not available; check admin.settings.asr.status")
	}
	done := make(chan struct{})
	var err error
	if kind == "asr.install_dialogue" {
		err = checkAdminExecution(ctx)
		if err == nil {
			err = s.asr.BeginInstallDialogue(ctx, asr.InstallOptions{}, func() { close(done) })
		}
	} else {
		err = s.asr.BeginInstallGuarded(ctx, asr.InstallOptions{RequireMeetingTranscription: true}, func() { close(done) }, func(reserve func() error) error {
			if err := checkAdminExecution(ctx); err != nil {
				return err
			}
			return reserve()
		})
	}
	s.mu.Unlock()
	if err != nil {
		return err
	}
	// This operation owns the install lifetime and waits for its worker to stop,
	// including when shutdown or administrator revocation cancels the download.
	<-done
	if err := checkAdminExecution(ctx); err != nil {
		return err
	}
	status, err = s.asr.MeetingTranscriptionStatus(ctx)
	if err != nil {
		return err
	}
	if kind == "asr.install_dialogue" {
		if status.DialogueError != "" || !status.DialogueInstalled {
			return errors.New("ASR installation failed; see host settings for details")
		}
	} else if status.Error != "" || !status.MeetingTranscriptionInstalled {
		return errors.New("ASR installation failed; see host settings for details")
	}
	return nil
}
