import { useState } from "react";
import type { PageProps } from "./settings-ui";
import { Card, Row, SettingsError, Toggle, knownMessage } from "./settings-ui";

export function ASRSettings({ data, run, t }: PageProps) {
  const asr = data.status.ASR;
  const [pending, setPending] = useState(false);
  if (!asr) return null;
  const enabled = !!data.settings.asr_enabled;
  const working = pending || asr.installing;
  const installBlocked = working || asr.dialogue_installing;
  const meetingTranscriptionNeedsRepair =
    asr.installed && asr.meeting_transcription_installed === false;
  const offlineOnly = asr.dialogue_online_install_available === false;
  const offlineASRHelp = offlineOnly
    ? t(
        "Online installation is unavailable on this host. Quit Desktop and use the separate Spool Server CLI with the same data directory: {command}. Include sherpa-onnx-vad-with-offline-asr (.exe on Windows) in the runtime and silero_vad.onnx in the model directory.",
        {
          command: 'spool-server --data-dir "…" asr install --require-meeting-transcription --binary-dir "…" --model-dir "…"',
        },
      )
    : undefined;
  const installASR = () => {
    setPending(true);
    void run({ kind: "install-asr" }).finally(() => setPending(false));
  };
  const dialogueNeedsInstall =
    asr.installed &&
    (!asr.dialogue_installed ||
      !!asr.dialogue_error ||
      asr.dialogue_long_installed === false);
  const showDialogueOfflineInstructions =
    dialogueNeedsInstall && offlineOnly && !asr.dialogue_installing;
  const dialogueState = asr.dialogue_installing
    ? asr.dialogue_install_step || "Installing dialogue resources…"
    : asr.dialogue_installed
      ? enabled
        ? "Ready"
        : "Installed"
      : "Not installed";
  const state = asr.installing
    ? asr.install_step || "Installing speech recognition…"
    : asr.storage_unavailable
      ? "Unavailable"
      : asr.installed
        ? enabled
          ? "Ready"
          : "Installed"
        : "Not installed";

  return (
    <Card title={t("Voice input")}>
      <Row
        title={asr.model || "SenseVoiceSmall"}
        help={
          <>
            {asr.runtime && asr.runtime_version
              ? `${asr.runtime} ${asr.runtime_version}`
              : asr.runtime || "sherpa-onnx"}
            {asr.directory ? (
              <>
                <br />
                {asr.directory}
              </>
            ) : null}
            {!asr.installed && offlineASRHelp && (
              <>
                <br />
                {offlineASRHelp}
              </>
            )}
          </>
        }
      >
        <span role="status">{knownMessage(state, t)}</span>
        {!asr.installed && !offlineOnly && (
          <button type="button" disabled={installBlocked} onClick={installASR}>
            {t("Install speech recognition")}
          </button>
        )}
        {asr.installed && (
          <button
            type="button"
            className="settings-destructive"
            disabled={working || asr.dialogue_installing}
            onClick={() => {
              setPending(true);
              void run({ kind: "uninstall-asr" }).finally(() =>
                setPending(false),
              );
            }}
          >
            {t("Uninstall")}
          </button>
        )}
      </Row>
      <SettingsError message={asr.error} t={t}>
        {asr.error
          ?.split("\n")
          .map((line) => knownMessage(line, t))
          .join("\n")}
      </SettingsError>
      <Row
        title={t("Enable voice input")}
        help={t(
          "Clients record voice messages and upload audio to Spool. Spool transcribes locally on this computer and sends the text directly to the agent.",
        )}
      >
        <Toggle
          label={t("Enable voice input")}
          value={enabled}
          disabled={working || !asr.installed}
          onChange={(value) => {
            setPending(true);
            void run({ kind: "set-asr", enabled: value }).finally(() =>
              setPending(false),
            );
          }}
        />
      </Row>
      {meetingTranscriptionNeedsRepair && (
        <Row
          title={t("Meeting transcription resources")}
          help={
            offlineASRHelp ??
            t(
              "The Silero VAD model or its companion program is missing or unusable. Reinstall speech recognition to restore meeting transcription without uninstalling first.",
            )
          }
        >
          {!offlineOnly && (
            <button
              type="button"
              disabled={installBlocked}
              onClick={installASR}
            >
              {t("Repair meeting transcription resources")}
            </button>
          )}
        </Row>
      )}
      <Row
        title={t("Meeting dialogue resources")}
        help={
          <>
            {t(
              "Optional speaker separation models for meeting dialogue drafts.",
            )}
            {showDialogueOfflineInstructions && (
              <>
                <br />
                {t(
                  "Online installation is unavailable on this host. Install or update dialogue resources offline using {command}.",
                  {
                    command: "spool-server asr install-dialogue --binary-dir … --model-dir …",
                  },
                )}
              </>
            )}
          </>
        }
      >
        <span role="status">{knownMessage(dialogueState, t)}</span>
        {dialogueNeedsInstall && !offlineOnly && (
          <button
            type="button"
            disabled={installBlocked}
            onClick={() => {
              setPending(true);
              void run({ kind: "install-asr-dialogue" }).finally(() =>
                setPending(false),
              );
            }}
          >
            {t(
              asr.dialogue_error
                ? "Retry dialogue resource installation"
                : asr.dialogue_installed
                  ? "Update dialogue resources"
                  : "Install dialogue resources",
            )}
          </button>
        )}
      </Row>
      <SettingsError message={asr.dialogue_error} t={t} />
      <Row
        title={t("Local installation only")}
        help={
          <>
            {t(
              "The speech recognition engine and model are downloaded to this computer and run locally on demand. Nothing is sent to a third-party cloud speech API.",
            )}
            <br />
            <br />
            <strong className="settings-license-title">
              {t("Component licenses")}
            </strong>
            <br />
            {t(
              "sherpa-onnx is licensed under Apache-2.0, Silero VAD under MIT, and SenseVoiceSmall under the FunASR Model Open Source License Agreement v1.1.",
            )}
            <br />
            <br />
            {t("View upstream projects and licenses:")}
            <br />
            <a
              href="https://github.com/k2-fsa/sherpa-onnx"
              target="_blank"
              rel="noopener noreferrer"
            >
              sherpa-onnx
            </a>
            {" · "}
            <a
              href="https://github.com/FunAudioLLM/SenseVoice"
              target="_blank"
              rel="noopener noreferrer"
            >
              SenseVoice
            </a>
            {" · "}
            <a
              href="https://github.com/snakers4/silero-vad"
              target="_blank"
              rel="noopener noreferrer"
            >
              Silero VAD
            </a>
          </>
        }
      />
    </Card>
  );
}
