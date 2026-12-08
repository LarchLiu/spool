import { appURL } from "../app-path";
import { isDesktopChat } from "../runtime";
import type { Chat } from "../types";
import type { Translator } from "../i18n";
import { boardPath } from "./client";
import { useBoardData } from "./data";
import type { Thread } from "./types";

export function useRelatedChats(
  project: string,
  thread: string,
  account: string,
  enabled = true,
) {
  return useBoardData<Chat[]>(
    `${boardPath(project)}/items/${encodeURIComponent(thread)}/chats`,
    account,
    enabled && !!thread,
  );
}

export function RelatedChats({
  project,
  thread,
  account,
  canCreate,
  t,
}: {
  project: string;
  thread: Thread;
  account: string;
  canCreate: boolean;
  t: Translator;
}) {
  const chats = useRelatedChats(project, thread.id, account);
  const chatURL = (id: string) =>
    appURL("/") + "?chat=" + encodeURIComponent(id);
  return (
    <section aria-label={t("Related chats")}>
      <h3>{t("Related chats")}</h3>
      {chats.error && <p role="alert">{chats.error}</p>}
      {chats.data?.map((chat) => (
        <p key={chat.id}>
          <a href={chatURL(chat.id)} target={"spool-workspace-" + account} onClick={event => {
            if (!isDesktopChat()) return;
            event.preventDefault();
            location.assign(chatURL(chat.id));
          }}>
            {chat.title || t("New chat")}
          </a>
        </p>
      ))}
      {chats.data?.length === 0 && <p>{t("No related chats")}</p>}
      {!chats.data && !chats.error && <p>{t("Loading…")}</p>}
      {chats.nextCursor && (
        <button type="button" onClick={chats.loadMore}>
          {t("Show more")}
        </button>
      )}
      <button
        type="button"
        disabled={!canCreate}
        onClick={() => {
          const url = appURL("/") + "?" + new URLSearchParams({project, kanban_item:thread.id, account});
          if (isDesktopChat()) location.assign(url);
          else window.open(url, "spool-workspace-" + account);
        }}
      >
        {t("New chat for {thread}", { thread: `#${thread.number}` })}
      </button>
    </section>
  );
}
