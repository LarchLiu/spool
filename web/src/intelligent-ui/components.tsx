import {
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
  Check,
  Info,
  TriangleAlert,
} from "lucide-react";
import { BarChart, LineChart, PieChart, type ChartProps } from "./charts.js";
import {
  HANDLER_MARKER,
  QUOTAS,
  isHandlerRef,
  normalizeRadioOptions,
  type RadioOption,
  type JsonValue,
  type VElement,
  type VNode,
} from "./protocol.js";
import {
  boundedInteger,
  clampNumber,
  normalizeCheckedValues,
  numberBounds,
  parseNumberDraft,
  stepNumber,
  textareaLimit,
} from "./form-values.js";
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
  sourceLabelId?: string;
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

/** 单行/多行输入共用 IME 草稿保护与确认协议。 */
function UIInput({
  label,
  value,
  placeholder,
  multiline = false,
  rows = 4,
  maxLength,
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
  multiline?: boolean;
  rows?: number;
  maxLength?: number;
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
    const seq = dispatchRef.current(currentHandlerId, [next], {
      continuous: true,
    });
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
      composingRef.current = false;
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
        (pendingSeqRef.current > 0 &&
          (lastDroppedSeq === pendingSeqRef.current ||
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
  const Editor = multiline ? "textarea" : "input";

  return (
    <div className="iui-field">
      {label && (
        <label htmlFor={id} className="iui-label">
          {label}
        </label>
      )}
      <Editor
        id={id}
        type={multiline ? undefined : "text"}
        rows={multiline ? rows : undefined}
        maxLength={maxLength}
        className={multiline ? "iui-input iui-textarea" : "iui-input"}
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
          const next =
            maxLength === undefined
              ? e.currentTarget.value
              : e.currentTarget.value.slice(0, maxLength);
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
            const dropped =
              pendingSeqRef.current > 0 &&
              (lastDroppedSeq === pendingSeqRef.current ||
                droppedEventSeqs?.includes(pendingSeqRef.current));
            if (next !== lastSentValueRef.current || dropped) commit(next);
            else resetDraft();
            return;
          }
          commit(next);
        }}
        onChange={(e) => {
          const next =
            maxLength === undefined || composingRef.current
              ? e.target.value
              : e.target.value.slice(0, maxLength);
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
  sourceLabelId,
}: {
  label: string;
  value: string;
  options: Array<{ label: string; value: string }>;
  disabled: boolean;
  handlerId: string | null;
  dispatch: DispatchEventFn;
  sourceLabelId?: string;
}) {
  const label = selectionLabel || "Select";
  const id = useId();
  const field = useRef<HTMLDivElement>(null);
  const trigger = useRef<HTMLButtonElement>(null);
  const list = useRef<HTMLUListElement>(null);
  const focusedOption = useRef<HTMLButtonElement | null>(null);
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
    if (
      optionBox.top < listBox.top ||
      optionBox.height > list.current.clientHeight
    )
      list.current.scrollTop += optionBox.top - listBox.top;
    else if (optionBox.bottom > listBox.bottom)
      list.current.scrollTop += optionBox.bottom - listBox.bottom;
  };
  const close = (restoreFocus = false) => {
    setOpen(false);
    if (restoreFocus) trigger.current?.focus({ preventScroll: true });
  };

  useLayoutEffect(() => {
    if (!open || disabledControl) {
      focusedOption.current = null;
      return;
    }
    // 保留仍在列表内的焦点，只在首次打开或聚焦项被移除时恢复。
    if (list.current?.contains(document.activeElement)) return;
    const previous = focusedOption.current;
    if (previous?.isConnected) return;
    if (previous && document.activeElement !== document.body) return;
    const available = availableOptions();
    focusOption(
      initial.current === "last"
        ? available.at(-1)
        : available.find(
            (option) => option.getAttribute("aria-selected") === "true",
          ) || available[0],
    );
  }, [open, disabledControl, options]);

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
        aria-describedby={[`${id}-value`, sourceLabelId].filter(Boolean).join(" ")}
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
          <ul
            ref={list}
            id={id}
            role="listbox"
            aria-label={label}
            aria-describedby={sourceLabelId}
            className="iui-select-options"
            onKeyDown={navigate}
            onFocus={(event) => {
              const target = event.target as HTMLElement;
              if (target.matches('[role="option"]'))
                focusedOption.current = target as HTMLButtonElement;
            }}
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
                  <span>{option.label}</span>
                  {option.value === value && (
                    <Check size={14} aria-hidden="true" />
                  )}
                </button>
              </li>
            ))}
          </ul>
        </div>
      )}
    </div>
  );
}

/** 离散选择最多一笔在途事件；确认前防重复，失败不自动重放。 */
function useDiscreteChoice<T extends JsonValue>(
  value: T,
  handlerId: string | null,
  ctx: RenderCtx,
) {
  const [pending, setPending] = useState<{ seq: number; value: T } | null>(
    null,
  );
  const pendingRef = useRef<typeof pending>(null);
  const [rejected, setRejected] = useState(false);
  const epoch = useRef(ctx.runtimeEpoch);
  useEffect(() => {
    const current = pendingRef.current;
    const restarted = epoch.current !== ctx.runtimeEpoch;
    epoch.current = ctx.runtimeEpoch;
    if (!current) return;
    const refused =
      ctx.rejectedEventSeqs?.includes(current.seq) ||
      ctx.droppedEventSeqs?.includes(current.seq) ||
      ctx.lastDroppedSeq === current.seq;
    if (restarted || refused || ctx.lastAckSeq >= current.seq) {
      if (restarted || refused) setRejected(true);
      pendingRef.current = null;
      setPending(null);
    }
  }, [
    ctx.runtimeEpoch,
    ctx.lastAckSeq,
    ctx.lastDroppedSeq,
    ctx.droppedEventSeqs,
    ctx.rejectedEventSeqs,
  ]);
  return {
    value: pending ? pending.value : value,
    busy: pending !== null,
    rejected,
    clearRejected() {
      setRejected(false);
    },
    choose(next: T) {
      if (!handlerId || pendingRef.current || next === value) return;
      setRejected(false);
      const seq = ctx.dispatch(handlerId, [next]);
      if (seq === null) {
        setRejected(true);
        return;
      }
      const operation = { seq, value: next };
      pendingRef.current = operation;
      setPending(operation);
    },
  };
}

function UIBooleanChoice({
  kind,
  label,
  checked,
  disabled,
  handlerId,
  ctx,
}: {
  kind: "Checkbox" | "Switch";
  label: string;
  checked: boolean;
  disabled: boolean;
  handlerId: string | null;
  ctx: RenderCtx;
}) {
  const id = useId();
  const choice = useDiscreteChoice(checked, handlerId, ctx);
  const blocked = disabled || !handlerId;
  return (
    <div className="iui-field">
      <button
        type="button"
        role={kind === "Switch" ? "switch" : "checkbox"}
        className={`iui-choice iui-${kind === "Switch" ? "switch" : "checkbox"}`}
        aria-checked={choice.value}
        aria-disabled={blocked || choice.busy}
        aria-busy={choice.busy || undefined}
        aria-describedby={choice.rejected ? `${id}-feedback` : undefined}
        disabled={blocked}
        onClick={() => {
          if (!blocked) choice.choose(!choice.value);
        }}
      >
        <span className="iui-choice-mark" aria-hidden="true">
          {kind === "Checkbox" && choice.value && (
            <Check size={14} strokeWidth={3} />
          )}
          {kind === "Switch" && <span className="iui-switch-thumb" />}
        </span>
        <span className="iui-choice-label">{label}</span>
      </button>
      {choice.rejected && (
        <InputFeedback id={`${id}-feedback`} locale={ctx.locale} />
      )}
    </div>
  );
}

function UIRadioGroup({
  segmented = false,
  label,
  value,
  options,
  disabled,
  handlerId,
  ctx,
}: {
  label: string;
  value: string;
  options: RadioOption[];
  segmented?: boolean;
  disabled: boolean;
  handlerId: string | null;
  ctx: RenderCtx;
}) {
  const id = useId();
  const group = useRef<HTMLDivElement>(null);
  const choice = useDiscreteChoice(value, handlerId, ctx);
  const blocked = disabled || !handlerId || !options.length;
  const selected = options.findIndex((option) => option.value === choice.value);
  return (
    <div className="iui-field">
      <span id={`${id}-label`} className="iui-label">
        {label}
      </span>
      <div
        ref={group}
        role="radiogroup"
        aria-labelledby={`${id}-label`}
        aria-disabled={blocked || choice.busy}
        aria-busy={choice.busy || undefined}
        aria-describedby={choice.rejected ? `${id}-feedback` : undefined}
        className={
          segmented ? "iui-radio-group iui-segmented" : "iui-radio-group"
        }
        onKeyDown={(event) => {
          if (
            event.nativeEvent.isComposing ||
            event.altKey ||
            event.ctrlKey ||
            event.metaKey
          )
            return;
          const direction = ["ArrowRight", "ArrowDown"].includes(event.key)
            ? 1
            : ["ArrowLeft", "ArrowUp"].includes(event.key)
              ? -1
              : 0;
          if (!direction && event.key !== "Home" && event.key !== "End") return;
          event.preventDefault();
          event.stopPropagation();
          if (blocked || choice.busy) return;
          const buttons = [
            ...(group.current?.querySelectorAll<HTMLButtonElement>(
              '[role="radio"]',
            ) ?? []),
          ];
          const target = (event.target as Element | null)?.closest<HTMLButtonElement>(
            '[role="radio"]',
          );
          const index = target ? buttons.indexOf(target) : -1;
          const current = index >= 0 ? index : selected >= 0 ? selected : 0;
          const next =
            event.key === "Home"
              ? 0
              : event.key === "End"
                ? options.length - 1
                : (current + direction + options.length) % options.length;
          buttons[next]?.focus({ preventScroll: true });
          choice.choose(options[next].value);
        }}
      >
        {options.map((option, index) => (
          <button
            key={option.value}
            type="button"
            role="radio"
            className="iui-choice iui-radio"
            tabIndex={index === (selected < 0 ? 0 : selected) ? 0 : -1}
            aria-checked={option.value === choice.value}
            aria-disabled={blocked || choice.busy}
            disabled={blocked}
            onClick={() => {
              if (!blocked) choice.choose(option.value);
            }}
          >
            {!segmented && (
              <span className="iui-choice-mark" aria-hidden="true" />
            )}
            <span className="iui-choice-label">{option.label}</span>
          </button>
        ))}
      </div>
      {choice.rejected && (
        <InputFeedback id={`${id}-feedback`} locale={ctx.locale} />
      )}
    </div>
  );
}

function UICheckboxGroup({
  label,
  value,
  options,
  maxSelected,
  disabled,
  handlerId,
  ctx,
}: {
  label: string;
  value: string[];
  options: RadioOption[];
  maxSelected: number;
  disabled: boolean;
  handlerId: string | null;
  ctx: RenderCtx;
}) {
  const id = useId();
  const choice = useDiscreteChoice(value, handlerId, ctx);
  const selected = normalizeCheckedValues(choice.value, options);
  const blocked = disabled || !handlerId || !options.length;
  return (
    <div className="iui-field">
      <span id={`${id}-label`} className="iui-label">
        {label}
      </span>
      <div
        role="group"
        aria-labelledby={`${id}-label`}
        aria-disabled={blocked || choice.busy}
        aria-busy={choice.busy || undefined}
        aria-describedby={choice.rejected ? `${id}-feedback` : undefined}
        className="iui-radio-group iui-checkbox-group"
      >
        {options.map((option) => {
          const checked = selected.includes(option.value);
          const limited = !checked && selected.length >= maxSelected;
          return (
            <button
              key={option.value}
              type="button"
              role="checkbox"
              className="iui-choice iui-checkbox"
              aria-checked={checked}
              aria-disabled={blocked || choice.busy || limited}
              disabled={blocked || limited}
              onClick={() => {
                if (blocked || limited) return;
                const next = checked
                  ? selected.filter((item) => item !== option.value)
                  : [...selected, option.value];
                choice.choose(normalizeCheckedValues(next, options));
              }}
            >
              <span className="iui-choice-mark" aria-hidden="true">
                {checked && <Check size={14} strokeWidth={3} />}
              </span>
              <span className="iui-choice-label">{option.label}</span>
            </button>
          );
        })}
      </div>
      {choice.rejected && (
        <InputFeedback id={`${id}-feedback`} locale={ctx.locale} />
      )}
    </div>
  );
}

/** 数值输入保留中间草稿，只在 Enter/失焦或显式增减时提交有限数值/null。 */
function UINumberInput({
  label,
  value,
  min,
  max,
  step,
  placeholder,
  disabled,
  handlerId,
  ctx,
}: {
  label: string;
  value: number | null;
  min?: number;
  max?: number;
  step: number;
  placeholder: string;
  disabled: boolean;
  handlerId: string | null;
  ctx: RenderCtx;
}) {
  const id = useId();
  const choice = useDiscreteChoice(value, handlerId, ctx);
  const [draft, setDraft] = useState<string | null>(null);
  const [invalid, setInvalid] = useState(false);
  const composing = useRef(false);
  const epoch = useRef(ctx.runtimeEpoch);
  const blocked = disabled || !handlerId;
  const bounds = numberBounds(min, max);
  useEffect(() => {
    if (epoch.current !== ctx.runtimeEpoch) {
      epoch.current = ctx.runtimeEpoch;
      composing.current = false;
      setDraft(null);
    }
    if (blocked) setDraft(null);
  }, [ctx.runtimeEpoch, blocked]);
  const submit = () => {
    if (blocked || choice.busy || composing.current || draft === null) return;
    const parsed = parseNumberDraft(draft, bounds);
    setDraft(null);
    choice.clearRejected();
    setInvalid(!parsed.ok);
    if (parsed.ok) choice.choose(parsed.value);
  };
  const display =
    draft !== null ? draft : choice.value === null ? "" : String(choice.value);
  return (
    <div className="iui-field">
      <label htmlFor={id} className="iui-label">
        {label}
      </label>
      <input
        id={id}
        type="text"
        inputMode="decimal"
        role="spinbutton"
        className="iui-input"
        value={display}
        placeholder={placeholder}
        maxLength={128}
        disabled={blocked}
        readOnly={choice.busy}
        aria-valuenow={choice.value ?? undefined}
        aria-valuemin={bounds.min}
        aria-valuemax={bounds.max}
        aria-busy={choice.busy || undefined}
        aria-disabled={blocked || choice.busy}
        aria-invalid={invalid || undefined}
        aria-describedby={
          invalid || choice.rejected ? `${id}-feedback` : undefined
        }
        onChange={(event) => {
          if (blocked || choice.busy) return;
          setDraft(event.currentTarget.value.slice(0, 128));
          setInvalid(false);
          choice.clearRejected();
        }}
        onCompositionStart={() => {
          composing.current = true;
          choice.clearRejected();
        }}
        onCompositionEnd={() => {
          composing.current = false;
        }}
        onBlur={submit}
        onKeyDown={(event) => {
          if (composing.current || event.nativeEvent.isComposing) return;
          if (event.key === "Enter") {
            event.preventDefault();
            event.stopPropagation();
            submit();
          } else if (event.key === "Escape") {
            event.preventDefault();
            event.stopPropagation();
            setDraft(null);
            setInvalid(false);
            choice.clearRejected();
          } else if (
            (event.key === "ArrowUp" || event.key === "ArrowDown") &&
            !event.altKey &&
            !event.ctrlKey &&
            !event.metaKey
          ) {
            event.preventDefault();
            event.stopPropagation();
            if (blocked || choice.busy) return;
            choice.clearRejected();
            const parsed = parseNumberDraft(display, bounds);
            if (!parsed.ok) {
              setDraft(null);
              setInvalid(true);
              return;
            }
            const next = stepNumber(
              parsed.value ?? 0,
              event.key === "ArrowUp" ? step : -step,
            );
            if (!Number.isFinite(next)) {
              setDraft(null);
              setInvalid(true);
              return;
            }
            setDraft(null);
            setInvalid(false);
            choice.choose(clampNumber(next, bounds));
          }
        }}
      />
      {invalid ? (
        <span
          id={`${id}-feedback`}
          className="iui-field-feedback"
          role="status"
        >
          {translator(ctx.locale)(
            "Enter a finite number or leave this field empty.",
          )}
        </span>
      ) : (
        choice.rejected && (
          <InputFeedback id={`${id}-feedback`} locale={ctx.locale} />
        )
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
          sourceLabelId={ctx.sourceLabelId}
        />
      );
    }

    case "RadioGroup":
    case "Segmented": {
      return (
        <UIRadioGroup
          key={`${key}:${el.type}`}
          segmented={el.type === "Segmented"}
          label={
            asString(p.label).trim() ||
            translator(ctx.locale)(
              el.type === "Segmented"
                ? "Interactive segmented control"
                : "Interactive radio group",
            )
          }
          value={asString(p.value)}
          options={normalizeRadioOptions(
            p.options,
            el.type === "Segmented"
              ? QUOTAS.MAX_SEGMENTED_OPTIONS
              : QUOTAS.MAX_RADIO_OPTIONS,
          )}
          disabled={asBoolean(p.disabled)}
          handlerId={getHandlerId(p, "onChange")}
          ctx={ctx}
        />
      );
    }

    case "Checkbox":
    case "Switch": {
      return (
        <UIBooleanChoice
          key={`${key}:${el.type}`}
          kind={el.type}
          label={
            asString(p.label).trim() ||
            plainTextFromChildren(el.children).trim() ||
            translator(ctx.locale)(
              el.type === "Checkbox"
                ? "Interactive checkbox"
                : "Interactive switch",
            )
          }
          checked={asBoolean(p.checked)}
          disabled={asBoolean(p.disabled)}
          handlerId={getHandlerId(p, "onChange")}
          ctx={ctx}
        />
      );
    }

    case "CheckboxGroup": {
      const options = normalizeRadioOptions(p.options, QUOTAS.MAX_CHECKBOX_OPTIONS);
      return (
        <UICheckboxGroup
          key={`${key}:CheckboxGroup`}
          label={
            asString(p.label).trim() ||
            translator(ctx.locale)("Interactive checkbox group")
          }
          value={normalizeCheckedValues(p.value, options)}
          options={options}
          maxSelected={boundedInteger(
            p.maxSelected, QUOTAS.MAX_CHECKBOX_OPTIONS, 0, QUOTAS.MAX_CHECKBOX_OPTIONS,
          )}
          disabled={asBoolean(p.disabled)}
          handlerId={getHandlerId(p, "onChange")}
          ctx={ctx}
        />
      );
    }

    case "NumberInput": {
      return (
        <UINumberInput
          key={`${key}:NumberInput`}
          label={
            asString(p.label).trim() ||
            translator(ctx.locale)("Interactive number input")
          }
          value={typeof p.value === "number" && Number.isFinite(p.value) ? p.value : null}
          {...numberBounds(p.min, p.max)}
          step={asNumber(p.step, 1) > 0 ? asNumber(p.step, 1) : 1}
          placeholder={asString(p.placeholder)}
          disabled={asBoolean(p.disabled)}
          handlerId={getHandlerId(p, "onChange")}
          ctx={ctx}
        />
      );
    }

    case "Input":
    case "Textarea": {
      return (
        <UIInput
          key={`${key}:${el.type}`}
          label={
            asString(p.label).trim() || translator(ctx.locale)(
              el.type === "Textarea" ? "Interactive text area" : "Interactive input",
            )
          }
          value={asString(p.value)}
          multiline={el.type === "Textarea"}
          rows={boundedInteger(p.rows, 4, 2, 12)}
          maxLength={el.type === "Textarea" ? textareaLimit(p.maxLength) : undefined}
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
