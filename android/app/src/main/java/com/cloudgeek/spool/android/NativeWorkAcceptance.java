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
import java.util.UUID;
import org.json.JSONArray;
import org.json.JSONObject;

/** 仅供真实人工确认候选；不启动 Agent，也不调用原生工具。 */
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
    private Runnable eligibility = () -> {};

    NativeWorkAcceptance(NativeUi ui, NativeRemoteAgents.Host host, String origin) {
        this.ui = ui; this.host = host; this.origin = origin;
    }
    void show() {
        dialog = new NativeDialog(ui, ui.t("Work acceptance"), ui.t("Close"));
        dialog.setOnDismissListener(ignored -> active = false);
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
    private void reset() {
        eligibility = () -> {}; more = null; buttons.clear(); dialog.body.removeAllViews(); error = NativeDomainPresentation.find(ui).label("", "text.ui"); dialog.body.addView(error);
    }
    private void request(JSONObject input, java.util.function.Consumer<JSONObject> done) {
        if (!active || busy) return;
        NativeRemoteAgents.put(input, "origin_chat", origin); busy = true;
        for (Button view : buttons) view.setEnabled(false);
        host.work(input, value -> {
            if (!active) return;
            busy = false;
            for (Button view : buttons) view.setEnabled(true); eligibility.run();
            done.accept(value instanceof JSONObject ? (JSONObject) value : new JSONObject());
        }, failure -> {
            if (!active) return;
            busy = false; for (Button view : buttons) view.setEnabled(true); eligibility.run();
            if (error != null) error.setText(failure.getMessage());
        });
    }
    private void list(long after) {
        JSONObject input = json("operation", "list"); if (after > 0) NativeRemoteAgents.put(input, "after", after);
        request(input, page -> {
            if (after == 0) reset();
            else if (more != null) { dialog.body.removeView(more); buttons.remove(more); more = null; }
            JSONArray values = page.optJSONArray("items"); if (values == null) values = new JSONArray();
            if (values.length() == 0 && after == 0) text(dialog.body, ui.t("No submitted candidates"));
            for (int i=0;i<values.length();i++) {
                JSONObject submission = values.optJSONObject(i); if (submission == null) continue;
                Button view = NativeDomainPresentation.find(ui).button(submission.optString("item_id") + " · " + submission.optInt("item_revision") + " · " + (submission.optJSONObject("request") == null ? "" : submission.optJSONObject("request").optString("candidate_id")), false,
                        () -> review(submission.optString("submission_id")));
                buttons.add(view); dialog.body.addView(view);
            }
            long next = page.optLong("next"); if (next > 0) more = button("Load more", () -> list(next));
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
        String key = input.toString(); if (!key.equals(retryKey)) { retryKey=key; requestID=UUID.randomUUID().toString(); }
        NativeRemoteAgents.put(input,"request_id",requestID);
        request(input, result -> { retryKey=requestID=""; review(id); });
    }
    private void history(String id, String kind, JSONObject page) {
        if (page == null) return;
        JSONArray items = page.optJSONArray("items");
        if (items != null) for (int i = 0; i < items.length(); i++) {
            JSONObject item = items.optJSONObject(i); if (item == null) continue;
            JSONObject request = item.optJSONObject("request");
            if (kind.equals("confirmations")) {
                text(dialog.body, item.optString("source") + " · " + item.optString("confirmed_by"));
                JSONArray checks = request == null ? null : request.optJSONArray("checks");
                if (checks != null) for (int j = 0; j < checks.length(); j++) { JSONObject check = checks.optJSONObject(j); if (check != null) text(dialog.body, check.optString("check_id") + " · " + check.optString("status") + ": " + check.optString("basis")); }
            } else text(dialog.body, (request == null ? "" : request.optString("decision") + " · " + request.optString("reason")) + " · " + item.optString("source") + " · " + item.optString("decided_by") + " · " + ui.t(item.optBoolean("current") ? "Current submission" : "Expired submission"));
        }
        long next = page.optLong("next");
        if (next > 0) {
            final Button[] more = new Button[1];
            more[0] = button(ui.t("Load more") + " · " + ui.t(kind.equals("confirmations") ? "Verification basis" : "Decision basis"), () -> request(json("operation", kind, "submission_id", id, "after", next), result -> {
                dialog.body.removeView(more[0]); buttons.remove(more[0]); history(id, kind, result);
            }));
        }
    }
    private void review(String id) {
        request(json("operation","review","submission_id",id), value -> {
            reset(); button("Back", () -> list(0));
            JSONObject spec=value.optJSONObject("spec"), candidate=value.optJSONObject("candidate"), review=value.optJSONObject("review");
            if(spec==null || candidate==null || review==null) return;
            text(dialog.body,spec.optString("goal")); text(dialog.body,spec.optString("acceptance"));
            text(dialog.body,ui.t("Candidate")+": "+candidate.optString("candidate_id"));
            text(dialog.body,candidate.optString("head",candidate.optString("digest"))+" "+candidate.optString("tree"));
            text(dialog.body,ui.t(review.optBoolean("current")?"Current submission":"Expired submission")+" · "+ui.t(review.optString("verification").equals("human_confirmed")?"Human confirmed":"Unverified"));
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
                record.setEnabled(!busy && review.optBoolean("current") && validChecks(statuses,bases));
                reject.setEnabled(!busy && review.optBoolean("current") && validBasis(basis,512));
                accept.setEnabled(!busy && review.optBoolean("human_eligible") && validBasis(basis,512) && (review.optBoolean("ordinary_eligible") || risk.isChecked()));
            };
            watch(basis,enable);for(EditText view:bases)watch(view,enable);risk.setOnCheckedChangeListener((view,checked)->enable.run());
            for(Spinner status:statuses)status.setOnItemSelectedListener(new android.widget.AdapterView.OnItemSelectedListener(){public void onItemSelected(android.widget.AdapterView<?> parent,View view,int position,long item){enable.run();}public void onNothingSelected(android.widget.AdapterView<?> parent){enable.run();}});
            eligibility=enable; enable.run();button("Refresh",()->review(id));
            history(id, "confirmations", value.optJSONObject("confirmations"));
            history(id, "decisions", value.optJSONObject("decisions"));
        });
    }
}
