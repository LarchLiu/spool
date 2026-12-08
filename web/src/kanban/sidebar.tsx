import { useId, useState } from "react";
import { ChevronRight, Plus } from "lucide-react";
import type { Chat } from "../types";
import type { Translator } from "../i18n";
import { boardPath } from "./client";
import { useBoardData } from "./data";
import type { Board, Item } from "./types";
import { useRelatedChats } from "./related-chats";
import "./sidebar.css";

export function useItemNavigation(scope: string) {
  const key = "spool.kanban-navigation:" + scope;
  const [state, setState] = useState<{ key: string; projects: string[] }>(
    () => {
      try {
        return { key, projects: JSON.parse(localStorage.getItem(key) || "[]") };
      } catch {
        return { key, projects: [] };
      }
    },
  );
  if (state.key !== key) {
    let projects: string[] = [];
    try {
      projects = JSON.parse(localStorage.getItem(key) || "[]");
    } catch {}
    setState({ key, projects: Array.isArray(projects) ? projects : [] });
  }
  const projects =
    state.key === key && Array.isArray(state.projects) ? state.projects : [];
  return [
    projects,
    (project: string) => {
      const next = projects.includes(project)
        ? projects.filter((id) => id !== project)
        : [...projects, project];
      try {
        localStorage.setItem(key, JSON.stringify(next));
      } catch {}
      setState({ key, projects: next });
    },
  ] as const;
}

export function ItemSessionTree({
  project,
  account,
  canCreate,
  onNew,
  renderChat,
  t,
}: {
  project: string;
  account: string;
  canCreate: boolean;
  onNew: (item: Item) => void;
  renderChat: (chat: Chat) => React.ReactNode;
  t: Translator;
}) {
  const board = useBoardData<Board>(
    boardPath(project) + "?active=true",
    account,
  );
  return (
    <div className="kanban-session-tree">
      {board.error && <p role="alert">{board.error}</p>}
      {board.data?.items.map((raw) => (
        <ItemTreeRow
          key={raw.id}
          project={project}
          account={account}
          item={{
            ...raw,
            labels: raw.labels ?? [],
            collections: raw.collections ?? [],
          }}
          canCreate={canCreate}
          onNew={onNew}
          renderChat={renderChat}
          t={t}
        />
      ))}
      {board.data?.items.length === 0 && (
        <p className="nav-empty">{t("No active Kanban items")}</p>
      )}
      {!board.data && !board.error && (
        <p className="nav-empty">{t("Loading…")}</p>
      )}
      {board.nextCursor && (
        <button onClick={board.loadMore}>{t("Show more")}</button>
      )}
    </div>
  );
}

function ItemChats({
  project,
  item,
  account,
  open,
  renderChat,
  t,
}: {
  project: string;
  item: string;
  account: string;
  open: boolean;
  renderChat: (chat: Chat) => React.ReactNode;
  t: Translator;
}) {
  const chats = useRelatedChats(project, item, account, open);
  return (
    <div>
      {chats.error && <p role="alert">{chats.error}</p>}
      {!chats.data && !chats.error && (
        <p className="nav-empty" role="status">
          {t("Loading…")}
        </p>
      )}
      {chats.data?.map(renderChat)}
      {chats.data?.length === 0 && (
        <p className="nav-empty">{t("No related chats")}</p>
      )}
      {chats.nextCursor && (
        <button onClick={chats.loadMore}>{t("Show more")}</button>
      )}
    </div>
  );
}

function ItemTreeRow({
  project,
  account,
  item,
  canCreate,
  onNew,
  renderChat,
  t,
}: {
  project: string;
  account: string;
  item: Item;
  canCreate: boolean;
  onNew: (item: Item) => void;
  renderChat: (chat: Chat) => React.ReactNode;
  t: Translator;
}) {
  const [open, setOpen] = useState(false);
  const id = useId();
  return (
    <div className="kanban-item">
      <div className="kanban-item-row">
        <button
          type="button"
          id={id + "-toggle"}
          className="kanban-item-toggle"
          aria-expanded={open}
          aria-controls={id + "-chats"}
          onClick={() => setOpen((value) => !value)}
        >
          <ChevronRight size={12} />
          <span title={`#${item.number} ${item.title}`}>
            #{item.number} {item.title}
          </span>
        </button>
        <button
          type="button"
          className="kanban-item-new icon"
          disabled={!canCreate}
          aria-label={t("New chat for {item}", { item: `#${item.number}` })}
          onClick={() => onNew(item)}
        >
          <Plus size={13} />
        </button>
      </div>
      <div
        id={id + "-chats"}
        role="region"
        aria-labelledby={id + "-toggle"}
        hidden={!open}
      >
        <ItemChats
          project={project}
          item={item.id}
          account={account}
          open={open}
          renderChat={renderChat}
          t={t}
        />
      </div>
    </div>
  );
}
