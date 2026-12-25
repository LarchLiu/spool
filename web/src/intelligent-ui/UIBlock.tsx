import {
  useContext,
  useEffect,
  useLayoutEffect,
  useRef,
  useState,
  type ReactNode,
} from "react";
import { IntelligentUIContext } from "./context.js";
import { renderVNode, type DispatchEventFn } from "./components.js";
import {
  getIntelligentUIRuntimeHost,
  isSourceAppend,
  type BlockSnapshot,
  type IntelligentUIRuntimeHost,
} from "./runtime-host.js";
import type { FenceCloseState } from "./remark-intelligent-ui.js";
import { translator } from "../i18n.js";

export type UIBlockProps = {
  source: string;
  /** 已验证的原始 Markdown 围栏，用于识别闭围栏逐字符到达。 */
  sourceIdentity?: string;
  /** 可信宿主来源标签，供控件的无障碍描述引用。 */
  sourceLabelId?: string;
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
 * 未闭合流式块由 Worker 提取有效前缀；无有效内容时占位，失败或结束截断时降级源码。
 * 来源开关、离屏调度与沙箱配额仍对所有候选版本生效。
 */
export function UIBlock({
  source,
  sourceIdentity,
  sourceLabelId,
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
  const pending = Boolean(config.streaming && !fenceClosed);
  const isStreamingPlaceholder = Boolean(
    config.enabled && config.scopeId && config.streaming && !fenceClosed,
  );
  const canExecute = Boolean(
    config.enabled &&
    config.scopeId &&
    (fenceClosed || pending) &&
    source.trim(),
  );

  const containerRef = useRef<HTMLDivElement>(null);
  // 等观察器确认可见后再占用运行配额，避免长消息中的离屏块抢先挂载。
  const [visible, setVisible] = useState(false);
  const [placeholderHeight, setPlaceholderHeight] = useState<number | null>(
    null,
  );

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
  const [snapshot, setSnapshot] = useState<
    | (BlockSnapshot & {
        diagnosticSource: string;
        diagnosticHost: IntelligentUIRuntimeHost;
      })
    | null
  >(null);
  const [retryNonce, setRetryNonce] = useState(0);
  const instanceIdRef = useRef<string>("");

  const shouldMountRuntime = canExecute && !showSource && visible;
  const committed = useRef<{
    source: string;
    pending: boolean;
    sourceIdentity?: string;
    scopeId: string;
    blockId: string;
    host: IntelligentUIRuntimeHost;
    mounted: boolean;
    immediate: boolean;
  } | null>(null);
  const subscriptionToken = useRef<object | null>(null);
  const updateTimer = useRef<ReturnType<typeof setTimeout> | null>(null);
  // 仅发布已提交的完整身份，React 并发渲染让出时不能把新答复写入旧 scope。
  useLayoutEffect(() => {
    const previous = committed.current;
    committed.current = {
      source,
      pending,
      sourceIdentity,
      scopeId: config.scopeId,
      blockId,
      host,
      mounted: shouldMountRuntime,
      immediate:
        !pending ||
        Boolean(
          previous &&
          previous.scopeId === config.scopeId &&
          previous.blockId === blockId &&
          previous.host === host &&
          !isSourceAppend(
            previous.source,
            source,
            previous.sourceIdentity,
            sourceIdentity,
          ),
        ),
    };
  });

  useLayoutEffect(() => {
    if (!shouldMountRuntime) {
      if (!canExecute) {
        setSnapshot(null);
        instanceIdRef.current = "";
      }
      return;
    }
    const token = {};
    subscriptionToken.current = token;
    let active = true;
    let status: BlockSnapshot["status"] | undefined;
    let sub: ReturnType<typeof host.subscribe> | undefined;
    const subscribe = () => {
      const current = committed.current;
      if (
        !active ||
        subscriptionToken.current !== token ||
        !current?.mounted ||
        current.host !== host ||
        current.scopeId !== config.scopeId ||
        current.blockId !== blockId
      )
        return;
      sub?.unsubscribe();
      sub = host.subscribe(
        config.scopeId,
        blockId,
        current.source,
        (next) => {
          if (!active) return;
          status = next.status;
          setSnapshot({
            ...next,
            diagnosticSource:
              next.renderedSource ?? committed.current?.source ?? current.source,
            diagnosticHost: host,
          });
        },
        { pending: current.pending, sourceIdentity: current.sourceIdentity },
      );
      instanceIdRef.current = sub.instanceId;
    };
    // 先监听空位，避免等待块错过释放通知；仅配额等待允许自动重订阅。
    const unsubscribeCapacity = host.subscribeCapacity(() => {
      if (active && status === "waiting") subscribe();
    });
    subscribe();
    return () => {
      active = false;
      if (subscriptionToken.current === token) subscriptionToken.current = null;
      if (updateTimer.current !== null) clearTimeout(updateTimer.current);
      updateTimer.current = null;
      unsubscribeCapacity();
      sub?.unsubscribe();
      instanceIdRef.current = "";
    };
  }, [
    shouldMountRuntime,
    canExecute,
    host,
    config.scopeId,
    blockId,
    retryNonce,
  ]);

  useLayoutEffect(() => {
    if (!shouldMountRuntime) return;
    const current = committed.current;
    // 正式闭合及非追加重写在提交阶段立即失效旧树，只有正常追加允许节流。
    if (current?.immediate) {
      if (updateTimer.current !== null) clearTimeout(updateTimer.current);
      updateTimer.current = null;
      host.updateSource(
        config.scopeId,
        blockId,
        source,
        pending,
        sourceIdentity,
      );
      return;
    }
    if (updateTimer.current !== null) return;
    const token = subscriptionToken.current;
    updateTimer.current = setTimeout(() => {
      updateTimer.current = null;
      const latest = committed.current;
      if (
        !latest?.mounted ||
        subscriptionToken.current !== token ||
        latest.host !== host ||
        latest.scopeId !== config.scopeId ||
        latest.blockId !== blockId
      )
        return;
      host.updateSource(
        latest.scopeId,
        latest.blockId,
        latest.source,
        latest.pending,
        latest.sourceIdentity,
      );
    }, 100);
  }, [
    shouldMountRuntime,
    host,
    config.scopeId,
    blockId,
    source,
    pending,
    sourceIdentity,
  ]);

  const handleRetry = () => {
    // 重试不能落后于尚在节流窗口内的最新已提交源码。
    if (updateTimer.current !== null) clearTimeout(updateTimer.current);
    updateTimer.current = null;
    const current = committed.current;
    if (
      current?.mounted &&
      current.host === host &&
      current.scopeId === config.scopeId &&
      current.blockId === blockId
    ) {
      host.updateSource(
        current.scopeId,
        current.blockId,
        current.source,
        current.pending,
        current.sourceIdentity,
      );
    }
    if (!host.retry(config.scopeId, blockId)) {
      setRetryNonce((n) => n + 1);
    }
  };

  if (showSource) {
    const conflicts =
      config.enabled &&
      snapshot?.status === "ready" &&
      snapshot.scopeId === config.scopeId &&
      snapshot.blockId === blockId &&
      snapshot.diagnosticHost === host &&
      snapshot.diagnosticSource === source
        ? (snapshot.defaultConflicts?.length ?? 0)
        : 0;
    return (
      <>
        {conflicts > 0 && (
          <div className="iui-block-notice" role="status">
            {t(
              "Conflicting useValue initial values for {count} shared keys. The saved values were kept.",
              { count: conflicts },
            )}
          </div>
        )}
        {children}
      </>
    );
  }

  if (
    isStreamingPlaceholder &&
    (!visible ||
      !snapshot ||
      snapshot.status === "pending" ||
      snapshot.status === "loading" ||
      snapshot.status === "waiting")
  ) {
    return (
      <div
        ref={containerRef}
        className="iui-block-panel iui-block-streaming"
        style={
          !visible && placeholderHeight
            ? { minHeight: `${placeholderHeight}px` }
            : undefined
        }
        role="status"
      >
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
        style={
          placeholderHeight
            ? { minHeight: `${placeholderHeight}px` }
            : undefined
        }
        role="status"
      >
        {t("Loading interactive component…")}
      </div>
    );
  }

  if (
    !snapshot ||
    snapshot.status === "loading" ||
    snapshot.status === "waiting" ||
    (snapshot.status === "pending" && !snapshot.tree)
  ) {
    return (
      <div
        ref={containerRef}
        className="iui-block-panel iui-block-loading"
        role="status"
      >
        {t("Loading interactive component…")}
      </div>
    );
  }

  if (snapshot.status === "unsupported") {
    return (
      <div ref={containerRef} className="iui-block-fallback">
        <div className="iui-block-notice" role="status">
          <span>
            {t("Interactive runtime unavailable; showing source code")}
          </span>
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
    return host.sendEvent(
      config.scopeId,
      blockId,
      inst,
      handlerId,
      args,
      options,
    );
  };

  return (
    <div ref={containerRef} className="iui-block-panel">
      {snapshot.stateResetNotice && (
        <div className="iui-block-notice" role="status">
          <span>{t("Interactive state was reset due to memory budget")}</span>
        </div>
      )}
      {snapshot.eventError != null && (
        <div className="iui-block-notice iui-block-notice-error" role="alert">
          <span>
            {t("The action was rejected. No changes were saved.")}
            {snapshot.eventError ? ` ${snapshot.eventError}` : ""}
          </span>
        </div>
      )}
      {snapshot.restartNotice && (
        <div className="iui-block-notice" role="status">
          {t("The runtime restarted. Unconfirmed inputs were discarded.")}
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
          rejectedEventSeqs: snapshot.rejectedEventSeqs,
          runtimeEpoch: snapshot.runtimeEpoch,
          locale: config.locale,
          sourceLabelId,
        })}
      </div>
    </div>
  );
}
