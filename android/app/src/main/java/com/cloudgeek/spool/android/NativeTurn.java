package com.cloudgeek.spool.android;

import android.text.SpannableStringBuilder;
import android.text.Spanned;
import android.text.style.ForegroundColorSpan;
import android.widget.LinearLayout;
import org.json.JSONArray;
import org.json.JSONObject;
import java.util.ArrayList;
import java.util.List;
import java.util.function.Consumer;

/** Native TurnResponse follows Web turnPresentation and preserves live activity disclosure state. */
// 该控件的有效初始化依赖 NativeUi，专供代码构造，不用于 XML 或布局编辑器反射构造。
@android.annotation.SuppressLint("ViewConstructor")
final class NativeTurn extends LinearLayout {
    NativeActivityList activity;
    private boolean running, answered;
    private final Runnable tick;
    private final NativeUi ui;
    private NativeActivityList.State state;
    private NativeActivityList.State taskState = new NativeActivityList.State();
    private final Consumer<String> open;
    private NativeTranscriptImages images;
    private final boolean renderAnswer;
    private final NativeKeyedViews children;
    private JSONObject current;
    private JSONArray configOptions;
    private Object bound;
    private NativeTurnPresentation presentation;
    private NativeIUIContext intelligentUI;
    private Runnable activityRowsChanged;
    private Runnable forkAction;
    private boolean forkDisabled;
    private String forkLabel = "Fork from here";

    NativeTurn(NativeUi ui, JSONArray parts, int start, int end, JSONObject turn,
            boolean chinese, Consumer<String> open) {
        this(ui, parts, start, end, turn, chinese, new NativeActivityList.State(), open);
    }

    NativeTurn(NativeUi ui, JSONArray parts, int start, int end, JSONObject turn,
            boolean chinese, NativeActivityList.State state, Consumer<String> open) {
        this(ui, parts, start, end, turn, chinese, state, open, null);
    }

    NativeTurn(NativeUi ui, JSONArray parts, int start, int end, JSONObject turn,
            boolean chinese, NativeActivityList.State state, Consumer<String> open, NativeTranscriptImages images) {
        this(ui, parts, start, end, turn, chinese, state, open, images, true);
    }

    NativeTurn(NativeUi ui, JSONArray parts, int start, int end, JSONObject turn,
            boolean chinese, NativeActivityList.State state, Consumer<String> open, NativeTranscriptImages images, boolean renderAnswer) {
        this(ui, NativeTurnPresentation.response(parts, start, end, turn), state, open, images, renderAnswer, null);
    }

    NativeTurn(NativeUi ui, NativeTurnPresentation presentation, NativeActivityList.State state,
            Consumer<String> open, NativeTranscriptImages images, boolean renderAnswer, Runnable activityRowsChanged) {
        super(ui.context);
        this.ui = ui; this.state = state; this.open = open; this.images = images;
        this.renderAnswer = renderAnswer; this.activityRowsChanged = activityRowsChanged;
        setOrientation(VERTICAL);
        children = new NativeKeyedViews(this);
        tick = () -> activity.setSummary(summary(ui, current, configOptions, answered, System.currentTimeMillis()));
        bind(presentation);
        NativeLocalPresentation.onLocaleChange(ui, this, () -> {
            if (activity != null && current != null)
                activity.setSummary(summary(ui, current, configOptions, answered, System.currentTimeMillis()));
        });
    }

    void configOptions(JSONArray value) {
        if (NativeChatState.equivalent(configOptions, value)) return;
        configOptions = value;
        if (activity != null && current != null)
            activity.setSummary(summary(ui, current, configOptions, answered, System.currentTimeMillis()));
    }

    void bind(JSONArray parts, int start, int end, JSONObject turn) {
        JSONArray actions = turn.optJSONArray("actions");
        boolean nextRunning = turn.optString("status").equals("running");
        if (!renderAnswer && !nextRunning && !state.open) {
            // A Markwon answer has its own block adapter. This folded row only displays
            // turn metadata; keep the latest deferred parts without cloning tool JSON.
            bound = null;
        } else {
            JSONArray inputs = new JSONArray(), content = new JSONArray();
            for (int i = start; i < end; i++) {
                JSONObject part = parts.optJSONObject(i);
                if (part != null) content.put(part);
            }
            inputs.put(content);
            for (String field : new String[] {"status", "compacting", "backend", "model", "reasoning_effort", "started_at", "finished_at", "actions"}) inputs.put(turn.opt(field));
            if (actions != null && ui.people != null) for (int i = 0; i < actions.length(); i++) {
                JSONObject action = actions.optJSONObject(i);
                if (action != null) inputs.put(ui.people.apply(action.optString("user_id")));
            }
            if (NativeChatState.equivalent(bound, inputs)) return;
            bound = NativeChatState.snapshot(inputs);
        }
        bind(NativeTurnPresentation.response(parts, start, end, turn));
    }

    void intelligentUI(NativeIUIContext context) {
        if (!(context == null ? intelligentUI == null : context.sameScope(intelligentUI) && context.streaming == intelligentUI.streaming && context.allowEOFClose == intelligentUI.allowEOFClose)) presentation = null;
        intelligentUI = context;
    }

    void bind(NativeTurnPresentation value) {
        if (presentation == value) return;
        presentation = value; current = value.turn; running = value.running; answered = value.answered;
        CharSequence summary = summary(ui, current, configOptions, answered, System.currentTimeMillis());
        children.begin();
        NativeActivityList previous = activity;
        boolean processLive = running && !value.hasFinalAnswer;
        activity = (NativeActivityList) children.use("activity", "activity",
                () -> new NativeActivityList(ui, value.process, current.optString("backend"), summary,
                        processLive, state, open, images, activityRowsChanged));
        if (activity == previous) activity.bindParts(value.process, current.optString("backend"), summary, processLive);
        if (renderAnswer && !value.tasks.isEmpty()) {
            NativeActivityList tasks = (NativeActivityList) children.use("tasks", taskState,
                    () -> new NativeActivityList(ui, value.tasks, current.optString("backend"), null, true, taskState, open, images));
            tasks.bindParts(value.tasks, current.optString("backend"), null, true);
        }
        if (!value.answer.isEmpty() && renderAnswer) {
            NativeMessage message = (NativeMessage) children.use("answer", "answer",
                    () -> new NativeMessage(ui, value.answer, false, null, current.optLong("finished_at"), ui.chinese, open));
            message.bindIntelligentUI(value.answer, intelligentUI); message.bindActions(value.actions, state.actions);
            message.footer.bindTimestamp(current.optLong("finished_at"));
            message.footer.fork(running ? null : forkAction, forkDisabled);
            message.footer.forkLabel(forkLabel);
        } else if (value.answer.isEmpty() && value.actions.length() > 0 && activityRowsChanged == null) {
            NativeTurnActions audit = (NativeTurnActions) children.use("actions", "actions", () -> new NativeTurnActions(ui));
            audit.bind(value.actions, state.actions);
        }
        children.end();
        watchClock();
    }

    static String answer(JSONArray parts, int start, int end, JSONObject turn) {
        return NativeTurnPresentation.response(parts, start, end, turn).answer;
    }

    void userInput(NativeActivityList.UserInput input) { activity.userInput(input); }

    void fork(Runnable action, boolean disabled) {
        forkAction = action; forkDisabled = disabled;
        for (int i = 0; i < getChildCount(); i++) if (getChildAt(i) instanceof NativeMessage)
            ((NativeMessage) getChildAt(i)).footer.fork(running ? null : action, disabled);
    }

    void forkLabel(String label) {
        forkLabel = label;
        for (int i = 0; i < getChildCount(); i++) if (getChildAt(i) instanceof NativeMessage)
            ((NativeMessage) getChildAt(i)).footer.forkLabel(label);
    }

    void activityRowsChanged(Runnable changed) {
        activityRowsChanged = changed; activity.rowsChanged(changed);
    }

    void rebindForTurn(NativeActivityList.State next, NativeTranscriptImages nextImages) {
        if (state == next) return;
        NativeDurationClock.watch(tick, false); running = answered = false; current = null; bound = null; presentation = null;
        taskState = new NativeActivityList.State();
        state = next; images = nextImages; activity.rebindForTurn(next, nextImages);
    }

    private void watchClock() {
        boolean active = running && !current.optBoolean("compacting") &&
                isAttachedToWindow() && getWindowVisibility() == VISIBLE;
        if (active) tick.run();
        NativeDurationClock.watch(tick, active);
    }

    @Override protected void onAttachedToWindow() {
        super.onAttachedToWindow();
        watchClock();
    }

    @Override protected void onDetachedFromWindow() {
        NativeDurationClock.watch(tick, false);
        super.onDetachedFromWindow();
    }

    @Override protected void onWindowVisibilityChanged(int visibility) {
        super.onWindowVisibilityChanged(visibility);
        if (tick != null) watchClock();
    }

    static CharSequence summary(NativeUi ui, JSONObject turn, boolean answered, long now) {
        return summary(ui, turn, null, answered, now);
    }

    private static String configChoiceName(String backend, JSONArray options, String category, String value) {
        if (backend.isEmpty() || value.isEmpty() || options == null || !NativeAgentPresentation.supportsAgentConfig(backend)) return "";
        for (int i = 0; i < options.length(); i++) {
            JSONObject option = options.optJSONObject(i);
            if (option == null || !category.equals(NativeAgentConfig.category(backend, option))
                    || !"select".equals(option.optString("type"))) continue;
            JSONArray choices = NativeAgentConfig.selectChoices(option);
            for (int j = 0; j < choices.length(); j++) {
                JSONObject choice = choices.optJSONObject(j);
                if (choice != null && value.equals(choice.optString("value"))) {
                    String name = choice.optString("name");
                    if (!name.isEmpty()) return name;
                }
            }
        }
        return "";
    }

    static CharSequence summary(NativeUi ui, JSONObject turn, JSONArray configOptions, boolean answered, long now) {
        boolean running = turn.optString("status").equals("running");
        String label;
        if (running && turn.optBoolean("compacting")) label = ui.t("Compacting context…");
        else if (!running && turn.optString("status").equals("stopped")) label = ui.t("Stopped");
        else if (!running && (turn.optLong("started_at") == 0 || turn.optLong("finished_at") == 0)) label = ui.t("Completed");
        else {
            long end = running ? now : turn.optLong("finished_at");
            long seconds = Math.max(0, Math.round((end - turn.optLong("started_at")) / 1000d));
            // 阶段性答复不代表回合结束，工作文案与九格指示都跟随回合状态。
            boolean working = running;
            label = seconds < 60 ? working ? ui.t("Working for {seconds}s", "seconds", seconds)
                    : ui.t("Worked for {seconds}s", "seconds", seconds)
                    : working ? ui.t("Working for {minutes}m {seconds}s", "minutes", seconds / 60, "seconds", seconds % 60)
                    : ui.t("Worked for {minutes}m {seconds}s", "minutes", seconds / 60, "seconds", seconds % 60);
        }
        List<String> metadata = new ArrayList<>();
        String backend = turn.optString("backend");
        if (!backend.isEmpty()) metadata.add(NativeAgentPresentation.name(backend));
        String model = turn.optString("model");
        if (!model.isEmpty()) {
            String named = configChoiceName(backend, configOptions, "model", model);
            metadata.add(named.isEmpty() ? model : named);
        }
        String effort = turn.optString("reasoning_effort");
        if (!effort.isEmpty()) {
            String translated = NativeAgentModelMenu.effortLabel(ui, effort);
            if (translated.equals(effort)) {
                String named = configChoiceName(backend, configOptions, "thought_level", effort);
                if (!named.isEmpty()) translated = named;
            }
            metadata.add(translated);
        }
        SpannableStringBuilder text = new SpannableStringBuilder(label);
        if (!metadata.isEmpty()) {
            int start = text.length();
            text.append(" \u00b7 ").append(String.join(" \u00b7 ", metadata));
            text.setSpan(new ForegroundColorSpan(ui.chatColor("muted", ui.muted)) {
                @Override public void updateDrawState(android.text.TextPaint paint) {
                    NativeDomainPresentation owner = NativeDomainPresentation.find(ui);
                    paint.setColor(owner == null ? ui.chatColor("muted", ui.muted)
                            : NativeDomainPresentation.color(owner.snapshot(), "muted"));
                }
            }, start, text.length(), Spanned.SPAN_EXCLUSIVE_EXCLUSIVE);
        }
        return text;
    }
}
