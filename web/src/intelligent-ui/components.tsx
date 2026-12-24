import {
  useContext,
  useEffect,
  useId,
  useLayoutEffect,
  useRef,
  useState,
  type KeyboardEvent,
  type ReactNode,
} from "react";
import {
  CircleAlert,
  CircleCheck,
  ChevronDown,
  Info,
  TriangleAlert,
} from "lucide-react";
import { BarChart, LineChart, PieChart, type ChartProps } from "./charts.js";
import { IntelligentUIContext } from "./context.js";
import {
  HANDLER_MARKER,
  QUOTAS,
  isHandlerRef,
  type JsonValue,
  type VElement,
  type VNode,
} from "./protocol.js";
import type { Locale } from "../preferences.js";
import { translator } from "../i18n.js";

export type DispatchEventFn = (
  handlerId: string,
  args: JsonValue[],
  options?: { continuous?: boolean },
) => number | null;

type RenderCtx = {
  dispatch: DispatchEventFn;
  lastAckSeq: number;
  lastDroppedSeq?: number;
  droppedEventSeqs?: readonly number[];
  rejectedEventSeqs?: readonly number[];
  runtimeEpoch?: number;
  locale: Locale;
};

type Tone = "default" | "info" | "success" | "warning" | "danger";
type Gap = "sm" | "md" | "lg";

function asString(v: unknown, fallback = ""): string {
  if (typeof v === "string") return v;
  if (typeof v === "number" && Number.isFinite(v)) return String(v);
  if (typeof v === "boolean") return String(v);
  return fallback;
}

function asNumber(v: unknown, fallback: number): number {
  return typeof v === "number" && Number.isFinite(v) ? v : fallback;
}

function asBoolean(v: unknown, fallback = false): boolean {
  return typeof v === "boolean" ? v : fallback;
}

function asTone(v: unknown): Tone {
  switch (v) {
    case "info":
    case "success":
    case "warning":
    case "danger":
      return v;
    default:
      return "default";
  }
}

function asGap(v: unknown): Gap {
  if (v === "sm" || v === "lg") return v;
  return "md";
}

function getHandlerId(props: Record<string, unknown>, name: string): string | null {
  const val = props[name];
  return isHandlerRef(val) ? val[HANDLER_MARKER] : null;
}

function plainTextFromChildren(children: VNode[]): string {
  let out = "";
  for (const child of children) {
    if (typeof child === "string" || typeof child === "number") {
      out += String(child);
    } else if (child && typeof child === "object" && Array.isArray(child.children)) {
      out += plainTextFromChildren(child.children);
    }
  }
  return out;
}

function InputFeedback({ id, locale }: { id: string; locale: Locale }) {
  return (
    <span id={id} className="iui-field-feedback" role="status">
      {translator(locale)("This input was not applied. The last saved value is shown.")}
    </span>
  );
}

/**
 * Slider with rAF coalescing + final value retention + ackSeq reconciliation.
 * If the user drags 10 -> 20 and the ack for 10 arrives late, the thumb and
 * reading stay at 20 and 20 is guaranteed to be sent and confirmed.
 */
function UISlider({
  label,
  value,
  min,
  max,
  step,
  unit,
  disabled,
  handlerId,
  dispatch,
  lastAckSeq,
  lastDroppedSeq = 0,
  droppedEventSeqs,
  rejectedEventSeqs,
  runtimeEpoch,
  locale,
}: {
  label: string;
  value: number;
  min: number;
  max: number;
  step: number;
  unit: string;
  disabled: boolean;
  handlerId: string | null;
  dispatch: DispatchEventFn;
  lastAckSeq: number;
  lastDroppedSeq?: number;
  droppedEventSeqs?: readonly number[];
  rejectedEventSeqs?: readonly number[];
  runtimeEpoch: number;
  locale: Locale;
}) {
  const id = useId();
  const [draft, setDraft] = useState<number | null>(null);
  const [rejected, setRejected] = useState(false);
  const latestDraftRef = useRef<number | null>(null);
  const lastSentValueRef = useRef<number | null>(null);
  const pendingSeqRef = useRef<number>(0);
  const rafRef = useRef<number | null>(null);
  const handlerIdRef = useRef<string | null>(handlerId);
  handlerIdRef.current = handlerId;
  const dispatchRef = useRef<DispatchEventFn>(dispatch);
  dispatchRef.current = dispatch;
  const lastAckSeqRef = useRef<number>(lastAckSeq);
  lastAckSeqRef.current = lastAckSeq;
  const prevEpochRef = useRef<number>(runtimeEpoch);

  const resetDraft = () => {
    if (rafRef.current !== null && typeof cancelAnimationFrame === "function") {
      cancelAnimationFrame(rafRef.current);
      rafRef.current = null;
    }
    latestDraftRef.current = null;
    lastSentValueRef.current = null;
    pendingSeqRef.current = 0;
    setDraft(null);
  };

  const flush = () => {
    rafRef.current = null;
    const currentHandlerId = handlerIdRef.current;
    if (!currentHandlerId || latestDraftRef.current === null) {
      resetDraft();
      return;
    }
    const nextValue = latestDraftRef.current;
    // 每个控件至多一个未确认事件，其余变化仅保留本地最新值。
    if (pendingSeqRef.current > lastAckSeqRef.current) return;
    lastSentValueRef.current = nextValue;
    const seq = dispatchRef.current(currentHandlerId, [nextValue], { continuous: true });
    if (seq !== null) {
      pendingSeqRef.current = seq;
    } else {
      setRejected(true);
      resetDraft();
    }
  };

  useEffect(() => {
    return () => {
      if (rafRef.current !== null && typeof cancelAnimationFrame === "function") {
        cancelAnimationFrame(rafRef.current);
      }
    };
  }, []);

  useEffect(() => {
    if (prevEpochRef.current !== runtimeEpoch) {
      prevEpochRef.current = runtimeEpoch;
      if (latestDraftRef.current !== null) setRejected(true);
      resetDraft();
    }
  }, [runtimeEpoch]);

  useEffect(() => {
    if (draft === null) return;
    if (rejectedEventSeqs?.includes(pendingSeqRef.current)) {
      setRejected(true);
      resetDraft();
      return;
    }
    if (lastAckSeq < pendingSeqRef.current) {
      // Older ack arrived before our latest sent event; keep local draft.
      return;
    }
    if (
      latestDraftRef.current !== null &&
      (latestDraftRef.current !== lastSentValueRef.current ||
        (pendingSeqRef.current > 0 && (lastDroppedSeq === pendingSeqRef.current ||
          droppedEventSeqs?.includes(pendingSeqRef.current))))
    ) {
      // User moved slider again while previous event was in flight; send final value.
      flush();
      return;
    }
    // Latest value confirmed by Worker; hand display back to authoritative prop value.
    latestDraftRef.current = null;
    lastSentValueRef.current = null;
    setDraft(null);
  }, [lastAckSeq, lastDroppedSeq, droppedEventSeqs, rejectedEventSeqs, value]);

  const displayed = draft !== null ? draft : value;

  return (
    <div className="iui-field">
      <div className="iui-field-header">
        <label htmlFor={id} className="iui-label">
          {label}
        </label>
        <span className="iui-slider-value">
          {displayed}
          {unit ? ` ${unit}` : ""}
        </span>
      </div>
      <input
        id={id}
        type="range"
        className="iui-slider"
        aria-describedby={rejected ? `${id}-feedback` : undefined}
        min={min}
        max={max}
        step={step}
        value={displayed}
        disabled={disabled || !handlerId}
        onChange={(e) => {
          const next = Number(e.target.value);
          if (!Number.isFinite(next)) return;
          setRejected(false);
          setDraft(next);
          latestDraftRef.current = next;
          if (!handlerIdRef.current) return;
          if (typeof requestAnimationFrame === "function") {
            if (rafRef.current === null) {
              rafRef.current = requestAnimationFrame(flush);
            }
          } else {
            flush();
          }
        }}
      />
      {rejected && <InputFeedback id={`${id}-feedback`} locale={locale} />}
    </div>
  );
}

/**
 * Single-line Input with IME composition protection and ackSeq reconciliation.
 */
function UIInput({
  label,
  value,
  placeholder,
  disabled,
  handlerId,
  dispatch,
  lastAckSeq,
  lastDroppedSeq = 0,
  droppedEventSeqs,
  rejectedEventSeqs,
  runtimeEpoch,
  locale,
}: {
  label: string;
  value: string;
  placeholder: string;
  disabled: boolean;
  handlerId: string | null;
  dispatch: DispatchEventFn;
  lastAckSeq: number;
  lastDroppedSeq?: number;
  droppedEventSeqs?: readonly number[];
  rejectedEventSeqs?: readonly number[];
  runtimeEpoch: number;
  locale: Locale;
}) {
  const id = useId();
  const [draft, setDraft] = useState<string | null>(null);
  const [rejected, setRejected] = useState(false);
  const composingRef = useRef(false);
  const compositionStartValueRef = useRef(value);
  const compositionStartPendingRef = useRef(false);
  const latestDraftRef = useRef<string | null>(null);
  const lastSentValueRef = useRef<string | null>(null);
  const pendingSeqRef = useRef<number>(0);
  const handlerIdRef = useRef<string | null>(handlerId);
  handlerIdRef.current = handlerId;
  const dispatchRef = useRef<DispatchEventFn>(dispatch);
  dispatchRef.current = dispatch;
  const lastAckSeqRef = useRef(lastAckSeq);
  lastAckSeqRef.current = lastAckSeq;
  const prevEpochRef = useRef<number>(runtimeEpoch);

  const resetDraft = () => {
    latestDraftRef.current = null;
    lastSentValueRef.current = null;
    pendingSeqRef.current = 0;
    setDraft(null);
  };

  const commit = (next: string) => {
    const currentHandlerId = handlerIdRef.current;
    if (!currentHandlerId) {
      setRejected(true);
      resetDraft();
      return;
    }
    if (pendingSeqRef.current > lastAckSeqRef.current) return;
    if (next === value) {
      resetDraft();
      return;
    }
    lastSentValueRef.current = next;
    const seq = dispatchRef.current(currentHandlerId, [next], { continuous: true });
    if (seq !== null) {
      pendingSeqRef.current = seq;
    } else {
      setRejected(true);
      resetDraft();
    }
  };

  useEffect(() => {
    if (prevEpochRef.current !== runtimeEpoch) {
      prevEpochRef.current = runtimeEpoch;
      if (latestDraftRef.current !== null) setRejected(true);
      resetDraft();
    }
  }, [runtimeEpoch]);

  useEffect(() => {
    if (draft === null || composingRef.current) return;
    if (rejectedEventSeqs?.includes(pendingSeqRef.current)) {
      setRejected(true);
      resetDraft();
      return;
    }
    if (lastAckSeq < pendingSeqRef.current) return;
    if (
      latestDraftRef.current !== null &&
      (latestDraftRef.current !== lastSentValueRef.current ||
        (pendingSeqRef.current > 0 && (lastDroppedSeq === pendingSeqRef.current ||
          droppedEventSeqs?.includes(pendingSeqRef.current))))
    ) {
      commit(latestDraftRef.current);
      return;
    }
    latestDraftRef.current = null;
    lastSentValueRef.current = null;
    setDraft(null);
  }, [lastAckSeq, lastDroppedSeq, droppedEventSeqs, rejectedEventSeqs, value]);

  const displayed = draft !== null ? draft : value;

  return (
    <div className="iui-field">
      {label && (
        <label htmlFor={id} className="iui-label">
          {label}
        </label>
      )}
      <input
        id={id}
        type="text"
        className="iui-input"
        aria-describedby={rejected ? `${id}-feedback` : undefined}
        value={displayed}
        placeholder={placeholder}
        disabled={disabled || !handlerId}
        onCompositionStart={(e) => {
          composingRef.current = true;
          compositionStartValueRef.current = e.currentTarget.value;
          compositionStartPendingRef.current =
            latestDraftRef.current !== null && pendingSeqRef.current > 0;
          setRejected(false);
        }}
        onCompositionEnd={(e) => {
          composingRef.current = false;
          const next = e.currentTarget.value;
          setDraft(next);
          latestDraftRef.current = next;
          // 组合期间抵达的拒绝先不打断 preedit，结束后再回滚，不能自动重放。
          if (rejectedEventSeqs?.includes(pendingSeqRef.current)) {
            setRejected(true);
            resetDraft();
            return;
          }
          // 取消组合输入或确认已发送的相同值时，不重复派发事件。
          if (
            next === compositionStartValueRef.current ||
            (pendingSeqRef.current > 0 && next === lastSentValueRef.current)
          ) {
            if (pendingSeqRef.current > lastAckSeqRef.current) return;
            if (!compositionStartPendingRef.current) {
              resetDraft();
              return;
            }
            const dropped = pendingSeqRef.current > 0 &&
              (lastDroppedSeq === pendingSeqRef.current ||
                droppedEventSeqs?.includes(pendingSeqRef.current));
            if (next !== lastSentValueRef.current || dropped) commit(next);
            else resetDraft();
            return;
          }
          commit(next);
        }}
        onChange={(e) => {
          const next = e.target.value;
          setRejected(false);
          setDraft(next);
          latestDraftRef.current = next;
          if (!composingRef.current) {
            commit(next);
          }
        }}
      />
      {rejected && <InputFeedback id={`${id}-feedback`} locale={locale} />}
    </div>
  );
}

function UISelect({
  label: selectionLabel,
  value,
  options,
  disabled,
  handlerId,
  dispatch,
}: {
  label: string;
  value: string;
  options: Array<{ label: string; value: string }>;
  disabled: boolean;
  handlerId: string | null;
  dispatch: DispatchEventFn;
}) {
  const config = useContext(IntelligentUIContext);
  const t = translator(config.locale);
  const label = selectionLabel || "Select";
  const id = useId();
  const field = useRef<HTMLDivElement>(null);
  const trigger = useRef<HTMLButtonElement>(null);
  const list = useRef<HTMLUListElement>(null);
  const initial = useRef("selected");
  const search = useRef({ text: "", time: 0 });
  const [open, setOpen] = useState(false);
  const selected = options.find((option) => option.value === value);
  const disabledControl = disabled || !handlerId || !options.length;
  const blocked = () =>
    disabledControl || !!trigger.current?.matches(":disabled");
  const availableOptions = () => [
    ...(list.current?.querySelectorAll<HTMLButtonElement>('[role="option"]') ?? []),
  ];
  const focusOption = (option: HTMLButtonElement | undefined) => {
    if (!option || !list.current) return;
    option.focus({ preventScroll: true });
    // 仅滚动受限列表，不滚动宿主标题或祖先面板。
    const optionBox = option.getBoundingClientRect();
    const listBox = list.current.getBoundingClientRect();
    if (optionBox.top < listBox.top)
      list.current.scrollTop -= listBox.top - optionBox.top;
    else if (optionBox.bottom > listBox.bottom)
      list.current.scrollTop += optionBox.bottom - listBox.bottom;
  };
  const close = (restoreFocus = false) => {
    setOpen(false);
    if (restoreFocus) trigger.current?.focus({ preventScroll: true });
  };

  useLayoutEffect(() => {
    if (!open) return;
    const available = availableOptions();
    focusOption(
      initial.current === "last"
        ? available.at(-1)
        : available.find(
            (option) => option.getAttribute("aria-selected") === "true",
          ) || available[0],
    );
  }, [open]);

  useEffect(() => {
    if (disabledControl) setOpen(false);
  }, [disabledControl]);

  useEffect(() => {
    if (!open) return;
    const dismiss = (event: PointerEvent) => {
      if (!field.current?.contains(event.target as Node)) close();
    };
    document.addEventListener("pointerdown", dismiss, true);
    return () => document.removeEventListener("pointerdown", dismiss, true);
  }, [open]);

  const navigate = (event: KeyboardEvent<HTMLElement>) => {
    if (event.nativeEvent.isComposing) return;
    if (event.key === "Escape") {
      event.preventDefault();
      event.stopPropagation();
      close(true);
      return;
    }
    if (event.key === "Tab") {
      // 在浏览器计算下一个 Tab 停靠点前恢复触发按钮焦点。
      close(true);
      return;
    }
    const available = availableOptions();
    const index = available.indexOf(document.activeElement as HTMLButtonElement);
    let next =
      event.key === "ArrowDown"
        ? (index + 1) % available.length
        : event.key === "ArrowUp"
          ? (index - 1 + available.length) % available.length
          : event.key === "Home"
            ? 0
            : event.key === "End"
              ? available.length - 1
              : -1;
    if (
      event.key.length === 1 &&
      event.key !== " " &&
      !event.ctrlKey &&
      !event.altKey &&
      !event.metaKey
    ) {
      const text = event.key.toLocaleLowerCase();
      search.current = {
        text:
          event.timeStamp - search.current.time > 700
            ? text
            : search.current.text + text,
        time: event.timeStamp,
      };
      const query = [...search.current.text].every((char) => char === text)
        ? text
        : search.current.text;
      for (let offset = 1; offset <= available.length; offset++) {
        const candidate = (index + offset) % available.length;
        if (
          available[candidate].textContent
            ?.trim()
            .toLocaleLowerCase()
            .startsWith(query)
        ) {
          next = candidate;
          break;
        }
      }
    }
    if (next >= 0) {
      event.preventDefault();
      event.stopPropagation();
      focusOption(available[next]);
    }
  };

  return (
    <div
      ref={field}
      className="iui-field iui-select-field"
      data-option-count={options.length}
      onBlur={(event) => {
        if (!event.currentTarget.contains(event.relatedTarget)) close();
      }}
    >
      <span className="iui-label">{label}</span>
      <button
        ref={trigger}
        type="button"
        className="iui-select-trigger"
        aria-label={label}
        aria-describedby={`${id}-value`}
        aria-haspopup="listbox"
        aria-expanded={open && !disabledControl}
        aria-controls={open && !disabledControl ? id : undefined}
        disabled={disabledControl}
        onClick={() => {
          if (blocked()) return;
          initial.current = "selected";
          search.current = { text: "", time: 0 };
          setOpen(!open);
        }}
        onKeyDown={(event) => {
          if (event.nativeEvent.isComposing) return;
          if (event.key === "ArrowDown" || event.key === "ArrowUp") {
            event.preventDefault();
            event.stopPropagation();
            initial.current =
              !selected && event.key === "ArrowUp" ? "last" : "selected";
            search.current = { text: "", time: 0 };
            if (!blocked()) setOpen(true);
          }
        }}
      >
        <span id={`${id}-value`}>{selected?.label ?? value}</span>
        <ChevronDown size={14} aria-hidden="true" />
      </button>
      {open && !disabledControl && (
        // 不可信标签必须留在组件正常文档流内、可信来源标题之下，
        // 不能通过 portal、popover 或定位浮层越界。
        <div className="iui-select-menu">
          <div id={`${id}-source`} className="iui-select-source">
            {t(
              config.sourceKind === "doc"
                ? "Interactive component · Document"
                : "Interactive component · AI generated",
            )}
          </div>
          <ul
            ref={list}
            id={id}
            role="listbox"
            aria-label={label}
            aria-describedby={`${id}-source`}
            className="iui-select-options"
            onKeyDown={navigate}
          >
            {options.map((option, index) => (
              <li key={`${index}:${option.value}`} role="none">
                <button
                  type="button"
                  role="option"
                  tabIndex={-1}
                  aria-selected={option.value === value}
                  onClick={() => {
                    if (blocked()) return;
                    close(true);
                    if (handlerId && option.value !== value)
                      dispatch(handlerId, [option.value]);
                  }}
                >
                  {option.label}
                </button>
              </li>
            ))}
          </ul>
        </div>
      )}
    </div>
  );
}

function renderElement(el: VElement, ctx: RenderCtx, key: string): ReactNode {
  const p = el.props ?? {};
  const renderChildren = () =>
    el.children.map((child, idx) => renderVNode(child, ctx, `${key}.${idx}`));

  switch (el.type) {
    case "Stack": {
      const gap = asGap(p.gap);
      return (
        <div key={key} className={`iui-stack iui-gap-${gap}`}>
          {renderChildren()}
        </div>
      );
    }

    case "Row": {
      const gap = asGap(p.gap);
      const wrap = p.wrap === undefined ? true : asBoolean(p.wrap, true);
      const align =
        p.align === "start" ||
        p.align === "center" ||
        p.align === "end" ||
        p.align === "stretch"
          ? p.align
          : "center";
      return (
        <div
          key={key}
          className={`iui-row iui-gap-${gap} iui-align-${align}${wrap ? " iui-wrap" : ""}`}
        >
          {renderChildren()}
        </div>
      );
    }

    case "Card": {
      const title = asString(p.title);
      const subtitle = asString(p.subtitle);
      const tone = asTone(p.tone);
      const ToneIcon =
        tone === "info"
          ? Info
          : tone === "success"
            ? CircleCheck
            : tone === "warning"
              ? TriangleAlert
              : tone === "danger"
                ? CircleAlert
                : null;
      return (
        <section key={key} className={`iui-card iui-tone-${tone}`}>
          {(title || subtitle) && (
            <header className="iui-card-header">
              {ToneIcon && (
                <span className="iui-card-tone-icon" aria-hidden="true">
                  <ToneIcon size={15} strokeWidth={2} />
                </span>
              )}
              <div className="iui-card-header-text">
                {title && <div className="iui-card-title">{title}</div>}
                {subtitle && <p className="iui-card-subtitle">{subtitle}</p>}
              </div>
            </header>
          )}
          <div className="iui-card-body">{renderChildren()}</div>
        </section>
      );
    }

    case "Text": {
      const variant =
        p.variant === "muted" ||
        p.variant === "heading" ||
        p.variant === "subheading" ||
        p.variant === "code"
          ? p.variant
          : "body";
      const text = plainTextFromChildren(el.children);
      if (variant === "code") {
        return (
          <code key={key} className="iui-text iui-text-code">
            {text}
          </code>
        );
      }
      return (
        <p key={key} className={`iui-text iui-text-${variant}`}>
          {text}
        </p>
      );
    }

    case "Stat": {
      const label = asString(p.label);
      const value = asString(p.value);
      const delta = asString(p.delta);
      const tone = asTone(p.tone);
      return (
        <div key={key} className={`iui-stat iui-tone-${tone}`}>
          <span className="iui-stat-label">{label}</span>
          <strong className="iui-stat-value">{value}</strong>
          {delta && <span className="iui-stat-delta">{delta}</span>}
        </div>
      );
    }

    case "Badge": {
      const tone = asTone(p.tone);
      const text = asString(p.label) || plainTextFromChildren(el.children);
      return (
        <span key={key} className={`iui-badge iui-tone-${tone}`}>
          {text}
        </span>
      );
    }

    case "Button": {
      const label = asString(p.label).trim() || plainTextFromChildren(el.children).trim() || translator(ctx.locale)("Interactive action");
      const variant =
        p.variant === "primary" || p.variant === "ghost"
          ? p.variant
          : "secondary";
      const disabled = asBoolean(p.disabled, false);
      const handlerId = getHandlerId(p, "onClick");
      return (
        <button
          key={key}
          type="button"
          className={`iui-button iui-button-${variant}`}
          disabled={disabled || !handlerId}
          onClick={() => {
            if (handlerId) ctx.dispatch(handlerId, []);
          }}
        >
          {label}
        </button>
      );
    }

    case "Slider": {
      const min = asNumber(p.min, 0);
      const max = asNumber(p.max, 100);
      const step = asNumber(p.step, 1);
      const value = asNumber(p.value, min);
      return (
        <UISlider
          key={`${key}:Slider`}
          label={asString(p.label).trim() || translator(ctx.locale)("Interactive slider")}
          value={value}
          min={min}
          max={max > min ? max : min + 1}
          step={step > 0 ? step : 1}
          unit={asString(p.unit)}
          disabled={asBoolean(p.disabled, false)}
          handlerId={getHandlerId(p, "onChange")}
          dispatch={ctx.dispatch}
          lastAckSeq={ctx.lastAckSeq}
          lastDroppedSeq={ctx.lastDroppedSeq}
          droppedEventSeqs={ctx.droppedEventSeqs}
          rejectedEventSeqs={ctx.rejectedEventSeqs}
          runtimeEpoch={ctx.runtimeEpoch ?? 0}
          locale={ctx.locale}
        />
      );
    }

    case "Select": {
      const rawOptions = Array.isArray(p.options) ? p.options : [];
      const options: Array<{ label: string; value: string }> = [];
      for (const item of rawOptions) {
        if (options.length >= QUOTAS.MAX_SELECT_OPTIONS) break;
        if (item && typeof item === "object" && !Array.isArray(item)) {
          const rec = item as Record<string, unknown>;
          const val = asString(rec.value);
          const lbl = asString(rec.label, val);
          options.push({ label: lbl, value: val });
        } else if (typeof item === "string" || typeof item === "number") {
          const str = String(item);
          options.push({ label: str, value: str });
        }
      }
      return (
        <UISelect
          key={key}
          label={asString(p.label).trim() || translator(ctx.locale)("Interactive selection")}
          value={asString(p.value)}
          options={options}
          disabled={asBoolean(p.disabled, false)}
          handlerId={getHandlerId(p, "onChange")}
          dispatch={ctx.dispatch}
        />
      );
    }

    case "Input": {
      return (
        <UIInput
          key={`${key}:Input`}
          label={asString(p.label).trim() || translator(ctx.locale)("Interactive input")}
          value={asString(p.value)}
          placeholder={asString(p.placeholder)}
          disabled={asBoolean(p.disabled, false)}
          handlerId={getHandlerId(p, "onChange")}
          dispatch={ctx.dispatch}
          lastAckSeq={ctx.lastAckSeq}
          lastDroppedSeq={ctx.lastDroppedSeq}
          droppedEventSeqs={ctx.droppedEventSeqs}
          rejectedEventSeqs={ctx.rejectedEventSeqs}
          runtimeEpoch={ctx.runtimeEpoch ?? 0}
          locale={ctx.locale}
        />
      );
    }

    case "Table": {
      const rawCols = Array.isArray(p.columns) ? p.columns : [];
      const columns: Array<{ key: string; label: string; align: "left" | "right" }> = [];
      for (const col of rawCols) {
        if (columns.length >= QUOTAS.MAX_TABLE_COLUMNS) break;
        if (col && typeof col === "object" && !Array.isArray(col)) {
          const rec = col as Record<string, unknown>;
          const colKey = asString(rec.key);
          if (!colKey) continue;
          columns.push({
            key: colKey,
            label: asString(rec.label, colKey),
            align: rec.align === "right" ? "right" : "left",
          });
        }
      }
      const rawRows = Array.isArray(p.rows) ? p.rows : [];
      const rows = rawRows.slice(0, QUOTAS.MAX_TABLE_ROWS);
      const emptyText = asString(p.emptyText, "—");

      return (
        <div
          key={key}
          className="iui-table-wrap"
          role="region"
          aria-label={translator(ctx.locale)("Table")}
          tabIndex={0}
        >
          <table className="iui-table">
            <thead>
              <tr>
                {columns.map((col) => (
                  <th key={col.key} className={col.align === "right" ? "iui-align-right" : undefined}>
                    {col.label}
                  </th>
                ))}
              </tr>
            </thead>
            <tbody>
              {rows.length === 0 ? (
                <tr>
                  <td colSpan={Math.max(1, columns.length)} className="iui-table-empty">
                    {emptyText}
                  </td>
                </tr>
              ) : (
                rows.map((row, rowIndex) => {
                  const rec =
                    row && typeof row === "object" && !Array.isArray(row)
                      ? (row as Record<string, unknown>)
                      : {};
                  return (
                    <tr key={rowIndex}>
                      {columns.map((col) => {
                        const cell = rec[col.key];
                        const text =
                          typeof cell === "string" ||
                          (typeof cell === "number" && Number.isFinite(cell)) ||
                          typeof cell === "boolean"
                            ? String(cell)
                            : "";
                        return (
                          <td
                            key={col.key}
                            className={col.align === "right" ? "iui-align-right" : undefined}
                          >
                            {text}
                          </td>
                        );
                      })}
                    </tr>
                  );
                })
              )}
            </tbody>
          </table>
        </div>
      );
    }

    case "BarChart":
    case "LineChart":
    case "PieChart": {
      const title = asString(p.title);
      const unit = p.unit === undefined ? undefined : asString(p.unit);
      const ChartComp =
        el.type === "BarChart"
          ? BarChart
          : el.type === "LineChart"
            ? LineChart
            : PieChart;
      return (
        <ChartComp
          key={key}
          title={title}
          data={p.data as unknown as ChartProps["data"]}
          unit={unit || undefined}
          locale={ctx.locale}
        />
      );
    }
  }
}

export function renderVNode(
  node: VNode | null,
  ctx: RenderCtx,
  key = "root",
): ReactNode {
  if (node === null || node === undefined) return null;
  if (typeof node === "string" || typeof node === "number") return node;
  return renderElement(node, ctx, key);
}
