package com.cloudgeek.spool.android;

import static org.junit.Assert.*;
import android.app.Activity;
import android.graphics.Bitmap;
import android.graphics.Canvas;
import android.view.View;
import android.widget.LinearLayout;
import android.widget.TextView;
import java.io.File;
import java.nio.charset.StandardCharsets;
import java.util.ArrayList;
import java.util.List;
import org.json.JSONArray;
import org.json.JSONObject;
import org.junit.Test;
import org.junit.runner.RunWith;
import org.robolectric.Robolectric;
import org.robolectric.RuntimeEnvironment;
import org.robolectric.Shadows;
import org.robolectric.android.controller.ActivityController;
import org.robolectric.annotation.Config;
import org.robolectric.annotation.GraphicsMode;

@RunWith(org.robolectric.RobolectricTestRunner.class)
@Config(sdk = 35)
@GraphicsMode(GraphicsMode.Mode.NATIVE)
public class NativeSidebarTest {
    private String resource(String name) throws Exception { try (java.io.InputStream input = getClass().getResourceAsStream(name)) { return new String(input.readAllBytes(), StandardCharsets.UTF_8); } }
    private JSONObject fixtures() throws Exception { return new JSONObject(resource("/web-behavior.json")); }
    private void layout(View view, int width, int height) { view.measure(View.MeasureSpec.makeMeasureSpec(width, View.MeasureSpec.EXACTLY), View.MeasureSpec.makeMeasureSpec(height, View.MeasureSpec.EXACTLY)); view.layout(0, 0, width, height); }
    private void idle() { Shadows.shadowOf(android.os.Looper.getMainLooper()).idle(); }
    private void textBounds(View view) {
        if (view instanceof TextView text) {
            assertNotNull(text.getLayout());
            assertTrue("Footer text must fit its real bounds: " + text.getText(),
                    text.getHeight() >= text.getLayout().getHeight() + text.getCompoundPaddingTop() + text.getCompoundPaddingBottom());
        } else if (view instanceof android.view.ViewGroup group) {
            for (int i = 0; i < group.getChildCount(); i++) textBounds(group.getChildAt(i));
        }
    }
    private List<String> visibleText(View view) {
        if (view.getVisibility() != View.VISIBLE) return List.of();
        if (view instanceof TextView) return List.of(((TextView) view).getText().toString());
        List<String> result = new ArrayList<>();
        if (view instanceof android.view.ViewGroup) {
            android.view.ViewGroup group = (android.view.ViewGroup) view;
            for (int i = 0; i < group.getChildCount(); i++) result.addAll(visibleText(group.getChildAt(i)));
        }
        return result;
    }
    private JSONObject person(JSONArray people, String id) { for (int i = 0; i < people.length(); i++) if (people.optJSONObject(i).optString("id").equals(id)) return people.optJSONObject(i); return new JSONObject(java.util.Map.of("id", id, "nickname", id)); }
    private JSONObject box(View view, View root) throws Exception { int x = 0, y = 0; for (View current = view; current != root; current = (View) current.getParent()) { x += current.getLeft(); y += current.getTop(); } return new JSONObject().put("x", x).put("y", y).put("width", view.getWidth()).put("height", view.getHeight()); }
    private JSONArray boxes(List<? extends View> views, View root) throws Exception { JSONArray boxes = new JSONArray(); for (View view : views) boxes.put(box(view, root)); return boxes; }
    private void save(JSONObject value, String name) throws Exception { java.nio.file.Files.writeString(new File(System.getProperty("spool.ui.artifacts"), "native-" + name + ".json").toPath(), value.toString(2)); }
    private void snapshot(View view, String name) throws Exception { Bitmap image = Bitmap.createBitmap(view.getWidth(), view.getHeight(), Bitmap.Config.ARGB_8888); view.draw(new Canvas(image)); try (java.io.FileOutputStream output = new java.io.FileOutputStream(new File(System.getProperty("spool.ui.artifacts"), name + ".png"))) { assertTrue(image.compress(Bitmap.CompressFormat.PNG, 100, output)); } image.recycle(); }
    private NativeAvatars avatars() throws Exception { JSONArray goldens = new JSONArray(resource("/web-fixtures.json")); return new NativeAvatars(Runnable::run, (style, seed) -> { for (int i = 0; i < goldens.length(); i++) if (goldens.optJSONObject(i).optString("name").equals(style)) return goldens.optJSONObject(i).optString("svg"); throw new java.io.IOException("Unknown fixture"); }); }

    @Test public void retainedChatRowsRelocalizeCompositeAccessibilityAndTimestampTooltips() throws Exception {
        try (ActivityController<Activity> activity = Robolectric.buildActivity(Activity.class).setup()) {
            NativeUi ui = new NativeUi(activity.get(), false, "en");
            LinearLayout root = ui.column(); activity.get().setContentView(root);
            long updated = 1_700_000_000_000L;
            JSONObject value = new JSONObject().put("id", "retained").put("title", "New chat")
                    .put("local_session", true).put("updated_at", updated);
            NativeChatLink idle = new NativeChatLink(ui, value, false, false, "", id -> new JSONObject(), () -> {});
            NativeChatLink working = new NativeChatLink(ui, new JSONObject(value.toString()).put("status", "running"), false, false, "", id -> new JSONObject(), () -> {});
            NativeChatLink notified = new NativeChatLink(ui, value, false, false, "", id -> new JSONObject(), () -> {});
            root.addView(idle); root.addView(working); root.addView(notified); notified.notification("completed");
            layout(root, 600, 300);
            assertTrue(working.open.getContentDescription().toString().contains("Working"));
            CharSequence previousTooltip = idle.open.getTooltipText();
            ui.refreshPresentation(false, "ja");
            assertEquals(NativeText.translate("New chat", "ja"), idle.title.getText().toString());
            assertTrue(working.open.getContentDescription().toString().contains(NativeText.translate("Working", "ja")));
            assertTrue(working.open.getContentDescription().toString().contains(NativeText.translate("Local session", "ja")));
            assertEquals(NativeText.translate("Completed", "ja"), notified.notification.getContentDescription());
            assertTrue(notified.open.getContentDescription().toString().contains(NativeText.translate("Completed", "ja")));
            assertNotEquals(previousTooltip, idle.open.getTooltipText());
            assertEquals(NativeMessageTime.format(updated, "ja", System.currentTimeMillis(), java.util.TimeZone.getDefault()).title, idle.open.getTooltipText());
        }
    }

    @Test public void orderingPaginationAndSelectionRevealMatchActualWebFunctions() throws Exception {
        JSONObject fixture = fixtures(); JSONArray chats = fixture.getJSONArray("sidebarChats"), projects = fixture.getJSONArray("sidebarProjects");
        JSONArray sorts = fixture.getJSONArray("sidebarSorts");
        for (int i = 0; i < sorts.length(); i++) {
            JSONObject input = sorts.getJSONObject(i); List<JSONObject> ordered = NativeSidebarState.sorted(chats, input.isNull("project") ? null : input.getString("project")); JSONArray expected = input.getJSONArray("expected"); assertEquals(expected.length(), ordered.size()); for (int j = 0; j < expected.length(); j++) assertEquals(expected.getString(j), ordered.get(j).getString("id"));
        }
        JSONArray tied = new JSONArray("[{\"id\":\"first\",\"updated_at\":10},{\"id\":\"older\",\"updated_at\":9},{\"id\":\"second\",\"updated_at\":10}]");
        List<JSONObject> stable = NativeSidebarState.sorted(tied, null);
        assertEquals("first", stable.get(0).getString("id")); assertEquals("second", stable.get(1).getString("id")); assertEquals("older", stable.get(2).getString("id")); assertEquals("older", tied.getJSONObject(1).getString("id"));
        JSONArray limits = fixture.getJSONArray("sidebarLimits"); for (int i = 0; i < limits.length(); i++) { JSONObject input = limits.getJSONObject(i); assertEquals(input.getInt("expected"), NativeSidebarState.nextLimit(input.getInt("total"), input.getInt("limit"))); }
        JSONArray reveals = fixture.getJSONArray("sidebarReveals"); for (int i = 0; i < reveals.length(); i++) { JSONObject input = reveals.getJSONObject(i); NativeSidebarState state = new NativeSidebarState(); state.projectLimit = input.getInt("projectLimit"); state.chatLimits.put(input.getString("project"), input.getInt("chatLimit")); state.select(input.getString("project"), input.getString("chat"), projects, chats); assertEquals(input.getInt("expectedProject"), state.projectLimit); assertEquals(input.getInt("expectedChat"), state.limit(input.getString("project"))); }
        NativeSidebarState state = new NativeSidebarState(); state.select("project-0", "chat-0", projects, chats); state.toggle("project-0"); state.select("project-0", "chat-0", projects, chats); assertFalse("Metadata refresh must not reopen a manually collapsed project", state.expanded.contains("project-0"));
        state.moreChats(null, 18); state.moreChats("project-0", 16); assertEquals(15, state.recentLimit); assertEquals(15, state.limit("project-0")); state.select("project-6", "missing", projects, chats); assertEquals(7, state.projectLimit); state.reset(); assertTrue(state.expanded.isEmpty()); assertEquals(5, state.recentLimit); assertEquals(5, state.projectLimit);
    }

    @Test public void pinsAndSectionChoicesPersistPerServerAndAccountWithoutRestoringHiddenChats() throws Exception {
        android.content.Context context = RuntimeEnvironment.getApplication();
        NativeSidebarState state = new NativeSidebarState();
        state.bindPreferences(context, "server-a", "alice");
        state.togglePin("first"); state.togglePin("second"); state.toggleSection("projects"); state.toggleSection("recents");
        JSONArray chats = new JSONArray("[{\"id\":\"first\",\"updated_at\":30},{\"id\":\"second\",\"updated_at\":10},{\"id\":\"third\",\"updated_at\":20}]");
        assertEquals(List.of("second", "first"), new ArrayList<>(state.pinned));
        assertEquals("second", state.pinnedChats(chats).get(0).getString("id"));
        assertEquals("first", NativeSidebarState.sorted(chats, null).get(0).getString("id"));
        assertEquals(1, state.pinnedChats(new JSONArray().put(chats.getJSONObject(0))).size());
        NativeSidebarState restored = new NativeSidebarState(); restored.bindPreferences(context, "server-a", "alice");
        assertEquals(state.pinned, restored.pinned); assertEquals(state.collapsed, restored.collapsed);
        restored.bindPreferences(context, "server-b", "alice"); assertTrue(restored.pinned.isEmpty()); assertTrue(restored.collapsed.isEmpty());
        restored.togglePin("third"); restored.bindPreferences(context, "server-a", "bob"); assertTrue(restored.pinned.isEmpty());
        restored.bindPreferences(context, "server-a", "alice"); restored.toggleSection("pinned"); restored.togglePin("third");
        assertFalse(restored.collapsed.contains("pinned")); assertTrue(restored.collapsed.contains("projects"));
        restored.togglePin("first"); assertFalse(restored.pinned.contains("first")); assertEquals(3, NativeSidebarState.sorted(chats, null).size());
        restored.reset(); restored.bindPreferences(context, "server-a", "alice"); assertEquals(List.of("third", "second"), new ArrayList<>(restored.pinned));
    }

    @Test public void sectionHeadersCollapseIndependentlyAndPinnedRowsNavigate() throws Exception {
        try (ActivityController<Activity> controller = Robolectric.buildActivity(Activity.class).setup()) {
            NativeUi ui = new NativeUi(controller.get(), false); NativeSidebarState state = new NativeSidebarState();
            state.togglePin("chat-0"); List<String> selected = new ArrayList<>();
            JSONObject fixture = fixtures(); JSONArray people = fixture.getJSONArray("peopleProfiles");
            NativeSidebar sidebar = new NativeSidebar(ui, state, id -> person(people, id), () -> {}, selected::add, id -> {}, () -> {}, () -> {}, () -> {});
            controller.get().setContentView(sidebar);
            sidebar.bind(people.getJSONObject(0), fixture.getJSONArray("sidebarProjects"), fixture.getJSONArray("sidebarChats"), "project-0", "chat-0", "codex", false);
            layout(sidebar, 360, 800);
            for (View heading : sidebar.headings) assertEquals(sidebar.chatRows.get(0).getHeight(), heading.getHeight());
            assertEquals(3, sidebar.headings.size()); assertNotNull(sidebar.findViewWithTag("pinned:chat-0")); assertNotNull(sidebar.findViewWithTag("recent:chat-0"));
            sidebar.findViewWithTag("pinned:chat-0").performClick(); assertEquals(List.of("chat-0"), selected);
            sidebar.findViewWithTag("section:projects").performClick(); assertEquals(0, sidebar.projectRows.size()); assertNotNull(sidebar.findViewWithTag("pinned:chat-0"));
            sidebar.findViewWithTag("section:pinned").performClick(); assertNull(sidebar.findViewWithTag("pinned:chat-0")); assertFalse(sidebar.chatRows.isEmpty());
            sidebar.findViewWithTag("section:recents").performClick(); assertTrue(sidebar.chatRows.isEmpty());
            View heading = sidebar.findViewWithTag("section:pinned"); android.view.accessibility.AccessibilityNodeInfo info = heading.createAccessibilityNodeInfo();
            assertEquals("android.widget.Button", info.getClassName());
            assertTrue(info.getActionList().contains(android.view.accessibility.AccessibilityNodeInfo.AccessibilityAction.ACTION_EXPAND));
            heading.performAccessibilityAction(android.view.accessibility.AccessibilityNodeInfo.ACTION_EXPAND, null);
            assertNotNull(sidebar.findViewWithTag("pinned:chat-0")); assertEquals(0, sidebar.projectRows.size());
            sidebar.deactivate();
        }
    }

    @Test public void wikiQuestionsAreHiddenFromEverySidebarSection() throws Exception {
        try (ActivityController<Activity> controller = Robolectric.buildActivity(Activity.class).setup()) {
            NativeUi ui = new NativeUi(controller.get(), false); NativeSidebarState state = new NativeSidebarState();
            state.togglePin("question"); state.expanded.add("project");
            NativeSidebar sidebar = new NativeSidebar(ui, state, id -> new JSONObject(), () -> {}, id -> {}, id -> {}, () -> {}, () -> {}, () -> {});
            JSONArray projects = new JSONArray().put(new JSONObject().put("id", "project").put("name", "Project"));
            JSONArray chats = new JSONArray().put(new JSONObject().put("id", "question").put("project_id", "project").put("title", "Wiki answer").put("project_plugin", "wiki").put("updated_at", 100))
                    .put(new JSONObject().put("id", "main").put("project_id", "project").put("title", "Normal chat").put("backend", "codex").put("updated_at", 1));
            controller.get().setContentView(sidebar);
            sidebar.bind(new JSONObject().put("id", "alice"), projects, chats, "project", "main", "codex", false);
            layout(sidebar, 360, 800);
            assertTrue(state.pinnedChats(chats).isEmpty());
            assertEquals(1, NativeSidebarState.sorted(chats, "project").size());
            assertEquals(1, NativeSidebarState.sorted(chats, null).size());
            assertNull(sidebar.findViewWithTag("pinned:question"));
            assertNull(sidebar.findViewWithTag("project:question"));
            assertNull(sidebar.findViewWithTag("recent:question"));
            assertNotNull(sidebar.findViewWithTag("recent:main"));
            sidebar.deactivate();
        }
    }

    @Test public void preparedSidebarRefreshesPermissionsOriginAndGroupBoundaries() throws Exception {
        try (var controller = Robolectric.buildActivity(Activity.class).setup()) {
            NativeUi ui = new NativeUi(controller.get(), false, "en");
            NativeSidebar sidebar = new NativeSidebar(ui, new NativeSidebarState(), id -> new JSONObject(), () -> {}, id -> {}, id -> {}, () -> {}, () -> {}, () -> {});
            JSONObject user = new JSONObject().put("id", "account");
            JSONObject project = new JSONObject().put("id", "p").put("name", "Project");
            JSONObject value = new JSONObject().put("id", "a").put("project_id", "p").put("title", "Chat");
            JSONArray projects = new JSONArray().put(project), chats = new JSONArray().put(value);
            sidebar.bind(user, projects, chats, "p", "a", "", false);
            NativeProjectRow original = sidebar.projectRows.get(0); assertTrue(original.create.isEnabled());
            value.put("native_history", new JSONObject().put("status", "pending"));
            sidebar.bind(user, projects, chats, "p", "a", "", false);
            assertSame(original, sidebar.projectRows.get(0));
            assertTrue(sidebar.findViewWithTag("project:a").getContentDescription().toString().contains("waiting to sync"));
            value.put("project_plugin", "wiki");
            sidebar.bind(user, projects, chats, "p", "a", "", false);
            assertTrue(sidebar.chatRows.isEmpty()); assertNull(sidebar.findViewWithTag("recent:a"));
            value.remove("project_plugin"); project.put("can_create", false);
            sidebar.bind(user, projects, chats, "p", "a", "", false);
            assertFalse(sidebar.projectRows.get(0).create.isEnabled()); assertEquals(2, sidebar.chatRows.size());
            View previous = sidebar.findViewWithTag("recent:a"); user.put("id", "another");
            sidebar.bind(user, projects, chats, "p", "a", "", false);
            assertNotSame(previous, sidebar.findViewWithTag("recent:a"));
            sidebar.bind(user, projects, chats, "p", "a", "", false, true);
            assertFalse(sidebar.findViewWithTag("recent:a").isEnabled()); assertFalse(sidebar.projectRows.get(0).wiki.isEnabled());
            sidebar.deactivate();
        }
    }

    @Test public void preparedSidebarOnlyRebuildsChangedChatRowsAndUsesLatestActions() throws Exception {
        try (var controller = Robolectric.buildActivity(Activity.class).setup()) {
            NativeUi ui = new NativeUi(controller.get(), false, "en");
            NativeSidebarState state = new NativeSidebarState(); state.togglePin("c0");
            List<String> selected = new ArrayList<>(); List<JSONObject> menus = new ArrayList<>();
            NativeSidebar sidebar = new NativeSidebar(ui, state, id -> new JSONObject(), () -> {}, selected::add, id -> {}, () -> {}, () -> {}, () -> {});
            sidebar.chatOptions((value, anchor) -> menus.add(value));
            JSONObject user = new JSONObject().put("id", "account");
            JSONArray projects = new JSONArray().put(new JSONObject().put("id", "p").put("name", "Project"));
            JSONArray chats = new JSONArray();
            for (int i = 0; i < 6; i++) chats.put(new JSONObject().put("id", "c" + i).put("project_id", "p").put("title", "Chat " + i).put("updated_at", 100 - i));
            sidebar.bind(user, projects, chats, "p", "c0", "codex", false); layout(sidebar, 320, 800);
            NativeProjectRow project = sidebar.projectRows.get(0);
            NativeChatLink recent = sidebar.chatRows.get(6); assertEquals("recent:c0", recent.open.getTag());
            android.text.Layout measured = recent.title.getLayout(); assertNotNull(measured);
            View pinned = sidebar.findViewWithTag("pinned:c0"), nested = sidebar.findViewWithTag("project:c0");
            chats.getJSONObject(5).put("title", "Outside");
            sidebar.bind(user, projects, chats, "p", "c0", "codex", false);
            assertSame(project, sidebar.projectRows.get(0));
            assertFalse("列表外标题变化不应使预布局失效", sidebar.navigation.isLayoutRequested());
            chats = new JSONArray(chats.toString());
            chats.getJSONObject(5).put("updated_at", 200).put("title", "Newest").put("status", "running");
            sidebar.bind(user, projects, chats, "p", "c0", "codex", false); layout(sidebar, 320, 800);
            assertSame(project, sidebar.projectRows.get(0)); assertSame(pinned, sidebar.findViewWithTag("pinned:c0"));
            assertSame(nested, sidebar.findViewWithTag("project:c0")); assertSame(recent, sidebar.chatRows.get(7));
            assertSame(measured, recent.title.getLayout()); assertNull(sidebar.findViewWithTag("recent:c4"));
            for (int index : new int[]{1, 6}) {
                NativeChatLink first = sidebar.chatRows.get(index);
                assertEquals("Newest", first.title.getText().toString()); assertNotNull(first.spinner);
                assertTrue(first.getTop() < sidebar.chatRows.get(index + 1).getTop());
            }
            chats = new JSONArray(chats.toString());
            sidebar.bind(user, projects, chats, "p", "c0", "codex", false);
            controller.get().setContentView(sidebar); layout(sidebar, 320, 800);
            recent.open.performLongClick(); assertSame(chats.getJSONObject(0), menus.get(0));
            nested.performClick(); assertEquals(List.of("c0"), selected);
            sidebar.deactivate();
        }
    }

    @Test public void longPressOpensOptionsWithoutSelectingAndCachedOrClosedRowsCannotAct() throws Exception {
        JSONObject fixture = fixtures(); JSONArray profiles = fixture.getJSONArray("peopleProfiles"), projects = fixture.getJSONArray("sidebarProjects"), chats = fixture.getJSONArray("sidebarChats");
        try (ActivityController<Activity> controller = Robolectric.buildActivity(Activity.class).setup()) {
            NativeUi ui = new NativeUi(controller.get(), false); List<String> actions = new ArrayList<>();
            NativeSidebar sidebar = new NativeSidebar(ui, new NativeSidebarState(), id -> person(profiles, id), () -> {}, id -> actions.add("select:" + id), id -> {}, () -> {}, () -> {}, () -> {});
            sidebar.chatOptions((value, anchor) -> actions.add("menu:" + value.optString("id")));
            controller.get().setContentView(sidebar);
            sidebar.bind(profiles.getJSONObject(0), projects, chats, "project-0", "chat-0", "codex", false);
            layout(sidebar, 360, 800);
            View open = sidebar.findViewWithTag("recent:chat-0");
            assertTrue(open.isLongClickable()); assertTrue(open.performLongClick());
            assertEquals(List.of("menu:chat-0"), actions);
            sidebar.bind(profiles.getJSONObject(0), projects, chats, "project-0", "chat-0", "codex", false, true);
            assertFalse(sidebar.findViewWithTag("recent:chat-0").isEnabled());
            sidebar.findViewWithTag("recent:chat-0").performLongClick();
            sidebar.deactivate(); open.performLongClick();
            assertEquals(List.of("menu:chat-0"), actions);
            JSONObject local = new JSONObject().put("id", "local").put("title", "Local conversation").put("backend", "codex").put("local_session", true);
            NativeChatLink row = new NativeChatLink(ui, local, false, false, "", id -> new JSONObject(), () -> {});
            assertEquals("Local sessions only show the agent and title", 2, row.open.getChildCount());
            assertTrue(row.open.getContentDescription().toString().contains("Local session"));
        }
    }

    @Test public void mobileDrawersAndOperatorTooltipsRenderAtAllWidthsAndThemes() throws Exception {
        JSONObject fixture = fixtures(); JSONArray profiles = fixture.getJSONArray("peopleProfiles"), projects = fixture.getJSONArray("sidebarProjects"), chats = fixture.getJSONArray("sidebarChats");
        for (int width : new int[] {320,360,412}) { RuntimeEnvironment.setQualifiers("w" + width + "dp-h800dp-mdpi"); for (boolean dark : new boolean[] {false,true}) for (boolean empty : new boolean[] {false,true}) {
            try (ActivityController<Activity> controller = Robolectric.buildActivity(Activity.class).setup()) {
                NativeUi ui = new NativeUi(controller.get(), dark); ui.avatars = avatars(); NativeSidebarState state = new NativeSidebarState();
                NativeSidebar sidebar = new NativeSidebar(ui, state, id -> person(profiles, id), () -> {}, id -> {}, id -> {}, () -> {}, () -> {}, () -> {});
                NativeDrawer overlay = new NativeDrawer(ui, false); overlay.sheet.addView(sidebar, new LinearLayout.LayoutParams(-1, -1)); controller.get().setContentView(overlay); overlay.show(); Shadows.shadowOf(android.os.Looper.getMainLooper()).idleFor(java.time.Duration.ofMillis(250));
                sidebar.bind(profiles.getJSONObject(0), empty ? new JSONArray() : projects, empty ? new JSONArray() : chats, empty ? "" : "project-0", empty ? "" : "chat-0", "codex", false);
                layout(overlay, width, 800); idle(); layout(overlay, width, 800);
                String name = (empty ? "sidebar-empty-" : "sidebar-") + width + (dark ? "-dark" : "-light"); snapshot(sidebar, name);
                List<View> footer = new ArrayList<>(), operators = new ArrayList<>(), open = new ArrayList<>(), titles = new ArrayList<>(), agents = new ArrayList<>(), locals = new ArrayList<>(), spinners = new ArrayList<>(), projectToggle = new ArrayList<>(), projectNew = new ArrayList<>();
                for (int i = 0; i < sidebar.footer.getChildCount(); i++) footer.add(sidebar.footer.getChildAt(i));
                for (NativeChatLink row : sidebar.chatRows) { if (row.operators != null) operators.add(row.operators); open.add(row.open); titles.add(row.title); if (row.agent != null) agents.add(row.agent); if (row.spinner != null) spinners.add(row.spinner); }
                for (NativeProjectRow row : sidebar.projectRows) { projectToggle.add(row.toggle); projectNew.add(row.create); }
                JSONObject brand = box(sidebar.brand, sidebar); brand.put("height", brand.getInt("height") + 1); JSONObject foot = box(sidebar.footer, sidebar); foot.put("y", foot.getInt("y") - 1).put("height", foot.getInt("height") + 1);
                save(new JSONObject().put("panel", box(sidebar, sidebar)).put("brand", brand).put("scroll", box(sidebar.scroll, sidebar)).put("footer", foot).put("headings", boxes(sidebar.headings, sidebar)).put("projects", boxes(sidebar.projectRows, sidebar)).put("chats", boxes(sidebar.chatRows, sidebar)).put("more", boxes(sidebar.moreButtons, sidebar)).put("footerItems", boxes(footer, sidebar)).put("operators", boxes(operators, sidebar)).put("open", boxes(open, sidebar)).put("titles", boxes(titles, sidebar)).put("agents", boxes(agents, sidebar)).put("locals", boxes(locals, sidebar)).put("spinners", boxes(spinners, sidebar)).put("projectToggle", boxes(projectToggle, sidebar)).put("projectNew", boxes(projectNew, sidebar)), name);
                int footerContent = 0;
                for (View item : footer) {
                    LinearLayout.LayoutParams params = (LinearLayout.LayoutParams) item.getLayoutParams();
                    footerContent = Math.max(footerContent, item.getMeasuredHeight() + params.topMargin + params.bottomMargin);
                }
                assertEquals(Math.max(ui.dp(63), footerContent + sidebar.footer.getPaddingTop() + sidebar.footer.getPaddingBottom()), sidebar.footer.getHeight());
                textBounds(sidebar.footer);
                assertEquals(empty ? 0 : 5, sidebar.projectRows.size()); assertEquals(empty ? 0 : 10, sidebar.chatRows.size());
                if (!empty) {
                    View first = sidebar.chatRows.get(0); sidebar.bind(profiles.getJSONObject(0), projects, chats, "project-0", "chat-0", "codex", false); assertSame("Identical metadata keeps focus/tooltip anchors stable", first, sidebar.chatRows.get(0));
                    NativeChatOperators tooltip = sidebar.chatRows.get(0).operators; tooltip.performClick(); idle(); Shadows.shadowOf(android.os.Looper.getMainLooper()).idleFor(java.time.Duration.ofMillis(300)); assertTrue("Touch-opened member tooltip stays open", tooltip.popup.isShowing()); View panel = tooltip.popup.panel();
                    String tooltipName = "sidebar-operators-" + width + (dark ? "-dark" : "-light"); snapshot(panel, tooltipName); List<View> members = new ArrayList<>(); for (int i = 0; i < tooltip.popup.content.getChildCount(); i++) members.add(tooltip.popup.content.getChildAt(i)); save(new JSONObject().put("panel", box(panel, panel)).put("rows", boxes(members, panel)), tooltipName);
                    assertEquals(4, members.size()); assertTrue(tooltip.getContentDescription().toString().contains("Mobile user, Mina, Lin, Kai")); tooltip.popup.dismiss();
                }
                sidebar.deactivate(); ui.avatars.clear();
            }
        }}
    }

    @Test @Config(sdk = 26) @GraphicsMode(GraphicsMode.Mode.LEGACY)
    public void minimumSdkSidebarBuildsAndHandlesNativeNavigation() throws Exception {
        liveNavigationPaginationPermissionAndIndependentRowActionsStayNative();
    }

    @Test @Config(sdk = {26, 35})
    public void touchingBrandWhitespaceDoesNotPressProjectRows() throws Exception {
        RuntimeEnvironment.setQualifiers("w360dp-h800dp-mdpi");
        for (boolean dark : new boolean[]{false, true}) try (ActivityController<Activity> controller = Robolectric.buildActivity(Activity.class).setup()) {
            NativeUi ui = new NativeUi(controller.get(), dark, "en"); List<String> actions = new ArrayList<>();
            NativeSidebar sidebar = new NativeSidebar(ui, new NativeSidebarState(), id -> new JSONObject(), () -> actions.add("close"), actions::add, actions::add, () -> {}, () -> {}, () -> {});
            JSONArray projects = new JSONArray().put(new JSONObject().put("id", "one").put("name", "Project one")).put(new JSONObject().put("id", "two").put("name", "Project two"));
            sidebar.bind(new JSONObject().put("id", "viewer"), projects, new JSONArray(), "", "", "", false);
            NativeDrawer drawer = new NativeDrawer(ui, false); drawer.sheet.addView(sidebar, new LinearLayout.LayoutParams(-1, -1));
            controller.get().setContentView(drawer); drawer.show(false); layout(drawer, 360, 800); idle();
            for (int action : new int[]{android.view.MotionEvent.ACTION_DOWN, android.view.MotionEvent.ACTION_UP}) {
                android.view.MotionEvent event = android.view.MotionEvent.obtain(0, 0, action, 180, 24, 0);
                try { assertTrue(drawer.dispatchTouchEvent(event)); } finally { event.recycle(); }
                for (NativeProjectRow row : sidebar.projectRows) assertFalse("A blank header touch must not highlight a project", row.isPressed());
            }
            assertTrue(actions.isEmpty());
        }
    }

    @Test public void projectLibraryCountsAppearOnlyInTooltipAndClearWhenUnbound() throws Exception {
        RuntimeEnvironment.setQualifiers("w360dp-h800dp-mdpi");
        try (ActivityController<Activity> controller = Robolectric.buildActivity(Activity.class).setup()) {
            NativeUi ui = new NativeUi(controller.get(), false, "en");
            NativeProjectRow row = new NativeProjectRow(ui, () -> {}, () -> {});
            controller.get().setContentView(row);
            JSONObject project = new JSONObject().put("id", "project").put("name", "Project").put("library", new JSONArray()
                    .put(new JSONObject().put("kind", "mcp").put("name", "Private name").put("description", "Private description").put("enabled", false))
                    .put(new JSONObject().put("kind", "skill").put("name", "Docs")));
            row.bind(project, false, false); layout(row, 360, 31); idle();
            assertEquals(List.of("Project"), visibleText(row));
            assertEquals("Project\n1 MCPs · 1 Skills", row.toggle.getTooltipText().toString());
            assertTrue(row.toggle.getContentDescription().toString().contains("1 MCPs · 1 Skills"));
            assertFalse(row.toggle.getContentDescription().toString().contains("Private"));
            assertFalse(row.toggle.getTooltipText().toString().contains("Private"));
            project.put("library", new JSONArray()); row.bind(project, false, false);
            assertEquals("Project", row.toggle.getTooltipText().toString());
            project.remove("library"); row.bind(project, false, false);
            assertEquals("Project", row.toggle.getTooltipText().toString());
            assertEquals("Project", row.toggle.getContentDescription().toString());
            assertEquals("1 个 MCP · 1 个 Skill", NativeText.translate("{mcps} MCPs · {skills} Skills", "zh-CN", "mcps", 1, "skills", 1));
        }
    }

    @Test public void projectActionsPlaceThreadToggleFirstWithMatchingGlyphSize() throws Exception {
        RuntimeEnvironment.setQualifiers("w360dp-h800dp-mdpi");
        try (ActivityController<Activity> controller = Robolectric.buildActivity(Activity.class).setup()) {
            NativeUi ui = new NativeUi(controller.get(), false, "en");
            NativeSidebarState state = new NativeSidebarState();
            NativeSidebar sidebar = new NativeSidebar(ui, state, id -> new JSONObject(), () -> {}, id -> {}, id -> {}, () -> {}, () -> {}, () -> {});
            JSONArray projects = new JSONArray().put(new JSONObject().put("id", "project-0").put("name", "Project zero"));
            controller.get().setContentView(sidebar);
            sidebar.bind(new JSONObject().put("id", "alice"), projects, new JSONArray(), "project-0", "", "codex", false);
            layout(sidebar, 360, 800);
            idle();
            NativeProjectRow row = sidebar.projectRows.get(0);
            assertEquals(4, row.actions.getChildCount());
            View mode = row.actions.getChildAt(0);
            View wiki = row.actions.getChildAt(1);
            View kanban = row.actions.getChildAt(2);
            View meetings = row.actions.getChildAt(3);
            assertEquals("kanban-mode:project-0", mode.getTag());
            assertSame(row.wiki, wiki);
            assertEquals(ui.t("Kanban"), kanban.getContentDescription());
            assertEquals("meetings:project-0", meetings.getTag());
            for (View action : new View[] {mode, kanban, meetings}) {
                assertEquals(ui.dp(27), action.getWidth());
                assertEquals(ui.dp(27), action.getHeight());
                assertEquals(ui.dp(14), action.getWidth() - action.getPaddingLeft() - action.getPaddingRight());
                assertEquals(ui.dp(14), action.getHeight() - action.getPaddingTop() - action.getPaddingBottom());
            }
            assertFalse(mode.isSelected());
            mode.performClick();
            layout(sidebar, 360, 800);
            idle();
            View toggled = sidebar.projectRows.get(0).actions.getChildAt(0);
            assertEquals("kanban-mode:project-0", toggled.getTag());
            assertTrue(toggled.isSelected());
            assertEquals(ui.dp(14), toggled.getWidth() - toggled.getPaddingLeft() - toggled.getPaddingRight());
            assertEquals(ui.dp(14), toggled.getHeight() - toggled.getPaddingTop() - toggled.getPaddingBottom());
            sidebar.deactivate();
        }
    }

    @Test public void liveNavigationPaginationPermissionAndIndependentRowActionsStayNative() throws Exception {
        JSONObject fixture = fixtures(); JSONArray profiles = fixture.getJSONArray("peopleProfiles"), projects = fixture.getJSONArray("sidebarProjects"), chats = fixture.getJSONArray("sidebarChats"); RuntimeEnvironment.setQualifiers("w360dp-h800dp-mdpi");
        try (ActivityController<Activity> controller = Robolectric.buildActivity(Activity.class).setup()) {
            NativeUi ui = new NativeUi(controller.get(), false); NativeSidebarState state = new NativeSidebarState(); List<String> actions = new ArrayList<>();
            NativeSidebar sidebar = new NativeSidebar(ui, state, id -> person(profiles, id), () -> actions.add("close"), id -> actions.add("chat:" + id), id -> actions.add("new:" + id), () -> actions.add("avatar"), () -> actions.add("settings"), () -> actions.add("logout")); controller.get().setContentView(sidebar); sidebar.bind(profiles.getJSONObject(0), projects, chats, "project-0", "chat-0", "claude", false); layout(sidebar, 298, 800); idle();
            sidebar.findViewWithTag("more:project-0").performClick(); assertEquals(15, state.limit("project-0")); assertEquals(5, state.recentLimit); sidebar.findViewWithTag("more:recents").performClick(); assertEquals(15, state.recentLimit); sidebar.findViewWithTag("more:project-0").performClick(); assertEquals(16, state.limit("project-0")); sidebar.findViewWithTag("more:project-0").performClick(); assertEquals(5, state.limit("project-0"));
            sidebar.projectRows.get(0).toggle.performClick(); assertFalse(state.expanded.contains("project-0")); sidebar.bind(profiles.getJSONObject(0), projects, chats, "project-0", "chat-0", "claude", false); assertFalse(state.expanded.contains("project-0")); sidebar.projectRows.get(0).toggle.performClick();
            assertFalse(sidebar.projectRows.get(1).create.isEnabled()); sidebar.projectRows.get(0).create.performClick(); assertEquals(List.of("new:project-0"), actions);
            sidebar.chatRows.get(0).operators.performClick(); assertEquals(1, actions.size()); sidebar.chatRows.get(0).open.performClick(); assertEquals(List.of("new:project-0", "chat:chat-0"), actions);
            sidebar.bind(profiles.getJSONObject(0), projects, chats, "project-0", "chat-0", "claude", true); for (NativeProjectRow row : sidebar.projectRows) assertFalse(row.create.isEnabled());
            sidebar.footer.getChildAt(0).performClick(); sidebar.footer.getChildAt(2).performClick(); sidebar.footer.getChildAt(3).performClick(); assertEquals(List.of("new:project-0", "chat:chat-0", "avatar", "settings", "logout"), actions);
            layout(sidebar, 298, 800); idle(); sidebar.scroll.scrollTo(0, 100); idle(); assertEquals(100, state.scrollY);
            JSONArray updated = new JSONArray(chats.toString()); updated.getJSONObject(0).put("title", "Updated metadata"); sidebar.bind(profiles.getJSONObject(0), projects, updated, "project-0", "chat-0", "claude", true); layout(sidebar, 298, 800); idle(); assertEquals("Metadata refresh preserves scroll position", 100, sidebar.scroll.getScrollY());
            sidebar.deactivate(); int before = actions.size(); sidebar.footer.getChildAt(0).performClick(); sidebar.chatRows.get(0).open.performClick(); sidebar.chatRows.get(0).operators.performClick(); assertEquals(before, actions.size()); assertFalse(sidebar.chatRows.get(0).operators.popup.isShowing());
        }
    }
}
