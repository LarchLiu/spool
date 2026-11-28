package com.cloudgeek.spool.android;

import static org.junit.Assert.*;
import android.app.Activity;
import android.view.View;
import android.view.inputmethod.EditorInfo;
import java.nio.charset.StandardCharsets;
import java.util.ArrayList;
import java.util.List;
import org.json.JSONArray;
import org.json.JSONObject;
import org.junit.Test;
import org.junit.runner.RunWith;
import org.robolectric.Robolectric;
import org.robolectric.android.controller.ActivityController;
import org.robolectric.annotation.Config;

@RunWith(org.robolectric.RobolectricTestRunner.class)
@Config(sdk = {26, 35})
public class NativeWebPanelTest {
    private void clickLinks(View root) {
        if (root instanceof android.widget.TextView && ((android.widget.TextView) root).getText() instanceof android.text.Spanned) {
            android.text.Spanned text = (android.text.Spanned) ((android.widget.TextView) root).getText();
            for (android.text.style.ClickableSpan link : text.getSpans(0, text.length(), android.text.style.ClickableSpan.class)) link.onClick(root);
        }
        if (root instanceof android.view.ViewGroup) {
            android.view.ViewGroup group = (android.view.ViewGroup) root;
            for (int i = 0; i < group.getChildCount(); i++) clickLinks(group.getChildAt(i));
        }
    }

    @Test public void addressesMatchTheSharedWebContract() throws Exception {
        try (java.io.InputStream input = getClass().getResourceAsStream("/web-panel-urls.json")) {
            JSONArray cases = new JSONArray(new String(input.readAllBytes(), StandardCharsets.UTF_8));
            for (int i = 0; i < cases.length(); i++) {
                JSONObject item = cases.getJSONObject(i);
                assertEquals(item.getString("input"), item.isNull("url") ? null : item.getString("url"), NativeWebPanel.normalize(item.getString("input")));
            }
        }
    }

    @Test public void normalizedAddressLimitCountsUtf8BytesNotCharacters() {
        String prefix = "https://example.org/";
        String path = "a".repeat(8192 - prefix.length() - 2) + "é";
        String address = prefix + path;
        assertEquals(8192, address.getBytes(StandardCharsets.UTF_8).length);
        assertEquals(address, NativeWebPanel.normalize("  https://EXAMPLE.org:443/" + path + "  "));
        assertEquals(address, NativeWebSession.webURL(address));
        assertNull(NativeWebPanel.normalize("example.org/" + path + "a"));
        assertNull(NativeWebSession.webURL(address + "a"));
    }

    @Test public void validSubmissionsLoadInsideSpoolAndOnlyTheBrowserIconOpensExternally() throws Exception {
        try (ActivityController<Activity> activity = Robolectric.buildActivity(Activity.class).setup()) {
            NativeUi ui = new NativeUi(activity.get(), false, "en");
            NativeFileModel state = new NativeFileModel("p");
            state.selected = "README.md";
            List<String> opened = new ArrayList<>();
            NativeFileBrowser browser = new NativeFileBrowser(ui, "Project", state, null, (path, done) -> {}, value -> {}, opened::add, () -> {}, value -> {});
            activity.get().setContentView(browser);
            browser.header.web.performClick();
            assertTrue(state.webPanel); assertEquals(View.VISIBLE, browser.webPanel.getVisibility());
            assertEquals(View.GONE, browser.split.getVisibility()); assertTrue(opened.isEmpty());
            browser.webPanel.address.setText("javascript:alert(1)"); browser.webPanel.address.onEditorAction(EditorInfo.IME_ACTION_GO);
            assertTrue(opened.isEmpty()); assertEquals(View.VISIBLE, browser.webPanel.error.getVisibility());
            browser.webPanel.address.setText("localhost:5173");
            browser.webPanel.address.onEditorAction(EditorInfo.IME_ACTION_GO);
            assertTrue(opened.isEmpty());
            assertEquals("http://localhost:5173/", org.robolectric.Shadows.shadowOf(state.webSession.view).getLastLoadedUrl());
            android.webkit.WebView page = state.webSession.view;
            ArrayList<View> browserActions = new ArrayList<>();
            browser.webPanel.findViewsWithText(browserActions, "Open in Browser", View.FIND_VIEWS_WITH_CONTENT_DESCRIPTION);
            assertEquals(1, browserActions.size()); browserActions.get(0).performClick();
            assertEquals(List.of("http://localhost:5173/"), opened);
            browser.webPanel.address.setText("https://example.org/?q=hello%0Aworld");
            browser.webPanel.address.onEditorAction(EditorInfo.IME_ACTION_GO);
            assertEquals(View.VISIBLE, browser.webPanel.error.getVisibility());
            org.robolectric.Shadows.shadowOf(page).getWebViewClient().onPageFinished(page, "http://localhost:5173/");
            assertEquals(View.VISIBLE, browser.webPanel.error.getVisibility());
            assertEquals("Enter a valid HTTP or HTTPS address.", browser.webPanel.error.getText().toString());
            assertEquals("http://localhost:5173/", org.robolectric.Shadows.shadowOf(page).getLastLoadedUrl());
            assertEquals(1, opened.size());
            browser.webPanel.address.setText("localhost:5173");
            browser.webPanel.address.onEditorAction(EditorInfo.IME_ACTION_GO);
            browser.selectPanel(false);
            assertFalse(state.webPanel); assertEquals(View.VISIBLE, browser.split.getVisibility());
            assertEquals("README.md", state.selected);
            browser.showWeb(); assertEquals("http://localhost:5173/", browser.webPanel.address.getText().toString());
            assertSame(page, state.webSession.view);
            browser.selectPanel(true); browser.showWeb(); browser.selectPanel(state.gitPanel);
            assertEquals(View.VISIBLE, browser.gitPanel.getVisibility()); assertTrue(state.gitPanel);
            browser.showWeb(); browser.deactivate(); browser.webPanel.address.onEditorAction(EditorInfo.IME_ACTION_GO);
            assertEquals(1, opened.size());
            state.closeWeb();
        }
    }

    @Test public void webIsAvailableWithoutAProjectAndSurvivesNativeReconstruction() {
        try (ActivityController<Activity> activity = Robolectric.buildActivity(Activity.class).setup()) {
            NativeUi ui = new NativeUi(activity.get(), true, "zh-CN");
            NativeFileModel state = new NativeFileModel(""); state.webPanel = true; state.webAddress = "https://example.com/";
            List<String> opened = new ArrayList<>();
            NativeFileBrowser browser = new NativeFileBrowser(ui, "", state, null, (path, done) -> {}, value -> {}, opened::add, () -> {}, value -> {});
            activity.get().setContentView(browser);
            assertTrue(state.webPanel); assertEquals(View.VISIBLE, browser.webPanel.getVisibility());
            assertEquals("https://example.com/", browser.webPanel.address.getText().toString());
            browser.selectPanel(false);
            assertEquals(View.VISIBLE, browser.header.web.getVisibility()); assertEquals(View.GONE, browser.panelTabs.getVisibility());
            browser.showWeb(); browser.deactivate(); browser.resume();
            browser.webPanel.address.onEditorAction(EditorInfo.IME_ACTION_GO);
            assertTrue(opened.isEmpty());
            android.webkit.WebView page = state.webSession.view;
            browser.deactivate(); activity.get().setContentView(new android.widget.FrameLayout(activity.get()));
            NativeFileBrowser restored = new NativeFileBrowser(ui, "", state, null, (path, done) -> {}, value -> {}, opened::add, () -> {}, value -> {});
            activity.get().setContentView(restored); restored.start();
            assertSame(page, state.webSession.view); assertSame(restored.webPanel.page, page.getParent());
            assertEquals("https://example.com/", restored.webPanel.address.getText().toString());
            restored.deactivate(); state.closeWeb();
        }
    }

    @Test public void closingThePageReleasesItsSessionAndKeepsWebOpenForAnotherAddress() {
        try (ActivityController<Activity> activity = Robolectric.buildActivity(Activity.class).setup()) {
            NativeUi ui = new NativeUi(activity.get(), false, "en");
            NativeFileModel state = new NativeFileModel("");
            NativeFileBrowser browser = new NativeFileBrowser(ui, "", state, null, (path, done) -> {}, value -> {}, address -> {}, () -> {}, value -> {});
            activity.get().setContentView(browser); browser.showWeb(); browser.start();
            assertEquals(View.GONE, browser.webPanel.closePage.getVisibility());
            browser.webPanel.navigate("https://example.com/");
            NativeWebSession session = state.webSession;
            android.webkit.WebView page = session.view;
            var shadow = org.robolectric.Shadows.shadowOf(page);
            shadow.setCanGoBack(true);
            assertEquals(View.VISIBLE, browser.webPanel.closePage.getVisibility());
            browser.webPanel.address.setText("javascript:alert(1)");
            browser.webPanel.address.onEditorAction(EditorInfo.IME_ACTION_GO);
            assertEquals(View.VISIBLE, browser.webPanel.error.getVisibility());

            browser.webPanel.closePage.performClick();
            assertTrue(session.closed); assertTrue(shadow.wasDestroyCalled()); assertNull(page.getParent());
            assertNull(state.webSession); assertEquals("", state.webAddress);
            assertTrue(state.webPanel); assertEquals(View.VISIBLE, browser.webPanel.getVisibility());
            assertEquals(0, browser.webPanel.page.getChildCount());
            assertEquals("", browser.webPanel.address.getText().toString());
            assertTrue(browser.webPanel.address.hasFocus());
            assertFalse(browser.webPanel.refresh.isEnabled());
            assertEquals(View.GONE, browser.webPanel.externalButton.getVisibility());
            assertEquals(View.GONE, browser.webPanel.closePage.getVisibility());
            assertEquals(View.GONE, browser.webPanel.error.getVisibility());
            assertFalse(browser.webBack());
            // A late callback from the destroyed page must not restore its address.
            shadow.getWebViewClient().onPageFinished(page, "https://example.com/late");
            assertEquals("", browser.webPanel.address.getText().toString());
            browser.selectPanel(false); browser.showWeb();
            assertNull(state.webSession); assertEquals(0, browser.webPanel.page.getChildCount());

            browser.webPanel.navigate("https://example.org/new");
            assertNotSame(session, state.webSession); assertNotSame(page, state.webSession.view);
            assertEquals("https://example.org/new", org.robolectric.Shadows.shadowOf(state.webSession.view).getLastLoadedUrl());
            assertEquals(View.VISIBLE, browser.webPanel.closePage.getVisibility());
            browser.deactivate(); state.closeWeb();
        }
    }

    @Test public void filePreviewWebLinksUseTheSameInternalBrowserAndRetainTheSelectedFile() throws Exception {
        try (ActivityController<Activity> activity = Robolectric.buildActivity(Activity.class).setup()) {
            NativeUi ui = new NativeUi(activity.get(), false, "en");
            NativeFileModel state = new NativeFileModel("p");
            state.accept(".", new JSONObject().put("entries", new JSONArray()));
            List<String> opened = new ArrayList<>();
            JSONObject markdown = new JSONObject().put("path", "README.md").put("name", "README.md").put("kind", "text")
                    .put("content", "[Web](https://example.com/guide) or person@example.org");
            NativeFileBrowser browser = new NativeFileBrowser(ui, "Project", state, null,
                    (path, done) -> done.done(markdown, null),
                    value -> {}, opened::add, () -> {}, value -> {});
            activity.get().setContentView(browser);
            browser.select(new NativeFileTarget("README.md", 0, 0));
            browser.preview.mode.getChildAt(1).performClick();
            clickLinks(browser.preview.scroll);
            assertTrue(state.webPanel);
            assertEquals("https://example.com/guide", org.robolectric.Shadows.shadowOf(state.webSession.view).getLastLoadedUrl());
            assertEquals(List.of("mailto:person@example.org"), opened);
            browser.selectPanel(false);
            assertEquals("README.md", state.selected);
            assertSame(browser.preview, browser.split.preview);
            browser.deactivate(); state.closeWeb();
        }
    }

    @Test public void workspaceResponseWhileBrowsingRestoresOnlyFilesFromTheSameScope() throws Exception {
        try (ActivityController<Activity> activity = Robolectric.buildActivity(Activity.class).setup()) {
            NativeUi ui = new NativeUi(activity.get(), false, "en");
            NativeFileModel state = new NativeFileModel("p", "chat");
            JSONObject initial = new JSONObject().put("path", "/repo").put("available", true);
            JSONObject other = new JSONObject().put("path", "/other").put("available", true);
            JSONObject file = new JSONObject().put("name", "README.md").put("path", "README.md").put("kind", "text");
            JSONObject directory = new JSONObject().put("entries", new JSONArray());
            List<NativeFileBrowser.Completion> workspaces = new ArrayList<>(), previews = new ArrayList<>();
            NativeFileBrowser browser = new NativeFileBrowser(ui, "Project", state, null, (path, done) -> {
                if (path.endsWith("/workspace")) workspaces.add(done);
                else if (path.contains("/file?")) previews.add(done);
                else done.done(directory, null);
            }, value -> {}, address -> {}, () -> {}, value -> {});
            activity.get().setContentView(browser); browser.start();
            NativeFileTarget target = new NativeFileTarget("README.md", 3, 0);
            browser.select(target); browser.showWeb();
            workspaces.remove(0).done(initial, null);
            assertTrue(state.webPanel); assertEquals(View.VISIBLE, browser.webPanel.getVisibility());
            assertSame(target, state.target);
            previews.remove(0).done(file, null);
            assertNull("A file response from before scope resolution is stale", state.file);
            previews.remove(0).done(file, null);
            browser.selectPanel(false);
            assertEquals("README.md", state.selected); assertSame(browser.preview, browser.split.preview);
            assertSame(file, state.file); assertSame(target, state.loadedTarget);

            browser.showWeb(); workspaces.remove(0).done(other, null);
            assertTrue(state.webPanel); assertEquals(View.VISIBLE, browser.webPanel.getVisibility());
            browser.selectPanel(false);
            assertNull("A different workspace must not reopen the old file", state.target);
            assertNull(browser.split.preview); assertTrue(previews.isEmpty());
            browser.deactivate();
        }
    }

    @Test public void returningFromWebResumesTheSessionWorkspacePoll() throws Exception {
        try (ActivityController<Activity> activity = Robolectric.buildActivity(Activity.class).setup()) {
            NativeUi ui = new NativeUi(activity.get(), false, "en");
            NativeFileModel state = new NativeFileModel("p", "chat");
            JSONObject workspace = new JSONObject().put("path", "/project");
            JSONObject directory = new JSONObject().put("entries", new JSONArray());
            List<String> reads = new ArrayList<>();
            NativeFileBrowser browser = new NativeFileBrowser(ui, "Project", state, null,
                    (path, done) -> { reads.add(path); done.done(path.endsWith("/workspace") ? workspace : directory, null); },
                    value -> {}, address -> {}, () -> {}, value -> {});
            activity.get().setContentView(browser); browser.start();
            long before = reads.stream().filter(path -> path.endsWith("/workspace")).count();
            assertEquals(1, before);
            browser.showWeb();
            org.robolectric.Shadows.shadowOf(android.os.Looper.getMainLooper()).idleFor(java.time.Duration.ofSeconds(11));
            assertEquals(before, reads.stream().filter(path -> path.endsWith("/workspace")).count());
            browser.selectPanel(false);
            assertEquals(before + 1, reads.stream().filter(path -> path.endsWith("/workspace")).count());
            browser.deactivate(); state.closeWeb();
        }
    }
}
