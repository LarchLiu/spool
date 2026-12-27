import {
  useEffect,
  useId,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
  type ReactNode,
} from "react";
import { BookOpen, CornerDownRight, ListEnd, MessageCircle, Plus, ShieldCheck, SquarePen, Trash2, X } from "lucide-react";
import type { Components } from "react-markdown";
import { ApprovalCard } from "../approval-card";
import { nativeAgent } from "../agent-presentation";
import {
  ChatComposer,
  ChatComposerInput,
  ChatComposerControls,
  ComposerAttachmentTools,
  ComposerModelPicker,
} from "../chat-composer";
import { ComposerSendButton } from "../composer-send-button";
import { ChatStatusIndicator } from "../chat-status-indicator";
import { prependHistory, reconcile } from "../chat-state";
import { ErrorNotice, TurnError } from "../turn-error";
import { CustomSelect } from "../custom-select";
import { AttachmentCards, ImagePreview } from "../attachments";
import {
  pasteAttachments,
  prepareAttachments,
  releaseAttachments,
  validateAttachments,
  type DraftAttachment,
} from "../attachment-selection";
import { useAttachmentDrop } from "../use-attachment-drop";
import {
  PermissionPicker,
  PermissionStatus,
  usePermissionModes,
} from "../permission-picker";
import {
  chatSelection,
  chooseModel,
  ModelSelectionMemory,
  type ModelSelection,
} from "../model-selection";
import type { MessageKey } from "../i18n";
import { MarkdownMessage } from "../markdown-message";
import {
  floatingWindowEdges,
  type FloatingWindowBounds,
} from "../floating-window";
import { useFloatingWindow } from "../use-floating-window";
import type { Agent, Attachment, Chat } from "../types";
import { wikiQuestionSubmission, type WikiHost } from "./host";
import { evidenceMarkdown } from "./model";
import { wikiQuestionMessages, wikiQuestionText } from "./question-messages";
import { DeliveryStatus } from "../message-delivery";
import { getIntelligentUIRuntimeHost } from "../intelligent-ui/runtime-host";
import { APIError } from "../api";
import { cancelTypographyScroll, protectTypographyScroll } from "../typography-layout";

type Props = {
  host: WikiHost;
  open: boolean;
  document?: { path: string; title: string };
  revision: string;
  initialChatID?: string;
  components: Components;
  conversationPicker?: ReactNode;
  onClose: () => void;
  onChatChange: (id: string | undefined, title?: string) => void;
};

export function WikiQuestionWindow(props: Props) {
  // 换宿主或恢复目标即撤销旧异步请求与私有快照，不把旧对话带到新身份。
  const identity = JSON.stringify([props.host.server, props.host.account, props.host.project, props.initialChatID]);
  return <WikiQuestionWindowContent key={identity} {...props} />;
}

function WikiQuestionWindowContent({
  host,
  open,
  document: currentDocument,
  revision,
  initialChatID,
  components,
  conversationPicker,
  onClose,
  onChatChange,
}: Props) {
  const { t } = host;
  const dialog = useRef<HTMLDialogElement>(null),
    log = useRef<HTMLDivElement>(null),
    olderButton = useRef<HTMLButtonElement>(null);
  const [bounds, setBounds] = useState<FloatingWindowBounds | null>(null);
  const floating = useFloatingWindow(bounds, setBounds);
  const [agents, setAgents] = useState<Agent[]>([]),
    [canAsk, setCanAsk] = useState(false);
  const [wikiSteering, setWikiSteering] = useState(false);
  const [selection, setSelection] = useState<ModelSelection>({
    backend: "codex",
    model: "",
    effort: "",
  });
  const [modelMemory] = useState(() => new ModelSelectionMemory());
  const [picker, setPicker] = useState(false),
    [permissionOpen, setPermissionOpen] = useState(false);
  const [files, setFiles] = useState<DraftAttachment[]>([]),
    [preparingFiles, setPreparingFiles] = useState(false);
  const filesRef = useRef(files);
  filesRef.current = files;
  const [preview, setPreview] = useState<{
    file: Attachment;
    url: string;
    chatID?: string;
  } | null>(null);
  const draftEpoch = useRef(0),
    preparing = useRef(false);
  const [scope, setScope] = useState("document");
  const [chatID, setChatID] = useState(initialChatID);
  const restoredSelection = useRef(initialChatID);
  const [chat, setChat] = useState<Chat | null>(null),
    [draft, setDraft] = useState("");
  const historyCursor = useRef(chat?.history?.before);
  historyCursor.current = chat?.history?.before;
  const [historyLoad, setHistoryLoad] = useState<"idle" | "loading" | "failed">(
    "idle",
  );
  const olderRequest = useRef<AbortController | null>(null);
  const historyAnchor = useRef<{
    id: string;
    next?: string;
    top: number;
    height: number;
    restoreFocus: boolean;
  } | null>(null);
  const [busy, setBusy] = useState(false),
    [error, setError] = useState("");
  const [uiRevoked, setUIRevoked] = useState(false);
  useEffect(() => {
    const revoke = () => {
      setUIRevoked(true);
      setChat(null);
      mutation.current++;
    };
    window.addEventListener("auth-expired", revoke);
    return () => window.removeEventListener("auth-expired", revoke);
  }, []);
  const [composing, setComposing] = useState(false);
  const active = useRef(true),
    mutation = useRef(0),
    sending = useRef(false),
    stick = useRef(true);
  useEffect(() => {
    const scroller = log.current;
    if (!open || !scroller) return;
    return protectTypographyScroll(scroller, () => stick.current, () => dialog.current?.open === true);
  }, [open, chatID]);
  useEffect(() => {
    active.current = true;
    return () => {
      active.current = false;
      olderRequest.current?.abort();
      releaseAttachments(filesRef.current);
    };
  }, []);
  useLayoutEffect(() => {
    if (open) {
      dialog.current?.show();
      dialog.current
        ?.querySelector<HTMLTextAreaElement>("textarea:not(:disabled)")
        ?.focus({ preventScroll: true });
    } else {
      dialog.current?.close();
      setPicker(false);
      setPermissionOpen(false);
      setPreview(null);
    }
  }, [open]);
  useEffect(() => {
    if (!open) return;
    const controller = new AbortController();
    void host.questions
      .agents(controller.signal)
      .then((value) => {
        if (controller.signal.aborted) return;
        const available = value.agents.filter((a) => (nativeAgent(a.backend) || a.backend === "deepseek-harness") && a.enabled && a.installed);
        setAgents(available);
        setCanAsk(value.can_ask);
        setWikiSteering(value.wiki_steering === true);
        setSelection((previous) => {
          if (
            previous.model &&
            available.some((a) => a.backend === previous.backend)
          )
            return previous;
          const a =
            available.find((a) => a.backend === previous.backend) ||
            available[0];
          return a
            ? chooseModel(
                a,
                a.catalog.defaultModel || a.catalog.models?.[0]?.model || "",
              )
            : previous;
        });
      })
      .catch((e) => {
        if (!controller.signal.aborted) {
          if (e instanceof APIError && [401, 403].includes(e.status)) {
            setUIRevoked(true);
            setChat(null);
          }
          setError(e.message);
        }
      });
    return () => controller.abort();
  }, [host.questions, open]);
  useEffect(() => {
    if (!open || !chatID || uiRevoked) return;
    const controller = new AbortController();
    let timer: ReturnType<typeof setTimeout>;
    const poll = async () => {
      const version = mutation.current;
      try {
        const value = await host.questions.read(chatID, controller.signal);
        if (
          !controller.signal.aborted &&
          version === mutation.current &&
          !sending.current
        ) {
          if (value.id !== chatID || value.project_id !== host.project) {
            setUIRevoked(true);
            setChat(null);
            throw new Error(t("Loading conversation…"));
          }
          setUIRevoked(false);
          if (restoredSelection.current === value.id) {
            setSelection(chatSelection([], value));
            restoredSelection.current = undefined;
          }
          setChat((previous) => reconcile(previous, value));
        }
      } catch (e) {
        if (
          !controller.signal.aborted &&
          version === mutation.current &&
          !sending.current
        ) {
          if (e instanceof APIError && [401, 403, 404].includes(e.status)) {
            setUIRevoked(true);
            setChat(null);
          }
          setError((e as Error).message);
        }
      } finally {
        if (!controller.signal.aborted) timer = setTimeout(poll, 1000);
      }
    };
    void poll();
    return () => {
      controller.abort();
      clearTimeout(timer);
    };
  }, [host.questions, host.project, open, chatID, t, uiRevoked]);
  const messages = useMemo(() => wikiQuestionMessages(chat), [chat]);
  const turn = chat?.turns?.at(-1),
    running = chat?.status === "running";
  const instanceID = useId();
  const uiScopePrefix = JSON.stringify(["wiki-question", host.server, host.account, host.project, instanceID, chatID]);
  const uiEnabled = open && !uiRevoked && !!chat && chat.id === chatID && chat.project_id === host.project;
  const assistantDisplay = useMemo(
    () =>
      new Map(
        messages.flatMap((message) =>
          message.role === "assistant"
            ? [
                [
                  message.id,
                  {
                    markdown: evidenceMarkdown(message.text),
                    intelligentUI:
                      uiEnabled && message.interactive
                        ? {
                            enabled: true,
                            scopeId: JSON.stringify([
                              uiScopePrefix,
                              message.interactive.turn,
                              message.interactive.boundary,
                            ]),
                            streaming: message.interactive.streaming,
                            allowEOFClose: message.interactive.allowEOFClose,
                            locale: host.locale,
                            sourceKind: "ai" as const,
                          }
                        : undefined,
                  },
                ] as const,
              ]
            : [],
        ),
      ),
    [messages, uiEnabled, uiScopePrefix, host.locale],
  );
  const uiScopes = useRef(new Set<string>());
  useLayoutEffect(() => {
    const activeScopes = new Set(
      [...assistantDisplay.values()].flatMap((entry) =>
        entry.intelligentUI ? [entry.intelligentUI.scopeId] : [],
      ),
    );
    const runtime = getIntelligentUIRuntimeHost();
    for (const scope of uiScopes.current) {
      if (!activeScopes.has(scope)) runtime.disposeScope(scope);
    }
    uiScopes.current = activeScopes;
  }, [assistantDisplay]);
  useLayoutEffect(() => () => {
    const runtime = getIntelligentUIRuntimeHost();
    for (const scope of uiScopes.current) runtime.disposeScope(scope);
    uiScopes.current.clear();
  }, []);
  const connecting = !!chatID && !chat;
  const recovering = chat?.agent_state?.status === "recovering";
  const canSupplement = wikiSteering && chat?.backend === "deepseek-harness";
  const title = chat?.title;
  const onChatChangeRef = useRef(onChatChange);
  onChatChangeRef.current = onChatChange;
  useLayoutEffect(
    () => onChatChangeRef.current(chatID, title),
    [chatID, title],
  );
  useLayoutEffect(() => {
    const element = log.current;
    if (!open || !element) return;
    const anchor = historyAnchor.current;
    if (anchor && anchor.id !== chat?.history?.before) {
      historyAnchor.current = null;
      if (anchor.next === chat?.history?.before) {
        element.scrollTop = anchor.top + element.scrollHeight - anchor.height;
        if (
          anchor.restoreFocus &&
          !chat?.history?.has_more &&
          document.activeElement === document.body
        )
          element.focus({ preventScroll: true });
        return;
      }
    }
    if (stick.current) {
      element.scrollTop = element.scrollHeight;
    }
  }, [messages, open, turn?.pending_approval, running, chat?.history?.before, chat?.queued_messages]);
  async function loadOlder() {
    if (
      !chat ||
      !chat.history?.has_more ||
      !chat.history.before ||
      olderRequest.current
    )
      return;
    const before = chat.history.before;
    const controller = new AbortController();
    olderRequest.current = controller;
    setHistoryLoad("loading");
    let failed = false;
    try {
      const page = await host.questions.history(
        chat.id,
        before,
        controller.signal,
      );
      if (controller.signal.aborted || historyCursor.current !== before) return;
      if (
        page.id !== chat.id ||
        (page.project_id && page.project_id !== host.project) ||
        (page.history?.has_more &&
          (!page.history.before || page.history.before === before))
      ) {
        throw new Error(t("Invalid history cursor"));
      }
      if (log.current && dialog.current?.open)
        historyAnchor.current = {
          id: before,
          next: page.history?.before,
          top: log.current.scrollTop,
          height: log.current.scrollHeight,
          restoreFocus: document.activeElement === olderButton.current,
        };
      setChat((previous) =>
        previous?.id === page.id && previous.history?.before === before
          ? prependHistory(previous, page)
          : previous,
      );
    } catch (e) {
      if (
        !controller.signal.aborted &&
        e instanceof APIError &&
        [401, 403, 404].includes(e.status)
      ) {
        setUIRevoked(true);
        setChat(null);
      }
      failed = !controller.signal.aborted && historyCursor.current === before;
    } finally {
      if (olderRequest.current === controller) {
        olderRequest.current = null;
        if (active.current) setHistoryLoad(failed ? "failed" : "idle");
      }
    }
  }
  const questionBackend = running && chat ? chat.backend : selection.backend;
  const dsh = questionBackend === "deepseek-harness";
  const agent = agents.find((a) => a.backend === questionBackend);
  const canControl = canAsk && chat?.can_control !== false;
  const questionBlocked = busy || composing || !draft.trim() || files.length > 0 || !agent || !canControl || connecting || !currentDocument || preparingFiles || recovering;
  const permissions = usePermissionModes(
    host.project,
    chatID || "",
    selection.backend,
    canAsk && !!agent,
    chat?.backend === selection.backend ? chat.permission_mode : undefined,
    host.questions.permissions,
  );
  const attachmentContext = JSON.stringify([
    host.account,
    host.project,
    chatID,
    draftEpoch.current,
  ]);
  async function addFiles(selected: File[]) {
    if (!selected.length || preparing.current || busy || !canAsk) return;
    const invalid = validateAttachments([...filesRef.current, ...selected]);
    if (invalid) {
      setError(t(invalid as MessageKey));
      return;
    }
    preparing.current = true;
    setPreparingFiles(true);
    const version = draftEpoch.current;
    try {
      const prepared = await prepareAttachments(selected);
      if (!active.current || version !== draftEpoch.current)
        releaseAttachments(prepared);
      else setFiles((old) => [...old, ...prepared]);
    } catch (e) {
      fail(e);
    } finally {
      preparing.current = false;
      if (active.current) setPreparingFiles(false);
    }
  }
  const drop = useAttachmentDrop(
    open && canAsk && !busy && !preparingFiles,
    addFiles,
    attachmentContext,
    (message) => setError(t(message as MessageKey)),
  );
  const fail = (e: unknown) => {
    if (!active.current) return;
    if (e instanceof APIError && [401, 403, 404].includes(e.status)) {
      setUIRevoked(true);
      setChat(null);
    }
    setError((e as Error).message);
  };
  async function send(delivery?: "steer" | "queue") {
    if (running) delivery ??= "steer";
    if (
      sending.current ||
      recovering ||
      (running && (!canSupplement || files.length > 0)) ||
      composing ||
      (!draft.trim() && !files.length) ||
      !agent ||
      !canControl ||
      connecting ||
      !currentDocument ||
      (!running && !permissions.ready) ||
      preparing.current
    )
      return;
    sending.current = true;
    setBusy(true);
    setError("");
    mutation.current++;
    stick.current = true;
    try {
      const conversation = chat || (await host.questions.create(agent.backend));
      if (!active.current) return;
      if (!chat) {
        setChatID(conversation.id);
        setChat(conversation);
      }
      const value = await host.questions.send(conversation.id, wikiQuestionSubmission({
        question: draft.trim(),
        document: scope === "document" ? currentDocument.path : "",
        revision,
        backend: running ? conversation.backend : selection.backend,
        ...(!dsh && {
          model: selection.model,
          reasoning_effort: selection.effort,
          permission_mode: permissions.mode,
        }),
        files: files.map((file) => file.file),
      }, delivery));
      if (active.current) {
        setChat((previous) => reconcile(previous, value));
        setDraft("");
        draftEpoch.current++;
        releaseAttachments(filesRef.current);
        setFiles([]);
        setPicker(false);
        setPermissionOpen(false);
      }
    } catch (e) {
      fail(e);
    } finally {
      mutation.current++;
      sending.current = false;
      if (active.current) setBusy(false);
    }
  }
  async function queueAction(id: string, action: "steer" | "delete") {
    const queued = chat?.queued_messages?.find((message) => message.id === id);
    if (!chat || !queued || queued.delivery_status === "sending" || sending.current || !canControl ||
      (action === "steer" && (recovering || running && (!canSupplement || !!queued.attachments?.length)))) return;
    sending.current = true;
    setBusy(true);
    setError("");
    mutation.current++;
    try {
      const value = await host.questions.queue(chat.id, { id, action });
      if (active.current) setChat((previous) => reconcile(previous, value));
    } catch (e) {
      fail(e);
    } finally {
      mutation.current++;
      sending.current = false;
      if (active.current) setBusy(false);
    }
  }
  async function stop() {
    if (!chat || !turn || sending.current) return;
    sending.current = true;
    setBusy(true);
    mutation.current++;
    try {
      const value = await host.questions.stop(chat.id, turn.id);
      if (active.current) setChat((previous) => reconcile(previous, value));
    } catch (e) {
      fail(e);
    } finally {
      mutation.current++;
      sending.current = false;
      if (active.current) setBusy(false);
    }
  }
  return (
    <dialog
      ref={dialog}
      className="direct-message-panel wiki-question-window"
      aria-label={t("Ask Wiki")}
      aria-modal="false"
      style={{
        left: floating.bounds.x,
        top: floating.bounds.y,
        width: floating.bounds.width,
        height: floating.bounds.height,
      }}
      data-operation={floating.operation || undefined}
      onKeyDown={(e) => {
        if (e.key === "Escape" && !e.nativeEvent.isComposing) {
          e.preventDefault();
          e.stopPropagation();
          onClose();
        }
      }}
      onCancel={(e) => {
        e.preventDefault();
        onClose();
      }}
    >
      <header className="direct-message-heading direct-message-toolbar">
        <div
          className="direct-message-drag"
          role="button"
          tabIndex={0}
          aria-label={t("Move chat window (arrow keys)")}
          {...floating.moveHandle}
        >
          <MessageCircle size={17} />
          <strong>{t("Ask Wiki")}</strong>
          <small>{running ? t("Working…") : "Wiki"}</small>
        </div>
        {conversationPicker}
        <button
          className="icon"
          title={t("New conversation")}
          aria-label={t("New conversation")}
          disabled={busy || running}
          onClick={() => {
            if (log.current) cancelTypographyScroll(log.current);
            mutation.current++;
            draftEpoch.current++;
            olderRequest.current?.abort();
            olderRequest.current = null;
            historyAnchor.current = null;
            setHistoryLoad("idle");
            setChat(null);
            setChatID(undefined);
            setUIRevoked(false);
            setError("");
            stick.current = true;
          }}
        >
          <SquarePen size={17} />
        </button>
        <button className="icon" aria-label={t("Close")} onClick={onClose}>
          <X size={17} />
        </button>
      </header>
      <div className="wiki-question-context">
        <BookOpen size={13} />
        <CustomSelect
          label={t("Question scope")}
          value={scope}
          options={[
            {
              value: "document",
              label: currentDocument
                ? `${t("Current document")} · ${currentDocument.title}`
                : t("Current document"),
            },
            { value: "project", label: t("Entire Wiki") },
          ]}
          onChange={setScope}
        />
        <span title={revision}>
          {revision ? revision.slice(0, 16) : t("Latest version")}
        </span>
      </div>
      <div
        className="wiki-question-log"
        ref={log}
        role="log"
        aria-label={t("Wiki conversation")}
        aria-live="polite"
        aria-relevant="additions text"
        tabIndex={0}
        onScroll={() => {
          const e = log.current!;
          stick.current = e.scrollHeight - e.scrollTop - e.clientHeight < 64;
        }}
      >
        {chat?.history?.has_more && chat.history.before && (
          <div className="wiki-question-history">
            <button
              type="button"
              className="quiet"
              ref={olderButton}
              aria-disabled={historyLoad === "loading"}
              onClick={() => void loadOlder()}
            >
              {t(
                historyLoad === "loading"
                  ? "Loading earlier messages…"
                  : historyLoad === "failed"
                    ? "Retry loading earlier messages"
                    : "Load older messages",
              )}
            </button>
          </div>
        )}
        {chat?.history?.error && (
          <p className="wiki-muted" role="status">
            {t(chat.history.error as MessageKey)}
          </p>
        )}
        {connecting ? (
          <p className="wiki-muted" role="status">
            {t("Loading conversation…")}
          </p>
        ) : (
          !messages.length && (
            <div className="wiki-question-empty">
              <BookOpen size={25} />
              <strong>{t("What would you like to know?")}</strong>
              <p>
                {t("Ask about features, business flows, or source evidence.")}
              </p>
            </div>
          )
        )}
        {messages.map((message) =>
          message.role === "error" ? (
            <TurnError key={message.id} turn={message.turn} t={t} />
          ) : (
            <article
              className={"wiki-question-message " + message.role}
              key={message.id}
              data-anchor-id={`message:${message.id}`}
            >
              <small>{message.role === "user" ? t("You") : "Wiki"}</small>
              {!!message.files.length && (
                <AttachmentCards
                  files={message.files}
                  chatID={chat!.id}
                  t={t}
                  onPreview={(file, url) => setPreview({ file, url, chatID: chat!.id })}
                />
              )}
              {message.role === "user" ? (
                message.text && <p>{message.text}</p>
              ) : (
                <MarkdownMessage
                  t={t}
                  components={components}
                  intelligentUI={assistantDisplay.get(message.id)?.intelligentUI}
                >
                  {assistantDisplay.get(message.id)?.markdown ?? ""}
                </MarkdownMessage>
              )}
            </article>
          ),
        )}
        {turn?.pending_approval && chat && (
          <ApprovalCard
            key={turn.pending_approval.id}
            request={turn.pending_approval}
            chatID={chat.id}
            turnID={turn.id}
            t={t}
            onError={fail}
            onDecision={(input) => host.questions.approve(chat.id, input)}
          />
        )}
        {running && <ChatStatusIndicator t={t} />}
        {!!chat?.queued_messages?.length && (
          <ul className="queued-messages wiki-question-queue" aria-label={t("Queued messages")}>
            {chat.queued_messages.map((message) => (
              <li key={message.id} className="queued-message" data-queue-id={message.id}>
                <ListEnd size={15} aria-hidden="true" />
                <div className="wiki-question-queued-content">
                  <span className="queued-message-text">{wikiQuestionText(message.message)}</span>
                  {!!message.attachments?.length && <small>{message.attachments.join(", ")}</small>}
                  {(message.send_error || message.delivery_status) && (
                    <DeliveryStatus t={t} status={message.delivery_status || "failed"} reason={message.send_error} />
                  )}
                  {message.send_error && <p>{message.send_error}</p>}
                </div>
                {message.delivery_status !== "sending" && <>
                  {(!running || canSupplement && !message.attachments?.length) && (
                    <button type="button" className="queued-message-steer"
                      disabled={busy || !canControl || recovering}
                      onClick={() => void queueAction(message.id, "steer")}>
                      <CornerDownRight size={14} aria-hidden="true" />
                      {t(running ? "Steer" : "Send now")}
                    </button>
                  )}
                  <button type="button" className="icon" aria-label={t("Delete queued message")}
                    title={t("Delete queued message")} disabled={busy || !canControl}
                    onClick={() => void queueAction(message.id, "delete")}><Trash2 size={15} /></button>
                </>}
              </li>
            ))}
          </ul>
        )}
      </div>
      {error && (
        <div className="wiki-question-error">
          <ErrorNotice message={error} t={t} onDismiss={() => setError("")} />
        </div>
      )}
      {!canAsk && (
        <p className="wiki-question-error" role="status">
          {t("Chat creation permission is required to ask Wiki.")}
        </p>
      )}
      {!dsh && <PermissionStatus
        value={permissions}
        t={t}
        onChoose={() => setPermissionOpen(true)}
      />}
      <ChatComposer
        ref={drop.ref}
        className={`wiki-question-composer${drop.active ? " composer-dragging" : ""}`}
        {...drop.events}
        onSubmit={(e) => {
          e.preventDefault();
          void send();
        }}
      >
        {drop.active && (
          <div className="composer-drop-hint" role="status">
            <Plus size={22} />
            <span>{t("Drop files or images here")}</span>
          </div>
        )}
        {!!files.length && (
          <div className="composer-attachments">
            <AttachmentCards
              files={files}
              t={t}
              onPreview={(file, url) => setPreview({ file, url })}
              onRemove={(id) => {
                if (busy) return;
                const removed = filesRef.current.filter(
                  (file) => file.id === id,
                );
                releaseAttachments(removed);
                setFiles((old) => old.filter((file) => file.id !== id));
              }}
            />
          </div>
        )}
        <ChatComposerInput
          maxRows={Math.max(
            1,
            Math.min(5, Math.floor((floating.bounds.height - 320) / 20)),
          )}
          aria-label={t("Ask a question")}
          placeholder={t("Ask a question")}
          value={draft}
          maxLength={16000}
          disabled={busy || !canControl || !agent}
          onChange={(e) => setDraft(e.target.value)}
          onPaste={(event) => pasteAttachments(event, addFiles)}
          onCompositionStart={() => setComposing(true)}
          onCompositionEnd={() => setComposing(false)}
          onSubmitAction={() => void send()}
        />
        <ChatComposerControls
          tools={
            <ComposerAttachmentTools
              enabled={open && canAsk && !busy && !preparingFiles}
              context={attachmentContext}
              onFiles={addFiles}
              onError={(message) => setError(t(message as MessageKey))}
              onComplete={() =>
                dialog.current
                  ?.querySelector("textarea")
                  ?.focus({ preventScroll: true })
              }
              t={t}
            >
              {dsh ? (
                <button type="button" className="permission-summary" disabled
                  title={t("No tools · Wiki snapshot only")} aria-label={t("No tools · Wiki snapshot only")}>
                  <ShieldCheck size={14} />
                  <span>{t("No tools · Wiki snapshot only")}</span>
                </button>
              ) : <PermissionPicker
                backend={selection.backend}
                value={permissions}
                disabled={busy || running || !canAsk}
                open={permissionOpen}
                onOpen={(value) => {
                  setPermissionOpen(value);
                  if (value) setPicker(false);
                }}
                t={t}
              />}
            </ComposerAttachmentTools>
          }
          actions={
            <>
              <ComposerModelPicker
                open={picker}
                onOpen={(value) => {
                  setPicker(value);
                  if (value) setPermissionOpen(false);
                }}
                disabled={busy || running || !agent || !canAsk}
                agents={agents}
                selection={selection}
                memory={modelMemory}
                currentBackend={chat?.backend}
                t={t}
                onChange={(value) => {
                  setSelection(value);
                  setPermissionOpen(false);
                }}
              />
              {running && canSupplement && <>
                <button type="button" className="icon" title={t("Supplement current Wiki answer")} aria-label={t("Supplement current Wiki answer")}
                  disabled={questionBlocked} onClick={() => void send("steer")}><CornerDownRight size={18} /></button>
                <button type="button" className="icon" title={t("Queue next Wiki question")} aria-label={t("Queue next Wiki question")}
                  disabled={questionBlocked} onClick={() => void send("queue")}><ListEnd size={18} /></button>
              </>}
              <ComposerSendButton
                active={running}
                stopping={busy && running}
                disabled={
                  busy ||
                  (!running &&
                    (composing ||
                      (!draft.trim() && !files.length) ||
                      !agent ||
                      !canControl ||
                      connecting ||
                      !currentDocument ||
                      preparingFiles ||
                      recovering ||
                      !permissions.ready))
                }
                t={t}
                onStop={() => void stop()}
              />
            </>
          }
        />
      </ChatComposer>
      {preview && (
        <ImagePreview {...preview} t={t} onClose={() => setPreview(null)} />
      )}
      {floatingWindowEdges.map((edge) => (
        <div
          key={edge}
          className="direct-message-edge"
          data-edge={edge}
          role={edge.length === 1 ? "separator" : undefined}
          aria-label={
            edge.length === 1 ? t("Resize chat window (arrow keys)") : undefined
          }
          aria-orientation={
            edge === "n" || edge === "s" ? "horizontal" : "vertical"
          }
          aria-valuenow={
            edge.length === 1
              ? Math.round(
                  edge === "n" || edge === "s"
                    ? floating.bounds.height
                    : floating.bounds.width,
                )
              : undefined
          }
          aria-hidden={edge.length > 1 || undefined}
          tabIndex={edge.length === 1 ? 0 : -1}
          {...floating.resizeHandle(edge)}
        />
      ))}
    </dialog>
  );
}
