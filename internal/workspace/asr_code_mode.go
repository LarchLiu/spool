package workspace

import (
	"context"
	"encoding/json"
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
}

func (a *App) asrCodeModeStatus(status asr.Status) asrCodeModeStatus {
	result := asrCodeModeStatus{
		Enabled: a.asr.Enabled(), Installed: status.Installed, Ready: a.asrAvailable(),
		Installing: status.Installing, InstallStep: status.InstallStep,
		MeetingTranscriptionInstalled: status.MeetingTranscriptionInstalled,
		RepairAvailable:               canRepairASR(status), StorageUnavailable: a.voiceStorageUnavailable,
	}
	if status.Error != "" {
		// Raw installer errors may contain local paths. See native Settings for
		// diagnostics; the conversation only needs to know the operation failed.
		result.RepairError = "ASR installation failed. See Desktop Settings for details."
	}
	return result
}

// Mirror the existing Settings repair action: only already-installed ASR with
// missing/unusable meeting transcription resources and online support.
func canRepairASR(status asr.Status) bool {
	return status.Installed && !status.MeetingTranscriptionInstalled &&
		!status.Installing && !status.DialogueInstalling && status.DialogueOnlineInstallAvailable
}

func (a *App) asrCodeModeCapabilities(grant agentMCPGrant) []codeModeCapability {
	if a.asr == nil || a.beginASRRepair == nil || grant.ctx == nil || a.authorizeDesktopCodeMode(grant.ctx, grant) != nil {
		return nil
	}
	schema := codeModeSchema(nil)
	return []codeModeCapability{
		{ID: "asr.status", Menu: "ASR / 语音识别", Summary: "Read local speech recognition status and meeting transcription repair progress. Desktop host owner only.",
			Access: "read", Signature: "{}", InputSchema: schema,
			Call: func(ctx context.Context, raw json.RawMessage) (any, error) {
				if err := decodeCodeModeArgs(raw, &struct{}{}); err != nil {
					return nil, err
				}
				if err := a.authorizeDesktopCodeMode(ctx, grant); err != nil {
					return nil, err
				}
				status, err := a.asr.MeetingTranscriptionStatus(ctx)
				if err != nil {
					return nil, err
				}
				if err := a.authorizeDesktopCodeMode(ctx, grant); err != nil {
					return nil, err
				}
				return a.asrCodeModeStatus(status), nil
			}},
		{ID: "asr.request_repair", Menu: "ASR / 语音识别", Summary: "Repair missing or broken meeting transcription resources by downloading and reinstalling the full local ASR runtime and SenseVoiceSmall and Silero VAD models, replacing existing voice input resources. Separate speaker diarization resources are not reinstalled. Requires native Desktop approval before starting in the background; call asr.status to check progress.",
			Access: "write", Signature: "{}", InputSchema: schema,
			Call: func(ctx context.Context, raw json.RawMessage) (any, error) {
				if err := decodeCodeModeArgs(raw, &struct{}{}); err != nil {
					return nil, err
				}
				return a.requestCodeModeASRRepair(ctx, grant)
			}},
	}
}

func (a *App) requestCodeModeASRRepair(ctx context.Context, grant agentMCPGrant) (any, error) {
	if err := a.authorizeDesktopCodeMode(ctx, grant); err != nil {
		return nil, err
	}
	if !a.agentMCP.writesAllowed(grant) {
		return nil, errDesktopCodeModeDenied
	}
	status, err := a.asr.MeetingTranscriptionStatus(ctx)
	if err != nil {
		return nil, err
	}
	if !canRepairASR(status) {
		return nil, errors.New("Meeting transcription repair is not available; check asr.status")
	}
	if err := a.confirmDesktopChange(ctx, grant, DesktopCodeModeChange{RepairMeetingTranscription: true}, func(ctx context.Context, commit desktopCodeModeCommit) error {
		return a.beginASRRepair(ctx, a, grant.identity, commit)
	}); err != nil {
		return nil, err
	}
	return map[string]any{"accepted": true, "status": a.asrCodeModeStatus(a.asr.BaseStatus())}, nil
}

func (s *Service) beginCodeModeASRRepair(ctx context.Context, app *App, identity authIdentity, commit desktopCodeModeCommit) error {
	// Stop/Restart holds s.mu while waiting for MCP workers. Do not wait for it
	// here, and never start a repair for a replaced or stopped application.
	if !s.mu.TryLock() {
		return errors.New("Local service is busy; check asr.status and try again")
	}
	defer s.mu.Unlock()
	if s.closed || s.app != app || s.updating {
		return errors.New("Local service is not available")
	}
	tx, err := s.Store.db.BeginTx(ctx, nil)
	if err != nil {
		return errDesktopCodeModeDenied
	}
	defer tx.Rollback()
	if err := authorizeDesktopCodeModeWrite(ctx, tx, identity); err != nil {
		return err
	}
	if !canRepairASR(s.asr.BaseStatus()) {
		return errors.New("Meeting transcription repair is no longer available; check asr.status")
	}
	return s.beginASRInstallLocked(asr.InstallOptions{RequireMeetingTranscription: true}, func(lifetime context.Context, opts asr.InstallOptions, done func()) error {
		return s.asr.BeginInstallGuarded(lifetime, opts, done, commit)
	})
}
