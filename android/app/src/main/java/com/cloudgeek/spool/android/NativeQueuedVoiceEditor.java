package com.cloudgeek.spool.android;

import android.net.Uri;
import android.text.Editable;
import android.text.InputFilter;
import android.text.InputType;
import android.text.TextUtils;
import android.text.TextWatcher;
import android.view.Gravity;
import android.view.View;
import android.widget.Button;
import android.widget.EditText;
import android.widget.LinearLayout;
import android.widget.TextView;
import java.util.LinkedHashMap;
import java.util.Map;
import org.json.JSONArray;
import org.json.JSONObject;

/** Keeps transcript and card selection local until one in-place queue edit succeeds. */
final class NativeQueuedVoiceEditor extends NativeDialog {
    interface Save { void submit(String message, JSONArray itemIDs); }

    private final EditText input, search;
    private final LinearLayout selected, picker, results;
    private final Button cancel, save, searchButton;
    private final String project;
    private final NativeFileBrowser.Read readBoard;
    private final Map<String, JSONObject> references = new LinkedHashMap<>();
    private boolean loading = true, saving, canSelect, selectionEdited;
    private int searchGeneration;

    NativeQueuedVoiceEditor(NativeUi parent, String project, JSONObject queued, NativeFileBrowser.Read readBoard, Save submit) {
        super(parent, parent.t("Edit message"), parent.t("Close"));
        NativeUi ui = this.ui;
        this.project = project;
        this.readBoard = readBoard;
        JSONArray ids = queued.optJSONArray("kanban_item_ids");
        if (ids != null) for (int i = 0; i < ids.length(); i++) {
            String id = ids.optString(i);
            if (!id.isEmpty()) references.put(id, new JSONObject());
        }
        input = NativeDomainPresentation.find(ui).field(ui.t("Message"), false);
        input.setId(View.generateViewId());
        input.setSingleLine(false);
        input.setInputType(InputType.TYPE_CLASS_TEXT | InputType.TYPE_TEXT_FLAG_MULTI_LINE | InputType.TYPE_TEXT_FLAG_CAP_SENTENCES);
        input.setFilters(new InputFilter[] {new InputFilter.LengthFilter(128 * 1024)});
        input.setGravity(Gravity.TOP | Gravity.START);
        input.setMinLines(4); input.setMaxLines(8);
        setMessage(queued.optString("message"));
        TextView label = NativeDomainPresentation.find(ui).label(ui.t("Message"), "text.label"); label.setLabelFor(input.getId());
        body.addView(label);
        LinearLayout.LayoutParams inputParams = new LinearLayout.LayoutParams(-1, -2);
        inputParams.topMargin = ui.dp(6); inputParams.bottomMargin = ui.dp(8);
        body.addView(input, inputParams);
        selected = ui.column();
        selected.setContentDescription(ui.t("Threads"));
        body.addView(selected);
        searchButton = NativeDomainPresentation.find(ui).quiet(ui.t("Search threads"), this::toggleSearch);
        body.addView(searchButton);
        picker = ui.column(); picker.setVisibility(View.GONE);
        body.addView(picker);
        search = NativeDomainPresentation.find(ui).field(ui.t("Search threads"), false);
        search.setContentDescription(ui.t("Search threads"));
        picker.addView(search);
        results = ui.column(); picker.addView(results);
        search.addTextChangedListener(new TextWatcher() {
            @Override public void beforeTextChanged(CharSequence s, int start, int count, int after) {}
            @Override public void onTextChanged(CharSequence s, int start, int before, int count) { queueSearch(); }
            @Override public void afterTextChanged(Editable value) {}
        });
        cancel = NativeDomainPresentation.find(ui).quiet(ui.t("Cancel"), this::dismiss);
        save = NativeDomainPresentation.find(ui).button(ui.t("Save"), true, () -> {
            if (!loading && !saving) submit.submit(input.getText().toString(), selectionEdited ? new JSONArray(references.keySet()) : null);
        });
        actions.addView(cancel); actions.addView(save);
        renderReferences();
    }

    @Override public void show() { super.show(); input.requestFocus(); }

    private void setMessage(String message) { input.setText(message); input.setSelection(input.length()); }

    void draft(JSONObject draft, String originalMessage) {
        if (input.getText().toString().equals(originalMessage)) setMessage(draft.optString("message", originalMessage));
        canSelect = draft.optBoolean("can_select");
        references.clear();
        JSONArray items = draft.optJSONArray("items");
        if (items != null) for (int i = 0; i < items.length(); i++) {
            JSONObject item = items.optJSONObject(i);
            if (item != null && !item.optString("id").isEmpty()) references.put(item.optString("id"), item);
        }
        loading = false;
        renderReferences();
    }

    void draftFailed(String message) { loading = false; renderReferences(); fail(message); }

    private String label(String id, JSONObject item) {
        int number = item.optInt("number");
        return number > 0 ? "#" + number : id;
    }

    private String title(String id, JSONObject item) {
        String title = item.optString("title");
        return label(id, item) + (title.isEmpty() ? "" : " " + title)
                + (item.optBoolean("unavailable") ? " (" + ui.t("Unavailable") + ")" : "");
    }

    private void renderReferences() {
        selected.removeAllViews();
        selected.setVisibility(references.isEmpty() ? View.GONE : View.VISIBLE);
        references.forEach((id, item) -> {
            LinearLayout row = ui.row();
            row.setPadding(ui.dp(8), ui.dp(3), ui.dp(3), ui.dp(3)); NativeDomainPresentation.find(ui).padding(row, 3, 3);
            row.setBackground(ui.shape(ui.soft, 6, ui.line)); NativeDomainPresentation.find(ui).paint(row, next -> row.setBackground(ui.shape(new WebPalette(next.dark).soft, NativeDomainPresentation.find(ui).corner(next, 6), new WebPalette(next.dark).line)));
            row.addView(ui.decorativeIcon("hash", 14), new LinearLayout.LayoutParams(ui.dp(14), ui.dp(14)));
            String title = title(id, item);
            TextView label = NativeDomainPresentation.find(ui).label(title, "text.secondary");
            label.setSingleLine(true); label.setEllipsize(TextUtils.TruncateAt.END); label.setTooltipText(title);
            LinearLayout.LayoutParams labelParams = new LinearLayout.LayoutParams(0, -2, 1);
            labelParams.setMarginStart(ui.dp(5)); row.addView(label, labelParams);
            View remove = ui.icon("close", 12, ui.t("Remove reference to {thread}", "thread", label(id, item)), () -> {
                references.remove(id); selectionEdited = true;
                renderReferences();
                if (picker.getVisibility() == View.VISIBLE) queueSearch();
            });
            remove.setEnabled(!saving && !loading); row.addView(remove);
            LinearLayout.LayoutParams rowParams = new LinearLayout.LayoutParams(-1, -2);
            rowParams.bottomMargin = ui.dp(5); selected.addView(row, rowParams);
        });
        searchButton.setVisibility(canSelect && !project.isEmpty() ? View.VISIBLE : View.GONE);
        searchButton.setEnabled(!saving);
        save.setEnabled(!saving && !loading);
    }

    private void toggleSearch() {
        if (picker.getVisibility() == View.VISIBLE) {
            picker.setVisibility(View.GONE); searchGeneration++; searchButton.requestFocus();
        } else {
            picker.setVisibility(View.VISIBLE); search.requestFocus(); queueSearch();
        }
    }

    private void queueSearch() {
        if (picker.getVisibility() != View.VISIBLE) return;
        int request = ++searchGeneration;
        results.removeAllViews(); showSearchStatus(ui.t("Loading…"));
        search.postDelayed(() -> {
            if (isShowing() && request == searchGeneration) search(request, "");
        }, 180);
    }

    private void showSearchStatus(String text) {
        TextView status = NativeDomainPresentation.find(ui).label(text, "text.secondary");
        status.setAccessibilityLiveRegion(View.ACCESSIBILITY_LIVE_REGION_POLITE);
        results.addView(status);
    }

    private void search(int request, String after) {
        String path = NativeKanbanNavigation.path(project) + "&search=" + Uri.encode(search.getText().toString().trim());
        if (!after.isEmpty()) path += "&after=" + Uri.encode(after);
        readBoard.read(path, (value, failure) -> {
            if (!isShowing() || request != searchGeneration) return;
            if (after.isEmpty()) results.removeAllViews();
            if (failure != null || value == null) {
                showSearchStatus(failure == null ? ui.t("Request failed") : failure.getMessage());
                return;
            }
            JSONArray items = value.optJSONArray("items");
            if (items == null || items.length() == 0) showSearchStatus(ui.t("No matching threads"));
            else for (int i = 0; i < items.length(); i++) {
                JSONObject item = items.optJSONObject(i);
                if (item == null || item.optString("id").isEmpty()) continue;
                String id = item.optString("id");
                Button button = NativeDomainPresentation.find(ui).quiet(title(id, item), () -> {
                    references.put(id, item); selectionEdited = true;
                    toggleSearch(); renderReferences();
                });
                ui.setButtonIcon(button, "hash");
                button.setGravity(Gravity.CENTER_VERTICAL | Gravity.START);
                button.setEnabled(!saving && !references.containsKey(id));
                results.addView(button);
            }
            String next = value.optString("next_cursor");
            if (!next.isEmpty() && !next.equals(after)) {
                Button more = NativeDomainPresentation.find(ui).quiet(ui.t("Show more"), () -> {});
                more.setEnabled(!saving);
                more.setOnClickListener(view -> { results.removeView(more); search(request, next); });
                results.addView(more);
            }
        });
    }

    void saving(boolean value) {
        saving = value;
        lock(value); cancel.setEnabled(!value); input.setEnabled(!value); search.setEnabled(!value);
        picker.setVisibility(View.GONE); searchGeneration++;
        renderReferences();
        if (value) error.setVisibility(View.GONE);
    }

    void fail(String message) { error.setText(message); error.setVisibility(View.VISIBLE); }
}
