package com.cloudgeek.spool.android;

import android.annotation.SuppressLint;
import android.app.Activity;
import android.content.ActivityNotFoundException;
import android.content.ClipData;
import android.content.Intent;
import android.content.res.Configuration;
import android.database.Cursor;
import android.net.ConnectivityManager;
import android.net.LinkProperties;
import android.net.Network;
import android.net.Uri;
import android.os.Build;
import android.os.Bundle;
import android.os.Handler;
import android.os.Looper;
import android.provider.OpenableColumns;
import android.text.InputType;
import android.text.Editable;
import android.text.SpannableString;
import android.text.Spanned;
import android.text.TextWatcher;
import android.text.TextUtils;
import android.text.method.LinkMovementMethod;
import android.text.style.ForegroundColorSpan;
import android.text.style.RelativeSizeSpan;
import android.text.style.StyleSpan;
import android.view.Gravity;
import android.view.View;
import android.widget.Button;
import android.widget.EditText;
import android.widget.FrameLayout;
import android.widget.ImageView;
import android.widget.LinearLayout;
import androidx.core.widget.NestedScrollView;
import android.widget.TextView;
import android.widget.Toast;

import go.Seq;

import org.json.JSONArray;
import org.json.JSONObject;
import org.json.JSONTokener;

import spoolnet.Client;
import spoolnet.EventStream;
import spoolnet.Spoolnet;

import java.io.ByteArrayOutputStream;
import java.io.File;
import java.io.IOException;
import java.io.InputStream;
import java.io.OutputStream;
import java.text.DateFormat;
import java.util.ArrayList;
import java.util.HashMap;
import java.util.Iterator;
import java.util.List;
import java.util.Locale;
import java.util.Map;
import java.util.UUID;
import java.util.concurrent.ExecutorService;
import java.util.concurrent.Executors;
import java.util.concurrent.atomic.AtomicReference;

/** Native workspace views; user-selected websites use a separate system WebView. */
public final class MainActivity extends Activity {
    private static final int PICK_FILES = 10;
    private static final int SAVE_FILE = 11;
    private static final int DRAFT_COUNT_LIMIT = 32, DRAFT_FILE_LIMIT = 48;
    private static final long DRAFT_BYTE_LIMIT = 48L * 1024 * 1024;
    private NativeAppUpdate appUpdates;
    private NativeUpdateView updateView;
    private final Handler main = new Handler(Looper.getMainLooper());
    private AdbDiscovery.Resolver adbResolver;
    private final ExecutorService io = Executors.newFixedThreadPool(3);
    private static final long PUSH_RETRY_MILLIS = 60_000, PUSH_REVALIDATE_MILLIS = 15 * 60_000;
    private final ExecutorService pushWorker = NativePush.requests;
    private record PushLogin(String server, String account, String origin, String identity, Client client, String csrf) {}
    private final NativePush.Tokens pushTokens = NativePush.tokens;
    private record PushSubscription(PushLogin login, String route, String language) {}
    private static final class PushAttempt {
        final PushSubscription subscription;
        long retryAt = Long.MAX_VALUE;
        int status = R.string.push_pending;
        volatile boolean cancelled;
        PushAttempt(PushSubscription subscription) { this.subscription = subscription; }
    }
    private record PushRevocationAttempt(PushLogin login, long retryAt, java.util.concurrent.CompletableFuture<Void> done) {}
    private final Map<String, PushAttempt> pushAttempts = new HashMap<>();
    private final Map<String, PushRevocationAttempt> pushRevocationAttempts = new HashMap<>();
    private NativePush.Target pushReturn;
    private record PushChatLookup(NativePush.Target target, int connection, int login) {}
    private PushChatLookup pushChatLookup;
    private int pushNavigationEpoch = -1;
    private TextView pushSettingsEntryStatus;
    private View pushSettingsEntry;
    private NativePushSettings pushSettingsDialog;
    private Integer pushSettingsReturnScroll;
    private boolean pushPermissionPending, pushPermissionHadRationale;
    private final Runnable pushRefresh = this::syncPushSubscriptions;
    private final NativePush.Listener pushListener = (server, note) -> main.post(() -> acceptPush(server, note));
    private final ExecutorService workspaceWorker = Executors.newFixedThreadPool(3);
    private final ExecutorService workspaceSocketWorker = Executors.newFixedThreadPool(2);
    private final ExecutorService workspaceProbeWorker = Executors.newFixedThreadPool(3);
    private final ExecutorService streamCloser = Executors.newSingleThreadExecutor();
    private final ExecutorService payloadWorker = Executors.newSingleThreadExecutor();
    private java.util.concurrent.Executor workspaceDecode = payloadWorker;
    private final ExecutorService connectionWorker = Executors.newFixedThreadPool(3);
    private final ExecutorService httpsWorker = Executors.newSingleThreadExecutor();
    private final ExecutorService diagnostics = Executors.newSingleThreadExecutor();
    private final ExecutorService imageWorker = Executors.newFixedThreadPool(2);
    private final ExecutorService codeWorker = Executors.newSingleThreadExecutor();
    private final NativeSyntax syntax = new NativeSyntax(codeWorker, new NativeSyntaxEngine(path -> new java.io.InputStreamReader(
            getAssets().open("syntax/" + path), java.nio.charset.StandardCharsets.UTF_8)));
    private final NativeAvatars avatarImages = new NativeAvatars(imageWorker);
    private final NativeImages fileImages = new NativeImages(imageWorker, () -> {
        Client captured = this.client;
        return path -> loadBinary(captured, path);
    });
    private final ConnectionMonitor monitor =
            new ConnectionMonitor(
                    diagnostics,
                    new ConnectionMonitor.Dispatcher() {
                        public void post(Runnable r) {
                            main.post(r);
                        }

                        public void postDelayed(Runnable r, long delay) {
                            main.postDelayed(r, delay);
                        }

                        public void remove(Runnable r) {
                            main.removeCallbacks(r);
                        }
                    });
    private final ConnectionRecovery recovery = new ConnectionRecovery(httpsWorker, new ConnectionRecovery.Scheduler() {
        public void post(Runnable task) { main.post(task); }
        public void postDelayed(Runnable task, long millis) { main.postDelayed(task, millis); }
        public void remove(Runnable task) { main.removeCallbacks(task); }
        public long now() { return android.os.SystemClock.elapsedRealtime(); }
    });
    private boolean sessionCheckBusy;
    private int sessionCheckGeneration, sessionCheckAuth;
    private boolean connectionWanted;
    private int connectionStartAttempts;
    private final Runnable connectionRetry = this::retryConnectionStart;
    private volatile int generation;
    private volatile boolean destroyed;
    private volatile int authEpoch;
    private volatile int workspaceEpoch;
    private volatile int selectionEpoch;
    private int draftVersion;
    private boolean foreground, connected, connecting, settingsOpen, busy, workspaceReady, restoringSession;
    private boolean presenceStale;
    private String presenceScope = "";
    private final NativePerformanceProbe performanceProbe = new NativePerformanceProbe();
    private volatile Client client;
    private EventStream workspaceStream;
    private NativeWorkspaceEvents<EventStream> workspaceEvents;
    private NativeChatEvents<JSONObject> chatEvents;
    private ConnectivityManager connectivity;
    private ConnectivityManager.NetworkCallback networkCallback;
    private RelayDiscovery relayDiscovery;
    private String pairingOwner = "";
    private NativeDevicePairingDialog devicePairingDialog;
    private static final int SCAN_PAIRING = 49371;
    private NativeUi ui;
    private NativeTypographyPreferences typographyPreferences;
    private NativeTypographyPreferences.Subscription typographySubscription;
    private final NativeTypographyRuntime typographyRuntime = new NativeTypographyRuntime();
    private NativeAppearancePreferences appearancePreferences;
    private NativeAppearancePreferences.Subscription appearanceSubscription, themeLibrarySubscription;
    private NativeThemeLibrary themeLibrary;
    private final NativeAppearanceRuntime appearanceRuntime = new NativeAppearanceRuntime(typographyRuntime);
    private NativeAppearanceSystem appearanceSystem;
    private NativeChatPresentation chatPresentation;
    private NativeAppearanceSystem.Signals appearanceSignals = NativeAppearanceSystem.Signals.defaults();
    private FrameLayout root, drawer;
    private LinearLayout historyContent;
    private NativeKeyedViews transcriptViews;
    private NativeTranscriptViewport transcriptViewport;
    private NativeMarkwonHistory markwonHistory;
    private boolean useMarkwonHistory;
    private final NativeTurnPresentation.Cache turnPresentations = new NativeTurnPresentation.Cache();
    private final Map<String, NativeActivityList> virtualActivityRows = new HashMap<>();
    private final java.util.Set<String> activityRebinds = new java.util.HashSet<>();
    private NativeMarkwonHistory activityRenderOwner;
    private NativeComposerDock composerDock;
    private NativeSidebar sidebar;
    private NativeSidebar preparedSidebar;
    private boolean sidebarPreparationPending;
    private final Runnable sidebarPreparation = this::prepareSidebar;
    private NativeConnecting connectingView;
    private boolean sidebarPageDeferred;
    private NativeAttachmentCards fileBar;
    private NestedScrollView history;
    private EditText composer, serverInput, username, password;
    private NativeUi.IconButton send;
    private NativeUi.ChoiceButton modelButton, permissionButton;
    private NativeUi.Composer composerView;
    private NativeRemoteAgents remoteAgents;
    private NativeKanbanMentions kanbanMentions;
    private NativeQueuedMessages queuedView;
    private NativeCommandNotice commandResultsView;
    private final java.util.Set<String> uncertainCompactRequests = new java.util.HashSet<>();
    private final java.util.Set<String> pendingCompactRequests = new java.util.HashSet<>();
    private final java.util.Set<String> stoppingCommandOperations = new java.util.HashSet<>();
    private final Map<String, Double> pendingCompactHistorySnapshots = new HashMap<>();
    // A queue request answers only over the connection and sign-in it was made with. Once either
    // changes, its answer is dropped, so it must not go on counting as in flight.
    private boolean delivering, deliveringDraft, editingQueue;
    private int deliveryGeneration, deliveryAuth;
    private static final class Delivery {
        final String id, server, owner, chatID, turnID, message;
        final boolean steer;
        final long created = System.currentTimeMillis();
        final List<Attachment> files;
        List<JSONObject> kanbanThreads = List.of();
        final JSONObject voice;
        final File voiceFile;
        String status = "sending";
        Delivery(String server, String owner, String chatID, String turnID, String message, List<Attachment> files, boolean steer) {
            this(UUID.randomUUID().toString(), server, owner, chatID, turnID, message, files, steer, null, null);
        }
        Delivery(String id, String server, String owner, String chatID, String turnID, String message, List<Attachment> files, boolean steer, JSONObject voice, File voiceFile) {
            this.id = id; this.server = server; this.owner = owner;
            this.chatID = chatID; this.turnID = turnID; this.message = message; this.files = files; this.steer = steer;
            this.voice = voice; this.voiceFile = voiceFile;
        }
    }
    private final List<Delivery> localDeliveries = new ArrayList<>();
    private NativeUi.Header workspaceHeader;
    private NativeChatMenu chatMenu;
    private NativeDSHSubagents subagentsPanel;
    private String subagentsScope = "";
    private int subagentsViewVersion;
    private String chatMenuTarget = "";
    private String chatActionPending = "";
    private NativeAgentModelMenu modelMenu;
    private NativePopover modelPopover;
    private NativePermissionMenu permissionMenu;
    private NativeAgentConfigMenu agentConfigModelMenu, agentConfigPermissionMenu;
    private NativePopover agentConfigPermissionPopover;
    private String agentConfigPreviewBackend = "";
    private NativeAgentConfigMenu agentConfigPreviewMenu;
    private NativeAgentConfigController.ReadScope agentConfigPreviewMenuScope;
    private Client agentConfigPreviewOwner;
    private final NativeAgentConfigController agentConfig = newAgentConfigController(false);
    private final NativeAgentConfigController agentConfigPreview = newAgentConfigController(true);
    private DSHPreparation dshPreparation;
    private DSHPreparationScope dshPreparationFailure, dshPreparationAttempt;
    private boolean dshPreparationScheduled;
    private final Runnable retryDSHCommandsAction = this::retryDSHCommands;
    private boolean acpPreparationScheduled, acpPreparePending, acpPrepareFailed, acpPrepareAttempted;
    private String acpPrepareScope = "";
    private ACPPreparation acpPreparation;
    private final Runnable retryACPCommandsAction = this::retryACPCommands;

    private final class ACPPreparation {
        final Client owner = client;
        final Draft origin = draft();
        final JSONObject settings = NativeChatState.copy(agentConfig.choices());
        NativeAgentConfigController.DraftScope draftScope = agentConfig.draftScope();
        long configEdits = origin.agentConfig.edits(draftScope);
        String scope = acpPrepareScopeKey();
        java.util.concurrent.FutureTask<String> request;
    }

    /** Prepare 和重试标记共用单向围栏；仅受管聊天的首次身份补全可钉入作用域。 */
    private final class DSHPreparationScope {
        final Client owner = client;
        final Draft origin = draft();
        private NativeAgentConfigController.ReadScope scope = agentConfigReadScope();
        private boolean revoked;

        private boolean revoke() { revoked = true; return false; }

        synchronized boolean current() {
            if (revoked) return false;
            if (owner != client || origin != draft()) return revoke();
            NativeAgentConfigController.ReadScope next = agentConfigReadScope();
            if (scope.equals(next)) return true;
            NativeAgentConfigController.Context before = scope.context(), after = next.context();
            NativeAgentConfigController.Group group = before.group();
            if (!scope.permissionScope().equals(next.permissionScope()) || !group.equals(after.group())
                    || !before.agentVersion().equals(after.agentVersion()) || !before.profileID().equals(after.profileID())
                    || !before.configRevision().equals(after.configRevision()) || !before.projectPath().equals(after.projectPath())
                    || !before.directoryRevision().equals(after.directoryRevision())
                    || group.chatID().isEmpty() || !"deepseek-harness".equals(group.backend()) || chat == null
                    || !group.chatID().equals(chat.optString("id")) || !group.projectID().equals(chat.optString("project_id"))
                    || !group.backend().equals(chat.optString("backend")) || chat.optBoolean("local_session")
                    || chat.optBoolean("automation_chat") || !chat.optString("project_plugin").isEmpty()
                    || !(chat.optString("origin_kind").isEmpty() || "user".equals(chat.optString("origin_kind")))) return revoke();
            String[] known = {before.chatCwd(), before.worktreePath(), before.workspacePath(), before.historySourceID()};
            String[] actual = {after.chatCwd(), after.worktreePath(), after.workspacePath(), after.historySourceID()};
            for (int i = 0; i < known.length; i++) if (!known[i].isEmpty() && !known[i].equals(actual[i])) return revoke();
            scope = next;
            return true;
        }
    }

    private final class DSHPreparation {
        final Client owner = client;
        final Draft origin = draft();
        final JSONObject settings = NativeChatState.copy(agentConfig.choices());
        NativeAgentConfigController.DraftScope draftScope = agentConfig.draftScope();
        DSHPreparationScope scope = new DSHPreparationScope();
        boolean pending, prepared;
        int request;
    }

    private NativeAgentConfigController newAgentConfigController(boolean preview) {
        return new NativeAgentConfigController(new NativeAgentConfigController.Host() {
        @Override public Handler main() { return main; }
        @Override public java.util.concurrent.Executor io() { return io; }
        @Override public Client client() { return client; }
        @Override public String csrf() { return csrf; }
        @Override public String locale() { return MainActivity.this.locale(); }
        @Override public String t(String key) { return ui.t(key); }
        @Override public String backend() { return preview ? agentConfigPreviewBackend : backend; }
        @Override public String projectID() { return projectID; }
        @Override public String chatID() { return chatID; }
        @Override public String directoryChatID() { return agentConfigDirectoryChatID(backend()); }
        @Override public boolean hasUser() { return user != null; }
        @Override public boolean canReadDirectory() {
            return canReadAgentConfigDirectory(backend()) && (!preview || modelPopover != null && modelPopover.isShowing()
                    && canPreviewAgentConfig(backend()));
        }
        @Override public boolean canConfigureBase() { return !preview && !dshPreparationPending() && !acpPreparationPending() && canConfigureAgentConfig(backend); }
        @Override public NativeAgentConfigController.ReadScope readScope() { return agentConfigReadScope(backend()); }
        @Override public JSONObject currentState() { return currentAgentConfigState(backend()); }
        @Override public NativeAgentConfigController.DraftChoices draft() { return MainActivity.this.draft().agentConfig; }
        @Override public void touchDraft() { MainActivity.this.touchDraft(MainActivity.this.draft()); }
        @Override public Object decodeResponse(String raw) throws Exception { return MainActivity.this.decodeResponse(raw); }
        @Override public void api(String path, JSONObject body, java.util.function.Consumer<Object> ok, java.util.function.Consumer<Exception> failed) {
            MainActivity.this.api(path, body, ok::accept, failed);
        }
        @Override public void acceptState(String id, int selected, int session, Object state, boolean prepared) {
            if (chat == null || !id.equals(chatID)) return;
            JSONObject previousLibrary = libraryCapabilities(backend);
            NativeChatState.put(chat, "agent_state", state);
            if ("deepseek-harness".equals(backend) && (prepared || NativeLibraryMcps.libraryCapabilitiesChanged(previousLibrary, libraryCapabilities(backend)))) {
                invalidatePermissions(); if (!dshPreparationPending()) ensurePermissions();
            } else if (NativeAgentPresentation.isACP(backend) && (prepared || NativeLibraryMcps.libraryCapabilitiesChanged(previousLibrary, libraryCapabilities(backend)))) {
                refreshPermissionsKeepingCatalog();
            }
            bindAgentConfigMenu();
            renderChat();
        }
        @Override public int selectionEpoch() { return selectionEpoch; }
        @Override public int authEpoch() { return authEpoch; }
        @Override public void updateComposer() { MainActivity.this.updateComposer(); }
        @Override public void bindMenus() { bindAgentConfigMenu(); }
        @Override public void expire() { MainActivity.this.expire(); }
        });
    }
    private boolean permissionLoading, permissionFailed, permissionSaving;
    private int permissionSaveAuth, permissionSaveGeneration;
    private int permissionRequest;
    private spoolnet.ReadRequest permissionRead;
    private Runnable permissionRetry, permissionTimeout;
    private String permissionReadScope = "";
    private NativeSettings settingsDialog, appearanceDialog;
    private final NativeDelegationPreferences delegationPreferences = new NativeDelegationPreferences();
    private LinearLayout serverSettingsTabsHost, serverConnectionPanel, delegationSettingsHost;
    private NativeTabs serverSettingsTabs;
    private Runnable serverTitlePresentationCleanup;
    private String serverSettingsTab = "connection";
    private NativeUi delegationSettingsUi;
    private NativeDesktopDialog desktopDialog;
    private boolean desktopAvailable;
    private NativeConnectionSettings connectionSettings;
    private NativeServerSettings serverSettings;
    private spoolnet.ReadRequest serverVersionRead;
    private Runnable serverVersionTimeout;
    private NativeServerSettings serverVersionView;
    private Client serverVersionClient;
    private ConnectionPlan serverVersionPlan;
    private boolean serverVersionEnabled, serverVersionDone;
    private String serverVersionState = "";
    private ServerProfiles.Server newServer;
    private LinearLayout serverDelete;
    private NativeAdbSettings adbSettings;
    private NativeDialog adbDialog;
    /** The selected server's share; other servers keep their own controller and notification. */
    private AdbShare adbShare;
    private final Map<String, AdbSession> adbSessions = new HashMap<>();
    /** "" when the selected server accepts a share, its reason when not, null while unknown. */
    private String adbAvailability;
    private boolean adbAvailabilityBusy;
    private static final int ADB_NOTIFICATION_PERMISSION = 13;
    private static final int VOICE_RECORD_PERMISSION = 14;
    private static final int MEETING_PERMISSION = 15;
    private int adbPermissionPort, adbPermissionSession = -1;
    private NativeGoalRequest voicePermission;
    private boolean voicePermissionPending;
    private NativeDialog voiceQueueEditor;
    private VoiceSend voiceSend;
    private spoolnet.ReadRequest voiceConfigRead;
    private Runnable voiceConfigTimeout;
    private JSONObject asrCapability;
    private boolean asrReady;
    private int asrMaxDurationMs = NativeVoiceRecorder.MAX_DURATION_MS;
    private int asrMaxBytes = NativeVoiceRecorder.MAX_BYTES;
    private static final String VOICE_PREVIEW_KEY = "composer-voice-preview";
    private boolean voiceMode, voiceRecording;
    private NativeGoalRequest voiceInputScope;
    private long voiceRecordStartedAt;
    private NativeVoiceRecorder voiceRecorder;
    private NativeVoiceRecorder.RecordedVoice voiceClip;
    private NativeVoicePlayer voicePlayer;
    private final Map<String, java.io.File> localVoiceFiles = new HashMap<>();
    private final Runnable voiceRecordTick = new Runnable() {
        @Override public void run() {
            main.removeCallbacks(this);
            if (!voiceRecording) return;
            int elapsed = (int) (android.os.SystemClock.elapsedRealtime() - voiceRecordStartedAt);
            if (composerView != null && composerView.voiceBar != null) composerView.voiceBar.updateElapsed(elapsed);
            if (elapsed >= asrMaxDurationMs) {
                finishVoiceRecording();
                return;
            }
            main.postDelayed(this, 100);
        }
    };
    private final Runnable adbPoll = this::refreshAdbAvailability;
    private NativeFileBrowser fileBrowser;
    private android.app.Dialog projectPluginWindow;
    private NativeMeetingCapture meetingCapture;
    private android.app.AlertDialog localRecordingsDialog;
    private final Runnable meetingListener = this::updateMeetingIndicators;
    private Runnable meetingPermission;
    private String meetingReturnToken = "";
    private final java.util.Map<String,JSONObject> kanbanNavigationStates=new java.util.HashMap<>();
    private String kanbanNavigationKey="";
    private NativeChatAttachments wikiAttachments;
    private NativeProjectUpload projectUpload;
    private NativeFileModel fileState;
    private Button loginSubmit;
    private TextView heading, subheading, connectionText, loginError, connectionHint;
    private JSONObject user, chat, connectionInfo, permissionCatalog;
    private JSONArray projects = new JSONArray(), chats = new JSONArray(), agents = new JSONArray();
    private JSONArray profiles = new JSONArray(),
            presence = new JSONArray(),
            groups = new JSONArray();
    private final Map<String, Draft> drafts = new HashMap<>();
    private long draftClock;
    private String pendingDraftProject = "";
    private boolean pendingDraftRemoved;
    private LinearLayout failedSendRows;
    private List<NativeSubmission<Attachment>> displayedFailedSends = java.util.Collections.emptyList();
    private boolean failedSendEditable;
    private List<VoiceDraft> displayedFailedVoices = java.util.Collections.emptyList();
    private boolean failedVoiceRetryable;
    private final Map<String, Draft> editedQueueDrafts = new HashMap<>();
    private final Map<String, NativeActivityList.State> activityStates = new java.util.LinkedHashMap<>() {
        @Override protected boolean removeEldestEntry(Map.Entry<String, NativeActivityList.State> entry) { return size() > 200; }
    };
    private final NativePeopleModel inbox = new NativePeopleModel();
    private final Map<String, NativeGroupPicker.Completion> pendingGroups = new java.util.LinkedHashMap<>();
    private final NativeSidebarState sidebarState = new NativeSidebarState();
    private final NativeSessionNotifications sessionNotifications = new NativeSessionNotifications();
    private Draft pickerDraft;
    private String csrf = "", origin = "", authURL = "", connectionMessage = "", networkMessage = "";
    private String tailnetState = "Disconnected", httpsState = "Not checked";
    private ConnectionMode connectionMode = ConnectionMode.DIRECT;
    private ConnectionPlan connectionPlan = new ConnectionPlan("", "", ConnectionMode.DIRECT), connectionDraft = connectionPlan;
    private ConnectionRouter<Client> connectionRouter;
    private ServerProfiles serverProfiles = new ServerProfiles(connectionPlan);
    private static final class ServerRuntime {
        ConnectionRouter<Client> router;
        ConnectionRouter.Candidate<Client> candidate;
        ServerFeed feed;
        boolean selecting, socketFailed;
        Object federationSignIn;
        long lastFederationAttempt;
        int sessionEpoch;
        final Map<ConnectionMode, String> states = new java.util.EnumMap<>(ConnectionMode.class);
        final Map<ConnectionPlan.Endpoint, ConnectionRecovery.Snapshot> health = new HashMap<>();

        ConnectionRouter.Candidate<Client> recordSample(ConnectionRouter.Candidate<Client> sample, boolean currentSession) {
            boolean sameClient = candidate != null && candidate.client == sample.client;
            if (!sameClient) socketFailed = false;
            // An inconclusive probe does not invalidate a verified session on the same transport.
            // A stale probe must not undo a newer login or expiry, either.
            if (currentSession && (sample.sessionChecked || !sameClient)) candidate = sample;
            else candidate = new ConnectionRouter.Candidate<>(sample.endpoint, sample.client, sample.health,
                    sameClient ? candidate.session : null, !currentSession && sameClient && candidate.sessionChecked);
            return candidate;
        }
    }
    private final Map<String, ServerRuntime> serverRuntimes = new HashMap<>();
    // Keep lanes for this Activity's lifetime so retired routers finish before
    // a new runtime can reopen the same shared device directory.
    private final Map<String, java.util.concurrent.Executor> connectionLanes = new HashMap<>();
    private final ServerConnections<Client> serverConnections = NativeMeetingCapture.CONNECTIONS;
    /** 当前已验证会话的互信目标。不保存到服务器配置。 */
    private JSONArray federationTargets;
    private int federationAttempt;
    private ServerRuntime federationRuntime;
    private FederationEnrollment federationEnrollment;
    private boolean federationRelayLoading;
    private String federationPendingTab = "";
    private String selectedFederationTab = "";
    private String restoringTrustedServer = "";
    private final Runnable serverRefresh = this::refreshServerConnections;
    private static final class ServerWorkspace {
        String userID = "", projectID = "", chatID = "", backend = "codex", model = "", effort = "", permission = "";
        JSONObject chat;
        JSONArray projects = new JSONArray(), chats = new JSONArray(), agents = new JSONArray(), profiles = new JSONArray();
        boolean agentsInitialized, cached;
        final NativeSidebarState sidebar = new NativeSidebarState();
        final NativeSessionNotifications notifications = new NativeSessionNotifications();
        final NativeNavigation navigation = new NativeNavigation();
        final NativeProfiles directory = new NativeProfiles();
        final NativeHistoryScroll.State history = new NativeHistoryScroll.State();
        final Map<String, NativeActivityList.State> activityStates = new HashMap<>();
        final Map<String, Draft> drafts = new HashMap<>();
    }
    private static final class ServerFeed {
        final Client client;
        final String userID, csrf, locale;
        final ServerWorkspace cache;
        NativeWorkspaceEvents<EventStream> events;
        NativeWorkspaceData data;
        EventStream stream;
        boolean desktopAvailable;
        JSONArray presence = new JSONArray();
        ServerFeed(Client client, String userID, String csrf, String locale, ServerWorkspace cache) {
            this.client = client; this.userID = userID; this.csrf = csrf; this.locale = locale; this.cache = cache;
        }
    }
    private final Map<String, ServerWorkspace> serverWorkspaces = new HashMap<>();
    private String workspaceUserID = "";
    private boolean workspaceCached;
    private final Map<ConnectionMode, String> routeStates = new java.util.EnumMap<>(ConnectionMode.class);
    private boolean routeSelecting, routeLoginRequired;
    private int routeFailures;
    private long nextRouteProbe;
    private String projectID = "",
            chatID = "",
            backend = "codex",
            model = "",
            effort = "",
            permission = "";
    private final NativeModelSelection.Memory modelSelectionMemory = new NativeModelSelection.Memory();
    private String theme = "system", language = "system", panel = "";
    private String loginErrorText = "";
    private String goalNotice = "", goalError = "";
    private final java.util.Set<String> libraryMcpWrites = new java.util.HashSet<>();
    private NativeSubmission<Attachment> pendingSend;
    private NativeChatRefresh<JSONObject> chatRefresh;
    private NativeWorkspaceData workspaceData;
    private boolean agentsInitialized;
    // Failed/partially acknowledged optimistic turns still own local attachment bytes until replaced.
    private NativeSubmission<Attachment> optimisticSend;
    private final java.util.Set<String> stoppingTurns = new java.util.HashSet<>();
    private NativeHistoryLoader<JSONObject> historyLoader;
    private NativeHistoryScroll historyScroll;
    private final NativeHistoryScroll.State historyScrollState = new NativeHistoryScroll.State();
    private NativePeoplePanel peoplePanel;
    private NativePeopleMenu peopleMenu;
    private NativeGroupPicker groupPicker;
    private NativeFloatingWindow.Bounds peopleBounds;
    private NativeAvatarPicker avatarDialog;
    private NativeImagePreview imagePreview;
    private PendingDownload pendingDownload;
    private final AtomicReference<spoolnet.ProjectFiles> activeDownload = new AtomicReference<>();
    private Toast downloadToast;
    private boolean downloading;
    private int downloadRequest;
    private final NativeProfiles profileCache = new NativeProfiles();
    private final NativeNavigation navigation = new NativeNavigation();

    private static final class Attachment {
        final String id = UUID.randomUUID().toString(), name, excerpt;
        final byte[] data;
        final NativeFileData file;

        Attachment(String name, String mediaType, byte[] data) throws IOException {
            this.name = name;
            this.data = data;
            this.file = new NativeFileData(mediaType, data);
            this.excerpt = NativeFileData.excerpt(name, file.mediaType, data);
        }
    }

    private static final class PendingDownload {
        final NativeFileData file;
        final String name, path;
        final Client client;
        final int session;
        PendingDownload(NativeFileData file, String name, String path, Client client, int session) {
            this.file = file; this.name = name; this.path = path; this.client = client; this.session = session;
        }
    }

    private static final class Draft {
        String project = "", text = "";
        // null inherits the project's defaults; {ids:[]} is an explicit empty override.
        JSONObject libraryMcpSelection;
        final NativeAgentConfigController.DraftChoices agentConfig = new NativeAgentConfigController.DraftChoices();
        long touched;
        final List<Attachment> files = new ArrayList<>();
        final List<JSONObject> kanbanThreads = new ArrayList<>();
        final List<JSONObject> contextThreads = new ArrayList<>();
        final List<NativeSubmission<Attachment>> failed = new ArrayList<>();
        final List<VoiceDraft> failedVoices = new ArrayList<>();
        boolean occupied() { return !text.isEmpty() || !files.isEmpty(); }
        boolean empty() { return !occupied() && libraryMcpSelection == null && agentConfig.isEmpty() && contextThreads.isEmpty() && failed.isEmpty() && failedVoices.isEmpty(); }
        void clearVoices() {
            for (VoiceDraft voice : failedVoices) voice.recorded.deleteLocalFile();
            failedVoices.clear();
        }
        void clear() { text = ""; libraryMcpSelection = null; agentConfig.clear(); files.clear(); kanbanThreads.clear(); contextThreads.clear(); failed.clear(); clearVoices(); }
    }

    private record VoiceOptions(String backend, String model, String effort, String permission, JSONObject configOptions) {}

    /** A retry resends this snapshot, not the contents of the live composer. */
    private static final class VoiceDraft {
        final String id = UUID.randomUUID().toString();
        final String message;
        final List<Attachment> files;
        List<JSONObject> kanbanThreads = List.of();
        List<JSONObject> contextThreads = List.of();
        final NativeVoiceRecorder.RecordedVoice recorded;
        boolean uncertain;
        JSONObject createdChat;
        VoiceOptions options;
        NativeAgentConfigController.DraftScope configScope;
        long configEdits;
        String targetChatID = "", queuedTurnID = "";
        boolean queued;

        VoiceDraft(String message, List<Attachment> files, NativeVoiceRecorder.RecordedVoice recorded) {
            this.message = message; this.files = new ArrayList<>(files); this.recorded = recorded;
        }

        long bytes() { return draftBytes(message, files) + recorded.wavBytes.length; }
    }

    private static final class VoiceSend {
        final VoiceDraft voice;
        final Draft draft;
        final String project, server, owner;
        final NativeSubmission<Attachment> submission;
        final Delivery delivery;
        final JSONObject previousChat;
        final JSONObject configChoices;
        final NativeAgentConfigController.DraftScope configScope;
        final long configEdits;
        final boolean retry;
        String destination;
        volatile boolean destinationRemoved;

        VoiceSend(VoiceDraft voice, Draft draft, String project, String server, String owner, String destination,
                  NativeSubmission<Attachment> submission, Delivery delivery, JSONObject previousChat,
                  JSONObject configChoices, NativeAgentConfigController.DraftScope configScope, boolean retry) {
            this.voice = voice; this.draft = draft; this.project = project; this.server = server; this.owner = owner;
            this.destination = destination; this.submission = submission; this.delivery = delivery; this.previousChat = previousChat;
            this.configChoices = configChoices; this.configScope = configScope; this.configEdits = draft.agentConfig.edits(configScope); this.retry = retry;
        }

        String optimisticID() { return "pending-voice-" + voice.id; }
    }

    private interface Result {
        void accept(Object value) throws Exception;
    }

    static final class ApiFailure extends IOException {
        final int status;
        final String code;
        final JSONObject data;

        ApiFailure(int status, String message) { this(status, message, ""); }
        ApiFailure(int status, String message, String code) { this(status, message, code, null); }
        ApiFailure(int status, String message, String code, JSONObject data) {
            super(message);
            this.status = status;
            this.code = code;
            this.data = data;
        }
    }

    @Override
    public void onCreate(Bundle state) {
        super.onCreate(state);
        AdbShareService.clearOrphanedNotifications(this);
        java.io.File[] staleVoiceFiles = NativeVoiceRecorder.staleTempFiles(new java.io.File(getCacheDir(), "voice"));
        if (staleVoiceFiles.length > 0) io.execute(() -> NativeVoiceRecorder.deleteTempFiles(staleVoiceFiles));
        useMarkwonHistory = true;
        // Production always uses the recycler; debug builds retain a persisted comparison switch.
        if ((getApplicationInfo().flags & android.content.pm.ApplicationInfo.FLAG_DEBUGGABLE) != 0) {
            android.content.SharedPreferences rendering = getSharedPreferences("rendering-trial", MODE_PRIVATE);
            useMarkwonHistory = rendering.getBoolean("markwon", true);
            if (getIntent().hasExtra("spool_markwon")) {
                useMarkwonHistory = getIntent().getBooleanExtra("spool_markwon", true);
                rendering.edit().putBoolean("markwon", useMarkwonHistory).apply();
            }
        }
        Seq.setContext(getApplicationContext());
        meetingCapture = NativeMeetingCapture.get(this);
        captureMeetingReturn(getIntent());
        pushReturn = NativePush.target(this, getIntent());
        appUpdates = new NativeAppUpdate(this, this::bindAppUpdates);
        theme = getPreferences(MODE_PRIVATE).getString("theme", "system");
        language = getPreferences(MODE_PRIVATE).getString("language", "system");
        typographyPreferences = NativeTypographyPreferences.get(this);
        appearancePreferences = NativeAppearancePreferences.get(this);
        themeLibrary = NativeThemeLibrary.get(this);
        appearanceRuntime.library(themeLibrary.snapshot());
        themeLibrarySubscription = themeLibrary.subscribe(snapshot -> { appearanceRuntime.library(snapshot); refreshTypographySnapshot(); });
        typographySubscription = typographyPreferences.subscribe(ignored -> refreshTypographySnapshot());
        appearanceSubscription = appearancePreferences.subscribe(ignored -> refreshTypographySnapshot());
        appearanceSystem = new NativeAppearanceSystem(this, signals -> {
            appearanceSignals = signals; refreshTypographySnapshot();
        });
        appearanceSystem.refresh();
        refreshTypographySnapshot();
        origin = getPreferences(MODE_PRIVATE).getString("serverOrigin", "");
        connectionMode = ConnectionMode.restore(getPreferences(MODE_PRIVATE).getString("connectionMode", ""), origin);
        connectionPlan = ConnectionPlan.restore(getPreferences(MODE_PRIVATE).getString("directOrigin", null),
                getPreferences(MODE_PRIVATE).getString("tailscaleOrigin", null),
                getPreferences(MODE_PRIVATE).getString("selectedNetwork", connectionMode.value), origin, connectionMode.value).automatic(getPreferences(MODE_PRIVATE).getBoolean("automaticConnections", true));
        serverProfiles = ServerProfiles.restore(getPreferences(MODE_PRIVATE).getString("servers", null),
                getPreferences(MODE_PRIVATE).getString("selectedServer", "legacy"), connectionPlan);
        if (serverProfiles.active() != null && serverProfiles.active().trusted()) {
            restoringTrustedServer = serverProfiles.active().id;
            String source = serverProfiles.active().federationSource;
            serverProfiles.selected = serverProfiles.entries.stream().filter(server -> server.id.equals(source)).map(server -> server.id)
                    .findFirst().orElseGet(() -> serverProfiles.entries.stream().filter(server -> !server.trusted()).map(server -> server.id).findFirst().orElse(""));
        }
        connectionPlan = serverProfiles.active() == null ? new ConnectionPlan("", "", ConnectionMode.DIRECT) : serverProfiles.active().plan;
        connectionDraft = connectionPlan;
        origin = "";
        if (!connectionPlan.ordered(null).isEmpty()) {
            ConnectionPlan.Endpoint first = connectionPlan.ordered(null).get(0);
            origin = first.origin; connectionMode = first.mode;
        }
        // Resolve the private, origin-scoped Go session before exposing the login form.
        restoringSession = !origin.isEmpty() && serverProfiles.active().enabled;
        connectivity = getSystemService(ConnectivityManager.class);
        relayDiscovery = new RelayDiscovery(this, this::relayDiscovered);
        networkCallback =
                new ConnectivityManager.NetworkCallback() {
                    public void onAvailable(Network network) {
                        if (relayDiscovery != null) relayDiscovery.networkChanged();
                        publishInterfaces();
                        checkConnectionsNow();
                        resumeWorkspace(true);
                    }

                    public void onLost(Network network) {
                        publishInterfaces();
                        checkConnectionsNow();
                    }

                    public void onLinkPropertiesChanged(Network network, LinkProperties p) {
                        publishInterfaces();
                        checkConnectionsNow();
                    }
                };
        connectivity.registerDefaultNetworkCallback(networkCallback, main);
        if (Build.VERSION.SDK_INT >= 33)
            getOnBackInvokedDispatcher().registerOnBackInvokedCallback(0, this::back);
        panel = "sidebar";
        render();
        if (!origin.isEmpty() && serverProfiles.active().enabled) selectConnections(connectionPlan.selected, false);
    }

    private String tr(String en, String zh) {
        return NativeLocalPresentation.text(this, locale(), en, zh);
    }

    @Override public void dump(String prefix, java.io.FileDescriptor fd, java.io.PrintWriter writer, String[] args) {
        if ((getApplicationInfo().flags & android.content.pm.ApplicationInfo.FLAG_DEBUGGABLE) == 0
                || args == null || args.length == 0 || !args[0].equals("spool-performance")) {
            super.dump(prefix, fd, writer, args); return;
        }
        // The random probe token is per Activity, not a session ID or credential.
        // dumpsys visits background instances too: only the exact focused page may gesture.
        boolean focused = hasWindowFocus();
        boolean historyVisible = (markwonHistory != null ? markwonHistory.isShown() : history != null && history.isShown()) && !settingsOpen && peoplePanel == null;
        boolean interactive = foreground && focused && historyVisible && !destroyed;
        Integer velocity = performanceProbe.fling(args, interactive, selectionEpoch);
        if (velocity != null) { if (markwonHistory != null) markwonHistory.fling(0, velocity); else history.fling(velocity); }
        Integer position = performanceProbe.position(args, interactive, selectionEpoch);
        Boolean reuse = performanceProbe.reuse(args, interactive, selectionEpoch);
        boolean controlAccepted = position != null && markwonHistory != null && markwonHistory.probePosition(position);
        if (reuse != null && markwonHistory != null) { markwonHistory.reuseActivityRows = reuse; controlAccepted = true; }
        String title = performanceProbe.value(args, "open-title", foreground && focused && !destroyed, selectionEpoch);
        if (title != null && !title.isEmpty()) {
            String match = null; int matches = 0;
            for (int i = 0; i < chats.length(); i++) if (title.equals(at(chats, i).optString("title"))) { match = at(chats, i).optString("id"); matches++; }
            if (matches == 1 && match != null && !match.isEmpty()) { openChat(match); controlAccepted = true; }
        }
        String scenario = performanceProbe.value(args, "expand-tools", interactive, selectionEpoch);
        JSONObject scenarioResult = "standard".equals(scenario) ? probeExpandedTools() : null;
        if (scenarioResult != null) controlAccepted = true;
        if ("retry".equals(performanceProbe.value(args, "history-retry", interactive, selectionEpoch)) && historyLoader != null && historyLoader.failed()) {
            loadEarlier(); controlAccepted = true;
        }
        JSONObject visibleContent = null;
        if ("visible".equals(performanceProbe.value(args, "verify-content", interactive, selectionEpoch)) && markwonHistory != null) {
            visibleContent = markwonHistory.probeVisibleContent(performanceProbe.token); controlAccepted = true;
        }
        // Debug-only A/B switch for offscreen preparation; "viewport" reports its state.
        if (args.length >= 3 && args[1].equals("prepare")) NativeTranscriptViewport.prepareEnabled = !args[2].equals("off");
        int rows = 0, mounted = 0;
        if (historyContent != null) for (int i = 0; i < historyContent.getChildCount(); i++) {
            View child = historyContent.getChildAt(i);
            if (child instanceof NativeTranscriptViewport.Row) {
                rows++; if (((NativeTranscriptViewport.Row) child).mounted()) mounted++;
            }
        }
        Runtime runtime = Runtime.getRuntime();
        if (markwonHistory != null) { rows = markwonHistory.blocks(); mounted = markwonHistory.getChildCount(); }
        writer.println("SPOOL_PERF " + object("probeVersion", 2, "probeToken", performanceProbe.token, "selectionEpoch", selectionEpoch,
                "foreground", foreground, "focused", focused, "historyVisible", historyVisible, "flingAccepted", velocity != null, "controlAccepted", controlAccepted,
                "scenario", scenarioResult == null ? new JSONObject() : scenarioResult,
                "visibleContent", visibleContent == null ? new JSONObject() : visibleContent,
                "historyHasMore", chat != null && chat.optJSONObject("history") != null && chat.optJSONObject("history").optBoolean("has_more"),
                "historyFailed", historyLoader != null && historyLoader.failed(),
                "turns", array(chat, "turns").length(), "parts", array(chat == null ? null : chat.optJSONObject("transcript"), "parts").length(),
                "views", diagnosticViewCount(root), "virtualRows", rows, "mountedRows", mounted,
                "turnPresentationBuilds", turnPresentations.builds, "renderer", markwonHistory == null ? "native-views" : "markwon-recycler", "renderPending", markwonHistory == null ? 0 : markwonHistory.pending(),
                "viewport", markwonHistory != null ? markwonHistory.metrics() : transcriptViewport == null ? new JSONObject() : transcriptViewport.metrics(),
                "scrollAnchor", historyScroll == null ? new JSONObject() : historyScroll.metrics(),
                "historyHeight", markwonHistory != null ? markwonHistory.contentHeight() : historyContent == null ? 0 : historyContent.getHeight(),
                "scrollY", markwonHistory != null ? markwonHistory.contentOffset() : history == null ? 0 : history.getScrollY(),
                "realtime", object("epoch", workspaceEpoch, "connected", workspaceReady, "people", presence.length(),
                        "avatarViews", workspaceHeader == null || workspaceHeader.online.getChildCount() == 0 ? 0
                                : System.identityHashCode(workspaceHeader.online.getChildAt(0))),
                "javaUsedBytes", runtime.totalMemory() - runtime.freeMemory(), "javaMaxBytes", runtime.maxMemory(),
                "toolDetails", ui == null || ui.toolDetails == null ? new JSONObject() : ui.toolDetails.metrics(),
                "textOrigin", NativeTextView.diagnostics(),
                "nativeAllocatedBytes", android.os.Debug.getNativeHeapAllocatedSize()));
    }

    private JSONObject probeExpandedTools() {
        if (markwonHistory == null || chat == null || historyCursor(chat).more || markwonHistory.pending() != 0 || NativeChatState.hasRunningTurn(chat)) return null;
        Map<String, NativeTurnPresentation> turns = turnPresentations.update(authEpoch + "\n" + selectionEpoch + "\n" + chatID, chat, java.util.Collections.emptySet());
        String chosen = null; int largest = -1, index = 0, chosenIndex = -1;
        for (Map.Entry<String, NativeTurnPresentation> entry : turns.entrySet()) {
            NativeTurnPresentation value = entry.getValue(); NativeActivityList.State state = activityState(chat, value.turn);
            state.update(false, state.count); state.open = false;
            if (value.process.size() > largest) { largest = value.process.size(); chosen = entry.getKey(); chosenIndex = index; }
            index++;
        }
        if (chosen == null || largest == 0) return null;
        NativeActivityList.State state = activityState(chat, turns.get(chosen).turn); state.open = true;
        renderChat();
        NativeActivityList rows = virtualActivityRows.get(chosen);
        int group = rows.probeExpansion(); renderChat();
        int imagePosition = markwonHistory.positionOf(chosen + "/activity/group:" + group);
        int start = Math.min(markwonHistory.blocks() - 30, imagePosition + 30);
        if (start < 0) return null;
        markwonHistory.probePosition(start);
        return object("turnIndex", chosenIndex, "groups", state.count, "imageGroups", state.imageGroups.size(),
                "openDetails", state.items.size(), "anchorPosition", imagePosition, "startPosition", start);
    }

    private static int diagnosticViewCount(View view) {
        if (view == null) return 0;
        int count = 1;
        if (view instanceof android.view.ViewGroup) {
            android.view.ViewGroup group = (android.view.ViewGroup) view;
            for (int i = 0; i < group.getChildCount(); i++) count += diagnosticViewCount(group.getChildAt(i));
        }
        return count;
    }

    private String locale() {
        android.os.LocaleList locales = getResources().getConfiguration().getLocales();
        String[] preferred = new String[locales.size()];
        for (int i = 0; i < locales.size(); i++) preferred[i] = locales.get(i).toLanguageTag();
        return NativePreferences.language(language, preferred);
    }

    private String localizedString(int id, Object... arguments) {
        return NativeLocalPresentation.resource(this, locale(), id, arguments);
    }

    private int dp(float n) {
        return ui.dp(n);
    }

    private JSONObject object(Object... values) {
        JSONObject result = new JSONObject();
        try {
            for (int i = 0; i < values.length; i += 2)
                result.put((String) values[i], values[i + 1]);
        } catch (Exception e) {
            throw new IllegalArgumentException(e);
        }
        return result;
    }

    private static JSONObject at(JSONArray array, int index) {
        JSONObject value = array.optJSONObject(index);
        return value == null ? new JSONObject() : value;
    }

    private static JSONArray array(JSONObject object, String key) {
        JSONArray value = object == null ? null : object.optJSONArray(key);
        return value == null ? new JSONArray() : value;
    }

    private String selectionKey() {
        return chatID.isEmpty() ? "new/" + projectID : chatID;
    }

    private Draft composerDraft(String key, String project) {
        return drafts.computeIfAbsent(key, id -> {
            Draft value = new Draft(); value.project = project; value.touched = ++draftClock;
            return value;
        });
    }

    private static List<JSONObject> selectedDraftThreads(Draft draft) {
        Map<String,JSONObject> items=new java.util.LinkedHashMap<>();
        for(List<JSONObject> group:List.of(draft.contextThreads,draft.kanbanThreads))for(JSONObject item:group)items.put(item.optString("id"),item);
        return List.copyOf(items.values());
    }

    private Draft draft() { return composerDraft(selectionKey(), projectID); }

    private void captureDraft() {
        if (composer != null) draft().text = composer.getText().toString();
    }

    private void touchDraft(Draft draft) {
        draft.touched = ++draftClock;
        trimDraftCache();
    }

    /** One budget for the visible workspace and cached server tabs. */
    private void trimDraftCache() {
        List<Map<String, Draft>> caches = new ArrayList<>();
        caches.add(drafts);
        for (ServerWorkspace state : serverWorkspaces.values()) caches.add(state.drafts);
        int count = 0, attachments = 0;
        long bytes = 0;
        List<Runnable> evict = new ArrayList<>();
        List<Draft> entries = new ArrayList<>();
        Draft active = drafts.get(selectionKey());
        for (Map<String, Draft> cache : caches) {
            for (Map.Entry<String, Draft> entry : cache.entrySet()) {
                Draft value = entry.getValue();
                count += 1 + value.failed.size() + value.failedVoices.size();
                attachments += value.files.size(); bytes += draftBytes(value.text, value.files);
                for (VoiceDraft voice : value.failedVoices) { attachments += voice.files.size(); bytes += voice.bytes(); }
                for (NativeSubmission<Attachment> failed : value.failed) {
                    attachments += failed.files.size(); bytes += draftBytes(failed.message, failed.files);
                }
                if (value != active && (voiceSend == null || value != voiceSend.draft)) {
                    String key = entry.getKey();
                    entries.add(value); evict.add(() -> cache.remove(key));
                }
            }
        }
        List<Integer> order = new ArrayList<>();
        for (int i = 0; i < entries.size(); i++) order.add(i);
        order.sort(java.util.Comparator.comparingLong(i -> entries.get(i).touched));
        for (int i : order) {
            if (count <= DRAFT_COUNT_LIMIT && attachments <= DRAFT_FILE_LIMIT && bytes <= DRAFT_BYTE_LIMIT) break;
            Draft value = entries.get(i);
            evict.get(i).run(); count -= 1 + value.failed.size() + value.failedVoices.size();
            attachments -= value.files.size(); bytes -= draftBytes(value.text, value.files);
            for (NativeSubmission<Attachment> failed : value.failed) {
                attachments -= failed.files.size(); bytes -= draftBytes(failed.message, failed.files);
            }
            for (VoiceDraft voice : value.failedVoices) { attachments -= voice.files.size(); bytes -= voice.bytes(); }
            value.clearVoices();
        }
        while (active != null && (count > DRAFT_COUNT_LIMIT || attachments > DRAFT_FILE_LIMIT || bytes > DRAFT_BYTE_LIMIT)) {
            if (!active.failed.isEmpty()) {
                NativeSubmission<Attachment> failed = active.failed.remove(0);
                count--; attachments -= failed.files.size(); bytes -= draftBytes(failed.message, failed.files);
            } else if (!active.failedVoices.isEmpty()) {
                VoiceDraft voice = active.failedVoices.remove(0);
                count--; attachments -= voice.files.size(); bytes -= voice.bytes();
                voice.recorded.deleteLocalFile();
            } else break;
        }
    }

    private static long draftBytes(String text, List<Attachment> files) {
        long total = text.length() * 2L;
        for (Attachment file : files) total += file.data.length;
        return total;
    }

    private static boolean draftDestinationRemoved(String key, String project, JSONArray projects,
                                                   JSONArray previousChats, JSONArray incoming, String removedChat) {
        if (!containsChat(projects, project)) return true;
        return !key.startsWith("new/") && (key.equals(removedChat) || (containsChat(previousChats, key) && !containsChat(incoming, key)));
    }

    private static void pruneComposerDrafts(Map<String, Draft> cache, JSONArray projects,
                                            JSONArray previousChats, JSONArray incoming, String removedChat) {
        cache.entrySet().removeIf(entry -> {
            Draft draft = entry.getValue();
            if (!draftDestinationRemoved(entry.getKey(), draft.project, projects, previousChats, incoming, removedChat)) return false;
            draft.clear(); return true;
        });
    }

    private void leaveComposer() {
        captureDraft();
        detachComposer();
    }

    private void detachComposer() {
        cancelACPPreparation();
        cancelVoiceConfigRead();
        resetVoiceInput();
        closeVoiceQueueEditor();
        resetVoicePlayer();
        if (remoteAgents != null) remoteAgents.reset();
        if (composer != null) {
            composer.setFocusable(false);
            ((android.view.inputmethod.InputMethodManager) getSystemService(INPUT_METHOD_SERVICE))
                    .hideSoftInputFromWindow(composer.getWindowToken(), 0);
        }
        composer = null;
        pickerDraft = null;
    }

    private void discardComposerDrafts() {
        detachComposer();
        for (Draft value : drafts.values()) value.clear();
        drafts.clear();
    }

    private void restoreEditedQueueDraft() {
        Draft restored = editedQueueDrafts.remove(chatID);
        if (restored == null) return;
        Draft current = draft();
        current.text = restored.text + (restored.text.isEmpty() || current.text.isEmpty() ? "" : "\n\n") + current.text;
        current.files.addAll(restored.files);
        current.kanbanThreads.addAll(restored.kanbanThreads);
        touchDraft(current);
        if (composer != null) {
            composer.setText(current.text); composer.setSelection(current.text.length());
            renderFiles(); composer.requestFocus();
        }
    }

    private void post(int token, Runnable task) {
        main.post(
                () -> {
                    if (!destroyed && generation == token) task.run();
                });
    }

    private void toast(Throwable e) {
        String text = e.getMessage() == null ? e.getClass().getSimpleName() : e.getMessage();
        Toast.makeText(this, text.length() > 400 ? text.substring(0, 400) : text, Toast.LENGTH_LONG)
                .show();
    }

    private Object decodeResponse(String raw) throws Exception {
        JSONObject envelope = new JSONObject(raw);
        int code = envelope.optInt("status");
        Object value;
        try {
            value = new JSONTokener(envelope.optString("body")).nextValue();
        } catch (Exception e) {
            throw new ApiFailure(code, tr("The server returned an invalid response", "服务器返回了无效响应"));
        }
        if (code < 200 || code >= 300) {
            JSONObject error = value instanceof JSONObject ? (JSONObject) value : new JSONObject();
            throw new ApiFailure(code, error.optString("error", "HTTP " + code), error.optString("code"), error);
        }
        return value;
    }

    private Object request(Client captured, String path, JSONObject body, String auth, String loc)
            throws Exception {
        if (captured == null)
            throw new IOException(tr("Configure a server in Settings first.", "请先在设置中配置服务器。"));
        final String raw;
        try {
            raw = captured.request(
                        body == null ? "GET" : "POST",
                        "/api" + path,
                        body == null ? "" : body.toString(),
                        auth,
                        loc);
            return decodeResponse(raw);
        } catch (Exception error) {
            if (!(error instanceof ApiFailure) || ((ApiFailure) error).status < 400 || ((ApiFailure) error).status >= 500)
                main.post(() -> connectionFailed(captured));
            throw error;
        }
    }

    private void connectionFailed(Client captured) {
        if (destroyed || !foreground) return;
        if (client == captured) { recovery.suspect(); return; }
        for (ServerProfiles.Server server : serverProfiles.entries) {
            ServerRuntime runtime = serverRuntimes.get(server.id);
            if (runtime != null && runtime.candidate != null && runtime.candidate.client == captured) {
                probeServer(server, true); return;
            }
        }
    }

    private void checkConnectionsNow() {
        recovery.checkNow();
        refreshServerConnections(true);
    }

    private void api(String path, JSONObject body, Result done) {
        api(path, body, done, this::toast);
    }

    private void api(String path, JSONObject body, Result done, java.util.function.Consumer<Exception> failed) {
        if (routeLoginRequired) { failed.accept(new IOException(tr("Sign in to this connection first.", "请先登录此连接。"))); return; }
        final Client captured = client;
        final int token = generation, session = authEpoch;
        final String auth = csrf, loc = locale();
        io.execute(
                () -> {
                    try {
                        if (token != generation || session != authEpoch || destroyed) return;
                        Object value = request(captured, path, body, auth, loc);
                        post(
                                token,
                                () -> {
                                    if (session != authEpoch) return;
                                    try {
                                        done.accept(value);
                                    } catch (Exception e) {
                                        toast(e);
                                    }
                                });
                    } catch (Exception e) {
                        post(
                                token,
                                () -> {
                                    if (session != authEpoch) return;
                                    if (e instanceof ApiFailure && ((ApiFailure) e).status == 401)
                                        expire();
                                    else failed.accept(e);
                                });
                    }
                });
    }

    private void render() {
        bindMeetingLogin();
        rememberAccount();
        closeSubagentsPanel();
        boolean reopenFiles = panel.equals("files");
        boolean reopenSidebar = panel.equals("sidebar");
        captureDraft();
        boolean dark = theme.equals("dark") || theme.equals("system")
                && (getResources().getConfiguration().uiMode & Configuration.UI_MODE_NIGHT_MASK) == Configuration.UI_MODE_NIGHT_YES;
        // A server tab changes the visible sidebar, not the hidden transcript.
        // Keep its window, tab strip and controls mounted until the user opens a page.
        if (sidebarPageDeferred && reopenSidebar && sidebar != null && ui.dark == dark && ui.locale.equals(locale())) {
            renderNavigation();
            if (settingsOpen) settingsPage();
            monitor.setActive(foreground && settingsOpen);
            if (!routeLoginRequired) {
                if (workspaceData != null) bindWorkspaceData(false);
                if (workspaceEvents != null) startWorkspace();
            }
            return;
        }
        closeChatMenu();
        stopVoiceCapture();
        if (voicePlayer != null) voicePlayer.stop(VOICE_PREVIEW_KEY);
        closeVoiceQueueEditor();
        clearSidebarPreparation();
        disposeModelMenu();
        if (ui != null) ui.dismissMenus();
        if (remoteAgents != null) remoteAgents.suspend();
        closeAvatarPicker();
        closeImagePreview();
        detachPeople();
        if (sidebar != null) sidebar.deactivate();
        sidebar = null;
        if (fileBrowser != null) fileBrowser.deactivate();
        NativeProjectUpload retainedUpload = reopenFiles ? projectUpload : null;
        if (retainedUpload != null) projectUpload = null;
        else closeProjectUpload();
        fileBrowser = null;
        if (chatPresentation != null) { chatPresentation.close(); chatPresentation = null; }
        if (ui != null) ui.intelligentUI.reset();
        ui = new NativeUi(this, dark, locale());
        ui.appearanceRuntime = appearanceRuntime;
        ui.avatars = avatarImages;
        ui.people = this::person;
        ui.codeWorker = codeWorker;
        ui.syntax = syntax;
        final Client detailClient = client;
        final int detailGeneration = generation, detailAuth = authEpoch;
        final String detailCSRF = csrf;
        ui.toolDetails = new NativeToolDetails(io, task -> main.post(task), path -> {
            if (detailGeneration != generation || detailAuth != authEpoch || destroyed) throw new IOException("Session changed");
            return (JSONObject) request(detailClient, path, null, detailCSRF, locale());
        });
        setTheme(dark ? R.style.SpoolDarkTheme : R.style.SpoolTheme);
        root = NativeWindow.content(this, ui);
        root.addOnLayoutChangeListener((view, left, top, right, bottom, oldLeft, oldTop, oldRight, oldBottom) -> refreshTypographySnapshot());
        refreshTypographySnapshot();
        chatPresentation = new NativeChatPresentation(root, ui, typographyRuntime, appearanceRuntime);
        composer = null;
        composerView = null;
        modelMenu = null;
        modelPopover = null;
        workspaceHeader = null;
        if (transcriptViewport != null) transcriptViewport.dispose();
        transcriptViewport = null;
        if (markwonHistory != null) markwonHistory.dispose();
        markwonHistory = null; activityRenderOwner = null; virtualActivityRows.clear(); activityRebinds.clear(); turnPresentations.clear();
        if (historyScroll != null) historyScroll.dispose();
        historyScroll = null;
        history = null;
        historyContent = null;
        transcriptViews = null;
        composerDock = null;
        if (!settingsOpen) {
            connectionText = null;
            connectionHint = null;
            connectionSettings = null;
            serverInput = null;
        }
        connectingView = null;
        drawer = null;
        panel = "";
        username = password = null;
        loginError = null;
        loginSubmit = null;
        if (sidebarPageDeferred && reopenSidebar) { /* The selected server's page is built when the drawer closes. */ }
        else if (restoringSession && routeLoginRequired) connectingPage();
        else if ((routeLoginRequired || user == null) && serverProfiles.active() != null && serverProfiles.active().trusted()) connectingPage();
        else if (routeLoginRequired) loginPage();
        else if (user == null && restoringSession) connectingPage();
        else if (user == null) loginPage();
        else workspacePage();
        setContentView(root);
        root.requestApplyInsets();
        if (reopenSidebar) openSidebar(false);
        else if (reopenFiles && user != null) openFiles(".", true, retainedUpload);
        if (retainedUpload != null && retainedUpload != projectUpload) retainedUpload.close();
        if (settingsOpen) settingsPage();
        if (appearanceDialog != null) { appearanceDialog.bind(ui, theme, language, this::bindAppearanceAdditions); bindAppUpdates(); }
        if (pushSettingsDialog != null && (pushSettingsDialog.ui.dark != ui.dark || !pushSettingsDialog.ui.locale.equals(ui.locale))) {
            int scroll = pushSettingsDialog.scroll.getScrollY();
            pushSettingsDialog.setOnDismissListener(null);
            pushSettingsDialog.dismiss();
            pushSettingsDialog = null;
            showPushSettings();
            pushSettingsDialog.scroll.post(() -> { if (pushSettingsDialog != null) pushSettingsDialog.scroll.scrollTo(0, scroll); });
        }
        if (!settingsOpen && !routeLoginRequired && user != null && !inbox.active.isEmpty()) openPeople(inbox.active);
        updatePushView();
        monitor.setActive(foreground && settingsOpen);
        if (routeLoginRequired) return;
        if (workspaceData != null) bindWorkspaceData(false);
        if (workspaceEvents != null) startWorkspace();
        if (chatEvents != null) startChat();
    }

    private LinearLayout padded(int horizontal, int vertical) {
        LinearLayout view = ui.padded(horizontal, vertical);
        if (chatPresentation != null) chatPresentation.paint(view, snapshot ->
                view.setPadding(dp(horizontal), ui.chatSpacing(vertical), dp(horizontal), ui.chatSpacing(vertical)));
        return view;
    }

    private void gap(LinearLayout parent, int size) {
        View gap = ui.space(size); parent.addView(gap);
        if (chatPresentation != null) chatPresentation.paint(gap, snapshot -> {
            android.view.ViewGroup.LayoutParams at = gap.getLayoutParams();
            if (at != null && at.height != ui.chatSpacing(size)) { at.height = ui.chatSpacing(size); gap.setLayoutParams(at); }
        });
    }

    private String presentationLabel(String... parts) {
        return NativeLocalPresentation.compose(this, locale(), parts);
    }

    private TextView presentationText(String value, String role, String color) {
        TextView view = ui.text(value, 14, ui.text);
        ui.chatText(view, role, false);
        if (chatPresentation != null) chatPresentation.textColor(view, color);
        return view;
    }

    private Button presentationButton(String value, boolean accent, boolean quiet, Runnable click) {
        Button view = quiet ? ui.quietButton(value, click) : ui.button(value, accent, click);
        ui.chatText(view, "text.ui", false);
        if (chatPresentation != null) {
            chatPresentation.textColor(view, accent ? "onPrimary" : quiet ? "muted" : "text");
            chatPresentation.paint(view, snapshot -> {
                view.setPadding(dp(13), ui.chatSpacing(9), dp(13), ui.chatSpacing(9));
                view.setBackground(ui.states(accent ? ui.primary : quiet ? 0 : ui.soft, chatPresentation.corner(9), 0,
                        accent ? ui.primaryHover : ui.controlActive, accent ? ui.primary : quiet ? 0 : ui.soft));
            });
        }
        return view;
    }

    private LinearLayout toolbar(String title, Runnable back) {
        LinearLayout row = ui.toolbar(title, back);
        row.getChildAt(0).setContentDescription(tr("Back", "返回"));
        return row;
    }

    private void openSettings() {
        if (settingsServer() == null) { addServer(); return; }
        if (settingsOpen) return;
        closeAppearance();
        voicePermission = null;
        stopVoiceCapture();
        if (voicePlayer != null) voicePlayer.stop(VOICE_PREVIEW_KEY);
        closeVoiceQueueEditor();
        captureDraft();
        ui.dismissMenus();
        closePeople(false);
        settingsOpen = true;
        updatePushView();
        settingsPage();
        refreshDelegationPreferences();
        monitor.setActive(foreground);
    }

    private String appVersion() {
        try {
            return getPackageManager().getPackageInfo(getPackageName(), 0).versionName;
        } catch (android.content.pm.PackageManager.NameNotFoundException error) {
            throw new IllegalStateException("Cannot read installed app version", error);
        }
    }

    private void openAppearance() { openAppearance(null); }

    private void openAppearance(Integer returnScroll) {
        if (appearanceDialog != null) return;
        captureDraft(); closePeople();
        appearanceDialog = new NativeSettings(ui, theme, language, appVersion(), this::updatePreferences, this::closeAppearance);
        bindAppearanceAdditions(appearanceDialog.content.additions);
        bindAppUpdates();
        if (returnScroll != null) appearanceDialog.restorePosition(returnScroll, pushSettingsEntry);
        appearanceDialog.show();
    }

    private String delegationPreferencesScope() {
        return user == null || routeLoginRequired || restoringSession || client == null ? ""
                : authEpoch + "\n" + serverProfiles.selected + "\n" + user.optString("id");
    }

    private void updateDelegationSession(JSONObject profile) { updateDelegationSession(profile, true); }

    private void updateDelegationSession(JSONObject profile, boolean freshSessionCheck) {
        String previousScope = delegationPreferences.scope;
        boolean previousSupported = delegationPreferences.supported;
        boolean previousCheckCapability = delegationPreferences.checkCapability;
        delegationPreferences.context(delegationPreferencesScope());
        boolean supported = !delegationPreferences.scope.isEmpty() && Boolean.TRUE.equals(profile.opt("delegation_preferences_api"));
        boolean checkCapability = !freshSessionCheck && !delegationPreferences.scope.isEmpty();
        boolean changed = !previousScope.equals(delegationPreferences.scope)
                || previousSupported != supported
                || previousCheckCapability != checkCapability;
        if (!changed && (!supported || delegationPreferences.values != null || delegationPreferences.loading || delegationPreferences.saving)) {
            return;
        }
        delegationPreferences.capability(supported);
        // A retained session restores identity, but its capabilities may predate login or a server upgrade.
        if (checkCapability) delegationPreferences.checkCapability = true;
        bindDelegationSettings();
        if (checkCapability || (supported && delegationPreferences.values == null)) {
            refreshDelegationPreferences();
        }
    }

    private void bindAppearanceAdditions(LinearLayout body) {
        bindPushSettings(body);
    }

    private boolean delegationSettingsCurrent() {
        return settingsOpen && settingsDialog != null && delegationSettingsHost != null && newServer == null
                && serverProfiles.selected.equals(delegationSettingsHost.getTag());
    }

    private void bindDelegationSettings() {
        delegationPreferences.context(delegationPreferencesScope());
        if (delegationSettingsHost == null || settingsDialog == null) return;
        delegationSettingsHost.removeAllViews();
        boolean available = delegationSettingsCurrent() && delegationPreferences.supported;
        if (available) delegationSettingsHost.addView(new NativeDelegationPreferences.Content(delegationSettingsUi, delegationPreferences,
                this::saveDelegationPreference, this::refreshDelegationPreferences), new LinearLayout.LayoutParams(-1, -2));
        applyServerSettingsTab();
    }

    private void selectServerSettingsTab(String tab) {
        if (tab.equals(serverSettingsTab)) return;
        serverSettingsTab = tab;
        applyServerSettingsTab();
        if (settingsDialog != null) settingsDialog.resetScroll();
    }

    private void applyServerSettingsTab() {
        boolean showDelegation = delegationSettingsCurrent() && delegationPreferences.supported;
        if (!showDelegation) serverSettingsTab = "connection";
        if (serverSettingsTabsHost != null) {
            if (showDelegation) {
                if (serverSettingsTabs == null && delegationSettingsUi != null) {
                    serverSettingsTabsHost.removeAllViews();
                    serverSettingsTabs = new NativeTabs(delegationSettingsUi, delegationSettingsUi.t("Settings"), NativeTabs.Size.REGULAR);
                    serverSettingsTabs.addTab("connection", delegationSettingsUi.t("Connection"), () -> selectServerSettingsTab("connection"));
                    serverSettingsTabs.addTab("delegation", delegationSettingsUi.t("Delegation automation"), () -> selectServerSettingsTab("delegation"));
                    serverSettingsTabsHost.addView(serverSettingsTabs, new LinearLayout.LayoutParams(-1, -2));
                    gap(serverSettingsTabsHost, 16);
                }
                if (serverSettingsTabs != null) serverSettingsTabs.select(serverSettingsTab);
                serverSettingsTabsHost.setVisibility(View.VISIBLE);
            } else {
                serverSettingsTabsHost.removeAllViews();
                serverSettingsTabs = null;
                serverSettingsTabsHost.setVisibility(View.GONE);
            }
        }
        boolean delegationSelected = showDelegation && "delegation".equals(serverSettingsTab);
        if (serverConnectionPanel != null) serverConnectionPanel.setVisibility(delegationSelected ? View.GONE : View.VISIBLE);
        if (delegationSettingsHost != null) delegationSettingsHost.setVisibility(delegationSelected ? View.VISIBLE : View.GONE);
    }

    private void refreshDelegationPreferences() {
        if (!delegationSettingsCurrent()) return;
        delegationPreferences.context(delegationPreferencesScope());
        if (delegationPreferences.scope.isEmpty() || delegationPreferences.loading || delegationPreferences.saving) return;
        final String scope = delegationPreferences.scope;
        if (delegationPreferences.checkCapability) {
            delegationPreferences.loading = true; delegationPreferences.error = ""; bindDelegationSettings();
            api("/me", null, value -> {
                if (!scope.equals(delegationPreferencesScope())) return;
                delegationPreferences.loading = false;
                if (!(value instanceof JSONObject)) {
                    delegationPreferences.capability(false);
                    delegationPreferences.checkCapability = true;
                    bindDelegationSettings();
                    return;
                }
                JSONObject profile = (JSONObject) value;
                JSONObject account = profile.optJSONObject("user");
                if (account == null || !account.optString("id").equals(user.optString("id"))) {
                    delegationPreferences.capability(false); bindDelegationSettings(); return;
                }
                updateDelegationSession(profile);
            }, error -> {
                if (!scope.equals(delegationPreferencesScope())) return;
                delegationPreferences.capability(false);
                delegationPreferences.checkCapability = true;
                bindDelegationSettings(); toast(error);
            });
            return;
        }
        if (!delegationPreferences.supported) return;
        delegationPreferences.loading = true; delegationPreferences.error = ""; bindDelegationSettings();
        api("/delegation-preferences", null, value -> {
            if (!scope.equals(delegationPreferencesScope())) return;
            delegationPreferences.loading = false;
            try { delegationPreferences.values = NativeDelegationPreferences.Values.parse(value); }
            catch (Exception error) { delegationPreferences.error = ui.t("The server returned an invalid response"); }
            bindDelegationSettings();
        }, error -> {
            if (!scope.equals(delegationPreferencesScope())) return;
            delegationPreferences.loading = false; delegationPreferences.error = error.getMessage(); bindDelegationSettings();
        });
    }

    private void saveDelegationPreference(String field, boolean enabled) {
        delegationPreferences.context(delegationPreferencesScope());
        if (!delegationSettingsCurrent() || !delegationPreferences.supported || delegationPreferences.scope.isEmpty() || delegationPreferences.values == null
                || delegationPreferences.loading || delegationPreferences.saving) { bindDelegationSettings(); return; }
        final String scope = delegationPreferences.scope;
        JSONObject body = delegationPreferences.values.change(field, enabled);
        delegationPreferences.saving = true; delegationPreferences.error = ""; bindDelegationSettings();
        api("/delegation-preferences", body, value -> {
            if (!scope.equals(delegationPreferencesScope())) return;
            delegationPreferences.saving = false;
            try { delegationPreferences.values = NativeDelegationPreferences.Values.parse(value); }
            catch (Exception error) { delegationPreferences.error = ui.t("The server returned an invalid response"); }
            bindDelegationSettings();
        }, error -> {
            if (!scope.equals(delegationPreferencesScope())) return;
            delegationPreferences.saving = false; delegationPreferences.error = error.getMessage(); bindDelegationSettings();
        });
    }

    private void bindAppUpdates() {
        if (appearanceDialog == null) return;
        appearanceDialog.content.repository.setOnClickListener(view -> openBrowser("https://github.com/LarchLiu/spool"));
        if (appUpdates == null) return;
        LinearLayout container = appearanceDialog.content.updates;
        if (updateView == null || updateView.getParent() != container) {
            updateView = new NativeUpdateView(appearanceDialog.presentationUi(), appUpdates::check, appUpdates::download, () -> appUpdates.install(this), appUpdates::cancel);
            appearanceDialog.content.setUpdateView(updateView);
        }
        updateView.bind(appUpdates);
    }

    private void closeAppearance() {
        if (appearanceDialog == null) return;
        appearanceDialog.dismiss(); appearanceDialog = null;
        pushSettingsEntryStatus = null;
        pushSettingsEntry = null;
        updateView = null;
    }

    private void closeSettings() {
        if (newServer != null && connectionSettings != null) {
            ConnectionPlan plan = connectionSettings.plan();
            if ((!serverSettings.name.getText().toString().trim().isEmpty() || !plan.ordered(null).isEmpty() || !plan.autoSwitch || newServer.enabled)
                    && !persistNewServer(plan)) return;
        }
        if (settingsOpen && serverSettings != null) serverSettings.commitName();
        settingsOpen = false;
        newServer = null;
        pairingOwner = "";
        dismissSettingsDialog();
        serverSettings = null;
        serverDelete = null;
        connectionSettings = null;
        serverInput = null;
        connectionText = null;
        connectionHint = null;
        monitor.setActive(false);
        updatePushView();
        readSessionNotification();
        updateComposer();
    }

    private void cancelServerVersionRead() {
        if (serverVersionTimeout != null) main.removeCallbacks(serverVersionTimeout);
        serverVersionTimeout = null;
        if (serverVersionRead != null) serverVersionRead.cancel();
        serverVersionRead = null;
        serverVersionView = null;
        serverVersionClient = null;
        serverVersionPlan = null;
        serverVersionState = "";
    }

    private void refreshServerVersion() {
        if (!settingsOpen || serverSettings == null || settingsServer() == null) return;
        ServerProfiles.Server server = settingsServer();
        ServerRuntime runtime = serverRuntimes.get(server.id);
        ConnectionRouter.Candidate<Client> candidate = runtime == null ? null : runtime.candidate;
        Client captured = candidate == null ? null : candidate.client;
        ConnectionPlan plan = server.plan;
        boolean enabled = server.enabled;
        String state = serverConnectionState(server);
        if (serverVersionView == serverSettings && serverVersionClient == captured
                && serverVersionPlan == plan && serverVersionEnabled == enabled && serverVersionState.equals(state)
                && (serverVersionRead != null || serverVersionDone)) return;
        cancelServerVersionRead();
        serverVersionView = serverSettings;
        serverVersionClient = captured;
        serverVersionPlan = plan;
        serverVersionEnabled = enabled;
        serverVersionState = state;
        serverVersionDone = false;
        long token = serverSettings.beginVersionLoad();
        String id = server.id, loc = locale();
        if (!enabled || captured == null || !serverProfiles.entries.contains(server)
                || !(state.equals("connected") || state.equals("login"))) {
            serverSettings.bindVersion(token, id, "");
            serverVersionDone = true;
            return;
        }
        spoolnet.ReadRequest read = captured.newRead("/api/version", "", loc);
        serverVersionRead = read;
        serverVersionTimeout = () -> {
            if (serverVersionRead == read && serverVersionView == serverSettings && settingsOpen) {
                read.cancel(); serverVersionRead = null; serverVersionTimeout = null; serverVersionDone = true;
                serverSettings.bindVersion(token, id, "");
            }
        };
        main.postDelayed(serverVersionTimeout, 5000);
        io.execute(() -> {
            String version = "";
            try {
                Object response = decodeResponse(read.run());
                if (response instanceof JSONObject) version = ((JSONObject) response).optString("version");
            } catch (Exception ignored) { /* A version hint never changes connection health. */ }
            String result = version;
            main.post(() -> {
                if (serverVersionRead != read || serverVersionView != serverSettings || !settingsOpen
                        || settingsServer() != server || server.plan != plan || server.enabled != enabled
                        || runtime == null || runtime.candidate == null || runtime.candidate.client != captured
                        || !state.equals(serverConnectionState(server))) return;
                if (serverVersionTimeout != null) main.removeCallbacks(serverVersionTimeout);
                serverVersionTimeout = null; serverVersionRead = null; serverVersionDone = true;
                serverSettings.bindVersion(token, id, result);
            });
        });
    }

    private void dismissSettingsDialog() {
        cancelServerVersionRead();
        serverVersionView = null;
        serverVersionClient = null;
        serverVersionPlan = null;
        serverVersionState = "";
        serverVersionDone = false;
        if (serverTitlePresentationCleanup != null) { serverTitlePresentationCleanup.run(); serverTitlePresentationCleanup = null; }
        if (settingsDialog == null) return;
        settingsDialog.dismiss();
        settingsDialog = null;
        serverSettingsTabsHost = null;
        serverSettingsTabs = null;
        serverConnectionPanel = null;
        serverSettingsTab = "connection";
        delegationSettingsHost = null;
        delegationSettingsUi = null;
    }

    private void loginPage() {
        if (serverProfiles.active() == null) {
            LinearLayout page = padded(28, 28); page.setGravity(Gravity.CENTER);
            page.addView(ui.sidebarButton(this::openSidebar));
            page.addView(ui.logo(48)); gap(page, 20);
            page.addView(presentationText(ui.t("No servers yet."), "text.heading.md", "text")); gap(page, 16);
            page.addView(presentationButton(ui.t("Add server"), true, false, this::addServer));
            root.addView(page, new FrameLayout.LayoutParams(-1, -1));
            return;
        }
        NativeLogin login = new NativeLogin(ui, loginErrorText, busy,
                this::performLogin, this::openSettings);
        username = login.username;
        password = login.password;
        loginError = login.error;
        loginSubmit = login.submit;
        NativeUi.IconButton servers = ui.sidebarButton(this::openSidebar);
        LinearLayout.LayoutParams menu = new LinearLayout.LayoutParams(dp(32), dp(32)); menu.setMarginEnd(dp(10));
        login.brand.addView(servers, 0, menu);
        login.story.setPadding(dp(16), 0, dp(16), dp(25));
        login.presentation.padding(login.story, 0, 25);
        login.brand.setLayoutParams(new LinearLayout.LayoutParams(-1, dp(50) - dp(1)));
        LinearLayout.LayoutParams headline = (LinearLayout.LayoutParams) login.headline.getLayoutParams();
        headline.setMarginStart(dp(12)); headline.setMarginEnd(dp(12)); login.headline.setLayoutParams(headline);
        FrameLayout.LayoutParams preferences = (FrameLayout.LayoutParams) login.preferences.getLayoutParams();
        preferences.topMargin = (dp(50) - dp(1) - dp(32)) / 2; preferences.setMarginEnd(dp(16));
        login.preferences.setLayoutParams(preferences);
        root.addView(login, new FrameLayout.LayoutParams(-1, -1));
    }

    private void connectingPage() {
        NativeConnecting page = new NativeConnecting(ui, connectionMessage, this::retrySession, this::openSettings);
        connectingView = page;
        ServerRuntime runtime = serverRuntimes.get(serverProfiles.selected);
        page.bind(connectionMessage, connecting || routeSelecting || sessionCheckBusy || runtime != null && runtime.federationSignIn != null);
        FrameLayout.LayoutParams menu = new FrameLayout.LayoutParams(dp(32), dp(32), Gravity.TOP | Gravity.START);
        menu.topMargin = (dp(50) - dp(1) - dp(32)) / 2; menu.setMarginStart(dp(16));
        page.addView(ui.sidebarButton(this::openSidebar), menu);
        root.addView(page, new FrameLayout.LayoutParams(-1, -1));
    }

    private void updateConnectingPage() {
        ServerRuntime runtime = serverRuntimes.get(serverProfiles.selected);
        if (connectingView != null) connectingView.bind(connectionMessage, connecting || routeSelecting || sessionCheckBusy || runtime != null && runtime.federationSignIn != null);
        updateConnectionSettings(); renderNavigation();
    }

    private void retrySession() {
        if (serverProfiles.active() != null && serverProfiles.active().trusted()) { loginFromSidebar(); return; }
        if (connecting) return;
        if (connected && client != null) {
            connectionMessage = "";
            render();
            restoreSession(client, generation);
        } else connect(origin);
    }

    private void showLoginError(String message) {
        loginErrorText = message == null ? tr("Sign in failed", "登录失败") : message;
        if (loginError != null) {
            loginError.setText(loginErrorText);
            loginError.setVisibility(loginErrorText.isEmpty() ? View.GONE : View.VISIBLE);
        }
    }

    private void performLogin() {
        if (!connected || client == null) {
            showLoginError(tr("Connect to your server in Settings first.", "请先在设置中连接服务器。"));
            return;
        }
        String name = username.getText().toString().trim(), secret = password.getText().toString();
        if (name.isEmpty() || secret.isEmpty()) {
            showLoginError(tr("Enter username and password.", "请输入用户名和密码。"));
            return;
        }
        if (busy) return;
        busy = true;
        loginSubmit.setEnabled(false);
        loginSubmit.setText(ui.t("Signing in…"));
        final int token = generation, session = ++authEpoch;
        agentConfig.clearSave();
        final Client captured = client;
        final String loc = locale();
        JSONObject body = object("username", name, "password", secret);
        io.execute(
                () -> {
                    try {
                        JSONObject value = (JSONObject) request(captured, "/login", body, "", loc);
                        post(
                                token,
                                () -> {
                                    if (session != authEpoch) return;
                                    busy = false;
                                    JSONObject account = value.optJSONObject("user");
                                    if (routeLoginRequired && user != null && account != null && !user.optString("id").equals(account.optString("id"))) clearWorkspace();
                                    routeLoginRequired = false;
                                    if (connectionRouter != null) connectionRouter.cancel();
                                    routeSelecting = false;
                                    user = account;
                                    csrf = value.optString("csrf");
                                    federationTargets = value.optJSONArray("federation_targets");
                                    restoreServerWorkspace();
                                    // /login need not advertise /me capabilities. Verify lazily when it does not declare support.
                                    recordActiveSession(captured, value, Boolean.TRUE.equals(value.opt("delegation_preferences_api")));
                                    rememberServerName(serverProfiles.active(), value);
                                    loginErrorText = "";
                                    render();
                                    refreshWorkspace();
                                    startWorkspace();
                                });
                    } catch (Exception e) {
                        post(
                                token,
                                () -> {
                                    if (session != authEpoch) return;
                                    busy = false;
                                    loginErrorText = e.getMessage();
                                    showLoginError(loginErrorText);
                                    if (loginSubmit != null) {
                                        loginSubmit.setEnabled(true);
                                        loginSubmit.setText(tr("Enter workspace", "进入工作空间"));
                                    }
                                });
                    }
                });
    }

    private void publishInterfaces() {
        if (destroyed) return;
        final ConnectionMode mode = connectionMode;
        final List<ConnectionRouter<Client>> routers = new ArrayList<>();
        for (ServerRuntime runtime : serverRuntimes.values()) if (runtime.router != null) routers.add(runtime.router);
        connectionWorker.execute(
                () -> {
                    try {
                        if (mode == ConnectionMode.TAILSCALE || !routers.isEmpty()) Spoolnet.updateInterfaces(NetworkSnapshot.read(connectivity));
                        Client captured = client;
                        if (captured != null) captured.networkChanged();
                        for (ConnectionRouter<Client> router : routers) router.networkChanged();
                    } catch (Exception ignored) {
                        /* A later network callback retries. */
                    }
                });
    }

    private void relayDiscovered(String id, String addresses) {
        if (destroyed) return;
        for (ServerRuntime runtime : serverRuntimes.values()) {
            ConnectionRouter.Candidate<Client> current = runtime.candidate;
            if (current == null || current.endpoint.mode != ConnectionMode.RELAY) continue;
            try {
                if (!new RelayPairing(current.endpoint.origin).id.equals(id)) continue;
                connectionWorker.execute(() -> { try { current.client.setLANAddresses(addresses); } catch (Exception ignored) {} });
            } catch (IllegalArgumentException ignored) {}
        }
    }

    private void connect(String address) {
        ConnectionPlan plan = new ConnectionPlan(connectionMode == ConnectionMode.DIRECT ? address : connectionPlan.direct,
                connectionMode == ConnectionMode.TAILSCALE ? address : connectionPlan.tailscale,
                connectionMode == ConnectionMode.RELAY ? address : connectionPlan.relay, connectionPlan.selected, connectionPlan.autoSwitch);
        applyConnectionPlan(plan, null);
    }

    private ConnectionRouter<Client> routes() { connectionRouter = routes(serverProfiles.active()); return connectionRouter; }

    private ConnectionRouter<Client> routes(ServerProfiles.Server owner) {
        ServerRuntime runtime = serverRuntimes.computeIfAbsent(owner.id, key -> new ServerRuntime());
        if (runtime.router == null) runtime.router = new ConnectionRouter<>(
                connectionLanes.computeIfAbsent(owner.connectionID(), key -> ConnectionRouter.serialWorker(connectionWorker)),
                task -> main.post(task), new ConnectionRouter.Backend<Client>() {
            public Client open(ConnectionPlan.Endpoint endpoint) throws Exception {
                String directory = owner.directory(getNoBackupFilesDir(), endpoint.mode);
                return serverConnections.open(directory + "\0" + endpoint.origin, new ServerConnections.Factory<Client>() {
                    public Client device() throws Exception {
                        Client candidate;
                        if (endpoint.mode == ConnectionMode.DIRECT) candidate = Spoolnet.newDirectClient(directory, endpoint.origin);
                        else if (endpoint.mode == ConnectionMode.RELAY) {
                            candidate = owner.federationRelay ? Spoolnet.newFederationRelayClient(directory, endpoint.origin)
                                    : Spoolnet.newRelayClient(directory, endpoint.origin);
                            if (relayDiscovery != null) {
                                String local = relayDiscovery.addresses(new RelayPairing(endpoint.origin).id);
                                if (!local.isEmpty()) candidate.setLANAddresses(local);
                            }
                        } else {
                            Spoolnet.updateInterfaces(NetworkSnapshot.read(connectivity));
                            candidate = Spoolnet.newClientForDevice(directory, endpoint.origin, Build.MODEL);
                        }
                        return candidate;
                    }
                    public Client session(Client device) throws Exception {
                        return device.newSessionClient(owner.sessionDirectory(getNoBackupFilesDir()), owner.plan.direct, owner.plan.tailscale, owner.plan.relay);
                    }
                    public void close(Client candidate) { try { candidate.close(); } catch (Exception ignored) {} }
                });
            }
            public ConnectionRecovery.Snapshot health(Client candidate) throws Exception {
                JSONObject value = new JSONObject(candidate.health());
                return new ConnectionRecovery.Snapshot(value.optString("state", "Unknown"), value.optString("https", "Not checked"),
                        value.optString("problem"), value.optString("authURL"), value.optString("message"));
            }
            public ConnectionRouter.Session session(Client candidate) throws Exception {
                try {
                    JSONObject value = (JSONObject) request(candidate, "/me", null, "", locale());
                    JSONObject account = value.optJSONObject("user");
                    if (account == null || account.optString("id").isEmpty()) throw new IOException("Invalid session response");
                    return new ConnectionRouter.Session(account.optString("id"), value.toString());
                } catch (ApiFailure error) { if (error.status == 401) return null; throw error; }
            }
            public String login(Client candidate) throws Exception {
                return candidate.loginURL();
            }
            public void networkChanged(Client candidate) { candidate.networkChanged(); }
            public void close(Client candidate) { serverConnections.close(candidate); }
        });
        return runtime.router;
    }

    private void applyConnectionPlan(ConnectionPlan draft, ConnectionMode preferred) {
        if (serverProfiles.active() == null) return;
        ConnectionPlan validated;
        try {
            ConnectionMode selected = preferred == null ? draft.selected : preferred;
            for (ConnectionMode mode : ConnectionMode.values()) if (!draft.origin(mode).isEmpty()) {
                if (mode == ConnectionMode.RELAY && selected != ConnectionMode.RELAY) continue;
                try { if (mode == ConnectionMode.RELAY) new RelayPairing(draft.origin(mode)); else new OriginPolicy(draft.origin(mode)); }
                catch (Exception error) {
                    if (connectionSettings != null) connectionSettings.input(mode).setError(error.getMessage());
                    return;
                }
            }
            validated = (preferred == null ? draft : draft.select(preferred)).validated();
            if (validated.ordered(preferred).isEmpty()) throw new IllegalArgumentException(tr("Enter at least one HTTPS address.", "请至少填写一个 HTTPS 地址。"));
            if (preferred != null && validated.origin(preferred).isEmpty()) return;
        } catch (Exception error) { connectionMessage = error.getMessage(); updateConnectionSettings(); return; }
        if ((preferred == ConnectionMode.RELAY || preferred == null && validated.selected == ConnectionMode.RELAY)
                && !validated.relay.isEmpty() && new RelayPairing(validated.relay).invitation) {
            confirmDevicePairing(validated);
            return;
        }
        // A share may follow existing routes, but a newly configured endpoint has not been trusted for ADB.
        if (!sameConnectionAddresses(connectionPlan, validated)) {
            meetingCapture.disconnect(serverProfiles.selected);
            adbAvailability = null;
            stopAdbShare(); bindAdbSettings();
        }
        connectionPlan = connectionDraft = validated;
        shareConnectionPlan(serverProfiles.active(), validated);
        serverProfiles.active().enabled = true; saveServers();
        getPreferences(MODE_PRIVATE).edit().putString("directOrigin", validated.direct).putString("tailscaleOrigin", validated.tailscale)
                .putString("selectedNetwork", validated.selected.value).putBoolean("automaticConnections", validated.autoSwitch).apply();
        selectConnections(validated.selected, true);
    }

    private void confirmDevicePairing(ConnectionPlan plan) {
        if (devicePairingDialog != null && devicePairingDialog.isShowing()) return;
        ServerProfiles.Server owner = serverProfiles.active();
        if (owner == null) return;
        RelayPairing pairing = new RelayPairing(plan.relay);
        new NativePairingDialog(ui, pairing, () -> {
            if (destroyed || !owner.id.equals(serverProfiles.selected)) return;
            devicePairingDialog = new NativeDevicePairingDialog(ui, owner.directory(getNoBackupFilesDir(), ConnectionMode.RELAY), pairing, io, code -> {
                applyApprovedRelayPairing(owner, plan, code);
            });
            devicePairingDialog.show();
        }).show();
    }

    private void applyApprovedRelayPairing(ServerProfiles.Server owner, ConnectionPlan plan, String code) {
        if (destroyed || !owner.id.equals(serverProfiles.selected)) return;
        ConnectionPlan approved = new ConnectionPlan(plan.direct, plan.tailscale, code, ConnectionMode.RELAY, plan.autoSwitch);
        routes(owner).invalidate();
        routeSelecting = false;
        if (connectionSettings != null) connectionSettings.input(ConnectionMode.RELAY).setText(code);
        applyConnectionPlan(approved, ConnectionMode.RELAY);
        if (relayDiscovery != null) relayDiscovery.refresh();
    }

    private void selectConnections(ConnectionMode preferred, boolean manual) {
        if (routeSelecting || destroyed || !manual && (busy || pendingSend != null)) return;
        if (serverProfiles.active() == null || connectionPlan.ordered(preferred).isEmpty() || !serverProfiles.active().enabled) return;
        final ServerProfiles.Server owner = serverProfiles.active();
        if (owner.trusted() && !trustedProfileCurrent(owner)) return;
        final String serverID = owner.id;
        final ConnectionPlan selectedPlan = connectionPlan;
        ServerRuntime runtime = serverRuntimes.computeIfAbsent(serverID, key -> new ServerRuntime());
        runtime.selecting = true;
        connectionWanted = true; routeSelecting = true;
        main.removeCallbacks(connectionRetry);
        final String account = user == null ? "" : user.optString("id");
        final int sessionEpoch = runtime.sessionEpoch;
        if (client == null) {
            connecting = true; restoringSession = true;
            if (connectingView == null) render(); else updateConnectingPage();
        }
        else { updateConnectionSettings(); renderNavigation(); }
        routes().select(connectionPlan.candidates(preferred), account, manual, preferred != null || client == null, new ConnectionRouter.Listener<Client>() {
            public void replacing(Client previous) {
                stopServerFeed(runtime);
                runtime.candidate = null;
                if (!serverProfiles.selected.equals(serverID) || client != previous || destroyed) return;
                beginNetworkHandoff();
            }
            public void sampled(ConnectionPlan.Endpoint endpoint, ConnectionRecovery.Snapshot health, boolean signedIn) {
                if (destroyed) return;
                runtime.health.keySet().retainAll(selectedPlan.ordered(null));
                runtime.health.put(endpoint, health);
                String state = health.healthy() ? tr("Available", "可用")
                        : health.problem.equals("login") ? tr("Tailscale sign-in required", "需要登录 Tailscale")
                        : health.problem.equals("approval") ? tr("Device approval required", "等待设备批准") : tr("Unavailable", "不可用");
                runtime.states.put(endpoint.mode, state);
                if (!serverProfiles.selected.equals(serverID)) { renderNavigation(); return; }
                routeStates.put(endpoint.mode, health.healthy() ? tr("Available", "可用")
                        : health.problem.equals("login") ? tr("Tailscale sign-in required", "需要登录 Tailscale")
                        : health.problem.equals("approval") ? tr("Device approval required", "等待设备批准") : tr("Unavailable", "不可用"));
                if (endpoint.mode == ConnectionMode.TAILSCALE && !health.authURL.isEmpty()) authURL = health.authURL;
                updateConnectionSettings();
            }
            public void selected(ConnectionRouter.Candidate<Client> sample) {
                runtime.selecting = false;
                if (destroyed) return;
                boolean currentSession = runtime.sessionEpoch == sessionEpoch;
                ConnectionRouter.Candidate<Client> candidate = runtime.recordSample(sample, currentSession);
                if (currentSession && candidate.session != null) try { rememberServerName(owner, new JSONObject(candidate.session.json)); }
                catch (Exception ignored) {}
                if (!serverProfiles.selected.equals(serverID)) {
                    if (currentSession && candidate.sessionChecked) {
                        if (candidate.session == null) forgetAccount(owner);
                        else try { rememberAccount(owner, new JSONObject(candidate.session.json).optJSONObject("user")); }
                        catch (Exception ignored) {}
                    }
                    syncServerFeed(owner); renderNavigation(); return;
                }
                routeSelecting = false; nextRouteProbe = android.os.SystemClock.elapsedRealtime() + 30000;
                adoptConnection(candidate, currentSession && candidate.sessionChecked);
            }
            public void unavailable() {
                runtime.selecting = false;
                if (destroyed || !serverProfiles.selected.equals(serverID)) return;
                routeSelecting = false; nextRouteProbe = android.os.SystemClock.elapsedRealtime() + 30000;
                connectionMessage = tr("No other signed-in connection is available. Use an entry below to sign in.", "暂无其他已登录的可用连接，可选择下方入口登录。");
                if (client == null) {
                    connecting = false; busy = false;
                    if (connectingView == null) render(); else updateConnectingPage();
                    if (foreground && connectionWanted) main.postDelayed(connectionRetry, Math.min(30000, 2000L << Math.min(4, connectionStartAttempts++)));
                } else { updateConnectionSettings(); renderNavigation(); }
            }
        });
    }

    private void beginNetworkHandoff() {
        finishFederation();
        // The draft was cleared when it was sent to the queue, and its answer will not arrive.
        final boolean unanswered = delivering() && deliveringDraft || voiceSend != null;
        interruptVoiceSend();
        saveServerWorkspace(false); closeDesktop(); stopStreams();
        for (Delivery delivery : localDeliveries) if (delivery.status.equals("sending")) delivery.status = "failed";
        ++generation; ++authEpoch; sessionCheckBusy = false;
        monitor.stop(); recovery.stop();
        client = null; connected = false; connecting = true;
        if (pendingSend != null || unanswered) {
            goalError = unknownSendStatus();
            pendingSend = null;
        }
        busy = true; updateComposer(); updateConnectionSettings(); renderNavigation();
    }

    private void adoptConnection(ConnectionRouter.Candidate<Client> candidate) {
        adoptConnection(candidate, candidate.sessionChecked);
    }

    private void adoptConnection(ConnectionRouter.Candidate<Client> candidate, boolean freshSessionCheck) {
        connectionWanted = true;
        ServerRuntime selectedRuntime = serverRuntimes.get(serverProfiles.selected);
        boolean trustedSigningIn = selectedRuntime != null && selectedRuntime.federationSignIn != null;
        if (client == candidate.client) {
            if (freshSessionCheck) {
                if (candidate.session == null && (user != null || hasWorkspaceCache())
                        && federationEnrollment == null && !trustedSigningIn) {
                    forgetAccount(); stopStreams(); clearWorkspace(); render();
                } else if (candidate.session != null && user != null && !routeLoginRequired && !restoringSession
                        && user.optString("id").equals(candidate.session.userID)) {
                    try {
                        JSONObject value = new JSONObject(candidate.session.json);
                        federationTargets = value.optJSONArray("federation_targets");
                        updateDelegationSession(value);
                        JSONObject asr = value.optJSONObject("asr");
                        if (asr != null) {
                            setASRCapability(asr);
                            updateComposer();
                        }
                    } catch (Exception ignored) {}
                }
            }
            acceptConnectionHealth(client, generation, candidate.health, candidate.health.healthy());
            updateConnectionSettings(); return;
        }
        final boolean interruptedVoice = voiceSend != null;
        interruptVoiceSend();
        saveServerWorkspace(false); closeDesktop(); stopStreams();
        final boolean retained = user != null;
        for (Delivery delivery : localDeliveries) if (delivery.status.equals("sending")) delivery.status = "failed";
        ++generation; ++authEpoch; sessionCheckBusy = false;
        monitor.stop(); recovery.stop();
        client = candidate.client; origin = candidate.endpoint.origin; connectionMode = candidate.endpoint.mode;
        connected = false; connecting = true; connectionInfo = null; routeFailures = 0;
        getPreferences(MODE_PRIVATE).edit().putString("serverOrigin", origin).putString("connectionMode", connectionMode.value).apply();
        if (pendingSend != null || interruptedVoice) {
            goalError = unknownSendStatus();
            pendingSend = null;
        }
        busy = false;
        routeLoginRequired = false;
        federationTargets = null;
        if (candidate.sessionChecked && candidate.session == null) {
            if (!trustedSigningIn) forgetAccount();
            clearWorkspaceData(true);
        }
        JSONObject asr = null;
        JSONObject delegationProfile = null;
        if (retained && candidate.session != null && user.optString("id").equals(candidate.session.userID)) {
            try {
                JSONObject value = new JSONObject(candidate.session.json);
                user = value.optJSONObject("user"); csrf = value.optString("csrf");
                federationTargets = value.optJSONArray("federation_targets");
                asr = value.optJSONObject("asr");
                delegationProfile = value;
            } catch (Exception error) { routeLoginRequired = true; csrf = ""; }
            restoringSession = false;
        } else if (retained) {
            // 网络不可用不等于会话失效；等待 /me 核对后再恢复访问。
            routeLoginRequired = true; restoringSession = !candidate.sessionChecked; csrf = "";
        } else {
            routeLoginRequired = false; restoringSession = true;
            if (candidate.session != null) try {
                JSONObject value = new JSONObject(candidate.session.json);
                user = value.optJSONObject("user"); csrf = value.optString("csrf");
                federationTargets = value.optJSONArray("federation_targets");
                asr = value.optJSONObject("asr");
                delegationProfile = value;
                restoringSession = false;
                restoreServerWorkspace();
            } catch (Exception ignored) {}
        }
        setASRCapability(asr);
        if (delegationProfile != null) updateDelegationSession(delegationProfile, freshSessionCheck);
        else { delegationPreferences.reset(); bindDelegationSettings(); }
        final int token = generation;
        if (connectionMode != ConnectionMode.DIRECT) monitor.start(client::connectionInfo, snapshot -> {
            if (generation != token) return;
            try { connectionInfo = snapshot == null ? null : new JSONObject(snapshot); } catch (Exception ignored) { connectionInfo = null; }
            updateConnectionSettings();
        });
        render();
        acceptConnectionHealth(client, token, candidate.health, candidate.health.healthy());
        watchConnection(token, client);
        if (user != null && !routeLoginRequired) { refreshWorkspace(); startWorkspace(); startChat(); }
    }

    private void retryConnectionStart() {
        if (foreground && connectionWanted && !destroyed && client == null && !routeSelecting) selectConnections(connectionPlan.autoSwitch ? null : connectionPlan.selected, false);
    }

    private void probeAlternate(ConnectionRecovery.Snapshot health) {
        if (!connectionPlan.autoSwitch || !connectionWanted || routeSelecting || connectionPlan.ordered(null).size() < 2) return;
        if (health.healthy() || health.problem.equals("login") || health.problem.equals("approval")) { routeFailures = 0; return; }
        if (health.problem.equals("starting") && android.os.SystemClock.elapsedRealtime() < nextRouteProbe) return;
        routeFailures++;
        if (routeFailures < 2 || android.os.SystemClock.elapsedRealtime() < nextRouteProbe && routeFailures != 2) return;
        selectConnections(null, false);
    }

    private void enrollTailscale() {
        if (serverProfiles.active() == null) return;
        try {
            String address = connectionDraft.validated().tailscale;
            if (address.isEmpty()) return;
            if (client == null || connectionMode != ConnectionMode.TAILSCALE || !origin.equals(address)) {
                applyConnectionPlan(connectionDraft, ConnectionMode.TAILSCALE); return;
            }
            routes().login(new ConnectionPlan.Endpoint(ConnectionMode.TAILSCALE, address), url -> {
                authURL = url;
                if (OriginPolicy.isLoginURL(url)) openBrowser(url);
                recovery.checkNow();
            }, error -> { connectionMessage = networkMessage = error.getMessage(); updateConnectionSettings(); });
        } catch (Exception error) { connectionMessage = networkMessage = error.getMessage(); updateConnectionSettings(); }
    }

    private void watchConnection(int token, Client captured) {
        final ConnectionMode mode = connectionMode;
        recovery.start(new ConnectionRecovery.Source() {
            public boolean online() { return NetworkSnapshot.online(connectivity, mode); }
            public ConnectionRecovery.Snapshot check() throws Exception {
                JSONObject value = new JSONObject(captured.health());
                return new ConnectionRecovery.Snapshot(value.optString("state", "Unknown"),
                        value.optString("https", "Not checked"), value.optString("problem"),
                        value.optString("authURL"), value.optString("message"));
            }
            public void refreshNetwork() throws Exception {
                if (mode == ConnectionMode.TAILSCALE) Spoolnet.updateInterfaces(NetworkSnapshot.read(connectivity));
                captured.networkChanged();
            }
            public void reconnect() throws Exception { captured.reconnect(); }
            public void login() throws Exception { captured.login(); }
            public long responseAgeMillis() { return captured.responseAgeMillis(); }
            public ConnectionRecovery.Subscription subscribe(Runnable changed) throws Exception {
                if (mode != ConnectionMode.TAILSCALE) return null;
                EventStream subscription = captured.subscribeStatus((kind, data) -> changed.run());
                return subscription == null ? null : subscription::close;
            }
        }, (value, available) -> {
            if (destroyed || generation != token || client != captured) return;
            acceptConnectionHealth(captured, token, value, available);
        });
    }

    private void acceptConnectionHealth(Client captured, int token, ConnectionRecovery.Snapshot value, boolean available) {
        ServerRuntime runtime = serverRuntimes.get(serverProfiles.selected);
        if (runtime != null) runtime.health.put(new ConnectionPlan.Endpoint(connectionMode, origin), value);
        if (runtime != null && runtime.candidate != null && runtime.candidate.client == captured) {
            ConnectionRouter.Candidate<Client> previous = runtime.candidate;
            runtime.candidate = new ConnectionRouter.Candidate<>(previous.endpoint, captured, value, previous.session, previous.sessionChecked);
        }
        boolean recovered = !connected && available;
        if (recovered) revalidatePushOnReconnect(serverProfiles.selected);
        connected = available;
        connecting = !value.healthy() && !value.problem.equals("endpoint");
        tailnetState = value.state;
        httpsState = value.https;
        authURL = value.authURL;
        connectionMessage = value.message == null ? "" : value.message;
        if (value.problem.equals("offline")) connectionMessage = tr("Waiting for network", "等待网络恢复");
        else if (value.problem.equals("network") || value.problem.equals("status") || value.problem.equals("starting"))
            connectionMessage = presentationLabel(tr("Reconnecting…", "正在重连…"), connectionMessage.isEmpty() ? "" : "\n", connectionMessage);
        networkMessage = connectionMessage;
        updateConnectionSettings();
        renderNavigation();
        if (restoringSession && !value.healthy()) updateConnectingPage();
        if (foreground && federationEnrollment != null && !federationEnrollment.settingsShown
                && federationEnrollment.endpoint.equals(new ConnectionPlan.Endpoint(connectionMode, origin))
                && (value.problem.equals("login") || value.problem.equals("approval"))) {
            federationEnrollment.settingsShown = true;
            openSettings();
            if (connectionSettings != null) connectionSettings.show(ConnectionMode.TAILSCALE);
        }
        probeAlternate(value);
        if (!value.healthy()) {
            if (definitiveConnectionFailure(value)) clearWorkspaceNavigation();
            return;
        }
        if (runtime != null && runtime.candidate != null && runtime.candidate.sessionChecked && runtime.candidate.session == null
                && !sessionCheckBusy && startTrustedSignIn(serverProfiles.active(), false)) return;
        if (restoringSession) restoreSession(captured, token);
        else if (routeLoginRequired) return;
        else if (recovered && user != null) {
            resumeWorkspace();
            if (chatEvents != null) chatEvents.stop();
            startChat();
        }
    }

    private void adoptRestoredSession(Client captured, JSONObject result, JSONObject account) {
        federationEnrollment = null;
        sessionCheckBusy = false;
        restoringSession = false; routeLoginRequired = false;
        user = account;
        csrf = result.optString("csrf");
        federationTargets = result.optJSONArray("federation_targets");
        rememberAccount(serverProfiles.active(), account);
        rememberServerName(serverProfiles.active(), result);
        restoreServerWorkspace();
        recordActiveSession(captured, result);
        render();
        refreshWorkspace();
        startWorkspace();
    }

    private static final class AutomaticFederationSource {
        final ServerProfiles.Server server;
        final ServerRuntime runtime;
        final Client client;
        final String account, csrf;
        AutomaticFederationSource(ServerProfiles.Server server, ServerRuntime runtime, Client client, String account, String csrf) {
            this.server = server; this.runtime = runtime; this.client = client; this.account = account; this.csrf = csrf;
        }

        boolean current() { return currentProfile() != null; }
        String accountKey() { return NativeFederation.accountKey(account, csrf); }

        JSONObject currentProfile() {
            ConnectionRouter.Candidate<Client> candidate = runtime.candidate;
            if (!server.enabled || candidate == null || candidate.client != client || candidate.session == null
                    || !candidate.session.userID.equals(account) || !server.plan.origin(candidate.endpoint.mode).equals(candidate.endpoint.origin)) return null;
            try {
                JSONObject profile = new JSONObject(candidate.session.json);
                return csrf.equals(profile.optString("csrf")) ? profile : null;
            } catch (Exception ignored) { return null; }
        }

        boolean offers(String target) {
            JSONObject profile = currentProfile();
            return profile != null && NativeFederation.parse(profile.opt("federation_targets")).stream().anyMatch(peer -> peer.id.equals(target));
        }
    }

    private AutomaticFederationSource federationSource(ServerProfiles.Server server) {
        if (server == null || !server.enabled || server.trusted()) return null;
        ServerRuntime runtime = serverRuntimes.get(server.id);
        ConnectionRouter.Candidate<Client> candidate = runtime == null ? null : runtime.candidate;
        if (candidate == null || candidate.session == null || !server.plan.origin(candidate.endpoint.mode).equals(candidate.endpoint.origin)) return null;
        try {
            JSONObject profile = new JSONObject(candidate.session.json);
            JSONObject account = profile.getJSONObject("user");
            String auth = profile.optString("csrf");
            if (!auth.isEmpty() && account.optString("source_server_id").isEmpty())
                return new AutomaticFederationSource(server, runtime, candidate.client, candidate.session.userID, auth);
        } catch (Exception ignored) { /* No verified local account. */ }
        return null;
    }

    private static final class FederationEnrollment {
        final AutomaticFederationSource source;
        final String target;
        final ConnectionPlan.Endpoint endpoint;
        final boolean requirePublishedMode;
        boolean settingsShown;
        FederationEnrollment(AutomaticFederationSource source, String target, ConnectionPlan.Endpoint endpoint, boolean requirePublishedMode) {
            this.source = source; this.target = target; this.endpoint = endpoint; this.requirePublishedMode = requirePublishedMode;
        }
    }

    private boolean federationAuthorized(AutomaticFederationSource source, String target, ConnectionMode mode,
                                         String address, String language, boolean requirePublishedMode) throws Exception {
        JSONObject profile = (JSONObject) decodeResponse(source.client.request("GET", "/api/me", "", "", language));
        JSONObject account = profile.getJSONObject("user");
        Object id = account.opt("id"), csrf = profile.opt("csrf"), from = account.opt("source_server_id");
        if (!(id instanceof String) || ((String) id).isEmpty() || !(csrf instanceof String) || ((String) csrf).isEmpty()
                || from != null && !(from instanceof String)) throw new IOException("Invalid session response");
        if (!source.account.equals(id) || !source.csrf.equals(csrf)) throw new IOException("Source session changed");
        if (from != null && !((String) from).isEmpty()) return false;
        JSONArray peers = (JSONArray) decodeResponse(source.client.request("GET", "/api/federation/targets", "", "", language));
        return NativeFederation.authorizedRoute(peers, target, mode, address, requirePublishedMode);
    }

    private boolean startAutomaticFederation(Client destination, int token) {
        if (token != generation || client != destination) return false;
        return startTrustedSignIn(serverProfiles.active(), federationEnrollment != null);
    }

    /** A confirmed 401 on an existing trusted profile can recover without selecting its tab. */
    private boolean startTrustedSignIn(ServerProfiles.Server server, boolean explicit) {
        if (!foreground || destroyed || server == null || !server.enabled || !server.trusted() || !trustedProfileCurrent(server)) return false;
        ServerRuntime runtime = serverRuntimes.get(server.id);
        ConnectionRouter.Candidate<Client> candidate = runtime == null ? null : runtime.candidate;
        if (candidate == null || !candidate.health.healthy() || !candidate.sessionChecked || candidate.session != null) return false;
        if (runtime.federationSignIn != null) return true;
        long now = android.os.SystemClock.elapsedRealtime();
        if (!explicit && runtime.lastFederationAttempt != 0 && now - runtime.lastFederationAttempt < 30000) return false;
        ServerProfiles.Server sourceServer = serverProfiles.entries.stream().filter(source -> source.id.equals(server.federationSource)).findFirst().orElse(null);
        AutomaticFederationSource owner = federationSource(sourceServer);
        if (owner == null) return false;
        final FederationEnrollment enrollment = server == serverProfiles.active() && federationEnrollment != null ? federationEnrollment
                : new FederationEnrollment(owner, server.federationTarget, candidate.endpoint, false);
        if (!enrollment.target.equals(server.federationTarget) || !enrollment.source.accountKey().equals(server.federationAccount)
                || !enrollment.endpoint.equals(candidate.endpoint) || !server.plan.origin(candidate.endpoint.mode).equals(candidate.endpoint.origin)) return false;
        final ConnectionPlan plan = server.plan;
        final int epoch = runtime.sessionEpoch;
        final Object attempt = new Object();
        final String language = locale();
        runtime.federationSignIn = attempt;
        runtime.lastFederationAttempt = Math.max(1, now);
        if (server == serverProfiles.active() && client == candidate.client) {
            federationEnrollment = null;
            sessionCheckBusy = true; restoringSession = true;
            sessionCheckGeneration = generation; sessionCheckAuth = authEpoch;
        }
        updateConnectingPage();
        io.execute(() -> {
            spoolnet.FederationSession result = null;
            try {
                if (federationAuthorized(enrollment.source, enrollment.target, candidate.endpoint.mode, candidate.endpoint.origin, language, enrollment.requirePublishedMode))
                    result = enrollment.source.client.prepareFederatedSession(candidate.client, enrollment.target, enrollment.source.account, language);
            } catch (Exception ignored) { /* Leave the trusted retry action available. */ }
            spoolnet.FederationSession exchange = result;
            main.post(() -> {
                if (runtime.federationSignIn != attempt) return;
                runtime.federationSignIn = null;
                boolean selected = server == serverProfiles.active() && client == candidate.client;
                boolean current = !destroyed && foreground && server.enabled && server.plan == plan && serverProfiles.entries.contains(server)
                        && serverRuntimes.get(server.id) == runtime && runtime.sessionEpoch == epoch && runtime.candidate != null
                        && runtime.candidate.client == candidate.client && runtime.candidate.endpoint.equals(candidate.endpoint) && runtime.candidate.session == null
                        && federationOwnerCurrent(enrollment.source, enrollment.target) && trustedProfileCurrent(server);
                if (selected) { sessionCheckBusy = false; restoringSession = false; }
                if (current && exchange != null) {
                    try {
                        JSONObject profile = new JSONObject(exchange.activate());
                        JSONObject account = profile.getJSONObject("user");
                        ++runtime.sessionEpoch;
                        runtime.candidate = new ConnectionRouter.Candidate<>(candidate.endpoint, candidate.client, runtime.candidate.health,
                                new ConnectionRouter.Session(account.getString("id"), profile.toString()));
                        rememberAccount(server, account);
                        rememberServerName(server, profile);
                        if (selected) adoptRestoredSession(candidate.client, profile, account);
                        else { syncServerFeed(server); renderNavigation(); }
                        return;
                    } catch (Exception ignored) { /* A changed session cannot be activated. */ }
                }
                if (destroyed) return;
                if (selected) { connectionMessage = ui.t("Could not sign in. Try again."); render(); }
                else renderNavigation();
            });
        });
        return true;
    }

    private void restoreSession(Client captured, int token) {
        ServerRuntime runtime = serverRuntimes.get(serverProfiles.selected);
        if (runtime != null && runtime.federationSignIn != null && runtime.candidate != null && runtime.candidate.client == captured) {
            sessionCheckBusy = true; restoringSession = true;
            updateConnectingPage(); return;
        }
        final int session = authEpoch;
        if (sessionCheckBusy && sessionCheckGeneration == token && sessionCheckAuth == session) return;
        sessionCheckBusy = true;
        sessionCheckGeneration = token; sessionCheckAuth = session;
        updateConnectingPage();
        final String loc = locale();
        io.execute(
                () -> {
                    if (token != generation || session != authEpoch || destroyed) return;
                    try {
                        JSONObject result = (JSONObject) request(captured, "/me", null, "", loc);
                        JSONObject account = result.optJSONObject("user");
                        if (account == null || account.optString("id").isEmpty()) throw new IOException("Invalid session response");
                        post(
                                token,
                                () -> {
                                    if (session != authEpoch) return;
                                    if (user != null && !user.optString("id").equals(account.optString("id"))) clearWorkspace();
                                    adoptRestoredSession(captured, result, account);
                                });
                    } catch (Exception e) {
                        post(
                                token,
                                () -> {
                                    if (session != authEpoch) return;
                                    sessionCheckBusy = false;
                                    if (e instanceof ApiFailure && ((ApiFailure) e).status == 401) {
                                        // Invalidate the rejected session before any asynchronous federation work.
                                        forgetAccount();
                                        stopStreams();
                                        FederationEnrollment enrollment = federationEnrollment;
                                        clearWorkspace();
                                        federationEnrollment = enrollment;
                                        if (startAutomaticFederation(captured, token)) { render(); return; }
                                        render();
                                    } else {
                                        connectionMessage = e.getMessage();
                                        updateConnectingPage();
                                    }
                                });
                    }
                });
    }

    private void connectionFailed(Exception e) {
        connecting = false;
        connectionMessage = networkMessage = e.getMessage();
        if (httpsState.equals("Checking")) httpsState = "Failed";
        clearWorkspaceNavigation();
        if (restoringSession && connectingView != null) updateConnectingPage();
        else if (restoringSession) render();
        else updateConnectionSettings();
    }

    private void disconnect() {
        if (serverProfiles.active() == null) return;
        unsubscribePush(serverProfiles.active());
        meetingCapture.disconnect(serverProfiles.selected);
        rememberAccount();
        saveServerWorkspace(true);
        connectionWanted = false; routeSelecting = false; routeLoginRequired = false;
        serverProfiles.active().enabled = false; saveServers();
        ServerRuntime runtime = serverRuntimes.get(serverProfiles.selected);
        stopServerFeed(runtime);
        if (runtime != null) { runtime.candidate = null; runtime.selecting = false; }
        main.removeCallbacks(connectionRetry);
        if (connectionRouter != null) connectionRouter.stop();
        ++generation;
        monitor.stop();
        recovery.stop();
        stopStreams();
        clearWorkspace(false);
        restoreServerWorkspace();
        Client captured = client;
        final boolean routed = connectionRouter != null;
        client = null;
        connectionWorker.execute(
                () -> {
                    if (captured != null && !routed)
                        try {
                            captured.close();
                        } catch (Exception ignored) {
                        }
                });
        connected = false;
        connecting = false;
        authURL = "";
        tailnetState = "Disconnected";
        httpsState = "Not checked";
        connectionInfo = null;
        connectionMessage = networkMessage = "";
        settingsOpen = true;
        render();
    }

    private void clearWorkspace() { clearWorkspace(true); }

    private void clearWorkspace(boolean forget) { clearWorkspace(forget, false); }

    private void clearWorkspace(boolean forget, boolean preserveAdb) {
        if (ui != null) ui.intelligentUI.reset();
        finishFederation();
        federationEnrollment = null;
        ++authEpoch;
        user = null;
        delegationPreferences.reset();
        bindDelegationSettings();
        federationTargets = null;
        routeLoginRequired = false;
        restoringSession = false;
        sessionCheckBusy = false;
        csrf = "";
        clearWorkspaceData(forget, preserveAdb);
    }

    /** Detach the visible workspace without altering a freshly validated server login. */
    private void clearWorkspaceData(boolean forget) { clearWorkspaceData(forget, false); }

    private void clearWorkspaceData(boolean forget, boolean preserveAdb) {
        agentConfig.clearSave();
        meetingPermission = null;
        if (forget) meetingCapture.revoke(serverProfiles.selected, "");
        closeLocalRecordings();
        closeProjectPlugin();
        modelSelectionMemory.clear();
        closeChatMenu();
        chatActionPending = "";
        if (forget) discardServerWorkspace(serverProfiles.selected);
        workspaceUserID = ""; workspaceCached = false;
        if (sidebar != null && !sidebarPageDeferred) sidebar.deactivate();
        closeDesktop();
        setDesktopAvailable(false);
        setASRCapability(null);
        closeVoiceQueueEditor();
        resetVoicePlayer();
        discardVoiceSends();
        closeAdbDialog();
        // A tab switch retains the server's share; clearing its login still stops it.
        adbAvailability = null;
        adbPermissionSession = -1;
        if (!preserveAdb) stopAdbShare();
        bindAdbSettings();
        if (workspaceData != null) workspaceData.stop();
        agentsInitialized = false;
        if (chatRefresh != null) chatRefresh.stop();
        if (fileBrowser != null) fileBrowser.deactivate();
        closeProjectUpload();
        fileBrowser = null;
        if (fileState != null) fileState.closeWeb();
        fileState = null;
        if (forget) avatarImages.clear();
        fileImages.clear();
        syntax.clear();
        closeImagePreview();
        pendingDownload = null;
        closeActiveDownload();
        if (downloadToast != null) downloadToast.cancel();
        downloading = false;
        downloadRequest++;
        ++selectionEpoch;
        chat = null;
        chatID = "";
        projectID = "";
        busy = false;
        pendingSend = null;
        optimisticSend = null;
        localDeliveries.clear();
        stoppingTurns.clear();
        goalNotice = goalError = "";
        discardComposerDrafts();
        editedQueueDrafts.clear();
        activityStates.clear();
        sidebarState.reset();
        sessionNotifications.clear();
        inbox.reset();
        pendingGroups.clear();
        peopleBounds = null;
        stopHistory();
        historyScrollState.select("");
        projects = new JSONArray();
        chats = new JSONArray();
        agents = new JSONArray();
        profiles = new JSONArray();
        profileCache.clear();
        navigation.reset();
        presence = new JSONArray();
        presenceScope = "";
        presenceStale = false;
        groups = new JSONArray();
        invalidatePermissions();
        closeAvatarPicker();
        closePeople();
    }

    /** A rejected endpoint clears fetched navigation, while local drafts remain available for retry. */
    private void clearWorkspaceNavigation() {
        if (!workspaceCached && projects.length() == 0 && chats.length() == 0) return;
        stopStreams();
        projects = new JSONArray(); chats = new JSONArray(); workspaceCached = false;
        pushNavigationEpoch = -1;
        navigation.reset();
        ServerWorkspace state = serverWorkspaces.get(serverProfiles.selected);
        if (state != null) { state.projects = projects; state.chats = chats; state.cached = false; state.navigation.reset(); }
        updateComposer();
    }

    private boolean definitiveConnectionFailure(ConnectionRecovery.Snapshot current) {
        return !routeSelecting && definitiveConnectionFailure(connectionPlan, serverRuntimes.get(serverProfiles.selected),
                new ConnectionPlan.Endpoint(connectionMode, origin), current);
    }

    private boolean definitiveConnectionFailure(ConnectionPlan plan, ServerRuntime runtime, ConnectionPlan.Endpoint currentEndpoint,
                                                ConnectionRecovery.Snapshot current) {
        if (!current.problem.equals("endpoint") || runtime != null && runtime.selecting) return false;
        for (ConnectionPlan.Endpoint endpoint : plan.candidates(null)) {
            ConnectionRecovery.Snapshot sample = endpoint.equals(currentEndpoint) ? current
                    : runtime == null ? null : runtime.health.get(endpoint);
            if (sample == null || !sample.problem.equals("endpoint")) return false;
        }
        return true;
    }

    private void expire() {
        forgetAccount();
        stopStreams();
        clearWorkspace();
        loginErrorText = tr("Your session expired. Sign in again.", "会话已过期，请重新登录。");
        render();
    }

    private void logout() {
        meetingCapture.revoke(serverProfiles.selected, "");
        if (projectPluginWindow instanceof NativeMeetingWindow) closeProjectPlugin();
        api(
                "/logout",
                object(),
                value -> {
                    forgetAccount();
                    ServerRuntime runtime = serverRuntimes.get(serverProfiles.selected);
                    if (runtime != null) runtime.candidate = null;
                    stopStreams();
                    clearWorkspace();
                    render();
                });
    }

    private LinearLayout card(String title) {
        LinearLayout view = padded(16, 16);
        view.setBackground(ui.background(ui.sidebar, 12, true));
        if (chatPresentation != null) chatPresentation.paint(view, snapshot ->
                view.setBackground(ui.background(ui.sidebar, Math.round(chatPresentation.corner(12)), true)));
        view.addView(presentationText(title, "text.heading.sm", "text"));
        gap(view, 12);
        return view;
    }

    private void settingsPage() {
        boolean dark = theme.equals("dark") || theme.equals("system")
                && (getResources().getConfiguration().uiMode & Configuration.UI_MODE_NIGHT_MASK) == Configuration.UI_MODE_NIGHT_YES;
        NativeUi settingsUi = new NativeUi(this, dark, locale());
        // 临时样式对象只提供快照来源；设置窗口自身创建独立 session，不借聊天度量。
        settingsUi.inherit(ui);
        ServerProfiles.Server server = settingsServer();
        if (server == null) return;
        if (settingsDialog != null && connectionSettings != null && settingsDialog.matchesAppearance(settingsUi)
                && server.id.equals(settingsDialog.content.getTag())) {
            bindServerSettings(settingsUi, server);
            bindDelegationSettings();
            updateConnectionSettings();
            return;
        }
        boolean sameServer = settingsDialog != null && connectionSettings != null && server.id.equals(settingsDialog.content.getTag());
        if (!sameServer) serverSettingsTab = "connection";
        ConnectionPlan plan = sameServer ? connectionSettings.plan() : newServer == server ? server.plan : connectionDraft;
        String name = sameServer ? serverSettings.name.getText().toString() : server.name;
        ConnectionMode visible = plan.selected;
        if (sameServer) for (ConnectionMode mode : ConnectionMode.values())
            if (connectionSettings.tabs.button(mode.value).isSelected()) visible = mode;
        if (serverSettings != null) serverSettings.name.setOnFocusChangeListener(null);
        if (connectionSettings != null) for (ConnectionMode mode : ConnectionMode.values())
            connectionSettings.input(mode).setOnFocusChangeListener(null);
        boolean show = settingsDialog == null;
        if (show) settingsDialog = new NativeSettings(settingsUi, theme, language, appVersion(),
                this::updatePreferences, this::closeSettings, false);
        else settingsDialog.bind(settingsUi, theme, language, body -> settingsAdditions(settingsDialog.presentationUi(), body, plan));
        if (show) {
            settingsAdditions(settingsDialog.presentationUi(), settingsDialog.content.additions, plan);
            settingsDialog.show();
        }
        settingsDialog.content.setTag(server.id);
        bindServerSettings(settingsUi, server);
        serverSettings.name.setText(name);
        connectionSettings.show(visible);
        bindDelegationSettings();
        updateConnectionSettings();
        if (show || !sameServer) refreshDelegationPreferences();
    }

    private ServerProfiles.Server settingsServer() { return newServer == null ? serverProfiles.active() : newServer; }

    private void bindServerSettings(NativeUi settingsUi, ServerProfiles.Server server) {
        boolean saved = serverProfiles.entries.contains(server);
        serverSettings.bind(server);
        updateServerSettingsTitle(settingsUi, server);
        serverDelete.setVisibility(saved ? View.VISIBLE : View.GONE);
        refreshServerVersion();
    }

    private void updateServerSettingsTitle(NativeUi settingsUi, ServerProfiles.Server server) {
        if (serverTitlePresentationCleanup != null) { serverTitlePresentationCleanup.run(); serverTitlePresentationCleanup = null; }
        boolean saved = serverProfiles.entries.contains(server);
        if (!saved) {
            settingsDialog.content.title.setText(settingsUi.t("Add server"));
            return;
        }
        String title = server.displayName() + " · " + settingsUi.t("Settings");
        String suffix = serverSettings.versionSuffix();
        if (suffix.isEmpty()) {
            settingsDialog.content.title.setText(title);
            return;
        }
        TextView titleView = settingsDialog.content.title;
        NativeDomainPresentation presentation = NativeDomainPresentation.find(settingsDialog.presentationUi());
        serverTitlePresentationCleanup = presentation.paint(titleView, snapshot -> {
            SpannableString styledTitle = new SpannableString(title + suffix);
            styledTitle.setSpan(new NativeMetaTextSpan(titleView, snapshot), title.length(), styledTitle.length(), Spanned.SPAN_EXCLUSIVE_EXCLUSIVE);
            titleView.setText(styledTitle);
        });
    }

    private void settingsAdditions(NativeUi settingsUi, LinearLayout body, ConnectionPlan initialPlan) {
        final ServerProfiles.Server server = settingsServer();
        serverSettingsTabs = null;
        serverSettingsTabsHost = settingsUi.column();
        serverSettingsTabsHost.setVisibility(View.GONE);
        body.addView(serverSettingsTabsHost, new LinearLayout.LayoutParams(-1, -2));
        serverConnectionPanel = settingsUi.column();
        body.addView(serverConnectionPanel, new LinearLayout.LayoutParams(-1, -2));
        serverSettings = new NativeServerSettings(settingsUi, server, enabled -> {
            if (server != settingsServer()) return;
            if (newServer == server) {
                if (!persistNewServer(connectionSettings.plan())) { serverSettings.bind(server); return; }
                newServer = null;
                connectionPlan = connectionDraft = server.plan;
                enableServer(server.id, enabled); settingsPage();
            } else enableServer(server.id, enabled);
        }, name -> {
            if (destroyed || !settingsOpen || server != settingsServer()) return;
            server.name = name;
            if (newServer == server) persistNewServer(server.plan);
            else { saveServers(); settingsPage(); renderNavigation(); }
        }, () -> {
            if (settingsDialog != null && serverSettings != null && server == settingsServer())
                updateServerSettingsTitle(settingsUi, server);
        });
        serverConnectionPanel.addView(serverSettings);
        gap(serverConnectionPanel, 16);
        connectionSettings = new NativeConnectionSettings(settingsUi, initialPlan, plan -> {
            if (server != settingsServer()) return;
            if (newServer == server) {
                if (plan.autoSwitch != server.plan.autoSwitch) persistNewServer(server.plan.automatic(plan.autoSwitch));
                updateConnectionSettings();
            } else editConnectionPlan(plan);
        }, (plan, mode) -> {
            if (server != settingsServer()) return;
            if (newServer == server && !persistNewServer(plan.select(mode))) return;
            newServer = null;
            serverSettings.commitName();
            applyConnectionPlan(plan, mode);
        }, this::disconnect, () -> {
            if (server != settingsServer()) return;
            if (newServer == server && !persistNewServer(connectionSettings.plan().select(ConnectionMode.TAILSCALE))) return;
            newServer = null;
            serverSettings.commitName();
            enrollTailscale();
        }, this::scanPairing);
        if (server.federationRelay) connectionSettings.useFederationRelay();
        for (ConnectionMode mode : ConnectionMode.values()) connectionSettings.input(mode).setOnFocusChangeListener((view, focused) -> {
            if (!focused && settingsOpen && !destroyed && newServer == server && !connectionSettings.input(mode).getText().toString().trim().isEmpty())
                persistNewServer(connectionSettings.plan());
        });
        serverInput = connectionSettings.input(connectionSettings.plan().selected);
        connectionText = connectionSettings.diagnostics;
        connectionHint = connectionSettings.note;
        serverConnectionPanel.addView(connectionSettings);
        serverDelete = settingsUi.column();
        gap(serverDelete, 24);
        Button delete = settingsUi.button(settingsUi.t("Delete server"), false, this::deleteServer);
        delete.setTextColor(settingsUi.error);
        serverDelete.addView(delete, new LinearLayout.LayoutParams(-1, -2));
        serverConnectionPanel.addView(serverDelete);
        delegationSettingsUi = settingsUi;
        delegationSettingsHost = settingsUi.column();
        delegationSettingsHost.setTag(server.id);
        delegationSettingsHost.setVisibility(View.GONE);
        body.addView(delegationSettingsHost, new LinearLayout.LayoutParams(-1, -2));
    }

    private void scanPairing() {
        if (settingsServer() == null) return;
        pairingOwner = settingsServer().id;
        Intent scan = new Intent(this, PairingScanActivity.class).setAction(com.google.zxing.client.android.Intents.Scan.ACTION)
                .putExtra(com.google.zxing.client.android.Intents.Scan.FORMATS, "QR_CODE")
                .putExtra(com.google.zxing.client.android.Intents.Scan.PROMPT_MESSAGE, tr("Scan the pairing code in Spool Desktop", "扫描 Spool Desktop 显示的配对二维码"))
                .putExtra("ORIENTATION_LOCKED", false).putExtra("BEEP_ENABLED", false);
        startActivityForResult(scan, SCAN_PAIRING);
    }

    private void deleteServer() {
        ServerProfiles.Server removed = serverProfiles.active();
        if (removed == null) return;
        List<java.util.concurrent.CompletableFuture<Void>> closing = new ArrayList<>();
        closing.add(unsubscribePush(removed));
        if (newServer == removed) newServer = null;
        closeSettings();
        List<ServerProfiles.Server> dependents = new ArrayList<>();
        for (ServerProfiles.Server server : serverProfiles.entries) {
            if (server == removed || !server.trusted()) continue;
            if (!server.federationSource.equals(removed.id) && !server.connectionID().equals(removed.id)) continue;
            dependents.add(server);
            closing.add(unsubscribePush(server));
            meetingCapture.revoke(server.id, "");
            removeAdbSession(server);
            ServerRuntime runtime = serverRuntimes.remove(server.id);
            if (runtime != null) { stopServerFeed(runtime); if (runtime.router != null) closing.add(runtime.router.stop()); }
            discardServerWorkspace(server.id);
        }
        serverProfiles.entries.removeAll(dependents);
        removed.enabled = false;
        ServerRuntime previous = serverRuntimes.remove(removed.id);
        stopServerFeed(previous);
        ConnectionRouter<Client> previousRouter = previous == null ? connectionRouter : previous.router;
        if (previousRouter != null) closing.add(previousRouter.stop());
        Client previousClient = client;
        stopStreams(); clearWorkspace();
        removeAdbSession(removed);
        ++generation; monitor.stop(); recovery.stop(); main.removeCallbacks(connectionRetry);
        connectionWanted = false; routeSelecting = routeLoginRequired = connected = connecting = false;
        backend = "codex"; model = effort = permission = "";
        client = null; connectionRouter = null; origin = authURL = connectionMessage = networkMessage = "";
        connectionInfo = null; httpsState = "Not checked"; tailnetState = "Disconnected";
        routeStates.clear(); nextRouteProbe = 0; routeFailures = 0;
        serverProfiles.remove(removed.id);
        selectAdbSession();
        ServerProfiles.Server next = serverProfiles.active();
        connectionPlan = connectionDraft = next == null ? new ConnectionPlan("", "", ConnectionMode.DIRECT) : next.plan;
        ServerRuntime runtime = next == null ? null : serverRuntimes.get(next.id);
        if (runtime != null) { connectionRouter = runtime.router; routeStates.putAll(runtime.states); }
        restoreServerWorkspace();
        saveServers();
        // Wait for every removed server lane to close before deleting its state.
        // Register off the UI thread; the last closing worker owns the cleanup.
        connectionWorker.execute(() -> java.util.concurrent.CompletableFuture.allOf(
                closing.toArray(new java.util.concurrent.CompletableFuture<?>[0])).thenRun(() -> {
            if (previousRouter == null && previousClient != null) try { previousClient.close(); } catch (Exception ignored) {}
            List<String> directories = new ArrayList<>();
            if (removed.connectionID().equals(removed.id))
                for (ConnectionMode mode : ConnectionMode.values()) directories.add(removed.directory(getNoBackupFilesDir(), mode));
            directories.add(removed.sessionDirectory(getNoBackupFilesDir()));
            for (ServerProfiles.Server server : dependents) directories.add(server.sessionDirectory(getNoBackupFilesDir()));
            for (String path : directories) try {
                java.nio.file.Path directory = new File(path).toPath();
                if (!java.nio.file.Files.exists(directory)) continue;
                java.nio.file.Files.walkFileTree(directory, new java.nio.file.SimpleFileVisitor<java.nio.file.Path>() {
                    @Override public java.nio.file.FileVisitResult visitFile(java.nio.file.Path file, java.nio.file.attribute.BasicFileAttributes attributes) throws IOException {
                        java.nio.file.Files.delete(file); return java.nio.file.FileVisitResult.CONTINUE;
                    }
                    @Override public java.nio.file.FileVisitResult postVisitDirectory(java.nio.file.Path folder, IOException error) throws IOException {
                        if (error != null) throw error;
                        java.nio.file.Files.delete(folder); return java.nio.file.FileVisitResult.CONTINUE;
                    }
                });
            } catch (IOException ignored) { /* A removed profile can never reuse this node or session. */ }
        }));
        render();
        if (next == null || !next.enabled) return;
        if (runtime != null && runtime.candidate != null) adoptConnection(runtime.candidate, false);
        else if (!connectionPlan.ordered(null).isEmpty()) selectConnections(null, true);
    }

    private void saveServers() {
        getPreferences(MODE_PRIVATE).edit().putString("servers", serverProfiles.encode()).putString("selectedServer", serverProfiles.selected).apply();
    }

    private void rememberAccount() {
        if (user != null && !routeLoginRequired) rememberAccount(serverProfiles.active(), user);
    }

    private void rememberAccount(ServerProfiles.Server server, JSONObject user) {
        if (server == null || user == null || user.optString("id").isEmpty()) return;
        AdbSession sharing = adbSessions.get(server.id);
        if (sharing != null && !sharing.account.isEmpty() && !sharing.account.equals(user.optString("id"))) sharing.share.stop();
        JSONObject account = ServerProfiles.displayAccount(user);
        // 资料列表中的简版用户没有登录来源；不要因此清除当前账号的互信标记。
        if (account.optString("id").equals(server.account.optString("id"))
                && !user.has("username") && !server.account.optString("source_server_id").isEmpty()) {
            NativeChatState.put(account, "source_server_id", server.account.optString("source_server_id"));
        }
        ServerWorkspace cached = serverWorkspaces.get(server.id);
        if (cached != null && !cached.userID.equals(account.optString("id"))) discardServerWorkspace(server.id);
        if (server.account.toString().equals(account.toString())) return;
        server.account = account; saveServers();
    }

    private void rememberServerName(ServerProfiles.Server server, JSONObject value) {
        if (server == null) return;
        String name = ServerProfiles.serverName(value.optString("server_name"));
        if (server.serverName.equals(name)) return;
        server.serverName = name; saveServers();
        if (settingsOpen && settingsServer() == server) settingsPage();
        renderNavigation();
    }

    private void recordActiveSession(Client captured, JSONObject value) {
        recordActiveSession(captured, value, true);
    }

    private void recordActiveSession(Client captured, JSONObject value, boolean freshSessionCheck) {
        setASRCapability(value.optJSONObject("asr"));
        updateDelegationSession(value, freshSessionCheck);
        ServerRuntime runtime = serverRuntimes.get(serverProfiles.selected);
        if (runtime == null) return;
        ++runtime.sessionEpoch;
        ConnectionRouter.Candidate<Client> previous = runtime.candidate;
        if (user != null && previous != null && previous.client == captured) {
            runtime.candidate = new ConnectionRouter.Candidate<>(previous.endpoint, captured, previous.health,
                    new ConnectionRouter.Session(user.optString("id"), value.toString()));
        }
    }

    private void rememberSessionField(ServerRuntime runtime, String account, String field, Object value) throws Exception {
        ConnectionRouter.Candidate<Client> previous = runtime == null ? null : runtime.candidate;
        if (previous == null || previous.session == null || !previous.session.userID.equals(account)) return;
        JSONObject profile = new JSONObject(previous.session.json);
        // 转写开始和结束都会推送 ASR 状态；未变化时不使正在进行的会话检查失效。
        if (field.equals("asr") && NativeChatState.equivalent(value, profile.opt(field))) return;
        profile.put(field, value);
        // 会话检查可能在 WebSocket 消息到达之前就已读取旧状态。
        ++runtime.sessionEpoch;
        runtime.candidate = new ConnectionRouter.Candidate<>(previous.endpoint, previous.client, previous.health,
                new ConnectionRouter.Session(account, profile.toString()), previous.sessionChecked);
    }

    private void forgetAccount() {
        workspaceUserID = ""; workspaceCached = false;
        forgetAccount(serverProfiles.active());
    }

    private void forgetAccount(ServerProfiles.Server server) {
        if (server == null) return;
        unsubscribePush(server);
        meetingCapture.revoke(server.id, "");
        AdbSession sharing = adbSessions.get(server.id);
        if (sharing != null) sharing.share.stop();
        discardServerWorkspace(server.id);
        ServerRuntime runtime = serverRuntimes.get(server.id);
        stopServerFeed(runtime);
        if (runtime != null) {
            ++runtime.sessionEpoch;
            if (runtime.candidate != null) {
                ConnectionRouter.Candidate<Client> previous = runtime.candidate;
                runtime.candidate = new ConnectionRouter.Candidate<>(previous.endpoint, previous.client, previous.health, null, true);
            }
        }
        if (server.account.length() != 0) { server.account = new JSONObject(); saveServers(); }
        if (!server.id.equals(serverProfiles.selected)) { updateConnectionSettings(); renderNavigation(); }
    }

    private void discardServerWorkspace(String id) {
        ServerWorkspace state = serverWorkspaces.remove(id);
        if (state == null) return;
        for (Draft value : state.drafts.values()) value.clear();
        state.drafts.clear();
    }

    private void saveServerWorkspace(boolean parkDrafts) {
        String owner = user != null && !routeLoginRequired ? user.optString("id") : workspaceUserID;
        if (owner.isEmpty() || serverProfiles.active() == null) return;
        if ((user == null || routeLoginRequired) && !owner.equals(serverProfiles.active().account.optString("id"))) return;
        // Resolve the interrupted send against its original account/chat before changing either.
        if (parkDrafts) interruptVoiceSend();
        captureDraft();
        ServerWorkspace state = serverWorkspaces.get(serverProfiles.selected);
        if (state == null || !owner.equals(state.userID)) {
            discardServerWorkspace(serverProfiles.selected);
            state = new ServerWorkspace();
        }
        state.userID = owner; state.projectID = projectID; state.chatID = chatID; state.chat = chat;
        state.backend = backend; state.model = model; state.effort = effort; state.permission = permission;
        state.projects = projects; state.chats = chats; state.agents = agents; state.profiles = profiles;
        state.agentsInitialized = agentsInitialized;
        state.cached = workspaceCached || projects.length() != 0 || chats.length() != 0;
        state.sidebar.copyFrom(sidebarState); state.navigation.copyFrom(navigation);
        state.notifications.copyFrom(sessionNotifications);
        state.directory.copyFrom(profileCache); state.history.copyFrom(historyScrollState);
        state.activityStates.clear(); state.activityStates.putAll(activityStates);
        if (parkDrafts) {
            // Transfer ownership of the WAVs, rather than aliasing them across both maps.
            // In-place connection handoffs leave the visible drafts and their ownership intact.
            for (Map.Entry<String, Draft> entry : drafts.entrySet()) {
                if (entry.getValue().empty()) continue;
                Draft replaced = state.drafts.put(entry.getKey(), entry.getValue());
                if (replaced != null) replaced.clear();
            }
            drafts.clear();
        }
        serverWorkspaces.put(serverProfiles.selected, state);
        workspaceUserID = owner; workspaceCached = state.cached;
        ServerRuntime runtime = serverRuntimes.get(serverProfiles.selected);
        if (user != null && !routeLoginRequired && runtime != null && runtime.candidate != null && runtime.candidate.client == client) {
            ConnectionRouter.Candidate<Client> previous = runtime.candidate;
            JSONObject previousProfile = previous.session == null || !owner.equals(previous.session.userID)
                    ? new JSONObject() : NativePush.object(previous.session.json);
            // Preserve capabilities from this account's verified profile when parking the workspace.
            NativeChatState.put(previousProfile, "user", user);
            NativeChatState.put(previousProfile, "csrf", csrf);
            NativeChatState.put(previousProfile, "federation_targets", federationTargets);
            NativeChatState.put(previousProfile, "asr", asrCapability);
            runtime.candidate = new ConnectionRouter.Candidate<>(previous.endpoint, previous.client, previous.health,
                    new ConnectionRouter.Session(owner, previousProfile.toString()), previous.sessionChecked);
        }
    }

    private void restoreServerWorkspace() {
        ServerProfiles.Server server = serverProfiles.active();
        if (server == null) return;
        String owner = user == null ? server.account.optString("id") : user.optString("id");
        if (!workspaceUserID.isEmpty()) {
            if (workspaceUserID.equals(owner)) return;
            clearWorkspaceData(true);
        }
        ServerWorkspace state = serverWorkspaces.get(serverProfiles.selected);
        if (state == null) return;
        if (!state.userID.equals(owner)) { discardServerWorkspace(serverProfiles.selected); return; }
        projectID = state.projectID; chatID = state.chatID; chat = state.chat;
        backend = state.backend; model = state.model; effort = state.effort; permission = state.permission;
        projects = state.projects; chats = state.chats; agents = state.agents; profiles = state.profiles;
        agentsInitialized = state.agentsInitialized;
        sidebarState.copyFrom(state.sidebar); navigation.copyFrom(state.navigation);
        sessionNotifications.copyFrom(state.notifications);
        profileCache.copyFrom(state.directory); historyScrollState.copyFrom(state.history);
        activityStates.putAll(state.activityStates);
        for (Map.Entry<String, Draft> entry : state.drafts.entrySet()) {
            Draft replaced = drafts.put(entry.getKey(), entry.getValue());
            if (replaced != null) replaced.clear();
        }
        state.drafts.clear();
        workspaceUserID = state.userID; workspaceCached = state.cached;
        ensurePermissions();
    }

    private boolean hasWorkspaceCache() {
        return workspaceCached && serverProfiles.active() != null
                && workspaceUserID.equals(serverProfiles.active().account.optString("id"));
    }

    private void selectServer(String id) { selectServer(id, null, ""); }

    private void selectServer(String id, FederationEnrollment enrollment, String federationTab) {
        restoringTrustedServer = "";
        if (serverProfiles.selected.equals(id)) return;
        ServerProfiles.Server next = null;
        for (ServerProfiles.Server server : serverProfiles.entries) if (server.id.equals(id)) next = server;
        if (next == null) return;
        ServerProfiles.Server previous = serverProfiles.active();
        rememberAccount();
        if (previous != null) {
            if (sameConnectionAddresses(previous.plan, connectionDraft)) previous.plan = connectionDraft;
            else shareConnectionPlan(previous, connectionDraft);
        }
        saveServerWorkspace(true); closeDesktop();
        parkWorkspaceStream(previous);
        stopStreams();
        if (sidebar != null && panel.equals("sidebar")) deferWorkspacePage();
        clearWorkspace(false, true);
        backend = "codex"; model = effort = permission = "";
        ++generation; monitor.stop(); recovery.stop(); main.removeCallbacks(connectionRetry);
        routeSelecting = false; routeLoginRequired = false; connected = connecting = false;
        client = null; connectionRouter = null; origin = authURL = connectionMessage = networkMessage = "";
        connectionInfo = null; httpsState = "Not checked"; tailnetState = "Disconnected";
        serverProfiles.selected = next.id;
        selectAdbSession();
        selectedFederationTab = federationTab;
        federationEnrollment = enrollment;
        connectionPlan = connectionDraft = next.plan;
        routeStates.clear(); nextRouteProbe = 0; routeFailures = 0;
        ServerRuntime runtime = serverRuntimes.get(next.id);
        if (runtime != null) { connectionRouter = runtime.router; routeStates.putAll(runtime.states); }
        restoreServerWorkspace();
        saveServers(); panel = "sidebar";
        if (next.enabled && runtime != null && runtime.candidate != null) adoptConnection(runtime.candidate, false);
        else {
            render();
            if (next.enabled && !connectionPlan.ordered(null).isEmpty()) selectConnections(null, true);
        }
        if (previous != null) syncServerFeed(previous);
    }

    private List<NativeFederation.Tab> federationTabs() {
        List<NativeFederation.Tab> tabs = new ArrayList<>();
        for (ServerProfiles.Server server : serverProfiles.entries) {
            AutomaticFederationSource source = federationSource(server);
            JSONObject profile = source == null ? null : source.currentProfile();
            if (profile != null) tabs.addAll(NativeFederation.tabs(serverProfiles, server,
                    NativeFederation.parse(profile.opt("federation_targets")), source.accountKey()));
        }
        return tabs;
    }

    private void chooseServer(String key) {
        if (key.equals(federationPendingTab)) return;
        NativeFederation.Tab tab = NativeFederation.find(federationTabs(), key);
        if (tab == null) { if (!key.startsWith(NativeFederation.PREFIX)) selectServer(key); return; }
        ServerRuntime savedRuntime = tab.server == null ? null : serverRuntimes.get(tab.server.id);
        if (savedRuntime != null && savedRuntime.federationSignIn != null
                || tab.server == serverProfiles.active() && sessionCheckBusy) return;
        AutomaticFederationSource owner = federationSource(tab.source);
        if (owner == null || !owner.offers(tab.target.id)) return;
        if (tab.target.clientMode == ConnectionMode.RELAY && (tab.route == null || tab.route.federationRelay)) {
            openFederationRelay(owner, tab.target, key);
            return;
        }
        if (tab.route != null) { openFederatedServer(owner, tab.target, tab.route, false); return; }
        if (federationRuntime != null) return;
        ConnectionPlan newPlan = tab.target.newPlan();
        if (newPlan == null) {
            Toast.makeText(this, tr("Add a Relay connection or ask the administrator for a trusted HTTPS address.",
                    "请添加 Relay 连接，或请管理员配置可信的 HTTPS 地址。"), Toast.LENGTH_LONG).show();
            return;
        }
        final int source = authEpoch, view = generation;
        NativeDialog confirm = new NativeDialog(ui, ui.t("Add server"), ui.t("Close"));
        confirm.body.addView(confirm.presentation.label(tab.target.name + "\n" + tab.target.origin, "text.secondary"));
        confirm.actions.addView(confirm.presentation.quiet(confirm.ui.t("Cancel"), confirm::dismiss));
        confirm.actions.addView(confirm.presentation.button(confirm.ui.t("Add server"), true, () -> {
            confirm.dismiss();
            NativeFederation.Tab latest = NativeFederation.find(federationTabs(), key);
            if (destroyed || !foreground || source != authEpoch || view != generation || federationRuntime != null
                    || !federationOwnerCurrent(owner, tab.target.id)
                    || latest == null || !latest.target.origin.equals(tab.target.origin) || latest.target.clientMode != tab.target.clientMode) return;
            if (latest.route != null) { openFederatedServer(owner, latest.target, latest.route, false); return; }
            ServerProfiles.Server server = new ServerProfiles.Server(UUID.randomUUID().toString(), latest.target.name, newPlan);
            server.plan = newPlan;
            openFederatedServer(owner, latest.target, server, true);
        }));
        confirm.show();
    }

    private void openFederationRelay(AutomaticFederationSource owner, NativeFederation.Target target, String key) {
        if (federationRelayLoading || federationRuntime != null) return;
        federationRelayLoading = true;
        federationPendingTab = key;
        renderNavigation();
        final int auth = authEpoch, view = generation;
        final String language = locale();
        io.execute(() -> {
            try {
                String code = owner.client.federationRelayRoute(target.id, owner.account, language);
                main.post(() -> {
                    federationRelayLoading = false;
                    federationPendingTab = "";
                    if (destroyed) return;
                    renderNavigation();
                    NativeFederation.Tab latest = NativeFederation.find(federationTabs(), key);
                    if (!foreground || auth != authEpoch || view != generation || !federationOwnerCurrent(owner, target.id)
                            || latest == null || latest.target.clientMode != ConnectionMode.RELAY) return;
                    ServerProfiles.Server route = new ServerProfiles.Server(UUID.randomUUID().toString(), "",
                            new ConnectionPlan("", "", code, ConnectionMode.RELAY, false));
                    route.serverName = latest.target.name;
                    route.federationRelay = true;
                    openFederatedServer(owner, latest.target, route, true);
                });
            } catch (Exception error) {
                main.post(() -> {
                    federationRelayLoading = false;
                    federationPendingTab = "";
                    if (destroyed) return;
                    renderNavigation();
                    if (foreground && auth == authEpoch && view == generation)
                        Toast.makeText(this, ui.t("Could not sign in. Try again."), Toast.LENGTH_LONG).show();
                });
            }
        });
    }

    private void openFederatedServer(AutomaticFederationSource owner, NativeFederation.Target target, ServerProfiles.Server route, boolean requirePublishedMode) {
        if (federationRuntime != null || !foreground || destroyed || !federationOwnerCurrent(owner, target.id)) return;
        ServerProfiles.Server previous = serverProfiles.entries.stream().filter(saved -> saved.federationSource.equals(owner.server.id)
                && saved.federationTarget.equals(target.id)).findFirst().orElse(null);
        if (previous != null && !previous.federationAccount.equals(owner.accountKey())) {
            ServerRuntime old = serverRuntimes.remove(previous.id);
            if (old != null) { stopServerFeed(old); if (old.router != null) old.router.stop(); }
            discardServerWorkspace(previous.id);
        }
        final ServerProfiles.Server server = serverProfiles.trustedProfile(route, owner.server, target.id, owner.accountKey());
        saveServers();
        final ConnectionPlan plan = server.plan;
        ServerRuntime runtime = serverRuntimes.computeIfAbsent(server.id, key -> new ServerRuntime());
        if (runtime.federationSignIn != null || runtime.selecting) return;
        ConnectionRouter.Candidate<Client> current = runtime.candidate;
        ConnectionMode mode = NativeFederation.route(server, target, current == null ? plan.selected : current.endpoint.mode);
        if (mode == null) return;
        final ConnectionPlan.Endpoint endpoint = new ConnectionPlan.Endpoint(mode, plan.origin(mode));
        final FederationEnrollment enrollment = new FederationEnrollment(owner, target.id, endpoint, requirePublishedMode);
        final String tab = NativeFederation.tabKey(owner.server.id, target.id);
        if (server.enabled && current != null && current.session != null && current.health.healthy()
                && current.endpoint.equals(endpoint)) {
            selectServer(server.id, null, tab);
            return;
        }
        if (server == serverProfiles.active() && client != null) {
            selectedFederationTab = tab;
            renderNavigation();
            // 当前页已经在目标上；复用原生会话恢复流程，不重新接管正在使用的线路。
            if (user != null && !routeLoginRequired) return;
            if (!endpoint.equals(new ConnectionPlan.Endpoint(connectionMode, origin))) return;
            federationEnrollment = enrollment;
            restoreSession(client, generation);
            return;
        }
        final int auth = authEpoch, view = generation, targetSession = runtime.sessionEpoch;
        final String language = locale();
        federationRuntime = runtime;
        federationPendingTab = tab;
        final int attempt = ++federationAttempt;
        runtime.selecting = true;
        if (!server.enabled) { server.enabled = true; saveServers(); }
        Toast.makeText(this, ui.t("Signing in…"), Toast.LENGTH_SHORT).show();
        renderNavigation();
        // 先复核目标现有线路上的会话，即使该线路不允许收取互信票据。
        List<ConnectionPlan.Endpoint> endpoints = current != null && current.session != null && !endpoint.equals(current.endpoint)
                && plan.origin(current.endpoint.mode).equals(current.endpoint.origin) ? List.of(current.endpoint, endpoint) : List.of(endpoint);
        routes(server).select(endpoints, "", true, true, new ConnectionRouter.Listener<Client>() {
            public void replacing(Client previous) { stopServerFeed(runtime); runtime.candidate = null; }
            public void sampled(ConnectionPlan.Endpoint route, ConnectionRecovery.Snapshot health, boolean signedIn) {
                runtime.health.put(route, health);
                runtime.states.put(route.mode, health.healthy() ? tr("Available", "可用")
                        : health.problem.equals("login") ? tr("Tailscale sign-in required", "需要登录 Tailscale")
                        : health.problem.equals("approval") ? tr("Device approval required", "等待设备批准") : tr("Unavailable", "不可用"));
            }
            public void selected(ConnectionRouter.Candidate<Client> candidate) {
                if (federationAttempt != attempt) return;
                runtime.recordSample(candidate, runtime.sessionEpoch == targetSession);
                if (!federationViewCurrent(attempt, auth, view, server, plan) || !federationOwnerCurrent(owner, target.id)
                        || runtime.sessionEpoch != targetSession) {
                    finishFederationFailure(attempt, auth, view);
                    return;
                }
                if (candidate.session != null) {
                    finishFederation();
                    selectServer(server.id, null, tab);
                    return;
                }
                if (!candidate.endpoint.equals(endpoint)) {
                    finishFederationFailure(attempt, auth, view);
                    return;
                }
                if (!candidate.health.healthy()) {
                    if (mode == ConnectionMode.TAILSCALE && !candidate.health.problem.equals("endpoint")) {
                        finishFederation();
                        selectServer(server.id, enrollment, tab);
                    } else finishFederationFailure(attempt, auth, view);
                    return;
                }
                if (!candidate.sessionChecked) { finishFederationFailure(attempt, auth, view); return; }
                io.execute(() -> {
                    try {
                        if (generation != view || authEpoch != auth || destroyed) return;
                        if (!federationAuthorized(owner, target.id, mode, endpoint.origin, language, requirePublishedMode))
                            throw new IOException("Trusted server route changed");
                        if (generation != view || authEpoch != auth || destroyed) return;
                        spoolnet.FederationSession result = owner.client.prepareFederatedSession(candidate.client, target.id, owner.account, language);
                        main.post(() -> {
                            if (!federationViewCurrent(attempt, auth, view, server, plan) || !federationOwnerCurrent(owner, target.id)
                                    || runtime.sessionEpoch != targetSession || runtime.candidate != candidate) {
                                finishFederationFailure(attempt, auth, view);
                                return;
                            }
                            try {
                                JSONObject profile = new JSONObject(result.activate());
                                JSONObject person = profile.getJSONObject("user");
                                runtime.candidate = new ConnectionRouter.Candidate<>(candidate.endpoint, candidate.client, candidate.health,
                                        new ConnectionRouter.Session(person.getString("id"), profile.toString()));
                                rememberAccount(server, person);
                                rememberServerName(server, profile);
                                finishFederation();
                                selectServer(server.id, null, tab);
                            } catch (Exception error) { finishFederationFailure(attempt, auth, view); }
                        });
                    } catch (Exception error) { main.post(() -> finishFederationFailure(attempt, auth, view)); }
                });
            }
            public void unavailable() { finishFederationFailure(attempt, auth, view); }
        });
    }

    private boolean federationOwnerCurrent(AutomaticFederationSource owner, String target) {
        return serverProfiles.entries.contains(owner.server) && serverRuntimes.get(owner.server.id) == owner.runtime && owner.offers(target);
    }

    private boolean trustedProfileCurrent(ServerProfiles.Server server) {
        ServerProfiles.Server source = serverProfiles.entries.stream().filter(saved -> saved.id.equals(server.federationSource)).findFirst().orElse(null);
        AutomaticFederationSource owner = federationSource(source);
        return owner != null && owner.accountKey().equals(server.federationAccount) && owner.offers(server.federationTarget);
    }

    private boolean trustedProfileRevoked(ServerProfiles.Server server) {
        ServerProfiles.Server source = serverProfiles.entries.stream().filter(saved -> saved.id.equals(server.federationSource)).findFirst().orElse(null);
        if (source == null || !source.enabled || source.trusted()) return true;
        AutomaticFederationSource owner = federationSource(source);
        if (owner != null) return !owner.accountKey().equals(server.federationAccount) || !owner.offers(server.federationTarget);
        ServerRuntime runtime = serverRuntimes.get(source.id);
        ConnectionRouter.Candidate<Client> candidate = runtime == null ? null : runtime.candidate;
        // A missing runtime/candidate, a failed /me or an old endpoint doesn't prove revocation.
        return candidate != null && candidate.sessionChecked && candidate.health.healthy()
                && source.plan.origin(candidate.endpoint.mode).equals(candidate.endpoint.origin);
    }

    private boolean pruneTrustedSessions() {
        ServerProfiles.Server selected = serverProfiles.active();
        for (ServerProfiles.Server server : serverProfiles.entries) {
            if (!server.trusted() || !trustedProfileRevoked(server)) continue;
            unsubscribePush(server);
            removeAdbSession(server);
            ServerRuntime runtime = serverRuntimes.remove(server.id);
            if (runtime != null) { stopServerFeed(runtime); if (runtime.router != null) runtime.router.stop(); }
            discardServerWorkspace(server.id);
        }
        if (selected == null || !selected.trusted() || !trustedProfileRevoked(selected)) return false;
        String source = selected.federationSource;
        String next = serverProfiles.entries.stream().filter(server -> server.id.equals(source) && !server.trusted()).map(server -> server.id)
                .findFirst().orElseGet(() -> serverProfiles.entries.stream().filter(server -> !server.trusted()).map(server -> server.id).findFirst().orElse(""));
        if (next.isEmpty()) return false;
        // Do not persist a revoked workspace again while returning to its source.
        stopStreams(); clearWorkspace(false);
        selectServer(next);
        return true;
    }

    private boolean federationViewCurrent(int attempt, int auth, int view, ServerProfiles.Server server, ConnectionPlan plan) {
        return federationAttempt == attempt && federationRuntime != null && !destroyed && foreground
                && generation == view && authEpoch == auth && server.enabled && server.plan == plan && serverProfiles.entries.contains(server)
                && serverRuntimes.get(server.id) == federationRuntime;
    }

    private void finishFederation() {
        if (federationRuntime == null) return;
        federationRuntime.router.cancel();
        federationRuntime.selecting = false;
        federationRuntime = null;
        federationPendingTab = "";
        ++federationAttempt;
    }

    private void finishFederationFailure(int attempt, int auth, int view) {
        if (federationAttempt != attempt) return;
        finishFederation();
        if (destroyed || authEpoch != auth || generation != view) return;
        Toast.makeText(this, tr("Could not sign in to the trusted server. Try again.", "无法登录互信服务器，请重试。"), Toast.LENGTH_LONG).show();
        renderNavigation();
    }

    private void deferWorkspacePage() {
        if (ui != null) ui.intelligentUI.reset();
        disposeModelMenu();
        sidebarPageDeferred = true;
        composer = null; composerView = null; composerDock = null;
        modelMenu = null; modelPopover = null; workspaceHeader = null;
        heading = subheading = null;
        if (transcriptViewport != null) transcriptViewport.dispose();
        transcriptViewport = null;
        if (markwonHistory != null) markwonHistory.dispose();
        markwonHistory = null; activityRenderOwner = null; virtualActivityRows.clear(); activityRebinds.clear(); turnPresentations.clear();
        if (historyScroll != null) historyScroll.dispose();
        historyScroll = null; history = null; historyContent = null; transcriptViews = null;
        connectingView = null; username = password = null; loginError = null; loginSubmit = null;
        ui.beforeDisclosure = view -> {};
        for (int i = root.getChildCount() - 1; i >= 0; i--) if (root.getChildAt(i) != drawer) root.removeViewAt(i);
    }

    private void enableServer(String id, boolean enabled) {
        for (ServerProfiles.Server server : serverProfiles.entries) if (server.id.equals(id)) {
            if (!enabled) unsubscribePush(server);
            server.enabled = enabled; saveServers();
            if (!enabled) {
                AdbSession sharing = adbSessions.get(id);
                if (sharing != null) sharing.share.stop();
            }
            if (id.equals(serverProfiles.selected)) {
                if (enabled) selectConnections(null, true); else disconnect();
            } else {
                ServerRuntime runtime = serverRuntimes.get(id);
                if (!enabled && runtime != null) { stopServerFeed(runtime); runtime.router.stop(); runtime.candidate = null; runtime.selecting = false; }
                if (enabled) probeServer(server);
            }
            renderNavigation(); return;
        }
    }

    private void refreshServerConnections() {
        refreshServerConnections(false);
    }

    private void refreshServerConnections(boolean force) {
        refreshServerConnections(force, false);
    }

    private void refreshServerConnections(boolean force, boolean returning) {
        if (!foreground || destroyed) return;
        if (relayDiscovery != null && serverProfiles.entries.stream().anyMatch(s -> s.enabled && !s.plan.relay.isEmpty())) relayDiscovery.refresh();
        for (ServerProfiles.Server server : serverProfiles.entries) {
            if (!server.enabled || server.id.equals(serverProfiles.selected)) continue;
            ServerRuntime runtime = serverRuntimes.get(server.id);
            if (returning && runtime != null && runtime.feed != null && runtime.feed.events != null && runtime.feed.events.fresh()) continue;
            probeServer(server, force);
        }
        main.removeCallbacks(serverRefresh); main.postDelayed(serverRefresh, 15000);
    }

    private void resumeServerFeeds() {
        for (ServerProfiles.Server server : serverProfiles.entries) {
            if (!server.enabled || server.id.equals(serverProfiles.selected)) continue;
            ServerRuntime runtime = serverRuntimes.get(server.id);
            ServerFeed feed = runtime == null ? null : runtime.feed;
            if (feed == null || feed.events == null || !serverFeedCurrent(server, runtime, feed)) continue;
            // A retained socket can prove its own recovery without queuing a
            // health + /me round trip ahead of every other server's socket.
            feed.events.resume(true);
            syncServerFeed(server);
        }
    }

    private void stopServerFeed(ServerRuntime runtime) {
        if (runtime == null || runtime.feed == null) return;
        ServerFeed feed = runtime.feed; runtime.feed = null;
        if (feed.data != null) feed.data.stop();
        if (feed.events != null) feed.events.stop();
    }

    private void parkWorkspaceStream(ServerProfiles.Server server) {
        if (server == null || !server.enabled || user == null || routeLoginRequired || client == null || workspaceEvents == null) return;
        ServerRuntime runtime = serverRuntimes.get(server.id);
        ServerWorkspace cache = serverWorkspaces.get(server.id);
        if (runtime == null || cache == null || runtime.candidate == null || runtime.candidate.client != client) return;
        stopServerFeed(runtime);
        ServerFeed feed = new ServerFeed(client, user.optString("id"), csrf, locale(), cache);
        feed.events = workspaceEvents;
        feed.stream = workspaceStream; feed.desktopAvailable = desktopAvailable; feed.presence = presence;
        runtime.feed = feed;
        workspaceEvents = null; workspaceStream = null;
    }

    private boolean serverFeedCurrent(ServerProfiles.Server server, ServerRuntime runtime, ServerFeed feed) {
        return !destroyed && server.enabled && !server.id.equals(serverProfiles.selected)
                && serverRuntimes.get(server.id) == runtime && runtime.feed == feed
                && runtime.candidate != null && runtime.candidate.client == feed.client
                && serverWorkspaces.get(server.id) == feed.cache;
    }

    /** Inactive tabs keep their own metadata stream without changing the displayed workspace. */
    private void syncServerFeed(ServerProfiles.Server server) {
        ServerRuntime runtime = serverRuntimes.get(server.id);
        ConnectionRouter.Candidate<Client> candidate = runtime == null ? null : runtime.candidate;
        if (destroyed || !server.enabled || server.id.equals(serverProfiles.selected) || candidate == null) {
            stopServerFeed(runtime); return;
        }
        if (!foreground) return;
        if (candidate.session == null || !candidate.health.healthy()) {
            if (definitiveConnectionFailure(server.plan, runtime, candidate.endpoint, candidate.health)) {
                stopServerFeed(runtime);
                ServerWorkspace cache = serverWorkspaces.get(server.id);
                if (cache != null) { cache.projects = new JSONArray(); cache.chats = new JSONArray(); cache.cached = false; cache.navigation.reset(); }
                return;
            }
            // A transient health/auth read can fail while the same WebSocket is still live.
            if (runtime.feed != null && runtime.feed.client == candidate.client && !candidate.sessionChecked) return;
            stopServerFeed(runtime); return;
        }
        final String auth;
        try { auth = new JSONObject(candidate.session.json).getString("csrf"); }
        catch (Exception error) { stopServerFeed(runtime); return; }
        if (auth.isEmpty()) { stopServerFeed(runtime); return; }
        ServerWorkspace cache = serverWorkspaces.get(server.id);
        if (cache == null || !cache.userID.equals(candidate.session.userID)) {
            discardServerWorkspace(server.id);
            cache = new ServerWorkspace(); cache.userID = candidate.session.userID;
            serverWorkspaces.put(server.id, cache);
        }
        ServerFeed current = runtime.feed;
        boolean reusable = current != null && current.client == candidate.client && current.userID.equals(candidate.session.userID)
                && current.csrf.equals(auth) && current.locale.equals(locale()) && current.cache == cache;
        if (reusable && current.data != null) return;
        if (!reusable) stopServerFeed(runtime);
        ServerFeed feed = reusable ? current : new ServerFeed(candidate.client, candidate.session.userID, auth, locale(), cache);
        runtime.feed = feed;
        String key = UUID.randomUUID().toString();
        feed.data = new NativeWorkspaceData(workspaceWorker, new NativeWorkspaceData.Dispatcher() {
            public void post(Runnable task) { main.post(task); }
            public void postDelayed(Runnable task, long millis) { main.postDelayed(task, millis); }
            public void remove(Runnable task) { main.removeCallbacks(task); }
        }, cache.directory);
        feed.data.bind(key, path -> request(feed.client, path, null, feed.csrf, feed.locale), new NativeWorkspaceData.Listener() {
            public void navigation(JSONObject value) {
                if (serverFeedCurrent(server, runtime, feed)) {
                    feed.cache.sidebar.bindPreferences(MainActivity.this, server.id, feed.userID);
                    acceptServerNavigation(server.id, feed.cache, value);
                }
            }
            public void agents(JSONArray value) {
                if (serverFeedCurrent(server, runtime, feed)) feed.cache.agents = value;
            }
            public void profiles(JSONObject value) {
                if (serverFeedCurrent(server, runtime, feed)) acceptServerProfiles(server, feed.cache, value);
            }
            public void failed(Exception error, boolean initial) {
                if (serverFeedCurrent(server, runtime, feed) && error instanceof ApiFailure && ((ApiFailure) error).status == 401)
                    forgetAccount(server);
            }
        }, feed.events == null || !feed.events.ready());
        NativeWorkspaceEvents.Listener<EventStream> listener = new NativeWorkspaceEvents.Listener<EventStream>() {
            public void connection(EventStream stream) { feed.stream = stream; }
            public void connected(boolean value) {
                if (!serverFeedCurrent(server, runtime, feed)) return;
                if (feed.data != null) feed.data.ready(value);
                if (value) runtime.socketFailed = false;
                if (!value) feed.desktopAvailable = false;
                if (foreground) { updateConnectionSettings(); renderNavigation(); }
            }
            public void expired() { if (serverFeedCurrent(server, runtime, feed)) forgetAccount(server); }
            public void authFailed(Exception error) {
                if (serverFeedCurrent(server, runtime, feed) && error instanceof ApiFailure && ((ApiFailure) error).status == 401)
                    forgetAccount(server);
            }
            public void failed() {
                if (!serverFeedCurrent(server, runtime, feed)) return;
                runtime.socketFailed = true;
                if (foreground) { updateConnectionSettings(); renderNavigation(); }
                probeServer(server, true);
            }
            public void event(String kind, String raw) {
                if (!java.util.Arrays.asList("navigation", "agents", "profiles", "desktop", "asr", "presence", "server", "session_notification", "federation_targets").contains(kind)) return;
                EventStream stream = feed.stream;
                workspaceDecode.execute(() -> {
                    if (destroyed) return;
                    try {
                        Object value = new JSONTokener(raw).nextValue();
                        main.post(() -> {
                            routeServerEvent(server, feed.client, feed.events, stream, feed.userID, feed.csrf, kind, value);
                        });
                    } catch (Exception ignored) { /* Keep this tab's last valid snapshot until the next update. */ }
                });
            }
        };
        if (feed.events != null && feed.events.handoff(key, listener)) {
            feed.events.visibility(false);
            return;
        }
        feed.events = new NativeWorkspaceEvents<>(workspaceSocketWorker, workspaceProbeWorker, new NativeWorkspaceEvents.Scheduler() {
            public void post(Runnable task) { main.post(task); }
            public void postDelayed(Runnable task, long millis) { main.postDelayed(task, millis); }
            public void remove(Runnable task) { main.removeCallbacks(task); }
            public long now() { return android.os.SystemClock.elapsedRealtime(); }
            public double random() { return Math.random(); }
        });
        feed.events.bind(key, new NativeWorkspaceEvents.Source<EventStream>() {
            public EventStream open(NativeWorkspaceEvents.Events events) throws Exception {
                return feed.client.subscribeWorkspace(feed.csrf, feed.locale, events::event);
            }
            public void close(EventStream stream) { closeStream(stream); }
            public void send(EventStream stream, String type, boolean visible) throws Exception {
                stream.send(object("type", type, "visible", visible).toString());
            }
            public void probe(EventStream stream) throws Exception { stream.probe(); }
            public void checkAuth() throws Exception { request(feed.client, "/me", null, feed.csrf, feed.locale); }
        }, listener);
        feed.events.visibility(false);
    }

    /** Decoding may cross a tab switch; route the frame by its still-live server/socket owner. */
    private void routeServerEvent(ServerProfiles.Server server, Client sourceClient, NativeWorkspaceEvents<EventStream> source,
                                  EventStream stream, String account, String auth, String kind, Object value) {
        if (destroyed || server == null || source == null) return;
        if (server.id.equals(serverProfiles.selected) && client == sourceClient && workspaceEvents == source && workspaceStream == stream
                && user != null && user.optString("id").equals(account) && csrf.equals(auth) && !routeLoginRequired) {
            try { applyWorkspaceEvent(kind, value, workspaceEpoch); } catch (Exception error) { toast(error); }
            return;
        }
        ServerRuntime runtime = serverRuntimes.get(server.id);
        ServerFeed feed = runtime == null ? null : runtime.feed;
        if (feed == null || !serverFeedCurrent(server, runtime, feed) || feed.client != sourceClient || feed.events != source
                || feed.stream != stream || !feed.userID.equals(account) || !feed.csrf.equals(auth)) return;
        if (kind.equals("navigation") && value instanceof JSONObject) {
            if (feed.data != null) feed.data.navigation((JSONObject) value);
            else acceptServerNavigation(server.id, feed.cache, (JSONObject) value);
        }
        else if (kind.equals("agents") && value instanceof JSONArray) feed.cache.agents = (JSONArray) value;
        else if (kind.equals("profiles") && value instanceof JSONObject) acceptServerProfiles(server, feed.cache, (JSONObject) value);
        else if (kind.equals("desktop") && value instanceof JSONObject) feed.desktopAvailable = ((JSONObject) value).optBoolean("available");
        else if (kind.equals("presence") && value instanceof JSONArray) feed.presence = (JSONArray) value;
        else if (kind.equals("server") && value instanceof JSONObject) rememberServerName(server, (JSONObject) value);
        else if ((kind.equals("asr") && value instanceof JSONObject) || (kind.equals("federation_targets") && value instanceof JSONArray)) {
            try {
                rememberSessionField(runtime, account, kind, value);
                if (kind.equals("federation_targets")) renderNavigation();
            } catch (Exception ignored) { /* 保留上一次有效的会话快照。 */ }
        }
        else if (kind.equals("session_notification") && value instanceof JSONObject) {
            NativePush.observed(this, server.id, (JSONObject) value);
            feed.cache.notifications.receive((JSONObject) value, feed.userID, "");
        }
    }

    private void acceptServerNavigation(String server, ServerWorkspace cache, JSONObject value) {
        cache.sidebar.acceptPreferences(value.optJSONObject("sidebar"));
        cache.projects = array(value, "projects");
        meetingCapture.checkProjects(server, cache.userID, cache.projects);
        JSONArray incoming = array(value, "chats");
        pruneComposerDrafts(cache.drafts, cache.projects, cache.chats, incoming, "");
        cache.chats = NativeNavigation.merge(cache.chats, incoming);
        NativeNavigation.Selection next = cache.navigation.select(cache.projectID, cache.chatID, cache.projects, incoming);
        if (!next.project.equals(cache.projectID) || !next.chat.equals(cache.chatID)) { cache.chat = null; cache.permission = ""; }
        cache.projectID = next.project; cache.chatID = next.chat;
        if (cache.chat != null) for (int i = 0; i < incoming.length(); i++) {
            JSONObject metadata = at(incoming, i);
            if (!cache.chatID.equals(metadata.optString("id"))) continue;
            cache.chat = NativeChatState.copy(cache.chat);
            for (String field : new String[] {"title", "participants", "origin_kind", "kanban_item_ids"}) NativeChatState.put(cache.chat, field, metadata.opt(field));
            if (metadata.has("library_mcp_selection")) NativeChatState.put(cache.chat, "library_mcp_selection", metadata.opt("library_mcp_selection"));
            NativeChatState.copyNativeHistoryMetadata(cache.chat, metadata);
            NativeChatState.copyCapabilities(cache.chat, metadata);
            break;
        }
        cache.sidebar.select(cache.projectID, cache.chatID, cache.projects, cache.chats);
        cache.cached = true;
    }

    private void acceptServerProfiles(ServerProfiles.Server server, ServerWorkspace cache, JSONObject value) {
        if (!cache.directory.accept(value)) return;
        cache.profiles = cache.directory.people;
        for (int i = 0; i < cache.profiles.length(); i++) {
            JSONObject person = at(cache.profiles, i);
            if (cache.userID.equals(person.optString("id"))) { rememberAccount(server, person); break; }
        }
    }

    private void probeServer(ServerProfiles.Server server) {
        probeServer(server, false);
    }

    private void probeServer(ServerProfiles.Server server, boolean force) {
        if (destroyed || (!foreground && !sharingAdb(server.id)) || !server.enabled || server.plan.ordered(null).isEmpty()) return;
        if (server.trusted() && !trustedProfileCurrent(server)) return;
        ServerRuntime runtime = serverRuntimes.computeIfAbsent(server.id, key -> new ServerRuntime());
        if (runtime.selecting || runtime.federationSignIn != null) return;
        ConnectionRouter.Candidate<Client> current = runtime.candidate;
        if (startTrustedSignIn(server, false)) return;
        if (!force && current != null && current.health.healthy() && current.sessionChecked) {
            long age = current.client.responseAgeMillis();
            if (age >= 0 && age < ConnectionRecovery.QUIET_CHECK_MILLIS) return;
        }
        runtime.selecting = true;
        final int sessionEpoch = runtime.sessionEpoch;
        String account = current == null || current.session == null ? "" : current.session.userID;
        boolean awaitingLogin = current != null && (current.health.problem.equals("login") || current.health.problem.equals("approval")
                || current.health.problem.equals("starting") || current.health.healthy() && current.session == null);
        List<ConnectionPlan.Endpoint> endpoints = server.plan.autoSwitch && !awaitingLogin
                ? server.plan.ordered(current == null ? null : current.endpoint.mode)
                : server.plan.candidates(current == null ? server.plan.selected : current.endpoint.mode);
        // 所有可用线路都没有原会话时，也要接收明确的未登录结果，清理旧缓存。
        routes(server).select(endpoints, account, true, true, new ConnectionRouter.Listener<Client>() {
            public void replacing(Client previous) { stopServerFeed(runtime); runtime.candidate = null; }
            public void sampled(ConnectionPlan.Endpoint endpoint, ConnectionRecovery.Snapshot health, boolean signedIn) {
                runtime.health.keySet().retainAll(server.plan.ordered(null));
                runtime.health.put(endpoint, health);
                runtime.states.put(endpoint.mode, health.healthy() ? tr("Available", "可用") : tr("Unavailable", "不可用"));
                updateConnectionSettings(); renderNavigation();
            }
            public void selected(ConnectionRouter.Candidate<Client> sample) {
                runtime.selecting = false;
                if (!server.enabled || destroyed) return;
                boolean currentSession = runtime.sessionEpoch == sessionEpoch;
                boolean freshSessionCheck = currentSession && sample.sessionChecked;
                ConnectionRouter.Candidate<Client> candidate = runtime.recordSample(sample, currentSession);
                boolean selected = server.id.equals(serverProfiles.selected);
                if (!selected && candidate.health.healthy() && (current == null || !current.health.healthy()))
                    revalidatePushOnReconnect(server.id);
                if (freshSessionCheck && candidate.session != null) try {
                    JSONObject value = new JSONObject(candidate.session.json);
                    rememberServerName(server, value);
                    if (!selected) rememberAccount(server, value.optJSONObject("user"));
                } catch (Exception ignored) {}
                else if (freshSessionCheck && !selected) forgetAccount(server);
                if (freshSessionCheck && !selected && candidate.session == null && startTrustedSignIn(server, false)) return;
                if (selected) { routeStates.putAll(runtime.states); adoptConnection(candidate, freshSessionCheck); }
                else syncServerFeed(server);
                renderNavigation();
            }
            public void unavailable() { runtime.selecting = false; renderNavigation(); }
        });
    }

    private void addServer() {
        if (newServer != null) return;
        if (settingsOpen) closeSettings();
        newServer = new ServerProfiles.Server(UUID.randomUUID().toString(), "", new ConnectionPlan("", "", ConnectionMode.DIRECT, true));
        newServer.enabled = false;
        openSettings();
    }

    private boolean persistNewServer(ConnectionPlan plan) {
        if (newServer == null) return true;
        try {
            plan = plan.validated();
        } catch (IllegalArgumentException error) {
            if (connectionSettings != null) for (ConnectionMode mode : ConnectionMode.values()) {
                try {
                    String address = plan.origin(mode);
                    if (!address.isEmpty()) { if (mode == ConnectionMode.RELAY) new RelayPairing(address); else new OriginPolicy(address); }
                } catch (IllegalArgumentException invalid) { connectionSettings.input(mode).setError(invalid.getMessage()); }
            }
            return false;
        }
        ServerProfiles.Server server = newServer;
        server.name = serverSettings.name.getText().toString().trim();
        server.plan = plan;
        if (serverProfiles.entries.contains(server)) {
            connectionDraft = plan; saveServers(); settingsPage(); renderNavigation();
            return true;
        }
        // Keep this creation session's remaining fields until close or Connect.
        // The first profile has no previous server whose draft selectServer can capture.
        if (serverProfiles.entries.isEmpty()) connectionDraft = plan;
        serverProfiles.entries.add(server);
        selectServer(server.id);
        return true;
    }

    private void editConnectionPlan(ConnectionPlan plan) {
        connectionDraft = plan;
        if (plan.autoSwitch != connectionPlan.autoSwitch) {
            connectionPlan = connectionPlan.automatic(plan.autoSwitch);
            getPreferences(MODE_PRIVATE).edit().putBoolean("automaticConnections", plan.autoSwitch).apply();
            shareConnectionPlan(serverProfiles.active(), connectionPlan); saveServers();
            if (connectionRouter != null) connectionRouter.cancel();
            routeSelecting = false;
        }
        updateConnectionSettings();
    }

    private static boolean sameConnectionAddresses(ConnectionPlan first, ConnectionPlan second) {
        return first.direct.equals(second.direct) && first.tailscale.equals(second.tailscale) && first.relay.equals(second.relay);
    }

    private void shareConnectionPlan(ServerProfiles.Server owner, ConnectionPlan plan) {
        boolean changed = !sameConnectionAddresses(owner.plan, plan);
        owner.plan = plan;
        for (ServerProfiles.Server server : serverProfiles.entries) {
            if (changed && server.connectionID().equals(owner.connectionID())) removeAdbSession(server);
            if (server == owner || !server.connectionID().equals(owner.connectionID())) continue;
            server.plan = plan;
            ServerRuntime runtime = serverRuntimes.get(server.id);
            if (runtime != null) {
                stopServerFeed(runtime);
                if (runtime.router != null) runtime.router.stop();
                runtime.candidate = null; runtime.selecting = false; runtime.health.clear(); runtime.states.clear();
            }
        }
    }

    /** 组合快照局部通知已登记的展示层；本地偏好与系统事件不调用 render()。 */
    private void refreshTypographySnapshot() {
        if (typographyPreferences == null || appearancePreferences == null) return;
        appearancePreferences.systemMoreContrast(appearanceSignals.moreContrast);
        int width = root != null && root.getWidth() > 0 ? root.getWidth() : getWindow().getDecorView().getWidth();
        if (width == 0) width = Math.round(getResources().getConfiguration().screenWidthDp * getResources().getDisplayMetrics().density);
        NativeAppearanceSnapshot snapshot = appearanceRuntime.refresh(theme, typographyPreferences.snapshot(), appearancePreferences.snapshot(), appearanceSignals,
                getResources().getConfiguration(), getResources().getDisplayMetrics(), width, locale());
        if (ui != null) ui.refreshPresentation(snapshot, locale());
        if (root != null && snapshot.paletteChanged) {
            root.setBackgroundColor(snapshot.palette.surface);
            NativeWindow.palette(getWindow(), snapshot.palette);
        }
    }

    /** 本地外观只更新存活的展示层，不能停止媒体、重连或重建历史与输入。 */
    private void refreshLocalPresentation() {
        boolean dark = theme.equals("dark") || theme.equals("system")
                && (getResources().getConfiguration().uiMode & Configuration.UI_MODE_NIGHT_MASK) == Configuration.UI_MODE_NIGHT_YES;
        setTheme(dark ? R.style.SpoolDarkTheme : R.style.SpoolTheme);
        // 子窗口从父 UI 继承 locale；必须在组合快照通知之前提交语言，保留当前已解析色板。
        if (ui != null && !ui.locale.equals(locale())) ui.refreshPresentation(ui.dark, locale());
        refreshTypographySnapshot();
        if (ui != null && root != null) {
            root.setBackgroundColor(ui.surface);
            NativeWindow.palette(getWindow(), ui.currentPalette());
            root.requestApplyInsets(); root.invalidate();
        }
        if (appearanceDialog != null) appearanceDialog.refreshPreferences(theme, language);
        if (settingsDialog != null) settingsDialog.refreshPreferences(theme, language);
    }

    private void saveLocalPreferences() {
        getPreferences(MODE_PRIVATE)
                .edit()
                .putString("theme", theme)
                .putString("language", language)
                .apply();
    }

    private void setDesktopAvailable(boolean available) {
        desktopAvailable = available;
        if (sidebar != null) sidebar.desktop(available, this::openDesktop);
    }

    private void openDesktop() {
        if (desktopDialog != null || !foreground || destroyed || user == null || client == null) return;
        final Client captured = client;
        final String auth = csrf, loc = locale();
        captureDraft(); closeSettings(); closeDrawer(); closePeople(); closeImagePreview();
        desktopDialog = new NativeDesktopDialog(ui, new NativeDesktopConnection.Transport() {
            public JSONObject request(String path, boolean post) throws Exception {
                return (JSONObject) MainActivity.this.request(captured, path, post ? object() : null, auth, loc);
            }
            public NativeDesktopFiles.Transport files(String token) throws Exception {
                return new NativeDesktopFileTransport(captured, token, auth, loc);
            }
            public NativeDesktopConnection.Wire open(String token, NativeDesktopConnection.Listener listener) throws Exception {
                spoolnet.DesktopStream stream = captured.openDesktop(token, new spoolnet.DesktopListener() {
                    public void onOpen() { listener.opened(); }
                    public void onMessage(byte[] data, boolean binary) { listener.message(data, binary); }
                    public void onClosed(long status) { listener.ended(); }
                });
                return new NativeDesktopConnection.Wire() {
                    public void send(String command) throws Exception { stream.send(command); }
                    public void image(byte[] png) throws Exception { stream.sendClipboardImage(png); }
                    public void close() { stream.close(); }
                };
            }
        }, io, () -> { if (desktopDialog != null && !desktopDialog.isShowing()) desktopDialog = null; }, serverProfiles.active().displayName());
        desktopDialog.show();
    }

    private void closeDesktop() {
        NativeDesktopDialog current = desktopDialog;
        desktopDialog = null;
        if (current != null) current.dismiss();
    }

    private void updatePreferences(String nextTheme, String nextLanguage) {
        if (theme.equals(nextTheme) && language.equals(nextLanguage)) return;
        theme = nextTheme; language = nextLanguage;
        saveLocalPreferences();
        refreshLocalPresentation();
    }

    private void updateConnectionSettings() {
        if (!settingsOpen || connectionText == null) return;
        refreshServerVersion();
        if (newServer != null) {
            ConnectionPlan plan = connectionSettings.plan();
            connectionSettings.bind(plan.selected, false, false, false, !plan.tailscale.isEmpty(), Map.of(), "");
            return;
        }
        String message = networkMessage == null || networkMessage.isEmpty() ? "" : "\n\n" + networkMessage;
        if (connectionMode == ConnectionMode.RELAY) {
            String path = connectionInfo == null ? "" : connectionInfo.optString("path");
            connectionHint.setText(tr("Paired identity verified on both LAN and relay.", "局域网和中继均验证已配对的服务器身份。"));
            if (connectionSettings != null) bindConnectionSettings(presentationLabel(path.equals("lan") ? tr("LAN", "局域网直连") : path.equals("relay") ? tr("Relay", "中继") : tr("Connecting", "连接中"), "\nHTTPS: ", httpsState, message));
            return;
        }
        if (connectionMode == ConnectionMode.DIRECT) {
            connectionHint.setText(localizedString(R.string.connection_direct_note));
            String summary = localizedString(R.string.connection_direct_summary, httpsState, message);
            if (connectionSettings != null) bindConnectionSettings(summary);
            return;
        }
        connectionHint.setText("");
        String state =
                tailnetState.equals("Running")
                        ? tr("Running", "运行中")
                        : tailnetState.equals("NeedsLogin")
                                ? tr("Sign-in required", "等待登录")
                                : tailnetState.equals("NeedsMachineAuth")
                                        ? tr("Device approval required", "等待设备批准")
                                        : tailnetState.equals("Starting")
                                                ? tr("Starting", "启动中")
                                                : tr("Disconnected", "未连接");
        String path = tr("Waiting for node probe", "等待节点探测"),
                latency = "—",
                target = "—",
                sampled = "—";
        if (connectionInfo != null) {
            String kind = connectionInfo.optString("path");
            path =
                    kind.equals("direct")
                            ? tr("Direct", "直连")
                            : kind.equals("derp")
                                    ? "DERP " + connectionInfo.optString("relay")
                                    : kind.equals("peer-relay")
                                            ? "Peer Relay"
                                            : tr("Unknown", "未知");
            if (connectionInfo.has("latencyMs") && !connectionInfo.isNull("latencyMs"))
                latency =
                        String.format(
                                Locale.getDefault(),
                                "%.1f ms",
                                connectionInfo.optDouble("latencyMs"));
            target = connectionInfo.optString("targetIP", "—");
            long time = connectionInfo.optLong("sampledAtMs");
            if (time > 0) sampled = DateFormat.getTimeInstance().format(new java.util.Date(time));
        }
        String summary =
                localizedString(
                        R.string.connection_summary,
                        state,
                        path,
                        latency,
                        target,
                        httpsState,
                        sampled,
                        message);
        if (connectionSettings != null) bindConnectionSettings(summary);
    }

    private void bindConnectionSettings(String summary) {
        connectionSettings.bind(routeSelecting ? connectionPlan.selected : connectionMode, connected, client != null || routeSelecting, routeSelecting,
                !connectionDraft.tailscale.isEmpty(), routeStates, summary,
                serverConnectionStates().getOrDefault(serverProfiles.selected, "disconnected"));
    }

    private void workspacePage() {
        NativeAttachmentDrop.Page page = ui.workspace();
        NativeUi.Header header = ui.new Header(tr("Workspace", "工作空间"), projectHeading(),
                this::openSidebar, this::openOnlinePeople, () -> openFiles("."));
        workspaceHeader = header;
        updateMeetingIndicators();
        updateHeaderPeople();
        heading = header.title;
        subheading = header.subtitle;
        page.addView(header);
        page.addView(ui.divider());
        historyScrollState.select(authEpoch + "\n" + selectionEpoch + "\n" + chatID);
        if (useMarkwonHistory) {
            markwonHistory = new NativeMarkwonHistory(ui, historyScrollState, this::openMessageLink);
            ui.beforeDisclosure = markwonHistory::preservePosition;
        } else {
            // Delta-based fling steps preserve corrections when virtual rows change height.
            history = new NestedScrollView(this);
            history.setFillViewport(true);
            history.setVerticalScrollBarEnabled(false);
            historyContent = padded(12, 25);
            transcriptViews = new NativeKeyedViews(historyContent);
            history.addView(historyContent);
            historyScroll = new NativeHistoryScroll(history, historyContent, historyScrollState, 90 * getResources().getDisplayMetrics().density);
            ui.beforeDisclosure = historyScroll::preservePosition;
        }
        // Keep message/shadow overflow inside the scrolling viewport. The page
        // itself permits overflow so the composer's shadow can reach the history.
        FrameLayout historyViewport = new FrameLayout(this);
        historyViewport.addView(markwonHistory != null ? markwonHistory : history, new FrameLayout.LayoutParams(-1, -1));
        page.addView(historyViewport, new LinearLayout.LayoutParams(-1, 0, 1));
        composerView = ui.new Composer(composerHint(), this::pickFiles, this::chooseModel,
                this::choosePermission, this::sendOrStop, this::toggleVoiceMode,
                this::startVoiceRecording, this::finishVoiceRecording, this::cancelVoiceTake, this::playVoiceClip);
        if (remoteAgents == null) remoteAgents = new NativeRemoteAgents(new NativeRemoteAgents.Host() {
            public void request(JSONObject input, java.util.function.Consumer<Object> done, java.util.function.Consumer<Exception> failed) {
                api("/federation/agents", input, done::accept, failed);
            }
            public void parent(java.util.function.Consumer<String> done, java.util.function.Consumer<Exception> failed) {
                ensureRemoteParent(done, failed);
            }
            public void changed() { updateComposer(); }
            public void error(Exception error) { commandFailed(error); }
            public void open(String url) { openBrowser(url); }
            public void openChat(String id) { MainActivity.this.openChat(id); }
        });
        remoteAgents.attach(ui, composerView);
        kanbanMentions=new NativeKanbanMentions(ui,composerView,this::readProjectFile,remoteAgents);
        composerView.commands.clientMenu=kanbanMentions;
        composer = composerView.input;
        new NativeAttachmentDrop(this, ui, composerView.box,
                this::canAddAttachments, this::addAttachmentUris).advertiseOn(page);
        fileBar = composerView.attachments;
        modelButton = composerView.model;
        permissionButton = composerView.permission;
        send = composerView.send;
        commandResultsView = new NativeCommandNotice(ui, "", null);
        commandResultsView.setVisibility(View.GONE);
        composerView.addView(commandResultsView, composerView.indexOfChild(composerView.box), new LinearLayout.LayoutParams(-1, -2));
        queuedView = new NativeQueuedMessages(ui, id -> queueAction(id, "steer"), id -> queueAction(id, "delete"),
                this::editQueuedMessage, (id, before) -> queueAction(id, "move", before));
        composerView.addView(queuedView, composerView.indexOfChild(composerView.box), new LinearLayout.LayoutParams(-1, -2));
        composerView.commands.steer = () -> deliver(true);
        composerView.commands.queue = () -> deliver(false);
        failedSendRows = ui.column();
        displayedFailedSends = java.util.Collections.emptyList();
        displayedFailedVoices = java.util.Collections.emptyList();
        composerView.addView(failedSendRows, composerView.indexOfChild(composerView.box), new LinearLayout.LayoutParams(-1, -2));
        touchDraft(draft());
        composer.setText(draft().text);
        composer.addTextChangedListener(new TextWatcher() {
            public void beforeTextChanged(CharSequence value, int start, int count, int after) {}
            public void onTextChanged(CharSequence value, int start, int before, int count) {
                Draft current = draft(); current.text = value.toString(); touchDraft(current);
                updateComposer();
            }
            public void afterTextChanged(Editable value) {}
        });
        page.addView(composerView, new LinearLayout.LayoutParams(-1, -2));
        final NativeHistoryScroll behavior = historyScroll;
        final NativeMarkwonHistory recycler = markwonHistory;
        chatPresentation.beforeReflow = () -> {
            if (recycler != null && markwonHistory == recycler) recycler.preserveTypographyPosition();
            else if (behavior != null && historyScroll == behavior) behavior.preserveTypographyPosition();
        };
        chatPresentation.paint(historyViewport, snapshot -> {
            if (recycler != null && markwonHistory == recycler) recycler.reduceMotion(snapshot.reduceMotion);
            else if (behavior != null && historyScroll == behavior) behavior.reduceMotion(snapshot.reduceMotion);
        });
        composerDock = new NativeComposerDock(ui, page, composerView, () -> {
            if (foreground && !destroyed && user != null) {
                if (recycler != null && markwonHistory == recycler) recycler.latest();
                else if (behavior != null && historyScroll == behavior) behavior.latest();
            }
        });
        composerDock.swipes(direction -> drawer == null && peoplePanel == null && !settingsOpen
                        && user != null && !routeLoginRequired && ui.activePopover == null
                        && (direction > 0 || canOpenFileSidebar()),
                new NativeSwipeLayout.SwipeListener() {
                    private NativeDrawer opening;
                    @Override public void drag(int direction, float distance) {
                        if (opening == null) {
                            if (direction > 0) openSidebar(false); else openFiles(".", false);
                            opening = (NativeDrawer) drawer;
                        }
                        if (drawer == opening) opening.drag(distance, true);
                    }
                    @Override public void release(int direction, boolean commit) {
                        NativeDrawer previous = opening;
                        opening = null;
                        if (previous == null || drawer != previous) return;
                        if (commit) previous.show(); else closeDrawer();
                    }
                });
        if (recycler != null) recycler.onFollowing(composerDock::following); else behavior.onFollowing(composerDock::following);
        root.addView(composerDock, new FrameLayout.LayoutParams(-1, -1));
        renderFiles();
        renderChat();
        updateComposer();
    }

    private void updateFailedSends() {
        Draft current = draft();
        if (chat != null) current.failedVoices.removeIf(voice -> {
            if (!hasVoiceReceipt(chat, voice.id)) return false;
            voice.recorded.deleteLocalFile(); return true;
        });
        List<NativeSubmission<Attachment>> failed = writable() ? current.failed : java.util.Collections.emptyList();
        List<VoiceDraft> voices = writable() ? current.failedVoices : java.util.Collections.emptyList();
        boolean editable = !current.occupied(), retryable = voiceClip == null && canSendVoice();
        if (displayedFailedSends.equals(failed) && failedSendEditable == editable
                && displayedFailedVoices.equals(voices) && failedVoiceRetryable == retryable) return;
        displayedFailedSends = new ArrayList<>(failed); failedSendEditable = editable;
        displayedFailedVoices = new ArrayList<>(voices); failedVoiceRetryable = retryable;
        failedSendRows.removeAllViews();
        for (NativeSubmission<Attachment> send : displayedFailedSends) {
            LinearLayout row = ui.row();
            row.addView(new NativeDeliveryStatus(ui, "failed", editable ? () -> {
                if (draft() != current || current.occupied() || !current.failed.remove(send)) return;
                current.text = send.message; current.files.addAll(send.files); current.kanbanThreads.addAll(send.kanbanThreads); current.contextThreads.addAll(send.contextThreads); touchDraft(current);
                composer.setText(current.text); composer.setSelection(current.text.length());
                renderFiles(); composer.requestFocus();
            } : null), new LinearLayout.LayoutParams(0, -2, 1));
            row.addView(ui.icon("close", 15, ui.t("Dismiss"), () -> {
                if (draft() == current && current.failed.remove(send)) updateComposer();
            }), new LinearLayout.LayoutParams(dp(32), dp(32)));
            failedSendRows.addView(row);
        }
        for (VoiceDraft voice : displayedFailedVoices) {
            LinearLayout row = ui.row(); row.setGravity(Gravity.CENTER_VERTICAL);
            row.addView(ui.decorativeIcon("mic", 14), new LinearLayout.LayoutParams(dp(24), dp(24)));
            LinearLayout details = new LinearLayout(this); details.setOrientation(LinearLayout.VERTICAL);
            details.addView(presentationText(presentationLabel(ui.t("Send failed"), " · ", NativeVoiceRecorder.formatDuration(voice.recorded.durationMs)), "text.secondary", "error"));
            String preview = voice.message.trim();
            if (preview.isEmpty() && !voice.files.isEmpty()) preview = voice.files.get(0).name;
            if (!preview.isEmpty()) {
                TextView caption = presentationText(preview, "text.secondary", "muted");
                caption.setSingleLine(true); caption.setEllipsize(TextUtils.TruncateAt.END);
                details.addView(caption);
            }
            row.addView(details, new LinearLayout.LayoutParams(0, -2, 1));
            View retry = presentationButton(ui.t("Retry"), false, true, () -> retryVoice(current, voice));
            retry.setEnabled(retryable);
            row.addView(retry);
            row.addView(ui.icon("close", 15, ui.t("Dismiss"), () -> {
                if (draft() == current && current.failedVoices.remove(voice)) {
                    voice.recorded.deleteLocalFile(); updateComposer();
                }
            }), new LinearLayout.LayoutParams(dp(32), dp(32)));
            failedSendRows.addView(row);
        }
    }

    private String composerHint() {
        if (projectID.isEmpty()) return tr("Waiting for project access", "等待项目访问权限");
        if (!writable()) return tr("Read-only", "只读");
        return ui.t("Message {agent}", "agent", NativeAgentPresentation.name(backend));
    }

    private String projectName() {
        for (int i = 0; i < projects.length(); i++)
            if (at(projects, i).optString("id").equals(projectID))
                return at(projects, i).optString("name");
        return tr("Local agent workspace", "本地 agent 工作空间");
    }

    private String projectHeading() {
        ServerProfiles.Server server = serverProfiles.active();
        if (server != null) for (int i = 0; i < projects.length(); i++) {
            JSONObject project = at(projects, i);
            if (project.optString("id").equals(projectID))
                return project.optString("name") + " · " + ServerProfiles.serverName(server.serverName);
        }
        return projectName();
    }

    private JSONObject chatProject() {
        if (user == null || !chatID.isEmpty() && (chat == null || !chatID.equals(chat.optString("id")))) return null;
        for (int i = 0; i < projects.length(); i++)
            if (at(projects, i).optString("id").equals(projectID)) return at(projects, i);
        return null;
    }

    private boolean writable() {
        JSONObject project = chatProject();
        return project != null && (chat == null ? project.optBoolean("can_create", true) : NativeChatState.canEdit(chat));
    }

    private String compactRequestScope() {
        return authEpoch + "\n" + serverProfiles.selected + "\n" + (user == null ? "" : user.optString("id")) + "\n" + chatID;
    }

    private boolean compactBlocked() {
        return NativeChatState.hasCommandOperation(chat) || uncertainCompactRequests.contains(compactRequestScope());
    }

    private JSONArray commandResultsPresentation() {
        JSONArray results = chat != null && chatID.equals(chat.optString("id")) ? chat.optJSONArray("command_results") : null;
        if (results == null) return null;
        JSONArray presented = new JSONArray();
        for (int i = 0; i < results.length(); i++) {
            JSONObject result = results.optJSONObject(i);
            if (result != null && "goal".equals(result.optString("kind"))) {
                JSONObject copy = NativeChatState.copy(result);
                String raw = result.optString("message");
                int nl = raw.indexOf('\n');
                String message;
                if (nl >= 0) {
                    String first = raw.substring(0, nl);
                    if (first.endsWith("\r")) first = first.substring(0, first.length() - 1);
                    message = presentationLabel(ui.t(first), "\n", raw.substring(nl + 1));
                } else {
                    message = ui.t(raw);
                }
                if ("unverified".equals(result.optString("history_status"))) {
                    message = message.isEmpty()
                            ? ui.t("Goal history could not be confirmed. Reload this chat to check its native history.")
                            : message + "\n" + ui.t("Goal history could not be confirmed. Reload this chat to check its native history.");
                }
                NativeChatState.put(copy, "message", message);
                presented.put(copy);
            } else if (result != null && (result.has("history_status") || "/compact".equals(result.optString("command")))) {
                JSONObject copy = NativeChatState.copy(result);
                String statusKey = NativeChatState.commandOperationStatusKey(result);
                String historyKey = "Compacted history could not be confirmed. Reload this chat to check its native history.";
                String status = ui.t(statusKey);
                if ("unverified".equals(result.optString("history_status"))) status += "\n" + ui.t(historyKey);
                java.util.Set<String> known = java.util.Set.of(statusKey, historyKey,
                        "Context compaction failed; the native history may have changed.",
                        "Context compaction result is unknown; the native history may have changed.");
                StringBuilder message = new StringBuilder(status);
                for (String line : result.optString("message").split("\\R")) {
                    String trimmed = line.trim();
                    if (trimmed.isEmpty() || known.stream().anyMatch(key -> trimmed.equals(key) || trimmed.equals(ui.t(key)))) continue;
                    message.append('\n').append(line);
                }
                NativeChatState.put(copy, "message", message.toString());
                presented.put(copy);
            } else presented.put(results.opt(i));
        }
        return presented;
    }

    private boolean stoppable() {
        return chatProject() != null && NativeChatState.canStop(chat);
    }

    private boolean isMeetingNotesChat() {
        return chat != null && "meetings".equals(chat.optString("project_plugin"));
    }

    private boolean canOpenFileSidebar() {
        // 等会话类型确认后，再发出工作区请求。
        return chatID.isEmpty() || chat != null && chatID.equals(chat.optString("id")) && !isMeetingNotesChat();
    }

    private boolean canRespondToApproval() {
        return chatProject() != null && chat != null && !isMeetingNotesChat() && chat.optBoolean("can_control");
    }

    private boolean showStop(JSONObject activeTurn, boolean hasDraft) {
        return activeTurn != null && (!writable() || !hasDraft);
    }

    private boolean fileWorkspaceReadOnly() {
        return !chatID.isEmpty() && (!canOpenFileSidebar() || NativeChatState.delegatedChild(chat));
    }

    private boolean canUploadFiles() {
        if (user == null || routeLoginRequired || fileWorkspaceReadOnly()) return false;
        for (int i = 0; i < projects.length(); i++)
            if (at(projects, i).optString("id").equals(projectID)) return at(projects, i).optBoolean("can_upload", false);
        return false;
    }

    private void closeProjectUpload() { if (projectUpload != null) { projectUpload.close(); projectUpload = null; } }

    private void updateComposer() {
        // 兼容字段只用于展示和历史；动态配置仅来自 Agent 设置。
        if (NativeAgentPresentation.supportsAgentConfig(backend)) model = effort = permission = "";
        forkState.disabled(chat == null || forkDisabled(chat));
        if (workspaceHeader != null) workspaceHeader.filesButton.setVisibility(canOpenFileSidebar() ? View.VISIBLE : View.GONE);
        updateChatOptions();
        renderNavigation();
        ensureAgentConfigDirectory();
        bindAgentConfigMenu();
        if (composer == null || composerView == null) return;
        JSONObject activeTurn = NativeChatState.runningTurn(chat);
        JSONObject activeOperation = NativeChatState.commandOperation(chat);
        boolean operationBlocked = compactBlocked();
        boolean running = operationBlocked || activeTurn != null || chat != null && chat.optString("status").equals("running");
        boolean preparingDSH = dshPreparationPending();
        boolean preparingAgent = preparingDSH || acpPreparationPending();
        boolean awaitingDSHIdentity = dshPreparation != null && dshPreparation.prepared;
        boolean stopping = activeTurn != null && (stoppingTurns.contains(activeTurn.optString("id"))
                || activeSubmission(activeTurn) != null && pendingSend.stopRequested);
        if (remoteAgents != null) remoteAgents.bind(authEpoch + "\n" + serverProfiles.selected + "\n" + (user == null ? "" : user.optString("id")) + "\n" + projectID + "\n" + draftVersion,
                chatID, user != null && user.optString("source_server_id").isEmpty() && !routeLoginRequired,
                foreground && !destroyed && !preparingAgent && !awaitingDSHIdentity, writable(), busy, running, federationTargets);
        boolean remote = writable() && remoteAgents != null && remoteAgents.targeted();
        boolean remoteBusy = remoteAgents != null && remoteAgents.busy();
        boolean showVoice = asrReady && !remote && writable() && !projectID.isEmpty();
        if (!operationBlocked && (!showVoice || (voiceInputScope != null && !voiceInputCurrent()))) resetVoiceInput();
        if (voiceMode && composer.hasFocus()) {
            ((android.view.inputmethod.InputMethodManager) getSystemService(INPUT_METHOD_SERVICE))
                    .hideSoftInputFromWindow(composer.getWindowToken(), 0);
            composer.clearFocus();
        }
        // Operation Stop owns the button; voice capture and its draft stay in Activity state.
        composerView.bindVoice(showVoice, !operationBlocked && voiceMode, !operationBlocked && voiceRecording, operationBlocked ? null : voiceClip);
        if (composerView.voice != null) composerView.voice.setEnabled(writable());
        if(kanbanMentions!=null)kanbanMentions.bind(authEpoch+"\n"+serverProfiles.selected,projectID,foreground&&!destroyed&&writable()&&!remote,draft().kanbanThreads,draft().contextThreads);
        if(kanbanMentions!=null)kanbanMentions.bindConversation(authEpoch+"\n"+serverProfiles.selected,projectID,chatID,
                chat!=null&&chatID.equals(chat.optString("id"))?array(chat,"kanban_item_ids"):new JSONArray(),
                foreground&&!destroyed&&user!=null&&!routeLoginRequired);
        composerView.commands.library(permissionScope() + "\n" + serverProfiles.selected + "\n" + (user == null ? "" : user.optString("id")),
                libraryMcpCatalog(), libraryMcpSelection(), canUseLibraryMcps() && !remote,
                libraryMcpWrites.contains(libraryMcpWriteKey()) || chatID.isEmpty() && busy, this::toggleLibraryMcp, this::restoreLibraryMcpDefaults);
        composerView.commands.catalog(backend, agentCommands(), commandCatalogMessage());
        if (NativeAgentPresentation.isACP(backend)) {
            composerView.commands.prepareAgent(canRetryACPCommandCatalog() || acpNeedsPreparation() && (acpPreparationFailed() || acpPreparationAttempted() && !acpPreparationPending()), acpPreparationPending(), retryACPCommandsAction);
            scheduleACPPreparation();
        } else {
            composerView.commands.prepareAgent(canRetryDSHCommandCatalog() || canPrepareDSHCommands() && dshPreparationFailed(), preparingDSH, retryDSHCommandsAction);
            scheduleDSHPreparation();
        }
        composerView.commands.bind(writable(), busy || remoteBusy, running);
        if (commandResultsView != null) commandResultsView.bindResults(commandResultsPresentation());
        String operationNotice = activeOperation != null ? ui.t(NativeChatState.commandOperationStatusKey(activeOperation))
                : operationBlocked ? ui.t(busy ? "Preparing native command…" : "Native command may have started. Reload this chat to check before trying again.") : "";
        composerView.commands.notice(operationNotice.isEmpty() ? goalNotice : operationNotice, () -> { goalNotice = ""; updateComposer(); });
        composerView.commands.error(goalError, () -> { goalError = ""; updateComposer(); });
        updateFailedSends();
        boolean editing = delivering() && editingQueue;
        boolean enabled = writable() && !editing && !remoteBusy && !voiceMode;
        boolean focused = composer.hasFocus();
        composer.setEnabled(enabled);
        composer.setFocusable(enabled);
        composer.setFocusableInTouchMode(enabled);
        if (!enabled && focused)
            ((android.view.inputmethod.InputMethodManager) getSystemService(INPUT_METHOD_SERVICE))
                    .hideSoftInputFromWindow(composer.getWindowToken(), 0);
        String hint = composerHint();
        composerView.input.bindHint(hint);
        composerView.add.setEnabled(canAddAttachments());
        modelButton.setEnabled(!preparingAgent && !busy && !agentConfig.savingAll() && !remoteBusy && !running && writable());
        permissionButton.setEnabled(!preparingAgent && !busy && !agentConfig.saving(NativeAgentConfig.Partition.PERMISSION) && !remoteBusy && (!remote || remoteAgents.usesDynamicPermission()) && !running && writable());
        modelButton.setVisibility(projectID.isEmpty() ? View.GONE : View.VISIBLE);
        permissionButton.setVisibility(projectID.isEmpty() || remote && !remoteAgents.usesDynamicPermission() ? View.GONE : View.VISIBLE);
        boolean hasDraft = !NativeGoalCommand.trim(composer.getText().toString()).isEmpty() || !draft().files.isEmpty();
        boolean showStop = showStop(activeTurn, hasDraft);
        if (voiceClip != null) {
            send.setKind("send");
            send.setContentDescription(ui.t("Send voice message"));
            send.setEnabled(canSendVoice());
        } else if (voiceMode && voiceRecorder != null && !voiceRecording) {
            send.setKind("spinner");
            send.setContentDescription(ui.t("Working…"));
            send.setEnabled(false);
        } else if (voiceMode) {
            send.setKind("mic");
            send.setContentDescription(ui.t(voiceRecording ? "Finish voice recording" : "Start voice recording"));
            send.setEnabled(voiceRecording || canSendVoice() && !voicePermissionPending && adbPermissionSession == -1);
        } else {
            send.setKind(showStop ? stopping ? "spinner" : "stop" : "send");
            send.setContentDescription(ui.t(showStop ? stopping ? "Stopping…" : "Stop response" : "Send message"));
            send.setEnabled(showStop ? stoppable() && !stopping : writable() && voiceSend == null
                    && (activeTurn != null ? queueingDraft(activeTurn) && !delivering()
                    : !editing && !busy && selectedAgentAvailable() && permissionReady() && hasDraft));
        }
        if (remote) {
            send.setKind(remoteBusy ? "spinner" : "send"); send.setContentDescription(ui.t("Send message"));
            send.setEnabled(voiceSend == null && !busy && !running && !remoteBusy && remoteAgents.ready() && hasDraft && draft().files.isEmpty());
        }
        if (preparingAgent) { send.setKind("spinner"); send.setContentDescription(ui.t("Preparing Agent…")); send.setEnabled(false); }
        if (operationBlocked) {
            boolean operationStopping = activeOperation != null && ("cancelling".equals(activeOperation.optString("status"))
                    || stoppingCommandOperations.contains(activeOperation.optString("id")));
            send.setVisibility(View.VISIBLE);
            send.setKind(activeOperation == null || operationStopping ? "spinner" : "stop");
            send.setContentDescription(ui.t(operationStopping ? "goal".equals(activeOperation.optString("kind")) ? "Stopping goal control…" : "Stopping context compaction…"
                    : activeOperation == null ? busy ? "Preparing native command…" : "Native command may have started. Reload this chat to check before trying again." : "Stop response"));
            send.setEnabled(activeOperation != null && stoppable() && !operationStopping);
            composerView.add.setEnabled(false);
        }
        composerView.bindVoiceHoldAction();
        if (queuedView != null) queuedView.bind(writable() && chat != null ? deliveryQueue() : null, activeTurn != null, delivering(), NativeAgentPresentation.control(chat, "steering"));
        boolean usesAgentConfig = NativeAgentPresentation.supportsAgentConfig(backend);
        JSONObject displayChoices = usesAgentConfig ? agentConfig.displayChoices() : null;
        String modelName = usesAgentConfig ? NativeAgentConfig.modelSummary(ui, backend, agentConfig.schemaState(),
                "deepseek-harness".equals(backend) && agentConfig.choices().has("model") ? agentConfig.trustedDirectory() : agentConfig.directory, displayChoices)
                : model.isEmpty() ? tr("CLI default", "CLI 默认") : model;
        for (int i = 0; !usesAgentConfig && i < agents.length(); i++) {
            JSONObject agent = at(agents, i);
            if (!agent.optString("backend").equals(backend)) continue;
            JSONArray models = array(agent.optJSONObject("catalog"), "models");
            for (int j = 0; j < models.length(); j++)
                if (at(models, j).optString("model").equals(model))
                    modelName = at(models, j).optString("displayName", model);
        }
        modelButton.bind(modelName, NativeAgentPresentation.icon(backend),
                presentationLabel(tr("Choose agent and model", "选择 Agent 与模型"), ": ", modelName));
        if (NativeAgentPresentation.supportsAgentConfig(backend)) permission = "";
        String effectivePermission = NativeAgentPresentation.supportsAgentConfig(backend) ? "" : permission.isEmpty() ? backend.equals("claude") ? "acceptEdits" : backend.equals("codex") ? "ask" : "" : permission;
        String permissionName = usesAgentConfig ? NativeAgentConfig.label(ui, backend, NativeAgentConfig.Partition.PERMISSION,
                currentAgentConfigState(), agentConfig.directory, displayChoices) : permissionLabel(effectivePermission);
        permissionButton.bind(permissionName,
                usesAgentConfig || effectivePermission.equals("ask") || effectivePermission.equals("manual") ? "shield-question" : "shield-check",
                presentationLabel(tr("Permissions", "权限"), ": ", permissionName));
        permissionButton.setDanger(permission.equals("bypassPermissions") || permission.equals("fullAccess"));
        if (remote) {
            NativeModelSelection remoteModel = remoteAgents.selection;
            String remoteLabel = remoteAgents.usesDynamicConfig() ? remoteAgents.modelLabel() : remoteModel.model.isEmpty() ? ui.t("CLI default") : remoteModel.model;
            modelButton.bind(remoteLabel, NativeAgentPresentation.icon(remoteModel.backend), presentationLabel(ui.t("Choose agent and model"), ": ", remoteLabel));
            if (remoteAgents.usesDynamicPermission()) {
                String remotePermission = remoteAgents.permissionLabel();
                permissionButton.bind(remotePermission, "shield-question", presentationLabel(ui.t("Permissions"), ": ", remotePermission));
                permissionButton.setDanger(false);
            }
        }
    }

    /** Save a parent record for direct delegation without starting a local Agent. */
    private void ensureRemoteParent(java.util.function.Consumer<String> done, java.util.function.Consumer<Exception> failed) {
        if (!chatID.isEmpty()) { done.accept(chatID); return; }
        final int selected = selectionEpoch;
        final String project = projectID;
        final Draft submitted = draft();
        api("/chats", createChatPayload(project, backend, submitted), value -> {
            if (selected != selectionEpoch || !project.equals(projectID) || remoteAgents == null) return;
            JSONObject created = (JSONObject) value;
            String id = created.optString("id");
            if (id.isEmpty()) { failed.accept(new IOException(ui.t("The server returned an invalid response"))); return; }
            captureDraft(); remoteAgents.adoptChat(id); chatID = id; chat = created;
            drafts.remove("new/" + project); drafts.put(id, submitted); ++selectionEpoch;
            renderChat(); startChat(); done.accept(id);
        }, failed);
    }

    private void openSidebar() {
        openSidebar(true);
    }

    private void openSidebar(boolean animate) {
        closeDrawer(false);
        main.removeCallbacks(sidebarPreparation); sidebarPreparationPending = false;
        panel = "sidebar";
        NativeDrawer overlay = new NativeDrawer(ui, false, this::closeDrawer);
        drawer = overlay;
        sidebar = preparedSidebar == null ? createSidebar() : preparedSidebar;
        preparedSidebar = null;
        overlay.sheet.addView(sidebar, new LinearLayout.LayoutParams(-1, -1));
        root.addView(overlay, new FrameLayout.LayoutParams(-1, -1));
        renderNavigation();
        overlay.show(animate);
        refreshAdbAvailability();
    }

    private NativeSidebar createSidebar() {
        NativeSidebar next = new NativeSidebar(ui, sidebarState, this::person, this::closeDrawer, this::openChat, this::newChat,
                () -> { closeDrawer(); openAvatarPicker(); }, this::openSettings, this::logout, this::loginFromSidebar, this::openAppearance);
        next.chatOptions((value, anchor) -> openChatOptions(value, anchor, false));
        next.projectPlugins(this::openProjectPlugin);
        next.kanban(this::readProjectFile,this::newThreadChat);
        next.localRecordingsAction(this::openLocalRecordings);
        return next;
    }

    private void newThreadChat(String project, JSONObject item) {
        if (busy || client == null || user == null || routeLoginRequired || destroyed) return;
        boolean allowed=false;
        for(int i=0;i<projects.length();i++){JSONObject candidate=at(projects,i);if(project.equals(candidate.optString("id"))&&candidate.optBoolean("can_create",true))allowed=true;}
        if(!allowed)return;
        closeProjectPlugin();
        newChat(project,item);
    }

    private void scheduleSidebarPreparation() {
        if (sidebarPreparationPending || destroyed || root == null || drawer != null || composerDock == null
                || user == null || routeLoginRequired || settingsOpen) return;
        sidebarPreparationPending = true;
        // Let the current page/closing animation finish before preparing the next entrance.
        main.postDelayed(sidebarPreparation, 220);
    }

    private void prepareSidebar() {
        sidebarPreparationPending = false;
        if (destroyed || root == null || drawer != null || composerDock == null || user == null
                || routeLoginRequired || settingsOpen) return;
        // 预布局不参与当前页面显示；拖动和惯性滚动期间合并刷新，打开抽屉仍直接绑定最新数据。
        if (markwonHistory != null && markwonHistory.getScrollState() != NativeMarkwonHistory.SCROLL_STATE_IDLE) {
            scheduleSidebarPreparation(); return;
        }
        if (preparedSidebar == null) preparedSidebar = createSidebar();
        bindSidebar(preparedSidebar);
        int width = root.getWidth() - root.getPaddingLeft() - root.getPaddingRight();
        int height = root.getHeight() - root.getPaddingTop() - root.getPaddingBottom();
        if (width > 0 && height > 0) {
            preparedSidebar.measure(View.MeasureSpec.makeMeasureSpec(width, View.MeasureSpec.EXACTLY),
                    View.MeasureSpec.makeMeasureSpec(height, View.MeasureSpec.EXACTLY));
            preparedSidebar.layout(0, 0, width, height);
        }
    }

    private void clearSidebarPreparation() {
        main.removeCallbacks(sidebarPreparation); sidebarPreparationPending = false;
        if (preparedSidebar != null) preparedSidebar.deactivate();
        preparedSidebar = null;
    }

    private void closeDrawer() {
        closeDrawer(true);
    }

    private void closeDrawer(boolean showPage) {
        if (fileBrowser != null) fileBrowser.deactivate();
        closeProjectUpload();
        fileBrowser = null;
        FrameLayout previous = drawer;
        drawer = null;
        if (sidebar != null) sidebar.deactivate();
        sidebar = null;
        panel = "";
        if (previous instanceof NativeDrawer) ((NativeDrawer) previous).dismiss();
        else if (previous != null) root.removeView(previous);
        scheduleSidebarPreparation();
        if (sidebarPageDeferred && showPage) {
            sidebarPageDeferred = false;
            render();
        }
        updatePushView();
        if (previous != null && showPage) readSessionNotification();
    }

    private Map<String, String> serverConnectionStates() {
        Map<String, String> states = new HashMap<>();
        for (ServerProfiles.Server server : serverProfiles.entries) {
            states.put(server.id, serverConnectionState(server));
            ServerRuntime runtime = serverRuntimes.get(server.id);
            if (server.trusted() && (runtime != null && runtime.federationSignIn != null || server == serverProfiles.active() && sessionCheckBusy))
                states.put(NativeFederation.tabKey(server.federationSource, server.federationTarget), "signing-in");
        }
        if (!federationPendingTab.isEmpty()) states.put(federationPendingTab, "signing-in");
        return states;
    }

    private String serverConnectionState(ServerProfiles.Server server) {
        if (!server.enabled || server.plan.ordered(null).isEmpty()) return "disconnected";
        ServerRuntime runtime = serverRuntimes.get(server.id);
        if (runtime != null && runtime.federationSignIn != null) return "connecting";
        ConnectionRouter.Candidate<Client> candidate = runtime == null ? null : runtime.candidate;
        boolean selected = server.id.equals(serverProfiles.selected);
        ConnectionPlan.Endpoint endpoint = selected && client != null ? new ConnectionPlan.Endpoint(connectionMode, origin)
                : candidate != null ? candidate.endpoint : server.plan.candidates(null).get(0);
        ConnectionRecovery.Snapshot health = runtime == null ? null : runtime.health.get(endpoint);
        if (health == null && candidate != null) health = candidate.health;
        if (health != null && !health.healthy())
            // Node enrollment/approval is transport setup, not Spool sign-in.
            return health.problem.equals("login") || health.problem.equals("approval") || health.problem.equals("starting") ? "connecting" : "error";
        if (health == null && !(selected && connected)) return "connecting";
        boolean ready = selected ? workspaceReady : runtime != null && runtime.feed != null && runtime.feed.events != null && runtime.feed.events.ready();
        if (selected) {
            if (user != null && !routeLoginRequired && !restoringSession)
                return ready ? "connected" : runtime != null && runtime.socketFailed ? "error" : "connecting";
            if (restoringSession || routeLoginRequired || sessionCheckBusy)
                return !sessionCheckBusy && candidate != null && !candidate.sessionChecked ? "error" : "connecting";
            return "login";
        }
        if (candidate == null) return "connecting";
        if (candidate.sessionChecked && candidate.session == null) return "login";
        if (ready) return "connected";
        if (candidate.session == null || runtime.socketFailed) return "error";
        return "connecting";
    }

    private void renderNavigation() {
        updatePushView();
        syncPushSubscriptions();
        if (pushReturn != null) main.post(this::openPushReturn);
        bindMeetingLogin();
        updateMeetingIndicators();
        if (subheading != null) subheading.setText(projectHeading());
        if (!restoringTrustedServer.isEmpty()) {
            ServerProfiles.Server saved = serverProfiles.entries.stream().filter(server -> server.id.equals(restoringTrustedServer)).findFirst().orElse(null);
            ServerProfiles.Server source = saved == null ? null : serverProfiles.entries.stream().filter(server -> server.id.equals(saved.federationSource)).findFirst().orElse(null);
            if (saved == null || !saved.enabled) restoringTrustedServer = "";
            else if (federationSource(source) != null) {
                restoringTrustedServer = "";
                if (trustedProfileCurrent(saved)) { selectServer(saved.id, null, NativeFederation.tabKey(source.id, saved.federationTarget)); return; }
            }
        }
        if (pruneTrustedSessions()) return;
        rememberAccount();
        restoreSidebarPreferences();
        sidebarState.select(projectID, chatID, projects, chats);
        if (!panel.equals("sidebar") || sidebar == null) { scheduleSidebarPreparation(); return; }
        bindSidebar(sidebar);
    }

    private void bindSidebar(NativeSidebar target) {
        target.servers(serverProfiles, serverConnectionStates(), this::chooseServer, this::addServer, federationTabs(), selectedFederationTab);
        boolean signedIn = user != null && !routeLoginRequired;
        boolean showWorkspace = signedIn || hasWorkspaceCache();
        boolean networkPending = routeSelecting || connecting && !httpsState.equals("Failed");
        ServerProfiles.Server selectedServer = serverProfiles.active();
        ServerRuntime selectedRuntime = selectedServer == null ? null : serverRuntimes.get(selectedServer.id);
        boolean trustedPending = selectedServer != null && selectedServer.trusted() &&
                (sessionCheckBusy || selectedRuntime != null && selectedRuntime.federationSignIn != null
                        || federationPendingTab.equals(NativeFederation.tabKey(selectedServer.federationSource, selectedServer.federationTarget)));
        boolean pending = networkPending || sessionCheckBusy || trustedPending;
        String action = trustedPending ? "Signing in…" : networkPending ? "Connecting…" : sessionCheckBusy ? "Restoring sign-in…" : !connected || client == null || restoringSession
                ? connectionWanted && serverProfiles.active() != null && serverProfiles.active().enabled ? "Retry" : "Connect"
                : signedIn ? "" : "Sign in";
        JSONObject account = signedIn ? ServerProfiles.displayAccount(person(user.optString("id")))
                : serverProfiles.active() == null ? new JSONObject() : serverProfiles.active().account;
        target.connection(account, action, pending);
        target.meetingRecording(visibleMeeting());
        target.localRecordingsAvailable(!meetingCapture.pendingRecordings(meetingLogin()).isEmpty());
        target.notifications(showWorkspace ? sessionNotifications : new NativeSessionNotifications());
        target.bind(signedIn ? person(user.optString("id")) : new JSONObject(), showWorkspace ? projects : new JSONArray(),
                showWorkspace ? chats : new JSONArray(), showWorkspace ? projectID : "", showWorkspace ? chatID : "",
                showWorkspace && chat != null && array(chat, "turns").length() == 0 ? backend : "", busy, !signedIn && showWorkspace);
        target.desktop(desktopAvailable, this::openDesktop);
        bindAdbSettings();
        if (target != sidebar) bindSidebarAdb(target);
    }

    private void loginFromSidebar() {
        if (serverProfiles.active() == null) { addServer(); return; }
        ServerProfiles.Server server = serverProfiles.active();
        ServerRuntime runtime = serverRuntimes.get(server.id);
        if (runtime != null && runtime.federationSignIn != null) return;
        if (routeSelecting || sessionCheckBusy) return;
        if (connectionPlan.ordered(null).isEmpty()) { openSettings(); return; }
        if (!serverProfiles.active().enabled) enableServer(serverProfiles.selected, true);
        else if (!connected || client == null) selectConnections(null, true);
        else if (server.trusted()) {
            if (!startTrustedSignIn(server, true)) restoreSession(client, generation);
        }
        else if (restoringSession) restoreSession(client, generation);
        else { closeDrawer(); render(); if (username != null) username.requestFocus(); }
    }

    private void refreshWorkspace() {
        bindWorkspaceData(true);
    }

    private void bindWorkspaceData(boolean reload) {
        if (routeLoginRequired || !foreground || destroyed || user == null || client == null) return;
        if (workspaceData == null) workspaceData = new NativeWorkspaceData(workspaceWorker, new NativeWorkspaceData.Dispatcher() {
            public void post(Runnable task) { main.post(task); }
            public void postDelayed(Runnable task, long millis) { main.postDelayed(task, millis); }
            public void remove(Runnable task) { main.removeCallbacks(task); }
        }, profileCache);
        final Client captured = client;
        final int token = generation, session = authEpoch;
        final String auth = csrf;
        String key = token + "\n" + session + "\n" + user.optString("id");
        boolean bound = workspaceData.bind(key, path -> request(captured, path, null, auth, locale()), new NativeWorkspaceData.Listener() {
            public void navigation(JSONObject value) { acceptNavigation(value); }
            public void agents(JSONArray value) { acceptAgents(value); }
            public void profiles(JSONObject value) throws Exception { acceptProfiles(value); refreshProfileViews(); }
            public void failed(Exception error, boolean initial) {
                if (token != generation || session != authEpoch || user == null) return;
                if (error instanceof ApiFailure && ((ApiFailure) error).status == 401) expire();
                else if (initial) toast(error);
            }
        });
        workspaceData.ready(workspaceReady);
        if (!bound && reload) workspaceData.reload();
        updateMissingProfiles();
    }

    private void acceptAgents(JSONArray value) {
        boolean wasAvailable = selectedAgentAvailable();
        JSONObject previousAgent = agentByBackend(backend);
        JSONObject previousLibrary = previousAgent == null ? null : previousAgent.optJSONObject("capabilities");
        agents = value;
        JSONObject currentAgent = agentByBackend(backend);
        // 即使 ready 会话仍携带旧协商能力，也比较最新 Agent 声明以刷新目录。
        boolean libraryChanged = "deepseek-harness".equals(backend) && NativeLibraryMcps.libraryCapabilitiesChanged(
                previousLibrary, currentAgent == null ? null : currentAgent.optJSONObject("capabilities"));
        if (!wasAvailable && selectedAgentAvailable() || libraryChanged) invalidatePermissions();
        if (libraryChanged && dshPreparation == null && dshAgentReady() && chat != null
                && chatID.equals(chat.optString("id")) && projectID.equals(chat.optString("project_id"))
                && backend.equals(chat.optString("backend")) && NativeChatOperations.idle(chat)) refreshLibraryMcpState(chatID);
        if (!agentsInitialized) { agentsInitialized = true; adoptModel(); }
        else updateComposer();
        if (modelPopover != null && modelPopover.isShowing()) modelMenu.bindAgents(agents);
        ensurePermissions();
    }

    private void updateMissingProfiles() {
        if (workspaceData != null && user != null) workspaceData.missing(profileCache.missing(chats, chat, presence));
    }

    private void refreshProfileViews() {
        updateHeaderPeople(); renderPeople();
        if (!settingsOpen && (historyContent != null || markwonHistory != null)) renderChat();
    }

    private void acceptNavigation(JSONObject value) { acceptNavigation(value, ""); }

    private void acceptNavigation(JSONObject value, String removedChat) {
        if (user != null && !routeLoginRequired && !restoringSession) pushNavigationEpoch = authEpoch;
        restoreSidebarPreferences();
        sidebarState.acceptPreferences(value.optJSONObject("sidebar"));
        workspaceCached = true;
        workspaceUserID = user == null ? workspaceUserID : user.optString("id");
        projects = array(value, "projects");
        if (user != null) meetingCapture.checkProjects(serverProfiles.selected, user.optString("id"), projects);
        if (projectPluginWindow instanceof NativeMeetingWindow window) {
            boolean authorized = false;
            for (int i = 0; i < projects.length(); i++) if (window.scope().project().equals(at(projects, i).optString("id"))) authorized = true;
            if (!authorized) closeProjectPlugin();
        }
        if (projectUpload != null) projectUpload.permissionsChanged();
        if (fileBrowser != null) fileBrowser.uploadPermissionsChanged();
        JSONArray incoming = array(value, "chats"), previous = chats;
        if (pendingSend != null && draftDestinationRemoved(pendingSend.key, pendingDraftProject, projects, previous, incoming, removedChat))
            pendingDraftRemoved = true;
        if (voiceSend != null && draftDestinationRemoved(voiceSend.destination, voiceSend.project, projects, previous, incoming, removedChat)) {
            voiceSend.destinationRemoved = true;
            voiceSend.voice.recorded.deleteLocalFile();
            localVoiceFiles.remove(voiceSend.optimisticID());
        }
        chats = NativeNavigation.merge(chats, incoming);
        NativeNavigation.Selection selected = navigation.select(projectID, chatID, projects, incoming);
        // A command response also covers a newly created chat that has not appeared in SSE yet.
        if (!removedChat.isEmpty() && removedChat.equals(chatID) && !containsChat(incoming, removedChat))
            selected = new NativeNavigation.Selection(selected.project, "");
        if (!selected.project.equals(projectID) || !selected.chat.equals(chatID)) {
            goalNotice = goalError = "";
            leaveComposer();
            projectID = selected.project;
            chatID = "";
            chat = null;
            invalidatePermissions();
            permission = "";
            stopHistory();
            ++selectionEpoch;
            stopChat();
            if (!selected.chat.isEmpty()) selectChat(selected.chat);
            else { render(); ensurePermissions(); }
        }
        pruneComposerDrafts(drafts, projects, previous, incoming, removedChat);
        if (chat != null)
            for (int i = 0; i < incoming.length(); i++)
                if (at(incoming, i).optString("id").equals(chatID)) {
                    try {
                        JSONObject next = at(incoming, i);
                        if (fileBrowser != null && next.optDouble("updated_at") > chat.optDouble("updated_at")) fileBrowser.refreshWorkspace();
                        if (next.optDouble("updated_at") >= chat.optDouble("updated_at")) {
                            chat.put("title", next.opt("title"));
                            chat.put("participants", next.opt("participants"));
                            chat.put("kanban_item_ids", next.opt("kanban_item_ids"));
                            if (next.has("library_mcp_selection")) chat.put("library_mcp_selection", next.opt("library_mcp_selection"));
                        }
                        NativeChatState.copyCapabilities(chat, next);
                        if (heading != null) heading.setText(chat.optString("title"));
                        if (subheading != null) subheading.setText(projectHeading());
                    } catch (Exception ignored) {
                    }
                }
        updateChatRefresh();
        renderNavigation();
        if (chat != null && !canCreateInProject() && !backend.equals(chat.optString("backend"))) {
            NativeModelSelection selection = NativeModelSelection.chat(agents, chat);
            backend = selection.backend;
            model = selection.model;
            effort = selection.effort;
            invalidatePermissions();
            permission = "";
            ensurePermissions();
        }
        updateComposer();
        ensurePermissions();
        updateMissingProfiles();
    }

    private void newChat(String id) { newChat(id,null); }

    private void newChat(String id, JSONObject item) {
        if (busy) return;
        goalNotice = goalError = "";
        leaveComposer();
        ++draftVersion;
        ++selectionEpoch;
        stopChat();
        closeDrawer(false); sidebarPageDeferred = false;
        chatID = "";
        projectID = id;
        Draft current=draft();current.contextThreads.clear();if(item!=null)current.contextThreads.add(item);
        chat = null;
        stopHistory();
        invalidatePermissions();
        permission = "";
        render();
        adoptModel();
        ensurePermissions();
    }

    private static boolean containsChat(JSONArray values, String id) {
        for (int i = 0; i < values.length(); i++) if (id.equals(values.optJSONObject(i).optString("id"))) return true;
        return false;
    }

    private String chatTitle() {
        String title = chat == null ? "" : chat.optString("title");
        return title.isEmpty() ? ui.t(projectID.isEmpty() ? "Workspace" : "New chat") : title;
    }

    private void updateChatOptions() {
        if (workspaceHeader == null) return;
        workspaceHeader.newChatButton.setVisibility(chatProject() == null ? View.GONE : View.VISIBLE);
        workspaceHeader.newChatButton.setEnabled(user != null && !routeLoginRequired && !busy && canCreateInProject());
        workspaceHeader.newChatButton.setContentDescription(ui.t("New chat in {project}", "project", projectName()));
        workspaceHeader.newChatButton.setOnClickListener(view -> {
            if (user != null && !routeLoginRequired && !busy && canCreateInProject()) newChat(projectID);
        });
        workspaceHeader.chatOptions(!chatID.isEmpty() && chat != null && user != null && !routeLoginRequired,
                chatActionPending.isEmpty() && connected, this::openChatOptions);
    }

    private void closeChatMenu() {
        if (chatMenu != null) chatMenu.dismiss();
        chatMenu = null;
        chatMenuTarget = "";
    }

    private void openChatOptions() {
        if (workspaceHeader == null || chat == null || user == null || routeLoginRequired || chatID.isEmpty() || !chatActionPending.isEmpty() || !connected) return;
        openChatOptions(chat, workspaceHeader.titleAction, true);
    }

    private void openChatOptions(JSONObject targetChat, View anchor, boolean selectedOnly) {
        if (user == null || routeLoginRequired || targetChat.optString("id").isEmpty() || !chatActionPending.isEmpty() || !connected) return;
        closeChatMenu();
        restoreSidebarPreferences();
        final String target = targetChat.optString("id");
        final int token = generation, session = authEpoch;
        chatMenuTarget = target;
        String title = targetChat.optString("title");
        chatMenu = new NativeChatMenu(ui, title.equals("New chat") ? ui.t("New chat") : title, new NativeChatMenu.Actions() {
            private JSONObject current() {
                if (destroyed || token != generation || session != authEpoch || user == null || routeLoginRequired || !connected) return null;
                if (target.equals(chatID)) return chat;
                if (!selectedOnly) for (int i = 0; i < chats.length(); i++)
                    if (target.equals(at(chats, i).optString("id"))) return at(chats, i);
                return null;
            }
            public boolean canManage() {
                JSONObject current = current();
                if (!NativeChatState.canEdit(current)) return false;
                if (target.equals(chatID)) return writable();
                for (int i = 0; i < projects.length(); i++)
                    if (at(projects, i).optString("id").equals(current.optString("project_id"))) return true;
                return false;
            }
            public boolean canRename() {
                JSONObject value = current();
                return canManage() && (NativeAgentPresentation.supportsAgentConfig(value.optString("backend"))
                        ? NativeChatOperations.canRename(value, agentByBackend(value.optString("backend")))
                        : NativeAgentPresentation.control(value, agentByBackend(value.optString("backend")), "rename"));
            }
            public boolean operationsEnabled() { return !dshPreparationPending() && !busy && !delivering() && chatActionPending.isEmpty() && NativeChatOperations.idle(current()); }
            private boolean agentSettingsAvailable() {
                JSONObject value = current();
                return target.equals(chatID) && value != null && backend.equals(value.optString("backend"))
                        && NativeAgentPresentation.supportsAgentConfig(backend) && selectedAgentAvailable() && canManage();
            }
            public boolean canPrepareAgent() { return agentSettingsAvailable(); }
            public void prepareAgent(java.util.function.Consumer<Exception> done) {
                if (!canPrepareAgent() || !operationsEnabled()) { done.accept(new IOException(ui.t("Chat session changed. Try again."))); return; }
                agentConfig.prepare(done);
            }
            public boolean canArchive() { return canManage() && NativeChatOperations.canArchive(current(), agentByBackend(current().optString("backend"))); }
            public boolean canFork() { return canManage() && NativeChatOperations.canFork(current(), agentByBackend(current().optString("backend")), projectCanCreate(current())); }
            private boolean projectCanCreate(JSONObject value) {
                if (value == null) return false;
                for (int i = 0; i < projects.length(); i++) if (at(projects, i).optString("id").equals(value.optString("project_id")))
                    return at(projects, i).optBoolean("can_create", true);
                return false;
            }
            public void fork(java.util.function.Consumer<Exception> done) {
                if (!canFork() || !operationsEnabled()) { done.accept(new IOException(ui.t("Chat session changed. Try again."))); return; }
                final int selected = selectionEpoch;
                chatActionPending = target; updateComposer();
                api("/chats/" + Uri.encode(target) + "/fork", NativeChatOperations.chatForkRequest(current()), value -> {
                    chatActionPending = ""; updateComposer();
                    if (current() == null) { done.accept(null); return; }
                    if (workspaceData != null) workspaceData.navigationChanged();
                    JSONObject fork = (JSONObject) value;
                    chats = NativeChatState.prependList(chats, fork);
                    if (selected == selectionEpoch) openChat(fork.optString("id")); else renderNavigation();
                    done.accept(null);
                }, failure -> { chatActionPending = ""; updateComposer(); done.accept(failure); });
            }
            public boolean canDelete() {
                JSONObject current = current();
                return NativeChatState.canDelete(current) && (NativeChatState.delegatedChild(current) || canManage());
            }
            public boolean hasPin() { return sidebarState.hasPin(target); }
            public void togglePin() {
                if (current() == null || !chatActionPending.isEmpty()) return;
                sidebarState.togglePin(target); renderNavigation();
            }
            public void rename(String title, java.util.function.Consumer<Exception> done) { mutate("rename", object("title", title), done); }
            public void archive(java.util.function.Consumer<Exception> done) { mutate("archive", object(), done); }
            public void delete(java.util.function.Consumer<Exception> done) { mutate("delete", object(), done); }
            private void mutate(String action, JSONObject body, java.util.function.Consumer<Exception> done) {
                if (!(action.equals("delete") ? canDelete() : action.equals("rename") ? canRename() : canArchive()) || !chatActionPending.isEmpty()) {
                    done.accept(new IOException(ui.t("Chat session changed. Try again.")));
                    return;
                }
                chatActionPending = target;
                updateComposer();
                api("/chats/" + Uri.encode(target) + "/" + action, body, value -> {
                    chatActionPending = "";
                    // Fence older fallback GETs before accepting the native mutation response.
                    if (workspaceData != null) workspaceData.navigationChanged();
                    if (action.equals("rename")) {
                        JSONObject metadata = (JSONObject) value;
                        if (chat != null && target.equals(chatID)) chat = NativeChatState.metadata(chat, metadata);
                        for (int i = 0; i < chats.length(); i++) if (target.equals(at(chats, i).optString("id")))
                            chats.put(i, NativeChatState.metadata(at(chats, i), metadata));
                        if (heading != null) heading.setText(chatTitle());
                        updateComposer();
                    } else {
                        acceptNavigation((JSONObject) value, target);
                    }
                    done.accept(null);
                }, error -> {
                    chatActionPending = "";
                    updateComposer();
                    done.accept(error);
                });
            }
        }, this::toast);
        chatMenu.show(anchor);
    }

    private void restoreSidebarPreferences() {
        ServerProfiles.Server server = serverProfiles.active();
        String owner = user != null ? user.optString("id") : server == null ? "" : server.account.optString("id");
        sidebarState.bindPreferences(this, serverProfiles.selected, owner);
        final NativeSidebarPreferences target = sidebarState.sync;
        if (target == null) return;
        final Client captured = client;
        final String auth = csrf, language = locale();
        final int token = generation, session = authEpoch;
        boolean writable = user != null && !routeLoginRequired && captured != null && connected;
        target.configure(writable ? (change, done, failed) -> io.execute(() -> {
            // Keep an already authorized operation bound to its original client
            // even when the user switches servers before the worker starts.
            try {
                JSONObject result = (JSONObject) request(captured, "/sidebar-preferences", change, auth, language);
                main.post(() -> { if (!destroyed) done.accept(result); });
            } catch (Exception error) {
                main.post(() -> { if (!destroyed) failed.accept(error); });
            }
        }) : null, () -> {
            if (!destroyed && sidebarState.sync == target) {
                boolean hadPin = sidebarState.hasPin(chatMenuTarget);
                boolean wasPinned = sidebarState.pinned.contains(chatMenuTarget);
                sidebarState.refreshPreferences();
                if (chatMenu != null && chatMenu.popup.isShowing() && (hadPin != sidebarState.hasPin(chatMenuTarget)
                        || wasPinned != sidebarState.pinned.contains(chatMenuTarget))) closeChatMenu();
                renderNavigation();
            }
        }, error -> {
            if (destroyed || token != generation || session != authEpoch || sidebarState.sync != target) return;
            if (error instanceof ApiFailure && ((ApiFailure) error).status == 401) expire();
            else toast(error);
        });
    }

    private void openChat(String id) { openChat(id, ""); }

    private void openChat(String id, String authorizedProject) {
        dismissSessionNotification(id);
        boolean deferred = sidebarPageDeferred;
        closeDrawer(false); sidebarPageDeferred = false;
        if (deferred && id.equals(chatID)) { render(); startChat(); ensurePermissions(); return; }
        if (id.equals(chatID)) { updatePushView(); ensurePermissions(); return; }
        selectChat(id, authorizedProject);
    }

    /** Restoring a selection from workspace data must preserve the user's open sidebar. */
    private void selectChat(String id) { selectChat(id, ""); }

    private void selectChat(String id, String authorizedProject) {
        if (id.equals(chatID)) return;
        goalNotice = goalError = "";
        leaveComposer();
        ++selectionEpoch;
        stopChat();
        chatID = id;
        if (!authorizedProject.isEmpty()) projectID = authorizedProject;
        else for (int i = 0; i < chats.length(); i++)
            if (at(chats, i).optString("id").equals(id)) projectID = at(chats, i).optString("project_id");
        stopHistory();
        chat = null;
        invalidatePermissions();
        permission = "";
        render();
        startChat();
    }

    // Turn ids whose rows the next renderChat must rebind; null rebinds every turn.
    private java.util.Set<String> pendingRebinds;
    private final NativeMessageFooter.ForkState forkState = new NativeMessageFooter.ForkState();

    private void renderChat() { renderChat(null); }

    private void renderChat(NativeHistoryScroll.Anchor anchor) {
        if (ui != null) ui.intelligentUI.identity(intelligentUIIdentity() + "/" + selectionEpoch + "/" + chatID);
        settleDeliveries();
        restoreEditedQueueDraft();
        forkState.disabled(chat == null || forkDisabled(chat));
        java.util.Set<String> rebinds = pendingRebinds; pendingRebinds = null;
        updateChatRefresh();
        updateMissingProfiles();
        updateSubagentsPanel();
        if (historyContent == null && markwonHistory == null) return;
        if (optimisticSend != null) {
            boolean visible = false;
            for (int i = 0; i < array(chat, "turns").length(); i++)
                visible |= optimisticSend.turnID.equals(at(array(chat, "turns"), i).optString("id"));
            if (!visible) optimisticSend = null;
        }
        Map<String, NativeTurnPresentation> turns = turnPresentations.update(authEpoch + "\n" + selectionEpoch + "\n" + chatID, chat, rebinds);
        if (markwonHistory != null) { renderMarkwonChat(turns, rebinds); return; }
        historyScroll.changing(anchor);
        transcriptViews.begin();
        if (NativeChatState.nativeHistoryNoticeVisible(chat)) transcriptViews.use("native-history-source",
                new JSONArray().put(chat.optJSONObject("native_history")).put(canImportNativeChat(chat)).put(busy).put(connected), () -> nativeHistoryNotice(chat));
        if (subagentsPanel != null) transcriptViews.use("dsh-subagents", subagentsScope + ":" + subagentsViewVersion, () -> subagentsPanel);
        JSONObject agentState = chat == null ? null : chat.optJSONObject("agent_state");
        JSONObject approval = agentState == null ? null : agentState.optJSONObject("pending_approval");
        if (approval != null) transcriptViews.use("agent-approval", new JSONArray().put(approval).put(canRespondToApproval()),
                () -> approvalCard(chatID, "", approval));
        updateHistoryLoading();
        NativeHistoryLoader.Cursor cursor = historyCursor(chat);
        boolean failed = historyLoader != null && historyLoader.failed();
        if (!cursor.error.isEmpty() || cursor.more)
            transcriptViews.use("history-notice", new JSONArray().put(!cursor.error.isEmpty()).put(cursor.more).put(failed),
                    () -> new NativeHistoryNotice(ui, !cursor.error.isEmpty(), cursor.more, failed, this::loadEarlier));
        if (chat == null || array(chat, "turns").length() == 0) {
            heading.setText(chatTitle());
            subheading.setText(projectHeading());
            transcriptViews.use("welcome", projectID + "\n" + projectName(), () -> ui.welcome(
                    ui.t(projectID.isEmpty() ? "Prepare a project first." : "What shall we build today?"),
                    projectID.isEmpty() ? ui.t("Ask your desktop administrator to create a project and grant you access.")
                            : ui.t("Describe your idea. Your agent takes it from here."),
                    projectID.isEmpty() ? ui.t("Waiting for project access") : projectName(),
                    ui.t("Run locally. Pick up anytime.")));
            transcriptViews.end();
            historyScroll.changed();
            if (transcriptViewport != null) transcriptViewport.dataChanged();
            updateComposer();
            return;
        }
        heading.setText(chat.optString("title", tr("New chat", "新对话")));
        subheading.setText(projectHeading());
        boolean virtual = array(chat, "turns").length() > 32 || array(chat.optJSONObject("transcript"), "parts").length() > 256 || transcriptViewport != null;
        if (virtual && transcriptViewport == null)
            transcriptViewport = new NativeTranscriptViewport(history, historyContent, historyScroll, historyScrollState);
        for (Map.Entry<String, NativeTurnPresentation> entry : turns.entrySet()) {
            String key = entry.getKey(); NativeTurnPresentation value = entry.getValue();
            String id = value.turn.optString("id");
            if (virtual) {
                JSONObject page = chat;
                NativeTranscriptViewport.Row row = (NativeTranscriptViewport.Row) transcriptViews.use(key + "/viewport", "viewport",
                        () -> new NativeTranscriptViewport.Row(ui));
                row.partCount = value.parts.length();
                if (rebinds == null || id.isEmpty() || rebinds.contains(id) || !row.bound()) row.bind(children -> renderTurn(page, value, key, children, true));
            } else renderTurn(chat, value, key, transcriptViews, true);
            renderLocalDeliveries(chat, value.turn, transcriptViews);
        }
        transcriptViews.end();
        historyScroll.changed();
        if (transcriptViewport != null) transcriptViewport.dataChanged();
        updateComposer();
    }

    private void closeSubagentsPanel() {
        if (subagentsPanel != null) subagentsPanel.dispose();
        subagentsPanel = null; subagentsScope = "";
    }

    private void updateSubagentsPanel() {
        if (ui == null || user == null || routeLoginRequired || !NativeDSHSubagents.eligible(chat)
                || !chatID.equals(chat.optString("id")) || !projectID.equals(chat.optString("project_id"))) {
            closeSubagentsPanel(); return;
        }
        final int token = generation, session = authEpoch, selection = selectionEpoch;
        final Client captured = client;
        final String target = chatID, root = chat.optString("native_session_id"), project = projectID;
        final String source = chat.optJSONObject("native_history").optString("source_id");
        String scope = new JSONArray().put(token).put(session).put(selection).put(target).put(project).put(source).put(root).toString();
        if (!scope.equals(subagentsScope)) {
            closeSubagentsPanel(); subagentsScope = scope; ++subagentsViewVersion;
            subagentsPanel = new NativeDSHSubagents(ui, target, root, new NativeDSHSubagents.Actions() {
                public boolean current() {
                    return !destroyed && token == generation && session == authEpoch && selection == selectionEpoch
                            && client == captured && user != null && !routeLoginRequired && target.equals(chatID)
                            && project.equals(projectID) && NativeDSHSubagents.eligible(chat)
                            && root.equals(chat.optString("native_session_id"))
                            && source.equals(chat.optJSONObject("native_history").optString("source_id"));
                }
                public void request(String path, JSONObject body, java.util.function.Consumer<JSONObject> done, java.util.function.Consumer<Exception> failed) {
                    if (!current() || body != null && (!writable() || !Boolean.TRUE.equals(chat.opt("can_control")) || !connected)) {
                        failed.accept(new IOException(ui.t("Chat session changed. Try again."))); return;
                    }
                    api(path, body, value -> { if (current()) done.accept((JSONObject) value); }, failure -> { if (current()) failed.accept(failure); });
                }
            });
            subagentsPanel.writable(writable() && Boolean.TRUE.equals(chat.opt("can_control")) && connected);
            subagentsPanel.start();
        } else subagentsPanel.writable(writable() && Boolean.TRUE.equals(chat.opt("can_control")) && connected);
    }

    private boolean canImportNativeChat(JSONObject target) {
        return target != null && canCreateInProject() && NativeChatOperations.canImport(target, agentByBackend(target.optString("backend")));
    }
    private void importNativeChat(String targetID) {
        if (chat == null || !targetID.equals(chatID) || !targetID.equals(chat.optString("id")) || user == null || routeLoginRequired || !connected
                || busy || delivering() || !chatActionPending.isEmpty() || !canImportNativeChat(chat)) return;
        NativeGoalRequest origin = new NativeGoalRequest(authEpoch, selectionEpoch, selectionKey(), "");
        JSONObject body = NativeChatOperations.bindRequest(chat, projectID);
        busy = true; goalError = ""; renderChat();
        api("/chats/native-bind", body, value -> {
            busy = false;
            if (!origin.current(authEpoch, selectionEpoch, selectionKey())) { renderChat(); return; }
            JSONObject bound = ((JSONObject) value).optJSONObject("chat");
            if (bound == null) { goalError = ui.t("Could not import chat"); renderChat(); return; }
            if (workspaceData != null) workspaceData.navigationChanged();
            chats = NativeChatState.prependList(chats, bound); openChat(bound.optString("id"));
            if (bound.optString("id").equals(chatID) && NativeChatState.isChatSnapshot(bound)) { chat = bound; renderChat(); }
        }, failure -> {
            busy = false;
            if (origin.current(authEpoch, selectionEpoch, selectionKey())) commandFailed(failure);
            renderChat();
        });
    }
    private View nativeHistoryNotice(JSONObject target) {
        LinearLayout view = padded(12, 8);
        view.addView(presentationText(NativeChatState.nativeHistoryNoticeText(ui, target), "text.secondary", "muted"));
        if (canImportNativeChat(target)) {
            Button bind = presentationButton(ui.t(busy ? "Importing…" : "Import chat"), false, true, () -> importNativeChat(target.optString("id")));
            ui.setButtonIcon(bind, "download", 15, false);
            bind.setContentDescription(ui.t("Import chat"));
            bind.setEnabled(!busy && connected && !delivering() && chatActionPending.isEmpty());
            view.addView(bind);
        }
        return view;
    }

    private String intelligentUIIdentity() {
        return new JSONArray().put(serverProfiles == null ? "" : serverProfiles.selected).put(authEpoch)
                .put(user == null ? "" : user.optString("id")).toString();
    }

    private NativeIUIContext intelligentUIContext(JSONObject page, NativeTurnPresentation value) {
        String origin = page.optString("origin_kind"), status = value.turn.optString("status");
        if (user == null || !foreground || !value.allModelAnswer || page.optBoolean("automation_chat") || !page.optString("project_plugin").isEmpty()
                || !origin.isEmpty() && !origin.equals("user") && !origin.equals("local") || !status.equals("running") && !status.equals("completed")) return null;
        List<NativeTurnExchange> exchanges = NativeTurnExchange.split(value.parts, 0, value.parts.length());
        NativeTurnExchange latest = exchanges.get(exchanges.size() - 1); int continuations = 0;
        for (int i = latest.start; i < latest.end; i++) { JSONObject part = value.parts.optJSONObject(i);
            if (part != null && part.optString("role").equals("system") && part.optString("kind").equals("continuation")) continuations++;
        }
        return ui.intelligentUI.scope("ai", value.running, status.equals("completed"), page.optString("id"), NativeChatState.renderKey(value.turn),
                new JSONArray().put(exchanges.size() - 1).put(continuations).toString());
    }

    private void renderMarkwonChat(Map<String, NativeTurnPresentation> turns, java.util.Set<String> rebinds) {
        NativeMarkwonHistory recycler = markwonHistory;
        updateHistoryLoading();
        recycler.begin();
        if (NativeChatState.nativeHistoryNoticeVisible(chat)) recycler.chrome("native-history-source", true,
                children -> children.use("source", new JSONArray().put(chat.optJSONObject("native_history")).put(canImportNativeChat(chat)).put(busy).put(connected), () -> nativeHistoryNotice(chat)));
        if (subagentsPanel != null) recycler.chrome("dsh-subagents", true, children -> children.use("panel", subagentsScope + ":" + subagentsViewVersion, () -> subagentsPanel));
        JSONObject agentState = chat == null ? null : chat.optJSONObject("agent_state");
        JSONObject approval = agentState == null ? null : agentState.optJSONObject("pending_approval");
        if (approval != null) recycler.chrome("agent-approval", true, children -> children.use("approval",
                new JSONArray().put(approval).put(canRespondToApproval()), () -> approvalCard(chatID, "", approval)));
        NativeHistoryLoader.Cursor cursor = historyCursor(chat);
        boolean failed = historyLoader != null && historyLoader.failed();
        if (!cursor.error.isEmpty() || cursor.more)
            recycler.chrome("history-notice", true, children -> children.use("notice", new JSONArray().put(!cursor.error.isEmpty()).put(cursor.more).put(failed),
                    () -> new NativeHistoryNotice(ui, !cursor.error.isEmpty(), cursor.more, failed, this::loadEarlier)));
        if (chat == null || array(chat, "turns").length() == 0) {
            heading.setText(chatTitle());
            subheading.setText(projectHeading());
            recycler.chrome("welcome", true, children -> children.use("welcome", projectID + "\n" + projectName(), () -> ui.welcome(
                    ui.t(projectID.isEmpty() ? "Prepare a project first." : "What shall we build today?"),
                    projectID.isEmpty() ? ui.t("Ask your desktop administrator to create a project and grant you access.")
                            : ui.t("Describe your idea. Your agent takes it from here."),
                    projectID.isEmpty() ? ui.t("Waiting for project access") : projectName(), ui.t("Run locally. Pick up anytime."))));
        } else {
            heading.setText(chat.optString("title", tr("New chat", "新对话"))); subheading.setText(projectHeading());
            JSONObject page = chat;
            java.util.Set<String> expanded = new java.util.HashSet<>();
            for (Map.Entry<String, NativeTurnPresentation> entry : turns.entrySet()) {
                String key = entry.getKey(); NativeTurnPresentation value = entry.getValue(); JSONObject turn = value.turn;
                String id = turn.optString("id");
                boolean refresh = rebinds == null || id.isEmpty() || rebinds.contains(id) || activityRebinds.contains(key);
                NativeActivityList.State state = activityState(page, turn);
                state.update(value.running && !value.hasFinalAnswer, state.count);
                NativeActivityList rows = null;
                if (state.open && !value.process.isEmpty()) {
                    rows = virtualActivityRows.computeIfAbsent(key, ignored -> NativeActivityList.virtualRows(ui, state,
                            this::openMessageLink, transcriptImages(page), () -> requestActivityRender(recycler, key)));
                    rows.bindVirtual(value, turnUserInput(page, value)); expanded.add(key);
                }
                recycler.chrome(key + "/heading", refresh, children -> renderTurn(page, value, key, children, false));
                if (rows != null) rows.appendVirtualRows(recycler, key + "/activity", refresh);
                if (!value.tasks.isEmpty()) {
                    String taskKey = key + "/tasks";
                    NativeActivityList taskRows = virtualActivityRows.computeIfAbsent(taskKey, ignored -> NativeActivityList.virtualRows(ui,
                            new NativeActivityList.State(), this::openMessageLink, transcriptImages(page), () -> requestActivityRender(recycler, key)));
                    taskRows.bindVirtualTasks(value); expanded.add(taskKey);
                    taskRows.appendVirtualRows(recycler, taskKey, refresh);
                }
                if (!value.answer.isEmpty()) recycler.markdown(key + "/answer", value.answer, intelligentUIContext(page, value));
                recycler.chrome(key + "/footer", refresh, children -> {
                    NativeTurnActions audit = (NativeTurnActions) children.use("actions", "actions", () -> new NativeTurnActions(ui));
                    audit.bind(value.actions, state.actions);
                    if (!value.answer.isEmpty()) {
                        NativeMessageFooter footer = (NativeMessageFooter) children.use("footer", "footer",
                                () -> new NativeMessageFooter(ui, false, null, value.answer, turn.optLong("finished_at")));
                        footer.bindText(value.answer); footer.bindTimestamp(turn.optLong("finished_at"));
                        bindFork(footer, page, turn);
                    }
                    renderTurnStatus(page, value, key, children);
                    renderLocalDeliveries(page, turn, children);
                    children.use("gap", "", () -> ui.space(38));
                });
            }
            virtualActivityRows.keySet().retainAll(expanded);
        }
        activityRebinds.clear();
        recycler.end(); updateComposer();
    }

    private void requestActivityRender(NativeMarkwonHistory owner, String key) {
        if (destroyed || owner != markwonHistory) return;
        activityRebinds.add(key);
        if (activityRenderOwner == owner) return;
        activityRenderOwner = owner;
        main.post(() -> {
            if (activityRenderOwner != owner) return;
            activityRenderOwner = null;
            if (destroyed || owner != markwonHistory) return;
            pendingRebinds = java.util.Collections.emptySet(); renderChat();
        });
    }

    private NativeActivityList.State activityState(JSONObject page, JSONObject turn) {
        String key = NativeChatState.renderKey(turn);
        if (key.isEmpty()) key = page.optString("id") + ":" + turn.optInt("part_start");
        return activityStates.computeIfAbsent(key, ignored -> new NativeActivityList.State());
    }

    private JSONObject turnOperator(JSONObject page, JSONObject turn) {
        String id = turn.optString("user_id"); if (id.isEmpty()) id = page.optString("user_id");
        return id.isEmpty() ? null : person(id);
    }

    private JSONObject inputOperator(JSONObject page, JSONObject turn, JSONArray parts, int start, int end) {
        for (int i = start; i < end; i++) {
            JSONObject part = at(parts, i);
            String id = part.optString("user_id");
            if (part.optString("role").equals("user") && !id.isEmpty()) return person(id);
        }
        return turnOperator(page, turn);
    }

    private NativeActivityList.UserInput turnUserInput(JSONObject page, NativeTurnPresentation value) {
        return (row, parts) -> {
            JSONArray input = new JSONArray(parts);
            JSONObject operator = inputOperator(page, value.turn, input, 0, input.length());
            String text = NativeUserRow.text(input, 0, input.length());
            JSONObject voice = NativeUserRow.voice(input, 0, input.length());
            boolean transcribing = voice != null && voice.optString("id").startsWith("pending-voice-") && text.trim().isEmpty();
            java.io.File localFile = voice == null ? null : localVoiceFiles.get(voice.optString("id"));
            row.setVisibility(NativeUserRow.hasContent(text, new JSONArray(), input, 0, input.length()) ? View.VISIBLE : View.GONE);
            row.bind(operator, text, NativeUserRow.timestamp(input, 0, input.length(), value.turn.optLong("started_at")),
                    userFiles(page, value.turn, row, input, 0, input.length(), false),
                    voice, transcribing, voice != null ? voicePlayer() : null, localFile);
            bindDeliveryStatus(row, input, 0, input.length());
        };
    }

    private void renderTurn(JSONObject page, NativeTurnPresentation value, String key, NativeKeyedViews transcriptViews, boolean renderAnswer) {
        JSONObject turn = value.turn, operator = inputOperator(page, turn, value.parts, 0, value.inputEnd);
        if (NativeUserRow.hasContent(value.input, value.attachments, value.parts, 0, value.inputEnd)) {
            JSONObject voice = NativeUserRow.voice(value.parts, 0, value.inputEnd);
            boolean transcribing = voice != null && voice.optString("id").startsWith("pending-voice-") && value.input.trim().isEmpty();
            java.io.File localFile = voice == null ? null : localVoiceFiles.get(voice.optString("id"));
            NativeUserRow userRow = (NativeUserRow) transcriptViews.use(renderAnswer ? key + "/user" : "user", "user",
                    () -> new NativeUserRow(ui, operator, value.input, value.inputTimestamp, null, this::openMessageLink));
            userRow.bind(operator, value.input, value.inputTimestamp, userFiles(page, turn, userRow, value.parts, 0, value.inputEnd, true),
                    voice, transcribing, voice != null ? voicePlayer() : null, localFile);
            bindDeliveryStatus(userRow, value.parts, 0, value.inputEnd);
            transcriptViews.use(renderAnswer ? key + "/user-gap" : "user-gap", "", () -> ui.space(22));
        }
        NativeActivityList.State activityState = activityState(page, turn);
        NativeTranscriptImages images = transcriptImages(page);
        NativeMarkwonHistory owner = markwonHistory;
        NativeTurn response = (NativeTurn) transcriptViews.use(renderAnswer ? key + "/response" : "response", "", () ->
                new NativeTurn(ui, value, activityState, this::openMessageLink, images, renderAnswer,
                        renderAnswer ? null : () -> requestActivityRender(owner, key)));
        response.rebindForTurn(activityState, images);
        response.activityRowsChanged(renderAnswer ? null : () -> requestActivityRender(owner, key));
        JSONObject pageAgentState = page.optJSONObject("agent_state");
        JSONArray turnConfigOptions = pageAgentState != null ? pageAgentState.optJSONArray("config_options") : null;
        if ((turnConfigOptions == null || turnConfigOptions.length() == 0) && agentConfig != null && agentConfig.directory != null)
            turnConfigOptions = agentConfig.directory.optJSONArray("config_options");
        response.configOptions(turnConfigOptions);
        response.intelligentUI(intelligentUIContext(page, value));
        response.bind(value);
        String targetChatID = page.optString("id"), targetTurnID = turn.optString("id");
        response.fork(canForkTurn(page, turn) ? () -> forkFromTurn(targetChatID, targetTurnID) : null, forkState.disabled());
        response.forkLabel("session".equals(NativeChatOperations.forkMode(page, turn)) ? "Fork conversation" : "Fork from here");
        for (int i = 0; i < response.getChildCount(); i++) if (response.getChildAt(i) instanceof NativeMessage)
            ((NativeMessage) response.getChildAt(i)).footer.forkState(forkState);
        response.userInput(turnUserInput(page, value));
        if (renderAnswer) {
            renderTurnStatus(page, value, key, transcriptViews);
            transcriptViews.use(key + "/turn-gap", "", () -> ui.space(38));
        }
    }

    private void renderTurnStatus(JSONObject page, NativeTurnPresentation value, String key, NativeKeyedViews children) {
        JSONObject approval = value.approval;
        if (approval != null) children.use(key + "/approval/" + approval.optString("id"),
                new JSONArray().put(approval).put(canRespondToApproval()).put(value.turn.optString("id")), () -> approvalCard(page.optString("id"), value.turn.optString("id"), approval));
        NativeTurnError.State error = activityState(page, value.turn).error;
        error.update(value.error, value.turn.optLong("finished_at"));
        if (!value.error.isEmpty()) children.use(key + "/error", new JSONArray().put(value.error).put(error.finishedAt), () -> new NativeTurnError(ui, error));
        if (value.turn.optBoolean("approval_waiting")) children.use(key + "/approval-waiting", "", () -> {
            TextView waiting = presentationText(ui.t("Waiting for the person who started this turn"), "text.secondary", "muted");
            waiting.setAccessibilityLiveRegion(View.ACCESSIBILITY_LIVE_REGION_POLITE);
            return waiting;
        });
        else if (value.running) children.use(key + "/working", "", () -> new NativeChatStatus(ui));
    }

    private List<NativeAttachmentCards.Item> userFiles(JSONObject page, JSONObject turn, NativeUserRow row, JSONArray parts, int start, int end, boolean first) {
        JSONArray files = first ? array(turn, "attachments") : new JSONArray();
        List<NativeAttachmentCards.Item> items = new ArrayList<>();
        final int session = authEpoch, selected = selectionEpoch;
        final String ownerChat = page.optString("id", chatID);
        java.util.function.BooleanSupplier current = () -> !destroyed && foreground && user != null && session == authEpoch
                && selected == selectionEpoch && ownerChat.equals(chatID) && row.isAttachedToWindow();
        if (first && optimisticSend != null && optimisticSend.turnID.equals(turn.optString("id")) && !optimisticSend.files.isEmpty()) {
            for (Attachment file : optimisticSend.files) {
                NativeImageResource resource = NativeImageResource.local(file.name, file.id, file.file);
                items.add(new NativeAttachmentCards.Item(file.id, file.name, file.file.mediaType, file.excerpt, "local:" + file.id,
                        () -> { if (current.getAsBoolean()) {
                            if (NativeFileData.image(file.file.mediaType)) previewLocalImage(file);
                            else chooseDownload(file.file, file.name, session);
                        } }, image -> resource.load(fileImages, image, Math.min(512, dp(120)), null)));
            }
        } else if (files.length() > 0) {
            for (int i = 0; i < files.length(); i++) {
                JSONObject file = at(files, i);
                if (ownerChat.isEmpty() || file.optString("id").isEmpty()) continue;
                String path = NativeFileData.attachmentAction(ownerChat, file, "image");
                String downloadPath = NativeFileData.attachmentAction(ownerChat, file, "download");
                String name = file.optString("name"), media = file.optString("media_type");
                NativeImageResource resource = NativeImageResource.source(name, path, downloadPath);
                items.add(new NativeAttachmentCards.Item(file.optString("id"), name, media, file.optString("excerpt"), "remote:" + path,
                        () -> { if (current.getAsBoolean()) {
                            if (NativeFileData.image(media)) previewImage(resource); else downloadFile(downloadPath, name);
                        } }, image -> { if (resource != null) resource.load(fileImages, image, Math.min(512, dp(120)), null); }));
            }
        } else {
            for (int i = start; i < end; i++) {
                JSONObject part = at(parts, i);
                if (!part.optString("role").equals("user")) continue;
                JSONObject file = part.optJSONObject("attachment");
                if (file != null && !ownerChat.isEmpty() && !file.optString("id").isEmpty()) {
                    String name = file.optString("name"), media = file.optString("media_type");
                    String path = NativeFileData.attachmentAction(ownerChat, file, "image");
                    String downloadPath = NativeFileData.attachmentAction(ownerChat, file, "download");
                    NativeImageResource resource = NativeImageResource.source(name, path, downloadPath);
                    items.add(new NativeAttachmentCards.Item(file.optString("id"), name, media, file.optString("excerpt"), "remote:" + path,
                            () -> { if (current.getAsBoolean()) {
                                if (NativeFileData.image(media) && resource != null) previewImage(resource); else downloadFile(downloadPath, name);
                            } }, image -> { if (resource != null) resource.load(fileImages, image, Math.min(512, dp(120)), null); }));
                    continue;
                }
                String source = part.optString("image_url"), name = part.optString("name", "image");
                if ((part.optString("kind").equals("context") || part.optString("kind").equals("image") && !NativeFileData.inlineImage(source)) && !part.optString("name").isEmpty()) {
                    String filePath = part.optString("file_path");
                    String media = NativeFileData.imageType(name);
                    String imagePath = media.isEmpty() || filePath.isEmpty() ? "" : NativeFileData.filePath(page.optString("project_id", projectID), ownerChat, filePath, "image");
                    NativeImageResource resource = NativeImageResource.source(name, imagePath);
                    items.add(new NativeAttachmentCards.Item(ownerChat + ":" + turn.optString("id") + ":file:" + i, name, media.isEmpty() ? "application/octet-stream" : media, "", imagePath,
                            () -> { if (current.getAsBoolean()) { if (resource != null) previewImage(resource); else if (filePath.isEmpty()) toast(new IOException(tr("File unavailable", "文件不可用"))); else openFile(new NativeFileTarget(filePath, 0, 0)); } },
                            resource == null ? null : image -> resource.load(fileImages, image, Math.min(512, dp(120)), null)));
                    continue;
                }
                if (!part.optString("kind").equals("image") || !NativeFileData.inlineImage(source)) continue;
                String id = ownerChat + ":" + turn.optString("id") + ":image:" + i;
                NativeImageResource resource = NativeImageResource.source(name, source);
                items.add(new NativeAttachmentCards.Item(id, name, source.substring(5, source.indexOf(';')), "", source,
                        () -> { if (current.getAsBoolean()) previewImage(resource); },
                        image -> resource.load(fileImages, image, Math.min(512, dp(120)), null)));
            }
        }
        return items;
    }

    private NativeTranscriptImages transcriptImages(JSONObject page) {
        final int session = authEpoch, selected = selectionEpoch;
        final String ownerChat = page.optString("id", chatID), ownerProject = page.optString("project_id", projectID);
        return new NativeTranscriptImages() {
            private boolean ownsChat() { return !destroyed && user != null && session == authEpoch && selected == selectionEpoch && ownerChat.equals(chatID); }
            @Override public void load(android.widget.ImageView image, String path, String source, int edge, java.util.function.Consumer<Exception> completion) {
                if (!ownsChat()) { completion.accept(new IOException("Session changed")); return; }
                NativeImageResource resource = NativeImageResource.transcript(ownerProject, ownerChat, path, source, "image");
                if (resource == null) completion.accept(new NativeImageFailure(404));
                else resource.load(fileImages, image, edge, completion);
            }
            @Override public void preview(String path, String source, String name) {
                if (!foreground || !ownsChat()) return;
                previewImage(NativeImageResource.transcript(ownerProject, ownerChat, path, source, name));
            }
        };
    }

    private String approvalDetail(JSONObject approval) {
        String fallback = approval.optString("detail");
        JSONArray messages = approval.optJSONArray("detail_i18n");
        if (messages == null || messages.length() == 0) return fallback;
        List<String> lines = new ArrayList<>();
        for (int i = 0; i < messages.length(); i++) {
            JSONObject message = messages.optJSONObject(i);
            if (message == null) return fallback;
            String key = message.optString("key"), template = ui.t(key);
            if (template.equals(key)) return fallback;
            JSONObject args = message.optJSONObject("args");
            if (args == null) {
                lines.add(template);
                continue;
            }
            java.util.regex.Matcher matcher = java.util.regex.Pattern.compile("\\{([^}]+)\\}").matcher(template);
            StringBuffer line = new StringBuffer();
            while (matcher.find()) matcher.appendReplacement(line, java.util.regex.Matcher.quoteReplacement(args.optString(matcher.group(1), matcher.group())));
            lines.add(matcher.appendTail(line).toString());
        }
        return String.join("\n", lines);
    }

    private View approvalCard(String ownerChat, String turnID, JSONObject approval) {
        final int session = authEpoch, selection = selectionEpoch;
        final String approvalID = approval.optString("id");
        LinearLayout card = padded(18, 18);
        card.setBackground(ui.shape(ui.soft, 13, ui.borderStrong));
        if (chatPresentation != null) chatPresentation.paint(card, snapshot ->
                card.setBackground(ui.shape(ui.soft, chatPresentation.corner(13), chatPresentation.color("border"))));
        LinearLayout heading = new LinearLayout(this); heading.setGravity(Gravity.CENTER_VERTICAL);
        android.widget.ImageView icon = ui.decorativeIcon("shield-question", 18);
        icon.setImageTintList(android.content.res.ColorStateList.valueOf(ui.primary));
        if (chatPresentation != null) chatPresentation.paint(icon, snapshot ->
                icon.setImageTintList(android.content.res.ColorStateList.valueOf(ui.primary)));
        heading.addView(icon, new LinearLayout.LayoutParams(dp(18), dp(18)));
        TextView caption = presentationText(ui.t(approval.optString("kind").equals("input") ? "Your input is needed" : "Approval required"), "text.label", "primary");
        LinearLayout.LayoutParams captionParams = new LinearLayout.LayoutParams(-2, -2); captionParams.setMarginStart(dp(8));
        heading.addView(caption, captionParams); card.addView(heading); gap(card, 12);
        card.addView(presentationText(ui.t(approval.optString("title")), "text.heading.sm", "text")); gap(card, 12);
        if (!approval.optString("reason").isEmpty()) { card.addView(presentationText(approval.optString("reason"), "text.ui", "text")); gap(card, 12); }
        String detailText = approvalDetail(approval);
        if (!detailText.isEmpty()) {
            TextView detail = ui.text(detailText, 14, ui.text);
            detail.setTextIsSelectable(true);
            float[] size = {-1}; String[] codeLocale = {""};
            NativeCodePresentation.bind(ui, detail, snapshot -> {
                float nextSize = NativeCodePresentation.sizePx(detail, snapshot);
                if (size[0] != nextSize || !codeLocale[0].equals(ui.locale)) {
                    NativeCodePresentation.beforeReflow(ui);
                    size[0] = nextSize; codeLocale[0] = ui.locale;
                    NativeCodePresentation.text(ui, detail, snapshot);
                }
                boolean dark = NativeCodePresentation.dark(snapshot);
                NativeSourcePalette palette = new NativeSourcePalette(dark);
                detail.setTextColor(palette.foreground); detail.setHighlightColor(palette.selection);
                detail.setPadding(dp(12), ui.chatSpacing(12), dp(12), ui.chatSpacing(12));
                detail.setBackground(ui.shape(new NativeDiffPalette(dark).bg,
                        chatPresentation == null ? 7 : chatPresentation.corner(7), 0));
            });
            card.addView(detail, new LinearLayout.LayoutParams(-1, -2)); gap(card, 12);
        }
        String url = approval.optString("url");
        if (!url.isEmpty()) {
            card.addView(presentationButton(ui.t("Open authorization page"), false, false, () -> openBrowser(url)));
            card.addView(presentationText(ui.t("Complete authorization on the linked page, then confirm here."), "text.secondary", "muted"));
        }
        String unavailable = approval.optString("unavailable");
        if (!unavailable.isEmpty()) card.addView(presentationText(ui.t(unavailable), "text.secondary", "muted"));
        NativeApprovalForm form = new NativeApprovalForm(ui, approval);
        form.setEnabled(canRespondToApproval()); card.addView(form);
        if (array(approval, "decisions").length() == 0) card.addView(presentationText(ui.t("Approval applies only to this request. No permanent rules are saved."), "text.meta", "muted"));
        TextView decisionDetail = presentationText("", "text.secondary", "muted"); decisionDetail.setTextIsSelectable(true); card.addView(decisionDetail);
        boolean[] sending = {false}, resolved = {false};
        NativeApprovalActions[] actions = new NativeApprovalActions[1];
        actions[0] = new NativeApprovalActions(ui, approval, decisionDetail, choice -> {
            if (sending[0] || resolved[0] || destroyed || !foreground || session != authEpoch || selection != selectionEpoch || !ownerChat.equals(chatID) || !canRespondToApproval()) return;
            JSONObject state = chat == null ? null : chat.optJSONObject("agent_state");
            JSONObject pending = turnID.isEmpty() && state != null ? state.optJSONObject("pending_approval") : null;
            for (int i = 0; i < array(chat, "turns").length(); i++) {
                JSONObject candidate = at(array(chat, "turns"), i);
                if (turnID.equals(candidate.optString("id"))) pending = candidate.optJSONObject("pending_approval");
            }
            if (pending == null || !approvalID.equals(pending.optString("id"))) return;
            JSONObject body;
            boolean allow = NativeApprovalActions.contentRequired(choice);
            try { body = object("id", approvalID, "turn_id", turnID, "allow", allow, "decision", choice.optString("id"), "content", allow ? form.content() : null, "feedback", form.feedback()); }
            catch (IllegalArgumentException invalid) { toast(invalid); return; }
            sending[0] = true; form.setEnabled(false); actions[0].setEnabled(false);
            api("/chats/" + ownerChat + "/approvals", body, result -> { resolved[0] = true; }, error -> {
                sending[0] = false; form.setEnabled(canRespondToApproval()); actions[0].setEnabled(canRespondToApproval()); toast(error);
            });
        });
        actions[0].setEnabled(canRespondToApproval());
        LinearLayout.LayoutParams actionParams = new LinearLayout.LayoutParams(-1, -2); actionParams.topMargin = dp(16);
        card.addView(actions[0], actionParams);
        if (chatPresentation != null) chatPresentation.paint(actions[0], snapshot -> {
            int margin = ui.chatSpacing(16);
            if (actionParams.topMargin != margin) { actionParams.topMargin = margin; actions[0].setLayoutParams(actionParams); }
        });
        return card;
    }

    private NativeHistoryLoader.Cursor historyCursor(JSONObject value) {
        JSONObject state = value == null ? null : value.optJSONObject("history");
        return new NativeHistoryLoader.Cursor(value == null || value.isNull("id") ? "" : value.optString("id"), state == null || state.isNull("before") ? "" : state.optString("before"),
                state != null && state.optBoolean("has_more"), state == null || state.isNull("error") ? "" : state.optString("error"));
    }

    private void stopHistory() { if (historyLoader != null) historyLoader.stop(); }

    private void updateHistoryLoading() {
        if (!foreground) { if (historyLoader != null) historyLoader.suspend(); return; }
        if (destroyed || user == null || client == null || chat == null || !chatID.equals(chat.optString("id")) || history == null && markwonHistory == null) {
            stopHistory(); return;
        }
        if (historyLoader == null) historyLoader = new NativeHistoryLoader<>(workspaceWorker, main::post);
        final Client captured = client;
        final String auth = csrf, loc = locale();
        String key = generation + "\n" + authEpoch + "\n" + selectionEpoch + "\n" + user.optString("id") + "\n" + chatID + "\n" + loc;
        JSONObject nativeHistory = chat.optJSONObject("native_history");
        if (chat.optString("backend").equals("deepseek-harness")) key += "\n" + (nativeHistory == null ? "" : nativeHistory.optString("version"));
        final View surface = markwonHistory != null ? markwonHistory : history;
        historyLoader.bind(key, historyCursor(chat), surface, task -> NativeAfterPaint.schedule(surface, task), new NativeHistoryLoader.Source<JSONObject>() {
            public JSONObject read(NativeHistoryLoader.Cursor from) throws Exception {
                return (JSONObject) request(captured, "/chats/" + Uri.encode(from.id) + "/history?before=" + Uri.encode(from.before), null, auth, loc);
            }
            public NativeHistoryLoader.Cursor cursor(JSONObject page) { return historyCursor(page); }
        }, new NativeHistoryLoader.Listener<JSONObject>() {
            public void received(NativeHistoryLoader.Cursor from, JSONObject page) {
                if (chat == null || !from.id.equals(chat.optString("id")) || !from.before.equals(historyCursor(chat).before)) return;
                NativeHistoryScroll.Anchor anchor = historyScroll == null ? null : historyScroll.anchor();
                NativeChatState.Merge merge = NativeChatState.prependTracked(chat, page);
                chat = merge.chat; pendingRebinds = merge.changedTurns;
                renderChat(anchor);
            }
            public void failed(Exception error) {
                if (error instanceof ApiFailure && ((ApiFailure) error).status == 401) expire();
                else renderChat();
            }
        });
    }

    private void loadEarlier() {
        if (historyLoader == null) return;
        historyLoader.retry(); renderChat();
    }

    private void adoptModel() {
        if (chat != null) { updateComposer(); return; }
        // Workspace refreshes must not reset an explicit model/effort choice.
        for (int i = 0; i < agents.length(); i++) {
            JSONObject agent = at(agents, i);
            if (!agent.optBoolean("enabled")
                    || !agent.optBoolean("installed")
                    || !agent.optString("backend").equals(backend)) continue;
            // 动态配置 Agent 的模型与思考级别来自原生目录，不在静态 catalog.models；
            // 空的兼容字段不能让新建会话改回列表中的第一个 Agent。
            if (NativeAgentPresentation.supportsAgentConfig(backend)) { updateComposer(); return; }
            JSONArray models = array(agent.optJSONObject("catalog"), "models");
            for (int j = 0; j < models.length(); j++) {
                if (at(models, j).optString("model").equals(model)) {
                    updateComposer();
                    return;
                }
            }
        }
        for (int i = 0; i < agents.length(); i++) {
            JSONObject agent = at(agents, i);
            if (!agent.optBoolean("enabled") || !agent.optBoolean("installed")) continue;
            if (!backend.equals(agent.optString("backend"))) {
                permission = "";
                invalidatePermissions();
            }
            backend = agent.optString("backend", "codex");
            JSONObject catalog = agent.optJSONObject("catalog");
            if (catalog != null) {
                NativeModelSelection selection = NativeModelSelection.choose(agent, catalog.optString("defaultModel"));
                model = selection.model;
                effort = selection.effort;
            }
            updateComposer();
            ensurePermissions();
            return;
        }
    }

    private void chooseModel() {
        if (remoteAgents != null && remoteAgents.targeted()) { remoteAgents.chooseModel(); return; }
        showModelMenu();
    }

    private void clearAgentConfigPreview() {
        agentConfigPreviewBackend = ""; agentConfigPreviewMenu = null; agentConfigPreviewMenuScope = null; agentConfigPreviewOwner = null;
        agentConfigPreview.suspendDirectory(); agentConfigPreview.directory = null; agentConfigPreview.directoryScope = null; agentConfigPreview.directoryError = "";
    }

    private void disposeModelMenu() {
        if (modelPopover != null) modelPopover.dismiss();
        clearAgentConfigPreview();
        modelMenu = null; modelPopover = null; agentConfigModelMenu = null;
    }

    private boolean modelBackendCompatible(String targetBackend) {
        return chatID.isEmpty() || chat != null && chatID.equals(chat.optString("id"))
                && NativeAgentPresentation.compatibleBackend(chat.optString("backend"), targetBackend);
    }

    private boolean guardModelBackend(String targetBackend) {
        if (modelBackendCompatible(targetBackend)) return true;
        goalError = ui.t("Chat session changed. Try again."); updateComposer(); return false;
    }

    private void showModelMenu() {
        disposeModelMenu();
        NativePopover menu = NativePopover.model(ui);
        NativeAgentModelMenu[] content = new NativeAgentModelMenu[1];
        content[0] = new NativeAgentModelMenu(ui, agents,
                new NativeModelSelection(backend, model, effort), chatID.isEmpty() ? "" : chat == null ? backend : chat.optString("backend"),
                false, modelSelectionMemory, next -> {
                    if (!applyModelSelection(next, null, null)) content[0].bind(new NativeModelSelection(backend, model, effort));
                });
        menu.content.addView(content[0], new LinearLayout.LayoutParams(-1, -2));
        modelMenu = content[0];
        modelPopover = menu;
        agentConfigModelMenu = newAgentConfigMenu(menu, NativeAgentConfig.Partition.MODEL);
        modelMenu.bindAgentConfig(agentConfigModelMenu);
        modelMenu.previewAgentConfig(this::previewAgentConfig);
        menu.dismissed = () -> {
            if (modelPopover == menu) clearAgentConfigPreview();
            if (modelButton != null && modelButton.isAttachedToWindow()) modelButton.requestFocus();
        };
        menu.show(modelButton, true);
        if (!agentConfigPreviewBackend.isEmpty()) agentConfigPreview.ensureDirectory();
    }

    private boolean applyModelSelection(NativeModelSelection next, JSONObject catalog, JSONObject settings) {
        JSONObject agent = agentByBackend(next.backend);
        if (!modelBackendCompatible(next.backend) || !writable() || busy || delivering() || NativeChatState.runningTurn(chat) != null
                || agent == null || !NativeAgentPresentation.available(agent)) return false;
        boolean restoring = !chatID.isEmpty() && chat != null && next.backend.equals(chat.optString("backend")) && !modelBackendCompatible(backend);
        if (restoring) {
            // 修复旧的本地漂移只恢复聊天自身选择，不依赖创建权限，也不接收异源目录或设置。
            if (catalog != null || settings != null) return false;
            next = NativeModelSelection.chat(agents, chat);
        }
        if (chat != null && !canCreateInProject() && !next.backend.equals(chat.optString("backend"))
                || !restoring && !backend.equals(next.backend) && NativeAgentPresentation.supportsAgentConfig(next.backend) && !canPreviewAgentConfig(next.backend)
                || catalog != null && (!chatID.isEmpty() || !"candidate".equals(catalog.optString("source")))) return false;
        boolean changedBackend = !backend.equals(next.backend);
        String oldBackend = backend, oldModel = model, oldEffort = effort;
        backend = next.backend; model = next.model; effort = next.effort;
        String previewModel = catalog != null && catalog == agentConfigPreview.directory ? agentConfigPreview.directoryModel() : "";
        if (catalog != null && !agentConfig.importPreview(agentConfigReadScope(), catalog, settings, previewModel)) {
            backend = oldBackend; model = oldModel; effort = oldEffort; return false;
        }
        if (changedBackend) {
            invalidatePermissions(); permission = ""; loadPermissions();
            if (modelMenu != null && modelPopover != null) {
                agentConfigModelMenu = newAgentConfigMenu(modelPopover, NativeAgentConfig.Partition.MODEL);
                modelMenu.bindAgentConfig(agentConfigModelMenu);
            }
        }
        if ((catalog != null || restoring) && modelMenu != null) modelMenu.bind(next);
        updateComposer();
        return true;
    }

    private void previewAgentConfig(String targetBackend) {
        clearAgentConfigPreview();
        if (modelMenu == null) return;
        if (targetBackend.isEmpty() || !canPreviewAgentConfig(targetBackend) || !canReadAgentConfigDirectory(targetBackend)) {
            modelMenu.bindAgentConfigPreview("", null); return;
        }
        agentConfigPreviewBackend = targetBackend;
        final NativeAgentConfigController.ReadScope scope = agentConfigReadScope(targetBackend);
        final Client owner = client;
        agentConfigPreviewMenuScope = scope; agentConfigPreviewOwner = owner;
        final NativeAgentModelMenu menu = modelMenu;
        agentConfigPreviewMenu = new NativeAgentConfigMenu(ui, modelPopover, targetBackend, NativeAgentConfig.Partition.MODEL, null, false,
                new NativeAgentConfigMenu.Actions() {
                    private boolean current() {
                        return owner == client && menu == modelMenu && modelPopover != null && modelPopover.isShowing()
                                && targetBackend.equals(agentConfigPreviewBackend) && scope.equals(agentConfigReadScope(targetBackend))
                                && canPreviewAgentConfig(targetBackend) && canReadAgentConfigDirectory(targetBackend);
                    }
                    private boolean ready() {
                        return current() && agentConfigPreview.directory != null && scope.equals(agentConfigPreview.directoryScope)
                                && "candidate".equals(agentConfigPreview.directory.optString("source"));
                    }
                    public void change(JSONObject settings, java.util.function.Consumer<Exception> done) {
                        if (!ready()) {
                            done.accept(new IOException(ui.t("Chat session changed. Try again."))); return;
                        }
                        // 只导入明确选择的真实 ID；浏览不改变草稿或权限选择。
                        JSONObject choices = NativeChatState.copy(agentConfigPreview.choices());
                        settings.keys().forEachRemaining(id -> NativeChatState.put(choices, id, settings.opt(id)));
                        boolean applied = applyModelSelection(new NativeModelSelection(targetBackend, "", ""), agentConfigPreview.directory, choices);
                        done.accept(applied ? null : new IOException(ui.t("Chat session changed. Try again.")));
                    }
                    public void resetDraft(String id, java.util.function.Consumer<Exception> done) {
                        if (!ready()) { done.accept(new IOException(ui.t("Chat session changed. Try again."))); return; }
                        JSONObject choices = NativeChatState.copy(agentConfigPreview.choices()); choices.remove(id);
                        done.accept(applyModelSelection(new NativeModelSelection(targetBackend, "", ""), agentConfigPreview.directory,
                                choices) ? null : new IOException(ui.t("Chat session changed. Try again.")));
                    }
                    public void retry() { if (current()) agentConfigPreview.loadDirectory(); }
                }, MainActivity.this::toast);
        agentConfigPreviewMenu.modelChoicesOnly();
        agentConfigPreview.ensureDirectory();
        bindAgentConfigPreview();
    }

    private void bindAgentConfigPreview() {
        if (agentConfigPreviewMenu == null || modelMenu == null || agentConfigPreviewBackend.isEmpty()) return;
        if (agentConfigPreviewOwner != client || !agentConfigReadScope(agentConfigPreviewBackend).equals(agentConfigPreviewMenuScope)
                || !canPreviewAgentConfig(agentConfigPreviewBackend) || !canReadAgentConfigDirectory(agentConfigPreviewBackend)) {
            previewAgentConfig(agentConfigPreviewBackend); return;
        }
        agentConfigPreviewMenu.bind(currentAgentConfigState(agentConfigPreviewBackend), agentConfigPreview.directory, agentConfigPreview.choices(), agentConfigPreview.directoryLoading, agentConfigPreview.directoryError,
                canPreviewAgentConfig(agentConfigPreviewBackend) && canReadAgentConfigDirectory(agentConfigPreviewBackend));
        modelMenu.bindAgentConfigPreview(agentConfigPreviewBackend, agentConfigPreviewMenu);
    }

    private void showAgentConfigSettings() {
        if (agentConfigPermissionPopover != null && agentConfigPermissionPopover.isShowing()) { agentConfigPermissionPopover.dismiss(); return; }
        NativePopover menu = NativePopover.permission(ui);
        agentConfigPermissionMenu = newAgentConfigMenu(menu, NativeAgentConfig.Partition.PERMISSION);
        menu.content.addView(agentConfigPermissionMenu, new LinearLayout.LayoutParams(-1, -2));
        agentConfigPermissionPopover = menu;
        menu.dismissed = () -> { if (permissionButton != null && permissionButton.isAttachedToWindow()) permissionButton.requestFocus(); };
        menu.show(permissionButton, true);
    }

    private JSONObject currentAgentConfigState() { return currentAgentConfigState(backend); }

    private JSONObject currentAgentConfigState(String targetBackend) {
        return chat != null && chatID.equals(chat.optString("id")) && targetBackend.equals(chat.optString("backend")) ? chat.optJSONObject("agent_state") : null;
    }

    private NativeAgentConfigController.ReadScope agentConfigReadScope() { return agentConfigReadScope(backend); }

    private NativeAgentConfigController.ReadScope agentConfigReadScope(String targetBackend) {
        JSONObject selected = new JSONObject(), project = chatProject();
        for (int i = 0; i < agents.length(); i++) if (targetBackend.equals(at(agents, i).optString("backend"))) { selected = at(agents, i); break; }
        JSONObject history = chat == null ? null : chat.optJSONObject("native_history");
        JSONObject workspace = fileState != null && fileState.project.equals(projectID) && fileState.chat.equals(chatID)
                ? fileState.latestWorkspace : null;
        NativeAgentConfigController.Group group = new NativeAgentConfigController.Group(
                authEpoch, serverProfiles.selected, user == null ? "" : user.optString("id"), projectID, chatID, targetBackend);
        NativeAgentConfigController.Context context = new NativeAgentConfigController.Context(
                group, selected.optString("version"), selected.optString("profile_id"), selected.optString("config_revision"),
                project == null ? "" : project.optString("path"), project == null ? "" : project.optString("directory_revision"),
                chat == null ? "" : chat.optString("cwd"), chat == null ? "" : chat.optString("worktree_path"),
                workspace == null ? "" : workspace.optString("path"), history == null ? "" : history.optString("source_id"));
        String readRevision = generation + "\n" + authEpoch + "\n" + selectionEpoch + "\n" + projectID + "\n" + chatID + "\n" + targetBackend;
        return new NativeAgentConfigController.ReadScope(readRevision, context);
    }

    private String agentConfigDirectoryChatID(String targetBackend) {
        // 聊天与目标 Agent 不同时，读取目标目录只传项目作用域。
        return chat != null && targetBackend.equals(chat.optString("backend")) ? chatID : "";
    }

    private boolean canConfigureAgentConfig(String targetBackend) {
        return NativeAgentPresentation.supportsAgentConfig(targetBackend) && writable() && agentByBackend(targetBackend) != null && NativeAgentPresentation.available(agentByBackend(targetBackend))
                && !compactBlocked() && !busy && !delivering() && NativeChatState.runningTurn(chat) == null;
    }

    private boolean canPreviewAgentConfig(String targetBackend) {
        return chatID.isEmpty() && canConfigureAgentConfig(targetBackend) && !agentConfig.saving() && canCreateInProject();
    }

    private boolean canReadAgentConfigDirectory(String targetBackend) {
        if (!NativeAgentPresentation.supportsAgentConfig(targetBackend) || !foreground || destroyed || routeLoginRequired || user == null
                || client == null || projectID.isEmpty() || chatProject() == null
                || agentByBackend(targetBackend) == null || !NativeAgentPresentation.available(agentByBackend(targetBackend))) return false;
        // 目录能力是可选声明；未知/旧服务端能力必须 fail closed。
        JSONObject capabilities = agentByBackend(targetBackend).optJSONObject("capabilities");
        return capabilities != null && Boolean.TRUE.equals(capabilities.opt("config_catalog"));
    }

    private void ensureAgentConfigDirectory() {
        if (dshPreparationPending() || dshPreparation != null && dshPreparation.prepared || acpPreparationPending()) return;
        agentConfig.ensureDirectory();
        if (!agentConfigPreviewBackend.isEmpty()) agentConfigPreview.ensureDirectory();
    }

    private NativeAgentConfigMenu newAgentConfigMenu(NativePopover menu, NativeAgentConfig.Partition partition) {
        final NativeAgentConfigController.ReadScope scope = agentConfigReadScope();
        NativeAgentConfigMenu result = new NativeAgentConfigMenu(ui, menu, backend, partition, currentAgentConfigState(), agentConfig.canConfigure(),
                new NativeAgentConfigMenu.Actions() {
                    public void change(JSONObject settings, java.util.function.Consumer<Exception> done) {
                        if (!scope.equals(agentConfigReadScope())) { done.accept(new IOException(ui.t("Chat session changed. Try again."))); return; }
                        agentConfig.configure(settings, partition, done);
                    }
                    public void resetDraft(String id, java.util.function.Consumer<Exception> done) {
                        if (!scope.equals(agentConfigReadScope()) || !agentConfig.canConfigure()) {
                            done.accept(new IOException(ui.t("Chat session changed. Try again."))); return;
                        }
                        JSONObject settings = NativeChatState.copy(agentConfig.choices()); settings.remove(id);
                        agentConfig.saveDraft(settings); updateComposer(); done.accept(null);
                    }
                    public void retry() { if (scope.equals(agentConfigReadScope())) agentConfig.loadDirectory(); }
                }, MainActivity.this::toast);
        bindAgentConfigMenu(result, partition);
        return result;
    }

    private void bindAgentConfigMenu() {
        if (modelPopover != null && modelPopover.isShowing()) bindAgentConfigPreview();
        if (modelPopover != null && modelPopover.isShowing() && agentConfigModelMenu != null) {
            bindAgentConfigMenu(agentConfigModelMenu, NativeAgentConfig.Partition.MODEL);
            if (modelMenu != null) modelMenu.refreshAgentConfig();
        }
        if (agentConfigPermissionPopover != null && agentConfigPermissionPopover.isShowing() && agentConfigPermissionMenu != null)
            bindAgentConfigMenu(agentConfigPermissionMenu, NativeAgentConfig.Partition.PERMISSION);
    }

    private void bindAgentConfigMenu(NativeAgentConfigMenu menu, NativeAgentConfig.Partition partition) {
        menu.bind(currentAgentConfigState(), agentConfig.directory, agentConfig.choices(), agentConfig.applyingChoices(),
                agentConfig.directoryLoading || agentConfig.pending(), agentConfig.directoryError, agentConfig.canConfigure()
                && (!"deepseek-harness".equals(backend) || agentConfig.trustedDirectory() != null), agentConfig.saving(partition));
    }

    private boolean canCreateInProject() {
        for (int i = 0; i < projects.length(); i++) {
            JSONObject project = at(projects, i);
            if (project.optString("id").equals(projectID)) return project.optBoolean("can_create", true);
        }
        return false;
    }

    private boolean selectedAgentAvailable() {
        for (int i = 0; i < agents.length(); i++) {
            JSONObject agent = at(agents, i);
            if (agent.optString("backend").equals(backend)) return agent.optBoolean("enabled") && agent.optBoolean("installed");
        }
        return false;
    }

    private JSONArray agentCommands() {
        return NativeWikiCommands.catalog(nativeAgentCommands());
    }

    private boolean canReadDSHCommands() {
        return "deepseek-harness".equals(backend) && chat != null && !chatID.isEmpty() && chatID.equals(chat.optString("id"))
                && projectID.equals(chat.optString("project_id")) && backend.equals(chat.optString("backend")) && writable()
                && Boolean.TRUE.equals(chat.opt("can_control")) && !chat.optBoolean("archived") && !chat.optBoolean("local_session")
                && !chat.optBoolean("automation_chat") && chat.optString("project_plugin").isEmpty()
                && (chat.optString("origin_kind").isEmpty() || "user".equals(chat.optString("origin_kind")))
                && (agentCapability(backend, "commands") || agentCapability(backend, "native_skills"));
    }

    private JSONArray nativeAgentCommands() {
        if ("deepseek-harness".equals(backend)) {
            JSONArray filtered = new JSONArray();
            if (canReadDSHCommands()) {
                JSONArray commands = permissionCatalog == null ? null : permissionCatalog.optJSONArray("commands");
                if (commands == null) return null;
                JSONObject history = chat.optJSONObject("native_history");
                if (history != null && !history.optString("source_id").isEmpty()) {
                    for (int i = 0; i < commands.length(); i++) {
                        JSONObject command = commands.optJSONObject(i);
                        if (command != null && (nativeDSHControl(command) && agentCapability(backend, "commands")
                                || nativeDSHSkill(command) && agentCapability(backend, "native_skills"))) filtered.put(command);
                    }
                }
            } else if (librarySkillsSupported() && chatID.isEmpty() && !projectID.isEmpty() && canCreateInProject()) {
                if (permissionCatalog == null) return null;
            }
            JSONArray librarySkills = NativeLibraryMcps.skills(permissionCatalog, librarySkillsSupported());
            for (int i = 0; i < librarySkills.length(); i++) filtered.put(librarySkills.optJSONObject(i));
            return filtered;
        }
        if (NativeAgentPresentation.isACP(backend)) {
            JSONArray merged = new JSONArray();
            java.util.Set<String> seen = new java.util.HashSet<>();
            JSONArray nativeCommands = NativeLibraryMcps.acpNativeCommands(permissionCatalog, acpCommandsSupported());
            for (int i = 0; i < nativeCommands.length(); i++) {
                JSONObject item = nativeCommands.optJSONObject(i);
                if (item != null && seen.add(item.optString("name").toLowerCase(java.util.Locale.ROOT))) merged.put(item);
            }
            JSONArray librarySkills = NativeLibraryMcps.skills(permissionCatalog, librarySkillsSupported());
            for (int i = 0; i < librarySkills.length(); i++) {
                JSONObject item = librarySkills.optJSONObject(i);
                if (item != null && seen.add(item.optString("name").toLowerCase(java.util.Locale.ROOT))) merged.put(item);
            }
            return merged;
        }
        JSONArray commands = permissionCatalog == null ? null : permissionCatalog.optJSONArray("commands");
        if (commands != null) return commands;
        for (int i = 0; i < agents.length(); i++) {
            JSONObject agent = at(agents, i);
            if (agent.optString("backend").equals(backend)) {
                JSONObject catalog = agent.optJSONObject("catalog");
                return catalog == null ? null : catalog.optJSONArray("commands");
            }
        }
        return null;
    }

    private boolean acpCommandsSupported() {
        return NativeAgentPresentation.isACP(backend) && agentCapability(backend, "commands");
    }

    private String acpPrepareScopeKey() {
        return generation + "\n" + authEpoch + "\n" + selectionEpoch + "\n" + draftVersion + "\n" + projectID + "\n" + chatID + "\n" + backend;
    }

    private boolean acpCanPrepareCommands() {
        return acpCommandsSupported() && foreground && !destroyed && !routeLoginRequired && user != null && client != null
                && writable() && selectedAgentAvailable() && !busy && !delivering() && !agentConfig.saving() && !permissionSaving
                && (remoteAgents == null || !remoteAgents.targeted())
                && (chatID.isEmpty() ? chat == null && canCreateInProject() : chat != null && chatID.equals(chat.optString("id"))
                    && projectID.equals(chat.optString("project_id")) && backend.equals(chat.optString("backend")) && NativeChatOperations.idle(chat));
    }

    private boolean acpNeedsPreparation() {
        return acpCanPrepareCommands() && (chatID.isEmpty() || acpPreparationFailed()
                || permissionCatalog != null && Boolean.FALSE.equals(permissionCatalog.opt("commands_ready")));
    }

    private boolean acpPreparationOwnsScope(ACPPreparation operation) {
        return operation != null && operation == acpPreparation && operation.owner == client && operation.origin == draft()
                && operation.scope.equals(acpPrepareScopeKey());
    }

    private void cancelACPPreparation() {
        ACPPreparation operation = acpPreparation;
        acpPreparation = null;
        acpPreparePending = acpPrepareFailed = acpPrepareAttempted = false;
        acpPrepareScope = "";
        if (operation != null && operation.request != null) {
            // 撤销排队任务与回调，不关闭共享 Client；已发出的 HTTP 仍绑定原服务器。
            operation.request.cancel(false);
            operation.request = null;
        }
    }

    private boolean acpPreparationPending() {
        if (acpPreparePending && (!acpPreparationOwnsScope(acpPreparation) || !acpCanPrepareCommands())) cancelACPPreparation();
        return acpPreparePending && acpPrepareScopeKey().equals(acpPrepareScope);
    }

    private boolean acpPreparationFailed() {
        return acpPrepareFailed && acpPrepareScopeKey().equals(acpPrepareScope);
    }

    private boolean acpPreparationAttempted() {
        return acpPrepareAttempted && acpPrepareScopeKey().equals(acpPrepareScope);
    }

    private boolean canRetryACPCommandCatalog() {
        return acpCommandsSupported() && permissionFailed && canReadPermissions() && !acpNeedsPreparation();
    }

    private boolean needsACPCommands() {
        if (!needsDSHCommands()) return false;
        NativeSlashCommand.Input command = NativeSlashCommand.parse(composer.getText().toString());
        return command == null || !"wiki".equalsIgnoreCase(command.name);
    }

    private void scheduleACPPreparation() {
        if (acpPreparationScheduled || !needsACPCommands() || !acpNeedsPreparation() || acpPreparationPending()
                || acpPreparationFailed() || acpPreparationAttempted()
                || agentConfig.pending() || agentConfig.stale() || agentConfig.invalidDraft()) return;
        final String scope = acpPrepareScopeKey();
        final Client owner = client;
        acpPreparationScheduled = true;
        main.post(() -> {
            acpPreparationScheduled = false;
            if (owner == client && scope.equals(acpPrepareScopeKey()) && needsACPCommands() && acpNeedsPreparation()
                    && !acpPreparationPending() && !acpPreparationFailed() && !acpPreparationAttempted()) {
                prepareACPCommands();
            }
        });
    }

    private void retryACPCommands() {
        if (canRetryACPCommandCatalog()) loadPermissions();
        else prepareACPCommands();
    }

    private void prepareACPCommands() {
        if (!acpCanPrepareCommands() || acpPreparationPending()) return;
        ACPPreparation retained = acpPreparationOwnsScope(acpPreparation) && acpPreparationFailed() ? acpPreparation : null;
        // 建聊已成功但 schema 尚未到达时，显式重试复用此前验证过且未修改的配置。
        boolean useRetained = retained != null && retained.origin.agentConfig.edits(retained.draftScope) == retained.configEdits && agentConfig.pending();
        if (!useRetained && (agentConfig.pending() || agentConfig.stale() || agentConfig.invalidDraft())) return;
        captureDraft();
        ACPPreparation operation = useRetained ? retained : new ACPPreparation();
        acpPreparation = operation;
        acpPrepareScope = operation.scope;
        acpPreparePending = true;
        acpPrepareFailed = false;
        acpPrepareAttempted = true;
        goalError = "";
        // 创建请求先捕获 Library 选择；准备期间不锁定输入框，也不发送草稿。
        JSONObject creation = chatID.isEmpty() ? createChatPayload(projectID, backend, operation.origin) : null;
        stopChat(); agentConfig.suspendDirectory(); invalidatePermissions(); updateComposer();
        if (chatID.isEmpty()) {
            String previousKey = selectionKey();
            acpPreparationAPI(operation, "/chats", creation, value -> {
                if (!(value instanceof JSONObject created) || created.optString("id").isEmpty()
                        || !projectID.equals(created.optString("project_id")) || !backend.equals(created.optString("backend"))
                        || !NativeChatState.canEdit(created) || !Boolean.TRUE.equals(created.opt("can_control"))
                        || created.optBoolean("local_session") || created.optBoolean("automation_chat")
                        || !created.optString("project_plugin").isEmpty()
                        || !(created.optString("origin_kind").isEmpty() || "user".equals(created.optString("origin_kind")))) {
                    finishACPPreparation(operation, new IOException(ui.t("The server returned an invalid response"))); return;
                }
                captureDraft();
                drafts.remove(previousKey); chatID = created.optString("id"); chat = created;
                drafts.put(chatID, operation.origin); ++selectionEpoch;
                operation.scope = acpPrepareScope = acpPrepareScopeKey();
                if (operation.settings.length() > 0) operation.origin.agentConfig.adopt(operation.draftScope, agentConfig.draftScope(), operation.settings);
                operation.draftScope = agentConfig.draftScope();
                operation.configEdits = operation.origin.agentConfig.edits(operation.draftScope);
                chats = NativeChatState.prependList(chats, created);
                if (remoteAgents != null) remoteAgents.adoptChat(chatID);
                renderChat(); prepareACPAgent(operation);
            });
        } else prepareACPAgent(operation);
    }

    private void prepareACPAgent(ACPPreparation operation) {
        JSONObject body = new JSONObject();
        if (operation.settings.length() > 0) NativeChatState.put(body, "config_options", NativeChatState.copy(operation.settings));
        acpPreparationAPI(operation, "/chats/" + Uri.encode(chatID) + "/agent", body, value -> {
            if (!(value instanceof JSONObject state) || !"ready".equals(state.optString("status")) || !state.optBoolean("connected")) {
                String message = value instanceof JSONObject failedState ? failedState.optString("error") : "";
                finishACPPreparation(operation, new IOException(message.isEmpty() ? ui.t("Could not load agent commands. Please retry.") : message)); return;
            }
            if (operation.origin.agentConfig.edits(operation.draftScope) == operation.configEdits)
                operation.origin.agentConfig.clearSubmitted(operation.draftScope, operation.settings);
            NativeChatState.put(chat, "agent_state", state);
            chats = NativeChatState.reconcileList(chats, chat);
            finishACPPreparation(operation, null);
        });
    }

    private void finishACPPreparation(ACPPreparation operation, Exception failure) {
        if (operation != acpPreparation) return;
        boolean current = acpPreparationOwnsScope(operation) && acpCanPrepareCommands();
        acpPreparePending = false;
        operation.request = null;
        acpPreparation = current && failure != null ? operation : null;
        if (!current) { updateComposer(); return; }
        acpPrepareFailed = failure != null;
        if (failure != null) goalError = failure.getMessage() == null ? failure.toString() : failure.getMessage();
        startChat();
        if (failure == null) { refreshPermissionsKeepingCatalog(); renderChat(); }
        updateComposer();
    }

    private void acpPreparationAPI(ACPPreparation operation, String path, JSONObject body, java.util.function.Consumer<Object> done) {
        if (!acpPreparationOwnsScope(operation) || !acpCanPrepareCommands()) {
            finishACPPreparation(operation, new IOException(ui.t("Chat session changed. Try again."))); return;
        }
        final Client captured = operation.owner;
        final String scope = operation.scope, auth = csrf, loc = locale();
        final String method = body == null ? "GET" : "POST", target = "/api" + path, payload = body == null ? "" : body.toString();
        // UI 作用域仅在主线程检查；worker 只发送捕获的服务器与不可变请求快照。
        java.util.concurrent.FutureTask<String> request = new java.util.concurrent.FutureTask<>(
                () -> captured.request(method, target, payload, auth, loc)) {
            @Override protected void done() {
                main.post(() -> {
                    if (isCancelled() || operation != acpPreparation || operation.request != this) return;
                    if (!scope.equals(operation.scope) || !acpPreparationOwnsScope(operation) || !acpCanPrepareCommands()) {
                        finishACPPreparation(operation, new IOException(ui.t("Chat session changed. Try again."))); return;
                    }
                    try {
                        done.accept(decodeResponse(get()));
                    } catch (Exception error) {
                        Exception failure = error instanceof java.util.concurrent.ExecutionException && error.getCause() instanceof Exception
                                ? (Exception) error.getCause() : error;
                        if (!(failure instanceof ApiFailure) || ((ApiFailure) failure).status < 400 || ((ApiFailure) failure).status >= 500)
                            connectionFailed(captured);
                        if (failure instanceof ApiFailure && ((ApiFailure) failure).status == 401) expire();
                        finishACPPreparation(operation, failure);
                    }
                });
            }
        };
        operation.request = request;
        io.execute(request);
    }

    private boolean dshPreparationEligible() {
        return "deepseek-harness".equals(backend) && foreground && !destroyed && !routeLoginRequired && user != null && client != null
                && canConfigureAgentConfig(backend) && !agentConfig.saving() && !permissionSaving
                && (remoteAgents == null || !remoteAgents.targeted())
                && (agentCapability(backend, "commands") || agentCapability(backend, "native_skills"))
                && (chatID.isEmpty() ? chat == null && canCreateInProject() : canReadDSHCommands() && NativeChatOperations.idle(chat));
    }

    private boolean dshPreparationOwnsScope(DSHPreparation operation) {
        return operation != null && operation == dshPreparation && operation.owner == client
                && operation.origin == draft() && operation.scope.current();
    }

    private boolean dshPreparationCurrent(DSHPreparation operation) {
        return dshPreparationOwnsScope(operation) && dshPreparationEligible();
    }

    private void cancelDSHPreparation(DSHPreparation operation) {
        if (operation != dshPreparation) return;
        operation.pending = false; ++operation.request;
        dshPreparationFailure = new DSHPreparationScope();
        // 权限暂时撤销时保留已成功 Prepare 的事实，恢复后只重试身份 GET。
        if (!operation.prepared || !dshPreparationOwnsScope(operation)) dshPreparation = null;
        updateComposer();
    }

    private boolean dshPreparationPending() {
        if (dshPreparation != null && !dshPreparationOwnsScope(dshPreparation)) {
            dshPreparationFailure = new DSHPreparationScope(); dshPreparation = null;
        }
        else if (dshPreparation != null && !dshPreparationEligible()) {
            if (dshPreparation.pending) { dshPreparation.pending = false; ++dshPreparation.request; }
            if (!dshPreparation.prepared) dshPreparation = null;
        }
        return dshPreparation != null && dshPreparation.pending;
    }

    private boolean dshAgentReady() {
        JSONObject state = currentAgentConfigState();
        return state != null && state.optBoolean("connected") && "ready".equals(state.optString("status"));
    }

    private boolean canPrepareDSHCommands() {
        boolean pending = dshPreparationPending();
        if (!dshPreparationEligible()) return false;
        JSONObject history = chat == null ? null : chat.optJSONObject("native_history");
        return pending || dshPreparation != null && dshPreparation.prepared || !dshAgentReady()
                || history == null || history.optString("source_id").isEmpty()
                || permissionCatalog != null && Boolean.FALSE.equals(permissionCatalog.opt("commands_ready"));
    }

    private boolean dshPreparationFailed() {
        return dshPreparationFailure != null && dshPreparationFailure.current()
                || dshPreparation == null && dshPreparationAttempted() && permissionCatalog != null
                && Boolean.FALSE.equals(permissionCatalog.opt("commands_ready"));
    }

    private boolean dshPreparationAttempted() {
        // ready 时防止慢目录形成自动循环；同来源的真实断线可启动新一轮 Prepare。
        return dshPreparationAttempt != null && dshPreparationAttempt.current() && dshAgentReady();
    }

    private boolean needsDSHCommands() {
        if (composer == null || !composer.hasFocus() || composer.getVisibility() != View.VISIBLE
                || composerView != null && composerView.commands.libraryMenuShowing()) return false;
        String text = NativeGoalCommand.trim(composer.getText().toString());
        if (!text.startsWith("/") || text.regionMatches(true, 0, "/library:", 0, "/library:".length())) return false;
        NativeSlashCommand.Input command = NativeSlashCommand.parse(text);
        return command == null || !NativeLibraryMcps.ROOT.equalsIgnoreCase(command.name);
    }

    private void scheduleDSHPreparation() {
        if (dshPreparationScheduled || !needsDSHCommands() || !canPrepareDSHCommands() || dshPreparationPending()
                || dshPreparationFailed() || dshPreparationAttempted()
                || agentConfig.pending() || agentConfig.stale() || agentConfig.invalidDraft()) return;
        final DSHPreparationScope scope = new DSHPreparationScope();
        final Client owner = client;
        dshPreparationScheduled = true;
        main.post(() -> {
            dshPreparationScheduled = false;
            if (owner == client && scope.current() && needsDSHCommands() && !dshPreparationFailed()) prepareDSHCommands();
        });
    }

    private boolean canRetryDSHCommandCatalog() {
        return "deepseek-harness".equals(backend) && permissionFailed && canReadPermissions();
    }

    private void retryDSHCommands() {
        if (canRetryDSHCommandCatalog()) loadPermissions();
        else prepareDSHCommands();
    }

    private void prepareDSHCommands() {
        if (!canPrepareDSHCommands() || dshPreparationPending()) return;
        dshPreparationFailure = null;
        dshPreparationAttempt = new DSHPreparationScope();
        if (dshPreparation == null) {
            JSONObject choices = agentConfig.choices(), known = agentConfig.trustedDirectory();
            if (agentConfig.pending() || agentConfig.stale() || choices.length() > 0
                    && (known == null || !NativeAgentConfig.invalidChoices(null, known, choices).isEmpty())) {
                goalError = ui.t("Agent settings changed. Choose settings again or use Agent default."); updateComposer(); return;
            }
            captureDraft(); dshPreparation = new DSHPreparation();
        }
        DSHPreparation operation = dshPreparation;
        dshPreparationAttempt = operation.scope;
        operation.pending = true; goalError = "";
        // 在清空兼容权限目录前捕获已协商的 Library 选择。
        JSONObject creation = chatID.isEmpty() ? createChatPayload(projectID, backend, operation.origin) : null;
        // 编排期间不把全局 busy 设为 true；只阻止发送、设置与重复动作，保留输入和 IME。
        stopChat(); agentConfig.suspendDirectory(); invalidatePermissions(); updateComposer();
        if (chatID.isEmpty()) {
            String previousKey = selectionKey();
            dshPreparationAPI(operation, "/chats", creation, value -> {
                if (!dshPreparationCurrent(operation)) return;
                if (!(value instanceof JSONObject created) || created.optString("id").isEmpty()
                        || !projectID.equals(created.optString("project_id")) || !backend.equals(created.optString("backend"))
                        || !NativeChatState.canEdit(created) || !Boolean.TRUE.equals(created.opt("can_control"))
                        || created.optBoolean("local_session") || created.optBoolean("automation_chat")
                        || !created.optString("project_plugin").isEmpty()
                        || !(created.optString("origin_kind").isEmpty() || "user".equals(created.optString("origin_kind")))) {
                    failDSHPreparation(operation, new IOException(ui.t("The server returned an invalid response"))); return;
                }
                captureDraft();
                drafts.remove(previousKey); chatID = created.optString("id"); chat = created;
                drafts.put(chatID, operation.origin); ++selectionEpoch;
                operation.scope = new DSHPreparationScope(); dshPreparationAttempt = operation.scope;
                if (operation.settings.length() > 0) operation.origin.agentConfig.adopt(operation.draftScope, agentConfig.draftScope(), operation.settings);
                operation.draftScope = agentConfig.draftScope();
                chats = NativeChatState.prependList(chats, created);
                if (remoteAgents != null) remoteAgents.adoptChat(chatID);
                renderChat(); prepareDSHAgent(operation);
            });
        } else prepareDSHAgent(operation);
    }

    private void dshPreparationAPI(DSHPreparation operation, String path, JSONObject body, java.util.function.Consumer<Object> done) {
        final DSHPreparationScope scope = operation.scope;
        final Client captured = operation.owner;
        final int token = generation, session = authEpoch, request = ++operation.request;
        final String auth = csrf, loc = locale();
        io.execute(() -> {
            // 队列中的阶段尚未执行时切换作用域，不能继续发送旧请求。
            if (operation != dshPreparation || request != operation.request || !operation.pending || captured != client || token != generation || session != authEpoch
                    || !scope.current() || !foreground || destroyed || routeLoginRequired || user == null
                    || !canConfigureAgentConfig(backend) || permissionSaving
                    || (chatID.isEmpty() ? !canCreateInProject() : !canReadDSHCommands() || !NativeChatOperations.idle(chat))) {
                main.post(() -> { if (request == operation.request) cancelDSHPreparation(operation); }); return;
            }
            try {
                Object value = request(captured, path, body, auth, loc);
                main.post(() -> {
                    if (request != operation.request || !operation.pending) return;
                    if (dshPreparationCurrent(operation)) done.accept(value); else cancelDSHPreparation(operation);
                });
            } catch (Exception error) {
                main.post(() -> {
                    if (request != operation.request || !operation.pending) return;
                    if (!dshPreparationCurrent(operation)) { cancelDSHPreparation(operation); return; }
                    if (error instanceof ApiFailure && ((ApiFailure) error).status == 401) expire();
                    else failDSHPreparation(operation, error);
                });
            }
        });
    }

    private void prepareDSHAgent(DSHPreparation operation) {
        if (!dshPreparationCurrent(operation)) return;
        if (operation.prepared) { readPreparedDSHChat(operation); return; }
        JSONObject body = new JSONObject();
        if (operation.settings.length() > 0) NativeChatState.put(body, "config_options", NativeChatState.copy(operation.settings));
        dshPreparationAPI(operation, "/chats/" + Uri.encode(chatID) + "/agent", body, value -> {
            if (!dshPreparationCurrent(operation)) return;
            if (!(value instanceof JSONObject)) { failDSHPreparation(operation, new IOException(ui.t("The server returned an invalid response"))); return; }
            operation.prepared = true;
            NativeChatState.put(chat, "agent_state", value);
            // Prepare 不提供原生身份；只有完整 chat GET 确认后才恢复命令目录读取。
            readPreparedDSHChat(operation);
        });
    }

    private void readPreparedDSHChat(DSHPreparation operation) {
        if (!dshPreparationCurrent(operation)) return;
        dshPreparationAPI(operation, "/chats/" + Uri.encode(chatID), null, value -> {
            if (!dshPreparationCurrent(operation)) return;
            if (!(value instanceof JSONObject fresh) || !NativeChatState.isChatSnapshot(fresh)
                    || !chatID.equals(fresh.optString("id")) || !projectID.equals(fresh.optString("project_id"))
                    || !backend.equals(fresh.optString("backend")) || !NativeChatState.canEdit(fresh)
                    || !Boolean.TRUE.equals(fresh.opt("can_control")) || fresh.optBoolean("local_session")
                    || fresh.optBoolean("automation_chat") || !fresh.optString("project_plugin").isEmpty()
                    || !(fresh.optString("origin_kind").isEmpty() || "user".equals(fresh.optString("origin_kind")))
                    || fresh.optJSONObject("native_history") == null || fresh.optJSONObject("native_history").optString("source_id").isEmpty()) {
                failDSHPreparation(operation, new IOException(ui.t("The server returned an invalid response"))); return;
            }
            // 仅接受本操作首次身份；已有的 cwd/worktree 与 native ID 不允许悄悄替换。
            for (String key : new String[] {"cwd", "worktree_path"}) {
                if (!chat.optString(key).isEmpty() && !chat.optString(key).equals(fresh.optString(key))) {
                    failDSHPreparation(operation, new IOException(ui.t("Chat session changed. Try again."))); return;
                }
            }
            JSONObject history = chat.optJSONObject("native_history");
            if (history != null && !history.optString("source_id").isEmpty()
                    && !history.optString("source_id").equals(fresh.optJSONObject("native_history").optString("source_id"))) {
                failDSHPreparation(operation, new IOException(ui.t("Chat session changed. Try again."))); return;
            }
            captureDraft();
            operation.origin.agentConfig.clearSubmitted(operation.draftScope, operation.settings);
            JSONObject retained = NativeChatState.copy(operation.origin.agentConfig.get(operation.draftScope));
            chat = fresh; operation.scope = new DSHPreparationScope(); dshPreparationAttempt = operation.scope;
            if (retained.length() > 0) operation.origin.agentConfig.adopt(operation.draftScope, agentConfig.draftScope(), retained);
            chats = NativeChatState.reconcileList(chats, fresh);
            dshPreparation = null; dshPreparationFailure = null; invalidatePermissions(); renderChat(); startChat(); ensurePermissions(); updateComposer();
        });
    }

    private void failDSHPreparation(DSHPreparation operation, Exception error) {
        if (!dshPreparationCurrent(operation)) return;
        operation.pending = false; dshPreparationFailure = operation.scope;
        if (!operation.prepared) dshPreparation = null;
        // 身份 GET 失败不撤销 Prepare；普通订阅和历史继续观察，目录仍由 prepared 围栏阻止。
        startChat(); updateHistoryLoading();
        goalError = error.getMessage() == null ? error.toString() : error.getMessage(); updateComposer();
    }

    private boolean nativeDSHControl(JSONObject command) {
        return "control".equals(command.optString("kind")) && "native".equals(command.optString("scope")) && Boolean.TRUE.equals(command.opt("builtin"));
    }

    private boolean nativeDSHSkill(JSONObject command) {
        if (!"skill".equals(command.optString("kind")) || !"native".equals(command.optString("scope"))) return false;
        java.util.Set<String> reserved = java.util.Set.of("wiki", "mcp", "mcps", "goal", "plan");
        if (reserved.contains(command.optString("name").toLowerCase(java.util.Locale.ROOT))) return false;
        JSONArray aliases = command.optJSONArray("aliases");
        if (aliases != null) for (int i = 0; i < aliases.length(); i++)
            if (reserved.contains(aliases.optString(i).toLowerCase(java.util.Locale.ROOT))) return false;
        return true;
    }

    private String commandCatalogMessage() {
        if ("deepseek-harness".equals(backend)) {
            if (!agentCapability(backend, "commands") && !agentCapability(backend, "native_skills") && !librarySkillsSupported())
                return ui.t("This server does not provide an agent command catalog. Update Spool on the server.");
            if (!canReadDSHCommands()) {
                if (librarySkillsSupported() && chatID.isEmpty() && !projectID.isEmpty() && canCreateInProject()) {
                    if (permissionLoading) return ui.t("Loading agent commands…");
                    if (permissionFailed) return ui.t("Could not load agent commands. Please retry.");
                    if (permissionCatalog == null && canReadPermissions()) return ui.t("Loading agent commands…");
                }
                return "";
            }
            if (permissionLoading) return ui.t("Loading agent commands…");
            if (permissionFailed) return ui.t("Could not load agent commands. Please retry.");
            JSONObject history = chat.optJSONObject("native_history");
            if (history == null || history.optString("source_id").isEmpty())
                return ui.t("Prepare this chat's Agent before using native commands.");
            JSONArray commands = nativeAgentCommands();
            return commands != null && commands.length() == 0 ? ui.t("No matching agent commands") : "";
        }
        if (NativeAgentPresentation.isACP(backend)) {
            if (!acpCommandsSupported()) return "";
            if (acpPreparationPending() || permissionLoading || acpNeedsPreparation() && !acpPreparationFailed() && !acpPreparationAttempted())
                return ui.t("Loading agent commands…");
            if (permissionFailed || acpPreparationFailed() || acpNeedsPreparation() && acpPreparationAttempted())
                return ui.t("Could not load agent commands. Please retry.");
            if (chatID.isEmpty() || permissionCatalog != null && Boolean.FALSE.equals(permissionCatalog.opt("commands_ready")))
                return ui.t("Prepare this chat's Agent before using native commands.");
            return "";
        }
        if (nativeAgentCommands() != null) return "";
        if (permissionLoading) return ui.t("Loading agent commands…");
        if (permissionFailed) return ui.t("Could not load agent commands. Please retry.");
        if (permissionCatalog != null) return ui.t("This server does not provide an agent command catalog. Update Spool on the server.");
        return ui.t("Loading agent commands…");
    }

    private JSONObject agentByBackend(String agentBackend) {
        for (int i = 0; i < agents.length(); i++) {
            JSONObject agent = at(agents, i);
            if (agentBackend.equals(agent.optString("backend"))) return agent;
        }
        return null;
    }

    private boolean selectedAgentControl(String capability) {
        JSONObject state = chat != null && backend.equals(chat.optString("backend")) ? chat.optJSONObject("agent_state") : null;
        return NativeAgentPresentation.control(backend, state, agentByBackend(backend), capability);
    }

    private boolean agentCapability(String agentBackend, String capability) {
        JSONObject state = !chatID.isEmpty() && chat != null && chatID.equals(chat.optString("id"))
                && agentBackend.equals(chat.optString("backend")) ? chat.optJSONObject("agent_state") : null;
        JSONObject capabilities = NativeLibraryMcps.capabilities(state, agentByBackend(agentBackend));
        return capabilities != null && capabilities.optBoolean(capability);
    }

    private JSONObject libraryCapabilities(String agentBackend) {
        JSONObject state = !chatID.isEmpty() && chat != null && chatID.equals(chat.optString("id"))
                && agentBackend.equals(chat.optString("backend")) ? chat.optJSONObject("agent_state") : null;
        return NativeLibraryMcps.capabilities(state, agentByBackend(agentBackend));
    }

    private boolean libraryMcpSupported(String agentBackend) {
        return NativeLibraryMcps.supported(agentBackend, libraryCapabilities(agentBackend));
    }

    private boolean librarySkillsSupported() {
        return NativeAgentPresentation.supportsAgentConfig(backend) && NativeLibraryMcps.capability(libraryCapabilities(backend), "library_skills");
    }

    private JSONObject libraryMcpCatalog() {
        return libraryMcpSupported(backend) ? NativeLibraryMcps.forBackend(NativeLibraryMcps.catalog(permissionCatalog), backend, libraryCapabilities(backend)) : null;
    }

    private boolean canUseLibraryMcps() {
        return libraryMcpSupported(backend) && user != null && !routeLoginRequired && client != null && chatProject() != null && !isMeetingNotesChat()
                && (chatID.isEmpty() ? canCreateInProject() : NativeChatState.canEdit(chat) && !NativeChatState.delegatedChild(chat));
    }

    private JSONObject libraryMcpSelection() {
        if (chatID.isEmpty()) return draft().libraryMcpSelection;
        if (chat == null) return null;
        if (chat.has("library_mcp_selection")) return chat.optJSONObject("library_mcp_selection");
        // Partial/older chat responses may lack the field even when discovery knows the effective selection.
        JSONObject library = NativeLibraryMcps.catalog(permissionCatalog);
        return library != null && library.optJSONArray("selected_mcp_ids") != null
                ? NativeLibraryMcps.selection(library.optJSONArray("selected_mcp_ids")) : null;
    }

    private boolean handleLibraryMcpCommand() {
        if (composer == null || composerView == null || !canUseLibraryMcps()
                || remoteAgents != null && remoteAgents.targeted()) return false;
        if (composerView.commands.libraryMenuShowing()) return true;
        NativeSlashCommand.Input command = NativeSlashCommand.parse(composer.getText().toString());
        if (command == null || !NativeLibraryMcps.ROOT.equalsIgnoreCase(command.name)) return false;
        JSONObject library = libraryMcpCatalog();
        if (!NativeLibraryMcps.available(library, NativeLibraryMcps.selected(library, libraryMcpSelection()))) return false;
        // 被阻止的本地命令不能回落到 Agent 或消息分派。
        if (busy || delivering()) return true;
        goalError = ""; updateComposer();
        composerView.commands.openLibrary(true);
        return true;
    }

    private String libraryMcpWriteKey() {
        return authEpoch + "\n" + serverProfiles.selected + "\n" + (user == null ? "" : user.optString("id")) + "\n" + chatID;
    }

    private JSONObject composerOptions(String agent, JSONObject payload) {
        if (NativeAgentPresentation.supportsAgentConfig(agent)) {
            for (String key : new String[] {"model", "reasoning_effort", "permission_mode"}) payload.remove(key);
        }
        return payload;
    }

    private JSONObject createChatPayload(String project, String agent, Draft source) {
        JSONObject payload = object("project_id", project, "backend", agent);
        // Only actual use sends the optional key, keeping inherited drafts compatible with older servers.
        if (libraryMcpSupported(agent) && NativeLibraryMcps.catalog(permissionCatalog) != null && source.libraryMcpSelection != null)
            NativeChatState.put(payload, "library_mcp_ids", NativeLibraryMcps.ids(source.libraryMcpSelection.optJSONArray("ids")));
        return payload;
    }

    private void toggleLibraryMcp(String id, boolean selected) {
        JSONObject library = libraryMcpCatalog();
        if (!canUseLibraryMcps() || library == null || chatID.isEmpty() && busy || libraryMcpWrites.contains(libraryMcpWriteKey())) return;
        JSONArray current = NativeLibraryMcps.selected(library, libraryMcpSelection());
        if (NativeLibraryMcps.contains(current, id) == selected) return;
        JSONObject resource = NativeLibraryMcps.find(library, id);
        if (selected && (resource == null || !resource.optBoolean("enabled"))) return;
        if (chatID.isEmpty()) {
            Draft source = draft(); source.libraryMcpSelection = NativeLibraryMcps.toggle(current, id, selected); touchDraft(source); updateComposer(); return;
        }
        saveLibraryMcps("PUT", object("id", id, "selected", selected));
    }

    private void restoreLibraryMcpDefaults() {
        if (!canUseLibraryMcps() || NativeLibraryMcps.catalog(permissionCatalog) == null || chatID.isEmpty() && busy || libraryMcpWrites.contains(libraryMcpWriteKey())) return;
        if (chatID.isEmpty()) { draft().libraryMcpSelection = null; touchDraft(draft()); updateComposer(); return; }
        saveLibraryMcps("DELETE", null);
    }

    private void saveLibraryMcps(String method, JSONObject body) {
        final String scope = permissionScope(), key = libraryMcpWriteKey(), id = chatID, server = serverProfiles.selected;
        final Client captured = client;
        final int token = generation, session = authEpoch;
        final String owner = user.optString("id"), auth = csrf, loc = locale();
        libraryMcpWrites.add(key); updateComposer();
        io.execute(() -> {
            JSONObject result = null; Exception failure = null;
            try {
                if (token != generation || session != authEpoch || destroyed) return;
                Object value = decodeResponse(captured.request(method, "/api/chats/" + Uri.encode(id) + "/library-mcps",
                        body == null ? "" : body.toString(), auth, loc));
                if (!(value instanceof JSONObject)) throw new IOException("Invalid MCP selection response");
                result = (JSONObject) value;
                Object selection = result.opt("library_mcp_selection");
                if (!result.has("library_mcp_selection") || selection != JSONObject.NULL && !(selection instanceof JSONObject)
                        || selection instanceof JSONObject && !(((JSONObject) selection).opt("ids") instanceof JSONArray)
                        || !(result.opt("selected_mcp_ids") instanceof JSONArray)
                        || result.has("updated_at") && !(result.opt("updated_at") instanceof Number)) throw new IOException("Invalid MCP selection response");
            } catch (Exception error) { failure = error; }
            finally {
                final JSONObject response = result; final Exception error = failure;
                main.post(() -> {
                    libraryMcpWrites.remove(key);
                    if (token != generation || session != authEpoch || destroyed || client != captured || !scope.equals(permissionScope())
                            || !server.equals(serverProfiles.selected) || user == null || !owner.equals(user.optString("id"))) {
                        // Returning to the same chat may still display its pending marker. Clear only that marker, never apply stale data.
                        if (!destroyed && key.equals(libraryMcpWriteKey())) updateComposer();
                        return;
                    }
                    if (error != null) {
                        if (error instanceof ApiFailure && ((ApiFailure) error).status == 401) { expire(); return; }
                        goalError = error.getMessage() == null ? error.toString() : error.getMessage(); updateComposer(); return;
                    }
                    if (response == null) { updateComposer(); return; }
                    if (response.has("updated_at") && chat.optDouble("updated_at") > response.optDouble("updated_at")) {
                        refreshLibraryMcpState(id); return;
                    }
                    NativeChatState.put(chat, "library_mcp_selection", response.opt("library_mcp_selection"));
                    if (response.has("updated_at")) NativeChatState.put(chat, "updated_at", response.opt("updated_at"));
                    for (int i = 0; i < chats.length(); i++) if (id.equals(at(chats, i).optString("id"))) {
                        JSONObject listed = at(chats, i);
                        if (response.has("updated_at") && listed.optDouble("updated_at") > response.optDouble("updated_at")) continue;
                        NativeChatState.put(listed, "library_mcp_selection", response.opt("library_mcp_selection"));
                        if (response.has("updated_at")) NativeChatState.put(listed, "updated_at", response.opt("updated_at"));
                    }
                    JSONObject library = NativeLibraryMcps.catalog(permissionCatalog);
                    if (library != null) {
                        NativeChatState.put(library, "selected_mcp_ids", response.optJSONArray("selected_mcp_ids"));
                        if (response.isNull("library_mcp_selection"))
                            NativeChatState.put(library, "default_mcp_ids", response.optJSONArray("selected_mcp_ids"));
                    }
                    updateComposer();
                });
            }
        });
    }

    private void refreshLibraryMcpState(String id) {
        final String scope = permissionScope(), server = serverProfiles.selected, owner = user.optString("id");
        final Client captured = client;
        // Never let an older write's selected_mcp_ids displace newer metadata.
        invalidatePermissions(); ensurePermissions(); updateComposer();
        api("/chats/" + Uri.encode(id), null, value -> {
            if (!scope.equals(permissionScope()) || !server.equals(serverProfiles.selected) || client != captured
                    || user == null || !owner.equals(user.optString("id"))) return;
            JSONObject state = (JSONObject) value;
            if (!id.equals(state.optString("id"))) return;
            reconcileChatUpdate("snapshot", state, false);
        }, ignored -> {});
    }

    private String permissionLabel(String mode) {
        return NativePermissionMenu.label(ui, backend, mode);
    }

    private void cancelPermissionRead() {
        if (permissionRetry != null) main.removeCallbacks(permissionRetry);
        if (permissionTimeout != null) main.removeCallbacks(permissionTimeout);
        permissionRetry = permissionTimeout = null;
        if (permissionRead != null) permissionRead.cancel();
        permissionRead = null;
    }

    private void suspendAgentConfigDirectory() { agentConfig.suspendDirectory(); agentConfigPreview.suspendDirectory(); }

    private void suspendPermissionReads() {
        if (permissionRead == null && permissionRetry == null && !permissionLoading && !permissionFailed) return;
        boolean changed = permissionLoading || permissionFailed;
        cancelPermissionRead();
        ++permissionRequest;
        permissionLoading = permissionFailed = false;
        if (changed && !destroyed && composer != null) {
            updatePermissionMenu();
            updateComposer();
        }
    }

    private void invalidatePermissions() {
        cancelPermissionRead();
        permissionReadScope = "";
        permissionCatalog = null;
        permissionLoading = permissionFailed = false;
        ++permissionRequest;
        if (permissionMenu != null) permissionMenu.popover.dismiss();
        permissionMenu = null;
        if (agentConfigPermissionPopover != null) agentConfigPermissionPopover.dismiss();
        agentConfigPermissionPopover = null; agentConfigPermissionMenu = null; agentConfigModelMenu = null;
    }

    private String permissionPath() {
        return "/permissions?project_id=" + Uri.encode(projectID) + "&backend=" + Uri.encode(backend)
                + (chatID.isEmpty() ? "" : "&chat_id=" + Uri.encode(chatID));
    }

    private String permissionScope() {
        return generation + "\n" + authEpoch + "\n" + selectionEpoch + "\n" + projectID + "\n" + chatID + "\n" + backend
                + ("deepseek-harness".equals(backend) ? "\n" + agentConfigReadScope().context() : "");
    }

    private boolean canReadPermissions() {
        if (dshPreparationPending() || dshPreparation != null && dshPreparation.prepared) return false;
        // 旧服务端的目录仍占执行槽；新服务端允许运行中只读。
        if ("deepseek-harness".equals(backend) && !agentCapability(backend, "command_catalog_while_busy")
                && !chatID.isEmpty() && chat != null && chatID.equals(chat.optString("id"))
                && (!NativeChatOperations.idle(chat) || NativeChatState.hasCommandOperation(chat))) return false;
        if ("deepseek-harness".equals(backend)) return (canReadDSHCommands()
                || chatID.isEmpty() && !projectID.isEmpty() && canCreateInProject() && (libraryMcpSupported(backend) || librarySkillsSupported()))
                && foreground && !destroyed && !routeLoginRequired
                && user != null && client != null && selectedAgentAvailable() && (remoteAgents == null || !remoteAgents.targeted());
        return (!NativeAgentPresentation.supportsAgentConfig(backend) || libraryMcpSupported(backend) || librarySkillsSupported() || acpCommandsSupported()) && foreground && !destroyed && !routeLoginRequired && user != null && client != null
                && !projectID.isEmpty() && (writable() || canUseLibraryMcps()) && selectedAgentAvailable();
    }

    private void ensurePermissions() {
        if (dshPreparationPending() || dshPreparation != null && dshPreparation.prepared || acpPreparationPending()) return;
        if (!permissionReadScope.isEmpty() && !permissionReadScope.equals(permissionScope())) invalidatePermissions();
        if (!canReadPermissions()) { suspendPermissionReads(); return; }
        // 失败后的自动重试由有界定时器负责，不因普通渲染或不可用模式反复请求。
        if (permissionCatalog != null || permissionLoading || permissionFailed) return;
        loadPermissions();
    }

    private void refreshPermissionsKeepingCatalog() {
        if (dshPreparationPending() || dshPreparation != null && dshPreparation.prepared || acpPreparationPending()) return;
        if (!permissionReadScope.isEmpty() && !permissionReadScope.equals(permissionScope())) invalidatePermissions();
        if (!canReadPermissions()) { suspendPermissionReads(); return; }
        cancelPermissionRead();
        permissionReadScope = permissionScope();
        readPermissions(0, true);
    }

    private void syncDSHPermissionsForTransition(JSONObject previous, JSONObject next) {
        if (NativeAgentPresentation.isACP(backend)) {
            boolean sameChat = previous != null && next != null && !next.optString("id").isEmpty()
                    && next.optString("id").equals(previous.optString("id"));
            JSONObject prevState = previous == null ? null : previous.optJSONObject("agent_state");
            JSONObject nextState = next == null ? null : next.optJSONObject("agent_state");
            String prevRev = prevState == null ? "" : prevState.optString("commands_revision");
            String nextRev = nextState == null ? "" : nextState.optString("commands_revision");
            String prevStatus = prevState == null ? "" : prevState.optString("status");
            String nextStatus = nextState == null ? "" : nextState.optString("status");
            if (sameChat && (!prevRev.equals(nextRev) || !prevStatus.equals(nextStatus))) {
                refreshPermissionsKeepingCatalog();
            } else {
                ensurePermissions();
            }
            return;
        }
        if (!"deepseek-harness".equals(backend)) { ensurePermissions(); return; }
        boolean sameChat = previous != null && next != null && !next.optString("id").isEmpty()
                && next.optString("id").equals(previous.optString("id"));
        boolean concurrent = agentCapability(backend, "command_catalog_while_busy");
        boolean mustInvalidate = (sameChat && (NativeChatState.hasCommandOperation(previous) && !NativeChatState.hasCommandOperation(next)
                || NativeChatState.newTerminalCommandResult(previous, next)))
                || ((previous == null || sameChat) && NativeLibraryMcps.libraryCapabilitiesChanged(
                        NativeLibraryMcps.capabilities(previous == null ? null : previous.optJSONObject("agent_state"), agentByBackend(backend)),
                        libraryCapabilities(backend)));
        boolean shouldRefresh = sameChat && (concurrent
                ? NativeChatState.hasRunningTurn(previous) && !NativeChatState.hasRunningTurn(next)
                : !NativeChatOperations.idle(previous) && NativeChatOperations.idle(next));
        if (mustInvalidate) {
            invalidatePermissions();
            ensurePermissions();
        } else if (shouldRefresh) {
            refreshPermissionsKeepingCatalog();
        } else {
            ensurePermissions();
        }
    }

    private void reconcileLocalChat(JSONObject next) {
        JSONObject previous = chat;
        chat = NativeChatState.reconcile(chat, next);
        syncDSHPermissionsForTransition(previous, chat);
    }

    private void loadPermissions() {
        if (!canReadPermissions()) return;
        cancelPermissionRead();
        permissionReadScope = permissionScope();
        readPermissions(0, false);
    }

    private boolean currentPermissionRead(int request, String scope) {
        return request == permissionRequest && scope.equals(permissionReadScope) && scope.equals(permissionScope()) && canReadPermissions();
    }

    private void readPermissions(int attempt) {
        readPermissions(attempt, false);
    }

    private void readPermissions(int attempt, boolean keepCatalog) {
        int request = ++permissionRequest;
        String scope = permissionReadScope;
        Client captured = client;
        boolean nativeDirectory = "deepseek-harness".equals(backend);
        spoolnet.ReadRequest read = captured.newRead("/api" + permissionPath(), csrf, locale());
        permissionRead = read;
        if (!keepCatalog) permissionCatalog = null;
        permissionLoading = true;
        permissionFailed = false;
        updatePermissionMenu();
        updateComposer();
        // 期限包含执行器排队时间，超时既解除 UI 等待，也真正取消原生 HTTP 请求。
        permissionTimeout = () -> {
            if (permissionRead == read && currentPermissionRead(request, scope))
                permissionReadFailed(request, scope, captured, attempt, new IOException("Permission discovery timed out"));
        };
        main.postDelayed(permissionTimeout, 25000);
        io.execute(() -> {
            // 后台只使用已捕获的请求；撤销由原生取消句柄负责，UI 作用域仅在主线程检查。
            try {
                Object response;
                try { response = decodeResponse(read.run()); }
                catch (ApiFailure invalid) {
                    // HTTP 成功但 JSON 损坏属于无效目录，不是连接故障；网络读取异常保持原分类。
                    if (!nativeDirectory || invalid.status < 200 || invalid.status >= 300) throw invalid;
                    throw new ApiFailure(invalid.status, invalid.getMessage(), "invalid_permission_catalog");
                }
                JSONObject value;
                try { value = permissionResponse(response); }
                catch (IOException invalid) {
                    if (!nativeDirectory) throw invalid;
                    throw new ApiFailure(200, invalid.getMessage(), "invalid_permission_catalog");
                }
                main.post(() -> {
                    if (permissionRead != read || !currentPermissionRead(request, scope)) return;
                    cancelPermissionRead();
                    permissionCatalog = value;
                    if (!"deepseek-harness".equals(backend)) {
                        permission = permissionCatalog.optString("current");
                        if (permission.isEmpty()) permission = permissionCatalog.optString("default");
                    }
                    permissionLoading = permissionFailed = false;
                    updatePermissionMenu();
                    updateComposer();
                });
            } catch (Exception error) {
                main.post(() -> {
                    if (permissionRead != read || !currentPermissionRead(request, scope)) return;
                    permissionReadFailed(request, scope, captured, attempt, error);
                });
            }
        });
    }

    private JSONObject permissionResponse(Object value) throws IOException {
        if (!(value instanceof JSONObject)) throw new IOException("Invalid permission catalog");
        JSONObject catalog = (JSONObject) value;
        JSONArray modes = catalog.optJSONArray("modes");
        if ("deepseek-harness".equals(backend)) {
            JSONArray commands = catalog.optJSONArray("commands");
            if (!backend.equals(catalog.optString("backend")) || !"native".equals(catalog.optString("commandSource"))
                    || modes == null || modes.length() != 0 || commands == null || !NativeLibraryMcps.validDSHLibraryCatalog(catalog)
                    || catalog.has("commands_ready") && !(catalog.opt("commands_ready") instanceof Boolean))
                throw new IOException("Invalid DSH command catalog");
            java.util.Set<String> tokens = new java.util.HashSet<>();
            for (int i = 0; i < commands.length(); i++) {
                JSONObject command = commands.optJSONObject(i);
                if (command == null || !(command.opt("name") instanceof String) || command.optString("name").isEmpty()
                        || !(command.opt("description") instanceof String)
                        || command.has("argumentPolicy") && (!(command.opt("argumentPolicy") instanceof String)
                            || !NativeSlashCommand.supportedPolicy(command.optString("argumentPolicy")))
                        || command.has("executionMode") && (!(command.opt("executionMode") instanceof String)
                            || !NativeSlashCommand.supportedExecutionMode(command.optString("executionMode")))
                        || "operation".equals(command.optString("executionMode")) && (!nativeDSHControl(command) || !("none".equals(command.optString("argumentPolicy")) || "goal_control".equals(command.optString("argumentPolicy")) || "goal".equals(command.optString("argumentPolicy"))))
                        || !(nativeDSHControl(command)
                        || "skill".equals(command.optString("kind")) && "native".equals(command.optString("scope"))
                        || NativeLibraryMcps.isDSHLibrarySkill(command)))
                    throw new IOException("Invalid DSH command catalog");
                JSONArray aliases = command.optJSONArray("aliases");
                if (command.has("aliases") && aliases == null) throw new IOException("Invalid DSH command catalog");
                java.util.Set<String> claimed = new java.util.HashSet<>();
                claimed.add(command.optString("name").toLowerCase(java.util.Locale.ROOT));
                if (aliases != null) for (int j = 0; j < aliases.length(); j++) {
                    if (!(aliases.opt(j) instanceof String)) throw new IOException("Invalid DSH command catalog");
                    claimed.add(aliases.optString(j).toLowerCase(java.util.Locale.ROOT));
                }
                for (String token : claimed) if (!tokens.add(token)) throw new IOException("Invalid DSH command catalog");
            }
            return catalog;
        }
        if (NativeAgentPresentation.supportsAgentConfig(backend)) {
            if (!backend.equals(catalog.optString("backend")) || modes == null || modes.length() != 0 || NativeLibraryMcps.catalog(catalog) == null)
                throw new IOException("Invalid Agent Library catalog");
            return catalog;
        }
        if (modes == null || modes.length() == 0) throw new IOException("Invalid permission modes");
        for (String key : new String[] {"current", "default"})
            if (catalog.has(key) && !(catalog.opt(key) instanceof String)) throw new IOException("Invalid permission selection");
        String selected = catalog.optString("current");
        if (selected.isEmpty()) selected = catalog.optString("default");
        boolean listed = false;
        for (int i = 0; i < modes.length(); i++) {
            JSONObject mode = modes.optJSONObject(i);
            if (mode == null || !(mode.opt("id") instanceof String) || mode.optString("id").isEmpty()
                    || !(mode.opt("available") instanceof Boolean)) throw new IOException("Invalid permission mode");
            if (selected.equals(mode.optString("id"))) listed = true;
        }
        if (!listed) throw new IOException("Missing permission selection");
        return catalog;
    }

    private void permissionReadFailed(int request, String scope, Client captured, int attempt, Exception error) {
        cancelPermissionRead();
        if (error instanceof ApiFailure && ((ApiFailure) error).status == 401) { expire(); return; }
        permissionCatalog = null;
        permissionLoading = false;
        permissionFailed = true;
        updatePermissionMenu();
        updateComposer();
        ApiFailure failure = error instanceof ApiFailure ? (ApiFailure) error : null;
        // 确定性目录与来源拒绝不能因 5xx 状态进入重试或连接健康检查。
        boolean deterministicFailure = failure != null && ("invalid_permission_catalog".equals(failure.code)
                || "dsh_source_rejected".equals(failure.code));
        boolean transientFailure = !deterministicFailure && (failure == null || failure.status < 400 || failure.status >= 500);
        boolean busy = "deepseek-harness".equals(backend) && failure != null
                && failure.status == 409 && "dsh_session_busy".equals(failure.code);
        if ((transientFailure || busy) && attempt < 2) {
            permissionRetry = () -> {
                permissionRetry = null;
                if (currentPermissionRead(request, scope)) readPermissions(attempt + 1);
            };
            main.postDelayed(permissionRetry, attempt == 0 ? 1000 : 3000);
        }
        if (transientFailure) connectionFailed(captured);
    }

    private boolean savingPermission() {
        return permissionSaving && permissionSaveAuth == authEpoch && permissionSaveGeneration == generation;
    }

    private boolean permissionReady() {
        if (NativeAgentPresentation.supportsAgentConfig(backend)) return true;
        if (permissionLoading || savingPermission()) return false;
        for (int i = 0; i < array(permissionCatalog, "modes").length(); i++) {
            JSONObject mode = at(array(permissionCatalog, "modes"), i);
            if (mode.optString("id").equals(permission)) return mode.optBoolean("available");
        }
        return false;
    }

    private void updatePermissionMenu() {
        if (permissionMenu != null && permissionMenu.popover.isShowing())
            permissionMenu.bind(permission, permissionCatalog, permissionLoading, permissionFailed);
    }

    private void savePermission(String mode) {
        if (permissionLoading || savingPermission()) return;
        cancelPermissionRead();
        int selected = selectionEpoch, request = ++permissionRequest;
        String selectedBackend = backend, selectedProject = projectID;
        permissionLoading = permissionSaving = true;
        permissionSaveAuth = authEpoch; permissionSaveGeneration = generation;
        updatePermissionMenu();
        updateComposer();
        api(permissionPath(), object("mode", mode), value -> {
            permissionSaving = false;
            if (request != permissionRequest || selected != selectionEpoch || !selectedBackend.equals(backend)) {
                if (selectedProject.equals(projectID) && selectedBackend.equals(backend)) loadPermissions();
                else updateComposer();
                return;
            }
            permissionCatalog = (JSONObject) value;
            permission = permissionCatalog.optString("current");
            permissionLoading = permissionFailed = false;
            updatePermissionMenu();
            updateComposer();
        }, error -> {
            permissionSaving = false;
            if (request != permissionRequest || selected != selectionEpoch || !selectedBackend.equals(backend)) { updateComposer(); return; }
            permissionLoading = false;
            updatePermissionMenu();
            updateComposer();
            toast(error);
        });
    }

    private void choosePermission() {
        if (remoteAgents != null && remoteAgents.targeted()) { remoteAgents.choosePermission(); return; }
        if (NativeAgentPresentation.supportsAgentConfig(backend)) { showAgentConfigSettings(); return; }
        if (permissionMenu != null && permissionMenu.popover.isShowing()) { permissionMenu.popover.dismiss(); return; }
        if (permissionCatalog == null && !permissionLoading && !permissionFailed) loadPermissions();
        String selectedBackend = backend;
        int selected = selectionEpoch;
        permissionMenu = new NativePermissionMenu(ui, backend, permission, permissionCatalog, permissionLoading, permissionFailed, id -> {
            if (selected != selectionEpoch || !selectedBackend.equals(backend)) return;
            savePermission(id);
        }, this::loadPermissions);
        permissionMenu.show(permissionButton);
    }

    private boolean delivering() { return delivering && deliveryGeneration == generation && deliveryAuth == authEpoch; }

    private boolean deliveryPresent(Delivery delivery, boolean acceptedOnly) {
        if (chat == null || !ownsDelivery(delivery)) return false;
        JSONArray queue = array(chat, "queued_messages"), parts = array(chat.optJSONObject("transcript"), "parts");
        for (int i = 0; i < queue.length(); i++)
            if (delivery.id.equals(at(queue, i).optString("client_message_id"))) return true;
        JSONArray results = array(chat, "command_results");
        for (int i = 0; i < results.length(); i++)
            if (delivery.id.equals(at(results, i).optString("client_message_id"))) return true;
        for (int i = 0; i < parts.length(); i++) {
            JSONObject part = at(parts, i);
            if (part.optString("role").equals("user") && delivery.id.equals(part.optString("client_message_id"))
                    && (!acceptedOnly || !part.optBoolean("pending"))) return true;
        }
        return false;
    }

    private void settleDeliveries() {
        localDeliveries.removeIf(delivery -> deliveryPresent(delivery, true));
    }

    private boolean ownsDelivery(Delivery delivery) {
        return delivery.server.equals(serverProfiles.selected) && user != null && delivery.owner.equals(user.optString("id")) && delivery.chatID.equals(chatID);
    }

    private JSONArray deliveryQueue() {
        settleDeliveries();
        JSONArray queue = new JSONArray(), existing = array(chat, "queued_messages");
        for (int i = 0; i < existing.length(); i++) queue.put(existing.opt(i));
        for (Delivery delivery : localDeliveries) if (ownsDelivery(delivery) && !delivery.steer && !deliveryPresent(delivery, false)) {
            JSONArray names = new JSONArray(); for (Attachment file : delivery.files) names.put(file.name);
            JSONObject item = object("id", delivery.id, "message", delivery.message, "attachments", names,
                    "created_at", delivery.created, "delivery_status", delivery.status);
            if (delivery.voice != null) NativeChatState.put(item, "voice", delivery.voice);
            queue.put(item);
        }
        return queue;
    }

    private Delivery localDelivery(String id) {
        for (Delivery delivery : localDeliveries) if (ownsDelivery(delivery) && delivery.id.equals(id)) return delivery;
        return null;
    }

    private void editDelivery(Delivery delivery) {
        if (!writable() || !ownsDelivery(delivery) || !delivery.status.equals("failed")) return;
        captureDraft(); Draft current = draft();
        List<Attachment> combined = new ArrayList<>(current.files); combined.addAll(delivery.files);
        long bytes = 0; for (Attachment file : combined) bytes += file.data.length;
        if (combined.size() > 6 || bytes > 16 * 1024 * 1024) { goalError = ui.t("Attach at most 6 files, up to 16 MB total"); updateComposer(); return; }
        current.text = delivery.message + (current.text.isEmpty() ? "" : "\n\n" + current.text);
        current.files.clear(); current.files.addAll(combined); touchDraft(current); localDeliveries.remove(delivery);
        current.kanbanThreads.addAll(delivery.kanbanThreads);
        composer.setText(current.text); composer.setSelection(composer.length()); renderFiles(); renderChat(); composer.requestFocus();
    }

    private void bindDeliveryStatus(NativeUserRow row, JSONArray parts, int start, int end) {
        for (int i = start; i < end; i++) {
            Delivery delivery = localDelivery(at(parts, i).optString("client_message_id"));
            if (delivery != null) { row.delivery(delivery.status, () -> editDelivery(delivery)); return; }
        }
        row.delivery("", null);
    }

    private void renderLocalDeliveries(JSONObject page, JSONObject turn, NativeKeyedViews children) {
        JSONArray turns = array(page, "turns");
        for (Delivery delivery : localDeliveries) {
            if (!delivery.steer || !ownsDelivery(delivery) || deliveryPresent(delivery, false)) continue;
            boolean found = false;
            for (int i = 0; i < turns.length(); i++) found |= delivery.turnID.equals(at(turns, i).optString("id"));
            if (!delivery.turnID.equals(turn.optString("id")) && (found || turn != at(turns, turns.length() - 1))) continue;
            NativeUserRow row = (NativeUserRow) children.use("delivery/" + delivery.id, "user", () ->
                    new NativeUserRow(ui, user, delivery.message, delivery.created, null, this::openMessageLink));
            List<NativeAttachmentCards.Item> files = new ArrayList<>();
            final int session = authEpoch, selected = selectionEpoch;
            for (Attachment file : delivery.files) files.add(new NativeAttachmentCards.Item(file.id, file.name, file.file.mediaType,
                    file.excerpt, "local:" + file.id, () -> {
                        if (session != authEpoch || selected != selectionEpoch || !delivery.chatID.equals(chatID)) return;
                        if (NativeFileData.image(file.file.mediaType)) previewLocalImage(file); else chooseDownload(file.file, file.name, session);
                    }, image -> fileImages.local(image, file.id, file.file, Math.min(512, dp(120)), null)));
            row.bind(user, delivery.message, delivery.created, files,
                    delivery.voice, delivery.voice != null && delivery.status.equals("sending") && delivery.message.trim().isEmpty(),
                    delivery.voice != null ? voicePlayer() : null, delivery.voiceFile);
            row.delivery(delivery.status, () -> editDelivery(delivery));
        }
    }

    private void beginDelivery(boolean draft) {
        editingQueue = false;
        delivering = true; deliveringDraft = draft; deliveryGeneration = generation; deliveryAuth = authEpoch;
    }

    private boolean queueingDraft(JSONObject activeTurn) {
        return activeTurn != null && pendingSend == null && composer != null
                && (!NativeGoalCommand.trim(composer.getText().toString()).isEmpty() || !draft().files.isEmpty());
    }

    // Older servers reject unknown JSON/multipart fields; omit kanban_item_ids unless selected.
    private static JSONArray optionalKanbanIDs(List<JSONObject> threads) {
        JSONArray ids = NativeKanbanMentions.selectedIDs(threads);
        return ids.length() == 0 ? null : ids;
    }

    // The native upload bridge carries multipart fields as strings.
    private static JSONObject multipartFields(JSONObject payload) {
        JSONObject fields = new JSONObject();
        Iterator<String> keys = payload.keys();
        while (keys.hasNext()) {
            String key = keys.next();
            NativeChatState.put(fields, key, payload.opt(key).toString());
        }
        return fields;
    }

    /** Queue the draft behind the running turn, or steer it into that turn. */
    private void deliver(boolean steer) {
        if (dshPreparationPending()) return;
        if (handleLibraryMcpCommand()) return;
        JSONObject activeTurn = NativeChatState.runningTurn(chat);
        if (!writable() || delivering() || activeTurn == null || pendingSend != null) return;
        steer = steer && NativeAgentPresentation.control(chat, "steering");
        if (!draft().files.isEmpty() && !NativeAgentPresentation.control(chat, agentByBackend(chat.optString("backend")), "media")) {
            goalError = ui.t("This Agent does not support attachments."); updateComposer(); return;
        }
        if (!queueingDraft(activeTurn)) {
            // 空草稿的 steer 快捷键只挑选可提升的队列项，跳过 slash 和失败、未完成项。
            if (steer) {
                JSONArray queued = array(chat, "queued_messages");
                for (int i = 0; i < queued.length(); i++) {
                    JSONObject item = at(queued, i);
                    if (item.optString("id").isEmpty() || !item.optString("delivery_status").isEmpty() || !item.optString("send_error").isEmpty()) continue;
                    if (!NativeSlashCommand.supportsSteer(item.optString("message"))) continue;
                    queueAction(item.optString("id"), "steer"); break;
                }
            }
            return;
        }
        captureDraft();
        final Draft submitted = draft();
        NativeSlashCommand.Input slash = NativeSlashCommand.parse(submitted.text);
        if ("deepseek-harness".equals(chat.optString("backend")) && slash != null && !slash.name.equalsIgnoreCase("wiki")) {
            goalError = ui.t("Wait for the running response before using agent commands"); updateComposer(); return;
        }
        if (slash == null && !NativeSlashCommand.supportsSteer(submitted.text)) {
            goalError = ui.t("No matching agent commands"); updateComposer(); return;
        }
        if (slash != null) {
            if (slash.name.equalsIgnoreCase("wiki") && slash.arguments.isEmpty()) {
                composer.setText(NativeSlashCommand.prefix("wiki")); updateComposer(); return;
            }
            String wikiError = NativeWikiCommands.error(submitted.text);
            if (!wikiError.isEmpty()) { goalError = ui.t(wikiError); updateComposer(); return; }
            NativeSlashCommand definition = NativeSlashCommand.find(NativeSlashCommand.catalog(agentCommands(), "deepseek-harness".equals(backend)), slash.name);
            if (definition == null) {
                goalError = ui.t("No matching agent commands"); updateComposer(); return;
            }
            if (definition.kind.equals("client")) {
                goalError = ui.t("Wait for the running response before using agent commands"); updateComposer(); return;
            }
            if (!submitted.files.isEmpty()) {
                goalError = ui.t("Agent commands do not accept attachments"); updateComposer(); return;
            }
        }
        // Skills、prompt 和 control 不写入当前原生 turn，排队后按命令执行。
        boolean deliverSteer = steer && NativeSlashCommand.supportsSteer(submitted.text);
        final String target = chatID, message = submitted.text, auth = csrf, loc = locale();
        final List<Attachment> files = new ArrayList<>(submitted.files);
        final Client captured = client;
        final int token = generation, session = authEpoch, selected = selectionEpoch;
        final Delivery local = new Delivery(serverProfiles.selected, user.optString("id"), target, activeTurn.optString("id"), message, files, deliverSteer);
        local.kanbanThreads = selectedDraftThreads(submitted);
        localDeliveries.add(local);
        final JSONObject payload = composerOptions(chat.optString("backend", backend), object("message", message, "backend", chat.optString("backend", backend), "model", model,
                "reasoning_effort", effort, "permission_mode", permission, "delivery", deliverSteer ? "steer" : "queue", "client_message_id", local.id,
                "kanban_item_ids", optionalKanbanIDs(local.kanbanThreads)));
        beginDelivery(true); goalError = "";
        submitted.text = ""; submitted.files.clear(); submitted.contextThreads.clear(); composer.setText("");
        renderFiles(); renderChat();
        io.execute(() -> {
            try {
                if (token != generation || session != authEpoch || destroyed) return;
                Object value;
                if (files.isEmpty()) value = request(captured, "/chats/" + target + "/messages", payload, auth, loc);
                else {
                    JSONArray upload = new JSONArray();
                    for (Attachment file : files)
                        upload.put(object("name", file.name, "data", android.util.Base64.encodeToString(file.data, android.util.Base64.NO_WRAP)));
                    value = decodeResponse(captured.upload(target, object("fields", multipartFields(payload), "files", upload).toString(), auth, loc));
                }
                final JSONObject result = (JSONObject) value;
                post(token, () -> {
                    if (session != authEpoch) return;
                    delivering = false;
                    localDeliveries.remove(local);
                    if (selected == selectionEpoch && target.equals(chatID) && !result.optString("id").isEmpty()) {
                        reconcileLocalChat(result); renderChat();
                    }
                    updateComposer();
                });
            } catch (Exception e) {
                post(token, () -> {
                    if (session != authEpoch) return;
                    delivering = false;
                    if (e instanceof ApiFailure && ((ApiFailure) e).status == 401) { expire(); return; }
                    if (selected == selectionEpoch && target.equals(chatID)) {
                        if (localDeliveries.contains(local)) goalError = e.getMessage() == null ? e.toString() : e.getMessage();
                    }
                    local.status = "failed";
                    renderChat();
                });
            }
        });
    }

    private NativeVoicePlayer voicePlayer() {
        if (voicePlayer == null) {
            final Client captured = client;
            final int token = generation, session = authEpoch;
            voicePlayer = new NativeVoicePlayer(imageWorker, path -> {
                if (!NativeFileData.voicePath(path) || captured == null || destroyed || token != generation || session != authEpoch)
                    throw new IOException("Invalid voice playback session");
                byte[] bytes = loadBinary(captured, path).bytes;
                if (destroyed || token != generation || session != authEpoch) throw new IOException("Invalid voice playback session");
                return bytes;
            });
        }
        return voicePlayer;
    }

    private void resetVoicePlayer() {
        if (voicePlayer != null) voicePlayer.stopAll();
        voicePlayer = null;
    }

    private void setASRCapability(JSONObject value) {
        asrCapability = value;
        asrReady = value != null && value.optBoolean("ready", false);
        int maxMs = value == null ? NativeVoiceRecorder.MAX_DURATION_MS : value.optInt("max_duration_ms", NativeVoiceRecorder.MAX_DURATION_MS);
        int maxBytes = value == null ? NativeVoiceRecorder.MAX_BYTES : value.optInt("max_bytes", NativeVoiceRecorder.MAX_BYTES);
        asrMaxBytes = maxBytes > 44 ? maxBytes : NativeVoiceRecorder.MAX_BYTES;
        asrMaxDurationMs = NativeVoiceRecorder.durationLimitMs(maxMs, asrMaxBytes);
        if (!asrReady) resetVoiceInput();
    }

    private boolean voiceInputCurrent() {
        return voiceInputScope != null && voiceInputScope.current(authEpoch, selectionEpoch, selectionKey());
    }

    private void toggleVoiceMode() {
        if (voiceMode) {
            voiceMode = false;
            voicePermission = null;
            stopVoiceCapture();
        } else {
            if (meetingCapture.busyOnDevice() || !asrReady || !foreground || settingsOpen || routeLoginRequired || !writable()
                    || remoteAgents != null && remoteAgents.targeted()) return;
            voiceMode = true;
            voiceInputScope = new NativeGoalRequest(authEpoch, selectionEpoch, selectionKey(), "");
        }
        updateComposer();
    }

    private boolean canSendVoice() {
        if (dshPreparationPending()) return false;
        if (meetingCapture.busyOnDevice() || !asrReady || !foreground || destroyed || settingsOpen || routeLoginRequired || client == null || composer == null
                || !writable() || busy || delivering() || voiceSend != null || voiceConfigRead != null || voiceRecorder != null || projectID.isEmpty()) return false;
        if (remoteAgents != null && remoteAgents.targeted()) return false;
        JSONObject active = NativeChatState.runningTurn(chat);
        return active != null ? !chatID.isEmpty() && pendingSend == null && !active.optString("id").startsWith("pending-")
                : (chat == null || !"running".equals(chat.optString("status"))) && selectedAgentAvailable() && permissionReady();
    }

    private void startVoiceRecording() {
        if (!voiceMode || !voiceInputCurrent() || !canSendVoice() || voiceRecording || voiceClip != null
                || voicePermissionPending || adbPermissionSession != -1) return;
        if (checkSelfPermission(android.Manifest.permission.RECORD_AUDIO) != android.content.pm.PackageManager.PERMISSION_GRANTED) {
            voicePermission = voiceInputScope;
            voicePermissionPending = true;
            composerView.resetVoiceGesture();
            requestPermissions(new String[] {android.Manifest.permission.RECORD_AUDIO}, VOICE_RECORD_PERMISSION);
            updateComposer();
            return;
        }
        if (voicePlayer != null) voicePlayer.stopAll();
        NativeVoiceRecorder recorder = new NativeVoiceRecorder(
                NativeVoiceRecorder.sampleLimit(asrMaxDurationMs, asrMaxBytes));
        voiceRecorder = recorder;
        voiceRecording = true;
        voiceRecordStartedAt = android.os.SystemClock.elapsedRealtime();
        goalError = "";
        composerView.voiceBar.reset(asrMaxDurationMs);
        recorder.start(this, level -> {
            if (voiceRecorder == recorder && voiceRecording && composerView != null) composerView.voiceBar.pushLevel(level);
        }, (clip, error) -> completeVoiceCapture(recorder, clip, error));
        updateComposer();
        main.postDelayed(voiceRecordTick, 100);
    }

    private void stopVoiceCapture() {
        main.removeCallbacks(voiceRecordTick);
        if (composerView != null) composerView.resetVoiceGesture();
        voiceRecording = false;
        // Keep the recorder until worker completion so a new take cannot overlap release.
        if (voiceRecorder != null) voiceRecorder.cancel();
    }

    private NativeVoiceRecorder.RecordedVoice takeVoiceClip() {
        NativeVoiceRecorder.RecordedVoice clip = voiceClip;
        voiceClip = null;
        if (clip != null && voicePlayer != null) voicePlayer.stop(VOICE_PREVIEW_KEY);
        return clip;
    }

    private void discardVoiceClip() {
        NativeVoiceRecorder.RecordedVoice clip = takeVoiceClip();
        if (clip != null) clip.deleteLocalFile();
    }

    private void cancelVoiceTake() {
        stopVoiceCapture();
        discardVoiceClip();
        updateComposer();
    }

    private void resetVoiceInput() {
        voiceMode = false;
        voiceInputScope = voicePermission = null;
        stopVoiceCapture();
        discardVoiceClip();
    }

    private void finishVoiceRecording() {
        if (!voiceRecording) return;
        if (!voiceMode || !voiceInputCurrent()) {
            resetVoiceInput();
            updateComposer();
            return;
        }
        main.removeCallbacks(voiceRecordTick);
        voiceRecording = false;
        voiceRecorder.finish();
        updateComposer();
    }

    private void completeVoiceCapture(NativeVoiceRecorder recorder, NativeVoiceRecorder.RecordedVoice recorded,
                                      NativeVoiceRecorder.Failure error) {
        if (voiceRecorder != recorder || destroyed) {
            if (recorded != null) recorded.deleteLocalFile();
            return;
        }
        voiceRecorder = null;
        voiceRecording = false;
        main.removeCallbacks(voiceRecordTick);
        if (!voiceMode || !voiceInputCurrent() || !foreground) {
            if (recorded != null) recorded.deleteLocalFile();
        } else if (error != null) {
            if (composerView != null) composerView.resetVoiceGesture();
            goalError = ui.t(error == NativeVoiceRecorder.Failure.START
                    ? "Could not start microphone recording" : "Microphone recording failed");
        } else if (recorded != null && (recorded.durationMs < NativeVoiceRecorder.MIN_DURATION_MS || recorded.wavBytes.length <= 44)) {
            recorded.deleteLocalFile();
            goalError = ui.t("Voice recording is too short");
        } else voiceClip = recorded;
        updateComposer();
    }

    private void playVoiceClip() {
        NativeVoiceRecorder.RecordedVoice clip = voiceClip;
        if (clip == null || !voiceInputCurrent() || !foreground) return;
        voicePlayer().toggle(VOICE_PREVIEW_KEY, "", clip.localFile, clip.durationMs, (playing, progress, currentMs, error) -> {
            if (composerView != null) composerView.voiceBar.playback(playing, progress);
            if (error && voiceClip == clip) {
                goalError = ui.t("Could not play voice message");
                updateComposer();
            }
        });
    }

    private void sendVoice(NativeVoiceRecorder.RecordedVoice recorded) {
        captureDraft();
        Draft origin = draft();
        VoiceDraft voice = new VoiceDraft(origin.text, origin.files, recorded);
        voice.kanbanThreads = selectedDraftThreads(origin);
        voice.contextThreads=List.copyOf(origin.contextThreads);
        if (!submitVoice(origin, voice)) {
            if (!writable() || routeLoginRequired || destroyed) recorded.deleteLocalFile();
            else {
                // The turn or permissions can change while the microphone is open.
                origin.failedVoices.add(voice); touchDraft(origin);
                origin.text = ""; origin.files.clear(); origin.contextThreads.clear(); composer.setText(""); renderFiles(); updateComposer();
            }
            return;
        }
        origin.text = ""; origin.files.clear(); origin.contextThreads.clear(); composer.setText("");
        renderFiles(); renderChat();
    }

    private void retryVoice(Draft origin, VoiceDraft voice) {
        if (draft() != origin || !origin.failedVoices.contains(voice) || !canSendVoice() || voiceClip != null) return;
        if (hasVoiceReceipt(chat, voice.id)) { updateComposer(); return; }
        if (voice.uncertain) {
            NativeGoalRequest selection = new NativeGoalRequest(authEpoch, selectionEpoch, selectionKey(), "");
            closeVoiceQueueEditor();
            NativeDialog confirm = new NativeDialog(ui, ui.t("Retry"), ui.t("Close"));
            voiceQueueEditor = confirm;
            confirm.setOnDismissListener(view -> { if (voiceQueueEditor == confirm) voiceQueueEditor = null; });
            confirm.body.addView(confirm.presentation.secondary(unknownSendStatus()));
            confirm.actions.addView(confirm.presentation.quiet(confirm.ui.t("Cancel"), confirm::dismiss));
            confirm.actions.addView(confirm.presentation.button(confirm.ui.t("Retry"), true, () -> {
                closeVoiceQueueEditor();
                if (selection.current(authEpoch, selectionEpoch, selectionKey()) && origin.failedVoices.contains(voice)
                        && submitVoice(origin, voice)) renderChat();
            }));
            confirm.show();
        } else if (submitVoice(origin, voice)) renderChat();
    }

    private String unknownSendStatus() {
        return tr("Send status unknown. The message may have arrived; it will not be retried automatically.",
                "发送状态未知，消息可能已送达，不会自动重发。");
    }

    private boolean editedVoiceConfig(Draft origin, VoiceDraft voice) {
        NativeAgentConfigController.DraftScope current = agentConfig.draftScope();
        return voice.configScope != null && voice.options.backend().equals(backend)
                && (voice.targetChatID.equals(chatID) || chatID.isEmpty() && voice.createdChat != null)
                && NativeAgentConfigController.DraftChoices.adoptionMatches(voice.configScope.context(), agentConfigReadScope().context())
                && voice.configScope.catalogScope().equals(current.catalogScope())
                && origin.agentConfig.edits(current) > voice.configEdits;
    }

    private void cancelVoiceConfigRead() {
        if (voiceConfigRead != null) voiceConfigRead.cancel();
        voiceConfigRead = null;
        if (voiceConfigTimeout != null) main.removeCallbacks(voiceConfigTimeout);
        voiceConfigTimeout = null;
    }

    /** 所有录音重试读取捕获的聊天和后端目录，不使用另一输入框的目录。 */
    private boolean readVoiceConfig(Draft origin, VoiceDraft voice, JSONObject selectedConfig) {
        VoiceOptions options = voice.options;
        if (!canReadAgentConfigDirectory(options.backend()) || !projectID.equals(voice.configScope.group().projectID())) {
            goalError = ui.t("Could not load agent settings"); updateComposer(); return false;
        }
        final Client captured = client;
        final int token = generation;
        final String server = serverProfiles.selected, owner = user.optString("id");
        final NativeGoalRequest selection = new NativeGoalRequest(authEpoch, selectionEpoch, selectionKey(), "");
        final String catalogQuery = NativeAgentConfigController.catalogDraftQuery(options.backend(), selectedConfig);
        String path = "/api/agents/config?project_id=" + Uri.encode(projectID) + "&backend=" + Uri.encode(options.backend())
                + (voice.targetChatID.isEmpty() ? "" : "&chat_id=" + Uri.encode(voice.targetChatID))
                + catalogQuery;
        final spoolnet.ReadRequest read = captured.newRead(path, csrf, locale());
        voiceConfigRead = read;
        voiceConfigTimeout = () -> {
            if (voiceConfigRead != read) return;
            cancelVoiceConfigRead();
            if (selection.current(authEpoch, selectionEpoch, selectionKey()) && origin == draft()) {
                goalError = ui.t("Could not load agent settings"); updateComposer();
            }
        };
        main.postDelayed(voiceConfigTimeout, 25000); updateComposer();
        io.execute(() -> {
            JSONObject catalog = null; Exception failure = null;
            try {
                catalog = NativeAgentConfig.validateDirectoryResponse(decodeResponse(read.run()));
                boolean changedScope = !voice.configScope.catalogScope().isEmpty() && !catalog.optString("scope").isEmpty()
                        && !voice.configScope.catalogScope().equals(catalog.optString("scope"));
                if (!NativeAgentConfig.schemaKnown(null, catalog) && !changedScope) throw new IOException(ui.t("Could not load agent settings"));
            } catch (Exception error) { failure = error; }
            final JSONObject loaded = catalog; final Exception error = failure;
            main.post(() -> {
                if (voiceConfigRead != read) return;
                cancelVoiceConfigRead();
                if (destroyed || token != generation || client != captured || user == null || !owner.equals(user.optString("id"))
                        || !server.equals(serverProfiles.selected) || !selection.current(authEpoch, selectionEpoch, selectionKey())
                        || origin != draft() || !origin.failedVoices.contains(voice)) { updateComposer(); return; }
                if (error != null) {
                    if (error instanceof ApiFailure && ((ApiFailure) error).status == 401) { expire(); return; }
                    goalError = ui.t("Could not load agent settings"); updateComposer(); return;
                }
                if (submitVoice(origin, voice, loaded, catalogQuery)) renderChat(); else updateComposer();
            });
        });
        return true;
    }

    private boolean submitVoice(Draft origin, VoiceDraft voice) {
        return submitVoice(origin, voice, null, null);
    }

    private boolean submitVoice(Draft origin, VoiceDraft voice, JSONObject retryCatalog, String retryCatalogQuery) {
        if (origin != draft() || !canSendVoice()) return false;
        final JSONObject active = NativeChatState.runningTurn(chat);
        boolean retry = voice.options != null;
        if (!retry) {
            voice.configScope = agentConfig.draftScope();
            voice.options = new VoiceOptions(active == null ? backend : chat.optString("backend", backend), model, effort, permission,
                    NativeChatState.copy(agentConfig.choices()));
            voice.configEdits = origin.agentConfig.edits(voice.configScope);
            voice.targetChatID = chatID;
            voice.queued = active != null;
            voice.queuedTurnID = active == null ? "" : active.optString("id");
        }
        if (!retry && !voice.queued && (agentConfig.pending() || agentConfig.stale() || agentConfig.invalidDraft())) {
            goalError = ui.t(agentConfig.pending() ? "Loading agent settings…" : "Agent settings changed. Choose settings again or use Agent default.");
            updateComposer(); return false;
        }
        final String pid = projectID, owner = user.optString("id"), auth = csrf, loc = locale();
        final String destination = selectionKey();
        boolean useEditedConfig = retry && editedVoiceConfig(origin, voice);
        final NativeAgentConfigController.DraftScope configScope = useEditedConfig ? agentConfig.draftScope() : voice.configScope;
        JSONObject selectedConfig = useEditedConfig ? NativeChatState.copy(agentConfig.choices()) : NativeChatState.copy(voice.options.configOptions());
        String targetBackend = voice.options.backend();
        String catalogQuery = NativeAgentConfigController.catalogDraftQuery(targetBackend, selectedConfig);
        if (retry && NativeAgentPresentation.supportsAgentConfig(targetBackend) && selectedConfig.length() > 0
                && (retryCatalog == null || !catalogQuery.equals(retryCatalogQuery)))
            return readVoiceConfig(origin, voice, selectedConfig);
        boolean changedFingerprint = retryCatalog != null && !voice.configScope.catalogScope().isEmpty()
                && !retryCatalog.optString("scope").isEmpty() && !voice.configScope.catalogScope().equals(retryCatalog.optString("scope"));
        final JSONObject configChoices = changedFingerprint ? new JSONObject()
                : NativeAgentConfig.normalizedChoices(retry ? null : agentConfig.schemaState(),
                        retry ? retryCatalog : "deepseek-harness".equals(targetBackend) ? agentConfig.trustedDirectory() : null, selectedConfig);
        final VoiceOptions options = new VoiceOptions(targetBackend, voice.options.model(), voice.options.effort(), voice.options.permission(), configChoices);
        if (!retry && !voice.queued && !guardModelBackend(options.backend())) return false;
        final Client captured = client;
        final int token = generation, session = authEpoch;
        final String invalidResponse = ui.t("The server returned an invalid response");
        final NativeVoiceRecorder.RecordedVoice recorded = voice.recorded;
        final JSONArray waveform = NativeVoiceRecorder.waveformArray(recorded.waveform);
        final String voiceID = "pending-voice-" + voice.id;
        JSONObject optimisticVoice = object("id", voiceID, "url", "", "media_type", "audio/wav",
                "size", recorded.wavBytes.length, "duration_ms", recorded.durationMs, "waveform", waveform);
        JSONObject payload = composerOptions(options.backend(), object("message", voice.message, "backend", options.backend(), "model", options.model(),
                "kanban_item_ids", optionalKanbanIDs(voice.kanbanThreads),
                "reasoning_effort", options.effort(), "permission_mode", options.permission(), "client_message_id", voice.id,
                "voice_duration_ms", String.valueOf(recorded.durationMs), "voice_waveform", waveform.toString()));
        if (NativeAgentPresentation.supportsAgentConfig(options.backend()) && configChoices.length() > 0)
            NativeChatState.put(payload, "config_options", NativeChatState.copy(configChoices));
        String server = serverProfiles.selected;
        final JSONObject creation = createChatPayload(pid, options.backend(), origin);
        NativeSubmission<Attachment> submission = !voice.queued
                ? new NativeSubmission<>(session, destination, voice.targetChatID, voice.message, voice.files, voice.kanbanThreads, voice.contextThreads) : null;
        Delivery delivery = !voice.queued ? null : new Delivery(voice.id, server, owner, voice.targetChatID, voice.queuedTurnID,
                voice.message, voice.files, false, optimisticVoice, recorded.localFile);
        if (delivery != null) delivery.kanbanThreads = voice.kanbanThreads;
        VoiceSend sending = new VoiceSend(voice, origin, pid, server, owner, destination, submission, delivery, chat, configChoices, configScope, retry);
        voiceSend = sending;
        origin.failedVoices.remove(voice);
        if (recorded.localFile != null) localVoiceFiles.put(voiceID, recorded.localFile);
        goalNotice = goalError = "";
        if (delivery != null) {
            NativeChatState.put(payload, "delivery", "queue");
            localDeliveries.add(delivery);
            beginDelivery(true);
        } else {
            pendingSend = optimisticSend = submission;
            pendingDraftProject = pid; pendingDraftRemoved = false;
            JSONArray attached = new JSONArray();
            for (Attachment file : voice.files) attached.put(object("id", file.id, "name", file.name, "media_type",
                    file.file.mediaType, "size", file.data.length, "excerpt", file.excerpt));
            JSONObject turn = object("id", submission.turnID, "user_id", owner, "backend", options.backend(),
                    "requested_model", options.model(), "reasoning_effort", options.effort(), "permission_mode", options.permission(),
                    "attachments", attached, "started_at", System.currentTimeMillis(), "status", "running");
            chat = NativeChatState.optimistic(chat, pid, turn, NativeChatState.input(voice.message, attached, optimisticVoice));
            if (sending.previousChat == null) NativeChatState.put(chat, "can_control", true);
            busy = true;
            if (modelPopover != null) modelPopover.dismiss();
            if (permissionMenu != null) permissionMenu.popover.dismiss();
            if (agentConfigPermissionPopover != null) agentConfigPermissionPopover.dismiss();
            closeImagePreview();
        }
        java.util.function.Consumer<String> upload = target -> io.execute(() -> {
            try {
                if (token != generation || session != authEpoch || destroyed) return;
                if (sending.destinationRemoved) {
                    postVoiceResult(sending, token, session, () -> { finishVoiceSend(sending); updateComposer(); });
                    return;
                }
                JSONArray files = new JSONArray();
                for (Attachment file : voice.files) files.put(object("name", file.name, "data",
                        android.util.Base64.encodeToString(file.data, android.util.Base64.NO_WRAP)));
                JSONObject audio = object("name", "voice.wav", "data",
                        android.util.Base64.encodeToString(recorded.wavBytes, android.util.Base64.NO_WRAP));
                JSONObject result = (JSONObject) decodeResponse(captured.upload(target,
                        object("fields", multipartFields(payload), "files", files, "voice", audio).toString(), auth, loc));
                if (result.optString("id").isEmpty()) throw new IOException(invalidResponse);
                postVoiceResult(sending, token, session, () -> completeVoiceSend(sending, result));
            } catch (Exception error) {
                postVoiceResult(sending, token, session, () -> failVoiceSend(sending, error));
            }
        });
        if (!voice.targetChatID.isEmpty() && !chatID.isEmpty()) upload.accept(voice.targetChatID);
        else if (voice.createdChat != null) {
            postVoiceResult(sending, token, session, () -> {
                adoptVoiceChat(sending, voice.createdChat, options);
                upload.accept(voice.createdChat.optString("id"));
            });
        } else io.execute(() -> {
            try {
                if (token != generation || session != authEpoch || destroyed) return;
                if (sending.destinationRemoved) {
                    postVoiceResult(sending, token, session, () -> { finishVoiceSend(sending); updateComposer(); });
                    return;
                }
                JSONObject created = (JSONObject) request(captured, "/chats", creation, auth, loc);
                String target = created.optString("id");
                if (target.isEmpty()) throw new IOException(invalidResponse);
                postVoiceResult(sending, token, session, () -> {
                    // The main thread saves this target before an upload can become uncertain.
                    adoptVoiceChat(sending, created, options);
                    upload.accept(target);
                });
            } catch (Exception error) {
                postVoiceResult(sending, token, session, () -> failVoiceSend(sending, error));
            }
        });
        return true;
    }

    private boolean ownsVoiceDraft(VoiceSend sending) {
        return user != null && sending.owner.equals(user.optString("id")) && sending.server.equals(serverProfiles.selected)
                && !sending.destinationRemoved && drafts.get(sending.destination) == sending.draft;
    }

    private boolean currentVoiceDraft(VoiceSend sending) {
        return ownsVoiceDraft(sending) && sending.destination.equals(selectionKey());
    }

    private void postVoiceResult(VoiceSend sending, int token, int session, Runnable callback) {
        // An account change or Activity destruction may drop callbacks. Those paths release the
        // active send themselves; don't rely on a worker finally block to decide WAV ownership.
        main.post(() -> {
            if (voiceSend != sending) return;
            if (destroyed || token != generation || session != authEpoch) {
                finishVoiceSend(sending); sending.voice.recorded.deleteLocalFile();
                return;
            }
            callback.run();
        });
    }

    private void adoptVoiceChat(VoiceSend sending, JSONObject created, VoiceOptions options) {
        if (!ownsVoiceDraft(sending)) return;
        sending.voice.createdChat = created;
        String id = created.optString("id");
        sending.voice.targetChatID = id;
        chats = containsChat(chats, id) ? NativeChatState.reconcileList(chats, created) : chats.put(created);
        // A background creation keeps the recording in the original new-chat draft. A retry
        // targets the same server chat with the same options, even if this draft's choices changed.
        if (!currentVoiceDraft(sending)) return;
        captureDraft();
        drafts.remove(sending.destination);
        if (remoteAgents != null) remoteAgents.adoptChat(id);
        Draft replaced = drafts.put(id, sending.draft);
        if (replaced != null && replaced != sending.draft) {
            // A stream may have briefly exposed the new chat before creation was acknowledged.
            sending.draft.failedVoices.addAll(replaced.failedVoices);
            replaced.failedVoices.clear();
        }
        sending.destination = chatID = id;
        sending.submission.adopt(id);
        backend = options.backend(); model = options.model(); effort = options.effort(); permission = options.permission();
        ++selectionEpoch;
        chat = NativeChatState.adoptCreated(chat, created);
        NativeChatState.put(chat, "can_control", created.optBoolean("can_control", true));
        if (sending.configChoices.length() > 0)
            sending.draft.agentConfig.adopt(sending.configScope, agentConfig.draftScope(), sending.configChoices);
        sending.voice.configScope = new NativeAgentConfigController.DraftScope(agentConfigReadScope().context(), sending.configScope.catalogScope());
        sending.voice.configEdits = sending.draft.agentConfig.edits(sending.voice.configScope);
        renderChat(); startChat();
    }

    private void finishVoiceSend(VoiceSend sending) {
        voiceSend = null;
        localVoiceFiles.remove(sending.optimisticID());
        if (sending.delivery != null) {
            delivering = false;
            localDeliveries.remove(sending.delivery);
        } else {
            if (pendingSend == sending.submission) { pendingSend = null; busy = false; }
            stoppingTurns.remove(sending.submission.turnID);
        }
    }

    private static boolean hasVoiceReceipt(JSONObject value, String id) {
        JSONArray queue = array(value, "queued_messages");
        for (int i = 0; i < queue.length(); i++) if (id.equals(at(queue, i).optString("client_message_id"))) return true;
        JSONArray parts = array(value == null ? null : value.optJSONObject("transcript"), "parts");
        for (int i = 0; i < parts.length(); i++) if (id.equals(at(parts, i).optString("client_message_id"))) return true;
        return false;
    }

    private void completeVoiceSend(VoiceSend sending, JSONObject result) {
        finishVoiceSend(sending);
        sending.voice.recorded.deleteLocalFile();
        if (currentVoiceDraft(sending)) {
            String resultID = result.optString("id");
            if (!chatID.equals(resultID)) {
                if (remoteAgents != null) remoteAgents.adoptChat(resultID);
                resetVoicePlayer(); stopChat(); stopHistory();
                chatID = resultID; ++selectionEpoch;
                // Switching agent can fork the conversation. Leave any newer composer draft
                // with its original chat; only the accepted voice submission moves to the fork.
                composer.setText(draft().text); renderFiles();
            }
            reconcileLocalChat(result);
            if (!sending.retry && sending.delivery == null && sending.configChoices.length() > 0) {
                agentConfig.clearSubmitted(sending.draft.agentConfig, sending.configScope, sending.configChoices);
                NativeAgentConfigController.DraftScope nextScope = agentConfig.draftScope();
                if (!sending.configScope.equals(nextScope))
                    agentConfig.clearSubmitted(sending.draft.agentConfig, nextScope, sending.configChoices);
            }
            renderChat();
            startChat();
        } else {
            if (!sending.retry && sending.delivery == null && ownsVoiceDraft(sending) && sending.configChoices.length() > 0)
                agentConfig.clearSubmitted(sending.draft.agentConfig, sending.configScope, sending.configChoices);
            updateComposer();
        }
        if (sending.submission != null) {
            if (sending.submission.stopRequested) stopAccepted(result, sending.submission.turnID);
            refreshWorkspace();
        }
    }

    private void removeOptimisticVoice(VoiceSend sending) {
        if (currentVoiceDraft(sending) && sending.submission != null) {
            JSONObject active = NativeChatState.runningTurn(chat);
            if (active != null && sending.submission.turnID.equals(active.optString("id"))) {
                chat = sending.voice.createdChat != null ? sending.voice.createdChat : sending.previousChat;
            }
        }
        if (optimisticSend == sending.submission) optimisticSend = null;
    }

    private void retainVoiceFailure(VoiceSend sending, boolean uncertain) {
        boolean current = currentVoiceDraft(sending);
        if (!ownsVoiceDraft(sending) || (current && hasVoiceReceipt(chat, sending.voice.id))) {
            sending.voice.recorded.deleteLocalFile();
            return;
        }
        removeOptimisticVoice(sending);
        sending.voice.uncertain = uncertain;
        sending.draft.failedVoices.add(sending.voice);
        touchDraft(sending.draft);
    }

    private void failVoiceSend(VoiceSend sending, Exception error) {
        finishVoiceSend(sending);
        if (error instanceof ApiFailure && ((ApiFailure) error).status == 401) {
            sending.voice.recorded.deleteLocalFile(); expire(); return;
        }
        boolean current = currentVoiceDraft(sending);
        retainVoiceFailure(sending, !(error instanceof ApiFailure));
        if (current) {
            if (sending.draft.failedVoices.contains(sending.voice)) goalError = error.getMessage() == null ? error.toString() : error.getMessage();
            renderChat();
        } else updateComposer();
    }

    private void interruptVoiceSend() {
        cancelVoiceConfigRead();
        resetVoiceInput();
        closeVoiceQueueEditor();
        resetVoicePlayer();
        if (voiceSend == null) return;
        VoiceSend sending = voiceSend;
        finishVoiceSend(sending);
        retainVoiceFailure(sending, true);
    }

    private void discardVoiceSends() {
        cancelVoiceConfigRead();
        if (voiceSend != null) {
            VoiceSend sending = voiceSend;
            finishVoiceSend(sending);
            sending.voice.recorded.deleteLocalFile();
        }
        for (Draft value : drafts.values()) value.clearVoices();
        displayedFailedVoices = java.util.Collections.emptyList();
        if (failedSendRows != null) failedSendRows.removeAllViews();
        localVoiceFiles.clear();
    }

    private void queueAction(String id, String action) {
        queueAction(id, action, "");
    }

    private void queueAction(String id, String action, String before) {
        if (!writable() || delivering() || chat == null || chatID.isEmpty()) return;
        Delivery local = localDelivery(id);
        if (local != null) {
            if (action.equals("delete") && local.status.equals("failed")) { localDeliveries.remove(local); renderChat(); }
            return;
        }
        if (action.equals("steer") && NativeChatState.runningTurn(chat) != null) {
            if (!NativeAgentPresentation.control(chat, "steering")) return;
            JSONObject queued = queuedMessage(id);
            // 防止旧按钮或快捷键绕过非 steer slash 的队列展示保护。
            if (queued != null && !NativeSlashCommand.supportsSteer(queued.optString("message"))) return;
        }
        final String target = chatID;
        final int selected = selectionEpoch;
        beginDelivery(false); goalError = ""; updateComposer();
        api("/chats/" + Uri.encode(target) + "/queue", object("id", id, "action", action, "before_id", before), value -> {
            delivering = false;
            if (selected == selectionEpoch && target.equals(chatID)) { reconcileLocalChat((JSONObject) value); renderChat(); }
            updateComposer();
        }, failure -> {
            delivering = false;
            if (selected == selectionEpoch && target.equals(chatID)) goalError = failure.getMessage() == null ? failure.toString() : failure.getMessage();
            updateComposer();
        });
    }

    private void editQueuedMessage(String id) {
        if (!writable() || delivering() || chat == null || chatID.isEmpty()) return;
        Delivery local = localDelivery(id);
        if (local != null) { if (local.status.equals("failed")) editDelivery(local); return; }
        JSONObject queued = queuedMessage(id);
        if (queued == null) return;
        if (queued.optJSONObject("voice") != null) { editQueuedVoice(queued); return; }
        captureDraft();
        final String target = chatID, path = "/chats/" + Uri.encode(chatID) + "/queue";
        final int selected = selectionEpoch;
        beginDelivery(false); editingQueue = true; goalError = ""; updateComposer();
        java.util.function.Consumer<Exception> failed = failure -> {
            delivering = false; editingQueue = false;
            if (target.equals(chatID) && selected == selectionEpoch) goalError = failure.getMessage();
            updateComposer();
        };
        api(path, object("id", id, "action", "draft"), value -> {
            if (!target.equals(chatID) || selected != selectionEpoch) { delivering = false; updateComposer(); return; }
            final Draft restored = new Draft();
            try {
                JSONObject data = (JSONObject) value;
                restored.text = data.optString("message");
                JSONArray selectedThreads = array(data, "kanban_items");
                for (int i = 0; i < selectedThreads.length(); i++) restored.kanbanThreads.add(selectedThreads.getJSONObject(i));
                JSONArray files = array(data, "files");
                for (int i = 0; i < files.length(); i++) {
                    JSONObject file = files.getJSONObject(i);
                    restored.files.add(new Attachment(file.getString("name"), file.getString("media_type"),
                            android.util.Base64.decode(file.getString("data"), android.util.Base64.DEFAULT)));
                }
                int bytes = 0;
                for (Attachment file : draft().files) bytes += file.data.length;
                for (Attachment file : restored.files) bytes += file.data.length;
                if (draft().files.size() + restored.files.size() > 6 || bytes > 16 * 1024 * 1024)
                    throw new IOException(ui.t("Attach at most 6 files, up to 16 MB total"));
            } catch (Exception error) { failed.accept(error); return; }
            api(path, object("id", id, "action", "edit"), next -> {
                delivering = false; editingQueue = false;
                editedQueueDrafts.put(target, restored);
                if (target.equals(chatID)) {
                    reconcileLocalChat((JSONObject) next); renderChat();
                }
                updateComposer();
            }, failed);
        }, failed);
    }

    private JSONObject queuedMessage(String id) {
        JSONArray messages = array(chat, "queued_messages");
        for (int i = 0; i < messages.length(); i++) {
            JSONObject message = at(messages, i);
            if (id.equals(message.optString("id"))) return message;
        }
        return null;
    }

    private void closeVoiceQueueEditor() {
        if (voiceQueueEditor != null) {
            voiceQueueEditor.dismiss(); voiceQueueEditor = null;
        }
    }

    private void editQueuedVoice(JSONObject queued) {
        closeVoiceQueueEditor();
        final String target = chatID, id = queued.optString("id"), path = "/chats/" + Uri.encode(target) + "/queue";
        final NativeGoalRequest origin = new NativeGoalRequest(authEpoch, selectionEpoch, selectionKey(), "");
        NativeQueuedVoiceEditor dialog = new NativeQueuedVoiceEditor(ui, chat.optString("project_id"), queued,
                this::readProjectFile, (message, itemIDs) -> saveQueuedVoice(origin, target, path, id, message, itemIDs));
        voiceQueueEditor = dialog;
        dialog.setOnDismissListener(view -> { if (voiceQueueEditor == dialog) voiceQueueEditor = null; });
        dialog.show();
        final String original = queued.optString("message");
        api(path, object("id", id, "action", "voice_draft"), value -> {
            if (voiceQueueEditor == dialog && origin.current(authEpoch, selectionEpoch, selectionKey()))
                dialog.draft((JSONObject) value, original);
        }, error -> {
            if (voiceQueueEditor == dialog && origin.current(authEpoch, selectionEpoch, selectionKey()))
                dialog.draftFailed(error.getMessage() == null ? error.toString() : error.getMessage());
        });
    }

    private void saveQueuedVoice(NativeGoalRequest origin, String target, String path, String id, String message, JSONArray itemIDs) {
        if (!(voiceQueueEditor instanceof NativeQueuedVoiceEditor) || !origin.current(authEpoch, selectionEpoch, selectionKey()) || !writable() || delivering()) return;
        NativeQueuedVoiceEditor dialog = (NativeQueuedVoiceEditor) voiceQueueEditor;
        JSONObject latest = queuedMessage(id);
        if (latest == null || latest.optJSONObject("voice") == null) {
            dialog.fail(ui.t("This message is no longer queued"));
            return;
        }
        dialog.saving(true);
        beginDelivery(false); goalError = ""; updateComposer();
        api(path, object("id", id, "action", "edit_voice", "message", message, "kanban_item_ids", itemIDs), value -> {
            delivering = false;
            if (voiceQueueEditor == dialog) closeVoiceQueueEditor();
            if (origin.current(authEpoch, selectionEpoch, selectionKey())) {
                reconcileLocalChat((JSONObject) value); renderChat();
            }
            updateComposer();
        }, error -> {
            delivering = false;
            if (voiceQueueEditor == dialog && origin.current(authEpoch, selectionEpoch, selectionKey())) {
                dialog.saving(false);
                dialog.fail(error.getMessage() == null ? error.toString() : error.getMessage());
            }
            updateComposer();
        });
    }

    private void sendOrStop() {
        if (compactBlocked()) {
            JSONObject operation = NativeChatState.commandOperation(chat);
            if (operation != null) stopCommandOperation(operation);
            return;
        }
        if (dshPreparationPending() || acpPreparationPending()) return;
        JSONObject activeTurn = NativeChatState.runningTurn(chat);
        if (!writable()) {
            if (activeTurn != null) stopResponse(activeTurn);
            return;
        }
        if (voiceClip != null) {
            if (activeTurn == null && (agentConfig.pending() || agentConfig.stale() || agentConfig.invalidDraft())) {
                goalError = ui.t(agentConfig.pending() ? "Loading agent settings…" : "Agent settings changed. Choose settings again or use Agent default.");
                updateComposer();
                return;
            }
            if (voiceInputCurrent() && canSendVoice()) sendVoice(takeVoiceClip());
            return;
        }
        if (voiceMode) {
            if (voiceRecording) finishVoiceRecording();
            else startVoiceRecording();
            return;
        }
        if (voiceSend != null) {
            JSONObject running = NativeChatState.runningTurn(chat);
            if (running != null && NativeGoalCommand.trim(composer.getText().toString()).isEmpty() && draft().files.isEmpty())
                stopResponse(running);
            return;
        }
        if (remoteAgents != null && remoteAgents.menuSubmission()) return;
        if ((remoteAgents == null || !remoteAgents.targeted()) && !draft().files.isEmpty()
                && !selectedAgentControl("media")) {
            goalError = ui.t("This Agent does not support attachments."); updateComposer(); return;
        }
        if (remoteAgents != null && remoteAgents.targeted()) {
            captureDraft();
            final Draft submitted = draft(); final String message = submitted.text;
            if (NativeGoalCommand.trim(message).isEmpty()) return;
            goalNotice = goalError = "";
            remoteAgents.send(message, !submitted.files.isEmpty(), accepted -> {
                if (accepted && composer != null && composer.getText().toString().equals(message)) {
                    submitted.text = ""; composer.setText("");
                }
            });
            return;
        }
        if (handleLibraryMcpCommand()) return;
        if (activeTurn != null) {
            if (!NativeGoalCommand.trim(composer.getText().toString()).isEmpty() || !draft().files.isEmpty()) deliver(false);
            else stopResponse(activeTurn);
            return;
        }
        if (busy || chat != null && chat.optString("status").equals("running")) return;
        if (!selectedAgentAvailable() || !guardModelBackend(backend)) return;
        captureDraft();
        final Draft submitted = draft();
        if (NativeGoalCommand.trim(submitted.text).isEmpty() && submitted.files.isEmpty()) return;
        if (agentConfig.pending() || agentConfig.stale() || agentConfig.invalidDraft()) { goalError = ui.t(agentConfig.pending() ? "Loading agent settings…" : "Agent settings changed. Choose settings again or use Agent default."); updateComposer(); return; }
        if (!permissionReady()) {
            toast(new IOException(tr("Check project permissions before sending.", "请先检查项目权限。")));
            loadPermissions();
            return;
        }
        NativeGoalCommand command = "deepseek-harness".equals(backend) || NativeAgentPresentation.isACP(backend) ? null : NativeGoalCommand.parse(submitted.text);
        NativeSlashCommand.Input slash = NativeSlashCommand.parse(submitted.text);
        if (slash == null && !NativeSlashCommand.supportsSteer(submitted.text)) {
            goalError = ui.t("No matching agent commands"); updateComposer(); return;
        }
        if (slash != null && slash.name.equalsIgnoreCase("wiki") && slash.arguments.isEmpty()) {
            composer.setText(NativeSlashCommand.prefix("wiki")); updateComposer(); return;
        }
        String wikiError = NativeWikiCommands.error(submitted.text);
        if (!wikiError.isEmpty()) { goalError = ui.t(wikiError); updateComposer(); return; }
        NativeSlashCommand definition = slash == null ? null : NativeSlashCommand.find(NativeSlashCommand.catalog(agentCommands(), "deepseek-harness".equals(backend)), slash.name);
        if (slash != null && definition == null) {
            String unavailable = commandCatalogMessage();
            goalError = unavailable.isEmpty() ? ui.t("No matching agent commands") : unavailable; updateComposer(); return;
        }
        boolean dshPlanControl = "deepseek-harness".equals(backend) && definition != null
                && definition.isNativeControl() && !definition.operation() && "plan".equals(definition.argumentPolicy);
        if (slash != null && !submitted.files.isEmpty() && !dshPlanControl) {
            goalError = ui.t("Agent commands do not accept attachments"); updateComposer(); return;
        }
        if (command != null) {
            String issue = command.validationError(!submitted.files.isEmpty());
            if (!issue.isEmpty()) { goalError = ui.t(issue); updateComposer(); return; }
            if (!command.action.equals("set")) { runGoalControl(command.action, submitted); return; }
        }
        if ("deepseek-harness".equals(backend) && definition != null && definition.kind.equals("control")) {
            boolean hasAttachments = !submitted.files.isEmpty();
            String issue = definition.validateNativeControl(submitted.text, slash, hasAttachments);
            if (!issue.isEmpty()) {
                goalError = ui.t(issue); updateComposer(); return;
            }
            if (!definition.runsAsMessage(submitted.text, slash, hasAttachments)) {
                runAgentControl(submitted.text, submitted); return;
            }
        }
        if (definition != null && definition.kind.equals("client")) {
            runSessionCommand(definition.name, slash.arguments, submitted); return;
        }
        if (!"deepseek-harness".equals(backend) && definition != null && definition.kind.equals("control") && command == null && !(definition.name.equals("plan") && !slash.arguments.isEmpty())) {
            runAgentControl("/" + definition.name + (slash.arguments.isEmpty() ? "" : " " + slash.arguments), submitted); return;
        }
        goalNotice = goalError = "";
        final String pid = projectID,
                initialID = chatID,
                auth = csrf,
                loc = locale();
        final Client captured = client;
        final int token = generation, session = authEpoch;
        final NativeSubmission<Attachment> sending = new NativeSubmission<>(session, selectionKey(), initialID, submitted.text, submitted.files, selectedDraftThreads(submitted),submitted.contextThreads);
        JSONObject payload =
                composerOptions(backend, object(
                        "message",
                        sending.message,
                        "kanban_item_ids",
                        optionalKanbanIDs(sending.kanbanThreads),
                        "backend",
                        backend,
                        "model",
                        model,
                        "reasoning_effort",
                        effort,
                        "permission_mode",
                        permission));
        JSONObject configChoices = NativeChatState.copy(agentConfig.choices());
        if (NativeAgentPresentation.supportsAgentConfig(backend) && configChoices.length() > 0)
            NativeChatState.put(payload, "config_options", NativeChatState.copy(configChoices));
        final NativeAgentConfigController.DraftScope configScope = agentConfig.draftScope();
        final List<Attachment> files = sending.files;
        final String agent = backend;
        final JSONObject creation = createChatPayload(pid, agent, submitted);
        pendingSend = optimisticSend = sending;
        pendingDraftProject = pid; pendingDraftRemoved = false;
        JSONArray attached = new JSONArray();
        for (Attachment file : files) {
            attached.put(object("id", file.id, "name", file.name, "media_type", file.file.mediaType, "size", file.data.length, "excerpt", file.excerpt));
        }
        JSONObject turn = object("id", sending.turnID, "user_id", user == null ? "" : user.optString("id"), "backend", agent,
                "requested_model", model, "reasoning_effort", effort, "permission_mode", permission,
                "attachments", attached, "started_at", System.currentTimeMillis(), "status", "running");
        JSONObject optimistic = NativeChatState.optimistic(chat, pid, turn, NativeChatState.input(sending.message, attached));
        if (chat == null) NativeChatState.put(optimistic, "can_control", true);
        chat = optimistic;
        busy = true;
        submitted.text = ""; submitted.files.clear(); submitted.contextThreads.clear(); composer.setText("");
        if (modelPopover != null) modelPopover.dismiss();
        if (permissionMenu != null) permissionMenu.popover.dismiss();
        if (agentConfigPermissionPopover != null) agentConfigPermissionPopover.dismiss();
        closeImagePreview(); renderFiles(); renderChat();
        io.execute(
                () -> {
                    String id = initialID;
                    try {
                        if (token != generation || session != authEpoch || destroyed) return;
                        if (id.isEmpty()) {
                            final JSONObject created = (JSONObject) request(captured, "/chats", creation, auth, loc);
                            id = created.optString("id");
                            if (id.isEmpty()) throw new IOException(tr("The server returned an invalid response", "服务器返回了无效响应"));
                            post(token, () -> {
                                if (session != authEpoch || pendingSend != sending) return;
                                if (pendingDraftRemoved) return;
                                boolean current = sending.current(authEpoch, selectionKey());
                                String createdID = created.optString("id");
                                chats = containsChat(chats, createdID) ? NativeChatState.reconcileList(chats, created) : chats.put(created);
                                if (current) {
                                    captureDraft();
                                    Draft currentDraft = draft();
                                    drafts.remove(sending.key);
                                    if (remoteAgents != null) remoteAgents.adoptChat(created.optString("id"));
                                    chatID = created.optString("id"); drafts.put(chatID, currentDraft);
                                    sending.adopt(chatID);
                                    ++selectionEpoch;
                                    chat = NativeChatState.adoptCreated(chat, created);
                                    NativeChatState.put(chat, "can_control", created.optBoolean("can_control", true));
                                    if (configChoices.length() > 0) currentDraft.agentConfig.adopt(configScope, agentConfig.draftScope(), configChoices);
                                    renderChat(); startChat();
                                }
                            });
                        }
                        if (token != generation || session != authEpoch || destroyed) return;
                        Object value;
                        if (files.isEmpty())
                            value =
                                    request(
                                            captured,
                                            "/chats/" + id + "/messages",
                                            payload,
                                            auth,
                                            loc);
                        else {
                            JSONArray upload = new JSONArray();
                            for (Attachment file : files)
                                upload.put(
                                        object(
                                                "name",
                                                file.name,
                                                "data",
                                                android.util.Base64.encodeToString(
                                                        file.data, android.util.Base64.NO_WRAP)));
                            value =
                                    decodeResponse(
                                            captured.upload(
                                                    id,
                                                    object("fields", multipartFields(payload), "files", upload)
                                                            .toString(),
                                                    auth,
                                                    loc));
                        }
                        final JSONObject result = (JSONObject) value;
                        if (result.optString("id").isEmpty()) throw new IOException(tr("The server returned an invalid response", "服务器返回了无效响应"));
                        post(
                                token,
                                () -> {
                                    if (session != authEpoch || pendingSend != sending) return;
                                    busy = false;
                                    boolean current = !pendingDraftRemoved && sending.current(authEpoch, selectionKey());
                                    if (current) {
                                        captureDraft();
                                        Draft currentDraft = draft();
                                        if (!chatID.equals(result.optString("id"))) {
                                            if (remoteAgents != null) remoteAgents.adoptChat(result.optString("id"));
                                            drafts.remove(sending.key);
                                            chatID = result.optString("id");
                                            sending.adopt(chatID); ++selectionEpoch;
                                        }
                                        reconcileLocalChat(result);
                                        agentConfig.clearSubmitted(currentDraft.agentConfig, configScope, configChoices);
                                        NativeAgentConfigController.DraftScope nextScope = agentConfig.draftScope();
                                        if (!configScope.equals(nextScope)) agentConfig.clearSubmitted(currentDraft.agentConfig, nextScope, configChoices);
                                        drafts.put(chatID, currentDraft);
                                    }
                                    pendingSend = null;
                                    if (sending.stopRequested) stopAccepted(result, sending.turnID);
                                    if (current) { renderFiles(); renderChat(); startChat(); }
                                    else updateComposer();
                                    refreshWorkspace();
                                });
                    } catch (Exception e) {
                        final String createdID = id;
                        post(
                                token,
                                () -> {
                                    if (session != authEpoch || pendingSend != sending) return;
                                    busy = false;
                                    pendingSend = null; stoppingTurns.remove(sending.turnID);
                                    if (e instanceof ApiFailure && ((ApiFailure) e).status == 401) {
                                        expire();
                                        return;
                                    }
                                    if (!pendingDraftRemoved) {
                                        boolean current = sending.current(authEpoch, selectionKey());
                                        if (current) captureDraft();
                                        Draft restored = composerDraft(sending.key, pid);
                                        boolean occupied = restored.occupied();
                                        if (occupied) restored.failed.add(sending);
                                        else { restored.text = sending.message; restored.files.addAll(files); restored.kanbanThreads.addAll(sending.kanbanThreads); restored.contextThreads.addAll(sending.contextThreads); }
                                        touchDraft(restored);
                                        if (current) {
                                            if (!occupied && composer != null) composer.setText(restored.text);
                                            if (!occupied) goalError = e.getMessage() == null ? e.toString() : e.getMessage();
                                            if (createdID.isEmpty() || !createdID.equals(chatID)) chat = null;
                                            else {
                                                // Keep any live SSE state until the authoritative recovery read finishes.
                                                final int selected = selectionEpoch;
                                                api("/chats/" + Uri.encode(createdID), null, value -> {
                                                    if (selected != selectionEpoch || !createdID.equals(chatID)) return;
                                                    chat = (JSONObject) value; renderChat();
                                                }, ignored -> {});
                                            }
                                            renderFiles(); renderChat();
                                        }
                                    }
                                    updateComposer();
                                });
                    }
                });
    }

    private NativeSubmission<Attachment> activeSubmission(JSONObject turn) {
        return pendingSend != null && (pendingSend.turnID.equals(turn.optString("id")) || pendingSend.chatID.equals(chatID)) ? pendingSend : null;
    }

    private void stopCommandOperation(JSONObject operation) {
        if (!stoppable() || !NativeChatState.validCommandOperation(operation) || "cancelling".equals(operation.optString("status"))) return;
        final String id = operation.optString("id"), target = chatID;
        if (!stoppingCommandOperations.add(id)) return;
        goalError = ""; updateComposer();
        api("/chats/" + Uri.encode(target) + "/stop", object("operation_id", id), value -> {
            stoppingCommandOperations.remove(id);
            if (value instanceof JSONObject snapshot && NativeChatState.isChatSnapshot(snapshot)) {
                chats = NativeChatState.reconcileList(chats, snapshot);
                if (target.equals(chatID)) reconcileChatUpdate("snapshot", snapshot, false);
            }
            updateComposer();
        }, failure -> {
            stoppingCommandOperations.remove(id);
            if (target.equals(chatID)) commandFailed(failure); else updateComposer();
        });
    }

    private void stopResponse(JSONObject turn) {
        if (!stoppable()) return;
        String id = turn.optString("id");
        if (stoppingTurns.contains(id)) return;
        NativeSubmission<Attachment> pending = activeSubmission(turn);
        goalError = "";
        if (pending != null) {
            if (!pending.requestStop()) return;
            stoppingTurns.add(id); stoppingTurns.add(pending.turnID); updateComposer();
        } else stopAccepted(chat, id);
    }

    private void stopAccepted(JSONObject accepted, String pendingID) {
        JSONObject turn = NativeChatState.runningTurn(accepted);
        if (turn == null || turn.optString("id").startsWith("pending-")) { stoppingTurns.remove(pendingID); updateComposer(); return; }
        String turnID = turn.optString("id"), target = accepted.optString("id");
        stoppingTurns.add(pendingID); stoppingTurns.add(turnID); updateComposer();
        api("/chats/" + Uri.encode(target) + "/stop", object("turn_id", turnID), value -> {
            stoppingTurns.remove(pendingID); stoppingTurns.remove(turnID);
            chats = NativeChatState.reconcileList(chats, (JSONObject) value);
            if (target.equals(chatID)) { reconcileLocalChat((JSONObject) value); renderChat(); }
            updateComposer();
        }, failure -> {
            stoppingTurns.remove(pendingID); stoppingTurns.remove(turnID);
            if (target.equals(chatID)) goalError = failure.getMessage() == null ? failure.toString() : failure.getMessage();
            updateComposer();
        });
    }

    private void clearCommandDraft(Draft submitted, NativeGoalRequest request) {
        if (request.clears(submitted.text)) submitted.text = "";
        if (composer != null && request.clears(composer.getText().toString())) composer.setText("");
    }

    private void commandFailed(Exception failure) {
        goalError = failure.getMessage() == null ? failure.toString() : failure.getMessage(); updateComposer();
    }

    private void runAgentControl(String command, Draft submitted) {
        if (compactBlocked()) return;
        if (chat != null && !backend.equals(chat.optString("backend"))) {
            goalError = ui.t("Select this chat's current agent to run session commands"); updateComposer(); return;
        }
        if ("deepseek-harness".equals(backend)) {
            if (chat != null && !NativeChatOperations.idle(chat)) {
                goalError = ui.t("Wait for the running response before using agent commands"); updateComposer(); return;
            }
            JSONObject history = chat == null ? null : chat.optJSONObject("native_history");
            if (!agentCapability(backend, "commands") || !canReadDSHCommands() || history == null || history.optString("source_id").isEmpty()) {
                goalError = ui.t("Prepare this chat's Agent before using native commands."); updateComposer(); return;
            }
        }
        NativeGoalRequest origin = new NativeGoalRequest(authEpoch, selectionEpoch, selectionKey(), submitted.text);
        NativeSlashCommand.Input controlInput = NativeSlashCommand.parse(command);
        NativeSlashCommand control = controlInput == null ? null : NativeSlashCommand.find(
                NativeSlashCommand.catalog(agentCommands(), "deepseek-harness".equals(backend)), controlInput.name);
        if ("deepseek-harness".equals(backend) && control != null) {
            String issue = control.validateNativeControl(command, controlInput);
            if (!issue.isEmpty()) { goalError = ui.t(issue); updateComposer(); return; }
        }
        JSONObject options = control != null && control.operation() ? object("command", command, "execution_mode", "operation")
                : composerOptions(backend, object("command", command, "model", model, "reasoning_effort", effort, "permission_mode", permission));
        goalNotice = goalError = ""; busy = true; updateComposer();
        if (!chatID.isEmpty()) { sendAgentControl(options, submitted, origin); return; }
        final String pid = projectID, draftKey = selectionKey(), message = submitted.text;
        api("/chats", createChatPayload(pid, backend, submitted), value -> {
            if (!origin.current(authEpoch, selectionEpoch, selectionKey())) { busy = false; updateComposer(); return; }
            JSONObject created = (JSONObject) value;
            if (created.optString("id").isEmpty()) {
                busy = false; commandFailed(new IOException(ui.t("The server returned an invalid response"))); return;
            }
            captureDraft();
            if (remoteAgents != null) remoteAgents.adoptChat(created.optString("id"));
            chatID = created.optString("id"); chat = created;
            drafts.remove(draftKey); drafts.put(chatID, submitted); ++selectionEpoch;
            chats = NativeChatState.reconcileList(chats, created);
            NativeGoalRequest adopted = new NativeGoalRequest(authEpoch, selectionEpoch, selectionKey(), message);
            renderChat(); startChat(); sendAgentControl(options, submitted, adopted);
        }, failure -> {
            busy = false;
            if (origin.current(authEpoch, selectionEpoch, selectionKey())) commandFailed(failure); else updateComposer();
        });
    }

    private void sendAgentControl(JSONObject options, Draft submitted, NativeGoalRequest origin) {
        if ("operation".equals(options.optString("execution_mode"))) { sendCommandOperation(options, submitted, origin); return; }
        final String commandBackend = backend, targetID = chatID;
        api("/chats/" + Uri.encode(targetID) + "/commands", options, value -> {
            busy = false;
            if (!commandBackend.equals(backend) || !targetID.equals(chatID)
                    || !origin.current(authEpoch, selectionEpoch, selectionKey())) { updateComposer(); return; }
            JSONObject result = (JSONObject) value;
            if ("deepseek-harness".equals(backend)) {
                if (!(result.opt("message") instanceof String)) { commandFailed(new IOException(ui.t("The server returned an invalid response"))); return; }
            } else {
                model = result.optString("model"); effort = result.optString("reasoning_effort"); permission = result.optString("permission_mode");
                NativeChatState.put(chat, "model", model); NativeChatState.put(chat, "reasoning_effort", effort); NativeChatState.put(chat, "permission_mode", permission);
            }
            goalNotice = result.optString("message"); clearCommandDraft(submitted, origin);
            renderChat();
            if ("deepseek-harness".equals(commandBackend)) {
                // 命令结果没有聊天版本；只从带 updated_at 围栏的完整快照刷新原生状态。
                api("/chats/" + Uri.encode(targetID), null, fresh -> {
                    if (!commandBackend.equals(backend) || !targetID.equals(chatID)
                            || !origin.current(authEpoch, selectionEpoch, selectionKey())
                            || !(fresh instanceof JSONObject next) || !targetID.equals(next.optString("id"))) return;
                    reconcileChatUpdate("snapshot", next, false);
                }, failure -> { /* 命令已成功，刷新失败不能重发命令或将成功改为失败。 */ });
            }
            loadPermissions();
        }, failure -> {
            busy = false;
            if (commandBackend.equals(backend) && targetID.equals(chatID)
                    && origin.current(authEpoch, selectionEpoch, selectionKey())) commandFailed(failure); else updateComposer();
        });
    }

    private void sendCommandOperation(JSONObject options, Draft submitted, NativeGoalRequest origin) {
        final String scope = compactRequestScope(), target = chatID, commandBackend = backend;
        uncertainCompactRequests.add(scope); pendingCompactRequests.add(scope);
        api("/chats/" + Uri.encode(target) + "/commands", options, value -> {
            pendingCompactRequests.remove(scope); busy = false;
            if (!commandBackend.equals(backend) || !target.equals(chatID) || !origin.current(authEpoch, selectionEpoch, selectionKey())) { updateComposer(); return; }
            JSONObject result = value instanceof JSONObject ? (JSONObject) value : null;
            JSONObject operation = result == null ? null : result.optJSONObject("operation");
            if (result == null || !(result.opt("message") instanceof String) || !NativeChatState.validCommandOperation(operation)
                    || !NativeGoalCommand.trim(options.optString("command")).equals(operation.optString("command"))) {
                commandFailed(new IOException(ui.t("Native command may have started. Reload this chat to check before trying again.")));
                updateChatRefresh(); return;
            }
            uncertainCompactRequests.remove(scope);
            // 同一 UUID 的终态结果优先；无关的新元数据不能证明本次操作已受理。
            chat = NativeChatState.acceptCommandOperation(chat, operation);
            chats = NativeChatState.reconcileList(chats, chat);
            clearCommandDraft(submitted, origin); goalNotice = "";
            renderChat(); startChat(); updateChatRefresh();
        }, failure -> {
            pendingCompactRequests.remove(scope); busy = false;
            if (failure instanceof ApiFailure && ((ApiFailure) failure).status >= 400 && ((ApiFailure) failure).status < 500
                    && ((ApiFailure) failure).status != 408) uncertainCompactRequests.remove(scope);
            if (!commandBackend.equals(backend) || !target.equals(chatID) || !origin.current(authEpoch, selectionEpoch, selectionKey())) { updateComposer(); return; }
            // 没有本次 POST 返回的 UUID，其他客户端的操作或结果均不能证明归属。
            commandFailed(uncertainCompactRequests.contains(scope)
                    ? new IOException(ui.t("Native command may have started. Reload this chat to check before trying again.")) : failure);
            // 恢复只执行读取，绝不重放操作 POST。
            updateChatRefresh();
        });
    }

    private void runSessionCommand(String name, String argument, Draft submitted) {
        NativeGoalRequest origin = new NativeGoalRequest(authEpoch, selectionEpoch, selectionKey(), submitted.text);
        goalNotice = goalError = "";
        if (name.equals("clear") || name.equals("new")) {
            if (!argument.isEmpty()) { goalError = "Usage: /" + name; updateComposer(); return; }
            if (canCreateInProject()) { clearCommandDraft(submitted, origin); newChat(projectID); }
            return;
        }
        if (name.equals("agents") || name.equals("resume")) {
            if (argument.isEmpty()) { clearCommandDraft(submitted, origin); openSidebar(); return; }
            for (int i = 0; i < chats.length(); i++) {
                JSONObject target = at(chats, i);
                if (target.optString("backend").equals(backend) && (argument.equals(target.optString("id")) || argument.equals(target.optString("title")))) {
                    clearCommandDraft(submitted, origin); openChat(target.optString("id")); return;
                }
            }
            goalError = ui.t("Conversation not found"); updateComposer(); return;
        }
        if (chat == null || !backend.equals(chat.optString("backend"))) {
            goalError = ui.t("Select this chat's current agent to run session commands"); updateComposer(); return;
        }
        if (name.equals("rename") && argument.isEmpty()) {
            goalError = ui.t("Enter a conversation name"); updateComposer(); return;
        }
        if (!name.equals("rename") && !argument.isEmpty()) { goalError = "Usage: /" + name; updateComposer(); return; }
        if (!name.equals("rename") && !name.equals("archive") && !name.equals("delete") && !name.equals("fork")) {
            goalError = ui.t("No matching agent commands"); updateComposer(); return;
        }
        if (name.equals("fork") && (!NativeChatOperations.canFork(chat, canCreateInProject()) || !NativeChatOperations.idle(chat))
                || name.equals("archive") && !NativeChatOperations.canArchive(chat, agentByBackend(chat.optString("backend")))) {
            goalError = ui.t("Chat session changed. Try again."); updateComposer(); return;
        }
        String target = chatID;
        JSONObject body = name.equals("rename") ? object("title", argument) : name.equals("fork")
                ? NativeAgentPresentation.supportsAgentConfig(backend) ? NativeChatOperations.chatForkRequest(chat)
                    : composerOptions(backend, object("backend", backend, "model", model, "reasoning_effort", effort)) : object();
        busy = true; updateComposer();
        api("/chats/" + Uri.encode(target) + "/" + name, body, value -> {
            busy = false;
            if (!origin.current(authEpoch, selectionEpoch, selectionKey())) { updateComposer(); return; }
            clearCommandDraft(submitted, origin);
            if (workspaceData != null) workspaceData.navigationChanged();
            if (name.equals("rename")) {
                chat = NativeChatState.metadata(chat, (JSONObject) value);
                for (int i = 0; i < chats.length(); i++) if (target.equals(at(chats, i).optString("id")))
                    chats.put(i, NativeChatState.metadata(at(chats, i), (JSONObject) value));
                heading.setText(chatTitle()); updateComposer();
            } else if (name.equals("fork")) {
                JSONObject fork = (JSONObject) value;
                chats = NativeChatState.prependList(chats, fork); openChat(fork.optString("id"));
            } else acceptNavigation((JSONObject) value, target);
        }, failure -> {
            busy = false;
            if (origin.current(authEpoch, selectionEpoch, selectionKey())) commandFailed(failure); else updateComposer();
        });
    }

    private boolean canForkTurn(JSONObject page, JSONObject turn) {
        return page != null && turn != null && !NativeChatOperations.forkMode(page, turn).isEmpty()
                && !turn.optString("status").equals("running")
                && !page.optBoolean("automation_chat") && NativeChatState.canEdit(page) && canCreateInProject();
    }

    private boolean forkDisabled(JSONObject page) {
        return busy || !connected || delivering() || !chatActionPending.isEmpty()
                || page == null || page.optString("status").equals("running")
                || NativeChatState.hasRunningTurn(page) || !NativeChatOperations.idle(page);
    }

    private void bindFork(NativeMessageFooter footer, JSONObject page, JSONObject turn) {
        String targetChatID = page.optString("id"), targetTurnID = turn.optString("id");
        footer.forkState(forkState);
        footer.forkLabel("session".equals(NativeChatOperations.forkMode(page, turn)) ? "Fork conversation" : "Fork from here");
        footer.fork(canForkTurn(page, turn) ? () -> forkFromTurn(targetChatID, targetTurnID) : null, forkState.disabled());
    }

    private JSONObject findTurn(JSONObject page, String targetTurnID) {
        if (page == null || targetTurnID.isEmpty()) return null;
        JSONArray turns = array(page, "turns");
        for (int i = 0; i < turns.length(); i++) {
            JSONObject item = at(turns, i);
            if (targetTurnID.equals(item.optString("id"))) return item;
        }
        return null;
    }

    private void forkFromTurn(String targetChatID, String targetTurnID) {
        JSONObject currentChat = chat;
        if (currentChat == null || !targetChatID.equals(chatID) || !targetChatID.equals(currentChat.optString("id"))) return;
        JSONObject currentTurn = findTurn(currentChat, targetTurnID);
        if (currentTurn == null || !canForkTurn(currentChat, currentTurn) || forkDisabled(currentChat)) return;
        NativeGoalRequest origin = new NativeGoalRequest(authEpoch, selectionEpoch, selectionKey(), "");
        String target = chatID;
        busy = true; goalNotice = goalError = ""; renderChat();
        api("/chats/" + Uri.encode(target) + "/fork", NativeChatOperations.forkRequest(currentChat, currentTurn), value -> {
            busy = false;
            if (!origin.current(authEpoch, selectionEpoch, selectionKey())) { renderChat(); return; }
            if (workspaceData != null) workspaceData.navigationChanged();
            JSONObject fork = (JSONObject) value;
            chats = NativeChatState.prependList(chats, fork);
            openChat(fork.optString("id"));
        }, failure -> {
            busy = false;
            if (origin.current(authEpoch, selectionEpoch, selectionKey())) commandFailed(failure);
            renderChat();
        });
    }

    private void runGoalControl(String action, Draft submitted) {
        if (chat != null && !backend.equals(chat.optString("backend"))) {
            goalError = ui.t("Select this chat's current agent to view or clear its goal"); updateComposer(); return;
        }
        NativeGoalRequest request = new NativeGoalRequest(authEpoch, selectionEpoch, selectionKey(), submitted.text);
        goalNotice = goalError = "";
        if (chatID.isEmpty()) {
            goalNotice = ui.t("No goal set."); submitted.text = ""; composer.setText(""); updateComposer(); return;
        }
        busy = true; updateComposer();
        api("/chats/" + Uri.encode(chatID) + "/goal", object("action", action), value -> {
            busy = false;
            if (request.current(authEpoch, selectionEpoch, selectionKey())) {
                goalNotice = ((JSONObject) value).optString("message");
                if (request.clears(submitted.text)) submitted.text = "";
                if (composer != null && request.clears(composer.getText().toString())) composer.setText("");
            }
            updateComposer();
        }, failure -> {
            busy = false;
            if (request.current(authEpoch, selectionEpoch, selectionKey())) goalError = failure.getMessage() == null ? failure.toString() : failure.getMessage();
            updateComposer();
        });
    }

    private boolean canAddAttachments() {
        return !dshPreparationPending() && !acpPreparationPending() && writable() && !busy && !(delivering() && editingQueue)
                && selectedAgentControl("media")
                && (remoteAgents == null || !remoteAgents.busy() && !remoteAgents.targeted());
    }

    private void pickFiles() {
        if (!canAddAttachments()) return;
        captureDraft();
        pickerDraft = draft();
        Intent intent =
                new Intent(Intent.ACTION_OPEN_DOCUMENT)
                        .addCategory(Intent.CATEGORY_OPENABLE)
                        .setType("*/*")
                        .putExtra(Intent.EXTRA_ALLOW_MULTIPLE, true);
        try {
            startActivityForResult(
                    Intent.createChooser(intent, tr("Choose attachments", "选择附件")), PICK_FILES);
        } catch (ActivityNotFoundException e) {
            toast(e);
        }
    }

    @Override
    protected void onActivityResult(int requestCode, int resultCode, Intent data) {
        super.onActivityResult(requestCode, resultCode, data);
        if (NativeThemeDocuments.result(this, requestCode, resultCode, data)) return;
        if (requestCode == NativeChatAttachments.REQUEST) {
            if (wikiAttachments != null) wikiAttachments.result(resultCode, data);
            return;
        }
        if (NativeProjectUpload.handles(requestCode)) {
            if (projectUpload != null) projectUpload.result(requestCode, resultCode, data);
            return;
        }
        if (NativeDesktopDocuments.handles(requestCode)) {
            if (desktopDialog != null) desktopDialog.documents.result(requestCode, resultCode, data);
            return;
        }
        if (requestCode == SCAN_PAIRING) {
            String owner = pairingOwner; pairingOwner = "";
            String contents = data == null ? null : data.getStringExtra(com.google.zxing.client.android.Intents.Scan.RESULT);
            if (resultCode != RESULT_OK || contents == null || owner.isEmpty()
                    || !owner.equals(serverProfiles.selected) && (newServer == null || !owner.equals(newServer.id))) return;
            try {
                RelayPairing pairing = new RelayPairing(contents);
                if (!pairing.invitation) throw new IllegalArgumentException(tr("Scan a new code in Spool Desktop.", "请扫描 Spool Desktop 新生成的二维码。"));
                ConnectionPlan previous = newServer == null ? connectionPlan : connectionSettings.plan();
                ConnectionPlan plan = new ConnectionPlan(previous.direct, previous.tailscale, pairing.code, ConnectionMode.RELAY, previous.autoSwitch);
                if (connectionSettings != null) {
                    connectionSettings.input(ConnectionMode.RELAY).setText(pairing.code);
                    connectionSettings.show(ConnectionMode.RELAY);
                }
                if (newServer != null && !persistNewServer(plan)) return;
                newServer = null;
                if (serverSettings != null) serverSettings.commitName();
                applyConnectionPlan(plan, ConnectionMode.RELAY);
            } catch (IllegalArgumentException error) { toast(error); }
            return;
        }
        if (requestCode == NativeAppUpdate.INSTALL_PERMISSION) { appUpdates.permissionResult(this); return; }
        if (requestCode == SAVE_FILE) {
            PendingDownload selected = pendingDownload;
            pendingDownload = null;
            downloading = false;
            if (selected == null || selected.session != authEpoch) return;
            if (resultCode != RESULT_OK) { downloadNotice("Download cancelled"); return; }
            if (data == null || data.getData() == null) { downloadFailed(selected.name, new IOException("No save destination selected")); return; }
            Uri destination = data.getData();
            if (!"content".equals(destination.getScheme())) { downloadFailed(selected.name, new IOException("Only document-provider destinations are supported")); return; }
            downloading = true;
            int token = generation, request = ++downloadRequest;
            downloadNotice(selected.file == null ? "Downloading {name}…" : "Saving {name}…", "name", selected.name);
            String downloadLocale = locale();
            io.execute(() -> {
                if (token != generation || selected.session != authEpoch || request != downloadRequest) return;
                try {
                    try (OutputStream output = getContentResolver().openOutputStream(destination, "wt")) {
                        if (output == null) throw new IOException("Cannot write file");
                        if (selected.file != null) output.write(selected.file.bytes);
                        else {
                            spoolnet.ProjectFiles transfer = selected.client.openProjectFiles();
                            activeDownload.set(transfer);
                            try {
                                if (token != generation || selected.session != authEpoch || request != downloadRequest) return;
                                decodeResponse(transfer.download(selected.path, downloadLocale, chunk -> {
                                    if (destroyed || token != generation || selected.session != authEpoch || request != downloadRequest)
                                        throw new IOException("Download cancelled");
                                    output.write(chunk);
                                }));
                            } finally {
                                transfer.close();
                                activeDownload.compareAndSet(transfer, null);
                            }
                        }
                    }
                    String location = NativeDownloadDestination.describe(this, destination, selected.name);
                    post(token, () -> {
                        if (selected.session != authEpoch || request != downloadRequest) return;
                        downloading = false;
                        downloadNotice("Downloaded to {path}", "path", location);
                    });
                } catch (Exception error) { post(token, () -> {
                    if (selected.session != authEpoch || request != downloadRequest) return;
                    downloading = false;
                    downloadFailed(selected.name, error);
                    if (error instanceof ApiFailure && ((ApiFailure) error).status == 401) expire();
                }); }
            });
            return;
        }
        if (requestCode != PICK_FILES) return;
        boolean selecting = pickerDraft != null;
        pickerDraft = null;
        if (resultCode != RESULT_OK || data == null || !selecting) return;
        List<Uri> uris = new ArrayList<>();
        ClipData clips = data.getClipData();
        if (clips != null)
            for (int i = 0; i < clips.getItemCount(); i++)
                uris.add(clips.getItemAt(i).getUri());
        else if (data.getData() != null) uris.add(data.getData());
        addAttachmentUris(uris, () -> {});
    }

    private void addAttachmentUris(List<Uri> uris, Runnable release) {
        if (!canAddAttachments() || uris.isEmpty() || uris.size() + draft().files.size() > 6) {
            release.run();
            if (uris.size() + draft().files.size() > 6)
                toast(new IOException(ui.t("Attach at most 6 files, up to 16 MB total")));
            return;
        }
        final String key = selectionKey();
        final String selectedProject = projectID;
        final int version = draftVersion;
        final int token = generation, session = authEpoch;
        io.execute(
                () -> {
                    List<Attachment> picked = new ArrayList<>();
                    try {
                        for (Uri uri : uris) {
                            if (!"content".equals(uri.getScheme()))
                                throw new IOException(
                                        "Only document-provider attachments are supported");
                            String name = "attachment";
                            try (Cursor cursor =
                                    getContentResolver()
                                            .query(
                                                    uri,
                                                    new String[] {OpenableColumns.DISPLAY_NAME},
                                                    null,
                                                    null,
                                                    null)) {
                                if (cursor != null && cursor.moveToFirst())
                                    name = cursor.getString(0);
                            }
                            try (InputStream in = getContentResolver().openInputStream(uri);
                                    ByteArrayOutputStream out = new ByteArrayOutputStream()) {
                                if (in == null) throw new IOException("Cannot read attachment");
                                byte[] buffer = new byte[8192];
                                int n;
                                while ((n = in.read(buffer)) != -1) {
                                    if (out.size() + n > 4 * 1024 * 1024)
                                        throw new IOException(
                                                tr(
                                                        "Each attachment must be at most 4 MB",
                                                        "每个附件不能超过 4 MB"));
                                    out.write(buffer, 0, n);
                                }
                                if (out.size() == 0)
                                    throw new IOException(tr("Empty attachment", "附件为空"));
                                String mediaType = getContentResolver().getType(uri);
                                if (mediaType == null || mediaType.isEmpty()) {
                                    mediaType = java.net.URLConnection.guessContentTypeFromName(name);
                                }
                                picked.add(new Attachment(name, mediaType, out.toByteArray()));
                            }
                        }
                        post(
                                token,
                                () -> {
                                    if (session != authEpoch || version != draftVersion
                                            || !selectedProject.equals(projectID) || !key.equals(selectionKey())
                                            || !canAddAttachments()) return;
                                    Draft target = draft();
                                    int bytes = 0;
                                    for (Attachment file : target.files) bytes += file.data.length;
                                    for (Attachment file : picked) bytes += file.data.length;
                                    if (target.files.size() + picked.size() > 6
                                            || bytes > 16 * 1024 * 1024) {
                                        toast(
                                                new IOException(
                                                        tr(
                                                                "Attach at most 6 files, up to 16"
                                                                        + " MB total",
                                                                "最多 6 个附件，总计不超过 16 MB")));
                                        return;
                                    }
                                    target.files.addAll(picked);
                                    touchDraft(target);
                                    renderFiles();
                                });
                    } catch (Exception e) {
                        post(token, () -> toast(e));
                    } finally {
                        release.run();
                    }
                });
    }

    private void renderFiles() {
        if (composer == null || fileBar == null || composerView == null) return;
        fileBar.removeAllViews();
        Draft owner = draft();
        for (Attachment file : new ArrayList<>(owner.files)) {
            NativeAttachmentCard card = new NativeAttachmentCard(ui, file.name, file.file.mediaType, file.excerpt, null,
                    NativeFileData.image(file.file.mediaType) ? () -> previewLocalImage(file) : null, () -> {
                if (!busy) {
                    owner.files.remove(file); touchDraft(owner);
                    if (owner == draft()) renderFiles();
                }
            });
            if (card.remove != null) card.remove.setEnabled(!busy);
            fileBar.addView(card);
            if (card.image != null) fileImages.local(card.image, file.id, file.file, Math.min(512, dp(120)), null);
        }
        composerView.attachmentScroll.setVisibility(draft().files.isEmpty() ? View.GONE : View.VISIBLE);
        updateComposer();
    }

    private void stopChat() {
        if (chatRefresh != null) chatRefresh.stop();
        if (historyLoader != null) historyLoader.suspend();
        if (chatEvents != null) chatEvents.stop();
    }

    private void stopStreams() {
        cancelACPPreparation();
        agentConfig.clearSave();
        suspendAgentConfigDirectory();
        suspendPermissionReads();
        if (workspaceData != null) workspaceData.stop();
        if (chatRefresh != null) chatRefresh.stop();
        ++workspaceEpoch;
        if (workspaceEvents != null) workspaceEvents.stop();
        else closeStream(workspaceStream);
        workspaceStream = null;
        setWorkspaceConnected(false);
        stopChat();
    }

    private void closeStream(EventStream stream) {
        if (stream == null) return;
        try { streamCloser.execute(stream::close); }
        catch (java.util.concurrent.RejectedExecutionException ignored) {
            // A handle returned after Activity teardown still has to be released.
            stream.close();
        }
    }

    private void suspendStreams() {
        if (workspaceData != null) workspaceData.stop();
        if (chatRefresh != null) chatRefresh.stop();
        stopChat();
        if (workspaceEvents != null) workspaceEvents.visibility(false);
    }

    private void startChat() {
        updateChatRefresh();
        if (sidebarPageDeferred || routeLoginRequired || !foreground || destroyed || client == null || user == null || chatID.isEmpty()) { stopChat(); return; }
        if (chatEvents == null) chatEvents = new NativeChatEvents<>(io, new NativeChatRefresh.Dispatcher() {
            public void post(Runnable task) { main.post(task); }
            public void postDelayed(Runnable task, long millis) { main.postDelayed(task, millis); }
            public void remove(Runnable task) { main.removeCallbacks(task); }
        });
        final String id = chatID, auth = csrf;
        final Client captured = client;
        String key = generation + "\n" + authEpoch + "\n" + user.optString("id") + "\n" + id;
        chatEvents.bind(key, new NativeChatEvents.Source<JSONObject>() {
            public Runnable open(NativeChatEvents.Events<JSONObject> events) throws Exception {
                EventStream stream = captured.subscribeChat(id, locale(), (kind, raw) -> {
                    if (kind.equals("transport_error")) {
                        main.post(() -> { if (client == captured && chatID.equals(id)) connectionFailed(captured); });
                        events.error(); return;
                    }
                    if (!kind.equals("snapshot") && !kind.equals("metadata") && !kind.equals("turn")) return;
                    try {
                        JSONObject value = new JSONObject(raw);
                        if (kind.equals("snapshot") && (!id.equals(value.optString("id")) || !NativeChatState.isChatSnapshot(value))) return;
                        events.event(kind, value);
                    } catch (Exception ignored) { /* An invalid frame is not a chat snapshot. */ }
                });
                return () -> closeStream(stream);
            }
            public JSONObject snapshot() throws Exception {
                JSONObject value = (JSONObject) request(captured, "/chats/" + Uri.encode(id), null, auth, locale());
                if (!id.equals(value.optString("id"))) throw new IOException("Unexpected chat in initialization response");
                if (!NativeChatState.isChatSnapshot(value)) throw new IOException("Invalid chat initialization response");
                return value;
            }
            public void checkAuth() throws Exception { request(captured, "/me", null, auth, locale()); }
        }, new NativeChatEvents.Listener<JSONObject>() {
            public void event(String kind, JSONObject value) {
                try { receiveChatEvent(kind, value); }
                catch (Exception error) { toast(error); }
            }
            public void connected(boolean value) { /* Ordinary headers intentionally contain no connection diagnostics. */ }
            public void failed(Exception error) {
                if (error instanceof ApiFailure && ((ApiFailure) error).status == 401) { expire(); return; }
                goalError = error.getMessage() == null ? error.toString() : error.getMessage();
                updateComposer();
            }
            public void authFailed(Exception error) {
                if (error instanceof ApiFailure && ((ApiFailure) error).status == 401) expire();
            }
        });
    }

    private void receiveChatEvent(String kind, JSONObject data) throws Exception {
        reconcileChatUpdate(kind, data, true);
    }

    private void reconcileChatUpdate(String kind, JSONObject data, boolean streamed) {
        if (kind.equals("snapshot") && !NativeChatState.isChatSnapshot(data)) return;
        JSONObject previous = chat;
        double previousRevision = previous == null ? -1 : previous.optDouble("updated_at", 0);
        String previousPermission = previous != null && backend.equals(previous.optString("backend"))
                ? previous.optString("permission_mode") : "";
        boolean initial = previous == null;
        NativeChatState.Merge merge = NativeChatState.eventTracked(chat, kind, data);
        // 快照不变时保留聊天记录视图和原生文本选区。
        chat = merge.unchanged ? chat : merge.chat;
        if (chat != null && "deepseek-harness".equals(chat.optString("backend"))
                && chatID.equals(data.optString("id")) && data.optDouble("updated_at") >= previousRevision) {
            String scope = compactRequestScope();
            // 空闲完整快照只解除重试围栏，保留草稿与结果未知提示。
            // 请求未结束时的读取以及其他客户端的活动操作都不能证明本次 POST 已受理。
            if (!pendingCompactRequests.contains(scope) && kind.equals("snapshot") && data.has("command_operation")
                    && data.isNull("command_operation") && !NativeChatState.hasCommandOperation(chat)
                    && !NativeChatState.hasRunningTurn(chat) && uncertainCompactRequests.remove(scope)) updateComposer();
            JSONObject beforeHistory = previous == null ? null : previous.optJSONObject("native_history"), suppliedHistory = data.optJSONObject("native_history");
            String oldVersion = beforeHistory == null ? "" : beforeHistory.optString("version");
            String suppliedVersion = suppliedHistory == null ? "" : suppliedHistory.optString("version");
            String oldSource = beforeHistory == null ? "" : beforeHistory.optString("source_id");
            String suppliedSource = suppliedHistory == null ? "" : suppliedHistory.optString("source_id");
            boolean historyChanged = !oldVersion.equals(suppliedVersion) || !oldSource.equals(suppliedSource);
            if (kind.equals("metadata") && suppliedHistory != null && historyChanged)
                pendingCompactHistorySnapshots.put(scope, data.optDouble("updated_at"));
            if (kind.equals("snapshot")) {
                Double expectedRevision = pendingCompactHistorySnapshots.get(scope);
                // 历史版本不可排序；相同或更新修订的权威正文可能直接跳过已宣告的版本。
                if (expectedRevision != null && data.optDouble("updated_at") >= expectedRevision && suppliedHistory != null
                        && NativeChatState.equivalent(chat.opt("native_history"), suppliedHistory)) pendingCompactHistorySnapshots.remove(scope);
                if (historyChanged) stopHistory();
            }
        }
        if (fileBrowser != null && chat != null && previousRevision != chat.optDouble("updated_at", 0)) fileBrowser.refreshWorkspace();
        if (streamed) chats = NativeChatState.eventList(chats, chatID, kind, data);
        else chats = NativeChatState.reconcileList(chats, data);
        if (chat == null) { updateChatRefresh(); renderNavigation(); return; }
        // 动态配置 Agent 的前台实际状态可能与末尾后台 ready 帧不同。
        if (NativeAgentPresentation.supportsAgentConfig(chat.optString("backend"))) chats = NativeChatState.reconcileList(chats, chat);
        if (initial) {
            projectID = chat.optString("project_id"); sidebarState.expanded.add(projectID);
            NativeModelSelection selection = NativeModelSelection.chat(agents, chat);
            backend = selection.backend; model = selection.model; effort = selection.effort;
            permission = chat.optString("permission_mode");
            renderFiles();
        } else {
            JSONArray turns = array(chat, "turns");
            boolean backendChanged = !previous.optString("backend").equals(chat.optString("backend")), followedBackend = false;
            if (!at(turns, turns.length() - 1).optString("id").startsWith("pending-")) {
                if (backendChanged && backend.equals(previous.optString("backend"))) {
                    // 仍跟随旧权威代理时采用远端切换；已主动切换时保留本地选择。
                    NativeModelSelection selection = NativeModelSelection.chat(agents, chat);
                    backend = selection.backend; model = selection.model; effort = selection.effort;
                    followedBackend = true;
                } else if (!backendChanged && backend.equals(chat.optString("backend"))) {
                    // 只回填权威设置的变化；无关元数据和重连不能覆盖未提交的选择。
                    if (!NativeChatState.equivalent(previous.opt("model"), chat.opt("model"))) model = chat.optString("model");
                    if (!NativeChatState.equivalent(previous.opt("reasoning_effort"), chat.opt("reasoning_effort"))) effort = chat.optString("reasoning_effort");
                }
            }
            String nextPermission = backend.equals(chat.optString("backend")) ? chat.optString("permission_mode") : "";
            // 不直接采用会话模式，重新发现以保留服务端的项目默认值优先规则。
            if (followedBackend || !previousPermission.equals(nextPermission)) invalidatePermissions();
        }
        syncDSHPermissionsForTransition(previous, chat);
        if (!merge.unchanged) { pendingRebinds = merge.changedTurns; renderChat(); }
        else updateChatRefresh();
        renderNavigation();
    }

    private boolean needsChatRefresh() {
        JSONObject loaded = chat != null && chatID.equals(chat.optString("id")) ? chat : null;
        if (NativeChatState.hasCommandOperation(loaded) || uncertainCompactRequests.contains(compactRequestScope())
                || pendingCompactHistorySnapshots.containsKey(compactRequestScope()) || NativeChatState.hasRunningTurn(loaded)) return true;
        // 导航数据可能早于当前会话的事件流得知新一轮已开始。
        for (int i = 0; i < chats.length(); i++) {
            JSONObject summary = at(chats, i);
            if (chatID.equals(summary.optString("id")))
                return summary.optString("status").equals("running") &&
                        (loaded == null || summary.optDouble("updated_at", 0) > loaded.optDouble("updated_at", 0));
        }
        return false;
    }

    private void updateChatRefresh() {
        if (sidebarPageDeferred || routeLoginRequired || !foreground || destroyed || client == null || user == null
                || chatID.isEmpty() || !needsChatRefresh()) {
            if (chatRefresh != null) chatRefresh.stop();
            return;
        }
        if (chatRefresh == null) chatRefresh = new NativeChatRefresh<>(io, new NativeChatRefresh.Dispatcher() {
            public void post(Runnable task) { main.post(task); }
            public void postDelayed(Runnable task, long millis) { main.postDelayed(task, millis); }
            public void remove(Runnable task) { main.removeCallbacks(task); }
        });
        final String id = chatID, auth = csrf;
        final Client captured = client;
        String key = generation + "\n" + authEpoch + "\n" + user.optString("id") + "\n" + id;
        chatRefresh.bind(key, () -> {
            JSONObject value = (JSONObject) request(captured, "/chats/" + Uri.encode(id), null, auth, locale());
            if (!id.equals(value.optString("id"))) throw new IOException("Unexpected chat in refresh response");
            return value;
        }, new NativeChatRefresh.Listener<JSONObject>() {
            public void received(JSONObject next) {
                if (!id.equals(chatID) || (chat != null && !id.equals(chat.optString("id")))) return;
                reconcileChatUpdate("snapshot", next, false);
            }
            public void failed(Exception error) {
                if (error instanceof ApiFailure && ((ApiFailure) error).status == 401) expire();
            }
        });
    }

    private boolean startWorkspace() {
        if (routeLoginRequired || !foreground || destroyed || user == null || client == null) return false;
        final Client captured = client;
        final String auth = csrf;
        String key = generation + "\n" + authEpoch + "\n" + user.optString("id");
        if (!presenceScope.equals(key)) {
            presenceScope = key;
            presence = new JSONArray(); presenceStale = true;
            updateHeaderPeople(); updateMissingProfiles();
        }
        NativeWorkspaceEvents.Listener<EventStream> listener = new NativeWorkspaceEvents.Listener<EventStream>() {
            public void connection(EventStream stream) { workspaceStream = stream; ++workspaceEpoch; }
            public void event(String kind, String value) { decodeWorkspaceEvent(kind, value, workspaceEpoch); }
            public void connected(boolean value) { setWorkspaceConnected(value); }
            public void failed() {
                if (client != captured) return;
                ServerRuntime runtime = serverRuntimes.get(serverProfiles.selected);
                if (runtime != null) runtime.socketFailed = true;
                updateConnectionSettings(); renderNavigation();
                connectionFailed(captured);
            }
            public void expired() { expire(); }
            public void authFailed(Exception error) {
                if (error instanceof ApiFailure && ((ApiFailure) error).status == 401) expire();
            }
        };
        ServerRuntime runtime = serverRuntimes.get(serverProfiles.selected);
        ServerFeed feed = runtime == null ? null : runtime.feed;
        if (feed != null && feed.client == captured && feed.userID.equals(user.optString("id")) && feed.csrf.equals(auth)) {
            runtime.feed = null;
            if (feed.data != null) feed.data.stop();
            if (workspaceEvents != null && workspaceEvents != feed.events) workspaceEvents.stop();
            workspaceEvents = feed.events;
            if (workspaceEvents != null && workspaceEvents.handoff(key, listener)) {
                presence = feed.presence; presenceStale = !workspaceEvents.ready();
                setDesktopAvailable(workspaceEvents.ready() && feed.desktopAvailable);
                workspaceEvents.visibility(true);
                updateHeaderPeople();
                return true;
            }
        } else if (feed != null) stopServerFeed(runtime);
        if (workspaceEvents == null) workspaceEvents = new NativeWorkspaceEvents<>(workspaceSocketWorker, workspaceProbeWorker, new NativeWorkspaceEvents.Scheduler() {
            public void post(Runnable task) { main.post(task); }
            public void postDelayed(Runnable task, long millis) { main.postDelayed(task, millis); }
            public void remove(Runnable task) { main.removeCallbacks(task); }
            // Resume must count deep sleep even before paused Handler timers can fire.
            public long now() { return android.os.SystemClock.elapsedRealtime(); }
            public double random() { return Math.random(); }
        });
        boolean bound = workspaceEvents.bind(key, new NativeWorkspaceEvents.Source<EventStream>() {
            public EventStream open(NativeWorkspaceEvents.Events events) throws Exception {
                return captured.subscribeWorkspace(auth, locale(), events::event);
            }
            public void close(EventStream stream) { closeStream(stream); }
            public void send(EventStream stream, String type, boolean visible) throws Exception {
                stream.send(object("type", type, "visible", visible).toString());
            }
            public void probe(EventStream stream) throws Exception { stream.probe(); }
            public void checkAuth() throws Exception { request(captured, "/me", null, auth, locale()); }
        }, listener);
        if (bound) setWorkspaceConnected(false);
        return bound;
    }

    private void setWorkspaceConnected(boolean value) {
        workspaceReady = value;
        ServerRuntime runtime = serverRuntimes.get(serverProfiles.selected);
        if (value && runtime != null) runtime.socketFailed = false;
        if (workspaceData != null) workspaceData.ready(value);
        if (!value) {
            setDesktopAvailable(false);
            presenceStale = true;
            disconnectPeople(); updateHeaderPeople(); updateMissingProfiles();
        } else renderPeople();
        if (value) {
            sendSessionNotificationReads(sessionNotifications.readSnapshot());
            updateConnectionSettings(); renderNavigation();
        }
    }

    private void resumeWorkspace() {
        resumeWorkspace(false);
    }

    private void resumeWorkspace(boolean returning) {
        if (routeLoginRequired || !foreground || destroyed || user == null || client == null) return;
        ensurePermissions();
        if (fileBrowser != null) fileBrowser.resume();
        boolean bound = startWorkspace();
        workspaceEvents.visibility(true);
        if (!bound) workspaceEvents.resume(returning);
        if (!workspaceReady) refreshWorkspace();
        if (!inbox.active.isEmpty()) { inbox.open(inbox.active, profiles); updateHeaderPeople(); renderPeople(); }
    }

    private void workspaceEvent(String kind, String raw, int epoch) throws Exception {
        if (workspaceEpoch != epoch || user == null) return;
        if (kind.equals("ready")) { setWorkspaceConnected(true); return; }
        if (kind.equals("transport_error")) { if (workspaceEvents != null) workspaceEvents.failed(); return; }
        if (kind.equals("auth_expired")) { expire(); return; }
        if (!java.util.Arrays.asList("navigation", "agents", "profiles", "presence", "chat_groups", "direct_message", "group_message", "direct_message_error", "group_result", "desktop", "asr", "server", "session_notification", "federation_targets").contains(kind)) return;
        Object value = new JSONTokener(raw).nextValue();
        applyWorkspaceEvent(kind, value, epoch);
    }

    private void decodeWorkspaceEvent(String kind, String raw, int epoch) {
        if (kind.equals("ready") || kind.equals("transport_error") || kind.equals("auth_expired")) {
            try { workspaceEvent(kind, raw, epoch); } catch (Exception error) { toast(error); }
            return;
        }
        if (!java.util.Arrays.asList("navigation", "agents", "profiles", "presence", "chat_groups", "direct_message", "group_message", "direct_message_error", "group_result", "desktop", "asr", "server", "session_notification", "federation_targets").contains(kind)) return;
        final int token = generation, session = authEpoch;
        final ServerProfiles.Server server = serverProfiles.active();
        final Client sourceClient = client;
        final NativeWorkspaceEvents<EventStream> source = workspaceEvents;
        final EventStream stream = workspaceStream;
        final String account = user == null ? "" : user.optString("id"), auth = csrf;
        workspaceDecode.execute(() -> {
            if (destroyed) return;
            try {
                Object value = new JSONTokener(raw).nextValue();
                main.post(() -> {
                    if (token == generation && session == authEpoch && epoch == workspaceEpoch && !destroyed) {
                        try { applyWorkspaceEvent(kind, value, epoch); } catch (Exception error) { toast(error); }
                    } else routeServerEvent(server, sourceClient, source, stream, account, auth, kind, value);
                });
            } catch (Exception error) {
                post(token, () -> { if (session == authEpoch && epoch == workspaceEpoch) toast(error); });
            }
        });
    }

    private void applyWorkspaceEvent(String kind, Object value, int epoch) throws Exception {
        if (destroyed || workspaceEpoch != epoch || user == null || routeLoginRequired) return;
        switch (kind) {
            case "session_notification": {
                if (!(value instanceof JSONObject)) break;
                JSONObject notification = (JSONObject) value;
                NativePush.observed(this, serverProfiles.selected, notification);
                String account = user.optString("id"), viewed = viewedNotificationChat();
                if (sessionNotifications.receive(notification, account, viewed)) renderNavigation();
                String read = sessionNotifications.lastRead(notification);
                if (!read.isEmpty()) NativePush.handled(this, serverProfiles.selected, read);
                if (!read.isEmpty() && account.equals(notification.optString("user")))
                    sendSessionNotificationReads(java.util.Collections.singletonMap(read, notification.optString("chat")));
                break;
            }
            case "server":
                rememberServerName(serverProfiles.active(), (JSONObject) value);
                renderNavigation();
                break;
            case "federation_targets":
                if (value instanceof JSONArray && !routeLoginRequired) {
                    federationTargets = (JSONArray) value;
                    rememberSessionField(serverRuntimes.get(serverProfiles.selected), user.optString("id"), kind, federationTargets);
                    updateComposer();
                }
                break;
            case "desktop":
                setDesktopAvailable(((JSONObject) value).optBoolean("available"));
                break;
            case "asr":
                if (value instanceof JSONObject) {
                    setASRCapability((JSONObject) value);
                    rememberSessionField(serverRuntimes.get(serverProfiles.selected), user.optString("id"), kind, value);
                    updateComposer();
                }
                break;
            case "navigation":
                if (workspaceData != null && foreground) workspaceData.navigation((JSONObject) value);
                else acceptNavigation((JSONObject) value);
                break;
            case "agents":
                acceptAgents((JSONArray) value);
                break;
            case "profiles":
                acceptProfiles((JSONObject) value);
                refreshProfileViews();
                break;
            case "presence":
                presence = (JSONArray) value;
                presenceStale = false;
                updateHeaderPeople();
                renderPeople();
                updateMissingProfiles();
                break;
            case "chat_groups":
                groups = (JSONArray) value;
                inbox.groups(groups);
                renderPeople();
                break;
            case "direct_message":
            case "group_message": {
                JSONObject message = (JSONObject) value;
                inbox.acknowledge(message);
                String peer = NativePeopleModel.peer(message, user.optString("id"));
                boolean viewing = !peer.isEmpty() && peer.equals(pushView().peer());
                inbox.receive(message, user.optString("id"), viewing, profiles);
                if (viewing) NativePush.handled(this, serverProfiles.selected, message.optString("id"));
                updateHeaderPeople();
                renderPeople();
                break;
            }
            case "direct_message_error": {
                JSONObject error = (JSONObject) value;
                failPeople(error.optString("request_id"), error.optString("code"));
                break;
            }
            case "group_result": {
                JSONObject result = (JSONObject) value;
                NativeGroupPicker.Completion completion = pendingGroups.remove(result.optString("request_id"));
                if (completion != null) completion.done(result.optJSONObject("group"), "");
                break;
            }
            default:
                break;
        }
    }

    private String personName(String id) {
        if (user != null && user.optString("id").equals(id))
            return NativeAvatars.name(user);
        if (id.equals("online-room")) return tr("Online group chat", "在线群聊");
        for (int i = 0; i < groups.length(); i++)
            if (at(groups, i).optString("id").equals(id)) return at(groups, i).optString("name");
        for (int i = 0; i < profiles.length(); i++)
            if (at(profiles, i).optString("id").equals(id))
                return NativeAvatars.name(at(profiles, i));
        return tr("Workspace member", "工作空间成员");
    }

    private String viewedNotificationChat() {
        return pushView().chat();
    }

    private void readSessionNotification() {
        if (dismissSessionNotification(viewedNotificationChat())) renderNavigation();
    }

    private boolean dismissSessionNotification(String chat) {
        if (!chat.isEmpty()) NativePush.clear(this, serverProfiles.selected, chat, "");
        String id = sessionNotifications.eventID(chat);
        if (!id.isEmpty()) NativePush.handled(this, serverProfiles.selected, id);
        if (!sessionNotifications.dismiss(chat)) return false;
        if (!id.isEmpty()) sendSessionNotificationReads(java.util.Collections.singletonMap(id, chat));
        return true;
    }

    private void sendSessionNotificationReads(Map<String, String> reads) {
        if (!reads.isEmpty() && workspaceEvents != null && !routeLoginRequired)
            workspaceEvents.send((stream, visible) -> {
                for (Map.Entry<String, String> read : reads.entrySet())
                    stream.send(object("type", "view", "visible", visible, "read_chat", read.getValue(), "read_event", read.getKey()).toString());
            });
    }

    private JSONObject person(String id) {
        if (id.equals("spool-bot")) return object("id", id, "nickname", "Spool Bot", "bot", true);
        for (int i = 0; i < profiles.length(); i++)
            if (at(profiles, i).optString("id").equals(id)) return at(profiles, i);
        if (user != null && user.optString("id").equals(id)) return user;
        for (int i = 0; i < presence.length(); i++)
            if (at(presence, i).optString("id").equals(id)) return at(presence, i);
        return object("id", id, "nickname", id);
    }

    private void acceptProfiles(JSONObject snapshot) throws Exception {
        if (!profileCache.accept(snapshot)) return;
        updateOwnProfile();
        renderNavigation();
        updateMissingProfiles();
    }

    private void updateOwnProfile() throws Exception {
        profiles = profileCache.people;
        if (user != null) {
            for (int i = 0; i < profiles.length(); i++) {
                JSONObject profile = at(profiles, i);
                if (!profile.optString("id").equals(user.optString("id"))) continue;
                user.put("nickname", profile.optString("nickname"));
                user.put("avatar", profile.optJSONObject("avatar"));
                for (String field : new String[] {"source_server_id", "source_server_name"})
                    user.put(field, profile.opt(field));
                rememberAccount();
                break;
            }
        }
    }

    private void closeAvatarPicker() {
        if (avatarDialog != null) avatarDialog.dismiss();
        avatarDialog = null;
    }

    private void openAvatarPicker() {
        if (user == null || avatarDialog != null) return;
        final int token = generation, session = authEpoch;
        final Client captured = client;
        final String auth = csrf, loc = locale();
        avatarDialog = new NativeAvatarPicker(ui, person(user.optString("id")), (avatar, completion) -> {
            io.execute(() -> {
                try {
                    JSONObject result = (JSONObject) request(captured, "/me/avatar", avatar, auth, loc);
                    post(token, () -> {
                        if (session != authEpoch || user == null) return;
                        try {
                            profileCache.acceptSaved(result.getJSONObject("profiles"), user.optString("id"));
                            updateOwnProfile();
                            completion.accept(null);
                            render();
                        } catch (Exception error) {
                            completion.accept(error.getMessage());
                        }
                    });
                } catch (Exception error) {
                    post(token, () -> {
                        if (session != authEpoch) return;
                        if (error instanceof ApiFailure && ((ApiFailure) error).status == 401) expire();
                        else completion.accept(error.getMessage() == null
                                ? tr("Could not save avatar", "无法保存头像") : error.getMessage());
                    });
                }
            });
        }, this::openExternalLink);
        avatarDialog.setOnDismissListener(dialog -> avatarDialog = null);
        avatarDialog.show();
    }

    private void updateHeaderPeople() {
        if (workspaceHeader == null) return;
        List<JSONObject> people = new ArrayList<>();
        for (int i = 0; i < presence.length(); i++) people.add(person(at(presence, i).optString("id")));
        workspaceHeader.bindPeople(people, inbox.unreadCount());
    }

    private void openPeople() {
        openPeople(inbox.initial(user.optString("id")));
    }

    private void openOnlinePeople() {
        if (user == null || workspaceHeader == null) return;
        if (peopleMenu != null && peopleMenu.isShowing()) { peopleMenu.dismiss(); return; }
        peopleMenu = new NativePeopleMenu(ui, this::openPeople, this::openPeople, () -> openGroupPicker(""));
        peopleMenu.bind(user.optString("id"), presence, inbox, this::peopleIdentity);
        peopleMenu.show(workspaceHeader.online);
    }

    private void openPeople(String id) {
        if (user == null) return;
        if (id.isEmpty()) return;
        NativePush.clear(this, serverProfiles.selected, "", id);
        ui.dismissMenus();
        boolean deferred = sidebarPageDeferred;
        closeDrawer(false);
        if (deferred) { sidebarPageDeferred = false; render(); }
        inbox.open(id, profiles);
        if (peoplePanel == null) {
            peoplePanel = new NativePeoplePanel(ui, inbox, this::peopleIdentity, peopleBounds, value -> peopleBounds = value,
                    this::openPeople, text -> inbox.draft(inbox.active, text), this::sendPeople, this::closePeople,
                    () -> openGroupPicker(""), () -> openGroupPicker(inbox.active));
            root.addView(peoplePanel, new FrameLayout.LayoutParams(-1, -1));
        }
        renderPeople();
        updateHeaderPeople();
    }

    private JSONObject peopleIdentity(String id) {
        if (NativePeopleModel.group(id)) {
            String name = id.equals(NativePeopleModel.ROOM) ? ui.t("Online group chat") : inbox.groupNames.getOrDefault(id, "Group chat");
            return object("id", id, "nickname", name.equals("Group chat") ? ui.t("Group chat") : name);
        }
        for (int i = 0; i < profiles.length(); i++) if (at(profiles, i).optString("id").equals(id)) return at(profiles, i);
        JSONObject remembered = inbox.remembered.get(id);
        return remembered == null ? person(id) : remembered;
    }

    private void detachPeople() {
        if (peopleMenu != null) peopleMenu.dismiss();
        peopleMenu = null;
        if (peoplePanel != null && peoplePanel.getParent() instanceof android.view.ViewGroup)
            ((android.view.ViewGroup) peoplePanel.getParent()).removeView(peoplePanel);
        peoplePanel = null;
        if (groupPicker != null) groupPicker.dismiss();
        groupPicker = null;
    }

    private void closePeople() { closePeople(true); }

    private void closePeople(boolean revealChat) {
        boolean wasOpen = peoplePanel != null;
        inbox.close();
        detachPeople();
        updatePushView();
        if (wasOpen && revealChat) readSessionNotification();
    }

    private void renderPeople() {
        updatePushView();
        if (user == null) return;
        inbox.profiles(profiles);
        if (peopleMenu != null && peopleMenu.isShowing()) peopleMenu.bind(user.optString("id"), presence, inbox, this::peopleIdentity);
        if (peoplePanel != null) peoplePanel.bind(user.optString("id"), presence, workspaceReady && !presenceStale);
        if (groupPicker != null) {
            JSONObject group = inbox.groupInfo(groupPicker.target);
            JSONArray members = group == null ? new JSONArray() : array(group, "members");
            JSONArray available = new JSONArray();
            for (int i = 0; i < presence.length(); i++) {
                String id = at(presence, i).optString("id");
                boolean included = id.equals(user.optString("id"));
                for (int j = 0; j < members.length(); j++) included |= members.optString(j).equals(id);
                if (!included) available.put(peopleIdentity(id));
            }
            groupPicker.bind(available, group);
        }
    }

    private void openGroupPicker(String target) {
        if (groupPicker != null || user == null) return;
        groupPicker = new NativeGroupPicker(ui, inbox.groupInfo(target), (name, members, completion) -> {
            String request = UUID.randomUUID().toString();
            pendingGroups.put(request, completion);
            JSONObject payload = object("type", target.isEmpty() ? "group_create" : "group_invite", "request_id", request,
                    "name", name, "to", target, "members", new JSONArray(members), "visible", foreground);
            dispatchPeople(request, payload);
        }, group -> {
            if (groupPicker != null) groupPicker.dismiss();
            groupPicker = null;
            openPeople(group.optString("id"));
        });
        groupPicker.setOnDismissListener(dialog -> groupPicker = null);
        renderPeople();
        groupPicker.show();
    }

    private void sendPeople() {
        if (user == null || inbox.active.isEmpty()) return;
        if (!workspaceReady || presenceStale || workspaceStream == null) { inbox.errors.put(inbox.active, "unavailable"); renderPeople(); return; }
        String target = inbox.active;
        if (NativePeopleModel.group(target) ? !target.equals(NativePeopleModel.ROOM) && inbox.groupInfo(target) == null : NativePeopleModel.status(presence, target).isEmpty()) {
            inbox.errors.put(target, NativePeopleModel.group(target) ? "forbidden" : "offline"); renderPeople(); return;
        }
        String request = UUID.randomUUID().toString();
        NativePeopleModel.Send sending = inbox.begin(target, request);
        if (sending == null) return;
        dispatchPeople(request, object("type", NativePeopleModel.group(target) ? "group_message" : "direct_message", "request_id", request,
                "to", target, "text", sending.text, "visible", foreground));
        renderPeople();
    }

    private void dispatchPeople(String request, JSONObject payload) {
        EventStream captured = workspaceStream;
        int token = generation, session = authEpoch, streamEpoch = workspaceEpoch;
        if (!workspaceReady || presenceStale || captured == null) { failPeople(request, "unavailable"); return; }
        io.execute(() -> {
            if (token != generation || session != authEpoch || streamEpoch != workspaceEpoch) return;
            try { captured.send(payload.toString()); }
            catch (Exception error) { post(token, () -> {
                if (session != authEpoch || streamEpoch != workspaceEpoch) return;
                failPeople(request, "unknown");
                if (workspaceEvents != null) workspaceEvents.failed();
            }); }
        });
        main.postDelayed(() -> { if (token == generation && session == authEpoch && streamEpoch == workspaceEpoch) failPeople(request, "unknown"); }, 10000);
    }

    private void failPeople(String request, String code) {
        inbox.fail(request, code);
        NativeGroupPicker.Completion completion = pendingGroups.remove(request);
        if (completion != null) completion.done(null, code);
        renderPeople();
    }

    private void disconnectPeople() {
        inbox.disconnected();
        for (NativeGroupPicker.Completion completion : new ArrayList<>(pendingGroups.values())) completion.done(null, "unknown");
        pendingGroups.clear();
        renderPeople();
    }

    private void openFiles(String path) {
        openFiles(path, true);
    }

    private void openFiles(String path, boolean animate) {
        openFiles(path, animate, null);
    }

    private void openFiles(String path, boolean animate, NativeProjectUpload retainedUpload) {
        openFiles(path, animate, retainedUpload, "");
    }

    private void openFiles(String path, boolean animate, NativeProjectUpload retainedUpload, String webURL) {
        if (!canOpenFileSidebar()) {
            if (retainedUpload != null) retainedUpload.close();
            if (!webURL.isEmpty()) openExternalLink(webURL);
            return;
        }
        closeDrawer();
        panel = "files";
        NativeDrawer overlay = new NativeDrawer(ui, true, this::closeDrawer);
        drawer = overlay;
        if (fileState == null || !fileState.project.equals(projectID) || !fileState.chat.equals(chatID)) {
            if (fileState != null) fileState.closeWeb();
            fileState = new NativeFileModel(projectID, chatID);
            fileState.split = getPreferences(MODE_PRIVATE).getFloat("fileTreeFraction", .32f);
        }
        NativeFileModel ownerFiles = fileState;
        Client fileClient = client;
        fileBrowser = new NativeFileBrowser(ui, projectID.isEmpty() ? "" : projectName(), fileState, fileImages,
                (viewUi, apiPath) -> new NativePdfPreview(viewUi, imageWorker, address -> loadBinary(fileClient, address), apiPath),
                this::readProjectFile, file -> downloadFile(NativeFileData.imageAction(ownerFiles.project, ownerFiles.chat, file, "download", ownerFiles.workspacePath()), file.optString("name")),
                this::openExternalLink, this::closeDrawer,
                value -> getPreferences(MODE_PRIVATE).edit().putFloat("fileTreeFraction", (float) value).apply());
        fileBrowser.preview.identity(intelligentUIIdentity());
        if (!fileWorkspaceReadOnly()) fileBrowser.gitPanel.write = this::requestProjectFile;
        if (retainedUpload != null && retainedUpload.rebind(ui, fileBrowser)) projectUpload = retainedUpload;
        else {
            int uploadGeneration = generation, uploadAuth = authEpoch, uploadSelection = selectionEpoch;
            String uploadCSRF = csrf, uploadLocale = locale();
            projectUpload = new NativeProjectUpload(this, ui, fileBrowser, io, () -> {
                if (fileClient == null) throw new IOException("No file server configured");
                spoolnet.ProjectFiles files = fileClient.openProjectFiles();
                return new NativeProjectUpload.Transport() {
                    public void upload(String apiPath, String name, InputStream input) throws Exception {
                        decodeResponse(files.upload(apiPath, name, uploadCSRF, uploadLocale, maximum -> {
                            byte[] buffer = new byte[(int) maximum]; int count = input.read(buffer);
                            return count < 0 ? new byte[0] : java.util.Arrays.copyOf(buffer, count);
                        }));
                    }
                    public void close() { files.close(); }
                };
            }, () -> !destroyed && user != null && !routeLoginRequired && generation == uploadGeneration
                    && authEpoch == uploadAuth && selectionEpoch == uploadSelection && client == fileClient && fileState == ownerFiles,
                    this::canUploadFiles,
                    error -> { if (error instanceof ApiFailure && ((ApiFailure) error).status == 401) expire(); });
        }
        NativeProjectUpload ownerUpload = projectUpload;
        fileBrowser.canUpload = this::canUploadFiles;
        fileBrowser.upload = ownerUpload::pick;
        fileBrowser.uploadScopeChanged = ownerUpload::cancel;
        overlay.sheet.addView(fileBrowser, new LinearLayout.LayoutParams(-1, -1));
        root.addView(overlay, new FrameLayout.LayoutParams(-1, -1));
        updatePushView();
        overlay.show(animate);
        if (!webURL.isEmpty()) fileBrowser.openWeb(webURL);
        fileBrowser.start();
    }

    private NativeMeetingNetwork.Login meetingLogin() {
        if (client == null || user == null || routeLoginRequired || csrf.isEmpty() || serverProfiles.active() == null) return null;
        return new NativeMeetingNetwork.Login(serverProfiles.selected, client.serverURL(), user.optString("id"), client, csrf, locale());
    }

    private void bindMeetingLogin() {
        if (meetingCapture == null) return;
        NativeMeetingNetwork.Login login = meetingLogin();
        if (login != null) meetingCapture.login(login);
        if (!meetingReturnToken.isEmpty()) main.post(this::openNotificationMeeting);
    }

    private NativeMeetingCapture.Snapshot visibleMeeting() {
        if (meetingCapture == null || user == null || routeLoginRequired) return null;
        NativeMeetingCapture.Snapshot live = meetingCapture.snapshot();
        return live != null && live.scope().server().equals(serverProfiles.selected)
                && live.scope().account().equals(user.optString("id")) ? live : null;
    }

    private void updateMeetingIndicators() {
        NativeMeetingCapture.Snapshot live = visibleMeeting();
        if (workspaceHeader != null) {
            NativeMeetingCapture.Snapshot current = live != null && live.scope().project().equals(projectID) ? live : null;
            workspaceHeader.meetingPulse.bind(current, () -> openMeetings(projectID, ""));
        }
        NativeMeetingNetwork.Login login = meetingLogin();
        boolean ownsQueue = meetingCapture != null && meetingCapture.ownsQueue(login);
        boolean hasPendingRecordings = ownsQueue && !meetingCapture.pendingRecordings(login).isEmpty();
        if (sidebar != null) {
            sidebar.meetingRecording(live);
            sidebar.localRecordingsAvailable(hasPendingRecordings);
        }
        if (preparedSidebar != null) {
            preparedSidebar.meetingRecording(live);
            preparedSidebar.localRecordingsAvailable(hasPendingRecordings);
        }
        if (!ownsQueue) closeLocalRecordings();
    }

    private void openLocalRecordings() {
        if (!foreground || destroyed || ui == null || !meetingCapture.ownsQueue(meetingLogin())) return;
        closeDrawer(); closeProjectPlugin(); closeLocalRecordings();
        NativeMeetingQueueDialog.show(ui, meetingCapture, this::meetingLogin, project -> {
            for (int i = 0; i < projects.length(); i++) {
                JSONObject item = at(projects, i);
                if (project.equals(item.optString("id"))) return item.optString("name", project);
            }
            return project;
        }, dialog -> localRecordingsDialog = dialog,
                dialog -> { if (localRecordingsDialog == dialog) localRecordingsDialog = null; });
    }

    private void closeLocalRecordings() {
        android.app.AlertDialog dialog = localRecordingsDialog;
        localRecordingsDialog = null;
        if (dialog != null) dialog.dismiss();
    }

    private void captureMeetingReturn(Intent intent) {
        if (intent != null && MeetingRecorderService.RETURN.equals(intent.getAction())) {
            String token = intent.getStringExtra(MeetingRecorderService.TOKEN);
            if (token != null && meetingCapture.notificationScope(token) != null) meetingReturnToken = token;
        }
    }

    @Override protected void onNewIntent(Intent intent) {
        super.onNewIntent(intent);
        NativePush.Target target = NativePush.target(this, intent);
        if (target != null) { pushReturn = target; openPushReturn(); }
        captureMeetingReturn(intent);
        openNotificationMeeting();
    }

    private void openPushSettings() {
        if (pushSettingsDialog != null) return;
        pushSettingsReturnScroll = appearanceDialog == null ? null : appearanceDialog.scrollPosition();
        closeAppearance();
        showPushSettings();
    }

    private void showPushSettings() {
        NativePush.prefs(this).edit().putString("language", locale()).apply();
        NativePush.channels(this);
        NativePushSettings dialog = new NativePushSettings(ui, enabled -> {
            NativePush.prefs(this).edit().putBoolean("enabled", enabled).apply();
            if (enabled && !NativePush.permitted(this)) requestPushPermission();
            syncPushSubscriptions();
        }, (id, enabled) -> {
            if (!NativePush.setServerEnabled(this, id, enabled)) {
                refreshPushSettings();
                Toast.makeText(this, pushString(R.string.push_save_failed), Toast.LENGTH_LONG).show();
                return;
            }
            if (!enabled) cancelPushReturn(id);
            syncPushSubscriptions();
        }, this::requestPushPermission, () -> openSystemPushSettings(""), this::openSystemPushSettings);
        pushSettingsDialog = dialog;
        dialog.bind(pushSettingsState());
        dialog.setOnDismissListener(ignored -> {
            if (pushSettingsDialog != dialog) return;
            pushSettingsDialog = null;
            updatePushView();
            Integer scroll = pushSettingsReturnScroll;
            pushSettingsReturnScroll = null;
            if (!destroyed && scroll != null) openAppearance(scroll);
        });
        dialog.show();
        updatePushView();
    }

    private void bindPushSettings(LinearLayout body) {
        NativeUi ui = appearanceDialog.presentationUi();
        NativeDomainPresentation presentation = NativeDomainPresentation.find(ui);
        LinearLayout row = ui.row();
        row.setPadding(ui.dp(14), ui.dp(16), ui.dp(14), ui.dp(16));
        row.setMinimumHeight(ui.dp(96));
        row.setBackground(ui.states(ui.input, 12, ui.line, ui.controlActive, ui.input));
        android.widget.ImageView bell = new android.widget.ImageView(this);
        bell.setImageDrawable(NativeIcons.drawable(this, "bell", ui.text, ui.dp(20)));
        bell.setPadding(ui.dp(7), ui.dp(7), ui.dp(7), ui.dp(7));
        bell.setImportantForAccessibility(View.IMPORTANT_FOR_ACCESSIBILITY_NO);
        LinearLayout.LayoutParams icon = new LinearLayout.LayoutParams(ui.dp(34), ui.dp(34));
        icon.setMarginEnd(ui.dp(12)); row.addView(bell, icon);
        LinearLayout labels = ui.column(); labels.addView(presentation.heading(pushString(R.string.push_settings)));
        TextView help = presentation.secondary(pushString(R.string.push_entry_help));
        LinearLayout.LayoutParams helpParams = new LinearLayout.LayoutParams(-1, -2); helpParams.topMargin = ui.dp(5);
        labels.addView(help, helpParams);
        pushSettingsEntryStatus = presentation.meta(pushSettingsSummary());
        pushSettingsEntryStatus.setPadding(0, ui.dp(6), 0, 0); labels.addView(pushSettingsEntryStatus);
        LinearLayout.LayoutParams labelParams = new LinearLayout.LayoutParams(0, -2, 1); labelParams.setMarginEnd(ui.dp(8));
        row.addView(labels, labelParams);
        android.widget.ImageView arrow = new android.widget.ImageView(this);
        arrow.setImageDrawable(NativeIcons.drawable(this, "chevron_right", ui.muted, ui.dp(16)));
        arrow.setImportantForAccessibility(View.IMPORTANT_FOR_ACCESSIBILITY_NO); row.addView(arrow, new LinearLayout.LayoutParams(ui.dp(20), ui.dp(20)));
        row.setFocusable(true); ui.buttonKeys(row); row.setOnClickListener(view -> openPushSettings());
        androidx.core.view.ViewCompat.setScreenReaderFocusable(row, true);
        LinearLayout.LayoutParams entryParams = new LinearLayout.LayoutParams(-1, -2); entryParams.topMargin = ui.dp(24);
        body.addView(row, entryParams);
        presentation.padding(row, 16, 16); presentation.margins(row, 24, 0);
        presentation.margins(help, 5, 0); presentation.padding(pushSettingsEntryStatus, 6, 0);
        presentation.paint(row, snapshot -> {
            WebPalette palette = snapshot.palette;
            row.setBackground(ui.states(palette.input, presentation.corner(snapshot, 12), NativeDomainPresentation.color(snapshot, "border"), palette.controlActive, palette.input));
            bell.setImageTintList(android.content.res.ColorStateList.valueOf(palette.text));
            arrow.setImageTintList(android.content.res.ColorStateList.valueOf(NativeDomainPresentation.color(snapshot, "muted")));
        });
        pushSettingsEntry = row;
    }

    private void requestPushPermission() {
        if (pushPermissionPending) return;
        if (Build.VERSION.SDK_INT >= 33) {
            String permission = android.Manifest.permission.POST_NOTIFICATIONS;
            if (checkSelfPermission(permission) != android.content.pm.PackageManager.PERMISSION_GRANTED) {
                boolean rationale = shouldShowRequestPermissionRationale(permission);
                if (rationale || !getPreferences(MODE_PRIVATE).getBoolean("push_permission_blocked", false)) {
                    pushPermissionPending = true;
                    pushPermissionHadRationale = rationale;
                    requestPermissions(new String[] {permission}, NativePush.PERMISSION);
                    return;
                }
            }
        }
        openSystemPushSettings("");
    }

    private void openSystemPushSettings(String channel) {
        if (!channel.isEmpty() && launchPushSettings(new Intent(android.provider.Settings.ACTION_CHANNEL_NOTIFICATION_SETTINGS)
                .putExtra(android.provider.Settings.EXTRA_CHANNEL_ID, channel))) return;
        if (!launchPushSettings(new Intent(android.provider.Settings.ACTION_APP_NOTIFICATION_SETTINGS)))
            Toast.makeText(this, pushString(R.string.push_system_unavailable), Toast.LENGTH_LONG).show();
    }

    private boolean launchPushSettings(Intent intent) {
        try {
            startActivity(intent.putExtra(android.provider.Settings.EXTRA_APP_PACKAGE, getPackageName()));
            return true;
        } catch (android.content.ActivityNotFoundException | SecurityException unavailable) { return false; }
    }

    private String pushString(int id) { return NativePush.text(this, locale(), id); }

    private String pushSettingsSummary() { return NativePushSettings.summary(this, locale(), pushSettingsState()); }

    private void refreshPushSettings() {
        if (pushSettingsEntryStatus == null && pushSettingsDialog == null) return;
        NativePushSettings.State state = pushSettingsState();
        if (pushSettingsEntryStatus != null) pushSettingsEntryStatus.setText(NativePushSettings.summary(this, locale(), state));
        if (pushSettingsDialog != null) pushSettingsDialog.bind(state);
    }

    private record PushRowStatus(int title, int detail, boolean ready, boolean problem) {
        PushRowStatus(int title, int detail) { this(title, detail, false, false); }
    }

    private PushRowStatus pushRowStatus(ServerProfiles.Server server, boolean enabled, boolean permitted, boolean channelsOpen, boolean allowed) {
        if (!enabled) return new PushRowStatus(R.string.push_disabled, R.string.push_global_off);
        if (!server.enabled) return new PushRowStatus(R.string.push_server_paused, R.string.push_server_paused_help);
        if (!allowed) return new PushRowStatus(R.string.push_server_muted, R.string.push_server_muted_help);
        if (server.trusted() && trustedProfileRevoked(server))
            return new PushRowStatus(R.string.push_access_ended, R.string.push_trusted_access_help, false, true);
        if (!permitted) return new PushRowStatus(R.string.push_permission_title, R.string.push_denied);
        if (server.trusted() && !trustedProfileCurrent(server))
            return new PushRowStatus(R.string.push_trust_pending, R.string.push_trust_pending_help);
        PushLogin login = pushLogin(server);
        if (login == null) {
            if (server.account.optString("id").isEmpty()) return new PushRowStatus(R.string.push_waiting_login,
                    server.trusted() ? R.string.push_trusted_login_help : R.string.push_login_help);
            return new PushRowStatus(R.string.push_waiting_connection, R.string.push_connection_help);
        }
        PushAttempt attempt = pushAttempts.get(server.id);
        if (attempt == null || !attempt.subscription.login.equals(login) || attempt.status == R.string.push_pending)
            return new PushRowStatus(R.string.push_syncing, R.string.push_syncing_help);
        if (attempt.status != R.string.push_ready)
            return new PushRowStatus(R.string.push_unavailable, R.string.push_unavailable_help, false, true);
        return channelsOpen ? new PushRowStatus(R.string.push_ready, 0, true, false)
                : new PushRowStatus(R.string.push_registered, R.string.push_all_channels_blocked);
    }

    private NativePushSettings.State pushSettingsState() {
        boolean enabled = NativePush.enabled(this), permitted = NativePush.permitted(this);
        java.util.Set<String> blocked = NativePush.blockedChannels(this);
        java.util.ArrayList<NativePushSettings.Server> servers = new java.util.ArrayList<>();
        for (ServerProfiles.Server server : serverProfiles.entries) {
            boolean allowed = NativePush.serverEnabled(this, server.id);
            PushRowStatus status = pushRowStatus(server, enabled, permitted, blocked.size() < 3, allowed);
            String account = server.account.optString("username");
            if (account.isEmpty()) account = server.account.optString("nickname");
            String source = "";
            if (server.trusted()) {
                ServerProfiles.Server owner = serverProfiles.entries.stream().filter(entry -> entry.id.equals(server.federationSource)).findFirst().orElse(null);
                source = owner == null ? pushString(R.string.push_trusted_source_unknown) : String.format(java.util.Locale.forLanguageTag(locale()), pushString(R.string.push_trusted_source), owner.displayName());
            }
            servers.add(new NativePushSettings.Server(server.id, server.displayName(), account, source, server.trusted(), allowed,
                    pushString(status.title), status.detail == 0 ? "" : pushString(status.detail), status.ready, status.problem));
        }
        servers.sort((first, second) -> first.name().compareToIgnoreCase(second.name()));
        return new NativePushSettings.State(enabled, permitted, blocked, servers);
    }

    private PushLogin pushLogin(ServerProfiles.Server server) {
        Client source;
        String account, auth, identity = "";
        ServerRuntime runtime = serverRuntimes.get(server.id);
        ConnectionRouter.Candidate<Client> candidate = runtime == null ? null : runtime.candidate;
        if (server.id.equals(serverProfiles.selected)) {
            if (user == null || routeLoginRequired || restoringSession) return null;
            source = client; account = user.optString("id"); auth = csrf;
            if (candidate != null && candidate.client == source && candidate.session != null && account.equals(candidate.session.userID)) {
                JSONObject profile = NativePush.object(candidate.session.json);
                if (auth.equals(profile.optString("csrf"))) identity = profile.optString("push_server_id");
            }
        } else {
            if (candidate == null || candidate.session == null || !server.plan.origin(candidate.endpoint.mode).equals(candidate.endpoint.origin)) return null;
            source = candidate.client; account = candidate.session.userID;
            JSONObject profile = NativePush.object(candidate.session.json);
            auth = profile.optString("csrf"); identity = profile.optString("push_server_id");
        }
        if (!identity.matches("[a-z2-7]{52}")) identity = "";
        return source == null || account.isEmpty() || auth.isEmpty() ? null : new PushLogin(server.id, account, source.serverURL(), identity, source, auth);
    }

    private java.util.concurrent.CompletableFuture<Void> unsubscribePush(ServerProfiles.Server server) {
        PushLogin login = pushLogin(server);
        cancelPushAttempt(server.id);
        cancelPushReturn(server.id);
        NativePush.revoke(this, server.id);
        return login == null ? java.util.concurrent.CompletableFuture.completedFuture(null)
                : flushPushRevocations(login, NativePush.revocations(this));
    }

    private java.util.concurrent.CompletableFuture<Void> flushPushRevocations(PushLogin login, List<NativePush.Revocation> revocations) {
        if (destroyed) return java.util.concurrent.CompletableFuture.completedFuture(null);
        List<java.util.concurrent.CompletableFuture<Void>> requests = new ArrayList<>();
        long now = android.os.SystemClock.elapsedRealtime();
        String loc = locale();
        for (NativePush.Revocation pending : revocations) {
            if (!pending.matches(login.account, login.origin, login.identity)) continue;
            PushRevocationAttempt previous = pushRevocationAttempts.get(pending.route());
            if (previous != null && !previous.done.isDone()) { requests.add(previous.done); continue; }
            if (previous != null && previous.login.equals(login) && now < previous.retryAt) continue;
            java.util.concurrent.CompletableFuture<Void> done = new java.util.concurrent.CompletableFuture<>();
            PushRevocationAttempt attempt = new PushRevocationAttempt(login, now + PUSH_RETRY_MILLIS, done);
            pushRevocationAttempts.put(pending.route(), attempt);
            // Hold the transport through a concurrent router stop on disable/delete.
            boolean retained = serverConnections.retain(login.client);
            requests.add(done);
            pushWorker.execute(() -> {
                try {
                    if (NativePush.revoking(this, pending)) {
                        try {
                            JSONObject input = object("route", pending.route());
                            if (!pending.identity().isEmpty()) NativeChatState.put(input, "expected_push_server_id", pending.identity());
                            Object response = request(login.client, "/push/android/unsubscribe", input, login.csrf, loc);
                            if (response instanceof JSONObject confirmed && Boolean.FALSE.equals(confirmed.opt("subscribed")))
                                NativePush.revoked(this, pending);
                        } catch (Exception ignored) { /* Retry when the matching login is available. */ }
                    }
                } finally {
                    if (retained) serverConnections.close(login.client);
                    done.complete(null);
                    main.post(() -> {
                        if (destroyed || NativePush.revoking(this, pending.route())) return;
                        pushRevocationAttempts.remove(pending.route(), attempt);
                        syncPushSubscriptions();
                    });
                }
            });
        }
        return java.util.concurrent.CompletableFuture.allOf(requests.toArray(new java.util.concurrent.CompletableFuture<?>[0]));
    }

    private void syncPushSubscriptions() {
        main.removeCallbacks(pushRefresh);
        if (destroyed || !foreground) return;
        boolean enabled = NativePush.enabled(this);
        for (ServerProfiles.Server server : serverProfiles.entries) {
            if (!enabled || !NativePush.serverEnabled(this, server.id) || !server.enabled || server.trusted() && trustedProfileRevoked(server)) unsubscribePush(server);
        }
        List<NativePush.Revocation> pending = NativePush.revocations(this);
        boolean subscribe = enabled && NativePush.permitted(this);
        if (enabled || !pending.isEmpty()) main.postDelayed(pushRefresh, PUSH_RETRY_MILLIS);
        String loc = locale();
        if (subscribe) NativePush.prefs(this).edit().putString("language", loc).apply();
        for (ServerProfiles.Server server : serverProfiles.entries) {
            if (!server.enabled) continue;
            PushLogin login = pushLogin(server);
            if (login != null) flushPushRevocations(login, pending);
            if (!subscribe || !NativePush.serverEnabled(this, server.id) || login == null || server.trusted() && !trustedProfileCurrent(server)) {
                cancelPushAttempt(server.id);
                continue;
            }
            JSONObject route = NativePush.route(this, server.id, login.account, server.displayName(), login.origin, login.identity);
            if (route == null) continue;
            boolean changed = false;
            for (JSONObject note : NativePush.pending(this, server.id)) changed |= acceptPushNote(server.id, note);
            if (changed) main.post(this::renderNavigation);
            String id = route.optString("route");
            PushSubscription subscription = new PushSubscription(login, id, loc);
            long now = android.os.SystemClock.elapsedRealtime();
            PushAttempt previous = pushAttempts.get(server.id);
            if (previous != null && previous.subscription.equals(subscription) && now < previous.retryAt) continue;
            cancelPushAttempt(server.id);
            PushAttempt attempt = new PushAttempt(subscription);
            pushAttempts.put(server.id, attempt);
            pushWorker.execute(() -> {
                if (!pushActive(attempt)) return;
                try {
                    Object response = pushRequest(subscription, "config", object("package", getPackageName()));
                    NativePush.FirebaseConfig config = NativePush.FirebaseConfig.parse(response);
                    String identity = pushServerIdentity((JSONObject) response);
                    if (!login.identity.isEmpty() && !login.identity.equals(identity)) throw new IOException("Notification server identity changed");
                    main.post(() -> fetchPushToken(server, attempt, config, identity));
                } catch (Exception ignored) {
                    main.post(() -> finishPushAttempt(server, attempt, false));
                }
            });
        }
        refreshPushSettings();
    }

    private void cancelPushAttempt(String server) {
        PushAttempt attempt = pushAttempts.remove(server);
        if (attempt != null) attempt.cancelled = true;
    }

    private void revalidatePushOnReconnect(String server) {
        PushAttempt attempt = pushAttempts.get(server);
        if (attempt != null && attempt.retryAt != Long.MAX_VALUE) attempt.retryAt = 0;
    }

    private boolean pushActive(PushAttempt attempt) {
        return !destroyed && !attempt.cancelled;
    }

    private boolean pushCurrent(ServerProfiles.Server server, PushAttempt attempt) {
        return pushActive(attempt) && NativePush.serverEnabled(this, server.id) && pushAttempts.get(server.id) == attempt && server.enabled
                && (!server.trusted() || trustedProfileCurrent(server)) && attempt.subscription.login.equals(pushLogin(server));
    }

    private Object pushRequest(PushSubscription subscription, String action, JSONObject input) throws Exception {
        PushLogin login = subscription.login;
        // Relay configuration or FCM can be unavailable while the workspace is
        // healthy. These errors retry here without initiating a transport handoff.
        return decodeResponse(login.client.request("POST", "/api/push/android/" + action, input.toString(), login.csrf, subscription.language));
    }

    private String pushServerIdentity(JSONObject profile) throws IOException {
        String id = profile.optString("push_server_id");
        if (id.isEmpty()) return "";
        if (!id.matches("[a-z2-7]{52}")) throw new IOException("Invalid notification server identity");
        return id;
    }

    private void fetchPushToken(ServerProfiles.Server server, PushAttempt attempt, NativePush.FirebaseConfig config, String identity) {
        if (!pushCurrent(server, attempt)) return;
        if (!NativePush.enabled(this) || !NativePush.permitted(this)) { finishPushAttempt(server, attempt, false); return; }
        String id = attempt.subscription.route;
        JSONObject route = NativePush.bindProject(this, server.id, id, config.projectID(), identity);
        if (route == null) { finishPushAttempt(server, attempt, false); return; }
        try {
            // Named apps do not emit onNewToken. Explicitly recheck during each
            // successful discovery, independently of the other projects.
            pushTokens.get(getApplicationContext(), config).addOnCompleteListener(task -> {
                if (!pushCurrent(server, attempt)) return;
                if (task.isSuccessful()) subscribePush(server, attempt, route, task.getResult());
                else finishPushAttempt(server, attempt, false);
            });
        } catch (RuntimeException ignored) { finishPushAttempt(server, attempt, false); }
    }

    private void subscribePush(ServerProfiles.Server server, PushAttempt attempt, JSONObject route, NativePush.Registration registration) {
        String id = attempt.subscription.route, key = route.optString("key"), project = registration.config().projectID();
        JSONObject input = object("route", id, "key", key, "token", registration.token(), "language", attempt.subscription.language, "project_id", project);
        String identity = route.optString("identity");
        if (!identity.isEmpty()) NativeChatState.put(input, "expected_push_server_id", identity);
        pushWorker.execute(() -> {
            boolean success = false, expired = false;
            try {
                if (pushActive(attempt) && pushTokens.current(registration) && NativePush.currentSubscription(this, server.id, id, key, project)) {
                    pushRequest(attempt.subscription, "subscribe", input);
                    success = true;
                }
            } catch (ApiFailure failure) { expired = failure.status == 410; }
            catch (Exception ignored) { /* Revalidate on reconnect or at the next interval. */ }
            boolean accepted = success, tokenExpired = expired;
            main.post(() -> {
                if (!pushCurrent(server, attempt)) return;
                finishPushAttempt(server, attempt, accepted);
                if (tokenExpired && NativePush.currentSubscription(this, server.id, id, key, project))
                    pushTokens.renew(getApplicationContext(), registration);
            });
        });
    }

    private void finishPushAttempt(ServerProfiles.Server server, PushAttempt attempt, boolean accepted) {
        if (!pushCurrent(server, attempt)) return;
        attempt.status = accepted ? R.string.push_ready : R.string.push_unavailable;
        attempt.retryAt = android.os.SystemClock.elapsedRealtime() + (accepted ? PUSH_REVALIDATE_MILLIS : PUSH_RETRY_MILLIS);
        refreshPushSettings();
    }

    private NativePush.Viewed pushView() {
        String account = user == null ? "" : user.optString("id");
        if (!foreground || destroyed || !hasWindowFocus() || settingsOpen || pushSettingsDialog != null || sidebarPageDeferred || drawer != null
                || routeLoginRequired || restoringSession || account.isEmpty()) return NativePush.Viewed.NONE;
        return new NativePush.Viewed(serverProfiles.selected, account, peoplePanel == null ? chatID : "",
                peoplePanel == null ? "" : inbox.active);
    }

    private void updatePushView() { NativePush.view(pushView()); }

    private void acceptPush(String server, JSONObject note) {
        if (acceptPushNote(server, note)) renderNavigation();
    }

    private boolean acceptPushNote(String server, JSONObject note) {
        if (destroyed || !NativeSessionNotifications.validKind(note.optString("kind")) || !NativePush.currentNotice(this, note)) return false;
        if (server.equals(serverProfiles.selected) && user != null && !routeLoginRequired && !restoringSession)
            return sessionNotifications.receive(note, user.optString("id"), viewedNotificationChat());
        ServerWorkspace cache = serverWorkspaces.get(server);
        if (cache != null) cache.notifications.receive(note, cache.userID, "");
        return false;
    }

    private void cancelPushReturn(String server) {
        if (pushReturn != null && server.equals(pushReturn.note().optString("server"))) pushReturn = null;
        if (pushChatLookup != null && server.equals(pushChatLookup.target().note().optString("server"))) pushChatLookup = null;
    }

    private void closePushSettingsForNavigation() {
        pushSettingsReturnScroll = null;
        NativePushSettings dialog = pushSettingsDialog;
        pushSettingsDialog = null;
        if (dialog != null) {
            dialog.setOnDismissListener(null);
            dialog.dismiss();
        }
        closeAppearance();
    }

    private void openPushReturn() {
        NativePush.Target pending = pushReturn;
        if (pending == null || !foreground || ui == null || destroyed) return;
        JSONObject note = pending.note();
        String id = note.optString("server"), account = note.optString("user");
        ServerProfiles.Server server = serverProfiles.entries.stream().filter(saved -> saved.id.equals(id) && saved.enabled).findFirst().orElse(null);
        if (server == null || !NativePush.currentTarget(this, pending)
                || server.trusted() && trustedProfileRevoked(server)) { cancelPushReturn(id); return; }
        if (server.trusted() && !trustedProfileCurrent(server)) return;
        if (!id.equals(serverProfiles.selected)) {
            selectServer(id, null, server.trusted() ? NativeFederation.tabKey(server.federationSource, server.federationTarget) : "");
            return;
        }
        if (user == null || routeLoginRequired || restoringSession) return;
        if (!account.equals(user.optString("id"))) { pushReturn = null; return; }
        String targetChat = note.optString("chat"), peer = note.optString("peer");
        if (!targetChat.isEmpty()) {
            // A parked workspace is not authority for this login; let the first
            // current snapshot settle its default selection before opening ours.
            if (pushNavigationEpoch != authEpoch) return;
            if (client == null) return;
            PushChatLookup lookup = new PushChatLookup(pending, generation, authEpoch);
            if (lookup.equals(pushChatLookup)) return;
            pushChatLookup = lookup;
            int selection = selectionEpoch;
            // 侧栏不包含委派子会话；由当前登录直接验证目标会话的访问权限。
            api("/chats/" + Uri.encode(targetChat), null, value -> {
                if (!finishPushChatLookup(lookup, true) || selection != selectionEpoch) return;
                if (!server.enabled || server.trusted() && !trustedProfileCurrent(server)) return;
                if (!(value instanceof JSONObject target) || !targetChat.equals(target.optString("id"))) return;
                String project = target.optString("project_id");
                if (project.isEmpty()) return;
                closePushSettingsForNavigation();
                closePeople(false);
                closeProjectPlugin();
                openChat(targetChat, project);
            }, error -> finishPushChatLookup(lookup,
                    error instanceof ApiFailure failure && (failure.status == 403 || failure.status == 404 || failure.status == 410)));
        } else {
            pushReturn = null;
            if (!peer.isEmpty()) {
                closePushSettingsForNavigation();
                openPeople(peer);
            }
        }
    }

    private boolean finishPushChatLookup(PushChatLookup lookup, boolean consume) {
        if (pushChatLookup != lookup) return false;
        pushChatLookup = null;
        NativePush.Target pending = lookup.target();
        JSONObject note = pending.note();
        if (pushReturn != pending || !foreground || destroyed || routeLoginRequired || restoringSession
                || lookup.connection() != generation || lookup.login() != authEpoch || pushNavigationEpoch != authEpoch
                || user == null || !note.optString("user").equals(user.optString("id"))
                || !note.optString("server").equals(serverProfiles.selected)) return false;
        boolean current = NativePush.currentTarget(this, pending);
        if (consume || !current) pushReturn = null;
        return current;
    }

    private void openNotificationMeeting() {
        if (!foreground || meetingReturnToken.isEmpty() || ui == null) return;
        NativeMeetingSpool.Scope scope = meetingCapture.notificationScope(meetingReturnToken);
        if (scope == null) { meetingReturnToken = ""; return; }
        if (!scope.server().equals(serverProfiles.selected)) {
            if (serverProfiles.entries.stream().anyMatch(server -> server.id.equals(scope.server()))) selectServer(scope.server());
            else meetingReturnToken = "";
            return;
        }
        NativeMeetingNetwork.Login auth = meetingLogin();
        if (!meetingCapture.ownsQueue(auth)) return;
        if (!auth.matches(scope)) { meetingReturnToken = ""; return; }
        NativeMeetingCapture.CaptureFailure failure = meetingCapture.captureFailure(scope, meetingReturnToken);
        if (failure != null && (failure.error().equals(NativeMeetingCapture.MISSING_CHUNK)
                || failure.error().equals(NativeMeetingCapture.STORAGE_LIMIT))) {
            meetingReturnToken = "";
            openLocalRecordings();
            return;
        }
        // Restoring a project view still requires current navigation data.
        if (!workspaceCached || !auth.account().equals(workspaceUserID)) return;
        meetingReturnToken = "";
        for (int i = 0; i < projects.length(); i++) {
            if (scope.project().equals(at(projects, i).optString("id"))) {
                openMeetings(scope.project(), failure == null ? "" : failure.id());
                return;
            }
        }
        openLocalRecordings();
    }

    private void openMeetings(String project, String id) {
        if (!foreground || destroyed || project.isEmpty()) return;
        NativeMeetingCapture.Snapshot live = visibleMeeting();
        boolean reattach = live != null && live.scope().project().equals(project);
        NativeMeetingNetwork.Login login = meetingLogin();
        if (!reattach && login == null) { toast(new IOException(ui.t("Connect to this server"))); return; }
        NativeMeetingSpool.Scope scope = reattach ? live.scope() : login.scope(project);
        if (projectPluginWindow instanceof NativeMeetingWindow current && current.scope().equals(scope)) {
            if (reattach) current.followRecording();
            return;
        }
        String name = project;
        for (int i = 0; i < projects.length(); i++) if (project.equals(at(projects, i).optString("id"))) name = at(projects, i).optString("name");
        final String projectName = name;
        closeDrawer(); closeProjectPlugin();
        if (voicePlayer != null) voicePlayer.stopAll();
        NativeMeetingWindow window = new NativeMeetingWindow(ui, scope, meetingCapture, name, this::meetingLogin, io,
                (title, failed) -> startMeeting(scope, projectName, title, failed), idToOpen -> {
                    NativeMeetingNetwork.Login auth = meetingLogin();
                    if (auth == null || !auth.matches(scope)) return;
                    projectID = scope.project();
                    openChat(idToOpen);
                }, id);
        projectPluginWindow = window;
        window.setOnDismissListener(dialog -> { if (projectPluginWindow == window) closeProjectPlugin(); });
        window.show();
    }

    private void startMeeting(NativeMeetingSpool.Scope scope, String name, String title, java.util.function.Consumer<Exception> failed) {
        if (!foreground || !(projectPluginWindow instanceof NativeMeetingWindow window) || !window.scope().equals(scope)) return;
        if (meetingPermission != null || voicePermissionPending || adbPermissionSession != -1) return;
        if (checkSelfPermission(android.Manifest.permission.RECORD_AUDIO) != android.content.pm.PackageManager.PERMISSION_GRANTED) {
            meetingPermission = () -> {
                if (projectPluginWindow != window || !window.isShowing() || !foreground) return;
                if (checkSelfPermission(android.Manifest.permission.RECORD_AUDIO) != android.content.pm.PackageManager.PERMISSION_GRANTED)
                    failed.accept(new IOException(ui.t("Microphone access was denied")));
                else startMeeting(scope, name, title, failed);
            };
            requestPermissions(new String[]{android.Manifest.permission.RECORD_AUDIO}, MEETING_PERMISSION);
            return;
        }
        if (Build.VERSION.SDK_INT >= 33 && checkSelfPermission(android.Manifest.permission.POST_NOTIFICATIONS) != android.content.pm.PackageManager.PERMISSION_GRANTED) {
            meetingPermission = () -> {
                if (projectPluginWindow == window && window.isShowing() && foreground) beginMeeting(scope, name, title, failed);
            };
            requestPermissions(new String[]{android.Manifest.permission.POST_NOTIFICATIONS}, MEETING_PERMISSION);
            return;
        }
        beginMeeting(scope, name, title, failed);
    }

    private void beginMeeting(NativeMeetingSpool.Scope scope, String name, String title, java.util.function.Consumer<Exception> failed) {
        NativeMeetingNetwork.Login auth = meetingLogin();
        if (auth == null || !auth.matches(scope)) return;
        android.app.NotificationManager notifications = getSystemService(android.app.NotificationManager.class);
        android.app.NotificationChannel channel = notifications.getNotificationChannel(MeetingRecorderService.CHANNEL);
        if (!notifications.areNotificationsEnabled() || channel != null && channel.getImportance() == android.app.NotificationManager.IMPORTANCE_NONE) {
            failed.accept(new IOException(ui.t("meetings.notificationsRequired")));
            return;
        }
        stopVoiceCapture();
        meetingCapture.start(auth, scope.project(), name, title, failed);
        if (projectPluginWindow instanceof NativeMeetingWindow window) window.followRecording();
    }

    private void openProjectPlugin(String plugin, String project) {
        if (NativeProjectPlugins.MEETINGS.equals(plugin)) { openMeetings(project, ""); return; }
        if (user == null || routeLoginRequired) return;
        if (!connected || client == null) {
            toast(new IOException(ui.t("Connect to this server")));
            return;
        }
        closeDrawer(); closeProjectPlugin();
        String name = project;
        for (int i=0;i<projects.length();i++) if (projects.optJSONObject(i).optString("id").equals(project)) name = projects.optJSONObject(i).optString("name");
        projectPluginWindow = NativeProjectPlugins.open(plugin, ui, project, user.optString("id"), name, serverProfiles.active() == null ? "Spool" : serverProfiles.active().displayName(), this::readProjectFile, this::requestProjectFile, this::openExternalLink);
        if (projectPluginWindow instanceof NativeKanbanWorkspace) {
            NativeKanbanWorkspace kanbanWindow=(NativeKanbanWorkspace)projectPluginWindow;
            kanbanNavigationKey=new JSONArray().put(serverProfiles.selected).put(user.optString("id")).put(plugin).put(project).toString();
            kanbanWindow.restoreNavigation(kanbanNavigationStates.get(kanbanNavigationKey));
            wikiAttachments=new NativeChatAttachments(this,io);
            kanbanWindow.attachmentPicker=wikiAttachments::pick;
            kanbanWindow.openSession=id->{closeProjectPlugin();openChat(id);};
            kanbanWindow.newThreadChat=item->newThreadChat(project,item);
            int kanbanAccountEpoch=authEpoch;
            kanbanWindow.exportFile=(data,fileName)->{if(projectPluginWindow==kanbanWindow&&kanbanWindow.isShowing()&&kanbanAccountEpoch==authEpoch)chooseDownload(data,fileName,kanbanAccountEpoch);};
        }
        if (projectPluginWindow instanceof NativeWikiReader) {
            wikiAttachments = new NativeChatAttachments(this, io);
            NativeWikiReader reader = (NativeWikiReader) projectPluginWindow;
            reader.identity(intelligentUIIdentity());
            reader.attachmentPicker = wikiAttachments::pick;
            reader.attachmentAssets = new NativeWikiQuestions.Assets() {
                public void load(NativeImageResource resource, ImageView target) {
                    resource.load(fileImages, target, Math.min(512, dp(120)), null);
                }
                public void open(NativeImageResource resource, boolean image) {
                    if (projectPluginWindow != reader || !reader.isShowing()) return;
                    if (image) previewImage(resource);
                    else downloadFile(resource.downloadSource.isEmpty() ? resource.source : resource.downloadSource, resource.name);
                }
            };
        }
        if (projectPluginWindow != null) {
            android.app.Dialog opened = projectPluginWindow;
            opened.setOnDismissListener(dialog -> { if (projectPluginWindow == opened) closeProjectPlugin(); });
            opened.show();
        }
    }

    private void closeProjectPlugin() {
        android.app.Dialog previous = projectPluginWindow; projectPluginWindow = null;
        if(previous instanceof NativeKanbanWorkspace&&!kanbanNavigationKey.isEmpty())kanbanNavigationStates.put(kanbanNavigationKey,((NativeKanbanWorkspace)previous).navigationState());
        kanbanNavigationKey="";
        if (wikiAttachments != null) { wikiAttachments.close(); wikiAttachments = null; }
        if (previous != null && previous.isShowing()) previous.dismiss();
    }

    private void readProjectFile(String path, NativeFileBrowser.Completion completion) {
        if (!path.endsWith("/workspace")) { requestProjectFile(path, null, completion); return; }
        requestProjectFile(path, null, (value, error) -> {
            NativeAgentConfigController.ReadScope scope = agentConfigReadScope();
            completion.done(value, error);
            // Agent 执行目录来自 latestWorkspace，不能使用文件浏览器的手动选择。
            if (!scope.equals(agentConfigReadScope())) updateComposer();
        });
    }

    private void requestProjectFile(String path, JSONObject body, NativeFileBrowser.Completion completion) {
        Client captured = client;
        int token = generation, session = authEpoch;
        String auth = csrf, loc = locale();
        io.execute(() -> {
            try {
                if (token != generation || session != authEpoch) return;
                Object response = request(captured, path.substring(4), body, auth, loc);
                JSONObject value = response instanceof JSONArray ? new JSONObject().put("items", response) : (JSONObject)response;
                post(token, () -> { if (session == authEpoch) completion.done(value, null); });
            } catch (Exception error) {
                post(token, () -> {
                    if (session != authEpoch) return;
                    if (error instanceof ApiFailure && ((ApiFailure) error).status == 401) expire();
                    else completion.done(null, error);
                });
            }
        });
    }

    private void openFile(NativeFileTarget target) {
        if (projectID.isEmpty() || !canOpenFileSidebar()) return;
        if (fileBrowser == null) openFiles(".");
        fileBrowser.select(target);
    }

    private NativeFileData loadBinary(Client captured, String path) throws Exception {
        if (!NativeFileData.allowedPath(path)) throw new IOException("Invalid file API path");
        if (captured == null) throw new IOException("No file server configured");
        JSONObject response = new JSONObject(captured.request("GET", path, "", "", ""));
        return NativeFileData.response(response);
    }

    private int previewEdge() {
        return Math.min(2048, Math.max(getResources().getDisplayMetrics().widthPixels, getResources().getDisplayMetrics().heightPixels));
    }

    private NativeImagePreview showImagePreview(String name, Runnable download) {
        closeImagePreview();
        NativeImagePreview preview = new NativeImagePreview(ui, name, download);
        imagePreview = preview;
        preview.setOnDismissListener(dialog -> { if (imagePreview == preview) imagePreview = null; });
        preview.show();
        return preview;
    }

    private void previewLocalImage(Attachment file) {
        previewImage(NativeImageResource.local(file.name, file.id, file.file));
    }

    private void previewImage(NativeImageResource resource) {
        if (resource == null) { toast(new IOException(tr("File unavailable", "文件不可用"))); return; }
        final int session = authEpoch;
        final Client captured = client;
        NativeImagePreview preview = showImagePreview(resource.name, () -> {
            if (resource.local == null && !NativeFileData.inlineImage(resource.source) && !NativeFileData.toolImagePath(resource.source)) {
                if (!resource.downloadSource.isEmpty()) { downloadFile(resource.downloadSource, resource.name); return; }
                Uri uri = Uri.parse(resource.source);
                if (uri.getPath().endsWith("/file")) {
                    Uri.Builder original = uri.buildUpon().clearQuery();
                    for (String key : uri.getQueryParameterNames()) if (!key.equals("image") && !key.equals("download")) original.appendQueryParameter(key, uri.getQueryParameter(key));
                    downloadFile(original.appendQueryParameter("download", "1").build().toString(), resource.name);
                } else downloadFile(resource.source, resource.name);
                return;
            }
            if (downloading) return;
            downloading = true;
            downloadNotice("Downloading {name}…", "name", resource.name);
            int token = generation, request = ++downloadRequest;
            io.execute(() -> {
                try {
                    NativeFileData data = resource.read(path -> loadBinary(captured, path));
                    post(token, () -> {
                        if (session != authEpoch || request != downloadRequest) return;
                        downloading = false; chooseDownload(data, resource.name, session);
                    });
                } catch (Exception error) { post(token, () -> {
                    if (session != authEpoch || request != downloadRequest) return;
                    downloading = false; downloadFailed(resource.name, error);
                }); }
            });
        });
        final int selected = selectionEpoch;
        preview.content.reload = () -> {
            if (!destroyed && user != null && session == authEpoch && selected == selectionEpoch && preview.isShowing())
                resource.load(fileImages, preview.content.image, previewEdge(), preview.completion());
        };
        preview.content.reload.run();
    }

    private void closeImagePreview() {
        NativeImagePreview preview = imagePreview;
        imagePreview = null;
        if (preview != null) preview.dismiss();
    }

    private void downloadFile(String path, String name) {
        if (downloading) return;
        if (!NativeFileData.allowedPath(path) || client == null) { downloadFailed(name, new IOException("File unavailable")); return; }
        chooseDownload(new PendingDownload(null, name, path, client, authEpoch), "application/octet-stream");
    }

    private void closeActiveDownload() {
        // Detach before closing: the IO worker can finish while the UI cancels.
        spoolnet.ProjectFiles transfer = activeDownload.getAndSet(null);
        if (transfer != null) transfer.close();
    }

    private void chooseDownload(NativeFileData file, String name, int session) {
        chooseDownload(new PendingDownload(file, name, "", null, session), file.mediaType);
    }

    private void chooseDownload(PendingDownload selected, String mediaType) {
        if (selected.session != authEpoch || downloading || destroyed || !foreground) return;
        String filename = selected.name.replaceAll("[\\\\/\\p{Cntrl}]", "_");
        if (filename.isEmpty()) filename = "attachment";
        pendingDownload = new PendingDownload(selected.file, filename, selected.path, selected.client, selected.session);
        downloading = true;
        try {
            startActivityForResult(new Intent(Intent.ACTION_CREATE_DOCUMENT).addCategory(Intent.CATEGORY_OPENABLE)
                    .setType(mediaType).putExtra(Intent.EXTRA_TITLE, filename), SAVE_FILE);
        } catch (RuntimeException error) {
            pendingDownload = null;
            downloading = false;
            downloadFailed(filename, error);
        }
    }

    private void downloadNotice(String key, Object... values) {
        if (downloadToast != null) downloadToast.cancel();
        downloadToast = Toast.makeText(this, NativeText.translate(key, locale(), values), Toast.LENGTH_LONG);
        downloadToast.show();
    }

    private void downloadFailed(String name, Throwable error) {
        String detail = error.getMessage();
        if (detail == null || detail.isEmpty()) detail = NativeText.translate("Request failed", locale());
        downloadNotice("Could not download {name}: {error}", "name", name, "error", detail);
    }

    private void openMessageLink(String address) {
        if (destroyed || !foreground || user == null) return;
        NativeFileTarget file = NativeFileTarget.parse(address);
        if (file != null) {
            if (!projectID.isEmpty()) openFile(file);
        } else {
            String url = NativeWebSession.webURL(address);
            if (url == null) openExternalLink(address);
            else if (fileBrowser != null) fileBrowser.openWeb(url);
            else openFiles(".", true, null, url);
        }
    }

    private void openExternalLink(String address) {
        if (destroyed || !foreground || user == null) return;
        // Web anchors hand off on the user's click, without an extra in-app modal.
        dispatchExternal(address);
    }

    private void openBrowser(String address) {
        if (!OriginPolicy.isExternalWebURL(address)) return;
        dispatchExternal(address);
    }

    private void dispatchExternal(String address) {
        if (destroyed || !foreground || !NativeExternalLink.allowed(address)) return;
        try {
            startActivity(
                    new Intent(Intent.ACTION_VIEW, Uri.parse(address).normalizeScheme())
                            .addCategory(Intent.CATEGORY_BROWSABLE));
        } catch (ActivityNotFoundException e) {
            toast(e);
        }
    }

    private AdbShare adbShare() {
        if (adbShare != null) return adbShare;
        AdbSession session = adbSessions.computeIfAbsent(serverProfiles.selected, key -> new AdbSession(serverProfiles.active()));
        return adbShare = session.share;
    }

    private void selectAdbSession() {
        AdbSession session = adbSessions.get(serverProfiles.selected);
        adbShare = session == null ? null : session.share;
        adbAvailability = null;
        adbPermissionSession = -1;
    }

    private void removeAdbSession(ServerProfiles.Server server) {
        AdbSession session = adbSessions.get(server.id);
        if (session == null) return;
        session.share.stop();
        session.discovery.close();
        adbSessions.remove(server.id);
        if (adbShare == session.share) adbShare = null;
    }

    /** Owns its server, login and discovery independently of the visible workspace. */
    private final class AdbSession implements AdbShareService.Controls {
        final ServerProfiles.Server server;
        final AdbDiscovery discovery, qrDiscovery;
        final AdbShare share;
        final AdbQrPairing qr;
        final Map<String, Runnable> qrDismissals = new HashMap<>();
        String account = "";

        AdbSession(ServerProfiles.Server server) {
            this.server = server;
            if (adbResolver == null) adbResolver = new AdbDiscovery.Resolver(MainActivity.this);
            discovery = new AdbDiscovery(adbResolver);
            qrDiscovery = new AdbDiscovery(adbResolver);
            share = new AdbShare(new AdbShare.Host() {
                public void port(boolean pairing, java.util.function.IntConsumer found) {
                    discovery.find(pairing ? AdbDiscovery.PAIRING : AdbDiscovery.CONNECT, found);
                }
                public void cancelDiscovery() { discovery.close(); }
                private AdbShare.Link open(String code, String invitation, int port, AdbShare.Events events) throws Exception {
                    ConnectionRouter.Session login = login();
                    Client captured = transport();
                    if (captured == null || login == null) throw new IOException("Not connected");
                    String auth = new JSONObject(login.json).getString("csrf");
                    spoolnet.EventListener listener = (kind, data) -> {
                        String value = "", text = "";
                        try {
                            JSONObject fields = new JSONObject(data);
                            value = fields.optString(kind.equals("ready") ? "serial" : kind.equals("state") ? "state" : "code");
                            text = fields.optString("message");
                        } catch (Exception ignored) {}
                        final String first = value, second = text;
                        main.post(() -> {
                            if (invitation != null) {
                                if (kind.equals("paired")) qrDismissals.remove(invitation);
                                else if (kind.equals("closed")) dismissQr(invitation);
                            }
                            if (!destroyed) events.event(kind, first, second);
                        });
                    };
                    spoolnet.ADBStream stream = invitation != null ? captured.pairADBInvitation(auth, invitation, port, listener)
                            : code != null ? captured.pairADB(auth, code, port, listener)
                            : captured.shareADB(auth, adbDeviceKey(), port, listener);
                    return () -> {
                        if (invitation != null) dismissQr(invitation);
                        try { streamCloser.execute(stream::close); }
                        catch (java.util.concurrent.RejectedExecutionException ignored) { stream.close(); }
                    };
                }
                public AdbShare.Link share(int port, AdbShare.Events events) throws Exception { return open(null, null, port, events); }
                public AdbShare.Link pair(String code, int port, AdbShare.Events events) throws Exception { return open(code, null, port, events); }
                public AdbShare.Link pairInvitation(String id, int port, AdbShare.Events events) throws Exception { return open(null, id, port, events); }
                public void availability(java.util.function.Consumer<String> result) {
                    ConnectionRouter.Session login = login();
                    Client captured = transport();
                    if (captured == null || login == null) {
                        if (available()) probeServer(server, true);
                        result.accept(null); return;
                    }
                    try {
                        String auth = new JSONObject(login.json).getString("csrf");
                        readAdbAvailability(captured, auth, () -> currentLogin(captured, auth), result);
                    } catch (Exception error) { result.accept(null); }
                }
                public void later(Runnable task, long millis) { main.postDelayed(task, millis); }
                public void cancel(Runnable task) { main.removeCallbacks(task); }
                public long now() { return android.os.SystemClock.elapsedRealtime(); }
                public double random() { return Math.random(); }
            }, this::changed);
            qr = new AdbQrPairing(new AdbQrPairing.Host() {
                public Runnable create(java.util.function.Consumer<AdbQrPairing.Ticket> result) {
                    Client captured = transport();
                    ConnectionRouter.Session login = login();
                    if (captured == null || login == null) { result.accept(null); return () -> {}; }
                    java.util.concurrent.atomic.AtomicBoolean cancelled = new java.util.concurrent.atomic.AtomicBoolean();
                    try {
                        String auth = new JSONObject(login.json).getString("csrf"), loc = locale();
                        JSONObject body = object("device", adbDeviceKey(), "name", android.os.Build.MODEL, "sequence", nextAdbPairingSequence());
                        io.execute(() -> {
                            if (cancelled.get()) return;
                            AdbQrPairing.Ticket created = null;
                            try {
                                JSONObject value = (JSONObject) request(captured, "/adb/pairings", body, auth, loc);
                                created = new AdbQrPairing.Ticket(value.getString("id"), value.getString("service"), value.getLong("remaining_ms"));
                            } catch (Exception ignored) {}
                            final AdbQrPairing.Ticket ticket = created;
                            main.post(() -> {
                                // 优先用当前仍属于同一次登录的路由撤销；否则使用发起时的路由。
                                if (ticket != null) qrDismissals.put(ticket.id, () -> {
                                    Client route = transport();
                                    Client target = currentLogin(route, auth) && route != null ? route : captured;
                                    try { io.execute(() -> {
                                        try { request(target, "/adb/pairings/" + ticket.id, object(), auth, loc); }
                                        catch (Exception ignored) {}
                                    }); } catch (java.util.concurrent.RejectedExecutionException ignored) {}
                                });
                                result.accept(ticket);
                            });
                        });
                    } catch (Exception error) { result.accept(null); }
                    return () -> cancelled.set(true);
                }
                public void dismiss(AdbQrPairing.Ticket ticket) { dismissQr(ticket.id); }
                public void discover(String service, long timeout, java.util.function.IntConsumer found) {
                    qrDiscovery.find(AdbDiscovery.PAIRING, service, timeout, found);
                }
                public void cancelDiscovery() { qrDiscovery.close(); }
                public void later(Runnable task, long millis) { main.postDelayed(task, millis); }
                public void cancel(Runnable task) { main.removeCallbacks(task); }
                public long now() { return android.os.SystemClock.elapsedRealtime(); }
                public void pair(AdbQrPairing.Ticket ticket, int port) {
                    if (!share.pairInvitation(ticket.id, port)) dismissQr(ticket.id);
                }
                public void waiting(boolean value) { share.qrPending(value); }
            });
        }

        private void dismissQr(String id) {
            Runnable dismiss = qrDismissals.remove(id);
            if (dismiss != null) dismiss.run();
        }

        private boolean available() {
            return !destroyed && server.enabled && serverProfiles.entries.contains(server);
        }

        private Client transport() {
            if (!available()) return null;
            if (server.id.equals(serverProfiles.selected)) return client;
            ServerRuntime runtime = serverRuntimes.get(server.id);
            return runtime == null || runtime.candidate == null ? null : runtime.candidate.client;
        }

        private ConnectionRouter.Session login() {
            if (!available()) return null;
            if (server.id.equals(serverProfiles.selected)) {
                if (user == null || routeLoginRequired || csrf.isEmpty() || !account.equals(user.optString("id"))) return null;
                return new ConnectionRouter.Session(account, object("csrf", csrf).toString());
            }
            ServerRuntime runtime = serverRuntimes.get(server.id);
            ConnectionRouter.Session login = runtime == null || runtime.candidate == null ? null : runtime.candidate.session;
            return login != null && account.equals(login.userID) ? login : null;
        }

        private boolean currentLogin(Client captured, String auth) {
            ConnectionRouter.Session login = login();
            if (transport() != captured || login == null) return false;
            try { return auth.equals(new JSONObject(login.json).optString("csrf")); }
            catch (Exception error) { return false; }
        }

        public void stop() { share.stop(); }
        public void pair(String code) { share.pair(code, 0); }
        public void foregroundUnavailable() { share.foregroundUnavailable(); }
        public void notificationUnavailable() { share.notificationUnavailable(); }

        private void changed() {
            if (qr != null && !share.canPair()) qr.stop();
            if (share.active()) {
                if (!AdbShareService.canNotify(MainActivity.this)) share.notificationUnavailable();
                else if (!AdbShareService.show(MainActivity.this, this, share, server.displayName(), locale())) share.foregroundUnavailable();
            } else AdbShareService.end(MainActivity.this, this);
            if (server.id.equals(serverProfiles.selected)) bindAdbSettings();
        }
    }

    private long nextAdbPairingSequence() {
        android.content.SharedPreferences prefs = getPreferences(MODE_PRIVATE);
        long sequence = prefs.getLong("adbPairingSequence", 0) + 1;
        prefs.edit().putLong("adbPairingSequence", sequence).apply();
        return sequence;
    }

    private String adbDeviceKey() {
        String key = getPreferences(MODE_PRIVATE).getString("adbDevice", "");
        if (key.matches("android-[0-9a-f]{16}")) return key;
        key = "android-" + UUID.randomUUID().toString().replace("-", "").substring(0, 16);
        getPreferences(MODE_PRIVATE).edit().putString("adbDevice", key).apply();
        return key;
    }

    /** Reports "" when sharing is available, the reason when it is not, null when the server did not answer. */
    private void readAdbAvailability(java.util.function.Consumer<String> result) {
        final Client captured = client;
        final int token = generation, session = authEpoch;
        final String auth = csrf;
        if (captured == null || user == null || routeLoginRequired || destroyed) { result.accept(null); return; }
        readAdbAvailability(captured, auth, () -> token == generation && session == authEpoch, result);
    }

    private void readAdbAvailability(Client captured, String auth, java.util.function.BooleanSupplier current,
                                     java.util.function.Consumer<String> result) {
        final String loc = locale();
        try {
            io.execute(() -> {
                String answer = null;
                try {
                    JSONObject value = (JSONObject) request(captured, "/adb", null, auth, loc);
                    answer = value.optBoolean("available") ? "" : value.optString("reason", "unavailable");
                } catch (ApiFailure error) {
                    if (error.status == 401 || error.status == 403) answer = "not_authorized";
                } catch (Exception ignored) {}
                final String reason = answer;
                main.post(() -> { if (!destroyed) result.accept(current.getAsBoolean() ? reason : null); });
            });
        } catch (java.util.concurrent.RejectedExecutionException ignored) {}
    }

    private void openAdbDialog() {
        if (adbDialog != null || !foreground || destroyed || user == null || client == null) return;
        captureDraft(); closeSettings(); closeDrawer(); closePeople();
        adbDialog = new NativeDialog(ui, ui.t("ADB bridge"), ui.t("Close"));
        adbDialog.actions.addView(adbDialog.presentation.quiet(adbDialog.ui.t("Close"), this::closeAdbDialog));
        adbSettings = new NativeAdbSettings(adbDialog.ui, this::startAdbShare, this::stopAdbShare,
                (code, port) -> { if (adbShare != null) adbShare.pair(code, port); });
        adbDialog.body.addView(adbSettings);
        adbDialog.setOnDismissListener(dialog -> {
            adbDialog = null; adbSettings = null;
            if (sidebar == null) main.removeCallbacks(adbPoll);
        });
        bindAdbSettings();
        adbDialog.show();
        refreshAdbAvailability();
    }

    private void closeAdbDialog() {
        if (adbDialog != null) adbDialog.dismiss();
    }

    private void refreshAdbAvailability() {
        main.removeCallbacks(adbPoll);
        if ((adbSettings == null && sidebar == null) || destroyed || Build.VERSION.SDK_INT < 30) return;
        if (foreground && !adbAvailabilityBusy) {
            adbAvailabilityBusy = true;
            final int session = authEpoch;
            readAdbAvailability(reason -> {
                adbAvailabilityBusy = false;
                if (session != authEpoch) return;
                // An unanswered poll keeps what the server last said.
                if (reason != null || client == null) adbAvailability = reason;
                bindAdbSettings();
            });
        }
        main.postDelayed(adbPoll, 5000);
    }

    private void bindAdbSettings() {
        if (adbSettings != null) adbSettings.bind(adbShare(), adbAvailability, Build.VERSION.SDK_INT >= 30);
        if (sidebar != null) bindSidebarAdb(sidebar);
    }

    private void bindSidebarAdb(NativeSidebar target) {
        boolean active = adbShare != null && adbShare.phase != AdbShare.Phase.IDLE;
        boolean available = Build.VERSION.SDK_INT >= 30 && !"disabled".equals(adbAvailability)
                && (active || adbAvailability != null && !adbAvailability.equals("not_authorized"));
        target.adb(available, adbShare == null ? "IDLE" : adbShare.phase.name(),
                adbShare == null ? "" : NativeAdbSettings.status(adbShare, locale()), this::openAdbDialog);
    }

    private boolean canStartAdbShare() {
        return Build.VERSION.SDK_INT >= 30 && foreground && !destroyed && client != null
                && user != null && !routeLoginRequired && !csrf.isEmpty() && "".equals(adbAvailability);
    }

    private void startAdbShare(int port) {
        if (!canStartAdbShare()) return;
        if (Build.VERSION.SDK_INT >= 33 && checkSelfPermission(android.Manifest.permission.POST_NOTIFICATIONS) != android.content.pm.PackageManager.PERMISSION_GRANTED) {
            if (voicePermissionPending || adbPermissionSession != -1) return;
            adbPermissionPort = port;
            adbPermissionSession = authEpoch;
            requestPermissions(new String[] {android.Manifest.permission.POST_NOTIFICATIONS}, ADB_NOTIFICATION_PERMISSION);
            return;
        }
        if (AdbShareService.canNotify(this)) beginAdbShare(port);
        else adbShare().notificationUnavailable();
    }

    @Override public void onRequestPermissionsResult(int requestCode, String[] permissions, int[] grantResults) {
        super.onRequestPermissionsResult(requestCode, permissions, grantResults);
        if (requestCode == NativePush.PERMISSION) {
            boolean granted = grantResults.length == 1 && grantResults[0] == android.content.pm.PackageManager.PERMISSION_GRANTED;
            pushPermissionPending = false;
            if (granted) getPreferences(MODE_PRIVATE).edit().remove("push_permission_blocked").apply();
            else if (grantResults.length > 0 && Build.VERSION.SDK_INT >= 33) {
                boolean rationale = shouldShowRequestPermissionRationale(android.Manifest.permission.POST_NOTIFICATIONS);
                // A dismissed first prompt can report denial without setting the rationale bit.
                boolean blocked = !rationale && pushPermissionHadRationale;
                getPreferences(MODE_PRIVATE).edit().putBoolean("push_permission_blocked", blocked).apply();
                if (blocked) Toast.makeText(this, pushString(R.string.push_denied), Toast.LENGTH_LONG).show();
            }
            pushPermissionHadRationale = false;
            syncPushSubscriptions();
            return;
        }
        if (requestCode == MEETING_PERMISSION) {
            Runnable attempt = meetingPermission; meetingPermission = null;
            if (attempt != null) attempt.run();
            return;
        }
        if (requestCode == VOICE_RECORD_PERMISSION) {
            NativeGoalRequest origin = voicePermission;
            voicePermission = null;
            voicePermissionPending = false;
            // The permission dialog interrupts the gesture. Only a fresh press can begin recording.
            if (voiceMode && origin == voiceInputScope && voiceInputCurrent()
                    && (grantResults.length != 1 || grantResults[0] != android.content.pm.PackageManager.PERMISSION_GRANTED)) {
                goalError = ui.t("Microphone access was denied");
            }
            updateComposer();
            return;
        }
        if (requestCode != ADB_NOTIFICATION_PERMISSION) return;
        int session = adbPermissionSession, port = adbPermissionPort;
        adbPermissionSession = -1;
        updateComposer();
        if (session != authEpoch || !canStartAdbShare()) return;
        if (grantResults.length != 0 && grantResults[0] == android.content.pm.PackageManager.PERMISSION_GRANTED
                && AdbShareService.canNotify(this)) beginAdbShare(port);
        else adbShare().notificationUnavailable();
    }

    private void stopAdbShare() {
        adbPermissionSession = -1;
        if (adbShare != null) adbShare.stop();
    }

    private boolean sharingAdb(String serverID) {
        AdbSession session = adbSessions.get(serverID);
        return session != null && session.share.active();
    }

    private void beginAdbShare(int port) {
        AdbShare share = adbShare();
        AdbSession session = adbSessions.get(serverProfiles.selected);
        session.account = user.optString("id");
        share.start(port);
        if (share.canPair()) session.qr.start();
    }

    private void back() {
        if (voiceRecorder != null && voiceMode) {
            cancelVoiceTake();
            return;
        }
        if (adbDialog != null) {
            closeAdbDialog();
            return;
        }
        if (desktopDialog != null) {
            closeDesktop();
            return;
        }
        if (ui.activePopover != null) {
            ui.dismissMenus();
            return;
        }
        if (appearanceDialog != null) {
            closeAppearance();
            return;
        }
        if (pushSettingsDialog != null) {
            pushSettingsDialog.dismiss();
            return;
        }
        if (settingsOpen) {
            closeSettings();
            return;
        }
        if (peoplePanel != null) {
            closePeople();
            return;
        }
        if (drawer != null) {
            if (fileBrowser != null && fileBrowser.webBack()) return;
            closeDrawer();
            return;
        }
        if (!chatID.isEmpty()) {
            newChat(projectID);
            return;
        }
        finish();
    }

    // API 33+ uses the OnBackInvokedDispatcher registered in onCreate.
    @SuppressLint("GestureBackNavigation")
    @Override
    public void onBackPressed() {
        back();
    }

    @Override
    public void onConfigurationChanged(Configuration config) {
        super.onConfigurationChanged(config);
        refreshLocalPresentation();
    }

    @Override
    protected void onStart() {
        super.onStart();
        foreground = true;
        if (ui != null && (historyContent != null || markwonHistory != null)) renderChat();
        NativePush.listener = pushListener;
        syncPushSubscriptions();
        openPushReturn();
        meetingCapture.observe(meetingListener);
        if (projectPluginWindow instanceof NativeMeetingWindow window) window.foreground();
        bindMeetingLogin();
        updateMeetingIndicators();
        openNotificationMeeting();
        if (relayDiscovery != null) relayDiscovery.refresh();
        monitor.setActive(settingsOpen);
        recovery.setActive(true);
        // Network callbacks remain registered in the background. Returning alone
        // must not retire healthy Relay connections, including the ADB tunnel.
        main.post(connectionRetry);
        resumeServerFeeds();
        refreshServerConnections(false, true);
        if (user != null && !routeLoginRequired) {
            resumeWorkspace(true);
            if (workspaceData != null) bindWorkspaceData(false);
            startChat();
            updateHistoryLoading();
            if (!inbox.active.isEmpty() && peoplePanel == null && !settingsOpen) openPeople(inbox.active);
        }
        if (composer != null && remoteAgents != null) updateComposer();
    }

    @Override protected void onResume() {
        super.onResume();
        if (typographyPreferences != null) typographyPreferences.refresh();
        if (appearancePreferences != null) appearancePreferences.refresh();
        if (themeLibrary != null) themeLibrary.refresh();
        if (appearanceSystem != null) appearanceSystem.refresh();
        refreshTypographySnapshot();
        refreshPushSettings();
    }

    @Override public void onWindowFocusChanged(boolean focused) {
        super.onWindowFocusChanged(focused);
        updatePushView();
        if (focused) { readSessionNotification(); resumeWorkspace(); openPushReturn(); openNotificationMeeting(); }
        else if (voiceRecorder != null) {
            stopVoiceCapture();
            updateComposer();
        }
    }

    @Override
    protected void onStop() {
        if (remoteAgents != null) remoteAgents.suspend();
        foreground = false;
        if (ui != null) ui.intelligentUI.reset();
        cancelACPPreparation();
        suspendAgentConfigDirectory();
        suspendPermissionReads();
        updatePushView();
        main.removeCallbacks(pushRefresh);
        meetingCapture.remove(meetingListener);
        closeLocalRecordings();
        if (projectPluginWindow instanceof NativeMeetingWindow window) window.background();
        if (voiceRecorder != null) {
            stopVoiceCapture();
            updateComposer();
        }
        if (voicePlayer != null) voicePlayer.stopAll();
        finishFederation();
        closeChatMenu();
        closeSubagentsPanel();
        if (relayDiscovery != null) relayDiscovery.close();
        // Active ADB shares still need the result, including a route replacement or login expiry.
        if (!sharingAdb(serverProfiles.selected)) {
            if (connectionRouter != null) connectionRouter.cancel();
            if (routeSelecting) { client = null; connected = false; connecting = false; busy = false; }
            routeSelecting = false;
        }
        for (Map.Entry<String, ServerRuntime> entry : serverRuntimes.entrySet()) {
            ServerRuntime runtime = entry.getValue();
            if (runtime.federationSignIn != null) {
                runtime.federationSignIn = null;
                if (entry.getKey().equals(serverProfiles.selected)) sessionCheckBusy = false;
            }
            // Pause REST polling, retaining all servers' workspace sockets and
            // their retry/watchdog state just like the selected server.
            if (runtime.feed != null) {
                if (runtime.feed.data != null) { runtime.feed.data.stop(); runtime.feed.data = null; }
                if (runtime.feed.events != null) runtime.feed.events.visibility(false);
            }
            if (sharingAdb(entry.getKey())) continue;
            if (runtime.selecting && runtime.feed == null) runtime.candidate = null;
            runtime.router.cancel(); runtime.selecting = false;
        }
        main.removeCallbacks(serverRefresh);
        // The explicit SAF round trip pauses capture and retains this view's token.
        // Other background transitions still close the desktop immediately.
        if (desktopDialog == null || !desktopDialog.documents.waiting()) closeDesktop();
        if (projectUpload != null && !projectUpload.waiting()) projectUpload.cancel();
        if (fileBrowser != null) fileBrowser.deactivate();
        if (historyScroll != null) historyScroll.suspend();
        if (markwonHistory != null) markwonHistory.stopScroll();
        if (ui != null) ui.dismissMenus();
        monitor.setActive(false);
        recovery.setActive(false);
        main.removeCallbacks(connectionRetry);
        closeImagePreview();
        detachPeople();
        suspendStreams();
        super.onStop();
    }

    @Override
    protected void onDestroy() {
        if (chatPresentation != null) { chatPresentation.close(); chatPresentation = null; }
        if (typographySubscription != null) typographySubscription.close();
        if (appearanceSubscription != null) appearanceSubscription.close();
        if (themeLibrarySubscription != null) themeLibrarySubscription.close();
        NativeThemeDocuments.close(this);
        if (appearanceSystem != null) appearanceSystem.close();
        if (ui != null) ui.intelligentUI.reset();
        suspendAgentConfigDirectory();
        suspendPermissionReads();
        if (NativePush.listener == pushListener) NativePush.listener = null;
        if (pushSettingsDialog != null) {
            pushSettingsDialog.setOnDismissListener(null);
            pushSettingsDialog.dismiss();
            pushSettingsDialog = null;
        }
        closeProjectPlugin();
        if (remoteAgents != null) remoteAgents.reset();
        resetVoiceInput();
        closeVoiceQueueEditor();
        resetVoicePlayer();
        discardVoiceSends();
        for (String id : new ArrayList<>(serverWorkspaces.keySet())) discardServerWorkspace(id);
        closeChatMenu();
        closeSubagentsPanel();
        clearSidebarPreparation();
        if (devicePairingDialog != null) devicePairingDialog.dismiss();
        if (appUpdates != null) appUpdates.close();
        closeDesktop();
        setDesktopAvailable(false);
        for (AdbSession session : new ArrayList<>(adbSessions.values())) session.share.stop();
        closeAdbDialog();
        for (AdbSession session : adbSessions.values()) session.discovery.close();
        adbSessions.clear();
        if (fileBrowser != null) fileBrowser.deactivate();
        closeProjectUpload();
        fileBrowser = null;
        destroyed = true;
        if (fileState != null) fileState.closeWeb();
        if (historyScroll != null) historyScroll.dispose();
        if (transcriptViewport != null) transcriptViewport.dispose();
        if (markwonHistory != null) markwonHistory.dispose();
        ++generation;
        for (ServerRuntime runtime : serverRuntimes.values()) { stopServerFeed(runtime); runtime.router.stop(); }
        monitor.stop();
        recovery.stop();
        dismissSettingsDialog();
        if (appearanceDialog != null) { appearanceDialog.dismiss(); appearanceDialog = null; }
        closeAvatarPicker();
        closeImagePreview();
        detachPeople();
        stopStreams();
        main.removeCallbacksAndMessages(null);
        if (networkCallback != null) connectivity.unregisterNetworkCallback(networkCallback);
        if (relayDiscovery != null) relayDiscovery.close();
        Client captured = client;
        final boolean routed = connectionRouter != null;
        client = null;
        connectionWorker.execute(
                () -> {
                    if (captured != null && !routed)
                        try {
                            captured.close();
                        } catch (Exception ignored) {
                        }
                });
        connectionWorker.shutdown();
        httpsWorker.shutdown();
        io.shutdown();
        workspaceWorker.shutdown();
        workspaceSocketWorker.shutdown();
        workspaceProbeWorker.shutdown();
        streamCloser.shutdown();
        payloadWorker.shutdown();
        diagnostics.shutdown();
        avatarImages.clear();
        fileImages.clear();
        pendingDownload = null;
        closeActiveDownload();
        if (downloadToast != null) downloadToast.cancel();
        // Revoked image reads skip their work; let queued animation-surface cleanup finish.
        imageWorker.shutdown();
        syntax.close();
        codeWorker.shutdown();
        super.onDestroy();
    }
}
