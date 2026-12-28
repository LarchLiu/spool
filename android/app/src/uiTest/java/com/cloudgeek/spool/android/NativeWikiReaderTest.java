package com.cloudgeek.spool.android;

import static org.junit.Assert.*;
import android.app.Activity;
import android.os.Looper;
import android.text.Spanned;
import android.view.*;
import android.widget.*;
import java.io.IOException;
import java.time.Duration;
import java.util.ArrayList;
import java.util.List;
import org.json.*;
import org.junit.Test;
import org.junit.runner.RunWith;
import org.robolectric.*;
import org.robolectric.annotation.Config;
import java.util.concurrent.atomic.AtomicInteger;

@RunWith(RobolectricTestRunner.class)
@Config(sdk=35)
@org.robolectric.annotation.GraphicsMode(org.robolectric.annotation.GraphicsMode.Mode.NATIVE)
public class NativeWikiReaderTest {
    private JSONObject bundle(String id,String text) throws Exception {
        return new JSONObject().put("project_id","project-123").put("account_id","account-123").put("project_name","Example").put("status","published")
          .put("state",new JSONObject().put("source_sha","abc")).put("revision",new JSONObject().put("revision_id",id))
          .put("documents",new JSONArray().put(new JSONObject().put("path","index.md").put("title","Overview").put("content",text)).put(new JSONObject().put("path","flows/login.md").put("title","Login").put("content","# Login\n\n## State\nReady")))
          .put("revisions",new JSONArray().put(new JSONObject().put("revision_id","latest").put("validation","passed").put("created_at","2026-11-29T00:00:00Z")).put(new JSONObject().put("revision_id","old").put("validation","passed").put("created_at","2026-11-28T00:00:00Z")));
    }
    private TextView text(View root,String value) { if(root instanceof TextView&&((TextView)root).getText().toString().equals(value))return (TextView)root;if(root instanceof ViewGroup)for(int i=0;i<((ViewGroup)root).getChildCount();i++){TextView found=text(((ViewGroup)root).getChildAt(i),value);if(found!=null)return found;}return null; }
    private boolean visible(View view) { if(view==null)return false;for(View current=view;;){if(current.getVisibility()!=View.VISIBLE)return false;if(!(current.getParent() instanceof View))return true;current=(View)current.getParent();} }
    private View layoutViewport(NativeWikiReader reader, int width, int height) {
        View viewport = (View) reader.shell.getParent();
        viewport.measure(View.MeasureSpec.makeMeasureSpec(width, View.MeasureSpec.EXACTLY), View.MeasureSpec.makeMeasureSpec(height, View.MeasureSpec.EXACTLY));
        viewport.layout(0, 0, width, height); viewport.getViewTreeObserver().dispatchOnPreDraw(); return viewport;
    }
    @Test @Config(qualifiers = "w360dp-h800dp-mdpi")
    public void compactEmptyWikiCentersChatInstructionsUntilDocumentsArrive() throws Exception {
        try (var controller = Robolectric.buildActivity(Activity.class).setup()) {
            NativeUi ui = new NativeUi(controller.get(), false, "en");
            JSONObject published = bundle("latest", "# Published Wiki");
            JSONObject empty = new JSONObject(published.toString()).put("documents", new JSONArray());
            JSONObject[] response = {empty};
            NativeWikiReader reader = new NativeWikiReader(ui, "project-123", "account-123", "Example", "Server",
                    (path, done) -> done.done(response[0], null), link -> {});
            reader.show();
            try {
                View viewport = layoutViewport(reader, 360, 800);
                ProjectPluginScreenshots.capture(viewport, "wiki-360");
                TextView title = text(reader.body, "Your project, documented.");
                TextView command = text(reader.body, "/wiki create");
                assertTrue(visible(text(reader.body, "PROJECT KNOWLEDGE")));
                assertTrue(title.getTop() > reader.body.getHeight() / 4);
                assertEquals(reader.body.getWidth(), title.getLeft() + title.getRight(), 1);
                assertTrue(title.getBottom() < command.getTop());
                assertTrue(command.isTextSelectable());
                assertTrue(visible(text(reader.body, "Use / → Wiki → Create Wiki in the project chat.")));
                assertFalse(control(reader.header, "Read").isEnabled());

                control(reader.header, "Documents").performClick();
                assertNull(text(reader.navigation.sheet, "No matching documents"));
                reader.onBackPressed();
                empty.put("updating", true);
                control(reader.header, "Refresh").performClick();
                assertTrue(visible(text(reader.body, "The first Wiki is being generated. Refresh after it is published.")));

                response[0] = published;
                control(reader.header, "Refresh").performClick();
                assertNull(text(reader.body, "/wiki create"));
                assertTrue(visible(text(reader.body, "index.md")));
                assertTrue(control(reader.header, "Read").isEnabled());
            } finally { reader.dismiss(); }
        }
    }
    @Test public void compactInspectorMatchesWebContentsAndLeavesTheExitAccessible() throws Exception {
        RuntimeEnvironment.setQualifiers("w600dp-h900dp-mdpi");
        for (boolean dark : new boolean[]{false, true}) try (var controller = Robolectric.buildActivity(Activity.class).setup()) {
            NativeUi ui = new NativeUi(controller.get(), dark, "en");
            JSONObject value = bundle("version-1", "# Project Wiki\n\n## Overview\nWelcome\n\n### Details\nDetails\n\n[Login](flows/login.md)\n\n[ref: src/main.go:2]");
            value.getJSONObject("state").put("source_sha", "1234567890abcdef").put("source_dirty", true);
            NativeWikiReader reader = new NativeWikiReader(ui, "project-123", "account-123", "Example", "Server", (path, done) -> done.done(value, null), link -> {});
            reader.show(); Shadows.shadowOf(Looper.getMainLooper()).idle();
            for (int width : new int[]{320, 390, 400, 600}) {
                layoutViewport(reader, width, 900);
                assertEquals(56, reader.header.getHeight());
                assertTrue(visible(text(reader.header, "Example")));
                assertFalse(visible(text(reader.header, "Wiki")));
                View exit = control(reader.header, "Close"); assertTrue(exit.getRight() <= reader.header.getWidth() - reader.header.getPaddingRight());
                control(reader.header, "Contents").performClick(); reader.inspector.show(false);
                View viewport = layoutViewport(reader, width, 900);
                assertEquals(260, reader.inspector.sheet.getWidth()); assertEquals(width - 260, reader.inspector.sheet.getLeft());
                assertEquals(reader.header.getBottom() + 1, reader.inspector.getTop());
                assertEquals(View.IMPORTANT_FOR_ACCESSIBILITY_AUTO, reader.shell.getImportantForAccessibility());
                assertNull(text(reader.inspector.sheet, "Project Wiki"));
                TextView overview = text(reader.inspector.sheet, "Overview"), details = text(reader.inspector.sheet, "Details");
                assertEquals(NativeTypography.resolve("text.ui", "normal").fontSizeSp, overview.getTextSize(), .01); assertEquals(10, overview.getPaddingLeft()); assertEquals(20, details.getPaddingLeft());
                assertNotNull(text(reader.inspector.sheet, "version-1")); assertNotNull(text(reader.inspector.sheet, "Source baseline · 12345678 · Working changes included"));
                View related = reader.inspector.sheet.findViewWithTag("wiki:Related content"), evidence = reader.inspector.sheet.findViewWithTag("wiki:Source evidence");
                assertFalse(related.isSelected()); assertFalse(evidence.isSelected());
                related.performClick(); evidence.performClick(); layoutViewport(reader, width, 900);
                assertNotNull(text(reader.inspector.sheet, "Login")); assertNotNull(text(reader.inspector.sheet, "main.go:2")); assertNotNull(control(reader.inspector.sheet, "src/main.go:2"));
                if (width == 400) {
                    android.graphics.Bitmap image = android.graphics.Bitmap.createBitmap(width, 900, android.graphics.Bitmap.Config.ARGB_8888);
                    viewport.draw(new android.graphics.Canvas(image));
                    java.nio.file.Path output = java.nio.file.Path.of(System.getProperty("spool.ui.artifacts")); java.nio.file.Files.createDirectories(output);
                    try (java.io.OutputStream stream = java.nio.file.Files.newOutputStream(output.resolve("wiki-inspector-" + (dark ? "dark" : "light") + ".png"))) {
                        assertTrue(image.compress(android.graphics.Bitmap.CompressFormat.PNG, 100, stream));
                    }
                    image.recycle();
                }
                related.performClick(); evidence.performClick(); reader.inspector.performClick(); assertNull(reader.inspector);
            }
            layoutViewport(reader, 900, 900);
            TextView feature = text(reader.header, "Wiki"), project = text(reader.header, "Example");
            assertTrue(visible(feature)); assertTrue(visible(project));
            assertTrue(feature.getRight() <= project.getLeft());
            value.put("project_name", "Renamed Project");
            value.getJSONArray("documents").getJSONObject(0).put("content", "# Only a title"); control(reader.header, "Refresh").performClick();
            assertTrue(visible(text(reader.header, "Renamed Project")));
            control(reader.header, "Contents").performClick(); assertNotNull(text(reader.inspector.sheet, "No sections in this view"));
            control(reader.header, "Close").performClick(); assertFalse(reader.isShowing());
        }
    }
    @Test public void contentsFollowsTheReadingPositionIncludingShortSectionsAtTheEnd() throws Exception {
        RuntimeEnvironment.setQualifiers("w390dp-h850dp-mdpi");
        try (var controller = Robolectric.buildActivity(Activity.class).setup()) {
            NativeUi ui = new NativeUi(controller.get(), false, "en");
            // 阅读页会克隆并校准正式主题；参考墨色必须来自同一快照，而非 classic 构造色。
            ui.refreshPresentation(NativeCodePresentation.defaults(ui), ui.locale);
            String filler = "A line of article content.\n\n".repeat(36);
            StringBuilder markdown = new StringBuilder("# Wiki\n\n## First section\n\n" + filler);
            for (int i = 1; i <= 36; i++) markdown.append("## End note ").append(i).append("\n\nShort section.\n\n");
            JSONObject value = bundle("latest", markdown.toString());
            NativeWikiReader reader = new NativeWikiReader(ui, "project-123", "account-123", "Example", "Server",
                    (path, done) -> done.done(value, null), link -> fail("Unexpected external link"));
            try {
                reader.show(); Shadows.shadowOf(Looper.getMainLooper()).idle();
                layoutViewport(reader, 390, 850);
                View contents = control(reader.header, "Contents");
                TextView firstHeading = text(reader.body, "First section");
                int firstTop = 0;
                for (View node = firstHeading; node != reader.scroll; node = (View) node.getParent()) firstTop += node.getTop();
                reader.scroll.scrollTo(0, firstTop - ui.dp(20));
                contents.performClick();
                layoutViewport(reader, 390, 850);
                assertTrue(text(reader.inspector.sheet, "First section").isSelected());
                contents.performClick();

                reader.scroll.scrollTo(0, reader.body.getHeight());
                int end = reader.scroll.getScrollY(), lastTop = 0;
                for (View node = text(reader.body, "End note 36"); node != reader.scroll; node = (View) node.getParent()) lastTop += node.getTop();
                assertTrue("The final heading cannot reach the top", lastTop - end > ui.dp(100));
                contents.performClick(); reader.inspector.show(false);
                layoutViewport(reader, 390, 850);
                TextView last = text(reader.inspector.sheet, "End note 36");
                assertTrue(last.isSelected());
                assertEquals(ui.primary, last.getCurrentTextColor());
                android.graphics.Rect visible = new android.graphics.Rect();
                assertTrue(last.getGlobalVisibleRect(visible));
                assertEquals(last.getHeight(), visible.height());
                text(reader.inspector.sheet, "End note 35").performClick();
                assertNull(reader.inspector);
                assertEquals(end, reader.scroll.getScrollY());
                contents.performClick();
                layoutViewport(reader, 390, 850);
                assertTrue(text(reader.inspector.sheet, "End note 35").isSelected());
                assertFalse(text(reader.inspector.sheet, "End note 36").isSelected());
                reader.scroll.scrollTo(0, end - ui.dp(80));
                assertFalse(text(reader.inspector.sheet, "End note 35").isSelected());
                reader.scroll.scrollTo(0, end);
                assertTrue(text(reader.inspector.sheet, "End note 36").isSelected());

                control(reader.toolbar, "Source").performClick();
                contents.performClick();
                assertFalse(text(reader.inspector.sheet, "First section").isSelected());
                text(reader.inspector.sheet, "First section").performClick();
                layoutViewport(reader, 390, 850);
                assertEquals(firstTop - ui.dp(20), reader.scroll.getScrollY());
            } finally { reader.dismiss(); }
        }
    }

    private void readingFrames(NativeWikiReader reader) {
        for (int i = 0; i < 6; i++) {
            layoutViewport(reader, 390, 850);
            Shadows.shadowOf(Looper.getMainLooper()).idle();
        }
    }
    private NativeDocumentAnchor readAt(NativeWikiReader reader, String paragraph, int line) {
        TextView view = text(reader.body, paragraph); assertNotNull(view);
        int top = 0;
        for (View node = view; node != reader.scroll; node = (View) node.getParent()) top += node.getTop();
        ((NativeDocumentScroll) reader.scroll).userMoved.run();
        reader.scroll.scrollTo(0, top + view.getPaddingTop() + view.getLayout().getLineTop(line) - 9);
        readingFrames(reader);
        LinearLayout markdown = org.robolectric.util.ReflectionHelpers.getField(reader, "documentMarkdown");
        NativeDocumentAnchor anchor = NativeDocumentAnchor.captureReadingPosition(reader.scroll, markdown);
        assertNotNull(anchor); assertTrue(reader.scroll.getScrollY() > 0); return anchor;
    }
    private void assertReadingAt(NativeWikiReader reader, String paragraph, NativeDocumentAnchor anchor) {
        readingFrames(reader);
        TextView view = text(reader.body, paragraph); assertNotNull(view);
        int top = 0;
        for (View node = view; node != reader.scroll; node = (View) node.getParent()) top += node.getTop();
        int line = view.getLayout().getLineForOffset(anchor.character);
        java.util.Map<String, NativeDocumentAnchor> positions = org.robolectric.util.ReflectionHelpers.getField(reader, "positions");
        NativeDocumentAnchor saved = positions.get("index.md");
        assertEquals("scroll=" + reader.scroll.getScrollY() + ", restoring=" + org.robolectric.util.ReflectionHelpers.getField(reader, "restoringReadingPosition")
                + ", expected=" + anchor.character + "/" + anchor.offset + ", saved=" + (saved == null ? "null" : saved.character + "/" + saved.offset),
                anchor.offset, top + view.getPaddingTop() + view.getLayout().getLineTop(line)
                - view.getScrollY() - reader.scroll.getScrollY(), 2);
    }
    @Test @Config(qualifiers = "w390dp-h850dp-mdpi")
    public void readingPositionsSurviveDocumentABRebuildsIndependently() throws Exception {
        try (var controller = Robolectric.buildActivity(Activity.class).setup()) {
            String a = "Document A readable paragraph. ".repeat(160), b = "Document B different readable paragraph. ".repeat(160);
            JSONObject value = bundle("latest", "# Document A\n\n" + a);
            value.getJSONArray("documents").getJSONObject(0).put("title", "Document A");
            value.getJSONArray("documents").getJSONObject(1).put("title", "Document B").put("content", "# Document B\n\n" + b);
            NativeWikiReader reader = new NativeWikiReader(new NativeUi(controller.get(), false, "en"),
                    "project-123", "account-123", "Example", "Server", (path, done) -> done.done(value, null), link -> fail());
            try {
                reader.show(); reader.getWindow().setLayout(390, 850); readingFrames(reader);
                TextView firstA = text(reader.body, a.trim());
                NativeDocumentAnchor anchorA = readAt(reader, a.trim(), 10);
                control(reader.header, "Documents").performClick(); text(reader.navigation.sheet, "Document B").performClick(); readingFrames(reader);
                assertEquals(0, reader.scroll.getScrollY());
                NativeDocumentAnchor anchorB = readAt(reader, b.trim(), 20);
                control(reader.header, "Documents").performClick(); text(reader.navigation.sheet, "Document A").performClick();
                assertReadingAt(reader, a.trim(), anchorA); assertNotSame(firstA, text(reader.body, a.trim()));
                control(reader.header, "Documents").performClick(); text(reader.navigation.sheet, "Document B").performClick();
                assertReadingAt(reader, b.trim(), anchorB);
            } finally { reader.dismiss(); }
        }
    }
    @Test @Config(qualifiers = "w390dp-h850dp-mdpi")
    public void readingPositionSurvivesSourceAndEvidenceRebuildsButRejectsChangedText() throws Exception {
        try (var controller = Robolectric.buildActivity(Activity.class).setup()) {
            String paragraph = "Readable article with stable logical characters. ".repeat(160);
            JSONObject value = bundle("latest", "# Article\n\n" + paragraph + "\n\n[ref: src/main.go:2]");
            JSONObject evidence = new JSONObject().put("kind", "text").put("content", "before\nevidence\n".repeat(60));
            NativeWikiReader reader = new NativeWikiReader(new NativeUi(controller.get(), false, "en"),
                    "project-123", "account-123", "Example", "Server", (path, done) -> done.done(path.contains("/source?")
                            ? evidence : value, null), link -> fail());
            try {
                reader.show(); reader.getWindow().setLayout(390, 850); readingFrames(reader);
                NativeDocumentAnchor anchor = readAt(reader, paragraph.trim(), 12);
                control(reader.toolbar, "Source").performClick(); readingFrames(reader);
                java.util.Map<String, NativeDocumentAnchor> positions = org.robolectric.util.ReflectionHelpers.getField(reader, "positions");
                assertEquals("进入 Source 必须保存阅读字符", anchor.character, positions.get("index.md").character);
                assertEquals("进入 Source 必须保存阅读偏移", anchor.offset, positions.get("index.md").offset);
                reader.scroll.scrollTo(0, 240);
                control(reader.toolbar, "Read").performClick(); assertReadingAt(reader, paragraph.trim(), anchor);
                TextView previous = text(reader.body, paragraph.trim());
                clickLink(text(reader.body, "src/main.go:2")); readingFrames(reader);
                assertNotNull(text(reader.body, "before\nevidence\n".repeat(60)));
                control(reader.shell, "Back").performClick(); assertReadingAt(reader, paragraph.trim(), anchor);
                assertNotSame(previous, text(reader.body, paragraph.trim()));
                value.getJSONArray("documents").getJSONObject(0).put("content", "# Article\n\n" + "Changed article paragraph. ".repeat(160));
                control(reader.header, "Refresh").performClick(); readingFrames(reader);
                assertEquals("修改正文后不能用旧字符锚点覆盖新文档", 0, reader.scroll.getScrollY());
            } finally { reader.dismiss(); }
        }
    }

    @Test public void closingReaderDisposesItsQuestionWindowWithoutStoppingTheAnswer() throws Exception {
        try (var controller = Robolectric.buildActivity(Activity.class).setup()) {
            JSONObject latest = bundle("version-1", "# Overview");
            JSONObject agents = new JSONObject("{\"can_ask\":true,\"agents\":[{\"backend\":\"codex\",\"enabled\":true,\"installed\":true}]}");
            JSONObject permissions = new JSONObject("{\"current\":\"ask\",\"modes\":[{\"id\":\"ask\",\"available\":true}]}");
            JSONObject chat = new JSONObject("{\"id\":\"conversation-123\",\"project_id\":\"project-123\",\"backend\":\"codex\",\"status\":\"running\",\"turns\":[],\"transcript\":{\"parts\":[]}}");
            AtomicInteger reads = new AtomicInteger(); List<String> writes = new ArrayList<>();
            NativeWikiReader reader = new NativeWikiReader(new NativeUi(controller.get(), false, "en"), "project-123", "account-123", "Example", "Server", (path, done) -> {
                reads.incrementAndGet(); done.done(path.contains("/agents?") ? agents : path.contains("/permissions?") ? permissions : path.contains("/conversations/") ? chat : latest, null);
            }, (path, body, done) -> { writes.add(path); done.done(chat, null); }, link -> {});
            reader.show(); var looper = Shadows.shadowOf(Looper.getMainLooper()); looper.idle();
            control(reader.header, "Ask Wiki").performClick(); NativeWikiQuestions questions = reader.questions;
            questions.editor.setText("Explain the current project"); questions.send.performClick(); assertEquals(2, writes.size());
            control(reader.header, "Close").performClick(); assertFalse(reader.isShowing()); assertNull(reader.questions); assertEquals(0, questions.log.getChildCount());
            int afterClose = reads.get(); looper.idleFor(Duration.ofSeconds(31)); assertEquals(afterClose, reads.get()); assertEquals(2, writes.size());
        }
    }
    @Test public void documentGroupsCollapseIndependentlyAndSearchRestoresNavigationState() throws Exception {
        try(var controller=Robolectric.buildActivity(Activity.class).setup()) {
            NativeUi ui=new NativeUi(controller.get(),false,"en");
            ui.beforeDisclosure=view->fail("Wiki groups must not change the chat scroll state");
            JSONObject value=bundle("latest","# Start");
            value.getJSONArray("documents")
                .put(new JSONObject().put("path","overview.md").put("title","Project guide").put("content","# Project guide"))
                .put(new JSONObject().put("path","domains/access.md").put("title","Access").put("content","# Access\n\nPermissions"))
                .put(new JSONObject().put("path","diagrams/entities.md").put("title","Entities").put("content","# Entities"));
            NativeWikiReader reader=new NativeWikiReader(ui,"project-123","account-123","Example","Server",(path,done)->done.done(value,null),link->{});
            reader.show();Shadows.shadowOf(android.os.Looper.getMainLooper()).idle();control(reader.shell,"Documents").performClick();
            String[] labels={"Overview","Business domains","Business flows","Diagrams and models"};
            for(String label:labels)assertTrue(reader.navigation.sheet.findViewWithTag("wiki:"+label).isSelected());
            View overview=reader.navigation.sheet.findViewWithTag("wiki:Overview"),domains=reader.navigation.sheet.findViewWithTag("wiki:Business domains");
            assertEquals("Overview · 2",overview.getContentDescription());
            overview.performClick();assertFalse(visible(text(reader.navigation.sheet,"Project guide")));assertTrue(visible(text(reader.navigation.sheet,"Access")));
            overview.performAccessibilityAction(android.view.accessibility.AccessibilityNodeInfo.ACTION_EXPAND,null);assertTrue(visible(text(reader.navigation.sheet,"Project guide")));
            overview.performAccessibilityAction(android.view.accessibility.AccessibilityNodeInfo.ACTION_COLLAPSE,null);assertFalse(visible(text(reader.navigation.sheet,"Project guide")));
            domains.performClick();assertFalse(visible(text(reader.navigation.sheet,"Access")));assertTrue(visible(text(reader.navigation.sheet,"Login")));assertTrue(visible(text(reader.navigation.sheet,"Entities")));
            EditText search=(EditText)text(reader.navigation.sheet,"");assertNotNull(search);
            search.setText("domains/access.md");assertTrue(visible(text(reader.navigation.sheet,"Access")));assertNull(reader.navigation.sheet.findViewWithTag("wiki:Overview"));
            domains=reader.navigation.sheet.findViewWithTag("wiki:Business domains");assertEquals("Business domains · 1",domains.getContentDescription());
            domains.performClick();assertFalse(visible(text(reader.navigation.sheet,"Access")));
            search.setText("Permissions");assertTrue(visible(text(reader.navigation.sheet,"Access")));
            search.setText("no-document-matches-this-query");assertNotNull(text(reader.navigation.sheet,"No matching documents"));
            search.setText("");assertFalse(reader.navigation.sheet.findViewWithTag("wiki:Overview").isSelected());assertFalse(reader.navigation.sheet.findViewWithTag("wiki:Business domains").isSelected());
            assertFalse(visible(text(reader.navigation.sheet,"Project guide")));assertFalse(visible(text(reader.navigation.sheet,"Access")));
            text(reader.navigation.sheet,"Login").performClick();assertNull(reader.navigation);assertNotNull(text(reader.body,"State"));
            control(reader.toolbar,"Source").performClick();control(reader.shell,"Documents").performClick();
            assertFalse(reader.navigation.sheet.findViewWithTag("wiki:Overview").isSelected());assertFalse(reader.navigation.sheet.findViewWithTag("wiki:Business domains").isSelected());
            assertTrue(reader.navigation.sheet.findViewWithTag("wiki:Business flows").isSelected());
            reader.dismiss();
        }
    }
    @org.robolectric.annotation.Implements(className = "android.window.ProxyOnBackInvokedDispatcher", isInAndroidSdk = false)
    public static class BackDispatcher {
        android.window.OnBackInvokedCallback registered;
        @org.robolectric.annotation.Implementation
        protected void registerOnBackInvokedCallback(int priority, android.window.OnBackInvokedCallback callback) {
            if (priority == android.window.OnBackInvokedDispatcher.PRIORITY_DEFAULT) registered = callback;
        }
        @org.robolectric.annotation.Implementation
        protected void unregisterOnBackInvokedCallback(android.window.OnBackInvokedCallback callback) {
            if (registered == callback) registered = null;
        }
    }
    @Test @Config(shadows = BackDispatcher.class)
    public void predictiveBackClosesWikiOverlaysBeforeReader() throws Exception {
        try (var controller = Robolectric.buildActivity(Activity.class).setup()) {
            NativeUi ui = new NativeUi(controller.get(), false, "en");
            JSONObject latest = bundle("latest", "# Overview\n\n## Goals\nCurrent");
            NativeWikiReader reader = new NativeWikiReader(ui, "project-123", "account-123", "Example", "Server",
                    (path, done) -> done.done(path.contains("/agents?") ? new JSONObject() : latest, null),
                    (path, body, done) -> fail("Unexpected write"), link -> {});
            reader.show(); Shadows.shadowOf(Looper.getMainLooper()).idle();
            BackDispatcher dispatcher = org.robolectric.shadow.api.Shadow.extract(reader.getOnBackInvokedDispatcher());
            android.window.OnBackInvokedCallback back = dispatcher.registered;
            assertNotNull(back);
            control(reader.shell, "Documents").performClick(); assertNotNull(reader.navigation);
            back.onBackInvoked(); assertNull(reader.navigation); assertTrue(reader.isShowing());
            control(reader.shell, "Contents").performClick(); assertNotNull(reader.inspector);
            back.onBackInvoked(); assertNull(reader.inspector); assertTrue(reader.isShowing());
            control(reader.toolbar, "History").performClick();
            control(reader.shell, "Ask Wiki").performClick(); assertTrue(reader.questions.isShown());
            View decor = reader.getWindow().getDecorView();
            decor.measure(View.MeasureSpec.makeMeasureSpec(390, View.MeasureSpec.EXACTLY), View.MeasureSpec.makeMeasureSpec(900, View.MeasureSpec.EXACTLY));
            decor.layout(0, 0, 390, 900);
            NativeUi wikiUi = org.robolectric.util.ReflectionHelpers.getField(reader, "ui"), questionUi = reader.questions.ui;
            assertNotSame(wikiUi, questionUi);
            reader.questions.scope.performClick(); assertNotNull(questionUi.activePopover); assertNull(wikiUi.activePopover); assertNull(ui.activePopover);
            back.onBackInvoked(); assertNull(questionUi.activePopover); assertTrue(reader.questions.isShown());
            back.onBackInvoked(); assertEquals(View.GONE, reader.questions.getVisibility());
            assertNotNull(text(reader.body, "Version history")); assertTrue(reader.isShowing());
            back.onBackInvoked(); assertNull(text(reader.body, "Version history")); assertTrue(reader.isShowing());
            back.onBackInvoked(); assertFalse(reader.isShowing()); assertNull(dispatcher.registered);
        }
    }
    @Test public void missingRevisionAndNetworkFailurePreserveDraftButRevokedOrMismatchedAccessClearsIt() throws Exception {
        try (var controller = Robolectric.buildActivity(Activity.class).setup()) {
            JSONObject latest = bundle("latest", "# Overview");
            JSONObject[] active = {latest}; Exception[] failure = {null};
            JSONObject agents = new JSONObject("{\"can_ask\":true,\"agents\":[{\"backend\":\"codex\",\"installed\":true,\"enabled\":true}]}"),
                    permissions = new JSONObject("{\"current\":\"ask\",\"modes\":[{\"id\":\"ask\",\"available\":true}]}");
            AtomicInteger writes = new AtomicInteger();
            NativeWikiReader reader = new NativeWikiReader(new NativeUi(controller.get(), false, "en"),
                    "project-123", "account-123", "Example", "Server", (path, done) -> {
                if (path.contains("/agents?")) done.done(agents, null);
                else if (path.contains("/permissions?")) done.done(permissions, null);
                else if (path.contains("revision=old")) done.done(null, new MainActivity.ApiFailure(404, "Old Wiki version is unavailable", "wiki_revision_unavailable"));
                else done.done(failure[0] == null ? active[0] : null, failure[0]);
            }, (path, body, done) -> writes.incrementAndGet(), link -> {});
            reader.show(); Shadows.shadowOf(Looper.getMainLooper()).idle();
            View ask = control(reader.shell, "Ask Wiki"), refresh = control(reader.shell, "Refresh");
            ask.performClick(); NativeWikiQuestions draft = reader.questions; draft.editor.setText("Keep this question");
            assertTrue(draft.send.isEnabled());
            failure[0] = new IOException("Offline"); refresh.performClick();
            assertSame(draft, reader.questions); assertTrue(draft.isShown()); assertFalse(draft.send.isEnabled());
            assertEquals("Keep this question", draft.editor.getText().toString());
            failure[0] = null; refresh.performClick(); assertTrue(draft.send.isEnabled());
            draft.hide(); control(reader.toolbar, "History").performClick();
            ArrayList<View> versions = new ArrayList<>(); reader.body.findViewsWithText(versions, "Read", View.FIND_VIEWS_WITH_TEXT);
            versions.stream().filter(item -> item instanceof TextView && ((TextView) item).getText().toString().equals("Read"))
                    .reduce((first, last) -> last).orElseThrow().performClick();
            assertNotNull(text(reader.body, "Old Wiki version is unavailable"));
            ask.performClick(); assertSame(draft, reader.questions); assertTrue(draft.isShown()); assertFalse(draft.send.isEnabled());
            assertEquals("Keep this question", draft.editor.getText().toString()); assertEquals(0, writes.get());
            draft.hide(); text(reader.body, "Back to latest").performClick(); ask.performClick(); assertTrue(draft.send.isEnabled());
            failure[0] = new MainActivity.ApiFailure(404, "Project plugin is unavailable"); refresh.performClick();
            assertNull(reader.questions); assertEquals("", draft.editor.getText().toString()); assertFalse(ask.isEnabled());
            failure[0] = null; refresh.performClick(); ask.performClick();
            NativeWikiQuestions other = reader.questions; other.editor.setText("Private draft");
            active[0] = new JSONObject(latest.toString()).put("account_id", "other-account"); refresh.performClick();
            assertNull(reader.questions); assertEquals("", other.editor.getText().toString()); assertFalse(ask.isEnabled());
            reader.dismiss();
        }
    }
    @Test public void readerUsesFixedBindingAndNavigatesRealMarkdownAndHistory() throws Exception {
        try(var controller=Robolectric.buildActivity(Activity.class).setup()) {
            Activity activity=controller.get();NativeUi ui=new NativeUi(activity,false,"en");
            ui.beforeDisclosure=view->fail("Wiki controls must not change the chat scroll state");
            JSONObject latest=bundle("latest","# Overview\n\n## Goals\nCurrent\n\n[Login](flows/login.md)\n\n[ref: src/main.go:2]");JSONObject old=bundle("old","# Overview\n\nEarlier");
            NativeWikiReader reader=new NativeWikiReader(ui,"project-123","account-123","Example","Server",(path,done)->{assertTrue(path.startsWith("/api/project-plugins/project-123/wiki"));assertEquals("account-123",android.net.Uri.parse(path).getQueryParameter("account"));done.done(path.contains("revision=old")?old:latest,null);},link->fail("Unexpected external link"));
            reader.show();Shadows.shadowOf(android.os.Looper.getMainLooper()).idle();
            assertNotNull(text(reader.body,"Overview"));
            control(reader.shell,"Contents").performClick();assertNotNull(text(reader.inspector.sheet,"Goals"));
            View related=reader.inspector.sheet.findViewWithTag("wiki:Related content"),references=reader.inspector.sheet.findViewWithTag("wiki:Source evidence");
            assertNotNull(related);assertNotNull(references);assertFalse(related.isSelected());assertFalse(references.isSelected());
            assertNull(text(reader.inspector.sheet,"Login"));assertNull(text(reader.inspector.sheet,"src/main.go:2"));
            related.performClick();assertTrue(related.isSelected());assertNotNull(text(reader.inspector.sheet,"Login"));
            references.performAccessibilityAction(android.view.accessibility.AccessibilityNodeInfo.ACTION_EXPAND,null);
            assertTrue(references.isSelected());assertNotNull(text(reader.inspector.sheet,"main.go:2"));
            references.performAccessibilityAction(android.view.accessibility.AccessibilityNodeInfo.ACTION_COLLAPSE,null);assertFalse(references.isSelected());
            control(reader.shell,"Documents").performClick();text(reader.navigation.sheet,"Login").performClick();assertNotNull(text(reader.body,"State"));
            control(reader.toolbar,"History").performClick();assertNotNull(text(reader.body,"Version history"));assertNotNull(text(reader.body,"Compare versions"));
            text(reader.body,"Compare").performClick();assertNotNull(text(reader.body,"1 changed documents"));
            reader.dismiss();assertEquals(0,reader.body.getChildCount());
        }
    }
    private View control(View root, String label) {
        ArrayList<View> matches = new ArrayList<>();
        root.findViewsWithText(matches, label, View.FIND_VIEWS_WITH_CONTENT_DESCRIPTION);
        return matches.stream().filter(view -> label.contentEquals(view.getContentDescription())).findFirst().orElseThrow();
    }
    private <T extends View> List<T> views(View root, Class<T> type) {
        List<T> result = new ArrayList<>();
        if (type.isInstance(root)) result.add(type.cast(root));
        if (root instanceof ViewGroup) {
            ViewGroup group = (ViewGroup) root;
            for (int i = 0; i < group.getChildCount(); i++) result.addAll(views(group.getChildAt(i), type));
        }
        return result;
    }
    private List<NativeMarkdownLink> links(View root) {
        List<NativeMarkdownLink> result = new ArrayList<>();
        for (TextView text : views(root, TextView.class)) if (text.getText() instanceof Spanned) {
            Spanned value = (Spanned) text.getText();
            result.addAll(List.of(value.getSpans(0, value.length(), NativeMarkdownLink.class)));
        }
        return result;
    }
    @Test public void intelligentUiWikiKeepsSelectableOriginalSourceAndEvidenceNavigation() throws Exception {
        String source = "export default function App() {\n"
                + "  const evidence = '[ref: src/component.tsx:4]';\n"
                + "  return <button onClick={() => alert(evidence)}>{evidence}</button>;\n}";
        String markdown = "# Example\n\n```intelligent-ui\n" + source + "\n```\n\n[ref: src/main.go:2]";
        for (boolean dark : new boolean[] {false, true}) try (var controller = Robolectric.buildActivity(Activity.class).setup()) {
            NativeUi ui = new NativeUi(controller.get(), dark, "zh-CN");
            JSONObject value = bundle("latest", markdown);
            JSONObject evidenceFile = new JSONObject().put("kind", "text").put("content", "source evidence");
            List<String> sourceReads = new ArrayList<>();
            NativeWikiReader reader = new NativeWikiReader(ui, "project-123", "account-123", "Example", "Server", (path, done) -> {
                if (path.contains("/source?")) {
                    sourceReads.add(android.net.Uri.parse(path).getQueryParameter("path"));
                    done.done(evidenceFile, null);
                } else done.done(value, null);
            }, (path, body, done) -> fail("Source-only components must not write"), link -> fail("Unexpected external link"));
            try {
                reader.show(); Shadows.shadowOf(Looper.getMainLooper()).idle(); layoutViewport(reader, 390, 850);
                List<NativeCodeBlock> blocks = views(reader.body, NativeCodeBlock.class);
                assertEquals(1, blocks.size());
                NativeCodeBlock block = blocks.get(0);
                assertEquals(ui.t("Interactive component · Document"), block.language.getText().toString());
                assertEquals(source, block.code.getText().toString()); assertTrue(block.code.isTextSelectable());
                assertEquals(View.VISIBLE, block.sourceToggle.getVisibility()); assertEquals(View.GONE, block.enlarge.getVisibility());
                block.sourceToggle.performClick(); assertEquals(View.VISIBLE, block.scroll.getVisibility());
                assertTrue(views(reader.body, android.webkit.WebView.class).isEmpty());
                assertTrue(views(block, EditText.class).isEmpty()); assertTrue(links(block).isEmpty());
                assertTrue(block.copy.isEnabled()); block.copy.performClick();
                android.content.ClipboardManager clipboard = (android.content.ClipboardManager) ui.context.getSystemService(android.content.Context.CLIPBOARD_SERVICE);
                assertEquals(source, clipboard.getPrimaryClip().getItemAt(0).getText().toString());
                assertTrue(sourceReads.isEmpty());
                clickLink(text(reader.body, "src/main.go:2"));
                assertEquals(List.of("src/main.go"), sourceReads);
                TextView evidence = text(reader.body, "source evidence");
                assertNotNull(evidence); assertTrue(evidence.isTextSelectable());
                assertTrue(evidence instanceof NativeFileSource);
                control(reader.shell, "返回").performClick();
                control(reader.toolbar, "源码").performClick();
                TextView original = text(reader.body, markdown);
                assertNotNull(original); assertTrue(original.isTextSelectable()); assertTrue(links(original).isEmpty());
            } finally { reader.dismiss(); }
        }
    }
    @Test public void evidencePreservesFencedAndIndentedCodeInMarkdownContainers() {
        String ref = "[ref: src/example.tsx:7]";
        String literal = "const evidence = '" + ref + "';";
        String[][] examples = {
                {"```intelligent-ui\n" + literal + "\n```", literal},
                {"~~~intelligent-ui\n" + literal + "\n~~~", literal},
                {"````markdown\n```intelligent-ui\n" + literal + "\n```\n````", "```intelligent-ui\n" + literal + "\n```"},
                {"````intelligent-ui\n```\n" + literal + "\n````", "```\n" + literal},
                {"~~~intelligent-ui\n```\n" + literal + "\n~~~", "```\n" + literal},
                {"```intelligent-ui\n```not-a-closing-fence\n" + literal + "\n```", "```not-a-closing-fence\n" + literal},
                {"> ```intelligent-ui\n> " + literal + "\n> ```", literal},
                {"- Example\n\n  ```intelligent-ui\n  " + literal + "\n  ```", literal},
                {"    " + literal, literal},
                {">     " + literal, literal},
        };
        try (var controller = Robolectric.buildActivity(Activity.class).setup()) {
            NativeUi ui = new NativeUi(controller.get(), false, "en");
            for (String[] example : examples) {
                String markdown = "[ref: src/before.go:1]\n\n" + example[0] + "\n\n[ref: src/after.go:9]";
                List<String> opened = new ArrayList<>();
                LinearLayout root = NativeMarkdown.view(ui, NativeWikiModel.evidence(markdown), false, opened::add);
                List<NativeCodeBlock> blocks = views(root, NativeCodeBlock.class);
                assertEquals(example[0], 1, blocks.size());
                NativeCodeBlock block = blocks.get(0);
                assertEquals(example[0], example[1], block.code.getText().toString());
                assertTrue(links(block).isEmpty());
                block.copy.performClick();
                android.content.ClipboardManager clipboard = (android.content.ClipboardManager) ui.context.getSystemService(android.content.Context.CLIPBOARD_SERVICE);
                assertEquals(example[1], clipboard.getPrimaryClip().getItemAt(0).getText().toString());
                List<NativeMarkdownLink> evidence = links(root);
                assertEquals(example[0], 2, evidence.size());
                for (NativeMarkdownLink link : evidence) link.onClick(root);
                assertEquals(List.of("#wiki-source=src%2Fbefore.go%3A1", "#wiki-source=src%2Fafter.go%3A9"), opened);
            }
        }
    }
    @Test public void evidencePreservesInlineCodeAcrossDelimiterLengthsAndLines() {
        String ref = "[ref: src/example.tsx:7]";
        String[][] examples = {
                {"`" + ref + "`", ref},
                {"```" + ref + "```", ref},
                {"`` `" + ref + "` ``", "`" + ref + "`"},
                {"`first\n" + ref + "`", "first " + ref},
                {"> `" + ref + "`", ref},
                {"- `" + ref + "`", ref},
                {"| Code |\n| --- |\n| `" + ref + "` |", ref},
                {"`" + ref + "` and `" + ref + "`", ref + " and " + ref},
        };
        try (var controller = Robolectric.buildActivity(Activity.class).setup()) {
            NativeUi ui = new NativeUi(controller.get(), false, "en");
            for (String[] example : examples) {
                String markdown = "[ref: src/before.go:1]\n\n" + example[0] + "\n\n[ref: src/after.go:9]";
                List<String> opened = new ArrayList<>();
                LinearLayout root = NativeMarkdown.view(ui, NativeWikiModel.evidence(markdown), false, opened::add);
                TextView code = text(root, example[1]);
                assertNotNull(example[0], code); assertTrue(links(code).isEmpty());
                assertTrue(views(root, NativeCodeBlock.class).isEmpty());
                List<NativeMarkdownLink> evidence = links(root);
                assertEquals(example[0], 2, evidence.size());
                for (NativeMarkdownLink link : evidence) link.onClick(root);
                assertEquals(List.of("#wiki-source=src%2Fbefore.go%3A1", "#wiki-source=src%2Fafter.go%3A9"), opened);
            }
        }
    }
    @Test public void evidenceLinksProseBesideInlineCodeAndLeavesInvalidReferencesLiteral() {
        String markdown = "[ref: src/before.go:1] `[ref: src/code.go:2]` [ref: src/after.go:3] [ref: ../outside.go:4]";
        try (var controller = Robolectric.buildActivity(Activity.class).setup()) {
            NativeUi ui = new NativeUi(controller.get(), false, "en");
            List<String> opened = new ArrayList<>();
            LinearLayout root = NativeMarkdown.view(ui, NativeWikiModel.evidence(markdown), false, opened::add);
            TextView paragraph = text(root, "src/before.go:1 [ref: src/code.go:2] src/after.go:3 [ref: ../outside.go:4]");
            assertNotNull(paragraph);
            Spanned value = (Spanned) paragraph.getText();
            int start = value.toString().indexOf("[ref: src/code.go:2]");
            assertEquals(0, value.getSpans(start, start + "[ref: src/code.go:2]".length(), NativeMarkdownLink.class).length);
            List<NativeMarkdownLink> evidence = links(root);
            assertEquals(2, evidence.size());
            for (NativeMarkdownLink link : evidence) link.onClick(root);
            assertEquals(List.of("#wiki-source=src%2Fbefore.go%3A1", "#wiki-source=src%2Fafter.go%3A3"), opened);
        }
    }
    @Test public void evidencePreservesExistingLinkImageAndReferenceDefinitionSemantics() {
        String[][] examples = {
                {"[[ref: src/linked.go:1]](flows/login.md)", "[ref: src/linked.go:1]", "flows/login.md"},
                {"![[ref: src/image.go:2]](images/diagram.svg)", "[ref: src/image.go:2]", "images/diagram.svg"},
                {"[[ref: src/linked.go:3]][guide]\n\n[guide]: flows/login.md \"[ref: src/title.go:4]\"", "[ref: src/linked.go:3]", "flows/login.md"},
                {"[ref: src/shortcut.go:5]\n\n[ref: src/shortcut.go:5]: flows/login.md", "ref: src/shortcut.go:5", "flows/login.md"},
                {"[ref: src/collapsed.go:6][]\n\n[ref: src/collapsed.go:6]: flows/login.md", "ref: src/collapsed.go:6", "flows/login.md"},
                {"![[ref: src/image.go:7]][diagram]\n\n[diagram]: images/diagram.svg", "[ref: src/image.go:7]", "images/diagram.svg"},
        };
        try (var controller = Robolectric.buildActivity(Activity.class).setup()) {
            NativeUi ui = new NativeUi(controller.get(), false, "en");
            for (String[] example : examples) {
                String markdown = "[ref: src/before.go:1]\n\n" + example[0] + "\n\n[ref: src/after.go:9]";
                List<String> opened = new ArrayList<>();
                LinearLayout root = NativeMarkdown.view(ui, NativeWikiModel.evidence(markdown), false, opened::add);
                TextView existing = text(root, example[1]);
                assertNotNull(example[0], existing);
                assertEquals(example[0], 3, root.getChildCount());
                clickLink(existing); assertEquals(List.of(example[2]), opened); opened.clear();
                List<NativeMarkdownLink> all = links(root);
                assertEquals(example[0], 3, all.size());
                for (NativeMarkdownLink link : all) link.onClick(root);
                assertEquals(List.of("#wiki-source=src%2Fbefore.go%3A1", example[2], "#wiki-source=src%2Fafter.go%3A9"), opened);
            }
            for (String definition : new String[] {
                    "[ref: src/definition.go:1]: flows/login.md",
                    "[guide]: flows/login.md\n  \"[ref: src/title.go:2]\"",
            }) {
                LinearLayout root = NativeMarkdown.view(ui, NativeWikiModel.evidence(definition), false, ignored -> fail("Definitions do not render links"));
                assertEquals(definition, 0, root.getChildCount()); assertTrue(links(root).isEmpty());
            }
        }
    }
    @Test public void evidenceKeepsLeadingBlankLinesAndUnterminatedCodeIntact() {
        for (String markdown : new String[] {
                "\n\n```intelligent-ui\n[ref: src/example.tsx:7]\n",
                "\n\n> ~~~intelligent-ui\n> [ref: src/example.tsx:7]\n",
                "\n\n`[ref: src/example.tsx:7]`\n",
                "<!-- [ref: src/comment.go:1] -->",
                "Inline <span title=\"[ref: src/attr.go:2]\">text</span> stays literal.",
        }) assertEquals(markdown, NativeWikiModel.evidence(markdown));
    }
    @Test public void evidencePreservesProtectedSpansWithCrlfLineEndings() {
        String crlf = "[ref: src/before.go:1]\r\n\r\n```intelligent-ui\r\nconst a = '[ref: src/code.go:2]';\r\n```\r\n\r\n`[ref: src/inline.go:3]` [ref: src/after.go:4]";
        String expected = "[src/before.go:1](#wiki-source=src%2Fbefore.go%3A1)\r\n\r\n```intelligent-ui\r\nconst a = '[ref: src/code.go:2]';\r\n```\r\n\r\n`[ref: src/inline.go:3]` [src/after.go:4](#wiki-source=src%2Fafter.go%3A4)";
        assertEquals(expected, NativeWikiModel.evidence(crlf));
    }
    private void clickLink(TextView view) {
        Spanned value = (Spanned) view.getText();
        NativeMarkdownLink[] links = value.getSpans(0, value.length(), NativeMarkdownLink.class);
        assertEquals(1, links.length);
        links[0].onClick(view);
    }
    private void layout(NativeWikiReader reader) {
        reader.shell.measure(View.MeasureSpec.makeMeasureSpec(390, View.MeasureSpec.EXACTLY),
                View.MeasureSpec.makeMeasureSpec(500, View.MeasureSpec.EXACTLY));
        reader.shell.layout(0, 0, 390, 500);
        reader.shell.getViewTreeObserver().dispatchOnPreDraw();
    }
    private void assertEvidenceSource(NativeWikiReader reader, String content, int line) {
        NativeFileSource source = (NativeFileSource) text(reader.body, content);
        assertTrue(visible(source)); layout(reader);
        assertEquals(2, source.getLineCount()); assertEquals(line, source.targetLine);
        assertEquals(source.getPaddingTop() + source.getLayout().getLineTop(line - 1), source.targetTop());
        assertEquals(source.getLayout().getLineBottom(line - 1) - source.getLayout().getLineTop(line - 1), source.targetHeight());
        android.text.Selection.setSelection((android.text.Spannable) source.getText(), 0, content.length());
        assertTrue(source.onTextContextMenuItem(android.R.id.copy));
        android.content.ClipboardManager clipboard = (android.content.ClipboardManager) source.getContext().getSystemService(android.content.Context.CLIPBOARD_SERVICE);
        assertEquals(content, clipboard.getPrimaryClip().getItemAt(0).getText().toString());
    }
    @Test public void pollingPreservesEvidenceAndManualRefreshRereadsTheSameSource() throws Exception {
        try (var controller = Robolectric.buildActivity(Activity.class).setup()) {
            JSONObject latest = bundle("latest", "# Initial Wiki\n\n[ref: src/main.go:2]");
            JSONObject updated = bundle("latest", "# Changed Wiki").put("updating", true);
            JSONObject[] current = {latest};
            AtomicInteger bundleReads = new AtomicInteger();
            List<NativeFileBrowser.Completion> source = new ArrayList<>();
            NativeWikiReader reader = new NativeWikiReader(new NativeUi(controller.get(), false, "en"),
                    "project-123", "account-123", "Example", "Server", (path, done) -> {
                        if (path.contains("/source?")) {
                            assertEquals("src/main.go", android.net.Uri.parse(path).getQueryParameter("path"));
                            source.add(done);
                        } else { bundleReads.incrementAndGet(); done.done(current[0], null); }
                    }, link -> fail("Unexpected external link"));
            try {
                var looper = Shadows.shadowOf(Looper.getMainLooper());
                reader.show(); looper.idle();
                control(reader.shell, "Contents").performClick();
                reader.inspector.sheet.findViewWithTag("wiki:Source evidence").performClick();
                control(reader.inspector.sheet, "src/main.go:2").performClick();
                assertFalse(control(reader.shell, "Contents").isSelected());
                assertEquals(1, source.size());
                int beforePoll = bundleReads.get();
                current[0] = updated;
                looper.idleFor(Duration.ofSeconds(31));
                assertTrue(bundleReads.get() > beforePoll);
                assertNotNull(text(reader.body, "Loading…"));
                assertNull(text(reader.body, "Changed Wiki"));
                assertTrue(visible(text(reader.shell, "Wiki is updating. Showing the last published version.")));
                assertEquals(1, source.size());
                String before = "before\nbefore target";
                source.get(0).done(new JSONObject().put("kind", "text").put("content", before), null);
                assertEvidenceSource(reader, before, 2);
                control(reader.shell, "Refresh").performClick();
                assertEquals(2, source.size());
                assertTrue(visible(text(reader.body, "src/main.go:2")));
                String after = "after\nafter target";
                source.get(1).done(new JSONObject().put("kind", "text").put("content", after), null);
                assertEvidenceSource(reader, after, 2);
                control(reader.shell, "Back").performClick();
                assertTrue(control(reader.toolbar, "Read").isSelected());
                assertTrue(visible(text(reader.body, "Changed Wiki")));
            } finally { reader.dismiss(); }
        }
    }
    @Test public void comparisonSurvivesPollingAndRefreshButClearsOnBundleFailure() throws Exception {
        try (var controller = Robolectric.buildActivity(Activity.class).setup()) {
            JSONObject old = bundle("old", "# Old"), saved = bundle("latest", "# Saved");
            JSONObject[] current = {saved};
            AtomicInteger bundleReads = new AtomicInteger();
            List<String> versions = new ArrayList<>();
            List<NativeFileBrowser.Completion> responses = new ArrayList<>();
            NativeUi ui = new NativeUi(controller.get(), false, "en");
            NativeWikiReader reader = new NativeWikiReader(ui,
                    "project-123", "account-123", "Example", "Server", (path, done) -> {
                        String revision = android.net.Uri.parse(path).getQueryParameter("revision");
                        if (revision.isEmpty()) {
                            bundleReads.incrementAndGet();
                            done.done(current[0], current[0] == null ? new IOException("Access removed") : null);
                        } else { versions.add(revision); responses.add(done); }
                    }, link -> fail("Unexpected external link"));
            NativeUi readerUi = org.robolectric.util.ReflectionHelpers.getField(reader, "ui");
            try {
                var looper = Shadows.shadowOf(Looper.getMainLooper());
                reader.show(); reader.getWindow().setLayout(390, 500); looper.idle();
                control(reader.toolbar, "History").performClick();
                looper.idle();
                View compare = text(reader.body, "Compare");
                layout(reader);
                reader.scroll.scrollTo(0, reader.body.getHeight());
                assertTrue("Compare should be narrower than the version selectors", compare.getWidth() > 0 && compare.getWidth() < reader.body.getWidth() / 2);
                View from = control(reader.body, "From"), to = control(reader.body, "To");
                from.performClick(); looper.idle();
                assertNotNull(readerUi.activePopover); assertTrue(readerUi.activePopover.isShowing()); assertNull(ui.activePopover);
                NativePopover fromMenu = readerUi.activePopover;
                View latestOption = control(fromMenu.content, "latest");
                assertTrue(control(fromMenu.content, "old").isSelected());
                latestOption.performClick();
                assertNull(readerUi.activePopover); assertFalse(fromMenu.isShowing());
                assertFalse("Identical revisions cannot be compared", compare.isEnabled());
                assertTrue(versions.isEmpty());
                to.performClick(); looper.idle();
                assertNotNull(readerUi.activePopover); assertTrue(readerUi.activePopover.isShowing());
                NativePopover toMenu = readerUi.activePopover;
                assertTrue(control(toMenu.content, "latest").isSelected());
                control(toMenu.content, "old").performClick();
                assertNull(readerUi.activePopover); assertFalse(toMenu.isShowing());
                assertTrue(compare.isEnabled());
                compare.performClick();
                responses.get(0).done(saved, null); responses.get(1).done(old, null);
                View diff = text(reader.body, "1 changed documents");
                assertNotNull(diff);
                assertFalse(control(reader.toolbar, "History").isSelected());
                int beforePoll = bundleReads.get();
                current[0] = bundle("latest", "# Changed Wiki");
                looper.idleFor(Duration.ofSeconds(31));
                assertTrue(bundleReads.get() > beforePoll);
                assertSame(diff, text(reader.body, "1 changed documents"));
                assertEquals(List.of("latest", "old"), versions);
                control(reader.shell, "Refresh").performClick();
                responses.get(2).done(saved, null);
                assertEquals(List.of("latest", "old", "latest", "old"), versions);
                assertTrue(visible(text(reader.body, "latest → old")));
                current[0] = null;
                looper.idleFor(Duration.ofSeconds(31));
                assertTrue(visible(text(reader.body, "Access removed")));
                responses.get(3).done(old, null);
                assertNull(text(reader.body, "1 changed documents"));
                assertTrue(visible(text(reader.body, "Wiki unavailable")));
                current[0] = saved;
                looper.idleFor(Duration.ofSeconds(31));
                responses.get(4).done(saved, null); responses.get(5).done(old, null);
                assertTrue(visible(text(reader.body, "1 changed documents")));
                control(reader.shell, "Back").performClick();
                assertTrue(control(reader.toolbar, "Read").isSelected());
                assertTrue(visible(text(reader.body, "Saved")));
                control(reader.toolbar, "History").performClick(); looper.idle(); layout(reader);
                reader.scroll.scrollTo(0, reader.body.getHeight());
                control(reader.body, "From").performClick(); looper.idle();
                NativePopover openMenu = readerUi.activePopover;
                assertNotNull(openMenu); assertTrue(openMenu.isShowing());
                reader.dismiss();
                assertNull(readerUi.activePopover); assertFalse(openMenu.isShowing()); assertNull(ui.activePopover);
            } finally { reader.dismiss(); }
        }
    }
    @Test public void relativeHeadingLinksKeepUniqueAnchorsWhenHeadingsContainSuffixes() throws Exception {
        try (var controller = Robolectric.buildActivity(Activity.class).setup()) {
            NativeUi ui = new NativeUi(controller.get(), false, "en");
            String spacer = "Paragraph before heading.\n\n".repeat(15);
            JSONObject value = bundle("latest", "[Second](#note-1)\n\n[Third](#note-1-1)\n\n"
                    + spacer + "## Note\n\n" + spacer + "## Note\n\n" + spacer + "## Note-1\n\n" + spacer.repeat(2));
            NativeWikiReader reader = new NativeWikiReader(ui, "project-123", "account-123", "Example", "Server",
                    (path, done) -> done.done(value, null), link -> fail("Unexpected external link"));
            try {
                reader.show(); Shadows.shadowOf(Looper.getMainLooper()).idle(); layout(reader);
                clickLink(text(reader.body, "Second")); layout(reader);
                int second = reader.scroll.getScrollY();
                assertTrue(second > 0);
                clickLink(text(reader.body, "Third")); layout(reader);
                TextView target = text(reader.body, "Note-1");
                int top = 0;
                for (View view = target; view != reader.scroll; view = (View) view.getParent()) top += view.getTop();
                assertEquals(top - ui.dp(20), reader.scroll.getScrollY());
                assertTrue(reader.scroll.getScrollY() > second);
            } finally { reader.dismiss(); }
        }
    }
    @Test public void wikiResponseTooLargeUsesTheReadersLocale() {
        try (var controller = Robolectric.buildActivity(Activity.class).setup()) {
            NativeWikiReader reader = new NativeWikiReader(new NativeUi(controller.get(), false, "zh-CN"),
                    "project-123", "account-123", "Example", "Server",
                    (path, done) -> done.done(null, new IOException("Wiki response is too large")), link -> fail("Unexpected external link"));
            try {
                reader.show();
                assertTrue(visible(text(reader.body, "Wiki 响应超过大小限制")));
                assertNull(text(reader.body, "Wiki response is too large"));
            } finally { reader.dismiss(); }
        }
    }
    @Test public void staleResponsesCannotRepopulateDismissedReader() throws Exception {
        try(var controller=Robolectric.buildActivity(Activity.class).setup()) {
            NativeFileBrowser.Completion[] response=new NativeFileBrowser.Completion[1];
            NativeWikiReader reader=new NativeWikiReader(new NativeUi(controller.get(),true),"project-123","account-123","Example","Server",(path,done)->response[0]=done,link->{});
            reader.show();reader.dismiss();response[0].done(bundle("latest","# Private"),null);assertEquals(0,reader.body.getChildCount());
        }
    }
    @Test public void revisionContextHistoryShowsOriginalRoundsAsPlainTextAndKeepsOlderVersions() throws Exception {
        try(var controller=Robolectric.buildActivity(Activity.class).setup()) {
            JSONObject value=bundle("latest","# Overview\nExisting content").put("history_incomplete",true);
            String first="/wiki revise 调整权限说明\n保留源码依据",second="选第二种。\n[原话](#wiki-source=src/private.go:1) <img src=x>";
            String context="助手：1. 合并角色；2. 保留角色，仅调整术语。";
            value.getJSONArray("revisions").getJSONObject(0).put("kind","revise").put("revision_context",new JSONObject().put("id","revision-task-1").put("previous_revision_id","old").put("requests",new JSONArray()
                .put(new JSONObject().put("text",first).put("status","superseded").put("resolution","已被后续要求替代").put("files",new JSONArray().put("index.md")))
                .put(new JSONObject().put("text",second).put("context",context).put("status","partial").put("resolution","仅调整术语，未实现的入口保留未知说明。").put("files",new JSONArray()))));
            NativeWikiReader reader=new NativeWikiReader(new NativeUi(controller.get(),false,"zh-CN"),"project-123","account-123","Example","Server",(path,done)->done.done(value,null),link->fail("Historical requirements cannot open links"));
            reader.show();Shadows.shadowOf(android.os.Looper.getMainLooper()).idle();
            control(reader.toolbar,"历史").performClick();
            assertNotNull(text(reader.body,"已修订"));assertNull(text(reader.body,first));
            assertTrue(visible(text(reader.body,"Wiki 历史不完整，部分已保存的版本不可用。")));
            View toggle=reader.body.findViewWithTag("wiki:Revision requests and results");assertNotNull(toggle);assertFalse(toggle.isSelected());
            toggle.performClick();
            assertEquals(first,text(reader.body,first).getText().toString());assertEquals(second,text(reader.body,second).getText().toString());
            assertNotNull(text(reader.body,"要求 2 · 部分采纳"));assertNotNull(text(reader.body,context));
            assertNotNull(text(reader.body,"上次修订版本 · old"));
            assertEquals(0,text(reader.body,second).getUrls().length);
            assertNotNull(text(reader.body,"2026-11-28T00:00:00Z"));
            toggle.performClick();assertFalse(toggle.isSelected());reader.dismiss();
        }
    }
    @Test public void readOnlyMembersCanOpenWikiWithoutCreatingChats() throws Exception {
        Activity activity=Robolectric.buildActivity(Activity.class).setup().get();AtomicInteger opened=new AtomicInteger();NativeProjectRow row=new NativeProjectRow(new NativeUi(activity,false),()->{},()->fail("New chat"),opened::incrementAndGet);
        row.bind(new JSONObject().put("id","project-123").put("name","Example").put("can_create",false),false,false);
        assertFalse(row.create.isEnabled());assertTrue(row.wiki.isEnabled());assertEquals("Open Wiki for Example",row.wiki.getContentDescription());row.wiki.performClick();assertEquals(1,opened.get());
    }
    @Test public void moduleIndexConfinesLinksAndBuildsReadableDiffs() {
        assertNull(NativeWikiModel.reference("../secret:2"));assertNull(NativeWikiModel.reference("/etc/passwd:2"));assertEquals("src/main.go",NativeWikiModel.reference("src/main.go:2-4").path);
        assertEquals("flows/login.md",NativeWikiModel.resolve("domains/access.md","../flows/login.md#state"));assertEquals("",NativeWikiModel.resolve("index.md","../outside.md"));
        assertTrue(NativeWikiModel.patch("a\nold\nz","a\nnew\nz").contains("-old\n+new\n"));assertEquals("",NativeWikiModel.patch("same","same"));
    }
    @Test public void nativeReaderHasScrollablePhoneLayoutInBothThemes() throws Exception {
        for (boolean dark : new boolean[]{false,true}) try(var controller=Robolectric.buildActivity(Activity.class).setup()) {
            NativeUi ui=new NativeUi(controller.get(),dark,"zh-CN");
            JSONObject value=bundle("latest","# 项目业务全景\n\nSpool 为个人与团队提供统一的 AI 编程工作区。\n\n## 阅读入口与边界\n\n浏览项目的业务域、功能和端到端流程。\n\n- 业务架构与流程\n- 源码依据和授权边界\n\n## 三端一致性\n\nDesktop 使用独立窗口，Web 使用独立页面，Android 使用原生阅读页。\n\n[ref: src/main.go:2]").put("project_name", "Spool");
            NativeWikiReader reader=new NativeWikiReader(ui,"project-123","account-123","Spool","Development",(path,done)->done.done(value,null),link->{});
            reader.show();Shadows.shadowOf(android.os.Looper.getMainLooper()).idle();
            reader.shell.measure(View.MeasureSpec.makeMeasureSpec(390,View.MeasureSpec.EXACTLY),View.MeasureSpec.makeMeasureSpec(900,View.MeasureSpec.EXACTLY));reader.shell.layout(0,0,390,900);
            View menu = control(reader.header,"文档"), logo = reader.header.getChildAt(1);
            assertTrue("Navigation precedes the Wiki logo", menu.getRight() <= logo.getLeft());
            TextView project = text(reader.header, "Spool");
            assertTrue(visible(project)); assertTrue(logo.getRight() <= ((View) project.getParent()).getLeft());
            assertFalse(visible(text(reader.header, "Wiki")));
            for (String label : new String[]{"阅读","源码","历史","询问 Wiki","刷新","目录"}) {
                View action = control(reader.header,label);
                assertTrue("Header controls fit the phone", action.getWidth() > 0 && action.getRight() <= ((View)action.getParent()).getWidth());
            }
            assertTrue(reader.scroll.getHeight()>500);assertNotNull(text(reader.body,"项目业务全景"));
            reader.header.measure(View.MeasureSpec.makeMeasureSpec(320,View.MeasureSpec.EXACTLY),View.MeasureSpec.makeMeasureSpec(56,View.MeasureSpec.EXACTLY));reader.header.layout(0,0,320,56);
            assertTrue(control(reader.header,"目录").getRight()<=320);
            reader.shell.measure(View.MeasureSpec.makeMeasureSpec(390,View.MeasureSpec.EXACTLY),View.MeasureSpec.makeMeasureSpec(900,View.MeasureSpec.EXACTLY));reader.shell.layout(0,0,390,900);
            android.graphics.Bitmap image=android.graphics.Bitmap.createBitmap(390,900,android.graphics.Bitmap.Config.ARGB_8888);reader.shell.draw(new android.graphics.Canvas(image));
            java.nio.file.Path output=java.nio.file.Path.of(System.getProperty("spool.ui.artifacts"));java.nio.file.Files.createDirectories(output);
            try(java.io.OutputStream stream=java.nio.file.Files.newOutputStream(output.resolve("wiki-reader-"+(dark?"dark":"light")+".png"))){assertTrue(image.compress(android.graphics.Bitmap.CompressFormat.PNG,100,stream));}
            control(reader.shell,"文档").performClick();
            reader.navigation.show(false);
            View overview=reader.navigation.sheet.findViewWithTag("wiki:Overview");assertEquals("概览 · 1",overview.getContentDescription());assertTrue(overview.isSelected());
            overview.performClick();assertFalse(overview.isSelected());assertNotNull(text(reader.navigation.sheet,"业务流程"));assertTrue(visible(text(reader.navigation.sheet,"Login")));
            reader.navigation.measure(View.MeasureSpec.makeMeasureSpec(390,View.MeasureSpec.EXACTLY),View.MeasureSpec.makeMeasureSpec(900,View.MeasureSpec.EXACTLY));reader.navigation.layout(0,0,390,900);
            image.eraseColor(android.graphics.Color.TRANSPARENT);reader.navigation.draw(new android.graphics.Canvas(image));
            try(java.io.OutputStream stream=java.nio.file.Files.newOutputStream(output.resolve("wiki-navigation-"+(dark?"dark":"light")+".png"))){assertTrue(image.compress(android.graphics.Bitmap.CompressFormat.PNG,100,stream));}image.recycle();reader.dismiss();
        }
    }

}
