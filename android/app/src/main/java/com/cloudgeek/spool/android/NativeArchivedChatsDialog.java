package com.cloudgeek.spool.android;

import android.view.View;
import android.widget.Button;
import android.widget.LinearLayout;
import java.util.function.Consumer;
import org.json.JSONArray;
import org.json.JSONObject;

/** 仅浏览归档元信息，不进入已归档聊天的普通路由。 */
final class NativeArchivedChatsDialog extends NativeDialog {
    interface Actions {
        default boolean canRestore(JSONObject chat) { return true; }
        void read(Consumer<JSONArray> done, Consumer<Exception> failed);
        void restore(JSONObject chat, Consumer<Exception> done);
    }
    private final Actions calls;
    private JSONArray chats = new JSONArray();
    private boolean pending;
    private String pendingID = "";
    private int requestEpoch;
    private final Button retry;
    NativeArchivedChatsDialog(NativeUi parent, String projectName, Actions calls) {
        super(parent, parent.t("Archived chats") + " · " + projectName, parent.t("Cancel"));
        NativeUi ui = this.ui;
        this.calls = calls;
        retry = NativeDomainPresentation.find(ui).quiet(ui.t("Retry"), this::load);
        actions.addView(retry); retry.setVisibility(View.GONE);
    }
    @Override public void show() { reset(); super.show(); load(); }
    @Override public void dismiss() { reset(); super.dismiss(); }
    private void clearPending() { pending = false; pendingID = ""; lock(false); }
    private void reset() {
        ++requestEpoch; clearPending(); chats = new JSONArray();
        body.removeAllViews(); error.setVisibility(View.GONE); retry.setVisibility(View.GONE);
    }
    private boolean current(int request) { return isShowing() && request == requestEpoch; }
    private void load() {
        if (pending || !isShowing()) return;
        final int request = ++requestEpoch;
        clearPending(); error.setVisibility(View.GONE); retry.setVisibility(View.GONE);
        body.removeAllViews(); body.addView(NativeDomainPresentation.find(ui).label(ui.t("Loading…"), "text.secondary"));
        calls.read(result -> {
            if (!current(request)) return;
            ++requestEpoch; chats = result == null ? new JSONArray() : result; render();
        }, failure -> {
            if (!current(request)) return;
            ++requestEpoch; clearPending(); chats = new JSONArray();
            body.removeAllViews(); failed(failure, "Could not load archived chats");
        });
    }
    private void failed(Exception failure, String fallback) {
        error.setText(failure == null || failure.getMessage() == null ? ui.t(fallback) : failure.getMessage());
        error.setVisibility(View.VISIBLE); retry.setVisibility(View.VISIBLE);
    }
    private void render() {
        body.removeAllViews();
        if (chats.length() == 0) body.addView(NativeDomainPresentation.find(ui).label(ui.t("No archived chats"), "text.secondary"));
        for (int i = 0; i < chats.length(); i++) {
            JSONObject chat = chats.optJSONObject(i);
            if (chat == null || !chat.optBoolean("archived") || !"deepseek-harness".equals(chat.optString("backend"))) continue;
            LinearLayout row = ui.row();
            String title = chat.optString("title"); if (title.isEmpty()) title = ui.t("New chat");
            row.addView(NativeDomainPresentation.find(ui).label(title, "text.ui"), new LinearLayout.LayoutParams(0, -2, 1));
            Button restore = NativeDomainPresentation.find(ui).quiet(ui.t(pending && chat.optString("id").equals(pendingID) ? "Restoring…" : "Restore chat"), () -> restore(chat));
            restore.setContentDescription(ui.t("Restore chat") + ": " + title);
            ui.setButtonIcon(restore, "refresh", 15, false); restore.setEnabled(!pending && chat.optBoolean("can_control") && calls.canRestore(chat));
            row.addView(restore); body.addView(row, new LinearLayout.LayoutParams(-1, -2));
        }
    }
    private void restore(JSONObject chat) {
        if (pending || !isShowing() || chat == null || !chat.optBoolean("can_control") || !calls.canRestore(chat)) return;
        final int request = ++requestEpoch;
        pending = true; pendingID = chat.optString("id"); lock(true); error.setVisibility(View.GONE); retry.setVisibility(View.GONE); render();
        calls.restore(chat, failure -> {
            if (!current(request)) return;
            ++requestEpoch; clearPending();
            if (failure == null) {
                JSONArray remaining = new JSONArray();
                for (int i = 0; i < chats.length(); i++) {
                    JSONObject candidate = chats.optJSONObject(i);
                    if (candidate != null && !chat.optString("id").equals(candidate.optString("id"))) remaining.put(candidate);
                }
                chats = remaining;
            }
            render();
            if (failure != null) failed(failure, "Could not restore chat");
        });
    }
}
