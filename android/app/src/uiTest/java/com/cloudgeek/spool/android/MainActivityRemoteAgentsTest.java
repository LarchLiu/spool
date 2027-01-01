package com.cloudgeek.spool.android;

import static org.junit.Assert.*;
import android.os.Looper;
import android.view.KeyEvent;
import android.view.View;
import android.view.ViewGroup;
import android.widget.TextView;
import java.util.ArrayList;
import java.util.List;
import org.json.JSONArray;
import org.json.JSONObject;
import org.junit.Test;
import org.junit.runner.RunWith;
import org.robolectric.Shadows;
import org.robolectric.annotation.Config;
import org.robolectric.annotation.GraphicsMode;
import org.robolectric.annotation.LooperMode;
import org.robolectric.util.ReflectionHelpers;

/** Real native composer and API boundary; no real account, server or model is used. */
@RunWith(org.robolectric.RobolectricTestRunner.class)
@Config(sdk = {26, 35}, shadows = {MainActivityGoalTest.ShadowClient.class, MainActivityGoalTest.ShadowSeq.class})
@GraphicsMode(GraphicsMode.Mode.NATIVE)
@LooperMode(LooperMode.Mode.PAUSED)
public class MainActivityRemoteAgentsTest {
    private static JSONObject json(Object... pairs) { return NativeRemoteAgents.json(pairs); }
    private static String envelope(int status, Object value) { return json("status", status, "body", value.toString()).toString(); }
    private static JSONArray targets() { return new JSONArray().put(json("id", "server-b", "name", "Trusted B")); }
    private static final class Fixture {
        boolean trusted = true, failDelegate, projectWritable = true, bothAgents, historyOnly, revokeLocal, callsUnavailable, dynamic, acp, configUnavailable, changedGeneration, codexDisabled, leakACPInDynamic, acpUnavailableDefaultOnly;
        JSONObject task, localTask, localReceipt, remoteReceipt, taskResponse;
        boolean workPassed, workOrdinary, workFail = true, failWorkList;
        JSONObject workCandidate = json("candidate_id", "candidate", "digest", "exact-digest", "file_count", 2,
                "request", json("kind", "files", "paths", new JSONArray().put("reports/a.txt").put("reports/b.txt")));
        JSONArray workChecks;
        JSONObject workHostPage, workReadPage, workReviewPage, workGrants, workReworkPage;
        String workVerification = "";
        final List<JSONObject> overviewWorks = new ArrayList<>();
        boolean failOverview, failContinue;
        Object recoveryFeature, autoRecoveryFeature;
        boolean failAuthorizeAuto, failRevokeAuto, revokeWithoutDetails;
        JSONObject recoveryDetails, pendingCheck;
        final List<String> checkStates = new ArrayList<>();
        final List<JSONObject> workRequests = new ArrayList<>();
        String remoteMessage = "";
        int delegatedTurns;
        final List<JSONObject> requests = new ArrayList<>();
        final JSONArray extraCalls = new JSONArray();
        String respond(List<String> call) {
            try {
                if (call.get(1).equals("/api/chats")) return envelope(200, chat("created-chat"));
                if (call.get(1).equals("/api/chats/local-child/workspace")) {
                    JSONObject worktree = json("path", "/work/review", "kind", "worktree", "branch", "review", "available", true);
                    JSONObject main = json("path", "/work/project", "kind", "main", "available", true);
                    return envelope(200, new JSONObject(worktree.toString()).put("workspaces", new JSONArray().put(worktree).put(main)));
                }
                if (call.get(1).startsWith("/api/chats/local-child/git?")) return envelope(200,
                        json("repository", true, "branch", "review", "writable", false, "commits", new JSONArray(), "files", new JSONArray()
                                .put(json("path", "child-report.md", "status", " M", "additions", 1, "deletions", 0, "staged", false))));
                if (call.get(1).startsWith("/api/chats/local-child/files?")) return envelope(200,
                        json("path", ".", "entries", new JSONArray().put(json("name", "child-report.md", "path", "child-report.md", "kind", "file"))));
                if (call.get(1).endsWith("/messages")) return envelope(202, chat("chat-one"));
                if (call.get(1).startsWith("/api/permissions")) return envelope(200, json("modes", new JSONArray().put(json("id", "ask", "available", true))));
                if (call.get(1).equals("/api/work/acceptance")) {
                    JSONObject input = new JSONObject(call.get(2)); workRequests.add(input);
                    assertEquals("chat-one", input.getString("origin_chat"));
                    switch (input.getString("operation")) {
                        case "list":
                            if (failWorkList) { failWorkList = false; return envelope(503, json("error", "List unavailable")); }
                            if (workGrants != null) return envelope(200, json("work_delegations", true, "items", new JSONArray()));
                            JSONObject listed = json("items", new JSONArray().put(json("submission_id", "submitted", "item_id", "item", "item_revision", 1, "request", json("candidate_id", "candidate"))));
                            if (!overviewWorks.isEmpty() && !input.has("after")) listed.put("work_overview", true).put("next", 40);
                            if (input.has("after")) assertEquals(40, input.getInt("after"));
                            if (!input.has("after") && recoveryFeature != null) listed.put("work_recovery", recoveryFeature);
                            if (!input.has("after") && autoRecoveryFeature != null) listed.put("work_auto_recovery", autoRecoveryFeature);
                            return envelope(200, listed);
                        case "overview":
                            assertFalse(overviewWorks.isEmpty()); assertFalse(input.has("request_id"));
                            assertEquals(input.has("after") ? 3 : 2, input.length());
                            if (failOverview && !input.has("after")) { failOverview = false; return envelope(503, json("error", "Facts unavailable")); }
                            int cursor = input.optInt("after"), index = Math.max(0, cursor - 1);
                            JSONObject page = json("items", new JSONArray().put(overviewWorks.get(index)));
                            if (cursor < overviewWorks.size()) page.put("next", cursor + 1);
                            return envelope(200, page);
                        case "details":
                            assertTrue(Boolean.TRUE.equals(recoveryFeature) || Boolean.TRUE.equals(autoRecoveryFeature)); assertEquals("recover-work", input.getString("work_id")); assertEquals(recoveryDetails.getJSONObject("overview").getInt("spec_revision"), input.getInt("spec_revision")); assertEquals(4, input.length());
                            return envelope(200, recoveryDetails);
                        case "authorize_auto_recovery":
                            assertEquals(Boolean.TRUE, autoRecoveryFeature); assertEquals(9, input.length()); assertEquals("recover-work", input.getString("work_id")); assertEquals(3, input.getInt("spec_revision")); assertEquals("recovery-one", input.getString("recovery_version"));
                            assertEquals(1, input.getInt("max_attempts")); assertEquals(1800, input.getInt("max_active_seconds")); assertEquals(86400, input.getInt("expires_in_seconds")); assertFalse(input.getString("request_id").isEmpty());
                            if (failAuthorizeAuto) { failAuthorizeAuto = false; return envelope(503, json("error", "Authorization transport failure")); }
                            JSONObject auto = recoveryDetails.getJSONObject("auto_recovery"), mandate = json("mandate_id", "mandate-one", "version", 2, "state", "active", "expires_at", 86400000, "max_attempts", 1, "attempts_used", 0, "max_active_seconds", 1800, "spent_active_seconds", 0);
                            auto.put("mandate", mandate).put("can_authorize", false).put("can_revoke", true);
                            return envelope(200, json("state", "authorized", "mandate", mandate, "details", recoveryDetails));
                        case "revoke_auto_recovery":
                            assertEquals(Boolean.TRUE, autoRecoveryFeature); assertEquals(6, input.length()); assertEquals("recover-work", input.getString("work_id")); assertEquals("mandate-one", input.getString("mandate_id")); assertEquals(2, input.getInt("mandate_version")); assertFalse(input.getString("request_id").isEmpty()); assertFalse(input.has("recovery_version")); assertFalse(input.has("spec_revision"));
                            if (failRevokeAuto) { failRevokeAuto = false; return envelope(503, json("error", "Revocation transport failure")); }
                            JSONObject revokedMandate = new JSONObject(recoveryDetails.getJSONObject("auto_recovery").getJSONObject("mandate").toString()).put("state", "revoked").put("version", 3);
                            JSONObject revoked = json("state", "revoked", "mandate", revokedMandate); if (!revokeWithoutDetails) revoked.put("details", recoveryDetails);
                            return envelope(200, revoked);
                        case "check": case "continue": case "pause": case "end": case "save_answer":
                            assertEquals("recover-work", input.getString("work_id")); assertEquals(3, input.getInt("spec_revision")); assertEquals(input.optString("operation").equals("check") && pendingCheck != null ? pendingCheck.getString("recovery_version") : recoveryDetails.getString("recovery_version"), input.getString("recovery_version")); assertFalse(input.getString("request_id").isEmpty());
                            String operation = input.getString("operation"), resultState = recoveryDetails.getJSONObject("lifecycle").getString("state");
                            if (operation.equals("save_answer")) {
                                resultState = "saved"; assertEquals(8, input.length()); assertFalse(input.has("reason")); JSONArray questions = recoveryDetails.getJSONArray("questions");
                                for (int i = 0; i < questions.length(); i++) {
                                    JSONObject question = questions.getJSONObject(i); if (!question.getString("attention_id").equals(input.getString("attention_id"))) continue;
                                    boolean choice = question.has("options"); assertEquals(choice, input.has("answer_option")); assertEquals(!choice, input.has("answer_text"));
                                    JSONObject saved = json("revision", 3, "text", choice ? question.getJSONArray("options").getString(input.getInt("answer_option") - 1) : input.getString("answer_text"));
                                    if (choice) saved.put("option", input.getInt("answer_option")); question.put("saved_answer", saved);
                                }
                            } else if (operation.equals("check")) {
                                assertEquals(6, input.length());
                                if (pendingCheck != null) { assertEquals(pendingCheck.length(), input.length()); for (java.util.Iterator<String> keys = pendingCheck.keys(); keys.hasNext();) { String key = keys.next(); assertEquals(pendingCheck.get(key), input.get(key)); } }
                                resultState = checkStates.isEmpty() ? "checked" : checkStates.remove(0);
                                if (resultState.equals("stale")) {
                                    recoveryDetails.put("recovery_version", "updated-by-another-device");
                                    return envelope(409, json("error", "Refresh work details", "code", "stale_work_check"));
                                }
                                pendingCheck = resultState.equals("checked") ? null : input;
                                recoveryDetails.put("can_continue", true); recoveryDetails.remove("read_only_reason");
                            }
                            else if (operation.equals("continue")) {
                                assertEquals(6, input.length()); if (failContinue) { failContinue = false; return envelope(503, json("error", "Recovery transport failure")); }
                                boolean reserved = workRequests.stream().filter(request -> request.optString("operation").equals("continue")).count() == 3;
                                JSONObject lifecycle = json("state", "active", "version", recoveryDetails.getJSONObject("lifecycle").getInt("version") + 1); if (!reserved) lifecycle.put("turn_id", "new-legal-turn");
                                recoveryDetails.put("lifecycle", lifecycle); recoveryDetails.put("can_continue", false).put("read_only_reason", "admission_pending"); resultState = reserved ? "reserved" : "admitted";
                            } else {
                                assertEquals(7, input.length()); assertEquals("A real user decision", input.getString("reason")); resultState = operation.equals("pause") ? "paused" : "ended";
                                recoveryDetails.put("lifecycle", json("state", resultState, "version", recoveryDetails.getJSONObject("lifecycle").getInt("version") + 1)).put("can_continue", false);
                                if (operation.equals("end")) recoveryDetails.put("can_pause", false).put("can_end", false).put("can_save_answer", false).put("read_only_reason", "work_ended");
                            }
                            recoveryDetails.put("recovery_version", recoveryDetails.getString("recovery_version") + "-next");
                            JSONObject recovered = json("state", resultState, "details", recoveryDetails); if (operation.equals("continue")) { recovered.put("recovery_id", "admission"); if (!resultState.equals("reserved")) recovered.put("turn_id", "new-legal-turn"); }
                            return envelope(200, recovered);
                        case "delegations": return envelope(200, workGrants);
                        case "revoke_delegation":
                            assertEquals("original", input.getString("approval_id")); assertEquals(3, input.length());
                            workGrants.getJSONArray("items").getJSONObject(0).put("revoked_at", 123).put("active", false);
                            return envelope(200, workGrants);
                        case "limit_delegation":
                            assertEquals("parent-turn", input.getString("origin_turn")); assertEquals(4, input.length());
                            return envelope(200, workGrants.put("mode", input.getString("decision")));
                        case "review": return envelope(200, json("acceptance_state", "pending_acceptance", "handed_back", true, "spec", json("goal", "Review artifact", "acceptance", "Match exact candidate"), "candidate", workCandidate,
                                "review", json("review_version", workPassed ? "confirmed-version" : "initial-version", "current", true, "human_eligible", workPassed, "ordinary_eligible", workPassed && workOrdinary,
                                        "verification", workVerification.isEmpty() ? workPassed && workOrdinary ? "human_confirmed" : "unverified" : workVerification, "required_checks", workChecks != null ? workChecks : new JSONArray().put(json("check_id", "smoke", "description", "Verify artifact", "status", workPassed ? "passed" : "missing", "sources", new JSONArray().put("human_confirmed")))),
                                "confirmations", json("items", workPassed && workVerification.isEmpty() ? new JSONArray().put(json("confirmation_id", "confirmed", "source", "human_confirmed", "confirmed_by", "real-user", "request", json("checks", new JSONArray().put(json("check_id", "smoke", "status", "passed", "basis", "Checked this exact candidate"))))) : new JSONArray()),
                                "host_checks", workHostPage, "check_reads", workReadPage, "independent_reviews", workReviewPage, "reworks", workReworkPage, "decisions", json("items", new JSONArray())));
                        case "check_reads":
                            assertEquals(4, input.getInt("after")); assertFalse(input.has("request_id")); assertEquals("submitted", input.getString("submission_id"));
                            JSONObject read = new JSONObject(workReadPage.getJSONArray("items").getJSONObject(0).toString()); read.put("check_read_id", "second-read");
                            return envelope(200, json("items", new JSONArray().put(read)));
                        case "independent_reviews":
                            assertEquals(7, input.getInt("after")); assertFalse(input.has("request_id")); assertEquals("submitted", input.getString("submission_id"));
                            return envelope(200,json("items",new JSONArray().put(json("review_id","two","request",json("check_id","content"),"state","finished","status","passed","source","independent_review","reviewer","codex","basis","Second review basis"))));
                        case "reworks":
                            assertEquals(9, input.getInt("after")); assertFalse(input.has("request_id")); assertEquals("submitted", input.getString("submission_id"));
                            JSONObject rework = new JSONObject(workReworkPage.getJSONArray("items").getJSONObject(0).toString());
                            rework.put("rework_id", "rework-two").put("state", "accepted").put("resolved", true).put("replacement_recorded", true);
                            return envelope(200, json("items", new JSONArray().put(rework)));
                        case "host_checks":
                            assertEquals(1, input.getInt("after")); assertFalse(input.has("request_id"));
                            return envelope(200,json("items",new JSONArray().put(json("host_check_id","two","request",json("check_id","objects"),"verifier","git_tree_integrity","status","passed","source","host_verified","checked_by","real-user","result_ref","result-two"))));
                        case "confirm_checks":
                            assertEquals("submitted", input.getString("submission_id")); assertEquals("initial-version", input.getString("review_version"));
                            assertFalse(input.has("source")); assertFalse(input.has("accept_unverified_risk"));
                            if (workChecks != null) {
                                JSONArray confirmed = input.getJSONArray("checks");
                                for (int i = 0; i < confirmed.length(); i++) for (int j = 0; j < workChecks.length(); j++)
                                    if (workChecks.getJSONObject(j).getString("check_id").equals(confirmed.getJSONObject(i).getString("check_id"))) workChecks.getJSONObject(j).put("status", confirmed.getJSONObject(i).getString("status"));
                                return envelope(200, json("confirmation_id", "confirmed"));
                            }
                            assertEquals("passed", input.getJSONArray("checks").getJSONObject(0).getString("status"));
                            if (workFail) { workFail = false; return envelope(409, json("error", "Temporary failure")); }
                            workPassed = true; return envelope(200, json("confirmation_id", "confirmed"));
                        case "decide":
                            assertEquals("confirmed-version", input.getString("review_version")); assertEquals(workOrdinary ? "accept" : "accept_unverified", input.getString("decision"));
                            assertEquals(!workOrdinary, input.has("accept_unverified_risk")); if (!workOrdinary) assertTrue(input.getBoolean("accept_unverified_risk"));
                            return envelope(200, json("acceptance_id", "accepted"));
                        default: throw new AssertionError(input);
                    }
                }
                if (!call.get(1).equals("/api/federation/agents")) return envelope(200, new JSONArray());
                JSONObject input = new JSONObject(call.get(2)); requests.add(input);
                boolean local = input.optString("server").equals("local");
                JSONObject selectedTask = local ? localTask : task;
                for (int i = 0; i < extraCalls.length(); ++i) {
                    JSONObject extra = extraCalls.getJSONObject(i), extraTask = extra.getJSONObject("task");
                    if (!extra.optBoolean("history_only") && extra.optString("server").equals(input.optString("server"))
                            && extraTask.optString("task_id").equals(input.optString("task_id"))) selectedTask = extraTask;
                }
                switch (input.optString("operation")) {
                    case "servers": return envelope(200, trusted ? targets() : new JSONArray());
                    case "projects": return envelope(200, new JSONArray().put(json("id", "read-only", "name", "Read project", "can_create", false))
                            .put(json("id", "project-b", "name", "Build project", "can_create", projectWritable, "summary", json("text", "Remote purpose"))));
                    case "dsh-delegation":
                        return dynamic ? envelope(200, json("backend", "deepseek-harness", "schema_version", 1, "peer_generation", "peer-one", "capabilities", dynamicCapabilities()))
                                : envelope(400, json("error", "Unsupported operation"));
                    case "agents-dynamic":
                        JSONArray dynamicAgents = new JSONArray().put(json("backend", "deepseek-harness", "enabled", true, "installed", true,
                                "capabilities", json("config_catalog", true), "catalog", json("models", new JSONArray())));
                        if (leakACPInDynamic) dynamicAgents.put(json("backend", "acp:antigravity", "enabled", true, "installed", true,
                                "capabilities", json("config_catalog", true), "catalog", json("models", new JSONArray())));
                        return envelope(200, dynamicAgents);
                    case "acp-delegation":
                        return acp ? envelope(200, json("backend", "acp:antigravity", "schema_version", 1, "peer_generation", "peer-one", "capabilities", dynamicCapabilities()))
                                : envelope(400, json("error", "Unsupported operation"));
                    case "agents-acp":
                        return acp ? envelope(200, new JSONArray().put(json("backend", "acp:antigravity", "enabled", true, "installed", true,
                                "capabilities", json("config_catalog", true), "catalog", json("models", new JSONArray()))))
                                : envelope(400, json("error", "Unsupported operation"));
                    case "config":
                        if (configUnavailable) return envelope(404, json("error", "Remote configuration unavailable"));
                        JSONObject choices = input.optJSONObject("config_options");
                        if ("acp:antigravity".equals(input.optString("agent")) && acpUnavailableDefaultOnly) {
                            return envelope(200, json("source", "unavailable", "scope", "acp-empty", "config_options", new JSONArray(),
                                    "dependencies", choices == null ? new JSONObject() : choices, "capabilities", dynamicCapabilities(), "peer_generation", "peer-one"));
                        }
                        boolean alternate = choices != null && choices.optString("model").equals("model-two");
                        JSONArray options = new JSONArray().put(configOption("model", "Model", "model", "model-one", "Model One", "model-two", "Model Two"))
                                .put(configOption("provider", "Provider", "other", "provider-one", "Provider One"))
                                .put(configOption("effort", "Effort", "thought_level", alternate ? "high" : "low", alternate ? "High" : "Low"))
                                .put(configOption("permission", "Permission", "permission", "ask", "Ask", "auto", "Auto"));
                        if ("acp:antigravity".equals(input.optString("agent"))) {
                            options = new JSONArray().put(configOption("model", "Model", "model", "model-one", "Model One", "model-two", "Model Two"))
                                    .put(configOption("effort", "Effort", "thought_level", alternate ? "high" : "low", alternate ? "High" : "Low"))
                                    .put(configOption("speed", "Speed", "speed", "false", "Off", "true", "On"));
                        }
                        return envelope(200, json("source", "candidate", "scope", "remote-catalog", "config_options", options,
                                "dependencies", choices == null ? new JSONObject() : choices, "capabilities", dynamicCapabilities(), "peer_generation", changedGeneration ? "peer-two" : "peer-one"));
                    case "agents":
                        JSONArray agents = new JSONArray().put(json("backend", "codex", "enabled", !codexDisabled, "installed", true,
                            "summary", json("text", "Remote agent guidance"), "catalog", json("defaultModel", "remote-model", "models", new JSONArray().put(json("model", "remote-model",
                                    "displayName", "Remote Model", "summary", json("text", "Remote model guidance"), "defaultReasoningEffort", "low",
                                    "supportedReasoningEfforts", new JSONArray().put(json("reasoningEffort", "low")).put(json("reasoningEffort", "high")))))));
                        if (bothAgents) {
                            agents.getJSONObject(0).getJSONObject("catalog").getJSONArray("models").put(json("model", "other-remote-model", "displayName", "Other Remote Model"));
                            agents.put(json("backend", "claude", "enabled", true, "installed", true, "catalog", json("defaultModel", "claude-remote-model",
                                    "models", new JSONArray().put(json("model", "claude-remote-model", "displayName", "Claude Remote Model")))));
                        }
                        return envelope(200, agents);
                    case "delegate":
                        if (failDelegate) { failDelegate = false; return envelope(502, json("error", "Temporary remote failure")); }
                        remoteMessage = input.optString("message");
                        task = json("task_id", "remote-task-" + input.optString("request_id"), "request_id", input.optString("request_id"), "conversation_id", "remote-conversation", "turn_id", "remote-turn",
                                "project_id", "project-b", "project_name", "Build project", "agent", input.optString("agent"), "model", input.optString("model"),
                                "reasoning_effort", input.optString("reasoning_effort"), "status", "awaiting_approval", "progress", "Working remotely", "updated_at", delegatedTurns++ * 10000 + 1,
                                "text", "Unfinished text must not enter context", "pending_approval", json("id", "remote-approval", "title", "Remote approval",
                                        "fields", new JSONArray().put(json("name", "confirm", "label", "Confirm remote action", "type", "boolean"))));
                        return envelope(200, task);
                    case "calls":
                        if (callsUnavailable) return envelope(503, json("error", "Call list unavailable"));
                        JSONArray calls = new JSONArray(extraCalls.toString());
                        if (localTask != null && !revokeLocal) calls.put(json("server", "local", "task", localReceipt == null ? localTask : localReceipt));
                        if (task != null) calls.put(json("server", "server-b", "server_name", "Original PC", "history_only", historyOnly,
                                "request_id", task.optString("request_id"), "message", remoteMessage, "task", remoteReceipt == null ? task : remoteReceipt));
                        return envelope(200, calls);
                    case "task": return envelope(200, taskResponse == null ? selectedTask : taskResponse);
                    case "approve":
                        assertEquals(selectedTask.optString("turn_id"), input.getJSONObject("approval").getString("turn_id"));
                        if (input.getJSONObject("approval").optString("decision").equals("human")) {
                            assertFalse(input.getJSONObject("approval").getBoolean("allow"));
                            selectedTask.getJSONObject("pending_approval").put("review_state", "human");
                            return envelope(200, json("ok", true));
                        }
                        assertTrue(input.getJSONObject("approval").getJSONObject("content").getBoolean("confirm"));
                        selectedTask.put("status", "completed").put("text", local ? "**Completed local answer**" : "**Completed remote answer**");
                        selectedTask.remove("pending_approval"); selectedTask.remove("progress");
                        return envelope(200, json("ok", true));
                    case "attention":
                        assertEquals("chat-one", input.getString("origin_chat"));
                        for (int i = 0; i < extraCalls.length(); ++i) {
                            JSONObject callItem = extraCalls.getJSONObject(i);
                            JSONArray items = callItem.optJSONArray("attentions");
                            if (items == null) continue;
                            for (int j = 0; j < items.length(); ++j) {
                                JSONObject item = items.getJSONObject(j);
                                if (!item.optString("attention_id").equals(input.optString("attention_id"))) continue;
                                assertEquals(callItem.getString("server"), input.getString("server"));
                                assertEquals(item.getString("task_id"), input.getString("task_id"));
                                assertEquals(item.getString("turn_id"), input.getString("turn_id"));
                                if (input.optBoolean("return")) {
                                    assertEquals(item.getJSONObject("answer").getInt("revision"), input.getInt("answer_revision"));
                                    item.put("state", "returned");
                                } else {
                                    item.put("state", "awaiting_worker").put("answer", json("revision", 1, "by", "user",
                                            "text", item.getJSONArray("options").getString(input.getInt("option") - 1)));
                                }
                                return envelope(200, item);
                            }
                        }
                        throw new AssertionError("Unknown Attention: " + input);
                    case "cancel": selectedTask.put("status", "stopped"); selectedTask.remove("pending_approval"); return envelope(200, selectedTask);
                    case "history":
                        if (local) assertEquals("local-child", input.optString("conversation_id"));
                        return envelope(200, json("turns", new JSONArray().put(json("messages", new JSONArray().put(json("role", "assistant", "text",
                                local ? "Local child transcript" : input.optString("before").isEmpty() ? "Latest remote history" : "Earlier remote history")))),
                                "next", !local && input.optString("before").isEmpty() ? "older" : ""));
                    default: throw new AssertionError(input);
                }
            } catch (org.json.JSONException error) { throw new AssertionError(error); }
        }
        static JSONObject dynamicCapabilities() { return json("dynamic_config", true, "delegation", true, "config_dependencies", true); }
        static JSONObject configOption(String id, String name, String category, String... choices) {
            JSONArray options = new JSONArray();
            for (int i = 0; i < choices.length; i += 2) options.put(json("value", choices[i], "name", choices[i + 1]));
            return json("id", id, "name", name, "category", category, "type", "select", "current_value", JSONObject.NULL, "options", options);
        }
        static JSONObject chat(String id) { return json("id", id, "project_id", "project-one", "backend", "codex", "can_control", true, "status", "completed", "turns", new JSONArray()); }
    }
    private void prepare(MainActivityGoalTest.Harness h, Fixture fixture) {
        MainActivityGoalTest.ShadowClient.responder = fixture::respond;
        h.set("federationTargets", fixture.trusted ? targets() : new JSONArray()); h.call("updateComposer");
        NativeMarkwonHistoryTest.layout(h.get("root"));
        h.composer().input.requestFocus(); idle();
    }
    private static void idle() { Shadows.shadowOf(Looper.getMainLooper()).idle(); }
    private void drain(MainActivityGoalTest.Harness h) {
        int remaining = 12;
        while (!h.io.jobs.isEmpty()) { assertTrue("Bounded API work", --remaining > 0); h.io.jobs.remove(0).run(); idle(); }
    }
    private void open(MainActivityGoalTest.Harness h, String draft) {
        h.composer().input.requestFocus(); h.composer().input.setText(draft); idle();
        assertTrue("Native suggestion popup is visible for " + draft, h.composer().commands.menu.isShowing());
    }
    private NativeSlashCommandMenu row(MainActivityGoalTest.Harness h, String title) {
        for (NativeSlashCommandMenu row : h.composer().commands.options) if (row.title.getText().toString().equals(title)) return row;
        throw new AssertionError("Missing row " + title);
    }
    private void key(MainActivityGoalTest.Harness h, int code) {
        h.composer().input.dispatchKeyEvent(new KeyEvent(KeyEvent.ACTION_DOWN, code));
        h.composer().input.dispatchKeyEvent(new KeyEvent(KeyEvent.ACTION_UP, code)); idle();
    }
    private void chooseProject(MainActivityGoalTest.Harness h, String project) {
        open(h, "Analyze @Trust"); drain(h);
        row(h, "Trusted B").performClick(); drain(h);
        row(h, project).performClick(); drain(h);
        assertEquals("Analyze", h.composer().input.getText().toString());
    }
    private View button(View view, String name) {
        if (view instanceof TextView && ((TextView) view).getText().toString().equals(name) && view.isClickable()) return view;
        if (view instanceof ViewGroup) for (int i = 0; i < ((ViewGroup) view).getChildCount(); i++) {
            View result = button(((ViewGroup) view).getChildAt(i), name); if (result != null) return result;
        }
        return null;
    }
    private android.widget.EditText attentionAnswerField(View view) {
        if (view instanceof android.widget.EditText field && field.getHint() != null && "Your answer".contentEquals(field.getHint())) return field;
        if (view instanceof ViewGroup group) for (int i = 0; i < group.getChildCount(); ++i) {
            android.widget.EditText result = attentionAnswerField(group.getChildAt(i)); if (result != null) return result;
        }
        return null;
    }
    private View callRow(View view, String subtitle) {
        if (view instanceof TextView && view.isClickable() && ((TextView) view).getText().toString().contains("\n" + subtitle + " · ")) return view;
        if (view instanceof ViewGroup) for (int i = 0; i < ((ViewGroup) view).getChildCount(); ++i) {
            View result = callRow(((ViewGroup) view).getChildAt(i), subtitle); if (result != null) return result;
        }
        return null;
    }
    private View description(View view, String name) {
        String label = view.getContentDescription() == null ? "" : view.getContentDescription().toString();
        if (label.equals(name) || label.startsWith(name + ", ")) return view;
        if (view instanceof ViewGroup) for (int i = 0; i < ((ViewGroup) view).getChildCount(); i++) {
            View result = description(((ViewGroup) view).getChildAt(i), name); if (result != null) return result;
        }
        return null;
    }
    private NativeDialog dialog(MainActivityGoalTest.Harness h) { return ReflectionHelpers.getField(h.get("remoteAgents"), "dialog"); }

    @Test public void workAcceptanceRecoversInitialListFailureAndShowsSelectedFiles() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            Fixture fixture = new Fixture(); fixture.failWorkList = true; prepare(h, fixture);
            button(h.get("root"), "Work acceptance").performClick(); drain(h);
            NativeWorkAcceptance work = ReflectionHelpers.getField(h.get("remoteAgents"), "workDialog");
            NativeDialog dialog = ReflectionHelpers.getField(work, "dialog");
            assertTrue(allText(dialog.body).contains("List unavailable"));
            assertFalse(allText(dialog.body).contains("No submitted candidates"));
            View retry = button(dialog.body, "Retry"); retry.performClick(); assertFalse(retry.isEnabled()); drain(h);
            assertNull(button(dialog.body, "Retry")); assertFalse(allText(dialog.body).contains("List unavailable"));
            button(dialog.body, "item · 1 · candidate").performClick(); drain(h);
            String body = allText(dialog.body);
            for (String line : List.of("Candidate: candidate · Files", "Digest: exact-digest", "File count: 2", "reports/a.txt", "reports/b.txt")) assertTrue(line, body.contains(line));
            assertEquals(List.of("list", "list", "review"), fixture.workRequests.stream().map(input -> input.optString("operation")).toList());
        }
    }

    @Test public void workAcceptanceWithoutDelegationsKeepsHumanGatesAndRetries() throws Exception {
        for (String mode : new String[] {"mutable", "immutable", "remote"}) try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            boolean ordinary = mode.equals("immutable"), remote = mode.equals("remote"), immutable = ordinary || remote;
            Fixture fixture = new Fixture(); fixture.workOrdinary = ordinary;
            JSONObject candidateRequest = json("kind", immutable ? "git_commit" : "git_worktree");
            if (remote) candidateRequest.put("execution", json("server", "remote-server"));
            fixture.workCandidate = json("candidate_id", "candidate", "head", "a".repeat(40), "file_count", 0,
                    "request", candidateRequest, immutable ? "tree" : "digest", "b".repeat(64));
            if (remote) {
                fixture.workCandidate.put("remote", json("share_id", "remote-share", "share_revision", 1, "snapshot_digest", "c".repeat(64)));
                fixture.workReadPage = json("items", new JSONArray().put(json("check_read_id", "first-read", "tool_id", "remote-check", "source", "agent_observed", "verification", "unverified", "reported_status", "completed", "reported_exit_code", 0, "fingerprint", "d".repeat(64), "read_by", "actual-reader", "read_agent", "codex", "read_turn", "parent-turn", "execution", json("server", "remote-server", "task_id", "remote-task", "turn_id", "remote-turn"), "source_agent", "codex", "source_chat", "remote-chat", "source_session", "native-session", "source_turn", "native-turn", "remote", fixture.workCandidate.getJSONObject("remote"))), "next", 4);
                fixture.workReworkPage = json("items", new JSONArray().put(json("rework_id", "remote-rework", "state", "pending_acceptance", "resolved", false, "replacement_recorded", true,
                        "target", json("server", "remote-server", "task_id", "new-task", "turn_id", "new-turn"), "cause", json("acceptance_id", "rejection", "candidate_id", "old-candidate",
                                "execution", json("server", "remote-server", "task_id", "old-task", "turn_id", "old-turn"), "reason", "Correct original rejection", "source", "human_confirmed", "decided_by", "real-user", "required_checks", new JSONArray()))));
            }
            prepare(h, fixture);
            View entry = button(h.get("root"), "Work acceptance"); assertNotNull(entry); entry.performClick(); drain(h);
            NativeWorkAcceptance work = ReflectionHelpers.getField(h.get("remoteAgents"), "workDialog");
            NativeDialog dialog = ReflectionHelpers.getField(work, "dialog");
            button(dialog.body, "item · 1 · candidate").performClick(); drain(h);
            String body = allText(dialog.body);
            assertTrue(body.contains("Candidate: candidate · " + (immutable ? "Git commit" : "Git worktree")));
            assertTrue(body.contains("HEAD: " + "a".repeat(40)));
            assertTrue(body.contains((immutable ? "Git tree: " : "Digest: ") + "b".repeat(64)));
            if (remote) {
                assertTrue(body.contains("Server: remote-server"));
                assertTrue(body.contains("Work share: remote-share · 1"));
                assertTrue(body.contains("Snapshot digest: " + "c".repeat(64)));
                assertTrue(body.contains("Remote identity alone does not verify checks. Source-host checks must verify the exact immutable inputs."));
                for (String line : List.of("Native check read receipts", "Observed by actual-reader · codex · parent-turn", "Server: remote-server · remote-task · remote-turn", "codex · remote-chat · native-session · native-turn", "Native output reads do not verify this candidate or satisfy required checks.", "remote-check · completed · agent_observed · Unverified · first-read")) assertTrue(line, body.contains(line));
                button(dialog.body, "Load more · Native check read receipts").performClick(); drain(h);
                assertTrue(allText(dialog.body).contains("remote-check · completed · agent_observed · Unverified · second-read"));
                for (String line : List.of("Rework remains unresolved · remote-rework", "Rejected execution: remote-server · old-task · old-turn", "Replacement execution · Server: remote-server", "Replacement execution: new-task · new-turn")) assertTrue(line, body.contains(line));
            }
            assertEquals(!immutable, body.contains("File count: 0"));
            assertTrue(body.contains("Pending acceptance"));
            assertTrue(allText(dialog.body).contains("The turn ended without completing acceptance. You can take over here; no execution was restarted."));
            assertFalse(button(dialog.body, "Accept candidate").isEnabled());
            ((android.widget.Spinner) description(dialog.body, "Check result")).setSelection(1);
            android.widget.EditText verification = (android.widget.EditText) description(dialog.body, "Verification basis");
            for (String boundary : new String[] {"a".repeat(256), "界".repeat(85) + "a", "😀".repeat(64), "e\u0301".repeat(85) + "a"}) {
                verification.setText(boundary); idle(); assertTrue(button(dialog.body, "Record check confirmation").isEnabled()); assertTrue(allText(dialog.body).contains("0 UTF-8 bytes remaining"));
                verification.setText(boundary + "a"); idle(); assertEquals(boundary + "a", verification.getText().toString()); assertFalse(button(dialog.body, "Record check confirmation").isEnabled());
                assertEquals("Enter up to 256 UTF-8 bytes.", verification.getError().toString());
            }
            verification.setText("Checked this exact candidate"); idle();
            button(dialog.body, "Record check confirmation").performClick(); drain(h);
            assertTrue(allText(dialog.body).contains("Temporary failure")); assertFalse(button(dialog.body, "Accept candidate").isEnabled());
            button(dialog.body, "Record check confirmation").performClick(); drain(h);
            List<JSONObject> confirmations = fixture.workRequests.stream().filter(input -> input.optString("operation").equals("confirm_checks")).toList();
            assertEquals(2, confirmations.size()); assertEquals(confirmations.get(0).getString("request_id"), confirmations.get(1).getString("request_id"));
            assertTrue(allText(dialog.body).contains("smoke · passed: Checked this exact candidate"));
            ((android.widget.EditText) description(dialog.body, "Decision basis")).setText("Exact candidate reviewed"); idle();
            if (!ordinary) {
                assertFalse(button(dialog.body, "Accept candidate").isEnabled());
                ((android.widget.CheckBox) button(dialog.body, "I accept the unverified candidate risk. Required checks and known failures cannot be skipped.")).setChecked(true);
            }
            android.widget.EditText decision = (android.widget.EditText) description(dialog.body, "Decision basis");
            for (String boundary : new String[] {"a".repeat(512), "界".repeat(170) + "ab", "😀".repeat(128), "e\u0301".repeat(170) + "ab"}) {
                decision.setText(boundary); idle(); assertTrue(button(dialog.body, "Accept candidate").isEnabled()); assertTrue(button(dialog.body, "Request rework").isEnabled());
                decision.setText(boundary + "a"); idle(); assertEquals(boundary + "a", decision.getText().toString()); assertFalse(button(dialog.body, "Accept candidate").isEnabled()); assertFalse(button(dialog.body, "Request rework").isEnabled());
                assertEquals("Enter up to 512 UTF-8 bytes.", decision.getError().toString());
            }
            decision.setText("Exact candidate reviewed"); idle();
            assertTrue(button(dialog.body, "Accept candidate").isEnabled()); button(dialog.body, "Accept candidate").performClick(); drain(h);
            assertEquals(1, fixture.workRequests.stream().filter(input -> input.optString("operation").equals("decide")).count());
            ((NativeRemoteAgents) h.get("remoteAgents")).suspend(); assertFalse(dialog.isShowing());
        }
    }

    @Test public void workOverviewUsesServerStagesKeepsAllActionsAndDeduplicatesPages() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            Fixture fixture = new Fixture();
            String[] stages = {"cleanup_unconfirmed", "delivery_failed", "awaiting_approval", "awaiting_answer", "parent_reviewing", "awaiting_review", "rework_required", "failed", "blocked", "unreachable", "stopped", "working", "queued", "waiting", "unassigned", "done", "no_work", "unknown"};
            String[] labels = {"Stop unconfirmed", "Delivery failed", "Awaiting approval", "Awaiting answer", "Parent agent reviewing", "Awaiting acceptance review", "Rework required", "Failed", "Blocked", "Execution status unverified", "Stopped", "Working", "Queued", "Waiting for a confirmed condition", "Unassigned", "Done", "No work confirmed", "Unknown"};
            JSONArray actions = new JSONArray().put(json("kind", "awaiting_approval", "owner", "user", "item_id", "approval-item", "server", "missing-server", "task_id", "approval-task", "turn_id", "approval-turn", "attention_id", "precise-attention"))
                    .put(json("kind", "awaiting_review", "owner", "parent_agent", "item_id", "review-item", "submission_id", "submitted"))
                    .put(json("kind", "failed", "owner", "worker", "item_id", "failed-item"))
                    .put(json("kind", "replan", "owner", "parent_agent")).put(json("kind", "take_over", "owner", "user"));
            for (int i = 0; i < stages.length; i++) fixture.overviewWorks.add(json("work_id", "work-" + i, "spec_revision", 3, "goal", i == 0 ? "Parallel work" : "Work " + i, "primary_stage", stages[i], "facts_version", "facts-one", "complete", i != 15,
                    "counters", i == 0 ? json("total_items", 3, "required_items", 3, "awaiting_approval", 1, "failed", 1, "unverified", 1, "required_actions", 5) : json("total_items", 1, "required_items", 1, "unverified", i == 15 ? 1 : 0),
                    "required_actions", i == 0 ? actions : new JSONArray(),
                    "items", i == 0 ? new JSONArray().put(json("item_id", "review-item", "item_revision", 2, "deliverable", "Current candidate", "required", true, "stage", "awaiting_review", "submission_id", "submitted", "candidate_id", "candidate"))
                            .put(json("item_id", "optional-item", "item_revision", 1, "deliverable", "Optional appendix", "required", false, "stage", "working")) : new JSONArray().put(json("item_id", "item-" + i, "item_revision", 1, "deliverable", "Server item", "required", true, "stage", "working"))));
            prepare(h, fixture); button(h.get("root"), "Work acceptance").performClick(); drain(h);
            NativeWorkAcceptance work = ReflectionHelpers.getField(h.get("remoteAgents"), "workDialog");
            NativeDialog dialog = ReflectionHelpers.getField(work, "dialog");
            String body = allText(dialog.body);
            for (String line : List.of("Work overview", "Primary stage: Stop unconfirmed", "Facts version: facts-one", "Awaiting approval: 1", "Failed: 1", "Unverified: 1", "Awaiting approval · Responsible party: User", "Awaiting acceptance review · Responsible party: Parent agent", "Failed · Responsible party: Worker", "Replan required · Responsible party: Parent agent", "User takeover required · Responsible party: User", "attention_id=precise-attention", "Unverified candidates remain marked, including those accepted with an explicit risk exception.")) assertTrue(line, body.contains(line));
            assertNull(button(dialog.body, "Open execution details"));
            button(dialog.body, "Review candidate").performClick(); drain(h); assertTrue(allText(dialog.body).contains("Review artifact"));
            button(dialog.body, "Back").performClick(); drain(h);
            long overviewRequests = fixture.workRequests.stream().filter(input -> input.optString("operation").equals("overview")).count();
            button(dialog.body, "Load more").performClick(); drain(h);
            assertEquals(overviewRequests, fixture.workRequests.stream().filter(input -> input.optString("operation").equals("overview")).count());
            assertEquals(1, views(dialog.body, TextView.class).stream().filter(view -> view.getText().toString().equals("item · 1 · candidate")).count());
            for (int cursor = 1; cursor <= stages.length; cursor++) {
                button(dialog.body, "Load more · Work overview").performClick(); drain(h);
                assertTrue(allText(dialog.body).contains("Primary stage: " + labels[Math.max(0, cursor - 1)]));
                assertEquals(1, views(dialog.body, TextView.class).stream().filter(view -> view.getText().toString().equals("Parallel work")).count());
            }
            assertNull(button(dialog.body, "Load more · Work overview"));
            assertTrue(allText(dialog.body).contains("Primary stage: Done"));
            assertTrue(allText(dialog.body).contains("Incomplete work overview. Some facts could not be read; completion is not verified."));
            fixture.failOverview = true; button(dialog.body, "Refresh").performClick(); drain(h);
            assertTrue(allText(dialog.body).contains("Facts unavailable")); assertTrue(allText(dialog.body).contains("Work overview unavailable. Refresh to retry; completion is not verified."));
            assertFalse(allText(dialog.body).contains("Primary stage: Done"));
            button(dialog.body, "Refresh").performClick(); drain(h);
            assertEquals(1, views(dialog.body, TextView.class).stream().filter(view -> view.getText().toString().equals("Parallel work")).count());
            assertTrue(fixture.workRequests.stream().allMatch(input -> List.of("list", "overview", "review").contains(input.optString("operation"))));
        }
    }

    @Test public void workOverviewLocalizesAndOpensOnlyTheReferencedExecution() throws Exception {
        for (String[] labels : new String[][] {{"en", "Work acceptance", "Work overview", "Awaiting answer", "Open execution details"}, {"zh-CN", "工作验收", "工作总览", "待答复", "打开执行详情"}, {"ja", "作業の検収", "作業の概要", "回答待ち", "実行の詳細を開く"}}) {
            try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
                Fixture fixture = new Fixture();
                fixture.overviewWorks.add(json("work_id", "linked-work", "spec_revision", 1, "goal", "Linked work", "primary_stage", "awaiting_answer", "facts_version", "facts", "complete", true, "counters", json("awaiting_answer", 1), "items", new JSONArray(),
                        "required_actions", new JSONArray().put(json("kind", "awaiting_answer", "owner", "worker", "server", "local", "task_id", "linked-task", "turn_id", "exact-turn", "attention_id", "question"))));
                JSONObject task = json("task_id", "linked-task", "turn_id", "exact-turn", "conversation_id", "child", "agent", "codex", "status", "completed", "text", "Exact execution evidence");
                fixture.extraCalls.put(json("server", "local", "task", task)).put(json("server", "local", "history_only", true, "task", new JSONObject(task.toString()).put("turn_id", "other-turn").put("text", "Other execution evidence")));
                h.set("language", labels[0]); h.call("render"); prepare(h, fixture); tick(); drain(h);
                button(h.get("root"), labels[1]).performClick(); drain(h);
                NativeWorkAcceptance work = ReflectionHelpers.getField(h.get("remoteAgents"), "workDialog");
                NativeDialog workDialog = ReflectionHelpers.getField(work, "dialog");
                assertTrue(allText(workDialog.body).contains(labels[2])); assertTrue(allText(workDialog.body).contains(labels[3]));
                button(workDialog.body, labels[4]).performClick(); drain(h);
                assertTrue(allText(dialog(h).body).contains("Exact execution evidence")); assertFalse(allText(dialog(h).body).contains("Other execution evidence"));
                assertFalse(workDialog.isShowing());
            }
        }
    }

    private static JSONObject recoveryDetails() {
        return json("overview", json("work_id", "recover-work", "spec_revision", 3, "goal", "Interrupted work", "primary_stage", "cleanup_unconfirmed", "facts_version", "facts", "complete", true, "counters", json("done", 1, "unassigned", 1, "cleanup_unconfirmed", 1), "required_actions", new JSONArray(), "items", new JSONArray()),
                "spec", json("goal", "Interrupted work", "scope", "Only the current target", "acceptance", "Exact candidate checks", "constraints", "Keep task-specific review constraints", "required_checks", new JSONArray().put(json("check_id", "quality", "description", "Check exact candidate", "sources", new JSONArray().put("human_confirmed")))),
                "lifecycle", json("state", "active", "version", 1), "recovery_version", "recovery-one", "complete", true, "can_continue", false, "can_pause", true, "can_end", true, "can_save_answer", true, "can_check", true, "read_only_reason", "execution_unverified",
                "remaining", new JSONArray().put(json("item_id", "remaining", "item_revision", 2, "deliverable", "Remaining artifact", "server", "local", "project_id", "target", "agent", "codex", "workspace_id", "isolated")),
                "retained", new JSONArray().put(json("item_id", "accepted-item", "submission_id", "submitted", "candidate_id", "candidate", "state", "accepted", "verification", "human_confirmed")),
                "blockers", new JSONArray().put(json("kind", "cleanup_unconfirmed", "owner", "user", "item_id", "remaining", "server", "local", "task_id", "original-task", "turn_id", "exact-turn")).put(json("kind", "unknown", "server", "missing-host", "task_id", "unrelated-task", "turn_id", "other-turn")),
                "questions", new JSONArray().put(json("attention_id", "question", "item_id", "remaining", "item_revision", 2, "question", "Clarify the target", "state", "awaiting_parent")).put(json("attention_id", "choice", "item_id", "remaining", "item_revision", 2, "question", "Choose an input", "options", new JSONArray().put("Keep original").put("Use updated"), "state", "awaiting_parent")));
    }
    private Fixture recoveryFixture() throws Exception {
        Fixture fixture = new Fixture(); fixture.recoveryFeature = true; fixture.recoveryDetails = recoveryDetails(); fixture.overviewWorks.add(fixture.recoveryDetails.getJSONObject("overview")); return fixture;
    }
    private NativeDialog openWork(MainActivityGoalTest.Harness h, String entry) {
        button(h.get("root"), entry).performClick(); drain(h); NativeWorkAcceptance work = ReflectionHelpers.getField(h.get("remoteAgents"), "workDialog"); return ReflectionHelpers.getField(work, "dialog");
    }
    @Test public void recoveryRequiresBooleanNegotiationAndNeverSendsNewOperationsToOldServers() throws Exception {
        for (Object feature : new Object[] {null, false, "true", 1}) try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            Fixture fixture = recoveryFixture(); fixture.recoveryFeature = feature; prepare(h, fixture); NativeDialog work = openWork(h, "Work acceptance");
            assertTrue(allText(work.body).contains("Interrupted work")); assertNull(button(work.body, "Work details")); assertEquals(List.of("list", "overview"), fixture.workRequests.stream().map(input -> input.optString("operation")).toList());
        }
    }
    @Test public void workRecoveryChecksAndSavesWithoutStartingAndOnlyExplicitContinueCreatesANewTurn() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            Fixture fixture = recoveryFixture(); fixture.failContinue = true; prepare(h, fixture); NativeDialog work = openWork(h, "Work acceptance"); button(work.body, "Work details").performClick(); drain(h);
            for (String line : List.of("Primary stage: Stop unconfirmed", "Candidate accepted · Human confirmed", "Remaining artifact", "workspace_id=isolated", "Keep task-specific review constraints", "missing-host")) assertTrue(line, allText(work.body).contains(line));
            assertFalse(button(work.body, "Continue work").isEnabled()); assertTrue(button(work.body, "Check execution status").isEnabled()); assertTrue(button(work.body, "Your answer") == null);
            assertFalse(button(work.body, "Pause work manually").isEnabled()); assertNull(button(work.body, "Open execution details"));
            button(work.body, "Review candidate").performClick(); drain(h); assertTrue(allText(work.body).contains("Review artifact")); button(work.body, "Back").performClick(); idle();
            android.widget.EditText answer = (android.widget.EditText) description(work.body, "Your answer");
            answer.setText("😀".repeat(256)); idle(); assertTrue(button(work.body, "Save answer only").isEnabled()); answer.setText("😀".repeat(256) + "a"); idle(); assertFalse(button(work.body, "Save answer only").isEnabled());
            answer.setText("New explicitly authorized context"); idle(); button(work.body, "Save answer only").performClick(); drain(h);
            assertTrue(allText(work.body).contains("Saved answer · revision 3: New explicitly authorized context")); assertTrue(allText(work.body).contains("Original question state: awaiting_parent"));
            assertEquals(0, fixture.workRequests.stream().filter(input -> List.of("continue", "check", "pause", "end").contains(input.optString("operation"))).count()); assertEquals(0, fixture.delegatedTurns);
            android.widget.Spinner choice = views(work.body, android.widget.Spinner.class).get(0); choice.setSelection(2); idle();
            List<android.widget.Button> saves = views(work.body, android.widget.Button.class).stream().filter(view -> view.getText().toString().equals("Save answer only")).toList(); saves.get(1).performClick(); drain(h);
            assertTrue(allText(work.body).contains("Saved answer · revision 3: Use updated · 2")); button(work.body, "Check execution status").performClick(); drain(h); assertTrue(button(work.body, "Continue work").isEnabled());
            button(work.body, "Continue work").performClick(); idle(); assertEquals(0, fixture.workRequests.stream().filter(input -> input.optString("operation").equals("continue")).count());
            button(work.body, "Confirm").performClick(); drain(h); assertTrue(allText(work.body).contains("Recovery transport failure")); button(work.body, "Confirm").performClick(); drain(h);
            assertTrue(allText(work.body).contains("Server operation state: Admitted — not completed · admission · new-legal-turn"));
            List<JSONObject> continuing = fixture.workRequests.stream().filter(input -> input.optString("operation").equals("continue")).toList(); assertEquals(2, continuing.size()); assertEquals(continuing.get(0).getString("request_id"), continuing.get(1).getString("request_id"));
            button(work.body, "Check execution status").performClick(); drain(h); button(work.body, "Continue work").performClick(); button(work.body, "Confirm").performClick(); drain(h);
            assertNotEquals(continuing.get(0).getString("request_id"), fixture.workRequests.stream().filter(input -> input.optString("operation").equals("continue")).toList().get(2).getString("request_id"));
            assertTrue(allText(work.body).contains("Server operation state: Reserved — no execution started; check admission · admission"));
            assertFalse(allText(work.body).contains("admission · new-legal-turn"));
            android.widget.EditText reason = (android.widget.EditText) description(work.body, "Reason for manual pause or end"); reason.setText("界".repeat(170) + "ab"); idle(); assertTrue(button(work.body, "End work manually").isEnabled()); reason.setText("界".repeat(171)); idle(); assertFalse(button(work.body, "End work manually").isEnabled());
            for (String action : List.of("Pause work manually", "End work manually")) {
                ((android.widget.EditText) description(work.body, "Reason for manual pause or end")).setText("A real user decision"); idle(); button(work.body, action).performClick(); button(work.body, "Confirm").performClick(); drain(h);
            }
            button(work.body, "Refresh").performClick(); drain(h); assertTrue(allText(work.body).contains("Work was manually ended. This does not confirm acceptance or execution stop.")); assertTrue(allText(work.body).contains("Primary stage: Stop unconfirmed")); assertFalse(button(work.body, "Continue work").isEnabled());
            h.set("chat", Fixture.chat("chat-one").put("can_control", false)); h.call("updateComposer"); assertTrue(work.isShowing()); assertFalse(button(work.body, "Check execution status").isEnabled()); assertTrue(allText(work.body).contains("Read-only access. Details and exact execution references remain available."));
            assertEquals(0, fixture.delegatedTurns); assertTrue(fixture.requests.stream().noneMatch(input -> List.of("delegate", "attention", "cancel").contains(input.optString("operation"))));
            ((NativeRemoteAgents) h.get("remoteAgents")).bind("different-server", "chat-one", true, true, true, false, false, targets()); assertFalse(work.isShowing());
        }
    }
    @Test public void workDetailsRefreshResolvesLatestRevisionAcrossOverviewPages() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            Fixture fixture = recoveryFixture(); prepare(h, fixture); NativeDialog work = openWork(h, "Work acceptance"); button(work.body, "Work details").performClick(); drain(h);
            fixture.recoveryDetails.getJSONObject("overview").put("spec_revision", 4);
            fixture.recoveryDetails.getJSONObject("spec").put("scope", "Revised current scope");
            fixture.recoveryDetails.put("recovery_version", "revised-facts");
            JSONObject unrelated = new JSONObject(fixture.overviewWorks.get(0).toString()).put("work_id", "unrelated-work");
            fixture.overviewWorks.add(0, unrelated);
            button(work.body, "Refresh").performClick(); drain(h);
            assertTrue(allText(work.body).contains("Revised current scope")); assertTrue(allText(work.body).contains("revised-facts"));
            assertEquals(List.of(3, 4), fixture.workRequests.stream().filter(input -> input.optString("operation").equals("details")).map(input -> input.optInt("spec_revision")).toList());
            assertTrue(fixture.workRequests.stream().anyMatch(input -> input.optString("operation").equals("overview") && input.optInt("after") == 2));
            assertTrue(fixture.workRequests.stream().allMatch(input -> List.of("list", "overview", "details").contains(input.optString("operation"))));
            assertEquals(0, fixture.delegatedTurns);
        }
    }
    @Test public void staleCheckCanRetryWithRefreshedFacts() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            Fixture fixture = recoveryFixture();
            fixture.checkStates.add("stale");
            prepare(h, fixture);
            NativeDialog work = openWork(h, "Work acceptance");
            button(work.body, "Work details").performClick(); drain(h);
            button(work.body, "Check execution status").performClick(); drain(h);
            assertTrue(allText(work.body).contains("Refresh work details"));
            button(work.body, "Refresh").performClick(); drain(h);
            button(work.body, "Check execution status").performClick(); drain(h);
            List<JSONObject> checks = fixture.workRequests.stream().filter(input -> input.optString("operation").equals("check")).toList();
            assertEquals(2, checks.size());
            assertEquals("updated-by-another-device", checks.get(1).getString("recovery_version"));
            assertNotEquals(checks.get(0).getString("request_id"), checks.get(1).getString("request_id"));
            assertTrue(allText(work.body).contains("Status checked only"));
        }
    }
    @Test public void incompleteFactsAllowOnlyServerAuthorizedProtectiveActionsAndExactQuestionSaves() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            Fixture fixture = recoveryFixture(); fixture.recoveryDetails.put("complete", false).put("can_continue", true).put("read_only_reason", "facts_incomplete"); fixture.checkStates.addAll(List.of("partial", "checking", "checked"));
            prepare(h, fixture); NativeDialog work = openWork(h, "Work acceptance"); button(work.body, "Work details").performClick(); drain(h);
            assertFalse(button(work.body, "Continue work").isEnabled()); assertTrue(button(work.body, "Check execution status").isEnabled());
            for (String state : List.of("Status check incomplete — retry to finish; no execution started", "Status check in progress — retry to finish; no execution started", "Status checked only — no execution started")) {
                button(work.body, "Check execution status").performClick(); drain(h); assertTrue(allText(work.body).contains("Server operation state: " + state)); assertFalse(button(work.body, "Continue work").isEnabled());
                if (!fixture.checkStates.isEmpty()) { button(work.body, "Refresh").performClick(); drain(h); }
            }
            List<JSONObject> checks = fixture.workRequests.stream().filter(input -> input.optString("operation").equals("check")).toList(); assertEquals(checks.get(0).getString("request_id"), checks.get(1).getString("request_id")); assertEquals(checks.get(0).getString("request_id"), checks.get(2).getString("request_id"));
            button(work.body, "Check execution status").performClick(); drain(h); assertNotEquals(checks.get(0).getString("request_id"), fixture.workRequests.stream().filter(input -> input.optString("operation").equals("check")).toList().get(3).getString("request_id"));
            android.widget.EditText answer = (android.widget.EditText) description(work.body, "Your answer"); assertTrue(answer.isEnabled()); answer.setText("Clarify this exact question"); idle(); button(work.body, "Save answer only").performClick(); drain(h);
            assertTrue(allText(work.body).contains("Saved answer · revision 3: Clarify this exact question"));
            for (String action : List.of("Pause work manually", "End work manually")) {
                android.widget.EditText reason = (android.widget.EditText) description(work.body, "Reason for manual pause or end"); assertTrue(reason.isEnabled()); reason.setText("A real user decision"); idle(); assertTrue(button(work.body, action).isEnabled()); button(work.body, action).performClick(); idle();
                assertEquals(action.equals("Pause work manually") ? 0 : 1, fixture.workRequests.stream().filter(input -> List.of("pause", "end").contains(input.optString("operation"))).count());
                button(work.body, "Confirm").performClick(); drain(h);
            }
            assertEquals(List.of("check", "check", "check", "check", "save_answer", "pause", "end"), fixture.workRequests.stream().filter(input -> !List.of("list", "overview", "details").contains(input.optString("operation"))).map(input -> input.optString("operation")).toList());
            assertEquals(0, fixture.delegatedTurns);
        }
    }
    @Test public void incompleteServerDeniedAndUnknownRecoveryRemainReadOnlyInThreeLanguagesAndExactCallsStayAvailable() throws Exception {
        for (String[] labels : new String[][] {{"en", "Work acceptance", "Work details", "Continue work", "Save answer only", "Check execution status", "Refresh", "Open execution details"}, {"zh-CN", "工作验收", "工作详情", "继续工作", "仅保存补答", "核查执行状态", "刷新", "打开执行详情"}, {"ja", "作業の検収", "作業の詳細", "作業を続行", "回答の保存のみ", "実行状態を確認", "更新", "実行の詳細を開く"}}) {
            try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
                Fixture fixture = recoveryFixture(); JSONObject task = json("task_id", "original-task", "turn_id", "exact-turn", "conversation_id", "child", "project_id", "target", "agent", "codex", "status", "completed", "text", "Original exact execution");
                fixture.extraCalls.put(json("server", "local", "task", task)).put(json("server", "local", "history_only", true, "task", new JSONObject(task.toString()).put("turn_id", "other-turn").put("text", "Unrelated execution")));
                h.set("language", labels[0]); h.call("render"); prepare(h, fixture); tick(); drain(h); NativeDialog work = openWork(h, labels[1]); button(work.body, labels[2]).performClick(); drain(h);
                for (JSONObject patch : List.of(json("complete", false, "can_continue", true, "can_check", false, "can_save_answer", false, "can_pause", false, "can_end", false), json("lifecycle", json("state", "unknown", "version", 1)), json("can_continue", false, "can_check", "true", "can_save_answer", JSONObject.NULL, "can_pause", false, "can_end", false, "read_only_reason", "permission_denied"), json("lifecycle", json("state", "ended", "version", 4), "can_continue", false, "can_check", false, "can_save_answer", false, "can_pause", false, "can_end", false, "read_only_reason", "work_ended"))) {
                    fixture.recoveryDetails = recoveryDetails(); patch.keys().forEachRemaining(key -> NativeRemoteAgents.put(fixture.recoveryDetails, key, patch.opt(key))); button(work.body, labels[6]).performClick(); drain(h);
                    assertFalse(button(work.body, labels[3]).isEnabled()); assertFalse(button(work.body, labels[4]).isEnabled()); assertFalse(button(work.body, labels[5]).isEnabled()); assertNotNull(button(work.body, labels[7])); assertFalse(allText(work.body).contains("work.details"));
                }
                button(work.body, labels[7]).performClick(); drain(h); assertTrue(allText(dialog(h).body).contains("Original exact execution")); assertFalse(allText(dialog(h).body).contains("Unrelated execution")); assertFalse(work.isShowing());
                assertTrue(fixture.workRequests.stream().allMatch(input -> List.of("list", "overview", "details").contains(input.optString("operation"))));
                dialog(h).dismiss(); work = openWork(h, labels[1]); button(work.body, labels[2]).performClick(); drain(h); h.set("chatID", "another-parent"); h.set("chat", Fixture.chat("another-parent")); h.call("updateComposer"); assertFalse(work.isShowing());
            }
        }
    }

    private static JSONObject autoRecovery() {
        return json("can_authorize", true, "can_revoke", false, "complete", true, "attempts", new JSONArray(), "limits", json("min_attempts", 1, "max_attempts", 10, "min_active_seconds", 300, "max_active_seconds", 21600, "min_expires_seconds", 3600, "max_expires_seconds", 604800));
    }
    @Test public void automaticRecoveryRequiresStrictFirstPageNegotiationEvenWhenDetailsContainTheFeature() throws Exception {
        for (Object feature : new Object[] {null, false, "true", 1, true}) try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            Fixture fixture = recoveryFixture(); fixture.autoRecoveryFeature = feature; fixture.recoveryDetails.put("auto_recovery", autoRecovery()); prepare(h, fixture);
            NativeDialog work = openWork(h, "Work acceptance"); button(work.body, "Load more").performClick(); drain(h); button(work.body, "Work details").performClick(); drain(h);
            assertEquals(Boolean.TRUE.equals(feature), button(work.body, "Authorize automatic recovery") != null);
            assertTrue(fixture.workRequests.stream().allMatch(input -> List.of("list", "overview", "details").contains(input.optString("operation"))));
            assertTrue(fixture.workRequests.stream().allMatch(input -> !input.has("request_id") && !input.has("max_attempts") && !input.has("mandate_id")));
        }
    }
    @Test public void automaticRecoveryHasExplicitBoundedBudgetsAndStableRetriesAndProtectiveSelfRevocation() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            Fixture fixture = recoveryFixture(); fixture.autoRecoveryFeature = true; fixture.failAuthorizeAuto = fixture.failRevokeAuto = fixture.revokeWithoutDetails = true;
            fixture.recoveryDetails.put("auto_recovery", autoRecovery()); prepare(h, fixture); NativeDialog work = openWork(h, "Work acceptance"); button(work.body, "Work details").performClick(); drain(h);
            assertFalse(button(work.body, "Continue work").isEnabled()); assertTrue(button(work.body, "Authorize automatic recovery").isEnabled());
            button(work.body, "Authorize automatic recovery").performClick(); idle(); assertEquals(0, fixture.workRequests.stream().filter(input -> input.optString("operation").equals("authorize_auto_recovery")).count());
            String[] labels = {"Maximum automatic new turns", "Maximum active execution time (seconds)", "Authorization validity (seconds)"}, defaults = {"1", "1800", "86400"}; int[] mins = {1, 300, 3600}, maxs = {10, 21600, 604800};
            for (int i = 0; i < labels.length; i++) {
                android.widget.EditText input = (android.widget.EditText) description(work.body, labels[i]); assertEquals(defaults[i], input.getText().toString());
                for (String invalid : new String[] {"", String.valueOf(mins[i] - 1), String.valueOf(maxs[i] + 1), mins[i] + ".5"}) { input.setText(invalid); idle(); assertFalse(button(work.body, "Confirm").isEnabled()); }
                for (int value : new int[] {mins[i], maxs[i]}) { input.setText(String.valueOf(value)); idle(); assertTrue(button(work.body, "Confirm").isEnabled()); }
                input.setText(defaults[i]); idle();
            }
            for (String key : List.of("work.autoRecovery.warning", "work.autoRecovery.budgetHint", "work.autoRecovery.approvalHint", "work.autoRecovery.stopHint")) assertTrue(allText(work.body).contains(NativeText.translate(key, "en")));
            button(work.body, "Confirm").performClick(); drain(h); assertTrue(allText(work.body).contains("Authorization transport failure")); button(work.body, "Confirm").performClick(); drain(h);
            assertTrue(allText(work.body).contains("Authorization operation state: Authorization recorded — no execution started by this action"));
            List<JSONObject> authorized = fixture.workRequests.stream().filter(input -> input.optString("operation").equals("authorize_auto_recovery")).toList(); assertEquals(2, authorized.size()); assertEquals(authorized.get(0).getString("request_id"), authorized.get(1).getString("request_id"));
            JSONObject auto = fixture.recoveryDetails.getJSONObject("auto_recovery"); auto.put("complete", false).put("attempts", new JSONArray().put(json("attempt_id", "attempt-one", "source_turn", "original-turn", "state", "running", "turn_id", "automatic-turn", "reason", "budget_reached")));
            auto.getJSONObject("mandate").put("state", "exhausted").put("attempts_used", 1).put("spent_active_seconds", 1800).put("turn_id", "automatic-turn"); fixture.recoveryDetails.put("complete", false).put("recovery_version", "model-progress-changed");
            button(work.body, "Refresh").performClick(); drain(h);
            for (String line : List.of("Authorization budget exhausted — stop not confirmed", "Automatic turns used / limit: 1 / 1", "Active seconds spent / limit: 1800 / 1800", "attempt_id=attempt-one · source_turn=original-turn · turn_id=automatic-turn")) assertTrue(line, allText(work.body).contains(line));
            h.set("chat", Fixture.chat("chat-one").put("can_control", false)); h.call("updateComposer"); assertTrue(work.isShowing()); assertFalse(button(work.body, "Authorize automatic recovery").isEnabled()); assertTrue(button(work.body, "Revoke automatic recovery").isEnabled());
            button(work.body, "Revoke automatic recovery").performClick(); button(work.body, "Confirm").performClick(); drain(h); assertTrue(allText(work.body).contains("Revocation transport failure")); fixture.recoveryDetails.put("recovery_version", "facts-changed-again");
            button(work.body, "Confirm").performClick(); drain(h); assertTrue(allText(work.body).contains("Authorization operation state: Authorization revoked — stop not confirmed")); assertTrue(allText(work.body).contains(NativeText.translate("work.autoRecovery.detailsUnavailable", "en")));
            assertFalse(allText(work.body).contains("Remaining artifact")); assertNull(button(work.body, "Refresh")); assertNull(button(work.body, "Continue work"));
            List<JSONObject> revoked = fixture.workRequests.stream().filter(input -> input.optString("operation").equals("revoke_auto_recovery")).toList(); assertEquals(2, revoked.size()); assertEquals(revoked.get(0).getString("request_id"), revoked.get(1).getString("request_id")); assertNotEquals(authorized.get(0).getString("request_id"), revoked.get(0).getString("request_id")); assertEquals(0, fixture.delegatedTurns);
        }
    }
    @Test public void automaticRecoveryDoesNotReactivatePausedOrEndedWorkAndLocalizesThreeLanguages() throws Exception {
        for (String[] labels : new String[][] {{"en", "Work acceptance", "Work details", "Authorize automatic recovery", "Refresh"}, {"zh-CN", "工作验收", "工作详情", "授权自动恢复", "刷新"}, {"ja", "作業の検収", "作業の詳細", "自動復旧を許可", "更新"}}) try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            Fixture fixture = recoveryFixture(); fixture.recoveryFeature = null; fixture.autoRecoveryFeature = true; fixture.recoveryDetails.put("auto_recovery", autoRecovery()); h.set("language", labels[0]); h.call("render"); prepare(h, fixture);
            NativeDialog work = openWork(h, labels[1]); button(work.body, labels[2]).performClick(); drain(h);
            assertTrue(button(work.body, labels[3]).isEnabled());
            for (JSONObject patch : List.of(json("complete", false), json("lifecycle", json("state", "paused", "version", 2)), json("lifecycle", json("state", "ended", "version", 2)), json("auto_recovery", autoRecovery().put("can_authorize", "true").put("can_revoke", "true")), json("auto_recovery", autoRecovery().put("can_authorize", false).put("read_only_reason", "configuration_changed")), json("auto_recovery", JSONObject.NULL))) {
                fixture.recoveryDetails = recoveryDetails().put("auto_recovery", autoRecovery()); patch.keys().forEachRemaining(key -> NativeRemoteAgents.put(fixture.recoveryDetails, key, patch.opt(key))); button(work.body, labels[4]).performClick(); drain(h); assertFalse(button(work.body, labels[3]).isEnabled()); assertFalse(allText(work.body).contains("work.autoRecovery"));
            }
            assertTrue(fixture.workRequests.stream().allMatch(input -> List.of("list", "overview", "details").contains(input.optString("operation"))));
        }
    }

    @Test public void workAuthorizationBeforeSubmissionSeparatesRevocationAndTurnLimits() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            Fixture fixture = new Fixture();
            fixture.workGrants = json("auto_delegate", true, "origin_turn", "parent-turn", "items", new JSONArray().put(json(
                    "approval_id", "original", "origin_turn", "parent-turn", "active", true, "deliverable", "Check sources", "agent", "codex",
                    "project_name", "Remote project", "project_id", "target", "server", "remote-server", "server_name", "Remote host", "configuration_digest", "b".repeat(64), "input_digest", "a".repeat(64), "uses", 2)));
            prepare(h, fixture); button(h.get("root"), "Work acceptance").performClick(); drain(h);
            NativeWorkAcceptance work = ReflectionHelpers.getField(h.get("remoteAgents"), "workDialog");
            NativeDialog dialog = ReflectionHelpers.getField(work, "dialog");
            assertTrue(allText(dialog.body).contains("No submitted candidates"));
            button(dialog.body, "Work authorizations").performClick(); drain(h);
            assertTrue(allText(dialog.body).contains("Check sources")); assertTrue(allText(dialog.body).contains("Assignments authorized: 2"));
            assertTrue(allText(dialog.body).contains("Remote host (remote-server) · Remote project (target) · Project directory"));
            assertTrue(allText(dialog.body).contains("Configuration digest: " + "b".repeat(64)));
            assertTrue(allText(dialog.body).contains("Remote authorization applies only on the source host. Target permissions and configuration are rechecked before each delegation."));
            button(dialog.body, "Revoke work authorization").performClick(); drain(h);
            assertTrue(allText(dialog.body).contains("Authorization revoked")); assertTrue(allText(dialog.body).contains("Account setting for ordinary delegation: On"));
            button(dialog.body, "Confirm each delegation").performClick(); drain(h);
            assertTrue(allText(dialog.body).contains("Each delegation requires confirmation"));
            button(dialog.body, "Pause new delegations").performClick(); drain(h);
            assertTrue(allText(dialog.body).contains("New delegations paused")); assertEquals(5, fixture.workRequests.size());
        }
    }

    @Test public void workAcceptanceKeepsHostEvidenceDistinctAndReadOnly() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            Fixture fixture = new Fixture(); fixture.workPassed = fixture.workOrdinary = true; fixture.workVerification = "host_verified";
            fixture.workChecks = new JSONArray().put(json("check_id","objects","description","Verify objects","verifier","git_tree_integrity","sources",new JSONArray().put("host_verified"),"status","passed","source","host_verified","evidence_id","one"));
            fixture.workChecks.put(json("check_id", "prices", "description", "Test prices", "verifier", "isolated_js_test", "sources", new JSONArray().put("host_verified"), "status", "passed", "source", "host_verified", "evidence_id", "prices-result",
                    "test", json("path", "prices.js", "files", new JSONArray().put("rates.json"), "cases", new JSONArray().put(json("input", "5", "expected", "15")))));
            fixture.workCandidate = json("candidate_id", "candidate", "immutable", true, "identity_verified", false, "request", json("kind", "git_commit", "execution", json("server", "remote-server")), "remote", json("share_id", "remote-share", "share_revision", 1, "snapshot_digest", "a".repeat(64)));
            fixture.workHostPage = json("items",new JSONArray().put(json("host_check_id","one","request",json("check_id","objects"),"verifier","git_tree_integrity","status","passed","source","host_verified","checked_by","real-user","result_ref","result-one")),"next",1);
            fixture.workHostPage.getJSONArray("items").getJSONObject(0).put("remote_inputs", json("candidate_id", "candidate", "input_digest", "f".repeat(64), "object_count", 5, "bytes", 180));
            fixture.workHostPage.getJSONArray("items").put(json("host_check_id", "prices-result", "request", json("check_id", "prices"), "verifier", "isolated_js_test", "state", "finished", "status", "passed", "source", "host_verified", "checked_by", "real-user", "environment", "quickjs_wasm_v1",
                    "test", json("approval_id", "allow-once", "engine_digest", "engine", "artifacts", new JSONArray().put(json("path", "prices.js", "content_digest", "script-hash")), "cases", new JSONArray().put(json("index", 1, "exit_status", "returned", "status", "passed", "output_digest", "output-hash")))));
            JSONObject commandSpec = json("image", "sha256:" + "a".repeat(64), "argv", new JSONArray().put("/bin/sh").put("/source/test.sh"));
            fixture.workChecks.put(json("check_id", "build", "description", "Test committed project", "verifier", "isolated_project_command", "command", commandSpec, "sources", new JSONArray().put("host_verified"), "status", "passed"));
            fixture.workHostPage.getJSONArray("items").put(json("host_check_id", "project-result", "request", json("check_id", "build"), "verifier", "isolated_project_command", "state", "finished", "status", "passed", "source", "host_verified", "checked_by", "real-user", "command", json("spec", commandSpec, "approval_id", "command-approval", "runtime_digest", "b".repeat(64), "snapshot_digest", "c".repeat(64), "file_count", 2, "bytes", 30, "exit_code", 0, "output_digest", "d".repeat(64), "output_bytes", 10, "cleanup_confirmed", true)));
            fixture.workReworkPage = json("items", new JSONArray().put(json("rework_id", "rework-one", "state", "pending_acceptance", "resolved", false, "replacement_recorded", false,
                    "target", json("task_id", "new-task", "turn_id", "new-turn"), "cause", json("acceptance_id", "rejection", "candidate_id", "old-candidate", "head", "f".repeat(40), "reason", "Fix missed edge case", "source", "parent_agent", "decided_by", "real-user",
                            "required_checks", new JSONArray().put(json("check_id", "smoke", "status", "failed", "source", "host_verified", "evidence_id", "failed-evidence"))))), "next", 9);
            prepare(h,fixture); button(h.get("root"),"Work acceptance").performClick(); drain(h);
            NativeWorkAcceptance work = ReflectionHelpers.getField(h.get("remoteAgents"),"workDialog");
            NativeDialog dialog = ReflectionHelpers.getField(work,"dialog");
            button(dialog.body,"item · 1 · candidate").performClick(); drain(h);
            assertTrue(allText(dialog.body).contains("Current submission · Host verified"));
            assertTrue(allText(dialog.body).contains("Source-host input verification: candidate · " + "f".repeat(64) + " · Object count: 5 · 180"));
            assertNull(button(dialog.body, "I accept the unverified candidate risk. Required checks and known failures cannot be skipped."));
            ((android.widget.EditText) description(dialog.body, "Decision basis")).setText("Reviewed source-host verification"); idle();
            assertTrue(button(dialog.body, "Accept candidate").isEnabled());
            assertTrue(allText(dialog.body).contains("Host verified · one"));
            assertFalse(allText(dialog.body).contains("human_confirmed"));
            assertTrue(allText(dialog.body).contains("Git tree integrity (not tests)"));
            assertTrue(allText(dialog.body).contains("Isolated JavaScript tests · prices.js"));
            assertTrue(allText(dialog.body).contains("Case 1: \"5\" → \"15\""));
            assertTrue(allText(dialog.body).contains("Run approved by real-user · allow-once"));
            assertTrue(allText(dialog.body).contains("Case 1 · returned · passed · output-hash"));
            assertTrue(allText(dialog.body).contains("prices.js · Host artifact identity · script-hash"));
            for (String expected : List.of("Isolated project command · finished · project-result", "Run approved by real-user · command-approval", "Read-only candidate · File count: 2 · 30", "Exit code: 0", "Check stop confirmed: On", "Output digest: " + "d".repeat(64) + " · 10")) assertTrue(expected, allText(dialog.body).contains(expected));
            android.widget.Spinner result = (android.widget.Spinner)description(dialog.body,"Check result");
            assertEquals(2,result.getAdapter().getCount()); assertEquals("Failed",result.getAdapter().getItem(1));
            button(dialog.body,"Load more · Host check evidence").performClick(); drain(h);
            assertTrue(allText(dialog.body).contains("Git tree integrity (not tests) · result-two"));
            assertNull(button(dialog.body,"Load more · Host check evidence"));
            String handoff = allText(dialog.body);
            for (String expected : List.of("Rework handoffs", "Rework remains unresolved · rework-one", "Rejected candidate: old-candidate · rejection", "Fix missed edge case", "parent_agent · real-user", "HEAD: " + "f".repeat(40), "smoke · failed · host_verified · failed-evidence", "Replacement execution: new-task · new-turn", "Explicit replacement recorded: Off")) assertTrue(expected, handoff.contains(expected));
            button(dialog.body,"Load more · Rework handoffs").performClick(); drain(h);
            assertTrue(allText(dialog.body).contains("Rework accepted · rework-two"));
            assertTrue(allText(dialog.body).contains("Explicit replacement recorded: On"));
            assertNull(button(dialog.body,"Load more · Rework handoffs"));
            assertEquals(List.of("list","review","host_checks","reworks"),fixture.workRequests.stream().map(input->input.optString("operation")).toList());
        }
    }

    @Test public void workAcceptanceSeparatesIndependentReviewFromArtifactIdentity() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            Fixture fixture = new Fixture(); fixture.workPassed = fixture.workOrdinary = true; fixture.workVerification = "independent_review";
            fixture.workChecks = new JSONArray().put(json("check_id","content","description","Review contents","verifier","independent_content_review","review_paths",new JSONArray().put("docs/a.txt").put("docs/b.txt"),"sources",new JSONArray().put("independent_review"),"status","passed","source","independent_review","evidence_id","one"));
            fixture.workReviewPage = json("items",new JSONArray().put(json("review_id","one","request",json("check_id","content"),"state","finished","status","passed","source","independent_review","reviewer","codex","model","test-model","native_session","review-thread","native_turn","review-turn","basis","First review basis","input_digest","input-hash","result_digest","output-hash","artifacts",new JSONArray().put(json("path","docs/a.txt","source","host_artifact_identity","content_digest","file-hash")))),"next",7);
            prepare(h,fixture); button(h.get("root"),"Work acceptance").performClick(); drain(h);
            NativeWorkAcceptance work = ReflectionHelpers.getField(h.get("remoteAgents"),"workDialog");
            NativeDialog dialog = ReflectionHelpers.getField(work,"dialog");
            button(dialog.body,"item · 1 · candidate").performClick(); drain(h);
            String body = allText(dialog.body);
            for (String expected : List.of("Current submission · Independent review", "Content review (not tests)", "docs/b.txt", "First review basis", "docs/a.txt · Host artifact identity · file-hash", "review-thread · review-turn")) assertTrue(expected, body.contains(expected));
            assertFalse(body.contains("Host verified")); assertFalse(body.contains("Human confirmed"));
            assertEquals(2, ((android.widget.Spinner)description(dialog.body,"Check result")).getAdapter().getCount());
            button(dialog.body,"Load more · Independent review evidence").performClick(); drain(h);
            assertTrue(allText(dialog.body).contains("Second review basis"));
            assertEquals(List.of("list","review","independent_reviews"),fixture.workRequests.stream().map(input->input.optString("operation")).toList());
        }
    }

    @Test public void workAcceptanceReportsFailuresAndSubmitsOnlyCompleteStartedChecks() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            Fixture fixture = new Fixture();
            fixture.workChecks = new JSONArray();
            for (String id : new String[] {"smoke", "automated", "partial", "untouched"}) fixture.workChecks.put(json("check_id", id, "description", id,
                    "sources", new JSONArray().put(id.equals("automated") ? "host_verified" : "human_confirmed"), "status", id.equals("smoke") || id.equals("automated") ? "passed" : "missing"));
            prepare(h, fixture); button(h.get("root"), "Work acceptance").performClick(); drain(h);
            NativeWorkAcceptance work = ReflectionHelpers.getField(h.get("remoteAgents"), "workDialog");
            NativeDialog dialog = ReflectionHelpers.getField(work, "dialog");
            button(dialog.body, "item · 1 · candidate").performClick(); drain(h);
            List<android.widget.Spinner> statuses = views(dialog.body, android.widget.Spinner.class);
            List<android.widget.EditText> bases = views(dialog.body, android.widget.EditText.class);
            View record = button(dialog.body, "Record check confirmation"); assertFalse(record.isEnabled());
            assertEquals(4, statuses.size()); assertEquals(2, statuses.get(1).getAdapter().getCount()); assertEquals("Failed", statuses.get(1).getAdapter().getItem(1));
            for (int i = 0; i < 2; i++) { statuses.get(i).setSelection(i == 0 ? 2 : 1); bases.get(i).setText("Failure against exact candidate"); } idle();
            assertTrue(record.isEnabled());
            bases.get(2).setText("Started basis"); idle(); assertFalse(record.isEnabled());
            bases.get(2).setText(""); statuses.get(2).setSelection(1); idle(); assertFalse(record.isEnabled());
            bases.get(2).setText("   "); idle(); assertFalse(record.isEnabled());
            statuses.get(2).setSelection(0); bases.get(2).setText(""); idle(); assertTrue(record.isEnabled());
            record.performClick(); drain(h);
            List<JSONObject> confirmations = fixture.workRequests.stream().filter(input -> input.optString("operation").equals("confirm_checks")).toList(); assertEquals(1, confirmations.size());
            JSONArray confirmed = confirmations.get(0).getJSONArray("checks"); assertEquals(2, confirmed.length());
            for (int i = 0; i < 2; i++) { assertEquals(i == 0 ? "smoke" : "automated", confirmed.getJSONObject(i).getString("check_id")); assertEquals("failed", confirmed.getJSONObject(i).getString("status")); assertEquals("Failure against exact candidate", confirmed.getJSONObject(i).getString("basis")); }
            assertTrue(allText(dialog.body).contains("smoke · smoke · failed")); assertTrue(allText(dialog.body).contains("automated · automated · failed"));
            assertTrue(allText(dialog.body).contains("partial · partial · missing")); assertTrue(allText(dialog.body).contains("untouched · untouched · missing"));
        }
    }
    private <T extends View> List<T> views(View view, Class<T> type) {
        List<T> result = new ArrayList<>();
        if (type.isInstance(view)) result.add(type.cast(view));
        if (view instanceof ViewGroup group) for (int i = 0; i < group.getChildCount(); i++) result.addAll(views(group.getChildAt(i), type));
        return result;
    }

    @Test public void dynamicDSHUsesRemoteCatalogAndOmitsDefaults() throws Exception {
        for (boolean choose : new boolean[] {false, true}) try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            Fixture fixture = new Fixture(); fixture.dynamic = true; prepare(h, fixture);
            chooseProject(h, "Build project");
            NativeRemoteAgents remote = h.get("remoteAgents");
            assertEquals("deepseek-harness", remote.selection.backend); assertTrue(remote.ready());
            assertEquals(View.VISIBLE, h.composer().permission.getVisibility());
            if (choose) {
                h.composer().model.performClick();
                NativePopover popup = ((NativeUi) h.get("ui")).activePopover;
                View model = popup.content.findViewWithTag("config:model:model-two");
                assertNotNull(allText(popup.content), model); model.performClick(); drain(h);
                JSONObject directory = ReflectionHelpers.getField(remote, "configDirectory");
                assertEquals("high", directory.getJSONArray("config_options").getJSONObject(2).getJSONArray("options").getJSONObject(0).getString("value"));
                View provider = popup.content.findViewWithTag("config:provider:provider-one");
                assertNotNull(allText(popup.content), provider); provider.performClick(); drain(h);
                popup.dismiss(); h.composer().permission.performClick();
                popup = ((NativeUi) h.get("ui")).activePopover;
                View permission = popup.content.findViewWithTag("config:permission:ask");
                assertNotNull(allText(popup.content), permission); permission.performClick(); drain(h); popup.dismiss();
            }
            h.send("Remote DSH request"); drain(h);
            JSONObject sent = fixture.requests.stream().filter(input -> input.optString("operation").equals("delegate")).findFirst().orElseThrow();
            assertEquals("deepseek-harness", sent.getString("agent"));
            assertFalse(sent.has("model")); assertFalse(sent.has("reasoning_effort"));
            assertEquals(choose, sent.has("config_options"));
            if (choose) {
                JSONObject values = sent.getJSONObject("config_options");
                assertEquals("model-two", values.getString("model")); assertEquals("provider-one", values.getString("provider")); assertEquals("ask", values.getString("permission"));
                assertEquals(3, values.length());
            }
            assertTrue(fixture.requests.stream().anyMatch(input -> input.optString("operation").equals("dsh-delegation")));
            assertTrue(fixture.requests.stream().noneMatch(input -> input.optString("operation").equals("agents") && input.has("config_options")));
        }
    }

    @Test public void dynamicACPNegotiatesItsOwnCatalogAndOmitsLegacyFields() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            Fixture fixture = new Fixture(); fixture.acp = true; prepare(h, fixture);
            chooseProject(h, "Build project");
            NativeRemoteAgents remote = h.get("remoteAgents");
            assertEquals("codex", remote.selection.backend);
            assertTrue(fixture.requests.stream().anyMatch(input -> input.optString("operation").equals("acp-delegation")));
            assertTrue(fixture.requests.stream().anyMatch(input -> input.optString("operation").equals("agents-acp")));

            h.composer().model.performClick();
            NativePopover popup = ((NativeUi) h.get("ui")).activePopover;
            View acpTab = description(popup.content, "Antigravity");
            assertNotNull(allText(popup.content), acpTab);
            acpTab.performClick();
            drain(h);
            JSONObject requested = fixture.requests.stream()
                    .filter(input -> input.optString("operation").equals("config"))
                    .reduce((first, second) -> second).orElseThrow();
            assertEquals("acp:antigravity", requested.getString("agent"));

            View model = popup.content.findViewWithTag("config:model:model-two");
            assertNotNull(allText(popup.content), model);
            model.performClick();
            drain(h);
            assertEquals("acp:antigravity", remote.selection.backend);
            assertTrue(remote.ready());
            assertEquals(View.GONE, h.composer().permission.getVisibility());

            h.send("Remote ACP request"); drain(h);
            JSONObject sent = fixture.requests.stream()
                    .filter(input -> input.optString("operation").equals("delegate"))
                    .findFirst().orElseThrow();
            assertEquals("acp:antigravity", sent.getString("agent"));
            assertFalse(sent.has("model"));
            assertFalse(sent.has("reasoning_effort"));
            assertTrue(sent.has("config_options"));
            assertEquals("model-two", sent.getJSONObject("config_options").getString("model"));
        }
    }

    @Test public void dynamicAgentSwitchingFiltersUnnegotiatedACPAndGuardsStalePopupTarget() throws Exception {
        // 1. Unnegotiated ACP in agents-dynamic is filtered out.
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            Fixture fixture = new Fixture(); fixture.dynamic = true; fixture.leakACPInDynamic = true; prepare(h, fixture);
            chooseProject(h, "Build project");
            NativeRemoteAgents remote = h.get("remoteAgents");
            JSONArray listed = ReflectionHelpers.getField(remote, "agents");
            for (int i = 0; i < listed.length(); i++) {
                assertNotEquals("acp:antigravity", listed.getJSONObject(i).optString("backend"));
            }
        }
        // 2. Disabled legacy codex switches automatically to available ACP, and unavailable empty catalog allows default delegation.
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            Fixture fixture = new Fixture(); fixture.acp = true; fixture.codexDisabled = true; fixture.acpUnavailableDefaultOnly = true; prepare(h, fixture);
            chooseProject(h, "Build project");
            NativeRemoteAgents remote = h.get("remoteAgents");
            assertEquals("acp:antigravity", remote.selection.backend);
            assertTrue(remote.ready());
            h.send("Default ACP request"); drain(h);
            JSONObject sent = fixture.requests.stream().filter(input -> input.optString("operation").equals("delegate")).findFirst().orElseThrow();
            assertEquals("acp:antigravity", sent.getString("agent"));
            assertFalse(sent.has("config_options"));
        }
        // 3. Previewing ACP while DSH is selected loads ACP catalog, hides DSH controls below, and rejects stale popup changes after conversation drift.
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            Fixture fixture = new Fixture(); fixture.dynamic = true; fixture.acp = true; fixture.leakACPInDynamic = true; prepare(h, fixture);
            chooseProject(h, "Build project");
            NativeRemoteAgents remote = h.get("remoteAgents");
            assertEquals("deepseek-harness", remote.selection.backend);
            JSONArray listed = ReflectionHelpers.getField(remote, "agents");
            int acpCount = 0;
            for (int i = 0; i < listed.length(); i++) if ("acp:antigravity".equals(listed.getJSONObject(i).optString("backend"))) ++acpCount;
            assertEquals(1, acpCount);
            h.composer().model.performClick();
            NativePopover popup = ((NativeUi) h.get("ui")).activePopover;
            View acpTab = description(popup.content, "Antigravity");
            assertNotNull(allText(popup.content), acpTab);
            acpTab.performClick(); drain(h);
            // Previewing ACP must load ACP's model choices and must not render DSH's provider/effort options.
            assertNotNull(allText(popup.content), popup.content.findViewWithTag("config:model:model-two"));
            assertNull(popup.content.findViewWithTag("config:provider:provider-one"));
            // Simulate conversation drift while popup is open: clicking preview model must be rejected.
            ReflectionHelpers.setField(remote, "conversation", "drifted-conversation");
            popup.content.findViewWithTag("config:model:model-two").performClick(); drain(h);
            assertEquals("deepseek-harness", remote.selection.backend);
        }
    }

    @Test public void remoteDSHCatalogFailureOrGenerationChangeNeverDelegates() throws Exception {
        for (boolean generation : new boolean[] {false, true}) try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            Fixture fixture = new Fixture(); fixture.dynamic = true; fixture.configUnavailable = !generation; fixture.changedGeneration = generation;
            prepare(h, fixture); chooseProject(h, "Build project");
            NativeRemoteAgents remote = h.get("remoteAgents");
            assertFalse(remote.ready()); assertFalse(h.composer().send.isEnabled());
            h.send("Must not run"); drain(h);
            assertTrue(fixture.requests.stream().noneMatch(input -> input.optString("operation").equals("delegate")));
            h.set("chatID", "other-parent"); h.set("chat", Fixture.chat("other-parent")); h.call("updateComposer");
            assertFalse(remote.targeted());
            assertEquals(0, ((JSONObject) ReflectionHelpers.getField(remote, "configChoices")).length());
        }
    }

    @Test public void mentionSelectsAuthorizedProjectPreservesTextAndDelegatesWithoutLocalAgent() throws Exception {
        for (boolean existing : new boolean[] {true, false}) try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(existing)) {
            Fixture fixture = new Fixture(); prepare(h, fixture);
            open(h, "Analyze @Trust"); drain(h);
            screenshot(h, "mention-servers");
            assertTrue(h.composer().input.hasFocus());
            row(h, "Trusted B").performClick(); drain(h);
            screenshot(h, "mention-projects");
            key(h, KeyEvent.KEYCODE_DPAD_LEFT); row(h, "Trusted B").performClick(); drain(h);
            assertTrue(row(h, "Read project").detail.getText().toString().contains("Read-only"));
            assertFalse(row(h, "Read project").isEnabled());
            row(h, "Read project").performClick(); key(h, KeyEvent.KEYCODE_ENTER); key(h, KeyEvent.KEYCODE_TAB);
            assertEquals("Analyze @", h.composer().input.getText().toString());
            assertNull(description(h.composer(), "Remove remote target"));
            assertTrue(h.composer().commands.menu.isShowing());
            assertTrue(h.io.jobs.isEmpty());
            assertTrue(fixture.requests.stream().noneMatch(input -> input.optString("operation").equals("agents")));
            row(h, "Build project").performClick(); drain(h);
            assertEquals("Analyze", h.composer().input.getText().toString()); assertTrue(h.composer().send.isEnabled());
            h.composer().model.performClick();
            NativePopover popup = ((NativeUi) h.get("ui")).activePopover;
            assertNotNull(allText(popup.content), description(popup.content, "Remote Model"));
            popup.dismiss();
            fixture.failDelegate = true; h.send("Inspect remote project"); drain(h);
            assertEquals("Inspect remote project", h.composer().input.getText().toString());
            h.call("sendOrStop"); drain(h);
            List<JSONObject> sent = fixture.requests.stream().filter(input -> input.optString("operation").equals("delegate")).toList();
            assertEquals(2, sent.size()); assertEquals(sent.get(0).getString("request_id"), sent.get(1).getString("request_id"));
            JSONObject input = sent.get(1);
            assertEquals(existing ? "chat-one" : "created-chat", input.getString("origin_chat"));
            assertEquals("server-b", input.getString("server")); assertEquals("project-b", input.getString("project"));
            assertEquals("Inspect remote project", input.getString("message")); assertEquals("remote-model", input.getString("model"));
            assertEquals("low", input.getString("reasoning_effort")); assertFalse(input.has("mcp_servers"));
            assertTrue(MainActivityGoalTest.ShadowClient.calls.stream().noneMatch(call -> call.get(1).endsWith("/messages")));
            assertEquals("", h.composer().input.getText().toString());
            ((NativeRemoteAgents) h.get("remoteAgents")).reset();
            assertFalse(((NativeRemoteAgents) h.get("remoteAgents")).targeted());
        }
    }

    @Test public void readOnlyProjectCannotResumeAnExistingRemoteConversation() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            Fixture fixture = new Fixture(); fixture.projectWritable = false;
            fixture.task = json("task_id", "mcp-task", "project_id", "project-b", "project_name", "Build project",
                    "conversation_id", "mcp-conversation", "agent", "codex", "status", "completed", "text", "MCP final answer");
            prepare(h, fixture);
            Shadows.shadowOf(Looper.getMainLooper()).idleFor(java.time.Duration.ofMillis(1500)); drain(h);
            h.composer().input.setText("Keep this draft");
            button(h.composer(), "Agent calls · 1 conversations · 1 executions · Completed 1").performClick();
            callRow(dialog(h).body, "@Trusted B/Build project · Completed").performClick();
            button(dialog(h).body, "Continue conversation").performClick(); drain(h);
            assertFalse(((NativeRemoteAgents) h.get("remoteAgents")).targeted());
            assertEquals("Keep this draft", h.composer().input.getText().toString());
            assertTrue(h.io.jobs.isEmpty());
            assertTrue(fixture.requests.stream().noneMatch(input -> input.optString("operation").equals("agents") || input.optString("operation").equals("delegate")));
            assertNotNull(button(dialog(h).body, "Remote history"));
            fixture.projectWritable = true;
            button(dialog(h).body, "Continue conversation").performClick(); drain(h); drain(h);
            NativeRemoteAgents remote = h.get("remoteAgents");
            assertTrue(remote.ready());
            fixture.extraCalls.put(json("server", "server-b", "task", fixture.task, "continuation_blocked", true));
            fixture.task = null; tick(); drain(h);
            assertFalse(remote.ready()); assertFalse(h.composer().send.isEnabled());
            button(h.composer(), "New remote conversation").performClick(); idle();
            assertTrue(remote.ready());
            assertEquals("Keep this draft", h.composer().input.getText().toString());
        }
    }

    @Test public void structuredWorkBlocksEveryRoundAndLateContinuationWithoutHidingHistory() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            Fixture fixture = new Fixture();
            JSONObject latest = json("server", "server-b", "task", json("task_id", "latest", "project_id", "project-b", "project_name", "Build project",
                    "conversation_id", "child", "agent", "codex", "status", "completed", "updated_at", 2, "text", "Final result"));
            fixture.extraCalls.put(latest).put(json("server", "server-b", "task", json("task_id", "older", "project_id", "project-b",
                    "conversation_id", "child", "agent", "codex", "status", "completed", "updated_at", 1)));
            prepare(h, fixture); tick(); drain(h);
            button(h.composer(), "Agent calls · 1 conversations · 2 executions · Completed 1").performClick();
            callRow(dialog(h).body, "@Trusted B/Build project · Completed").performClick();
            button(dialog(h).body, "Continue conversation").performClick();
            Runnable projects = h.io.jobs.remove(0);
            latest.put("continuation_blocked", true); tick(); drain(h);
            assertNull(button(dialog(h).body, "Continue conversation"));
            assertNotNull(button(dialog(h).body, "Remote history")); assertNotNull(button(dialog(h).body, "Use result as context"));
            projects.run(); idle(); drain(h);
            assertFalse(((NativeRemoteAgents) h.get("remoteAgents")).targeted());
            button(dialog(h).body, "Visible round 1 · Completed").performClick();
            assertNull(button(dialog(h).body, "Continue conversation"));
            assertTrue(allText(dialog(h).body).contains("This work conversation cannot be continued."));
        }
    }

    @Test public void remoteResultsApprovalsHistoryAndContinuationUseTheNativeTaskPanel() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            Fixture fixture = new Fixture(); prepare(h, fixture); chooseProject(h, "Build project");
            h.send("Work remotely"); drain(h);
            View calls = button(h.composer(), "Agent calls · 1 conversations · 1 executions · Approval required 1"); assertNotNull(calls); calls.performClick();
            callRow(dialog(h).body, "@Trusted B/Build project · Approval required").performClick();
            assertNull(button(dialog(h).body, "Use result as context"));
            assertNotNull(button(dialog(h).body, "Remote history"));
            android.widget.CompoundButton confirm = checkbox(dialog(h).body); assertNotNull(confirm); confirm.setChecked(true);
            fixture.remoteReceipt = new JSONObject(fixture.task.toString()).put("status", "running").put("updated_at", 1);
            fixture.remoteReceipt.remove("pending_approval");
            fixture.task.put("updated_at", 1000).put("progress", "New live progress");
            tick(); drain(h);
            assertSame("Receipt polling must not replace the human's approval form", confirm, checkbox(dialog(h).body));
            drain(h);
            assertTrue(allText(dialog(h).body).contains("New live progress"));
            assertSame("New progress must not replace the human's approval form", confirm, checkbox(dialog(h).body));
            assertTrue(confirm.isChecked());
            fixture.remoteReceipt = null;
            View allow = button(dialog(h).body, "Allow once"); assertNotNull(allow); allow.performClick(); drain(h); drain(h);
            assertNotNull(button(dialog(h).body, "Use result as context"));
            button(dialog(h).body, "Remote history").performClick(); drain(h);
            assertTrue(allText(dialog(h).body).contains("Latest remote history"));
            button(dialog(h).body, "Load older messages").performClick(); drain(h);
            assertTrue(allText(dialog(h).body).contains("Earlier remote history")); dialog(h).dismiss();
            button(h.composer(), "Agent calls · 1 conversations · 1 executions · Completed 1").performClick();
            callRow(dialog(h).body, "@Trusted B/Build project · Completed").performClick();
            button(dialog(h).body, "Use result as context").performClick();
            JSONObject context = new JSONObject(h.composer().input.getText().toString());
            assertEquals("**Completed remote answer**", context.getString("reference_output"));
            assertFalse(context.toString().contains("Working remotely")); assertFalse(((NativeRemoteAgents) h.get("remoteAgents")).targeted());
            button(h.composer(), "Agent calls · 1 conversations · 1 executions · Completed 1").performClick();
            callRow(dialog(h).body, "@Trusted B/Build project · Completed").performClick();
            button(dialog(h).body, "Continue conversation").performClick(); drain(h); drain(h);
            h.send("Follow up"); drain(h);
            assertEquals("remote-conversation", fixture.requests.stream().filter(input -> input.optString("operation").equals("delegate")).reduce((first, last) -> last).orElseThrow().getString("conversation_id"));
            button(h.composer(), "Agent calls · 1 conversations · 2 executions · Approval required 1").performClick();
            callRow(dialog(h).body, "@Trusted B/Build project · Approval required").performClick();
            button(dialog(h).body, "Stop response").performClick(); drain(h);
            assertNull(button(dialog(h).body, "Use result as context"));
        }
    }

    @Test public void continuingRemoteConversationKeepsItsAgentUntilStartingANewConversation() throws Exception {
        for (boolean resume : new boolean[] {false, true}) try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            Fixture fixture = new Fixture(); fixture.bothAgents = true;
            if (resume) fixture.task = json("task_id", "remote-task", "project_id", "project-b", "project_name", "Build project",
                    "conversation_id", "remote-conversation", "agent", "codex", "model", "remote-model", "status", "completed", "text", "Prior result");
            prepare(h, fixture);
            if (resume) {
                Shadows.shadowOf(Looper.getMainLooper()).idleFor(java.time.Duration.ofMillis(1500)); drain(h);
                button(h.composer(), "Agent calls · 1 conversations · 1 executions · Completed 1").performClick();
                callRow(dialog(h).body, "@Trusted B/Build project · Completed").performClick();
                button(dialog(h).body, "Continue conversation").performClick(); drain(h); drain(h);
            } else {
                chooseProject(h, "Build project");
                h.composer().model.performClick();
                NativePopover allAgents = ((NativeUi) h.get("ui")).activePopover;
                View claudeTab = description(allAgents.content, "Claude"); assertNotNull(claudeTab); claudeTab.performClick();
                assertNotNull(description(allAgents.content, "Claude Remote Model"));
                description(allAgents.content, "Codex").performClick(); allAgents.dismiss();
                h.send("Initial remote task"); drain(h);
            }
            h.composer().model.performClick();
            NativePopover menu = ((NativeUi) h.get("ui")).activePopover;
            assertNull("A continued Codex conversation cannot select Claude", description(menu.content, "Claude Remote Model"));
            View model = description(menu.content, "Other Remote Model");
            assertNotNull("Models within the conversation's Agent stay available", model); model.performClick(); menu.dismiss();
            h.send("Continue with another model"); drain(h);
            JSONObject continued = fixture.requests.stream().filter(input -> input.optString("operation").equals("delegate")).reduce((first, last) -> last).orElseThrow();
            assertEquals("remote-conversation", continued.getString("conversation_id"));
            assertEquals("codex", continued.getString("agent")); assertEquals("other-remote-model", continued.getString("model"));
            View fresh = button(h.composer(), "New remote conversation"); assertNotNull(fresh); fresh.performClick();
            h.composer().model.performClick(); menu = ((NativeUi) h.get("ui")).activePopover;
            View claudeTab = description(menu.content, "Claude"); assertNotNull(claudeTab); claudeTab.performClick();
            View claude = description(menu.content, "Claude Remote Model"); assertNotNull(claude); claude.performClick(); menu.dismiss();
            h.send("New task for Claude"); drain(h);
            JSONObject created = fixture.requests.stream().filter(input -> input.optString("operation").equals("delegate")).reduce((first, last) -> last).orElseThrow();
            assertEquals("", created.getString("conversation_id")); assertEquals("claude", created.getString("agent"));
        }
    }

    @Test public void lateProjectRepliesCannotRestoreTargetsAfterNavigation() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            Fixture fixture = new Fixture(); prepare(h, fixture); open(h, "@Trust"); drain(h);
            row(h, "Trusted B").performClick(); assertEquals(1, h.io.jobs.size());
            Runnable delayed = h.io.jobs.remove(0);
            ReflectionHelpers.callInstanceMethod(h.activity, "newChat", ReflectionHelpers.ClassParameter.from(String.class, "project-one"));
            delayed.run(); idle();
            assertFalse(((NativeRemoteAgents) h.get("remoteAgents")).targeted());
            assertEquals("", h.composer().input.getText().toString()); assertFalse(h.composer().commands.menu.isShowing());
        }
    }

    @Test public void sendSelectsTheOpenMentionAndRoutesSlashCommandsToTheRemoteAgent() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            Fixture fixture = new Fixture(); prepare(h, fixture); open(h, "@Trust"); drain(h);
            h.call("sendOrStop"); drain(h);
            key(h, KeyEvent.KEYCODE_DPAD_DOWN); h.call("sendOrStop"); drain(h);
            assertTrue(((NativeRemoteAgents) h.get("remoteAgents")).targeted());
            h.composer().input.setText("/review remote changes"); idle();
            assertFalse(h.composer().commands.menu.isShowing()); h.call("sendOrStop"); drain(h);
            assertEquals("/review remote changes", fixture.requests.stream().filter(input -> input.optString("operation").equals("delegate")).findFirst().orElseThrow().getString("message"));
            assertTrue(MainActivityGoalTest.ShadowClient.calls.stream().noneMatch(call -> call.get(1).endsWith("/messages") || call.get(1).endsWith("/commands")));
        }
    }

    @Test public void mentionMatchingNoServerIsSentAsTextWithoutAnMcpField() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            Fixture fixture = new Fixture(); prepare(h, fixture);
            h.composer().input.setText("Ask @nobody"); idle(); drain(h);
            assertFalse("A mention that matches no server opens no list", h.composer().commands.menu.isShowing());
            h.call("sendOrStop"); drain(h);
            List<String> request = MainActivityGoalTest.ShadowClient.calls.stream().filter(call -> call.get(1).endsWith("/messages")).findFirst().orElseThrow();
            JSONObject input = new JSONObject(request.get(2));
            assertEquals("Ask @nobody", input.getString("message"));
            // Servers that predate MCP selection reject the unknown field.
            assertFalse(input.has("mcp_servers"));
        }
    }

    @Test public void composerOmitsManualMcpSelectionAndMetadataWithOrWithoutLegacyCatalog() throws Exception {
        for (boolean legacyCatalog : new boolean[] {true, false}) try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            Fixture fixture = new Fixture(); prepare(h, fixture);
            if (legacyCatalog) h.<JSONObject>get("permissionCatalog").put("commands", new JSONArray()
                    .put(json("name", "mcp", "kind", "control", "aliases", new JSONArray().put("mcp-tools")))
                    .put(json("name", "MCP", "kind", "prompt"))
                    .put(json("name", "plan", "kind", "control")));
            h.call("updateComposer");
            open(h, "/");
            assertNotNull(row(h, "Plan mode"));
            assertTrue(h.composer().commands.options.stream().noneMatch(item ->
                    item.title.getText().toString().replaceFirst("^/", "").equalsIgnoreCase("mcp")));
            for (String command : new String[] {"/mcp", "/MCP", "/mcp-tools"}) {
                h.send(command);
                assertFalse(h.composer().commands.clientMenuShowing());
                assertEquals("No matching agent commands", h.<String>get("goalError"));
                assertTrue(h.io.jobs.isEmpty());
            }
            assertTrue(MainActivityGoalTest.ShadowClient.calls.isEmpty());
            assertNull(description(h.composer(), "Remove remote agent MCP"));

            String message = "Explain the old /mcp command";
            h.send(message); drain(h);
            List<String> sent = MainActivityGoalTest.ShadowClient.calls.stream()
                    .filter(call -> call.get(1).endsWith("/messages")).findFirst().orElseThrow();
            JSONObject input = new JSONObject(sent.get(2));
            assertEquals(message, input.getString("message"));
            assertFalse(input.has("mcp_servers"));

            h.set("chat", Fixture.chat("chat-one")); h.call("renderChat");
            Object draft = ReflectionHelpers.callInstanceMethod(h.activity, "draft");
            Class<?> type = Class.forName("com.cloudgeek.spool.android.MainActivity$Attachment");
            Object file = ReflectionHelpers.callConstructor(type, ReflectionHelpers.ClassParameter.from(String.class, "note.txt"),
                    ReflectionHelpers.ClassParameter.from(String.class, "text/plain"), ReflectionHelpers.ClassParameter.from(byte[].class, new byte[] {65}));
            List<Object> files = ReflectionHelpers.getField(draft, "files"); files.add(file);
            h.send("Local attachment task"); drain(h);
            List<String> upload = MainActivityGoalTest.ShadowClient.calls.stream().filter(call -> call.get(0).equals("UPLOAD")).findFirst().orElseThrow();
            JSONObject fields = new JSONObject(upload.get(2)).getJSONObject("fields");
            assertEquals("Local attachment task", fields.getString("message"));
            assertFalse(fields.has("mcp_servers"));

            h.set("chat", Fixture.chat("chat-one")); h.call("renderChat");
            chooseProject(h, "Build project");
            assertNotNull(description(h.composer(), "Remove remote target"));
        }
    }

    @Test public void serverCreatedCallsAppearWithoutSelectingARemoteTargetAndPauseInBackground() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            Fixture fixture = new Fixture(); fixture.task = json("task_id", "mcp-task", "project_id", "project-b", "project_name", "Build project",
                    "conversation_id", "mcp-conversation", "agent", "codex", "status", "completed", "text", "MCP final answer");
            prepare(h, fixture);
            Shadows.shadowOf(Looper.getMainLooper()).idleFor(java.time.Duration.ofMillis(1500)); drain(h);
            assertNotNull(button(h.composer(), "Agent calls · 1 conversations · 1 executions · Completed 1"));
            assertFalse(((NativeRemoteAgents) h.get("remoteAgents")).targeted());
            h.set("foreground", false); h.call("updateComposer");
            int count = fixture.requests.size();
            Shadows.shadowOf(Looper.getMainLooper()).idleFor(java.time.Duration.ofSeconds(3)); drain(h);
            assertEquals(count, fixture.requests.size());
        }
    }

    @Test public void localAndFederatedReportsShareControlsButOnlyLocalOpensTheChildChat() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            Fixture fixture = new Fixture();
            fixture.localTask = json("task_id", "shared-task", "conversation_id", "local-child", "turn_id", "local-turn",
                    "project_id", "project-one", "project_name", "Project", "agent", "codex", "status", "awaiting_approval",
                    "progress", "Local progress", "truncated", true,
                    "pending_approval", json("id", "local-approval", "title", "Local approval", "fields", new JSONArray()
                            .put(json("name", "confirm", "label", "Confirm local action", "type", "boolean"))));
            fixture.task = json("task_id", "shared-task", "project_id", "project-b", "project_name", "Build project",
                    "conversation_id", "remote-conversation", "agent", "codex", "status", "completed", "text", "Remote final answer");
            h.set("projects", new JSONArray().put(json("id", "project-one", "name", "Project", "can_create", true, "can_upload", true)));
            prepare(h, fixture);
            Shadows.shadowOf(Looper.getMainLooper()).idleFor(java.time.Duration.ofMillis(1500)); drain(h);
            h.composer().input.setText("@local"); idle(); drain(h);
            assertFalse(h.composer().commands.clientMenuShowing());
            button(h.composer(), "Agent calls · 2 conversations · 2 executions · Approval required 1 · Completed 1").performClick();
            assertNotNull(callRow(dialog(h).body, "@Trusted B/Build project · Completed"));
            callRow(dialog(h).body, "Local / Project · Approval required").performClick();
            assertTrue(allText(dialog(h).body).contains("Local progress"));
            assertNotNull(button(dialog(h).body, "Open child chat"));
            assertNotNull(button(dialog(h).body, "Stop response"));
            assertNull(button(dialog(h).body, "Continue conversation"));
            android.widget.CompoundButton confirm = checkbox(dialog(h).body);
            confirm.setChecked(true);
            fixture.localReceipt = new JSONObject(fixture.localTask.toString()).put("status", "running");
            fixture.localReceipt.remove("pending_approval");
            try {
                JSONObject latest = new JSONObject(fixture.localTask.toString());
                fixture.localTask.put("status", "running"); fixture.localTask.remove("pending_approval");
                tick(); h.io.run();
                assertSame(confirm, checkbox(dialog(h).body));
                assertTrue(confirm.isChecked());
                drain(h);
                assertNull(checkbox(dialog(h).body));
                fixture.localTask = latest;
                latest.getJSONObject("pending_approval").put("id", "replacement-approval").put("title", "Replacement approval");
                tick(); drain(h);
                assertTrue(allText(dialog(h).body).contains("Replacement approval"));
                assertNotSame(confirm, checkbox(dialog(h).body));
                assertFalse(checkbox(dialog(h).body).isChecked());
            } finally { fixture.localReceipt = null; }
            checkbox(dialog(h).body).setChecked(true);
            button(dialog(h).body, "Allow once").performClick(); drain(h);
            assertTrue(allText(dialog(h).body).contains("Completed local answer"));
            assertNull(button(dialog(h).body, "Continue conversation"));
            button(dialog(h).body, "Conversation history").performClick(); drain(h);
            assertTrue(allText(dialog(h).body).contains("Local child transcript"));
            dialog(h).dismiss();
            fixture.localTask.put("status", "running").put("turn_id", "local-stop-turn");
            Shadows.shadowOf(Looper.getMainLooper()).idleFor(java.time.Duration.ofMillis(1500)); drain(h);
            button(h.composer(), "Agent calls · 2 conversations · 2 executions · Running 1 · Completed 1").performClick();
            callRow(dialog(h).body, "Local / Project · Running").performClick();
            button(dialog(h).body, "Stop response").performClick(); drain(h);
            assertNotNull(button(h.composer(), "Agent calls · 2 conversations · 2 executions · Stopped 1 · Completed 1"));
            assertTrue(fixture.requests.stream().noneMatch(input -> List.of("delegate", "projects", "agents").contains(input.optString("operation"))));
            for (String operation : List.of("task", "approve", "history", "cancel")) assertTrue(operation,
                    fixture.requests.stream().anyMatch(input -> input.optString("operation").equals(operation) && input.optString("server").equals("local")));
            button(dialog(h).body, "Open child chat").performClick(); drain(h);
            assertEquals("local-child", h.<String>get("chatID"));
            assertTrue(MainActivityGoalTest.ShadowClient.chatSubscriptions.stream().anyMatch(entry -> entry.get(0).equals("local-child")));
            JSONObject child = Fixture.chat("local-child")
                    .put("title", "Delegated child chat").put("origin_kind", "agent_delegation").put("can_edit", false).put("can_stop", true);
            MainActivityGoalTest.ShadowClient.chatListener.onEvent("snapshot", child.toString());
            MainActivityGoalTest.ShadowClient.chatListener.onEvent("metadata", json("id", "local-child", "title", "Renamed child").toString());
            idle();
            assertEquals("local-child", h.<JSONObject>get("chat").optString("id"));
            assertFalse(h.composer().input.isEnabled());
            View files = h.<NativeUi.Header>get("workspaceHeader").filesButton;
            assertEquals(View.VISIBLE, files.getVisibility());
            files.performClick(); drain(h);
            NativeFileBrowser browser = h.get("fileBrowser");
            assertFalse(browser.canUpload.getAsBoolean());
            assertTrue(allText(browser).contains("child-report.md"));
            assertEquals(View.VISIBLE, browser.panelTabs.getVisibility());
            assertEquals(View.VISIBLE, browser.header.workspaceToggle.getVisibility());
            browser.header.workspaceToggle.performClick();
            assertTrue(browser.header.workspaceMenu.isShowing());
            browser.header.workspaceMenu.content.getChildAt(1).performClick(); drain(h);
            assertTrue(MainActivityGoalTest.ShadowClient.calls.stream().anyMatch(entry -> entry.get(1).startsWith("/api/chats/local-child/files?")
                    && "/work/project".equals(android.net.Uri.parse(entry.get(1)).getQueryParameter("workspace"))));
            browser.selectPanel(true); drain(h);
            assertEquals(View.VISIBLE, browser.gitPanel.getVisibility());
            assertEquals(View.GONE, browser.split.getVisibility());
            assertTrue(MainActivityGoalTest.ShadowClient.calls.stream().anyMatch(entry -> entry.get(1).startsWith("/api/chats/local-child/git")));
            View stage = description(browser.gitPanel, "Stage all");
            assertNotNull(stage);
            assertFalse(stage.isEnabled());
            assertTrue(MainActivityGoalTest.ShadowClient.calls.stream().anyMatch(entry -> entry.get(1).startsWith("/api/chats/local-child/files?")));
        }
    }

    @Test public void successfulRevocationDropsTheOpenDetailAndRejectsLateTaskAndHistory() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            Fixture fixture = new Fixture();
            fixture.localTask = json("task_id", "local-task", "conversation_id", "local-child", "project_id", "project-one",
                    "project_name", "Project", "agent", "codex", "status", "running", "progress", "Visible before revocation");
            fixture.task = json("task_id", "remote-task", "conversation_id", "remote-conversation", "project_id", "project-b",
                    "project_name", "Build project", "agent", "codex", "status", "completed");
            prepare(h, fixture);
            tick(); h.io.run();
            assertEquals(1, h.io.jobs.size());
            Runnable lateTask = h.io.jobs.remove(0);
            button(h.composer(), "Agent calls · 2 conversations · 2 executions · Running 1 · Completed 1").performClick();
            callRow(dialog(h).body, "Local / Project · Running").performClick();
            assertTrue(allText(dialog(h).body).contains("Visible before revocation"));
            fixture.callsUnavailable = true;
            tick(); drain(h);
            assertTrue(allText(dialog(h).body).contains("Visible before revocation"));
            button(dialog(h).body, "Conversation history").performClick();
            assertEquals(1, h.io.jobs.size());
            Runnable lateHistory = h.io.jobs.remove(0);
            fixture.callsUnavailable = false; fixture.revokeLocal = true;
            tick(); drain(h);
            assertNotNull(button(h.composer(), "Agent calls · 1 conversations · 1 executions · Completed 1"));
            assertNotNull(callRow(dialog(h).body, "@Trusted B/Build project · Completed"));
            assertFalse(allText(dialog(h).body).contains("Local / Project"));
            fixture.localTask.put("progress", "Late revoked task progress");
            lateTask.run(); lateHistory.run(); idle();
            assertFalse(allText(dialog(h).body).contains("Late revoked task progress"));
            assertFalse(allText(dialog(h).body).contains("Local child transcript"));
            int before = fixture.requests.size();
            tick(); drain(h);
            assertFalse(fixture.requests.subList(before, fixture.requests.size()).stream().anyMatch(input ->
                    input.optString("operation").equals("task") && input.optString("server").equals("local")));
            fixture.task = null;
            tick(); drain(h);
            assertNull(dialog(h));
            assertNull(button(h.composer(), "Agent calls · 1 conversations · 1 executions · Completed 1"));
        }
    }

    @Test public void groupedRoundsKeepStableTitlesIconsAndTaskBoundActions() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            Fixture fixture = new Fixture();
            fixture.task = json("task_id", "latest-task", "conversation_id", "shared-conversation", "turn_id", "remote-turn",
                    "project_id", "project-b", "project_name", "Build project", "agent", "claude", "status", "awaiting_approval", "updated_at", 300,
                    "pending_approval", json("id", "review", "review_state", "parent", "review_reason", "Checking command boundaries",
                            "title", "Remote approval", "fields", new JSONArray().put(json("name", "confirm", "type", "boolean"))));
            JSONObject first = json("server", "server-b", "title", "Original delegation", "message", "First instructions",
                    "task", json("task_id", "first-task", "conversation_id", "shared-conversation", "turn_id", "first-turn", "project_id", "project-b",
                            "agent", "codex", "status", "completed", "text", "First result", "updated_at", 100));
            first.put("latest_work_report", json("source", "worker_report", "status", "progress", "task_id", "first-task", "turn_id", "first-turn", "completed", "Remote scoped review"));
            fixture.extraCalls.put(first);
            JSONObject local = json("server", "local", "title", "Separate server", "task", json("task_id", "other-server",
                    "turn_id", "local-turn", "conversation_id", "shared-conversation", "status", "failed"));
            fixture.extraCalls.put(local);
            fixture.extraCalls.put(json("server", "server-b", "task", json("task_id", "empty-one", "conversation_id", "", "status", "stopped")));
            fixture.extraCalls.put(json("server", "server-b", "task", json("task_id", "empty-two", "conversation_id", "", "status", "interrupted")));
            prepare(h, fixture); tick(); drain(h);
            View summary = button(h.composer(), "Agent calls · 4 conversations · 5 executions · Approval required 1 · Failed 1 · Stopped 1 · Interrupted 1");
            assertNotNull(allText(h.composer()), summary); summary.performClick();
            assertEquals(5, dialog(h).body.getChildCount());
            assertTrue(allText(dialog(h).body).contains("Showing recent calls; older calls may be omitted."));
            TextView row = (TextView) callRow(dialog(h).body, "@Trusted B/Build project · Approval required");
            assertNotNull(row); assertTrue(row.getText().toString().startsWith("Original delegation\n"));
            assertNotNull("Uses the shared native Agent vector", row.getCompoundDrawablesRelative()[0]); row.performClick();
            assertTrue(allText(dialog(h).body).contains("Main Agent is reviewing"));
            assertTrue(allText(dialog(h).body).contains("Checking command boundaries"));
            assertNull(checkbox(dialog(h).body)); assertNull(button(dialog(h).body, "Allow once"));
            button(dialog(h).body, "Visible round 1 · Completed").performClick();
            assertTrue(allText(dialog(h).body).contains("First instructions")); assertTrue(allText(dialog(h).body).contains("First result"));
            assertTrue(allText(dialog(h).body).contains("Worker report (not verified) · Work in progress"));
            assertTrue(allText(dialog(h).body).contains("Remote scoped review"));
            button(dialog(h).body, "Use result as context").performClick();
            JSONObject context = new JSONObject(h.composer().input.getText().toString());
            assertEquals("first-task", context.getString("remote_task")); assertEquals("First result", context.getString("reference_output"));
            summary = button(h.composer(), "Agent calls · 4 conversations · 5 executions · Approval required 1 · Failed 1 · Stopped 1 · Interrupted 1");
            summary.performClick(); callRow(dialog(h).body, "@Trusted B/Build project · Approval required").performClick();
            button(dialog(h).body, "Take over review").performClick();
            assertNull("Do not open a human form before the server transfers review", checkbox(dialog(h).body)); drain(h);
            assertNotNull(checkbox(dialog(h).body));
            checkbox(dialog(h).body).setChecked(true); button(dialog(h).body, "Allow once").performClick(); drain(h);
            List<JSONObject> decisions = fixture.requests.stream().filter(input -> input.optString("operation").equals("approve")).toList();
            assertEquals(2, decisions.size()); assertEquals("human", decisions.get(0).getJSONObject("approval").getString("decision"));
            for (JSONObject decision : decisions) {
                assertEquals("latest-task", decision.getString("task_id")); assertEquals("remote-turn", decision.getJSONObject("approval").getString("turn_id"));
            }
            fixture.task.put("status", "running").put("turn_id", "stop-turn"); tick(); drain(h);
            callRow(dialog(h).body, "@Trusted B/Build project · Running").performClick();
            button(dialog(h).body, "Stop response").performClick(); drain(h);
            JSONObject cancel = fixture.requests.stream().filter(input -> input.optString("operation").equals("cancel")).findFirst().orElseThrow();
            assertEquals("latest-task", cancel.getString("task_id"));
            assertTrue(fixture.requests.stream().filter(input -> input.optString("operation").equals("task")).allMatch(input -> input.optString("task_id").equals("latest-task")));
            button(h.composer(), "Agent calls · 4 conversations · 5 executions · Failed 1 · Stopped 2 · Interrupted 1").performClick();
            callRow(dialog(h).body, "Local · Failed").performClick();
            assertFalse(allText(dialog(h).body).contains("Worker report (not verified)"));
            local.put("latest_work_report", json("source", "worker_report", "status", "ready", "task_id", "other-server", "turn_id", "local-turn", "completed", "Draft review"));
            tick(); drain(h);
            String detail = allText(dialog(h).body);
            assertTrue(detail, detail.contains("Failed") && detail.contains("Worker report (not verified) · Ready for review") && detail.contains("Draft review"));
            local.getJSONObject("latest_work_report").put("source", "parent_summary").put("status", "waiting");
            local.put("context_incomplete", true); tick(); drain(h);
            detail = allText(dialog(h).body);
            assertTrue(detail, detail.contains("Main Agent summary (not verified) · Waiting for input"));
            assertTrue(detail, detail.contains("A waiting report does not pause execution."));
            assertTrue(detail, detail.contains("Work context incomplete. Independent verification is unavailable."));
            assertFalse(detail.contains("Worker report (not verified)"));
            local.getJSONObject("latest_work_report").put("server", "server-b"); tick(); drain(h);
            assertFalse(allText(dialog(h).body).contains("Main Agent summary (not verified)"));
            local.getJSONObject("latest_work_report").put("server", "local").put("turn_id", "other-turn"); tick(); drain(h);
            assertFalse(allText(dialog(h).body).contains("Main Agent summary (not verified)"));
        }
    }

    @Test public void attentionOptionsAndReturnsUseTheExactLocalExecution() throws Exception {
        attentionOptionsAndReturns("local");
    }

    @Test public void attentionOptionsAndReturnsUseTheNegotiatedRemoteExecution() throws Exception {
        attentionOptionsAndReturns("server-b");
    }

    private void attentionOptionsAndReturns(String server) throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            Fixture fixture = new Fixture();
            JSONObject task = json("task_id", "attention-task", "turn_id", "attention-turn", "conversation_id", "local-child", "status", "running", "attention_bridge", server.equals("local"));
            if (!server.equals("local")) task.put("project_id", "project-b").put("project_name", "Build project");
            JSONObject question = json("attention_id", "question", "task_id", "attention-task", "turn_id", "attention-turn",
                    "question", "Which configuration should I use?", "recipient", "user_required", "state", "awaiting_answer",
                    "options", new JSONArray().put("Use defaults").put("Keep current"));
            JSONObject obsolete = new JSONObject(question.toString()).put("attention_id", "obsolete").put("turn_id", "other-turn")
                    .put("question", "Do not show another execution");
            fixture.extraCalls.put(json("server", server, "task", task, "attentions", new JSONArray().put(question).put(obsolete)));
            prepare(h, fixture); tick(); drain(h);
            String summaryLabel = "Agent calls · 1 conversations · 1 executions · Running 1"
                    + (server.equals("local") ? " · Attention required · 1" : "");
            View summary = button(h.composer(), summaryLabel);
            assertNotNull(allText(h.composer()), summary); summary.performClick();
            callRow(dialog(h).body, server.equals("local") ? "Local · Running" : "@Trusted B/Build project · Running").performClick();
            if (!server.equals("local")) {
                assertTrue(allText(dialog(h).body).contains("Read-only: Attention is unsupported or the execution has changed."));
                assertNull(attentionAnswerField(dialog(h).body));
                assertNull(button(dialog(h).body, "Submit answer"));
                assertNull(button(dialog(h).body, "Return to worker"));
                task.put("attention_bridge", true); tick(); drain(h);
                assertFalse(allText(dialog(h).body).contains("Read-only: Attention is unsupported or the execution has changed."));
            }
            String detail = allText(dialog(h).body);
            assertTrue(detail, detail.contains("Attention · Needs your answer"));
            assertFalse(detail, detail.contains("Do not show another execution"));
            android.widget.EditText draft = attentionAnswerField(dialog(h).body);
            assertNotNull(draft); draft.setText("Keep this draft across refresh");
            draft.requestFocus(); draft.setSelection(9);
            assertEquals("Attention: Which configuration should I use?", draft.getParent() instanceof View
                    ? ((View) draft.getParent()).getContentDescription().toString() : "");
            task.put("progress", "Worker progress changed").put("updated_at", 42);
            tick(); drain(h);
            assertSame(draft, attentionAnswerField(dialog(h).body));
            assertTrue(draft.hasFocus()); assertEquals(9, draft.getSelectionStart());
            assertEquals("Keep this draft across refresh", attentionAnswerField(dialog(h).body).getText().toString());
            button(dialog(h).body, "2. Keep current").performClick(); drain(h);
            JSONObject answer = fixture.requests.stream().filter(input -> input.optString("operation").equals("attention")).findFirst().orElseThrow();
            assertEquals(server, answer.getString("server"));
            assertEquals("attention-task", answer.getString("task_id"));
            assertEquals("attention-turn", answer.getString("turn_id"));
            assertEquals(2, answer.getInt("option"));
            assertFalse(answer.has("text")); assertFalse(answer.has("answer_revision")); assertFalse(answer.has("return"));
            assertTrue(allText(dialog(h).body).contains("Attention · Awaiting worker"));
            button(dialog(h).body, "Return to worker").performClick(); drain(h);
            List<JSONObject> responses = fixture.requests.stream().filter(input -> input.optString("operation").equals("attention")).toList();
            assertEquals(2, responses.size());
            JSONObject returned = responses.get(1);
            assertEquals(1, returned.getInt("answer_revision")); assertTrue(returned.getBoolean("return"));
            assertFalse(returned.has("option")); assertFalse(returned.has("text"));
            assertTrue(allText(dialog(h).body).contains("Attention · Returned"));
        }
    }

    @Test public void fullLedgerRoundsSurviveTwentyCallWindowsHolesAndClientReload() throws Exception {
        Fixture fixture = new Fixture();
        List<JSONObject> longCalls = new ArrayList<>();
        for (int number = 6; number <= 25; ++number) {
            JSONObject call = json("server", "server-b", "title", "Changed follow-up " + number, "group_title", "Stable long delegation",
                    "round_number", number, "total_rounds", 25, "history_truncated", true, "task", json("task_id", "round-" + number,
                            "conversation_id", "long-conversation", "project_id", "project-b", "project_name", "Build project", "agent", "codex",
                            "status", "completed", "updated_at", number, "text", "Result for round " + number));
            longCalls.add(call); fixture.extraCalls.put(call);
        }
        for (int pass = 0; pass < 2; ++pass) try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            prepare(h, fixture); tick(); drain(h);
            button(h.composer(), "Agent calls · 1 conversations · 20 executions · Completed 1").performClick();
            TextView row = (TextView) callRow(dialog(h).body, "@Trusted B/Build project · Completed");
            assertTrue(row.getText().toString().startsWith("Stable long delegation\n"));
            assertTrue(row.getText().toString().endsWith((pass == 0 ? "25" : "26") + " rounds")); row.performClick();
            assertTrue(allText(dialog(h).body).contains("Some rounds are not shown in this recent-call window."));
            assertFalse(allText(dialog(h).body).contains("Round numbers and title are based on visible calls only"));
            assertNull(button(dialog(h).body, "Round 1 · Completed"));
            assertNotNull(button(dialog(h).body, "Round 25 · Completed"));
            if (pass == 1) {
                assertNull(button(dialog(h).body, "Round 6 · Completed"));
                assertNotNull(button(dialog(h).body, "Round 7 · Completed"));
                assertNotNull(button(dialog(h).body, "Round 26 · Completed"));
                continue;
            }
            button(dialog(h).body, "Round 6 · Completed").performClick();
            assertTrue(allText(dialog(h).body).contains("Result for round 6"));
            button(dialog(h).body, "Use result as context").performClick();
            assertEquals("round-6", new JSONObject(h.composer().input.getText().toString()).getString("remote_task"));
            button(h.composer(), "Agent calls · 1 conversations · 20 executions · Completed 1").performClick();
            callRow(dialog(h).body, "@Trusted B/Build project · Completed").performClick();
            // 只剩两条回执的中间缺口不能重新编号。
            while (fixture.extraCalls.length() > 0) fixture.extraCalls.remove(0);
            fixture.extraCalls.put(longCalls.get(0)).put(longCalls.get(19)); tick(); drain(h);
            assertNotNull(button(dialog(h).body, "Round 6 · Completed"));
            assertNotNull(button(dialog(h).body, "Round 25 · Completed"));
            assertNull(button(dialog(h).body, "Round 7 · Completed"));
            assertNull(button(dialog(h).body, "Round 2 · Completed"));
            while (fixture.extraCalls.length() > 0) fixture.extraCalls.remove(0);
            for (JSONObject call : longCalls.subList(1, longCalls.size())) fixture.extraCalls.put(call.put("total_rounds", 26));
            fixture.extraCalls.put(json("server", "server-b", "title", "Renamed latest continuation", "group_title", "Stable long delegation",
                    "round_number", 26, "total_rounds", 26, "history_truncated", true, "task", json("task_id", "round-26", "conversation_id", "long-conversation",
                            "project_id", "project-b", "project_name", "Build project", "agent", "codex", "status", "completed", "updated_at", 26)));
            tick(); drain(h);
            assertNotNull(button(dialog(h).body, "Round 26 · Completed"));
            assertTrue(allText(dialog(h).getWindow().getDecorView()).contains("Stable long delegation"));
        }
    }

    @Test public void groupedHistoricalRoundDoesNotInheritLiveAuthorityAndReviewRespectsHumanOptions() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            Fixture fixture = new Fixture();
            fixture.task = json("task_id", "live-task", "conversation_id", "group", "turn_id", "remote-turn", "project_id", "project-b", "project_name", "Build project",
                    "agent", "codex", "status", "awaiting_approval", "updated_at", 200,
                    "pending_approval", json("id", "unsupported", "review_state", "parent", "unavailable", "Only the original client can approve"));
            fixture.extraCalls.put(json("server", "server-b", "history_only", true, "group_title", "", "message", "Initial   request. Follow-up text",
                    "task", json("task_id", "history-task", "conversation_id", "group", "project_id", "project-b", "agent", "codex", "status", "completed", "text", "Historical result", "updated_at", 100)));
            prepare(h, fixture); tick(); drain(h);
            button(h.composer(), "Agent calls · 1 conversations · 2 executions · Approval required 1").performClick();
            TextView row = (TextView) callRow(dialog(h).body, "@Trusted B/Build project · Approval required");
            assertTrue(row.getText().toString().startsWith("Initial request.\n"));
            assertTrue(row.getText().toString().contains("2 visible rounds")); row.performClick();
            assertTrue(allText(dialog(h).body).contains("Round numbers and title are based on visible calls only (older server or imported history)."));
            assertNull(button(dialog(h).body, "Take over review")); assertNull(checkbox(dialog(h).body));
            button(dialog(h).body, "Visible round 1 · Completed").performClick();
            assertNull(button(dialog(h).body, "Remote history")); assertNull(button(dialog(h).body, "Continue conversation"));
            assertNull(button(dialog(h).body, "Stop response")); assertNotNull(button(dialog(h).body, "Use result as context"));
            assertTrue(fixture.requests.stream().noneMatch(input -> input.optString("task_id").equals("history-task")));
        }
        assertFalse(NativeRemoteAgents.canTakeOver(json("review_state", "parent", "decisions", new JSONArray().put(json("id", "deny", "kind", "deny")))));
        assertTrue(NativeRemoteAgents.canTakeOver(json("review_state", "parent", "decisions", new JSONArray().put(json("id", "allow", "kind", "approve")))));
        assertFalse(NativeRemoteAgents.canTakeOver(json("review_state", "human")));
    }

    @Test public void unresolvedJournalTurnsShareATaskWithoutInheritingCurrentAuthority() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            Fixture fixture = new Fixture();
            JSONObject unresolvedTask = json("task_id", "reused-task", "turn_id", "turn-x", "project_id", "project-b", "project_name", "Build project",
                    "agent", "codex", "status", "running", "updated_at", 100, "error", "Original turn cleanup is unconfirmed");
            JSONObject unresolved = json("server", "server-b", "title", "Unresolved execution", "history_only", true,
                    "execution_issue", "cleanup_unconfirmed", "task", unresolvedTask);
            JSONObject currentTask = new JSONObject(unresolvedTask.toString()).put("turn_id", "turn-y").put("conversation_id", "current-conversation")
                    .put("updated_at", 500).put("progress", "Current turn progress");
            currentTask.remove("error");
            JSONObject current = json("server", "server-b", "title", "Current execution", "execution_issue", "unreachable", "task", currentTask);
            JSONObject earlier = new JSONObject(unresolved.toString());
            earlier.getJSONObject("task").put("turn_id", "turn-w").put("updated_at", 50);
            fixture.extraCalls.put(earlier).put(unresolved).put(current);
            prepare(h, fixture); tick(); drain(h);
            View summary = button(h.composer(), "Agent calls · 2 conversations · 3 executions · Stop unconfirmed 1 · Execution status unverified 1");
            assertNotNull(allText(h.composer()), summary); summary.performClick();
            callRow(dialog(h).body, "@Trusted B/Build project · Stop unconfirmed").performClick();
            assertNotNull(button(dialog(h).body, "Visible round 1 · Stop unconfirmed"));
            assertNotNull(button(dialog(h).body, "Visible round 2 · Stop unconfirmed"));
            assertTrue(allText(dialog(h).body).contains("Original turn cleanup is unconfirmed"));
            for (String name : List.of("Check execution status", "Stop response", "Take over review", "Allow once", "Continue conversation", "Remote history", "Use result as context"))
                assertNull(name, button(dialog(h).body, name));
            assertNull(checkbox(dialog(h).body));
            assertTrue(fixture.requests.stream().noneMatch(input -> input.optString("operation").equals("task")));
            // 刷新必须保留选中的未解决执行，不能替换为同一任务的新回执。
            unresolvedTask.put("error", "Original turn is still unresolved after refresh"); tick(); drain(h);
            assertTrue(allText(dialog(h).body).contains(unresolvedTask.getString("error")));
            assertFalse(allText(dialog(h).body).contains("Current turn progress"));
            dialog(h).dismiss(); summary.performClick();
            callRow(dialog(h).body, "@Trusted B/Build project · Execution status unverified").performClick();
            for (String turn : new String[] {"turn-z", ""}) {
                fixture.taskResponse = new JSONObject(currentTask.toString()).put("turn_id", turn).put("progress", "Wrong turn progress");
                if (turn.isEmpty()) fixture.taskResponse.remove("turn_id");
                button(dialog(h).body, "Check execution status").performClick(); drain(h);
                assertTrue(allText(dialog(h).body).contains("Current turn progress"));
                assertFalse(allText(dialog(h).body).contains("Wrong turn progress"));
            }
            assertEquals(2, fixture.requests.stream().filter(input -> input.optString("operation").equals("task")).count());
            fixture.taskResponse = null;
            currentTask.put("turn_id", "turn-z").put("updated_at", 600).put("progress", "Replacement turn progress"); tick(); drain(h);
            assertNotNull(callRow(dialog(h).body, "@Trusted B/Build project · Execution status unverified"));
            assertNotNull(callRow(dialog(h).body, "@Trusted B/Build project · Stop unconfirmed"));
            assertFalse(allText(dialog(h).body).contains("Replacement turn progress"));
            assertNull(button(dialog(h).body, "Stop response"));
        }
    }

    @Test
    public void shortTitlesPreserveUnicodeWhitespaceAndCodePointLimits() {
        assertEquals("", NativeRemoteAgents.shortTitle(""));
        assertEquals("First line", NativeRemoteAgents.shortTitle(" First   line\nNext line"));
        assertEquals("第一句。", NativeRemoteAgents.shortTitle("第一句。后续内容"));
        assertEquals("First instructions.", NativeRemoteAgents.shortTitle("First instructions. Next sentence"));
        assertEquals("First instructions", NativeRemoteAgents.shortTitle("First\u0085instructions"));
        String bom = Character.toString(0xfeff);
        assertEquals("First" + bom + "instructions", NativeRemoteAgents.shortTitle("First" + bom + "instructions"));
        int[] horizontal = {0x09, 0xa0, 0x1680, 0x2000, 0x2001, 0x2002, 0x2003, 0x2004,
                0x2005, 0x2006, 0x2007, 0x2008, 0x2009, 0x200a, 0x202f, 0x205f, 0x3000};
        String spaces = new String(horizontal, 0, horizontal.length);
        assertEquals("First instructions.", NativeRemoteAgents.shortTitle("First" + spaces + "instructions. Next sentence"));
        for (int point : new int[] {0x09, 0x0a, 0x0b, 0x0c, 0x0d, 0x20, 0x85, 0xa0, 0x1680,
                0x2000, 0x2001, 0x2002, 0x2003, 0x2004, 0x2005, 0x2006, 0x2007, 0x2008, 0x2009, 0x200a,
                0x2028, 0x2029, 0x202f, 0x205f, 0x3000}) {
            String separator = new String(Character.toChars(point));
            assertEquals("First.", NativeRemoteAgents.shortTitle("First." + separator + "Next sentence"));
        }
        assertEquals("😀".repeat(79) + "…", NativeRemoteAgents.shortTitle("😀".repeat(90)));
    }

    private static void tick() { Shadows.shadowOf(Looper.getMainLooper()).idleFor(java.time.Duration.ofMillis(1500)); }

    @Test public void historicalCallsRemainVisibleWithoutTrustAndOfferNoRemoteControls() throws Exception {
        for (String status : new String[] {"completed", "awaiting_approval"}) try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true)) {
            Fixture fixture = new Fixture(); fixture.trusted = false; fixture.historyOnly = true;
            fixture.task = json("task_id", "historical-task", "project_id", "project-b", "project_name", "Build project", "conversation_id", "original-conversation",
                    "agent", "codex", "status", status, "text", status.equals("completed") ? "**Historical final answer**" : "",
                    "pending_approval", json("id", "obsolete-approval", "title", "Obsolete approval"));
            prepare(h, fixture);
            Shadows.shadowOf(Looper.getMainLooper()).idleFor(java.time.Duration.ofMillis(1500)); drain(h);
            String label = status.equals("completed") ? "Completed" : "Approval required";
            View entry = button(h.composer(), "Agent calls · 1 conversations · 1 executions · " + label + " 1"); assertNotNull(entry); entry.performClick();
            callRow(dialog(h).body, "@Original PC/Build project · " + label).performClick();
            assertNull(button(dialog(h).body, "Continue conversation")); assertNull(button(dialog(h).body, "Remote history"));
            assertNull(button(dialog(h).body, "Stop response")); assertNull(button(dialog(h).body, "Allow once"));
            assertEquals(status.equals("completed"), button(dialog(h).body, "Use result as context") != null);
            assertTrue(fixture.requests.stream().noneMatch(input -> input.optString("operation").equals("task")));
        }
    }

    private void screenshot(MainActivityGoalTest.Harness h, String name) throws Exception {
        if (android.os.Build.VERSION.SDK_INT != 35) return;
        View root = h.get("root"); NativeMarkwonHistoryTest.layout(root); idle();
        android.graphics.Bitmap image = android.graphics.Bitmap.createBitmap(360, 800, android.graphics.Bitmap.Config.ARGB_8888);
        android.graphics.Canvas canvas = new android.graphics.Canvas(image); root.draw(canvas);
        NativePopupFrame frame = ReflectionHelpers.getField(h.composer().commands.menu, "frame");
        assertTrue(frame.window.width() <= 360);
        frame.measure(View.MeasureSpec.makeMeasureSpec(frame.window.width(), View.MeasureSpec.EXACTLY),
                View.MeasureSpec.makeMeasureSpec(frame.window.height(), View.MeasureSpec.EXACTLY));
        frame.layout(0, 0, frame.window.width(), frame.window.height());
        canvas.save(); canvas.translate(frame.window.left, frame.window.top); frame.draw(canvas); canvas.restore();
        java.io.File directory = new java.io.File(System.getProperty("spool.ui.artifacts"), "remote-agents");
        assertTrue(directory.isDirectory() || directory.mkdirs());
        try (java.io.FileOutputStream output = new java.io.FileOutputStream(new java.io.File(directory, name + ".png"))) {
            assertTrue(image.compress(android.graphics.Bitmap.CompressFormat.PNG, 100, output));
        } finally { image.recycle(); }
    }

    private android.widget.CompoundButton checkbox(View view) {
        if (view instanceof android.widget.CompoundButton) return (android.widget.CompoundButton) view;
        if (view instanceof ViewGroup) for (int i = 0; i < ((ViewGroup) view).getChildCount(); i++) {
            android.widget.CompoundButton item = checkbox(((ViewGroup) view).getChildAt(i)); if (item != null) return item;
        }
        return null;
    }
    private String allText(View view) {
        StringBuilder text = new StringBuilder(view instanceof TextView ? ((TextView) view).getText() : "");
        if (view instanceof ViewGroup) for (int i = 0; i < ((ViewGroup) view).getChildCount(); i++) text.append(allText(((ViewGroup) view).getChildAt(i)));
        return text.toString();
    }
}
