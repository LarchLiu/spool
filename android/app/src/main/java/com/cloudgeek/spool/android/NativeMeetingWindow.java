package com.cloudgeek.spool.android;

import android.app.AlertDialog;
import android.app.Dialog;
import android.graphics.Insets;
import android.media.MediaPlayer;
import android.os.Build;
import android.os.Handler;
import android.os.Looper;
import android.text.Editable;
import android.text.TextWatcher;
import android.view.Gravity;
import android.view.View;
import android.view.Window;
import android.view.WindowInsets;
import android.widget.Button;
import android.widget.EditText;
import android.widget.FrameLayout;
import android.widget.ImageView;
import android.widget.LinearLayout;
import android.widget.RadioButton;
import android.widget.RadioGroup;
import android.widget.ScrollView;
import android.widget.SeekBar;
import android.widget.TextView;
import android.window.OnBackInvokedCallback;
import android.window.OnBackInvokedDispatcher;
import java.io.File;
import java.text.DateFormat;
import java.util.ArrayList;
import java.util.Date;
import java.util.HashSet;
import java.util.List;
import java.util.Locale;
import java.util.Set;
import java.util.concurrent.Executor;
import java.util.function.Consumer;
import java.util.function.Supplier;
import org.json.JSONArray;
import org.json.JSONObject;

/** Native archive/detail page. The recorder and durable uploader outlive this window. */
final class NativeMeetingWindow extends Dialog {
    interface Record { void start(String title, Consumer<Exception> failed); }
    private final NativeUi ui;
    private final String projectName;
    private final NativeMeetingSpool.Scope scope;
    private final NativeMeetingCapture capture;
    private final Supplier<NativeMeetingNetwork.Login> login;
    private final NativeMeetingApi.Open openAPI;
    private final Record record;
    private final Consumer<String> openChat;
    private final Executor io;
    private final Handler main = new Handler(Looper.getMainLooper());
    private final FrameLayout viewport, content;
    private final LinearLayout detailLayout, mainContent, body, controls;
    private LinearLayout captureCard;
    private final ScrollView scroll, inspectorScroll;
    private final LinearLayout inspectorBody;
    private NativeDrawer archiveDrawer, inspectorDrawer;
    private LinearLayout archiveBody;
    private LoadNotice archiveNotice;
    private final TextView notice;
    private final LoadNotice remoteNotice;
    private final NativeUi.IconButton archiveButton, inspectorButton;
    private boolean wideInspector;
    private Boolean inspectorOpen;
    private TextView inspectorDuration, inspectorUploaded;
    private String inspectorContents = "";
    private final Button start;
    private final Runnable changed = this::captureChanged;
    private final Runnable poll = this::load;
    private final Runnable tick = this::tick;
    private final Runnable waveformTick = this::updateWaveform;
    private JSONArray meetings = new JSONArray();
    private JSONObject detail, notes;
    private NativeMeetingDetail.State detailState;
    private static final int TRANSCRIPT_PAGE_SIZE = 40;
    private record DraftSuggestion(String chat, int index, String title, String description) {}
    private final Set<DraftSuggestion> savedDrafts = new HashSet<>();
    private AlertDialog child;
    private boolean inBackground, loadedArchive, openInitialArchive = true;
    private String selected = "", localToken = "", tab = "transcript", filter = "", speaker = "";
    private String error = "", loadError = "", notesError = "", notesSubmitError = "";
    private boolean loadFailed;
    private String requestedNotesChat = "", replacedNotesChat = "", deniedNotesChat = "";
    private boolean canRecord, canManageRecordings = true, closed, mutating, loading, startingNotes, dragging, queuedRender;
    private AlertDialog notesPicker, draftEditor, recordingPrompt;
    private DraftSuggestion editingDraft;
    private OnBackInvokedCallback backCallback;
    private EditText search;
    private int navigation, audioEpoch, transcriptPage;
    private TextView timer, captureStatus, uploaded, playbackTime;
    private final View controlDivider;
    private NativeMeetingWaveform waveform;
    private Button playButton;
    private SeekBar seek;
    private final ArrayList<TextView> timestamps = new ArrayList<>();
    private MediaPlayer player;
    private NativeMeetingApi playbackWire, apiWire, notesEligibilityWire;
    private File audioFile;
    private long playOffset, playPosition, playEnd, playSeq, pendingPlayPosition;
    private boolean audioLoading, audioSeeking, playing;

    NativeMeetingWindow(NativeUi ui, NativeMeetingSpool.Scope scope, NativeMeetingCapture capture, String name,
                        Supplier<NativeMeetingNetwork.Login> login, Executor io, Record record, Consumer<String> openChat, String initialID) {
        this(ui, scope, capture, name, login, io, record, openChat, initialID, NativeMeetingNetwork::new);
    }
    NativeMeetingWindow(NativeUi ui, NativeMeetingSpool.Scope scope, NativeMeetingCapture capture, String name,
                        Supplier<NativeMeetingNetwork.Login> login, Executor io, Record record, Consumer<String> openChat,
                        String initialID, NativeMeetingApi.Open openAPI) {
        super(ui.context);
        this.ui = ui; this.projectName = name; this.scope = scope; this.capture = capture;
        this.login = login; this.io = io; this.record = record; this.openChat = openChat; this.openAPI = openAPI;
        requestWindowFeature(Window.FEATURE_NO_TITLE);
        LinearLayout root = ui.column(); root.setBackgroundColor(ui.surface);
        viewport = new FrameLayout(ui.context);
        viewport.setOnApplyWindowInsetsListener((view, insets) -> {
            if (Build.VERSION.SDK_INT >= 30) {
                Insets safe = insets.getInsets(WindowInsets.Type.systemBars() | WindowInsets.Type.displayCutout() | WindowInsets.Type.ime());
                view.setPadding(safe.left, safe.top, safe.right, safe.bottom);
            } else view.setPadding(insets.getSystemWindowInsetLeft(), insets.getSystemWindowInsetTop(), insets.getSystemWindowInsetRight(), insets.getSystemWindowInsetBottom());
            return insets;
        });
        archiveButton = ui.icon("menu", 17, ui.t("meetings.archive"), this::toggleArchive);
        archiveButton.setTooltipText(ui.t("meetings.archive"));
        NativeProjectPluginToolbar header = new NativeProjectPluginToolbar(ui,
                archiveButton, "audio_lines", ui.t("meetings.title"), name);
        String recordLabel = ui.t("meetings.record");
        start = ui.button(recordLabel, false, this::promptRecording);
        start.setContentDescription(recordLabel);
        start.setTooltipText(recordLabel);
        start.setTextColor(ui.notificationFailed);
        start.setBackground(ui.states(ui.elevated, 8, ui.borderStrong, ui.controlActive, ui.elevated));
        ui.setButtonIcon(start, "mic", 15, false);
        LinearLayout.LayoutParams recordBounds = new LinearLayout.LayoutParams(-2, ui.dp(34));
        recordBounds.setMarginEnd(ui.dp(4));
        start.setPadding(ui.dp(10), 0, ui.dp(10), 0);
        header.addView(start, recordBounds);
        inspectorButton = ui.icon("files", 17, ui.t("meetings.details"), this::toggleInspector);
        inspectorButton.setTooltipText(ui.t("meetings.details"));
        header.addView(inspectorButton);
        header.addView(ui.icon("close", 17, ui.t("Close"), this::dismiss));
        root.addView(header, new LinearLayout.LayoutParams(-1, ui.dp(56))); root.addView(ui.divider());
        content = new FrameLayout(ui.context);
        detailLayout = ui.row();
        mainContent = ui.column();
        detailLayout.addView(mainContent, new LinearLayout.LayoutParams(0, -1, 1));
        content.addView(detailLayout, new FrameLayout.LayoutParams(-1, -1));
        root.addView(content, new LinearLayout.LayoutParams(-1, 0, 1));
        inspectorScroll = new ScrollView(ui.context);
        inspectorScroll.setFillViewport(true);
        inspectorBody = ui.padded(16, 12);
        inspectorScroll.addView(inspectorBody);
        content.addOnLayoutChangeListener((view, left, top, right, bottom, oldLeft, oldTop, oldRight, oldBottom) -> {
            if (right - left == oldRight - oldLeft) return;
            boolean wide = right - left > ui.dp(940);
            if (wide != wideInspector) { wideInspector = wide; updateInspector(); }
            positionRecordingControls();
        });
        remoteNotice = new LoadNotice(mainContent); notice = addNotice(mainContent);
        scroll = new ScrollView(ui.context); scroll.setFillViewport(true);
        body = ui.column(); body.setPadding(ui.dp(16), ui.dp(8), ui.dp(16), ui.dp(20));
        body.setFocusableInTouchMode(true);
        body.setDescendantFocusability(LinearLayout.FOCUS_BEFORE_DESCENDANTS);
        scroll.addView(body); mainContent.addView(scroll, new LinearLayout.LayoutParams(-1, 0, 1));
        controlDivider = ui.divider(); mainContent.addView(controlDivider);
        controls = ui.row(); controls.setGravity(Gravity.CENTER);
        controls.setPadding(ui.dp(12), ui.dp(8), ui.dp(12), ui.dp(8)); mainContent.addView(controls);
        viewport.addView(root, new FrameLayout.LayoutParams(-1, -1));
        setContentView(viewport); setCanceledOnTouchOutside(false);
        Window window = getWindow();
        if (window != null) {
            window.setBackgroundDrawableResource(android.R.color.transparent);
            if (Build.VERSION.SDK_INT >= 30) window.setDecorFitsSystemWindows(false);
            window.getDecorView().setSystemUiVisibility(ui.dark ? 0 : View.SYSTEM_UI_FLAG_LIGHT_STATUS_BAR | View.SYSTEM_UI_FLAG_LIGHT_NAVIGATION_BAR);
        }
        NativeMeetingCapture.Snapshot live = local();
        if (live != null) { localToken = live.token(); selected = live.id(); } else selected = initialID;
    }
    private TextView addNotice(LinearLayout parent) {
        TextView view = ui.text("", 13, ui.muted); view.setPadding(ui.dp(16), ui.dp(8), ui.dp(16), ui.dp(8));
        view.setAccessibilityLiveRegion(View.ACCESSIBILITY_LIVE_REGION_POLITE); parent.addView(view);
        return view;
    }
    private final class LoadNotice {
        private final LinearLayout row = ui.row();
        private final TextView message = ui.text("", 13, ui.muted);
        private final Button retry = button(ui.t("Retry"), "", NativeMeetingWindow.this::load);
        LoadNotice(LinearLayout parent) {
            row.setPadding(ui.dp(16), ui.dp(8), ui.dp(12), ui.dp(8));
            message.setAccessibilityLiveRegion(View.ACCESSIBILITY_LIVE_REGION_POLITE);
            row.addView(message, new LinearLayout.LayoutParams(0, -2, 1));
            row.addView(retry);
            parent.addView(row, new LinearLayout.LayoutParams(-1, -2));
        }
        void update(String text, boolean failed) {
            message.setText(text);
            row.setVisibility(text.isEmpty() ? View.GONE : View.VISIBLE);
            retry.setVisibility(failed ? View.VISIBLE : View.GONE);
            retry.setEnabled(!loading && !mutating);
        }
    }
    private boolean mayStartRecording() {
        NativeMeetingNetwork.Login auth = login.get();
        return !closed && !inBackground && (!isDetail() || archiveDrawer != null)
                && canRecord && !capture.busyOnDevice() && auth != null && auth.matches(scope);
    }
    private void promptRecording() {
        if (recordingPrompt != null || !mayStartRecording()) return;
        recordingPrompt = prompt(ui.t("meetings.record"), "", title -> {
            if (recordingPrompt == null || !recordingPrompt.isShowing() || !mayStartRecording()) return;
            record.start(title.isEmpty() ? ui.t("meetings.meeting") : title, e -> {
                if (!closed) showError(e);
            });
        });
    }
    @Override public void show() {
        super.show();
        Window window = getWindow();
        if (window != null) window.setLayout(-1, -1);
        if (Build.VERSION.SDK_INT >= 33 && backCallback == null) {
            backCallback = this::back;
            getOnBackInvokedDispatcher().registerOnBackInvokedCallback(OnBackInvokedDispatcher.PRIORITY_DEFAULT, backCallback);
        }
        capture.observe(changed); render(); load();
        main.post(tick);
    }
    @android.annotation.SuppressLint("GestureBackNavigation") // API 33+ 使用已注册的 dispatcher。
    @Override public void onBackPressed() { back(); }
    void background() {
        inBackground = true; closeAudio(); playing = false;
        if (notesPicker != null) notesPicker.dismiss();
        if (!mutating) { closeAPI(); loading = false; }
        main.removeCallbacks(poll); main.removeCallbacks(tick); main.removeCallbacks(waveformTick);
    }
    void foreground() {
        if (closed || !inBackground) return;
        inBackground = false; load(); main.post(tick); updateWaveform();
    }
    private void back() {
        if (archiveDrawer != null) closeArchive();
        else if (inspectorDrawer != null) closeInspector();
        else dismiss();
    }
    private void toggleArchive() {
        if (archiveDrawer != null) { closeArchive(); return; }
        openArchive();
        load();
    }
    private void openArchive() {
        openInitialArchive = false;
        archiveDrawer = new NativeDrawer(ui, false, this::closeArchive);
        archiveDrawer.addHeading(ui, ui.t("meetings.archive"), "Close sidebar", this::closeArchive);
        archiveNotice = new LoadNotice(archiveDrawer.sheet);
        ScrollView list = new ScrollView(ui.context);
        list.setFillViewport(true);
        archiveBody = ui.padded(16, 12);
        list.addView(archiveBody);
        archiveDrawer.sheet.addView(list, new LinearLayout.LayoutParams(-1, 0, 1));
        content.addView(archiveDrawer, new FrameLayout.LayoutParams(-1, -1));
        archiveButton.setSelected(true);
        archiveDrawer.show();
        // 有详情时只切换可见列表，不取消详情请求或播放器。
        renderArchiveDrawer();
        refreshChrome();
    }
    private void closeArchive() {
        if (archiveDrawer == null) return;
        NativeDrawer drawer = archiveDrawer;
        archiveDrawer = null; archiveBody = null; archiveNotice = null;
        if (recordingPrompt != null) recordingPrompt.dismiss();
        drawer.dismiss();
        archiveButton.setSelected(false);
        if (!closed) {
            refreshChrome();
            archiveButton.requestFocus();
        }
    }
    private void toggleInspector() {
        if (!isDetail()) return;
        boolean opening = archiveDrawer != null || !inspectorButton.isSelected();
        inspectorOpen = opening;
        if (opening) closeArchive();
        updateInspector();
    }
    private void closeInspector() {
        inspectorOpen = false;
        updateInspector();
        if (!closed && inspectorButton.isShown()) inspectorButton.requestFocus();
    }
    private void updateInspector() {
        boolean visible = !closed && isDetail() && archiveDrawer == null
                && (inspectorOpen != null ? inspectorOpen : wideInspector);
        boolean floating = visible && !wideInspector;
        if (inspectorDrawer != null && !floating) {
            NativeDrawer drawer = inspectorDrawer;
            inspectorDrawer = null;
            drawer.sheet.removeView(inspectorScroll);
            drawer.dismiss();
        }
        if (inspectorScroll.getParent() == detailLayout && (!visible || floating)) detailLayout.removeView(inspectorScroll);
        if (floating && inspectorDrawer == null) {
            inspectorDrawer = new NativeDrawer(ui, true, this::closeInspector);
            inspectorDrawer.limitSheetWidth(ui.dp(340));
            inspectorDrawer.setBackgroundColor(0x33000000);
            inspectorDrawer.setOnClickListener(view -> closeInspector());
            inspectorDrawer.addHeading(ui, ui.t("meetings.details"), "Close sidebar", this::closeInspector);
            inspectorDrawer.sheet.addView(inspectorScroll, new LinearLayout.LayoutParams(-1, 0, 1));
            content.addView(inspectorDrawer, new FrameLayout.LayoutParams(-1, -1));
            inspectorDrawer.show();
        } else if (visible && !floating && inspectorScroll.getParent() == null) {
            detailLayout.addView(inspectorScroll, new LinearLayout.LayoutParams(ui.dp(260), -1));
        }
        inspectorButton.setVisibility(isDetail() ? View.VISIBLE : View.GONE);
        inspectorButton.setSelected(visible);
        inspectorButton.setKind(visible ? "files_close" : "files");
        detailLayout.setImportantForAccessibility(archiveDrawer != null || floating
                ? View.IMPORTANT_FOR_ACCESSIBILITY_NO_HIDE_DESCENDANTS : View.IMPORTANT_FOR_ACCESSIBILITY_AUTO);
        if (visible) {
            renderInspector();
            updateInspectorTime(currentTake());
        }
    }
    @Override public void dismiss() {
        closed = true; closeArchive(); closeInspector(); capture.remove(changed); main.removeCallbacksAndMessages(null); closeAudio(); closeAPI();
        if (Build.VERSION.SDK_INT >= 33 && backCallback != null) {
            getOnBackInvokedDispatcher().unregisterOnBackInvokedCallback(backCallback); backCallback = null;
        }
        if (child != null) { child.dismiss(); child = null; }
        super.dismiss();
    }
    NativeMeetingSpool.Scope scope() { return scope; }
    private NativeMeetingCapture.Snapshot local() {
        NativeMeetingCapture.Snapshot live = capture.snapshot();
        return live != null && scope.equals(live.scope()) ? live : null;
    }
    private NativeMeetingCapture.Snapshot currentTake() {
        NativeMeetingCapture.Snapshot live = local();
        return live != null && (live.token().equals(localToken) || !selected.isEmpty() && selected.equals(live.id())) ? live : null;
    }
    private static boolean hasRecordingControls(NativeMeetingCapture.Snapshot live) {
        return live != null && live.mode().monitorsMic();
    }
    private boolean isDetail() { return !selected.isEmpty() || !localToken.isEmpty(); }
    private String mode() {
        NativeMeetingCapture.Snapshot live = isDetail() ? currentTake() : local();
        return live == null ? "" : live.mode().name();
    }
    private String renderedMode = "", renderedArchiveToken = "";
    private List<NativeMeetingCapture.RejectedRecording> renderedRejected = List.of();
    private void captureChanged() {
        if (closed) return;
        NativeMeetingCapture.Snapshot live = local();
        if (live != null && !localToken.isEmpty() && localToken.equals(live.token()) && !live.id().equals(selected)) {
            navigate(live.id(), localToken); return;
        }
        if (currentTake() == null && !localToken.isEmpty()) {
            String id = capture.stoppedID(scope, localToken);
            if (!id.isEmpty() && !id.equals(selected)) { navigate(id, localToken); return; }
        }
        if (!renderedMode.equals(mode()) || !isDetail() && !renderedArchiveToken.equals(live == null ? "" : live.token())
                || !renderedRejected.equals(visibleRejected())) renderPreservingPosition();
        else renderArchiveDrawer();
        refreshChrome(); updateTimers();
    }
    void followRecording() {
        NativeMeetingCapture.Snapshot live = local();
        if (live == null) return;
        navigate(live.id(), live.token());
    }
    private void navigate(String id) { navigate(id, ""); }
    private void navigate(String id, String token) {
        openInitialArchive = false;
        inspectorOpen = null;
        closeArchive();
        ++navigation; closeAPI(); closeAudio(); playing = false; playPosition = playEnd = 0; selected = id; localToken = token;
        detail = null; detailState = null; transcriptPage = 0; clearNotes(); forgetPendingNotes(); deniedNotesChat = "";
        if (child != null) child.dismiss();
        tab = "transcript"; filter = speaker = "";
        error = loadError = ""; loadFailed = mutating = loading = false;
        scroll.scrollTo(0, 0); render(); load();
    }
    private void load() {
        if (closed || inBackground || loading || mutating) return;
        main.removeCallbacks(poll);
        boolean archive = archiveDrawer != null || !isDetail();
        String id = archive ? "" : selected;
        if (!archive && id.isEmpty()) { main.postDelayed(poll, 3_000); return; }
        request(id, "read", null, value -> {
            if (!id.isEmpty()) {
                if (!notesChat().isEmpty() && isNotesTab()) reviewNotes(id);
                return;
            }
            JSONArray next = array(value, "meetings");
            boolean repaint = !loadedArchive || !meetings.toString().equals(next.toString()); meetings = next;
            canRecord = value.optBoolean("can_record"); loadedArchive = true;
            canManageRecordings = value.optBoolean("can_manage_recordings", true);
            if (!canRecord && recordingPrompt != null) recordingPrompt.dismiss();
            loadError = ""; loadFailed = false;
            if (repaint) {
                if (isDetail()) renderArchiveDrawer();
                else renderPreservingPosition();
            }
            if (openInitialArchive) {
                openInitialArchive = false;
                // 空项目先显示主窗口空态，已有档案仍保留 Android 的选会入口。
                if (!isDetail() && (meetings.length() > 0 || !renderedRejected.isEmpty())) {
                    openArchive();
                    return;
                }
            }
            refreshChrome();
        });
    }
    private void acceptDetail(NativeMeetingDetail.State next) {
        NativeMeetingDetail.State old = detailState;
        detailState = next;
        String previousChat = notesChat();
        detail = next.detail();
        boolean repaint = old == null || old.metadata() != next.metadata() || old.chunks() != next.chunks()
                || old.moreChunks() != next.moreChunks();
        boolean transcriptChanged = old == null || old.segments() != next.segments() || old.moreSegments() != next.moreSegments();
        String confirmed = textValue(detail, "notes_chat_id");
        if (!requestedNotesChat.isEmpty() && (confirmed.isEmpty() || !confirmed.equals(replacedNotesChat))) forgetPendingNotes();
        if (!previousChat.equals(notesChat())) {
            clearNotes(); deniedNotesChat = ""; repaint = true;
            if (isNotesTab()) repaintTab();
        }
        if (notesPicker != null && !canGenerateNotes()) notesPicker.dismiss();
        loadError = ""; loadFailed = false;
        if (repaint || transcriptChanged && isNotesTab()) renderPreservingPosition();
        else { refreshChrome(); updateTimers(); }
        if (transcriptChanged && transcriptResults != null && tab.equals("transcript")) segments(transcriptResults);
    }
    private boolean isNotesTab() { return tab.equals("notes") || tab.equals("tasks"); }
    private String notesChat() {
        return requestedNotesChat.isEmpty() ? textValue(detail, "notes_chat_id") : requestedNotesChat;
    }
    private String authorizedNotesChat() {
        String chat = notesChat();
        if (chat.equals(deniedNotesChat)) return "";
        return chat.equals(textValue(detail, "notes_chat_id")) || chat.equals(textValue(notes, "notes_chat_id")) ? chat : "";
    }
    private void forgetPendingNotes() { requestedNotesChat = replacedNotesChat = ""; }
    private void clearNotes() {
        notes = null; notesError = notesSubmitError = ""; startingNotes = false; savedDrafts.clear();
        if (notesPicker != null) notesPicker.dismiss();
        if (draftEditor != null) { draftEditor.dismiss(); draftEditor = null; }
    }
    private void reviewNotes(String id) {
        String chat = notesChat();
        request(id, "review", null, next -> {
            if (!chat.equals(textValue(next, "notes_chat_id"))) {
                denyNotes(chat, ui.t("meetings.notesFailed"));
                return;
            }
            boolean repaint = !notesError.isEmpty() || notes == null || !notes.toString().equals(next.toString());
            notesError = deniedNotesChat = ""; notes = next;
            if (draftEditor != null && (!canEditDraft() || isDraftSaved(editingDraft))) draftEditor.dismiss();
            if (repaint && isNotesTab()) repaintTab();
        }, ex -> {
            if (accessLost(ex)) denyNotes(chat, notesErrorMessage(ex));
            else showNotesError(ex);
        });
    }
    private void denyNotes(String chat, String message) {
        clearNotes(); deniedNotesChat = chat; notesError = message;
        if (isNotesTab()) repaintTab();
    }
    private static boolean accessLost(Exception ex) {
        return ex instanceof NativeMeetingNetwork.Failure api && (api.status == 403 || api.status == 404);
    }
    private void patch(JSONObject body) {
        if (selected.isEmpty() || mutating) return;
        main.removeCallbacks(poll); closeAPI(); loading = false; mutating = true; refreshChrome();
        request(selected, "edit", body, value -> {
            error = "";
            load();
        });
    }
    private void request(String id, String action, JSONObject body, Consumer<JSONObject> success) {
        request(id, action, body, success, null);
    }
    private void request(String id, String action, JSONObject body, Consumer<JSONObject> success, Consumer<Exception> failedRequest) {
        NativeMeetingNetwork.Login auth = login.get();
        if (auth == null || !auth.matches(scope)) { dismiss(); return; }
        final NativeMeetingApi wire;
        try {
            wire = openAPI.open(auth, scope);
        } catch (Exception ex) {
            mutating = false;
            if (failedRequest != null) failedRequest.accept(ex);
            else if (action.equals("read")) showLoadError(ui.t("meetings.connectionLost"));
            else showError(new java.io.IOException(apiErrorMessage(ex, "meetings.updateFailed")));
            schedulePoll(); return;
        }
        NativeMeetingCapture.AuthorizationCheck authorization = id.isEmpty() && action.equals("read")
                ? capture.beginProjectAuthorization(auth, scope) : null;
        apiWire = wire; loading = true;
        if (loadFailed) refreshChrome();
        if (action.equals("notes-agents")) notesEligibilityWire = wire;
        int epoch = navigation;
        NativeMeetingDetail.State previous = detailState;
        io.execute(() -> {
            JSONObject result = null; Exception failed = null;
            try (wire) {
                wire.verify();
                try {
                    if (action.equals("read") && !id.isEmpty()) {
                        NativeMeetingDetail.poll(wire, id, previous, state -> main.post(() -> {
                            if (currentRequest(epoch, wire, auth)) acceptDetail(state);
                        }));
                    } else result = wire.request(id, action, body);
                } catch (NativeMeetingNetwork.Failure ex) {
                    if (!action.equals("read") || ex.status != 404 && ex.status != 403) throw ex;
                    main.post(() -> {
                        if (currentRequest(epoch, wire, auth)) clearRemoteMeetings();
                    });
                    result = recoverRead(wire, id, ex);
                }
            } catch (Exception ex) { failed = ex; }
            JSONObject value = result; Exception failure = failed;
            main.post(() -> {
                if (!currentRequest(epoch, wire, auth)) return;
                apiWire = null; loading = mutating = false;
                if (notesEligibilityWire == wire) notesEligibilityWire = null;
                if (failure != null) {
                    NativeMeetingNetwork.Failure api = failure instanceof NativeMeetingNetwork.Failure f ? f : null;
                    if (api != null && api.status == 401) { capture.revoke(scope.server(), scope.origin()); dismiss(); return; }
                    if (failedRequest != null) failedRequest.accept(failure);
                    else if (action.equals("read")) {
                        if (failure instanceof ProjectUnavailable) { capture.projectRevoked(scope); dismiss(); return; }
                        showLoadError(apiErrorMessage(failure, "meetings.connectionLost"));
                    } else showError(new java.io.IOException(apiErrorMessage(failure, "meetings.updateFailed")));
                } else {
                    // 旧服务端的 can_record=false 也可能仅表示 ASR 未启用。
                    if (authorization != null && (value.has("can_manage_recordings") || value.optBoolean("can_record"))) {
                        capture.projectAuthorization(authorization,
                                value.optBoolean("can_manage_recordings", value.optBoolean("can_record")), value.optJSONArray("meetings"));
                    }
                    success.accept(value);
                }
                if (loadFailed) refreshChrome();
                schedulePoll();
            });
        });
    }
    private static final class ProjectUnavailable extends Exception {}

    private JSONObject recoverRead(NativeMeetingApi wire, String id, NativeMeetingNetwork.Failure original) throws Exception {
        // 只有同一冻结账号的有效项目列表才能确认撤权。
        boolean visible;
        Boolean supported;
        try {
            visible = wire.projectVisible();
            supported = wire.meetingsSupported();
        } catch (NativeMeetingNetwork.Failure ex) {
            if (ex.status == 401) throw ex;
            throw new java.io.IOException("Could not verify project access", ex);
        }
        if (!visible) throw new ProjectUnavailable();
        if (original.status == 403) throw original;
        if (!Boolean.FALSE.equals(supported)) {
            try {
                JSONObject archive = wire.request("", "read", null);
                if (id.isEmpty()) return archive;
                // 档案可读，只有这场会议不可用，不能撤销整个项目。
            } catch (NativeMeetingNetwork.Failure ex) {
                if (ex.status != 404) throw ex;
                if (supported == null) throw new NativeMeetingNetwork.Failure(404, "meetings.serverUnavailable");
                throw new java.io.IOException("Meeting archive unavailable", ex);
            }
            throw original;
        }
        throw new NativeMeetingNetwork.Failure(404, "meetings.serverUnavailable");
    }
    private void clearRemoteMeetings() {
        meetings = new JSONArray(); loadedArchive = canRecord = false;
        closeAudio(); playing = false; playPosition = playEnd = 0;
        detail = null; detailState = null; transcriptPage = 0;
        clearNotes(); forgetPendingNotes(); deniedNotesChat = "";
        if (child != null) child.dismiss();
        loadError = ui.t("Loading…"); loadFailed = false;
        render();
    }
    private boolean currentRequest(int epoch, NativeMeetingApi wire, NativeMeetingNetwork.Login auth) {
        if (closed || navigation != epoch || apiWire != wire) return false;
        NativeMeetingNetwork.Login current = login.get();
        if (current != null && current.matches(scope) && current.client() == auth.client() && current.csrf().equals(auth.csrf())) return true;
        dismiss(); return false;
    }
    private void schedulePoll() {
        if (closed || inBackground || loading) return;
        main.removeCallbacks(poll); main.postDelayed(poll, 4_000);
    }
    private void showNotesError(Exception ex) {
        notesError = notesErrorMessage(ex);
        if (isNotesTab()) repaintTab();
    }
    private String notesErrorMessage(Exception ex) { return apiErrorMessage(ex, "meetings.notesFailed"); }
    private String apiErrorMessage(Exception ex, String fallback) {
        if (ex instanceof NativeMeetingNetwork.Failure && ex.getMessage() != null && !ex.getMessage().isBlank())
            return ui.t(ex.getMessage());
        return ui.t(fallback);
    }
    private void closeAPI() {
        if (apiWire != null) { apiWire.close(); apiWire = null; }
        notesEligibilityWire = null;
    }
    private void showError(Exception ex) { error = ex.getMessage() == null ? ui.t("meetings.connectionLost") : ui.t(ex.getMessage()); refreshChrome(); }
    private void showLoadError(String message) {
        loadError = message == null ? ui.t("meetings.connectionLost") : message;
        loadFailed = true;
        refreshChrome();
    }
    private void refreshChrome() {
        NativeMeetingCapture.CaptureFailure failure = capture.captureFailure(scope, localToken);
        if (isDetail() && localToken.isEmpty() && failure != null && !selected.equals(failure.id())) failure = null;
        String message = !error.isEmpty() ? error : failure == null ? "" : ui.t(failure.error());
        remoteNotice.update(loadError, loadFailed);
        NativeMeetingCapture.Snapshot live = isDetail() ? currentTake() : local();
        if (live != null && capture.resumeBlocked(live.token())) message = ui.t("meetings.captureResumeLimit");
        if (message.isEmpty() && (capture.hasPending(scope) || currentTake() != null && currentTake().waiting())) message = ui.t("meetings.savedLocally");
        String archiveMessage = message;
        if (archiveMessage.isEmpty() && loadError.isEmpty() && !loadedArchive) archiveMessage = ui.t("Loading…");
        if (archiveMessage.isEmpty() && loadedArchive && !canRecord) archiveMessage = ui.t(canManageRecordings ? "meetings.asrUnavailable" : "Read-only");
        if (archiveMessage.isEmpty() && capture.busyOnDevice() && local() == null) archiveMessage = ui.t("meetings.recordingUnavailable");
        start.setVisibility((!isDetail() || archiveDrawer != null) && local() == null ? View.VISIBLE : View.GONE);
        start.setEnabled(mayStartRecording());
        if (archiveNotice != null) archiveNotice.update(loadError.isEmpty() ? archiveMessage : loadError, loadFailed);
        if (!isDetail()) message = archiveMessage;
        notice.setText(message); notice.setVisibility(message.isEmpty() ? View.GONE : View.VISIBLE);
        updateInspector();
    }
    private void renderPreservingPosition() {
        if ((dragging || search != null && search.hasFocus()) && renderedMode.equals(mode())) {
            queuedRender = true; refreshChrome(); return;
        }
        int y = scroll.getScrollY(); render(); scroll.post(() -> scroll.scrollTo(0, y));
    }
    private void render() {
        renderedMode = mode(); queuedRender = dragging = false;
        search = null; transcriptResults = null;
        body.removeAllViews(); controls.removeAllViews(); timestamps.clear();
        captureCard = null;
        controls.setVisibility(View.GONE); positionRecordingControls();
        timer = captureStatus = uploaded = playbackTime = null; playButton = null; seek = null;
        waveform = null;
        renderedRejected = visibleRejected();
        if (isDetail()) renderDetail(); else {
            NativeMeetingCapture.Snapshot live = local();
            renderedArchiveToken = live == null ? "" : live.token();
            if (live != null) body.addView(button(ui.t(live.mode().returnLabel()), "audio_lines", this::followRecording));
            for (NativeMeetingCapture.RejectedRecording rejected : renderedRejected) renderRejected(body, rejected);
            if (loadedArchive && live == null && renderedRejected.isEmpty()) renderMeetingOverview();
        }
        renderArchiveDrawer();
        refreshChrome(); updateTimers(); updateWaveform();
    }
    private void renderMeetingOverview() {
        LinearLayout overview = ui.column();
        overview.setGravity(Gravity.CENTER);
        overview.setPadding(ui.dp(20), ui.dp(20), ui.dp(20), ui.dp(20));
        sizeMeetingOverview(overview, viewport.getHeight());
        overview.addOnAttachStateChangeListener(new View.OnAttachStateChangeListener() {
            private final View.OnLayoutChangeListener resize = (view, l, t, r, b, oldL, oldT, oldR, oldB) ->
                    sizeMeetingOverview(overview, b - t);
            @Override public void onViewAttachedToWindow(View view) { viewport.addOnLayoutChangeListener(resize); }
            @Override public void onViewDetachedFromWindow(View view) { viewport.removeOnLayoutChangeListener(resize); }
        });
        ImageView icon = ui.decorativeIcon("audio_lines", 30);
        icon.setImageTintList(android.content.res.ColorStateList.valueOf(ui.primary));
        overview.addView(icon);
        overview.addView(ui.space(8));
        TextView title = ui.bold(ui.t("meetings.title"), 28);
        title.setGravity(Gravity.CENTER);
        androidx.core.view.ViewCompat.setAccessibilityHeading(title, true);
        overview.addView(title);
        overview.addView(ui.space(8));
        TextView message = ui.text(ui.t(meetings.length() == 0 ? "meetings.empty" : "meetings.selectMeeting"), 14, ui.text);
        message.setGravity(Gravity.CENTER);
        overview.addView(message);
        body.addView(overview, new LinearLayout.LayoutParams(-1, -2));
    }
    private void sizeMeetingOverview(View overview, int viewportHeight) {
        if (viewportHeight == 0) return;
        int height = viewportHeight - viewport.getPaddingTop() - viewport.getPaddingBottom();
        int minimum = Math.min(ui.dp(420), Math.round(.6f * Math.max(0, height)));
        if (overview.getMinimumHeight() != minimum) overview.setMinimumHeight(minimum);
    }
    private List<NativeMeetingCapture.RejectedRecording> visibleRejected() {
        List<NativeMeetingCapture.RejectedRecording> rejected = new ArrayList<>(capture.rejectedRecordings(login.get(), scope));
        if (isDetail()) rejected.removeIf(job -> !job.id().equals(selected));
        return rejected;
    }
    private void renderArchiveDrawer() {
        if (archiveBody == null) return;
        archiveBody.removeAllViews();
        renderArchive(archiveBody);
    }
    private void renderArchive(LinearLayout target) {
        NativeMeetingCapture.Snapshot live = local();
        List<NativeMeetingCapture.RejectedRecording> rejectedRecordings = capture.rejectedRecordings(login.get(), scope);
        if (live != null) target.addView(button(ui.t(live.mode().returnLabel()), "audio_lines", this::followRecording));
        for (NativeMeetingCapture.RejectedRecording rejected : rejectedRecordings) renderRejected(target, rejected);
        if (loadedArchive && meetings.length() == 0 && live == null && rejectedRecordings.isEmpty()) target.addView(ui.text(ui.t("meetings.empty"), 15, ui.muted));
        for (int i = 0; i < meetings.length(); i++) {
            JSONObject meeting = meetings.optJSONObject(i);
            if (meeting == null || live != null && !live.id().isEmpty() && live.id().equals(meeting.optString("id"))) continue;
            LinearLayout row = ui.column(); row.setPadding(ui.dp(10), ui.dp(12), ui.dp(10), ui.dp(12));
            row.setBackground(ui.states(0, 8, 0, ui.hover, 0));
            row.addView(ui.bold(title(meeting), 15));
            String date = DateFormat.getDateTimeInstance(DateFormat.MEDIUM, DateFormat.SHORT).format(new Date(meeting.optLong("created_at")));
            row.addView(ui.text(date + "  ·  " + time(meeting.optLong("duration_ms")) + "  ·  " + meetingStatus(meeting), 12, ui.muted));
            row.setFocusable(true);
            row.setSelected(meeting.optString("id").equals(selected));
            row.setOnClickListener(view -> {
                String id = meeting.optString("id");
                if (id.equals(selected)) closeArchive(); else navigate(id);
            });
            target.addView(row); target.addView(ui.divider());
        }
    }
    private void renderRejected(LinearLayout target, NativeMeetingCapture.RejectedRecording rejected) {
        target.addView(ui.bold(rejected.title(), 15));
        target.addView(ui.text(ui.t(rejected.error()), 13, ui.muted));
        if (rejected.canRetry()) target.addView(button(ui.t("Retry"), "refresh", () -> resolveRejected(rejected, false)));
        String discard = ui.t("meetings.discardLocalRecording");
        Button discardButton = button(discard, "", () -> showChild(new AlertDialog.Builder(ui.context).setTitle(discard)
                .setMessage(ui.t("meetings.discardLocalRecordingConfirm")).setNegativeButton(ui.t("Cancel"), null)
                .setPositiveButton(discard, (dialog, which) -> resolveRejected(rejected, true))));
        discardButton.setEnabled(rejected.canDiscard());
        target.addView(discardButton);
        target.addView(ui.divider());
    }
    private void resolveRejected(NativeMeetingCapture.RejectedRecording rejected, boolean discard) {
        NativeMeetingNetwork.Login auth = login.get();
        if (closed || inBackground || auth == null || !auth.matches(scope)) return;
        error = ""; refreshChrome();
        capture.resolveRejected(auth, scope, rejected.key(), discard, e -> {
            if (!closed) showError(new java.io.IOException(ui.t(NativeMeetingCapture.STORAGE_FAILED), e));
        });
    }
    private void renderDetail() {
        NativeMeetingCapture.Snapshot live = currentTake();
        boolean recording = hasRecordingControls(live);
        if (recording) { renderCaptureCard(); gap(12); }
        String title = detail != null ? title(detail) : live != null && !live.title().isEmpty() ? live.title() : ui.t("meetings.meeting");
        LinearLayout top = ui.row(); top.addView(ui.bold(title, 24), new LinearLayout.LayoutParams(0, -2, 1));
        if (manage()) top.addView(ui.icon("pencil", 18, ui.t("meetings.editTitle"), () -> prompt(ui.t("meetings.editTitle"), title,
                value -> { if (!value.trim().isEmpty()) patch(NativeMeetingSpool.jsonObject("title", value)); })));
        body.addView(top);
        long created = detail == null ? 0 : detail.optLong("created_at");
        if (created > 0) body.addView(ui.text(DateFormat.getDateTimeInstance().format(new Date(created)), 13, ui.muted));
        gap(10);
        for (NativeMeetingCapture.RejectedRecording rejected : renderedRejected) renderRejected(body, rejected);
        if (recording) {
            if (player != null || audioLoading) closeAudio();
            playing = false; playPosition = 0;
            LinearLayout microphone = detailCard(body);
            String label = ui.t("meetings.microphoneLevel");
            TextView meterLabel = ui.bold(label, 13);
            meterLabel.setImportantForAccessibility(View.IMPORTANT_FOR_ACCESSIBILITY_NO); // The meter owns this label.
            microphone.addView(meterLabel);
            microphone.addView(ui.space(6));
            waveform = new NativeMeetingWaveform(ui, label);
            microphone.addView(waveform, new LinearLayout.LayoutParams(-1, ui.dp(44)));
        } else {
            timer = ui.bold("", 16); body.addView(timer);
            uploaded = ui.text("", 13, ui.muted); body.addView(uploaded); gap(8);
            if (detail != null) {
                JSONArray chunks = array(detail, "chunks");
                if (chunks.length() > 0) renderPlayer();
                else body.addView(ui.text(ui.t(detailState != null && detailState.moreChunks() ? "Loading…" : "meetings.noAudio"), 13, ui.muted));
            }
        }
        gap(12);
        LinearLayout tabs = ui.row();
        List<String> keys = List.of("transcript", "notes", "tasks");
        List<String> labels = List.of(ui.t("meetings.transcript"), ui.t("meetings.notes"), ui.t("meetings.tasks"));
        for (int i = 0; i < keys.size(); i++) {
            String key = keys.get(i);
            Button item = button(labels.get(i), "", () -> {
                tab = key;
                for (int index = 0; index < keys.size(); index++) tabs.getChildAt(index).setSelected(keys.get(index).equals(tab));
                repaintTab(); if (!key.equals("transcript")) load();
            });
            item.setSelected(tab.equals(key)); place(tabs, item);
        }
        body.addView(tabs); body.addView(ui.divider()); gap(10);
        section = ui.column(); body.addView(section); repaintTab();
        if (recording && live.mode() != NativeMeetingCapture.Mode.STOPPING) {
            boolean canResume = live.mode().canResume();
            Button pause = outlineButton(canResume ? ui.t("meetings.resume") : ui.t("meetings.pause"),
                    canResume ? "voice_play" : "voice_pause", ui.text, () ->
                            capture.control(live.token(), canResume ? MeetingRecorderService.RESUME : MeetingRecorderService.PAUSE));
            Button stop = outlineButton(ui.t("meetings.stop"), "stop", ui.notificationFailed,
                    () -> capture.control(live.token(), MeetingRecorderService.STOP));
            controls.addView(pause, new LinearLayout.LayoutParams(-2, -2));
            LinearLayout.LayoutParams stopBounds = new LinearLayout.LayoutParams(-2, -2);
            stopBounds.setMarginStart(ui.dp(8));
            controls.addView(stop, stopBounds);
            controls.setVisibility(View.VISIBLE);
        }
        positionRecordingControls();
    }
    private void renderCaptureCard() {
        captureCard = detailCard(body);
        captureStatus = ui.bold("", 14);
        captureStatus.setTextColor(ui.notificationFailed);
        ui.setButtonIcon(captureStatus, "mic", 15, false);
        captureCard.addView(captureStatus);
        captureCard.addView(ui.space(6));
        LinearLayout clock = ui.row();
        clock.setBaselineAligned(true);
        TextView elapsed = ui.text(ui.t("meetings.recordedTime"), 13, ui.muted);
        elapsed.setPadding(0, 0, ui.dp(8), 0);
        clock.addView(elapsed);
        timer = ui.bold("", 23); clock.addView(timer);
        captureCard.addView(clock);
        uploaded = ui.text("", 13, ui.muted); captureCard.addView(uploaded);
    }
    private void positionRecordingControls() {
        boolean inline = captureCard != null && content.getWidth() > ui.dp(620);
        LinearLayout parent = inline ? captureCard : mainContent;
        if (controls.getParent() != parent) {
            if (controls.getParent() instanceof LinearLayout previous) previous.removeView(controls);
            parent.addView(controls, new LinearLayout.LayoutParams(-1, -2));
        }
        controls.setGravity(inline ? Gravity.END | Gravity.CENTER_VERTICAL : Gravity.CENTER);
        controls.setPadding(inline ? 0 : ui.dp(12), ui.dp(8), inline ? 0 : ui.dp(12), inline ? 0 : ui.dp(8));
        controlDivider.setVisibility(!inline && controls.getVisibility() == View.VISIBLE ? View.VISIBLE : View.GONE);
    }
    private LinearLayout detailCard(LinearLayout parent) {
        LinearLayout card = ui.padded(13, 12);
        card.setBackground(ui.shape(ui.surface, 12, ui.line));
        parent.addView(card, new LinearLayout.LayoutParams(-1, -2));
        return card;
    }
    private Button outlineButton(String label, String icon, int color, Runnable click) {
        Button button = ui.button(label, false, click);
        button.setTextColor(color);
        button.setBackground(ui.states(ui.elevated, 8, ui.borderStrong, ui.controlActive, ui.elevated));
        if (!icon.isEmpty()) ui.setButtonIcon(button, icon, 15, false);
        return button;
    }
    private void renderInspector() {
        JSONObject known = speakers();
        boolean editable = manage();
        String device = textValue(detail, "device");
        if (device.isEmpty() && currentTake() != null) device = "Android";
        boolean local = currentTake() != null;
        String signature = known + "\n" + editable + "\n" + device + "\n" + local;
        if (signature.equals(inspectorContents)) return;
        inspectorContents = signature;
        inspectorBody.removeAllViews();
        LinearLayout people = detailCard(inspectorBody);
        TextView peopleTitle = ui.bold(ui.t("meetings.speakers"), 14);
        ui.setButtonIcon(peopleTitle, "people", 15, false);
        people.addView(peopleTitle);
        if (known.length() == 0) {
            people.addView(ui.space(6));
            people.addView(ui.text(ui.t("meetings.noSpeakers"), 13, ui.muted));
        }
        for (String id : speakerIds()) {
            String name = speakerName(id);
            LinearLayout row = ui.row();
            row.setMinimumHeight(ui.dp(32));
            row.addView(ui.text(name, 13, ui.text), new LinearLayout.LayoutParams(0, -2, 1));
            if (editable) row.addView(ui.icon("pencil", 15, ui.t("meetings.renameSpeaker", "speaker", name), () -> renameSpeaker(id)));
            people.addView(row, new LinearLayout.LayoutParams(-1, -2));
        }
        inspectorBody.addView(ui.space(12));
        LinearLayout sync = detailCard(inspectorBody);
        sync.addView(ui.bold(ui.t("meetings.sync"), 14));
        sync.addView(ui.space(8));
        inspectorDuration = inspectorValue(sync, local ? "meetings.recordedTime" : "meetings.duration", "");
        inspectorUploaded = inspectorValue(sync, "meetings.uploaded", "");
        inspectorValue(sync, "meetings.device", device.isEmpty() ? "—" : device);
        inspectorValue(sync, "Project", projectName);
    }
    private TextView inspectorValue(LinearLayout card, String key, String text) {
        LinearLayout row = ui.row();
        row.setPadding(0, ui.dp(3), 0, ui.dp(3));
        row.addView(ui.text(ui.t(key), 12, ui.muted), new LinearLayout.LayoutParams(0, -2, 1));
        TextView value = ui.text(text, 12, ui.text);
        value.setGravity(Gravity.END);
        value.setMaxWidth(ui.dp(112));
        row.addView(value, new LinearLayout.LayoutParams(-2, -2));
        card.addView(row, new LinearLayout.LayoutParams(-1, -2));
        return value;
    }
    private void updateInspectorTime(NativeMeetingCapture.Snapshot live) {
        if (!inspectorButton.isSelected() || inspectorDuration == null) return;
        long duration = live != null ? live.duration() : detail == null ? 0 : detail.optLong("duration_ms");
        long synced = live != null ? live.uploaded() : detail == null ? 0 : detail.optLong("uploaded_ms");
        setTextIfChanged(inspectorDuration, time(duration));
        setTextIfChanged(inspectorUploaded, time(synced));
    }
    private static void setTextIfChanged(TextView view, String value) {
        if (!value.contentEquals(view.getText())) view.setText(value);
    }
    private LinearLayout section, transcriptResults;
    private void repaintTab() {
        search = null; transcriptResults = null;
        section.removeAllViews(); timestamps.clear();
        // Keep the focused search field mounted while its results change.
        if (tab.equals("transcript")) { transcript(); return; }
        String chat = notesChat(), link = authorizedNotesChat();
        JSONObject output = link.isEmpty() ? null : notes == null ? detail : notes;
        String notesStatus = textValue(notes, "status");
        String state = !notesSubmitError.isEmpty() ? notesSubmitError : notesError.isEmpty() ? switch (notesStatus) {
            case "failed", "stopped", "interrupted" -> ui.t("meetings.notesFailed");
            case "ready", "running" -> ui.t("meetings.notesRunning");
            default -> startingNotes || notes == null && !chat.isEmpty() ? ui.t("meetings.notesRunning") : "";
        } : notesError;
        if (tab.equals("notes")) {
            String saved = textValue(output, "notes");
            if (!saved.isEmpty() || state.isEmpty()) section.addView(ui.text(saved.isEmpty() ? ui.t("meetings.noNotes") : saved, 14, ui.text));
        } else {
            JSONArray suggestions = array(output, "task_suggestions");
            if (suggestions.length() == 0 && state.isEmpty()) section.addView(ui.text(ui.t("meetings.noTasks"), 14, ui.muted));
            for (int i = 0; i < suggestions.length(); i++) {
                DraftSuggestion suggestion = suggestionAt(chat, suggestions, i);
                if (suggestion == null) continue;
                section.addView(ui.bold(suggestion.title(), 15));
                section.addView(ui.text(suggestion.description(), 14, ui.text));
                if (isDraftSaved(suggestion)) {
                    TextView saved = ui.text(ui.t("Saved"), 12, ui.muted);
                    saved.setAccessibilityLiveRegion(View.ACCESSIBILITY_LIVE_REGION_POLITE);
                    section.addView(saved);
                } else if (notes != null && notes.optBoolean("can_edit")) {
                    Button review = button(ui.t("meetings.reviewDraft"), "clipboard_list", () -> reviewDraft(suggestion));
                    review.setEnabled(!mutating);
                    section.addView(review);
                }
                section.addView(ui.divider());
            }
        }
        if (!state.isEmpty()) {
            TextView message = ui.text(state, 14, ui.muted);
            message.setAccessibilityLiveRegion(View.ACCESSIBILITY_LIVE_REGION_POLITE);
            section.addView(message);
        }
        String agent = agentLabel(textValue(notes, "backend"));
        if (notesStatus.equals("completed") && !agent.isEmpty())
            section.addView(ui.text(ui.t("meetings.notesGeneratedBy", "agent", agent), 12, ui.muted));
        if (!link.isEmpty()) section.addView(button(ui.t("meetings.openNotesChat"), "message", () -> {
            if (closed || inBackground || !link.equals(authorizedNotesChat())) return;
            dismiss(); openChat.accept(link);
        }));
        if (canGenerateNotes()) section.addView(button(ui.t(notesAction()), "message", this::chooseNotesAgent));
    }
    private String notesAction() { return notesChat().isEmpty() ? "meetings.generateNotes" : "meetings.retryNotes"; }
    private String retryNotesChat() {
        String reviewed = textValue(notes, "notes_chat_id");
        if (!reviewed.equals(notesChat())) return "";
        return switch (textValue(notes, "status")) {
            case "failed", "stopped", "interrupted" -> reviewed;
            default -> "";
        };
    }
    private boolean canGenerateNotes() {
        return !selected.isEmpty() && !startingNotes && manage() && (notesChat().isEmpty() || !retryNotesChat().isEmpty())
                && detail.optString("status").equals("complete") && array(detail, "segments").length() > 0;
    }
    private static String agentLabel(String backend) {
        return switch (backend) { case "codex" -> "Codex"; case "claude" -> "Claude Code"; default -> ""; };
    }
    private void transcript() {
        search = new EditText(ui.context); search.setSingleLine(); search.setTextSize(14);
        search.setHint(ui.t("meetings.search")); search.setText(filter); section.addView(search);
        search.setOnFocusChangeListener((view, focused) -> {
            if (!focused && queuedRender && view == search) main.post(() -> { if (!closed && queuedRender) renderPreservingPosition(); });
        });
        LinearLayout results = ui.column();
        if (speakers().length() > 0) section.addView(button(speaker.isEmpty() ? ui.t("meetings.allSpeakers") : speakerName(speaker), "people", () -> {
            List<String> ids = speakerIds(); ids.add(0, "");
            choose(ui.t("meetings.speakers"), ids, true, id -> { speaker = id; transcriptPage = 0; repaintTab(); });
        }));
        transcriptResults = results;
        section.addView(results); segments(results);
        search.addTextChangedListener(new TextWatcher() {
            public void beforeTextChanged(CharSequence s, int start, int count, int after) {}
            public void onTextChanged(CharSequence s, int start, int before, int count) { filter = s.toString(); transcriptPage = 0; segments(results); }
            public void afterTextChanged(Editable s) {}
        });
    }
    private void segments(LinearLayout list) {
        list.removeAllViews(); timestamps.clear();
        JSONArray segments = array(detail, "segments");
        boolean staticTimestamps = hasRecordingControls(currentTake());
        boolean hasChunks = array(detail, "chunks").length() > 0;
        boolean incomplete = detailState != null && detailState.moreSegments();
        String query = filter.trim().toLowerCase(Locale.ROOT);
        List<JSONObject> matches = new ArrayList<>();
        for (int i = 0; i < segments.length(); i++) {
            JSONObject segment = segments.optJSONObject(i);
            if (segment == null || !speaker.isEmpty() && !speaker.equals(segment.optString("speaker"))) continue;
            if (query.isEmpty() || segment.optString("text").toLowerCase(Locale.ROOT).contains(query)) matches.add(segment);
        }
        int lastPage = Math.max(0, (matches.size() - 1) / TRANSCRIPT_PAGE_SIZE);
        transcriptPage = Math.min(transcriptPage, lastPage);
        int first = transcriptPage * TRANSCRIPT_PAGE_SIZE;
        for (int i = first; i < Math.min(first + TRANSCRIPT_PAGE_SIZE, matches.size()); i++) {
            JSONObject segment = matches.get(i);
            String text = segment.optString("text"), id = segment.optString("speaker");
            long at = segment.optLong("start_ms");
            LinearLayout row = ui.row(), copy = ui.column();
            if (staticTimestamps) {
                TextView stamp = ui.text(time(at), 12, ui.text);
                stamp.setPadding(ui.dp(13), 0, ui.dp(13), 0);
                row.addView(stamp);
            } else {
                Button stamp = button(time(at), "", () -> seekTo(at, playing));
                stamp.setEnabled(hasChunks); stamp.setTag(new long[]{at, segment.optLong("end_ms")});
                timestamps.add(stamp); row.addView(stamp);
            }
            copy.setPadding(ui.dp(8), ui.dp(9), ui.dp(8), ui.dp(9));
            if (manage()) {
                Button change = button(speakerName(id), "chevron_down", () -> changeSpeaker(segment.optString("id")));
                change.setContentDescription(ui.t("meetings.changeSpeaker", "time", time(at)) + ": " + speakerName(id));
                copy.addView(change, new LinearLayout.LayoutParams(-2, -2));
            } else copy.addView(ui.bold(speakerName(id), 12));
            copy.addView(ui.text(text, 15, ui.text));
            row.addView(copy, new LinearLayout.LayoutParams(0, -2, 1));
            list.addView(row); list.addView(ui.divider());
        }
        if (lastPage > 0) {
            LinearLayout navigation = ui.row();
            Button previous = button(ui.t("Previous page"), "", () -> showTranscriptPage(list, -1));
            Button next = button(ui.t("Next page"), "", () -> showTranscriptPage(list, 1));
            previous.setEnabled(transcriptPage > 0); next.setEnabled(transcriptPage < lastPage);
            place(navigation, previous); place(navigation, next); list.addView(navigation);
        }
        if (incomplete || matches.isEmpty()) {
            String label = incomplete ? "Loading…" : segments.length() == 0 ? "meetings.noTranscript" : "meetings.noMatches";
            list.addView(ui.text(ui.t(label), 14, ui.muted));
        }
        updateTimers();
    }
    private void showTranscriptPage(LinearLayout list, int direction) {
        transcriptPage += direction; segments(list);
        scroll.scrollTo(0, section.getTop());
    }
    private void changeSpeaker(String segmentID) {
        List<String> ids = speakerIds(); ids.add(0, "");
        List<String> labels = new ArrayList<>();
        for (String id : ids) labels.add(speakerName(id));
        labels.add(ui.t("meetings.newSpeaker"));
        showChild(new AlertDialog.Builder(ui.context).setTitle(ui.t("meetings.speakers"))
                .setItems(labels.toArray(new String[0]), (dialog, which) -> {
                    if (which < ids.size()) {
                        patch(NativeMeetingSpool.jsonObject("segment_id", segmentID, "segment_speaker", ids.get(which)));
                    } else {
                        prompt(ui.t("meetings.newSpeaker"), "", name -> {
                            if (name.isEmpty()) return;
                            String id = java.util.UUID.randomUUID().toString().replace("-", "");
                            patch(NativeMeetingSpool.jsonObject("speaker_id", id, "speaker_name", name,
                                    "segment_id", segmentID, "segment_speaker", id));
                        });
                    }
                }));
    }
    private void renameSpeaker(String id) {
        if (!manage()) return;
        String name = speakerName(id);
        prompt(ui.t("meetings.renameSpeaker", "speaker", name), name,
                next -> { if (!next.isEmpty() && manage()) patch(NativeMeetingSpool.jsonObject("speaker_id", id, "speaker_name", next)); });
    }
    private void choose(String title, List<String> ids, boolean filtering, Consumer<String> choose) {
        String[] labels = ids.stream().map(id -> id.isEmpty() && filtering ? ui.t("meetings.allSpeakers") : speakerName(id)).toArray(String[]::new);
        showChild(new AlertDialog.Builder(ui.context).setTitle(title).setItems(labels, (dialog, which) -> choose.accept(ids.get(which))));
    }
    private AlertDialog prompt(String title, String value, Consumer<String> done) {
        EditText input = new EditText(ui.context); input.setSingleLine(); input.setText(value); input.setSelectAllOnFocus(true);
        return showChild(new AlertDialog.Builder(ui.context).setTitle(title).setView(input).setNegativeButton(ui.t("Cancel"), null)
                .setPositiveButton(ui.t("Save"), (dialog, which) -> done.accept(input.getText().toString().trim())));
    }
    private void chooseNotesAgent() {
        if (!canGenerateNotes() || inBackground || notesPicker != null) return;
        String id = selected, retryChat = retryNotesChat();
        String actionLabel = ui.t(notesAction());
        LinearLayout fields = ui.column(); fields.setPadding(ui.dp(24), ui.dp(8), ui.dp(24), ui.dp(8));
        TextView privacy = ui.text(ui.t("meetings.notesConfirm"), 14, ui.text);
        privacy.setAccessibilityLiveRegion(View.ACCESSIBILITY_LIVE_REGION_POLITE); fields.addView(privacy);
        TextView status = ui.text(ui.t("Loading…"), 14, ui.text);
        status.setPadding(0, ui.dp(12), 0, 0);
        status.setAccessibilityLiveRegion(View.ACCESSIBILITY_LIVE_REGION_POLITE); fields.addView(status);
        RadioGroup choices = new RadioGroup(ui.context); fields.addView(choices);
        ScrollView panel = new ScrollView(ui.context); panel.addView(fields);
        AlertDialog dialog = showChild(new AlertDialog.Builder(ui.context).setTitle(actionLabel).setView(panel)
                .setNegativeButton(ui.t("Cancel"), null).setPositiveButton(actionLabel, null));
        notesPicker = dialog;
        Button confirm = dialog.getButton(AlertDialog.BUTTON_POSITIVE); confirm.setEnabled(false);
        choices.setOnCheckedChangeListener((group, checked) -> {
            View choice = group.findViewById(checked);
            String backend = choice == null ? "" : (String) choice.getTag();
            confirm.setEnabled(!backend.isEmpty());
            privacy.setText(ui.t("meetings.notesSendTo", "agent", agentLabel(backend)));
        });
        confirm.setOnClickListener(view -> {
            View choice = choices.findViewById(choices.getCheckedRadioButtonId());
            if (notesPicker != dialog || choice == null || !selected.equals(id) || !canGenerateNotes() || !retryNotesChat().equals(retryChat)) return;
            dialog.dismiss();
            generateNotes(id, (String) choice.getTag(), retryChat);
        });
        main.removeCallbacks(poll); closeAPI(); loading = false;
        request(id, "notes-agents", null, result -> {
            if (notesPicker != dialog || !dialog.isShowing()) return;
            JSONArray agents = result.optJSONArray("agents");
            if (agents == null) { status.setText(ui.t("meetings.loadNotesAgentsFailed")); return; }
            List<String> offered = new ArrayList<>();
            for (int i = 0; i < agents.length(); i++) {
                String backend = textValue(agents.optJSONObject(i), "backend"), label = agentLabel(backend);
                if (label.isEmpty() || offered.contains(backend)) continue;
                offered.add(backend);
                RadioButton option = new RadioButton(ui.context);
                option.setId(View.generateViewId()); option.setText(label); option.setTag(backend);
                choices.addView(option);
            }
            status.setText(ui.t(offered.isEmpty() ? "meetings.noNotesAgents" : "meetings.chooseNotesAgent"));
        }, ex -> {
            if (notesPicker != dialog || !dialog.isShowing()) return;
            status.setText(apiErrorMessage(ex, "meetings.loadNotesAgentsFailed"));
        });
    }
    private void generateNotes(String id, String backend, String retryChat) {
        main.removeCallbacks(poll); closeAPI(); loading = false; mutating = startingNotes = true;
        notesError = notesSubmitError = ""; repaintTab();
        JSONObject body = retryChat.isEmpty() ? NativeMeetingSpool.jsonObject("backend", backend)
                : NativeMeetingSpool.jsonObject("backend", backend, "retry_chat_id", retryChat);
        request(id, "notes", body, result -> {
            startingNotes = false;
            String nextChat = textValue(result, "notes_chat_id");
            if (nextChat.isEmpty()) notesSubmitError = ui.t("meetings.notesFailed");
            else {
                clearNotes(); deniedNotesChat = "";
                replacedNotesChat = textValue(detail, "notes_chat_id");
                requestedNotesChat = nextChat;
            }
            if (isNotesTab()) repaintTab();
            if (!nextChat.isEmpty() && isNotesTab() && !inBackground) reviewNotes(id);
        }, ex -> {
            startingNotes = false;
            notesSubmitError = notesErrorMessage(ex);
            if (isNotesTab()) repaintTab();
        });
    }
    private void reviewDraft(DraftSuggestion suggestion) {
        if (draftEditor != null || !canSaveDraft(suggestion)) return;
        LinearLayout fields = ui.column(); fields.setPadding(ui.dp(20), 0, ui.dp(20), 0);
        EditText title = new EditText(ui.context); title.setHint(ui.t("Title")); title.setSingleLine(); title.setText(suggestion.title()); fields.addView(title);
        EditText description = new EditText(ui.context); description.setHint(ui.t("Description"));
        description.setText(suggestion.description()); description.setMaxLines(8); fields.addView(description);
        editingDraft = suggestion;
        draftEditor = showChild(new AlertDialog.Builder(ui.context).setTitle(ui.t("meetings.reviewDraft")).setView(fields).setNegativeButton(ui.t("Cancel"), null)
                .setPositiveButton(ui.t("meetings.saveDraft"), (dialog, which) -> {
                    String label = title.getText().toString().trim();
                    if (draftEditor != dialog || label.isEmpty() || !canSaveDraft(suggestion)) return;
                    draftEditor = null; editingDraft = null;
                    saveDraft(suggestion, label, description.getText().toString().trim());
                }));
    }
    private static DraftSuggestion suggestionAt(String chat, JSONArray suggestions, int index) {
        Object value = suggestions.opt(index);
        if (value instanceof JSONObject task)
            return new DraftSuggestion(chat, index, task.optString("title"), task.optString("description"));
        if (value instanceof String title) return new DraftSuggestion(chat, index, title, "");
        return null;
    }
    private boolean isDraftSaved(DraftSuggestion suggestion) {
        if (suggestion == null) return false;
        JSONObject saved = notes == null ? null : notes.optJSONObject("saved_drafts");
        return savedDrafts.contains(suggestion) || saved != null && suggestion.chat().equals(textValue(notes, "notes_chat_id"))
                && !textValue(saved, Integer.toString(suggestion.index())).isEmpty();
    }
    private boolean canSaveDraft(DraftSuggestion suggestion) {
        String chat = authorizedNotesChat();
        return !closed && !inBackground && canEditDraft() && !chat.isEmpty() && !selected.isEmpty()
                && suggestion.equals(suggestionAt(chat, array(notes, "task_suggestions"), suggestion.index()))
                && !isDraftSaved(suggestion);
    }
    private void saveDraft(DraftSuggestion suggestion, String title, String description) {
        main.removeCallbacks(poll); closeAPI(); loading = false; mutating = true;
        error = ""; refreshChrome(); repaintTab();
        request(selected, "draft", NativeMeetingSpool.jsonObject("notes_chat_id", suggestion.chat(), "suggestion_index", suggestion.index(),
                "title", title, "description", description), value -> {
            savedDrafts.add(suggestion);
            if (isNotesTab()) repaintTab();
        }, failure -> {
            showError(new java.io.IOException(apiErrorMessage(failure, "meetings.updateFailed")));
            if (isNotesTab()) repaintTab();
        });
    }
    private AlertDialog showChild(AlertDialog.Builder builder) {
        AlertDialog dialog = builder.create();
        child = dialog;
        dialog.setOnDismissListener(view -> {
            if (child == dialog) child = null;
            if (recordingPrompt == dialog) recordingPrompt = null;
            if (draftEditor == dialog) { draftEditor = null; editingDraft = null; }
            if (notesPicker == dialog) {
                notesPicker = null;
                if (notesEligibilityWire != null) { closeAPI(); loading = false; schedulePoll(); }
            }
        });
        dialog.show();
        return dialog;
    }
    private void renderPlayer() {
        LinearLayout row = ui.row();
        playButton = button(playing ? ui.t("meetings.pausePlayback") : ui.t("meetings.play"), playing ? "voice_pause" : "voice_play", this::togglePlay);
        row.addView(playButton);
        playbackTime = ui.text("", 12, ui.muted); row.addView(playbackTime); body.addView(row);
        seek = new SeekBar(ui.context); seek.setContentDescription(ui.t("meetings.seek"));
        seek.setMax((int) Math.min(Integer.MAX_VALUE, playbackDuration()));
        seek.setOnSeekBarChangeListener(new SeekBar.OnSeekBarChangeListener() {
            public void onStartTrackingTouch(SeekBar bar) { dragging = true; }
            public void onStopTrackingTouch(SeekBar bar) {
                dragging = false; seekTo(bar.getProgress(), playing);
                if (queuedRender) renderPreservingPosition();
            }
            public void onProgressChanged(SeekBar bar, int value, boolean user) { if (user && !dragging) seekTo(value, playing); }
        });
        body.addView(seek);
        if (detailState != null && detailState.moreChunks()) body.addView(ui.text(ui.t("Loading…"), 12, ui.muted));
        else if (missingAudio()) body.addView(ui.text(ui.t("meetings.missingAudio"), 12, ui.muted));
    }
    private long playbackDuration() {
        long end = detail == null ? 0 : detail.optLong("duration_ms");
        JSONArray chunks = array(detail, "chunks");
        for (int i = 0; i < chunks.length(); i++) { JSONObject c = chunks.optJSONObject(i); if (c != null) end = Math.max(end, c.optLong("offset_ms") + c.optLong("duration_ms")); }
        return end;
    }
    private boolean missingAudio() {
        JSONArray chunks = array(detail, "chunks"); long expected = 0;
        for (int i = 0; i < chunks.length(); i++) {
            JSONObject c = chunks.optJSONObject(i); if (c == null) continue;
            if (c.optLong("offset_ms") > expected + 2) return true;
            expected = c.optLong("offset_ms") + c.optLong("duration_ms");
        }
        return playbackDuration() > expected + 2;
    }
    private JSONObject chunkAt(long position, boolean skipGap) {
        JSONArray chunks = array(detail, "chunks");
        JSONObject nearest = null;
        for (int i = 0; i < chunks.length(); i++) {
            JSONObject c = chunks.optJSONObject(i); if (c == null) continue;
            long start = c.optLong("offset_ms");
            if (position >= start && position < start + c.optLong("duration_ms")) return c;
            if (skipGap && position < start && (nearest == null || start < nearest.optLong("offset_ms"))) nearest = c;
        }
        return nearest;
    }
    private void togglePlay() {
        if (hasRecordingControls(currentTake())) return;
        if (audioLoading) { playing = !playing; updateTimers(); return; }
        if (player != null) {
            if (playing) {
                player.pause();
                updatePlayPosition();
            } else player.start();
            playing = !playing;
            updateTimers();
            return;
        }
        seekTo(chunkAt(playPosition, true) == null ? 0 : playPosition, true);
    }
    private void seekTo(long position, boolean shouldPlay) {
        if (hasRecordingControls(currentTake())) return;
        long at = Math.max(0, Math.min(position, playbackDuration()));
        JSONObject chunk = chunkAt(at, shouldPlay);
        if (chunk == null) {
            closeAudio(); playing = false; playPosition = at; updateTimers();
            return;
        }
        long seq = chunk.optLong("seq"), start = chunk.optLong("offset_ms");
        long end = start + chunk.optLong("duration_ms");
        long targetPosition = Math.max(start, at);
        if (seq == playSeq) {
            if (audioLoading) { pendingPlayPosition = playPosition = targetPosition; updateTimers(); return; }
            if (player != null) {
                seekPrepared(player, targetPosition);
                updateTimers();
                return;
            }
        }
        closeAudio();
        NativeMeetingNetwork.Login auth = login.get();
        if (auth == null || !auth.matches(scope)) { audioError(); return; }
        NativeMeetingApi wire;
        final File target;
        try { target = File.createTempFile("meeting-playback-", ".wav", ui.context.getCacheDir()); }
        catch (Exception ex) { audioError(); return; }
        try { wire = openAPI.open(auth, scope); }
        catch (Exception ex) { target.delete(); audioError(); return; }
        playbackWire = wire; audioFile = target; audioLoading = true; playing = shouldPlay;
        playSeq = seq; pendingPlayPosition = playPosition = targetPosition;
        int epoch = audioEpoch;
        String id = selected;
        updateTimers();
        io.execute(() -> {
            boolean good;
            try (wire) { wire.verify(); wire.audio(id, seq, target); good = true; } catch (Exception ex) { good = false; }
            boolean loaded = good;
            main.post(() -> {
                if (closed || audioEpoch != epoch) { target.delete(); return; }
                playbackWire = null;
                if (!loaded) { audioError(); return; }
                try {
                    MediaPlayer media = new MediaPlayer(); player = media;
                    media.setDataSource(target.getAbsolutePath());
                    media.setOnErrorListener((m, what, extra) -> { if (m == player) audioError(); return true; });
                    media.setOnSeekCompleteListener(m -> { if (m == player) audioSeeking = false; });
                    media.setOnPreparedListener(m -> {
                        if (m != player || closed) return;
                        audioLoading = false; playOffset = start; playEnd = end; playPosition = pendingPlayPosition;
                        error = ""; refreshChrome();
                        if (playPosition != start) seekPrepared(m, playPosition);
                        if (playing) m.start();
                        updateTimers();
                    });
                    media.setOnCompletionListener(m -> {
                        if (m != player || !playing) return;
                        long next = playEnd; closeAudio();
                        seekTo(next, true);
                    });
                    media.prepareAsync();
                } catch (Exception ex) { audioError(); }
            });
        });
    }
    private void seekPrepared(MediaPlayer media, long position) {
        audioSeeking = true;
        playPosition = position;
        media.seekTo(position - playOffset, MediaPlayer.SEEK_CLOSEST);
    }
    private void audioError() { closeAudio(); playing = false; error = ui.t("meetings.audioError"); refreshChrome(); updateTimers(); }
    private void closeAudio() {
        ++audioEpoch; audioLoading = audioSeeking = false; playSeq = 0;
        if (playbackWire != null) { playbackWire.close(); playbackWire = null; }
        if (player != null) { player.release(); player = null; }
        if (audioFile != null) { audioFile.delete(); audioFile = null; }
    }
    private void updateWaveform() {
        main.removeCallbacks(waveformTick);
        if (closed || inBackground || waveform == null) return;
        NativeMeetingCapture.Snapshot live = currentTake();
        if (!hasRecordingControls(live)) return;
        waveform.showLevels(capture.waveform(live.token()));
        if (live.mode() != NativeMeetingCapture.Mode.PAUSED)
            main.postDelayed(waveformTick, NativeMeetingCapture.WAVEFORM_BUCKET_MS);
    }
    private void tick() {
        if (closed) return;
        if (playing) updatePlayPosition();
        updateTimers();
        main.postDelayed(tick, 250);
    }
    private void updatePlayPosition() {
        if (player != null && !audioLoading && !audioSeeking)
            playPosition = Math.min(playEnd, playOffset + player.getCurrentPosition());
    }
    private void updateTimers() {
        NativeMeetingCapture.Snapshot live = currentTake();
        updateInspectorTime(live);
        if (timer == null) return;
        long duration = live != null ? live.duration() : detail != null ? detail.optLong("duration_ms") : 0;
        long synced = live != null ? live.uploaded() : detail != null ? detail.optLong("uploaded_ms") : 0;
        String state = live == null ? (detail == null ? ui.t("meetings.statusUploading") : meetingStatus(detail)) : ui.t(live.mode().statusLabel());
        if (captureStatus != null) setTextIfChanged(captureStatus, state);
        setTextIfChanged(timer, captureStatus == null ? time(duration) + "  ·  " + state : time(duration));
        setTextIfChanged(uploaded, ui.t("meetings.uploaded") + " " + time(synced)
                + (live != null && duration > synced ? "  ·  " + ui.t("meetings.pending") + " " + time(duration - synced) : ""));
        if (seek != null && !dragging && !seek.isPressed()) seek.setProgress((int) playPosition);
        if (playbackTime != null) playbackTime.setText(time(playPosition) + " / " + time(playbackDuration()));
        if (playButton != null) {
            String label = playing ? ui.t("meetings.pausePlayback") : ui.t("meetings.play");
            if (!label.contentEquals(playButton.getText())) {
                playButton.setText(label);
                ui.setButtonIcon(playButton, playing ? "voice_pause" : "voice_play", 15, false);
            }
        }
        for (TextView stamp : timestamps) {
            long[] range = (long[]) stamp.getTag();
            stamp.setSelected((player != null || playPosition > 0) && playPosition >= range[0] && playPosition < range[1]);
        }
    }
    private String meetingStatus(JSONObject meeting) { return meeting.optBoolean("stale") ? ui.t("meetings.stale") : status(meeting.optString("status")); }
    private String status(String value) { return switch (value) {
        case "recording" -> ui.t("meetings.statusRecording"); case "processing" -> ui.t("meetings.statusProcessing");
        case "complete" -> ui.t("meetings.statusComplete"); case "interrupted" -> ui.t("meetings.statusInterrupted"); default -> value;
    }; }
    private boolean manage() { return detail != null && detail.optBoolean("can_manage") && !mutating; }
    private boolean canEditDraft() { return notes != null && notes.optBoolean("can_edit") && !mutating; }
    private JSONObject speakers() { JSONObject value = detail == null ? null : detail.optJSONObject("speakers"); return value == null ? new JSONObject() : value; }
    private List<String> speakerIds() { List<String> ids = new ArrayList<>(); speakers().keys().forEachRemaining(ids::add); ids.sort(String::compareTo); return ids; }
    private String speakerName(String id) { return id.isEmpty() ? ui.t("meetings.unknownSpeaker") : speakers().optString(id, id); }
    private String title(JSONObject data) { String text = data.optString("title"); return text.isEmpty() ? ui.t("meetings.meeting") : text; }
    private static JSONArray array(JSONObject data, String key) { JSONArray list = data == null ? null : data.optJSONArray(key); return list == null ? new JSONArray() : list; }
    private static String textValue(JSONObject data, String key) {
        if (data == null || data.isNull(key)) return "";
        JSONArray list = data.optJSONArray(key);
        if (list == null) return data.optString(key);
        List<String> lines = new ArrayList<>();
        for (int i = 0; i < list.length(); i++) { JSONObject item = list.optJSONObject(i); lines.add("• " + (item == null ? list.optString(i) : item.optString("title", item.optString("text")))); }
        return String.join("\n", lines);
    }
    static String time(long ms) {
        long sec = Math.max(0, ms) / 1000, hours = sec / 3600;
        return hours > 0 ? String.format(Locale.ROOT, "%d:%02d:%02d", hours, sec / 60 % 60, sec % 60) : String.format(Locale.ROOT, "%02d:%02d", sec / 60, sec % 60);
    }
    private Button button(String label, String icon, Runnable click) { Button b = ui.quietButton(label, click); if (!icon.isEmpty()) ui.setButtonIcon(b, icon, 15, false); return b; }
    private void place(LinearLayout row, Button b) { row.addView(b, new LinearLayout.LayoutParams(0, -2, 1)); }
    private void gap(int dp) { body.addView(ui.space(dp)); }
}
