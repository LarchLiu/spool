import { Fragment, useEffect, useRef } from "react";
import MCP from "@lobehub/icons/es/MCP/components/Mono.js";
import {
  Bug,
  Goal,
  Lightbulb,
  Package,
  Repeat2,
  ScanSearch,
  ShieldCheck,
  Terminal,
  ChevronRight,
  BookOpen,
  ArrowLeft,
  Check,
  RefreshCw,
  Minimize2,
} from "lucide-react";
import type { MessageKey, Translator } from "./i18n";
import type { AgentCommand, LibrarySummary } from "./types";

function isNativePlanCommand(command: AgentCommand) {
  return command.argumentPolicy === "plan" || command.argumentPolicy === "optional_off" || !command.argumentPolicy;
}

function nativeControlTitle(command: AgentCommand, t: Translator) {
  if (command.executionMode === "operation") return t((command.displayName || "Compact context") as MessageKey);
  if (isNativePlanCommand(command)) return t("Plan mode");
  // 旧服务端没有展示名时，仍本地化已知命令；改名 producer 使用服务端的稳定展示名。
  const fallback = command.name === "permission" ? "Permission preset" : command.name === "feedback" ? "Feedback" : `/${command.name}`;
  return t((command.displayName || fallback) as MessageKey);
}

function nativeControlUsage(command: AgentCommand, t: Translator) {
  return `/${command.name}${command.argumentPolicy !== "none" && command.argumentHint ? ` ${t(command.argumentHint as MessageKey)}` : ""}`;
}

function nativeControlDescription(command: AgentCommand, t: Translator) {
  return isNativePlanCommand(command) ? t("Turn plan mode on") : t(command.description as MessageKey);
}

function nativeControlDetail(command: AgentCommand, t: Translator) {
  const usage = nativeControlUsage(command, t);
  const description = nativeControlDescription(command, t);
  return description ? `${usage} · ${description}` : usage;
}

export function SlashCommandMenu({
  t,
  onSelect,
  commands,
  activeIndex,
  onActiveIndex,
  wiki = false,
  message,
  nativeControls = false,
  preparation,
  mcps,
  onBack,
}: {
  t: Translator;
  commands: AgentCommand[];
  activeIndex: number;
  onActiveIndex: (index: number) => void;
  onSelect: (command: AgentCommand) => void;
  wiki?: boolean;
  message?: string;
  nativeControls?: boolean;
  preparation?: { pending: boolean; disabled: boolean; onPrepare: () => void };
  mcps?: {
    items: LibrarySummary[];
    selected: string[];
    defaults: string[];
    pending: boolean;
    onRestore: () => void;
    onDone: () => void;
  };
  onBack?: () => void;
}) {
  const active = useRef<HTMLButtonElement | null>(null);
  useEffect(() => {
    active.current?.scrollIntoView({ block: "nearest" });
  }, [activeIndex, commands, !!preparation]);
  return (
    <div
      className="slash-command-menu"
      id="slash-command-menu"
      role="listbox"
      aria-label={mcps ? t("MCPs") : wiki ? "Wiki" : t("Chat commands")}
      aria-multiselectable={mcps ? true : undefined}
    >
      {(wiki || mcps) && (
        <button
          type="button"
          aria-label={t("Back")}
          onMouseDown={(event) => event.preventDefault()}
          onClick={onBack}
        >
          <ArrowLeft size={14} aria-hidden="true" />
          <span>{mcps ? t("MCPs") : "Wiki"}</span>
        </button>
      )}
      {(message || !commands.length) && (
        <p className="slash-command-empty" role="status">
          {message || t("No matching agent commands")}
        </p>
      )}
      {commands.map((command, index) => (
        <Fragment key={command.name}>
          {command.kind === "skill" &&
            commands[index - 1]?.kind !== "skill" && (
              <div className="slash-command-group" role="presentation">
                {t("Skills")}
              </div>
            )}
          <button
            ref={index === activeIndex ? active : undefined}
            id={`slash-command-${index}`}
            data-command={command.name}
            title={nativeControls && command.kind === "control" ? nativeControlUsage(command, t) : `/${command.name}${command.argumentHint ? " " + command.argumentHint : ""}`}
            type="button"
            role="option"
            aria-selected={
              mcps
                ? mcps.selected.includes(command.pluginId || "")
                : index === activeIndex
            }
            data-active={mcps && index === activeIndex ? true : undefined}
            disabled={
              mcps
                ? mcps.pending ||
                  (!mcps.items.find((item) => item.id === command.pluginId)
                    ?.enabled &&
                    !mcps.selected.includes(command.pluginId || ""))
                : undefined
            }
            onMouseDown={(event) => event.preventDefault()}
            onMouseEnter={() => onActiveIndex(index)}
            onClick={() => onSelect(command)}
          >
            {nativeControls && command.kind === "control" ? (
              command.argumentPolicy === "goal_control" || command.argumentPolicy === "goal" ? (
                <Goal size={18} aria-hidden="true" />
              ) : command.executionMode === "operation" ? (
                <Minimize2 size={18} aria-hidden="true" />
              ) : isNativePlanCommand(command) ? (
                <Lightbulb size={18} aria-hidden="true" />
              ) : command.argumentPolicy === "optional_token" ? (
                <ShieldCheck size={18} aria-hidden="true" />
              ) : (
                <Terminal size={18} aria-hidden="true" />
              )
            ) : mcps || command.name === "mcps" ? (
              <MCP size={18} aria-hidden="true" focusable="false" />
            ) : command.name === "wiki" || wiki ? (
              <BookOpen size={18} aria-hidden="true" />
            ) : command.kind === "skill" ? (
              <Package size={18} aria-hidden="true" />
            ) : command.name === "goal" ? (
              <Goal size={18} aria-hidden="true" />
            ) : command.name === "plan" ? (
              <Lightbulb size={18} aria-hidden="true" />
            ) : command.name === "review" || command.name === "code-review" ? (
              <Bug size={18} aria-hidden="true" />
            ) : command.name === "loop" ? (
              <Repeat2 size={18} aria-hidden="true" />
            ) : command.name === "deep-research" ? (
              <ScanSearch size={18} aria-hidden="true" />
            ) : (
              <Terminal size={18} aria-hidden="true" />
            )}
            <span className="slash-command-content">
              <strong>
                {mcps
                  ? command.displayName
                  : nativeControls && command.kind === "control"
                    ? nativeControlTitle(command, t)
                    : command.name === "mcps"
                    ? t("MCPs")
                    : command.name === "wiki" || wiki
                      ? t((command.displayName || "Wiki") as MessageKey)
                      : command.kind === "skill"
                        ? command.displayName || command.name
                        : command.name === "goal"
                          ? t("Goal")
                          : command.name === "plan"
                            ? t("Plan mode")
                            : command.name === "review" ||
                                command.name === "code-review"
                              ? t("Code review")
                              : command.name === "loop"
                                ? t("Loop")
                                : command.name === "deep-research"
                                  ? t("Deep research")
                                  : `/${command.name}`}
              </strong>
              <small title={nativeControls && command.kind === "control" ? nativeControlDescription(command, t) : command.description}>
                {mcps &&
                !mcps.items.find((item) => item.id === command.pluginId)
                  ?.enabled
                  ? t("Unavailable")
                  : nativeControls && command.kind === "control"
                    ? nativeControlDetail(command, t)
                    : command.name === "mcps"
                    ? t("Select MCPs for this chat")
                    : command.name === "wiki" || wiki
                      ? t(command.description as MessageKey)
                      : command.name === "goal" && command.kind !== "skill"
                        ? t("Set a goal to keep pursuing")
                        : command.kind !== "skill" &&
                            (command.name === "review" ||
                              command.name === "code-review")
                          ? t(
                              "Review uncommitted changes or compare against a branch",
                            )
                          : command.kind !== "skill" && command.name === "plan"
                            ? t("Turn plan mode on")
                            : command.description}
              </small>
            </span>
            {mcps && (
              <>
                <small className="slash-command-source">
                  {t(
                    mcps.defaults.includes(command.pluginId || "")
                      ? "Project default"
                      : "Library",
                  )}
                </small>
                {mcps.selected.includes(command.pluginId || "") && (
                  <Check size={16} aria-hidden="true" />
                )}
              </>
            )}
            {!(nativeControls && command.kind === "control") && ["wiki", "mcps"].includes(command.name) && (
              <ChevronRight
                className="slash-command-next"
                size={15}
                aria-hidden="true"
              />
            )}
            {command.kind === "skill" &&
              (command.pluginId || command.scope) && (
                <small className="slash-command-source">
                  {command.scope &&
                    (command.scope === "user"
                      ? t("Personal")
                      : command.scope === "repo"
                        ? t("Project")
                        : command.scope === "library"
                          ? t("Library")
                          : command.scope === "admin"
                            ? t("Administrator")
                            : command.scope === "native"
                              ? t("Native")
                              : t("System"))}
                  {command.scope &&
                    command.pluginId &&
                    command.scope !== "library" &&
                    " · "}
                  {command.pluginId &&
                    command.scope !== "library" &&
                    t("From {plugin}", { plugin: command.pluginId })}
                </small>
              )}
          </button>
        </Fragment>
      ))}
      {preparation && (
        <button
          type="button"
          role="option"
          id={`slash-command-${commands.length}`}
          ref={activeIndex === commands.length ? active : undefined}
          aria-selected={activeIndex === commands.length}
          disabled={preparation.pending || preparation.disabled}
          onMouseDown={(event) => event.preventDefault()}
          onMouseEnter={() => onActiveIndex(commands.length)}
          onClick={preparation.onPrepare}
        >
          <RefreshCw size={18} aria-hidden="true" />
          <span className="slash-command-content">
            <strong>{t("Retry")}</strong>
          </span>
        </button>
      )}
      {mcps && (
        <div className="slash-command-mcp-footer">
          <button
            type="button"
            disabled={mcps.pending}
            onMouseDown={(event) => event.preventDefault()}
            onClick={mcps.onRestore}
          >
            {t("Restore project defaults")}
          </button>
          <button
            type="button"
            onMouseDown={(event) => event.preventDefault()}
            onClick={mcps.onDone}
          >
            {t("Done")}
          </button>
        </div>
      )}
    </div>
  );
}
