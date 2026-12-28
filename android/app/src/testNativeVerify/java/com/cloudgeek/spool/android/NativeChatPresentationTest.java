package com.cloudgeek.spool.android;

import static org.junit.Assert.*;

import android.content.Intent;
import android.graphics.Bitmap;
import android.graphics.Canvas;
import android.graphics.Typeface;
import android.os.Looper;
import android.text.Editable;
import android.text.Spanned;
import android.view.View;
import android.view.ViewGroup;
import android.widget.EditText;
import android.widget.TextView;
import java.util.ArrayList;
import java.util.List;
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
@Config(sdk = {26, 35})
@GraphicsMode(GraphicsMode.Mode.NATIVE)
@LooperMode(LooperMode.Mode.PAUSED)
public class NativeChatPresentationTest {
    private ActivityController<NativeVisualProbeActivity> scene(int width) {
        RuntimeEnvironment.setQualifiers("w" + width + "dp-h800dp-mdpi");
        Intent intent = new Intent(RuntimeEnvironment.getApplication(), NativeVisualProbeActivity.class)
                .putExtra("screen", "chat-roles").putExtra("locale", "en");
        return Robolectric.buildActivity(NativeVisualProbeActivity.class, intent).setup();
    }

    private void frames(NativeVisualProbeActivity activity, int width) {
        View root = activity.findViewById(android.R.id.content);
        for (int i = 0; i < 8; i++) {
            root.measure(View.MeasureSpec.makeMeasureSpec(width, View.MeasureSpec.EXACTLY),
                    View.MeasureSpec.makeMeasureSpec(800, View.MeasureSpec.EXACTLY));
            root.layout(0, 0, width, 800);
            root.getViewTreeObserver().dispatchOnPreDraw();
            Shadows.shadowOf(Looper.getMainLooper()).idle();
        }
    }

    private NativeMarkwonHistory history(NativeVisualProbeActivity activity) { return (NativeMarkwonHistory) activity.typographyView("markwon"); }
    private NativeUi.Composer composer(NativeVisualProbeActivity activity) { return (NativeUi.Composer) activity.typographyView("composer"); }
    private NativeMessage user(NativeVisualProbeActivity activity) {
        NativeMessage view = mountedMessage(history(activity), true); assertNotNull("必须读取当前已挂载的用户消息，而非旧 holder 的探针引用", view); return view;
    }
    private NativeMessage mountedMessage(View view, boolean plain) {
        if (view instanceof NativeMessage) {
            NativeMessage message = (NativeMessage) view;
            if (message.content.getChildCount() > 0 && NativeMarkdown.chatPlaintext(message.content.getChildAt(0)) == plain
                    && message.getGlobalVisibleRect(new android.graphics.Rect())) return message;
        }
        if (view instanceof ViewGroup) {
            ViewGroup group = (ViewGroup) view;
            for (int i = 0; i < group.getChildCount(); i++) {
                NativeMessage found = mountedMessage(group.getChildAt(i), plain); if (found != null) return found;
            }
        }
        return null;
    }
    private List<TextView> texts(View view) {
        List<TextView> result = new ArrayList<>();
        if (view instanceof TextView) result.add((TextView) view);
        if (view instanceof ViewGroup) {
            ViewGroup group = (ViewGroup) view;
            for (int i = 0; i < group.getChildCount(); i++) result.addAll(texts(group.getChildAt(i)));
        }
        return result;
    }
    private TextView body(NativeMessage message) { return texts(message.content).get(0); }
    private void assertComposerHint(NativeUi.Composer composer, NativeAppearanceSnapshot snapshot) {
        String background = snapshot.themePalette.colors.get("--elevated");
        String hint = String.format(java.util.Locale.ROOT, "#%06X", composer.input.getCurrentHintTextColor() & 0xffffff);
        double target = snapshot.moreContrast ? 7 : 4.5;
        double contrast = NativePaletteColor.contrastRatio(hint, background);
        assertTrue("提示文字必须可读", contrast >= target);
        assertTrue("提示文字应接近局部最低可读阈值", contrast < target + .15);
        assertTrue("提示文字应弱于正文", contrast < NativePaletteColor.contrastRatio(snapshot.themePalette.colors.get("--text"), background));
    }

    private void assertComposerBorder(NativeUi.Composer composer, int expected) {
        Bitmap bitmap = Bitmap.createBitmap(composer.box.getWidth(), composer.box.getHeight(), Bitmap.Config.ARGB_8888);
        try { composer.box.draw(new Canvas(bitmap)); assertEquals(expected, bitmap.getPixel(bitmap.getWidth() / 2, 0)); }
        finally { bitmap.recycle(); }
    }

    private int backgroundPixel(View view, int x, int y) {
        Bitmap image = Bitmap.createBitmap(view.getWidth(), view.getHeight(), Bitmap.Config.ARGB_8888);
        try { view.getBackground().setBounds(0, 0, view.getWidth(), view.getHeight()); view.getBackground().draw(new Canvas(image)); return image.getPixel(x, y); }
        finally { image.recycle(); }
    }

    @Test public void chatPickersKeepFocusAndActivationAndSendIconChangesKeepPrimaryHover() throws Exception {
        try (ActivityController<NativeVisualProbeActivity> controller = scene(600)) {
            NativeVisualProbeActivity activity = controller.get(); frames(activity, 600);
            NativeUi.Composer composer = composer(activity);
            for (String theme : new String[] {"light", "dark"}) {
                activity.chatTheme(theme); frames(activity, 600);
                NativeAppearanceSnapshot snapshot = activity.appearanceSnapshot(); WebPalette p = snapshot.palette;
                for (NativeUi.ChoiceButton picker : new NativeUi.ChoiceButton[] {composer.model, composer.permission}) {
                    picker.setEnabled(true); picker.setFocusableInTouchMode(true); assertTrue(picker.requestFocus());
                    picker.refreshDrawableState();
                    assertEquals(snapshot.themePalette.color("--focus-ring"), backgroundPixel(picker, picker.getWidth() / 2, 0));
                    picker.setPressed(true); picker.refreshDrawableState();
                    assertEquals(p.controlActive, backgroundPixel(picker, picker.getWidth() / 2, picker.getHeight() / 2));
                    picker.setPressed(false); picker.setHovered(true); picker.refreshDrawableState();
                    assertEquals(p.controlHover, backgroundPixel(picker, picker.getWidth() / 2, picker.getHeight() / 2));
                    picker.setHovered(false); picker.setActivated(true); picker.refreshDrawableState();
                    assertEquals(p.controlActive, backgroundPixel(picker, picker.getWidth() / 2, picker.getHeight() / 2));
                    assertEquals(snapshot.themePalette.color("--focus-ring"), backgroundPixel(picker, picker.getWidth() / 2, 0));
                    picker.setActivated(false); picker.clearFocus();
                }
                composer.send.setEnabled(true);
                for (String kind : new String[] {"stop", "spinner"}) {
                    composer.send.setKind(kind); composer.send.setHovered(true); composer.send.refreshDrawableState();
                    assertEquals(p.primaryHover, backgroundPixel(composer.send, composer.send.getWidth() / 2, composer.send.getHeight() / 2));
                    composer.send.setHovered(false);
                }
                composer.send.setKind("send");
            }
        }
    }

    @Test public void typographySpansPreserveBoldAndItalicInMeasurementAndDrawing() {
        TextView view = new TextView(RuntimeEnvironment.getApplication());
        android.text.style.MetricAffectingSpan[] spans = {
                new NativeChatPresentation.HeadingMetrics(1, NativeTypography.resolve("text.heading.lg", "normal"), view),
                new NativeChatPresentation.ReadingFace("serif"),
                new NativeCodePresentation.InlineMetrics(16)
        };
        Typeface[] sources = {null, Typeface.DEFAULT, Typeface.DEFAULT_BOLD,
                Typeface.create("sans-serif", Typeface.ITALIC), Typeface.create("sans-serif", Typeface.BOLD_ITALIC)};
        int[] expected = {Typeface.NORMAL, Typeface.NORMAL, Typeface.BOLD, Typeface.ITALIC, Typeface.BOLD_ITALIC};
        for (android.text.style.MetricAffectingSpan span : spans) for (int i = 0; i < sources.length; i++) {
            android.text.TextPaint measured = new android.text.TextPaint(), drawn = new android.text.TextPaint();
            measured.setTypeface(sources[i]); drawn.setTypeface(sources[i]);
            span.updateMeasureState(measured); span.updateDrawState(drawn);
            assertEquals(span.getClass().getSimpleName(), expected[i], measured.getTypeface().getStyle());
            assertEquals(measured.getTypeface(), drawn.getTypeface());
            assertEquals(measured.getTextSize(), drawn.getTextSize(), .001f);
            assertEquals(measured.measureText("Bold italic code"), drawn.measureText("Bold italic code"), .001f);
        }
    }

    @Test public void singleParagraphUserBubbleHasNoTrailingParagraphGap() throws Exception {
        try (ActivityController<NativeVisualProbeActivity> controller = scene(600)) {
            NativeVisualProbeActivity activity = controller.get(); frames(activity, 600);
            assertTrue(history(activity).probePosition(0)); frames(activity, 600);
            user(activity).bindSource("Single paragraph");
            for (String mode : new String[] {"normal", "small", "large"}) {
                activity.selectTypography(mode); frames(activity, 600);
                NativeMessage message = user(activity);
                ViewGroup flow = (ViewGroup) message.content.getChildAt(0);
                assertEquals(1, flow.getChildCount()); assertEquals(1, body(message).getLineCount());
                View paragraph = flow.getChildAt(0);
                assertEquals(0, paragraph.getTop()); assertEquals(flow.getHeight(), paragraph.getBottom(), 1f);
                assertEquals(flow.getHeight(), message.content.getHeight());
                assertEquals(message.bubble.getPaddingTop() + message.content.getHeight() + message.bubble.getPaddingBottom(), message.bubble.getHeight());
            }
        }
    }

    @Test public void threeModesAtNarrowAndWideWidthsUseIndependentProductionRoleExpectations() throws Exception {
        for (int width : new int[] {360, 600, 1000}) try (ActivityController<NativeVisualProbeActivity> controller = scene(width)) {
            NativeVisualProbeActivity activity = controller.get(); frames(activity, width);
            assertTrue(history(activity).probePosition(0)); frames(activity, width);
            String[] modes = {"small", "normal", "large"};
            float[] bodies = {14, 15, 18}, inputs = width < 720 ? new float[] {16, 16, 18} : new float[] {14, 15, 18};
            float[] controls = {13, 14, 16}, metadata = {11, 12, 13};
            NativeUi.Composer composer = composer(activity);
            Editable editable = composer.input.getText();
            assertTrue(composer.input.requestFocus()); composer.input.setSelection(2, 8);
            Object composing = new Object();
            editable.setSpan(composing, 3, 7, Spanned.SPAN_COMPOSING | Spanned.SPAN_EXCLUSIVE_EXCLUSIVE);
            for (int i = 0; i < modes.length; i++) {
                activity.selectTypography(modes[i]); frames(activity, width);
                assertEquals(bodies[i], body(user(activity)).getTextSize(), .01f);
                assertEquals(inputs[i], composer.input.getTextSize(), .01f);
                if (width >= 400) {
                    assertEquals(metadata[i], composer.model.label.getTextSize(), .01f);
                    assertEquals(metadata[i], composer.permission.label.getTextSize(), .01f);
                } else {
                    // 360dp 沿用正式 Composer 的图标收起策略，隐藏文字在显示时再消费当前版本。
                    assertEquals(View.GONE, composer.model.label.getVisibility()); assertEquals(View.GONE, composer.permission.label.getVisibility());
                }
                assertEquals(controls[i], ((TextView) activity.typographyView("navigation")).getTextSize(), .01f);
                assertEquals(metadata[i], ((TextView) activity.typographyView("metadata")).getTextSize(), .01f);
                assertTrue(((TextView) activity.typographyView("metadata")).getFontFeatureSettings().contains("tnum"));
                assertSame(composer, composer(activity)); assertSame(editable, composer.input.getText());
                assertEquals(2, composer.input.getSelectionStart()); assertEquals(8, composer.input.getSelectionEnd());
                assertEquals(3, editable.getSpanStart(composing)); assertEquals(7, editable.getSpanEnd(composing)); assertTrue(composer.input.hasFocus());
                assertEquals(32, composer.send.getWidth()); assertEquals(32, composer.send.getHeight());
                assertTrue(user(activity).content.getHeight() <= Math.round(bodies[i] * 1.75f * 8) + 1);
                assertTrue(composer.model.getHeight() >= 30); assertTrue(composer.permission.getHeight() >= 32);
            }
        }
    }

    @Test public void editorFloorUsesTheViewportBoundaryNotThePaddedInputWidth() throws Exception {
        for (int width : new int[] {720, 721}) try (ActivityController<NativeVisualProbeActivity> controller = scene(width)) {
            NativeVisualProbeActivity activity = controller.get(); frames(activity, width);
            NativeUi.Composer composer = composer(activity);
            float expected = width == 720 ? 16 : 15;
            assertEquals(expected, composer.input.getTextSize(), .01f);
            activity.updateAppearance("layout", new JSONObject("{\"density\":\"comfortable\"}"));
            activity.updateAppearance("reading", new JSONObject("{\"reading_width\":\"narrow\"}")); frames(activity, width);
            assertEquals(expected, composer.input.getTextSize(), .01f);
            activity.selectTypography("large"); frames(activity, width); assertEquals(18f, composer.input.getTextSize(), .01f);
        }
    }

    @Test @Config(sdk = {26, 34, 35}) public void nativeReadingSpacingReflowsAnActiveDragWithoutManualMeasurementCopies() throws Exception {
        try (ActivityController<NativeVisualProbeActivity> controller = scene(360)) {
            NativeVisualProbeActivity activity = controller.get(); frames(activity, 360);
            NativeMarkwonHistory history = history(activity);
            String source = "Spacing paragraph with 中文、日本語 and English words. ".repeat(80);
            history.begin(); history.markdown("spacing", source + "\n\nTail."); history.end();
            NativeMarkwonHistoryTest.await(history); frames(activity, 360);
            TextView paragraph = texts(history).stream().filter(view -> view.getText().toString().startsWith("Spacing paragraph")).findFirst().orElseThrow();
            int height = paragraph.getLayout().getHeight();
            NativeUi.Composer composer = composer(activity);
            android.text.Layout inputLayout = composer.input.getLayout();
            for (int i = 0; i < 120; i++) activity.findViewById(android.R.id.content).getViewTreeObserver().dispatchOnPreDraw();
            assertSame("未改变的原生输入布局保持不变", inputLayout, composer.input.getLayout());
            assertEquals("正式控件不逐帧复制度量或排队手工 StaticLayout", 0, activity.chatTypography().measurements);
            long now = android.os.SystemClock.uptimeMillis();
            NativeMarkwonInteractionTest.touch(history, now, now, android.view.MotionEvent.ACTION_DOWN, 200, 180);
            NativeMarkwonInteractionTest.touch(history, now, now + 30, android.view.MotionEvent.ACTION_MOVE, 200, 220);
            NativeMarkwonInteractionTest.touch(history, now, now + 60, android.view.MotionEvent.ACTION_MOVE, 200, 250);
            assertEquals(androidx.recyclerview.widget.RecyclerView.SCROLL_STATE_DRAGGING, history.getScrollState());
            int first = history.metrics().getInt("firstVisible"), top = history.metrics().getInt("firstTop");
            activity.updateAppearance("reading", new JSONObject().put("reading_spacing", "relaxed")); frames(activity, 360);
            assertTrue("生产行距更新必须实际增加段落高度", paragraph.getLayout().getHeight() > height);
            assertEquals("行距重排保留手指所在的逻辑行", first, history.metrics().getInt("firstVisible"));
            assertEquals("行距重排不能将正在拖动的视口拉回末尾", top, history.metrics().getInt("firstTop"));
            assertEquals("行距变化仍由原生布局及 Markdown worker 消费", 0, activity.chatTypography().measurements);
            NativeMarkwonInteractionTest.touch(history, now, now + 2000, android.view.MotionEvent.ACTION_UP, 200, 250);
        }
    }

    @Test public void paletteOnlyPaintsAndLayoutShapeMotionKeepTheSameInputAndMeasurementContract() throws Exception {
        try (ActivityController<NativeVisualProbeActivity> controller = scene(360)) {
            NativeVisualProbeActivity activity = controller.get(); frames(activity, 360);
            history(activity).probePosition(0); frames(activity, 360);
            NativeTypographySession session = activity.chatTypography();
            NativeUi.Composer composer = composer(activity); Editable text = composer.input.getText(); String draft = text.toString();
            composer.input.requestFocus(); composer.input.setSelection(1, 6);
            NativeAppearanceSnapshot before = activity.appearanceSnapshot();
            assertComposerHint(composer, before);
            assertComposerBorder(composer, NativeSyntaxEngine.color(NativeThemeData.classic(false).get("--border-strong")));
            int measurements = session.measurements, applications = session.applications;
            android.text.Layout bodyLayout = body(user(activity)).getLayout();
            activity.chatTheme("dark"); frames(activity, 360);
            NativeAppearanceSnapshot color = activity.appearanceSnapshot();
            assertTrue(color.paletteRevision > before.paletteRevision);
            assertEquals(before.typographyRevision, color.typographyRevision); assertEquals(before.layoutRevision, color.layoutRevision);
            assertEquals(measurements, session.measurements); assertEquals(applications, session.applications);
            assertSame(bodyLayout, body(user(activity)).getLayout());
            WebPalette colors = color.palette;
            assertTrue(NativeThemePalette.audit(color.themePalette.colors, false).isEmpty());
            assertEquals(colors.text, body(user(activity)).getCurrentTextColor());
            assertEquals(colors.muted, user(activity).footer.time.getCurrentTextColor());
            assertEquals(colors.text, composer.input.getCurrentTextColor());
            assertComposerHint(composer, color);
            assertComposerBorder(composer, NativeSyntaxEngine.color(NativeThemeData.classic(true).get("--border-strong")));
            assertEquals(colors.onPrimary, composer.send.getImageTintList().getDefaultColor());
            Bitmap bitmap = Bitmap.createBitmap(32, 32, Bitmap.Config.ARGB_8888);
            try { composer.send.draw(new Canvas(bitmap)); assertEquals(colors.primary, bitmap.getPixel(16, 4)); }
            finally { bitmap.recycle(); }
            activity.updateAppearance("accessibility", new JSONObject("{\"contrast\":\"more\",\"transparency\":\"reduce\"}")); frames(activity, 360);
            NativeAppearanceSnapshot enhanced = activity.appearanceSnapshot();
            assertTrue(NativeThemePalette.audit(enhanced.themePalette.colors, true).isEmpty());
            assertEquals(enhanced.palette.muted, user(activity).footer.time.getCurrentTextColor());
            assertComposerHint(composer, enhanced);
            assertComposerBorder(composer, enhanced.palette.borderStrong);
            assertEquals(enhanced.palette.header, ((android.graphics.drawable.ColorDrawable) activity.typographyView("header").getBackground()).getColor());
            assertEquals(measurements, session.measurements); assertSame(bodyLayout, body(user(activity)).getLayout());
            int padding = composer.input.getPaddingTop(), horizontal = composer.getPaddingLeft(), bottom = composer.getPaddingBottom();
            activity.updateAppearance("layout", new JSONObject("{\"density\":\"comfortable\"}")); frames(activity, 360);
            NativeAppearanceSnapshot layout = activity.appearanceSnapshot();
            assertTrue(layout.layoutRevision > color.layoutRevision); assertEquals(color.typographyRevision, layout.typographyRevision);
            assertTrue(composer.input.getPaddingTop() > padding); assertEquals(16f, composer.input.getTextSize(), .01f);
            assertEquals(horizontal, composer.getPaddingLeft()); assertTrue(composer.getPaddingBottom() > bottom);
            assertEquals("正式聊天由原生 Layout 消费密度变化，不重做手工 StaticLayout", measurements, session.measurements);
            measurements = session.measurements;
            composer.send.setKind("spinner");
            float corner = ReflectionHelpers.getField(composer.box, "radius");
            activity.updateAppearance("layout", new JSONObject("{\"corner_style\":\"rounded\"}"));
            activity.updateAppearance("accessibility", new JSONObject("{\"motion\":\"reduce\"}")); frames(activity, 360);
            assertNull(ReflectionHelpers.getField(composer.send, "spin"));
            assertEquals(corner * 1.5f, ReflectionHelpers.<Float>getField(composer.box, "radius"), .01f);
            assertArrayEquals(new float[] {29,29,29,29,8,8,29,29}, ((android.graphics.drawable.GradientDrawable) user(activity).bubble.getBackground()).getCornerRadii(), .01f);
            assertEquals(layout.layoutRevision, activity.appearanceSnapshot().layoutRevision);
            assertEquals(measurements, session.measurements);
            assertSame(composer, composer(activity)); assertSame(text, composer.input.getText()); assertEquals(draft, text.toString());
            assertEquals(1, composer.input.getSelectionStart()); assertEquals(6, composer.input.getSelectionEnd());
            assertEquals(32, composer.send.getHeight());
            // 新提交的显式低对比覆盖被拒绝，当前已校准色板与度量仍保持不变。
            activity.updateAppearance("palette", new JSONObject("{\"theme_style\":\"custom\",\"custom_colors\":{\"base\":\"spool\",\"dark\":{\"text\":\"#397257\"}}}"));
            frames(activity, 360); assertEquals(enhanced.palette.text, body(user(activity)).getCurrentTextColor());
            assertEquals(measurements, session.measurements);
        }
    }

    @Test public void recyclingReadsTheCurrentRichTextSnapshotAndUpdatesIUIWithoutReplacingItsInput() throws Exception {
        try (ActivityController<NativeVisualProbeActivity> controller = scene(360)) {
            NativeVisualProbeActivity activity = controller.get(); frames(activity, 360);
            NativeMessage rich = (NativeMessage) activity.typographyView("rich-user"); TextView richBody = body(rich);
            List<TextView> iuiTexts = texts(activity.typographyView("iui"));
            EditText iui = (EditText) iuiTexts.stream().filter(view -> view instanceof EditText).findFirst().orElseThrow();
            Editable draft = iui.getText(); String iuiSource = draft.toString();
            assertEquals(16f, iui.getTextSize(), .01f); iui.setSelection(1, 6);
            android.text.Spanned spans = (android.text.Spanned) richBody.getText();
            Object[] links = spans.getSpans(0, spans.length(), android.text.style.ClickableSpan.class);
            assertTrue(links.length > 0);
            history(activity).probePosition(0); frames(activity, 360);
            NativeMessage first = user(activity);
            activity.selectTypography("large"); frames(activity, 360);
            history(activity).latest(); frames(activity, 360);
            // IUI 已迁移到共享 text.input；回收聊天项不应重建其独立输入或重置草稿。
            assertEquals(18f, iui.getTextSize(), .01f); assertSame(draft, iui.getText());
            assertEquals(iuiSource, iui.getText().toString());
            assertEquals(1, iui.getSelectionStart()); assertEquals(6, iui.getSelectionEnd());
            NativeMessage mountedRich = mountedMessage(history(activity), false); assertNotNull(mountedRich);
            assertEquals(18f, body(mountedRich).getTextSize(), .01f);
            int markwonViews = 0;
            for (TextView view : texts(history(activity))) if (view instanceof NativeMarkwonTextView) {
                markwonViews++; assertEquals(18f, view.getTextSize(), .01f);
            }
            assertTrue("必须验证实际挂载的 Markwon 文字", markwonViews > 0);
            activity.selectTypography("small"); frames(activity, 360);
            history(activity).probePosition(0); frames(activity, 360);
            assertEquals(16f, iui.getTextSize(), .01f);
            assertEquals(14f, body(user(activity)).getTextSize(), .01f);
            assertEquals(11f, user(activity).footer.time.getTextSize(), .01f);
            first = user(activity);
            // 同一正式消息从纯文本变为富文本仍消费正文角色；行内代码语义与独立 IUI 输入状态不变。
            first.bindSource("Now **rich** with `code`"); frames(activity, 360);
            activity.selectTypography("large"); frames(activity, 360);
            assertEquals(18f, body(first).getTextSize(), .01f);
            assertTrue(body(first).getText().toString().contains("code"));
            assertEquals(18f, iui.getTextSize(), .01f); assertSame(draft, iui.getText());
            assertSame(iui, texts(activity.typographyView("iui")).stream()
                    .filter(view -> view instanceof EditText).findFirst().orElseThrow());
            assertEquals(iuiSource, iui.getText().toString());
            assertEquals(1, iui.getSelectionStart()); assertEquals(6, iui.getSelectionEnd());
        }
    }

    @Test public void largeSystemFontUsesSpAndLetsControlsGrowWithoutShrinkingTouchTargets() throws Exception {
        try (ActivityController<NativeVisualProbeActivity> controller = scene(600)) {
            NativeVisualProbeActivity activity = controller.get(); frames(activity, 600);
            android.content.res.Configuration original = new android.content.res.Configuration(activity.getResources().getConfiguration());
            android.util.DisplayMetrics metrics = new android.util.DisplayMetrics(); metrics.setTo(activity.getResources().getDisplayMetrics());
            android.content.res.Configuration config = new android.content.res.Configuration(original); config.fontScale = 1.5f;
            NativeUi.Composer composer = composer(activity); Editable editable = composer.input.getText();
            try {
                activity.getResources().updateConfiguration(config, metrics); activity.onConfigurationChanged(config);
                activity.selectTypography("large"); frames(activity, 600);
                assertEquals(android.util.TypedValue.applyDimension(android.util.TypedValue.COMPLEX_UNIT_SP, 18,
                        activity.getResources().getDisplayMetrics()), composer.input.getTextSize(), .01f);
                assertTrue(composer.model.getHeight() >= composer.model.label.getLineHeight());
                assertTrue(composer.permission.getHeight() >= composer.permission.label.getLineHeight());
                assertTrue(composer.bottom.getHeight() >= 49); assertEquals(32, composer.send.getWidth()); assertEquals(32, composer.send.getHeight());
                assertSame(editable, composer.input.getText()); assertSame(composer, composer(activity));
            } finally {
                // Resources 的系统字体转换缓存必须恢复，不能影响其他正式场景。
                activity.getResources().updateConfiguration(original, metrics); activity.onConfigurationChanged(original);
            }
        }
    }

    @Test public void typographyAndDensityPreserveRecyclerReadingAnchorAndFollowingState() throws Exception {
        try (ActivityController<NativeVisualProbeActivity> controller = scene(360)) {
            NativeVisualProbeActivity activity = controller.get(); frames(activity, 360);
            NativeMarkwonHistory history = history(activity);
            history.probePosition(3); frames(activity, 360);
            NativeHistoryScroll.State state = ReflectionHelpers.getField(history, "state");
            String key = state.recyclerKey; int offset = state.recyclerOffset; assertFalse(state.following);
            activity.selectTypography("large"); frames(activity, 360);
            assertEquals(key, state.recyclerKey); assertEquals(offset, state.recyclerOffset); assertFalse(state.following);
            activity.updateAppearance("layout", new JSONObject("{\"density\":\"compact\"}")); frames(activity, 360);
            assertEquals(key, state.recyclerKey); assertEquals(offset, state.recyclerOffset); assertFalse(state.following);
            history.latest(); frames(activity, 360); assertTrue(state.following);
            activity.selectTypography("normal"); frames(activity, 360); assertTrue(state.following);
        }
    }
}
