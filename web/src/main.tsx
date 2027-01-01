import { userName } from "./user-name";
import { appURL, appBasePath } from "./app-path";
import React, {
  useCallback,
  useEffect,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
  useSyncExternalStore,
  type CSSProperties,
} from "react";
import { createRoot } from "react-dom/client";
import MCP from "@lobehub/icons/es/MCP/components/Mono.js";
import { ApplicationBoundary } from "./application-boundary";
import {
  ArrowUp,
  ArrowDown,
  ArrowLeft,
  ChevronDown,
  Settings2,
  Folder,
  Users,
  Menu,
  PanelLeftOpen,
  PanelRightOpen,
  X,
  WifiOff,
  Download,
  Command,
  Plus,
  SquarePen,
  MessageCircle,
  ListTodo,
} from "lucide-react";
import { api, APIError, dshCompactEventsURL, getCSRF, setCSRF } from "./api";
import { ADBPairingInvitations } from "./adb-pairing-dialog";
import type { ADBPairingInvitation } from "./adb-pairing";
import {
  isDesktopChat,
  isLocalDesktopChat,
  isRemoteDesktopChat,
  desktopSessionForeground,
  subscribeDesktopSessionForeground,
  notifyDesktopViewChanged,
  subscribeDesktopNotifications,
  takeDesktopNotification,
  notifyDesktopServerName,
  notifyDesktopServerReady,
  notifyDesktopFederationTargets,
  reportDesktopServerState,
  subscribeDesktopServerReadyAck,
  notifyDesktopSidebarWidth,
  desktopSidebarWidth,
  desktopServers,
  subscribeDesktopServers,
  subscribeDesktopServerSelection,
  subscribeDesktopServerRecovery,
  notifyDesktopServerHeartbeat,
  connectDesktopServer,
  requestDesktopFederationLogin,
} from "./runtime";
import { DesktopSettingsLink } from "./desktop-settings";
import { DesktopServerWelcome } from "./desktop-servers";
import { DesktopWindowChrome } from "./desktop-window-chrome";
import { LoginStory } from "./login-story";
import { ComposerSendButton } from "./composer-send-button";
import { RemoteCalls, RemoteTargetChip, RemoteTargetMenu, useRemoteAgents } from "./remote-agents";
import { WorkAcceptanceControl } from "./work-acceptance";
import { workRecoverySource } from "./turn-presentation";
import { DeliveryStatus, deliveryReceipt, type LocalDelivery } from "./message-delivery";
import { QueuedMessages } from "./queued-messages";
import { CommandNotice, CommandResults } from "./command-notice";
import { reconcileChatTurn, subscribeChatEvents, watchChatSnapshots } from "./chat-stream";
import {
  mergeNavigationChats,
  subscribeWorkspaceEvents,
  type Navigation,
} from "./workspace-stream";
import {
  adoptCreatedChat,
  acceptCommandOperation,
  canEditChat,
  canDeleteChat,
  canStopChat,
  chatCapabilities,
  optimisticChat,
  reconcile,
  reconcileMetadata,
  prependHistory,
  turnOperator,
} from "./chat-state";
import {
  fetchOlderHistory,
  restoreHistoryScroll,
  type HistoryAnchor,
} from "./history-loading";
import { hasRunningTurn, runningTurn, stopReply } from "./turn-control";
import {
  cancelTypographyScroll,
  protectTypographyScroll,
  preservingTypographyScroll,
} from "./typography-layout";
import type {
  User,
  Project,
  Agent,
  AgentState,
  Backend,
  Chat,
  ChatMetadata,
  Turn,
  Online,
  Attachment,
  TranscriptPart,
} from "./types";
import { AppearanceDialog } from "./appearance-dialog";
import { DelegationPreferencesSettings } from "./delegation-preferences";
import { NotificationSettings } from "./notification-settings";
import {
  clearDevicePush,
  notificationChatFromURL,
  notificationInboxFromURL,
  syncExistingPush,
} from "./web-push";
import { AvatarDialog } from "./avatar-dialog";
import { AvatarStack } from "./user-avatar";
import { useRemoteDesktopWindow } from "./remote-desktop-window";
import { DirectMessagePanel } from "./direct-message-panel";
import type { FloatingWindowBounds } from "./floating-window";
import { PeopleGroupPicker } from "./people-group-picker";
import { OnlinePeopleMenu } from "./online-people-menu";
import { ChatTitleMenu } from "./chat-title-menu";
import { canReadDSHSubagents, DSHSubagentsPanel } from "./dsh-subagents";
import { chatForkRequest, canImportNativeChat, nativeBindRequest, turnForkMode, turnForkRequest, chatHasPendingApproval, agentControl, chatAgentControl, agentName, isACP, supportsAgentConfig, nativeMessageOptions } from "./agent-presentation";
import { nativeHistoryMetadata } from "./native-history";
import { NativeHistoryNotice } from "./native-history-notice";
import { useAgentLibrary } from "./use-agent-library";
import { activeCommandOperation, canReadDSHCommands, dshCatalogCommands, dshCommandAction, dshCommandsRefreshKey, dshLibraryCapabilitiesKey, dshOperationStatus, dshResultNotices, executeDSHControl, refreshDSHControlChat, stopDSHOperation, useDSHCommands } from "./use-dsh-commands";
import { canPrepareDSHCommands, prepareDSHCommands, shouldPrepareDSHCommands, type DSHPreparation } from "./dsh-preparation";
import { useAgentConfig } from "./use-agent-config";
import { agentConfigScopesMatch, isAgentConfigCatalog, normalizeAgentConfigSelection, optionalAgentConfigOptions, resolveAgentConfigSelection } from "./agent-config";
import type { AgentConfigSelection } from "./types";
import { useSidebarPreferences } from "./use-sidebar-preferences";
import { useSessionNotifications } from "./use-session-notifications";
import { hasSidebarPin, sortedSidebarChats } from "./sidebar-state";
import {
  createDirectInbox,
  formatUnreadCount,
  DirectMessageError,
  messagePeer,
  peopleConversationIDs,
  onlineChatRoom,
  isPeopleGroup,
  type PeopleChatGroup,
  type DirectMessage,
} from "./direct-messages";
import type { AvatarConfig } from "./avatar";
import {
  createProfileCache,
  profileLookup,
  type ProfileSnapshot,
} from "./user-profiles";
import { Sidebar } from "./sidebar";
import {
  desktopProjectPluginURL,
  MeetingIndicator,
  projectPlugins,
  projectPluginURL,
} from "./project-plugins";
import { useDesktopMeeting } from "./desktop-meetings";
import { loadFederationTargets, type FederationTarget } from "./desktop-federation";
import { FileSidebar, type FileSelection } from "./file-sidebar";
import { LocalFileContext } from "./local-file-context";
import { WebPanelNavigationContext, type WebPanelNavigation } from "./web-panel-navigation";
import { webLinkURL } from "./web-panel-url";
import { projectFileURL, type LocalFileTarget } from "./local-file-links";
import { useSessionWorkspace } from "./use-session-workspace";
import {
  fitPanelLayout,
  minimumChatWidth,
  rightPanelMaxWidth,
  panelStorageKey,
  parsePanelLayout,
  type PanelSide,
} from "./panel-layout";
import { AgentIcon } from "./agent-icon";
import { ChatComposer, ChatComposerInput, ChatComposerControls, ComposerAttachmentTools, ComposerModelPicker } from "./chat-composer";
import { useComposerHistory } from "./composer-history";
import { useThreadMentions, useConversationThreads, ThreadMentionMenu, ThreadReferenceHeader } from "./kanban/thread-menu";
import { insertThreadReference, selectedThreadReferences, mergeThreadReferences, optionalKanbanThreadIDs } from "./kanban/references";
import type { Thread as KanbanThread } from "./kanban/types";
import { SlashCommandMenu } from "./slash-command-menu";
import { acpNativeCommands, applyLibraryMCPResponse, libraryCapabilities, libraryMCPAvailable, libraryMCPCommands, libraryMCPMetadata, libraryMCPTransportCatalog, librarySkillCommands, mcpsCommand, optionalLibraryMCPIDs } from "./chat-library";
import { useChatLibrary } from "./use-chat-library";
import type { LibraryMCPSelection } from "./types";
import {
  commandSuggestions,
  canSteerMessage,
  completeSlashCommand,
  slashCommandDraft,
  findSlashCommand,
  parseSlashCommand,
  parseGoalCommand,
  wikiCommand,
  wikiSubmenu,
  wikiCommandError,
} from "./slash-commands";
import { hasUserMessage, UserMessage } from "./user-message";
import { VoiceMessageBubble } from "./voice-message";
import {
  ComposerVoiceBar,
  ComposerVoiceInput,
  ComposerInputModeButton,
  useVoiceRecording,
} from "./voice-composer";
import type { RecordedVoice } from "./voice-recorder";
import type { ASRCapability, VoiceMessage } from "./types";
import { MessageFooter } from "./message-footer";
import { TurnActions, TurnOperatorAvatar } from "./turn-identity";
import { ErrorNotice, TurnError } from "./turn-error";
import { TurnResponse } from "./tool-activity";
import { exchangeFiles, turnExchanges } from "./turn-exchanges";
import { intelligentUIChatScope } from "./intelligent-ui/chat-scope";
import { resetIntelligentUIRuntimeHost } from "./intelligent-ui/runtime-host";
import { TurnWorkSummary } from "./turn-work-summary";
import { chatSelection, chooseModel, compatibleChatBackend, ModelSelectionMemory, reconcileChatSelection } from "./model-selection";
import type { Translator } from "./i18n";
import { parsePreferences, preferencesStorageKey, type UIPreferences } from "./preferences";
import { usePresentation } from "./use-presentation";
import { createLatestScroll } from "./latest-scroll";
import { AttachmentCards, ImagePreview } from "./attachments";
import { ChatStatusIndicator } from "./chat-status-indicator";
import { useAttachmentDrop } from "./use-attachment-drop";
import {
  pasteAttachments,
  prepareAttachments,
  queuedDraftFiles,
  releaseAttachments,
  validateAttachments,
  type DraftAttachment,
  type QueuedDraft,
} from "./attachment-selection";
import {
  PermissionPicker,
  ApprovalCard,
  usePermissionModes,
  PermissionStatus,
} from "./permission-picker";
import type { MessageKey } from "./i18n";
import "./style.css";

type ComposerContent = { text: string; files: DraftAttachment[]; kanbanThreads?: KanbanThread[]; contextThreads?: KanbanThread[]; libraryMCPSelection?: LibraryMCPSelection | null; agentConfigSelection?: AgentConfigSelection; agentConfigRevision?: number };
type VoiceUploadOptions = {
  backend: Chat["backend"];
  model: string;
  reasoning_effort: string;
  permission_mode: string;
  agentConfigSelection?: AgentConfigSelection;
};
type FailedComposerSend = ComposerContent & {
  id: string;
  error: string;
  voice?: RecordedVoice;
  createdChat?: { id: string; options: VoiceUploadOptions };
  snapshot?: { chatID: string; options: VoiceUploadOptions; queue: boolean; turnID?: string; scope: string };
};
type ComposerDraft = ComposerContent & { failed: FailedComposerSend[] };
type PendingComposerSend = { key: string; removed: boolean; files: DraftAttachment[]; voice?: RecordedVoice; libraryMCPSelection?: LibraryMCPSelection | null };
type PendingVoiceSend = PendingComposerSend & { queue: boolean };
const emptyComposer: ComposerDraft = { text: "", files: [], failed: [] };
const composerKey = (project: string, chat: string, owner?: string) => JSON.stringify([project, chat, owner]);
const voicePreview = (id: string, voice: RecordedVoice): VoiceMessage => ({
  id: "pending-voice-" + id,
  url: voice.objectURL,
  media_type: "audio/wav",
  size: voice.blob.size,
  duration_ms: voice.durationMs,
  waveform: voice.waveform,
});
const hasComposerContent = ({ text, files, contextThreads }: ComposerContent) => !!text || !!files.length || !!contextThreads?.length;
const hasComposerDraftContent = (value: ComposerContent) => hasComposerContent(value) || value.libraryMCPSelection != null || !!value.agentConfigSelection;

function App() {
  const [preferences, setPreferences] = useState<UIPreferences>(() => {
    try { return parsePreferences(localStorage.getItem((appBasePath() === "/" ? "" : appBasePath()) + preferencesStorageKey)); }
    catch { return parsePreferences(null); }
  });
  useEffect(() => {
    if (isDesktopChat()) return;
    try { localStorage.setItem((appBasePath() === "/" ? "" : appBasePath()) + preferencesStorageKey, JSON.stringify(preferences)); }
    catch { /* Storage can be disabled. */ }
  }, [preferences]);
  const [appearanceOpen, setAppearanceOpen] = useState(false);
  const [avatarOpen, setAvatarOpen] = useState(false);
  const [adbPairings, setADBPairings] = useState<ADBPairingInvitation[]>([]);
  const [version, setVersion] = useState("");
  const [serverName, setServerName] = useState("Home");
  const liveServerName = useRef(false);
  useEffect(() => {
    document.title = `Spool · ${serverName}`;
  }, [serverName]);
  const { t, theme, locale } = usePresentation(preferences);
  const [user, setUser] = useState<User | null>(null),
    [ready, setReady] = useState(false),
    [error, setError] = useState("");
  const [federationDisplay, setFederationDisplay] = useState<{ account: string; targets: FederationTarget[] }>();
  const [desktopLoginOpen, setDesktopLoginOpen] = useState(false);
  const [serverSelection, setServerSelection] = useState(0);
  const [rememberedAccount, setRememberedAccount] = useState<User | null>(null);
  useEffect(() => {
    if (user) setRememberedAccount(user);
  }, [user]);
  const [loginDraft, setLoginDraft] = useState({ username: "", password: "" });
  const servers = useSyncExternalStore(
    subscribeDesktopServers,
    desktopServers,
    desktopServers,
  );
  const desktopServer = servers.entries.find(
    (server) => server.id === servers.selected,
  );
  const desktopServerName = desktopServer?.name || serverName;
  const intelligentUIServer = isDesktopChat() ? servers.selected : appBasePath();
  const [intelligentUIAuthEpoch, setIntelligentUIAuthEpoch] = useState(0);
  const intelligentUIRuntimeIdentity = JSON.stringify([
    intelligentUIServer,
    user?.id || "",
    intelligentUIAuthEpoch,
  ]);
  const [intelligentUIRuntimeOwner, setIntelligentUIRuntimeOwner] = useState("");
  useLayoutEffect(() => {
    // 切换时先不挂载工作区，再清理并放行，避免子组件捕获待销毁的单例。
    resetIntelligentUIRuntimeHost();
    setIntelligentUIRuntimeOwner(intelligentUIRuntimeIdentity);
    return resetIntelligentUIRuntimeHost;
  }, [intelligentUIRuntimeIdentity]);
  const remoteDesktop = useRemoteDesktopWindow(user?.id, t, fail, desktopServerName);
  const desktopSelection = servers.selection || `${servers.selected}:${servers.transition?.started_at || 0}`;
  const delegationServer = typeof location === "object" ? `${location.origin}${appBasePath()}` : appBasePath();
  const [delegationCapability, setDelegationCapability] = useState<{ owner: string; server: string; supported: boolean }>();
  useEffect(() => {
    setAppearanceOpen(false);
  }, [desktopSelection, user?.id]);
  const [projects, setProjects] = useState<Project[]>([]),
    [agents, setAgents] = useState<Agent[]>([]),
    [project, setProject] = useState(""),
    [chats, setChats] = useState<Chat[]>([]),
    [chatID, setChatID] = useState(""),
    [chat, setChat] = useState<Chat | null>(null);
  const selectedChat = !user
    ? undefined
    : !chatID || chat?.id === chatID
      ? chat
      : chats.find((item) => item.id === chatID);
  const chatLoading = !!chatID && chat?.id !== chatID;
  const [openedMeetingNotesID, setOpenedMeetingNotesID] = useState("");
  // Notes chats are not in navigation. Their deep-link snapshot identifies them
  // before the chat's event stream supplies the selected chat.
  const meetingNotes = !!chatID &&
    (openedMeetingNotesID === chatID || selectedChat?.project_plugin === "meetings");
  const viewedChatID = user ? chatID : "";
  const viewedChat = useRef(viewedChatID);
  useLayoutEffect(() => {
    viewedChat.current = viewedChatID;
  }, [viewedChatID]);
  const sidebarPreferences = useSidebarPreferences(user?.id, fail);
  const sessionNotifications = useSessionNotifications(user?.id, viewedChatID);
  const meetingRecorder = useDesktopMeeting(user?.id || "");
  const localMeeting = meetingRecorder.snapshot.state;
  const headingProject = projects.find((p) => p.id === (selectedChat?.project_id ?? project));
  const fileProject = projects.find((p) => p.id === project);
  const [online, setOnline] = useState<Online[]>([]),
    [posting, setPosting] = useState(false),
    [connected, setConnected] = useState(true),
    [sidebar, setSidebar] = useState(false),
    [showLatest, setShowLatest] = useState(false);
  const [serverAvailable, setServerAvailable] = useState(true);
  const [profileCache] = useState(createProfileCache);
  const [directInbox] = useState(createDirectInbox);
  const inbox = useSyncExternalStore(
    directInbox.subscribe,
    directInbox.snapshot,
  );
  const messageStream = useRef<ReturnType<
    typeof subscribeWorkspaceEvents
  > | null>(null);
  const [messagingConnected, setMessagingConnected] = useState(false);
  const desktopAuthenticated = !!user;
  const federationTargets = user && federationDisplay?.account === user.id ? federationDisplay.targets : undefined;
  useEffect(() => {
    if (user && federationTargets) notifyDesktopFederationTargets();
  }, [user?.id, federationTargets]);
  const desktopPageState = !ready
    ? "connecting"
    : !serverAvailable
      ? desktopServer?.status === "disconnected" ? "disconnected" : "error"
      : user ? messagingConnected ? "connected" : "connecting" : "login";
  // Native availability checks keep cached login pages current even when their
  // renderer is suspended. Report the page's own state so those checks continue
  // through an outage and can detect recovery.
  const desktopFederationPending = desktopServer?.federation_source &&
    servers.federation_pending?.source === desktopServer.federation_source &&
    servers.federation_pending.target === desktopServer.federation_target;
  const desktopConnectionState = desktopFederationPending ||
    (!user && desktopServer?.federation_target && desktopServer.status === "connecting")
    ? "connecting"
    : desktopPageState === "login" && desktopServer?.status === "error"
      ? "error"
      : desktopPageState;
  const [groupPicker, setGroupPicker] = useState<string | null>(null);
  const chatWindowBounds = useRef<FloatingWindowBounds | null>(null);
  const rememberChatWindowBounds = useCallback((bounds: FloatingWindowBounds) => {
    chatWindowBounds.current = bounds;
  }, []);
  const unreadMessages = Object.values(inbox.unread).reduce(
    (sum, count) => sum + count,
    0,
  );
  const profiles = useSyncExternalStore(
    profileCache.subscribe,
    profileCache.snapshot,
  );
  const resolveProfile = useMemo(() => profileLookup(profiles), [profiles]);
  useEffect(() => {
    directInbox.profiles(profiles.people);
  }, [directInbox, profiles, inbox.groups]);
  const openDirectChat = (id: string) => directInbox.open(id, profiles.people);
  const openDirectInbox = () => {
    const unread = Object.keys(inbox.unread).find((id) => inbox.unread[id] > 0);
    const last = inbox.messages.at(-1);
    openDirectChat(
      unread || (last && messagePeer(last, user!.id)) || onlineChatRoom,
    );
  };
  const chatPeerIdentity = (id: string) => {
    if (!isPeopleGroup(id))
      return (
        profiles.people.find((person) => person.id === id) ||
        inbox.people.find((person) => person.id === id) ||
        (id === user?.id ? user : undefined) ||
        resolveProfile(id)
      );
    const name = inbox.groupNames[id];
    return {
      id,
      nickname:
        id === onlineChatRoom
          ? t("Online group chat")
          : !name || name === "Group chat"
            ? t("Group chat")
            : name,
    };
  };
  const sendDirectMessage = (
    to: string,
    text: string,
  ): Promise<DirectMessage> =>
    directInbox.send(
      to,
      text,
      (id, value) =>
        messageStream.current?.sendMessage(id, value) ||
        Promise.reject(new DirectMessageError("unavailable")),
    );
  const changePeopleGroup = (
    name: string,
    members: string[],
  ): Promise<PeopleChatGroup> => {
    const stream = messageStream.current;
    if (!stream) return Promise.reject(new DirectMessageError("unavailable"));
    return groupPicker
      ? stream.inviteGroup(groupPicker, members)
      : stream.createGroup(name, members);
  };
  const displayUser = user
    ? {
        ...user,
        ...(profiles.people.find((person) => person.id === user.id) || {}),
      }
    : null;
  const displayOnline = online.map((person) => ({
    ...person,
    ...resolveProfile(person.id),
  }));
  const missingProfileIDs = useMemo(() => {
    const known = new Set(profiles.people.map((person) => person.id));
    const ids = new Set([
      ...chats.flatMap(
        (item) => item.participants?.map((person) => person.id) || [],
      ),
      ...(chat?.participants?.map((person) => person.id) || []),
      ...(chat?.turns.flatMap((turn) => [
        turn.user_id || chat.user_id || "",
        ...(turn.actions?.map((action) => action.user_id) || []),
      ]) || []),
      ...(chat?.transcript.parts.map((part) => part.user_id || "") || []),
      ...online.map((person) => person.id),
    ]);
    return [...ids]
      .filter((id) => id && id !== "spool-bot" && !known.has(id))
      .sort()
      .join(",");
  }, [profiles, chats, chat, online]);
  const [panels, setPanels] = useState(() => {
    try {
      const saved = parsePanelLayout(
        localStorage.getItem(
          (appBasePath() === "/" ? "" : appBasePath()) + panelStorageKey,
        ),
      );
      return isDesktopChat()
        ? { ...saved, leftWidth: desktopSidebarWidth(servers) }
        : saved;
    } catch {
      return parsePanelLayout(null);
    }
  });
  useEffect(() => {
    if (isDesktopChat())
      setPanels((old) => ({ ...old, leftWidth: desktopSidebarWidth(servers) }));
  }, [servers.sidebar_width]);
  const [fileSidebarMobile, setFileSidebarMobile] = useState(false);
  const [narrowLayout, setNarrowLayout] = useState(
    () => matchMedia("(max-width: 900px)").matches,
  );
  const autoFocusComposer = !narrowLayout || isDesktopChat();
  const [viewportWidth, setViewportWidth] = useState(() => window.innerWidth);
  const [historyScrollbarWidth, setHistoryScrollbarWidth] = useState(0);
  const [preferredPanel, setPreferredPanel] = useState<PanelSide>("left");
  const [rightResizeAnchor, setRightResizeAnchor] = useState<{
    viewportWidth: number;
    savedLeftWidth: number;
    leftWidth: number;
  }>();
  const visiblePanels = fitPanelLayout(
    { ...panels, rightOpen: panels.rightOpen && !!user && !meetingNotes },
    viewportWidth,
    preferredPanel,
    historyScrollbarWidth,
    rightResizeAnchor?.viewportWidth === viewportWidth &&
      rightResizeAnchor.savedLeftWidth === panels.leftWidth && preferredPanel === "right"
      ? rightResizeAnchor.leftWidth
      : undefined,
  );
  useLayoutEffect(() => {
    if (preferredPanel === "left") setRightResizeAnchor(undefined);
  }, [preferredPanel]);
  useLayoutEffect(() => setRightResizeAnchor(undefined), [viewportWidth, panels.leftWidth, panels.leftOpen]);
  useEffect(() => {
    if (!isDesktopChat()) return;
    const reveal = () => {
      setServerSelection((value) => value + 1);
      setDesktopLoginOpen(false);
      setSidebar(matchMedia("(max-width: 900px)").matches);
      setFileSidebarMobile(false);
      setPreferredPanel("left");
      setPanels((old) => ({ ...old, leftOpen: true }));
    };
    reveal();
    return subscribeDesktopServerSelection(reveal);
  }, [servers.selected]);
  useEffect(
    () => reportDesktopServerState(desktopPageState, globalThis, desktopAuthenticated),
    [desktopPageState, desktopAuthenticated],
  );
  useEffect(() => {
    if (!isDesktopChat()) return;
    // The incoming native view is mounted behind the current page. Two frames
    // let its committed shell and selection render before native reveals it.
    let retry: ReturnType<typeof setTimeout> | undefined;
    let acknowledged = false;
    const unsubscribe = subscribeDesktopServerReadyAck((paint) => {
      if (paint.state !== desktopPageState || paint.selection !== desktopSelection || paint.authenticated !== desktopAuthenticated) return;
      acknowledged = true;
      clearTimeout(retry);
    });
    const notify = () => {
      // Other navigation hints may replace this one before WebKit delivers it.
      // Send the rendered connection state with it, retrying until native
      // acknowledges that state so signed-out servers cannot stay connecting.
      notifyDesktopServerReady(desktopPageState, desktopSelection, globalThis, desktopAuthenticated);
      if (!acknowledged) retry = setTimeout(notify, 100);
    };
    let fallback: ReturnType<typeof setTimeout>;
    const start = () => {
      cancelAnimationFrame(frame);
      clearTimeout(fallback);
      notify();
    };
    let frame = requestAnimationFrame(() => {
      frame = requestAnimationFrame(start);
    });
    // 隐藏的 WebView 可能暂停动画帧。React 已提交 DOM，允许宿主呈现后再绘制。
    fallback = setTimeout(start, 250);
    return () => {
      cancelAnimationFrame(frame);
      clearTimeout(fallback);
      clearTimeout(retry);
      unsubscribe();
    };
  }, [serverSelection, desktopSelection, desktopPageState, desktopAuthenticated, desktopLoginOpen]);
  const [fileSelection, setFileSelection] = useState<FileSelection | null>(
    null,
  );
  const [webNavigation, setWebNavigation] = useState<WebPanelNavigation | null>(null);
  useEffect(() => setWebNavigation(null), [user?.id]);
  const openWebLink = useCallback((address: string) => {
    const url = webLinkURL(address);
    if (!url) return;
    setWebNavigation((old) => ({ url, request: (old?.request || 0) + 1 }));
    setPanels((old) => ({ ...old, rightOpen: true }));
    setPreferredPanel("right");
    setFileSidebarMobile(matchMedia("(max-width: 900px)").matches);
    setSidebar(false);
  }, []);
  const workspaceChatID = meetingNotes ? "" : chatID;
  const [fileContext, setFileContext] = useState({ project, chatID: workspaceChatID });
  if (
    fileContext.project !== project ||
    (workspaceChatID && fileContext.chatID !== workspaceChatID)
  ) setFileContext({ project, chatID: workspaceChatID });
  // A same-project draft keeps browsing the current directory until its first
  // message creates a chat with its own workspace and file transport.
  const fileChatID = meetingNotes ? undefined : (
    workspaceChatID || (fileContext.project === project ? fileContext.chatID : "")
  ) || undefined;
  const fileChat = fileChatID === chatID ? selectedChat : chats.find((item) => item.id === fileChatID);
  // Delegated child chats support inspection, not workspace mutations.
  const fileWorkspaceReadOnly = !!fileChatID && (!fileChat || fileChat.origin_kind === "agent_delegation");
  const sessionWorkspace = useSessionWorkspace(
    fileChatID,
    chat?.id === chatID ? chat.updated_at : undefined,
  );
  const fileScope = JSON.stringify([
    project,
    chatID,
    sessionWorkspace.workspace?.path,
  ]);
  const openLocalFile = useCallback(
    (target: LocalFileTarget) => {
      setFileSelection((old) => ({
        target,
        request: (old?.request || 0) + 1,
        scope: fileScope,
      }));
      setPanels((old) => ({ ...old, rightOpen: true }));
      setPreferredPanel("right");
      setFileSidebarMobile(matchMedia("(max-width: 900px)").matches);
      setSidebar(false);
    },
    [fileScope],
  );
  useEffect(() => {
    try {
      localStorage.setItem((appBasePath() === "/" ? "" : appBasePath()) + panelStorageKey, JSON.stringify(panels));
    } catch {
      /* Storage can be disabled. */
    }
  }, [panels]);
  useEffect(() => {
    setFileSelection(null);
  }, [fileScope]);
  useLayoutEffect(() => {
    const media = matchMedia("(max-width: 900px)");
    const resized = () => setViewportWidth(window.innerWidth);
    const changed = () => {
      setNarrowLayout(media.matches);
      setSidebar(false);
      setFileSidebarMobile(false);
    };
    media.addEventListener("change", changed);
    window.addEventListener("resize", resized);
    // Embedded views can acquire their final size between render and
    // subscription. Recheck before paint instead of waiting for another resize.
    changed();
    resized();
    return () => {
      media.removeEventListener("change", changed);
      window.removeEventListener("resize", resized);
    };
  }, []);
  useEffect(() => {
    const closePanels = (event: KeyboardEvent) => {
      if (event.key === "Escape" && !document.querySelector("dialog:modal")) {
        setSidebar(false);
        setFileSidebarMobile(false);
      }
    };
    window.addEventListener("keydown", closePanels);
    return () => window.removeEventListener("keydown", closePanels);
  }, []);
  const [asr, setASR] = useState<ASRCapability>({
    enabled: false,
    installed: false,
    ready: false,
    max_duration_ms: 120_000,
    max_bytes: 4 * 1024 * 1024,
  });
  const [historyLoadError, setHistoryLoadError] = useState(false);
  const historyAnchor = useRef<HistoryAnchor | null>(null);
  const initialHistoryScroll = useRef("");
  const [model, setModel] = useState(""),
    [effort, setEffort] = useState(""),
    [picker, setPicker] = useState(false),
    [backend, setBackend] = useState<Backend>("codex");
  const activeBackend = useRef(backend);
  activeBackend.current = backend;
  const modelSelectionMemory = useMemo(
    () => new ModelSelectionMemory(),
    [serverSelection, user?.id],
  );
  const authoritativeSelectionChat = useRef<Chat | null>(null);
  const [install, setInstall] = useState<BeforeInstallPromptEvent | null>(null),
    [update, setUpdate] = useState(false);
  const composerDrafts = useRef(new Map<string, ComposerDraft>());
  const composerURLs = useRef(new Set<string>());
  const latestComposerNavigation = useRef(new Set<string>());
  const composerSession = useRef(0);
  const stopChatWatchdog = useRef<() => void>(undefined);
  const pendingComposer = useRef<PendingComposerSend | null>(null);
  const pendingVoice = useRef<PendingVoiceSend | null>(null);
  const voiceSessionRequests = useRef(new AbortController());
  const [, refreshComposer] = useState(0);
  const draftKey = composerKey(project, chatID, user?.id);
  const { text: draft, files, failed: failedSends, libraryMCPSelection: draftMCPSelection, agentConfigSelection: draftAgentConfig } = composerDrafts.current.get(draftKey) || emptyComposer;
  function updateComposerDraft(key: string, next: ComposerDraft, activeKey = draftKey) {
    next = { ...next, kanbanThreads: selectedThreadReferences(next.text, next.kanbanThreads) };
    const cache = composerDrafts.current;
    cache.delete(key);
    if (hasComposerDraftContent(next) || next.failed.length) cache.set(key, next);
    // Bound retained drafts (including failed sends) by count and byte size.
    // Keep the current editor intact; evict the oldest unopened drafts first.
    const size = (value: ComposerDraft) => [value, ...value.failed].reduce(
      (total, entry) => total + entry.text.length * 2 + (entry.agentConfigSelection ? JSON.stringify(entry.agentConfigSelection).length * 2 : 0) + (entry.libraryMCPSelection ? JSON.stringify(entry.libraryMCPSelection).length * 2 : 0) + entry.files.reduce((bytes, file) => bytes + file.size, 0)
        + ("voice" in entry ? entry.voice?.blob.size || 0 : 0), 0,
    );
    const fileCount = (value: ComposerDraft) => [value, ...value.failed].reduce((total, entry) => total + entry.files.length, 0);
    let count = 0, bytes = 0, attachments = 0;
    for (const value of cache.values()) {
      count += 1 + value.failed.length;
      bytes += size(value);
      attachments += fileCount(value);
    }
    const overLimit = () => count > 32 || attachments > 48 || bytes > 48 * 1024 * 1024;
    for (const [id, value] of cache) {
      if (!overLimit()) break;
      if (id === activeKey) continue;
      cache.delete(id);
      count -= 1 + value.failed.length;
      bytes -= size(value);
      attachments -= fileCount(value);
    }
    const current = cache.get(activeKey);
    if (current) {
      const failed = [...current.failed];
      while (failed.length && overLimit()) {
        const removed = failed.shift()!;
        bytes -= size({ ...emptyComposer, ...removed });
        attachments -= removed.files.length;
        count--;
      }
      if (failed.length !== current.failed.length) cache.set(activeKey, { ...current, failed });
    }
    refreshComposer((value) => value + 1);
  }
  function setDraft(value: string | ((text: string) => string)) {
    const current = composerDrafts.current.get(draftKey) || emptyComposer;
    updateComposerDraft(draftKey, { ...current, text: typeof value === "string" ? value : value(current.text) });
  }
  function setFiles(value: DraftAttachment[] | ((files: DraftAttachment[]) => DraftAttachment[])) {
    const current = composerDrafts.current.get(draftKey) || emptyComposer;
    const files = typeof value === "function" ? value(current.files) : value;
    trackComposerAttachments(files);
    updateComposerDraft(draftKey, { ...current, files });
  }
  function dismissFailedSend(failed: FailedComposerSend) {
    const current = composerDrafts.current.get(draftKey);
    if (current) updateComposerDraft(draftKey, { ...current, failed: current.failed.filter(item => item !== failed) });
  }
  function trackComposerAttachments(files: DraftAttachment[]) {
    for (const file of files) if (file.preview_url) composerURLs.current.add(file.preview_url);
  }
  const [localDeliveries, setLocalDeliveries] = useState<LocalDelivery[]>([]);
  const localDeliveriesRef = useRef(localDeliveries);
  localDeliveriesRef.current = localDeliveries;
  function retireDelivery(value: LocalDelivery) {
    if (value.retired) return;
    value.retired = true;
    setLocalDeliveries(current => current.filter(item => item !== value));
  }
  const visibleDeliveries = localDeliveries.filter(value => value.owner === user?.id && (value.first?.chatID || value.chatID) === chat?.id);
  useEffect(() => {
    if (!chat) return;
    for (const value of visibleDeliveries) {
      if (!deliveryReceipt(chat, value.id).accepted) continue;
      retireDelivery(value);
    }
  }, [chat, localDeliveries]);
  const queuedMessages = [
    ...(chat?.queued_messages || []),
    ...visibleDeliveries.filter(value => value.delivery === "queue" && !deliveryReceipt(chat!, value.id).present).map(value => ({
      id: value.id, message: value.message, attachments: value.files.map(file => file.name),
      voice: value.voice, created_at: value.createdAt, delivery_status: value.status,
    })),
  ];
  function editLocalDelivery(value: LocalDelivery) {
    if (!composerWritable || value.status !== "failed" || value.retired) return;
    const issue = validateAttachments([...files, ...value.files]);
    if (issue) { setError(t(issue as MessageKey)); return; }
    const current = composerDrafts.current.get(draftKey) || emptyComposer;
    updateComposerDraft(draftKey, { ...current, text: [value.message, current.text].filter(Boolean).join("\n\n"), files: [...current.files, ...value.files], kanbanThreads: mergeThreadReferences(current.kanbanThreads || [], value.kanbanThreads || []) });
    retireDelivery(value);
    requestAnimationFrame(() => document.getElementById("chat-message")?.focus());
  }
  const [draftVersion, setDraftVersion] = useState(0);
  const composerHistory = useComposerHistory(
    JSON.stringify([user?.id, project, chatID, draftVersion]),
    chat?.id === chatID ? chat : null,
    draft,
    setDraft,
  );
  const [commandDismissed, setCommandDismissed] = useState(false);
  const [commandFocused, setCommandFocused] = useState(false);
  const [commandSelection, setCommandSelection] = useState({
    key: "",
    index: 0,
  });

  const [commandNotice, setCommandNotice] = useState<{
    chatID: string;
    project: string;
    text: string;
  } | null>(null);
  const [pendingCompact, setPendingCompact] = useState<{
    key: string; unknown: boolean;
  } | null>(null);
  const [compactHistoryError, setCompactHistoryError] = useState<{ key: string; results: string } | null>(null);
  const [preparingFiles, setPreparingFiles] = useState(false);
  const [editingQueue, setEditingQueue] = useState(false);
  const editedQueueDrafts = useRef(
    new Map<string, { message: string; files: DraftAttachment[]; kanbanThreads?: KanbanThread[] }>(),
  );
  function restoreEditedQueueDraft(id: string) {
    const destination = composerKey(selection.current.project, id, activeUser.current);
    const restored = editedQueueDrafts.current.get(destination);
    if (!restored) return;
    editedQueueDrafts.current.delete(destination);
    const current = composerDrafts.current.get(destination) || emptyComposer;
    trackComposerAttachments(restored.files);
    updateComposerDraft(destination, {
      ...current, text: [restored.message, current.text].filter(Boolean).join("\n\n"), files: [...current.files, ...restored.files],
      kanbanThreads: mergeThreadReferences(current.kanbanThreads || [], restored.kanbanThreads || []),
    }, destination);
    requestAnimationFrame(() =>
      document.getElementById("chat-message")?.focus(),
    );
  }
  const [stoppingTurns, setStoppingTurns] = useState<Set<string>>(new Set());
  const stopRequests = useRef(new Set<string>());
  const pendingSend = useRef<{
    chatID: string;
    turnID: string;
    accepted: Promise<Chat | null>;
  } | null>(null);
  const [permissionOpen, setPermissionOpen] = useState(false);
  const [preview, setPreview] = useState<{
    file: Attachment;
    url: string;
    chatID?: string;
  } | null>(null);
  const localFileContext = useMemo(
    () => ({
      openFile: project && !meetingNotes ? openLocalFile : undefined,
      imageURL: project && !meetingNotes
        ? (target: LocalFileTarget) => projectFileURL(project, target.path, "image", fileChatID)
        : undefined,
      previewImage: (name: string, url: string) => setPreview({
        file: { id: url, name, media_type: "image/unknown", size: 0 },
        url,
        chatID: fileChatID || undefined,
      }),
    }),
    [project, fileChatID, openLocalFile, meetingNotes],
  );
  const filesRef = useRef(files);
  filesRef.current = files;
  useEffect(() => () => {
    voiceSessionRequests.current.abort();
    for (const url of composerURLs.current) URL.revokeObjectURL(url);
    composerURLs.current.clear();
    for (const draft of editedQueueDrafts.current.values())
      releaseAttachments(draft.files);
  }, []);
  const history = useRef<HTMLDivElement>(null),
    content = useRef<HTMLDivElement>(null),
    serviceWorker = useRef<ServiceWorkerRegistration | null>(null),
    follow = useRef(true),
    activeID = useRef(chatID);
  const latestScroll = useRef<ReturnType<typeof createLatestScroll> | null>(null);
  const [notificationChat, setNotificationChat] = useState<{
    id: string;
    account?: string;
  }>(() => ({ id: notificationChatFromURL(window.location.href) }));
  const desktopAccount = useRef<string | null>(null);
  const [notificationInbox, setNotificationInbox] = useState(() =>
    notificationInboxFromURL(window.location.href),
  );
  const [desktopNotification, setDesktopNotification] = useState(() =>
    takeDesktopNotification(),
  );
  activeID.current = chatID;
  const selection = useRef({ project, chatID, draftVersion });
  const activeUser = useRef(user?.id);
  const submission = useRef(false);
  const deliverRef = useRef(false);
  const [delivering, setDelivering] = useState(false);
  const adoptedChatID = useRef("");
  selection.current = { project, chatID, draftVersion };
  activeUser.current = user?.id;
  useLayoutEffect(() => {
    const value = composerDrafts.current.get(draftKey);
    if (value) {
      composerDrafts.current.delete(draftKey);
      composerDrafts.current.set(draftKey, value);
    }
  }, [draftKey]);
  // Cached draft, optimistic turn, and open preview may share the same URL.
  // Release only once the last consumer is gone, including after eviction.
  useEffect(() => {
    const used = new Set<string>();
    const retain = (items: readonly Attachment[]) => {
      for (const file of items) if (file.preview_url) used.add(file.preview_url);
    };
    for (const value of composerDrafts.current.values()) {
      retain(value.files);
      for (const failed of value.failed) {
        retain(failed.files);
        if (failed.voice) used.add(failed.voice.objectURL);
      }
    }
    for (const pending of [pendingComposer.current, pendingVoice.current]) {
      if (!pending || pending.removed) continue;
      retain(pending.files);
      if (pending.voice) used.add(pending.voice.objectURL);
    }
    for (const turn of chat?.turns || []) retain(turn.attachments || []);
    for (const part of chat?.transcript.parts || []) if (part.voice) used.add(part.voice.url);
    for (const delivery of localDeliveries) if (!delivery.retired) {
      retain(delivery.files);
      if (delivery.voice) used.add(delivery.voice.url);
    }
    if (preview) used.add(preview.url);
    for (const url of composerURLs.current) if (!used.has(url)) {
      URL.revokeObjectURL(url);
      composerURLs.current.delete(url);
    }
  });
  function adoptComposer(from: string, to: string) {
    const cached = composerDrafts.current.get(from);
    if (from === to || !cached) return;
    // These recordings belong to this draft even though they already have a
    // server upload target. Don't carry them into an unrelated conversation.
    const bound = cached.failed.filter(item => item.createdChat);
    composerDrafts.current.delete(from);
    if (bound.length) composerDrafts.current.set(from, { ...emptyComposer, failed: bound });
    const moving = { ...cached, failed: cached.failed.filter(item => !item.createdChat) };
    if (hasComposerDraftContent(moving) || moving.failed.length) updateComposerDraft(to, moving, to);
  }
  function pruneComposerDrafts(nextProjects: Project[], nextChats: Chat[], removedChat?: Chat) {
    const projects = new Set(nextProjects.map(item => item.id));
    const owner = activeUser.current;
    const chats = new Set(nextChats.map(item => composerKey(item.project_id, item.id, owner)));
    const removed = removedChat && composerKey(removedChat.project_id, removedChat.id, owner);
    const isRemoved = (key: string) => {
      const [project] = JSON.parse(key) as [string, string];
      return !projects.has(project) || key === removed || (latestComposerNavigation.current.has(key) && !chats.has(key));
    };
    for (const pending of [pendingComposer.current, pendingVoice.current]) {
      if (pending && isRemoved(pending.key)) pending.removed = true;
    }
    let changed = false;
    for (const key of composerDrafts.current.keys()) if (isRemoved(key)) {
      composerDrafts.current.delete(key);
      changed = true;
    }
    for (const [key, draft] of editedQueueDrafts.current) if (isRemoved(key)) {
      releaseAttachments(draft.files);
      editedQueueDrafts.current.delete(key);
    }
    latestComposerNavigation.current = chats;
    if (changed) refreshComposer(value => value + 1);
  }
  function latest() {
    if (history.current) cancelTypographyScroll(history.current);
    follow.current = true;
    latestScroll.current?.latest();
    setShowLatest(false);
  }
  function fail(e: unknown) {
    setError(e instanceof Error ? e.message : t("Request failed"));
  }
  useEffect(() => {
    let active = true;
    let starting = true;
    const controller = new AbortController();
    const timeout = setTimeout(() => controller.abort(), 8000);
    const version = api<{ version: string; server_name?: string }>(
      "/version",
      undefined,
      controller.signal,
    ).then((value) => {
      if (typeof value?.version !== "string" || !value.version)
        throw new Error(t("The server returned an invalid response"));
      if (!active) return;
      setVersion(value.version);
      if (!liveServerName.current) {
        setServerName(value.server_name?.trim() || "Home");
        notifyDesktopServerName(value.server_name?.trim() || "Home");
      }
    });
    const session = api<{ user: User; csrf: string; delegation_preferences_api?: boolean }>(
      "/me",
      undefined,
      controller.signal,
    ).then((v) => {
      if (!v?.user?.id || typeof v.csrf !== "string")
        throw new Error(t("The server returned an invalid response"));
      if (!active) return;
      setUser(v.user);
      setCSRF(v.csrf);
      setDelegationCapability({ owner: v.user.id, server: delegationServer, supported: v.delegation_preferences_api === true });
    });
    void Promise.allSettled([version, session]).then(([server, account]) => {
      if (!active) return;
      starting = false;
      clearTimeout(timeout);
      const failure = server.status === "rejected"
        ? server.reason
        : account.status === "rejected" &&
            !(account.reason instanceof APIError && account.reason.status === 401)
          ? account.reason
          : undefined;
      setServerAvailable(!failure);
      if (failure) fail(failure);
      setReady(true);
    });
    const expire = () => {
      resetIntelligentUIRuntimeHost();
      setIntelligentUIAuthEpoch((value) => value + 1);
      stopChatWatchdog.current?.();
      // An authentication rejection still confirms the server is reachable.
      setServerAvailable(true);
      // 冷启动点击可能在登录前遇到 /me 返回 401。
      // 一旦会话已加载，登录失效后就不能保留该账号的点击目标。
      if (isDesktopChat() && (!starting || activeUser.current)) {
        setDesktopNotification(null);
        takeDesktopNotification();
        setNotificationChat({ id: "" });
        setNotificationInbox(null);
      }
      for (const value of localDeliveriesRef.current) retireDelivery(value);
      for (const draft of editedQueueDrafts.current.values())
        releaseAttachments(draft.files);
      editedQueueDrafts.current.clear();
      directInbox.reset();
      setGroupPicker(null);
      profileCache.reset();
      setUser(null);
      setDelegationCapability(undefined);
      setFederationDisplay(undefined);
      setDesktopLoginOpen(false);
      setChat(null);
      setChats([]);
      setProjects([]);
      setProject("");
      setChatID("");
      setAppearanceOpen(false);
      setAvatarOpen(false);
      composerSession.current++;
      pendingComposer.current = null;
      voiceSessionRequests.current.abort();
      voiceSessionRequests.current = new AbortController();
      const voice = pendingVoice.current;
      pendingVoice.current = null;
      if (voice?.queue) {
        deliverRef.current = false;
        setDelivering(false);
      } else if (voice) {
        pendingSend.current = null;
        submission.current = false;
        setPosting(false);
      }
      composerDrafts.current.clear();
      latestComposerNavigation.current.clear();
      setPreview(null);
      setCSRF("");
    };
    window.addEventListener("auth-expired", expire);
    return () => {
      active = false;
      clearTimeout(timeout);
      controller.abort();
      window.removeEventListener("auth-expired", expire);
    };
  }, []);
  useEffect(() => {
    if (!ready || !isDesktopChat()) return;
    const account = user?.id || "";
    const changed = desktopAccount.current !== account;
    desktopAccount.current = account;
    void notifyDesktopViewChanged(viewedChatID, changed).catch(() => {});
  }, [ready, user?.id, viewedChatID]);
  useEffect(() => {
    messageStream.current?.view();
  }, [user?.id, viewedChatID]);
  useEffect(() => {
    if (!user || isDesktopChat()) return;
    const controller = new AbortController();
    void syncExistingPush(locale, controller.signal).catch(() => {});
    return () => controller.abort();
  }, [user?.id, locale]);
  useEffect(() => {
    const receive = () => {
      const target = takeDesktopNotification();
      if (target) setDesktopNotification(target);
    };
    const unsubscribe = subscribeDesktopNotifications(receive);
    receive();
    return unsubscribe;
  }, []);
  useEffect(() => {
    if (!user || !desktopNotification) return;
    setDesktopNotification(null);
    if (desktopNotification.user !== user.id) return;
    const url = new URL(desktopNotification.url, window.location.origin);
    const item = url.searchParams.get("kanban_item");
    const project = url.searchParams.get("project");
    if (item && project && url.searchParams.get("account") === user.id) {
      setRequestedThreadDraft({ project, thread: item, account: user.id });
      return;
    }
    const inbox = notificationInboxFromURL(url.href);
    if (inbox && inbox.user === user.id) {
      setNotificationInbox(inbox);
      return;
    }
    const id = notificationChatFromURL(url.href);
    if (id) setNotificationChat({ id, account: user.id });
  }, [desktopNotification, user?.id]);
  useEffect(() => {
    const owner = user?.id;
    const id = notificationChat.id;
    if (!owner || !id) return;
    const controller = new AbortController();
    const current = () =>
      !controller.signal.aborted && activeUser.current === owner;
    const consume = () => {
      const url = new URL(location.href);
      if (url.searchParams.get("chat") === id) {
        url.searchParams.delete("chat");
        window.history.replaceState(null, "", url);
      }
      setNotificationChat((target) =>
        target === notificationChat ? { id: "" } : target,
      );
    };
    if (notificationChat.account && notificationChat.account !== owner) {
      consume();
      return;
    }
    // 插件会话不会出现在侧栏，通知必须直接解析已授权的会话。
    void api<Chat>(
      "/chats/" + encodeURIComponent(id),
      undefined,
      controller.signal,
    )
      .then((chat) => {
        if (!current()) return;
        consume();
        if (!chat.project_plugin || chat.project_plugin === "meetings") {
          directInbox.close();
          openChat(chat);
          return;
        }
        const plugin = projectPlugins.find(
          (item) => item.id === chat.project_plugin,
        );
        if (!plugin) throw new Error(t("Project plugin is unavailable"));
        location.assign(
          isDesktopChat()
            ? desktopProjectPluginURL(plugin, chat.project_id, owner, chat.id)
            : projectPluginURL(plugin, chat.project_id, owner, serverName, chat.id),
        );
      })
      .catch((error) => {
        if (!current()) return;
        consume();
        fail(error);
      });
    return () => controller.abort();
  }, [notificationChat, user?.id]);
  useEffect(() => {
    if (!user || !messagingConnected || !notificationInbox) return;
    setNotificationInbox(null);
    const url = new URL(window.location.href);
    url.searchParams.delete("inbox");
    url.searchParams.delete("recipient");
    window.history.replaceState(null, "", url);
    if (notificationInbox.user !== user.id) return;
    const peer = notificationInbox.peer;
    const known = isPeopleGroup(peer)
      ? peer === onlineChatRoom ||
        inbox.groups.some((group) => group.id === peer) ||
        inbox.messages.some((message) => message.group && message.to === peer)
      : profiles.people.some((person) => person.id === peer) ||
        inbox.people.some((person) => person.id === peer);
    if (known) {
      directInbox.open(peer, [...profiles.people, ...inbox.people]);
      setSidebar(false);
    } else {
      setError(
        t(
          "This conversation is no longer available. Messages are only kept in an open page.",
        ),
      );
    }
  }, [
    notificationInbox,
    user?.id,
    messagingConnected,
    profiles,
    inbox.groups,
    inbox.people,
    inbox.messages,
  ]);
  useEffect(() => {
    if (isDesktopChat() || !("serviceWorker" in navigator)) return;
    const receive = (event: MessageEvent) => {
      if (
        event.data?.type === "OPEN_INBOX" &&
        typeof event.data.peerID === "string" &&
        typeof event.data.userID === "string"
      ) {
        const target = notificationInboxFromURL(
          new URL(
            "/?" +
              new URLSearchParams({
                inbox: event.data.peerID,
                recipient: event.data.userID,
              }),
            window.location.origin,
          ).href,
        );
        if (!target) return;
        event.ports[0]?.postMessage({ handled: true });
        setNotificationInbox(target);
        return;
      }
      if (
        event.data?.type !== "OPEN_CHAT" ||
        typeof event.data.chatID !== "string"
      )
        return;
      const id = notificationChatFromURL(
        new URL(
          "/?chat=" + encodeURIComponent(event.data.chatID),
          window.location.origin,
        ).href,
      );
      if (!id) return;
      event.ports[0]?.postMessage({ handled: true });
      setNotificationChat({ id });
    };
    navigator.serviceWorker.addEventListener("message", receive);
    return () =>
      navigator.serviceWorker.removeEventListener("message", receive);
  }, []);
  useEffect(() => {
    // Desktop updates ship these assets with the executable, not a PWA.
    if (isDesktopChat()) return;
    const handler = (e: Event) => {
      e.preventDefault();
      setInstall(e as BeforeInstallPromptEvent);
    };
    window.addEventListener("beforeinstallprompt", handler);
    if ("serviceWorker" in navigator && window.isSecureContext) {
      navigator.serviceWorker
        .register(appURL("/sw.js"), { scope: appURL("/") })
        .then((reg) => {
          serviceWorker.current = reg;
          if (reg.waiting) setUpdate(true);
          reg.addEventListener("updatefound", () => {
            const next = reg.installing;
            next?.addEventListener("statechange", () => {
              if (
                next.state === "installed" &&
                navigator.serviceWorker.controller
              )
                setUpdate(true);
            });
          });
        })
        .catch(() => {});
    }
    return () => window.removeEventListener("beforeinstallprompt", handler);
  }, []);
  useEffect(() => {
    if (!user) {
      setADBPairings([]);
      setOnline([]);
      setMessagingConnected(false);
      setASR({
        enabled: false,
        installed: false,
        ready: false,
        max_duration_ms: 120_000,
        max_bytes: 4 * 1024 * 1024,
      });
      directInbox.reset();
      return;
    }
    let cancelled = false;
    let realtimeConnected = false;
    let navigationVersion = 0;
    let previousIDs: Set<string> | undefined;
    let initializedAgents = false;
    const controller = new AbortController();
    void api<ASRCapability>("/asr", undefined, controller.signal)
      .then((cap) => {
        if (!cancelled && cap) setASR(cap);
      })
      .catch(() => {});
    const receiveProfiles = (value: ProfileSnapshot) => {
      if (cancelled) return;
      profileCache.accept(value);
    };
    const receiveNavigation = (navigation: Navigation) => {
      if (cancelled) return;
      sidebarPreferences.accept(navigation.sidebar);
      navigationVersion++;
      const p = Array.isArray(navigation?.projects) ? navigation.projects : [];
      const navigationChats = Array.isArray(navigation?.chats)
        ? navigation.chats.filter((item) => !item.project_plugin)
        : [];
      setChat((old) => {
        const next = navigationChats.find((item) => item.id === old?.id);
        if (!old || !next) return old;
        return {
          ...old,
          ...(next.updated_at >= old.updated_at
            ? { title: next.title, participants: next.participants, kanban_item_ids: next.kanban_item_ids, ...libraryMCPMetadata(next) }
            : {}),
          ...chatCapabilities(next),
        };
      });
      pruneComposerDrafts(p, navigationChats);
      setProjects(p);
      setChats((old) => mergeNavigationChats(old, navigationChats));
      const current = selection.current;
      if (
        !p.some((v) => v.id === current.project) ||
        (!previousIDs && !current.chatID)
      ) {
        activeID.current = "";
        setChat(null);
        const recent = sortedSidebarChats(navigationChats)[0];
        setProject(recent?.project_id || p[0]?.id || "");
        setChatID(recent?.id || "");
      } else if (
        previousIDs?.has(current.chatID) &&
        !navigationChats.some((c) => c.id === current.chatID)
      ) {
        activeID.current = "";
        setChat(null);
        setChatID("");
      }
      previousIDs = new Set(navigationChats.map((item) => item.id));
    };
    const receiveAgents = (value: Agent[]) => {
      if (cancelled) return;
      const discovered = Array.isArray(value) ? value : [];
      setAgents(discovered);
      if (!initializedAgents) {
        initializedAgents = true;
        const available = discovered.find((v) => v.enabled && v.installed);
        // A chat snapshot can arrive before the initial agent directory.
        // Its selection must survive that later directory initialization.
        if (available && !selection.current.chatID) {
          const selected = chooseModel(
            available,
            supportsAgentConfig(available.backend) ? "" : available.catalog.defaultModel ||
              available.catalog.models?.[0]?.model ||
              "",
          );
          setBackend(selected.backend);
          setModel(selected.model);
          setEffort(selected.effort);
        }
      }
    };
    let loading = false;
    const loadNavigation = (initial = false) => {
      if (loading) return;
      loading = true;
      const version = navigationVersion;
      void profileCache
        .load(
          () => api<ProfileSnapshot>("/profiles", undefined, controller.signal),
          controller.signal,
        )
        .catch(() => {});
      void Promise.all([
        api<Navigation>("/navigation", undefined, controller.signal),
        api<Agent[]>("/agents", undefined, controller.signal),
      ])
        .then(([navigation, discovered]) => {
          // A delayed fallback must not overwrite a newer WebSocket snapshot.
          if (cancelled || version !== navigationVersion) return;
          receiveNavigation(navigation);
          receiveAgents(discovered);
        })
        .catch((error) => {
          if (initial && !cancelled && version === navigationVersion)
            fail(error);
        })
        .finally(() => {
          loading = false;
        });
    };
    const desktop = isDesktopChat();
    let federationSyncedBySocket = false;
    let federationLoading = false;
    let federationRevision = 0;
    const loadTargets = () => {
      if (!desktop || federationSyncedBySocket || federationLoading) return;
      federationLoading = true;
      const revision = federationRevision;
      void loadFederationTargets(controller.signal)
        .then(
          (value) => {
            // 迟到的 HTTP 响应不能覆盖更新的 WebSocket 快照。
            if (!cancelled && revision === federationRevision)
              setFederationDisplay({ account: user.id, targets: value });
          },
          () => {},
        )
        .finally(() => {
          federationLoading = false;
        });
    };
    loadNavigation(true);
    loadTargets();
    const offSelection = desktop ? subscribeDesktopServerSelection(loadTargets) : undefined;
    const stream = subscribeWorkspaceEvents(
      {
        navigation: receiveNavigation,
        sessionNotification: (value) => {
          if (!cancelled) sessionNotifications.receive(value);
        },
        agents: receiveAgents,
        profiles: receiveProfiles,
        server: (value) => {
          if (cancelled) return;
          liveServerName.current = true;
          setServerName(value.server_name.trim() || "Home");
          notifyDesktopServerName(value.server_name.trim() || "Home");
        },
        asr: (value) => {
          if (!cancelled && value) setASR(value);
        },
        adbPairings: value => {
          if (!cancelled) setADBPairings(value);
        },
        federationTargets: desktop
          ? (targets) => {
              if (cancelled) return;
              federationSyncedBySocket = true;
              ++federationRevision;
              setFederationDisplay({ account: user.id, targets });
            }
          : undefined,
        presence: (people) => {
          if (!cancelled) setOnline(people);
        },
        connected: (value) => {
          realtimeConnected = value;
          if (!value) federationSyncedBySocket = false;
          if (!cancelled) setMessagingConnected(value);
          if (!cancelled) setServerAvailable(value);
          if (!value && !cancelled) setOnline([]);
          if (!value && !cancelled) setADBPairings([]);
        },
        expired: () => window.dispatchEvent(new Event("auth-expired")),
        groups: (groups) => {
          if (!cancelled) directInbox.groups(groups);
        },
        directMessage: (message) => {
          if (!cancelled)
            directInbox.receive(
              message,
              user.id,
              document.visibilityState === "visible",
              profileCache.snapshot().people,
            );
        },
      },
      {
        open: () => {
          const url = dshCompactEventsURL(new URL(appURL("/api/events"), window.location.href));
          url.protocol = url.protocol === "https:" ? "wss:" : "ws:";
          url.searchParams.set("agent_profiles", "1");
          url.searchParams.set("dsh_native", "1");
          return new WebSocket(url);
        },
        csrf: getCSRF,
        explicitRead: isRemoteDesktopChat(),
        visible: () => document.visibilityState === "visible",
        view: () => ({
          focused: !isLocalDesktopChat() && (
            (isRemoteDesktopChat() ? desktopSessionForeground() : undefined)
            ?? (document.visibilityState === "visible" && document.hasFocus())
          ),
          chat: viewedChat.current,
        }),
        checkAuth: (signal) => api("/me", undefined, signal),
        activity: desktop ? notifyDesktopServerHeartbeat : undefined,
      },
    );
    messageStream.current = stream;
    const offRecovery = subscribeDesktopServerRecovery(() => stream.resume());
    const offSessionForeground = isRemoteDesktopChat()
      ? subscribeDesktopSessionForeground(stream.view)
      : undefined;
    const resume = () => {
      if (document.visibilityState === "visible") directInbox.read();
      stream.resume();
      loadTargets();
      if (!realtimeConnected) loadNavigation();
    };
    const visibility = () => {
      stream.visibility();
      if (document.visibilityState === "visible") resume();
    };
    const blur = () => stream.view();
    // 各自按是否收到实时快照回退；旧服务可能支持 WebSocket 却不发送互信事件。
    const refresh = setInterval(() => {
      if (!realtimeConnected) loadNavigation();
      loadTargets();
    }, 15000);
    window.addEventListener("focus", resume);
    window.addEventListener("blur", blur);
    window.addEventListener("online", resume);
    document.addEventListener("visibilitychange", visibility);
    return () => {
      cancelled = true;
      controller.abort();
      offSelection?.();
      offRecovery();
      offSessionForeground?.();
      stream.close();
      if (messageStream.current === stream) messageStream.current = null;
      clearInterval(refresh);
      window.removeEventListener("focus", resume);
      window.removeEventListener("blur", blur);
      window.removeEventListener("online", resume);
      document.removeEventListener("visibilitychange", visibility);
    };
  }, [user?.id]);
  useEffect(() => {
    if (!user || !missingProfileIDs) return;
    const controller = new AbortController();
    // One batched lookup for missing identities, never one request per avatar.
    const timer = setTimeout(() => {
      void profileCache
        .load(
          () => api<ProfileSnapshot>("/profiles", undefined, controller.signal),
          controller.signal,
        )
        .catch(() => {});
    }, 50);
    return () => {
      clearTimeout(timer);
      controller.abort();
    };
  }, [user?.id, missingProfileIDs]);
  useEffect(() => {
    setPicker(false);
    setPermissionOpen(false);
    setPreview(null);
    setCommandNotice(null);
    setCommandDismissed(false);
    // 首次发送接入不是导航，保持当前乐观状态。
    if (adoptedChatID.current !== chatID || !chatID) {
      setError("");
      setChat(null);
    }
    adoptedChatID.current = "";
    historyAnchor.current = null;
    initialHistoryScroll.current = chatID;
    setHistoryLoadError(false);
    follow.current = true;
    setConnected(true);
    if (!chatID || !user) return;
    return subscribeChatEvents(
      chatID,
      {
        snapshot: (v) => {
          if (activeID.current !== chatID) return;
          restoreEditedQueueDraft(chatID);
          setChat((old) => reconcile(old, v));
          setChats((old) =>
            old.map((item) =>
              item.id === v.id && item.updated_at <= v.updated_at
                ? { ...item, title: v.title, participants: v.participants, kanban_item_ids: v.kanban_item_ids, ...chatCapabilities(v), ...libraryMCPMetadata(v), ...nativeHistoryMetadata(v), ...(supportsAgentConfig(v.backend) && { status: hasRunningTurn(v) ? "running" : v.status, updated_at: v.updated_at }) }
                : item,
            ),
          );
        },
        metadata: (v) => {
          if (activeID.current !== chatID) return;
          setChat((old) => reconcileMetadata(old, v));
          setChats((old) =>
            old.map((item) => reconcileMetadata(item, v) ?? item),
          );
        },
        turn: (v) => {
          if (activeID.current !== chatID) return;
          setChat((old) => {
            if (old?.id !== chatID) return old;
            return reconcileChatTurn(old, v);
          });
          setChats((old) =>
            old.map((c) =>
              c.id === chatID && c.updated_at <= v.updated_at
                ? {
                    ...c,
                    title: v.title,
                    backend: v.backend,
                    ...(v.agent_state !== undefined && { agent_state: v.agent_state }),
                    ...nativeHistoryMetadata(v),
                    model: v.model,
                    reasoning_effort: v.reasoning_effort,
                    status: supportsAgentConfig(v.backend) && v.turns?.some(turn => turn.status === "running") ? "running" : v.status,
                    updated_at: v.updated_at,
                  }
                : c,
            ),
          );
        },
        connected: (value) => {
          if (activeID.current === chatID) setConnected(value);
        },
        error: fail,
      },
      {
        open: (path) => {
          const url = dshCompactEventsURL(new URL(appURL(path), window.location.href));
          return new EventSource(url.toString());
        },
        snapshot: (signal) => api<Chat>("/chats/" + chatID, undefined, signal),
        checkAuth: (signal) => api("/me", undefined, signal),
      },
    );
  }, [project, chatID, draftVersion, user?.id]);
  useEffect(() => {
    if (
      !chat ||
      chat.id !== chatID ||
      !user ||
      historyLoadError ||
      !chat.history?.has_more ||
      !chat.history.before ||
      chat.history.error
    )
      return;
    const controller = new AbortController();
    const before = chat.history.before;
    fetchOlderHistory(
      chat,
      (path, signal) => api<Chat>(path, undefined, signal),
      controller.signal,
    )
      .then((page) => {
        if (!page || controller.signal.aborted || activeID.current !== page.id)
          return;
        const element = history.current;
        if (element)
          historyAnchor.current = {
            id: page.id,
            height: element.scrollHeight,
            top: element.scrollTop,
          };
        setChat((old) =>
          old?.id === page.id && old.history?.before === before
            ? prependHistory(old, page)
            : old,
        );
      })
      .catch(() => {
        if (!controller.signal.aborted) setHistoryLoadError(true);
      });
    return () => controller.abort();
  }, [
    chat?.id,
    chat?.history?.before,
    chat?.history?.has_more,
    chat?.history?.error,
    chat?.backend === "deepseek-harness" ? chat.native_history?.version : undefined,
    chatID,
    user?.id,
    historyLoadError,
  ]);
  const selectedAgent = agents.find((agent) => agent.backend === backend);
  const activeAgentState = chat?.backend === backend ? chat.agent_state : undefined;
  const mediaAvailable = agentControl(backend, activeAgentState, "media", selectedAgent);
  const models = !supportsAgentConfig(backend) ? selectedAgent?.catalog.models || [] : [];
  const selectedAvailable =
    !!selectedAgent?.enabled && !!selectedAgent?.installed;
  const composerReady =
    projects.some((p) => p.id === project) && (!chatID || chat?.id === chatID);
  const canCreate =
    projects.find((p) => p.id === project)?.can_create !== false;
  const composerWritable =
    composerReady && !!user && (chat ? canEditChat(chat, user.id) : canCreate);
  const composerStoppable = composerReady && !!user && !!chat && canStopChat(chat, user.id);
  const dshPrepareBase = JSON.stringify([user?.id, serverSelection, desktopSelection, project, backend, draftVersion,
    selectedAgent?.version, selectedAgent?.config_revision,
    projects.find(value => value.id === project)?.directory_revision]);
  const dshExecutionPath = chatID && fileChatID === chatID ? sessionWorkspace.selection?.latest.path : undefined;
  const dshPreparationRef = useRef<{ base: string; id: string; source?: string; executionPath?: string; active: boolean; discovered?: boolean; job: DSHPreparation;
    config?: AgentConfigSelection; configRevision: number } | null>(null);
  const dshPrepareFrame = useRef<{ base: string; id: string; allowed: boolean; source?: string; executionPath?: string }>({ base: "", id: "", allowed: false });
  const [dshPrepareStatus, setDSHPrepareStatus] = useState({ key: "", pending: false, error: "" });
  const acpPreparationRef = useRef<{ base: string; id: string; active: boolean; session: number;
    config?: AgentConfigSelection; configRevision: number } | null>(null);
  const acpPrepareFrame = useRef({ base: "", id: "", allowed: false });
  const [acpPrepareStatus, setACPPrepareStatus] = useState<{ key: string; pending: boolean; error: string; attempted: boolean;
    operation?: NonNullable<typeof acpPreparationRef.current> }>({ key: "", pending: false, error: "", attempted: false });
  const dshPrepareKey = dshPrepareBase + "\0" + chatID;
  const manualPrepareKey = JSON.stringify([dshPrepareBase, chatID, dshExecutionPath, chat?.native_history?.source_id]);
  const manualPrepareScope = useRef(manualPrepareKey); manualPrepareScope.current = manualPrepareKey;
  const manualPrepareOperation = useRef<object | null>(null);
  const [manualPrepareStatus, setManualPrepareStatus] = useState<{ key: string; operation: object } | null>(null);
  const manualPreparing = manualPrepareStatus?.key === manualPrepareKey;
  const commandOperation = activeCommandOperation(chat?.id === chatID && chat.backend === "deepseek-harness" ? chat : null);
  const compactPending = pendingCompact?.key === dshPrepareKey ? pendingCompact : null;
  const compactBusy = chat?.backend === "deepseek-harness" && (!!compactPending || !!chat.command_operation &&
    !chat.command_results?.some(result => result.id === chat.command_operation?.id && result.status !== undefined));
  async function reloadCommandChat(signal?: AbortSignal, releaseUnknown = false) {
    const id = chatID, owner = user?.id, session = composerSession.current;
    const snapshot = await api<Chat>("/chats/" + encodeURIComponent(id), undefined, signal);
    if (snapshot?.id !== id) throw new Error(t("The server returned an invalid response"));
    if (signal?.aborted || composerSession.current !== session || activeUser.current !== owner || activeID.current !== id) return;
    const latest = chatSnapshot.current;
    setChat(previous => reconcile(previous, snapshot));
    setChats(values => values.map(previous => previous.id === id ? reconcile(previous, snapshot) : previous));
    if (!latest || latest.id === id && snapshot.updated_at >= latest.updated_at)
      setCompactHistoryError(previous => previous?.key === dshPrepareKey ? null : previous);
    // 显式 Reload 的权威空闲快照可以解除未知围栏，但不证明提交成功，也不清草稿。
    if (releaseUnknown && compactPending?.unknown && snapshot.command_operation === null &&
      (!latest || latest.id === id && snapshot.updated_at >= latest.updated_at) &&
      !activeCommandOperation(reconcile(latest?.id === id ? latest : null, snapshot))) {
      setPendingCompact(previous => previous?.key === dshPrepareKey && previous.unknown ? null : previous);
      setCommandNotice({ chatID: id, project, text: t("Native command outcome is unknown.") });
    }
  }
  const dshPreparing = dshPrepareStatus.key === dshPrepareKey && dshPrepareStatus.pending || backend === "deepseek-harness" && manualPreparing;
  const acpPrepareKey = dshPrepareBase + "\0" + chatID;
  const acpPreparing = acpPrepareStatus.key === acpPrepareKey && acpPrepareStatus.pending || isACP(backend) && manualPreparing;
  const dshPrepareError = dshPrepareStatus.key === dshPrepareKey ? dshPrepareStatus.error : "";
  async function prepareNativeCommands() {
    if (!dshPrepareFrame.current.allowed || dshPreparing || posting || submission.current ||
      agentConfig.saving || agentConfig.selectionPending || agentConfig.staleDraft || agentConfig.invalidDraftIDs.length) return;
    const session = composerSession.current, owner = user?.id, origin = selection.current;
    let operation = dshPreparationRef.current;
    if (!operation || operation.base !== dshPrepareBase || operation.id !== chatID ||
      operation.source && operation.source !== chat?.native_history?.source_id ||
      operation.executionPath && operation.executionPath !== dshExecutionPath) {
      operation = { base: dshPrepareBase, id: chatID, source: chat?.native_history?.source_id, executionPath: dshExecutionPath, active: false, job: {},
        config: draftAgentConfig, configRevision: composerDrafts.current.get(draftKey)?.agentConfigRevision || 0 };
      dshPreparationRef.current = operation;
    }
    if (operation.active) return;
    if (dshCommands.catalog?.commands_ready === false && !dshPrepareError) operation.job = {};
    if (!operation.job.state) {
      // 准备尚未成功时允许显式重试采用最新有效模型草稿；身份读取重试不重放准备。
      operation.config = draftAgentConfig;
      operation.configRevision = composerDrafts.current.get(draftKey)?.agentConfigRevision || 0;
    }
    operation.active = true;
    const current = (snapshot?: Chat) => {
      const frame = dshPrepareFrame.current;
      const matches = dshPreparationRef.current === operation && composerSession.current === session && activeUser.current === owner &&
        frame.base === operation.base && frame.id === operation.id && frame.allowed &&
        (!operation.source || frame.source === operation.source) &&
        (!operation.executionPath || frame.executionPath === operation.executionPath) &&
        (!snapshot || !frame.source || frame.source === snapshot.native_history?.source_id);
      // 同一受管 chat 首次目录读取可补全路径；已确认路径的后续变更仍使操作失效。
      if (matches && !operation.executionPath) operation.executionPath = frame.executionPath;
      return matches;
    };
    const statusKey = () => operation.base + "\0" + operation.id;
    setDSHPrepareStatus({ key: statusKey(), pending: true, error: "" });
    setError("");
    try {
      await prepareDSHCommands(operation.job, { projectID: project, chat, selection: operation.config, current,
        libraryMCPSelection: draftMCPSelection === undefined ? pendingMCPDraft?.libraryMCPSelection : draftMCPSelection,
        libraryMCPSupported, discoverCommands: true,
        adopt: created => {
          operation.id = created.id;
          operation.config = agentConfig.adoptChat(created.id, agentComposerScope(created.id), operation.config);
          const nextKey = composerKey(project, created.id, owner);
          adoptComposer(draftKey, nextKey);
          const cached = composerDrafts.current.get(nextKey);
          if (cached && (cached.agentConfigRevision || 0) === operation.configRevision)
            updateComposerDraft(nextKey, { ...cached, agentConfigSelection: operation.config }, nextKey);
          permissions.adoptChat(created.id);
          adoptedChatID.current = activeID.current = created.id;
          selection.current = { ...origin, chatID: created.id };
          dshPrepareFrame.current = { ...dshPrepareFrame.current, id: created.id };
          setChats(values => [created, ...values.filter(value => value.id !== created.id)]);
          setChat({ ...created, transcript: created.transcript || { parts: [] }, turns: created.turns || [] });
          setChatID(created.id);
          setDSHPrepareStatus({ key: statusKey(), pending: true, error: "" });
        },
        accept: ready => {
          const nextKey = composerKey(project, ready.id, owner), cached = composerDrafts.current.get(nextKey);
          if (cached && (cached.agentConfigRevision || 0) === operation.configRevision)
            updateComposerDraft(nextKey, { ...cached, agentConfigSelection: undefined }, nextKey);
          operation.source = ready.native_history?.source_id;
          operation.discovered = true;
          dshPrepareFrame.current = { ...dshPrepareFrame.current, source: operation.source };
          setChat(ready);
          setChats(values => values.map(value => value.id === ready.id ? ready : value));
          setCommandDismissed(false);
          dshCommands.retry();
        },
      });
      if (current()) requestAnimationFrame(() => document.getElementById("chat-message")?.focus({ preventScroll: true }));
    } catch (error) {
      if (current()) {
        const message = error instanceof Error ? error.message : t("Request failed");
        setDSHPrepareStatus({ key: statusKey(), pending: false, error: message });
        fail(error);
      }
    } finally {
      operation.active = false;
      // 作用域／权限撤销也必须结束所属 pending，不能使恢复权限后的同一草稿永久锁定。
      setDSHPrepareStatus(value => value.key === statusKey() ? { ...value, pending: false } : value);
    }
  }
  async function prepareAgent() {
    if (backend === "deepseek-harness" && (!chat?.native_history?.source_id || chat.agent_state?.connected !== true || dshPrepareError)) {
      await prepareNativeCommands(); return;
    }
    const owner = user?.id, selectedProject = project, session = composerSession.current, selectedBackend = backend;
    if (!owner || !composerWritable || !supportsAgentConfig(backend)) return;
    const id = chatID;
    if (!id || posting || submission.current || compactBusy || dshPreparing || acpPreparing || agentConfig.saving || chat?.status === "running") return;
    if (agentConfig.selectionPending || agentConfig.staleDraft || agentConfig.invalidDraftIDs.length) return;
    const submitted = composerDrafts.current.get(draftKey);
    const operation = {}, scope = manualPrepareKey;
    manualPrepareOperation.current = operation;
    setManualPrepareStatus({ key: scope, operation });
    const current = () => manualPrepareOperation.current === operation && manualPrepareScope.current === scope &&
      composerSession.current === session && activeBackend.current === selectedBackend && activeUser.current === owner &&
      activeID.current === id && selection.current.project === selectedProject;
    try {
      const state = await api<AgentState>("/chats/" + encodeURIComponent(id) + "/agent",
        optionalAgentConfigOptions(selectedBackend, agentConfig.resolveSelection(draftAgentConfig).selection));
      if (!current()) return;
      if (state.status === "ready" && state.connected) {
        const cached = composerDrafts.current.get(draftKey);
        if (cached && cached.agentConfigSelection !== undefined && cached.agentConfigRevision === submitted?.agentConfigRevision)
          updateComposerDraft(draftKey, { ...cached, agentConfigSelection: undefined });
      }
      setChat(value => value?.id === id ? { ...value, agent_state: state } : value);
      setChats(values => values.map(value => value.id === id ? { ...value, agent_state: state } : value));
      if (selectedBackend === "deepseek-harness") dshCommands.retry();
      if (isACP(selectedBackend)) agentLibrary.retry();
    } catch (error) {
      if (current()) throw error;
    } finally {
      if (manualPrepareOperation.current === operation) manualPrepareOperation.current = null;
      setManualPrepareStatus(value => value?.operation === operation ? null : value);
    }
  }
  const agentComposerScope = (id: string, nativeSource = chat?.native_history?.source_id) => JSON.stringify([user?.id, serverSelection, desktopSelection, draftVersion, id,
    projects.find(value => value.id === project)?.directory_revision, nativeSource]);
  const agentConfigRevision = useRef(0);
  const agentConfig = useAgentConfig({
    scope: agentComposerScope(chatID),
    executionScope: JSON.stringify([projects.find(value => value.id === project)?.directory_revision,
      chatID && fileChatID === chatID ? sessionWorkspace.selection?.latest.path : undefined,
      chat?.native_history?.source_id]),
    projectID: project, chatID: chat?.backend === backend ? chatID : "", backend, enabled: composerReady && !!user && selectedAvailable,
    previewEnabled: composerWritable && !posting && !dshPreparing && !acpPreparing && !chatID,
    agent: selectedAgent, state: chat?.backend === backend ? chat.agent_state : undefined,
    previewChat: chat ? { id: chat.id, backend: chat.backend } : undefined,
    selection: draftAgentConfig,
    onDraft: agentConfigSelection => {
      // 只在最终身份确认后接管配置，避免首次 source 到达把准备中的草稿误清理。
      const operation = dshPreparationRef.current;
      if (operation?.active && operation.base === dshPrepareBase && operation.id === chatID) return;
      const acpOperation = acpPreparationRef.current;
      if (acpOperation?.active && acpOperation.base === dshPrepareBase && acpOperation.id === chatID) return;
      const current = composerDrafts.current.get(draftKey) || emptyComposer;
      updateComposerDraft(draftKey, { ...current, agentConfigSelection });
    },
    onUserDraft: () => {
      const current = composerDrafts.current.get(draftKey) || emptyComposer;
      updateComposerDraft(draftKey, { ...current, agentConfigRevision: ++agentConfigRevision.current });
    },
    onState: state => {
      setChat(value => value?.id === chatID && value.backend === backend ? { ...value, agent_state: state } : value);
      setChats(values => values.map(value => value.id === chatID && value.backend === backend ? { ...value, agent_state: state } : value));
      if (backend === "deepseek-harness") dshCommands.retry();
    },
  });
  useEffect(() => {
    // Phone navigation must not open the IME when the conversation becomes ready.
    if (!composerWritable || !autoFocusComposer) return;
    // Existing chats become writable only after their snapshot has loaded.
    const frame = requestAnimationFrame(() =>
      document.getElementById("chat-message")?.focus({ preventScroll: true }),
    );
    return () => cancelAnimationFrame(frame);
  }, [project, chatID, draftVersion, user?.id, composerWritable, autoFocusComposer]);
  const remote = useRemoteAgents({
    account: user?.id || "",
    originChat: chatID,
    scope: JSON.stringify([serverSelection, desktopSelection, project, draftVersion]),
    enabled:
      (composerWritable ||
        (!!chatID &&
          selectedChat?.id === chatID &&
          selectedChat.can_control === true)) &&
      !!user &&
      !user.source_server_id,
    draft,
    focused: commandFocused,
    disabled: !composerWritable || posting,
    onDraft: setDraft,
    onError: fail,
  });
  const [itemCaret, setItemCaret] = useState(0);
  const mentions = useThreadMentions(
    project,
    (user?.id || "") + ":" + desktopSelection,
    draft,
    itemCaret,
    composerWritable && !remote.target && !remote.open,
    composerDrafts.current.get(draftKey)?.kanbanThreads,
  );
  const conversationThreads = useConversationThreads(
    chatID,
    user ? user.id + ":" + desktopSelection : "",
    selectedChat?.kanban_item_ids,
  );
  const conversationThreadIDs = conversationThreads.map(item => item.id);
  const contextThreads = composerDrafts.current.get(draftKey)?.contextThreads || [];
  const selectedDraftThreads = mergeThreadReferences(contextThreads, mentions.selected);
  const draftReferenceThreads = selectedDraftThreads.filter(item => !conversationThreadIDs.includes(item.id));
  function selectThread(item = mentions.items[mentions.index]) {
    if (!item || !mentions.range) return;
    const next = insertThreadReference(draft, mentions.range, item.number);
    const current = composerDrafts.current.get(draftKey) || emptyComposer;
    updateComposerDraft(draftKey, { ...current, text: next.text, kanbanThreads: mergeThreadReferences(current.kanbanThreads || [], [item]) });
    setItemCaret(next.caret);
    requestAnimationFrame(() => {
      const input = document.getElementById(
        "chat-message",
      ) as HTMLTextAreaElement | null;
      input?.focus();
      input?.setSelectionRange(next.caret, next.caret);
    });
  }
  function removeDraftThread(id: string) {
    const current = composerDrafts.current.get(draftKey);
    if (!current) return;
    updateComposerDraft(draftKey, { ...current, kanbanThreads: current.kanbanThreads?.filter(item => item.id !== id), contextThreads: current.contextThreads?.filter(item => item.id !== id) });
    requestAnimationFrame(() => document.getElementById("chat-message")?.focus());
  }
  const draftGoal = backend === "deepseek-harness" || isACP(backend) ? null : parseGoalCommand(draft);
  const hasDraft = !!draft.trim() || !!files.length;
  const activeTurn = runningTurn(chat);
  const activeSubmission =
    pendingSend.current &&
    (pendingSend.current.turnID === activeTurn?.id ||
      pendingSend.current.chatID === chat?.id)
      ? pendingSend.current
      : undefined;
  const stopping =
    !!activeTurn &&
    (stoppingTurns.has(activeTurn.id) ||
      (!!activeSubmission && stoppingTurns.has(activeSubmission.turnID)));
  const permissions = usePermissionModes(
    project,
    chatID,
    backend,
    !!user && composerWritable && selectedAvailable && !remote.target && !supportsAgentConfig(backend),
    chat?.backend === backend ? chat.permission_mode : undefined,
  );
  const dshCapabilities = activeAgentState?.capabilities ?? selectedAgent?.capabilities;
  const dshAdvertisedLibraryKey = dshLibraryCapabilitiesKey(selectedAgent?.capabilities);
  const dshNegotiatedLibraryKey = dshLibraryCapabilitiesKey(dshCapabilities);
  dshPrepareFrame.current = { base: dshPrepareBase, id: chatID, source: chat?.native_history?.source_id, executionPath: dshExecutionPath,
    allowed: !!user && composerWritable && selectedAvailable && !remote.target && !preparingFiles &&
      canPrepareDSHCommands(chat, backend, dshCapabilities, canCreate) &&
      !compactBusy && (!chat || chat.status !== "running" && !hasRunningTurn(chat) && !chat.queued_messages?.length && !chatHasPendingApproval(chat)) };
  const preparingOperation = dshPreparationRef.current;
  if (preparingOperation?.active && preparingOperation.base === dshPrepareBase && preparingOperation.id === chatID && dshPrepareFrame.current.allowed) {
    if (!preparingOperation.executionPath) preparingOperation.executionPath = dshExecutionPath;
    if (!preparingOperation.source) preparingOperation.source = chat?.native_history?.source_id;
  }
  const currentChat = chatID && chat?.id === chatID ? chat : null;
  const useDSHCommandCatalog = backend === "deepseek-harness" && !!currentChat && !!currentChat.native_history?.source_id && canReadDSHCommands(currentChat, backend, dshCapabilities);
  const dshDirectoryPaused = backend === "deepseek-harness" && dshCapabilities?.command_catalog_while_busy !== true && !!currentChat && (currentChat.status === "running" || hasRunningTurn(currentChat) ||
    !!currentChat.queued_messages?.length || chatHasPendingApproval(currentChat) || !!commandOperation || compactBusy);
  const dshCommands = useDSHCommands(JSON.stringify([draftKey, serverSelection, desktopSelection, backend, agentComposerScope(chatID),
    selectedAgent?.version, selectedAgent?.config_revision, sessionWorkspace.selection?.latest.path,
    dshCapabilities?.commands, dshCapabilities?.native_skills, dshAdvertisedLibraryKey, dshNegotiatedLibraryKey]), project, chatID,
    !!user && composerWritable && selectedAvailable && !remote.target && !dshPreparing && useDSHCommandCatalog,
    dshCommandsRefreshKey(chat), dshDirectoryPaused);
  useEffect(() => {
    if (!useDSHCommandCatalog || !user || !composerWritable || !selectedAvailable || remote.target || dshPreparing ||
      activeAgentState?.status !== "ready" || !selectedAgent?.capabilities || dshAdvertisedLibraryKey === dshNegotiatedLibraryKey) return;
    // 桥接变化只失效目录并读取权威 Chat；不能用 /agents 覆盖已协商状态或重新准备会话。
    const controller = new AbortController(), session = composerSession.current, owner = user.id, id = chatID;
    void refreshDSHControlChat(id, controller.signal,
      () => composerSession.current === session && activeUser.current === owner && activeID.current === id,
      snapshot => {
        setChat(previous => reconcile(previous, snapshot));
        setChats(values => values.map(previous => reconcileMetadata(previous, snapshot) || previous));
      });
    return () => controller.abort();
  }, [draftKey, serverSelection, desktopSelection, useDSHCommandCatalog, user?.id, composerWritable, selectedAvailable,
    remote.target, dshPreparing, activeAgentState?.status, dshAdvertisedLibraryKey, dshNegotiatedLibraryKey]);
  const compactResultKey = JSON.stringify((chat?.command_results || []).filter(result => result.status !== undefined)
    .map(result => [result.id, result.status, result.history_status]));
  useEffect(() => {
    if (chat?.backend !== "deepseek-harness" || !chatID || compactResultKey === "[]") return;
    // Metadata 不能替换历史正文。失败时保留可见的只读 Reload 入口，不重发 compact。
    const controller = new AbortController();
    setCompactHistoryError(null);
    void reloadCommandChat(controller.signal).catch(() => {
      if (!controller.signal.aborted) setCompactHistoryError({ key: dshPrepareKey, results: compactResultKey });
    });
    return () => controller.abort();
  }, [dshPrepareKey, compactResultKey]);
  const dshNeedsPreparation = dshPrepareFrame.current.allowed && (!chat?.native_history?.source_id ||
    chat.agent_state?.connected !== true || chat.agent_state.status !== "ready" || !!dshPrepareError || dshCommands.catalog?.commands_ready === false);
  const nativeDSHCommands = useMemo(() => chat?.native_history?.source_id ? dshCatalogCommands(dshCommands.catalog, dshCapabilities) : [],
    [dshCommands.catalog, dshCapabilities, chat?.native_history?.source_id]);
  const libraryCaps = libraryCapabilities(currentChat?.agent_state, selectedAgent);
  const libraryMCPCapable = libraryMCPAvailable(backend, currentChat?.agent_state, selectedAgent);
  const librarySkillsSupported = supportsAgentConfig(backend) && libraryCaps?.library_skills === true;
  const acpCommandsSupported = isACP(backend) && agentControl(backend, currentChat?.agent_state, "commands", selectedAgent);
  const acpPrepareError = acpPrepareStatus.key === acpPrepareKey ? acpPrepareStatus.error : "";
  const acpPrepareAttempted = acpPrepareStatus.key === acpPrepareKey && acpPrepareStatus.attempted;
  // 已准备好的 DSH 会话共用 dshCommands 的唯一 /permissions 请求，避免并发争抢原生会话租约。
  const dshLibraryFallbackEligible = backend !== "deepseek-harness" || (!useDSHCommandCatalog && !dshPreparing && (!chatID || (chat?.id === chatID && canReadDSHCommands(chat, backend, dshCapabilities))));
  const acpLibraryRefreshKey = isACP(backend) ? JSON.stringify([currentChat?.agent_state?.commands_revision, currentChat?.agent_state?.status]) : undefined;
  const agentLibrary = useAgentLibrary(JSON.stringify([draftKey, serverSelection, backend,
    dshLibraryCapabilitiesKey(libraryCaps), backend === "deepseek-harness" ? dshAdvertisedLibraryKey : undefined]), project, chatID, backend,
    !!user && composerWritable && selectedAvailable && !remote.target && supportsAgentConfig(backend) && (libraryMCPCapable || librarySkillsSupported || acpCommandsSupported) && dshLibraryFallbackEligible, dshDirectoryPaused, acpLibraryRefreshKey);
  const activeLibrarySource = useDSHCommandCatalog ? dshCommands : agentLibrary;
  const libraryCatalog = useMemo(() => libraryMCPCapable ? libraryMCPTransportCatalog(
    supportsAgentConfig(backend) ? activeLibrarySource.catalog?.library : permissions.catalog?.library, backend, t("This MCP transport is not supported by this agent"), libraryCaps) : undefined,
    [backend, activeLibrarySource.catalog, permissions.catalog, libraryMCPCapable, libraryCaps, t]);
  const libraryMCPSupported = libraryMCPCapable && !!libraryCatalog;
  const agentSkillCommands = useMemo(() => librarySkillCommands(activeLibrarySource.catalog?.commands,
    librarySkillsSupported), [activeLibrarySource.catalog?.commands, librarySkillsSupported]);
  const nativeACPCommands = useMemo(() => acpNativeCommands(agentLibrary.catalog, acpCommandsSupported),
    [agentLibrary.catalog, acpCommandsSupported]);
  // 建聊后的目录读取失败时，只允许复用同一作用域、未被用户修改的已验证配置。
  // 不以旧目录校验新选择，也不把这个例外用于自动准备或普通消息提交。
  const previousACPPreparation = acpPreparationRef.current;
  const acpRetryConfig = acpPrepareError && agentConfig.selectionPending && !agentConfig.loading &&
    previousACPPreparation && !previousACPPreparation.active && previousACPPreparation.base === dshPrepareBase &&
    previousACPPreparation.id === chatID && previousACPPreparation.session === composerSession.current &&
    previousACPPreparation.configRevision === (composerDrafts.current.get(draftKey)?.agentConfigRevision || 0) &&
    previousACPPreparation.config?.adoption?.chatID === chatID &&
    JSON.stringify(previousACPPreparation.config) === JSON.stringify(draftAgentConfig)
    ? previousACPPreparation.config : undefined;
  async function prepareACPCommands() {
    const owner = user?.id, selectedProject = project, session = composerSession.current, selectedBackend = backend, origin = selection.current;
    if (!owner || !acpPrepareFrame.current.allowed || acpPreparing || submission.current ||
      agentConfig.saving || agentConfig.selectionPending && !acpRetryConfig || agentConfig.staleDraft || agentConfig.invalidDraftIDs.length) return;
    const previous = acpPreparationRef.current;
    if (previous?.active && previous.base === dshPrepareBase && previous.id === chatID) return;
    const configRevision = composerDrafts.current.get(draftKey)?.agentConfigRevision || 0;
    let config = acpRetryConfig || agentConfig.resolveSelection(draftAgentConfig).selection;
    const operation = { base: dshPrepareBase, id: chatID, active: true, session, config, configRevision };
    acpPreparationRef.current = operation;
    const current = () => acpPreparationRef.current === operation && composerSession.current === session &&
      activeBackend.current === selectedBackend && activeUser.current === owner && activeID.current === operation.id &&
      selection.current.project === selectedProject && selection.current.draftVersion === origin.draftVersion &&
      acpPrepareFrame.current.base === operation.base && acpPrepareFrame.current.id === operation.id && acpPrepareFrame.current.allowed;
    const status = (error = "") => ({ key: operation.base + "\0" + operation.id, operation, pending: true, error, attempted: true });
    setACPPrepareStatus(status());
    try {
      if (!operation.id) {
        const created = await api<Chat>("/chats", { project_id: selectedProject, backend: selectedBackend,
          ...optionalLibraryMCPIDs(draftMCPSelection === undefined ? pendingMCPDraft?.libraryMCPSelection : draftMCPSelection,
            selectedBackend, libraryMCPSupported) });
        if (!current()) return;
        if (!created.id || created.project_id !== selectedProject || created.backend !== selectedBackend ||
          !canEditChat(created, owner) || created.local_session || created.automation_chat || created.project_plugin ||
          created.status === "running" || hasRunningTurn(created) || created.queued_messages?.length || chatHasPendingApproval(created))
          throw new Error(t("The server returned an invalid response"));
        operation.id = created.id;
        config = agentConfig.adoptChat(created.id, agentComposerScope(created.id), config);
        operation.config = config;
        const nextKey = composerKey(selectedProject, created.id, owner);
        adoptComposer(draftKey, nextKey);
        const cached = composerDrafts.current.get(nextKey);
        if (cached && (cached.agentConfigRevision || 0) === configRevision)
          updateComposerDraft(nextKey, { ...cached, agentConfigSelection: config }, nextKey);
        permissions.adoptChat(created.id);
        adoptedChatID.current = activeID.current = created.id;
        selection.current = { ...origin, chatID: created.id };
        acpPrepareFrame.current = { ...acpPrepareFrame.current, id: created.id };
        setChats(values => [created, ...values.filter(value => value.id !== created.id)]);
        setChat({ ...created, transcript: created.transcript || { parts: [] }, turns: created.turns || [] });
        setChatID(created.id);
        setACPPrepareStatus(status());
      }
      const state = await api<AgentState>("/chats/" + encodeURIComponent(operation.id) + "/agent",
        optionalAgentConfigOptions(selectedBackend, config));
      if (!current()) return;
      setChat(value => value?.id === operation.id ? { ...value, agent_state: state } : value);
      setChats(values => values.map(value => value.id === operation.id ? { ...value, agent_state: state } : value));
      const nextKey = composerKey(selectedProject, operation.id, owner), cached = composerDrafts.current.get(nextKey);
      if (state.status === "ready" && state.connected && cached && (cached.agentConfigRevision || 0) === configRevision)
        updateComposerDraft(nextKey, { ...cached, agentConfigSelection: undefined }, nextKey);
      agentLibrary.retry();
    } catch (error) {
      if (current()) setACPPrepareStatus(status(error instanceof Error ? error.message : String(error)));
    } finally {
      operation.active = false;
      // 迟到请求也结束所属 pending，但不能解除新请求或更新当前聊天。
      setACPPrepareStatus(value => value.operation === operation ? { ...value, pending: false } : value);
    }
  }
  const pendingMCPDraft = pendingComposer.current?.key === draftKey ? pendingComposer.current : pendingVoice.current?.key === draftKey ? pendingVoice.current : undefined;
  const chatLibrary = useChatLibrary({
    key: `${draftKey}/${serverSelection}/${backend}`, chatID,
    catalog: libraryCatalog, loading: supportsAgentConfig(backend) ? (useDSHCommandCatalog && dshPreparing) || activeLibrarySource.loading : permissions.loading,
    selection: chatID ? chat?.library_mcp_selection : draftMCPSelection === undefined ? pendingMCPDraft?.libraryMCPSelection : draftMCPSelection,
    updatedAt: chat?.updated_at,
    onDraft: selection => {
      const current = composerDrafts.current.get(draftKey) || emptyComposer;
      updateComposerDraft(draftKey, { ...current, libraryMCPSelection: selection });
    },
    onSaved: (id, response) => {
      const update = (value: Chat) => value.id === id ? applyLibraryMCPResponse(value, response) : value;
      const latest = chatSnapshot.current;
      const stale = latest?.id === id && response.updated_at !== undefined && latest.updated_at > response.updated_at;
      setChat(value => value ? update(value) : value);
      setChats(values => values.map(update));
      if (supportsAgentConfig(backend)) activeLibrarySource.retry(); else permissions.retry();
      if (stale) {
        const session = composerSession.current, owner = activeUser.current;
        void api<Chat>("/chats/" + encodeURIComponent(id), undefined, voiceSessionRequests.current.signal).then(value => {
          if (composerSession.current !== session || activeUser.current !== owner || activeID.current !== id) return;
          setChat(previous => reconcile(previous, value));
          setChats(values => values.map(previous => reconcileMetadata(previous, value) || previous));
        }).catch(() => {});
      }
    },
  });
  const itemMenuOpen =
    mentions.open && commandFocused && !commandDismissed && !posting && !chatLibrary.open && slashCommandDraft(draft) === undefined;
  const agentCommands = useMemo(
    () => [
      wikiCommand,
      ...(chatLibrary.available ? [mcpsCommand] : []),
      ...(backend === "deepseek-harness"
        ? [...nativeDSHCommands, ...agentSkillCommands.filter(skill => !nativeDSHCommands.some(existing => existing.name === skill.name))]
        : isACP(backend)
          ? [...nativeACPCommands, ...agentSkillCommands.filter(skill => !nativeACPCommands.some(existing => existing.name.toLowerCase() === skill.name.toLowerCase()))]
          : (supportsAgentConfig(backend) ? agentLibrary.catalog?.commands : permissions.catalog?.commands) || selectedAgent?.catalog.commands || [])
        .filter(command => command.name.toLowerCase() !== "wiki" && (backend === "deepseek-harness" || !["mcp", "wiki"].includes(command.name.toLowerCase()) &&
          !(chatLibrary.available && command.name.toLowerCase() === "mcps" && command.kind !== "skill"))),
    ],
    [backend, nativeDSHCommands, nativeACPCommands, agentSkillCommands, agentLibrary.catalog?.commands, permissions.catalog?.commands, selectedAgent?.catalog.commands, chatLibrary.available],
  );
  const suggestions = useMemo(
    () => compactBusy ? commandSuggestions(draft, [], true) : chatLibrary.open ? libraryMCPCommands(chatLibrary.items, chatLibrary.slash ? draft : "/") : commandSuggestions(draft, posting
      ? agentCommands.filter(command => command.name === "mcps" && command.kind === "client")
      : agentCommands, backend === "deepseek-harness"),
    [draft, backend, agentCommands, chatLibrary.open, chatLibrary.slash, chatLibrary.items, posting, chat?.status, compactBusy],
  );
  const dshCommandDiscoveryIncomplete = dshCommands.catalog?.commands_ready === false &&
    chat?.agent_state?.connected === true && chat.agent_state.status === "ready" &&
    preparingOperation?.base === dshPrepareBase && preparingOperation.id === chatID &&
    preparingOperation.source === chat.native_history?.source_id &&
    preparingOperation.executionPath === dshExecutionPath && !!preparingOperation.discovered;
  const dshPreparationRetry = dshNeedsPreparation && (!!dshPrepareError || dshCommandDiscoveryIncomplete);
  const dshDirectoryRetry = !!dshCommands.error && !dshNeedsPreparation;
  const dshCommandRetry = dshPreparationRetry || dshDirectoryRetry;
  const retryDSHCommands = () => dshDirectoryRetry ? dshCommands.retry() : void prepareNativeCommands();
  const acpNativeMenu = !chatLibrary.open && !wikiSubmenu(draft) && parseSlashCommand(draft)?.name.toLowerCase() !== "wiki";
  const acpCanPrepareCommands = isACP(backend) && acpCommandsSupported && !!user && composerWritable && selectedAvailable && !remote.target &&
    !posting && !preparingFiles && (!chatID ? !chat && canCreate : !!currentChat && currentChat.status !== "running" &&
      !hasRunningTurn(currentChat) && !currentChat.queued_messages?.length && !chatHasPendingApproval(currentChat));
  acpPrepareFrame.current = { base: dshPrepareBase, id: chatID, allowed: acpCanPrepareCommands };
  const acpNeedsPreparation = acpCanPrepareCommands && (!chatID || !!acpPrepareError || agentLibrary.catalog?.commands_ready === false);
  const acpPreparationRetry = acpNeedsPreparation && (!!acpPrepareError || acpPrepareAttempted && !acpPreparing);
  const acpDirectoryRetry = isACP(backend) && acpCommandsSupported && !!agentLibrary.error && !acpNeedsPreparation;
  const acpCommandRetry = acpNativeMenu && (acpPreparationRetry || acpDirectoryRetry);
  const retryACPCommands = () => acpDirectoryRetry ? agentLibrary.retry() : void prepareACPCommands();
  const activeCommandRetry = backend === "deepseek-harness" ? dshCommandRetry : acpCommandRetry;
  const retryActiveCommands = () => backend === "deepseek-harness" ? retryDSHCommands() : retryACPCommands();
  const commandOptionCount = (suggestions?.length || 0) + (activeCommandRetry ? 1 : 0);
  const commandSelectionKey = `${backend}\n${draft}\n${suggestions?.map((command) => command.name).join(",")}\n${activeCommandRetry}`;
  const commandIndex =
    commandSelection.key === commandSelectionKey
      ? Math.min(
          commandSelection.index,
          Math.max(0, commandOptionCount - 1),
        )
      : 0;
  const commandOpen =
    !remote.target &&
    !remote.open &&
    composerWritable &&
    (chatLibrary.open || commandFocused) &&
    (!posting || !!chatID) &&
    (chatLibrary.open || !commandDismissed) &&
    selectedAvailable &&
    suggestions !== null;
  const dshNativeMenu = !wikiSubmenu(draft) && shouldPrepareDSHCommands(draft, chatLibrary.open, suggestions);
  useEffect(() => {
    if (!commandOpen || !dshNativeMenu || compactBusy || !dshNeedsPreparation || dshPreparing || dshPreparationRetry || posting ||
      agentConfig.saving || agentConfig.selectionPending || agentConfig.staleDraft || agentConfig.invalidDraftIDs.length) return;
    void prepareNativeCommands();
  }, [commandOpen, dshNativeMenu, dshNeedsPreparation, dshPreparing, dshPreparationRetry, posting, agentConfig.saving,
    agentConfig.selectionPending, agentConfig.staleDraft, agentConfig.invalidDraftIDs.length, dshPrepareKey, compactBusy]);
  useEffect(() => {
    if (!commandOpen || !acpNativeMenu || !shouldPrepareDSHCommands(draft, chatLibrary.open, suggestions) ||
      !acpNeedsPreparation || acpPreparing || acpPrepareAttempted || acpPrepareError || posting ||
      agentConfig.saving || agentConfig.selectionPending || agentConfig.staleDraft || agentConfig.invalidDraftIDs.length) return;
    void prepareACPCommands();
  }, [commandOpen, acpNativeMenu, draft, chatLibrary.open, suggestions, acpNeedsPreparation, acpPreparing, acpPrepareAttempted, acpPrepareError, posting,
    agentConfig.saving, agentConfig.selectionPending, agentConfig.staleDraft, agentConfig.invalidDraftIDs.length, acpPrepareKey]);
  useEffect(() => {
    const previous = authoritativeSelectionChat.current;
    if (!chat || !chat.turns.at(-1)?.id.startsWith("pending-")) authoritativeSelectionChat.current = chat;
    const composer = { backend, model, effort };
    const selected = reconcileChatSelection(agents, previous, chat, composer);
    if (selected === composer) return;
    setBackend(selected.backend);
    setModel(selected.model);
    setEffort(selected.effort);
    // 目录刷新和本地选择不触发同步，只有已接受的会话设置变化才回填。
  }, [chat]);
  useEffect(() => {
    if (chat && backend !== chat.backend && (!canCreate || !compatibleChatBackend(chat.backend, backend))) {
      const selected = chatSelection(agents, chat);
      setBackend(selected.backend);
      setModel(selected.model);
      setEffort(selected.effort);
    }
  }, [canCreate, chat?.id, chat?.backend, backend]);
  useEffect(() => {
    const element = content.current;
    const scroller = history.current;
    if (!element || !scroller) return;
    const resize = new ResizeObserver(() => {
      const width = scroller.offsetWidth - scroller.clientWidth;
      scroller.parentElement?.style.setProperty("--history-scrollbar-width", `${width}px`);
      setHistoryScrollbarWidth(width);
      if (follow.current) scroller.scrollTop = scroller.scrollHeight;
    });
    resize.observe(element);
    resize.observe(scroller);
    return () => resize.disconnect();
  }, [chat?.id, user?.id]);
  useLayoutEffect(() => {
    const scroller = history.current;
    if (!scroller) return;
    const controller = createLatestScroll(scroller, undefined, () => {
      follow.current = true;
      setShowLatest(false);
    });
    latestScroll.current = controller;
    return () => {
      controller.dispose();
      latestScroll.current = null;
    };
  }, [chat?.id, user?.id]);
  useLayoutEffect(() => {
    const scroller = history.current;
    if (!chat || !scroller) return;
    const id = chat.id;
    return protectTypographyScroll(scroller, () => follow.current, () => activeID.current === id);
  }, [chat?.id]);
  useLayoutEffect(() => {
    if (!chat || !history.current) return;
    if (initialHistoryScroll.current === chat.id) {
      initialHistoryScroll.current = "";
      follow.current = true;
      setShowLatest(false);
    }
    const anchor = historyAnchor.current;
    restoreHistoryScroll(
      history.current,
      follow.current,
      anchor?.id === chat.id ? anchor : null,
    );
    historyAnchor.current = null;
  }, [chat?.turns]);
  const navigationChat = chats.find(item => item.id === chatID);
  const loadedChat = chat?.id === chatID ? chat : null;
  const pollRunning = hasRunningTurn(loadedChat) || !!commandOperation || !!compactPending ||
    !!activeCommandOperation(navigationChat) ||
    (navigationChat?.status === "running" && (!loadedChat || navigationChat.updated_at > loadedChat.updated_at));
  useLayoutEffect(() => {
    if (!user || !chatID || !pollRunning) return;
    // 导航能先于会话流看到一个新轮次；完整快照也能补回同一轮漏掉的审批和进度。
    const stop = watchChatSnapshots(chatID, next => {
      if (activeID.current !== chatID) return;
      const latest = chatSnapshot.current;
      if (!latest || latest.id === chatID && next.updated_at >= latest.updated_at)
        setCompactHistoryError(previous => previous?.key === dshPrepareKey ? null : previous);
      setChat(old => reconcile(old?.id === chatID ? old : null, next));
      setChats(old => {
        const index = old.findIndex(item => item.id === chatID);
        if (index < 0) return old;
        const updated = reconcile(old[index], next);
        if (updated === old[index]) return old;
        return old.map((item, i) => i === index ? updated : item);
      });
    }, signal => api("/chats/" + encodeURIComponent(chatID), undefined, signal));
    stopChatWatchdog.current = stop;
    return () => {
      stop();
      stopChatWatchdog.current = undefined;
    };
  }, [user?.id, chatID, project, draftVersion, desktopSelection, pollRunning]);
  async function login(event: React.FormEvent<HTMLFormElement>) {
    event.preventDefault();
    const form = new FormData(event.currentTarget);
    setPosting(true);
    setError("");
    try {
      const v = await api<{
        user: User;
        csrf: string;
      }>("/login", {
        username: form.get("username"),
        password: form.get("password"),
      });
      setCSRF(v.csrf);
      setDelegationCapability(undefined);
      setUser(v.user);
      setLoginDraft({ username: "", password: "" });
      setConnected(true);
      setServerAvailable(true);
    } catch (e) {
      fail(e);
    } finally {
      setPosting(false);
    }
  }
  async function updateAvatar(avatar: AvatarConfig) {
    const owner = user?.id;
    const updated = await api<User & { profiles: ProfileSnapshot }>(
      "/me/avatar",
      avatar,
    );
    if (!owner || activeUser.current !== owner) return;
    profileCache.acceptSaved(updated.profiles, owner);
  }
  function newThreadChat(projectID: string, thread: KanbanThread) {
    newChat(projectID, [thread]);
  }
  function newChat(projectID = project, contextThreads: KanbanThread[] = []) {
    if (
      !projects.some(
        (item) => item.id === projectID && item.can_create !== false,
      ) ||
      submission.current
    )
      return;
    if (!autoFocusComposer) document.getElementById("chat-message")?.blur();
    // A new chat is a local draft. Persist it only when its first message is sent.
    activeID.current = "";
    adoptedChatID.current = "";
    const key = composerKey(projectID, "", user?.id);
    updateComposerDraft(key, { ...(composerDrafts.current.get(key) || emptyComposer), contextThreads }, key);
    setProject(projectID);
    setChatID("");
    setChat(null);
    setDraftVersion((version) => version + 1);
    setCommandNotice(null);
    setError("");
    setSidebar(false);
  }
  const [requestedThreadDraft, setRequestedThreadDraft] = useState<{project: string; thread: string; account: string} | null>(() => {
    const query = new URL(location.href).searchParams;
    return query.has("kanban_item") ? { project: query.get("project") || "", thread: query.get("kanban_item") || "", account: query.get("account") || "" } : null;
  });
  useEffect(() => {
    if (!user || !requestedThreadDraft?.thread || !projects.length || submission.current) return;
    if (requestedThreadDraft.account && requestedThreadDraft.account !== user.id) return;
    if (!projects.some(item => item.id === requestedThreadDraft.project && item.can_create !== false)) return;
    const controller = new AbortController();
    const origin = selection.current;
    void api<KanbanThread>(`/project-plugins/${encodeURIComponent(requestedThreadDraft.project)}/kanban/items/${encodeURIComponent(requestedThreadDraft.thread)}`, undefined, controller.signal)
      .then(thread => {
        if (controller.signal.aborted || selection.current.project !== origin.project || selection.current.chatID !== origin.chatID || selection.current.draftVersion !== origin.draftVersion || submission.current) return;
        setRequestedThreadDraft(null);
        directInbox.close();
        newThreadChat(requestedThreadDraft.project, thread);
        const url = new URL(location.href);
        for (const key of ["project", "kanban_item", "account"]) url.searchParams.delete(key);
        window.history.replaceState(null, "", url);
      }).catch(error => { if (!controller.signal.aborted) fail(error); });
    return () => controller.abort();
  }, [requestedThreadDraft, user?.id, projects.length, desktopSelection]);
  function openMCPMenu(slash = false) {
    const preservedDraft = slash ? slashCommandDraft(draft) : undefined;
    const input = document.getElementById("chat-message") as HTMLTextAreaElement | null;
    const start = Math.max(0, (input?.selectionStart ?? 2) - 2);
    const end = Math.max(0, (input?.selectionEnd ?? 2) - 2);
    const direction = input?.selectionDirection;
    if (slash) setDraft(preservedDraft ?? "/");
    chatLibrary.show(slash && preservedDraft === undefined);
    setCommandDismissed(false);
    setPermissionOpen(false);
    setPicker(false);
    permissions.retry();
    requestAnimationFrame(() => {
      const input = document.getElementById("chat-message") as HTMLTextAreaElement | null;
      input?.focus();
      if (input && preservedDraft !== undefined && input.value === preservedDraft)
        input.setSelectionRange(start, end, direction ?? undefined);
    });
  }
  function closeMCPMenu(back = false, focus = true) {
    if (chatLibrary.slash) setDraft(back ? "/" : "");
    chatLibrary.close();
    setCommandDismissed(!back);
    if (focus) requestAnimationFrame(() => document.getElementById("chat-message")?.focus());
  }
  function selectCommand(command = suggestions?.[commandIndex]) {
    if (!command) {
      if (activeCommandRetry && commandIndex === (suggestions?.length || 0)) retryActiveCommands();
      return;
    }
    if (chatLibrary.open) {
      if (command.pluginId) void chatLibrary.toggle(command.pluginId, !chatLibrary.ids.includes(command.pluginId));
      return;
    }
    if (command.name === "mcps" && command.kind === "client") { openMCPMenu(true); return; }
    const preservedDraft = slashCommandDraft(draft);
    const input = document.getElementById("chat-message") as HTMLTextAreaElement | null;
    const prefixLength = command.name.length + 2;
    const start = Math.max(0, (input?.selectionStart ?? 2) - 2) + prefixLength;
    const end = Math.max(0, (input?.selectionEnd ?? 2) - 2) + prefixLength;
    const direction = input?.selectionDirection;
    const completed = completeSlashCommand(draft, command.name);
    setDraft(completed);
    setCommandDismissed(preservedDraft !== undefined);
    requestAnimationFrame(() => {
      const input = document.getElementById("chat-message") as HTMLTextAreaElement | null;
      input?.focus();
      if (input && preservedDraft !== undefined && input.value === completed)
        input.setSelectionRange(start, end, direction ?? undefined);
    });
  }
  async function runSessionCommand(name: string, argument: string) {
    const target = chat,
      owner = user?.id,
      origin = selection.current,
      session = composerSession.current,
      message = draft;
    const current = () =>
      composerSession.current === session && activeUser.current === owner &&
      selection.current.project === origin.project &&
      selection.current.chatID === origin.chatID &&
      selection.current.draftVersion === origin.draftVersion;
    const consume = () => {
      const cached = composerDrafts.current.get(draftKey);
      if (composerSession.current === session && activeUser.current === owner && cached?.text === message)
        updateComposerDraft(draftKey, { ...cached, text: "" }, composerKey(selection.current.project, activeID.current, activeUser.current));
    };
    submission.current = true;
    setPosting(true);
    setError("");
    setCommandNotice(null);
    try {
      if (name === "clear" || name === "new") {
        if (argument) throw new Error(`Usage: /${name}`);
        if (!current() || !projects.some(item => item.id === project && item.can_create !== false)) return;
        consume();
        submission.current = false;
        newChat();
      } else if (name === "agents" || name === "resume") {
        if (argument) {
          const found = chats.find(
            (item) =>
              item.backend === backend &&
              (item.id === argument || item.title === argument),
          );
          if (!found) throw new Error(t("Conversation not found"));
          openChat(found);
        } else {
          setSidebar(true);
          setPreferredPanel("left");
          setPanels(old => ({ ...old, leftOpen: true }));
        }
      } else {
        if (!target || target.backend !== backend)
          throw new Error(
            t("Select this chat's current agent to run session commands"),
          );
        if (name === "rename") {
          if (!argument) throw new Error(t("Enter a conversation name"));
          await renameChat(target, argument);
        } else if (name === "archive" || name === "delete") {
          if (argument) throw new Error(`Usage: /${name}`);
          await removeChat(target, name);
        } else if (name === "fork") {
          if (argument) throw new Error("Usage: /fork");
          if (!canCreate) throw new Error(t("You cannot create a chat in this project"));
          if (!chatAgentControl(target, "fork", agents.find(agent => agent.backend === target.backend)) || !canEditChat(target, user!.id))
            throw new Error(`${t("Fork conversation")}: ${t("Unavailable")}`);
          const fork = await api<Chat>(`/chats/${target.id}/fork`, chatForkRequest({ ...target, model, reasoning_effort: effort }));
          consume();
          if (!current()) return;
          setChats((old) => [
            fork,
            ...old.filter((item) => item.id !== fork.id),
          ]);
          openChat(fork);
        }
      }
      consume();
    } catch (error) {
      if (current()) fail(error);
    } finally {
      submission.current = false;
      setPosting(false);
    }
  }
  async function forkChat(target: Chat) {
    if (!user || submission.current || posting || delivering || !chatAgentControl(target, "fork", agents.find(agent => agent.backend === target.backend)) || !canEditChat(target, user.id) ||
      projects.find(p => p.id === target.project_id)?.can_create === false || target.status === "running" || hasRunningTurn(target) || target.queued_messages?.length || chatHasPendingApproval(target)) return;
    const owner = user.id, session = composerSession.current, selected = activeID.current;
    submission.current = true; setPosting(true);
    try {
      const fork = await api<Chat>(`/chats/${target.id}/fork`, chatForkRequest(target));
      if (activeUser.current !== owner || composerSession.current !== session) return;
      setChats(old => [fork, ...old.filter(item => item.id !== fork.id)]);
      if (composerSession.current === session && activeID.current === selected) openChat(fork);
    } finally { submission.current = false; setPosting(false); }
  }
  async function importNativeChat(target: Chat) {
    if (!user || posting || submission.current || !canCreate || !canImportNativeChat(target, agents.find(agent => agent.backend === target.backend))) return;
    const owner = user.id, session = composerSession.current;
    const current = () => activeUser.current === owner && composerSession.current === session && activeID.current === target.id;
    submission.current = true; setPosting(true); setError("");
    try {
      const result = await api<{ chat: Chat; binding: { status: string; skipped_steps?: number } }>("/chats/native-bind", nativeBindRequest(target, project));
      if (activeUser.current !== owner || composerSession.current !== session) return;
      setChats(old => [result.chat, ...old.filter(item => item.id !== result.chat.id)]);
      if (current()) openChat(result.chat);
    } catch (error) { if (current()) fail(error instanceof Error ? error : new Error(t("Could not import chat"))); }
    finally { submission.current = false; setPosting(false); }
  }
  async function forkFromTurn(target: Chat, turn: Turn) {
    if (submission.current || posting || delivering || !turnForkMode(target, turn) || target.status === "running" || hasRunningTurn(target) || target.queued_messages?.length || chatHasPendingApproval(target) || target.automation_chat || !user || !canCreate || !canEditChat(target, user.id)) return;
    const owner = user.id, session = composerSession.current;
    const current = () => activeUser.current === owner && composerSession.current === session && activeID.current === target.id;
    submission.current = true;
    setPosting(true);
    setError("");
    try {
      const fork = await api<Chat>(`/chats/${target.id}/fork`, turnForkRequest(target, turn));
      if (activeUser.current === owner) setChats(old => [fork, ...old.filter(item => item.id !== fork.id)]);
      if (current()) openChat(fork);
    } catch (error) {
      if (current()) fail(error);
    } finally {
      submission.current = false;
      setPosting(false);
    }
  }
  async function runAgentControl(command: string, executionMode?: "operation") {
    if (compactBusy || submission.current) return;
    const owner = user?.id,
      projectID = project,
      message = draft,
      origin = selection.current;
    let target = chat, acceptedSelection = origin;
    const session = composerSession.current;
    const current = () =>
      composerSession.current === session && activeUser.current === owner && activeBackend.current === backend &&
      selection.current.project === acceptedSelection.project &&
      selection.current.chatID === acceptedSelection.chatID &&
      selection.current.draftVersion === acceptedSelection.draftVersion;
    submission.current = true;
    setPosting(true);
    setError("");
    setCommandNotice(null);
    try {
      if (target && target.backend !== backend)
        throw new Error(
          t("Select this chat's current agent to run session commands"),
        );
      if (backend === "deepseek-harness" && target && (hasRunningTurn(target) || target.queued_messages?.length || chatHasPendingApproval(target)))
        throw new Error(t("Wait for the running response before using agent commands"));
      if (backend === "deepseek-harness" && (dshCapabilities?.commands !== true || !target || !canReadDSHCommands(target, backend, dshCapabilities) || !target.native_history?.source_id))
        throw new Error(t("Prepare this chat's Agent before using native commands."));
      if (!target) {
        const created = await api<Chat>("/chats", { project_id: projectID, backend, ...optionalLibraryMCPIDs(draftMCPSelection, backend, libraryMCPSupported) });
        target = {
          ...created,
          transcript: created.transcript || { parts: [] },
          turns: created.turns || [],
        };
        if (!current()) return;
        setChats((old) => [
          target!,
          ...old.filter((item) => item.id !== target!.id),
        ]);
        permissions.adoptChat(target.id);
        adoptComposer(draftKey, composerKey(projectID, target.id, owner));
        adoptedChatID.current = target.id;
        activeID.current = target.id;
        acceptedSelection = { ...origin, chatID: target.id };
        selection.current = acceptedSelection;
        setChatID(target.id);
        setChat(target);
      }
      if (executionMode === "operation") setPendingCompact({ key: dshPrepareKey, unknown: false });
      const result = target.backend === "deepseek-harness"
        ? await executeDSHControl(target.id, command, executionMode)
        : await api<{ message: string; model: string; reasoning_effort: string; permission_mode: string }>(`/chats/${target.id}/commands`, {
            command, model, reasoning_effort: effort, permission_mode: permissions.mode,
          });
      if (!current()) return;
      if (target.backend === "deepseek-harness") {
        if ("operation" in result && result.operation) {
          const operation = result.operation;
          setChat(previous => previous?.id === target!.id ? acceptCommandOperation(previous, operation) : previous);
          setChats(values => values.map(previous => previous.id === target!.id ? acceptCommandOperation(previous, operation)! : previous));
          // 本次成功 POST 的 UUID acknowledgement 是唯一提交成功证据。
          setPendingCompact(previous => previous?.key === dshPrepareKey ? null : previous);
        }
        if (executionMode !== "operation") {
          void refreshDSHControlChat(target.id, voiceSessionRequests.current.signal, current, snapshot => {
            setChat(previous => current() ? reconcile(previous, snapshot) : previous);
            setChats(values => current() ? values.map(previous => reconcileMetadata(previous, snapshot) || previous) : values);
          });
          dshCommands.retry();
        }
      } else if ("model" in result && "reasoning_effort" in result && "permission_mode" in result) {
        const config = result as { model: string; reasoning_effort: string; permission_mode: string };
        setModel(config.model);
        setEffort(config.reasoning_effort);
        setChat((old) => old?.id === target!.id ? { ...old, model: config.model, reasoning_effort: config.reasoning_effort, permission_mode: config.permission_mode } : old);
        permissions.retry();
      }
      if (executionMode !== "operation") setCommandNotice({
        chatID: target.id,
        project: projectID,
        text: result.message,
      });
      const key = composerKey(projectID, target.id, owner);
      const cached = composerDrafts.current.get(key);
      if (cached?.text === message) updateComposerDraft(key, { ...cached, text: "" }, key);
    } catch (error) {
      if (current()) {
        if (executionMode === "operation") {
          const rejected = error instanceof APIError && error.status >= 400 && error.status < 500 && error.status !== 408;
          setPendingCompact(previous => previous?.key !== dshPrepareKey ? previous : rejected ? null : { ...previous, unknown: true });
          // Never replay a request whose acknowledgement was lost. GET/SSE can
          // recover its operation or terminal result using the server's UUID.
          void reloadCommandChat().catch(() => {});
        }
        fail(error);
      }
    } finally {
      submission.current = false;
      setPosting(false);
    }
  }
  async function runGoalControl(action: "get" | "clear") {
    const target = chatID,
      owner = user?.id,
      projectID = project,
      message = draft;
    if (files.length) {
      setError(t("Goal commands do not accept attachments"));
      return;
    }
    if (chat && backend !== chat.backend) {
      setError(t("Select this chat's current agent to view or clear its goal"));
      return;
    }
    if (!target) {
      setCommandNotice({
        chatID: target,
        project: projectID,
        text: t("No goal set."),
      });
      setDraft("");
      return;
    }
    submission.current = true;
    setPosting(true);
    setError("");
    setCommandNotice(null);
    try {
      const result = await api<{ message: string }>(
        "/chats/" + target + "/goal",
        { action },
      );
      if (
        activeUser.current === owner &&
        activeID.current === target &&
        selection.current.project === projectID
      ) {
        setCommandNotice({
          chatID: target,
          project: projectID,
          text: result.message,
        });
        setDraft((current) => (current === message ? "" : current));
      }
    } catch (error) {
      if (activeUser.current === owner && activeID.current === target)
        fail(error);
    } finally {
      submission.current = false;
      setPosting(false);
    }
  }
  async function sendRemote() {
    if (!remote.target || !remote.ready || !composerWritable || !draft.trim() || posting || submission.current || remote.busy || preparingFiles) return;
    if (files.length) {
      fail(new Error(t("Remote calls currently accept text only")));
      return;
    }
    submission.current = true;
    setPosting(true);
    setError("");
    const message = draft, owner = user?.id, origin = selection.current;
    let id = chatID, created: Chat | undefined;
    const isCurrent = () => activeUser.current === owner && selection.current.project === origin.project && selection.current.chatID === origin.chatID && selection.current.draftVersion === origin.draftVersion;
    try {
      if (!id) {
        created = await api<Chat>("/chats", { project_id: project, backend, ...optionalLibraryMCPIDs(draftMCPSelection, backend, libraryMCPSupported) });
        id = created.id;
      }
      if (!isCurrent()) return;
      await remote.send(message, id);
      if (isCurrent()) setDraft(value => value === message ? "" : value);
    } catch (error) {
      if (isCurrent()) fail(error);
    } finally {
      if (created && activeUser.current === owner) {
        const adopted = created;
        setChats(old => [adopted, ...old.filter(item => item.id !== adopted.id)]);
        if (isCurrent()) {
          remote.adoptOrigin(id);
          permissions.adoptChat(id);
          adoptComposer(draftKey, composerKey(origin.project, id, owner));
          adoptedChatID.current = id;
          activeID.current = id;
          selection.current = { ...origin, chatID: id };
          setChat(created);
          setChatID(id);
          setSidebar(false);
        }
      }
      submission.current = false;
      setPosting(false);
    }
  }
  function useRemoteContext(text: string) {
    const next = [draft, text].filter(Boolean).join("\n\n");
    if (new TextEncoder().encode(next).length > 131072) {
      fail(new Error(t("Message and remote result exceed the message limit.")));
      return;
    }
    remote.clearTarget();
    setDraft(next);
    requestAnimationFrame(() => document.getElementById("chat-message")?.focus());
  }
  async function send() {
    if (
      !composerWritable ||
      (!draft.trim() && !files.length) ||
      posting ||
      dshPreparing ||
      acpPreparing ||
      compactBusy ||
      submission.current ||
      chat?.status === "running" ||
      !selectedAvailable ||
      !permissions.ready ||
      preparingFiles
    )
      return;
    if (chatID && (!chat || !compatibleChatBackend(chat.backend, backend))) return;
    if (supportsAgentConfig(backend) && agentConfig.selectionPending) return;
    if (supportsAgentConfig(backend) && (agentConfig.staleDraft || agentConfig.invalidDraftIDs.length > 0)) {
      setError(t("Agent settings changed. Choose settings again or use Agent default.")); return;
    }
    if (files.length && !mediaAvailable) {
      setError(t("This Agent does not support attachments.")); return;
    }
    const command = backend === "deepseek-harness" || isACP(backend) ? null : parseGoalCommand(draft);
    const slash = parseSlashCommand(draft);
    if (chatLibrary.open) return;
    if (slash?.name.toLowerCase() === "mcps" && chatLibrary.available) { openMCPMenu(true); return; }
    const isDSHLibrarySkill = backend === "deepseek-harness" && !!slash && slash.name.startsWith("library:");
    if (isDSHLibrarySkill) {
      if (!librarySkillsSupported) {
        setError(t("No matching agent commands")); return;
      }
      if ((useDSHCommandCatalog && dshPreparing) || activeLibrarySource.loading) {
        setError(t("Loading agent commands…")); return;
      }
      if (activeLibrarySource.error) {
        setError(t("Could not load agent commands. Please retry.")); return;
      }
      const libraryDefinition = findSlashCommand(agentSkillCommands, slash.name);
      if (!libraryDefinition) {
        setError(t("No matching agent commands")); return;
      }
      if (files.length) {
        setError(t("Agent commands do not accept attachments")); return;
      }
    } else if (backend === "deepseek-harness" && slash && slash.name.toLowerCase() !== "wiki") {
      if (dshPreparing || dshCommands.loading) {
        setError(t("Loading agent commands…")); return;
      }
      if (dshCommands.error || dshPreparationRetry) {
        setError(t("Could not load agent commands. Please retry.")); return;
      }
      if (dshCapabilities?.commands !== true && dshCapabilities?.native_skills !== true) {
        setError(t("This server does not provide an agent command catalog. Update Spool on the server.")); return;
      }
      if (!chat?.native_history?.source_id) {
        setError(t("Prepare this chat's Agent before using native commands.")); return;
      }
      const action = dshCommandAction(draft, agentCommands, files.length > 0);
      if (action.kind === "error") { setError(t(action.error)); return; }
      if (action.kind === "control") { await runAgentControl(action.command, "executionMode" in action ? action.executionMode : undefined); return; }
    } else if (isACP(backend) && slash && !slash.name.startsWith("library:") && slash.name.toLowerCase() !== "wiki") {
      if (acpPreparing || agentLibrary.loading) {
        setError(t("Loading agent commands…")); return;
      }
      if (agentLibrary.error || acpPreparationRetry) {
        setError(t("Could not load agent commands. Please retry.")); return;
      }
      if (acpCommandsSupported && (!chatID || agentLibrary.catalog?.commands_ready === false)) {
        setError(t("Prepare this chat's Agent before using native commands.")); return;
      }
    }
    if (slash?.name.toLowerCase() === "wiki" && !slash.arguments) {
      setDraft("/wiki ");
      setCommandDismissed(false);
      return;
    }
    const wikiError = wikiCommandError(draft);
    if (wikiError) {
      setError(t(wikiError));
      return;
    }
    const definition = slash
      ? findSlashCommand(agentCommands, slash.name)
      : undefined;
    if (slash && files.length && backend !== "deepseek-harness") {
      setError(t("Agent commands do not accept attachments"));
      return;
    }
    if (slash && !definition) {
      setError(t("No matching agent commands"));
      return;
    }
    if (command && files.length) {
      setError(t("Goal commands do not accept attachments"));
      return;
    }
    if (command?.objective && Array.from(command.objective).length > 4000) {
      setError(t("Goal conditions must be at most 4000 characters"));
      return;
    }
    if (command && command.action !== "set") {
      await runGoalControl(command.action);
      return;
    }
    if (slash && definition?.kind === "client") {
      await runSessionCommand(definition.name, slash.arguments);
      return;
    }
    if (
      slash &&
      backend !== "deepseek-harness" &&
      definition?.kind === "control" &&
      !command &&
      !(definition.name === "plan" && slash.arguments)
    ) {
      await runAgentControl(
        `/${definition.name}${slash.arguments ? " " + slash.arguments : ""}`,
      );
      return;
    }
    setCommandNotice(null);
    submission.current = true;
    let id = chatID;
    let submittedAgentConfig = agentConfig.resolveSelection(draftAgentConfig).selection;
    const message = draft,
      projectID = project,
      owner = user?.id,
      session = composerSession.current;
    const attached = files, kanbanThreads = selectedDraftThreads;
    const submittedContextThreads = contextThreads;
    const inputParts = makeInputTranscriptParts(message, attached);
    const destination = { key: draftKey, removed: false, files: attached, libraryMCPSelection: draftMCPSelection };
    pendingComposer.current = destination;
    const sameSession = () => composerSession.current === session && activeUser.current === owner;
    const isCurrent = () => sameSession() && !destination.removed &&
      activeID.current === id && selection.current.project === projectID;
    updateComposerDraft(draftKey, { ...emptyComposer, failed: failedSends });
    setPreview(null);
    setPermissionOpen(false);
    setPicker(false);
    setPosting(true);
    setError("");
    follow.current = true;
    const optimistic: Turn = {
      id: "pending-" + crypto.randomUUID(),
      user_id: user?.id,
      part_start: 0,
      input_end: 0,
      part_end: 0,
      backend,
      requested_model: model,
      reasoning_effort: effort,
      permission_mode: permissions.mode,
      attachments: attached,
      started_at: Date.now(),
      status: "running",
    };
    const pending = optimisticChat(chat, projectID, optimistic, inputParts);
    let acknowledge!: (value: Chat | null) => void;
    const sending = {
      chatID: id,
      turnID: optimistic.id,
      accepted: new Promise<Chat | null>((resolve) => {
        acknowledge = resolve;
      }),
    };
    pendingSend.current = sending;
    setChat(pending);
    try {
      if (!id) {
        const created = await api<Chat>("/chats", {
          project_id: projectID,
          backend,
          ...optionalLibraryMCPIDs(draftMCPSelection, backend, libraryMCPSupported),
        });
        const stillCurrent = isCurrent();
        id = created.id;
        sending.chatID = id;
        if (!sameSession() || destination.removed) return;
        setChats((old) => [created, ...old.filter((c) => c.id !== id)]);
        if (stillCurrent) {
          permissions.adoptChat(id);
          const nextKey = composerKey(projectID, id, owner);
          submittedAgentConfig = agentConfig.adoptChat(id, agentComposerScope(id), submittedAgentConfig);
          adoptComposer(destination.key, nextKey);
          destination.key = nextKey;
          adoptedChatID.current = id;
          activeID.current = id;
          selection.current = { project: projectID, chatID: id, draftVersion };
          setChat(adoptCreatedChat(pending, created));
          setChatID(id);
          setSidebar(false);
        }
      }
      const payload = {
        message,
        ...optionalKanbanThreadIDs(kanbanThreads),
        backend,
        ...nativeMessageOptions(backend, model, effort, permissions.mode),
        ...optionalAgentConfigOptions(backend, submittedAgentConfig),
      };
      let body: typeof payload | FormData = payload;
      if (attached.length) {
        body = new FormData();
        for (const [key, value] of Object.entries(payload))
          if (value !== undefined)
            body.set(key, typeof value === "string" ? value : JSON.stringify(value));
        for (const file of attached) body.append("files", file.file, file.name);
      }

      const v = await api<Chat>("/chats/" + id + "/messages", body);
      acknowledge(v);
      const stillCurrent = isCurrent();
      if (v.id !== id) {
        if (!sameSession() || destination.removed) return;
        setChats((old) => [v, ...old.filter((item) => item.id !== v.id)]);
        id = v.id;
        sending.chatID = id;
        if (stillCurrent) {
          permissions.adoptChat(id);
          adoptComposer(destination.key, composerKey(projectID, id, owner));
          adoptedChatID.current = id;
          activeID.current = id;
          selection.current = { project: projectID, chatID: id, draftVersion };
          setChat(v);
          setChatID(id);
        }
      } else if (stillCurrent) setChat((old) => reconcile(old, v));
    } catch (e) {
      if (sameSession() && !destination.removed) {
        const activeKey = composerKey(selection.current.project, activeID.current, activeUser.current);
        const cached = composerDrafts.current.get(destination.key) || emptyComposer;
        const error = e instanceof Error ? e.message : t("Request failed");
        const failed = { id: sending.turnID, text: message, files: attached, kanbanThreads, contextThreads: submittedContextThreads, libraryMCPSelection: id ? undefined : draftMCPSelection, agentConfigSelection: submittedAgentConfig, error };
        const occupied = hasComposerContent(cached);
        trackComposerAttachments(attached);
        updateComposerDraft(destination.key, occupied
          ? { ...cached, failed: [...cached.failed, failed] }
          : { ...cached, text: message, files: attached, kanbanThreads, contextThreads: submittedContextThreads, libraryMCPSelection: id ? undefined : draftMCPSelection, agentConfigSelection: submittedAgentConfig }, activeKey);
        if (activeKey === destination.key) {
          if (!occupied) setError(error);
          if (e instanceof APIError && e.code === "permission_discovery_unavailable") permissions.retry();
          if (!id || id !== activeID.current) setChat(null);
          else api<Chat>("/chats/" + id)
            .then((v) => { if (isCurrent()) setChat(v); })
            .catch(() => {});
        }
      }
    } finally {
      acknowledge(null);
      if (pendingSend.current === sending) pendingSend.current = null;
      if (pendingComposer.current === destination) pendingComposer.current = null;
      submission.current = false;
      setPosting(false);
    }
  }
  // While the agent is answering, a message waits in the chat's queue or,
  // steered, joins the running turn.
  async function deliver(delivery: "queue" | "steer") {
    if (
      !chat ||
      !activeTurn ||
      !composerWritable ||
      (!draft.trim() && !files.length) ||
      deliverRef.current ||
      preparingFiles
    )
      return;
    const deliverAgent = agents.find((agent) => agent.backend === chat.backend);
    if (files.length && !agentControl(chat.backend, chat.agent_state, "media", deliverAgent)) {
      setError(t("This Agent does not support attachments.")); return;
    }
    if (delivery === "steer" && !agentControl(chat.backend, chat.agent_state, "steering")) delivery = "queue";
    const slash = parseSlashCommand(draft);
    const definition = slash && findSlashCommand(agentCommands, slash.name);
    const builtinWiki = slash?.name.toLowerCase() === "wiki" &&
      definition?.name === "wiki" && definition.builtin === true && definition.kind === "prompt";
    if (chat.backend === "deepseek-harness" && slash && !builtinWiki) {
      setError(t("Wait for the running response before using agent commands"));
      return;
    }
    if (slash?.name.toLowerCase() === "wiki" && !slash.arguments) {
      setDraft("/wiki ");
      setCommandDismissed(false);
      return;
    }
    if (!canSteerMessage(draft)) {
      if (!definition) {
        setError(t("No matching agent commands"));
        return;
      }
      if (definition.kind === "client") {
        setError(t("Wait for the running response before using agent commands"));
        return;
      }
      if (files.length) {
        setError(t("Agent commands do not accept attachments"));
        return;
      }
      const wikiError = wikiCommandError(draft);
      if (wikiError) {
        setError(t(wikiError));
        return;
      }
      // 原生协议不接受 mid-turn slash；命令排队后由空闲调度器按原生 token 执行。
      delivery = "queue";
    }
    const message = draft,
      attached = files,
      owner = user?.id,
      first = activeSubmission,
      turnID = activeTurn.id;
    const local: LocalDelivery = {
      id: crypto.randomUUID(), owner, chatID: chat.id, first: first || undefined,
      turnID, delivery, message, files: attached, createdAt: Date.now(), status: "sending",
      kanbanThreads: selectedDraftThreads,
    };
    setLocalDeliveries(current => [...current, local]);
    follow.current = true;
    deliverRef.current = true;
    setDelivering(true);
    setDraft("");
    setFiles([]);
    setPreview(null);
    setError("");
    try {
      // The turn being answered may still be waiting for its own chat ID.
      const accepted = first ? await first.accepted : chat;
      const id = accepted?.id;
      if (!id || id.startsWith("pending-")) throw new Error("message was not sent");
      const payload = {
        message,
        ...optionalKanbanThreadIDs(local.kanbanThreads),
        backend: accepted.backend,
        ...nativeMessageOptions(accepted.backend, model, effort, permissions.mode),
        delivery,
        client_message_id: local.id,
      };
      let body: typeof payload | FormData = payload;
      if (attached.length) {
        body = new FormData();
        for (const [key, value] of Object.entries(payload))
          if (value !== undefined)
            body.set(key, typeof value === "string" ? value : JSON.stringify(value));
        for (const file of attached) body.append("files", file.file, file.name);
      }
      const v = await api<Chat>("/chats/" + id + "/messages", body);
      if (activeUser.current === owner && activeID.current === v.id)
        setChat((old) => reconcile(old, v));
      retireDelivery(local);
    } catch (e) {
      if (!local.retired && activeUser.current === owner) {
        local.status = "failed";
        setLocalDeliveries(current => [...current]);
        if (activeID.current === (first?.chatID || chat.id)) fail(e);
      }
    } finally {
      deliverRef.current = false;
      setDelivering(false);
    }
  }
  const voiceAvailable = asr.ready && composerWritable && !remote.target;
  const voiceSendReady = voiceAvailable && !preparingFiles && !delivering &&
    (!!activeTurn || (!posting && selectedAvailable && permissions.ready && !agentConfig.selectionPending));
  const chatSnapshot = useRef(chat);
  chatSnapshot.current = chat;
  useEffect(() => {
    if (!chatID || chat?.id !== chatID) return;
    const origin = composerKey(project, "", user?.id);
    for (const key of [draftKey, origin]) {
      const current = composerDrafts.current.get(key);
      if (!current) continue;
      const remaining = current.failed.filter(item =>
        !item.voice || (item.createdChat?.id || (key === draftKey ? chatID : "")) !== chatID ||
        !deliveryReceipt(chat, item.id).accepted,
      );
      if (remaining.length !== current.failed.length)
        updateComposerDraft(key, { ...current, failed: remaining });
    }
  }, [chat, draftKey]);

  async function sendVoice(recorded: RecordedVoice, retry?: FailedComposerSend) {
    const cached = composerDrafts.current.get(draftKey) || emptyComposer;
    if ((retry && !cached.failed.includes(retry)) || !user || !voiceAvailable) {
      if (!retry) URL.revokeObjectURL(recorded.objectURL);
      return;
    }
    if (retry && chat?.id === (retry.snapshot?.chatID || retry.createdChat?.id || chatID) && deliveryReceipt(chat, retry.id).accepted) {
      updateComposerDraft(draftKey, { ...cached, failed: cached.failed.filter(item => item !== retry) });
      return;
    }
    const owner = user.id, session = composerSession.current;
    const signal = voiceSessionRequests.current.signal;
    const projectID = project, originVersion = draftVersion;
    const { text: message, files: attached, kanbanThreads: tokenItems, contextThreads: voiceContextThreads } = retry || cached;
    const kanbanThreads = mergeThreadReferences(voiceContextThreads || [], tokenItems || []);
    const clientID = retry?.id || crypto.randomUUID();
    const optimisticVoice = voicePreview(clientID, recorded);
    let createdChat = retry?.createdChat;
    const configSelection = retry ? retry.agentConfigSelection : cached.agentConfigSelection;
    const resolvedConfig = agentConfig.resolveSelection(configSelection);
    let options: VoiceUploadOptions = createdChat?.options || retry?.snapshot?.options || {
      backend, model, reasoning_effort: effort, permission_mode: permissions.mode,
      agentConfigSelection: retry ? retry.agentConfigSelection : resolvedConfig.selection,
    };
    const queue = retry?.snapshot?.queue ?? (!createdChat && !!chat && !!activeTurn);
    let snapshotScope = retry?.snapshot?.scope || agentComposerScope(chatID);
    const matchesSnapshotScope = () => {
      const editorScope = agentComposerScope(chatID);
      if (editorScope === snapshotScope) return true;
      try {
        const original = JSON.parse(snapshotScope), current = JSON.parse(editorScope);
        return Array.isArray(original) && Array.isArray(current) && original.length === 7 && current.length === 7 &&
          original.slice(0, 5).every((value, index) => value === current[index]) &&
          [5, 6].every(index => original[index] == null || original[index] === "" || current[index] == null || current[index] === "" || original[index] === current[index]);
      } catch { return false; }
    };
    if (!retry && !queue && !createdChat && chatID && (!chat || !compatibleChatBackend(chat.backend, options.backend))) {
      if (!retry) URL.revokeObjectURL(recorded.objectURL);
      return;
    }
    if (!retry && !queue && !createdChat && resolvedConfig.pending) {
      if (!retry) URL.revokeObjectURL(recorded.objectURL);
      return;
    }
    let selectedConfigRevision = (retry ? retry.agentConfigRevision : cached.agentConfigRevision) || 0;
    const destination: PendingVoiceSend = { key: draftKey, removed: false, files: attached, voice: recorded, queue, libraryMCPSelection: (retry || cached).libraryMCPSelection };
    const sameSession = () => composerSession.current === session && activeUser.current === owner && !signal.aborted;
    let id = retry?.snapshot?.chatID || createdChat?.id || chatID;
    let editorChatID = chatID;
    const ownsEditor = () => sameSession() && !destination.removed &&
      activeID.current === editorChatID && selection.current.project === projectID &&
      (!!editorChatID || selection.current.draftVersion === originVersion);
    const isCurrent = () => ownsEditor();
    const clearOutgoing = (current: ComposerDraft) => retry
      ? { ...current, failed: current.failed.filter(item => item !== retry) }
      : { ...emptyComposer, failed: current.failed, ...(queue ? { agentConfigSelection: current.agentConfigSelection } : {}) };
    const keepForRetry = (next: ComposerDraft, error: string) => ({
      ...next, failed: [...next.failed, { id: clientID, text: message, files: attached, kanbanThreads, contextThreads: voiceContextThreads, libraryMCPSelection: (retry || cached).libraryMCPSelection, agentConfigSelection: options.agentConfigSelection, agentConfigRevision: selectedConfigRevision, error, voice: recorded, createdChat,
        snapshot: { chatID: id, options, queue, turnID: retry?.snapshot?.turnID || activeTurn?.id, scope: snapshotScope } }],
    });
    if ((retry ? preparingFiles || delivering || !queue && posting : !voiceSendReady) || pendingVoice.current || deliverRef.current || (!queue && submission.current)) {
      if (!retry) {
        composerURLs.current.add(recorded.objectURL);
        updateComposerDraft(draftKey, keepForRetry(clearOutgoing(cached), ""));
      }
      return;
    }
    composerURLs.current.add(recorded.objectURL);
    pendingVoice.current = destination;
    updateComposerDraft(draftKey, clearOutgoing(cached));
    setPreview(null);
    setError("");
    follow.current = true;

    async function preflight<T>(path: string): Promise<T> {
      const controller = new AbortController();
      const abort = () => controller.abort(signal.reason);
      if (signal.aborted) abort();
      else signal.addEventListener("abort", abort, { once: true });
      const timeout = setTimeout(() => controller.abort(new DOMException("Request timed out", "TimeoutError")), 25_000);
      try { return await api<T>(path, undefined, controller.signal); }
      catch (error) { controller.signal.throwIfAborted(); throw error; }
      finally { clearTimeout(timeout); signal.removeEventListener("abort", abort); }
    }

    async function upload(target: string, targetBackend: Chat["backend"]) {
      if (retry && supportsAgentConfig(targetBackend)) {
        // 失败录音继续发往原聊天；其他编辑器的目录不能用于验证该目标。
        const sameTarget = chat?.id === target && chat.backend === targetBackend;
        const targetChat = sameTarget ? chat! : await preflight<Chat>("/chats/" + encodeURIComponent(target));
        if (!sameSession() || destination.removed) throw new Error(t("Chat session changed. Try again."));
        if (targetChat.id !== target || targetChat.backend !== targetBackend || targetChat.project_id !== projectID)
          throw new Error(t("Chat session changed. Try again."));
        const edited = backend === targetBackend && matchesSnapshotScope() &&
          (cached.agentConfigRevision || 0) > (retry.agentConfigRevision || 0);
        let appliedEdit = edited;
        let selected = edited ? cached.agentConfigSelection : options.agentConfigSelection;
        if (selected?.backend === targetBackend && Object.keys(selected.values).length) {
          const readRetryCatalog = async (selection?: AgentConfigSelection) => {
            const params = new URLSearchParams({ project_id: projectID, backend: targetBackend, chat_id: target });
            const queriedModel = targetBackend === "deepseek-harness" && typeof selection?.values.model === "string" ? selection.values.model : "";
            if (queriedModel) params.set("config_options", JSON.stringify({ model: queriedModel }));
            // 重试读取目标的最新目录，避免复用首次失败前已经过期的缓存。
            const loaded = await preflight<unknown>("/agents/config?" + params);
            if (!isAgentConfigCatalog(loaded)) throw new Error(t("Configuration not discovered yet"));
            return { catalog: loaded, queriedModel };
          };
          let { catalog, queriedModel } = await readRetryCatalog(selected);
          const matches = (value?: AgentConfigSelection, current = catalog) => agentConfigScopesMatch(value?.scope, current.scope) &&
            agentConfigScopesMatch(value?.adoption?.catalogScope, current.scope);
          // 新选择只有目录指纹也属于该目标时才覆盖快照，否则仍按原目标回退。
          if (edited && !matches(selected)) { selected = options.agentConfigSelection; appliedEdit = false; }
          if (selected?.backend === targetBackend && matches(selected)) {
            const fallbackModel = targetBackend === "deepseek-harness" && typeof selected.values.model === "string" ? selected.values.model : "";
            if (targetBackend === "deepseek-harness" && fallbackModel !== queriedModel) {
              ({ catalog } = await readRetryCatalog(selected));
            }
            if (selected?.backend === targetBackend && matches(selected)) {
              if (catalog.source === "unavailable") throw new Error(t("Configuration not discovered yet"));
              const targetScope = (selected.scope || "").slice(0, (selected.scope || "").lastIndexOf("\0") + 1) + (catalog.scope || "");
              const resolved = resolveAgentConfigSelection(selected, targetBackend, targetScope, selected.adoption?.identity || "", target, catalog);
              selected = resolved.pending ? undefined : normalizeAgentConfigSelection(resolved.selection, targetBackend, targetScope, catalog.config_options);
            } else selected = undefined;
          } else selected = undefined;
        } else selected = undefined;
        selectedConfigRevision = appliedEdit ? cached.agentConfigRevision || 0 : retry.agentConfigRevision || 0;
        options = { ...options, backend: targetBackend, agentConfigSelection: selected };
        if (createdChat) createdChat = { ...createdChat, options };
      }
      const body = new FormData();
      if (message) body.set("message", message);
      const kanban = optionalKanbanThreadIDs(kanbanThreads);
      if (kanban.kanban_item_ids)
        body.set("kanban_item_ids", JSON.stringify(kanban.kanban_item_ids));
      body.set("backend", targetBackend);
      for (const [key, value] of Object.entries(nativeMessageOptions(targetBackend, options.model, options.reasoning_effort, options.permission_mode)))
        body.set(key, value);
      const config = optionalAgentConfigOptions(targetBackend, options.agentConfigSelection);
      if (config.config_options) body.set("config_options", JSON.stringify(config.config_options));
      if (queue) body.set("delivery", "queue");
      body.set("client_message_id", clientID);
      body.append("voice", recorded.blob, "voice.wav");
      body.set("voice_duration_ms", String(recorded.durationMs));
      body.set("voice_waveform", JSON.stringify(recorded.waveform));
      for (const file of attached) body.append("files", file.file, file.name);
      return api<Chat>("/chats/" + target + "/messages", body, signal);
    }

    function retainFailure(e: unknown) {
      if (!sameSession() || destination.removed) return;
      const latest = chatSnapshot.current;
      if (latest?.id === id && deliveryReceipt(latest, clientID).accepted) return;
      const current = composerDrafts.current.get(destination.key) || emptyComposer;
      updateComposerDraft(destination.key, keepForRetry(current, e instanceof Error ? e.message : t("Request failed")),
        composerKey(selection.current.project, activeID.current, activeUser.current));
      if (isCurrent() && e instanceof APIError && e.code === "permission_discovery_unavailable") permissions.retry();
    }

    if (queue) {
      const first = retry ? undefined : activeSubmission;
      const local: LocalDelivery = {
        id: clientID, owner, chatID: id, first, turnID: retry?.snapshot?.turnID || activeTurn?.id || "",
        delivery: "queue", message, files: attached, voice: optimisticVoice,
        createdAt: Date.now(), status: "sending",
      };
      setLocalDeliveries(current => [...current, local]);
      deliverRef.current = true;
      setDelivering(true);
      try {
        const accepted = first ? await first.accepted : retry ? { id, backend: options.backend } : chat;
        if (!sameSession() || destination.removed) return;
        if (!accepted || !accepted.id || accepted.id.startsWith("pending-")) throw new Error(t("Send failed"));
        id = accepted.id;
        if (!retry) {
          editorChatID = id;
          destination.key = composerKey(projectID, id, owner);
        }
        const next = await upload(id, accepted.backend);
        if (isCurrent()) setChat(old => reconcile(old, next));
      } catch (e) {
        if (!local.retired) retainFailure(e);
      } finally {
        retireDelivery(local);
        if (pendingVoice.current === destination) {
          pendingVoice.current = null;
          deliverRef.current = false;
          setDelivering(false);
        }
      }
      return;
    }

    setCommandNotice(null);
    setPermissionOpen(false);
    setPicker(false);
    submission.current = true;
    setPosting(true);
    const optimistic: Turn = {
      id: "pending-" + crypto.randomUUID(), user_id: owner,
      part_start: 0, input_end: 0, part_end: 0,
      backend: options.backend, requested_model: options.model,
      reasoning_effort: options.reasoning_effort, permission_mode: options.permission_mode,
      attachments: attached, started_at: Date.now(), status: "running",
    };
    const pending = optimisticChat(chat, projectID, optimistic, makeInputTranscriptParts(message, attached, optimisticVoice));
    let acknowledge!: (value: Chat | null) => void;
    const sending = {
      chatID: id, turnID: optimistic.id,
      accepted: new Promise<Chat | null>(resolve => { acknowledge = resolve; }),
    };
    pendingSend.current = sending;
    setChat(pending);
    try {
      if (!id) {
        const created = await api<Chat>("/chats", { project_id: projectID, backend: options.backend, ...optionalLibraryMCPIDs((retry || cached).libraryMCPSelection, options.backend, options.backend === backend && !!libraryCatalog && libraryMCPAvailable(options.backend, chat?.agent_state, agents.find(agent => agent.backend === options.backend))) }, signal);
        if (!sameSession() || destination.removed) return;
        if (!created?.id) throw new Error(t("The server returned an invalid response"));
        id = sending.chatID = created.id;
        setChats(old => [created, ...old.filter(c => c.id !== created.id)]);
        if (isCurrent()) {
          const nextKey = composerKey(projectID, id, owner);
          snapshotScope = agentComposerScope(id);
          options = { ...options, agentConfigSelection: agentConfig.adoptChat(id, snapshotScope, options.agentConfigSelection) };
          adoptComposer(destination.key, nextKey);
          destination.key = nextKey;
          adoptVoiceChat(id, adoptCreatedChat(pending, created));
          setSidebar(false);
        } else {
          // Background creation supplies an upload target, not a new owner
          // for the recording. A failed upload still belongs to the new draft.
          createdChat = { id, options };
        }
      }
      const next = await upload(id, options.backend);
      if (next?.id) acknowledge(next);
      if (!sameSession() || destination.removed) return;
      if (!next?.id) throw new Error(t("The server returned an invalid response"));
      sending.chatID = next.id;
      setChats(old => [reconcile(old.find(item => item.id === next.id) || null, next), ...old.filter(item => item.id !== next.id)]);
      if (ownsEditor()) {
        if (next.id === editorChatID) setChat(old => reconcile(old, next));
        else if (isCurrent()) {
          // A retry or fork moves only the submitted recording, not newer
          // composer input that still belongs to the original draft/chat.
          adoptVoiceChat(next.id, next);
        } else removeOptimisticTail();
      }
    } catch (e) {
      retainFailure(e);
      if (ownsEditor()) {
        removeOptimisticTail();
        if (editorChatID) void api<Chat>("/chats/" + editorChatID, undefined, signal).then(next => {
          if (ownsEditor()) setChat(old => reconcile(old, next));
        }).catch(() => {});
      }
    } finally {
      acknowledge(null);
      if (pendingSend.current === sending) pendingSend.current = null;
      if (pendingVoice.current === destination) {
        pendingVoice.current = null;
        submission.current = false;
        setPosting(false);
      }
    }

    function removeOptimisticTail() {
      // A realtime acknowledgement may already have replaced this local tail.
      setChat(old => {
        const tail = old?.turns.at(-1);
        if (!old || tail?.id !== optimistic.id) return old;
        if (!editorChatID) return null;
        const turns = old.turns.slice(0, -1);
        return { ...old, status: turns.at(-1)?.status || chat?.status || "ready", turns,
          transcript: { ...old.transcript, parts: old.transcript.parts.slice(0, tail.part_start) } };
      });
    }

    function adoptVoiceChat(id: string, next: Chat) {
      editorChatID = id;
      permissions.adoptChat(id);
      adoptedChatID.current = id;
      activeID.current = id;
      selection.current = { project: projectID, chatID: id, draftVersion: originVersion };
      setChat(next);
      setChatID(id);
    }
  }
  const voiceScope = voiceAvailable ? JSON.stringify([user?.id, project, chatID, draftVersion, desktopSelection]) : null;
  const [voiceMode, setVoiceMode] = useState(false);
  const [recordedVoice, setRecordedVoice] = useState<RecordedVoice | null>(null);
  const recordingRef = useRef<RecordedVoice | null>(null);
  function takeRecordedVoice() {
    const recorded = recordingRef.current;
    recordingRef.current = null;
    setRecordedVoice(null);
    return recorded;
  }
  function discardRecordedVoice() {
    const recorded = takeRecordedVoice();
    if (recorded) URL.revokeObjectURL(recorded.objectURL);
  }
  useLayoutEffect(() => {
    setVoiceMode(false);
    setRecordedVoice(null);
    return () => {
      if (recordingRef.current) URL.revokeObjectURL(recordingRef.current.objectURL);
      recordingRef.current = null;
    };
  }, [voiceScope]);
  const voiceRecording = useVoiceRecording({
    scope: voiceMode ? voiceScope : null,
    maxDurationMs: asr.max_duration_ms,
    maxBytes: asr.max_bytes,
    onRecorded: (recorded) => {
      recordingRef.current = recorded;
      setRecordedVoice(recorded);
    },
    onError: (msg) => setError(msg),
    t,
  });
  function toggleVoiceMode() {
    if (voiceMode) voiceRecording.cancel();
    setVoiceMode(!voiceMode);
    setPicker(false);
    setPermissionOpen(false);
    setCommandFocused(false);
  }
  useLayoutEffect(() => {
    if (!voiceRecording.recording && !voiceRecording.starting) return;
    const cancelHidden = () => {
      if (document.visibilityState === "hidden" || (isRemoteDesktopChat() && desktopSessionForeground() === false))
        voiceRecording.cancel();
    };
    document.addEventListener("visibilitychange", cancelHidden);
    const unsubscribe = subscribeDesktopSessionForeground(cancelHidden);
    return () => {
      document.removeEventListener("visibilitychange", cancelHidden);
      unsubscribe();
    };
  }, [voiceRecording.recording, voiceRecording.starting]);
  function startVoiceRecording() {
    if (!voiceSendReady || document.visibilityState === "hidden") return;
    setError("");
    void voiceRecording.start();
  }
  function submitDraft(steer = false) {
    if (compactBusy || chatLibrary.open) return;
    if (!remote.target && chatLibrary.available && parseSlashCommand(draft)?.name.toLowerCase() === "mcps") { openMCPMenu(true); return; }
    if (voiceRecording.recording || voiceRecording.starting) return;
    if (recordingRef.current) {
      if (!voiceSendReady) return;
      if (supportsAgentConfig(backend) && ((!activeTurn && agentConfig.staleDraft) || agentConfig.invalidDraftIDs.length > 0)) {
        setError(t("Agent settings changed. Choose settings again or use Agent default."));
        return;
      }
      const recorded = takeRecordedVoice();
      if (recorded) void sendVoice(recorded);
      return;
    }
    if (voiceMode) return;
    if (remote.open) remote.select();
    else if (remote.target) void sendRemote();
    else if (activeTurn) void deliver(steer && agentControl(backend, chat?.agent_state, "steering") ? "steer" : "queue");
    else void send();
  }
  async function queueAction(
    id: string,
    action: "steer" | "delete" | "move",
    beforeID = "",
  ) {
    if (!chat || deliverRef.current) return;
    if (action === "steer" && activeTurn && !agentControl(chat.backend, chat.agent_state, "steering")) return;
    if (action === "steer" && activeTurn) {
      const queued = chat.queued_messages?.find(message => message.id === id);
      if (queued && !canSteerMessage(queued.message)) return;
    }
    const local = visibleDeliveries.find(value => value.id === id);
    if (local) {
      if (action === "delete" && local.status === "failed") retireDelivery(local);
      return;
    }
    const target = chat.id,
      owner = user?.id;
    deliverRef.current = true;
    setDelivering(true);
    setError("");
    try {
      const v = await api<Chat>("/chats/" + target + "/queue", {
        id, action, before_id: beforeID,
      });
      if (activeUser.current === owner && activeID.current === target)
        setChat((old) => reconcile(old, v));
    } catch (e) {
      if (activeUser.current === owner && activeID.current === target) fail(e);
    } finally {
      deliverRef.current = false;
      setDelivering(false);
    }
  }
  async function editQueuedVoice(id: string, message: string, kanbanThreadIDs?: string[]) {
    if (!chat || !composerWritable || deliverRef.current || !chat.queued_messages?.some(entry => entry.id === id && entry.voice))
      throw new Error(t("Request failed"));
    const target = chat.id, owner = user?.id, session = composerSession.current;
    deliverRef.current = true;
    setDelivering(true);
    try {
      const next = await api<Chat>("/chats/" + target + "/queue", { id, action: "edit_voice", message, kanban_item_ids: kanbanThreadIDs });
      if (composerSession.current === session && activeUser.current === owner && activeID.current === target)
        setChat(old => reconcile(old, next));
    } finally {
      deliverRef.current = false;
      setDelivering(false);
    }
  }
  async function editQueuedMessage(id: string) {
    const local = visibleDeliveries.find(value => value.id === id);
    if (local) { if (local.status === "failed") editLocalDelivery(local); return; }
    if (!chat || !composerWritable || deliverRef.current || preparingFiles || chat.queued_messages?.some(entry => entry.id === id && entry.voice)) return;
    const target = chat.id,
      owner = user?.id,
      session = composerSession.current,
      origin = selection.current;
    const isCurrent = () =>
      composerSession.current === session && activeUser.current === owner &&
      activeID.current === target &&
      selection.current.draftVersion === origin.draftVersion;
    let prepared: DraftAttachment[] = [],
      retained = false;
    deliverRef.current = true;
    setDelivering(true);
    setEditingQueue(true);
    setPreparingFiles(true);
    setError("");
    try {
      const restored = await api<QueuedDraft>("/chats/" + target + "/queue", {
        id, action: "draft",
      });
      if (!isCurrent()) return;
      const sourceFiles = queuedDraftFiles(restored);
      const validation = validateAttachments([...filesRef.current, ...sourceFiles]);
      if (validation) throw new Error(t(validation as MessageKey));
      prepared = await prepareAttachments(sourceFiles);
      if (!isCurrent()) return;
      const next = await api<Chat>("/chats/" + target + "/queue", {
        id, action: "edit",
      });
      if (composerSession.current !== session || activeUser.current !== owner) return;
      const key = composerKey(origin.project, target, owner);
      const earlier = editedQueueDrafts.current.get(key);
      editedQueueDrafts.current.set(key, {
        message: [earlier?.message, restored.message]
          .filter(Boolean)
          .join("\n\n"),
        files: [...(earlier?.files || []), ...prepared],
        kanbanThreads: mergeThreadReferences(earlier?.kanbanThreads || [], restored.kanban_items || []),
      });
      retained = true;
      if (isCurrent()) {
        setChat((old) => reconcile(old, next));
        restoreEditedQueueDraft(target);
      }
    } catch (error) {
      if (isCurrent()) fail(error);
    } finally {
      if (!retained) releaseAttachments(prepared);
      deliverRef.current = false;
      setDelivering(false);
      setEditingQueue(false);
      setPreparingFiles(false);
    }
  }
  async function stop() {
    if (chat && commandOperation && composerStoppable) {
      const id = chat.id, operationID = commandOperation.id, owner = user?.id, session = composerSession.current;
      if (commandOperation.status === "cancelling" || stopRequests.current.has(operationID)) return;
      stopRequests.current.add(operationID);
      setStoppingTurns(new Set(stopRequests.current));
      setError("");
      try {
        const snapshot = await stopDSHOperation(id, operationID);
        if (activeUser.current !== owner || composerSession.current !== session) return;
        if (activeID.current === id) setChat(previous => reconcile(previous, snapshot));
        setChats(values => values.map(previous => previous.id === id ? reconcile(previous, snapshot) : previous));
      } catch (error) {
        if (activeUser.current === owner && composerSession.current === session && activeID.current === id) fail(error);
      } finally {
        stopRequests.current.delete(operationID);
        setStoppingTurns(new Set(stopRequests.current));
      }
      return;
    }
    if (!chat || !activeTurn || !composerStoppable) return;
    const target = chat;
    const owner = user?.id;
    const pending = activeSubmission;
    const keys = new Set([activeTurn.id, pending?.turnID || activeTurn.id]);
    if ([...keys].some((key) => stopRequests.current.has(key))) return;
    const syncStopping = () => setStoppingTurns(new Set(stopRequests.current));
    for (const key of keys) stopRequests.current.add(key);
    syncStopping();
    setError("");
    try {
      const result = await stopReply(
        target,
        pending?.accepted,
        (id, turnID) => {
          keys.add(turnID);
          stopRequests.current.add(turnID);
          syncStopping();
          return api<Chat>("/chats/" + id + "/stop", { turn_id: turnID });
        },
      );
      if (activeUser.current !== owner || !result) return;
      if (activeID.current === result.id)
        setChat((old) => reconcile(old, result));
      setChats((old) =>
        old.map((item) =>
          item.id === result.id ? reconcile(item, result) : item,
        ),
      );
    } catch (error) {
      if (
        activeUser.current === owner &&
        (activeID.current === target.id || activeID.current === pending?.chatID)
      )
        fail(error);
    } finally {
      for (const key of keys) stopRequests.current.delete(key);
      syncStopping();
    }
  }
  async function addFiles(selected: File[]) {
    if (!selected.length || preparingFiles || posting || !composerWritable || remote.target || !mediaAvailable)
      return;
    const validation = validateAttachments([...filesRef.current, ...selected]);
    if (validation) {
      setError(t(validation as MessageKey));
      return;
    }
    const session = composerSession.current;
    const key = `${project}/${chatID}/${draftVersion}/${user?.id}`;
    setPreparingFiles(true);
    setError("");
    try {
      const prepared = await prepareAttachments(selected);
      if (
        composerSession.current !== session || key !==
        `${selection.current.project}/${activeID.current}/${selection.current.draftVersion}/${activeUser.current}`
      ) {
        releaseAttachments(prepared);
        return;
      }
      setFiles((old) => [...old, ...prepared]);
    } catch (error) {
      fail(error);
    } finally {
      setPreparingFiles(false);
    }
  }
  const attachmentDrop = useAttachmentDrop(
    composerWritable && !posting && !preparingFiles && !remote.target && mediaAvailable,
    addFiles,
    JSON.stringify([user?.id, project, chatID, draftVersion]),
    (message) => setError(t(message as MessageKey)),
  );
  async function logout() {
    try {
      await api("/logout", {});
      setRememberedAccount(null);
      window.dispatchEvent(new Event("auth-expired"));
      void clearDevicePush().catch(() => {});
    } catch (e) {
      fail(e);
    }
  }
  function updatePreferences(next: UIPreferences) {
    if (isDesktopChat()) return;
    setPreferences(next);
  }
  function openChat(chat: Chat) {
    if (!autoFocusComposer) document.getElementById("chat-message")?.blur();
    const notificationID = sessionNotifications.eventID(chat.id);
    sessionNotifications.dismiss(chat.id);
    if (isRemoteDesktopChat() && notificationID)
      messageStream.current?.readChat(chat.id, notificationID);
    activeID.current = chat.id;
    selection.current = {
      project: chat.project_id,
      chatID: chat.id,
      draftVersion,
    };
    const notes = chat.project_plugin === "meetings";
    setOpenedMeetingNotesID(notes ? chat.id : "");
    if (notes) setFileSidebarMobile(false);
    setProject(chat.project_id);
    setChatID(chat.id);
    setSidebar(false);
  }
  async function renameChat(chat: Chat, title: string) {
    if (!chatAgentControl(chat, "rename", agents.find(agent => agent.backend === chat.backend))) return;
    const owner = user!.id;
    const renamed = await api<ChatMetadata>("/chats/" + chat.id + "/rename", { title });
    if (activeUser.current !== owner) return;
    setChat((old) => reconcileMetadata(old, renamed));
    setChats((old) => old.map((item) => reconcileMetadata(item, renamed) ?? item));
  }
  async function removeChat(chat: Chat, action: "archive" | "delete") {
    if (action === "archive" ? !chatAgentControl(chat, "archive", agents.find(agent => agent.backend === chat.backend)) || !canEditChat(chat, user?.id || "") : !canDeleteChat(chat, user?.id || "")) return;
    const owner = user!.id, session = composerSession.current;
    const navigation = await api<Navigation>("/chats/" + chat.id + "/" + action, {});
    if (activeUser.current !== owner || composerSession.current !== session) return;
    sidebarPreferences.accept(navigation.sidebar);
    pruneComposerDrafts(navigation.projects, navigation.chats, navigation.chats.some(item => item.id === chat.id) ? undefined : chat);
    setProjects(navigation.projects);
    setChats((old) => mergeNavigationChats(old, navigation.chats));
    if (activeID.current === chat.id && !navigation.chats.some((item) => item.id === chat.id)) {
      activeID.current = "";
      setChat(null);
      setChatID("");
    }
    const url = new URL(window.location.href);
    if (url.searchParams.get("chat") === chat.id) {
      url.searchParams.delete("chat");
      window.history.replaceState(null, "", url);
    }
  }
  function applyUpdate() {
    const waiting = serviceWorker.current?.waiting;
    if (!waiting) {
      location.reload();
      return;
    }
    navigator.serviceWorker.addEventListener(
      "controllerchange",
      () => location.reload(),
      { once: true },
    );
    waiting.postMessage({ type: "SKIP_WAITING" });
  }
  const composerSelection = remote.target ? remote.selection : { backend, model, effort };
  const showStop = !!commandOperation || !!activeTurn && (!composerWritable || !remote.target && !hasDraft);
  const compactStopping = !!commandOperation && (commandOperation.status === "cancelling" || stoppingTurns.has(commandOperation.id));
  const voiceAction = composerWritable && (voiceMode || !!recordedVoice);
  const voiceCapture = voiceAction && !recordedVoice ? {
    active: voiceRecording.recording || voiceRecording.starting,
    start: startVoiceRecording,
    finish: voiceRecording.finish,
    cancel: voiceRecording.cancel,
  } : undefined;
  const remoteModelSelectionMemory = useMemo(
    () => new ModelSelectionMemory(),
    [serverSelection, user?.id, remote.contextKey, remote.target?.server.id, remote.target?.project.id, remote.target?.conversation],
  );
  const currentModel = (remote.target ? remote.agents.find(item => item.backend === remote.selection.backend)?.catalog.models || [] : models).find((m) => m.model === composerSelection.model);
  useEffect(() => {
    if (!currentModel || remote.target || supportsAgentConfig(backend)) return;
    const supported = currentModel.supportedReasoningEfforts || [];
    if (!supported.length) {
      setEffort(
        backend === "claude" ? "" : currentModel.defaultReasoningEffort || "",
      );
    } else if (backend === "claude" && !effort) {
      return;
    } else if (!supported.some((v) => v.reasoningEffort === effort)) {
      setEffort(
        backend === "claude"
          ? ""
          : currentModel.defaultReasoningEffort || supported[0].reasoningEffort,
      );
    }
  }, [currentModel, effort, backend]);
  const appearance = appearanceOpen && (
    <AppearanceDialog
      preferences={preferences}
      saving={false}
      version={version}
      title={t("Settings")}
      t={t}
      serverSettings={!isDesktopChat() && user ? {
        serverName: desktopServerName,
        accountName: userName(displayUser || user),
        version: ready ? version : undefined,
        children: <DelegationPreferencesSettings
          key={JSON.stringify([desktopSelection, user.id])}
          userID={user.id}
          capability={delegationCapability?.owner === user.id && delegationCapability.server === delegationServer ? delegationCapability.supported : undefined}
          t={t}
        />,
      } : undefined}
      onChange={updatePreferences}
      onClose={() => setAppearanceOpen(false)}
    >
      {user && <NotificationSettings key={JSON.stringify([desktopSelection, user.id])} t={t} language={locale} />}
    </AppearanceDialog>
  );
  const serverStart = isDesktopChat() && !user;
  const connectServer = () => {
    if (desktopFederationPending) return;
    if (!user && desktopServer?.federation_source && desktopServer.federation_target)
      requestDesktopFederationLogin(desktopServer.federation_source, desktopServer.federation_target);
    else if (!serverAvailable || user) connectDesktopServer();
    else setDesktopLoginOpen(true);
  };
  if (!ready && !isDesktopChat())
    return (
      <main className="loading">
        <img className="brand-mark" src={appURL("/logo.png")} alt="Spool" />
        <p>{t("Connecting to your workspace…")}</p>
        <DesktopSettingsLink t={t} className="desktop-settings-corner" />
      </main>
    );
  if (!user && (!isDesktopChat() || desktopLoginOpen))
    return (
      <>
        <main className={isDesktopChat() ? "login desktop-login" : "login"}>
          {!isDesktopChat() && (
            <button
              className="icon login-preferences"
              onClick={() => setAppearanceOpen(true)}
              aria-label={t("Settings")}
            >
              <Settings2 size={20} />
            </button>
          )}
          <LoginStory t={t} />
          <section className="login-panel">
            {isDesktopChat() && (
              <div className="desktop-login-header">
                <button
                  className="icon"
                  aria-label={t("Back to list")}
                  title={t("Back to list")}
                  onClick={() => setDesktopLoginOpen(false)}
                >
                  <ArrowLeft size={18} />
                </button>
                <span title={desktopServerName}>{desktopServerName}</span>
                <DesktopSettingsLink t={t} />
              </div>
            )}
            <form onSubmit={login}>
              <span className="eyebrow">{t("Welcome back")}</span>
              <h2>{t("Sign in to your workspace")}</h2>
              <p>
                {t("Use the account created by your desktop administrator.")}
              </p>
              <label>
                {t("Username")}
                <input
                  name="username"
                  value={loginDraft.username}
                  onChange={(event) =>
                    setLoginDraft((old) => ({ ...old, username: event.target.value }))
                  }
                  autoComplete="username"
                  required
                  maxLength={64}
                />
              </label>
              <label>
                {t("Password")}
                <input
                  name="password"
                  value={loginDraft.password}
                  onChange={(event) =>
                    setLoginDraft((old) => ({ ...old, password: event.target.value }))
                  }
                  type="password"
                  autoComplete="current-password"
                  required
                  maxLength={72}
                />
              </label>
              {error && (
                <p className="error" role="alert">
                  {error}
                </p>
              )}
              <button className="primary" disabled={posting}>
                {posting ? t("Signing in…") : t("Enter workspace")}
                <ArrowUp size={17} />
              </button>
              <small>
                {t("Need an account? Contact your desktop administrator.")}
              </small>
            </form>
          </section>
        </main>
        {appearance}
      </>
    );
  const workspace = (
    <div
      className={`app ${serverStart ? "desktop-server-start" : ""} ${visiblePanels.leftOpen ? "" : "left-collapsed"} ${visiblePanels.rightOpen ? "" : "right-collapsed"}`}
      style={
        {
          "--left-panel-width": `${visiblePanels.leftWidth}px`,
          "--right-panel-width": `${visiblePanels.rightWidth}px`,
          "--minimum-chat-width": `${minimumChatWidth(historyScrollbarWidth)}px`,
        } as CSSProperties
      }
    >
      <Sidebar
        user={displayUser}
        account={rememberedAccount}
        federationTargets={federationTargets}
        serverName={serverName}
        serverLabel={desktopServerName}
        connectionState={desktopConnectionState}
        onConnect={connectServer}
        resolveProfile={resolveProfile}
        projects={projects}
        chats={chats}
        notifications={sessionNotifications.notifications}
        localMeeting={localMeeting}
        onDiscardLocalMeeting={meetingRecorder.reload}
        pinned={sidebarPreferences.pinned}
        inactive_native_pins={sidebarPreferences.inactive_native_pins}
        collapsed={sidebarPreferences.collapsed}
        onToggleSection={sidebarPreferences.toggleSection}
        project={project}
        chatID={chatID}
        activeBackend={chat?.turns.length === 0 ? backend : undefined}
        open={narrowLayout && sidebar}
        active={narrowLayout ? sidebar : visiblePanels.leftOpen}
        posting={posting}
        width={visiblePanels.leftWidth}
        t={t}
        locale={locale}
        onClose={() => {
          setSidebar(false);
          if (!narrowLayout) setPanels((old) => ({ ...old, leftOpen: false }));
        }}
        onResize={(width) => {
          setPreferredPanel("left");
          setPanels((old) => ({ ...old, leftWidth: width }));
          notifyDesktopSidebarWidth(width);
        }}
        onChat={openChat}
        onTogglePin={sidebarPreferences.togglePin}
        onRename={renameChat}
        onArchive={(chat) => removeChat(chat, "archive")}
        onFork={forkChat}
        agents={agents}
        onDelete={(chat) => removeChat(chat, "delete")}
        onError={(error) => {
          if (activeUser.current === user!.id) fail(error);
        }}
        onNew={newChat}
        onThreadChat={(project, item) => void newThreadChat(project, item)}
        serverIdentity={isDesktopChat() ? servers.selected : appBasePath()}
        serverSelection={desktopSelection}
        onSettings={() => setAppearanceOpen(true)}
        onRemoteConnect={remoteDesktop.open}
        remoteConnected={remoteDesktop.connected}
        onAvatar={() => setAvatarOpen(true)}
        onLogout={logout}
      />
      <main className="workspace">
        <header>
          <div className="heading">
            {!(narrowLayout ? sidebar : visiblePanels.leftOpen) && (
              <button
                className="icon panel-toggle-left"
                onClick={() => {
                  setPreferredPanel("left");
                  if (narrowLayout) {
                    setSidebar(true);
                    setFileSidebarMobile(false);
                  } else setPanels((old) => ({ ...old, leftOpen: true }));
                }}
                aria-label={t("Open sidebar")}
                title={t("Open sidebar")}
              >
                {narrowLayout ? <Menu size={18} /> : <PanelLeftOpen size={18} />}
              </button>
            )}
            <div className={selectedChat ? "heading-copy has-agent" : "heading-copy"}>
              <div className="chat-heading">
                {selectedChat && <AgentIcon backend={selectedChat.backend} size={14} />}
                {selectedChat && !selectedChat.id.startsWith("pending-") ? (
                  <ChatTitleMenu
                    key={selectedChat.id}
                    title={selectedChat.title === "New chat" ? t("New chat") : selectedChat.title}
                    t={t}
                    pinned={hasSidebarPin(sidebarPreferences, selectedChat.id)}
                    onTogglePin={() => sidebarPreferences.togglePin(selectedChat.id)}
                    canManage={canEditChat(selectedChat, user!.id)}
                    canRename={canEditChat(selectedChat, user!.id) && chatAgentControl(selectedChat, "rename", agents.find(agent => agent.backend === selectedChat.backend))}
                    canArchive={canEditChat(selectedChat, user!.id) && chatAgentControl(selectedChat, "archive", agents.find(agent => agent.backend === selectedChat.backend))}
                    onFork={canCreate && canEditChat(selectedChat, user!.id) && chatAgentControl(selectedChat, "fork", agents.find(agent => agent.backend === selectedChat.backend)) ? () => forkChat(selectedChat) : undefined}
                    canDelete={canDeleteChat(selectedChat, user!.id)}
                    onPrepareAgent={supportsAgentConfig(selectedChat.backend) && selectedChat.backend === backend && composerWritable ? prepareAgent : undefined}
                    agentActionDisabled={posting || acpPreparing || hasRunningTurn(selectedChat) || !!selectedChat.queued_messages?.length || chatHasPendingApproval(selectedChat) || agentConfig.saving}
                    onRename={(title) => renameChat(selectedChat, title)}
                    onArchive={() => removeChat(selectedChat, "archive")}
                    onDelete={() => removeChat(selectedChat, "delete")}
                    onError={(error) => {
                      if (activeUser.current === user!.id) fail(error);
                    }}
                  />
                ) : (
                  <strong>
                    {(selectedChat?.title === "New chat" ? t("New chat") : selectedChat?.title) ||
                      (serverStart ? desktopServerName : chatID ? t("Loading conversation…") : project ? t("New chat") : t("Workspace"))}
                  </strong>
                )}
              </div>
              <span className="heading-project">
                <span
                  className="heading-project-name"
                  title={headingProject ? `${headingProject.name} · ${serverName}` : undefined}
                >
                  {headingProject?.name || (serverStart ? t("Workspace") : t("Local agent workspace"))}
                  {headingProject && ` · ${serverName}`}
                </span>
                {headingProject && !serverStart && (
                  <>
                    <button
                      type="button"
                      className="heading-project-new icon"
                      disabled={!user || posting || headingProject.can_create === false}
                      title={t("New chat in {project}", { project: headingProject.name })}
                      aria-label={t("New chat in {project}", { project: headingProject.name })}
                      onClick={() => newChat(headingProject.id)}
                    >
                      <SquarePen size={14} aria-hidden="true" />
                    </button>
                    <MeetingIndicator state={localMeeting} project={headingProject.id} account={user?.id || ""} t={t} />
                  </>
                )}
              </span>
            </div>
          </div>
          {user && <div className="header-actions">
            {install && (
              <button
                className="quiet"
                onClick={async () => {
                  await install.prompt();
                  setInstall(null);
                }}
              >
                <Download size={15} />
                {t("Install app")}
              </button>
            )}
            <details className="online">
              <summary
                aria-label={[
                  t("{count} online", { count: online.length }),
                  ...(unreadMessages
                    ? [t("{count} unread messages", { count: unreadMessages })]
                    : []),
                ].join(", ")}
              >
                {online.length ? (
                  <AvatarStack people={displayOnline} />
                ) : (
                  <Users size={14} aria-hidden="true" />
                )}
                <span className="online-count">
                  {t("{count} online", { count: online.length })}
                </span>
                {!!unreadMessages && (
                  <span className="online-unread" aria-hidden="true">
                    {formatUnreadCount(unreadMessages)}
                  </span>
                )}
              </summary>
              <OnlinePeopleMenu
                self={user!.id}
                people={displayOnline}
                groups={inbox.groups}
                unread={inbox.unread}
                unreadMessages={unreadMessages}
                resolvePerson={chatPeerIdentity}
                t={t}
                onInbox={openDirectInbox}
                onPeer={openDirectChat}
                onNewGroup={() => setGroupPicker("")}
              />
            </details>
            <button
              className="icon direct-inbox-button"
              aria-label={
                unreadMessages
                  ? t("{count} unread messages", {
                      count: unreadMessages,
                    })
                  : t("People chat")
              }
              title={t("People chat")}
              onClick={openDirectInbox}
            >
              <MessageCircle size={17} />
              {!!unreadMessages && (
                <span className="direct-unread">
                  {formatUnreadCount(unreadMessages)}
                </span>
              )}
            </button>
            {!meetingNotes && !(narrowLayout ? fileSidebarMobile : visiblePanels.rightOpen) && (
              <button
                className="icon"
                aria-label={t("Open file sidebar")}
                title={t("Open file sidebar")}
                onClick={() => {
                  setPreferredPanel("right");
                  if (narrowLayout) {
                    setFileSidebarMobile(true);
                    setSidebar(false);
                  } else setPanels((old) => ({ ...old, rightOpen: true }));
                }}
              >
                <PanelRightOpen size={18} />
              </button>
            )}
          </div>}
        </header>
        {chat && <NativeHistoryNotice chat={chat} t={t} onImport={canImportNativeChat(chat, agents.find(agent => agent.backend === chat.backend)) && canCreate && projects.some(p => p.id === project) ? () => void importNativeChat(chat) : undefined} importing={posting} />}
        {user && chat?.id === chatID && canReadDSHSubagents(chat) && <DSHSubagentsPanel
          key={JSON.stringify([user.id, serverSelection, desktopSelection, chat.id, chat.project_id, chat.native_history?.source_id, chat.native_session_id])}
          chat={chat} writable={composerWritable && chat.can_control === true && !remote.target} t={t} />}
        {supportsAgentConfig(backend) && activeLibrarySource.error && <div role="alert" className="native-history-notice">{useDSHCommandCatalog ? t("Could not load agent commands. Please retry.") : activeLibrarySource.error === "Invalid Agent Library catalog" || activeLibrarySource.error === "DeepSeek Harness Library resources are unavailable" || activeLibrarySource.error === "Could not load agent settings" ? t(activeLibrarySource.error) : activeLibrarySource.error}<button onClick={activeLibrarySource.retry}>{t("Retry")}</button></div>}
        {serverStart ? (
          <DesktopServerWelcome t={t} name={desktopServerName} state={desktopConnectionState} onConnect={connectServer} />
        ) : <>
        {!!chat?.artifacts?.length && (
          <nav className="chat-artifacts" aria-label={t("Pull requests")}>
            {chat.artifacts.map((artifact) => (
              <a
                key={artifact.url}
                href={artifact.url}
                target="_blank"
                rel="noopener noreferrer"
              >
                {t("Pull request")} #{artifact.url.split("/").pop()}
              </a>
            ))}
          </nav>
        )}
        {(!connected || !navigator.onLine) && chat && (
          <div className="connection">
            <WifiOff size={14} />
            {t("Connection lost. Reconnecting; submitted tasks keep running.")}
          </div>
        )}
        {update && (
          <div className="connection">
            {t("An update is ready.")}
            <button onClick={applyUpdate}>{t("Reload")}</button>
          </div>
        )}
        <div
          className="history"
          ref={history}
          onScroll={() => {
            const e = history.current;
            if (e && !preservingTypographyScroll(e)) {
              follow.current =
                e.scrollHeight - e.scrollTop - e.clientHeight < 90;
              setShowLatest(!follow.current);
            }
          }}
        >
          <div className="history-inner" ref={content}>
            {chat?.history?.error && (
              <p role="status" className="history-error">
                {t("Native session history is unavailable")}
              </p>
            )}
            {chat?.history?.has_more && !historyLoadError && (
              <p role="status" className="history-error">
                {t("Loading earlier messages…")}
              </p>
            )}
            {historyLoadError && (
              <button
                className="quiet history-older"
                onClick={() => setHistoryLoadError(false)}
              >
                {t("Retry loading earlier messages")}
              </button>
            )}
            {chat?.agent_state?.pending_approval && user && canEditChat(chat, user.id) && <ApprovalCard
              key={chat.agent_state.pending_approval.id} request={chat.agent_state.pending_approval}
              chatID={chat.id} turnID="" t={t} onError={fail} />}
            {chatLoading ? (
              <p role="status" className="history-error">{t("Loading conversation…")}</p>
            ) : !chat?.turns.length ? (
              <section className="welcome">
                <img className="welcome-mark" src={appURL("/logo.png")} alt="Spool" />
                <span className="eyebrow">
                  {t("A little space for big ideas")}
                </span>
                <h1>
                  {projects.length
                    ? t("What shall we build today?")
                    : t("Prepare a project first.")}
                </h1>
                <p>
                  {projects.length
                    ? t("Describe your idea. Your agent takes it from here.")
                    : t(
                        "Ask your desktop administrator to create a project and grant you access.",
                      )}
                </p>
                <div className="welcome-notes">
                  <span>
                    <Folder size={14} />
                    {projects.find((p) => p.id === project)?.name ||
                      t("Waiting for project access")}
                  </span>
                  <span>
                    <Command size={13} />
                    {t("Run locally. Pick up anytime.")}
                  </span>
                </div>
              </section>
            ) : (
              chat.turns.map((turn) => {
                const parts = chat.transcript.parts.slice(
                  turn.part_start,
                  turn.part_end,
                );
                const inputEnd = turnExchanges(parts)[0].inputEnd;
                const response = parts.slice(inputEnd);
                const renderInput = (
                  input: TranscriptPart[],
                  initial = false,
                ) => {
                  const operator = turnOperator(chat, turn, displayUser, resolveProfile, input);
                  const start = parts.indexOf(input[0]);
                  const first = initial || start === 0;
                  const recoverySource = first && workRecoverySource(turn, t);
                  if (recoverySource) return <section className="command-notice" aria-label={recoverySource} role="note"><strong>{recoverySource}</strong><p>{t("work.autoRecovery.actorHint")}</p></section>;
                  const userText = input
                    .filter(
                      (part) => part.role === "user" && part.kind === "text",
                    )
                    .map((part) => part.text)
                    .join("\n");

                  const userVoice = input.find(
                    (part) => part.role === "user" && part.voice,
                  )?.voice;
                  const nativeFiles = exchangeFiles(
                    input,
                    turn.id,
                    chat.id,
                    start,
                  );
                  const turnFiles =
                    first && turn.attachments?.length
                      ? turn.attachments
                      : nativeFiles;
                  return userVoice || hasUserMessage(userText, turnFiles) ? (
                    <div className="user-row">
                      <div className="user-message">
                        {!!turnFiles.length && (
                          <AttachmentCards
                            files={turnFiles}
                            chatID={chat.id}
                            t={t}
                            onPreview={(file, url) => setPreview({ file, url, chatID: chat.id })}
                          />
                        )}
                        {userVoice ? (
                          <VoiceMessageBubble
                            voice={userVoice}
                            text={userText}
                            t={t}
                            transcribing={
                              userVoice.id.startsWith("pending-voice-") &&
                              !userText.trim()
                            }
                          />
                        ) : (
                          userText && <UserMessage text={userText} t={t} />
                        )}
                        <MessageFooter
                          role="user"
                          leading={visibleDeliveries.filter(value => input.some(part => part.client_message_id === value.id)).map(value => (
                            <DeliveryStatus key={value.id} status={value.status} t={t} onEdit={() => editLocalDelivery(value)} />
                          ))}
                          text={userText}
                          timestamp={
                            input.find((part) => part.timestamp)?.timestamp ||
                            turn.started_at
                          }
                          author={operator ? userName(operator) : undefined}
                          locale={locale}
                          t={t}
                        />
                      </div>
                      <TurnOperatorAvatar person={operator} />
                    </div>
                  ) : null;
                };
                return (
                  <article className="turn" data-anchor-id={turn.render_key || turn.id} data-turn-id={turn.id} data-turn-status={turn.status} key={turn.render_key || turn.id}>
                    {renderInput(parts.slice(0, inputEnd), true)}
                    <TurnResponse
                      parts={response}
                      backend={turn.backend}
                      t={t}
                      running={turn.status === "running"}
                      timestamp={turn.finished_at}
                      renderUser={renderInput}
                      locale={locale}
                      intelligentUI={
                        user &&
                        !chat.automation_chat &&
                        !chat.project_plugin &&
                        (!chat.origin_kind ||
                          chat.origin_kind === "user" ||
                          chat.origin_kind === "local") &&
                        (turn.status === "completed" ||
                          turn.status === "running")
                          ? {
                              scopeId: intelligentUIChatScope(
                                intelligentUIServer,
                                user.id,
                                chat.id,
                                turn,
                                parts,
                              ),
                              allowEOFClose: turn.status === "completed",
                              streaming: turn.status === "running",
                              sourceKind: "ai",
                            }
                          : undefined
                      }
                      onFork={turnForkMode(chat, turn) && user && canCreate && canEditChat(chat, user.id)
                        ? () => void forkFromTurn(chat, turn) : undefined}
                      forkMode={turnForkMode(chat, turn)}
                      forkDisabled={posting || delivering || hasRunningTurn(chat) || chat.status === "running" || !!chat.queued_messages?.length || chatHasPendingApproval(chat)}
                      actions={
                        <TurnActions
                          chat={chat}
                          turn={turn}
                          locale={locale}
                          t={t}
                          resolve={resolveProfile}
                        />
                      }
                      summary={<TurnWorkSummary
                        turn={turn}
                        configOptions={chat.agent_state?.config_options?.length ? chat.agent_state.config_options : agentConfig.options}
                        t={t}
                        answered={response
                          .slice(response.map((part) => part.role).lastIndexOf("user") + 1)
                          .some((part) =>
                            part.phase === "final_answer" &&
                            part.role === "assistant" &&
                            part.kind === "text" &&
                            !!part.text.trim(),
                          )}
                      />}
                    />
                    {turn.pending_approval && (
                      <ApprovalCard
                        key={turn.pending_approval.id}
                        request={turn.pending_approval}
                        chatID={chat.id}
                        turnID={turn.id}
                        t={t}
                        onError={fail}
                      />
                    )}
                    <TurnError turn={turn} t={t} />
                    {turn.approval_waiting ? (
                      <p className="approval-waiting" role="status">{t("Waiting for the person who started this turn")}</p>
                    ) : turn.status === "running" && <ChatStatusIndicator t={t} />}
                    {visibleDeliveries.filter(value => value.delivery === "steer" &&
                      !deliveryReceipt(chat, value.id).present &&
                      (value.turnID === turn.id || (!chat.turns.some(item => item.id === value.turnID) && turn === chat.turns.at(-1)))
                    ).map(value => <div className="user-row local-delivery" key={value.id}>
                      <div className="user-message">
                        {!!value.files.length && <AttachmentCards files={value.files} chatID={chat.id} t={t} onPreview={(file, url) => setPreview({ file, url, chatID: chat.id })} />}
                        {value.voice ? (
                          <VoiceMessageBubble voice={value.voice} text={value.message} t={t} transcribing={value.status === "sending" && !value.message.trim()} />
                        ) : (
                          !!value.message.trim() && <UserMessage text={value.message} t={t} />
                        )}
                        <MessageFooter role="user" text={value.message} author={displayUser ? userName(displayUser) : undefined} timestamp={value.createdAt} locale={locale} t={t}
                          leading={<DeliveryStatus status={value.status} t={t} onEdit={() => editLocalDelivery(value)} />} />
                      </div>
                      <TurnOperatorAvatar person={displayUser || undefined} />
                    </div>)}
                  </article>
                );
              })
            )}
          </div>
        </div>
        <footer className="composer-wrap">
          {showLatest && (
            <button
              className="scroll-latest"
              onClick={latest}
              aria-label={t("Scroll to latest")}
            >
              <ArrowDown size={18} />
            </button>
          )}
          {error && (
            <ErrorNotice message={error} t={t} onDismiss={() => setError("")} />
          )}
          {composerWritable && failedSends.map(failed => failed.voice ? (
            <div className="voice-retry-draft" key={failed.id}>
              <VoiceMessageBubble voice={voicePreview(failed.id, failed.voice)} text={failed.text} t={t} />
              {!!failed.files.length && <span>{t("Attachments")}: {failed.files.map(file => file.name).join(", ")}</span>}
              <div className="error dismissible-error">
                <span role="alert">{failed.error || t("Send failed")}</span>
                <button type="button" disabled={!voiceAvailable || preparingFiles || delivering || posting || voiceRecording.recording || voiceRecording.starting}
                  onClick={() => void sendVoice(failed.voice!, failed)}>{t("Retry")}</button>
                <button type="button" className="icon" aria-label={t("Dismiss")} title={t("Dismiss")}
                  onClick={() => dismissFailedSend(failed)}><X size={15} /></button>
              </div>
            </div>
          ) : (
            <div className="error dismissible-error" role="alert" key={failed.id}>
              <span>{failed.error || t("Send failed")}</span>
              <button type="button" disabled={hasComposerContent({ text: draft, files })} onClick={() => {
                const current = composerDrafts.current.get(draftKey);
                if (!current || hasComposerContent(current)) return;
                updateComposerDraft(draftKey, { text: failed.text, files: failed.files, kanbanThreads: failed.kanbanThreads, contextThreads: failed.contextThreads, libraryMCPSelection: Object.hasOwn(current, "libraryMCPSelection") ? current.libraryMCPSelection : failed.libraryMCPSelection, agentConfigSelection: current.agentConfigSelection || failed.agentConfigSelection, failed: current.failed.filter(item => item !== failed) });
                requestAnimationFrame(() => document.getElementById("chat-message")?.focus());
              }}>{t("Edit message")}</button>
              <button type="button" className="icon" aria-label={t("Dismiss")} title={t("Dismiss")}
                onClick={() => dismissFailedSend(failed)}><X size={15} /></button>
            </div>
          ))}
          {composerWritable && selectedAvailable && !activeTurn && !remote.target && (
            <PermissionStatus
              value={permissions}
              t={t}
              onChoose={() => {
                setPermissionOpen(true);
                setPicker(false);
              }}
            />
          )}
          {commandOperation && <CommandNotice text={`${commandOperation.command}\n${t(dshOperationStatus(commandOperation))}`} />}
          {compactPending?.unknown && <div role="status" className="native-history-notice">
            {t("Native command may have started. Reload this chat to check before trying again.")}
            <button type="button" onClick={() => void reloadCommandChat(undefined, true).catch(fail)}>{t("Reload")}</button>
          </div>}
          {compactHistoryError?.key === dshPrepareKey && compactHistoryError.results === compactResultKey &&
            <div role="status" className="native-history-notice">
              {t("Native history could not be confirmed. Reload this chat to check its native history.")}
              <button type="button" onClick={() => void reloadCommandChat().catch(fail)}>{t("Reload")}</button>
            </div>}
          <CommandResults results={chat?.id === chatID ? chat.backend === "deepseek-harness"
            ? dshResultNotices(chat.command_results, t) : chat.command_results : undefined} />
          {commandNotice?.chatID === chatID &&
            commandNotice.project === project && (
              <CommandNotice text={commandNotice.text} dismiss={{ label: t("Dismiss"), onClick: () => setCommandNotice(null) }} />
            )}
          {composerWritable && !!queuedMessages.length && (
            <QueuedMessages
              key={draftKey}
              messages={queuedMessages}
              running={!!activeTurn}
              canSteer={agentControl(backend, chat?.agent_state, "steering")}
              busy={delivering}
              t={t}
              onSteer={(id) => void queueAction(id, "steer")}
              onDelete={(id) => void queueAction(id, "delete")}
              onEdit={(id) => void editQueuedMessage(id)}
              onEditVoice={editQueuedVoice}
              project={chat?.project_id}
              loadVoiceDraft={(id, signal) => api("/chats/" + chat?.id + "/queue", { id, action: "voice_draft" }, signal)}
              readBoard={api}
              onMove={(id, beforeID) => void queueAction(id, "move", beforeID)}
            />
          )}
          <ChatComposer
            ref={attachmentDrop.ref}
            className={attachmentDrop.active ? "composer-dragging" : ""}
            {...attachmentDrop.events}
            onKeyDown={(e) => {
              if (e.key === "Escape" && chatLibrary.open) {
                e.preventDefault();
                e.stopPropagation();
                closeMCPMenu();
                return;
              }
              if (e.key !== "Escape" || (!voiceRecording.recording && !voiceRecording.starting && !recordedVoice)) return;
              e.preventDefault();
              e.stopPropagation();
              if (recordedVoice) discardRecordedVoice();
              else voiceRecording.cancel();
            }}
            onSubmit={(e) => {
              e.preventDefault();
              submitDraft();
            }}
          >
            {attachmentDrop.active && (
              <div className="composer-drop-hint" role="status">
                <Plus size={22} />
                <span>{t("Drop files or images here")}</span>
              </div>
            )}
            {!recordedVoice && remote.open && <RemoteTargetMenu remote={remote} t={t} />}
            <ThreadReferenceHeader items={[...conversationThreads, ...draftReferenceThreads]} associated={conversationThreadIDs} onRemove={item => removeDraftThread(item.id)} t={t}/>
            {!recordedVoice && itemMenuOpen && <ThreadMentionMenu mention={mentions} onSelect={selectThread} t={t}/>}
            {(!recordedVoice || chatLibrary.open) && commandOpen && (
              <SlashCommandMenu
                t={t}
                commands={suggestions || []}
                nativeControls={backend === "deepseek-harness"}
                preparation={activeCommandRetry ? { pending: backend === "deepseek-harness" ? dshPreparing : acpPreparing,
                  disabled: compactBusy || posting || agentConfig.saving || agentConfig.selectionPending && !acpRetryConfig || agentConfig.staleDraft || !!agentConfig.invalidDraftIDs.length,
                  onPrepare: retryActiveCommands } : undefined}
                message={chatLibrary.open ? undefined : backend === "deepseek-harness" ? (!dshNativeMenu ? undefined : commandOperation ? t(dshOperationStatus(commandOperation)) : compactPending ?
                  t("Native command may have started. Reload this chat to check before trying again.") : dshPreparing || dshNeedsPreparation && !dshPreparationRetry || dshCommands.loading ? t("Loading agent commands…") :
                  dshCommands.error || dshPreparationRetry ? t("Could not load agent commands. Please retry.") :
                  dshCapabilities?.commands !== true && dshCapabilities?.native_skills !== true ? t("This server does not provide an agent command catalog. Update Spool on the server.") :
                  !chat?.native_history?.source_id ? t("Prepare this chat's Agent before using native commands.") :
                  dshCommands.catalog && !nativeDSHCommands.length ? t("No matching agent commands") : undefined)
                  : isACP(backend) && acpCommandsSupported && acpNativeMenu ? (acpPreparing || (acpNeedsPreparation && !acpPreparationRetry) || agentLibrary.loading ? t("Loading agent commands…") :
                  agentLibrary.error || acpPreparationRetry ? t("Could not load agent commands. Please retry.") :
                  !chatID ? t("Prepare this chat's Agent before using native commands.") : undefined) : undefined}
                activeIndex={commandIndex}
                onActiveIndex={(index) =>
                  setCommandSelection({ key: commandSelectionKey, index })
                }
                onSelect={selectCommand}
                wiki={!chatLibrary.open && wikiSubmenu(draft)}
                mcps={chatLibrary.open ? { items: chatLibrary.items, selected: chatLibrary.ids, defaults: chatLibrary.catalog?.default_mcp_ids || [], pending: chatLibrary.pending, onRestore: () => void chatLibrary.restore(), onDone: () => closeMCPMenu() } : undefined}
                onBack={() => chatLibrary.open ? closeMCPMenu(true) : setDraft("/")}
              />
            )}
            {!remote.target && chatLibrary.visible && composerWritable && (
              <div className="composer-library-mcps" role="group" aria-label={t("MCPs")}>
                <button type="button" aria-label={t("Select MCPs for this chat")} title={t("{count} MCPs selected", { count: String(chatLibrary.ids.length) })} disabled={chatLibrary.pending || (posting && !chatID)} onClick={() => openMCPMenu()}><MCP size={14} aria-hidden="true" focusable="false" />{t("MCPs")} · {chatLibrary.ids.length}</button>
                {chatLibrary.items.filter(item => chatLibrary.ids.includes(item.id)).map(item => (
                  <span key={item.id} className="composer-library-mcp">
                    <span>{item.name || item.id}{!item.enabled && ` · ${t("Unavailable")}`}</span>
                    <button type="button" aria-label={t("Remove {name}", { name: item.name || item.id })} disabled={chatLibrary.pending || (posting && !chatID)} onClick={() => void chatLibrary.toggle(item.id, false)}><X size={12} aria-hidden="true" /></button>
                  </span>
                ))}
              </div>
            )}
            {chatLibrary.error && <div className="error" role="alert">{chatLibrary.error}</div>}
            <RemoteTargetChip remote={remote} t={t} />
            <RemoteCalls remote={remote} t={t} readOnly={!composerWritable || chat?.can_control !== true} onError={fail} onContext={useRemoteContext} onOpenChat={openChat} />
            {chatID && chat?.id === chatID && user && !user.source_server_id && <WorkAcceptanceControl key={remote.contextKey} remote={remote} t={t} readOnly={!composerWritable || chat.can_control !== true} onError={fail} onContext={useRemoteContext} onOpenChat={openChat} />}
            {!!files.length && (
              <div className="composer-attachments">
                <AttachmentCards
                  files={files}
                  t={t}
                  onPreview={(file, url) => setPreview({ file, url })}
                  onRemove={(id) =>
                    setFiles((old) => old.filter((file) => file.id !== id))
                  }
                />
              </div>
            )}
            {(voiceMode || recordedVoice) && (
              <ComposerVoiceInput capture={voiceCapture} disabled={!voiceSendReady} t={t}>
                {recordedVoice ? (
                  <div className="composer-recorded-voice" role="group" aria-label={t("Recorded voice message")}>
                    <button type="button" className="icon" aria-label={t("Cancel voice recording")}
                      title={t("Cancel voice recording")} onClick={discardRecordedVoice}><X size={18} /></button>
                    <VoiceMessageBubble voice={voicePreview("composer", recordedVoice)} text="" t={t} />
                  </div>
                ) : voiceCapture?.active && (
                  <ComposerVoiceBar
                    elapsedMs={voiceRecording.elapsedMs}
                    maxDurationMs={voiceRecording.maxDurationMs}
                    levels={voiceRecording.levels}
                    onCancel={voiceRecording.cancel}
                    t={t}
                  />
                )}
              </ComposerVoiceInput>
            )}
            {!voiceMode && (
            <ChatComposerInput
              id="chat-message"
              aria-label={t("Message")}
              aria-haspopup="listbox"
              aria-controls={recordedVoice ? undefined : itemMenuOpen ? "kanban-thread-menu" : remote.open ? "remote-target-menu" : commandOpen ? "slash-command-menu" : undefined}
              aria-expanded={!recordedVoice && (itemMenuOpen || remote.open || commandOpen)}
              aria-activedescendant={
                recordedVoice ? undefined : itemMenuOpen && mentions.items.length ? `kanban-thread-${mentions.index}` : remote.open && remote.rows.length ? `remote-target-${remote.index}` : commandOpen && commandOptionCount > 0
                  ? `slash-command-${commandIndex}`
                  : undefined
              }
              placeholder={
                !composerWritable && project
                  ? t("Read-only")
                  : project
                    ? t("Message {agent}", {
                        agent: agentName(remote.target ? remote.selection.backend : backend),
                      })
                    : t("Waiting for project access")
              }
              value={draft}
              disabled={!composerWritable || editingQueue || remote.busy}
              onPaste={(event) => pasteAttachments(event, addFiles, mediaAvailable)}
              onChange={(e) => {
                composerHistory.reset();
                if (chatLibrary.open && (!chatLibrary.slash || !/^\/[^\s/]*$/.test(e.target.value))) chatLibrary.close();
                if (!draft.startsWith("/") && e.target.value.startsWith("/")) permissions.retry();
                setDraft(e.target.value);
                setItemCaret(e.target.selectionStart);
                setCommandDismissed(false);
              }}
              onSelect={e=>setItemCaret(e.currentTarget.selectionStart)}
              onFocus={() => setCommandFocused(true)}
              onBlur={(event) => {
                if (
                  !(event.relatedTarget instanceof Element) ||
                  !event.relatedTarget.closest(".slash-command-menu")
                ) {
                  setCommandFocused(false);
                  if (chatLibrary.open) closeMCPMenu(false, false);
                }
              }}
              onKeyDown={(e) => {
                if (recordedVoice) return;
                if (itemMenuOpen) {
                  if (["ArrowDown", "ArrowUp"].includes(e.key)) {
                    e.preventDefault();
                    const count = mentions.items.length;
                    if (count) mentions.selectIndex((mentions.index + (e.key === "ArrowDown" ? 1 : count - 1)) % count);
                    return;
                  }
                  if ((e.key === "Enter" || e.key === "Tab") && mentions.items.length && !e.metaKey && !e.ctrlKey && !e.altKey && !e.shiftKey) {
                    e.preventDefault();
                    selectThread();
                    return;
                  }
                  if (e.key === "Escape") {
                    e.preventDefault();
                    mentions.dismiss();
                    return;
                  }
                }
                if (remote.onKeyDown(e)) return;
                if (
                  commandOpen &&
                  commandOptionCount > 0 &&
                  (e.key === "Tab" ||
                    (e.key === "ArrowRight" && ["wiki", "mcps"].includes(suggestions[commandIndex]?.name || "")) ||
                    (e.key === "Enter" &&
                      !e.metaKey &&
                      !e.ctrlKey &&
                      !e.altKey &&
                      !e.shiftKey))
                ) {
                  e.preventDefault();
                  selectCommand();
                  return;
                }
                if (
                  commandOpen &&
                  (e.key === "ArrowDown" || e.key === "ArrowUp")
                ) {
                  e.preventDefault();
                  const count = commandOptionCount;
                  if (count)
                    setCommandSelection({
                      key: commandSelectionKey,
                      index:
                        (commandIndex +
                          (e.key === "ArrowDown" ? 1 : count - 1)) %
                        count,
                    });
                  return;
                }
                if (commandOpen && e.key === "ArrowLeft" && (wikiSubmenu(draft) || chatLibrary.open)) {
                  e.preventDefault();
                  if (chatLibrary.open) closeMCPMenu(true);
                  else setDraft("/");
                  return;
                }
                if (commandOpen && e.key === "Escape") {
                  e.preventDefault();
                  if (chatLibrary.open) closeMCPMenu();
                  else setCommandDismissed(true);
                  return;
                }
                if (!remote.target && composerHistory.onKeyDown(e)) {
                  setCommandDismissed(true);
                  return;
                }
              }}
              onSubmitAction={(steer) => {
                if (steer && !recordedVoice && !draft.trim() && !files.length) {
                  const next = chat?.queued_messages?.find((message) => !message.send_error && !message.delivery_status && (!activeTurn || agentControl(backend, chat?.agent_state, "steering") && canSteerMessage(message.message)));
                  if (next && composerWritable && !preparingFiles)
                    void queueAction(next.id, "steer");
                } else submitDraft(steer);
              }}
              maxLength={131072}
            />
            )}
            {draftGoal && !recordedVoice && !voiceMode && !remote.target && (
              <div className="goal-command-hint">
                {t("/goal <condition> · /goal to view · /goal clear to remove")}
              </div>
            )}
            <ChatComposerControls
              tools={<>
                {voiceAvailable && (
                  <ComposerInputModeButton voice={voiceMode} onClick={toggleVoiceMode} t={t} />
                )}
                <ComposerAttachmentTools
                  enabled={composerWritable && !posting && !preparingFiles && !remote.target && mediaAvailable}
                  context={JSON.stringify([user?.id, project, chatID, draftVersion])}
                  onFiles={addFiles}
                  onError={message => setError(t(message as MessageKey))}
                  onComplete={() => document.getElementById("chat-message")?.focus({ preventScroll: true })}
                  t={t}
                />
                {project && (!remote.target || remote.selection.backend === "deepseek-harness") && (
                  <PermissionPicker
                    backend={remote.target ? remote.selection.backend : backend}
                    value={permissions}
                    agentConfig={remote.target ? remote.config : supportsAgentConfig(backend) ? { ...agentConfig, saving: agentConfig.saving || dshPreparing || acpPreparing } : undefined}
                    onConfigError={fail}
                    t={t}
                    disabled={
                      !composerWritable || (!remote.target && chat?.status === "running") || posting || (remote.target ? remote.busy : dshPreparing || acpPreparing)
                    }
                    open={permissionOpen}
                    onOpen={(open) => {
                      setPermissionOpen(open);
                      if (open) setPicker(false);
                    }}
                  />
                )}
              </>}
              actions={<>
                {project && (
                  <ComposerModelPicker
                    open={picker}
                    onOpen={(open) => { setPicker(open); if (open) setPermissionOpen(false); }}
                    disabled={!composerWritable || (!remote.target && chat?.status === "running") || posting}
                        agents={
                          remote.target ? remote.agents.filter(item => !remote.target?.conversation || item.backend === remote.selection.backend) : canCreate || !chat
                            ? agents
                            : agents.filter(
                                (agent) => agent.backend === chat.backend,
                              )
                        }
                        selection={composerSelection}
                        agentConfig={remote.target ? remote.config : supportsAgentConfig(backend) ? { ...agentConfig, saving: agentConfig.saving || dshPreparing || acpPreparing } : undefined}
                        agentConfigPreview={remote.target ? !remote.target.conversation ? remote.configPreview : undefined : canCreate && !chatID && composerWritable ? agentConfig.preview : undefined}
                        onConfigError={fail}
                        memory={remote.target ? remoteModelSelectionMemory : modelSelectionMemory}
                        currentBackend={
                          remote.target ? remote.target.conversation ? remote.selection.backend : undefined : chat?.backend
                        }
                        t={t}
                        onChange={(next) => {
                          if (remote.target) { remote.setSelection(next); return; }
                          if (!composerWritable || chatID && (!chat || !compatibleChatBackend(chat.backend, next.backend)) ||
                            !canCreate && chat && next.backend !== chat.backend) return;
                          setBackend(next.backend);
                          setCommandDismissed(false);
                          setPermissionOpen(false);
                          setModel(next.model);
                          setEffort(next.effort);
                        }}
                  />
                )}
                <ComposerSendButton
                  active={showStop}
                  stopping={showStop && (stopping || compactStopping)}
                  recordedVoice={!commandOperation && voiceAction && !!recordedVoice}
                  voiceCapture={commandOperation ? undefined : voiceCapture}
                  t={t}
                  onStop={() => void stop()}
                  disabled={dshPreparing || acpPreparing || !showStop && compactBusy || (
                    showStop ? !composerStoppable || stopping || compactStopping :
                    voiceAction ? !voiceSendReady && !voiceRecording.recording && !voiceRecording.starting :
                    !composerWritable || (remote.target
                      ? !remote.ready || !draft.trim() || !!files.length || posting || remote.busy || preparingFiles
                      : activeTurn
                        ? preparingFiles || delivering
                        : !selectedAvailable || !hasDraft || !permissions.ready || preparingFiles || posting || agentConfig.selectionPending)
                  )}
                />
              </>}
            />
          </ChatComposer>
        </footer>
        </>}
      </main>
      {user && inbox.active && (
        <DirectMessagePanel
          user={user!.id}
          self={displayUser!}
          peer={chatPeerIdentity(inbox.active)}
          people={peopleConversationIDs(
            inbox,
            user!.id,
            online.map((person) => person.id),
          ).map(chatPeerIdentity)}
          groups={inbox.groups}
          resolvePerson={chatPeerIdentity}
          presence={Object.fromEntries(
            online.map((person) => [person.id, person.state]),
          )}
          unread={inbox.unread}
          messages={inbox.messages.filter(
            (message) => messagePeer(message, user!.id) === inbox.active,
          )}
          connected={messagingConnected}
          status={online.find((person) => person.id === inbox.active)?.state}
          onlineCount={online.length}
          group={inbox.groups.find((group) => group.id === inbox.active)}
          draft={inbox.drafts[inbox.active]?.text || ""}
          sending={!!inbox.sending[inbox.active]}
          locale={locale}
          t={t}
          onSend={sendDirectMessage}
          onDraftChange={(text) => directInbox.draft(inbox.active, text)}
          onPeer={openDirectChat}
          onClose={directInbox.close}
          onInvite={() => setGroupPicker(inbox.active)}
          onNewGroup={() => setGroupPicker("")}
          windowBounds={chatWindowBounds.current}
          onWindowBoundsChange={rememberChatWindowBounds}
        />
      )}
      {user && groupPicker !== null && (
        <PeopleGroupPicker
          key={`people-picker-${groupPicker}`}
          group={inbox.groups.find((group) => group.id === groupPicker)}
          people={displayOnline.filter(
            (person) =>
              person.id !== user!.id &&
              !inbox.groups
                .find((group) => group.id === groupPicker)
                ?.members.includes(person.id),
          )}
          t={t}
          onSubmit={changePeopleGroup}
          onClose={() => setGroupPicker(null)}
          onDone={(group) => {
            setGroupPicker(null);
            openDirectChat(group.id);
          }}
        />
      )}
      {user && !meetingNotes && intelligentUIRuntimeOwner === intelligentUIRuntimeIdentity && <FileSidebar
        serverIdentity={intelligentUIServer}
        accountID={user.id}
        locale={locale}
        project={fileProject}
        chatID={fileChatID}
        readOnly={fileWorkspaceReadOnly}
        workspace={sessionWorkspace.workspace}
        workspaces={sessionWorkspace.workspaces}
        onSelectWorkspace={sessionWorkspace.select}
        workspaceError={sessionWorkspace.error}
        onRefreshWorkspace={sessionWorkspace.reload}
        active={narrowLayout ? fileSidebarMobile : visiblePanels.rightOpen}
        mobileOpen={narrowLayout && fileSidebarMobile}
        width={visiblePanels.rightWidth}
        maxWidth={rightPanelMaxWidth(visiblePanels, viewportWidth, historyScrollbarWidth)}
        selection={fileSelection?.scope === fileScope ? fileSelection : null}
        webNavigation={webNavigation}
        t={t}
        theme={theme}
        onOpen={openLocalFile}
        onClear={() => setFileSelection(null)}
        onClose={() => {
          setFileSidebarMobile(false);
          setRightResizeAnchor(undefined);
          if (!narrowLayout) setPanels((old) => ({ ...old, rightOpen: false }));
        }}
        onResize={(width) => {
          setPreferredPanel("right");
          // Hold the opposite track in place in this viewport without saving
          // or broadcasting a left width the user did not set.
          if (visiblePanels.leftOpen) setRightResizeAnchor({
            viewportWidth,
            savedLeftWidth: panels.leftWidth,
            leftWidth: visiblePanels.leftWidth,
          });
          setPanels((old) => ({ ...old, rightWidth: width }));
        }}
      />}
      {appearance}
      {user && <ADBPairingInvitations key={user.id} invitations={adbPairings} t={t} />}
      {user && avatarOpen && (
        <AvatarDialog
          user={displayUser!}
          t={t}
          onSave={updateAvatar}
          onClose={() => setAvatarOpen(false)}
        />
      )}
      {preview && (
        <ImagePreview
          file={preview.file}
          url={preview.url}
          chatID={preview.chatID}
          t={t}
          onClose={() => setPreview(null)}
        />
      )}
    </div>
  );
  return (
    <WebPanelNavigationContext.Provider value={meetingNotes ? undefined : openWebLink}>
      <LocalFileContext.Provider value={localFileContext}>
        {intelligentUIRuntimeOwner === intelligentUIRuntimeIdentity ? workspace : null}
      </LocalFileContext.Provider>
    </WebPanelNavigationContext.Provider>
  );
}
function makeInputTranscriptParts(
  message: string,
  attachments: Attachment[],
  voice?: VoiceMessage,
): TranscriptPart[] {
  const parts: TranscriptPart[] = [];
  if (message.trim() || voice) {
    parts.push({
      role: "user",
      kind: "text",
      text: message.trim(),
      ...(voice ? { voice } : {}),
    });
  }
  for (const attachment of attachments) {
    const image = attachment.media_type.startsWith("image/");
    parts.push({
      role: "user",
      kind: image ? "image" : "context",
      name: attachment.name,
      text: image ? "[image]" : attachment.name,
    });
  }
  return parts;
}
interface BeforeInstallPromptEvent extends Event {
  prompt: () => Promise<void>;
}
createRoot(document.getElementById("root")!).render(
  <>
    <DesktopWindowChrome />
    <ApplicationBoundary>
      <App />
    </ApplicationBoundary>
  </>,
);
