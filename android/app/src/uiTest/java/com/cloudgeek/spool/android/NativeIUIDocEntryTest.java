package com.cloudgeek.spool.android;

import static org.junit.Assert.*;

import android.app.Activity;
import android.view.View;
import android.view.ViewGroup;
import android.widget.TextView;
import java.lang.reflect.Field;
import java.util.ArrayList;
import java.util.List;
import org.json.JSONArray;
import org.json.JSONObject;
import org.junit.Test;
import org.junit.runner.RunWith;
import org.robolectric.Robolectric;
import org.robolectric.RobolectricTestRunner;
import org.robolectric.annotation.Config;
import org.robolectric.annotation.LooperMode;

/** 仅使用合成文档和对话，验证正式入口的来源、稳定身份与生命周期。 */
@RunWith(RobolectricTestRunner.class)
@Config(sdk = 35)
@org.robolectric.annotation.GraphicsMode(org.robolectric.annotation.GraphicsMode.Mode.NATIVE)
@LooperMode(LooperMode.Mode.PAUSED)
public class NativeIUIDocEntryTest {
    private static final String SOURCE = "export default function App() { return <Text>fixture</Text>; }";
    private static final String DOCUMENT = "# Fixture\n\n```intelligent-ui\n" + SOURCE + "\n```";

    private static JSONObject json(Object... pairs) {
        JSONObject value = new JSONObject();
        try { for (int i = 0; i + 1 < pairs.length; i += 2) value.put(String.valueOf(pairs[i]), pairs[i + 1]); }
        catch (org.json.JSONException failure) { throw new IllegalArgumentException(failure); }
        return value;
    }
    private static <T extends View> List<T> views(View root, Class<T> type) {
        List<T> result = new ArrayList<>();
        if (type.isInstance(root)) result.add(type.cast(root));
        if (root instanceof ViewGroup) for (int i = 0; i < ((ViewGroup) root).getChildCount(); i++) result.addAll(views(((ViewGroup) root).getChildAt(i), type));
        return result;
    }
    private static TextView text(View root, String value) {
        for (TextView view : views(root, TextView.class)) if (view.getText().toString().equals(value)) return view;
        throw new AssertionError("Missing text: " + value);
    }
    private static View action(View root, String value) {
        for (View view : views(root, View.class)) if (view.getContentDescription() != null && value.contentEquals(view.getContentDescription())) return view;
        throw new AssertionError("Missing action: " + value);
    }
    private static Object field(Object target, String name) throws Exception {
        Field field = target.getClass().getDeclaredField(name); field.setAccessible(true); return field.get(target);
    }
    private static NativeIUIContext context(NativeCodeBlock block) throws Exception { return (NativeIUIContext) field(block, "intelligentUI"); }
    private static NativeCodeBlock block(View root) { return views(root, NativeCodeBlock.class).get(0); }
    private static JSONObject bundle(String revision, String source) {
        return json("project_id", "fixture-project", "account_id", "fixture-account", "project_name", "Fixture", "status", "published",
                "revision", revision.isEmpty() ? null : json("revision_id", revision),
                "documents", new JSONArray().put(json("path", "index.md", "title", "Fixture", "content", source)), "revisions", new JSONArray());
    }
    private static NativeWikiReader reader(NativeUi ui, JSONObject[] response, Exception[] failure) {
        NativeWikiReader reader = new NativeWikiReader(ui, "fixture-project", "fixture-account", "Fixture", "Display name",
                (url, done) -> done.done(failure[0] == null ? response[0] : null, failure[0]), link -> {});
        reader.identity("[server-id,fixture-account,auth-1]"); reader.show(); return reader;
    }

    @Test public void wikiReadUsesActualRevisionAndSameRevisionRefreshKeepsTheBlock() throws Exception {
        try (var activity = Robolectric.buildActivity(Activity.class).setup()) {
            NativeUi ui = new NativeUi(activity.get(), false, "en");
            JSONObject[] response = {bundle("revision-1", DOCUMENT)}; Exception[] failure = {null};
            NativeWikiReader reader = reader(ui, response, failure);
            try {
                NativeCodeBlock first = block(reader.body); NativeIUIContext initial = context(first);
                assertNotNull(initial); assertEquals("doc", initial.sourceKind);
                assertEquals(ui.t("Interactive component · Document"), first.language.getText().toString());
                action(reader.header, "Refresh").performClick(); assertSame(first, block(reader.body)); assertTrue(initial.sameScope(context(first)));
                first.sourceToggle.performClick(); assertEquals(View.VISIBLE, first.scroll.getVisibility());
                action(reader.header, "Refresh").performClick(); assertSame(first, block(reader.body)); assertEquals(View.VISIBLE, first.scroll.getVisibility());
                response[0] = bundle("revision-2", DOCUMENT); action(reader.header, "Refresh").performClick();
                assertFalse(initial.valid()); assertFalse(initial.sameScope(context(block(reader.body))));
                NativeIUIContext saved = context(block(reader.body));
                action(reader.toolbar, "Source").performClick(); assertTrue(saved.valid()); assertTrue(views(reader.body, NativeCodeBlock.class).isEmpty());
                assertTrue(text(reader.body, DOCUMENT).isTextSelectable()); action(reader.toolbar, "Read").performClick();
                assertTrue(saved.sameScope(context(block(reader.body))));
                ((View) reader.shell.getParent()).dispatchWindowVisibilityChanged(View.GONE); assertFalse(saved.valid()); assertNull(context(block(reader.body)));
                ((View) reader.shell.getParent()).dispatchWindowVisibilityChanged(View.VISIBLE); assertNotNull(context(block(reader.body)));
            } finally { reader.dismiss(); }
        }
    }
    @Test public void unversionedWikiAndRevokedIdentityDiscardTheOldScope() throws Exception {
        try (var activity = Robolectric.buildActivity(Activity.class).setup()) {
            JSONObject[] response = {bundle("", DOCUMENT)}; Exception[] failure = {null};
            NativeWikiReader reader = reader(new NativeUi(activity.get(), false, "en"), response, failure);
            try {
                NativeIUIContext before = context(block(reader.body));
                response[0] = bundle("", DOCUMENT + "\n\nChanged body"); action(reader.header, "Refresh").performClick(); assertFalse(before.valid());
                NativeIUIContext changed = context(block(reader.body)); failure[0] = new MainActivity.ApiFailure(403, "Fixture denied");
                action(reader.header, "Refresh").performClick(); assertFalse(changed.valid()); assertTrue(views(reader.body, NativeCodeBlock.class).isEmpty());
                failure[0] = null; action(reader.header, "Refresh").performClick(); NativeIUIContext recovered = context(block(reader.body));
                reader.identity("[other-server,fixture-account,auth-2]"); assertFalse(recovered.valid()); assertTrue(views(reader.body, NativeCodeBlock.class).isEmpty());
                action(reader.header, "Refresh").performClick(); NativeIUIContext current = context(block(reader.body)); reader.dismiss(); assertFalse(current.valid());
            } finally { reader.dismiss(); }
        }
    }
    private static JSONObject agents() {
        return json("can_ask", true, "agents", new JSONArray().put(json("backend", "codex", "enabled", true, "installed", true)));
    }
    private static JSONObject part(String text, String origin, String phase) {
        return json("role", "assistant", "kind", "text", "id", "model-answer", "text", text, "text_origin", origin, "phase", phase);
    }
    private static JSONObject chat(String status, JSONArray parts, int update) {
        return json("id", "fixture-chat", "project_id", "fixture-project", "backend", "codex", "status", status, "updated_at", update,
                "transcript", json("parts", parts), "turns", new JSONArray().put(json("id", "fixture-turn", "render_key", "stable-turn", "status", status, "part_start", 0, "part_end", parts.length())));
    }
    private static NativeWikiQuestions questions(NativeUi ui, JSONObject[] response, Exception[] failure) {
        NativeWikiQuestions window = new NativeWikiQuestions(ui, "/api/project-plugins/fixture-project/wiki?account=fixture-account", (url, done) -> {
            if (url.contains("/agents?")) done.done(agents(), null);
            else if (url.contains("/permissions?")) done.done(json("current", "ask", "modes", new JSONArray().put(json("id", "ask", "available", true))), null);
            else done.done(failure[0] == null ? response[0] : null, failure[0]);
        }, (url, body, done) -> done.done(response[0], null), link -> {});
        window.identity("server/account/auth-1"); window.bind("index.md", "Fixture", "revision-1");
        window.editor.setText("Synthetic question"); window.send.performClick(); return window;
    }
    @Test public void wikiAnswerMergesSplitFencesAndKeepsScopeAndViewThroughCompletion() throws Exception {
        try (var activity = Robolectric.buildActivity(Activity.class).setup()) {
            JSONArray parts = new JSONArray().put(json("role", "user", "kind", "text", "text", "Synthetic question"))
                    .put(part("```intelligent-ui\n", "model", "")).put(part(SOURCE, "model", ""));
            JSONObject[] response = {chat("running", parts, 1)}; Exception[] failure = {null};
            NativeWikiQuestions window = questions(new NativeUi(activity.get(), false, "en"), response, failure);
            try {
                NativeCodeBlock first = block(window.log); NativeIUIContext initial = context(first); assertNotNull(initial); assertTrue(initial.streaming); assertEquals(SOURCE, first.code.getText().toString());
                parts.put(part("\n```\n", "model", "final_answer")); response[0] = chat("running", parts, 2); window.reveal();
                assertEquals(1, views(window.log, NativeCodeBlock.class).size()); assertSame(first, block(window.log)); assertTrue(initial.sameScope(context(first)));
                response[0] = chat("completed", parts, 3); window.reveal();
                assertSame(first, block(window.log)); assertTrue(initial.sameScope(context(first))); assertFalse(context(first).streaming); assertTrue(context(first).allowEOFClose);
                window.hide(); assertFalse(initial.valid()); assertNull(context(first)); window.reveal();
                assertNotNull(context(first)); assertFalse(initial.sameScope(context(first)));
                NativeIUIContext visible = context(first); window.unbindContext(); assertFalse(visible.valid()); assertNull(context(first));
                window.bind("index.md", "Fixture", "revision-2"); NativeIUIContext rebound = context(first); assertNotNull(rebound);
                window.bind("index.md", "Fixture", "revision-3"); assertFalse(rebound.valid());
            } finally { window.close(); }
        }
    }
    @Test public void wikiAnswerOriginAndTerminalStateMatrixStaysReadOnly() throws Exception {
        try (var activity = Robolectric.buildActivity(Activity.class).setup()) {
            for (String origin : new String[]{"local_command", "tool", "delegated", "unknown", "mixed", ""}) {
                JSONArray parts = new JSONArray().put(part(DOCUMENT, origin, "final_answer"));
                JSONObject[] response = {chat("completed", parts, 1)};
                NativeWikiQuestions window = questions(new NativeUi(activity.get(), false, "en"), response, new Exception[]{null});
                try { assertNull(origin, context(block(window.log))); assertEquals(View.GONE, block(window.log).sourceToggle.getVisibility()); }
                finally { window.close(); }
            }
            for (String status : new String[]{"stopped", "failed", "completed"}) {
                JSONObject answer = part(DOCUMENT, "model", "final_answer"); if (status.equals("completed")) answer.put("cut", true);
                NativeWikiQuestions window = questions(new NativeUi(activity.get(), false, "en"), new JSONObject[]{chat(status, new JSONArray().put(answer), 1)}, new Exception[]{null});
                try { assertNull(status, context(block(window.log))); } finally { window.close(); }
            }
            JSONArray mixed = new JSONArray().put(part("```intelligent-ui\n", "model", "final_answer"))
                    .put(part(SOURCE + "\n```", "unknown", ""));
            NativeWikiQuestions window = questions(new NativeUi(activity.get(), false, "en"), new JSONObject[]{chat("completed", mixed, 1)}, new Exception[]{null});
            try { assertEquals(1, views(window.log, NativeCodeBlock.class).size()); assertNull(context(block(window.log))); } finally { window.close(); }
            JSONArray commentary = new JSONArray().put(part(DOCUMENT, "model", "commentary"))
                    .put(part(DOCUMENT, "model", "final_answer"));
            window = questions(new NativeUi(activity.get(), false, "en"), new JSONObject[]{chat("completed", commentary, 1)}, new Exception[]{null});
            try {
                List<NativeCodeBlock> blocks = views(window.log, NativeCodeBlock.class); assertEquals(2, blocks.size());
                assertNull(context(blocks.get(0))); assertNotNull(context(blocks.get(1)));
            } finally { window.close(); }
        }
    }
    @Test public void wikiContinuationPermissionAndAccountVersionInvalidatePreviousAnswer() throws Exception {
        try (var activity = Robolectric.buildActivity(Activity.class).setup()) {
            JSONArray parts = new JSONArray().put(part(DOCUMENT, "model", "final_answer"));
            JSONObject[] response = {chat("running", parts, 1)}; Exception[] failure = {null};
            NativeWikiQuestions window = questions(new NativeUi(activity.get(), false, "en"), response, failure);
            try {
                NativeCodeBlock first = block(window.log); NativeIUIContext initial = context(first);
                parts.put(json("role", "system", "kind", "continuation")).put(part(DOCUMENT, "model", "final_answer"));
                response[0] = chat("running", parts, 2); window.reveal();
                assertNull(context(block(window.log))); NativeCodeBlock latest = views(window.log, NativeCodeBlock.class).get(1);
                assertFalse(initial.sameScope(context(latest))); NativeIUIContext current = context(latest);
                failure[0] = new MainActivity.ApiFailure(403, "Fixture denied"); window.reveal(); assertFalse(current.valid()); assertNull(context(latest));
                failure[0] = null; window.reveal(); NativeIUIContext recovered = context(latest); assertNotNull(recovered);
                response[0] = chat("running", parts, 3).put("account_version", "v2"); window.reveal(); assertFalse(recovered.valid());
                NativeIUIContext versioned = context(latest); window.identity("server/account/auth-2"); assertFalse(versioned.valid()); assertNull(context(latest));
                window.reveal(); assertNotNull(context(latest)); window.close(); assertTrue(views(window.log, NativeCodeBlock.class).isEmpty());
            } finally { window.close(); }
        }
    }
    @Test public void wikiWindowBackgroundAndNewConversationRevokeItsDedicatedContexts() throws Exception {
        try (var activity = Robolectric.buildActivity(Activity.class).setup()) {
            JSONObject[] response = {chat("completed", new JSONArray().put(part(DOCUMENT, "model", "final_answer")), 1)};
            NativeWikiQuestions window = questions(new NativeUi(activity.get(), false, "en"), response, new Exception[]{null});
            try {
                NativeCodeBlock first = block(window.log); NativeIUIContext original = context(first);
                window.onWindowVisibilityChanged(View.GONE); assertFalse(original.valid()); assertNull(context(first));
                window.onWindowVisibilityChanged(View.VISIBLE); NativeIUIContext restored = context(first); assertNotNull(restored); assertFalse(original.sameScope(restored));
                action(window.toolbar, "New conversation").performClick(); assertFalse(restored.valid()); assertTrue(views(window.log, NativeCodeBlock.class).isEmpty());
            } finally { window.close(); }
        }
    }
    private static JSONObject file(String body) { return json("path", "docs/fixture.md", "name", "fixture.md", "kind", "text", "content", body, "size", body.length()); }
    private static void layout(View view) {
        view.measure(View.MeasureSpec.makeMeasureSpec(360, View.MeasureSpec.EXACTLY), View.MeasureSpec.makeMeasureSpec(800, View.MeasureSpec.EXACTLY));
        view.layout(0, 0, 360, 800);
    }
    @Test public void sameFileSelectionAndRefreshKeepMarkdownAndSourceViewsAndReadingState() throws Exception {
        org.robolectric.RuntimeEnvironment.setQualifiers("w360dp-h800dp-mdpi");
        try (var activity = Robolectric.buildActivity(Activity.class).setup()) {
            NativeUi ui = new NativeUi(activity.get(), false, "en");
            List<NativeFileBrowser.Completion> requests = new ArrayList<>();
            NativeFileBrowser browser = new NativeFileBrowser(ui, "Fixture", new NativeFileModel("fixture-project"), null,
                    (url, done) -> { if (url.contains("/files?")) done.done(json("entries", new JSONArray()), null); else requests.add(done); },
                    value -> {}, link -> {}, () -> {}, value -> {});
            activity.get().setContentView(browser); activity.visible();
            String body = "# Fixture\n\n" + "Reading paragraph.\n\n".repeat(80);
            NativeFileTarget selected = new NativeFileTarget("docs/fixture.md", 0, 0);
            try {
                browser.select(selected); requests.remove(0).done(file(body), null);
                NativeFilePreview preview = browser.preview; preview.mode.getChildAt(1).performClick();
                layout(browser); org.robolectric.Shadows.shadowOf(android.os.Looper.getMainLooper()).idle(); layout(browser);
                View markdown = preview.scroll.getChildAt(0); preview.scroll.scrollTo(0, 160); assertEquals(160, preview.scroll.getScrollY());
                Runnable unchangedMarkdown = () -> {
                    assertSame(markdown, preview.scroll.getChildAt(0)); assertEquals(160, preview.scroll.getScrollY());
                    assertTrue(preview.mode.getChildAt(1).isSelected());
                };
                browser.select(selected); unchangedMarkdown.run();
                requests.remove(0).done(file(body).put("size", 9999), null); unchangedMarkdown.run();
                assertEquals(NativeFileModel.size(9999), preview.size.getText().toString());
                preview.refresh.performClick(); unchangedMarkdown.run();
                requests.remove(0).done(file(body), null); unchangedMarkdown.run();
                preview.mode.getChildAt(1).performClick(); unchangedMarkdown.run();

                preview.mode.getChildAt(0).performClick();
                layout(browser); org.robolectric.Shadows.shadowOf(android.os.Looper.getMainLooper()).idle(); layout(browser);
                View sourceRoot = preview.scroll.getChildAt(0); NativeFileSource source = views(sourceRoot, NativeFileSource.class).get(0);
                assertTrue(source.requestFocus()); android.text.Selection.setSelection((android.text.Spannable) source.getText(), 3, 9); preview.scroll.scrollTo(0, 160);
                Runnable unchangedSource = () -> {
                    assertSame(sourceRoot, preview.scroll.getChildAt(0)); assertSame(source, views(preview.scroll, NativeFileSource.class).get(0));
                    assertTrue(source.isFocused()); assertEquals(3, source.getSelectionStart()); assertEquals(9, source.getSelectionEnd());
                    assertEquals(160, preview.scroll.getScrollY()); assertTrue(preview.mode.getChildAt(0).isSelected());
                };
                browser.select(selected); unchangedSource.run(); requests.remove(0).done(file(body), null); unchangedSource.run();
                preview.refresh.performClick(); unchangedSource.run(); requests.remove(0).done(file(body), null); unchangedSource.run();
                browser.select(new NativeFileTarget(selected.path, 40, 0)); unchangedSource.run();
                requests.remove(0).done(file(body), null); assertNotSame(sourceRoot, preview.scroll.getChildAt(0));
                layout(browser); org.robolectric.Shadows.shadowOf(android.os.Looper.getMainLooper()).idle(); layout(browser);
                NativeFileSource line40 = views(preview.scroll, NativeFileSource.class).get(0);
                assertEquals(selected.path + ":40", preview.name.getContentDescription().toString());
                assertEquals(Math.max(0, line40.targetTop() - (preview.scroll.getHeight() - ui.dp(20)) / 2), preview.scroll.getScrollY());
            } finally { browser.deactivate(); }
        }
    }
    @Test public void filePreviewGatesSourceAndTruncationAndResetsContentIdentityWithoutChangingMode() throws Exception {
        try (var activity = Robolectric.buildActivity(Activity.class).setup()) {
            NativeUi ui = new NativeUi(activity.get(), false, "en");
            NativeFilePreview preview = new NativeFilePreview(ui, "fixture-project", "fixture-chat", null, target -> {}, link -> {}, value -> {}, () -> {});
            try {
                preview.identity("server/account/auth-1"); preview.bind(file(DOCUMENT), new NativeFileTarget("docs/fixture.md", 0, 0), "", "image-1");
                assertEquals(1, views(preview.scroll, NativeFileSource.class).size()); assertTrue(views(preview.scroll, NativeCodeBlock.class).isEmpty());
                preview.mode.getChildAt(1).performClick(); NativeCodeBlock first = block(preview.scroll); NativeIUIContext original = context(first);
                assertNotNull(original); assertEquals("iui:0", field(first, "intelligentBlockId")); assertEquals("doc", original.sourceKind);
                View markdown = preview.scroll.getChildAt(0); first.sourceToggle.performClick();
                preview.bind(file(DOCUMENT), new NativeFileTarget("docs/fixture.md", 0, 0), "", "image-refresh");
                assertSame(markdown, preview.scroll.getChildAt(0)); assertSame(first, block(preview.scroll));
                assertEquals(View.VISIBLE, first.scroll.getVisibility()); assertTrue(first.sourceToggle.isSelected()); assertTrue(original.sameScope(context(first)));
                preview.bind(file(DOCUMENT + "\n\nChanged"), new NativeFileTarget("docs/fixture.md", 0, 0), "", "image-1");
                assertNotSame(markdown, preview.scroll.getChildAt(0)); assertNotNull(text(preview.scroll, "Changed"));
                assertTrue(preview.mode.getChildAt(1).isSelected()); assertFalse(original.valid()); assertEquals("iui:0", field(block(preview.scroll), "intelligentBlockId"));
                NativeIUIContext changed = context(block(preview.scroll)); preview.mode.getChildAt(0).performClick(); assertTrue(changed.valid());
                preview.mode.getChildAt(1).performClick(); NativeIUIContext reopened = context(block(preview.scroll)); assertTrue(changed.sameScope(reopened));
                preview.bind(file(DOCUMENT).put("truncated", true), new NativeFileTarget("docs/fixture.md", 0, 0), "", "image-1");
                assertFalse(reopened.valid()); assertNull(context(block(preview.scroll))); assertEquals(View.GONE, block(preview.scroll).sourceToggle.getVisibility());
                preview.bind(file(DOCUMENT), new NativeFileTarget("docs/fixture.md", 0, 0), "", "image-2"); NativeIUIContext full = context(block(preview.scroll));
                preview.identity("other-server/account/auth-2"); assertFalse(full.valid()); assertTrue(views(preview.scroll, NativeCodeBlock.class).isEmpty());
                preview.bind(file(DOCUMENT), new NativeFileTarget("docs/fixture.md", 0, 0), "", "image-3"); preview.mode.getChildAt(1).performClick();
                NativeIUIContext latest = context(block(preview.scroll)); preview.close.performClick(); assertFalse(latest.valid());
            } finally { preview.releaseDocuments(); }
        }
    }
    @Test public void loadingErrorsAndWorkspaceOrFileChangesCannotReuseThePreviousDocument() throws Exception {
        try (var activity = Robolectric.buildActivity(Activity.class).setup()) {
            NativeFilePreview preview = new NativeFilePreview(new NativeUi(activity.get(), false, "en"), "fixture-project", "fixture-chat", null,
                    target -> {}, link -> {}, value -> {}, () -> {});
            NativeFileTarget selected = new NativeFileTarget("docs/fixture.md", 0, 0);
            try {
                preview.bind(file(DOCUMENT), selected, ""); preview.mode.getChildAt(1).performClick();
                View markdown = preview.scroll.getChildAt(0); NativeIUIContext initial = context(block(markdown));
                preview.bind(null, selected, "");
                assertFalse(initial.valid()); assertEquals(0, preview.scroll.getChildCount()); assertEquals(View.GONE, preview.scroll.getVisibility());
                assertEquals(View.GONE, preview.mode.getVisibility()); assertEquals(0, preview.notices.getChildCount());
                preview.bind(file(DOCUMENT), selected, ""); assertNotSame(markdown, preview.scroll.getChildAt(0));
                assertTrue(preview.mode.getChildAt(1).isSelected()); NativeIUIContext recovered = context(block(preview.scroll));
                preview.bind(null, selected, "Fixture unavailable");
                assertFalse(recovered.valid()); assertEquals(0, preview.scroll.getChildCount());
                assertEquals(View.GONE, preview.download.getVisibility()); assertNotNull(text(preview.notices, "Fixture unavailable"));
                preview.bind(file(DOCUMENT), selected, ""); assertEquals(0, preview.notices.getChildCount());
                NativeIUIContext beforeWorkspace = context(block(preview.scroll));
                preview.workspacePath = "/fixture/other-workspace"; preview.bind(file(DOCUMENT), selected, "");
                assertFalse(beforeWorkspace.valid()); assertTrue(preview.mode.getChildAt(0).isSelected());
                assertTrue(views(preview.scroll, NativeCodeBlock.class).isEmpty());
                preview.mode.getChildAt(1).performClick(); NativeIUIContext workspace = context(block(preview.scroll));
                assertFalse(beforeWorkspace.sameScope(workspace));
                preview.bind(file(DOCUMENT).put("path", "docs/other.md").put("name", "other.md"), new NativeFileTarget("docs/other.md", 0, 0), "");
                assertFalse(workspace.valid()); assertTrue(preview.mode.getChildAt(0).isSelected()); assertEquals("other.md", preview.name.getText().toString());
                assertTrue(views(preview.scroll, NativeCodeBlock.class).isEmpty());
            } finally { preview.releaseDocuments(); }
        }
    }
    @Test public void hiddenFilePreviewAncestorsDisposeScopeAndRestoreOnlyWhenEveryAncestorIsVisible() throws Exception {
        try (var activity = Robolectric.buildActivity(Activity.class).setup()) {
            NativeFilePreview preview = new NativeFilePreview(new NativeUi(activity.get(), false, "en"), "fixture-project", null, target -> {}, link -> {}, value -> {}, () -> {});
            android.widget.FrameLayout outer = new android.widget.FrameLayout(activity.get()), inner = new android.widget.FrameLayout(activity.get());
            outer.addView(inner); inner.addView(preview); activity.get().setContentView(outer);
            activity.visible();
            try {
                preview.bind(file(DOCUMENT), new NativeFileTarget("docs/fixture.md", 0, 0), ""); preview.mode.getChildAt(1).performClick();
                NativeIUIContext original = context(block(preview.scroll)); assertNotNull(original);
                outer.setVisibility(View.GONE); assertFalse(original.valid()); assertNull(context(block(preview.scroll)));
                preview.bind(file(DOCUMENT), new NativeFileTarget("docs/fixture.md", 0, 0), ""); assertNull(context(block(preview.scroll)));
                inner.setVisibility(View.INVISIBLE); outer.setVisibility(View.VISIBLE); assertNull(context(block(preview.scroll)));
                inner.setVisibility(View.VISIBLE); NativeIUIContext restored = context(block(preview.scroll)); assertNotNull(restored); assertFalse(original.sameScope(restored));
                preview.setVisibility(View.GONE); assertFalse(restored.valid()); assertNull(context(block(preview.scroll)));
                preview.setVisibility(View.VISIBLE); assertNotNull(context(block(preview.scroll)));
            } finally { preview.releaseDocuments(); }
        }
    }
    @Test public void fileBackgroundAndDetachDisposeDedicatedOwnerAndPlainMarkdownDoesNotStartHost() throws Exception {
        try (var activity = Robolectric.buildActivity(Activity.class).setup()) {
            NativeFilePreview preview = new NativeFilePreview(new NativeUi(activity.get(), false, "en"), "fixture-project", null, target -> {}, link -> {}, value -> {}, () -> {});
            preview.bind(file("# Plain"), new NativeFileTarget("docs/fixture.md", 0, 0), ""); preview.mode.getChildAt(1).performClick();
            assertNull(field(field(preview, "intelligentUI"), "host"));
            preview.bind(file(DOCUMENT), new NativeFileTarget("docs/fixture.md", 0, 0), ""); NativeIUIContext original = context(block(preview.scroll));
            preview.onWindowVisibilityChanged(View.GONE); assertFalse(original.valid()); assertNull(context(block(preview.scroll)));
            preview.onWindowVisibilityChanged(View.VISIBLE); NativeIUIContext restored = context(block(preview.scroll)); assertNotNull(restored); assertFalse(original.sameScope(restored));
            preview.onDetachedFromWindow(); assertFalse(restored.valid()); preview.releaseDocuments();
        }
    }
}
