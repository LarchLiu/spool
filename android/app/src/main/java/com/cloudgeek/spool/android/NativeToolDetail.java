package com.cloudgeek.spool.android;

import android.view.View;
import android.widget.LinearLayout;
import android.widget.TextView;
import java.util.ArrayList;
import java.util.List;
import java.util.function.Consumer;

/** Rebind ActivityDetail sections without replacing an unchanged input or result document. */
// 该控件的有效初始化依赖 NativeUi，专供代码构造，不用于 XML 或布局编辑器反射构造。
@android.annotation.SuppressLint("ViewConstructor")
final class NativeToolDetail extends LinearLayout {
    private final NativeDomainPresentation chrome;
    private final class Block {
        final TextView label = chrome.label("", "text.secondary");
        final View gap = chrome.gap(4);
        NativePatchView.State state = new NativePatchView.State();
        View content;
        String source, mode;
        private java.util.function.Supplier<String> title;
        Block() {
            label.setLetterSpacing(.05f);
            NativeLocalPresentation.onLocaleChange(ui, label, this::refreshHeading);
        }
        private void refreshHeading() {
            if (title == null) return;
            String heading = title.get().toUpperCase(java.util.Locale.ROOT);
            if (!android.text.TextUtils.equals(label.getText(), heading)) label.setText(heading);
        }
        private void heading(java.util.function.Supplier<String> title) { this.title = title; refreshHeading(); }
        void bind(java.util.function.Supplier<String> title, String value, boolean thinking, boolean input) {
            heading(title);
            String nextMode = thinking ? "thinking" : "patch";
            if (value.equals(source) && nextMode.equals(mode)) return;
            long started = System.nanoTime();
            if (mode != null && !nextMode.equals(mode)) state = new NativePatchView.State();
            if (thinking && content != null && nextMode.equals(mode)) NativeMarkdown.bind(content, value);
            else if (thinking) content = NativeMarkdown.detail(ui, value, open);
            else content = NativePatchView.bind(ui, nextMode.equals(mode) ? content : null, value, input, state);
            mode = nextMode; source = value;
            if (ui.toolDetails != null) ui.toolDetails.rendered(thinking ? "thinking" : "other", System.nanoTime()-started);
        }
        void bindRaw(java.util.function.Supplier<String> title, String value) {
            heading(title);
            if (value.equals(source) && "raw".equals(mode)) return;
            content = NativeActivityList.raw(ui, value);
            mode = "raw"; source = value;
        }
        void add(List<View> views) { views.add(label); views.add(gap); views.add(content); }
        void bindLazy(java.util.function.Supplier<String> title, org.json.JSONObject summary, boolean thinking, boolean input) {
            heading(title);
            if (content instanceof NativeToolBody && "lazy".equals(mode)) ((NativeToolBody) content).bind(summary);
            else content = new NativeToolBody(ui, summary, thinking, input, open);
            mode = "lazy"; source = null;
        }
    }
    private final NativeUi ui;
    private final Consumer<String> open;
    private final View between;
    private Block input, output;
    // A subagent's detail: what it was asked, its latest steps, what it last said, and its facts.
    private final View[] taskGaps = new View[3];
    private final Runnable tick;
    private TextView stepsLabel, facts;
    private LinearLayout steps;
    private View stepsViewport;
    private String stepsSource;
    private NativeActivityModel.TaskFacts taskFacts;
    private NativeActivityModel.Activity taskActivity;

    NativeToolDetail(NativeUi ui, NativeActivityModel.Activity activity, Consumer<String> open) {
        super(ui.context);
        chrome = new NativeDomainPresentation(ui, this); this.ui = ui; this.open = open;
        setOrientation(VERTICAL); setPadding(ui.dp(13), ui.dp(11), ui.dp(13), ui.dp(11)); chrome.padding(this, 11, 11);
        setBackground(ui.shape(ui.input, 9, ui.borderStrong)); chrome.paint(this, next -> setBackground(ui.shape(next.palette.input, chrome.corner(next, 9), NativeDomainPresentation.color(next, "border"))));
        between = chrome.gap(10);
        // 子任务执行较长的步骤且没有新输出时，只更新耗时。
        tick = () -> {
            if (taskFacts == null || facts == null) return;
            String value = taskFacts.label(ui, System.currentTimeMillis());
            if (!value.contentEquals(facts.getText())) facts.setText(value);
        };
        bind(activity);
        NativeLocalPresentation.onLocaleChange(ui, this, () -> {
            if (taskActivity == null) return;
            taskFacts = NativeActivityModel.taskFacts(ui, taskActivity, true);
            tick.run();
        });
    }

    private void refreshClock() {
        tick.run();
        NativeDurationClock.watch(tick, taskFacts != null && taskFacts.startedAt > 0 &&
                isAttachedToWindow() && getWindowVisibility() == VISIBLE);
    }

    @Override protected void onAttachedToWindow() { super.onAttachedToWindow(); refreshClock(); }

    @Override protected void onDetachedFromWindow() { NativeDurationClock.watch(tick, false); super.onDetachedFromWindow(); }

    @Override protected void onWindowVisibilityChanged(int visibility) {
        super.onWindowVisibilityChanged(visibility);
        // The superclass constructor reports visibility before this view has its fields.
        if (tick != null) {
            if (visibility == VISIBLE) refreshClock();
            else NativeDurationClock.watch(tick, false);
        }
    }

    /** Web TaskDetail: the same blocks in the same order, each present only when it has something to say. */
    private boolean bindTask(NativeActivityModel.Activity activity) {
        org.json.JSONObject progress = NativeActivityModel.task(activity);
        if (progress == null) return false;
        String status = NativeActivityModel.status(activity), prompt = progress.optString("prompt"), summary = progress.optString("summary");
        org.json.JSONArray list = progress.optJSONArray("steps");
        taskActivity = activity;
        taskFacts = NativeActivityModel.taskFacts(ui, activity, true);
        boolean showFacts = !taskFacts.base.isEmpty() || taskFacts.startedAt > 0 || taskFacts.durationMs > 0;
        if (prompt.isEmpty() && summary.isEmpty() && !showFacts && (list == null || list.length() == 0)) return false;
        List<View> views = new ArrayList<>();
        if (!prompt.isEmpty()) {
            if (input == null) input = new Block();
            input.bindRaw(() -> ui.t("Prompt"), prompt); input.add(views);
        } else input = null;
        if (list != null && list.length() > 0) {
            if (steps == null) {
                steps = ui.column();
                stepsViewport = NativeActivityList.detailViewport(ui, steps);
                stepsLabel = chrome.label(ui.t("Recent steps").toUpperCase(java.util.Locale.ROOT), "text.secondary"); stepsLabel.setLetterSpacing(.05f);
                TextView heading = stepsLabel;
                NativeLocalPresentation.onLocaleChange(ui, heading,
                        () -> heading.setText(ui.t("Recent steps").toUpperCase(java.util.Locale.ROOT)));
                stepsSource = null;
            }
            // Statuses are worded here, so the wording is part of what was rendered.
            // 活动状态也属于渲染缓存键，避免重绑后留下旧的实时运行徽标。
            boolean live = progress.optString("work_state").isEmpty() || NativeActivityModel.taskState(activity).equals("running");
            String source = ui.t("Running") + '\n' + live + '\n' + list;
            if (!source.equals(stepsSource)) {
                stepsSource = source; steps.removeAllViews();
                for (int i = 0; i < list.length(); i++) {
                    org.json.JSONObject step = list.optJSONObject(i);
                    if (step == null) continue;
                    boolean message = step.optString("kind").equals("message");
                    String label = NativeActivityModel.taskStepLabel(ui, step), outcome = NativeActivityModel.taskStepOutcome(ui, step, live);
                    // The layout of an activity row, without its disclosure.
                    LinearLayout row = ui.row();
                    row.addView(ui.decorativeIcon(message ? "message" : NativeActivityModel.icon(step.optString("kind")), 12));
                    TextView text = chrome.label(label, "text.label");
                    NativeLocalPresentation.onLocaleChange(ui, text,
                            () -> text.setText(NativeActivityModel.taskStepLabel(ui, step)));
                    text.setSingleLine(true); text.setEllipsize(android.text.TextUtils.TruncateAt.END);
                    LayoutParams textParams = new LayoutParams(0, -2, 1); textParams.setMarginStart(ui.dp(7));
                    row.addView(text, textParams);
                    if (!outcome.isEmpty()) {
                        TextView state = chrome.label(outcome, "text.label");
                        chrome.textColor(state, step.optString("status").equals("running") ? "muted" : "error");
                        state.setSingleLine(true);
                        LayoutParams stateParams = new LayoutParams(-2, -2); stateParams.setMarginStart(ui.dp(7));
                        row.addView(state, stateParams);
                    }
                    LayoutParams params = new LayoutParams(-1, -2); if (i > 0) params.topMargin = ui.dp(3);
                    steps.addView(row, params); chrome.margins(row, i > 0 ? 3 : 0, 0);
                }
            }
            if (!views.isEmpty()) views.add(taskGap(0));
            views.add(stepsLabel); views.add(taskGap(1)); views.add(stepsViewport);
        } else { steps = null; stepsLabel = null; stepsViewport = null; stepsSource = null; }
        if (!summary.isEmpty()) {
            if (!views.isEmpty()) views.add(between);
            if (output == null) output = new Block();
            output.bind(() -> ui.t(status.matches("completed|failed") ? "Result" : "Latest update"), summary, true, false); output.add(views);
        } else output = null;
        if (showFacts) {
            if (facts == null) {
                facts = chrome.meta("");
                facts.setFontFeatureSettings("tnum");
            }
            if (!views.isEmpty()) views.add(taskGap(2));
            views.add(facts);
        } else facts = null;
        NativeKeyedViews.sync(this, views);
        refreshClock();
        return true;
    }

    private View taskGap(int index) {
        if (taskGaps[index] == null) taskGaps[index] = chrome.gap(index == 1 ? 4 : 10);
        return taskGaps[index];
    }

    void bind(NativeActivityModel.Activity activity) {
        if (bindTask(activity)) return;
        taskActivity = null; taskFacts = null; steps = null; stepsLabel = null; stepsViewport = null; stepsSource = null; facts = null;
        NativeDurationClock.watch(tick, false);
        String command = activity.use == null ? "" : activity.use.optString("text");
        // Task progress is inline, never loaded as an ordinary tool call or result.
        if (activity.kind.equals("task")) {
            if (input == null) input = new Block();
            input.bindRaw(() -> "", command);
            output = null;
            NativeKeyedViews.sync(this, java.util.Collections.singletonList(input.content));
            return;
        }
        String result = activity.result == null ? "" : activity.result.optString("text");
        org.json.JSONObject commandSummary = activity.use == null ? null : activity.use.optJSONObject("tool");
        org.json.JSONObject resultSummary = activity.result == null ? null : activity.result.optJSONObject("tool");
        List<View> views = new ArrayList<>();
        if (!command.trim().isEmpty() || commandSummary != null) {
            if (input == null) input = new Block();
            boolean thinking = activity.kind.equals("thinking");
            java.util.function.Supplier<String> title = () -> {
                String label = ui.t(thinking ? "Thought" : "Command");
                String name = activity.use.optString("name");
                return !thinking && !name.isEmpty() ? label + " · " + name : label;
            };
            if (commandSummary != null) input.bindLazy(title, commandSummary, thinking, true);
            else input.bind(title, command, thinking, true);
            input.add(views);
        } else input = null;
        if (!result.isEmpty() || resultSummary != null) {
            if (input != null) views.add(between);
            if (output == null) output = new Block();
            if (resultSummary != null) output.bindLazy(() -> ui.t("Result"), resultSummary, false, false);
            else output.bind(() -> ui.t("Result"), result, false, false);
            output.add(views);
        } else output = null;
        NativeKeyedViews.sync(this, views);
    }
}
