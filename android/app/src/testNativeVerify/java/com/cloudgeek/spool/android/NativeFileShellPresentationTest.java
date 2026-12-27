package com.cloudgeek.spool.android;

import static org.junit.Assert.*;

import android.content.Intent;
import android.graphics.Rect;
import android.os.Looper;
import android.text.Selection;
import android.text.Spannable;
import android.util.TypedValue;
import android.view.KeyEvent;
import android.view.View;
import android.view.ViewGroup;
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
@Config(sdk = {26, 35}, qualifiers = "w360dp-h800dp-mdpi")
@GraphicsMode(GraphicsMode.Mode.NATIVE)
@LooperMode(LooperMode.Mode.PAUSED)
public class NativeFileShellPresentationTest {
    private static final String[] MODES = {"small", "normal", "large"};
    private static final String[] DENSITIES = {"compact", "normal", "comfortable"};
    private static final float[] UI = {13, 14, 16}, LABEL = {12, 13, 15}, META = {11, 12, 13}, SECONDARY = {12, 13, 15};
    private static final float[] SPACING = {.75f, 1, 1.25f};

    private ActivityController<NativeVisualProbeActivity> scene() {
        Intent intent = new Intent(RuntimeEnvironment.getApplication(), NativeVisualProbeActivity.class)
                .putExtra("screen", "chat-roles").putExtra("locale", "en");
        return Robolectric.buildActivity(NativeVisualProbeActivity.class, intent).setup();
    }
    private NativeUi ui(NativeVisualProbeActivity activity) { return ReflectionHelpers.getField(activity, "ui"); }
    private ViewGroup host(NativeVisualProbeActivity activity) { return activity.findViewById(android.R.id.content); }
    private void frames(NativeVisualProbeActivity activity, NativePopover popup) {
        View root = host(activity);
        for (int i = 0; i < 8; i++) {
            root.measure(View.MeasureSpec.makeMeasureSpec(360, View.MeasureSpec.EXACTLY), View.MeasureSpec.makeMeasureSpec(800, View.MeasureSpec.EXACTLY));
            root.layout(0, 0, 360, 800); root.getViewTreeObserver().dispatchOnPreDraw();
            Shadows.shadowOf(Looper.getMainLooper()).idle();
            if (popup != null && popup.isShowing()) popup.panel().getViewTreeObserver().dispatchOnPreDraw();
        }
    }
    private void language(NativeVisualProbeActivity activity, String locale, NativePopover popup) {
        NativeUi source = ui(activity); source.refreshPresentation(source.dark, locale);
        activity.appearanceSnapshot(); frames(activity, popup);
    }
    private NativeFileBrowser browser(NativeVisualProbeActivity activity, NativeFileModel model, List<NativeFilesTest.Pending> reads) {
        NativeFileBrowser browser = new NativeFileBrowser(ui(activity), "Example", model, null,
                (path, done) -> reads.add(new NativeFilesTest.Pending(path, done)), file -> {}, link -> {}, () -> {}, value -> {});
        host(activity).addView(browser, new ViewGroup.LayoutParams(-1, -1)); frames(activity, null); return browser;
    }
    private TextView text(View root, String value) {
        if (root instanceof TextView && value.contentEquals(((TextView) root).getText())) return (TextView) root;
        if (root instanceof ViewGroup) for (int i = 0; i < ((ViewGroup) root).getChildCount(); i++) {
            TextView result = text(((ViewGroup) root).getChildAt(i), value); if (result != null) return result;
        }
        return null;
    }
    private void metrics(TextView view, float sp, int weight) {
        assertNotNull(view);
        float px = TypedValue.applyDimension(TypedValue.COMPLEX_UNIT_SP, sp, view.getResources().getDisplayMetrics());
        assertEquals(px, view.getTextSize(), .01f); assertEquals(px, view.getPaint().getTextSize(), .01f);
        assertEquals(NativeTypefaces.weight(weight), view.getPaint().getTypeface());
        assertEquals(weight, ((NativeTextView) view).fontWeight);
        assertEquals(px * 1.5f, ((NativeTextView) view).lineBox, .02f);
        assertNotNull(view.getLayout());
        assertTrue("Actual text layout must fit its natural height", view.getHeight() >= view.getLayout().getHeight() + view.getCompoundPaddingTop() + view.getCompoundPaddingBottom());
    }
    private void popupFits(NativeFileBrowser browser, NativePopover popup) {
        assertTrue(popup.isShowing()); Rect viewport = new Rect(); browser.getWindowVisibleDisplayFrame(viewport);
        int[] position = new int[2]; popup.panel().getLocationOnScreen(position);
        assertTrue(position[0] >= viewport.left); assertTrue(position[0] + popup.panel().getWidth() <= viewport.right);
        assertTrue(position[1] >= viewport.top); assertTrue(position[1] + popup.panel().getHeight() <= viewport.bottom);
    }
    private JSONObject workspace(String path, boolean available) throws Exception {
        return new JSONObject().put("path", path).put("kind", "worktree").put("branch", "feature/files").put("available", available);
    }
    private NativeFileModel model() throws Exception {
        NativeFileModel model = new NativeFileModel("p", "c");
        JSONObject main = workspace("/repo/main", true).put("kind", "main");
        model.receiveWorkspace(new JSONObject(main.toString()).put("workspaces", new JSONArray().put(main)
                .put(workspace("/repo/other", true)).put(workspace("/repo/unavailable", false))));
        model.accept(".", new JSONObject("{entries:[]}")); model.requested.add("."); return model;
    }
    private boolean key(View view, int code) { return view.dispatchKeyEvent(new KeyEvent(KeyEvent.ACTION_DOWN, code)); }

    @Test public void tabsKeepOriginalActionsSelectionKeyboardAndLatestDetachedSnapshot() throws Exception {
        try (var controller = scene()) {
            NativeVisualProbeActivity activity = controller.get(); NativeUi ui = ui(activity); List<NativeFilesTest.Pending> reads = new ArrayList<>();
            NativeFileModel model = new NativeFileModel("p"); NativeFileBrowser browser = browser(activity, model, reads);
            NativePanelTabs tabs = browser.panelTabs; NativePanelAction project = tabs.action("project"), git = tabs.action("git");
            TextView title = text(browser.header, "Example"); int left = project.getPaddingLeft(), scope = model.scope;
            for (int mode = 0; mode < MODES.length; mode++) for (int density = 0; density < DENSITIES.length; density++) {
                activity.selectTypography(MODES[mode]); activity.updateAppearance("layout", new JSONObject().put("density", DENSITIES[density]));
                frames(activity, null); metrics(project, UI[mode], 600); metrics(git, UI[mode], 400); metrics(title, LABEL[mode], 500);
                assertSame(tabs, browser.panelTabs); assertSame(project, tabs.action("project")); assertSame(git, tabs.action("git"));
                assertTrue(project.isSelected()); assertFalse(git.isSelected()); assertEquals(left, project.getPaddingLeft());
                assertTrue(project.getHeight() >= ui.dp(40)); assertTrue(git.getHeight() >= ui.dp(40));
                assertTrue(browser.header.getHeight() >= ui.dp(49)); assertEquals(ui.dp(32), browser.header.refresh.getHeight());
                assertEquals(ui.dp(8 * SPACING[density]), browser.header.getPaddingTop());
                assertTrue(project.requestFocus()); assertTrue(key(project, KeyEvent.KEYCODE_DPAD_RIGHT)); frames(activity, null);
                assertTrue(model.gitPanel); assertTrue(git.hasFocus()); metrics(git, UI[mode], 600); metrics(project, UI[mode], 400);
                assertTrue(key(git, KeyEvent.KEYCODE_MOVE_HOME)); assertFalse(model.gitPanel); assertTrue(project.hasFocus());
                assertTrue(key(project, KeyEvent.KEYCODE_MOVE_END)); assertTrue(model.gitPanel);
                assertTrue(key(git, KeyEvent.KEYCODE_DPAD_LEFT)); assertFalse(model.gitPanel);
                assertTrue(key(project, KeyEvent.KEYCODE_SPACE)); assertFalse(model.gitPanel); frames(activity, null);
                assertEquals(ui.text, project.getCurrentTextColor()); assertEquals(ui.muted, git.getCurrentTextColor());
                assertEquals(scope, model.scope); assertTrue(reads.isEmpty());
            }
            host(activity).removeView(browser); float previous = project.getTextSize();
            activity.selectTypography("small"); activity.updateAppearance("layout", new JSONObject("{density:compact}")); frames(activity, null);
            assertEquals(previous, project.getTextSize(), .01f);
            host(activity).addView(browser, new ViewGroup.LayoutParams(-1, -1)); frames(activity, null);
            metrics(project, 13, 600); metrics(title, 12, 500); assertSame(project, tabs.action("project")); assertTrue(reads.isEmpty());
            browser.deactivate();
        }
    }

    @Test public void workspaceChooserKeepsRowsFocusCurrentCheckAndDisabledScopeAcrossUpdates() throws Exception {
        try (var controller = scene()) {
            NativeVisualProbeActivity activity = controller.get(); NativeUi ui = ui(activity); List<NativeFilesTest.Pending> reads = new ArrayList<>();
            NativeFileModel model = model(); String originalPath = "/repo/Main checkout";
            model.workspace.put("path", originalPath).put("branch", "Main checkout");
            model.workspaces.getJSONObject(0).put("path", originalPath).put("branch", "Main checkout");
            NativeFileBrowser browser = browser(activity, model, reads);
            browser.header.workspaceToggle.performClick(); NativePopover popup = browser.header.workspaceMenu; frames(activity, popup);
            LinearLayout current = (LinearLayout) popup.content.getChildAt(0), other = (LinearLayout) popup.content.getChildAt(1), disabled = (LinearLayout) popup.content.getChildAt(2);
            LinearLayout copy = (LinearLayout) current.getChildAt(0); TextView label = (TextView) copy.getChildAt(0), path = (TextView) copy.getChildAt(1);
            Object labelBuffer = label.getText(), pathBuffer = path.getText(); View check = current.getChildAt(1); int scope = model.scope;
            assertTrue(current.requestFocus());
            for (int mode = 0; mode < MODES.length; mode++) for (int density = 0; density < DENSITIES.length; density++) {
                activity.selectTypography(MODES[mode]); activity.updateAppearance("layout", new JSONObject().put("density", DENSITIES[density]));
                activity.updateAppearance("reading", new JSONObject("{reading_font:serif,reading_spacing:relaxed}")); frames(activity, popup);
                assertSame(popup, browser.header.workspaceMenu); assertSame(current, popup.content.getChildAt(0)); assertSame(other, popup.content.getChildAt(1));
                assertSame(labelBuffer, label.getText()); assertSame(pathBuffer, path.getText()); assertSame(check, current.getChildAt(1));
                metrics(label, UI[mode], 400); metrics(path, META[mode], 400);
                assertTrue(current.hasFocus()); assertTrue(current.isSelected()); assertFalse(other.isSelected()); assertFalse(disabled.isEnabled()); assertEquals(.45f, disabled.getAlpha(), .01f);
                assertEquals(ui.dp(8), current.getPaddingLeft()); assertEquals(ui.dp(8 * SPACING[density]), current.getPaddingTop());
                assertTrue(current.getHeight() >= ui.dp(36)); popupFits(browser, popup); assertEquals(scope, model.scope); assertEquals(originalPath, model.workspace.optString("path")); assertTrue(reads.isEmpty());
            }
            String[] locales = {"zh-CN", "ja", "en"};
            String[] labels = {"Main checkout · 主工作区 · Main checkout", "Main checkout · メイン作業ツリー · Main checkout", "Main checkout · Main checkout · Main checkout"};
            for (int i = 0; i < locales.length; i++) {
                language(activity, locales[i], popup);
                assertEquals(labels[i], label.getText().toString()); assertEquals(originalPath, path.getText().toString());
                assertSame(pathBuffer, path.getText()); assertSame(current, popup.content.getChildAt(0)); assertSame(check, current.getChildAt(1));
                assertSame(popup, browser.header.workspaceMenu); assertTrue(popup.isShowing()); assertTrue(current.hasFocus()); assertTrue(current.isSelected());
                assertFalse(disabled.isEnabled()); assertEquals(scope, model.scope); assertEquals(originalPath, model.workspace.optString("path")); assertTrue(reads.isEmpty());
            }
            assertTrue(key(current, KeyEvent.KEYCODE_DPAD_DOWN)); assertTrue(other.hasFocus());
            assertTrue(key(other, KeyEvent.KEYCODE_DPAD_DOWN)); assertTrue("Disabled workspace must be skipped", current.hasFocus());
            other.performClick(); assertFalse(popup.isShowing()); assertEquals("/repo/other", model.workspace.optString("path")); assertEquals(scope + 1, model.scope);
            assertEquals(1, reads.size()); assertEquals("/repo/other", android.net.Uri.parse(reads.get(0).path).getQueryParameter("workspace")); browser.deactivate();
        }
    }

    @Test public void selectableWorkspaceInformationPreservesBufferSelectionAndLazyLatestValues() throws Exception {
        try (var controller = scene()) {
            NativeVisualProbeActivity activity = controller.get(); NativeUi ui = ui(activity); List<NativeFilesTest.Pending> reads = new ArrayList<>();
            NativeFileModel model = model(); model.workspace = workspace("/repo/目录-with-a-long-original-path", false).put("kind", "main").put("branch", "Main checkout");
            NativeFileBrowser browser = browser(activity, model, reads); NativePopover popup = browser.header.workspaceInfo.popover;
            TextView path = text(popup.content, model.workspace.optString("path")); float detached = path.getTextSize();
            activity.selectTypography("large"); activity.updateAppearance("layout", new JSONObject("{density:comfortable}")); frames(activity, null);
            assertEquals(detached, path.getTextSize(), .01f); assertFalse(popup.isShowing());
            browser.header.info.performClick(); frames(activity, popup); metrics(path, 13, 400);
            assertTrue(path.isTextSelectable()); Spannable buffer = (Spannable) path.getText(); Selection.setSelection(buffer, 2, 7);
            TextView kind = text(popup.content, "Main checkout"), branch = (TextView) ((LinearLayout) popup.content.getChildAt(1)).getChildAt(1), unavailable = text(popup.content, "Session directory is unavailable");
            Object branchBuffer = branch.getText();
            View location = popup.content.getChildAt(0), checkout = popup.content.getChildAt(1); int scope = model.scope;
            for (int mode = 0; mode < MODES.length; mode++) for (int density = 0; density < DENSITIES.length; density++) {
                activity.selectTypography(MODES[mode]); activity.updateAppearance("layout", new JSONObject().put("density", DENSITIES[density])); frames(activity, popup);
                assertSame(popup, browser.header.workspaceInfo.popover); assertSame(location, popup.content.getChildAt(0)); assertSame(checkout, popup.content.getChildAt(1));
                metrics(path, META[mode], 400); metrics(kind, META[mode], 400); metrics(branch, META[mode], 400); metrics(unavailable, SECONDARY[mode], 400);
                assertSame(buffer, path.getText()); assertEquals(2, path.getSelectionStart()); assertEquals(7, path.getSelectionEnd());
                assertEquals(model.workspace.optString("path"), path.getText().toString()); assertEquals(ui.dp(15), popup.content.getPaddingLeft());
                assertEquals(ui.dp(13 * SPACING[density]), popup.content.getPaddingTop());
                assertEquals(ui.dp(6 * SPACING[density]), ((LinearLayout.LayoutParams) checkout.getLayoutParams()).topMargin);
                assertEquals(ui.text, branch.getCurrentTextColor()); assertEquals(ui.noticeText, unavailable.getCurrentTextColor()); popupFits(browser, popup);
                assertEquals(scope, model.scope); assertTrue(reads.isEmpty());
            }
            for (String locale : new String[] {"zh-CN", "ja", "en"}) {
                language(activity, locale, popup);
                assertEquals(NativeText.translate("Main checkout", locale), kind.getText().toString());
                assertEquals("Main checkout", branch.getText().toString()); assertSame(branchBuffer, branch.getText());
                assertEquals(model.workspace.optString("path"), path.getText().toString()); assertSame(buffer, path.getText());
                assertEquals(2, path.getSelectionStart()); assertEquals(7, path.getSelectionEnd());
                assertSame(location, popup.content.getChildAt(0)); assertSame(checkout, popup.content.getChildAt(1));
                assertTrue(popup.isShowing()); assertEquals(scope, model.scope); assertTrue(reads.isEmpty());
            }
            browser.deactivate(); assertFalse(popup.isShowing());
        }
    }

    @Test public void noticesKeepSemanticColorsNaturalBoundsAndReachableRetryWithoutStyleReads() throws Exception {
        try (var controller = scene()) {
            NativeVisualProbeActivity activity = controller.get(); NativeUi ui = ui(activity); List<NativeFilesTest.Pending> reads = new ArrayList<>();
            NativeFileModel model = new NativeFileModel("p"); NativeFileBrowser browser = browser(activity, model, reads); browser.start();
            assertEquals(1, reads.size()); reads.remove(0).result.done(null, new java.io.IOException("Directory unavailable with a long reason that needs several natural lines"));
            model.truncated = true; browser.uploadStatus("Upload failed with a long original message that must not be clipped", true); frames(activity, null);
            assertEquals(3, browser.notices.getChildCount()); TextView upload = (TextView) browser.notices.getChildAt(0), retry = (TextView) browser.notices.getChildAt(1), truncated = (TextView) browser.notices.getChildAt(2);
            Object uploadBuffer = upload.getText(); int scope = model.scope;
            for (int mode = 0; mode < MODES.length; mode++) for (int density = 0; density < DENSITIES.length; density++) {
                activity.selectTypography(MODES[mode]); activity.updateAppearance("layout", new JSONObject().put("density", DENSITIES[density])); frames(activity, null);
                assertSame(upload, browser.notices.getChildAt(0)); assertSame(retry, browser.notices.getChildAt(1)); assertSame(truncated, browser.notices.getChildAt(2)); assertSame(uploadBuffer, upload.getText());
                for (TextView notice : List.of(upload, retry, truncated)) {
                    metrics(notice, SECONDARY[mode], 400); assertEquals(ui.dp(14), notice.getPaddingLeft()); assertEquals(ui.dp(9 * SPACING[density]), notice.getPaddingTop());
                    assertEquals(View.ACCESSIBILITY_LIVE_REGION_POLITE, notice.getAccessibilityLiveRegion());
                    Rect visible = new Rect(); assertTrue(notice.getGlobalVisibleRect(visible)); assertEquals(notice.getHeight(), visible.height());
                }
                assertEquals(ui.error, upload.getCurrentTextColor()); assertEquals(ui.noticeText, retry.getCurrentTextColor()); assertEquals(ui.noticeText, truncated.getCurrentTextColor());
                assertTrue(retry.isFocusable()); assertTrue(retry.isClickable()); assertEquals(scope, model.scope); assertTrue(reads.isEmpty());
            }
            String originalError = model.error;
            for (String locale : new String[] {"zh-CN", "ja", "en"}) {
                language(activity, locale, null);
                assertEquals(originalError + "  " + NativeText.translate("Retry", locale), retry.getText().toString());
                assertSame(retry, browser.notices.getChildAt(1)); assertSame(uploadBuffer, upload.getText());
                assertEquals(originalError, model.error); assertEquals(scope, model.scope); assertTrue(reads.isEmpty());
            }
            // The paused Activity remains in touch mode; allow this keyboard-focus probe explicitly.
            retry.setFocusableInTouchMode(true); assertTrue(retry.requestFocus()); retry.performClick(); assertEquals(1, reads.size()); reads.remove(0).result.done(new JSONObject("{entries:[]}"), null);
            browser.uploadStatus("Uploaded", false); frames(activity, null); TextView success = text(browser.notices, "Uploaded"); metrics(success, 15, 400); assertEquals(ui.muted, success.getCurrentTextColor());
            browser.deactivate(); host(activity).removeView(browser);
            NativeFileModel session = new NativeFileModel("p", "c"); session.workspaceError = "Access denied";
            NativeFileBrowser unavailable = browser(activity, session, reads); TextView denied = text(unavailable.notices, "Access denied  Retry"); metrics(denied, 15, 400);
            activity.selectTypography("small"); frames(activity, null); metrics(denied, 12, 400);
            for (String locale : new String[] {"zh-CN", "ja", "en"}) {
                language(activity, locale, null);
                assertEquals("Access denied  " + NativeText.translate("Retry", locale), denied.getText().toString());
                assertSame(denied, unavailable.notices.getChildAt(0)); assertEquals("Access denied", session.workspaceError); assertTrue(reads.isEmpty());
            }
            denied.setFocusableInTouchMode(true); assertTrue(denied.requestFocus()); denied.performClick();
            assertEquals(1, reads.size()); assertTrue(reads.get(0).path.endsWith("/workspace")); unavailable.deactivate(); host(activity).removeView(unavailable); reads.clear();
            NativeFileBrowser noProject = browser(activity, new NativeFileModel(""), reads); noProject.start();
            TextView empty = noProject.empty; metrics(empty, 12, 400); assertEquals(View.VISIBLE, empty.getVisibility()); assertEquals(View.GONE, noProject.panelTabs.getVisibility());
            activity.selectTypography("large"); frames(activity, null); metrics(empty, 15, 400); assertSame(empty, noProject.empty); assertTrue(reads.isEmpty()); noProject.deactivate();
        }
    }
}
