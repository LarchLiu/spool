package com.cloudgeek.spool.android;

import static org.junit.Assert.*;

import android.content.Intent;
import android.content.res.Configuration;
import android.os.Looper;
import android.text.Editable;
import android.text.Spanned;
import android.util.DisplayMetrics;
import android.util.TypedValue;
import android.view.View;
import android.view.ViewGroup;
import android.widget.Button;
import android.widget.LinearLayout;
import android.widget.TextView;
import java.nio.charset.StandardCharsets;
import java.util.ArrayList;
import java.util.List;
import java.util.Map;
import java.util.concurrent.atomic.AtomicInteger;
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
public class NativeRemainingShellPresentationTest {
    private ActivityController<NativeVisualProbeActivity> scene() { return scene(false); }
    private ActivityController<NativeVisualProbeActivity> scene(boolean retainChatScope) {
        Intent intent = new Intent(RuntimeEnvironment.getApplication(), NativeVisualProbeActivity.class)
                .putExtra("screen", "chat-roles").putExtra("locale", "en");
        var controller = Robolectric.buildActivity(NativeVisualProbeActivity.class, intent).setup();
        if (!retainChatScope) host(controller.get()).removeAllViews();
        return controller;
    }
    private NativeUi ui(NativeVisualProbeActivity activity) { return ReflectionHelpers.getField(activity, "ui"); }
    private ViewGroup host(NativeVisualProbeActivity activity) { return activity.findViewById(android.R.id.content); }
    private void mount(NativeVisualProbeActivity activity, View view) {
        host(activity).addView(view, new ViewGroup.LayoutParams(-1, -1)); frames(activity);
    }
    private void frames(NativeVisualProbeActivity activity) { frames(activity, 800); }
    private void frames(NativeVisualProbeActivity activity, int height) {
        View root = host(activity);
        for (int i = 0; i < 6; i++) {
            root.measure(View.MeasureSpec.makeMeasureSpec(360, View.MeasureSpec.EXACTLY), View.MeasureSpec.makeMeasureSpec(height, View.MeasureSpec.EXACTLY));
            root.layout(0, 0, 360, height); root.getViewTreeObserver().dispatchOnPreDraw();
            Shadows.shadowOf(Looper.getMainLooper()).idle();
        }
    }
    private void update(NativeVisualProbeActivity activity, String mode, String density) throws Exception {
        activity.selectTypography(mode);
        activity.updateAppearance("layout", new JSONObject().put("density", density));
        frames(activity);
    }
    private void theme(NativeVisualProbeActivity activity, boolean dark) {
        activity.getIntent().putExtra("theme", dark ? "dark" : "light");
        ReflectionHelpers.callInstanceMethod(activity, "refreshAppearance"); frames(activity);
    }
    private void language(NativeVisualProbeActivity activity, String locale) {
        NativeUi source = ui(activity); source.refreshPresentation(source.dark, locale);
        activity.appearanceSnapshot(); frames(activity);
    }
    private void role(TextView view, String role, String mode) {
        assertNotNull(view);
        var style = NativeTypography.resolve(role, mode, role.equals("text.input"), null);
        float pixels = TypedValue.applyDimension(TypedValue.COMPLEX_UNIT_SP, style.fontSizeSp, view.getResources().getDisplayMetrics());
        assertEquals(pixels, view.getPaint().getTextSize(), .01f);
        assertNotNull(view.getLayout());
        assertTrue("Real text bounds must contain " + view.getText(), view.getHeight() + 2 >= view.getLayout().getHeight() + view.getCompoundPaddingTop() + view.getCompoundPaddingBottom());
    }
    private void dotCenter(Button tab, NativeServerTabs.Dot dot) {
        android.graphics.Bitmap bitmap = android.graphics.Bitmap.createBitmap(tab.getWidth(), tab.getHeight(), android.graphics.Bitmap.Config.ARGB_8888);
        try {
            tab.draw(new android.graphics.Canvas(bitmap));
            float x = tab.getCompoundPaddingLeft() + tab.getLayout().getPrimaryHorizontal(0);
            int left = Math.max(0, (int) Math.floor(x)), right = Math.min(tab.getWidth(), (int) Math.ceil(x + dot.size));
            int top = bitmap.getHeight(), bottom = -1;
            for (int y = 0; y < bitmap.getHeight(); y++) for (int column = left; column < right; column++) {
                if (bitmap.getPixel(column, y) == dot.color) { top = Math.min(top, y); bottom = Math.max(bottom, y); }
            }
            assertTrue("Original status dot must paint in its own span region", bottom >= top);
            android.graphics.Paint.FontMetrics metrics = tab.getPaint().getFontMetrics();
            assertEquals("Optical label centering must not translate the original status span",
                    tab.getBaseline() + (metrics.ascent + metrics.descent) / 2f, (top + bottom + 1) / 2f, 1f);
        } finally { bitmap.recycle(); }
    }
    private TextView text(View root, String value) {
        if (root instanceof TextView && value.contentEquals(((TextView) root).getText())) return (TextView) root;
        if (root instanceof ViewGroup group) for (int i = 0; i < group.getChildCount(); i++) {
            TextView found = text(group.getChildAt(i), value); if (found != null) return found;
        }
        return null;
    }
    private View control(View root, String value) {
        if (value.contentEquals(root.getContentDescription() == null ? "" : root.getContentDescription())) return root;
        if (root instanceof ViewGroup group) for (int i = 0; i < group.getChildCount(); i++) {
            View found = control(group.getChildAt(i), value); if (found != null) return found;
        }
        return null;
    }

    @Test public void loginFormIsVisibleOnEntryAndReachableWithAShortViewport() {
        try (var controller = scene()) {
            var activity = controller.get(); AtomicInteger submissions = new AtomicInteger();
            for (String locale : new String[] {"en", "zh-CN"}) {
                host(activity).removeAllViews(); ui(activity).refreshPresentation(false, locale);
                NativeLogin login = new NativeLogin(ui(activity), "", false, submissions::incrementAndGet, () -> {});
                mount(activity, login);
                android.graphics.Rect visible = new android.graphics.Rect();
                assertTrue("进入登录页时应显示表单标题：story=" + login.story.getHeight() + ", panel=" + login.panel.getTop()
                        + ", form=" + login.form.getTop() + ", heading=" + login.heading.getTop() + ", scroll=" + login.getChildAt(0).getScrollY(),
                        login.heading.getGlobalVisibleRect(visible));
                assertEquals(login.heading.getHeight(), visible.height());
                assertTrue("进入登录页时应显示用户名输入框", login.username.getGlobalVisibleRect(visible));
                assertEquals(login.username.getHeight(), visible.height());
                login.username.setText("owner"); login.password.setText("draft password");
                frames(activity, 480);
                var viewport = (android.widget.ScrollView) login.getChildAt(0);
                viewport.scrollTo(0, viewport.getChildAt(0).getHeight()); frames(activity, 480);
                assertTrue("短视口中应能滚动到密码输入框", login.password.getGlobalVisibleRect(visible));
                assertEquals(login.password.getHeight(), visible.height());
                assertTrue("短视口中应能滚动到登录按钮", login.submit.getGlobalVisibleRect(visible));
                assertEquals(login.submit.getHeight(), visible.height());
                assertEquals("owner", login.username.getText().toString());
                assertEquals("draft password", login.password.getText().toString());
                login.submit.performClick();
            }
            assertEquals(2, submissions.get());
        }
    }

    @Test public void loginUsesIndependentSPAndNaturalBoundsWithoutReplacingDraftsOrSubmitting() throws Exception {
        try (var controller = scene()) {
            var activity = controller.get(); AtomicInteger submissions = new AtomicInteger();
            NativeLogin login = new NativeLogin(ui(activity), "Account unavailable", false, submissions::incrementAndGet, () -> {});
            mount(activity, login); assertNull(login.presentation.ui.chatPresentation);
            login.username.setText("未提交 draft 日本語"); login.username.requestFocus(); login.username.setSelection(2, 7);
            Editable original = login.username.getText(); Object composing = new Object();
            original.setSpan(composing, 3, 6, Spanned.SPAN_COMPOSING | Spanned.SPAN_EXCLUSIVE_EXCLUSIVE);
            login.password.setText("secret draft"); Editable password = login.password.getText();
            Configuration old = new Configuration(login.getResources().getConfiguration());
            DisplayMetrics metrics = new DisplayMetrics(); metrics.setTo(login.getResources().getDisplayMetrics());
            try {
                Configuration scaled = new Configuration(old); scaled.fontScale = 1.3f;
                login.getResources().updateConfiguration(scaled, metrics);
                for (String mode : NativeTypography.modes()) for (String density : new String[] {"compact", "normal", "comfortable"}) {
                    update(activity, mode, density);
                    role(login.username, "text.input", mode); role(login.password, "text.input", mode);
                    role(login.heading, "text.heading.lg", mode); role(login.description, "text.secondary", mode); role(login.submit, "text.ui", mode);
                    assertSame(original, login.username.getText()); assertSame(password, login.password.getText());
                    assertEquals(2, login.username.getSelectionStart()); assertEquals(7, login.username.getSelectionEnd());
                    assertEquals(3, original.getSpanStart(composing)); assertEquals(6, original.getSpanEnd(composing));
                    assertTrue(login.username.hasFocus()); assertEquals(0, submissions.get());
                    assertEquals(ui(activity).dp(35 * NativeTypography.densitySpacing(density)), login.panel.getPaddingTop());
                    assertTrue(login.story.getHeight() >= login.headline.getBottom() + login.story.getPaddingBottom());
                }
                login.submit.performClick(); assertEquals(1, submissions.get());
            } finally { login.getResources().updateConfiguration(old, metrics); }
        }
    }

    @Test public void serverTabsKeepSelectionStatusSpansInsetAndActionsWithNaturalTargets() throws Exception {
        try (var controller = scene()) {
            var activity = controller.get(); ServerProfiles profiles = new ServerProfiles(new ConnectionPlan("https://example.invalid", "", ConnectionMode.DIRECT));
            ServerProfiles.Server home = profiles.active(), other = profiles.add("Main checkout");
            other.plan = new ConnectionPlan("https://second.invalid", "", ConnectionMode.DIRECT);
            String target = "b".repeat(52); profiles.trustedProfile(other, home, target, "a".repeat(43)).enabled = true;
            List<NativeFederation.Tab> trusted = NativeFederation.tabs(profiles, home, List.of(new NativeFederation.Target(target, "Main checkout", other.plan.direct)));
            profiles.selected = home.id; List<String> actions = new ArrayList<>();
            NativeServerTabs tabs = new NativeServerTabs(ui(activity), profiles, Map.of(), actions::add, true, () -> actions.add("add"), trusted);
            LinearLayout root = new LinearLayout(activity); root.setOrientation(LinearLayout.VERTICAL);
            root.addView(tabs, new LinearLayout.LayoutParams(-1, -2)); mount(activity, root);
            Button first = tabs.button(profiles.entries.get(0).id), second = tabs.button(profiles.entries.get(1).id);
            CharSequence label = first.getText(); NativeServerTabs.Dot dot = ((Spanned) label).getSpans(0, 1, NativeServerTabs.Dot.class)[0];
            NativeServerTabs.Link link = ((Spanned) tabs.button(trusted.get(0).key()).getText()).getSpans(0, 1, NativeServerTabs.Link.class)[0];
            int left = first.getPaddingLeft();
            for (String mode : NativeTypography.modes()) for (String density : new String[] {"compact", "normal", "comfortable"}) {
                update(activity, mode, density); role(first, "text.ui", mode); role(second, "text.ui", mode);
                assertSame(first, tabs.button(profiles.entries.get(0).id)); assertSame(label, first.getText());
                assertSame(dot, ((Spanned) first.getText()).getSpans(0, 1, NativeServerTabs.Dot.class)[0]);
                dotCenter(first, dot);
                assertTrue(first.isSelected()); assertFalse(second.isSelected()); assertTrue(actions.isEmpty());
                assertEquals(left, first.getPaddingLeft()); assertTrue(first.getHeight() >= ui(activity).dp(32));
                assertEquals(ui(activity).dp(6 * NativeTypography.densitySpacing(density)), first.getPaddingTop());
            }
            for (boolean dark : new boolean[] {true, false}) {
                theme(activity, dark); assertEquals(new WebPalette(dark).muted, dot.color); assertEquals(new WebPalette(dark).muted, link.color);
                dotCenter(first, dot);
                assertSame(label, first.getText()); assertTrue(first.isSelected()); assertTrue(actions.isEmpty());
            }
            theme(activity, true);
            assertEquals(NativeAppearancePreferences.Update.SAVED, activity.updateAppearance("accessibility", new JSONObject().put("contrast", "more"))); frames(activity);
            assertEquals(new WebPalette(true).text, second.getCurrentTextColor());
            assertEquals(new WebPalette(true).thumb, first.getCurrentTextColor());
            assertSame(label, first.getText()); assertTrue(first.isSelected()); assertTrue(actions.isEmpty());
            assertEquals(NativeAppearancePreferences.Update.SAVED, activity.updateAppearance("accessibility", new JSONObject().put("contrast", "system"))); frames(activity);
            assertEquals(new WebPalette(true).muted, second.getCurrentTextColor());
            assertEquals(new WebPalette(true).thumb, first.getCurrentTextColor());
            for (String locale : new String[] {"zh-CN", "ja", "en"}) {
                language(activity, locale);
                String description = "Main checkout, " + NativeText.translate("Disconnected", locale);
                assertEquals(description, second.getContentDescription().toString()); assertEquals(description, second.getTooltipText().toString());
                assertEquals("\ufffcMain checkout", second.getText().toString()); assertSame(label, first.getText());
                assertSame(dot, ((Spanned) first.getText()).getSpans(0, 1, NativeServerTabs.Dot.class)[0]);
                assertTrue(first.isSelected()); assertFalse(second.isSelected()); assertTrue(actions.isEmpty()); dotCenter(first, dot);
                Button trustedTab = tabs.button(trusted.get(0).key());
                assertTrue(trustedTab.getContentDescription().toString().contains("Main checkout"));
                assertEquals(trustedTab.getContentDescription().toString(), trustedTab.getTooltipText().toString());
                assertTrue(trustedTab.getContentDescription().toString().endsWith(NativeText.translate("Trusted server", locale)));
            }
            second.performClick(); tabs.add.performClick(); assertEquals(List.of(profiles.entries.get(1).id, "add"), actions);
        }
    }

    @Test public void connectionAndInformationKeepProductDescriptionsAndRawDraftsAcrossLanguages() throws Exception {
        try (var controller = scene()) {
            var activity = controller.get(); LinearLayout root = ui(activity).column();
            try (var presentation = new NativeDomainPresentation(ui(activity), root)) {
                NativeUi shell = presentation.ui; AtomicInteger actions = new AtomicInteger(), reads = new AtomicInteger();
                NativeConnectionSettings settings = new NativeConnectionSettings(shell,
                        new ConnectionPlan("https://example.invalid", "", ConnectionMode.DIRECT), plan -> actions.incrementAndGet(),
                        (plan, mode) -> actions.incrementAndGet(), actions::incrementAndGet, actions::incrementAndGet, actions::incrementAndGet);
                root.addView(settings, new LinearLayout.LayoutParams(-1, -2));
                NativeInfo information = new NativeInfo(shell, new String("Main checkout"), () -> { reads.incrementAndGet(); return "Main checkout"; });
                root.addView(information.button); mount(activity, root);
                settings.bind(ConnectionMode.DIRECT, true, true, false, false, Map.of(ConnectionMode.DIRECT, "Main checkout"), "Main checkout");
                var input = settings.input(ConnectionMode.DIRECT); input.setSelection(2, 7); Editable draft = input.getText();
                Button tab = settings.tabs.button(ConnectionMode.DIRECT.value); Spanned status = (Spanned) tab.getText();
                NativeServerTabs.Dot dot = status.getSpans(0, 1, NativeServerTabs.Dot.class)[0]; int flags = status.getSpanFlags(dot);
                information.button.performClick(); NativePopover popup = shell.activePopover; assertNotNull(popup); frames(activity);
                TextView details = (TextView) popup.content.getChildAt(2); CharSequence detailsBuffer = details.getText();
                boolean automatic = settings.automatic.isChecked();
                for (String locale : new String[] {"zh-CN", "ja", "en"}) {
                    language(activity, locale); popup.panel().getViewTreeObserver().dispatchOnPreDraw();
                    String description = NativeText.translate("Public HTTPS", locale) + ", " + NativeText.translate("Connected · Signed in", locale);
                    assertEquals(description, tab.getContentDescription().toString()); assertEquals(description, tab.getTooltipText().toString());
                    assertEquals(NativeText.translate("Information", locale) + ": Main checkout", information.button.getContentDescription().toString());
                    assertSame(tab, settings.tabs.button(ConnectionMode.DIRECT.value));
                    assertEquals("\ufffc" + NativeText.translate("Public HTTPS", locale), tab.getText().toString());
                    Spanned updated = (Spanned) tab.getText(); assertSame(dot, updated.getSpans(0, 1, NativeServerTabs.Dot.class)[0]);
                    assertEquals(0, updated.getSpanStart(dot)); assertEquals(1, updated.getSpanEnd(dot)); assertEquals(flags, updated.getSpanFlags(dot));
                    assertSame(draft, input.getText()); assertEquals("https://example.invalid", draft.toString());
                    assertEquals(2, input.getSelectionStart()); assertEquals(7, input.getSelectionEnd());
                    assertSame(popup, shell.activePopover); assertTrue(popup.isShowing()); assertSame(detailsBuffer, details.getText());
                    assertEquals("Main checkout", details.getText().toString()); assertEquals("Main checkout", settings.diagnostics.getText().toString());
                    assertEquals(automatic, settings.automatic.isChecked()); assertTrue(tab.isSelected()); assertEquals(1, reads.get()); assertEquals(0, actions.get());
                }
                popup.dismiss();
            }
        }
    }

    @Test public void permissionRowsKeepOpenMenuIdentityChecksAndMeasuredTitleDetailBounds() throws Exception {
        try (var controller = scene()) {
            var activity = controller.get(); AtomicInteger choices = new AtomicInteger();
            Button anchor = ui(activity).button("Permissions", false, () -> {});
            LinearLayout root = ui(activity).column(); root.addView(anchor); mount(activity, root);
            NativePopover popup = new NativePopover(ui(activity), 300, 10, 5);
            var row = (NativePopover.PermissionOption) popup.permissionOptionRow("Ask before changing files", "A detailed permission explanation that wraps onto multiple lines 日本語", true, choices::incrementAndGet);
            popup.content.addView(row); popup.show(anchor, false); frames(activity);
            View check = row.check;
            for (String mode : NativeTypography.modes()) for (String density : new String[] {"compact", "normal", "comfortable"}) {
                update(activity, mode, density); popup.panel().getViewTreeObserver().dispatchOnPreDraw();
                assertTrue(popup.isShowing()); assertSame(popup, ui(activity).activePopover); assertSame(row, popup.content.getChildAt(0));
                role(row.title, "text.label", mode); role(row.detail, "text.secondary", mode);
                assertSame(check, row.check); assertTrue(row.isSelected()); assertEquals(0, choices.get());
                assertTrue(row.detail.getTop() >= row.title.getBottom()); assertTrue(row.detail.getBottom() + row.getPaddingBottom() <= row.getHeight());
                assertTrue(row.getHeight() >= ui(activity).dp(48));
            }
            row.performClick(); assertEquals(1, choices.get()); popup.dismiss(); assertNull(ui(activity).activePopover);
        }
    }

    @Test public void fileSearchAndNativeCheckboxPreserveEditableSelectionAndCheckedState() throws Exception {
        try (var controller = scene()) {
            var activity = controller.get(); NativeFileModel model = new NativeFileModel("p");
            model.accept(".", new JSONObject().put("entries", new JSONArray())); model.requested.add(".");
            NativeFileBrowser browser = new NativeFileBrowser(ui(activity), "Project", model, null,
                    (path, done) -> fail("Appearance and local search must not fetch"), file -> {}, link -> {}, () -> {}, value -> {});
            mount(activity, browser); browser.toggleSearch(true); browser.search.setText("未提交 search 日本語");
            browser.search.requestFocus(); browser.search.setSelection(2, 7); Editable buffer = browser.search.getText();
            for (String mode : NativeTypography.modes()) for (String density : new String[] {"compact", "normal", "comfortable"}) {
                update(activity, mode, density); role(browser.search, "text.input", mode);
                assertSame(buffer, browser.search.getText()); assertEquals(2, browser.search.getSelectionStart()); assertEquals(7, browser.search.getSelectionEnd());
                assertSame(browser.search, browser.searchField.input); assertTrue(browser.search.hasFocus()); assertEquals(View.VISIBLE, browser.searchField.clear.getVisibility());
            }
            browser.searchField.clear.performClick(); assertEquals("", browser.search.getText().toString()); browser.deactivate(); host(activity).removeView(browser);
            NativeAdbSettings adb = new NativeAdbSettings(ui(activity), value -> fail("No sharing"), () -> fail("No stop"), (code, port) -> fail("No pairing"));
            NativeCheckbox checkbox = new NativeCheckbox(adb.presentation.ui); checkbox.setText("Keep this choice"); checkbox.setChecked(true); adb.addView(checkbox);
            AdbShare share = new AdbShare(null, () -> {}); share.phase = AdbShare.Phase.FAILED; adb.bind(share, "", true); mount(activity, adb);
            for (String mode : NativeTypography.modes()) {
                update(activity, mode, "comfortable"); role(checkbox, "text.ui", mode); role(adb.status, "text.ui", mode);
                assertTrue(checkbox.isChecked()); assertEquals(adb.presentation.ui.error, adb.status.getCurrentTextColor());
            }
            checkbox.performClick(); assertFalse(checkbox.isChecked());
        }
    }

    @Test public void sidebarAndThreadNavigationKeepActualCornersPaletteAndRowsAcrossLocalUpdates() throws Exception {
        try (var controller = scene(true)) {
            var activity = controller.get(); NativeUi ui = ui(activity); List<String> actions = new ArrayList<>();
            NativeSidebarState state = new NativeSidebarState(); state.recentLimit = 10;
            NativeSidebar sidebar = new NativeSidebar(ui, state, id -> new JSONObject(), () -> {}, actions::add, id -> {}, () -> {}, () -> {}, () -> {});
            JSONArray chats = new JSONArray(); for (int i = 0; i < 11; i++) chats.put(new JSONObject().put("id", "c" + i).put("project_id", "p").put("title", "Chat " + i));
            sidebar.bind(new JSONObject().put("id", "a").put("nickname", "Account"), new JSONArray().put(new JSONObject().put("id", "p").put("name", "Project")), chats, "p", "c0", "", false);
            NativeKanbanThreadRow thread = new NativeKanbanThreadRow(ui, "Thread draft", "Create chat", true, true, () -> actions.add("expand"), () -> actions.add("create"));
            LinearLayout root = ui.column(); root.addView(sidebar, new LinearLayout.LayoutParams(-1, 0, 1)); root.addView(thread, new LinearLayout.LayoutParams(-1, -2)); mount(activity, root);
            View heading = sidebar.findViewWithTag("section:projects"), more = sidebar.findViewWithTag("more:recents"); assertNotNull(heading); assertNotNull(more);
            heading.setHovered(true); more.setHovered(true); thread.setHovered(true);
            for (String mode : NativeTypography.modes()) for (String density : new String[] {"compact", "normal", "comfortable"}) for (String corner : new String[] {"subtle", "normal", "rounded"}) {
                activity.selectTypography(mode); activity.updateAppearance("layout", new JSONObject().put("density", density).put("corner_style", corner)); frames(activity);
                role(thread.toggle, "text.ui", mode); assertSame(heading, sidebar.findViewWithTag("section:projects")); assertSame(more, sidebar.findViewWithTag("more:recents"));
                float scale = NativeTypography.cornerScale(corner);
                assertEquals(ui.dp(6 * scale), ((android.graphics.drawable.GradientDrawable) heading.getBackground().getCurrent()).getCornerRadius(), .01f);
                assertEquals(ui.dp(7 * scale), ((android.graphics.drawable.GradientDrawable) more.getBackground().getCurrent()).getCornerRadius(), .01f);
                assertEquals(ui.dp(7 * scale), ((android.graphics.drawable.GradientDrawable) thread.getBackground().getCurrent()).getCornerRadius(), .01f);
                assertEquals(ui.dp(9 * NativeTypography.densitySpacing(density)), thread.toggle.getPaddingTop());
                assertTrue(actions.isEmpty()); assertTrue(state.expanded.contains("p")); assertTrue(thread.create.isEnabled());
            }
            for (boolean dark : new boolean[] {true, false}) {
                theme(activity, dark); assertEquals(new WebPalette(dark).sidebar, ((android.graphics.drawable.ColorDrawable) sidebar.getBackground()).getColor());
                assertEquals(new WebPalette(dark).hover, ((android.graphics.drawable.GradientDrawable) thread.getBackground().getCurrent()).getColor().getDefaultColor()); assertTrue(actions.isEmpty());
            }
            sidebar.adb(true, "ONLINE", "Main checkout", () -> actions.add("adb")); frames(activity);
            NativeUi.IconButton bridge = sidebar.adb; assertNotNull(bridge);
            for (String locale : new String[] {"zh-CN", "ja", "en"}) {
                language(activity, locale);
                String description = NativeText.translate("ADB bridge", locale) + " · Main checkout";
                assertSame(bridge, sidebar.adb); assertEquals(description, bridge.getContentDescription().toString());
                assertEquals(description, bridge.getTooltipText().toString()); assertSame(heading, sidebar.findViewWithTag("section:projects"));
                assertSame(more, sidebar.findViewWithTag("more:recents")); assertTrue(actions.isEmpty());
            }
            sidebar.deactivate();
        }
    }

    private JSONObject officeFixture() throws Exception {
        try (var input = getClass().getResourceAsStream("/office-preview.json")) {
            assertNotNull(input); return new JSONObject(new String(input.readAllBytes(), StandardCharsets.UTF_8));
        }
    }
    @Test public void officeHostKeepsWorksheetMenuAndOriginalDocumentTextWithoutRepeatingReads() throws Exception {
        try (var controller = scene()) {
            var activity = controller.get(); JSONObject fixture = officeFixture(); AtomicInteger reads = new AtomicInteger();
            NativeOfficePreview word = new NativeOfficePreview(ui(activity), (path, done) -> { reads.incrementAndGet(); done.done(fixture.optJSONObject("word"), null); }, "/api/projects/p/file?path=report.docx");
            mount(activity, word); TextView paragraph = text(word, "Office 预览"); assertNotNull(paragraph);
            float originalSize = paragraph.getTextSize(); CharSequence original = paragraph.getText();
            for (String mode : NativeTypography.modes()) {
                update(activity, mode, "comfortable"); assertSame(paragraph, text(word, "Office 预览"));
                assertEquals(originalSize, paragraph.getTextSize(), .01f); assertSame(original, paragraph.getText()); assertEquals(1, reads.get());
            }
            host(activity).removeView(word);
            NativeOfficePreview excel = new NativeOfficePreview(ui(activity), (path, done) -> { reads.incrementAndGet(); done.done(fixture.optJSONArray("sheets").optJSONObject(0), null); }, "/api/projects/p/file?path=book.xlsx");
            mount(activity, excel); NativeSelect sheets = excel.sheets; sheets.performClick(); frames(activity);
            NativePopover popup = excel.presentation.ui.activePopover; assertNotNull(popup); int count = reads.get();
            for (String mode : NativeTypography.modes()) for (String density : new String[] {"compact", "normal", "comfortable"}) {
                update(activity, mode, density); role(excel.range, "text.meta", mode);
                assertSame(sheets, excel.sheets); assertSame(popup, excel.presentation.ui.activePopover); assertTrue(popup.isShowing()); assertEquals(count, reads.get());
                assertEquals(ui(activity).dp(3 * NativeTypography.densitySpacing(density)), excel.toolbar.getPaddingTop());
            }
            popup.dismiss(); excel.close(); assertTrue(word.closed()); assertTrue(excel.closed());
        }
    }

    @Test public void gitControlsAndDiffRetainDraftSelectionAndMountedViewsWithoutReadsOrWrites() throws Exception {
        try (var controller = scene()) {
            var activity = controller.get(); NativeFileModel state = new NativeFileModel("p", "c");
            state.workspace = new JSONObject().put("path", "/repo/main").put("available", true).put("kind", "worktree");
            List<NativeFilesTest.Pending> requests = new ArrayList<>();
            NativeGitPanel panel = new NativeGitPanel(ui(activity), state, (path, done) -> requests.add(new NativeFilesTest.Pending(path, done)), value -> {});
            panel.write = (path, value, done) -> fail("Presentation must not mutate Git"); mount(activity, panel); panel.activate(true);
            JSONArray files = new JSONArray(); for (int i = 0; i < 30; i++) files.put(new JSONObject().put("path", "file" + i + ".txt").put("status", "M").put("staged", true).put("additions", 1).put("deletions", 1));
            requests.remove(0).result.done(new JSONObject().put("repository", true).put("branch", "Main checkout").put("writable", true).put("files", files)
                    .put("remote", "origin").put("remote_branch", "Main checkout").put("upstream", "origin/Main checkout").put("ahead", 3).put("behind", 2), null); frames(activity);
            panel.commitInput.setText("未提交 commit draft"); panel.commitInput.requestFocus(); panel.commitInput.setSelection(2, 7);
            Editable buffer = panel.commitInput.getText();
            // The production editor is visible only while no file diff is selected.
            for (String mode : NativeTypography.modes()) for (String density : new String[] {"compact", "normal", "comfortable"}) {
                update(activity, mode, density); role(panel.commitInput, "text.input", mode);
                assertSame(buffer, panel.commitInput.getText()); assertEquals(2, panel.commitInput.getSelectionStart()); assertEquals(7, panel.commitInput.getSelectionEnd()); assertTrue(requests.isEmpty());
            }
            TextView commitLabel = ReflectionHelpers.getField(panel, "commitLabel");
            NativePanelAction commitButton = ReflectionHelpers.getField(panel, "commitButton"), remoteButton = ReflectionHelpers.getField(panel, "remoteButton");
            TextView remoteTarget = ReflectionHelpers.getField(panel, "remoteTarget");
            for (String locale : new String[] {"zh-CN", "ja", "en"}) {
                language(activity, locale);
                String commitTitle = NativeText.translate("Commit staged changes", locale) + " (30)";
                assertEquals(commitTitle, commitLabel.getText().toString()); assertEquals(commitTitle, commitButton.getText().toString());
                assertEquals(commitTitle, commitButton.getContentDescription().toString());
                assertEquals("3 " + NativeText.translate("Push", locale), remoteButton.getText().toString());
                assertEquals("origin/Main checkout", remoteTarget.getText().toString()); assertSame(buffer, panel.commitInput.getText());
                assertEquals(2, panel.commitInput.getSelectionStart()); assertEquals(7, panel.commitInput.getSelectionEnd()); assertTrue(requests.isEmpty());
            }
            control(panel.content, "file0.txt · M").performClick(); requests.remove(0).result.done(new JSONObject().put("patch", NativeGitPanelTest.PATCH), null); frames(activity);
            View row = control(panel.content, "file0.txt · M"); NativeUnifiedDiff diff = first(panel.preview, NativeUnifiedDiff.class);
            TextView diffTitle = text(panel.preview, "file0.txt · Staged"); assertNotNull(diffTitle);
            assertNotNull(diff); assertNotNull(row); assertEquals(View.GONE, panel.commitArea.getVisibility());
            for (String mode : NativeTypography.modes()) for (String density : new String[] {"compact", "normal", "comfortable"}) {
                update(activity, mode, density); role((TextView) row, "text.ui", mode);
                assertSame(buffer, panel.commitInput.getText()); assertEquals(2, panel.commitInput.getSelectionStart()); assertEquals(7, panel.commitInput.getSelectionEnd());
                assertSame(diff, first(panel.preview, NativeUnifiedDiff.class)); assertSame(row, control(panel.content, "file0.txt · M")); assertTrue(requests.isEmpty());
            }
            for (String locale : new String[] {"zh-CN", "ja", "en"}) {
                language(activity, locale);
                assertEquals("file0.txt · " + NativeText.translate("Staged", locale), diffTitle.getText().toString());
                assertSame(diff, first(panel.preview, NativeUnifiedDiff.class)); assertSame(row, control(panel.content, "file0.txt · M"));
                assertSame(buffer, panel.commitInput.getText()); assertEquals(2, panel.commitInput.getSelectionStart());
                assertEquals(7, panel.commitInput.getSelectionEnd()); assertEquals(View.GONE, panel.commitArea.getVisibility()); assertTrue(requests.isEmpty());
            }
            control(panel.preview, "Close diff").performClick(); frames(activity); role(panel.commitInput, "text.input", "large");
            assertSame(buffer, panel.commitInput.getText()); assertEquals(2, panel.commitInput.getSelectionStart()); assertEquals(7, panel.commitInput.getSelectionEnd()); assertTrue(requests.isEmpty());
            panel.activate(false);
        }
    }
    private <T> T first(View root, Class<T> type) {
        if (type.isInstance(root)) return type.cast(root);
        if (root instanceof ViewGroup group) for (int i = 0; i < group.getChildCount(); i++) {
            T found = first(group.getChildAt(i), type); if (found != null) return found;
        }
        return null;
    }

    @Test public void desktopFileChromeKeepsMountedRowsAndTransferCountsDuringAppearanceChanges() throws Exception {
        try (var controller = scene()) {
            var activity = controller.get(); AtomicInteger opens = new AtomicInteger(), lists = new AtomicInteger();
            NativeDesktopDocuments documents = new NativeDesktopDocuments(activity, waiting -> {});
            NativeDesktopFiles.Transport transport = new NativeDesktopFiles.Transport() {
                public JSONObject list(String path) throws Exception {
                    lists.incrementAndGet(); return new JSONObject().put("path", "Downloads").put("entries", new JSONArray()
                            .put(new JSONObject().put("name", "report 日本語.txt").put("dir", false).put("size", 100)));
                }
                public void upload(String path, String name, java.io.InputStream input) { fail("No upload"); }
                public void download(String path, java.io.OutputStream output) { fail("No download"); }
                public void cancel() {} public void close() {}
            };
            NativeDesktopFiles files = new NativeDesktopFiles(ui(activity), activity, Runnable::run,
                    () -> { opens.incrementAndGet(); return transport; }, documents, () -> {});
            try {
                files.configure(new JSONObject().put("download", true).put("upload", true).put("dir", "Downloads"), false);
                mount(activity, files); files.open(); frames(activity);
                TextView name = text(files, "report 日本語.txt"); assertNotNull(name); View row = (View) ((View) name.getParent()).getParent();
                for (String mode : NativeTypography.modes()) for (String density : new String[] {"compact", "normal", "comfortable"}) {
                    update(activity, mode, density); role(name, "text.ui", mode);
                    assertSame(name, text(files, "report 日本語.txt")); assertSame(row, (View) ((View) name.getParent()).getParent());
                    assertEquals(1, opens.get()); assertEquals(1, lists.get()); assertEquals("Downloads", files.directory());
                    assertTrue(files.refresh.isEnabled()); assertTrue(row.getHeight() >= ui(activity).dp(64));
                }
            } finally { files.close(); documents.close(); }
        }
    }

    @Test public void connectingAndPdfFailureKeepSemanticErrorsAndOnlyExplicitRetryActions() throws Exception {
        try (var controller = scene()) {
            var activity = controller.get(); AtomicInteger retries = new AtomicInteger(), reads = new AtomicInteger();
            NativeConnecting connecting = new NativeConnecting(ui(activity), "Connection failed 日本語", retries::incrementAndGet, () -> {});
            mount(activity, connecting);
            for (String mode : NativeTypography.modes()) for (String density : new String[] {"compact", "normal", "comfortable"}) {
                update(activity, mode, density); role(connecting.message, "text.secondary", mode); role(connecting.retry, "text.ui", mode);
                assertEquals(connecting.presentation.ui.error, connecting.message.getCurrentTextColor()); assertEquals(0, retries.get());
            }
            connecting.retry.performClick(); assertEquals(1, retries.get()); host(activity).removeView(connecting);
            NativePdfPreview pdf = new NativePdfPreview(ui(activity), Runnable::run, path -> { reads.incrementAndGet(); throw new java.io.IOException("fixture unavailable"); }, NativeFileData.filePath("p", "c", "report.pdf", "download"));
            mount(activity, pdf);
            for (String mode : NativeTypography.modes()) for (String density : new String[] {"compact", "normal", "comfortable"}) {
                update(activity, mode, density); role(pdf.status, "text.secondary", mode);
                assertEquals(pdf.presentation.ui.error, pdf.status.getCurrentTextColor()); assertEquals(1, reads.get()); assertSame(pdf.page, first(pdf, NativePdfPages.class));
            }
            for (boolean dark : new boolean[] {true, false}) {
                theme(activity, dark); assertEquals(new WebPalette(dark).error, pdf.status.getCurrentTextColor()); assertEquals(1, reads.get());
                assertNotEquals(new WebPalette(dark).notificationFailed, pdf.status.getCurrentTextColor());
            }
            pdf.close(); assertTrue(pdf.closed());
        }
    }
}
