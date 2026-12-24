import { useContext, useEffect, useRef, useState, type ReactNode } from "react";
import { IntelligentUIContext } from "./context.js";
import { renderVNode, type DispatchEventFn } from "./components.js";
import {
  getIntelligentUIRuntimeHost,
  type BlockSnapshot,
  type IntelligentUIRuntimeHost,
} from "./runtime-host.js";
import type { FenceCloseState } from "./remark-intelligent-ui.js";
import { translator } from "../i18n.js";

export type UIBlockProps = {
  source: string;
  blockIndex: number;
  closedState: FenceCloseState;
  showSource: boolean;
  /** Optional custom host for isolated tests. */
  runtimeHost?: IntelligentUIRuntimeHost;
  children: ReactNode;
};

/**
 * Renders a top-level ```intelligent-ui code block inside the QuickJS WASM
 * sandbox when opted-in via IntelligentUIContext and fence rules allow it.
 * Falls back cleanly to the provided source children on streaming open fences,
 * opt-out surfaces, runtime errors, circuit breaks, or unsupported browsers.
 */
export function UIBlock({
  source,
  blockIndex,
  closedState,
  showSource,
  runtimeHost,
  children,
}: UIBlockProps) {
  const config = useContext(IntelligentUIContext);
  const t = translator(config.locale);
  const host = runtimeHost ?? getIntelligentUIRuntimeHost();

  const fenceClosed =
    closedState === "newline" ||
    (closedState === "eof" && config.allowEOFClose);
  const isStreamingPlaceholder = Boolean(
    config.enabled && config.scopeId && config.streaming && !fenceClosed,
  );
  const canExecute = Boolean(
    config.enabled && config.scopeId && fenceClosed && source.trim(),
  );

  const containerRef = useRef<HTMLDivElement>(null);
  // 等观察器确认可见后再占用运行配额，避免长消息中的离屏块抢先挂载。
  const [visible, setVisible] = useState(false);
  const [placeholderHeight, setPlaceholderHeight] = useState<number | null>(null);

  useEffect(() => {
    if (!canExecute || showSource) {
      setVisible(false);
      return;
    }
    if (typeof IntersectionObserver === "undefined") {
      setVisible(true);
      return;
    }
    const el = containerRef.current;
    if (!el) return;
    const observer = new IntersectionObserver(
      (entries) => {
        const entry = entries[0];
        if (!entry) return;
        if (entry.isIntersecting) {
          setVisible(true);
        } else {
          const rect = el.getBoundingClientRect();
          if (rect.height > 24) {
            setPlaceholderHeight(Math.round(rect.height));
          }
          setVisible(false);
        }
      },
      { rootMargin: "0px" },
    );
    observer.observe(el);
    return () => {
      observer.disconnect();
    };
  }, [canExecute, showSource]);

  const blockId = config.blockIdPrefix
    ? `${config.blockIdPrefix}:ui-${blockIndex}`
    : `ui-${blockIndex}`;
  const [snapshot, setSnapshot] = useState<BlockSnapshot | null>(null);
  const [retryNonce, setRetryNonce] = useState(0);
  const instanceIdRef = useRef<string>("");

  const shouldMountRuntime = canExecute && !showSource && visible;

  useEffect(() => {
    if (!shouldMountRuntime) {
      if (!canExecute) {
        setSnapshot(null);
        instanceIdRef.current = "";
      }
      return;
    }
    let active = true;
    let status: BlockSnapshot["status"] | undefined;
    let sub: ReturnType<typeof host.subscribe> | undefined;
    const subscribe = () => {
      sub?.unsubscribe();
      sub = host.subscribe(config.scopeId, blockId, source, (next) => {
        if (!active) return;
        status = next.status;
        setSnapshot(next);
      });
      instanceIdRef.current = sub.instanceId;
    };
    // 先监听空位，避免等待块错过释放通知；仅配额等待允许自动重订阅。
    const unsubscribeCapacity = host.subscribeCapacity(() => {
      if (active && status === "waiting") subscribe();
    });
    subscribe();
    return () => {
      active = false;
      unsubscribeCapacity();
      sub?.unsubscribe();
      instanceIdRef.current = "";
    };
  }, [shouldMountRuntime, canExecute, host, config.scopeId, blockId, source, retryNonce]);

  const handleRetry = () => {
    if (!host.retry(config.scopeId, blockId)) {
      setRetryNonce((n) => n + 1);
    }
  };

  if (showSource) {
    return <>{children}</>;
  }

  if (isStreamingPlaceholder) {
    return (
      <div className="iui-block-panel iui-block-streaming" role="status">
        <span className="iui-block-streaming-dot" aria-hidden="true" />
        <span>{t("Generating interactive component…")}</span>
      </div>
    );
  }

  if (!canExecute) {
    return <>{children}</>;
  }

  if (!visible) {
    return (
      <div
        ref={containerRef}
        className="iui-block-panel iui-block-loading"
        style={placeholderHeight ? { minHeight: `${placeholderHeight}px` } : undefined}
        role="status"
      >
        {t("Loading interactive component…")}
      </div>
    );
  }

  if (!snapshot || snapshot.status === "loading" || snapshot.status === "waiting") {
    return (
      <div ref={containerRef} className="iui-block-panel iui-block-loading" role="status">
        {t("Loading interactive component…")}
      </div>
    );
  }

  if (snapshot.status === "unsupported") {
    return (
      <div ref={containerRef} className="iui-block-fallback">
        <div className="iui-block-notice" role="status">
          <span>{t("Interactive runtime unavailable; showing source code")}</span>
        </div>
        {children}
      </div>
    );
  }

  if (snapshot.status === "circuit_broken") {
    return (
      <div ref={containerRef} className="iui-block-fallback">
        <div className="iui-block-notice iui-block-notice-error" role="alert">
          <span>{t("Interactive component paused after timing out")}</span>
          <button
            type="button"
            className="iui-block-retry"
            onClick={handleRetry}
          >
            {t("Retry")}
          </button>
        </div>
        {children}
      </div>
    );
  }

  if (snapshot.status === "error") {
    return (
      <div ref={containerRef} className="iui-block-fallback">
        <div className="iui-block-notice iui-block-notice-error" role="alert">
          <span>
            {t("Interactive component could not render")}
            {snapshot.error ? `: ${snapshot.error}` : ""}
          </span>
          <button
            type="button"
            className="iui-block-retry"
            onClick={handleRetry}
          >
            {t("Retry")}
          </button>
        </div>
        {children}
      </div>
    );
  }

  const dispatch: DispatchEventFn = (handlerId, args, options) => {
    const inst = snapshot.instanceId || instanceIdRef.current;
    if (!inst) return null;
    return host.sendEvent(config.scopeId, blockId, inst, handlerId, args, options);
  };

  return (
    <div ref={containerRef} className="iui-block-panel">
      {snapshot.stateResetNotice && (
        <div className="iui-block-notice" role="status">
          <span>{t("Interactive state was reset due to memory budget")}</span>
        </div>
      )}
      {snapshot.staleEventNotice && (
        <div className="iui-block-notice" role="status">
          {t("The component changed before the action ran. Please try again.")}
        </div>
      )}
      <div className="iui-root">
        {renderVNode(snapshot.tree, {
          dispatch,
          lastAckSeq: snapshot.lastAckSeq,
          lastDroppedSeq: snapshot.lastDroppedSeq,
          droppedEventSeqs: snapshot.droppedEventSeqs,
          runtimeEpoch: snapshot.runtimeEpoch,
          locale: config.locale,
        })}
      </div>
    </div>
  );
}
