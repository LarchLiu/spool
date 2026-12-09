import { useId, useState } from "react";
import { ChevronRight, SquarePen } from "lucide-react";
import type { Chat } from "../types";
import type { Translator } from "../i18n";
import { boardPath } from "./client";
import { useBoardData } from "./data";
import type { Board, Thread } from "./types";
import { useRelatedChats } from "./related-chats";
import "./sidebar.css";

export function useThreadNavigation(scope: string) {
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

export function ThreadSessionTree({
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
  onNew: (thread: Thread) => void;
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
        <ThreadTreeRow
          key={raw.id}
          project={project}
          account={account}
          thread={{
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
        <p className="nav-empty">{t("No active threads")}</p>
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
  thread,
  account,
  open,
  renderChat,
  t,
}: {
  project: string;
  thread: string;
  account: string;
  open: boolean;
  renderChat: (chat: Chat) => React.ReactNode;
  t: Translator;
}) {
  const chats = useRelatedChats(project, thread, account, open);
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

function ThreadTreeRow({
  project,
  account,
  thread,
  canCreate,
  onNew,
  renderChat,
  t,
}: {
  project: string;
  account: string;
  thread: Thread;
  canCreate: boolean;
  onNew: (thread: Thread) => void;
  renderChat: (chat: Chat) => React.ReactNode;
  t: Translator;
}) {
  const [open, setOpen] = useState(false);
  const id = useId();
  return (
    <div className="kanban-item">
      <div className="kanban-thread-row">
        <button
          type="button"
          id={id + "-toggle"}
          className="kanban-thread-toggle"
          aria-expanded={open}
          aria-controls={id + "-chats"}
          onClick={() => setOpen((value) => !value)}
        >
          <ChevronRight size={12} />
          <span title={`#${thread.number} ${thread.title}`}>
            #{thread.number} {thread.title}
          </span>
        </button>
        <button
          type="button"
          className="kanban-thread-new icon"
          disabled={!canCreate}
          aria-label={t("New chat for {thread}", { thread: `#${thread.number}` })}
          onClick={() => onNew(thread)}
        >
          <SquarePen size={13} />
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
          thread={thread.id}
          account={account}
          open={open}
          renderChat={renderChat}
          t={t}
        />
      </div>
    </div>
  );
}
