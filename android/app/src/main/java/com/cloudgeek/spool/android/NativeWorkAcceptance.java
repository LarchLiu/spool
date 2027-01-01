package com.cloudgeek.spool.android;

import android.text.Editable;
import android.text.TextWatcher;
import android.view.View;
import android.widget.ArrayAdapter;
import android.widget.Button;
import android.widget.CheckBox;
import android.widget.EditText;
import android.widget.LinearLayout;
import android.widget.Spinner;
import android.widget.TextView;
import java.nio.charset.StandardCharsets;
import java.util.ArrayList;
import java.util.List;
import java.util.LinkedHashMap;
import java.util.Map;
import java.util.UUID;
import java.util.function.Function;
import org.json.JSONArray;
import org.json.JSONObject;

/** 工作事实、人工验收与独立的跨回合自动恢复授权入口。 */
final class NativeWorkAcceptance {
    private final NativeUi ui;
    private final NativeRemoteAgents.Host host;
    private final String origin;
    private NativeDialog dialog;
    private boolean active = true, busy;
    private String retryKey = "", requestID = "";
    private TextView error;
    private Button more;
    private final List<Button> buttons = new ArrayList<>();
    private final List<Button> writeButtons = new ArrayList<>();
    private Runnable eligibility = () -> {};
    private final Function<JSONObject, Runnable> callAction;
    private final Map<String, JSONObject> submissions = new LinkedHashMap<>();
    private Map<String, JSONObject> works;
    private boolean canViewOverview, canViewGrants, canRecover, canAutoRecover, loadingOverview;
    private long listNext, overviewNext;
    private TextView overviewStatus;
    private final java.util.function.BooleanSupplier writable;
    private JSONObject detailsValue, mutationResult, autoMutationResult, pendingCheckRequest;
    private String autoOperation = "", autoRetryKey = "", autoRequestID = "";
    private final String[] autoBudget = {"1", "1800", "86400"};
    private String pendingOperation = "", reasonDraft = "";
    private final Map<String, JSONObject> answerDrafts = new LinkedHashMap<>();

    NativeWorkAcceptance(NativeUi ui, NativeRemoteAgents.Host host, String origin, Function<JSONObject, Runnable> callAction, java.util.function.BooleanSupplier writable) {
        this.ui = ui; this.host = host; this.origin = origin; this.callAction = callAction; this.writable = writable;
    }
    void permissionsChanged() { if (active) { eligibility.run(); for (Button view : writeButtons) view.setEnabled(!busy && writable.getAsBoolean()); } }
    void show() {
        dialog = new NativeDialog(ui, ui.t("Work acceptance"), ui.t("Close"));
        dialog.setOnDismissListener(ignored -> active = false);
        text(dialog.body, ui.t("Loading…"));
        dialog.show(); list(0);
    }
    void close() { active = false; if (dialog != null) dialog.dismiss(); }
    private JSONObject json(Object... pairs) { return NativeRemoteAgents.json(pairs); }
    private TextView text(LinearLayout parent, String value) {
        TextView view = NativeDomainPresentation.find(ui).label(value, "text.ui"); parent.addView(view); return view;
    }
    private Button button(String title, Runnable action) {
        Button view = NativeDomainPresentation.find(ui).button(ui.t(title), false, () -> { if (active && !busy) action.run(); });
        buttons.add(view); dialog.body.addView(view); return view;
    }
    private Button writeButton(String title, Runnable action) {
        Button view = button(title, () -> { if (writable.getAsBoolean()) action.run(); });
        writeButtons.add(view); view.setEnabled(!busy && writable.getAsBoolean()); return view;
    }
    private void reset() {
        eligibility = () -> {}; more = null; overviewStatus = null; buttons.clear(); writeButtons.clear(); dialog.body.removeAllViews();
        error = NativeDomainPresentation.find(ui).error("");
        error.setAccessibilityLiveRegion(View.ACCESSIBILITY_LIVE_REGION_POLITE);
        error.setVisibility(View.GONE); dialog.body.addView(error);
    }
    private void request(JSONObject input, java.util.function.Consumer<JSONObject> done) {
        if (!active || busy) return;
        NativeRemoteAgents.put(input, "origin_chat", origin); busy = true;
        if (error != null) error.setVisibility(View.GONE);
        for (Button view : buttons) view.setEnabled(false); permissionsChanged();
        host.work(input, value -> {
            if (!active) return;
            busy = false;
            for (Button view : buttons) view.setEnabled(true); permissionsChanged();
            done.accept(value instanceof JSONObject ? (JSONObject) value : new JSONObject());
        }, failure -> {
            if (!active) return;
            busy = false; for (Button view : buttons) view.setEnabled(true); permissionsChanged();
            loadingOverview = false;
            if (overviewStatus != null) overviewStatus.setText(ui.t("work.unavailable"));
            // 首次加载失败时，对话框中还只有加载提示。
            if (error == null) {
                reset();
                button("Retry", () -> list(0));
            }
            if (input == pendingCheckRequest && failure instanceof MainActivity.ApiFailure api && "stale_work_check".equals(api.code)) {
                pendingCheckRequest = null;
                retryKey = requestID = "";
            }
            String message = failure.getMessage();
            error.setText(message == null || message.isEmpty() ? ui.t("Request failed") : message);
            error.setVisibility(View.VISIBLE);
        });
    }
    private void list(long after) {
        JSONObject input = json("operation", "list"); if (after > 0) NativeRemoteAgents.put(input, "after", after);
        request(input, page -> {
            if (after == 0) {
                submissions.clear(); works = null; overviewNext = 0;
                canViewGrants = Boolean.TRUE.equals(page.opt("work_delegations"));
                canViewOverview = Boolean.TRUE.equals(page.opt("work_overview"));
                canRecover = Boolean.TRUE.equals(page.opt("work_recovery"));
                canAutoRecover = Boolean.TRUE.equals(page.opt("work_auto_recovery"));
                loadingOverview = canViewOverview;
            }
            merge(submissions, page.optJSONArray("items"), "submission_id"); listNext = page.optLong("next");
            renderList();
            if (after == 0 && canViewOverview) overview(0);
        });
    }
    private void merge(Map<String, JSONObject> target, JSONArray values, String key) {
        for (int i = 0; values != null && i < values.length(); i++) {
            JSONObject value = values.optJSONObject(i);
            if (value != null) target.put(value.optString(key), value);
        }
    }
    private void renderList() {
        reset();
        if (canViewOverview) {
            text(dialog.body, ui.t("work.overview")); button("Refresh", () -> overview(0));
            if (works == null) overviewStatus = text(dialog.body, ui.t(loadingOverview ? "Loading…" : "work.unavailable"));
            else {
                if (works.isEmpty()) text(dialog.body, ui.t("work.noWorks"));
                for (JSONObject work : works.values()) workSummary(work);
            }
            if (overviewNext > 0) button(ui.t("Load more") + " · " + ui.t("work.overview"), () -> overview(overviewNext));
            text(dialog.body, ui.t("work.candidates"));
        }
        if (canViewGrants) button("Work authorizations", () -> authorizations(json("operation", "delegations")));
        if (submissions.isEmpty()) text(dialog.body, ui.t("No submitted candidates"));
        for (JSONObject submission : submissions.values()) {
            button(submission.optString("item_id") + " · " + submission.optInt("item_revision") + " · " + (submission.optJSONObject("request") == null ? "" : submission.optJSONObject("request").optString("candidate_id")), () -> review(submission.optString("submission_id")));
        }
        if (listNext > 0) more = button("Load more", () -> list(listNext));
    }
    private void overview(long after) {
        if (!canViewOverview) return;
        if (after == 0) { works = null; overviewNext = 0; loadingOverview = true; renderList(); }
        JSONObject input = json("operation", "overview"); if (after > 0) NativeRemoteAgents.put(input, "after", after);
        request(input, page -> {
            if (works == null) works = new LinkedHashMap<>();
            merge(works, page.optJSONArray("items"), "work_id"); overviewNext = page.optLong("next"); loadingOverview = false;
            renderList();
        });
    }
    // 这里只映射标签；优先级、完整性与全部事实均由服务器计算。
    private String stageLabel(String stage) {
        String key = switch (stage) {
            case "cleanup_unconfirmed" -> "work.stage.cleanup_unconfirmed";
            case "delivery_failed" -> "work.stage.delivery_failed";
            case "awaiting_approval" -> "work.stage.awaiting_approval";
            case "awaiting_answer" -> "work.stage.awaiting_answer";
            case "parent_reviewing" -> "work.stage.parent_reviewing";
            case "awaiting_review" -> "work.stage.awaiting_review";
            case "rework_required" -> "work.stage.rework_required";
            case "failed" -> "work.stage.failed";
            case "blocked" -> "work.stage.blocked";
            case "unreachable" -> "work.stage.unreachable";
            case "stopped" -> "work.stage.stopped";
            case "working" -> "work.stage.working";
            case "queued" -> "work.stage.queued";
            case "waiting" -> "work.stage.waiting";
            case "unassigned" -> "work.stage.unassigned";
            case "done" -> "work.stage.done";
            case "no_work" -> "work.stage.no_work";
            case "unknown" -> "work.stage.unknown";
            default -> "";
        };
        return key.isEmpty() ? ui.t("work.stage.unknown") + " · " + stage : ui.t(key);
    }
    private String ownerLabel(String owner) {
        return switch (owner) {
            case "user" -> ui.t("work.owner.user");
            case "parent_agent" -> ui.t("work.owner.parent_agent");
            case "worker" -> ui.t("work.owner.worker");
            default -> ui.t("work.stage.unknown") + " · " + owner;
        };
    }
    private String references(JSONObject value, String... fields) {
        List<String> refs = new ArrayList<>();
        for (String field : fields) if (value.has(field) && !value.isNull(field)) refs.add(field + "=" + value.optString(field));
        return String.join(" · ", refs);
    }
    private void workSummary(JSONObject work) {
        text(dialog.body, work.optString("goal"));
        text(dialog.body, ui.t("work.reference") + ": " + work.optString("work_id") + " · " + work.optInt("spec_revision"));
        text(dialog.body, ui.t("work.factsVersion") + ": " + work.optString("facts_version"));
        text(dialog.body, ui.t("work.primaryStage") + ": " + stageLabel(work.optString("primary_stage")));
        JSONObject lifecycle = work.optJSONObject("lifecycle");
        if (lifecycle != null) text(dialog.body, ui.t("work.lifecycle") + ": " + lifecycleLabel(lifecycle) + " · " + lifecycle.optLong("version") + (lifecycle.optString("turn_id").isEmpty() ? "" : " · " + lifecycle.optString("turn_id")));
        if ((canRecover || canAutoRecover) && detailsValue == null) button("work.details", () -> details(work));
        if (!Boolean.TRUE.equals(work.opt("complete"))) text(dialog.body, ui.t("work.incomplete"));
        text(dialog.body, ui.t("work.counters")); text(dialog.body, ui.t("work.overlappingCounters"));
        JSONObject counters = work.optJSONObject("counters");
        if (counters != null) {
            java.util.Iterator<String> names = counters.keys();
            while (names.hasNext()) {
                String name = names.next();
                String label = switch (name) {
                    case "total_items" -> ui.t("work.counter.total_items");
                    case "required_items" -> ui.t("work.counter.required_items");
                    case "unverified" -> ui.t("work.counter.unverified");
                    case "required_actions" -> ui.t("work.counter.required_actions");
                    default -> stageLabel(name);
                };
                text(dialog.body, label + ": " + counters.optInt(name));
            }
            if (counters.optInt("unverified") > 0) text(dialog.body, ui.t("work.unverifiedRisk"));
        }
        text(dialog.body, ui.t("work.requiredActions"));
        JSONArray actions = work.optJSONArray("required_actions");
        if (actions != null && actions.length() == 0) text(dialog.body, ui.t("work.noActions"));
        for (int i = 0; actions != null && i < actions.length(); i++) {
            JSONObject action = actions.optJSONObject(i); if (action == null) continue;
            String kind = action.optString("kind");
            text(dialog.body, (kind.equals("replan") ? ui.t("work.action.replan") : kind.equals("take_over") ? ui.t("work.action.take_over") : stageLabel(kind)) + " · " + ui.t("work.owner") + ": " + ownerLabel(action.optString("owner")));
            String refs = references(action, "item_id", "submission_id", "server", "task_id", "turn_id", "attention_id");
            text(dialog.body, ui.t("work.reference") + ": " + (refs.isEmpty() ? work.optString("work_id") : refs));
            if (!action.optString("submission_id").isEmpty()) button("work.reviewAction", () -> review(action.optString("submission_id")));
            else { Runnable open = callAction.apply(action); if (open != null) button("work.openCall", open); }
        }
        text(dialog.body, ui.t("work.items"));
        JSONArray items = work.optJSONArray("items");
        for (int i = 0; items != null && i < items.length(); i++) {
            JSONObject item = items.optJSONObject(i); if (item == null) continue;
            text(dialog.body, item.optString("deliverable") + " · " + ui.t(item.optBoolean("required") ? "work.required" : "Optional") + " · " + stageLabel(item.optString("stage")));
            text(dialog.body, ui.t("work.reference") + ": " + references(item, "item_id", "item_revision", "submission_id", "candidate_id"));
            if (!item.optString("submission_id").isEmpty()) button("work.reviewAction", () -> review(item.optString("submission_id")));
        }
    }
    private String lifecycleLabel(JSONObject lifecycle) {
        if (lifecycle == null) return ui.t("work.stage.unknown");
        return switch (lifecycle.optString("state")) {
            case "active" -> ui.t("work.lifecycle.active");
            case "paused" -> ui.t("work.lifecycle.paused");
            case "ended" -> ui.t("work.lifecycle.ended");
            default -> ui.t("work.stage.unknown") + " · " + lifecycle.optString("state");
        };
    }
    private boolean recoveryEligible() {
        if (!canRecover || !writable.getAsBoolean() || detailsValue == null || detailsValue.optString("recovery_version").isEmpty()) return false;
        JSONObject lifecycle = detailsValue.optJSONObject("lifecycle");
        if (lifecycle == null || !List.of("active", "paused", "ended").contains(lifecycle.optString("state")) || !(lifecycle.opt("version") instanceof Number)) return false;
        double version = ((Number) lifecycle.opt("version")).doubleValue();
        return Double.isFinite(version) && version >= 0 && version <= 9007199254740991d && Math.floor(version) == version;
    }
    private boolean recoveryAllowed(String operation) {
        // 只有启动新回合要求完整事实；保护性操作和精确问题补答遵循服务器资格。
        return recoveryEligible() && (!operation.equals("continue") || Boolean.TRUE.equals(detailsValue.opt("complete"))) && Boolean.TRUE.equals(detailsValue.opt("can_" + operation));
    }
    private String recoveryReason() {
        if (!writable.getAsBoolean()) return ui.t("work.reason.read_only");
        if (detailsValue == null || !Boolean.TRUE.equals(detailsValue.opt("complete"))) return ui.t("work.reason.facts_incomplete");
        return recoveryReason(detailsValue.optString("read_only_reason"));
    }
    private String recoveryReason(String reason) {
        return switch (reason) {
            case "permission_denied" -> ui.t("work.reason.permission_denied");
            case "read_only" -> ui.t("work.reason.read_only");
            case "work_ended" -> ui.t("work.reason.work_ended");
            case "facts_incomplete" -> ui.t("work.reason.facts_incomplete");
            case "execution_unverified" -> ui.t("work.reason.execution_unverified");
            case "admission_pending" -> ui.t("work.reason.admission_pending");
            case "nothing_remaining" -> ui.t("work.reason.nothing_remaining");
            default -> ui.t("work.notEligible") + (reason.isEmpty() ? "" : " · " + reason);
        };
    }
    private void details(JSONObject work) {
        if (!canRecover && !canAutoRecover) return;
        request(json("operation", "details", "work_id", work.optString("work_id"), "spec_revision", work.optInt("spec_revision")), value -> {
            detailsValue = value; mutationResult = autoMutationResult = null; pendingOperation = reasonDraft = autoOperation = ""; answerDrafts.clear(); resetAutoBudget(); renderDetails();
        });
    }
    private void refreshDetails(String workID, long after) {
        if (!canRecover && !canAutoRecover) return;
        JSONObject input = json("operation", "overview"); if (after > 0) NativeRemoteAgents.put(input, "after", after);
        request(input, page -> {
            JSONArray items = page.optJSONArray("items");
            for (int i = 0; items != null && i < items.length(); i++) {
                JSONObject work = items.optJSONObject(i);
                if (work != null && workID.equals(work.optString("work_id"))) { details(work); return; }
            }
            long next = page.optLong("next");
            if (next > after) refreshDetails(workID, next);
            else { error.setText(ui.t("work.unavailable")); error.setVisibility(View.VISIBLE); }
        });
    }
    // 核查和补答只保存/读取事实；只有用户明确确认 continue 才请求新回合。
    private void recover(String operation, JSONObject fields) {
        if (!recoveryAllowed(operation)) return;
        if (List.of("pause", "end").contains(operation) && (fields.optString("reason").trim().isEmpty() || bytes(fields.optString("reason")) > 512)) return;
        JSONObject overview = detailsValue.optJSONObject("overview"); if (overview == null) return;
        JSONObject draft = json("operation", operation, "work_id", overview.optString("work_id"), "spec_revision", overview.optInt("spec_revision"), "recovery_version", detailsValue.optString("recovery_version"));
        fields.keys().forEachRemaining(key -> NativeRemoteAgents.put(draft, key, fields.opt(key)));
        String key = draft.toString(); if (!key.equals(retryKey)) { retryKey = key; requestID = UUID.randomUUID().toString(); }
        NativeRemoteAgents.put(draft, "request_id", requestID);
        JSONObject input = operation.equals("check") && pendingCheckRequest != null && pendingCheckRequest.optString("work_id").equals(overview.optString("work_id")) ? pendingCheckRequest : draft;
        if (operation.equals("check")) pendingCheckRequest = input;
        request(input, value -> {
            if (operation.equals("check") && value.optString("state").equals("checked")) pendingCheckRequest = null;
            retryKey = requestID = ""; pendingOperation = reasonDraft = ""; answerDrafts.clear(); mutationResult = value;
            JSONObject updated = value.optJSONObject("details"); if (updated != null) detailsValue = updated;
            renderDetails();
        });
    }
    private void resetAutoBudget() { autoBudget[0] = "1"; autoBudget[1] = "1800"; autoBudget[2] = "86400"; }
    private JSONObject autoRecovery() { return detailsValue == null ? null : detailsValue.optJSONObject("auto_recovery"); }
    private static boolean safeInteger(Object value) {
        if (!(value instanceof Number)) return false;
        double number = ((Number) value).doubleValue();
        return Double.isFinite(number) && number >= 0 && number <= 9007199254740991d && Math.floor(number) == number;
    }
    private boolean canAuthorizeAuto() {
        JSONObject auto = autoRecovery(), lifecycle = detailsValue == null ? null : detailsValue.optJSONObject("lifecycle");
        return canAutoRecover && writable.getAsBoolean() && detailsValue != null && Boolean.TRUE.equals(detailsValue.opt("complete")) && !detailsValue.optString("recovery_version").isEmpty()
                && lifecycle != null && lifecycle.optString("state").equals("active") && safeInteger(lifecycle.opt("version")) && auto != null && Boolean.TRUE.equals(auto.opt("can_authorize"));
    }
    private boolean canRevokeAuto() {
        JSONObject auto = autoRecovery(), mandate = auto == null ? null : auto.optJSONObject("mandate");
        // Protective self-revocation must remain possible without general project write/view access.
        return canAutoRecover && auto != null && Boolean.TRUE.equals(auto.opt("can_revoke")) && mandate != null && !mandate.optString("mandate_id").isEmpty() && safeInteger(mandate.opt("version"));
    }
    private boolean validAutoBudget() {
        JSONObject auto = autoRecovery(), limits = auto == null ? null : auto.optJSONObject("limits");
        if (limits == null) return false;
        String[] mins = {"min_attempts", "min_active_seconds", "min_expires_seconds"}, maxs = {"max_attempts", "max_active_seconds", "max_expires_seconds"};
        for (int i = 0; i < autoBudget.length; i++) {
            if (!autoBudget[i].matches("[0-9]+") || !safeInteger(limits.opt(mins[i])) || !safeInteger(limits.opt(maxs[i]))) return false;
            try {
                long value = Long.parseLong(autoBudget[i]), min = limits.optLong(mins[i]), max = limits.optLong(maxs[i]);
                if (min <= 0 || max < min || value < min || value > max) return false;
            } catch (NumberFormatException invalid) { return false; }
        }
        return true;
    }
    private String autoState(String state) {
        return switch (state) {
            case "authorized" -> ui.t("work.autoRecovery.state.authorized");
            case "active" -> ui.t("work.autoRecovery.state.active");
            case "revoked" -> ui.t("work.autoRecovery.state.revoked");
            case "expired" -> ui.t("work.autoRecovery.state.expired");
            case "exhausted" -> ui.t("work.autoRecovery.state.exhausted");
            case "needs_attention" -> ui.t("work.autoRecovery.state.needs_attention");
            default -> ui.t("work.stage.unknown") + " · " + state;
        };
    }
    private void autoReceipt(JSONObject result) {
        text(dialog.body, ui.t("work.autoRecovery.receipt") + ": " + autoState(result.optString("state")));
        JSONObject mandate = result.optJSONObject("mandate");
        if (mandate != null) text(dialog.body, ui.t("work.autoRecovery.mandate") + ": " + references(mandate, "mandate_id", "version", "turn_id"));
    }
    private void mutateAuto(String operation) {
        boolean authorize = operation.equals("authorize_auto_recovery");
        if (!canAutoRecover || (authorize ? !canAuthorizeAuto() || !validAutoBudget() : !canRevokeAuto())) return;
        JSONObject overview = detailsValue.optJSONObject("overview"); if (overview == null) return;
        JSONObject input = json("operation", operation, "work_id", overview.optString("work_id"));
        if (authorize) {
            NativeRemoteAgents.put(input, "spec_revision", overview.optInt("spec_revision")); NativeRemoteAgents.put(input, "recovery_version", detailsValue.optString("recovery_version"));
            NativeRemoteAgents.put(input, "max_attempts", Long.parseLong(autoBudget[0])); NativeRemoteAgents.put(input, "max_active_seconds", Long.parseLong(autoBudget[1])); NativeRemoteAgents.put(input, "expires_in_seconds", Long.parseLong(autoBudget[2]));
        } else {
            JSONObject mandate = autoRecovery().optJSONObject("mandate");
            NativeRemoteAgents.put(input, "mandate_id", mandate.optString("mandate_id")); NativeRemoteAgents.put(input, "mandate_version", mandate.optLong("version"));
        }
        String key = input.toString(); if (!key.equals(autoRetryKey)) { autoRetryKey = key; autoRequestID = UUID.randomUUID().toString(); }
        NativeRemoteAgents.put(input, "request_id", autoRequestID);
        request(input, value -> {
            autoRetryKey = autoRequestID = autoOperation = ""; autoMutationResult = value; mutationResult = null;
            detailsValue = value.optJSONObject("details"); pendingOperation = reasonDraft = ""; answerDrafts.clear(); resetAutoBudget();
            if (detailsValue == null) { works = null; submissions.clear(); }
            renderDetails();
        });
    }
    private void renderAutoRecovery(List<Runnable> gates) {
        JSONObject auto = autoRecovery(), mandate = auto == null ? null : auto.optJSONObject("mandate");
        text(dialog.body, ui.t("work.autoRecovery")); text(dialog.body, ui.t("work.autoRecovery.warning")); text(dialog.body, ui.t("work.autoRecovery.budgetHint")); text(dialog.body, ui.t("work.autoRecovery.approvalHint")); text(dialog.body, ui.t("work.autoRecovery.stopHint"));
        if (autoMutationResult != null) autoReceipt(autoMutationResult);
        if (mandate == null) text(dialog.body, ui.t("work.autoRecovery.notAuthorized"));
        else {
            text(dialog.body, ui.t("work.autoRecovery.mandate") + ": " + references(mandate, "mandate_id", "version", "turn_id")); text(dialog.body, autoState(mandate.optString("state")));
            text(dialog.body, ui.t("work.autoRecovery.attemptsUsed") + ": " + mandate.optLong("attempts_used") + " / " + mandate.optLong("max_attempts"));
            text(dialog.body, ui.t("work.autoRecovery.spentSeconds") + ": " + mandate.optLong("spent_active_seconds") + " / " + mandate.optLong("max_active_seconds"));
            text(dialog.body, ui.t("work.autoRecovery.expiresAt") + ": " + mandate.optLong("expires_at")); if (!mandate.optString("reason").isEmpty()) text(dialog.body, mandate.optString("reason"));
        }
        if (auto == null || !Boolean.TRUE.equals(auto.opt("complete"))) text(dialog.body, ui.t("work.autoRecovery.incomplete"));
        TextView restriction = text(dialog.body, recoveryReason(auto == null ? "" : auto.optString("read_only_reason")));
        gates.add(() -> restriction.setVisibility(!canAuthorizeAuto() || auto != null && !auto.optString("read_only_reason").isEmpty() ? View.VISIBLE : View.GONE));
        text(dialog.body, ui.t("work.autoRecovery.attempts")); JSONArray attempts = auto == null ? null : auto.optJSONArray("attempts");
        for (int i = 0; attempts != null && i < attempts.length(); i++) {
            JSONObject attempt = attempts.optJSONObject(i); if (attempt == null) continue;
            text(dialog.body, attempt.optString("state") + (attempt.optString("reason").isEmpty() ? "" : " · " + attempt.optString("reason"))); text(dialog.body, ui.t("work.reference") + ": " + references(attempt, "attempt_id", "source_turn", "turn_id"));
        }
        Button authorize = button("work.autoRecovery.authorize", () -> { autoOperation = "authorize_auto_recovery"; pendingOperation = ""; resetAutoBudget(); renderDetails(); });
        Button revoke = button("work.autoRecovery.revoke", () -> { autoOperation = "revoke_auto_recovery"; pendingOperation = ""; renderDetails(); });
        gates.add(() -> { authorize.setEnabled(!busy && canAuthorizeAuto()); revoke.setEnabled(!busy && canRevokeAuto()); });
        if (autoOperation.isEmpty()) return;
        String operation = autoOperation; boolean authorizing = operation.equals("authorize_auto_recovery");
        text(dialog.body, ui.t(authorizing ? "work.autoRecovery.authorize" : "work.autoRecovery.revoke")); text(dialog.body, ui.t(authorizing ? "work.autoRecovery.warning" : "work.autoRecovery.stopHint"));
        if (authorizing) {
            String[] labels = {"work.autoRecovery.maxAttempts", "work.autoRecovery.maxActiveSeconds", "work.autoRecovery.expiresSeconds"};
            String[] mins = {"min_attempts", "min_active_seconds", "min_expires_seconds"}, maxs = {"max_attempts", "max_active_seconds", "max_expires_seconds"}; JSONObject limits = auto == null ? null : auto.optJSONObject("limits");
            for (int i = 0; i < autoBudget.length; i++) {
                final int index = i; text(dialog.body, ui.t(labels[i]) + (limits == null ? "" : " · " + limits.optLong(mins[i]) + "–" + limits.optLong(maxs[i])));
                EditText input = new EditText(ui.context); input.setContentDescription(ui.t(labels[i])); input.setInputType(android.text.InputType.TYPE_CLASS_NUMBER); input.setText(autoBudget[i]); dialog.body.addView(input);
                watch(input, () -> { autoBudget[index] = input.getText().toString(); eligibility.run(); }); gates.add(() -> input.setEnabled(!busy && canAuthorizeAuto()));
            }
            text(dialog.body, ui.t("work.autoRecovery.budgetHint")); text(dialog.body, ui.t("work.autoRecovery.approvalHint"));
        } else if (mandate != null) text(dialog.body, ui.t("work.autoRecovery.mandate") + ": " + references(mandate, "mandate_id", "version"));
        Button confirm = button("Confirm", () -> mutateAuto(operation)); gates.add(() -> confirm.setEnabled(!busy && (authorizing ? canAuthorizeAuto() && validAutoBudget() : canRevokeAuto())));
        button("Cancel", () -> { autoOperation = ""; renderDetails(); });
    }
    private void executionReference(JSONObject reference) {
        text(dialog.body, ui.t("work.reference") + ": " + references(reference, "item_id", "item_revision", "submission_id", "candidate_id", "server", "project_id", "agent", "workspace_id", "task_id", "turn_id", "attention_id"));
        Runnable open = callAction.apply(reference); if (open != null) button("work.openCall", open);
    }
    private String operationState(String state) {
        return switch (state) {
            case "active" -> ui.t("work.response.active");
            case "saved" -> ui.t("work.response.saved");
            case "checking" -> ui.t("work.response.checking");
            case "partial" -> ui.t("work.response.partial");
            case "checked" -> ui.t("work.response.checked");
            case "reserved" -> ui.t("work.response.reserved");
            case "admitted" -> ui.t("work.response.admitted");
            case "running" -> ui.t("work.response.running");
            case "interrupted" -> ui.t("work.response.interrupted");
            case "paused" -> ui.t("work.response.paused");
            case "ended" -> ui.t("work.response.ended");
            default -> ui.t("work.stage.unknown") + " · " + state;
        };
    }
    private void renderDetails() {
        reset();
        if (detailsValue == null) {
            if (autoMutationResult != null) { autoReceipt(autoMutationResult); text(dialog.body, ui.t("work.autoRecovery.detailsUnavailable")); text(dialog.body, ui.t("work.autoRecovery.stopHint")); }
            return;
        }
        button("Back", () -> { detailsValue = mutationResult = autoMutationResult = null; pendingOperation = reasonDraft = autoOperation = ""; answerDrafts.clear(); list(0); });
        text(dialog.body, ui.t("work.details")); text(dialog.body, ui.t("work.detailsReadOnly"));
        JSONObject overview = detailsValue.optJSONObject("overview"), lifecycle = detailsValue.optJSONObject("lifecycle"), spec = detailsValue.optJSONObject("spec");
        if (overview == null || spec == null) { text(dialog.body, ui.t("work.reason.facts_incomplete")); return; }
        button("Refresh", () -> refreshDetails(overview.optString("work_id"), 0)); workSummary(overview);
        text(dialog.body, ui.t("work.lifecycle") + ": " + lifecycleLabel(lifecycle) + " · " + (lifecycle == null ? "" : lifecycle.optLong("version")) + (lifecycle == null || lifecycle.optString("turn_id").isEmpty() ? "" : " · " + lifecycle.optString("turn_id")));
        text(dialog.body, ui.t("work.recoveryVersion") + ": " + detailsValue.optString("recovery_version")); text(dialog.body, ui.t("work.lifecycleHint"));
        TextView restriction = text(dialog.body, recoveryReason());
        if (mutationResult != null) text(dialog.body, ui.t("work.response") + ": " + operationState(mutationResult.optString("state")) + (mutationResult.optString("recovery_id").isEmpty() ? "" : " · " + mutationResult.optString("recovery_id")) + (mutationResult.optString("turn_id").isEmpty() ? "" : " · " + mutationResult.optString("turn_id")));
        text(dialog.body, ui.t("work.contract")); text(dialog.body, ui.t("Goal") + ": " + spec.optString("goal")); text(dialog.body, ui.t("work.scope") + ": " + spec.optString("scope")); text(dialog.body, ui.t("Acceptance criteria") + ": " + spec.optString("acceptance"));
        if (!spec.optString("constraints").isEmpty()) text(dialog.body, ui.t("work.constraints") + ": " + spec.optString("constraints"));
        text(dialog.body, ui.t("work.requiredChecks"));
        JSONArray checks = spec.optJSONArray("required_checks");
        for (int i = 0; checks != null && i < checks.length(); i++) {
            JSONObject check = checks.optJSONObject(i); if (check == null) continue;
            text(dialog.body, check.optString("description") + " · " + check.optString("check_id"));
            JSONArray sources = check.optJSONArray("sources"); for (int j = 0; sources != null && j < sources.length(); j++) text(dialog.body, ui.t(evidenceLabel(sources.optString(j))));
            if (check.optJSONObject("test") != null) testContract(check.optJSONObject("test"));
            if (check.optJSONObject("command") != null) text(dialog.body, ui.t("Isolated project command") + " · " + check.optJSONObject("command"));
            JSONArray paths = check.optJSONArray("review_paths"); for (int j = 0; paths != null && j < paths.length(); j++) text(dialog.body, paths.optString(j));
        }
        text(dialog.body, ui.t("work.remaining")); JSONArray remaining = detailsValue.optJSONArray("remaining");
        for (int i = 0; remaining != null && i < remaining.length(); i++) { JSONObject item = remaining.optJSONObject(i); if (item == null) continue; text(dialog.body, item.optString("deliverable")); executionReference(item); }
        text(dialog.body, ui.t("work.retained")); text(dialog.body, ui.t("work.retainedHint")); JSONArray retained = detailsValue.optJSONArray("retained");
        for (int i = 0; retained != null && i < retained.length(); i++) {
            JSONObject item = retained.optJSONObject(i); if (item == null) continue;
            String state = item.optString("state");
            text(dialog.body, (state.equals("accepted") ? ui.t("Candidate accepted") : state.equals("accepted_unverified") ? ui.t("Candidate accepted with unverified risk") : state.equals("pending_acceptance") ? ui.t("Pending acceptance") : stageLabel(state)) + " · " + ui.t(evidenceLabel(item.optString("verification")))); executionReference(item);
            if (!item.optString("submission_id").isEmpty()) button("work.reviewAction", () -> review(item.optString("submission_id")));
        }
        text(dialog.body, ui.t("work.blockers")); text(dialog.body, ui.t("work.checkHint")); JSONArray blockers = detailsValue.optJSONArray("blockers");
        for (int i = 0; blockers != null && i < blockers.length(); i++) {
            JSONObject blocker = blockers.optJSONObject(i); if (blocker == null) continue;
            text(dialog.body, stageLabel(blocker.optString("kind")) + (blocker.optString("owner").isEmpty() ? "" : " · " + ui.t("work.owner") + ": " + ownerLabel(blocker.optString("owner")))); executionReference(blocker);
        }
        List<Runnable> gates = new ArrayList<>();
        if (canAutoRecover) renderAutoRecovery(gates);
        Button check = button("work.check", () -> recover("check", new JSONObject())); gates.add(() -> check.setEnabled(!busy && recoveryAllowed("check")));
        text(dialog.body, ui.t("work.questions")); text(dialog.body, ui.t("work.saveAnswerHint")); JSONArray questions = detailsValue.optJSONArray("questions");
        for (int i = 0; questions != null && i < questions.length(); i++) {
            JSONObject question = questions.optJSONObject(i); if (question == null) continue;
            text(dialog.body, question.optString("question")); text(dialog.body, ui.t("work.questionState") + ": " + question.optString("state")); executionReference(question);
            JSONObject saved = question.optJSONObject("saved_answer"); if (saved != null) text(dialog.body, ui.t("work.savedAnswer", "revision", saved.optInt("revision")) + ": " + saved.optString("text") + (saved.has("option") ? " · " + saved.optInt("option") : ""));
            String attention = question.optString("attention_id"); JSONObject draft = answerDrafts.computeIfAbsent(attention, ignored -> new JSONObject()); JSONArray options = question.optJSONArray("options");
            boolean choice = options != null && options.length() > 0; final Spinner select; final EditText answer;
            if (choice) {
                answer = null; select = new Spinner(ui.context); select.setContentDescription(ui.t("Your answer")); List<String> labels = new ArrayList<>(); labels.add("—"); for (int j = 0; j < options.length(); j++) labels.add(options.optString(j));
                select.setAdapter(new ArrayAdapter<>(ui.context, android.R.layout.simple_spinner_dropdown_item, labels)); select.setSelection(draft.optInt("answer_option")); dialog.body.addView(select);
                select.setOnItemSelectedListener(new android.widget.AdapterView.OnItemSelectedListener() { public void onItemSelected(android.widget.AdapterView<?> parent, View view, int position, long id) { draft.remove("answer_text"); if (position > 0) NativeRemoteAgents.put(draft, "answer_option", position); else draft.remove("answer_option"); eligibility.run(); } public void onNothingSelected(android.widget.AdapterView<?> parent) {} });
            } else {
                select = null; answer = input("Your answer", 1024); answer.setText(draft.optString("answer_text")); watch(answer, () -> { draft.remove("answer_option"); if (answer.getText().length() > 0) NativeRemoteAgents.put(draft, "answer_text", answer.getText().toString()); else draft.remove("answer_text"); eligibility.run(); });
            }
            Button save = button("work.saveAnswer", () -> { JSONObject fields = json("attention_id", attention); if (choice) NativeRemoteAgents.put(fields, "answer_option", select.getSelectedItemPosition()); else NativeRemoteAgents.put(fields, "answer_text", answer.getText().toString()); recover("save_answer", fields); });
            gates.add(() -> { boolean allowed = !busy && recoveryAllowed("save_answer"); if (select != null) select.setEnabled(allowed); if (answer != null) answer.setEnabled(allowed); save.setEnabled(allowed && (choice ? select.getSelectedItemPosition() > 0 : validBasis(answer, 1024))); });
        }
        text(dialog.body, ui.t("work.continueWarning")); text(dialog.body, ui.t("work.manualStateHint")); EditText reason = input("work.reason", 512); reason.setText(reasonDraft); watch(reason, () -> { reasonDraft = reason.getText().toString(); eligibility.run(); });
        for (String operation : List.of("continue", "pause", "end")) {
            String label = operation.equals("continue") ? "work.continue" : operation.equals("pause") ? "work.pause" : "work.end";
            Button action = button(label, () -> { pendingOperation = operation; autoOperation = ""; renderDetails(); });
            gates.add(() -> action.setEnabled(!busy && recoveryAllowed(operation) && (operation.equals("continue") || validBasis(reason, 512))));
        }
        if (!pendingOperation.isEmpty()) {
            String operation = pendingOperation; text(dialog.body, ui.t(operation.equals("continue") ? "work.continueWarning" : "work.manualStateHint"));
            if (!operation.equals("continue")) text(dialog.body, reasonDraft);
            Button confirm = button("Confirm", () -> recover(operation, operation.equals("continue") ? new JSONObject() : json("reason", reason.getText().toString())));
            gates.add(() -> confirm.setEnabled(!busy && recoveryAllowed(operation) && (operation.equals("continue") || validBasis(reason, 512))));
            button("Cancel", () -> { pendingOperation = ""; renderDetails(); });
        }
        eligibility = () -> { restriction.setText(recoveryReason()); restriction.setVisibility(!recoveryEligible() || !detailsValue.optString("read_only_reason").isEmpty() || !recoveryAllowed("continue") || !recoveryAllowed("pause") || !recoveryAllowed("end") || !recoveryAllowed("check") || !recoveryAllowed("save_answer") ? View.VISIBLE : View.GONE); reason.setEnabled(!busy && recoveryEligible()); for (Runnable gate : gates) gate.run(); }; eligibility.run();
    }
    private void authorizations(JSONObject input) {
        if (!writable.getAsBoolean() && !input.optString("operation").equals("delegations")) return;
        request(input, page -> {
            reset();
            button("Back", () -> list(0));
            text(dialog.body, ui.t("Work authorizations"));
            button("Refresh", () -> authorizations(json("operation", "delegations")));
            text(dialog.body, ui.t("Account setting for ordinary delegation") + ": " + ui.t(page.optBoolean("auto_delegate") ? "On" : "Off"));
            String turn = page.optString("origin_turn"), mode = page.optString("mode");
            if (!turn.isEmpty()) {
                text(dialog.body, ui.t("Parent turn") + ": " + turn);
                text(dialog.body, ui.t("These limits apply to all new local and remote delegations until the turn ends. They cannot be relaxed during this turn. Running tasks are not stopped."));
                if (!mode.isEmpty()) text(dialog.body, ui.t(mode.equals("paused") ? "New delegations paused" : "Each delegation requires confirmation"));
                if (mode.isEmpty()) writeButton("Confirm each delegation", () -> authorizations(json("operation", "limit_delegation", "origin_turn", turn, "decision", "confirm_each")));
                if (!mode.equals("paused")) writeButton("Pause new delegations", () -> authorizations(json("operation", "limit_delegation", "origin_turn", turn, "decision", "paused")));
            }
            JSONArray entries = page.optJSONArray("items");
            if (entries == null || entries.length() == 0) text(dialog.body, ui.t("No temporary work authorizations"));
            for (int i = 0; entries != null && i < entries.length(); i++) {
                JSONObject entry = entries.optJSONObject(i); if (entry == null) continue;
                boolean revoked = entry.optLong("revoked_at") != 0;
                text(dialog.body, entry.optString("deliverable"));
                text(dialog.body, ui.t(revoked ? "Authorization revoked" : entry.optBoolean("active") ? "Active" : "Expired") + " · " + ui.t("Assignments authorized: {count}", "count", entry.optInt("uses")));
                String server = entry.optString("server");
                String serverLabel = server.isEmpty() || server.equals("local") ? ui.t("Local") : entry.optString("server_name", server) + " (" + server + ")";
                text(dialog.body, serverLabel + " · " + entry.optString("project_name") + " (" + entry.optString("project_id") + ") · " + entry.optString("workspace_id", ui.t("Project directory")));
                String effort = entry.optString("reasoning_effort");
                text(dialog.body, entry.optString("agent") + " · " + entry.optString("model", ui.t("Default")) + (effort.isEmpty() ? "" : " · " + effort) + " · " + entry.optString("permission_mode"));
                text(dialog.body, ui.t("Parent turn") + ": " + entry.optString("origin_turn"));
                text(dialog.body, entry.optString("work_id") + " · " + entry.optInt("spec_revision") + " / " + entry.optString("item_id") + " · " + entry.optInt("item_revision"));
                StringBuilder refs = new StringBuilder(entry.optString("input_digest"));
                JSONArray reports = entry.optJSONArray("dependency_report_ids");
                for (int j = 0; reports != null && j < reports.length(); j++) refs.append(" · ").append(reports.optString(j));
                text(dialog.body, ui.t("Approved inputs") + ": " + refs);
                if (!entry.optString("configuration_digest").isEmpty()) text(dialog.body, ui.t("Configuration digest") + ": " + entry.optString("configuration_digest"));
                if (!server.isEmpty() && !server.equals("local")) text(dialog.body, ui.t("Remote authorization applies only on the source host. Target permissions and configuration are rechecked before each delegation."));
                if (!revoked && !turn.isEmpty() && turn.equals(entry.optString("origin_turn"))) writeButton("Revoke work authorization", () -> authorizations(json("operation", "revoke_delegation", "approval_id", entry.optString("approval_id"))));
            }
            long next = page.optLong("next");
            if (next > 0) button("Load more", () -> authorizations(json("operation", "delegations", "after", next)));
        });
    }
    private static int bytes(String value) { return value.getBytes(StandardCharsets.UTF_8).length; }
    private static boolean validBasis(EditText view, int budget) {
        String value = view.getText().toString();
        return !value.trim().isEmpty() && bytes(value) <= budget;
    }
    private static String checkStatus(Spinner view, boolean manual) {
        int selected = view.getSelectedItemPosition();
        return selected == 0 ? "" : manual && selected == 1 ? "passed" : "failed";
    }
    private static boolean validChecks(List<Spinner> statuses, List<EditText> bases) {
        boolean any = false;
        for (int i = 0; i < statuses.size(); i++) {
            boolean selected = statuses.get(i).getSelectedItemPosition() > 0;
            if (!selected && bases.get(i).getText().length() == 0) continue;
            any = true;
            if (!selected || !validBasis(bases.get(i), 256)) return false;
        }
        return any;
    }
    private EditText input(String title, int max) {
        text(dialog.body, ui.t(title)); EditText view = new EditText(ui.context); view.setContentDescription(ui.t(title));
        dialog.body.addView(view);
        TextView budget = text(dialog.body, "");
        Runnable update = () -> {
            int remaining = max - bytes(view.getText().toString());
            String failure = remaining < 0 ? ui.t("meetings.labelTooLong", "count", max) : null;
            budget.setText(failure != null ? failure : ui.t("{count} UTF-8 bytes remaining", "count", remaining));
            view.setError(failure);
        };
        watch(view, update); update.run(); return view;
    }
    private void watch(EditText view, Runnable changed) {
        view.addTextChangedListener(new TextWatcher() {
            public void beforeTextChanged(CharSequence value,int start,int count,int after) {}
            public void onTextChanged(CharSequence value,int start,int before,int count) { changed.run(); }
            public void afterTextChanged(Editable value) {}
        });
    }
    private void mutate(JSONObject input, String id) {
        if (!writable.getAsBoolean()) return;
        String key = input.toString(); if (!key.equals(retryKey)) { retryKey=key; requestID=UUID.randomUUID().toString(); }
        NativeRemoteAgents.put(input,"request_id",requestID);
        request(input, result -> { retryKey=requestID=""; review(id); });
    }
    private static String evidenceLabel(String source) {
        if (source.equals("independent_review")) return "Independent review";
        return source.equals("host_verified") ? "Host verified" : source.equals("human_confirmed") ? "Human confirmed" : source.equals("verified") ? "Verified evidence" : "Unverified";
    }
    private void testContract(JSONObject test) {
        text(dialog.body, ui.t("Isolated JavaScript tests") + " · " + test.optString("path"));
        JSONArray files = test.optJSONArray("files");
        for (int i = 0; files != null && i < files.length(); i++) text(dialog.body, files.optString(i));
        text(dialog.body, ui.t("Input → expected output"));
        JSONArray cases = test.optJSONArray("cases");
        for (int i = 0; cases != null && i < cases.length(); i++) {
            JSONObject example = cases.optJSONObject(i); if (example == null) continue;
            text(dialog.body, ui.t("Case {number}", "number", i + 1) + ": " + JSONObject.quote(example.optString("input")) + " → " + JSONObject.quote(example.optString("expected")));
        }
    }
    private void testReceipt(JSONObject item, JSONObject test) {
        text(dialog.body, ui.t("Isolated JavaScript tests") + " · " + item.optString("state") + " · " + item.optString("host_check_id"));
        text(dialog.body, ui.t("Run approved by {name}", "name", item.optString("checked_by")) + " · " + test.optString("approval_id"));
        text(dialog.body, item.optString("environment") + " · " + test.optString("engine_digest"));
        JSONArray files = test.optJSONArray("artifacts");
        for (int i = 0; files != null && i < files.length(); i++) {
            JSONObject file = files.optJSONObject(i); if (file == null) continue;
            text(dialog.body, file.optString("path") + " · " + ui.t("Host artifact identity") + " · " + file.optString("content_digest"));
        }
        JSONArray cases = test.optJSONArray("cases");
        for (int i = 0; cases != null && i < cases.length(); i++) {
            JSONObject result = cases.optJSONObject(i); if (result == null) continue;
            String digest = result.optString("output_digest");
            text(dialog.body, ui.t("Case {number}", "number", result.optInt("index")) + " · " + result.optString("exit_status") + " · " + result.optString("status") + (digest.isEmpty() ? "" : " · " + digest));
        }
        if (!item.optString("result_ref").isEmpty()) text(dialog.body, ui.t("Digest") + ": " + item.optString("result_ref"));
    }
    private void commandReceipt(JSONObject item, JSONObject command) {
        text(dialog.body, ui.t("Isolated project command") + " · " + item.optString("state") + " · " + item.optString("host_check_id"));
        text(dialog.body, ui.t("Run approved by {name}", "name", item.optString("checked_by")) + " · " + command.optString("approval_id"));
        JSONObject spec = command.optJSONObject("spec");
        if (spec != null) { text(dialog.body, ui.t("Container image") + ": " + spec.optString("image")); text(dialog.body, String.valueOf(spec.optJSONArray("argv"))); }
        text(dialog.body, ui.t("Read-only candidate") + " · " + ui.t("File count") + ": " + command.optInt("file_count") + " · " + command.optInt("bytes"));
        text(dialog.body, ui.t("Digest") + ": " + command.optString("snapshot_digest"));
        text(dialog.body, item.optString("environment") + " · " + command.optString("runtime_digest"));
        if (!command.isNull("exit_code")) text(dialog.body, ui.t("Exit code") + ": " + command.optInt("exit_code"));
        text(dialog.body, ui.t("Output digest") + ": " + command.optString("output_digest") + " · " + command.optInt("output_bytes"));
        text(dialog.body, ui.t("Check stop confirmed") + ": " + ui.t(command.optBoolean("cleanup_confirmed") ? "On" : "Off"));
    }
    private void checkReadReceipt(JSONObject item) {
        text(dialog.body, item.optString("tool_id") + " · " + item.optString("reported_status") + " · " + item.optString("source") + " · " + ui.t("Unverified") + " · " + item.optString("check_read_id"));
        text(dialog.body, ui.t("Observed by {name}", "name", item.optString("read_by")) + " · " + item.optString("read_agent") + " · " + item.optString("read_turn"));
        JSONObject execution = item.optJSONObject("execution"), remote = item.optJSONObject("remote");
        if (execution != null) text(dialog.body, ui.t("Server") + ": " + execution.optString("server") + " · " + execution.optString("task_id") + " · " + execution.optString("turn_id"));
        List<String> source = new ArrayList<>();
        for (String field : new String[]{"source_agent", "source_chat", "source_session", "source_turn"}) if (!item.optString(field).isEmpty()) source.add(item.optString(field));
        text(dialog.body, String.join(" · ", source));
        if (remote != null) {
            text(dialog.body, ui.t("Work share") + ": " + remote.optString("share_id") + " · " + remote.optInt("share_revision"));
            text(dialog.body, ui.t("Snapshot digest") + ": " + remote.optString("snapshot_digest"));
        }
        if (!item.isNull("reported_exit_code")) text(dialog.body, ui.t("Exit code") + ": " + item.optInt("reported_exit_code"));
        text(dialog.body, ui.t("Digest") + ": " + item.optString("fingerprint"));
    }
    private void sourceInputVerification(JSONObject proof) {
        if (proof == null) return;
        text(dialog.body, ui.t("Source-host input verification") + ": " + proof.optString("candidate_id") + " · " + proof.optString("input_digest") + " · " + ui.t("Object count") + ": " + proof.optInt("object_count") + " · " + proof.optInt("bytes"));
    }
    private void reworkReceipt(JSONObject item) {
        text(dialog.body, ui.t(item.optBoolean("resolved") ? "Rework accepted" : "Rework remains unresolved") + " · " + item.optString("rework_id"));
        if (item.optBoolean("resolved") && item.optString("state").equals("accepted_unverified")) text(dialog.body, ui.t("Candidate accepted with unverified risk"));
        JSONObject cause = item.optJSONObject("cause"), target = item.optJSONObject("target");
        if (cause != null) {
            text(dialog.body, ui.t("Rejected candidate") + ": " + cause.optString("candidate_id") + " · " + cause.optString("acceptance_id"));
            JSONObject execution = cause.optJSONObject("execution");
            if (execution != null) text(dialog.body, ui.t("Rejected execution") + ": " + execution.optString("server") + " · " + execution.optString("task_id") + " · " + execution.optString("turn_id"));
            text(dialog.body, cause.optString("reason"));
            text(dialog.body, cause.optString("source") + " · " + cause.optString("decided_by"));
            if (!cause.optString("head").isEmpty()) text(dialog.body, "HEAD: " + cause.optString("head"));
            if (!cause.optString("tree").isEmpty()) text(dialog.body, ui.t("Git tree") + ": " + cause.optString("tree"));
            if (!cause.optString("digest").isEmpty()) text(dialog.body, ui.t("Digest") + ": " + cause.optString("digest"));
            JSONArray checks = cause.optJSONArray("required_checks");
            for (int i = 0; checks != null && i < checks.length(); i++) {
                JSONObject check = checks.optJSONObject(i); if (check == null) continue;
                text(dialog.body, check.optString("check_id") + " · " + check.optString("status") + " · " + check.optString("source") + " · " + check.optString("evidence_id"));
            }
        }
        if (target != null) {
            text(dialog.body, ui.t("Replacement execution") + ": " + target.optString("task_id") + " · " + target.optString("turn_id"));
            if (!target.optString("server").isEmpty()) text(dialog.body, ui.t("Replacement execution") + " · " + ui.t("Server") + ": " + target.optString("server"));
        }
        text(dialog.body, ui.t("Explicit replacement recorded") + ": " + ui.t(item.optBoolean("replacement_recorded") ? "On" : "Off"));
    }
    private void history(String id, String kind, JSONObject page) {
        if (page == null) return;
        JSONArray items = page.optJSONArray("items");
        if (items != null) for (int i = 0; i < items.length(); i++) {
            JSONObject item = items.optJSONObject(i); if (item == null) continue;
            JSONObject request = item.optJSONObject("request");
            if (kind.equals("check_reads")) {
                checkReadReceipt(item);
            } else if (kind.equals("host_checks")) {
                JSONObject test = item.optJSONObject("test"), command = item.optJSONObject("command");
                text(dialog.body, (request == null ? "" : request.optString("check_id")) + " · " + item.optString("status") + " · " + ui.t(evidenceLabel(item.optString("source"))) + (test == null && command == null ? " · " + item.optString("checked_by") : ""));
                if (command != null) commandReceipt(item, command);
                else if (test != null) testReceipt(item, test);
                else text(dialog.body, (item.optString("verifier").equals("git_tree_integrity") ? ui.t("Git tree integrity (not tests)") : item.optString("verifier")) + " · " + item.optString("result_ref"));
                sourceInputVerification(item.optJSONObject("remote_inputs"));
                if (!item.optString("reason").isEmpty()) text(dialog.body, item.optString("reason"));
            } else if (kind.equals("independent_reviews")) {
                text(dialog.body, (request == null ? "" : request.optString("check_id")) + " · " + item.optString("state") + " · " + item.optString("status") + " · " + ui.t(evidenceLabel(item.optString("source"))) + " · " + item.optString("review_id"));
                List<String> execution = new ArrayList<>();
                for (String field : new String[]{"reviewer", "model", "receiver", "native_session", "native_turn"}) {
                    if (!item.optString(field).isEmpty()) execution.add(item.optString(field));
                }
                text(dialog.body, String.join(" · ", execution));
                if (!item.optString("basis").isEmpty()) text(dialog.body, item.optString("basis"));
                if (!item.optString("reason").isEmpty()) text(dialog.body, item.optString("reason"));
                sourceInputVerification(item.optJSONObject("remote_inputs"));
                text(dialog.body, ui.t("Review input digest") + ": " + item.optString("input_digest"));
                if (!item.optString("result_digest").isEmpty()) text(dialog.body, ui.t("Review result digest") + ": " + item.optString("result_digest"));
                JSONArray artifacts = item.optJSONArray("artifacts");
                if (artifacts != null) for (int j = 0; j < artifacts.length(); j++) {
                    JSONObject file = artifacts.optJSONObject(j); if (file == null) continue;
                    String source = file.optString("source");
                    text(dialog.body, file.optString("path") + " · " + (source.equals("host_artifact_identity") ? ui.t("Host artifact identity") : source) + " · " + file.optString("content_digest"));
                }
            } else if (kind.equals("reworks")) {
                reworkReceipt(item);
            } else if (kind.equals("confirmations")) {
                text(dialog.body, item.optString("source") + " · " + item.optString("confirmed_by"));
                JSONArray checks = request == null ? null : request.optJSONArray("checks");
                if (checks != null) for (int j = 0; j < checks.length(); j++) { JSONObject check = checks.optJSONObject(j); if (check != null) text(dialog.body, check.optString("check_id") + " · " + check.optString("status") + ": " + check.optString("basis")); }
            } else text(dialog.body, (request == null ? "" : request.optString("decision") + " · " + request.optString("reason")) + " · " + item.optString("source") + " · " + item.optString("decided_by") + " · " + ui.t(item.optBoolean("current") ? "Current submission" : "Expired submission"));
        }
        long next = page.optLong("next");
        if (next > 0) {
            final Button[] more = new Button[1];
            more[0] = button(ui.t("Load more") + " · " + ui.t(kind.equals("reworks") ? "Rework handoffs" : kind.equals("check_reads") ? "Native check read receipts" : kind.equals("host_checks") ? "Host check evidence" : kind.equals("independent_reviews") ? "Independent review evidence" : kind.equals("confirmations") ? "Verification basis" : "Decision basis"), () -> request(json("operation", kind, "submission_id", id, "after", next), result -> {
                dialog.body.removeView(more[0]); buttons.remove(more[0]); history(id, kind, result);
            }));
        }
    }
    private void candidateIdentity(JSONObject candidate) {
        JSONObject request = candidate.optJSONObject("request");
        String kind = request == null ? "" : request.optString("kind");
        String label = switch (kind) {
            case "git_commit" -> ui.t("Git commit");
            case "git_worktree" -> ui.t("Git worktree");
            case "files" -> ui.t("Files");
            default -> "";
        };
        text(dialog.body, ui.t("Candidate") + ": " + candidate.optString("candidate_id") + (label.isEmpty() ? "" : " · " + label));
        JSONObject remote = candidate.optJSONObject("remote");
        if (remote != null) {
            JSONObject execution = request == null ? null : request.optJSONObject("execution");
            text(dialog.body, ui.t("Server") + ": " + (execution == null ? "" : execution.optString("server")));
            text(dialog.body, ui.t("Work share") + ": " + remote.optString("share_id") + " · " + remote.optInt("share_revision"));
            text(dialog.body, ui.t("Snapshot digest") + ": " + remote.optString("snapshot_digest"));
            text(dialog.body, ui.t("Remote identity alone does not verify checks. Source-host checks must verify the exact immutable inputs."));
        }
        if (!candidate.optString("head").isEmpty()) text(dialog.body, "HEAD: " + candidate.optString("head"));
        if (!candidate.optString("tree").isEmpty()) text(dialog.body, ui.t("Git tree") + ": " + candidate.optString("tree"));
        if (!candidate.optString("digest").isEmpty()) text(dialog.body, ui.t("Digest") + ": " + candidate.optString("digest"));
        if (!kind.equals("git_commit") && !candidate.isNull("file_count")) text(dialog.body, ui.t("File count") + ": " + candidate.optInt("file_count"));
        JSONArray paths = request == null ? null : request.optJSONArray("paths");
        for (int i = 0; paths != null && i < paths.length(); i++) text(dialog.body, paths.optString(i));
    }
    private void review(String id) {
        request(json("operation","review","submission_id",id), value -> {
            reset(); button("Back", () -> { if (detailsValue != null) renderDetails(); else list(0); });
            JSONObject spec=value.optJSONObject("spec"), candidate=value.optJSONObject("candidate"), review=value.optJSONObject("review");
            if(spec==null || candidate==null || review==null) return;
            text(dialog.body,spec.optString("goal")); text(dialog.body,spec.optString("acceptance"));
            candidateIdentity(candidate);
            text(dialog.body,ui.t(review.optBoolean("current")?"Current submission":"Expired submission")+" · "+ui.t(evidenceLabel(review.optString("verification"))));
            String state = value.optString("acceptance_state");
            String stateLabel = state.equals("pending_acceptance") ? "Pending acceptance" : state.equals("rework") ? "Rework required" : state.equals("accepted") ? "Candidate accepted" : state.equals("accepted_unverified") ? "Candidate accepted with unverified risk" : state.equals("expired_submission") ? "Expired submission" : state;
            if (!stateLabel.isEmpty()) text(dialog.body, ui.t(stateLabel));
            if (value.optBoolean("handed_back")) text(dialog.body, ui.t("The turn ended without completing acceptance. You can take over here; no execution was restarted."));
            JSONArray reasons=review.optJSONArray("reasons");if(reasons!=null)for(int i=0;i<reasons.length();i++)text(dialog.body,reasons.optString(i));
            text(dialog.body,ui.t("Confirm checks against this exact candidate. Confirmation does not run tools."));
            JSONArray checks=review.optJSONArray("required_checks");if(checks==null)checks=new JSONArray();
            if(checks.length()==0)text(dialog.body,ui.t("Required check contract is missing"));
            List<String> ids=new ArrayList<>();List<Spinner> statuses=new ArrayList<>();List<EditText> bases=new ArrayList<>();List<Boolean> manuals=new ArrayList<>();
            for(int i=0;i<checks.length();i++) {
                JSONObject check=checks.optJSONObject(i);if(check==null)continue;
                text(dialog.body,check.optString("description")+" · "+check.optString("check_id")+" · "+check.optString("status")+" "+check.optString("confirmed_by"));
                if (check.optString("verifier").equals("git_tree_integrity")) text(dialog.body,ui.t("Git tree integrity (not tests)"));
                JSONObject command = check.optJSONObject("command");
                if (command != null) { text(dialog.body, ui.t("Isolated project command")); text(dialog.body, ui.t("Container image") + ": " + command.optString("image")); text(dialog.body, String.valueOf(command.optJSONArray("argv"))); }
                if (check.optJSONObject("test") != null) testContract(check.optJSONObject("test"));
                if (check.optString("verifier").equals("independent_content_review")) {
                    text(dialog.body, ui.t("Content review (not tests)"));
                    JSONArray paths = check.optJSONArray("review_paths");
                    if (paths != null) for (int j = 0; j < paths.length(); j++) text(dialog.body, paths.optString(j));
                }
                if (!check.optString("source").isEmpty()) text(dialog.body,ui.t(evidenceLabel(check.optString("source")))+" · "+check.optString("evidence_id"));
                JSONArray sources=check.optJSONArray("sources");boolean manual=false;if(sources!=null)for(int j=0;j<sources.length();j++)manual|=sources.optString(j).equals("human_confirmed");
                Spinner status=new Spinner(ui.context);status.setContentDescription(ui.t("Check result"));
                status.setAdapter(new ArrayAdapter<>(ui.context,android.R.layout.simple_spinner_dropdown_item,manual ? new String[]{"—",ui.t("Passed"),ui.t("Failed")} : new String[]{"—",ui.t("Failed")}));
                manuals.add(manual);
                status.setEnabled(review.optBoolean("current"));
                dialog.body.addView(status);ids.add(check.optString("check_id"));statuses.add(status);
                EditText checkBasis = input("Verification basis",256); checkBasis.setEnabled(review.optBoolean("current")); bases.add(checkBasis);
            }
            if(!ids.isEmpty())text(dialog.body,ui.t("Choose a result and enter a verification basis for each check you started. Unfilled checks are not submitted."));
            Button record=button("Record check confirmation", () -> {
                if(!review.optBoolean("current") || !validChecks(statuses,bases))return;
                JSONArray observed=new JSONArray();
                for(int i=0;i<ids.size();i++)if(statuses.get(i).getSelectedItemPosition()>0)observed.put(json("check_id",ids.get(i),"status",checkStatus(statuses.get(i),manuals.get(i)),"basis",bases.get(i).getText().toString()));
                mutate(json("operation","confirm_checks","submission_id",id,"review_version",review.optString("review_version"),"checks",observed),id);
            });
            EditText basis=input("Decision basis",512);
            CheckBox risk=new CheckBox(ui.context);risk.setText(ui.t("I accept the unverified candidate risk. Required checks and known failures cannot be skipped."));
            if(!review.optBoolean("ordinary_eligible"))dialog.body.addView(risk);
            Button reject=button("Request rework",()->mutate(json("operation","decide","submission_id",id,"review_version",review.optString("review_version"),"decision","reject","reason",basis.getText().toString()),id));
            Button accept=button("Accept candidate",()->{
                boolean ordinary=review.optBoolean("ordinary_eligible");JSONObject decision=json("operation","decide","submission_id",id,"review_version",review.optString("review_version"),"decision",ordinary?"accept":"accept_unverified","reason",basis.getText().toString());
                if(!ordinary)NativeRemoteAgents.put(decision,"accept_unverified_risk",true);mutate(decision,id);
            });
            Runnable enable=()->{
                record.setEnabled(!busy && writable.getAsBoolean() && review.optBoolean("current") && validChecks(statuses,bases));
                reject.setEnabled(!busy && writable.getAsBoolean() && review.optBoolean("current") && validBasis(basis,512));
                accept.setEnabled(!busy && writable.getAsBoolean() && review.optBoolean("human_eligible") && validBasis(basis,512) && (review.optBoolean("ordinary_eligible") || risk.isChecked()));
            };
            watch(basis,enable);for(EditText view:bases)watch(view,enable);risk.setOnCheckedChangeListener((view,checked)->enable.run());
            for(Spinner status:statuses)status.setOnItemSelectedListener(new android.widget.AdapterView.OnItemSelectedListener(){public void onItemSelected(android.widget.AdapterView<?> parent,View view,int position,long item){enable.run();}public void onNothingSelected(android.widget.AdapterView<?> parent){enable.run();}});
            eligibility=enable; enable.run();button("Refresh",()->review(id));
            JSONObject reads = value.optJSONObject("check_reads");
            if (reads != null && reads.optJSONArray("items") != null && reads.optJSONArray("items").length() > 0) {
                text(dialog.body, ui.t("Native check read receipts"));
                text(dialog.body, ui.t("Native output reads do not verify this candidate or satisfy required checks."));
            }
            history(id, "check_reads", reads);
            JSONObject hostChecks=value.optJSONObject("host_checks");
            if(hostChecks!=null && hostChecks.optJSONArray("items")!=null && hostChecks.optJSONArray("items").length()>0)text(dialog.body,ui.t("Host check evidence"));
            history(id, "host_checks", hostChecks);
            JSONObject reviews = value.optJSONObject("independent_reviews");
            if (reviews != null && reviews.optJSONArray("items") != null && reviews.optJSONArray("items").length() > 0) text(dialog.body, ui.t("Independent review evidence"));
            history(id, "independent_reviews", reviews);
            JSONObject reworks = value.optJSONObject("reworks");
            if (reworks != null && reworks.optJSONArray("items") != null && reworks.optJSONArray("items").length() > 0) text(dialog.body, ui.t("Rework handoffs"));
            history(id, "reworks", reworks);
            history(id, "confirmations", value.optJSONObject("confirmations"));
            history(id, "decisions", value.optJSONObject("decisions"));
        });
    }
}
