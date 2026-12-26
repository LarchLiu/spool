package com.cloudgeek.spool.android;

import static org.junit.Assert.*;

import android.app.Activity;
import android.content.res.ColorStateList;
import android.graphics.Bitmap;
import android.graphics.Canvas;
import android.graphics.drawable.Drawable;
import android.os.Looper;
import android.view.View;
import android.view.ViewGroup;
import android.widget.LinearLayout;
import android.widget.TextView;
import java.util.ArrayList;
import java.util.HashMap;
import java.util.List;
import java.util.Map;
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

@RunWith(org.robolectric.RobolectricTestRunner.class)
@Config(sdk = {26, 35})
@GraphicsMode(GraphicsMode.Mode.NATIVE)
@LooperMode(LooperMode.Mode.PAUSED)
public class NativeChatBindingRegressionTest {
    private static final class Scene implements AutoCloseable {
        final ActivityController<Activity> controller;
        final LinearLayout root;
        final NativeUi ui;
        final NativeTypographyRuntime typography = new NativeTypographyRuntime();
        final NativeAppearanceRuntime appearance = new NativeAppearanceRuntime(typography);
        final NativeAppearancePreferences preferences;
        final NativeChatPresentation presentation;
        String size = "normal", theme = "light";
        Scene() {
            RuntimeEnvironment.setQualifiers("w1000dp-h800dp-mdpi");
            controller = Robolectric.buildActivity(Activity.class).setup();
            ui = new NativeUi(controller.get(), false, "en");
            root = ui.column();
            Map<String, String> storage = new HashMap<>();
            preferences = new NativeAppearancePreferences(new NativeAppearancePreferences.Storage() {
                public String read(String group) { return storage.get(group); }
                public boolean save(String group, String value) { storage.put(group, value); return true; }
            });
            refresh(); presentation = new NativeChatPresentation(root, ui, typography, appearance);
        }
        void refresh() {
            appearance.refresh(theme, new NativeTypographyPreferences.Snapshot(size, 0), preferences.snapshot(),
                    NativeAppearanceSystem.Signals.defaults(), root.getResources().getConfiguration(),
                    root.getResources().getDisplayMetrics(), 1000, "en");
        }
        void attach() { controller.get().setContentView(root); frames(); }
        void frames() {
            for (int i = 0; i < 6; i++) {
                root.measure(View.MeasureSpec.makeMeasureSpec(1000, View.MeasureSpec.EXACTLY),
                        View.MeasureSpec.makeMeasureSpec(800, View.MeasureSpec.EXACTLY));
                root.layout(0, 0, 1000, 800);
                root.getViewTreeObserver().dispatchOnPreDraw();
                Shadows.shadowOf(Looper.getMainLooper()).idle();
            }
        }
        NativeUi.ChoiceButton choice(boolean permission, boolean danger) {
            NativeUi.ChoiceButton choice = ui.new ChoiceButton(permission, () -> {});
            choice.bind(permission ? "Permission" : "Model", permission ? "shield-question" : "codex", "Choose");
            choice.setDanger(danger); choice.bindChatRole();
            root.addView(choice, new LinearLayout.LayoutParams(-2, -2));
            return choice;
        }
        NativeMessage message(String source) {
            NativeMessage message = new NativeMessage(ui, source, true, "User", 0, false, ignored -> {});
            root.addView(message, new LinearLayout.LayoutParams(-1, -2)); frames(); return message;
        }
        @Override public void close() { presentation.close(); controller.close(); }
    }

    private static void ink(Scene scene, NativeUi.ChoiceButton choice, String role) {
        int expected = scene.presentation.color(role);
        assertEquals("Business label and icons must keep the same state ink", expected, choice.label.getCurrentTextColor());
        assertEquals(expected, choice.chevron.getImageTintList().getDefaultColor());
        Drawable symbol = choice.symbol.getDrawable();
        Bitmap bitmap = Bitmap.createBitmap(32, 32, Bitmap.Config.ARGB_8888);
        try {
            symbol.setBounds(0, 0, 32, 32); symbol.draw(new Canvas(bitmap));
            int opaque = 0;
            for (int y = 0; y < 32; y++) for (int x = 0; x < 32; x++) {
                int pixel = bitmap.getPixel(x, y);
                if (android.graphics.Color.alpha(pixel) == 255) { assertEquals(expected, pixel); opaque++; }
            }
            assertTrue("The actual symbol must paint its state color", opaque > 0);
        } finally { bitmap.recycle(); }
    }

    @Test public void choiceInkSurvivesFirstAttachPredrawTypographyPaletteAndRepeatedBinding() throws Exception {
        try (Scene scene = new Scene()) {
            NativeUi.ChoiceButton normal = scene.choice(false, false), danger = scene.choice(true, true);
            ink(scene, normal, "muted"); ink(scene, danger, "primary");
            scene.attach(); ink(scene, normal, "muted"); ink(scene, danger, "primary");
            for (String size : new String[] {"large", "small", "normal"}) {
                scene.size = size; scene.refresh(); scene.frames();
                assertEquals(NativeTypography.resolve("text.ui", size).fontSizeSp, normal.label.getTextSize(), .01f);
                assertEquals(normal.label.getTextSize(), danger.label.getTextSize(), .01f);
                ink(scene, normal, "muted"); ink(scene, danger, "primary");
                normal.bindChatRole(); danger.bindChatRole();
                normal.bind("Model", "codex", "Choose"); danger.bind("Permission", "shield-question", "Choose");
                scene.frames(); ink(scene, normal, "muted"); ink(scene, danger, "primary");
            }
            for (String theme : new String[] {"dark", "light"}) {
                scene.theme = theme; scene.refresh(); scene.frames();
                ink(scene, normal, "muted"); ink(scene, danger, "primary");
            }
            assertEquals(NativeAppearancePreferences.Update.SAVED,
                    scene.preferences.update("accessibility", new JSONObject().put("contrast", "more")));
            scene.refresh(); scene.frames(); ink(scene, normal, "muted"); ink(scene, danger, "primary");
            assertEquals(scene.presentation.color("text"), normal.label.getCurrentTextColor());
            assertEquals(NativeAppearancePreferences.Update.SAVED,
                    scene.preferences.update("accessibility", new JSONObject().put("contrast", "system")));
            scene.refresh(); scene.frames(); ink(scene, normal, "muted"); ink(scene, danger, "primary");
            // 通用排版和配色会使用平台的两种颜色 setter。
            normal.label.setTextColor(scene.presentation.color("text"));
            danger.label.setTextColor(ColorStateList.valueOf(scene.presentation.color("text")));
            ink(scene, normal, "muted"); ink(scene, danger, "primary");
            scene.root.removeView(normal); scene.root.removeView(danger);
            scene.root.addView(normal); scene.root.addView(danger); scene.frames();
            ink(scene, normal, "muted"); ink(scene, danger, "primary");
        }
    }

    @Test public void normalChoiceActivatedPressedHoveredAndDisabledStatesRetainTheirBusinessInk() {
        try (Scene scene = new Scene()) {
            NativeUi.ChoiceButton normal = scene.choice(false, false), permission = scene.choice(true, false);
            scene.attach();
            normal.setActivated(true); permission.setActivated(true);
            scene.size = "large"; scene.refresh(); scene.frames();
            ink(scene, normal, "text"); ink(scene, permission, "muted");
            normal.setEnabled(false); permission.setEnabled(false);
            scene.size = "small"; scene.refresh(); scene.frames();
            ink(scene, normal, "muted"); ink(scene, permission, "muted");
            assertEquals(.45f, normal.getAlpha(), .01f);
            normal.setEnabled(true); permission.setEnabled(true); normal.setActivated(false); permission.setActivated(false);
            normal.setPressed(true); permission.setHovered(true);
            scene.theme = "dark"; scene.refresh(); scene.frames();
            ink(scene, normal, "text"); ink(scene, permission, "text");
            normal.setPressed(false); permission.setHovered(false); scene.frames();
            ink(scene, normal, "muted"); ink(scene, permission, "muted");
            permission.setDanger(true); permission.setEnabled(false); scene.frames(); ink(scene, permission, "primary");
            permission.setDanger(false); scene.frames(); ink(scene, permission, "muted");
        }
    }

    private static List<TextView> texts(View view) {
        List<TextView> result = new ArrayList<>();
        if (view instanceof TextView) result.add((TextView) view);
        if (view instanceof ViewGroup) {
            ViewGroup group = (ViewGroup) view;
            for (int i = 0; i < group.getChildCount(); i++) result.addAll(texts(group.getChildAt(i)));
        }
        return result;
    }
    private static List<TextView> bodies(NativeMessage message) { return texts(message.content); }

    private void classificationSwitch(boolean richFirst) {
        String first = "The unchanged first paragraph.";
        String plain = first + "\n\nThe second paragraph.", rich = first + "\n\nThe **second** paragraph.";
        try (Scene scene = new Scene()) {
            scene.size = "large"; scene.refresh(); scene.attach();
            NativeMessage message = scene.message(richFirst ? rich : plain);
            TextView retained = bodies(message).get(0);
            for (boolean isRich : new boolean[] {!richFirst, richFirst, !richFirst}) {
                String source = isRich ? rich : plain;
                message.bindSource(source); scene.frames();
                assertEquals(!isRich, NativeMarkdown.chatPlaintext(message.content.getChildAt(0)));
                assertSame("A classification switch rebinds, not replaces, the unchanged paragraph", retained, bodies(message).get(0));
                NativeMessage fresh = scene.message(source);
                List<TextView> actual = bodies(message), expected = bodies(fresh);
                assertEquals(2, actual.size()); assertEquals(2, expected.size());
                // 与新建的正式消息比较当前角色度量，避免将富文本的具体字号写死。
                for (int i = 0; i < actual.size(); i++) {
                    assertEquals(expected.get(i).getTextSize(), actual.get(i).getTextSize(), .01f);
                    assertEquals(((NativeTextView) expected.get(i)).lineBox, ((NativeTextView) actual.get(i)).lineBox, .01f);
                }
                assertEquals(actual.get(1).getTextSize(), retained.getTextSize(), .01f);
                assertEquals(((NativeTextView) actual.get(1)).lineBox, ((NativeTextView) retained).lineBox, .01f);
                if (!isRich) assertEquals(NativeTypography.resolve("text.body", "large").fontSizeSp, retained.getTextSize(), .01f);
                scene.root.removeView(fresh);
            }
        }
    }
    @Test public void plaintextToRichRebindsTheUnchangedFirstParagraphAndCanSwitchBack() { classificationSwitch(false); }
    @Test public void richToPlaintextRebindsTheUnchangedFirstParagraphAndCanSwitchBack() { classificationSwitch(true); }

    @Test public void bidirectionalClassificationSwitchKeepsTheWholeDocumentFoldBudget() {
        String first = ("An unchanged line.\n").repeat(14).stripTrailing();
        String plain = first + "\n\nSecond paragraph.", rich = first + "\n\n**Second** paragraph.";
        try (Scene scene = new Scene()) {
            scene.size = "large"; scene.refresh(); scene.attach();
            NativeMessage message = scene.message(rich); TextView retained = bodies(message).get(0);
            for (String source : new String[] {plain, rich, plain}) {
                message.bindSource(source); scene.frames();
                assertSame(retained, bodies(message).get(0));
                boolean plaintext = NativeMarkdown.chatPlaintext(message.content.getChildAt(0));
                int budget = plaintext ? Math.round(((NativeTextView) retained).lineBox * 8)
                        : Math.round(14 * 1.75f * 8 * scene.root.getResources().getDisplayMetrics().scaledDensity);
                assertEquals(budget, message.content.getHeight());
                assertSame(message.bubble, message.toggle.getParent()); assertEquals(View.VISIBLE, message.toggle.getVisibility());
                assertTrue(message.toggle.performClick()); scene.frames();
                assertTrue(message.content.expanded); assertTrue(message.content.getHeight() > budget);
                assertEquals(message.content.getChildAt(0).getHeight(), message.content.getHeight());
                assertTrue(message.toggle.performClick()); scene.frames();
                assertFalse(message.content.expanded); assertEquals(budget, message.content.getHeight());
            }
        }
    }
}
