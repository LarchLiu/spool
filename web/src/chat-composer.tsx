import {
  useEffect,
  useLayoutEffect,
  useRef,
  useState,
  type CSSProperties,
  type ComponentProps,
  type ComponentPropsWithRef,
  type ReactNode,
} from "react";
import { ChevronDown, Plus } from "lucide-react";
import { AutosizeTextarea } from "./autosize-textarea";
import { ComposerScreenshot } from "./composer-screenshot";
import { AgentModelMenu } from "./agent-model-menu";
import { agentConfigModelLabel, agentConfigThinkingLabel } from "./agent-config-controls";
import { AgentIcon } from "./agent-icon";
import { supportsAgentConfig } from "./agent-presentation";
import { effortLabel, type Translator } from "./i18n";
import { composerEnterAction, inputMethodKey } from "./queued-messages";

/** Shared composer surface, input behavior and controls for project conversations. */
export function ChatComposer({
  className = "",
  ...props
}: ComponentPropsWithRef<"form">) {
  return <form {...props} className={`composer ${className}`.trim()} />;
}

export function ChatComposerInput({
  onKeyDown,
  onSubmitAction,
  ...props
}: ComponentProps<typeof AutosizeTextarea> & {
  onSubmitAction: (steer: boolean) => void;
}) {
  return (
    <AutosizeTextarea
      maxLength={131072}
      {...props}
      onKeyDown={(event) => {
        if (inputMethodKey(event.nativeEvent)) return;
        onKeyDown?.(event);
        if (event.defaultPrevented) return;
        const action = composerEnterAction(
          event.nativeEvent,
          matchMedia("(pointer: coarse)").matches,
        );
        if (action) {
          event.preventDefault();
          onSubmitAction(action === "steer");
        }
      }}
    />
  );
}

export function ChatComposerControls({
  tools,
  actions,
}: {
  tools?: ReactNode;
  actions: ReactNode;
}) {
  return (
    <div className="composer-bottom">
      <div className="composer-tools">{tools}</div>
      <div className="composer-actions">{actions}</div>
    </div>
  );
}

export function ComposerAttachmentTools({
  enabled,
  context,
  onFiles,
  onError,
  onComplete,
  t,
  children,
}: {
  enabled: boolean;
  context: string;
  onFiles: (files: File[]) => void;
  onError: (message: string) => void;
  onComplete: () => void;
  t: Translator;
  children?: ReactNode;
}) {
  const input = useRef<HTMLInputElement>(null);
  return (
    <>
      <input
        ref={input}
        type="file"
        multiple
        hidden
        aria-label={t("Add files or images")}
        onChange={(event) => {
          const files = [...(event.target.files || [])];
          event.target.value = "";
          onFiles(files);
        }}
      />
      <button
        type="button"
        className="icon attachment-add"
        aria-label={t("Add files or images")}
        title={t("Add files or images")}
        disabled={!enabled}
        onClick={() => input.current?.click()}
      >
        <Plus size={20} />
      </button>
      <ComposerScreenshot
        enabled={enabled}
        context={context}
        onFiles={onFiles}
        onError={onError}
        onComplete={onComplete}
        t={t}
      />
      {children}
    </>
  );
}

export function ComposerModelPicker({
  open,
  onOpen,
  disabled,
  ...props
}: Omit<ComponentProps<typeof AgentModelMenu>, "inline" | "selection"> & {
  selection: NonNullable<ComponentProps<typeof AgentModelMenu>["selection"]>;
  open: boolean;
  onOpen: (open: boolean) => void;
  disabled: boolean;
}) {
  const root = useRef<HTMLDivElement>(null);
  const [menuStyle, setMenuStyle] = useState<CSSProperties>();
  // 浮层位置在打开时确定，摘要仍按内容自然测宽；改名或改思考等级不移动浮层。
  useLayoutEffect(() => {
    if (!open) { setMenuStyle(undefined); return; }
    const position = () => {
      const anchor = root.current?.getBoundingClientRect();
      const menu = root.current?.querySelector<HTMLElement>(".model-popover");
      if (!anchor || !menu) return;
      const width = menu.getBoundingClientRect().width;
      setMenuStyle({ position: "fixed", right: "auto", left: Math.max(16, Math.min(anchor.right - width, window.innerWidth - width - 16)),
        bottom: window.innerHeight - anchor.top + 13 });
    };
    position();
    window.addEventListener("resize", position);
    window.addEventListener("scroll", position);
    return () => { window.removeEventListener("resize", position); window.removeEventListener("scroll", position); };
  }, [open]);
  useEffect(() => {
    if (!open) return;
    const click = (event: PointerEvent) => {
      if (!root.current?.contains(event.target as Node)) onOpen(false);
    };
    const key = (event: KeyboardEvent) => {
      if (event.key === "Escape") { onOpen(false); root.current?.querySelector("button")?.focus(); }
    };
    document.addEventListener("pointerdown", click);
    document.addEventListener("keydown", key);
    return () => {
      document.removeEventListener("pointerdown", click);
      document.removeEventListener("keydown", key);
    };
  }, [open, onOpen]);
  const { selection, t } = props;
  const usesAgentConfig = supportsAgentConfig(selection.backend);
  const model = !usesAgentConfig ? props.agents
    .find((a) => a.backend === selection.backend)
    ?.catalog.models?.find((m) => m.model === selection.model) : undefined;
  const name = usesAgentConfig ? agentConfigModelLabel(props.agentConfig, t, selection.backend) : model?.displayName || selection.model || t("CLI default");
  const effort = selection.backend === "deepseek-harness" ? agentConfigThinkingLabel(props.agentConfig, t, selection.backend)
    : !usesAgentConfig && selection.effort ? effortLabel(selection.effort, t) : "";
  return (
    <div className="model-picker" data-config-backend={selection.backend} ref={root}>
      <button
        className="picker-summary"
        type="button"
        aria-label={t("Choose agent and model")}
        title={`${name}${effort ? ` · ${effort}` : ""}`}
        aria-expanded={open}
        disabled={disabled || selection.backend !== "deepseek-harness" && props.agentConfig?.saving}
        onClick={() => onOpen(!open)}
      >
        <AgentIcon backend={selection.backend} size={14} />
        <span>{name}</span>
        {effort && <span>· {effort}</span>}
        <ChevronDown size={12} />
      </button>
      {open && <AgentModelMenu {...props} style={menuStyle} />}
    </div>
  );
}
