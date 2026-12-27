import { MeetingIndicator, ProjectPluginActions } from "./project-plugins";
import type { LocalMeetingState } from "./meetings-model";
import { DesktopRecordingQueue } from "./desktop-recording-queue";
import { userName } from "./user-name";
import { appURL } from "./app-path";
import { useEffect, useLayoutEffect, useMemo, useRef, useState } from "react";
import {
  captureTypographyAnchor,
  protectTypographyScroll,
  restoreTypographyAnchor,
} from "./typography-layout";
import { minuteClock } from "./ui-clock.js";
import {
  Archive,
  Hash,
  MessagesSquare,
  Folder,
  FolderOpen,
  LogOut,
  PanelLeftClose,
  SquarePen,
  Pin,
  PinOff,
  X,
} from "lucide-react";
import type { Translator } from "./i18n";
import type { Agent, Backend, Chat, Project, User } from "./types";
import type { AvatarIdentity } from "./avatar";
import { AgentIcon } from "./agent-icon";
import { chatAgentControl } from "./agent-presentation";
import { nativeHistoryStatusKey } from "./native-history";
import { UserAvatar } from "./user-avatar";
import { ChatOperatorAvatars } from "./turn-identity";
import { PanelResizeHandle } from "./panel-resize-handle";
import { ChatSettingsControl, ServerSettingsControl } from "./desktop-settings";
import { DesktopServerAction, DesktopServerTabs } from "./desktop-servers";
import type { FederationTarget } from "./desktop-federation";
import { ADBShareControl } from "./adb-share-settings";
import { RemoteDesktopControl } from "./remote-desktop-settings";
import {
  isDesktopChat,
  isMacDesktop,
  type DesktopServerStatus,
} from "./runtime";
import { canDeleteChat, canEditChat } from "./chat-state";
import { ChatActionMenu } from "./chat-title-menu";
import {
  sortedSidebarChats,
  revealSidebarProject,
  revealSidebarChat,
  pinnedSidebarChats,
  hasSidebarPin,
  type SidebarPins,
  type SidebarPreferences,
  type SidebarSection as Section,
} from "./sidebar-state";
import { SidebarSection } from "./sidebar-section";
import {
  INITIAL_CHAT_LIMIT,
  SidebarChatList,
  SidebarChatTime,
} from "./sidebar-chat-list";
import { SessionNotificationIcon } from "./session-notification-icon";
import { ProjectChatStatus } from "./project-chat-status";
import { projectLibraryTitle } from "./sidebar-library";
import type { SessionNotifications } from "./use-session-notifications";
import type { Locale } from "./preferences";

import { ThreadSessionTree, useThreadNavigation } from "./kanban/sidebar";
import type { Thread } from "./kanban/types";
type Props = SidebarPins & {
  onThreadChat: (project: string, item: Thread) => void;
  serverIdentity: string;
  serverSelection: string;
  user: User | null;
  account?: User | null;
  federationTargets?: FederationTarget[];
  serverLabel?: string;
  serverName: string;
  projects: Project[];
  chats: Chat[];
  agents?: Agent[];
  notifications: SessionNotifications;
  localMeeting?: LocalMeetingState;
  onDiscardLocalMeeting: () => void;
  collapsed: SidebarPreferences["collapsed"];
  onToggleSection: (section: Section) => void;
  resolveProfile: (id: string) => AvatarIdentity;
  project: string;
  chatID: string;
  activeBackend?: Backend;
  open: boolean;
  active: boolean;
  posting: boolean;
  width: number;
  t: Translator;
  locale: Locale;
  onClose: () => void;
  onResize: (width: number) => void;
  onChat: (chat: Chat) => void;
  onTogglePin: (id: string) => void;
  onRename: (chat: Chat, title: string) => Promise<void>;
  onArchive: (chat: Chat) => Promise<void>;
  onFork?: (chat: Chat) => Promise<void>;
  onDelete: (chat: Chat) => Promise<void>;
  onError: (error: unknown) => void;
  onNew: (project?: string) => void;
  onSettings: () => void;
  onServerSettings: () => void;
  onRemoteConnect: () => void;
  remoteConnected: boolean;
  onAvatar: () => void;
  onLogout: () => void;
  connectionState?: DesktopServerStatus;
  onConnect?: () => void;
};

export function Sidebar(props: Props) {
  const { projects, chats, project, chatID, t } = props;
  const identity = props.user || props.account;
  const authenticated =
    !!props.user && (!isDesktopChat() || props.connectionState === "connected");
  const userID = props.user?.id || "";
  const [itemModes, toggleItemMode] = useThreadNavigation(
    JSON.stringify([props.serverIdentity, userID]),
  );
  // Keep request scope tied to the current selection, not the persisted mode.
  const itemRequestScope = JSON.stringify([props.serverSelection, userID]);
  const [expanded, setExpanded] = useState<Set<string>>(new Set());
  const [projectLimit, setProjectLimit] = useState(5);
  const [recentLimit, setRecentLimit] = useState(INITIAL_CHAT_LIMIT);
  const [chatLimits, setChatLimits] = useState<Record<string, number>>({});
  const scroll = useRef<HTMLElement>(null);
  useLayoutEffect(() => {
    const node = scroll.current;
    if (!node || !props.active) return;
    return protectTypographyScroll(node, () => false, () => props.active, {
      capture: () =>
        node.scrollHeight - node.clientHeight - node.scrollTop < 24
          ? { id: "sidebar:bottom", offset: 0 }
          : captureTypographyAnchor(node),
      restore: (anchor) =>
        restoreTypographyAnchor(node, anchor, anchor?.id === "sidebar:bottom"),
    });
  }, [props.active, props.serverIdentity, userID, project, chatID]);
  useLayoutEffect(() => {
    if (props.active) minuteClock.refresh();
  }, [props.active]);
  const byProject = useMemo(() => {
    const groups = new Map<string, Chat[]>();
    for (const chat of chats) {
      const list = groups.get(chat.project_id) || [];
      list.push(chat);
      groups.set(chat.project_id, list);
    }
    for (const [id, list] of groups) groups.set(id, sortedSidebarChats(list));
    return groups;
  }, [chats]);
  const pinned = useMemo(
    () => pinnedSidebarChats(chats, props.pinned),
    [chats, props.pinned],
  );
  const recents = useMemo(() => sortedSidebarChats(chats), [chats]);
  useEffect(() => {
    if (!project) return;
    setExpanded((old) => new Set([...old, project]));
    setProjectLimit((old) => revealSidebarProject(projects, project, old));
    setChatLimits((old) => ({
      ...old,
      [project]: revealSidebarChat(
        byProject.get(project) || [],
        chatID,
        old[project] || INITIAL_CHAT_LIMIT,
      ),
    }));
    // Metadata refreshes must not reopen a project the user just collapsed.
  }, [project, chatID]);
  function chatButton(chat: Chat, nested: boolean, scope: string) {
    const title = chat.title === "New chat" ? t("New chat") : chat.title;
    const canManage = canEditChat(chat, props.user?.id || "");
    const sourceStatus =
      chat.native_history && nativeHistoryStatusKey(chat.native_history);
    const sourceLabel = chat.native_history
      ? `${title} · ${t(chat.local_session && !canManage ? "Native history · Read only" : "Native history")}${sourceStatus ? ` · ${t(sourceStatus)}` : ""}`
      : undefined;
    const pinned = hasSidebarPin(props, chat.id);
    const agent = props.agents?.find((agent) => agent.backend === chat.backend);
    const canRename = canManage && chatAgentControl(chat, "rename", agent);
    const canArchive = canManage && chatAgentControl(chat, "archive", agent);
    const notification = props.notifications[chat.id];
    const backend =
      chat.id === chatID && props.activeBackend
        ? props.activeBackend
        : chat.backend;
    return (
      <ChatActionMenu
        key={chat.id}
        title={title}
        tooltipSide="right"
        tooltipSession={{
          backend,
          updatedAt: chat.updated_at,
          locale: props.locale,
          projectName:
            projects.find((item) => item.id === chat.project_id)?.name ||
            t("Local agent workspace"),
          serverName: props.serverName,
        }}
        t={t}
        pinned={pinned}
        canManage={canManage}
        canRename={canRename}
        canArchive={canArchive}
        canDelete={canDeleteChat(chat, props.user?.id || "")}
        onTogglePin={() => props.onTogglePin(chat.id)}
        onRename={(title) => props.onRename(chat, title)}
        onArchive={() => props.onArchive(chat)}
        onFork={
          canManage &&
          chatAgentControl(chat, "fork", agent) &&
          props.onFork &&
          projects.find((p) => p.id === chat.project_id)?.can_create !== false
            ? () => props.onFork!(chat)
            : undefined
        }
        agentActionDisabled={
          props.posting ||
          chat.status === "running" ||
          !!chat.queued_messages?.length
        }
        onDelete={() => props.onDelete(chat)}
        onError={props.onError}
      >
        {({ trigger, id, open, archiving, show, archive, tooltipProps }) => (
          <div
            data-anchor-id={`${scope}:chat:${chat.id}:${id}`}
            className={
              "nav-chat " +
              (nested ? "nested " : "") +
              (chat.id === chatID ? "active " : "") +
              (open ? "menu-open" : "")
            }
            onContextMenu={(event) => {
              event.preventDefault();
              show({ left: event.clientX, top: event.clientY });
            }}
            onPointerDown={(event) => {
              if (event.button === 2) event.preventDefault();
            }}
          >
            {!!chat.participants?.length && (
              <ChatOperatorAvatars chat={chat} resolve={props.resolveProfile} />
            )}
            <button
              {...tooltipProps}
              ref={trigger}
              type="button"
              className="nav-chat-open"
              aria-label={sourceLabel}
              aria-current={chat.id === chatID ? "page" : undefined}
              aria-haspopup="menu"
              aria-expanded={open}
              aria-controls={open ? id : undefined}
              onKeyDown={(event) => {
                if (
                  event.key === "ContextMenu" ||
                  (event.shiftKey && event.key === "F10")
                ) {
                  event.preventDefault();
                  show();
                }
              }}
              onClick={() => {
                setExpanded((old) => new Set([...old, chat.project_id]));
                props.onChat(chat);
              }}
            >
              {!chat.participants?.length && (
                <span className="nav-chat-agent">
                  <AgentIcon backend={backend} />
                </span>
              )}
              <span className="nav-chat-title">{title}</span>
              {chat.status === "running" && (
                <span
                  className="task-spinner"
                  role="status"
                  aria-label={t("Working")}
                />
              )}
            </button>
            <div className="nav-chat-actions">
              <button
                type="button"
                className="icon"
                title={t(pinned ? "Unpin chat" : "Pin chat")}
                aria-label={t(pinned ? "Unpin chat" : "Pin chat")}
                disabled={archiving}
                onClick={() => props.onTogglePin(chat.id)}
              >
                {pinned ? <PinOff size={14} /> : <Pin size={14} />}
              </button>
              {canArchive && (
                <button
                  type="button"
                  className="icon"
                  title={t("Archive")}
                  aria-label={t("Archive")}
                  disabled={archiving}
                  aria-busy={archiving}
                  onClick={archive}
                >
                  <Archive size={14} />
                </button>
              )}
            </div>
            {notification ? (
              <SessionNotificationIcon kind={notification} t={t} />
            ) : chat.status !== "running" ? (
              <SidebarChatTime
                timestamp={chat.updated_at}
                active={props.active}
                locale={props.locale}
              />
            ) : null}
          </div>
        )}
      </ChatActionMenu>
    );
  }
  return (
    <aside
      className={"sidebar " + (props.open ? "open" : "")}
      data-desktop={isDesktopChat() || undefined}
      inert={!props.active}
    >
      <div className="brand">
        {!isMacDesktop() && (
          <>
            <img className="brand-mark" src={appURL("/logo.png")} alt="" />
            <span className="brand-name" title={`Spool · ${props.serverName}`}>
              Spool · {props.serverName}
            </span>
          </>
        )}
        <button
          className="icon sidebar-collapse"
          onClick={props.onClose}
          aria-label={t(props.open ? "Close sidebar" : "Collapse sidebar")}
          title={t(props.open ? "Close sidebar" : "Collapse sidebar")}
        >
          {props.open ? <X size={18} /> : <PanelLeftClose size={18} />}
        </button>
      </div>
      <DesktopServerTabs
        t={t}
        account={props.user?.id}
        targets={props.federationTargets}
      />
      <nav ref={scroll} className="sidebar-scroll" aria-label={t("Workspace")}>
        {authenticated && props.user && props.localMeeting?.local_id && (
          <DesktopRecordingQueue
            key={`${props.user.id}:${props.localMeeting.local_id}`}
            account={props.user.id}
            state={props.localMeeting}
            t={t}
            onDiscard={props.onDiscardLocalMeeting}
          />
        )}
        {!props.user ? (
          <p className="nav-empty">
            {t(
              props.connectionState === "login"
                ? "Sign in to view this server’s workspace."
                : "Connect to view this server’s workspace.",
            )}
          </p>
        ) : (
          <>
            <SidebarSection
              id="pinned"
              title={t("Pinned")}
              collapsed={props.collapsed.pinned}
              onToggle={() => props.onToggleSection("pinned")}
            >
              {pinned.map((chat) => chatButton(chat, false, "pinned"))}
              {!pinned.length && (
                <p className="nav-empty">{t("No pinned chats")}</p>
              )}
            </SidebarSection>
            <SidebarSection
              id="projects"
              title={t("Projects")}
              collapsed={props.collapsed.projects}
              onToggle={() => props.onToggleSection("projects")}
            >
              {projects.slice(0, projectLimit).map((p) => {
                const isOpen = expanded.has(p.id);
                const list = byProject.get(p.id) || [];
                const limit = chatLimits[p.id] || INITIAL_CHAT_LIMIT;
                return (
                  <div className="project-group" key={p.id}>
                    <div
                      data-anchor-id={`project:${p.id}`}
                      className={
                        "project-row " + (p.id === project ? "current" : "")
                      }
                    >
                      <div className="project-row-name">
                        <button
                          type="button"
                          className="project-toggle"
                          aria-expanded={isOpen}
                          aria-controls={"project-chats-" + p.id}
                          title={projectLibraryTitle(p.name, p.library, t)}
                          onClick={() => {
                            if (isOpen) {
                              setChatLimits((old) => ({
                                ...old,
                                [p.id]: INITIAL_CHAT_LIMIT,
                              }));
                            }
                            setExpanded((old) => {
                              const next = new Set(old);
                              if (next.has(p.id)) next.delete(p.id);
                              else next.add(p.id);
                              return next;
                            });
                          }}
                        >
                          {isOpen ? (
                            <FolderOpen size={15} />
                          ) : (
                            <Folder size={15} />
                          )}
                          <span>{p.name}</span>
                        </button>
                        <MeetingIndicator
                          state={props.localMeeting}
                          project={p.id}
                          account={props.user?.id || ""}
                          t={t}
                        />
                      </div>
                      <ProjectChatStatus
                        collapsed={!isOpen}
                        chats={list}
                        notifications={props.notifications}
                        t={t}
                      />
                      <div className="project-actions">
                        <button
                          type="button"
                          className="project-plugin icon"
                          disabled={!authenticated}
                          aria-pressed={itemModes.includes(p.id)}
                          aria-label={t(
                            itemModes.includes(p.id)
                              ? "Show project chats"
                              : "Show threads",
                          )}
                          title={t(
                            itemModes.includes(p.id)
                              ? "Show project chats"
                              : "Show threads",
                          )}
                          onClick={() => {
                            toggleItemMode(p.id);
                            setExpanded((old) => new Set([...old, p.id]));
                          }}
                        >
                          {itemModes.includes(p.id) ? (
                            <MessagesSquare size={14} />
                          ) : (
                            <Hash size={14} />
                          )}
                        </button>
                        <ProjectPluginActions
                          project={p.id}
                          name={p.name}
                          account={props.user?.id || ""}
                          server={props.serverLabel || props.serverName}
                          disabled={!authenticated}
                          t={t}
                        />
                        <button
                          type="button"
                          className="project-new icon"
                          disabled={props.posting || p.can_create === false}
                          title={t("New chat in {project}", {
                            project: p.name,
                          })}
                          aria-label={t("New chat in {project}", {
                            project: p.name,
                          })}
                          onClick={() => props.onNew(p.id)}
                        >
                          <SquarePen size={14} />
                        </button>
                      </div>
                    </div>
                    {isOpen && (
                      <div
                        id={"project-chats-" + p.id}
                        className="project-chats"
                      >
                        {itemModes.includes(p.id) ? (
                          <ThreadSessionTree
                            key={itemRequestScope + ":" + p.id}
                            project={p.id}
                            account={itemRequestScope}
                            canCreate={p.can_create !== false}
                            t={t}
                            onNew={(item) => props.onThreadChat(p.id, item)}
                            renderChat={(chat) =>
                              chatButton(chat, true, `project:${p.id}`)
                            }
                          />
                        ) : (
                          <SidebarChatList
                            chats={list}
                            limit={limit}
                            nested
                            t={t}
                            renderChat={(chat) =>
                              chatButton(chat, true, `project:${p.id}`)
                            }
                            onLimit={(nextLimit) =>
                              setChatLimits((old) => ({
                                ...old,
                                [p.id]: nextLimit,
                              }))
                            }
                          />
                        )}
                      </div>
                    )}
                  </div>
                );
              })}
              {!projects.length && (
                <p className="nav-empty">{t("No authorized projects")}</p>
              )}
              {projects.length > projectLimit && (
                <button
                  className="show-more"
                  onClick={() => setProjectLimit((old) => old + 5)}
                >
                  {t("Show more")}
                </button>
              )}
            </SidebarSection>
            <SidebarSection
              id="recents"
              title={t("Recents")}
              collapsed={props.collapsed.recents}
              onToggle={() => props.onToggleSection("recents")}
            >
              <SidebarChatList
                chats={recents}
                limit={recentLimit}
                t={t}
                renderChat={(chat) => chatButton(chat, false, "recents")}
                onLimit={setRecentLimit}
              />
            </SidebarSection>
          </>
        )}
      </nav>
      <div className="side-foot">
        {identity && (
          <>
            <button
              type="button"
              className="avatar-button"
              onClick={props.onAvatar}
              disabled={!authenticated}
              aria-label={t("Change avatar")}
              title={t("Change avatar")}
            >
              <UserAvatar person={identity} />
            </button>
            <div>
              {userName(identity)}
              <small title={props.serverName}>{props.serverName}</small>
            </div>
          </>
        )}
        {!identity && (
          <div title={props.serverLabel || props.serverName}>
            {props.serverLabel || props.serverName}
          </div>
        )}
        {(!isDesktopChat() || authenticated) && (
          <>
            <RemoteDesktopControl
              t={t}
              active={props.active}
              connected={props.remoteConnected}
              onConnect={props.onRemoteConnect}
            />
            <ADBShareControl t={t} active={props.active} />
          </>
        )}
        {isDesktopChat() &&
          identity &&
          props.connectionState &&
          props.onConnect && (
            <DesktopServerAction
              t={t}
              state={props.connectionState}
              onConnect={props.onConnect}
              iconOnly
            />
          )}
        {authenticated && !isDesktopChat() && (
          <ServerSettingsControl t={t} onSettings={props.onServerSettings} />
        )}
        <ChatSettingsControl t={t} onAppearance={props.onSettings} />
        {!identity && props.connectionState && props.onConnect && (
          <DesktopServerAction
            t={t}
            state={props.connectionState}
            onConnect={props.onConnect}
          />
        )}
        {identity && (
          <button
            className="icon"
            onClick={props.onLogout}
            disabled={!authenticated}
            aria-label={t("Sign out")}
            title={t("Sign out")}
          >
            <LogOut size={16} />
          </button>
        )}
      </div>
      <PanelResizeHandle
        side="left"
        width={props.width}
        onResize={props.onResize}
        t={t}
      />
    </aside>
  );
}
