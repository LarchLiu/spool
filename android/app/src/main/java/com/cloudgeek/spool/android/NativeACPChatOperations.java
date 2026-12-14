package com.cloudgeek.spool.android;

import android.net.Uri;
import android.view.View;
import android.widget.Button;
import android.widget.LinearLayout;
import android.widget.TextView;
import java.util.function.BooleanSupplier;
import java.util.function.Consumer;
import org.json.JSONArray;
import org.json.JSONObject;

/** ACP whole-conversation fork dialog. Transport and selection authorization belong to the Activity. */
final class NativeACPChatOperations extends NativeDialog {
    interface Writer {
        Runnable write(String path, JSONObject body, Consumer<JSONObject> done, Consumer<Exception> failed);
    }
    final Button cancel, submit;
    private final Writer writer;
    private final Consumer<JSONObject> saved;
    private final BooleanSupplier current;
    private final String path, backend;
    private Runnable cancellation;
    private int revision;
    private boolean saving;

    NativeACPChatOperations(NativeUi ui, JSONObject chat, Writer writer,
            Consumer<JSONObject> saved, BooleanSupplier current) {
        super(ui, ui.t("Fork conversation"), ui.t("Cancel"));
        this.writer = writer; this.saved = saved; this.current = current;
        path = "/chats/" + Uri.encode(chat.optString("id")) + "/fork";
        backend = chat.optString("backend");
        TextView explanation = ui.text(ui.t("Create an independent conversation with the complete history?"), 13, ui.muted);
        ui.normalFallbackLineSpacing(explanation); body.addView(explanation); body.addView(ui.space(20));
        cancel = ui.quietButton(ui.t("Cancel"), this::dismiss);
        submit = ui.button(ui.t("Fork conversation"), true, this::save);
        for (Button button : new Button[] {cancel, submit}) {
            button.setMinHeight(ui.dp(48)); button.setMaxLines(2);
            actions.addView(button, new LinearLayout.LayoutParams(0, -2, 1));
        }
        ((LinearLayout.LayoutParams) submit.getLayoutParams()).setMarginStart(ui.dp(8));
        bind();
    }

    static boolean canRename(JSONObject chat) { return allowed(chat, "rename"); }
    static boolean canFork(JSONObject chat, boolean canCreate) { return canCreate && allowed(chat, "fork"); }

    private static boolean allowed(JSONObject chat, String capability) {
        return chat != null && NativeAgentPresentation.isACP(chat.optString("backend"))
                && !chat.optBoolean("local_session") && !"local".equals(chat.optString("origin_kind"))
                && !chat.optBoolean("automation_chat") && chat.optString("project_plugin").isEmpty()
                && NativeChatState.canEdit(chat) && NativeAgentPresentation.control(chat, capability);
    }

    static boolean idle(JSONObject chat) {
        JSONArray queue = chat == null ? null : chat.optJSONArray("queued_messages");
        return chat != null && !"running".equals(chat.optString("status")) && !NativeChatState.hasRunningTurn(chat)
                && (queue == null || queue.length() == 0);
    }

    @Override public void show() {
        super.show(); cancel.setFocusableInTouchMode(true); cancel.requestFocus();
    }

    @Override public void dismiss() { stop(); super.dismiss(); }

    private void stop() {
        revision++;
        if (cancellation != null) cancellation.run();
        cancellation = null; saving = false;
    }

    private boolean accepts(int token) { return token == revision && isShowing() && current.getAsBoolean(); }

    private void bind() {
        lock(saving); cancel.setEnabled(!saving);
        submit.setText(ui.t(saving ? "Saving…" : "Fork conversation"));
        submit.setEnabled(!saving);
    }

    private void save() {
        if (saving || !isShowing()) return;
        if (!current.getAsBoolean()) { fail(new java.io.IOException(ui.t("Chat session changed. Try again."))); return; }
        final JSONObject request = NativeChatState.put(new JSONObject(), "backend", backend);
        stop(); final int token = revision; saving = true; error.setVisibility(View.GONE); bind();
        cancellation = writer.write(path, request, snapshot -> {
            if (!accepts(token)) return;
            saving = false; cancellation = null; saved.accept(snapshot); dismiss();
        }, failure -> {
            if (!accepts(token)) return;
            saving = false; cancellation = null; fail(failure); bind();
        });
    }

    private void fail(Exception failure) { error.setText(failure.getMessage()); error.setVisibility(View.VISIBLE); }
}
