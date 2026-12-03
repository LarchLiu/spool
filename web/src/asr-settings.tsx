import { useState } from "react";
import type { PageProps } from "./settings-ui";
import { Card, Row, SettingsError, Toggle, knownMessage } from "./settings-ui";

export function ASRSettings({ data, run, t }: PageProps) {
  const asr = data.status.ASR;
  const [pending, setPending] = useState(false);
  if (!asr) return null;
  const enabled = !!data.settings.asr_enabled;
  const working = pending || asr.installing;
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
          </>
        }
      >
        <span role="status">{knownMessage(state, t)}</span>
        {!asr.installed ? (
          <button
            type="button"
            disabled={working}
            onClick={() => {
              setPending(true);
              void run({ kind: "install-asr" }).finally(() => setPending(false));
            }}
          >
            {t("Install speech recognition")}
          </button>
        ) : (
          <button
            type="button"
            className="settings-destructive"
            disabled={working}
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
