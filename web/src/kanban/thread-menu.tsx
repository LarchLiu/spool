import { Hash, X } from "lucide-react";
import "./thread-menu.css";
import { useMemo, useState } from "react";
import type { Translator } from "../i18n";
import { boardPath } from "./client";
import { useBoardData } from "./data";
import { threadCodeRanges, threadReferenceAt, selectedThreadReferences } from "./references";
import type { Board, Thread } from "./types";

export function useConversationThreads(chat: string, account: string, ids: readonly string[] = []) {
  const related = useBoardData<{ items: Thread[] }>(
    `/chats/${encodeURIComponent(chat)}/kanban-items`,
    account + "\n" + JSON.stringify(ids),
    !!chat && !!account && ids.length > 0,
  );
  return related.error ? [] : related.data?.items || [];
}

export function useThreadMentions(
  project: string,
  account: string,
  text: string,
  caret: number,
  enabled: boolean,
  chosen: Thread[] = [],
) {
  const code = useMemo(() => threadCodeRanges(text), [text]);
  const range = enabled ? threadReferenceAt(text, caret, code) : null;
  const data = useBoardData<Board>(
    boardPath(project) +
      "?active=true&search=" +
      encodeURIComponent(range?.query || ""),
    account,
    !!range && !!project,
  );
  const key = `${project}:${text}:${caret}`;
  const [selection, setSelection] = useState({ key, index: 0 });
  const [dismissed, dismiss] = useState("");
  const items =
    data.data?.items.map((thread) => ({
      ...thread,
      labels: thread.labels ?? [],
      collections: thread.collections ?? [],
    })) || [];
  return {
    ...data,
    selected: selectedThreadReferences(text, chosen),
    range,
    items,
    open: !!range && dismissed !== key,
    index:
      selection.key === key
        ? Math.min(selection.index, Math.max(0, items.length - 1))
        : 0,
    selectIndex: (index: number) => setSelection({ key, index }),
    dismiss: () => dismiss(key),
  };
}

export function ThreadMentionMenu({
  mention,
  onSelect,
  t,
}: {
  mention: ReturnType<typeof useThreadMentions>;
  onSelect: (thread: Thread) => void;
  t: Translator;
}) {
  return (
    <div
      className="slash-command-menu"
      id="kanban-thread-menu"
      role="listbox"
      aria-label={t("Threads")}
    >
      {!mention.items.length && (
        <p className="slash-command-empty" role="status">
          {mention.error ||
            t(mention.data ? "No matching threads" : "Loading…")}
        </p>
      )}
      {mention.items.map((thread, index) => (
        <button
          key={thread.id}
          id={`kanban-thread-${index}`}
          type="button"
          role="option"
          aria-selected={index === mention.index}
          onMouseDown={(event) => event.preventDefault()}
          onMouseEnter={() => mention.selectIndex(index)}
          onClick={() => onSelect(thread)}
        >
          <span>#{thread.number}</span>
          <span className="slash-command-content">
            <strong>{thread.title}</strong>
            <small>{thread.description}</small>
          </span>
        </button>
      ))}
      {mention.nextCursor && (
        <button
          type="button"
          onMouseDown={(event) => event.preventDefault()}
          onClick={mention.loadMore}
        >
          {t("Show more")}
        </button>
      )}
    </div>
  );
}

export function ThreadReferenceHeader({
  items,
  associated = [],
  onRemove,
  t,
}: {
  items: Thread[];
  associated?: readonly string[];
  onRemove: (thread: Thread) => void;
  t: Translator;
}) {
  if (!items.length) return null;
  return (
    <div className="kanban-reference-header" role="group" aria-label={t("Threads")}>
      {items.map((thread) => (
        <div key={thread.id} className="kanban-reference-chip">
          <Hash size={14} aria-hidden="true" />
          <span title={`#${thread.number} ${thread.title}`}>
            #{thread.number} {thread.title}
          </span>
          {!associated.includes(thread.id) && <button
            type="button"
            aria-label={t("Remove reference to {thread}", {
              thread: `#${thread.number}`,
            })}
            onClick={() => onRemove(thread)}
          >
            <X size={12} aria-hidden="true" />
          </button>}
        </div>
      ))}
    </div>
  );
}
