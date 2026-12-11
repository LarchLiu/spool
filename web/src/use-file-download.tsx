import { useEffect, useRef, useState } from "react";
import { LoaderCircle, X } from "lucide-react";
import type { Translator } from "./i18n";
import {
  cancelDesktopDownload,
  desktopDownloadRequest,
  isDesktopChat,
  subscribeDesktopDownload,
} from "./runtime";
import {
  fetchDownload,
  saveBrowserDownload,
  saveFilePicker,
  startNativeDownload,
} from "./file-download";

export type DownloadNotice = {
  state:
    | "downloading"
    | "cancelling"
    | "saved"
    | "handed-off"
    | "failed"
    | "cancelled";
  name: string;
  path?: string;
  error?: string;
  received?: number;
  total?: number;
  canCancel?: boolean;
};

type PendingDownload = {
  id?: string;
  url: string;
  name: string;
  native: boolean;
  launched: boolean;
  cancelling: boolean;
  stopCancel?: () => void;
  controller: AbortController;
};

export function useFileDownload() {
  const [notice, setNotice] = useState<DownloadNotice | null>(null);
  const pending = useRef<PendingDownload | null>(null);
  const mounted = useRef(true);
  useEffect(() => {
    mounted.current = true;
    const off = subscribeDesktopDownload((result) => {
      const current = pending.current;
      if (
        !current ||
        !current.native ||
        (current.id ? result.id !== current.id : result.url !== current.url)
      )
        return;
      const active =
        result.state === "downloading" || result.state === "cancelling";
      setNotice({
        ...result,
        name: current.name,
        canCancel: active && !!current.id,
        state: active && current.cancelling ? "cancelling" : result.state,
      });
      if (!active) {
        current.stopCancel?.();
        pending.current = null;
      }
    });
    return () => {
      mounted.current = false;
      off();
      const current = pending.current;
      pending.current = null;
      if (current) {
        current.controller.abort();
        current.stopCancel?.();
        if (current.native && current.launched && current.id)
          cancelDesktopDownload(current.id);
      }
    };
  }, []);

  async function download(url: string, name: string, t: Translator) {
    if (pending.current) return;
    const native = isDesktopChat();
    const request = desktopDownloadRequest(new URL(url, location.href).href);
    const current: PendingDownload = {
      ...request,
      name,
      native,
      launched: false,
      cancelling: false,
      controller: new AbortController(),
    };
    pending.current = current;
    setNotice({ state: "downloading", name, canCancel: true });
    const { signal } = current.controller;
    const accepted = () => mounted.current && pending.current === current;
    try {
      if (native) {
        // 校验 HTTP 错误，不缓冲文件，也不改变系统的流式保存。
        await fetchDownload(current.url, t, signal, "HEAD");
        signal.throwIfAborted();
        if (!accepted()) return;
        current.launched = true;
        startNativeDownload(current.url, name);
        if (accepted())
          setNotice(
            (previous) => previous && { ...previous, canCancel: !!current.id },
          );
      } else {
        const result = await saveBrowserDownload(
          current.url,
          name,
          t,
          signal,
          saveFilePicker()?.({ suggestedName: name }),
          (progress) => {
            if (accepted() && !signal.aborted)
              setNotice({
                state: "downloading",
                name,
                canCancel: true,
                ...progress,
              });
          },
        );
        if (accepted()) setNotice({ ...result, name, canCancel: false });
      }
    } catch (error) {
      if (accepted()) {
        const cancelled =
          signal.aborted ||
          (error instanceof DOMException && error.name === "AbortError");
        setNotice({
          state: cancelled ? "cancelled" : "failed",
          name,
          error:
            !cancelled && error instanceof Error ? error.message : undefined,
        });
        current.stopCancel?.();
        pending.current = null;
      }
    } finally {
      if ((!native || !current.launched) && pending.current === current)
        pending.current = null;
    }
  }

  function cancel() {
    const current = pending.current;
    if (!current || (current.native && current.launched && !current.id)) return;
    current.cancelling = true;
    setNotice((previous) => previous && { ...previous, state: "cancelling" });
    if (current.native && current.launched && current.id) {
      current.stopCancel?.();
      current.stopCancel = cancelDesktopDownload(current.id);
    } else {
      current.controller.abort();
    }
  }

  return {
    download,
    cancel,
    downloading:
      notice?.state === "downloading" || notice?.state === "cancelling",
    notice,
    dismiss: () => setNotice(null),
  };
}

export function formatDownloadBytes(bytes: number): string {
  const units = ["B", "KiB", "MiB", "GiB", "TiB"];
  let value = bytes,
    unit = 0;
  while (value >= 1024 && unit < units.length - 1) {
    value /= 1024;
    unit++;
  }
  return `${Number(value.toFixed(unit ? 1 : 0))} ${units[unit]}`;
}

export function FileDownloadStatus({
  notice,
  dismiss,
  cancel,
  t,
}: {
  notice: DownloadNotice | null;
  dismiss: () => void;
  cancel?: () => void;
  t: Translator;
}) {
  if (!notice) return null;
  const active =
    notice.state === "downloading" || notice.state === "cancelling";
  const message =
    notice.state === "downloading"
      ? t("Downloading {name}…", { name: notice.name })
      : notice.state === "cancelling"
        ? t("Cancelling {name}…", { name: notice.name })
        : notice.state === "saved"
          ? t("Downloaded to {path}", { path: notice.path! })
          : notice.state === "handed-off"
            ? t(
                "Sent {name} to your browser. Check its downloads for the save location.",
                { name: notice.name },
              )
            : notice.state === "cancelled"
              ? t("Download cancelled")
              : t("Could not download {name}: {error}", {
                  name: notice.name,
                  error: notice.error || t("Request failed"),
                });
  const received = notice.received ?? 0;
  const total = notice.total ?? 0;
  const known = total > 0 && received <= total;
  return (
    <div className="file-download-status">
      <div className="file-download-copy">
        <p role={notice.state === "failed" ? "alert" : "status"}>
          {active && <LoaderCircle size={14} className="stop-spinner" />}
          {message}
        </p>
        {active && notice.received !== undefined && (
          <div className="file-download-progress">
            <progress
              aria-label={t("Download progress")}
              {...(known ? { value: received, max: total } : {})}
            />
            <span aria-live="off">
              {formatDownloadBytes(received)}
              {known &&
                ` / ${formatDownloadBytes(total)} · ${Math.floor((received / total) * 100)}%`}
            </span>
          </div>
        )}
      </div>
      {active && notice.canCancel && cancel ? (
        <button
          type="button"
          className="icon"
          aria-label={t("Cancel download")}
          title={t("Cancel download")}
          onClick={cancel}
        >
          <X size={14} />
        </button>
      ) : (
        !active && (
          <button
            type="button"
            className="icon"
            aria-label={t("Dismiss")}
            onClick={dismiss}
          >
            <X size={14} />
          </button>
        )
      )}
    </div>
  );
}
