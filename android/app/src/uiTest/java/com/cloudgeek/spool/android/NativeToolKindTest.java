package com.cloudgeek.spool.android;

import static org.junit.Assert.*;
import android.app.Activity;
import android.view.View;
import android.view.ViewGroup;
import android.view.accessibility.AccessibilityNodeInfo;
import java.util.List;
import java.util.ArrayList;
import java.util.Arrays;
import java.nio.charset.StandardCharsets;
import org.json.JSONArray;
import org.json.JSONObject;
import org.junit.Test;
import org.junit.runner.RunWith;
import org.robolectric.Robolectric;
import org.robolectric.android.controller.ActivityController;
import org.robolectric.annotation.Config;

@RunWith(org.robolectric.RobolectricTestRunner.class)
@Config(sdk = {26, 35})
public class NativeToolKindTest {
    private JSONArray fixtures(String name) throws Exception {
        try (java.io.InputStream input = getClass().getResourceAsStream("/" + name + ".json")) {
            assertNotNull(input); return new JSONArray(new String(input.readAllBytes(), StandardCharsets.UTF_8));
        }
    }

    @Test public void compoundRowsMatchServerSummariesAndNeverOfferDetails() throws Exception {
        try (ActivityController<Activity> controller = Robolectric.buildActivity(Activity.class).setup()) {
            NativeUi ui = new NativeUi(controller.get(), false, "en");
            JSONArray cases = fixtures("tool-operations");
            for (int i = 0; i < cases.length(); i++) {
                JSONObject fixture = cases.getJSONObject(i);
                String id = fixture.getString("id"); JSONArray operations = fixture.getJSONArray("operations");
                JSONObject part = new JSONObject().put("id", "call").put("role", "assistant").put("kind", "tool_use").put("name", fixture.getString("name"))
                        .put("text", fixture.has("input") ? fixture.getJSONObject("input").toString() : fixture.optString("text"));
                JSONObject result = new JSONObject().put("id", "call").put("role", "tool").put("kind", "tool_result").put("text", "combined output");
                String original = part.toString();
                List<NativeActivityModel.Activity> activities = NativeActivityModel.fromParts(ui, Arrays.asList(part, result), "claude");
                if (operations.length() == 0) {
                    assertEquals(id, 1, activities.size()); assertFalse(id, activities.get(0).noDetails); continue;
                }
                JSONObject data = fixture.optJSONObject("input");
                JSONArray parsed = NativeToolKind.operations(NativeToolKind.command(part.optString("text"), data), 0);
                assertTrue(id, NativeChatState.equivalent(operations, parsed));
                assertEquals(id, operations.length(), activities.size());
                JSONObject lazy = new JSONObject(part.toString()).put("text", "").put("tool", new JSONObject().put("kind", "shell").put("operations", operations).put("href", "/chats/chat/tool-detail?ref=call"));
                List<NativeActivityModel.Activity> projected = NativeActivityModel.fromParts(ui, Arrays.asList(lazy, result), "claude");
                for (int j = 0; j < activities.size(); j++) {
                    NativeActivityModel.Activity item = activities.get(j);
                    assertTrue(id, item.noDetails); assertSame(part, item.use); assertSame(result, item.result);
                    assertEquals(id, item.kind, projected.get(j).kind); assertEquals(id, item.label, projected.get(j).label);
                    assertTrue(id, projected.get(j).noDetails);
                }
                NativeActivityList.State state = new NativeActivityList.State();
                NativeActivityList view = new NativeActivityList(ui, activities, "Working", true, state, ignored -> {});
                controller.get().setContentView(view);
                List<NativeDisclosureRow> rows = new ArrayList<>(); collectRows(view, rows);
                assertEquals(id, 2, rows.size());
                assertFalse(id, rows.get(1).isSelected());
                assertTrue(id, rows.get(1).isClickable());
                rows.get(1).performClick();
                rows.clear(); collectRows(view, rows);
                int staticRows = 0;
                for (NativeDisclosureRow row : rows) if (!row.isClickable()) {
                    staticRows++;
                    assertFalse(id, row.isFocusable());
                    AccessibilityNodeInfo info = row.createAccessibilityNodeInfo();
                    assertEquals(id, android.widget.TextView.class.getName(), info.getClassName());
                    assertFalse(id, info.getActionList().contains(AccessibilityNodeInfo.AccessibilityAction.ACTION_EXPAND));
                    assertFalse(id, row.performAccessibilityAction(AccessibilityNodeInfo.ACTION_EXPAND, null));
                    row.performClick();
                }
                assertEquals(id, activities.size(), staticRows);
                assertFalse(id, containsDetail(view));
                assertTrue(id, state.items.isEmpty());
                NativeDisclosureRow whole = rows.get(rows.size() - 1);
                assertEquals("Command and output", whole.label.getText().toString());
                assertTrue(whole.isClickable()); whole.performClick();
                assertTrue(id, containsDetail(view));
                assertEquals(id, original, part.toString());
            }
        }
    }

    @Test public void derivedRowsKeepOutOfOrderResultsAndStaleExpansionNeverCreatesDetails() throws Exception {
        try (ActivityController<Activity> controller = Robolectric.buildActivity(Activity.class).setup()) {
            NativeUi ui = new NativeUi(controller.get(), false, "en");
            JSONObject one = new JSONObject("{\"id\":\"one\",\"role\":\"assistant\",\"kind\":\"tool_use\",\"name\":\"Bash\",\"text\":\"cat a; cat b\"}");
            JSONObject two = new JSONObject("{\"id\":\"two\",\"role\":\"assistant\",\"kind\":\"tool_use\",\"name\":\"exec_command\",\"text\":\"rg TODO src | head -20\"}");
            JSONObject resultTwo = new JSONObject("{\"id\":\"two\",\"role\":\"tool\",\"kind\":\"tool_result\",\"text\":\"second output\"}");
            JSONObject resultOne = new JSONObject("{\"id\":\"one\",\"role\":\"tool\",\"kind\":\"tool_result\",\"text\":\"first output\"}");
            List<NativeActivityModel.Activity> items = NativeActivityModel.fromParts(ui, Arrays.asList(one, two, resultTwo, resultOne), "codex");
            assertEquals(3, items.size()); assertSame(resultOne, items.get(0).result); assertSame(resultOne, items.get(1).result); assertSame(resultTwo, items.get(2).result);
            // A lone pipeline is one call with its own details, labelled by what it searched.
            assertFalse(items.get(2).noDetails); assertEquals("search", items.get(2).kind); assertEquals("Searched for TODO in src", items.get(2).label);
            JSONObject single = new JSONObject(one.toString()).put("text", "cat a");
            NativeActivityList.State state = new NativeActivityList.State();
            NativeActivityList list = new NativeActivityList(ui, Arrays.asList(single, resultOne), "codex", "Working", true, state, ignored -> {});
            controller.get().setContentView(list);
            List<NativeDisclosureRow> rows = new ArrayList<>(); collectRows(list, rows);
            rows.get(1).performClick(); assertTrue(containsDetail(list));
            single.put("text", "cat a; cat b");
            list.bindParts(Arrays.asList(single, resultOne), "codex", "Working", true);
            assertFalse(containsDetail(list));
            rows.clear(); collectRows(list, rows); assertTrue(rows.get(1).isClickable()); assertFalse(rows.get(1).isSelected());
            rows.get(1).performClick(); rows.clear(); collectRows(list, rows); assertFalse(rows.get(2).isClickable());
        }
    }

    @Test public void dshResultsStayPairedAndOverrideRunningStatus() throws Exception {
        try (ActivityController<Activity> controller = Robolectric.buildActivity(Activity.class).setup()) {
            NativeUi ui = new NativeUi(controller.get(), false, "en");
            JSONObject one = new JSONObject("{id:'a',role:'assistant',kind:'tool_use',name:'read_file',text:'',tool:{kind:'read',path:'a.txt',status:'running'}}");
            JSONObject two = new JSONObject("{id:'b',role:'assistant',kind:'tool_use',name:'read_file',text:'',tool:{kind:'read',path:'b.txt',status:'running'}}");
            JSONObject resultOne = new JSONObject("{id:'a',role:'tool',kind:'tool_result',text:'a output',tool:{kind:'other',status:'completed'}}");
            JSONObject resultTwo = new JSONObject("{id:'b',role:'tool',kind:'tool_result',text:'b output',tool:{kind:'other',status:'failed'}}");
            List<NativeActivityModel.Activity> items = NativeActivityModel.fromParts(ui, Arrays.asList(one, two, resultTwo, resultOne), "deepseek-harness");
            assertEquals(2, items.size());
            assertSame(one, items.get(0).use); assertSame(resultOne, items.get(0).result);
            assertSame(two, items.get(1).use); assertSame(resultTwo, items.get(1).result);
            assertEquals("", items.get(0).outcome); assertEquals("Failed", items.get(1).outcome);
            for (NativeActivityModel.Activity item : items) assertNotEquals("Tool result", item.label);
        }
    }

    @Test public void steeringInputsKeepTheirAttachmentsAndDoNotMergeAcrossPairedResults() throws Exception {
        try (ActivityController<Activity> controller = Robolectric.buildActivity(Activity.class).setup()) {
            NativeUi ui = new NativeUi(controller.get(), false, "en");
            JSONObject call = new JSONObject("{role:'assistant',kind:'tool_use',name:'Read',id:'call',text:'{\"file_path\":\"a.txt\"}'}");
            JSONObject first = new JSONObject("{role:'user',kind:'text',text:'Follow up',timestamp:4000}");
            JSONObject file = new JSONObject("{role:'user',kind:'context',name:'notes.txt',file_path:'/work/notes.txt',text:'notes.txt',timestamp:4000}");
            JSONObject result = new JSONObject("{role:'tool',kind:'tool_result',id:'call',text:'contents'}");
            JSONObject next = new JSONObject("{role:'user',kind:'text',text:'Next input'}");
            for (String backend : new String[] {"codex", "claude"}) {
                List<NativeActivityModel.Activity> items = NativeActivityModel.fromParts(ui, Arrays.asList(call, first, file, result, next), backend);
                assertEquals(3, items.size()); assertSame(result, items.get(0).result);
                assertEquals(Arrays.asList(first, file), items.get(1).input); assertEquals(1, items.get(1).inputStart);
                assertEquals(Arrays.asList(next), items.get(2).input); assertEquals(4, items.get(2).inputStart);
                List<NativeActivityModel.Group> groups = NativeActivityModel.groups(ui, items);
                assertEquals(3, groups.size()); assertEquals("user", groups.get(1).kind); assertEquals("user", groups.get(2).kind);
            }
        }
    }

    @Test public void mixedCommandsFoldPerCallAndRetainExpansionAcrossLiveUpdates() throws Exception {
        try (ActivityController<Activity> controller = Robolectric.buildActivity(Activity.class).setup()) {
            NativeUi ui = new NativeUi(controller.get(), false, "en");
            JSONObject one = new JSONObject().put("id", "one").put("role", "assistant").put("kind", "tool_use").put("name", "Bash")
                    .put("text", "git status --short; cat report.json; rg TODO src | head -20");
            JSONObject two = new JSONObject(one.toString()).put("id", "two");
            List<NativeActivityModel.Group> groups = NativeActivityModel.groups(ui, NativeActivityModel.fromParts(ui, Arrays.asList(one, two), "claude"));
            assertEquals(2, groups.size());
            assertTrue(groups.get(0).compound); assertTrue(groups.get(1).compound);
            assertEquals("Ran command, read files, searched files", groups.get(0).label); assertEquals(3, groups.get(0).activities.size());
            JSONObject progress = new JSONObject().put("role", "assistant").put("kind", "text").put("text", "Checking results");
            NativeActivityList.State state = new NativeActivityList.State();
            NativeActivityList list = new NativeActivityList(ui, Arrays.asList(one, progress, two), "claude", "Working", true, state, ignored -> {});
            controller.get().setContentView(list);
            List<NativeDisclosureRow> rows = new ArrayList<>(); collectRows(list, rows); assertEquals(3, rows.size());
            rows.get(1).performClick(); rows.clear(); collectRows(list, rows); assertEquals(7, rows.size());
            list.bindParts(Arrays.asList(one, progress, two, progress), "claude", "Working", true);
            rows.clear(); collectRows(list, rows); assertEquals(7, rows.size()); assertTrue(rows.get(1).isSelected());
            assertFalse(rows.get(rows.size()-1).isSelected()); assertFalse(containsDetail(list));
            rows.get(1).performClick(); rows.clear(); collectRows(list, rows); assertEquals(3, rows.size());
            NativeUi chinese = new NativeUi(controller.get(), false, "zh-CN");
            groups = NativeActivityModel.groups(chinese, NativeActivityModel.fromParts(chinese, Arrays.asList(one), "claude"));
            assertTrue(groups.get(0).label.contains("、"));
        }
    }

    private static void collectRows(View view, List<NativeDisclosureRow> rows) {
        if (view instanceof NativeDisclosureRow) rows.add((NativeDisclosureRow) view);
        else if (view instanceof ViewGroup) for (int i = 0; i < ((ViewGroup) view).getChildCount(); i++) collectRows(((ViewGroup) view).getChildAt(i), rows);
    }

    @Test public void failedEditsKeepOutcomeWithoutClaimingSuccessfulChanges() throws Exception {
        try (ActivityController<Activity> controller = Robolectric.buildActivity(Activity.class).setup()) {
            NativeUi ui = new NativeUi(controller.get(), false, "en");
            JSONObject call = new JSONObject("{id:'a',role:'assistant',kind:'tool_use',name:'fileChange',text:'',tool:{kind:'write',path:'a.go',status:'failed',exit_code:2,changes:{additions:3,deletions:1}}}");
            JSONObject second = new JSONObject(call.toString()).put("id", "b");
            second.getJSONObject("tool").put("status", "declined");
            List<NativeActivityModel.Activity> activities = NativeActivityModel.fromParts(ui, Arrays.asList(call, second), "codex");
            assertEquals("Edit a.go", activities.get(0).label);
            assertEquals("Exit code 2", activities.get(0).outcome);
            assertEquals("Declined", activities.get(1).outcome);
            assertEquals("", NativeActivityModel.changeStats(activities));
            assertEquals("Edit files", NativeActivityModel.groups(ui, activities).get(0).label);
        }
    }
    private static boolean containsDetail(View view) {
        if (view instanceof NativeToolDetail) return true;
        if (view instanceof ViewGroup) for (int i = 0; i < ((ViewGroup) view).getChildCount(); i++) if (containsDetail(((ViewGroup) view).getChildAt(i))) return true;
        return false;
    }

    @Test public void subagentRowsTellTheirOwnStateAndShowProgressWithoutLoadingDetails() throws Exception {
        try (ActivityController<Activity> controller = Robolectric.buildActivity(Activity.class).setup()) {
            NativeUi ui = new NativeUi(controller.get(), false, "en");
            String[][] states = {{"running", "Running"}, {"completed", "Completed"}, {"stopped", "Stopped"}, {"unknown", "Status unavailable"}, {"failed", "Failed"}};
            List<JSONObject> parts = new ArrayList<>();
            // The title is the author's: it must not be read as a tool name.
            for (String[] state : states) parts.add(new JSONObject().put("id", "task-" + state[0]).put("role", "assistant").put("kind", "tool_use")
                    .put("name", "bash").put("text", "bash\nChecking files")
                    .put("tool", new JSONObject().put("kind", "task").put("status", state[0]).put("task", new JSONObject().put("id", state[0]).put("summary", "Checking files"))));
            List<NativeActivityModel.Activity> activities = NativeActivityModel.fromParts(ui, parts, "claude");
            List<NativeActivityModel.Group> groups = NativeActivityModel.groups(ui, activities);
            assertEquals("each subagent keeps a row of its own", states.length, groups.size());
            for (int i = 0; i < states.length; i++) {
                NativeActivityModel.Activity activity = activities.get(i);
                assertEquals("task", activity.kind);
                assertEquals("bash", activity.label);
                assertEquals(states[i][1], activity.outcome);
                assertEquals("bot", NativeActivityModel.icon(groups.get(i).kind));
                NativeToolDetail detail = new NativeToolDetail(ui, activity, ignored -> {});
                for (int child = 0; child < detail.getChildCount(); child++)
                    assertFalse(states[i][0], detail.getChildAt(child) instanceof NativeToolBody);
                assertTrue(states[i][0], detail.getChildCount() > 0);
            }
        }
    }

    @Test public void codexAndClaudeRawToolsAndServerSummariesMatchSharedClassificationCases() throws Exception {
        JSONArray fixtures;
        try (java.io.InputStream input = getClass().getResourceAsStream("/tool-classification.json")) {
            assertNotNull(input); fixtures = new JSONArray(new String(input.readAllBytes(), StandardCharsets.UTF_8));
        }
        try (ActivityController<Activity> controller = Robolectric.buildActivity(Activity.class).setup()) {
            NativeUi ui = new NativeUi(controller.get(), false, "en");
            for (int i = 0; i < fixtures.length(); i++) {
                JSONObject fixture = fixtures.getJSONObject(i);
                String id = fixture.getString("id"), kind = fixture.getString("kind");
                JSONObject part = new JSONObject().put("role", "assistant").put("kind", "tool_use").put("name", fixture.getString("name"))
                        .put("text", fixture.has("input") ? fixture.getJSONObject("input").toString() : fixture.optString("text"));
                NativeActivityModel.Activity activity = NativeActivityModel.display(ui, part, "claude");
                assertEquals(id, kind, activity.kind);
                if (!fixture.has("path") && !fixture.has("query")) {
                    String label = kind.equals("shell") ? "Ran command" : kind.equals("list") ? "Listed files" : kind.equals("read") ? "Read files" : kind.equals("search") ? "Searched files" : kind.equals("web") ? "Searched the web" : "";
                    if (!label.isEmpty()) assertEquals(id, label, activity.label);
                }
                JSONObject summary = new JSONObject().put("kind", kind).put("path", fixture.optString("path")).put("query", fixture.optString("query"));
                if (!kind.equals("image")) {
                    part.put("text", "").put("tool", summary);
                    assertEquals(id + " lazy projection", activity.label, NativeActivityModel.display(ui, part, "claude").label);
                }
            }
        }
    }
}
