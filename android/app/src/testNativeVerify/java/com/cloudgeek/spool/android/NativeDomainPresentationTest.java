package com.cloudgeek.spool.android;

import static org.junit.Assert.*;

import android.app.Dialog;
import android.content.Intent;
import android.graphics.Bitmap;
import android.graphics.Canvas;
import android.os.Looper;
import android.text.Editable;
import android.text.Spanned;
import android.util.TypedValue;
import android.view.View;
import android.view.ViewGroup;
import android.widget.EditText;
import android.widget.LinearLayout;
import android.widget.TextView;
import java.io.File;
import java.util.ArrayList;
import java.util.List;
import java.util.Map;
import org.json.JSONArray;
import org.json.JSONObject;
import org.junit.Rule;
import org.junit.Test;
import org.junit.rules.TemporaryFolder;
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
public class NativeDomainPresentationTest {
    @Rule public final TemporaryFolder tmp = new TemporaryFolder();
    private ActivityController<NativeVisualProbeActivity> scene() {
        Intent intent = new Intent(RuntimeEnvironment.getApplication(), NativeVisualProbeActivity.class)
                .putExtra("screen", "chat-roles").putExtra("locale", "en");
        return Robolectric.buildActivity(NativeVisualProbeActivity.class, intent).setup();
    }
    private NativeUi ui(NativeVisualProbeActivity activity) { return ReflectionHelpers.getField(activity, "ui"); }
    private void frames(Dialog dialog, int width) {
        dialog.getWindow().setLayout(width, 800);
        frames(dialog.getWindow().getDecorView(), width);
    }
    private void frames(View root, int width) {
        for (int i = 0; i < 6; i++) {
            root.measure(View.MeasureSpec.makeMeasureSpec(width, View.MeasureSpec.EXACTLY), View.MeasureSpec.makeMeasureSpec(800, View.MeasureSpec.EXACTLY));
            root.layout(0, 0, width, 800); root.getViewTreeObserver().dispatchOnPreDraw();
            Shadows.shadowOf(Looper.getMainLooper()).idle();
        }
    }
    private TextView text(View root, String value) {
        if (root instanceof TextView && value.contentEquals(((TextView) root).getText())) return (TextView) root;
        if (root instanceof ViewGroup) for (int i = 0; i < ((ViewGroup) root).getChildCount(); i++) {
            TextView found = text(((ViewGroup) root).getChildAt(i), value); if (found != null) return found;
        }
        return null;
    }
    private View control(View root, String label) {
        if (root.getContentDescription() != null && label.contentEquals(root.getContentDescription())) return root;
        if (root instanceof ViewGroup) for (int i = 0; i < ((ViewGroup) root).getChildCount(); i++) {
            View found = control(((ViewGroup) root).getChildAt(i), label); if (found != null) return found;
        }
        return null;
    }
    private <T> T first(View root, Class<T> type) {
        if (type.isInstance(root)) return type.cast(root);
        if (root instanceof ViewGroup) for (int i = 0; i < ((ViewGroup) root).getChildCount(); i++) {
            T found = first(((ViewGroup) root).getChildAt(i), type); if (found != null) return found;
        }
        return null;
    }
    private void role(TextView view, String role, String mode) {
        assertNotNull(view);
        NativeTypography.TextStyle style = NativeTypography.resolve(role, mode, role.equals("text.input"), null);
        float pixels = TypedValue.applyDimension(TypedValue.COMPLEX_UNIT_SP, style.fontSizeSp, view.getResources().getDisplayMetrics());
        assertEquals(pixels, view.getPaint().getTextSize(), .01f);
        assertNotNull(view.getLayout());
        assertTrue("Text must fit its real bounds: " + view.getText(), view.getLayout().getHeight() + view.getCompoundPaddingTop() + view.getCompoundPaddingBottom() <= view.getHeight() + 2);
    }
    private void painted(TextView view) {
        Bitmap bitmap = Bitmap.createBitmap(view.getWidth(), view.getHeight(), Bitmap.Config.ARGB_8888);
        try {
            view.draw(new Canvas(bitmap)); boolean ink = false;
            for (int y = 0; y < bitmap.getHeight() && !ink; y++) for (int x = 0; x < bitmap.getWidth(); x++)
                if (bitmap.getPixel(x, y) == view.getCurrentTextColor()) { ink = true; break; }
            assertTrue("Real glyphs must paint", ink);
        } finally { bitmap.recycle(); }
    }
    private JSONObject board() throws Exception {
        return new JSONObject().put("can_edit", true).put("can_create", true).put("collections", new JSONArray()).put("views", new JSONArray())
                .put("items", new JSONArray().put(new JSONObject().put("id", "thread").put("number", 12).put("title", "Review 界面 output")
                        .put("status", "draft").put("priority", "P1").put("assignee", "owner").put("labels", new JSONArray().put("delivery"))));
    }
    @Test public void platformAlertTitleMessageAndButtonsUpdateInPlaceWithoutReplayingActions() throws Exception {
        try (var controller = scene()) {
            var activity = controller.get(); List<String> actions = new ArrayList<>();
            android.app.AlertDialog dialog = new android.app.AlertDialog.Builder(activity)
                    .setTitle("Confirmation 日本語").setMessage("Review this draft")
                    .setPositiveButton("Apply", (ignored, which) -> actions.add("apply"))
                    .setNegativeButton("Cancel", (ignored, which) -> actions.add("cancel")).create();
            dialog.show(); NativeDomainPresentation owner = NativeDomainPresentation.alert(ui(activity), dialog);
            try {
                frames(dialog, 420); View root = dialog.getWindow().getDecorView();
                TextView title = text(root, "Confirmation 日本語"), message = dialog.findViewById(android.R.id.message);
                var apply = dialog.getButton(Dialog.BUTTON_POSITIVE);
                for (String mode : NativeTypography.modes()) {
                    activity.selectTypography(mode); frames(dialog, 420);
                    role(title, "text.heading.md", mode); role(message, "text.secondary", mode); role(apply, "text.ui", mode);
                    assertSame(title, text(root, "Confirmation 日本語"));
                    assertSame(message, dialog.findViewById(android.R.id.message));
                    assertSame(apply, dialog.getButton(Dialog.BUTTON_POSITIVE));
                    assertTrue(dialog.isShowing()); assertTrue(actions.isEmpty());
                }
                apply.performClick(); Shadows.shadowOf(Looper.getMainLooper()).idle();
                assertEquals(List.of("apply"), actions);
            } finally { owner.close(); dialog.dismiss(); }
        }
    }

    @Test public void boardCardsPagerAndTableUpdateInPlaceWithoutReadsOrSelectionChanges() throws Exception {
        try (var controller = scene()) {
            var activity = controller.get(); List<String> reads = new ArrayList<>(); JSONObject data = board();
            NativeKanbanWorkspace window = new NativeKanbanWorkspace(ui(activity), "p", "owner", "Project 日本語", (path, done) -> {
                reads.add(path); done.done(path.equals("/api/profiles") ? new JSONObject() : data, null);
            }, (path, value, done) -> fail("Presentation must not write"));
            window.show();
            try {
                frames(window, 600); View root = window.getWindow().getDecorView();
                NativeKanbanPager pager = first(root, NativeKanbanPager.class); TextView title = text(root, "#12 Review 界面 output");
                TextView priority = text(root, "P1"); View card = (View) title.getParent(); int left = card.getPaddingLeft(), count = reads.size();
                for (String mode : NativeTypography.modes()) {
                    activity.selectTypography(mode); frames(window, 600);
                    role(title, "text.label", mode); role(priority, "text.meta", mode); painted(title);
                    assertSame(pager, first(root, NativeKanbanPager.class)); assertSame(title, text(root, "#12 Review 界面 output"));
                    assertEquals("draft", window.navigationState().getString("kanban_group")); assertEquals(count, reads.size());
                }
                for (String density : new String[] {"compact", "normal", "comfortable"}) {
                    activity.updateAppearance("layout", new JSONObject().put("density", density)); frames(window, 600);
                    assertEquals(Math.round(13 * NativeTypography.densitySpacing(density)), card.getPaddingTop());
                    assertEquals(left, card.getPaddingLeft()); assertSame(pager, first(root, NativeKanbanPager.class));
                }
                control(root, "Table").performClick(); frames(window, 600);
                assertNull(first(root, NativeKanbanPager.class)); TextView tableTitle = text(root, "#12 Review 界面 output");
                activity.selectTypography("small"); frames(window, 600); role(tableTitle, "text.ui", "small");
                assertEquals("table", window.navigationState().getString("view")); assertEquals(count, reads.size());
            } finally { window.dismiss(); }
            NativeDomainPresentation presentation = ReflectionHelpers.getField(window, "presentation");
            assertTrue(((Map<?, ?>) ReflectionHelpers.getField(presentation, "ids")).isEmpty());
        }
    }
    @Test public void boardFormKeepsEditableCompositionAndOpenSelectorDuringTypographyUpdates() throws Exception {
        try (var controller = scene()) {
            var activity = controller.get(); List<String> reads = new ArrayList<>(); JSONObject data = board();
            NativeKanbanWorkspace window = new NativeKanbanWorkspace(ui(activity), "p", "owner", "Project", (path, done) -> { reads.add(path); done.done(data, null); },
                    (path, value, done) -> fail("Presentation must not save"));
            window.show();
            try {
                frames(window, 600); View root = window.getWindow().getDecorView(); control(root, "Add thread").performClick(); frames(window, 600);
                EditText input = first(root, EditText.class); input.setText("未提交 draft 日本語"); input.setSelection(2, 7); assertTrue(input.requestFocus());
                Editable original = input.getText(); Object composing = new Object(); original.setSpan(composing, 3, 6, Spanned.SPAN_COMPOSING | Spanned.SPAN_EXCLUSIVE_EXCLUSIVE);
                NativeSelect select = first(root, NativeSelect.class); select.performClick(); Shadows.shadowOf(Looper.getMainLooper()).idle();
                NativePopover menu = window.presentationUi().activePopover; assertNotNull(menu); int count = reads.size();
                for (String mode : NativeTypography.modes()) {
                    activity.selectTypography(mode); frames(window, 600); role(input, "text.input", mode);
                    assertSame(original, input.getText()); assertEquals(2, input.getSelectionStart()); assertEquals(7, input.getSelectionEnd());
                    assertEquals(3, original.getSpanStart(composing)); assertEquals(6, original.getSpanEnd(composing));
                    assertSame(menu, window.presentationUi().activePopover); assertTrue(menu.isShowing()); assertEquals(count, reads.size());
                    role(first(menu.content, TextView.class), "text.ui", mode);
                }
                assertTrue(window.isShowing()); menu.dismiss(); assertSame(input, first(root, EditText.class));
            } finally { window.dismiss(); }
        }
    }
    @Test public void appearanceWindowKeepsThemeChoiceAndLanguageMenuWithoutRecreatingItsModal() throws Exception {
        try (var controller = scene()) {
            var activity = controller.get(); List<String> writes = new ArrayList<>();
            NativeSettings window = new NativeSettings(ui(activity), "system", "en", "1.2.3", (theme, language) -> writes.add(theme + language), () -> {});
            window.show();
            try {
                frames(window, 600); var content = window.content; var modal = window.modal; NativeSelect select = content.appearance.language;
                assertNotNull(content.personalization);
                select.performClick(); Shadows.shadowOf(Looper.getMainLooper()).idle(); NativePopover menu = window.presentationUi().activePopover; assertNotNull(menu);
                for (String mode : NativeTypography.modes()) {
                    activity.selectTypography(mode); frames(window, 600); role(content.title, "text.heading.md", mode);
                    role(text(content.appearance, "Theme"), "text.label", mode); role(first(select, TextView.class), "text.ui", mode);
                    role(text(menu.content, "日本語"), "text.ui", mode); assertSame(modal, window.modal); assertSame(content, window.content);
                    assertSame(menu, window.presentationUi().activePopover); assertTrue(content.appearance.themes.getChildAt(2).isSelected()); assertTrue(writes.isEmpty());
                }
                for (String density : new String[] {"compact", "normal", "comfortable"}) {
                    activity.updateAppearance("layout", new JSONObject().put("density", density)); frames(window, 600);
                    assertEquals(Math.round(25 * NativeTypography.densitySpacing(density)), content.getPaddingTop());
                    assertEquals(25, content.getPaddingLeft()); assertSame(menu, window.presentationUi().activePopover);
                }
                // P5 设置将版本行推到屏外；关闭菜单后真实滚动到页尾，验证延迟字阶消费。
                menu.dismiss();
                var viewport = (android.widget.ScrollView) content.getParent();
                TextView version = content.version;
                for (String mode : NativeTypography.modes()) {
                    activity.selectTypography(mode); viewport.scrollTo(0, content.getHeight()); frames(window, 600);
                    assertTrue("Version must enter the visible settings viewport", version.getGlobalVisibleRect(new android.graphics.Rect()));
                    role(version, "text.meta", mode); assertSame(version, content.version);
                    assertSame(modal, window.modal); assertSame(content, window.content); assertTrue(writes.isEmpty());
                }
            } finally { window.dismiss(); }
        }
    }
    @Test public void serverConnectionDelegationAndUpdateLeavesRetainDraftsAndActionsWithinSettingsScope() throws Exception {
        try (var controller = scene()) {
            var activity = controller.get(); List<String> actions = new ArrayList<>();
            NativeSettings window = new NativeSettings(ui(activity), "light", "en", "test", (a, b) -> {}, () -> {}, false);
            NativeUi ui = window.presentationUi(); ServerProfiles profiles = new ServerProfiles(new ConnectionPlan("https://example.invalid", "", ConnectionMode.DIRECT));
            NativeServerSettings identity = new NativeServerSettings(ui, profiles.active(), value -> actions.add("enable"), value -> actions.add("rename"));
            NativeConnectionSettings connections = new NativeConnectionSettings(ui, profiles.active().plan, value -> actions.add("draft"), (value, mode) -> actions.add("connect"), () -> actions.add("stop"), () -> {}, () -> {});
            NativeDelegationPreferences state = new NativeDelegationPreferences(); state.values = new NativeDelegationPreferences.Values(true, false, true, false);
            var delegation = new NativeDelegationPreferences.Content(ui, state, (name, value) -> actions.add(name), () -> actions.add("retry"));
            NativeUpdateView update = new NativeUpdateView(ui, () -> actions.add("check"), () -> actions.add("download"), () -> actions.add("install"), () -> actions.add("cancel"));
            window.content.additions.addView(identity); window.content.additions.addView(connections); window.content.additions.addView(delegation); window.content.setUpdateView(update);
            window.show();
            try {
                frames(window, 600); identity.name.setText("Local draft"); identity.name.setSelection(1, 4); assertTrue(identity.name.requestFocus());
                Editable original = identity.name.getText(); int count = actions.size();
                for (String mode : NativeTypography.modes()) {
                    activity.selectTypography(mode); frames(window, 600); role(identity.name, "text.input", mode);
                    role(text(identity, "Display name (optional)"), "text.label", mode); role(connections.tabs.button("direct"), "text.ui", mode);
                    assertSame(original, identity.name.getText()); assertEquals(1, identity.name.getSelectionStart()); assertEquals(4, identity.name.getSelectionEnd());
                    assertTrue(connections.tabs.button("direct").isSelected()); assertTrue(delegation.switches.get("auto_delegate").isChecked()); assertEquals(count, actions.size());
                }
                // 屏外字段保持延迟更新，重新挂载时消费最新快照，不重建设置。
                LinearLayout host = new LinearLayout(activity); host.setOrientation(LinearLayout.VERTICAL);
                window.content.additions.removeView(delegation); window.content.additions.removeView(connections);
                host.addView(delegation); host.addView(connections);
                controller.get().setContentView(host); frames(host, 600);
                role(delegation.local, "text.ui", "large");
                assertSame(original, identity.name.getText()); assertEquals(count, actions.size());
            } finally { window.dismiss(); }
        }
    }
    @Test public void notificationSettingsRetainServerSwitchesAndStatusesAcrossDensityAndTextUpdates() throws Exception {
        try (var controller = scene()) {
            var activity = controller.get(); List<String> actions = new ArrayList<>();
            android.content.res.Resources resources = activity.getResources();
            android.content.res.Configuration original = new android.content.res.Configuration(resources.getConfiguration());
            android.content.res.Configuration scaled = new android.content.res.Configuration(original); scaled.fontScale = 1.3f;
            resources.updateConfiguration(scaled, resources.getDisplayMetrics());
            NativePushSettings window = new NativePushSettings(ui(activity), value -> actions.add("master"), (id, value) -> actions.add(id), () -> actions.add("permission"), () -> actions.add("system"), actions::add);
            var server = new NativePushSettings.Server("server", "Office 日本語", "Account", "", false, true, "Connected", "Ready", true, false);
            window.bind(new NativePushSettings.State(true, true, List.of(server))); window.show();
            try {
                frames(window, 600); var row = window.rows.get("server"); int left = row.getPaddingLeft();
                for (String mode : NativeTypography.modes()) {
                    activity.selectTypography(mode); frames(window, 600); role(row.name, "text.label", mode); role(row.state, "text.secondary", mode);
                    assertSame(row, window.rows.get("server")); assertTrue(row.toggle.isChecked()); assertEquals(new WebPalette(false).notificationCompleted, row.state.getCurrentTextColor());
                }
                for (String density : new String[] {"compact", "normal", "comfortable"}) {
                    activity.updateAppearance("layout", new JSONObject().put("density", density)); frames(window, 600);
                    assertEquals(Math.round(16 * NativeTypography.densitySpacing(density)), row.getPaddingTop()); assertEquals(left, row.getPaddingLeft());
                }
                assertTrue(actions.isEmpty()); assertEquals(1.3f, resources.getConfiguration().fontScale, .01f);
            } finally { window.dismiss(); resources.updateConfiguration(original, resources.getDisplayMetrics()); }
        }
    }
    private int lineTop(TextView text, android.widget.ScrollView viewport) {
        int[] position = new int[2], origin = new int[2];
        text.getLocationOnScreen(position); viewport.getLocationOnScreen(origin);
        return position[1] + text.getPaddingTop() - origin[1];
    }
    private int surfacePixel(View surface) {
        Bitmap bitmap = Bitmap.createBitmap(surface.getWidth(), surface.getHeight(), Bitmap.Config.ARGB_8888);
        try { surface.draw(new Canvas(bitmap)); return bitmap.getPixel(3, bitmap.getHeight() / 2); }
        finally { bitmap.recycle(); }
    }
    @Test public void domainScrollKeepsIndependentReadingAnchorsAcrossTextAndPainterSpacingChanges() throws Exception {
        try (var controller = scene()) {
            var activity = controller.get(); NativeUi parent = ui(activity); LinearLayout root = parent.column();
            NativeDomainPresentation owner = new NativeDomainPresentation(parent, root);
            android.widget.ScrollView[] panes = new android.widget.ScrollView[2];
            TextView[] anchors = new TextView[2];
            for (int pane = 0; pane < panes.length; pane++) {
                panes[pane] = NativeDomainPresentation.scroll(owner.ui); LinearLayout content = owner.ui.column();
                for (int row = 0; row < 80; row++) {
                    TextView label = owner.label("Reading row " + pane + ":" + row, "text.ui");
                    owner.padding(label, 10, 10); content.addView(label);
                    if (row == 30 + pane * 10) anchors[pane] = label;
                }
                panes[pane].addView(content); root.addView(panes[pane], new LinearLayout.LayoutParams(-1, 240));
            }
            activity.setContentView(root); frames(root, 600);
            int[] offsets = new int[2];
            for (int pane = 0; pane < panes.length; pane++) {
                panes[pane].scrollTo(0, anchors[pane].getTop() + anchors[pane].getPaddingTop());
                offsets[pane] = lineTop(anchors[pane], panes[pane]);
            }
            for (String mode : new String[] {"large", "small", "normal"}) {
                activity.selectTypography(mode);
                activity.updateAppearance("layout", new JSONObject().put("density", mode.equals("small") ? "compact" : "comfortable"));
                frames(root, 600);
                for (int pane = 0; pane < panes.length; pane++) assertEquals("Independent viewport " + pane, offsets[pane], lineTop(anchors[pane], panes[pane]), 1);
            }
            owner.close(); assertTrue(((Map<?, ?>) ReflectionHelpers.getField(owner, "scrolls")).isEmpty());
        }
    }
    @Test public void domainScrollDoesNotRestoreAnOldAnchorAfterBusinessNavigation() throws Exception {
        try (var controller = scene()) {
            var activity = controller.get(); NativeUi parent = ui(activity); LinearLayout root = parent.column();
            NativeDomainPresentation owner = new NativeDomainPresentation(parent, root);
            android.widget.ScrollView pane = NativeDomainPresentation.scroll(owner.ui); LinearLayout content = owner.ui.column();
            for (int row = 0; row < 80; row++) { TextView label = owner.label("Row " + row, "text.ui"); owner.padding(label, 10, 10); content.addView(label); }
            pane.addView(content); root.addView(pane, new LinearLayout.LayoutParams(-1, 240)); activity.setContentView(root); frames(root, 600);
            pane.scrollTo(0, 1200);
            activity.updateAppearance("layout", new JSONObject().put("density", "comfortable"));
            pane.scrollTo(0, 200); frames(root, 600);
            assertEquals(200, pane.getScrollY()); owner.close();
        }
    }
    @Test public void domainMarkdownCodeUsesInitialPreferencesAndUpdatesWithoutReplacingTheBlock() throws Exception {
        try (var controller = scene()) {
            var activity = controller.get();
            activity.selectTypography("large"); activity.updateAppearance("code", new JSONObject().put("code_size", "larger").put("code_theme", "dark"));
            NativeUi parent = ui(activity); LinearLayout root = parent.column(); NativeDomainPresentation owner = new NativeDomainPresentation(parent, root);
            root.addView(NativeMarkdown.view(owner.ui, "```go\nvar answer = 42\n```", false, value -> {})); activity.setContentView(root); frames(root, 600);
            NativeCodeBlock code = first(root, NativeCodeBlock.class); assertNotNull(code);
            assertEquals(NativeCodePresentation.sizePx(code.code, activity.appearanceSnapshot()), code.code.getTextSize(), .01f);
            assertTrue((Boolean) ReflectionHelpers.getField(code, "syntaxDark"));
            activity.selectTypography("small"); activity.updateAppearance("code", new JSONObject().put("code_size", "smaller").put("code_theme", "light")); frames(root, 600);
            assertSame(code, first(root, NativeCodeBlock.class));
            assertEquals(NativeCodePresentation.sizePx(code.code, activity.appearanceSnapshot()), code.code.getTextSize(), .01f);
            assertFalse((Boolean) ReflectionHelpers.getField(code, "syntaxDark")); assertTrue(code.code.getText().toString().contains("answer")); owner.close();
        }
    }
    @Test public void domainTitleModalRepaintsItsSurfaceTogetherWithTheDraft() throws Exception {
        try (var controller = scene()) {
            var activity = controller.get(); NativeUi parent = ui(activity); NativeDomainPresentation owner = new NativeDomainPresentation(parent, parent.column());
            NativeDialog dialog = new NativeDialog(owner.ui, "Editor", "Close"); EditText input = dialog.presentation.field("Title", false);
            input.setText("Unsubmitted draft"); dialog.body.addView(input); dialog.show();
            try {
                frames(dialog, 420); NativeSurface surface = dialog.modal.surface; Editable draft = input.getText();
                assertEquals(new WebPalette(false).elevated, surfacePixel(surface));
                activity.getIntent().putExtra("theme", "dark"); activity.appearanceSnapshot(); frames(dialog, 420);
                assertEquals(new WebPalette(true).elevated, surfacePixel(surface)); assertEquals(new WebPalette(true).text, input.getCurrentTextColor());
                assertSame(surface, dialog.modal.surface); assertSame(draft, input.getText()); assertTrue(dialog.isShowing());
            } finally { dialog.dismiss(); owner.close(); }
        }
    }
    @Test public void domainSelectMenuRepaintsSurfaceRowsAndCheckmarkWhileRemainingOpen() throws Exception {
        try (var controller = scene()) {
            var activity = controller.get(); NativeUi parent = ui(activity); LinearLayout root = parent.column(); NativeDomainPresentation owner = new NativeDomainPresentation(parent, root);
            android.widget.Button anchor = owner.button("Choose", false, () -> {}); root.addView(anchor); activity.setContentView(root); frames(root, 600);
            NativePopover menu = new NativePopover(owner.ui, 180, 8, 4); LinearLayout row = menu.selectOption("Selected", true, () -> {});
            menu.selectOption("Delete", "trash", 14, 8, owner.ui.error, () -> {}); menu.showSelect(anchor, 0, 180, 36);
            try {
                Shadows.shadowOf(Looper.getMainLooper()).idle(); NativePopupFrame frame = ReflectionHelpers.getField(menu, "frame"); frames(frame, 600);
                activity.getIntent().putExtra("theme", "dark"); activity.appearanceSnapshot(); frames(frame, 600);
                assertTrue(menu.isShowing()); assertEquals(new WebPalette(true).elevated, surfacePixel(frame.surface));
                assertEquals(new WebPalette(true).text, first(row, TextView.class).getCurrentTextColor());
                android.widget.ImageView check = first(row, android.widget.ImageView.class);
                assertEquals(new WebPalette(true).text, check.getImageTintList().getDefaultColor());
                Bitmap background = Bitmap.createBitmap(100, 50, Bitmap.Config.ARGB_8888);
                try { row.getBackground().setBounds(0, 0, 100, 50); row.getBackground().draw(new Canvas(background)); assertEquals(new WebPalette(true).controlHover, background.getPixel(50, 25)); }
                finally { background.recycle(); }
            } finally { menu.dismiss(); owner.close(); }
        }
    }
    private NativeMeetingWindow meeting(NativeVisualProbeActivity activity, NativeMeetingCapture capture, List<String> requests, String id) throws Exception {
        var scope = new NativeMeetingSpool.Scope("server", "https://example.invalid", "owner", "project");
        var auth = new NativeMeetingNetwork.Login(scope.server(), scope.origin(), scope.account(), null, "isolated", "en");
        JSONObject detail = new JSONObject().put("id", "meeting").put("title", "Review 日本語").put("status", "complete").put("can_manage", true)
                .put("created_at", 1000).put("speakers", new JSONObject().put("one", "Speaker"))
                .put("segments", new JSONArray().put(new JSONObject().put("id", "segment").put("speaker", "one").put("start_ms", 0).put("end_ms", 1000).put("text", "Transcript 日本語 body")));
        return new NativeMeetingWindow(ui(activity), scope, capture, "Project", () -> auth, Runnable::run,
                (title, failed) -> fail("Presentation must not start recording"), value -> fail("Presentation must not open chat"), id, (login, owner) -> new NativeMeetingApi() {
                    public void verify() {} public void close() {}
                    public JSONObject request(String meeting, String action, JSONObject body) throws Exception {
                        requests.add(action); assertEquals("read", action);
                        return meeting.isEmpty() ? new JSONObject().put("can_record", true).put("meetings", new JSONArray().put(detail)) : detail;
                    }
                });
    }
    @Test public void meetingTranscriptAndTitleModalPreserveSearchDraftSelectionAndRequestCount() throws Exception {
        try (var controller = scene()) {
            var activity = controller.get(); NativeMeetingCapture capture = new NativeMeetingCapture(activity, new NativeMeetingSpool(tmp.newFolder()));
            List<String> requests = new ArrayList<>(); NativeMeetingWindow window = meeting(activity, capture, requests, "meeting"); window.show();
            try {
                frames(window, 600); View root = window.getWindow().getDecorView(); EditText search = first(root, EditText.class);
                search.setText("Transcript"); search.setSelection(1, 4); assertTrue(search.requestFocus()); Editable original = search.getText();
                Object composing = new Object(); original.setSpan(composing, 2, 5, Spanned.SPAN_COMPOSING | Spanned.SPAN_EXCLUSIVE_EXCLUSIVE); int count = requests.size();
                TextView paragraph = text(root, "Transcript 日本語 body");
                for (String mode : NativeTypography.modes()) {
                    activity.selectTypography(mode); frames(window, 600); role(search, "text.input", mode); role(paragraph, "text.body", mode); painted(paragraph);
                    assertSame(original, search.getText()); assertEquals(1, search.getSelectionStart()); assertEquals(4, search.getSelectionEnd());
                    assertEquals(2, original.getSpanStart(composing)); assertSame(paragraph, text(root, "Transcript 日本語 body")); assertEquals(count, requests.size());
                }
                control(root, "Edit title").performClick(); Shadows.shadowOf(Looper.getMainLooper()).idle();
                NativeDialog editor = ReflectionHelpers.getField(window, "titleEditor"); assertNotNull(editor); frames(editor, 420);
                EditText title = first(editor.body, EditText.class); title.setText("Unsubmitted title"); title.setSelection(2, 6); Editable draft = title.getText();
                activity.selectTypography("small"); frames(editor, 420); role(title, "text.input", "small");
                assertSame(editor, ReflectionHelpers.getField(window, "titleEditor")); assertSame(draft, title.getText()); assertEquals(2, title.getSelectionStart());
                assertNotSame(editor.presentation.runtime, NativeDomainPresentation.find(window.presentationUi()).runtime); assertEquals(count, requests.size());
                editor.dismiss(); assertTrue(window.isShowing());
            } finally { window.dismiss(); ReflectionHelpers.setField(capture, "active", null); }
        }
    }
    @Test public void meetingPausedCaptureAndArchiveRemainTheSameWithoutIOOrRecordingControlsBeingReplayed() throws Exception {
        try (var controller = scene()) {
            var activity = controller.get(); NativeMeetingCapture capture = new NativeMeetingCapture(activity, new NativeMeetingSpool(tmp.newFolder()));
            var scope = new NativeMeetingSpool.Scope("server", "https://example.invalid", "owner", "project");
            var take = new NativeMeetingCapture.Take(scope, "Review 日本語", "Project", "en"); take.mode = NativeMeetingCapture.Mode.PAUSED;
            ReflectionHelpers.setField(capture, "active", take); List<String> requests = new ArrayList<>(); NativeMeetingWindow window = meeting(activity, capture, requests, ""); window.show();
            try {
                frames(window, 600); View root = window.getWindow().getDecorView(); var state = capture.snapshot();
                NativeMeetingWaveform meter = first(root, NativeMeetingWaveform.class); assertNotNull(meter); TextView paused = text(root, "Paused"); int count = requests.size();
                for (String mode : NativeTypography.modes()) {
                    activity.selectTypography(mode); activity.updateAppearance("layout", new JSONObject().put("density", "compact")); frames(window, 600);
                    role(paused, "text.heading.sm", mode); assertSame(meter, first(root, NativeMeetingWaveform.class)); assertEquals(state, capture.snapshot()); assertEquals(count, requests.size());
                    assertNotNull(text(root, "Resume recording")); assertNotNull(text(root, "Stop recording"));
                }
                activity.updateAppearance("accessibility", new JSONObject().put("motion", "reduce")); frames(window, 600);
                control(root, "Meeting archive").performClick(); frames(window, 600); NativeDrawer archive = first(root, NativeDrawer.class); assertNotNull(archive);
                TextView title = text(archive, "Review 日本語"); role(title, "text.heading.sm", "large"); assertEquals(state, capture.snapshot());
            } finally { window.dismiss(); ReflectionHelpers.setField(capture, "active", null); }
        }
    }
}
