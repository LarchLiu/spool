import { Hash, X } from "lucide-react";
import "./item-menu.css";
import { useMemo, useState } from "react";
import type { Translator } from "../i18n";
import { boardPath } from "./client";
import { useBoardData } from "./data";
import { itemCodeRanges, itemReferenceAt, selectedItemReferences } from "./references";
import type { Board, Item } from "./types";

export function useConversationItems(chat: string, account: string, ids: readonly string[] = []) {
  const related = useBoardData<{ items: Item[] }>(
    `/chats/${encodeURIComponent(chat)}/kanban-items`,
    account + "\n" + JSON.stringify(ids),
    !!chat && !!account && ids.length > 0,
  );
  return related.error ? [] : related.data?.items || [];
}

export function useItemMentions(
  project: string,
  account: string,
  text: string,
  caret: number,
  enabled: boolean,
  chosen: Item[] = [],
) {
  const code = useMemo(() => itemCodeRanges(text), [text]);
  const range = enabled ? itemReferenceAt(text, caret, code) : null;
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
    data.data?.items.map((item) => ({
      ...item,
      labels: item.labels ?? [],
      collections: item.collections ?? [],
    })) || [];
  return {
    ...data,
    selected: selectedItemReferences(text, chosen),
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

export function ItemMentionMenu({
  mention,
  onSelect,
  t,
}: {
  mention: ReturnType<typeof useItemMentions>;
  onSelect: (item: Item) => void;
  t: Translator;
}) {
  return (
    <div
      className="slash-command-menu"
      id="kanban-item-menu"
      role="listbox"
      aria-label={t("Kanban items")}
    >
      {!mention.items.length && (
        <p className="slash-command-empty" role="status">
          {mention.error ||
            t(mention.data ? "No matching Kanban items" : "Loading…")}
        </p>
      )}
      {mention.items.map((item, index) => (
        <button
          key={item.id}
          id={`kanban-item-${index}`}
          type="button"
          role="option"
          aria-selected={index === mention.index}
          onMouseDown={(event) => event.preventDefault()}
          onMouseEnter={() => mention.selectIndex(index)}
          onClick={() => onSelect(item)}
        >
          <span>#{item.number}</span>
          <span className="slash-command-content">
            <strong>{item.title}</strong>
            <small>{item.description}</small>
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

export function ItemReferenceHeader({
  items,
  associated = [],
  onRemove,
  t,
}: {
  items: Item[];
  associated?: readonly string[];
  onRemove: (item: Item) => void;
  t: Translator;
}) {
  if (!items.length) return null;
  return (
    <div className="kanban-reference-header" aria-label={t("Kanban items")}>
      {items.map((item) => (
        <div key={item.id} className="kanban-reference-chip">
          <Hash size={14} />
          <span title={`#${item.number} ${item.title}`}>
            #{item.number} {item.title}
          </span>
          {!associated.includes(item.id) && <button
            type="button"
            className="icon"
            aria-label={t("Remove reference to {item}", {
              item: `#${item.number}`,
            })}
            onClick={() => onRemove(item)}
          >
            <X size={12} />
          </button>}
        </div>
      ))}
    </div>
  );
}
