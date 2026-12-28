package com.cloudgeek.spool.android;

import static org.junit.Assert.*;
import android.app.Activity;
import android.graphics.Bitmap;
import android.graphics.Canvas;
import android.graphics.Color;
import android.view.View;
import android.widget.CheckBox;
import android.widget.LinearLayout;
import java.io.File;
import java.nio.charset.StandardCharsets;
import java.util.ArrayList;
import java.util.List;
import java.util.TimeZone;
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
public class NativePeopleTest {
    private String resource(String path) throws Exception { try (java.io.InputStream input = getClass().getResourceAsStream(path)) { return new String(input.readAllBytes(), StandardCharsets.UTF_8); } }
    private JSONObject fixtures() throws Exception { return new JSONObject(resource("/web-behavior.json")); }
    private JSONArray ids(JSONArray values) throws Exception { JSONArray result = new JSONArray(); for (int i = 0; i < values.length(); i++) result.put(values.getJSONObject(i).getString("id")); return result; }
    private void list(JSONArray expected, Iterable<String> actual) { List<String> values = new ArrayList<>(); actual.forEach(values::add); assertEquals(expected.length(), values.size()); for (int i = 0; i < expected.length(); i++) assertEquals(expected.optString(i), values.get(i)); }

    @Test public void inboxDraftAcknowledgementsConversationRetentionUnreadAndDedupMatchActualWeb() throws Exception {
        JSONObject fixture = fixtures(); JSONArray profiles = fixture.getJSONArray("peopleProfiles"), online = fixture.getJSONArray("peopleOnline");
        NativePeopleModel model = new NativePeopleModel();
        JSONArray cases = fixture.getJSONArray("peopleCases");
        for (int i = 0; i < cases.length(); i++) {
            JSONObject input = cases.getJSONObject(i), operation = input.getJSONObject("operation"), expected = input.getJSONObject("expected");
            switch (operation.getString("type")) {
                case "groups": model.groups(operation.getJSONArray("groups")); break;
                case "open": model.open(operation.getString("id"), profiles); break;
                case "close": model.close(); break;
                case "draft": model.draft(operation.getString("id"), operation.getString("text")); break;
                case "send": assertNotNull(model.begin(operation.getString("id"), operation.getString("request"))); break;
                case "ack": model.acknowledge(operation.getJSONObject("message")); model.receive(operation.getJSONObject("message"), "alice", true, profiles); break;
                case "receive": model.receive(operation.getJSONObject("message"), "alice", operation.getBoolean("visible"), profiles); break;
                case "reset": model.reset(); break;
                default: break;
            }
            assertEquals(operation.toString(), expected.getString("active"), model.active);
            List<String> messageIDs = new ArrayList<>(); for (JSONObject message : model.messages) messageIDs.add(message.getString("id")); list(expected.getJSONArray("messages"), messageIDs);
            list(expected.getJSONArray("people"), model.remembered.keySet()); list(expected.getJSONArray("conversations"), model.conversations("alice", online)); list(expected.getJSONArray("sending"), model.sending.keySet()); list(expected.getJSONArray("groups"), java.util.stream.IntStream.range(0, model.groups.length()).mapToObj(index -> model.groups.optJSONObject(index).optString("id")).toList());
            JSONObject drafts = expected.getJSONObject("drafts"); assertEquals(drafts.length(), model.drafts.size()); for (java.util.Iterator<String> keys = drafts.keys(); keys.hasNext();) { String id = keys.next(); assertEquals(drafts.getString(id), model.draft(id)); }
            JSONObject unread = expected.getJSONObject("unread"); assertEquals(unread.length(), model.unread.values().stream().filter(n -> n > 0).count()); for (java.util.Iterator<String> keys = unread.keys(); keys.hasNext();) { String id = keys.next(); assertEquals(unread.getInt(id), (int) model.unread.get(id)); }
            JSONObject names = expected.getJSONObject("names"); assertEquals(names.length(), model.groupNames.size()); for (java.util.Iterator<String> keys = names.keys(); keys.hasNext();) { String id = keys.next(); assertEquals(names.getString(id), model.groupNames.get(id)); }
        }
        model.open("bob", profiles); model.draft("bob", "  Keep exact whitespace  \n"); NativePeopleModel.Send send = model.begin("bob", "timeout"); assertEquals("  Keep exact whitespace  \n", send.text);
        model.disconnected(); assertFalse(model.sending.containsKey("bob")); assertEquals(send.text, model.draft("bob")); assertEquals("unknown", model.errors.get("bob"));
        assertNotNull(model.begin("bob", "retry")); assertNull(model.begin("bob", "duplicate"));
        model.reset(); for (int i = 0; i < 302; i++) model.receive(new JSONObject().put("id", "message-" + i).put("from", "bob").put("to", "alice").put("text", "session only"), "alice", false, profiles);
        assertEquals(300, model.messages.size()); assertEquals("message-2", model.messages.get(0).getString("id"));
        assertTrue(NativePeopleModel.tooLong("\ud83e\udd16".repeat(2001))); assertFalse(NativePeopleModel.tooLong("\ud83e\udd16".repeat(2000)));
    }

    @Test public void floatingFitMoveAndAllEightResizeEdgesMatchActualWeb() throws Exception {
        JSONArray cases = fixtures().getJSONArray("floatingCases");
        for (int i = 0; i < cases.length(); i++) {
            JSONObject input = cases.getJSONObject(i), viewport = input.getJSONObject("viewport"), expected = input.getJSONObject("expected"), initial = input.optJSONObject("initial");
            NativeFloatingWindow.Bounds start = initial == null ? null : new NativeFloatingWindow.Bounds(initial.getDouble("x"), initial.getDouble("y"), initial.getDouble("width"), initial.getDouble("height"));
            NativeFloatingWindow.Bounds value = input.getString("operation").equals("fit") ? NativeFloatingWindow.fit(start, viewport.getDouble("width"), viewport.getDouble("height")) : NativeFloatingWindow.transform(start, input.getDouble("dx"), input.getDouble("dy"), viewport.getDouble("width"), viewport.getDouble("height"), input.getString("operation"));
            assertEquals(expected.getDouble("x"), value.x, .000001); assertEquals(expected.getDouble("y"), value.y, .000001); assertEquals(expected.getDouble("width"), value.width, .000001); assertEquals(expected.getDouble("height"), value.height, .000001);
        }
    }

    @Test public void floatingKeyboardHandlesRetainTheWebStepAndViewportLimits() {
        RuntimeEnvironment.setQualifiers("w412dp-h800dp-mdpi");
        try (ActivityController<Activity> controller = Robolectric.buildActivity(Activity.class).setup()) {
            NativeUi ui = new NativeUi(controller.get(), false);
            NativeFloatingWindow panel = new NativeFloatingWindow(ui, null, value -> {}); controller.get().setContentView(panel); layout(panel, 412, 800);
            double height = panel.bounds.height;
            assertTrue(panel.edges[0].dispatchKeyEvent(new android.view.KeyEvent(android.view.KeyEvent.ACTION_DOWN, android.view.KeyEvent.KEYCODE_DPAD_UP)));
            assertEquals(height + 10, panel.bounds.height, .000001);
            android.view.KeyEvent shifted = new android.view.KeyEvent(0, 0, android.view.KeyEvent.ACTION_DOWN, android.view.KeyEvent.KEYCODE_DPAD_LEFT, 0, android.view.KeyEvent.META_SHIFT_ON);
            double width = panel.bounds.width; assertTrue(panel.edges[1].dispatchKeyEvent(shifted)); assertEquals(width - 40, panel.bounds.width, .000001);
            for (int i = 0; i < 20; i++) panel.edges[1].dispatchKeyEvent(shifted); assertEquals(300, panel.bounds.width, .000001);
        }
    }

    private void layout(View view, int width, int height) { view.measure(View.MeasureSpec.makeMeasureSpec(width, View.MeasureSpec.EXACTLY), View.MeasureSpec.makeMeasureSpec(height, View.MeasureSpec.EXACTLY)); view.layout(0, 0, width, height); }
    private android.widget.TextView roleText(NativeUi ui, String value, String name) {
        NativeTypography.TextStyle role = NativeTypography.resolve(name, NativeTypography.DEFAULT_TEXT_SIZE);
        android.widget.TextView text = ui.text(value, Math.round(role.fontSizeSp), ui.text);
        ui.typography(text, role.fontSizeSp, ui.text, role.fontWeight); ui.lineHeight(text, role.lineHeight);
        if (name.equals("text.meta")) text.setFontFeatureSettings("kern, tnum");
        return text;
    }
    private void idle() { Shadows.shadowOf(android.os.Looper.getMainLooper()).idle(); }
    private JSONObject box(View view, View root) throws Exception { int x = 0, y = 0; for (View current = view; current != root; current = (View) current.getParent()) { x += current.getLeft(); y += current.getTop(); } return new JSONObject().put("x", x).put("y", y).put("width", view.getWidth()).put("height", view.getHeight()); }
    private void snapshot(View view, String name) throws Exception { File target = new File(System.getProperty("spool.ui.artifacts"), name + ".png"); Bitmap bitmap = Bitmap.createBitmap(view.getWidth(), view.getHeight(), Bitmap.Config.ARGB_8888); view.draw(new Canvas(bitmap)); try (java.io.FileOutputStream output = new java.io.FileOutputStream(target)) { assertTrue(bitmap.compress(Bitmap.CompressFormat.PNG, 100, output)); } bitmap.recycle(); }
    private NativeAvatars avatars() throws Exception { JSONArray goldens = new JSONArray(resource("/web-fixtures.json")); return new NativeAvatars(Runnable::run, (style, seed) -> { for (int i = 0; i < goldens.length(); i++) if (goldens.getJSONObject(i).getString("name").equals(style)) return goldens.getJSONObject(i).getString("svg"); throw new java.io.IOException("Unknown fixture style"); }); }
    private JSONObject person(JSONArray profiles, String id) { for (int i = 0; i < profiles.length(); i++) if (profiles.optJSONObject(i).optString("id").equals(id)) return profiles.optJSONObject(i); return new JSONObject(java.util.Map.of("id", id, "nickname", id.equals("online-room") ? "Online group chat" : "Design room")); }

    @Test public void peoplePanelsRenderAtAllMobileWidthsAndThemesAndKeepDraftsWhileSwitching() throws Exception {
        JSONObject fixture = fixtures(); JSONArray profiles = fixture.getJSONArray("peopleProfiles"), online = fixture.getJSONArray("peopleOnline");
        TimeZone previous = TimeZone.getDefault(); TimeZone.setDefault(TimeZone.getTimeZone("Asia/Shanghai"));
        try { for (int width : new int[] {320,360,412}) { RuntimeEnvironment.setQualifiers("w" + width + "dp-h800dp-mdpi"); for (boolean dark : new boolean[] {false,true}) for (String screen : new String[] {"people","people-group"}) {
            try (ActivityController<Activity> controller = Robolectric.buildActivity(Activity.class).setup()) {
                NativeUi ui = new NativeUi(controller.get(), dark); ui.avatars = avatars();
                NativePeopleModel model = new NativePeopleModel(); model.groups(fixture.getJSONArray("peopleGroups")); model.draft("david", "Later message"); model.open(screen.equals("people") ? "bob" : "group-mobile", profiles); model.draft(model.active, "Check the mobile layout");
                for (int i = 0; i < fixture.getJSONArray("peopleMessages").length(); i++) { JSONObject message = new JSONObject(fixture.getJSONArray("peopleMessages").getJSONObject(i).toString()); if (screen.equals("people-group")) message.put("to", model.active).put("group", true); model.receive(message, "alice", true, profiles); }
                model.unread.put("online-room", 12); model.unread.put("carol", 2);
                java.util.concurrent.atomic.AtomicInteger sends = new java.util.concurrent.atomic.AtomicInteger();
                NativePeoplePanel panel = new NativePeoplePanel(ui, model, id -> person(profiles, id), null, value -> {}, id -> model.open(id, profiles), text -> model.draft(model.active, text), sends::incrementAndGet, () -> {}, () -> {}, () -> {});
                controller.get().setContentView(panel); panel.bind("alice", online, true); layout(panel, width, 800); idle(); layout(panel, width, 800);
                assertTrue("The Web dialog focuses its textarea after mounting", panel.editor.isFocused());
                for (int i = 0; i < panel.log.getChildCount(); i++) {
                    NativePeopleMessage message = (NativePeopleMessage) panel.log.getChildAt(i);
                    assertTrue(message.text.getWidth() > 0);
                    for (int line = 0; line < message.text.getLineCount(); line++) assertTrue("Text is not clipped by its bubble: " + message.text.getLayout().getLineMax(line) + " > " + message.text.getWidth(), message.text.getLayout().getLineMax(line) <= message.text.getWidth() + 1);
                }
                String suffix = width + (dark ? "-dark" : "-light"); snapshot(panel.sheet, screen + "-" + suffix);
                JSONArray rows = new JSONArray(), messages = new JSONArray(), edges = new JSONArray(); for (int i = 0; i < panel.conversations.items.getChildCount(); i++) rows.put(box(panel.conversations.items.getChildAt(i), panel.sheet)); for (int i = 0; i < panel.log.getChildCount(); i++) messages.put(box(panel.log.getChildAt(i), panel.sheet));
                for (View edge : panel.edges) edges.put(new JSONObject().put("x", edge.getLeft() - panel.sheet.getLeft()).put("y", edge.getTop() - panel.sheet.getTop()).put("width", edge.getWidth()).put("height", edge.getHeight()));
                JSONObject toolbar = box(panel.toolbar, panel.sheet); toolbar.put("height", toolbar.getInt("height") + 1); JSONObject composer = box(panel.composer, panel.sheet); composer.put("y", composer.getInt("y") - 1).put("height", composer.getInt("height") + 1);
                JSONObject geometry = new JSONObject().put("panel", box(panel.sheet, panel.sheet)).put("sidebar", box(panel.conversations, panel.sheet)).put("toolbar", toolbar).put("history", box(panel.history, panel.sheet)).put("composer", composer).put("editor", box(panel.editor, panel.sheet)).put("send", box(panel.send, panel.sheet)).put("rows", rows).put("messages", messages).put("edges", edges);
                java.nio.file.Files.writeString(new File(System.getProperty("spool.ui.artifacts"), "native-" + screen + "-" + suffix + ".json").toPath(), geometry.toString(2));
                View firstMessage = panel.log.getChildAt(0); panel.bind("alice", online, true); assertSame("Unchanged presence preserves transcript selection", firstMessage, panel.log.getChildAt(0));
                assertTrue(panel.send.isEnabled()); panel.send.performClick(); assertEquals(1, sends.get());
                panel.editor.setText("\ud83e\udd16".repeat(2001)); assertFalse(panel.send.isEnabled()); assertEquals(1, panel.notices.getChildCount());
                panel.editor.setText("Keep this draft"); model.open("carol", profiles); panel.bind("alice", online, true); panel.editor.setText("A separate draft"); model.open(screen.equals("people") ? "bob" : "group-mobile", profiles); panel.bind("alice", online, true); assertEquals("Keep this draft", panel.editor.getText().toString());
                android.view.inputmethod.InputConnection input = panel.editor.onCreateInputConnection(new android.view.inputmethod.EditorInfo()); assertNotNull(input);
                assertTrue(input.setComposingRegion(0, 4)); assertFalse("Composing cannot submit a partial IME word", panel.send.isEnabled());
                assertTrue(input.finishComposingText()); assertTrue("Finishing composition refreshes Send without another edit", panel.send.isEnabled());
                panel.bind("alice", online, false); assertFalse(panel.send.isEnabled()); assertTrue(panel.notices.getChildCount() > 0);
                if (screen.equals("people-group")) {
                    NativeGroupPicker picker = new NativeGroupPicker(ui, null, (name, members, completion) -> {}, group -> {});
                    JSONArray available = new JSONArray().put(profiles.getJSONObject(1)).put(profiles.getJSONObject(2)); picker.selected.add("bob"); picker.selected.add("carol"); picker.bind(available, null); picker.show(); idle();
                    picker.heading.requestFocus(); idle();
                    View pickerRoot = picker.modal.surface; snapshot(pickerRoot, "group-picker-" + suffix);
                    JSONArray members = new JSONArray(); for (int i = 0; i < picker.memberRows.getChildCount(); i++) members.put(box(picker.memberRows.getChildAt(i), pickerRoot));
                    JSONObject actionBox = box(picker.actions, pickerRoot); actionBox.put("y", actionBox.getInt("y") - 1).put("height", actionBox.getInt("height") + 1);
                    JSONObject pickerGeometry = new JSONObject().put("panel", box(pickerRoot, pickerRoot)).put("heading", box(picker.heading, pickerRoot)).put("name", box(picker.name, pickerRoot)).put("notice", box(picker.notice, pickerRoot)).put("members", box((View) picker.memberRows.getParent(), pickerRoot)).put("rows", members).put("actions", actionBox).put("count", box(picker.count, pickerRoot)).put("submit", box(picker.submit, pickerRoot));
                    java.nio.file.Files.writeString(new File(System.getProperty("spool.ui.artifacts"), "native-group-picker-" + suffix + ".json").toPath(), pickerGeometry.toString(2)); picker.dismiss();
                }
                ui.avatars.clear();
            }
        }} } finally { TimeZone.setDefault(previous); }
    }

    private void assertMemberCheckbox(LinearLayout row, boolean checked, int fillColor) {
        CheckBox checkbox = (CheckBox) row.getChildAt(0);
        assertEquals(checked, checkbox.isChecked());
        Bitmap bitmap = Bitmap.createBitmap(checkbox.getWidth(), checkbox.getHeight(), Bitmap.Config.ARGB_8888);
        try {
            checkbox.draw(new Canvas(bitmap));
            boolean fill = false, white = false;
            for (int y = 0; y < bitmap.getHeight(); y++) for (int x = 0; x < bitmap.getWidth(); x++) {
                int pixel = bitmap.getPixel(x, y);
                fill |= pixel == fillColor;
                white |= pixel == Color.WHITE;
            }
            assertTrue("Member checkbox paints its state background", fill);
            assertEquals("Only selected members paint white check ink", checked, white);
        } finally { bitmap.recycle(); }
    }

    @Test public void groupPickerPaintsWhiteCheckOnlyForSelectedMembersInBothThemes() throws Exception {
        // xhdpi gives the thin check stroke fully covered pixels, independent of antialiasing.
        RuntimeEnvironment.setQualifiers("w360dp-h800dp-xhdpi");
        JSONArray available = new JSONArray().put(new JSONObject().put("id", "bob").put("nickname", "Bob"));
        for (boolean dark : new boolean[] {false, true}) {
            try (ActivityController<Activity> controller = Robolectric.buildActivity(Activity.class).setup()) {
                NativeUi ui = new NativeUi(controller.get(), dark);
                NativeGroupPicker picker = new NativeGroupPicker(ui, null, (name, members, completion) -> {}, group -> {});
                try {
                    picker.bind(available, null); picker.show(); idle();
                    picker.heading.requestFocus();
                    layout(picker.modal, ui.dp(360), ui.dp(800));
                    LinearLayout row = (LinearLayout) picker.memberRows.getChildAt(0);
                    WebPalette palette = NativeCodePresentation.defaults(ui).palette;
                    assertMemberCheckbox(row, false, palette.input);
                    assertTrue(row.performClick());
                    layout(picker.modal, ui.dp(360), ui.dp(800));
                    assertMemberCheckbox((LinearLayout) picker.memberRows.getChildAt(0), true, palette.primary);
                } finally { picker.dismiss(); }
            }
        }
    }

    private Bitmap rowBackground(View row) {
        android.graphics.drawable.Drawable background = row.getBackground();
        background.setState(new int[] {android.R.attr.state_enabled}); background.setBounds(0, 0, 80, 60);
        Bitmap image = Bitmap.createBitmap(80, 60, Bitmap.Config.ARGB_8888); background.draw(new Canvas(image)); return image;
    }
    @Test public void selectedMembersAndConversationsOnlyAddBordersInMoreContrastWithoutReplacingRows() throws Exception {
        try (ActivityController<Activity> controller = Robolectric.buildActivity(Activity.class).setup()) {
            java.util.Map<String, String> values = new java.util.HashMap<>();
            NativeAppearancePreferences preferences = new NativeAppearancePreferences(new NativeAppearancePreferences.Storage() {
                public String read(String group) { return values.get(group); }
                public boolean save(String group, String value) { values.put(group, value); return true; }
            });
            NativeAppearanceRuntime runtime = new NativeAppearanceRuntime(new NativeTypographyRuntime());
            java.util.function.Supplier<NativeAppearanceSnapshot> refresh = () -> runtime.refresh("light", new NativeTypographyPreferences.Snapshot("normal", 0),
                    preferences.snapshot(), NativeAppearanceSystem.Signals.defaults(), controller.get().getResources().getConfiguration(),
                    controller.get().getResources().getDisplayMetrics(), 360, "en");
            NativeUi ui = new NativeUi(controller.get(), false); ui.appearanceRuntime = runtime; ui.refreshPresentation(refresh.get(), "en");
            JSONObject fixture = fixtures(); JSONArray profiles = fixture.getJSONArray("peopleProfiles"), online = fixture.getJSONArray("peopleOnline");
            NativePeopleModel model = new NativePeopleModel(); model.open("bob", profiles);
            List<String> chosen = new ArrayList<>();
            NativePeopleConversations rail = new NativePeopleConversations(ui, chosen::add, () -> {});
            controller.get().setContentView(rail); rail.bind("alice", model, online, true, id -> person(profiles, id)); layout(rail, 72, 800); idle();
            View conversation = null;
            for (int i = 0; i < rail.items.getChildCount(); i++) if (rail.items.getChildAt(i).isSelected()) conversation = rail.items.getChildAt(i);
            assertNotNull(conversation);
            NativeGroupPicker picker = new NativeGroupPicker(ui, null, (name, members, completion) -> {}, group -> {});
            try {
                picker.selected.add("bob"); picker.bind(new JSONArray().put(person(profiles, "bob")), null); picker.show(); idle();
                View member = picker.memberRows.getChildAt(0);
                for (boolean more : new boolean[] {false, true, false}) {
                    assertNotEquals(NativeAppearancePreferences.Update.INVALID, preferences.update("accessibility", new JSONObject().put("contrast", more ? "more" : "system")));
                    refresh.get(); idle();
                    for (View row : new View[] {member, conversation}) {
                        Bitmap image = rowBackground(row);
                        try { assertEquals("普通选中行仅保留背景，无障碍模式增加描边", !more, image.getPixel(40, 0) == image.getPixel(40, 30)); }
                        finally { image.recycle(); }
                    }
                    assertSame(member, picker.memberRows.getChildAt(0)); assertTrue(((CheckBox) ((LinearLayout) member).getChildAt(0)).isChecked());
                    assertTrue(conversation.isSelected()); assertTrue(conversation.isFocusable()); assertTrue(chosen.isEmpty());
                }
                assertTrue(conversation.performClick()); assertEquals(List.of("bob"), chosen);
                assertTrue(member.performClick()); assertTrue(picker.selected.isEmpty());
            } finally { picker.dismiss(); }
        }
    }
    @Test public void groupPickerPrunesDepartedMembersAndIgnoresClosedAsyncResults() throws Exception {
        JSONObject fixture = fixtures(); JSONArray profiles = fixture.getJSONArray("peopleProfiles"); RuntimeEnvironment.setQualifiers("w360dp-h800dp-mdpi");
        List<NativeGroupPicker.Completion> pending = new ArrayList<>(); java.util.concurrent.atomic.AtomicInteger completed = new java.util.concurrent.atomic.AtomicInteger();
        try (ActivityController<Activity> controller = Robolectric.buildActivity(Activity.class).setup()) {
            NativeUi ui = new NativeUi(controller.get(), false);
            NativeGroupPicker picker = new NativeGroupPicker(ui, null, (name, members, completion) -> pending.add(completion), group -> completed.incrementAndGet()); picker.bind(new JSONArray().put(profiles.getJSONObject(1)).put(profiles.getJSONObject(2)), null); picker.show(); idle();
            picker.selected.add("bob"); picker.bind(new JSONArray().put(profiles.getJSONObject(1)).put(profiles.getJSONObject(2)), null); picker.submit.performClick(); assertFalse(picker.submit.isEnabled()); assertFalse(picker.name.isEnabled());
            pending.remove(0).done(null, "offline"); assertEquals(View.VISIBLE, picker.error.getVisibility()); assertTrue(picker.submit.isEnabled());
            picker.bind(new JSONArray().put(profiles.getJSONObject(2)), null); assertTrue(picker.selected.isEmpty()); assertFalse(picker.submit.isEnabled()); picker.selected.add("carol"); picker.bind(new JSONArray().put(profiles.getJSONObject(2)), null); picker.submit.performClick(); picker.dismiss(); pending.remove(0).done(fixture.getJSONArray("peopleGroups").getJSONObject(0), ""); assertEquals(0, completed.get());
        }
    }

    @Test @Config(sdk = {26, 35}) public void groupPickerKeepsActionsVisibleAndCountsOnOneLineWhenSpaceIsLimited() throws Exception {
        for (int width : new int[] {320, 412, 640}) {
            RuntimeEnvironment.setQualifiers("w" + width + "dp-h800dp-mdpi");
            for (boolean dark : new boolean[] {false, true}) for (String locale : new String[] {"en", "zh-CN", "ja"}) {
                try (ActivityController<Activity> controller = Robolectric.buildActivity(Activity.class).setup()) {
                    NativeUi ui = new NativeUi(controller.get(), dark, locale);
                    NativeGroupPicker picker = new NativeGroupPicker(ui, null, (name, members, completion) -> {}, group -> {});
                    try {
                        picker.bind(new JSONArray(), null); picker.show(); idle();
                        picker.modal.measure(View.MeasureSpec.makeMeasureSpec(ui.dp(width), View.MeasureSpec.EXACTLY), View.MeasureSpec.makeMeasureSpec(ui.dp(800), View.MeasureSpec.AT_MOST));
                        picker.modal.layout(0, 0, ui.dp(width), picker.modal.getMeasuredHeight());
                        assertFalse(picker.submit.isEnabled());
                        assertEquals(1, picker.count.getLineCount());
                        // 子窗口使用生产快照的校准色，不把父级旧 WebPalette 别名当成最终颜色。
                        assertEquals(NativeCodePresentation.defaults(ui).palette.muted, picker.notice.getCurrentTextColor());
                        android.widget.TextView notice = roleText(ui, picker.notice.getText().toString(), "text.secondary");
                        notice.measure(View.MeasureSpec.makeMeasureSpec(picker.notice.getWidth(), View.MeasureSpec.EXACTLY), View.MeasureSpec.makeMeasureSpec(0, View.MeasureSpec.UNSPECIFIED));
                        assertEquals(notice.getTextSize(), picker.notice.getTextSize(), .01f);
                        assertEquals(notice.getMeasuredHeight(), picker.notice.getHeight());
                        assertTrue(picker.memberRows.getChildAt(0).getHeight() >= ui.dp(104));
                        JSONArray people = new JSONArray();
                        for (int i = 0; i < 40; i++) people.put(new JSONObject().put("id", "person-" + i).put("nickname", "Member " + i));
                        picker.bind(people, null);
                        for (int i = 0; i < 31; i++) picker.selected.add("person-" + i);
                        picker.bind(people, null);
                        assertFalse(((android.widget.LinearLayout) picker.memberRows.getChildAt(31)).getChildAt(0).isEnabled());
                        for (int height : new int[] {800, 320, 800}) {
                            picker.modal.measure(View.MeasureSpec.makeMeasureSpec(ui.dp(width), View.MeasureSpec.EXACTLY), View.MeasureSpec.makeMeasureSpec(ui.dp(height), View.MeasureSpec.AT_MOST));
                            picker.modal.layout(0, 0, ui.dp(width), picker.modal.getMeasuredHeight());
                            assertTrue(picker.submit.isEnabled());
                            assertEquals(1, picker.count.getLineCount());
                            assertEquals(1, picker.submit.getLineCount());
                            assertTrue(picker.submit.getWidth() >= ui.dp(112));
                            assertTrue(picker.submit.getWidth() < picker.actions.getWidth() - picker.actions.getPaddingLeft() - picker.actions.getPaddingRight());
                            assertTrue(picker.count.getLayout().getLineMax(0) <= picker.count.getWidth() + 1);
                            assertTrue(picker.modal.panel.height() <= ui.dp(height - 32));
                            assertTrue(picker.actions.getBottom() <= picker.content.getHeight() - ui.dp(1));
                            assertTrue(picker.scroll.getHeight() > 0);
                            int footerTop = picker.actions.getTop();
                            picker.scroll.scrollTo(0, picker.body.getHeight());
                            assertEquals(footerTop, picker.actions.getTop());
                        }
                    } finally { picker.dismiss(); }
                }
            }
        }
    }

    @Test public void onlineMenuMatchesMobileActionsUpdatesPresenceAndDismissesBeforeNavigation() throws Exception {
        JSONObject fixture = fixtures(); JSONArray profiles = fixture.getJSONArray("peopleProfiles"), online = fixture.getJSONArray("peopleOnline");
        for (int width : new int[] {320,360,412}) { RuntimeEnvironment.setQualifiers("w" + width + "dp-h800dp-mdpi"); for (boolean dark : new boolean[] {false,true}) {
            try (ActivityController<Activity> controller = Robolectric.buildActivity(Activity.class).setup()) {
                NativeUi ui = new NativeUi(controller.get(), dark); ui.avatars = avatars(); NativePeopleModel model = new NativePeopleModel(); model.groups(fixture.getJSONArray("peopleGroups")); model.unread.put("online-room", 12); model.unread.put("carol", 2);
                List<String> actions = new ArrayList<>();
                NativePeopleMenu menu = new NativePeopleMenu(ui, () -> actions.add("inbox"), actions::add, () -> actions.add("new"));
                android.widget.FrameLayout host = new android.widget.FrameLayout(controller.get()); NativeUi.Header header = ui.new Header("New chat", "Mobile project", () -> {}, () -> {}, () -> {});
                header.bindPeople(List.of(profiles.getJSONObject(0), profiles.getJSONObject(1), profiles.getJSONObject(2)), 14); host.addView(header, new android.widget.FrameLayout.LayoutParams(-1, 50)); controller.get().setContentView(host); layout(host, width, 800); idle();
                menu.bind("alice", online, model, id -> person(profiles, id)); menu.show(header.online); idle(); View root = menu.popover.panel();
                assertEquals("The Web menu shrink-wraps to its 210px minimum", 210, root.getWidth());
                for (View option : menu.options) {
                    android.widget.LinearLayout button = (android.widget.LinearLayout) option;
                    for (int i = 0; i < button.getChildCount(); i++) if (button.getChildAt(i) instanceof android.widget.TextView) {
                        android.widget.TextView text = (android.widget.TextView) button.getChildAt(i);
                        if (text.getText().toString().matches("[0-9]+\\+?")) {
                            android.widget.TextView badge = roleText(ui, text.getText().toString(), "text.meta");
                            badge.setMinimumHeight(ui.dp(17)); badge.setMinWidth(ui.dp(17)); badge.setPadding(ui.dp(4), 0, ui.dp(4), 0);
                            badge.measure(View.MeasureSpec.makeMeasureSpec(0, View.MeasureSpec.UNSPECIFIED), View.MeasureSpec.makeMeasureSpec(0, View.MeasureSpec.UNSPECIFIED));
                            assertEquals(badge.getTextSize(), text.getTextSize(), .01f);
                            assertTrue("Fractional text sizing retains badge min-width", text.getWidth() >= ui.dp(17));
                            assertEquals(badge.getMeasuredWidth(), text.getWidth()); assertEquals(badge.getMeasuredHeight(), text.getHeight());
                        }
                    }
                }
                String suffix = width + (dark ? "-dark" : "-light"); snapshot(root, "online-menu-" + suffix);
                JSONArray rows = new JSONArray(), options = new JSONArray(); for (View row : menu.rows) rows.put(box(row, root)); for (View option : menu.options) options.put(box(option, root));
                JSONObject geometry = new JSONObject().put("panel", box(root, root)).put("rows", rows).put("options", options);
                java.nio.file.Files.writeString(new File(System.getProperty("spool.ui.artifacts"), "native-online-menu-" + suffix + ".json").toPath(), geometry.toString(2));
                assertEquals(List.of("inbox", "online-room", "new", "group-mobile", "bob", "carol"), menu.options.stream().map(view -> view.getTag().toString()).toList());
                menu.options.get(4).performClick(); assertFalse(menu.isShowing()); assertEquals(List.of("bob"), actions);
                menu.bind("alice", new JSONArray().put(online.getJSONObject(0)), model, id -> person(profiles, id)); menu.show(header.online); idle(); assertEquals(4, menu.options.size());
                menu.options.get(2).performClick(); assertEquals(List.of("bob", "new"), actions); assertFalse(menu.isShowing()); ui.avatars.clear();
            }
        }}
    }
}
