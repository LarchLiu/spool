package com.cloudgeek.spool.android;

import android.app.AlertDialog;
import android.app.Dialog;
import android.graphics.Insets;
import android.graphics.drawable.StateListDrawable;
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
import android.view.WindowManager;
import android.widget.Button;
import android.widget.EditText;
import android.widget.FrameLayout;
import android.widget.ImageView;
import android.widget.LinearLayout;
import android.widget.ScrollView;
import android.widget.SeekBar;
import android.widget.TextView;
import android.window.OnBackInvokedCallback;
import android.window.OnBackInvokedDispatcher;
import java.io.File;
import java.nio.charset.StandardCharsets;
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
import java.util.regex.Pattern;
import org.json.JSONArray;
import org.json.JSONObject;

/** Native archive/detail page. The recorder and durable uploader outlive this window. */
final class NativeMeetingWindow extends Dialog {
    interface Record { void start(String title, Consumer<Exception> failed); }
    private final NativeUi ui;
    private final NativeDomainPresentation presentation;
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
    private ArchiveEntry activeArchiveEntry;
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
    private NativeMeetingNetwork.Dialogue dialogue;
    private NativeMeetingNetwork.DialogueReview dialogueReview;
    private String dialogueError = "", dialogueSubmitError = "", dialogueReviewError = "";
    private boolean startingDialogue;
    private static final int TRANSCRIPT_PAGE_SIZE = 40, MAX_SPEAKER_NAME_CHARACTERS = 80;
    // 与 Go 的 strings.TrimSpace 一致：包括 NEL，不包括 BOM。
    // 使用基础字符类别，避免 Android 8/9 不支持的 Is 属性前缀。
    private static final Pattern NAME_WHITESPACE = Pattern.compile("^[\\s\\p{Z}\\u0085]+|[\\s\\p{Z}\\u0085]+\\z");
    private int dialoguePage;
    private record DraftSuggestion(String chat, int index, String title, String description) {}
    private final Set<DraftSuggestion> savedDrafts = new HashSet<>();
    private Dialog child;
    private NativeDomainPresentation childPresentation;
    private NativeDialog titleEditor, dialogueNamesEditor;
    private boolean inBackground, loadedArchive, openInitialArchive = true;
    private String selected = "", localToken = "", tab = "transcript", filter = "", speaker = "";
    private String error = "", loadError = "", notesError = "", notesSubmitError = "";
    private boolean loadFailed;
    private String requestedNotesChat = "", replacedNotesChat = "", deniedNotesChat = "";
    private boolean canRecord, canManageRecordings = true, closed, mutating, loading, startingNotes, dragging, queuedRender;
    private NotesPicker notesPicker;
    private record WorkflowChoice(String meeting, NativeModelSelection selection, JSONObject values, String source) {}
    private WorkflowChoice notesWorkflowChoice, dialogueWorkflowChoice;
    private AlertDialog draftEditor, recordingPrompt;
    private DraftSuggestion editingDraft;
    private OnBackInvokedCallback backCallback;
    private EditText search;
    private int navigation, audioEpoch, transcriptPage;
    private TextView timer, captureStatus, uploaded, playbackTime, unavailableAudioNotice;
    private final View controlDivider;
    private NativeMeetingWaveform waveform;
    private Button playButton;
    private SeekBar seek;
    private final ArrayList<TextView> timestamps = new ArrayList<>();
    private MediaPlayer player;
    private NativeMeetingApi playbackWire, apiWire, notesEligibilityWire;
    private File audioFile;
    private long playOffset, playPosition, playEnd, playSeq, pendingPlayPosition;
    private boolean audioLoading, audioSeeking, playing, unavailableAudio;

    NativeMeetingWindow(NativeUi ui, NativeMeetingSpool.Scope scope, NativeMeetingCapture capture, String name,
                        Supplier<NativeMeetingNetwork.Login> login, Executor io, Record record, Consumer<String> openChat, String initialID) {
        this(ui, scope, capture, name, login, io, record, openChat, initialID, NativeMeetingNetwork::new);
    }
    NativeMeetingWindow(NativeUi parent, NativeMeetingSpool.Scope scope, NativeMeetingCapture capture, String name,
                        Supplier<NativeMeetingNetwork.Login> login, Executor io, Record record, Consumer<String> openChat,
                        String initialID, NativeMeetingApi.Open openAPI) {
        super(parent.context);
        viewport = new FrameLayout(parent.context);
        presentation = new NativeDomainPresentation(parent, viewport);
        NativeUi ui = presentation.ui;
        this.ui = ui; this.projectName = name; this.scope = scope; this.capture = capture;
        this.login = login; this.io = io; this.record = record; this.openChat = openChat; this.openAPI = openAPI;
        requestWindowFeature(Window.FEATURE_NO_TITLE);
        LinearLayout root = ui.column(); presentation.surface(root, "surface", 0, false);
        viewport.setOnApplyWindowInsetsListener((view, insets) -> {
            if (Build.VERSION.SDK_INT >= 30) {
                Insets safe = insets.getInsets(WindowInsets.Type.systemBars() | WindowInsets.Type.displayCutout() | WindowInsets.Type.ime());
                view.setPadding(safe.left, safe.top, safe.right, safe.bottom);
            } else view.setPadding(insets.getSystemWindowInsetLeft(), insets.getSystemWindowInsetTop(), insets.getSystemWindowInsetRight(), insets.getSystemWindowInsetBottom());
            return insets;
        });
        archiveButton = presentation.icon("menu", 17, ui.t("meetings.archive"), this::toggleArchive);
        archiveButton.setTooltipText(ui.t("meetings.archive"));
        NativeProjectPluginToolbar header = new NativeProjectPluginToolbar(ui,
                archiveButton, "audio_lines", ui.t("meetings.title"), name);
        String recordLabel = ui.t("meetings.record");
        start = presentation.button(recordLabel, false, this::promptRecording);
        start.setContentDescription(recordLabel);
        start.setTooltipText(recordLabel);
        start.setTextColor(ui.notificationFailed);
        start.setBackground(ui.states(ui.elevated, 8, ui.borderStrong, ui.controlActive, ui.elevated));
        ui.setButtonIcon(start, "mic", 15, false);
        LinearLayout.LayoutParams recordBounds = new LinearLayout.LayoutParams(-2, -2);
        recordBounds.setMarginEnd(ui.dp(4));
        start.setMinimumHeight(ui.dp(34));
        start.setPadding(ui.dp(10), ui.dp(4), ui.dp(10), ui.dp(4));
        presentation.padding(start, 4, 4);
        presentation.padding(start, 4, 4);
        presentation.textColor(start, "error");
        header.addView(start, recordBounds);
        inspectorButton = presentation.icon("files", 17, ui.t("meetings.details"), this::toggleInspector);
        inspectorButton.setTooltipText(ui.t("meetings.details"));
        header.addView(inspectorButton);
        header.addView(presentation.icon("close", 17, ui.t("Close"), this::dismiss));
        header.setMinimumHeight(ui.dp(56));
        root.addView(header, new LinearLayout.LayoutParams(-1, -2)); root.addView(ui.divider());
        content = new FrameLayout(ui.context);
        detailLayout = ui.row();
        mainContent = ui.column();
        detailLayout.addView(mainContent, new LinearLayout.LayoutParams(0, -1, 1));
        content.addView(detailLayout, new FrameLayout.LayoutParams(-1, -1));
        root.addView(content, new LinearLayout.LayoutParams(-1, 0, 1));
        inspectorScroll = NativeDomainPresentation.scroll(ui);
        inspectorScroll.setFillViewport(true);
        inspectorBody = ui.padded(16, 12); presentation.padding(inspectorBody, 12, 12);
        inspectorScroll.addView(inspectorBody);
        content.addOnLayoutChangeListener((view, left, top, right, bottom, oldLeft, oldTop, oldRight, oldBottom) -> {
            if (right - left == oldRight - oldLeft) return;
            boolean wide = right - left > ui.dp(940);
            if (wide != wideInspector) { wideInspector = wide; updateInspector(); }
            positionRecordingControls();
        });
        remoteNotice = new LoadNotice(mainContent); notice = addNotice(mainContent);
        scroll = NativeDomainPresentation.scroll(ui); scroll.setFillViewport(true);
        body = ui.column(); body.setPadding(ui.dp(16), ui.dp(8), ui.dp(16), ui.dp(20));
        presentation.padding(body, 8, 20);
        body.setFocusableInTouchMode(true);
        body.setDescendantFocusability(LinearLayout.FOCUS_BEFORE_DESCENDANTS);
        scroll.addView(body); mainContent.addView(scroll, new LinearLayout.LayoutParams(-1, 0, 1));
        controlDivider = ui.divider(); mainContent.addView(controlDivider);
        controls = ui.row(); controls.setGravity(Gravity.CENTER);
        controls.setPadding(ui.dp(12), ui.dp(8), ui.dp(12), ui.dp(8));
        presentation.padding(controls, 8, 8); mainContent.addView(controls);
        viewport.addView(root, new FrameLayout.LayoutParams(-1, -1));
        setContentView(viewport); setCanceledOnTouchOutside(false);
        Window window = getWindow();
        if (window != null) {
            if (Build.VERSION.SDK_INT >= 30) window.setDecorFitsSystemWindows(false);
            presentation.paint(viewport, next -> {
                viewport.setBackgroundColor(next.palette.surface);
                NativeWindow.palette(window, next.palette);
            });
        }
        NativeMeetingCapture.Snapshot live = local();
        if (live != null) { localToken = live.token(); selected = live.id(); } else selected = initialID;
    }
    private TextView addNotice(LinearLayout parent) {
        TextView view = presentation.label("", "text.secondary"); view.setPadding(ui.dp(16), ui.dp(8), ui.dp(16), ui.dp(8));
        presentation.padding(view, 8, 8);
        view.setAccessibilityLiveRegion(View.ACCESSIBILITY_LIVE_REGION_POLITE); parent.addView(view);
        return view;
    }
    private final class LoadNotice {
        private final LinearLayout row = ui.row();
        private final TextView message = presentation.label("", "text.secondary");
        private final Button retry = button(ui.t("Retry"), "", NativeMeetingWindow.this::load);
        LoadNotice(LinearLayout parent) {
            row.setPadding(ui.dp(16), ui.dp(8), ui.dp(12), ui.dp(8));
        presentation.padding(row, 8, 8);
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
        if (dialogueNamesEditor != null && !mutating) dialogueNamesEditor.dismiss();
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
        ScrollView list = NativeDomainPresentation.scroll(ui);
        list.setFillViewport(true);
        archiveBody = ui.padded(6, 12);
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
        archiveDrawer = null; archiveBody = null; archiveNotice = null; activeArchiveEntry = null;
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
        presentation.close();
    }
    NativeUi presentationUi() { return ui; }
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
        unavailableAudio = false;
        detail = null; detailState = null; transcriptPage = 0; clearDialogue(); clearNotes(); forgetPendingNotes(); deniedNotesChat = "";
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
                if (isDialogueTab()) loadDialogue(false);
                else if (!notesChat().isEmpty() && isNotesTab()) reviewNotes(id);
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
        if (notesPicker != null && !notesPicker.eligible()) notesPicker.dismiss();
        if (titleEditor != null && !detail.optBoolean("can_manage")) titleEditor.dismiss();
        if (dialogueNamesEditor != null && !detail.optBoolean("can_manage")) dialogueNamesEditor.dismiss();
        loadError = ""; loadFailed = false;
        if (repaint || transcriptChanged && isNotesTab()) renderPreservingPosition();
        else { refreshChrome(); updateTimers(); }
        if (transcriptChanged && transcriptResults != null && tab.equals("transcript")) segments(transcriptResults);
    }
    private boolean isNotesTab() { return tab.equals("notes") || tab.equals("tasks"); }
    private boolean isDialogueTab() { return tab.equals("dialogue"); }
    private void clearDialogue() {
        dialogue = null; dialogueReview = null; dialoguePage = 0; startingDialogue = false;
        dialogueError = dialogueSubmitError = dialogueReviewError = "";
        if (notesPicker != null && notesPicker.forDialogue) notesPicker.dismiss();
        if (dialogueNamesEditor != null) dialogueNamesEditor.dismiss();
    }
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
        if (notesPicker != null && !notesPicker.forDialogue) notesPicker.dismiss();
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
    private record DialogueSnapshot(NativeMeetingNetwork.Dialogue draft, NativeMeetingNetwork.DialogueReview review, boolean reviewFailed) {}

    private void loadDialogue(boolean more) {
        if (closed || inBackground || loading || mutating || selected.isEmpty() || !isDialogueTab()) return;
        var previous = dialogue;
        var previousReview = dialogueReview;
        String id = selected;
        requestValue(id, "dialogue", (DialogueSnapshot next) -> {
            boolean repaint = !next.draft().equals(dialogue) || !java.util.Objects.equals(next.review(), dialogueReview)
                    || next.reviewFailed() != !dialogueReviewError.isEmpty() || !dialogueError.isEmpty();
            dialogue = next.draft(); dialogueReview = next.review();
            dialogueError = "";
            dialogueReviewError = next.reviewFailed() ? ui.t("meetings.connectionLost") : "";
            if (notesPicker != null && !notesPicker.eligible()) notesPicker.dismiss();
            if (dialogueNamesEditor != null && !canEditDialogueNames()) dialogueNamesEditor.dismiss();
            if (repaint && isDialogueTab()) repaintTab();
        }, ex -> {
            if (accessLost(ex)) clearDialogue();
            dialogueError = ui.t(accessLost(ex) ? "meetings.dialogueUnavailable" : "meetings.connectionLost");
            if (isDialogueTab()) repaintTab();
        }, (wire, publish, clear) -> {
            var draft = NativeMeetingNetwork.readDialogue(wire, id, previous, more);
            if (!draft.status().equals("complete")) return new DialogueSnapshot(draft, null, false);
            NativeMeetingNetwork.DialogueReview review;
            try { review = NativeMeetingNetwork.readDialogueReview(wire, id); }
            catch (Exception ex) {
                if (ex instanceof NativeMeetingNetwork.Failure failure && failure.status == 401) throw ex;
                return new DialogueSnapshot(draft, accessLost(ex) ? null : previousReview, true);
            }
            // A request for the draft might have preceded the review's commit.
            if (review.status().equals("complete") && (previousReview == null || !previousReview.status().equals("complete")))
                draft = NativeMeetingNetwork.readDialogue(wire, id, draft, false);
            return new DialogueSnapshot(draft, draft.status().equals("complete") ? review : null, false);
        });
    }
    private void denyNotes(String chat, String message) {
        clearNotes(); deniedNotesChat = chat; notesError = message;
        if (isNotesTab()) repaintTab();
    }
    private static boolean accessLost(Exception ex) {
        return ex instanceof NativeMeetingNetwork.Failure api && (api.status == 403 || api.status == 404);
    }
    private void request(String id, String action, JSONObject body, Consumer<JSONObject> success) {
        request(id, action, body, success, null);
    }
    private void request(String id, String action, JSONObject body, Consumer<JSONObject> success, Consumer<Exception> failedRequest) {
        NativeMeetingDetail.State previous = detailState;
        requestValue(id, action, success, failedRequest, (wire, publish, clear) -> {
            try {
                if (action.equals("read") && !id.isEmpty()) {
                    NativeMeetingDetail.poll(wire, id, previous, publish);
                    return null;
                }
                return wire.request(id, action, body);
            } catch (NativeMeetingNetwork.Failure ex) {
                if (!action.equals("read") || ex.status != 404 && ex.status != 403) throw ex;
                clear.run();
                return recoverRead(wire, id, ex);
            }
        });
    }
    private interface MeetingCall<T> {
        T run(NativeMeetingApi wire, Consumer<NativeMeetingDetail.State> publish, Runnable clear) throws Exception;
    }
    private <T> void requestValue(String id, String action, Consumer<T> success, Consumer<Exception> failedRequest, MeetingCall<T> call) {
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
        io.execute(() -> {
            T result = null; Exception failed = null;
            try (wire) {
                wire.verify();
                result = call.run(wire, state -> main.post(() -> {
                    if (currentRequest(epoch, wire, auth)) acceptDetail(state);
                }), () -> main.post(() -> {
                    if (currentRequest(epoch, wire, auth)) clearRemoteMeetings();
                }));
            } catch (Exception ex) { failed = ex; }
            T value = result; Exception failure = failed;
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
                    if (authorization != null && value instanceof JSONObject archive
                            && (archive.has("can_manage_recordings") || archive.optBoolean("can_record"))) {
                        capture.projectAuthorization(authorization,
                                archive.optBoolean("can_manage_recordings", archive.optBoolean("can_record")), archive.optJSONArray("meetings"));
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
        closeAudio(); playing = unavailableAudio = false; playPosition = playEnd = 0;
        detail = null; detailState = null; transcriptPage = 0;
        clearDialogue(); clearNotes(); forgetPendingNotes(); deniedNotesChat = "";
        if (child != null) child.dismiss();
        loadError = ui.t("Loading…"); loadFailed = false;
        render();
    }
    private boolean currentRequest(int epoch, NativeMeetingApi wire, NativeMeetingNetwork.Login auth) {
        return !closed && navigation == epoch && apiWire == wire && currentLogin(auth);
    }
    private boolean currentLogin(NativeMeetingNetwork.Login auth) {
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
        timer = captureStatus = uploaded = playbackTime = unavailableAudioNotice = null; playButton = null; seek = null;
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
        presentation.padding(overview, 20, 20);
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
        overview.addView(presentation.gap(8));
        TextView title = presentation.label(ui.t("meetings.title"), "text.title");
        title.setGravity(Gravity.CENTER);
        androidx.core.view.ViewCompat.setAccessibilityHeading(title, true);
        overview.addView(title);
        overview.addView(presentation.gap(8));
        TextView message = presentation.label(ui.t(meetings.length() == 0 ? "meetings.empty" : "meetings.selectMeeting"), "text.body");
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
        activeArchiveEntry = null;
        NativeMeetingCapture.Snapshot live = local();
        List<NativeMeetingCapture.RejectedRecording> rejected = capture.rejectedRecordings(login.get(), scope);
        for (NativeMeetingCapture.RejectedRecording item : rejected) renderRejected(archiveBody, item);
        for (int i = 0; i < meetings.length(); i++) {
            JSONObject meeting = meetings.optJSONObject(i);
            if (meeting == null) continue;
            String id = meeting.optString("id");
            addArchiveEntry(meeting, live != null && !id.isEmpty() && id.equals(live.id()) ? live : null);
        }
        if (live != null && activeArchiveEntry == null) {
            addArchiveEntry(currentTake() != null && !live.id().isEmpty() ? detail : null, live);
        }
        if (loadedArchive && archiveBody.getChildCount() == 0) {
            TextView empty = presentation.label(ui.t("meetings.empty"), "text.secondary");
            empty.setPadding(ui.dp(10), 0, ui.dp(10), 0);
        presentation.padding(empty, 0, 0);
            archiveBody.addView(empty);
        }
    }
    private void addArchiveEntry(JSONObject meeting, NativeMeetingCapture.Snapshot live) {
        String id = meeting == null ? "" : meeting.optString("id");
        boolean current = live != null && live.token().equals(localToken) || !id.isEmpty() && id.equals(selected);
        String title = meeting == null ? live.title() : title(meeting);
        if (title.isEmpty()) title = ui.t("meetings.meeting");
        ArchiveEntry entry = new ArchiveEntry(title, meeting == null ? 0 : meeting.optLong("created_at"), current, () -> {
            if (current) closeArchive();
            else if (live != null) followRecording();
            else navigate(id);
        });
        if (live == null) entry.update(meeting.optLong("duration_ms"), meetingStatus(meeting));
        else {
            entry.update(live.duration(), ui.t(live.mode().statusLabel()));
            activeArchiveEntry = entry;
        }
        archiveBody.addView(entry, new LinearLayout.LayoutParams(-1, -2));
    }
    private final class ArchiveEntry extends LinearLayout {
        private final TextView metadata, status;
        private final String date;

        ArchiveEntry(String title, long created, boolean current, Runnable open) {
            super(ui.context);
            date = created > 0 ? DateFormat.getDateInstance(DateFormat.DEFAULT, Locale.forLanguageTag(ui.locale)).format(new Date(created)) : "";
            setOrientation(HORIZONTAL);
            StateListDrawable background = new StateListDrawable();
            background.addState(new int[]{android.R.attr.state_pressed}, ui.shape(ui.controlActive, 8, 0));
            background.addState(new int[]{android.R.attr.state_selected}, ui.shape(ui.selected, 8, ui.moreContrast() ? ui.borderStrong : 0));
            background.addState(new int[]{android.R.attr.state_hovered}, ui.shape(ui.hover, 8, 0));
            background.addState(new int[0], ui.shape(0, 8, 0));
            setBackground(background);
            setPadding(ui.dp(10), ui.dp(9), ui.dp(10), ui.dp(9)); presentation.padding(this, 9, 9);
            presentation.paint(this, next -> {
                WebPalette palette = next.palette;
                setBackground(ui.states(isSelected() ? palette.selected : 0, presentation.corner(next, 8),
                        isSelected() && next.moreContrast ? NativeDomainPresentation.color(next, "border") : 0, palette.controlActive, isSelected() ? palette.selected : 0, palette.hover));
            });
            setBaselineAligned(false);
            ImageView icon = ui.decorativeIcon("audio_lines", 14);
            icon.setImageTintList(android.content.res.ColorStateList.valueOf(ui.text));
            LayoutParams iconBounds = new LayoutParams(ui.dp(14), ui.dp(14));
            iconBounds.topMargin = ui.dp(2);
            iconBounds.setMarginEnd(ui.dp(6));
            addView(icon, iconBounds);
            LinearLayout labels = ui.column();
            labels.addView(presentation.label(title, "text.heading.sm"));
            metadata = presentation.label("", "text.meta");
            status = presentation.label("", "text.meta");
            labels.addView(metadata);
            labels.addView(status);
            addView(labels, new LayoutParams(0, -2, 1));
            setSelected(current);
            setFocusable(true);
            setOnClickListener(view -> open.run());
            ui.buttonKeys(this);
        }
        void update(long duration, String state) {
            setTextIfChanged(metadata, date.isEmpty() ? time(duration) : date + " · " + time(duration));
            setTextIfChanged(status, state);
        }
    }
    private void renderRejected(LinearLayout target, NativeMeetingCapture.RejectedRecording rejected) {
        TextView title = presentation.label(rejected.title(), "text.heading.sm");
        if (target == archiveBody) {
            title.setPaddingRelative(ui.dp(10), 0, ui.dp(10), 0);
            ui.setButtonIcon(title, "audio_lines", 14, false);
        }
        target.addView(title);
        target.addView(presentation.label(ui.t(rejected.error()), "text.secondary"));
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
        LinearLayout top = ui.row(); top.addView(presentation.label(title, "text.title"), new LinearLayout.LayoutParams(0, -2, 1));
        if (manage()) top.addView(presentation.icon("pencil", 18, ui.t("meetings.editTitle"), () -> editTitle(title)));
        body.addView(top);
        long created = detail == null ? 0 : detail.optLong("created_at");
        if (created > 0) body.addView(presentation.label(DateFormat.getDateTimeInstance().format(new Date(created)), "text.secondary"));
        gap(10);
        for (NativeMeetingCapture.RejectedRecording rejected : renderedRejected) renderRejected(body, rejected);
        if (recording) {
            if (player != null || audioLoading) closeAudio();
            playing = false; playPosition = 0;
            LinearLayout microphone = detailCard(body);
            String label = ui.t("meetings.microphoneLevel");
            TextView meterLabel = presentation.label(label, "text.label");
            meterLabel.setImportantForAccessibility(View.IMPORTANT_FOR_ACCESSIBILITY_NO); // The meter owns this label.
            microphone.addView(meterLabel);
            microphone.addView(presentation.gap(6));
            waveform = new NativeMeetingWaveform(ui, label);
            microphone.addView(waveform, new LinearLayout.LayoutParams(-1, ui.dp(44)));
        } else {
            timer = presentation.label("", "text.heading.sm"); body.addView(timer);
            uploaded = presentation.label("", "text.secondary"); body.addView(uploaded); gap(8);
            if (detail != null) {
                JSONArray chunks = array(detail, "chunks");
                if (chunks.length() > 0) renderPlayer();
                else body.addView(presentation.label(ui.t(detailState != null && detailState.moreChunks() ? "Loading…" : "meetings.noAudio"), "text.secondary"));
            }
        }
        gap(12);
        NativeTabs tabs = new NativeTabs(ui, ui.t("meetings.title"), NativeTabs.Size.COMPACT);
        tabs.addTab("transcript", ui.t("meetings.transcript"), () -> selectTab(tabs, "transcript"));
        tabs.addTab("dialogue", ui.t("meetings.dialogue"), () -> selectTab(tabs, "dialogue"));
        tabs.addTab("notes", ui.t("meetings.notes"), () -> selectTab(tabs, "notes"));
        tabs.addTab("tasks", ui.t("meetings.tasks"), () -> selectTab(tabs, "tasks"));
        tabs.select(tab);
        body.addView(tabs, new LinearLayout.LayoutParams(-1, -2)); gap(10);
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
        captureStatus = presentation.label("", "text.heading.sm");
        presentation.textColor(captureStatus, "error");
        ui.setButtonIcon(captureStatus, "mic", 15, false);
        captureCard.addView(captureStatus);
        captureCard.addView(presentation.gap(6));
        LinearLayout clock = ui.row();
        clock.setBaselineAligned(true);
        TextView elapsed = presentation.label(ui.t("meetings.recordedTime"), "text.secondary");
        elapsed.setPadding(0, 0, ui.dp(8), 0);
        presentation.padding(elapsed, 0, 0);
        clock.addView(elapsed);
        timer = presentation.label("", "text.heading.md"); clock.addView(timer);
        captureCard.addView(clock);
        uploaded = presentation.label("", "text.secondary"); captureCard.addView(uploaded);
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
        presentation.padding(controls, 8, inline ? 0 : 8);
        controlDivider.setVisibility(!inline && controls.getVisibility() == View.VISIBLE ? View.VISIBLE : View.GONE);
    }
    private LinearLayout detailCard(LinearLayout parent) {
        LinearLayout card = ui.padded(13, 12);
        presentation.padding(card, 12, 12); presentation.surface(card, "surface", 12, true);
        parent.addView(card, new LinearLayout.LayoutParams(-1, -2));
        return card;
    }
    private Button outlineButton(String label, String icon, int color, Runnable click) {
        Button button = presentation.button(label, false, click);
        presentation.textColor(button, color == ui.notificationFailed ? "error" : "text");
        button.setBackground(ui.states(ui.elevated, 8, ui.borderStrong, ui.controlActive, ui.elevated));
        if (!icon.isEmpty()) ui.setButtonIcon(button, icon, 15, false);
        return button;
    }
    private void renderInspector() {
        JSONObject known = speakers();
        String device = textValue(detail, "device");
        if (device.isEmpty() && currentTake() != null) device = "Android";
        boolean local = currentTake() != null;
        String signature = known + "\n" + device + "\n" + local;
        if (signature.equals(inspectorContents)) return;
        inspectorContents = signature;
        inspectorBody.removeAllViews();
        LinearLayout people = detailCard(inspectorBody);
        TextView peopleTitle = presentation.label(ui.t("meetings.speakers"), "text.heading.sm");
        ui.setButtonIcon(peopleTitle, "people", 15, false);
        people.addView(peopleTitle);
        if (known.length() == 0) {
            people.addView(presentation.gap(6));
            people.addView(presentation.label(ui.t("meetings.noSpeakers"), "text.secondary"));
        }
        for (String id : speakerIds()) {
            String name = speakerName(id);
            LinearLayout row = ui.row();
            row.setMinimumHeight(ui.dp(32));
            row.addView(presentation.label(name, "text.ui"), new LinearLayout.LayoutParams(0, -2, 1));
            people.addView(row, new LinearLayout.LayoutParams(-1, -2));
        }
        inspectorBody.addView(presentation.gap(12));
        LinearLayout sync = detailCard(inspectorBody);
        sync.addView(presentation.label(ui.t("meetings.sync"), "text.heading.sm"));
        sync.addView(presentation.gap(8));
        inspectorDuration = inspectorValue(sync, local ? "meetings.recordedTime" : "meetings.duration", "");
        inspectorUploaded = inspectorValue(sync, "meetings.uploaded", "");
        inspectorValue(sync, "meetings.device", device.isEmpty() ? "—" : device);
        inspectorValue(sync, "Project", projectName);
    }
    private TextView inspectorValue(LinearLayout card, String key, String text) {
        LinearLayout row = ui.row();
        row.setPadding(0, ui.dp(3), 0, ui.dp(3));
        presentation.padding(row, 3, 3);
        row.addView(presentation.label(ui.t(key), "text.meta"), new LinearLayout.LayoutParams(0, -2, 1));
        TextView value = presentation.label(text, "text.ui");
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
    private void selectTab(NativeTabs tabs, String key) {
        if (key.equals(tab)) return;
        tab = key;
        tabs.select(key);
        repaintTab();
        if (isDialogueTab() && detail != null) loadDialogue(false);
        else if (isNotesTab()) load();
    }
    private void repaintTab() {
        search = null; transcriptResults = null;
        section.removeAllViews(); timestamps.clear();
        // Keep the focused search field mounted while its results change.
        if (tab.equals("transcript")) { transcript(); return; }
        if (isDialogueTab()) { renderDialogue(); return; }
        String chat = notesChat(), link = authorizedNotesChat();
        JSONObject output = link.isEmpty() ? null : notes;
        String notesStatus = textValue(output, "status");
        String state = !notesSubmitError.isEmpty() ? notesSubmitError : notesError.isEmpty() ? switch (notesStatus) {
            case "failed", "stopped", "interrupted" -> ui.t("meetings.notesFailed");
            case "ready", "running" -> ui.t("meetings.notesRunning");
            default -> startingNotes || output == null && !chat.isEmpty() ? ui.t("meetings.notesRunning") : "";
        } : notesError;
        if (!state.isEmpty()) {
            TextView message = presentation.label(state, "text.secondary");
            message.setAccessibilityLiveRegion(View.ACCESSIBILITY_LIVE_REGION_POLITE);
            section.addView(message);
        }
        if (tab.equals("notes")) {
            String saved = textValue(output, "notes");
            if (!saved.isEmpty()) section.addView(presentation.label(saved, "text.body"));
            else if (state.isEmpty()) section.addView(presentation.label(ui.t("meetings.noNotes"), "text.secondary"));
        } else {
            JSONArray suggestions = array(output, "task_suggestions");
            boolean any = false;
            for (int i = 0; i < suggestions.length(); i++) {
                DraftSuggestion suggestion = suggestionAt(chat, suggestions, i);
                if (suggestion == null) continue;
                if (any) section.addView(ui.divider());
                any = true;
                LinearLayout item = ui.padded(0, 8);
                item.addView(presentation.label(suggestion.title(), "text.heading.sm"));
                if (!suggestion.description().isEmpty()) item.addView(presentation.label(suggestion.description(), "text.body"));
                if (isDraftSaved(suggestion)) {
                    TextView saved = presentation.label(ui.t("Saved"), "text.meta");
                    saved.setAccessibilityLiveRegion(View.ACCESSIBILITY_LIVE_REGION_POLITE);
                    item.addView(saved);
                } else if (output.optBoolean("can_edit")) {
                    Button review = outlineButton(ui.t("meetings.reviewDraft"), "", ui.text, () -> reviewDraft(suggestion));
                    review.setEnabled(!mutating);
                    LinearLayout.LayoutParams bounds = new LinearLayout.LayoutParams(-2, -2);
                    bounds.topMargin = ui.dp(6);
                    item.addView(review, bounds);
                }
                section.addView(item);
            }
            if (!any && state.isEmpty()) section.addView(presentation.label(ui.t("meetings.noTasks"), "text.secondary"));
        }
        String inputLabel = switch (textValue(output, "input_source")) {
            case "dialogue" -> ui.t("meetings.notesInputDialogue");
            case "transcript" -> ui.t("meetings.notesInputTranscript");
            case "transcript_fallback" -> ui.t("meetings.notesInputTranscriptFallback");
            default -> "";
        };
        if (!inputLabel.isEmpty()) section.addView(presentation.label(inputLabel, "text.meta"));
        String agent = agentLabel(textValue(output, "backend"));
        if (notesStatus.equals("completed") && !agent.isEmpty()) {
            List<String> selection = new ArrayList<>(List.of(agent));
            String model = textValue(output, "model"), effort = textValue(output, "reasoning_effort");
            if (!model.isEmpty()) selection.add(model);
            if (!effort.isEmpty()) selection.add(NativeAgentModelMenu.effortLabel(ui, effort));
            section.addView(presentation.label(ui.t("meetings.notesGeneratedBy", "agent", String.join(" · ", selection)), "text.meta"));
        }
        boolean generate = canGenerateNotes();
        if (link.isEmpty() && !generate) return;
        LinearLayout actions = ui.row();
        if (!link.isEmpty()) actions.addView(outlineButton(ui.t("meetings.openNotesChat"), "", ui.text, () -> {
            if (closed || inBackground || !link.equals(authorizedNotesChat())) return;
            dismiss(); openChat.accept(link);
        }), new LinearLayout.LayoutParams(-2, -2));
        if (generate) {
            LinearLayout.LayoutParams bounds = link.isEmpty() ? new LinearLayout.LayoutParams(-2, -2)
                    : new LinearLayout.LayoutParams(0, -2, 1);
            if (!link.isEmpty()) bounds.setMarginStart(ui.dp(8));
            actions.addView(outlineButton(ui.t(notesAction()), "", ui.text, this::chooseNotesAgent), bounds);
        }
        section.addView(presentation.gap(8));
        section.addView(actions);
    }
    private String dialogueAction() {
        return dialogue != null && dialogue.status().equals("failed") ? "meetings.dialogueRetry" : "meetings.dialogueGenerate";
    }
    private boolean canGenerateDialogue() {
        return manage() && !startingDialogue && !selected.isEmpty() && dialogue != null && dialogueError.isEmpty()
                && dialogue.canGenerate() && dialogue.maxSpeakers() > 0
                && (dialogue.status().equals("idle") || dialogue.status().equals("failed"));
    }
    private void dialogueNotice(String label) {
        TextView message = presentation.label(label, "text.secondary");
        message.setAccessibilityLiveRegion(View.ACCESSIBILITY_LIVE_REGION_POLITE);
        section.addView(message);
    }
    private void renderDialogue() {
        String status = dialogue == null ? "" : dialogue.status();
        if (startingDialogue) status = "pending";
        String message = switch (status) {
            case "pending" -> "meetings.dialoguePending";
            case "running" -> "meetings.dialogueRunning";
            case "failed" -> "meetings.dialogueFailed";
            case "idle" -> canGenerateDialogue() ? "meetings.dialogueIdle" : "meetings.dialogueUnavailable";
            default -> "";
        };
        if (!message.isEmpty()) dialogueNotice(ui.t(message));
        if (status.isEmpty() && dialogueError.isEmpty())
            dialogueNotice(ui.t(selected.isEmpty() ? "meetings.dialogueUnavailable" : "Loading…"));
        if (status.equals("idle") && !canGenerateDialogue() && detail != null && dialogue.maxDuration() > 0
                && detail.optLong("duration_ms") > dialogue.maxDuration())
            dialogueNotice(ui.t("meetings.dialogueDurationLimit", "minutes", dialogue.maxDuration() / 60_000L));
        if (!dialogueError.isEmpty() || !dialogueReviewError.isEmpty()) {
            dialogueNotice(!dialogueError.isEmpty() ? dialogueError : dialogueReviewError);
            section.addView(outlineButton(ui.t("Retry"), "", ui.text, () -> loadDialogue(false)), new LinearLayout.LayoutParams(-2, -2));
        }
        if (!dialogueSubmitError.isEmpty()) dialogueNotice(dialogueSubmitError);
        if (canGenerateDialogue()) section.addView(outlineButton(ui.t(dialogueAction()), "", ui.text, () -> chooseMeetingAgent(true)),
                new LinearLayout.LayoutParams(-2, -2));
        if (!status.equals("complete")) return;
        int detected = dialogue.detectedSpeakerCount();
        int requested = dialogue.requestedSpeakerCount();
        if (detected > 0 && detected < requested)
            dialogueNotice(ui.t("meetings.dialogueSpeakerShortfall", "detected", detected, "requested", requested));
        if (canEditDialogueNames()) section.addView(outlineButton(ui.t("meetings.dialogueEditSpeakerNames"), "pencil", ui.text, this::editDialogueNames),
                new LinearLayout.LayoutParams(-2, -2));
        if (dialogueReview != null) {
            String reviewStatus = switch (dialogueReview.status()) {
                case "pending" -> ui.t("meetings.dialogueReviewPending");
                case "running" -> ui.t("meetings.dialogueReviewRunning");
                case "failed" -> ui.t("meetings.dialogueReviewFailed");
                case "complete" -> dialogueReview.updatedCount() < 0 ? ui.t("meetings.dialogueReviewComplete")
                        : ui.t("meetings.dialogueReviewUpdated", "count", dialogueReview.updatedCount());
                default -> "";
            };
            if (!reviewStatus.isEmpty()) dialogueNotice(reviewStatus);
        }
        List<NativeMeetingNetwork.DialogueLine> lines = dialogue.lines();
        if (lines.isEmpty()) dialogueNotice(ui.t("meetings.dialogueEmpty"));
        int lastPage = Math.max(0, (lines.size() - 1) / TRANSCRIPT_PAGE_SIZE);
        dialoguePage = Math.min(dialoguePage, lastPage);
        int first = dialoguePage * TRANSCRIPT_PAGE_SIZE;
        boolean live = hasRecordingControls(currentTake()), hasChunks = array(detail, "chunks").length() > 0;
        for (int i = first; i < Math.min(first + TRANSCRIPT_PAGE_SIZE, lines.size()); i++) {
            var line = lines.get(i);
            LinearLayout row = ui.row(), copy = ui.column();
            addTimestamp(row, line.start(), line.end(), live, hasChunks);
            String name = switch (line.speaker()) {
                case -1 -> ui.t("meetings.dialogueOverlap");
                case 0 -> ui.t("meetings.unknownSpeaker");
                default -> dialogueSpeakerName(line.speaker());
            };
            copy.setPadding(ui.dp(8), ui.dp(9), ui.dp(8), ui.dp(9));
        presentation.padding(copy, 9, 9);
            copy.addView(presentation.label(name, "text.label")); copy.addView(presentation.label(line.text(), "text.body"));
            row.addView(copy, new LinearLayout.LayoutParams(0, -2, 1));
            section.addView(row); section.addView(ui.divider());
        }
        if (lastPage > 0) {
            LinearLayout pager = ui.row();
            Button previous = button(ui.t("Previous page"), "", () -> showDialoguePage(-1));
            Button next = button(ui.t("Next page"), "", () -> showDialoguePage(1));
            previous.setEnabled(dialoguePage > 0); next.setEnabled(dialoguePage < lastPage);
            place(pager, previous); place(pager, next); section.addView(pager);
        }
        if (dialoguePage == lastPage && dialogue.next() > 0)
            section.addView(outlineButton(ui.t("meetings.dialogueLoadMore"), "", ui.text, () -> loadDialogue(true)),
                new LinearLayout.LayoutParams(-2, -2));
        updateTimers();
    }
    private String dialogueSpeakerName(int speaker) {
        List<String> names = dialogue.names();
        String name = speaker > 0 && speaker <= names.size() ? names.get(speaker - 1) : "";
        return name.isBlank() ? ui.t("meetings.dialogueSpeaker", "speaker", speaker) : name;
    }
    private boolean canEditDialogueNames() {
        return manage() && dialogue != null && dialogue.status().equals("complete") && dialogue.canEditNames()
                && dialogue.speakerCount() > 0 && dialogue.speakerCount() <= dialogue.maxSpeakers();
    }
    private void showDialoguePage(int direction) {
        dialoguePage += direction; repaintTab(); scroll.scrollTo(0, section.getTop());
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
        if (selected.isEmpty() || startingNotes || !manage() || !detail.optString("status").equals("complete")
                || !notesChat().isEmpty() && retryNotesChat().isEmpty()) return false;
        JSONArray segments = array(detail, "segments");
        for (int i = 0; i < segments.length(); i++) {
            if (!textValue(segments.optJSONObject(i), "text").isBlank()) return true;
        }
        return false;
    }
    private static String agentLabel(String backend) {
        return switch (backend) { case "codex" -> "Codex"; case "claude" -> "Claude Code"; case "deepseek-harness" -> "DeepSeek Harness"; default -> ""; };
    }
    private void transcript() {
        search = presentation.field(ui.t("meetings.search"), false); search.setSingleLine();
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
            addTimestamp(row, at, segment.optLong("end_ms"), staticTimestamps, hasChunks);
            copy.setPadding(ui.dp(8), ui.dp(9), ui.dp(8), ui.dp(9));
        presentation.padding(copy, 9, 9);
            copy.addView(presentation.label(speakerName(id), "text.label"));
            copy.addView(presentation.label(text, "text.body"));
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
            list.addView(presentation.label(ui.t(label), "text.secondary"));
        }
        updateTimers();
    }
    private void showTranscriptPage(LinearLayout list, int direction) {
        transcriptPage += direction; segments(list);
        scroll.scrollTo(0, section.getTop());
    }
    private void addTimestamp(LinearLayout row, long start, long end, boolean live, boolean hasChunks) {
        if (live) {
            TextView stamp = presentation.label(time(start), "text.ui");
            stamp.setPadding(ui.dp(13), 0, ui.dp(13), 0);
        presentation.padding(stamp, 0, 0);
            row.addView(stamp);
        } else {
            Button stamp = button(time(start), "", () -> seekTo(start, playing));
            stamp.setEnabled(hasChunks); stamp.setTag(new long[]{start, end});
            timestamps.add(stamp); row.addView(stamp);
        }
    }
    private void choose(String title, List<String> ids, boolean filtering, Consumer<String> choose) {
        String[] labels = ids.stream().map(id -> id.isEmpty() && filtering ? ui.t("meetings.allSpeakers") : speakerName(id)).toArray(String[]::new);
        showChild(new AlertDialog.Builder(ui.context).setTitle(title).setItems(labels, (dialog, which) -> choose.accept(ids.get(which))));
    }
    private AlertDialog prompt(String title, String value, Consumer<String> done) {
        EditText input = presentation.field("", false); input.setSingleLine(); input.setText(value); input.setSelectAllOnFocus(true);
        AlertDialog dialog = showChild(new AlertDialog.Builder(ui.context).setTitle(title).setView(input).setNegativeButton(ui.t("Cancel"), null)
                .setPositiveButton(ui.t("Save"), (result, which) -> done.accept(input.getText().toString().trim())));
        childPresentation.text(input, "text.input");
        return dialog;
    }
    private static final int MAX_TITLE_BYTES = 512;

    private void editTitle(String title) {
        if (!manage() || inBackground || closed || child != null) return;
        String id = selected;
        NativeDialog dialog = new NativeDialog(this.ui, this.ui.t("meetings.editTitle"), this.ui.t("Close"));
        NativeUi ui = dialog.ui;
        NativeDomainPresentation presentation = dialog.presentation;
        EditText input = presentation.field(ui.t("Title"), false);
        input.setText(title);
        input.setSelectAllOnFocus(true);
        dialog.body.addView(input, new LinearLayout.LayoutParams(-1, -2));
        dialog.body.addView(presentation.gap(12));
        Button cancel = presentation.quiet(ui.t("Cancel"), dialog::dismiss);
        Button save = presentation.button(ui.t("Save"), true, () -> {});
        dialog.actions.addView(cancel);
        dialog.actions.addView(save);
        Runnable validate = () -> {
            String value = input.getText().toString().trim();
            boolean tooLong = value.getBytes(StandardCharsets.UTF_8).length > MAX_TITLE_BYTES;
            save.setEnabled(!value.isEmpty() && !tooLong);
            setTextIfChanged(dialog.error, tooLong ? ui.t("meetings.labelTooLong", "count", MAX_TITLE_BYTES) : "");
            dialog.error.setVisibility(tooLong ? View.VISIBLE : View.GONE);
        };
        input.addTextChangedListener(new TextWatcher() {
            @Override public void beforeTextChanged(CharSequence value, int start, int count, int after) {}
            @Override public void onTextChanged(CharSequence value, int start, int before, int count) { validate.run(); }
            @Override public void afterTextChanged(Editable value) {}
        });
        save.setOnClickListener(view -> {
            if (titleEditor != dialog || !dialog.isShowing() || !id.equals(selected) || !manage() || inBackground || closed) return;
            String value = input.getText().toString().trim();
            if (value.isEmpty() || value.getBytes(StandardCharsets.UTF_8).length > MAX_TITLE_BYTES) return;
            main.removeCallbacks(poll); closeAPI(); loading = false; mutating = true;
            dialog.lock(true);
            input.setEnabled(false); cancel.setEnabled(false); save.setEnabled(false);
            request(id, "edit", NativeMeetingSpool.jsonObject("title", value), result -> {
                dialog.dismiss(); error = ""; load();
            }, failure -> {
                if (accessLost(failure)) { dialog.dismiss(); showError(new java.io.IOException(apiErrorMessage(failure, "meetings.updateFailed"))); load(); return; }
                if (titleEditor != dialog || !dialog.isShowing()) return;
                dialog.lock(false);
                input.setEnabled(true); cancel.setEnabled(true); save.setEnabled(true);
                dialog.error.setText(apiErrorMessage(failure, "meetings.updateFailed"));
                dialog.error.setVisibility(View.VISIBLE);
            });
        });
        input.setImeOptions(android.view.inputmethod.EditorInfo.IME_ACTION_DONE);
        input.setOnEditorActionListener((view, action, event) -> {
            if (action != android.view.inputmethod.EditorInfo.IME_ACTION_DONE || !save.isEnabled()) return false;
            save.performClick(); return true;
        });
        validate.run();
        titleEditor = dialog;
        dialog.getWindow().setSoftInputMode(WindowManager.LayoutParams.SOFT_INPUT_ADJUST_RESIZE
                | WindowManager.LayoutParams.SOFT_INPUT_STATE_ALWAYS_VISIBLE);
        showChild(dialog);
        input.requestFocus();
    }
    private void chooseNotesAgent() { chooseMeetingAgent(false); }
    private void chooseMeetingAgent(boolean forDialogue) {
        if (closed || inBackground || child != null || notesPicker != null
                || !(forDialogue ? canGenerateDialogue() : canGenerateNotes())) return;
        notesPicker = new NotesPicker(ui.t(forDialogue ? dialogueAction() : notesAction()), forDialogue);
        showChild(notesPicker);
        notesPicker.loadAgents();
    }
    private final class NotesPicker extends NativeDialog {
        private final boolean forDialogue;
        private final String id = selected, retryChat = retryNotesChat();
        private final TextView privacy, status;
        private final Button confirm, retry;
        private final SpeakerNamesFields speakerNames;
        private final NativeSelect countPicker;
        private NativeModelSelection choice;
        private JSONObject configValues = new JSONObject(), directory;
        private String source = "", configError = "";
        private boolean configLoading, dynamic;
        private int configGeneration;
        private JSONArray offered = new JSONArray();
        private NativeAgentModelMenu modelMenu;
        private NativeAgentConfigMenu settings;
        private int count;

        NotesPicker(String title, boolean forDialogue) {
            super(NativeMeetingWindow.this.ui, title, NativeMeetingWindow.this.ui.t("Close"));
            this.forDialogue = forDialogue;
            WorkflowChoice saved = forDialogue ? dialogueWorkflowChoice : notesWorkflowChoice;
            if (saved != null && saved.meeting().equals(id)) {
                choice = saved.selection(); configValues = NativeChatState.copy(saved.values()); source = saved.source();
            } else {
                JSONObject previous = forDialogue && dialogue != null ? dialogue.configuration() : notes;
                String backend = textValue(previous, "backend");
                if (!agentLabel(backend).isEmpty()) {
                    choice = new NativeModelSelection(backend, NativeMeetingConfig.DSH.equals(backend) ? "" : textValue(previous, "model"),
                            NativeMeetingConfig.DSH.equals(backend) ? "" : textValue(previous, "reasoning_effort"));
                    JSONObject values = previous.optJSONObject("config_options");
                    if (NativeMeetingConfig.DSH.equals(backend) && values != null) configValues = NativeChatState.copy(values);
                }
            }
            privacy = NativeDomainPresentation.find(ui).label(disclosure(), "text.body");
            privacy.setAccessibilityLiveRegion(View.ACCESSIBILITY_LIVE_REGION_POLITE);
            body.addView(privacy);
            if (forDialogue) {
                int max = dialogue.maxSpeakers();
                count = dialogue.speakerCount() >= 1 && dialogue.speakerCount() <= max ? dialogue.speakerCount() : Math.min(2, max);
                String[] counts = new String[max];
                for (int i = 0; i < max; i++) counts[i] = String.valueOf(i + 1);
                String countLabel = ui.t("meetings.dialogueSpeakerCount");
                body.addView(NativeDomainPresentation.find(ui).gap(12));
                body.addView(NativeDomainPresentation.find(ui).label(countLabel, "text.label"));
                speakerNames = new SpeakerNamesFields(ui, dialogue.names(), false);
                speakerNames.changed = this::updateConfirm;
                countPicker = new NativeSelect(ui, countLabel, Integer.toString(count), counts, counts, false, this::selectCount);
                body.addView(countPicker);
                Button toggleNames = button(ui.t("meetings.dialogueSpeakerNames"), "chevron_down", () -> {});
                toggleNames.setOnClickListener(view -> {
                    boolean expanded = speakerNames.root.getVisibility() != View.VISIBLE;
                    speakerNames.root.setVisibility(expanded ? View.VISIBLE : View.GONE);
                    ui.setButtonIcon(toggleNames, expanded ? "chevron_up" : "chevron_down");
                    toggleNames.setSelected(expanded);
                    updateConfirm();
                });
                body.addView(toggleNames, new LinearLayout.LayoutParams(-2, -2));
                body.addView(speakerNames.root);
                speakerNames.root.setVisibility(View.GONE);
                speakerNames.showCount(count);
            } else { speakerNames = null; countPicker = null; }
            status = NativeDomainPresentation.find(ui).label("", "text.secondary");
            status.setPadding(0, ui.dp(12), 0, 0);
        presentation.padding(status, 12, 0);
            status.setAccessibilityLiveRegion(View.ACCESSIBILITY_LIVE_REGION_POLITE);
            body.addView(status);
            retry = NativeDomainPresentation.find(ui).button(ui.t("Retry"), false, this::loadAgents);
            body.addView(retry, new LinearLayout.LayoutParams(-2, -2));
            confirm = NativeDomainPresentation.find(ui).button(title, true, this::submit);
            actions.addView(NativeDomainPresentation.find(ui).quiet(ui.t("Cancel"), this::dismiss));
            actions.addView(confirm);
        }

        @Override public void onWindowFocusChanged(boolean focused) {
            super.onWindowFocusChanged(focused);
            if (focused && active() && modelMenu != null && !configLoading) loadAgents();
        }
        private boolean eligible() {
            return forDialogue ? canGenerateDialogue() && isDialogueTab() && count <= dialogue.maxSpeakers()
                    : canGenerateNotes() && retryNotesChat().equals(retryChat);
        }
        private boolean active() {
            return notesPicker == this && isShowing() && !closed && !inBackground && selected.equals(id) && eligible();
        }
        private String disclosure() {
            if (choice == null) return ui.t(forDialogue ? "meetings.dialogueConfirm" : "meetings.notesConfirm");
            return ui.t(forDialogue ? "meetings.dialogueSendTo" : "meetings.notesSendTo", "agent", agentLabel(choice.backend));
        }
        private void selectCount(String value) {
            if (!active()) return;
            count = Integer.parseInt(value);
            countPicker.bind(value);
            speakerNames.showCount(count);
            updateConfirm();
        }
        private void updateConfirm() {
            String firstError = speakerNames == null ? "" : speakerNames.validate();
            boolean configured = !configLoading && configError.isEmpty() && NativeMeetingConfig.matches(directory, configValues, source)
                    && Boolean.TRUE.equals(directory.opt("ready"));
            boolean offeredChoice = choice != null && selectedAgent() != null && !configLoading && configError.isEmpty();
            confirm.setEnabled(offeredChoice && firstError.isEmpty() && (NativeMeetingConfig.DSH.equals(choice.backend) && dynamic ? configured : configValues.length() == 0));
            if (choice != null && !configLoading && (selectedAgent() == null || NativeMeetingConfig.DSH.equals(choice.backend)
                    && (dynamic ? !configured : configValues.length() > 0)))
                showStatus(configError.isEmpty() ? ui.t("Configuration not discovered yet") : configError, true);
            if (speakerNames != null) {
                // The inline error is hidden while the optional section is collapsed.
                boolean showError = !firstError.isEmpty() && speakerNames.root.getVisibility() != View.VISIBLE;
                error.setText(showError ? firstError : "");
                error.setVisibility(showError ? View.VISIBLE : View.GONE);
            }
        }
        private JSONObject selectedAgent() {
            if (choice == null) return null;
            for (int i = 0; i < offered.length(); i++) {
                JSONObject agent = offered.optJSONObject(i);
                if (agent != null && choice.backend.equals(agent.optString("backend"))) return agent;
            }
            return null;
        }
        private void rememberChoice() {
            if (choice == null) return;
            WorkflowChoice saved = new WorkflowChoice(id, choice, NativeChatState.copy(configValues), source);
            if (forDialogue) dialogueWorkflowChoice = saved; else notesWorkflowChoice = saved;
        }
        private void bindSettings() {
            if (settings == null || modelMenu == null) return;
            settings.bind(null, directory, configValues, configLoading, configError, dynamic && active());
            modelMenu.bindAgentConfigPreview(NativeMeetingConfig.DSH, settings);
            modelMenu.bindAgentConfig(choice != null && NativeMeetingConfig.DSH.equals(choice.backend) ? settings : null);
            modelMenu.refreshAgentConfig();
        }
        private void createMenu() {
            if (modelMenu != null) body.removeView(modelMenu);
            modelMenu = NativeAgentModelMenu.forExplicitSelection(ui, offered, selection -> {
                if (!active()) return;
                choice = selection;
                configValues = new JSONObject(); source = "";
                privacy.setText(disclosure()); rememberChoice();
                bindSettings();
                if (NativeMeetingConfig.DSH.equals(selection.backend) && dynamic) loadAgents(); else updateConfirm();
            });
            if (choice != null) modelMenu.bind(choice);
            settings = new NativeAgentConfigMenu(ui, NativePopover.model(ui), NativeMeetingConfig.DSH,
                    NativeAgentConfig.Partition.MODEL, null, false, new NativeAgentConfigMenu.Actions() {
                public void change(JSONObject values, Consumer<Exception> done) {
                    if (!active() || configLoading || !configError.isEmpty() || directory == null
                            || !"candidate".equals(directory.optString("source"))
                            || !NativeAgentConfig.invalidChoices(null, directory, values).isEmpty()) {
                        done.accept(new java.io.IOException("Invalid meeting configuration")); return;
                    }
                    JSONObject next = source.isEmpty() || source.equals(directory.optString("scope"))
                            ? NativeChatState.copy(configValues) : new JSONObject();
                    for (java.util.Iterator<String> keys = values.keys(); keys.hasNext();) {
                        String key = keys.next();
                        try { next.put(key, values.opt(key)); } catch (org.json.JSONException invalid) { done.accept(invalid); return; }
                    }
                    choice = new NativeModelSelection(NativeMeetingConfig.DSH, "", "");
                    configValues = next; source = directory.optString("scope");
                    privacy.setText(disclosure()); rememberChoice(); modelMenu.bind(choice);
                    done.accept(null); loadAgents();
                }
                public void resetDraft(String id, Consumer<Exception> done) {
                    if (!active()) { done.accept(new java.io.IOException("Meeting configuration changed")); return; }
                    configValues = NativeChatState.copy(configValues); configValues.remove(id);
                    choice = new NativeModelSelection(NativeMeetingConfig.DSH, "", "");
                    if (configValues.length() == 0) source = "";
                    rememberChoice(); modelMenu.bind(choice); done.accept(null); loadAgents();
                }
                public void retry() { loadAgents(); }
            }, ex -> showStatus(ex.getMessage(), true));
            body.addView(modelMenu);
            bindSettings();
        }
        private void loadAgents() {
            if (!active()) return;
            confirm.setEnabled(false); configLoading = true; configError = "";
            privacy.setText(disclosure()); showStatus(ui.t("Loading…"), false); bindSettings();
            main.removeCallbacks(poll); closeAPI(); loading = false;
            final int generation = ++configGeneration;
            final String dependencies = configValues.toString();
            JSONObject query = forDialogue ? NativeMeetingSpool.jsonObject("workflow", "dialogue") : null;
            if (configValues.length() > 0) {
                if (query == null) query = new JSONObject();
                NativeMeetingConfig.addRequest(query, configValues);
            }
            request(id, "notes-agents", query, result -> {
                if (!active() || generation != configGeneration || !dependencies.equals(configValues.toString())) return;
                configLoading = false;
                JSONArray agents = result.optJSONArray("agents");
                offered = agents == null ? new JSONArray() : eligibleNotesAgents(agents, forDialogue);
                JSONObject dsh = null;
                for (int i = 0; i < offered.length(); i++) {
                    JSONObject agent = offered.optJSONObject(i);
                    if (NativeMeetingConfig.DSH.equals(agent.optString("backend"))) dsh = agent;
                }
                dynamic = NativeMeetingConfig.dynamic(dsh, forDialogue);
                directory = dynamic ? NativeMeetingConfig.catalog(dsh, forDialogue) : null;
                if (source.isEmpty() && configValues.length() > 0 && NativeMeetingConfig.matches(directory, configValues, "")) {
                    source = directory.optString("scope"); rememberChoice();
                }
                if (offered.length() == 0) {
                    configError = ui.t(agents == null ? "meetings.loadNotesAgentsFailed" : forDialogue ? "No agents available." : "meetings.noNotesAgents");
                    showStatus(configError, true); bindSettings(); return;
                }
                status.setVisibility(View.GONE); retry.setVisibility(View.GONE);
                createMenu(); updateConfirm();
            }, ex -> {
                if (!active() || generation != configGeneration) return;
                configLoading = false; configError = apiErrorMessage(ex, "meetings.loadNotesAgentsFailed");
                showStatus(configError, true); bindSettings(); updateConfirm();
                if (accessLost(ex)) load();
            });
        }
        private void showStatus(String message, boolean retryable) {
            status.setText(message);
            status.setVisibility(View.VISIBLE);
            retry.setVisibility(retryable ? View.VISIBLE : View.GONE);
            retry.setEnabled(retryable);
        }
        private void submit() {
            updateConfirm();
            if (!active() || choice == null || !confirm.isEnabled() || forDialogue && !speakerNames.validate().isEmpty()) return;
            rememberChoice();
            JSONObject values = NativeChatState.copy(configValues);
            dismiss();
            if (forDialogue) generateDialogue(id, choice, count, speakerNames.values(), values);
            else generateNotes(id, choice, retryChat, values);
        }
    }
    private static JSONArray eligibleNotesAgents(JSONArray agents, boolean forDialogue) {
        JSONArray offered = new JSONArray();
        Set<String> seen = new HashSet<>();
        for (int i = 0; i < agents.length(); i++) {
            JSONObject agent = agents.optJSONObject(i);
            String backend = textValue(agent, "backend");
            if (agentLabel(backend).isEmpty() || !agent.optBoolean("enabled") || !agent.optBoolean("installed")) continue;
            JSONObject catalog = agent.optJSONObject("catalog");
            // 旧服务端仅返回后端名称，不能将其当作确认可用的 CLI 默认模型。
            if (catalog == null) continue;
            JSONArray models = catalog.optJSONArray("models");
            if ("deepseek-harness".equals(backend)) {
                JSONObject workflows = agent.optJSONObject("workflows");
                boolean dynamic = NativeMeetingConfig.dynamic(agent, forDialogue) && NativeMeetingConfig.catalog(agent, forDialogue) != null;
                boolean readyDefault = workflows != null && "default".equals(workflows.optString("configuration"))
                        && Boolean.TRUE.equals(workflows.opt(forDialogue ? "dialogue" : "notes"))
                        && (forDialogue || Boolean.TRUE.equals(workflows.opt("sections")));
                if ((!dynamic && !readyDefault) || models == null || models.length() != 0) continue;
            }
            if (models == null && !catalog.isNull("models")) continue;
            if (models != null && models.length() > 0) {
                boolean hasModel = false;
                for (int j = 0; j < models.length(); j++) {
                    if (!textValue(models.optJSONObject(j), "model").isBlank()) { hasModel = true; break; }
                }
                if (!hasModel) continue;
            }
            if (seen.add(backend)) offered.put(agent);
        }
        return offered;
    }
    private final class SpeakerNamesFields {
        final LinearLayout root;
        private record Field(LinearLayout row, EditText input, TextView error) {}
        private final LinearLayout rows;
        private final List<Field> fields = new ArrayList<>();
        private final List<String> initial;
        private Runnable changed = () -> {};
        private int count;

        private final NativeUi ui;
        private final NativeDomainPresentation presentation;
        SpeakerNamesFields(NativeUi owner, List<String> initial, boolean showHeading) {
            ui = owner; presentation = NativeDomainPresentation.find(ui);
            root = ui.column(); rows = ui.column();
            this.initial = initial;
            root.addView(presentation.gap(10));
            if (showHeading) root.addView(presentation.label(ui.t("meetings.dialogueSpeakerNames"), "text.label"));
            root.addView(presentation.label(ui.t("meetings.dialogueSpeakerNameHint"), "text.secondary"));
            root.addView(rows);
        }
        void showCount(int count) {
            this.count = count;
            for (int i = fields.size(); i < count; i++) {
                String label = ui.t("meetings.dialogueSpeaker", "speaker", i + 1);
                TextView heading = presentation.label(label, "text.ui");
                EditText input = presentation.field("", false);
                input.setId(View.generateViewId());
                heading.setLabelFor(input.getId());
                if (i < initial.size()) input.setText(initial.get(i));
                input.addTextChangedListener(new TextWatcher() {
                    @Override public void beforeTextChanged(CharSequence value, int start, int count, int after) {}
                    @Override public void onTextChanged(CharSequence value, int start, int before, int count) { changed.run(); }
                    @Override public void afterTextChanged(Editable value) {}
                });
                TextView error = presentation.error("");
                error.setVisibility(View.GONE);
                error.setAccessibilityLiveRegion(View.ACCESSIBILITY_LIVE_REGION_POLITE);
                LinearLayout row = ui.column();
                row.addView(presentation.gap(6)); row.addView(heading); row.addView(input); row.addView(error);
                rows.addView(row);
                fields.add(new Field(row, input, error));
            }
            // Keep each input (and its draft) if the count temporarily drops.
            for (int i = 0; i < fields.size(); i++) fields.get(i).row().setVisibility(i < count ? View.VISIBLE : View.GONE);
        }
        private String nameAt(int index) {
            return NAME_WHITESPACE.matcher(fields.get(index).input().getText()).replaceAll("");
        }
        List<String> values() {
            List<String> names = new ArrayList<>(count);
            for (int i = 0; i < count; i++) names.add(nameAt(i));
            return List.copyOf(names);
        }
        String validate() {
            String first = "";
            for (int i = 0; i < count; i++) {
                String name = nameAt(i), error = "";
                if (name.codePointCount(0, name.length()) > MAX_SPEAKER_NAME_CHARACTERS) {
                    error = ui.t("meetings.dialogueSpeakerNameTooLong", "count", MAX_SPEAKER_NAME_CHARACTERS);
                } else if (name.codePoints().anyMatch(Character::isISOControl)) {
                    error = ui.t("meetings.dialogueSpeakerNameControl");
                }
                Field field = fields.get(i);
                if (!error.contentEquals(field.error().getText())) {
                    field.error().setText(error);
                    field.error().setVisibility(error.isEmpty() ? View.GONE : View.VISIBLE);
                }
                if (first.isEmpty() && !error.isEmpty()) {
                    first = ui.t("meetings.dialogueSpeaker", "speaker", i + 1) + " — " + error;
                }
            }
            return first;
        }
        void enable(boolean enabled) { for (Field field : fields) field.input().setEnabled(enabled); }
    }
    private void editDialogueNames() {
        if (closed || inBackground || child != null || dialogueNamesEditor != null || !canEditDialogueNames()) return;
        String id = selected;
        NativeDialog dialog = new NativeDialog(this.ui, this.ui.t("meetings.dialogueEditSpeakerNames"), this.ui.t("Close"));
        NativeUi ui = dialog.ui;
        NativeDomainPresentation presentation = dialog.presentation;
        Button cancel = presentation.quiet(ui.t("Cancel"), dialog::dismiss);
        Button save = presentation.button(ui.t("Save"), true, () -> {});
        dialog.actions.addView(cancel); dialog.actions.addView(save);
        var fields = new SpeakerNamesFields(dialog.ui, dialogue.names(), true);
        fields.showCount(dialogue.speakerCount());
        dialog.body.addView(fields.root);
        Runnable validate = () -> save.setEnabled(fields.validate().isEmpty());
        fields.changed = validate;
        save.setOnClickListener(view -> {
            if (dialogueNamesEditor != dialog || !dialog.isShowing() || !id.equals(selected)
                    || closed || inBackground || !canEditDialogueNames() || !fields.validate().isEmpty()) return;
            JSONObject body = NativeMeetingSpool.jsonObject("speaker_names", new JSONArray(fields.values()));
            main.removeCallbacks(poll); closeAPI(); loading = false; mutating = true;
            dialog.lock(true); save.setEnabled(false); cancel.setEnabled(false); fields.enable(false);
            requestValue(id, "edit-dialogue-speakers", (List<String> names) -> {
                dialogue = dialogue.withNames(names);
                dialog.dismiss();
                if (isDialogueTab()) repaintTab();
                loadDialogue(false);
            }, failure -> {
                if (accessLost(failure) || inBackground) { dialog.dismiss(); loadDialogue(false); return; }
                dialog.lock(false); cancel.setEnabled(true); fields.enable(true); validate.run();
                dialog.error.setText(apiErrorMessage(failure, "meetings.updateFailed")); dialog.error.setVisibility(View.VISIBLE);
            }, (wire, publish, clear) -> NativeMeetingNetwork.dialogueNames(wire.request(id, "edit-dialogue-speakers", body)));
        });
        dialogueNamesEditor = dialog;
        validate.run();
        showChild(dialog);
    }
    private void generateDialogue(String id, NativeModelSelection selection, int count, List<String> names, JSONObject configOptions) {
        main.removeCallbacks(poll); closeAPI(); loading = false; mutating = startingDialogue = true;
        dialogueSubmitError = ""; repaintTab();
        boolean anyNamed = names.stream().anyMatch(name -> !name.isEmpty());
        JSONObject body = NativeMeetingSpool.jsonObject("speaker_count", count, "backend", selection.backend,
                "model", selection.model, "reasoning_effort", selection.effort,
                "speaker_names", anyNamed ? new JSONArray(names) : new JSONArray());
        if (NativeMeetingConfig.DSH.equals(selection.backend)) NativeMeetingConfig.addRequest(body, configOptions);
        request(id, "generate-dialogue", body, result -> {
            startingDialogue = false;
            dialogue = dialogue.queued(count, names);
            dialogueReview = null; dialogueReviewError = "";
            if (isDialogueTab()) repaintTab();
            loadDialogue(false);
        }, failure -> {
            startingDialogue = false;
            if (accessLost(failure)) clearDialogue();
            dialogueSubmitError = apiErrorMessage(failure, "meetings.dialogueFailed");
            if (isDialogueTab()) repaintTab();
            loadDialogue(false);
        });
    }
    private void generateNotes(String id, NativeModelSelection selection, String retryChat, JSONObject configOptions) {
        main.removeCallbacks(poll); closeAPI(); loading = false; mutating = startingNotes = true;
        notesError = notesSubmitError = ""; repaintTab();
        JSONObject body = NativeMeetingSpool.jsonObject("backend", selection.backend, "model", selection.model,
                "reasoning_effort", selection.effort);
        if (!retryChat.isEmpty()) body = NativeMeetingSpool.jsonObject("backend", selection.backend, "model", selection.model,
                "reasoning_effort", selection.effort, "retry_chat_id", retryChat);
        if (NativeMeetingConfig.DSH.equals(selection.backend)) NativeMeetingConfig.addRequest(body, configOptions);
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
        presentation.padding(fields, 0, 0);
        EditText title = presentation.field(ui.t("Title"), false); title.setHint(ui.t("Title")); title.setSingleLine(); title.setText(suggestion.title()); fields.addView(title);
        EditText description = presentation.field(ui.t("Description"), false); description.setHint(ui.t("Description"));
        description.setText(suggestion.description()); description.setMaxLines(8); fields.addView(description);
        editingDraft = suggestion;
        draftEditor = showChild(new AlertDialog.Builder(ui.context).setTitle(ui.t("meetings.reviewDraft")).setView(fields).setNegativeButton(ui.t("Cancel"), null)
                .setPositiveButton(ui.t("meetings.saveDraft"), (dialog, which) -> {
                    String label = title.getText().toString().trim();
                    if (draftEditor != dialog || label.isEmpty() || !canSaveDraft(suggestion)) return;
                    draftEditor = null; editingDraft = null;
                    saveDraft(suggestion, label, description.getText().toString().trim());
                }));
        childPresentation.text(title, "text.input"); childPresentation.text(description, "text.input");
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
        showChild(dialog);
        return dialog;
    }
    private void showChild(Dialog dialog) {
        child = dialog;
        NativeDomainPresentation[] owned = new NativeDomainPresentation[1];
        dialog.setOnDismissListener(view -> {
            if (owned[0] != null) owned[0].close();
            if (childPresentation == owned[0]) childPresentation = null;
            if (child == dialog) child = null;
            if (titleEditor == dialog) titleEditor = null;
            if (dialogueNamesEditor == dialog) dialogueNamesEditor = null;
            if (recordingPrompt == dialog) recordingPrompt = null;
            if (draftEditor == dialog) { draftEditor = null; editingDraft = null; }
            if (notesPicker == dialog) {
                notesPicker = null;
                if (notesEligibilityWire != null) { closeAPI(); loading = false; schedulePoll(); }
            }
        });
        dialog.show();
        owned[0] = dialog instanceof NativeDialog ? ((NativeDialog) dialog).presentation : NativeDomainPresentation.alert(ui, (AlertDialog) dialog);
        childPresentation = owned[0];
    }
    private void renderPlayer() {
        LinearLayout row = ui.row();
        playButton = button(playing ? ui.t("meetings.pausePlayback") : ui.t("meetings.play"), playing ? "voice_pause" : "voice_play", this::togglePlay);
        row.addView(playButton);
        playbackTime = presentation.label("", "text.meta"); row.addView(playbackTime); body.addView(row);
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
        if (detailState != null && detailState.moreChunks()) body.addView(presentation.label(ui.t("Loading…"), "text.meta"));
        else if (missingAudio()) body.addView(presentation.label(ui.t("meetings.missingAudio"), "text.meta"));
        unavailableAudioNotice = presentation.label(ui.t("meetings.unavailableAudio"), "text.meta");
        unavailableAudioNotice.setAccessibilityLiveRegion(View.ACCESSIBILITY_LIVE_REGION_POLITE);
        unavailableAudioNotice.setVisibility(unavailableAudio ? View.VISIBLE : View.GONE);
        body.addView(unavailableAudioNotice);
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
        long at = Math.max(0, Math.min(position, playbackDuration()));
        loadChunk(chunkAt(at, shouldPlay), at, shouldPlay);
    }
    private JSONObject followingChunk(long seq) {
        JSONArray chunks = array(detail, "chunks");
        // Detail chunks are ordered by sequence, including paginated updates.
        for (int i = 0; i < chunks.length(); i++) {
            JSONObject candidate = chunks.optJSONObject(i);
            if (candidate != null && candidate.optLong("seq") > seq) return candidate;
        }
        return null;
    }
    private enum AudioDownload { READY, GONE, ERROR }
    private static AudioDownload downloadAudio(NativeMeetingApi wire, String id, long seq, File target) {
        try (wire) {
            wire.verify();
            try { wire.audio(id, seq, target); }
            catch (NativeMeetingNetwork.Failure ex) {
                // 410 means permanently unavailable only on the audio endpoint.
                return ex.status == 410 ? AudioDownload.GONE : AudioDownload.ERROR;
            }
            return AudioDownload.READY;
        } catch (Exception ex) { return AudioDownload.ERROR; }
    }
    private void loadChunk(JSONObject chunk, long at, boolean shouldPlay) {
        if (hasRecordingControls(currentTake())) return;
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
            AudioDownload result = downloadAudio(wire, id, seq, target);
            main.post(() -> {
                if (closed || audioEpoch != epoch || !currentLogin(auth)) { target.delete(); return; }
                playbackWire = null;
                if (result == AudioDownload.ERROR) { audioError(); return; }
                if (result == AudioDownload.GONE) {
                    unavailableAudio = true;
                    if (unavailableAudioNotice != null) unavailableAudioNotice.setVisibility(View.VISIBLE);
                    if (error.equals(ui.t("meetings.audioError"))) { error = ""; refreshChrome(); }
                    if (playing) {
                        JSONObject next = followingChunk(seq);
                        loadChunk(next, end, next != null);
                    } else closeAudio();
                    return;
                }
                try {
                    MediaPlayer media = new MediaPlayer(); player = media;
                    media.setDataSource(target.getAbsolutePath());
                    media.setOnErrorListener((m, what, extra) -> { if (m == player) audioError(); return true; });
                    media.setOnSeekCompleteListener(m -> { if (m == player) audioSeeking = false; });
                    media.setOnPreparedListener(m -> {
                        if (m != player || closed || !currentLogin(auth)) return;
                        audioLoading = false; playOffset = start; playEnd = end; playPosition = pendingPlayPosition;
                        error = ""; refreshChrome();
                        if (playPosition != start) seekPrepared(m, playPosition);
                        if (playing) m.start();
                        updateTimers();
                    });
                    media.setOnCompletionListener(m -> {
                        if (m != player || !playing || !currentLogin(auth)) return;
                        JSONObject next = followingChunk(seq);
                        loadChunk(next, end, next != null);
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
        if (activeArchiveEntry != null) {
            NativeMeetingCapture.Snapshot active = local();
            if (active != null) activeArchiveEntry.update(active.duration(), ui.t(active.mode().statusLabel()));
        }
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
        if (playbackTime != null) playbackTime.setText(NativeLocalPresentation.compose(ui, time(playPosition), " / ", time(playbackDuration())));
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
    private Button button(String label, String icon, Runnable click) { Button b = presentation.quiet(label, click); if (!icon.isEmpty()) ui.setButtonIcon(b, icon, 15, false); return b; }
    private void place(LinearLayout row, Button b) { row.addView(b, new LinearLayout.LayoutParams(0, -2, 1)); }
    private void gap(int dp) { body.addView(presentation.gap(dp)); }
}
