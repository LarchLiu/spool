package com.cloudgeek.spool.android;

import static org.junit.Assert.*;

import android.content.Intent;
import android.os.Looper;
import android.text.Editable;
import android.text.Spanned;
import android.view.View;
import android.view.ViewGroup;
import android.widget.EditText;
import android.widget.LinearLayout;
import android.widget.TextView;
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
import org.robolectric.annotation.LooperMode;
import org.robolectric.util.ReflectionHelpers;

@RunWith(org.robolectric.RobolectricTestRunner.class)
@Config(sdk = {26, 35}, qualifiers = "w600dp-h800dp-mdpi")
@GraphicsMode(GraphicsMode.Mode.NATIVE)
@LooperMode(LooperMode.Mode.PAUSED)
public class NativeNavigationPresentationTest {
    private ActivityController<NativeVisualProbeActivity> scene() {
        Intent intent = new Intent(RuntimeEnvironment.getApplication(), NativeVisualProbeActivity.class)
                .putExtra("screen", "chat-roles").putExtra("locale", "en");
        return Robolectric.buildActivity(NativeVisualProbeActivity.class, intent).setup();
    }
    private void frames(View root, int width) {
        for (int i = 0; i < 6; i++) {
            root.measure(View.MeasureSpec.makeMeasureSpec(width, View.MeasureSpec.EXACTLY), View.MeasureSpec.makeMeasureSpec(800, View.MeasureSpec.EXACTLY));
            root.layout(0, 0, width, 800); root.getViewTreeObserver().dispatchOnPreDraw();
            Shadows.shadowOf(Looper.getMainLooper()).idle();
        }
    }
    private ViewGroup host(NativeVisualProbeActivity activity) { return activity.findViewById(android.R.id.content); }
    private NativeUi ui(NativeVisualProbeActivity activity) { return ReflectionHelpers.getField(activity, "ui"); }
    private TextView text(View root, String value) {
        if (root instanceof TextView && value.contentEquals(((TextView) root).getText())) return (TextView) root;
        if (root instanceof ViewGroup) for (int i = 0; i < ((ViewGroup) root).getChildCount(); i++) {
            TextView found = text(((ViewGroup) root).getChildAt(i), value); if (found != null) return found;
        }
        return null;
    }
    private View control(View root, String label) {
        ArrayList<View> matches = new ArrayList<>(); root.findViewsWithText(matches, label, View.FIND_VIEWS_WITH_CONTENT_DESCRIPTION);
        return matches.stream().filter(view -> label.contentEquals(view.getContentDescription())).findFirst().orElseThrow();
    }
    private void role(TextView view, String role, String mode) {
        assertNotNull(view);
        float sp = NativeTypography.resolve(role, mode, role.equals("text.input"), null).fontSizeSp;
        float pixels = android.util.TypedValue.applyDimension(android.util.TypedValue.COMPLEX_UNIT_SP, sp, view.getResources().getDisplayMetrics());
        assertEquals(pixels, view.getTextSize(), .01);
    }
    private void unbound(NativeTypographySession session, View removed) {
        java.util.Map<?, ?> bindings = ReflectionHelpers.getField(session, "bindings");
        for (Object binding : bindings.values()) assertNotSame(removed, ReflectionHelpers.getField(binding, "view"));
    }
    private JSONObject bundle() throws Exception {
        return new JSONObject().put("project_id", "p").put("account_id", "a").put("project_name", "Example")
                .put("revision", new JSONObject().put("revision_id", "v1")).put("state", new JSONObject().put("source_sha", "abc"))
                .put("documents", new JSONArray()
                        .put(new JSONObject().put("path", "index.md").put("title", "Overview").put("content", "# Wiki\n\n## First\n\n" + "Long visible paragraph words. ".repeat(150) + "\n\n### Second\n\n[Login](flows/login.md)\n\n[ref: src/main.go:2]"))
                        .put(new JSONObject().put("path", "flows/login.md").put("title", "Login").put("content", "# Login\n\nReady")));
    }

    @Test public void sidebarShellRolesAndVerticalDensityKeepRowsTargetsExpansionAndScroll() throws Exception {
        try (var controller = scene()) {
            NativeVisualProbeActivity activity = controller.get(); NativeUi ui = ui(activity);
            NativeSidebarState state = new NativeSidebarState(); List<String> actions = new ArrayList<>(), reads = new ArrayList<>();
            NativeSidebar sidebar = new NativeSidebar(ui, state, id -> new JSONObject(), () -> {}, actions::add, id -> {}, () -> {}, () -> {}, () -> {});
            sidebar.kanban((path, done) -> reads.add(path), (project, item) -> {});
            JSONArray chats = new JSONArray();
            state.recentLimit = 10; state.chatLimits.put("p", 10);
            for (int i = 0; i < 11; i++) chats.put(new JSONObject().put("id", "c" + i).put("project_id", "p").put("title", "Chat " + i));
            sidebar.bind(new JSONObject().put("id", "a").put("nickname", "Account"), new JSONArray().put(new JSONObject().put("id", "p").put("name", "Project")), chats, "p", "c0", "", false);
            host(activity).addView(sidebar, new ViewGroup.LayoutParams(-1, -1)); frames(host(activity), 600);
            NativeProjectRow project = sidebar.projectRows.get(0); View heading = sidebar.findViewWithTag("section:projects");
            TextView label = text(heading, "Projects"), more = text(sidebar.findViewWithTag("more:recents"), "Show more");
            TextView account = text(sidebar.footer, "Account"), hint = text(sidebar.footer, "Home"), empty = text(sidebar, "No pinned chats");
            int horizontal = project.toggle.getPaddingLeft(), actionHeight = project.create.getHeight();
            for (String mode : NativeTypography.modes()) {
                activity.selectTypography(mode); frames(host(activity), 600);
                role(label, "text.label", mode); role(project.title, "text.ui", mode); role(account, "text.ui", mode); role(hint, "text.meta", mode); role(empty, "text.secondary", mode);
                assertSame(project, sidebar.projectRows.get(0)); assertSame(heading, sidebar.findViewWithTag("section:projects"));
                assertTrue(state.expanded.contains("p")); assertEquals(horizontal, project.toggle.getPaddingLeft());
                assertTrue(project.getHeight() >= ui.dp(31)); assertTrue(heading.getHeight() >= ui.dp(31)); assertEquals(actionHeight, project.create.getHeight());
            }
            assertEquals(600, host(activity).getWidth()); assertEquals(600, sidebar.getWidth());
            assertTrue("The actual navigation must exceed its viewport", sidebar.navigation.getHeight() > sidebar.scroll.getHeight());
            // 先完成同步滚动并核对真实 Layout/可见范围，不依赖 fullScroll 的时序。
            sidebar.scroll.scrollTo(0, sidebar.navigation.getHeight()); frames(host(activity), 600);
            int end = sidebar.scroll.getScrollY(); assertTrue(end > 0);
            assertEquals(sidebar.navigation.getHeight() - sidebar.scroll.getHeight(), end, 2);
            android.graphics.Rect visible = new android.graphics.Rect(); assertTrue(more.getGlobalVisibleRect(visible)); assertEquals(more.getHeight(), visible.height());
            role(more, "text.ui", "large");
            activity.updateAppearance("layout", new JSONObject("{density:compact}")); frames(host(activity), 600);
            assertEquals(ui.dp(10.5f), sidebar.footer.getPaddingTop()); assertTrue(sidebar.scroll.getScrollY() > 0);
            assertEquals(sidebar.navigation.getHeight() - sidebar.scroll.getHeight(), sidebar.scroll.getScrollY(), 2);
            assertTrue(more.getHeight() >= ui.dp(27)); assertSame(more, text(sidebar.findViewWithTag("more:recents"), "Show more"));
            activity.updateAppearance("layout", new JSONObject("{density:comfortable}")); frames(host(activity), 600);
            assertEquals(ui.dp(17.5f), sidebar.footer.getPaddingTop()); assertEquals(horizontal, project.toggle.getPaddingLeft());
            assertEquals(actionHeight, project.create.getHeight()); assertTrue(reads.isEmpty()); assertTrue(actions.isEmpty());
            sidebar.findViewWithTag("project:c0").performClick(); assertEquals(List.of("c0"), actions);
            sidebar.deactivate(); host(activity).removeView(sidebar); unbound(ui.chatPresentation.typography, label);
        }
    }

    @Test public void fileRowsAndHeaderRetainSearchEditableSelectionScopeAndLatestAttach() throws Exception {
        try (var controller = scene()) {
            NativeVisualProbeActivity activity = controller.get(); NativeUi ui = ui(activity); List<String> reads = new ArrayList<>();
            frames(host(activity), 600);
            NativeAppearanceRuntime appearance = ReflectionHelpers.getField(activity, "appearanceRuntime");
            List<?> baseline = new ArrayList<>((List<?>) ReflectionHelpers.getField(appearance, "listeners"));
            NativeFileModel model = new NativeFileModel("p");
            model.accept(".", new JSONObject("{entries:[{name:src,path:src,kind:directory}]}"));
            model.accept("src", new JSONObject("{entries:[{name:Main.java,path:'src/Main.java',kind:text}]}"));
            model.requested.addAll(List.of(".", "src")); model.expanded.add("src"); model.selected = "src/Main.java";
            NativeFileBrowser browser = new NativeFileBrowser(ui, "Project files", model, null, (path, done) -> reads.add(path), file -> {}, link -> {}, () -> {}, value -> {});
            host(activity).addView(browser, new ViewGroup.LayoutParams(-1, -1)); frames(host(activity), 600);
            TextView title = text(browser.header, "Project files"); role(title, "text.label", "normal"); assertEquals(13f, title.getTextSize(), .01f);
            browser.toggleSearch(true); browser.search.setText("Main"); browser.search.setSelection(1, 3); assertTrue(browser.search.requestFocus());
            Editable editable = browser.search.getText(); Object composing = new Object(); editable.setSpan(composing, 1, 3, Spanned.SPAN_COMPOSING | Spanned.SPAN_EXCLUSIVE_EXCLUSIVE);
            frames(host(activity), 600); TextView row = text(browser.list, "Main.java"); assertNotNull("The filtered real ListView must contain Main.java", row);
            assertEquals(600, host(activity).getWidth()); assertEquals(600, browser.getWidth()); assertTrue(browser.list.getHeight() >= ui.dp(60));
            android.graphics.Bitmap image = android.graphics.Bitmap.createBitmap(row.getWidth(), row.getHeight(), android.graphics.Bitmap.Config.ARGB_8888);
            try {
                row.draw(new android.graphics.Canvas(image));
                assertEquals("ListView's public selected flag is independent of the file selection painted by NativeTreeRow", ui.selected, image.getPixel(row.getWidth() - 12, row.getHeight() / 2));
            } finally { image.recycle(); }
            int left = row.getPaddingLeft(), top = browser.list.getChildAt(0).getTop(), scope = model.scope;
            activity.selectTypography("large"); activity.updateAppearance("layout", new JSONObject("{density:comfortable}")); frames(host(activity), 600);
            role(row, "text.ui", "large"); role(browser.search, "text.input", "large"); assertSame(row, text(browser.list, "Main.java"));
            assertNotNull(browser.search.getLayout());
            assertTrue(browser.search.getHeight() >= browser.search.getLayout().getHeight() + browser.search.getCompoundPaddingTop() + browser.search.getCompoundPaddingBottom());
            assertNull(browser.shellPresentation.ui.chatPresentation);
            assertEquals(ui.dp(10), browser.treePane.getPaddingTop()); assertEquals(ui.dp(10), browser.header.getPaddingTop());
            assertEquals(left, row.getPaddingLeft()); assertEquals(ui.dp(56), left); assertTrue(row.getHeight() >= ui.dp(30));
            assertEquals(top, browser.list.getChildAt(0).getTop()); assertTrue(browser.header.getHeight() >= ui.dp(49)); assertEquals(ui.dp(32), browser.header.refresh.getHeight());
            assertSame(editable, browser.search.getText()); assertEquals(1, browser.search.getSelectionStart()); assertEquals(3, browser.search.getSelectionEnd());
            assertEquals(1, editable.getSpanStart(composing)); assertEquals(3, editable.getSpanEnd(composing)); assertTrue(browser.search.hasFocus());
            assertEquals("main", model.query); assertEquals("src/Main.java", model.selected); assertTrue(model.expanded.contains("src")); assertEquals(scope, model.scope); assertTrue(reads.isEmpty());
            host(activity).removeView(browser); unbound(ui.chatPresentation.typography, row); unbound(ui.chatPresentation.typography, browser.search);
            unbound(browser.shellPresentation.typography, row); unbound(browser.shellPresentation.typography, browser.search);
            assertTrue(((java.util.Map<?, ?>) ReflectionHelpers.getField(browser.shellPresentation.typography, "bindings")).isEmpty());
            frames(host(activity), 600);
            List<?> detachedListeners = ReflectionHelpers.getField(appearance, "listeners");
            assertEquals(baseline.size(), detachedListeners.size());
            for (int i = 0; i < baseline.size(); i++) assertSame(baseline.get(i), detachedListeners.get(i));
            float detached = row.getTextSize(); activity.selectTypography("small"); activity.updateAppearance("layout", new JSONObject("{density:compact}")); frames(host(activity), 600);
            assertEquals(detached, row.getTextSize(), .01); host(activity).addView(browser, new ViewGroup.LayoutParams(-1, -1)); frames(host(activity), 600);
            role(text(browser.list, "Main.java"), "text.ui", "small"); role(browser.search, "text.input", "small"); assertSame(editable, browser.search.getText()); assertTrue(reads.isEmpty());
            browser.deactivate(); host(activity).removeView(browser);
        }
    }

    @Test public void wikiNavigationRetainsEditableGroupsDocumentAndRequestsAcrossShellUpdates() throws Exception {
        try (var controller = scene()) {
            NativeVisualProbeActivity activity = controller.get(); List<String> reads = new ArrayList<>(); JSONObject bundle = bundle();
            NativeWikiReader reader = new NativeWikiReader(ui(activity), "p", "a", "Example", "Server", (path, done) -> { reads.add(path); done.done(bundle, null); }, link -> {});
            reader.show(); reader.getWindow().setLayout(600, 800);
            try {
                View viewport = (View) reader.shell.getParent(); frames(viewport, 600); Object markdown = ReflectionHelpers.getField(reader, "documentMarkdown"), context = ReflectionHelpers.getField(reader, "documentContext");
                control(reader.header, "Documents").performClick(); reader.navigation.show(false); frames(viewport, 600);
                EditText search = (EditText) control(reader.navigation.sheet, "Search documents"); search.setText("index.md"); search.setSelection(1, 6); assertTrue(search.requestFocus());
                Editable editable = search.getText(); Object composing = new Object(); editable.setSpan(composing, 2, 5, Spanned.SPAN_COMPOSING | Spanned.SPAN_EXCLUSIVE_EXCLUSIVE);
                View group = reader.navigation.sheet.findViewWithTag("wiki:Overview"); group.performClick(); frames(viewport, 600);
                ViewGroup groups = (ViewGroup) group.getParent();
                View content = groups.getChildAt(groups.indexOfChild(group) + 1);
                TextView title = text(reader.navigation.sheet, "Example"), entry = text(content, "Overview"); int requests = reads.size();
                assertNotNull(entry); assertEquals(600, viewport.getWidth()); assertEquals(600, reader.getWindow().getDecorView().getWidth());
                activity.selectTypography("large"); activity.updateAppearance("layout", new JSONObject("{density:compact}")); frames(viewport, 600);
                role(title, "text.heading.md", "large"); role(text(reader.navigation.sheet, "Server"), "text.meta", "large"); role(search, "text.ui", "large"); role(((NativeDisclosureRow) group).label, "text.label", "large");
                assertSame(group, reader.navigation.sheet.findViewWithTag("wiki:Overview")); assertFalse(group.isSelected()); assertTrue(group.getHeight() >= 44); assertEquals(View.GONE, ((View) entry.getParent()).getVisibility());
                assertSame(editable, search.getText()); assertEquals(1, search.getSelectionStart()); assertEquals(6, search.getSelectionEnd()); assertEquals(2, editable.getSpanStart(composing)); assertEquals(5, editable.getSpanEnd(composing)); assertTrue(search.hasFocus());
                assertSame(markdown, ReflectionHelpers.getField(reader, "documentMarkdown")); assertSame(context, ReflectionHelpers.getField(reader, "documentContext")); assertEquals(requests, reads.size());
                assertEquals(8, search.getPaddingTop()); assertTrue(search.getHeight() >= search.getMinimumHeight());
                group.performClick(); frames(viewport, 600); role(entry, "text.ui", "large"); assertTrue(entry.getHeight() >= 32); assertTrue(entry.isSelected()); assertEquals(new WebPalette(false).primary, entry.getCurrentTextColor()); assertEquals(requests, reads.size());
                activity.updateAppearance("accessibility", new JSONObject("{contrast:more}")); frames(viewport, 600);
                group.performClick(); frames(viewport, 600);
                assertEquals("Toggling a disclosure must retain its interface-role color", new WebPalette(false).text, ((NativeDisclosureRow) group).label.getCurrentTextColor());
                NativeDocumentPresentation presentation = ReflectionHelpers.getField(reader, "presentation"); control(reader.header, "Documents").performClick(); frames(viewport, 600); unbound(presentation.typography, search);
            } finally { reader.dismiss(); }
        }
    }

    private int offset(View row, View scroll) {
        int[] at = new int[2], origin = new int[2]; row.getLocationOnScreen(at); scroll.getLocationOnScreen(origin);
        return at[1] - origin[1];
    }
    private android.widget.ScrollView scroller(View row) {
        for (View node = row; node.getParent() instanceof View; node = (View) node.getParent())
            if (node instanceof android.widget.ScrollView) return (android.widget.ScrollView) node;
        throw new AssertionError("No navigation scroll ancestor");
    }
    @Test public void wikiDrawersPreserveVisibleRowsAcrossTypographyAndDensity() throws Exception {
        try (var controller = scene()) {
            NativeVisualProbeActivity activity = controller.get(); JSONObject bundle = bundle();
            JSONArray docs = bundle.getJSONArray("documents");
            for (int i = 0; i < 60; i++) docs.put(new JSONObject().put("path", String.format("guides/doc-%02d.md", i))
                    .put("title", "Document " + i).put("content", "# Document"));
            docs.getJSONObject(0).put("content", "# Wiki\n\n" + java.util.stream.IntStream.range(0, 60)
                    .mapToObj(i -> "## Section " + i + "\n\nParagraph words.").collect(java.util.stream.Collectors.joining("\n\n")));
            NativeWikiReader reader = new NativeWikiReader(ui(activity), "p", "a", "Example", "Server", (path, done) -> done.done(bundle, null), link -> {});
            reader.show(); reader.getWindow().setLayout(600, 800);
            try {
                View viewport = (View) reader.shell.getParent(); frames(viewport, 600);
                control(reader.header, "Documents").performClick(); reader.navigation.show(false); frames(viewport, 600);
                TextView row = text(reader.navigation.sheet, "Document 30"); assertNotNull(row);
                android.widget.ScrollView list = scroller(row); list.scrollBy(0, offset(row, list) + 8); frames(viewport, 600);
                int before = offset(row, list); assertEquals(-8, before, 2);
                activity.selectTypography("large"); activity.updateAppearance("layout", new JSONObject("{density:comfortable}")); frames(viewport, 600);
                assertEquals("Document navigation must preserve its own visible logical row", before, offset(row, list), 2);
                control(reader.header, "Documents").performClick(); frames(viewport, 600);
                control(reader.header, "Contents").performClick(); reader.inspector.show(false); frames(viewport, 600);
                TextView section = text(reader.inspector.sheet, "Section 30"); assertNotNull(section);
                android.widget.ScrollView toc = scroller(section); toc.scrollBy(0, offset(section, toc) + 8); frames(viewport, 600);
                int sectionBefore = offset(section, toc); assertEquals(-8, sectionBefore, 2);
                activity.selectTypography("small"); activity.updateAppearance("layout", new JSONObject("{density:compact}")); frames(viewport, 600);
                assertEquals("Contents navigation must preserve its own visible logical row", sectionBefore, offset(section, toc), 2);
            } finally { reader.dismiss(); }
        }
    }

    @Test public void wikiTocKeepsSelectedRowsAndLazyEvidenceAndCleansDetachedBindings() throws Exception {
        try (var controller = scene()) {
            NativeVisualProbeActivity activity = controller.get(); List<String> reads = new ArrayList<>(); JSONObject bundle = bundle();
            frames(host(activity), 600);
            NativeAppearanceRuntime appearance = ReflectionHelpers.getField(activity, "appearanceRuntime");
            List<?> baseline = new ArrayList<>((List<?>) ReflectionHelpers.getField(appearance, "listeners"));
            NativeWikiReader reader = new NativeWikiReader(ui(activity), "p", "a", "Example", "Server", (path, done) -> { reads.add(path); done.done(bundle, null); }, link -> {});
            reader.show(); reader.getWindow().setLayout(600, 800);
            try {
                View viewport = (View) reader.shell.getParent(); frames(viewport, 600);
                activity.selectTypography("large"); activity.updateAppearance("layout", new JSONObject("{density:comfortable}")); frames(viewport, 600);
                TextView heading = text(reader.body, "First"); int headingTop = 0;
                for (View node = heading; node != reader.scroll; node = (View) node.getParent()) headingTop += node.getTop();
                reader.scroll.scrollTo(0, headingTop - 20); frames(viewport, 600);
                control(reader.header, "Contents").performClick(); reader.inspector.show(false); frames(viewport, 600);
                assertEquals("正文和惰性 Inspector 共用 Reader 的唯一文档作用域", baseline.size() + 1,
                        ((List<?>) ReflectionHelpers.getField(appearance, "listeners")).size());
                TextView first = text(reader.inspector.sheet, "First"), second = text(reader.inspector.sheet, "Second"); role(first, "text.ui", "large"); assertEquals(10, first.getPaddingLeft()); assertEquals(20, second.getPaddingLeft()); assertTrue(first.getHeight() >= 27);
                role(text(reader.inspector.sheet, "On this page"), "text.label", "large"); role(text(reader.inspector.sheet, "v1"), "text.meta", "large");
                assertNull(text(reader.inspector.sheet, "Login")); assertNull(text(reader.inspector.sheet, "main.go:2"));
                View related = reader.inspector.sheet.findViewWithTag("wiki:Related content"), evidence = reader.inspector.sheet.findViewWithTag("wiki:Source evidence");
                int requests = reads.size(); related.performClick(); evidence.performClick(); frames(viewport, 600);
                role(text(reader.inspector.sheet, "Login"), "text.ui", "large"); role(text(reader.inspector.sheet, "main.go:2"), "text.meta", "large"); assertTrue(related.isSelected()); assertTrue(evidence.isSelected());
                assertTrue(first.isSelected()); activity.selectTypography("small"); activity.updateAppearance("layout", new JSONObject("{density:compact}")); frames(viewport, 600);
                assertSame(first, text(reader.inspector.sheet, "First")); role(first, "text.ui", "small"); assertTrue(first.isSelected()); assertEquals(new WebPalette(false).primary, first.getCurrentTextColor());
                assertEquals(10, first.getPaddingLeft()); assertEquals(20, second.getPaddingLeft()); assertTrue(first.getHeight() >= 27); assertTrue(related.isSelected()); assertTrue(evidence.isSelected()); assertEquals(requests, reads.size());
                reader.header.setMinimumHeight(reader.header.getHeight() + 30); frames(viewport, 600);
                assertEquals("An open inspector must stay below the growing toolbar", reader.header.getBottom() + 1,
                        ((android.widget.FrameLayout.LayoutParams) reader.inspector.getLayoutParams()).topMargin);
                activity.getIntent().putExtra("theme", "dark"); activity.appearanceSnapshot(); frames(viewport, 600);
                assertEquals("Padding and selected-color painters must both survive palette-only changes", new WebPalette(true).primary, first.getCurrentTextColor());
                assertEquals(new WebPalette(true).muted, second.getCurrentTextColor());
                activity.updateAppearance("accessibility", new JSONObject("{contrast:more}")); frames(viewport, 600);
                assertEquals(new WebPalette(true).text, second.getCurrentTextColor());
                NativeDocumentPresentation presentation = ReflectionHelpers.getField(reader, "presentation"); reader.dismiss();
                java.util.Map<?, ?> bindings = ReflectionHelpers.getField(presentation.typography, "bindings"); assertTrue(bindings.isEmpty());
                assertEquals("Wiki 的阅读与抽屉作用域应全部释放，保留原主窗口订阅身份", baseline, ReflectionHelpers.getField(appearance, "listeners"));
            } finally { reader.dismiss(); }
        }
    }
}
