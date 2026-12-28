package com.cloudgeek.spool.android;

import static org.junit.Assert.*;

import android.app.Activity;
import android.content.Intent;
import android.graphics.Canvas;
import android.graphics.Paint;
import android.graphics.Typeface;
import android.content.res.Configuration;
import android.os.LocaleList;
import android.os.Looper;
import android.text.Editable;
import android.text.Layout;
import android.text.SpannableString;
import android.text.Spanned;
import android.text.StaticLayout;
import android.text.TextUtils;
import android.text.style.AbsoluteSizeSpan;
import android.text.style.ForegroundColorSpan;
import android.text.style.ReplacementSpan;
import android.util.DisplayMetrics;
import android.view.View;
import android.view.ViewGroup;
import android.widget.EditText;
import android.widget.LinearLayout;
import android.widget.ScrollView;
import android.widget.TextView;
import java.util.Locale;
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
@Config(sdk = 35)
@GraphicsMode(GraphicsMode.Mode.NATIVE)
@LooperMode(LooperMode.Mode.PAUSED)
public class NativeTypographyMechanismTest {
    private ActivityController<NativeVisualProbeActivity> scene(String kind) {
        RuntimeEnvironment.setQualifiers("w360dp-h800dp-mdpi");
        Intent intent = new Intent(RuntimeEnvironment.getApplication(), NativeVisualProbeActivity.class)
                .putExtra("screen", "typography").putExtra("case", kind).putExtra("locale", "en")
                .putExtra("typography_candidate", true);
        return Robolectric.buildActivity(NativeVisualProbeActivity.class, intent).setup();
    }

    private void frames(NativeVisualProbeActivity activity) {
        View root = activity.findViewById(android.R.id.content);
        for (int i = 0; i < 5; i++) {
            NativeMarkwonHistoryTest.layout(root);
            Shadows.shadowOf(Looper.getMainLooper()).idle();
        }
    }

    private JSONObject typography(NativeVisualProbeActivity activity) throws Exception {
        return activity.snapshot().getJSONObject("typography");
    }

    @Test @Config(sdk = {26, 35}) public void simpleBreakStrategyKeepsTheStableLegacyValue() {
        TextView view = new TextView(RuntimeEnvironment.getApplication());
        view.setBreakStrategy(Layout.BREAK_STRATEGY_HIGH_QUALITY);
        NativeUi.simpleBreakStrategy(view);
        assertEquals(Layout.BREAK_STRATEGY_SIMPLE, view.getBreakStrategy());
    }

    @Test public void metricRevisionRejectsStaleContentWidthAndVersionButIgnoresColors() {
        NativeTypographyRuntime runtime = new NativeTypographyRuntime();
        Configuration config = new Configuration(RuntimeEnvironment.getApplication().getResources().getConfiguration());
        DisplayMetrics metrics = RuntimeEnvironment.getApplication().getResources().getDisplayMetrics();
        NativeTypographyPreferences.Snapshot normal = new NativeTypographyPreferences.Snapshot("normal", 0);
        assertTrue(runtime.refresh(normal, config, metrics, 360, "en"));
        NativeTypographyRuntime.Measurement ticket = runtime.measurement("same content", 320);
        assertTrue(runtime.accepts(ticket, "same content", 320));
        assertFalse(runtime.accepts(ticket, "changed content", 320));
        assertFalse(runtime.accepts(ticket, "same content", 319));
        long revision = runtime.revision();
        config.uiMode ^= Configuration.UI_MODE_NIGHT_MASK;
        assertFalse(runtime.refresh(new NativeTypographyPreferences.Snapshot("normal", 99), config, metrics, 360, "en"));
        assertEquals(revision, runtime.revision());
        assertTrue(runtime.refresh(new NativeTypographyPreferences.Snapshot("large", 1), config, metrics, 360, "en"));
        assertFalse(runtime.accepts(ticket, "same content", 320));
        assertTrue(runtime.refresh(new NativeTypographyPreferences.Snapshot("small", 2), config, metrics, 360, "en"));
        config.fontScale += .2f;
        assertTrue(runtime.refresh(new NativeTypographyPreferences.Snapshot("small", 2), config, metrics, 360, "en"));
        config.setLocales(new LocaleList(Locale.JAPANESE));
        assertTrue(runtime.refresh(new NativeTypographyPreferences.Snapshot("small", 2), config, metrics, 360, "ja"));
        assertTrue(runtime.refresh(new NativeTypographyPreferences.Snapshot("small", 2), config, metrics, 768, "ja"));
        assertEquals("normal", new NativeTypographyRuntime().textSize());
        assertEquals(0, new NativeTypographyRuntime().revision());
    }

    @Test public void candidateReflowsSameComposerNodeAndKeepsDraftCompositionSelectionAndFocus() throws Exception {
        try (ActivityController<NativeVisualProbeActivity> controller = scene("components")) {
            NativeVisualProbeActivity activity = controller.get(); frames(activity);
            NativeAutosizeInput input = (NativeAutosizeInput) activity.typographyView("input");
            assertTrue(input.requestFocus()); input.setSelection(2, 8);
            Editable editable = input.getText(); Object composing = new Object();
            editable.setSpan(composing, 2, 5, Spanned.SPAN_COMPOSING | Spanned.SPAN_EXCLUSIVE_EXCLUSIVE);
            String draft = editable.toString();
            float height = input.oneLineCssHeight();
            JSONObject before = typography(activity);
            assertTrue(before.getInt("measurements") > 0); assertTrue(before.has("inputMeasurement"));
            assertEquals(NativeTypographyPreferences.Update.SAVED, activity.selectTypography("large"));
            frames(activity);
            assertSame(input, activity.typographyView("input")); assertSame(editable, input.getText());
            assertEquals(draft, input.getText().toString()); assertEquals(2, input.getSelectionStart()); assertEquals(8, input.getSelectionEnd());
            assertSame(input, activity.getWindow().getDecorView().findFocus());
            assertEquals(2, editable.getSpanStart(composing)); assertEquals(5, editable.getSpanEnd(composing));
            assertTrue(input.oneLineCssHeight() > height); assertEquals(18f, input.getTextSize(), .01f);
            JSONObject after = typography(activity);
            assertTrue(after.getLong("typographyRevision") > before.getLong("typographyRevision"));
            assertTrue(after.getInt("measurements") > before.getInt("measurements"));
            assertTrue(activity.typographyView("text-size-large").isSelected());
            int applications = after.getInt("applications"), measurements = after.getInt("measurements");
            assertEquals(NativeTypographyPreferences.Update.UNCHANGED, activity.selectTypography("large")); frames(activity);
            assertEquals(applications, typography(activity).getInt("applications"));
            assertEquals(measurements, typography(activity).getInt("measurements"));
            assertEquals(NativeTypographyPreferences.Update.SAVED, activity.restoreTypography()); frames(activity);
            assertEquals("normal", typography(activity).getString("textSize")); assertEquals(16f, input.getTextSize(), .01f);
        }
    }

    @Test public void candidateKeepsTheNativeIUIInstanceAndUnsubmittedFocusedInput() throws Exception {
        try (ActivityController<NativeVisualProbeActivity> controller = scene("iui")) {
            NativeVisualProbeActivity activity = controller.get(); frames(activity);
            View renderer = activity.typographyView("iui");
            EditText input = firstInput(renderer); assertNotNull(input);
            input.setText("Unsubmitted local draft"); input.requestFocus(); input.setSelection(3, 9); frames(activity);
            Editable editable = input.getText();
            int events = typography(activity).getInt("iuiEvents"); assertEquals(1, events);
            activity.selectTypography("large"); frames(activity);
            assertEquals(events, typography(activity).getInt("iuiEvents"));
            assertSame(renderer, activity.typographyView("iui")); assertSame(input, firstInput(renderer));
            assertSame(editable, input.getText()); assertEquals("Unsubmitted local draft", input.getText().toString());
            assertEquals(3, input.getSelectionStart()); assertEquals(9, input.getSelectionEnd()); assertTrue(input.hasFocus());
            assertTrue(input.isEnabled());
        }
    }

    @Test public void candidateLazilyUpdatesVisibleRowsAndPreservesReadingOrBottomAnchors() throws Exception {
        try (ActivityController<NativeVisualProbeActivity> controller = scene("components")) {
            NativeVisualProbeActivity activity = controller.get(); frames(activity);
            ScrollView scroll = (ScrollView) activity.typographyView("scroll");
            TextView last = (TextView) activity.typographyView("reading-11");
            assertEquals("Offscreen content keeps its baseline until visible (scroll=" + scroll.getScrollY()
                    + ", viewport=" + scroll.getHeight() + ", row=" + screenOffset(last, scroll) + ", rowHeight=" + last.getHeight() + ")",
                    14f, last.getTextSize(), .01f);
            scroll.scrollTo(0, activity.typographyView("reading-5").getTop() + 10); frames(activity);
            View anchor = null;
            for (int i = 0; i < 12; i++) {
                View row = activity.typographyView("reading-" + i);
                if (screenOffset(row, scroll) + row.getHeight() > 0) { anchor = row; break; }
            }
            assertNotNull(anchor);
            int offset = screenOffset(anchor, scroll);
            activity.selectTypography("large"); frames(activity);
            assertEquals(offset, screenOffset(anchor, scroll));
            assertTrue(typography(activity).getInt("anchorRestores") > 0);
            assertEquals(14f, last.getTextSize(), .01f);
            scroll.fullScroll(View.FOCUS_DOWN); frames(activity);
            assertEquals(18f, last.getTextSize(), .01f);
            scroll.scrollTo(0, scroll.getChildAt(0).getHeight()); frames(activity);
            activity.selectTypography("small"); frames(activity);
            assertEquals(scroll.getChildAt(0).getHeight() - scroll.getHeight(), scroll.getScrollY());
        }
    }

    @Test public void rapidChangesKeepTheAnchorFromBeforeIntermediateReflow() throws Exception {
        try (ActivityController<NativeVisualProbeActivity> controller = scene("components")) {
            NativeVisualProbeActivity activity = controller.get(); frames(activity);
            ScrollView scroll = (ScrollView) activity.typographyView("scroll");
            scroll.scrollTo(0, activity.typographyView("reading-5").getTop() + 10); frames(activity);
            View anchor = null;
            for (int i = 0; i < 12; i++) {
                View row = activity.typographyView("reading-" + i);
                if (screenOffset(row, scroll) + row.getHeight() > 0) { anchor = row; break; }
            }
            assertNotNull(anchor);
            int original = screenOffset(anchor, scroll);
            activity.selectTypography("large");
            // A partial reflow moves the row before the queued pre-draw correction.
            anchor.offsetTopAndBottom(80);
            activity.selectTypography("small"); frames(activity);
            assertEquals(original, screenOffset(anchor, scroll));
        }
    }

    @Test public void postedMeasurementFromAnEarlierRevisionCannotPopulateTheNewCache() throws Exception {
        try (ActivityController<NativeVisualProbeActivity> controller = scene("components")) {
            NativeVisualProbeActivity activity = controller.get(); frames(activity);
            activity.selectTypography("large");
            View root = activity.findViewById(android.R.id.content);
            NativeMarkwonHistoryTest.layout(root); NativeMarkwonHistoryTest.layout(root);
            // 较新的选择到达时，上一版本的测量已投递但尚未完成。
            activity.selectTypography("small");
            Shadows.shadowOf(Looper.getMainLooper()).idle(); frames(activity);
            JSONObject state = typography(activity);
            assertEquals("small", state.getString("textSize"));
            assertTrue(state.getInt("rejectedMeasurements") > 0); assertTrue(state.has("inputMeasurement"));
        }
    }

    @Test public void colorOnlyConfigurationKeepsTheCandidateMeasurementCache() throws Exception {
        try (ActivityController<NativeVisualProbeActivity> controller = scene("components")) {
            NativeVisualProbeActivity activity = controller.get(); frames(activity);
            JSONObject before = typography(activity);
            Configuration colors = new Configuration(activity.getResources().getConfiguration());
            colors.uiMode ^= Configuration.UI_MODE_NIGHT_MASK;
            activity.getResources().updateConfiguration(colors, activity.getResources().getDisplayMetrics());
            activity.typographyView("paragraph").invalidate(); frames(activity);
            JSONObject after = typography(activity);
            assertEquals(before.getLong("typographyRevision"), after.getLong("typographyRevision"));
            assertEquals(before.getInt("applications"), after.getInt("applications"));
            assertEquals(before.getInt("measurements"), after.getInt("measurements"));
            assertTrue(after.has("inputMeasurement"));
        }
    }

    @Test public void readingCorrectionRejectsNewerVersionsAndUserMovement() {
        try (ActivityController<NativeVisualProbeActivity> controller = scene("components")) {
            NativeVisualProbeActivity activity = controller.get(); frames(activity);
            ScrollView scroll = (ScrollView) activity.typographyView("scroll");
            java.util.Map<String, View> rows = new java.util.LinkedHashMap<>();
            for (int i = 0; i < 12; i++) rows.put("reading-" + i, activity.typographyView("reading-" + i));
            scroll.scrollTo(0, rows.get("reading-5").getTop() + 10); frames(activity);
            try (NativeTypographyProtection.Reading protection = new NativeTypographyProtection.Reading(scroll, rows, 24)) {
                NativeTypographyProtection.Reading.Anchor anchor = protection.capture(10); assertNotNull(anchor);
                assertFalse(protection.restore(anchor, 11));
                protection.userMoved(); scroll.scrollBy(0, 25);
                assertFalse(protection.restore(anchor, 10));
            }
        }
    }

    @Test public void inputProtectionDoesNotStealNewFocusOrReplayAnEditedDraft() {
        try (ActivityController<NativeVisualProbeActivity> controller = scene("components")) {
            NativeVisualProbeActivity activity = controller.get(); frames(activity);
            NativeAutosizeInput input = (NativeAutosizeInput) activity.typographyView("input");
            input.requestFocus(); input.setSelection(2, 8);
            NativeTypographyProtection.Input protection = new NativeTypographyProtection.Input(activity.getWindow().getDecorView());
            input.getText().append(" changed"); input.setSelection(1); protection.restore();
            assertEquals(1, input.getSelectionStart()); assertTrue(input.getText().toString().endsWith(" changed"));
            View button = activity.typographyView("text-size-large"); button.setFocusableInTouchMode(true);
            assertTrue(button.requestFocus()); protection.restore();
            assertFalse(input.hasFocus()); assertTrue(button.hasFocus());
        }
    }

    @Test public void layoutClampingDoesNotCancelReadingButActualMovementDoes() {
        try (ActivityController<Activity> controller = Robolectric.buildActivity(Activity.class).setup()) {
            Activity activity = controller.get();
            ScrollView scroll = new ScrollView(activity);
            LinearLayout content = new LinearLayout(activity); content.setOrientation(LinearLayout.VERTICAL);
            java.util.Map<String, View> rows = new java.util.LinkedHashMap<>();
            for (int i = 0; i < 6; i++) {
                TextView row = new TextView(activity); row.setText("Reading " + i);
                content.addView(row, new LinearLayout.LayoutParams(-1, 100)); rows.put("row-" + i, row);
            }
            scroll.addView(content); activity.setContentView(scroll); layout(scroll, 240, 200);
            scroll.scrollTo(0, 300);
            try (NativeTypographyProtection.Reading protection = new NativeTypographyProtection.Reading(scroll, rows, 8)) {
                NativeTypographyProtection.Reading.Anchor anchor = protection.capture(1, 1);
                assertNotNull(anchor); assertFalse(anchor.following); assertEquals("row-3", anchor.id);
                for (int i = 0; i < 3; i++) {
                    View row = rows.get("row-" + i); row.getLayoutParams().height = 30; row.requestLayout();
                }
                layout(scroll, 240, 200);
                assertEquals("The new scroll range clamps the old offset", 190, scroll.getScrollY());
                org.robolectric.util.ReflectionHelpers.callInstanceMethod(scroll.getViewTreeObserver(), "dispatchOnScrollChanged");
                assertTrue("Layout-only clamping must not invalidate the reading ticket", protection.restore(anchor, 1, 1));
                assertEquals(anchor.offset, screenOffset(rows.get(anchor.id), scroll));
                NativeTypographyProtection.Reading.Anchor next = protection.capture(1, 1);
                scroll.scrollBy(0, 20); org.robolectric.util.ReflectionHelpers.callInstanceMethod(scroll.getViewTreeObserver(), "dispatchOnScrollChanged");
                assertFalse("Actual scrolling still cancels correction", protection.restore(next, 1, 1));
            }
        }
    }

    @Test public void lazyVisibleReflowKeepsBottomWithoutANewRuntimeRevision() throws Exception {
        try (ActivityController<NativeVisualProbeActivity> controller = scene("components")) {
            NativeVisualProbeActivity activity = controller.get(); frames(activity);
            ScrollView scroll = (ScrollView) activity.typographyView("scroll");
            TextView last = (TextView) activity.typographyView("reading-11");
            activity.selectTypography("large"); frames(activity);
            assertEquals(14f, last.getTextSize(), .01f);
            long revision = typography(activity).getLong("typographyRevision");
            scroll.scrollTo(0, scroll.getChildAt(0).getHeight());
            int height = scroll.getChildAt(0).getHeight();
            frames(activity);
            assertEquals(revision, typography(activity).getLong("typographyRevision"));
            assertEquals(18f, last.getTextSize(), .01f);
            assertTrue("Deferred visible rows actually reflowed", scroll.getChildAt(0).getHeight() > height);
            assertEquals("Lazy row updates must keep bottom-following", scroll.getChildAt(0).getHeight() - scroll.getHeight(), scroll.getScrollY());
        }
    }

    @Test @Config(sdk = {26, 35}) public void metricSpansAndViewMetricsInvalidateTicketsButColorsDoNot() {
        try (ActivityController<Activity> controller = Robolectric.buildActivity(Activity.class).setup()) {
            TextView view = new TextView(controller.get());
            view.setText("A long paragraph with identical characters before and after metric changes. ".repeat(5));
            controller.get().setContentView(view); layout(view, 220, 600);
            NativeTypographyRuntime runtime = new NativeTypographyRuntime();
            NativeTypographyRuntime.Measurement normal = runtime.measurement(view, 220);
            int normalHeight = normal.layout().getHeight();
            SpannableString text = new SpannableString(view.getText());
            ForegroundColorSpan color = new ForegroundColorSpan(0xff00ff00);
            text.setSpan(color, 0, text.length(), Spanned.SPAN_EXCLUSIVE_EXCLUSIVE); view.setText(text);
            view.setTextColor(0xffff0000); layout(view, 220, 600);
            assertTrue("Color-only updates keep metric tickets", runtime.accepts(normal, view, 220));
            text.setSpan(new AbsoluteSizeSpan(32), 0, text.length(), Spanned.SPAN_EXCLUSIVE_EXCLUSIVE); view.setText(text);
            layout(view, 220, 600);
            assertFalse(runtime.accepts(normal, view, 220));
            assertTrue(runtime.measurement(view, 220).layout().getHeight() > normalHeight);
            NativeTypographyRuntime.Measurement sized = runtime.measurement(view, 220);
            view.setTypeface(Typeface.MONOSPACE); layout(view, 220, 600);
            assertFalse("A View-local typeface change rejects the old ticket", runtime.accepts(sized, view, 220));
            NativeTypographyRuntime.Measurement mono = runtime.measurement(view, 220);
            view.setLineSpacing(12, 1.4f); layout(view, 220, 600);
            assertFalse(runtime.accepts(mono, view, 220));
            assertTrue(runtime.measurement(view, 220).layout().getHeight() > mono.layout().getHeight());
        }
    }

    private static final class MutableReplacement extends ReplacementSpan {
        int width = 20, height = 20;
        @Override public int getSize(Paint paint, CharSequence text, int start, int end, Paint.FontMetricsInt fm) {
            if (fm != null) { fm.ascent = Math.min(fm.ascent, -height); fm.top = Math.min(fm.top, fm.ascent); }
            return width;
        }
        @Override public void draw(Canvas canvas, CharSequence text, int start, int end, float x, int top, int y, int bottom, Paint paint) {}
    }

    @Test public void mutableMetricSpanRejectsPostedCompletionAndRemeasuresTheSameText() {
        try (ActivityController<Activity> controller = Robolectric.buildActivity(Activity.class).setup()) {
            Activity activity = controller.get();
            LinearLayout root = new LinearLayout(activity); root.setOrientation(LinearLayout.VERTICAL);
            TextView view = new TextView(activity);
            SpannableString text = new SpannableString("x short");
            MutableReplacement span = new MutableReplacement(); text.setSpan(span, 0, 1, Spanned.SPAN_EXCLUSIVE_EXCLUSIVE);
            view.setText(text); root.addView(view); activity.setContentView(root);
            NativeTypographyRuntime runtime = new NativeTypographyRuntime();
            try (NativeTypographySession session = new NativeTypographySession(root, new NativeUi(activity, false), runtime)) {
                session.bind("reading", view, "text.body", false);
                session.refresh(new NativeTypographyPreferences.Snapshot("normal", 0));
                layout(root, 220, 600); layout(root, 220, 600);
                int oldHeight = view.getLayout().getHeight();
                assertEquals(0, session.measurements);
                NativeTypographyRuntime.Measurement pending = runtime.measurement(view, 220);
                span.width = 200; span.height = 100; view.setText(text);
                assertFalse(runtime.accepts(pending, view, 220));
                Shadows.shadowOf(Looper.getMainLooper()).idle();
                assertTrue("Same characters and span identity cannot admit old metrics", session.rejectedMeasurements > 0);
                for (int i = 0; i < 4; i++) { layout(root, 220, 600); Shadows.shadowOf(Looper.getMainLooper()).idle(); }
                NativeTypographySession.Measured measured = session.measured("reading"); assertNotNull(measured);
                assertTrue("Replacement metrics change rendered height from " + oldHeight + " to " + measured.height, measured.height > oldHeight);
                assertEquals(view.getLayout().getLineCount(), measured.lines);
                assertEquals(view.getLayout().getHeight(), measured.height);
                span.width = 80; span.height = 60; view.setText(text);
                assertNull("A cached measurement is unavailable as soon as the span changes", session.measured("reading"));
                for (int i = 0; i < 4; i++) { layout(root, 220, 600); Shadows.shadowOf(Looper.getMainLooper()).idle(); }
                assertEquals(view.getLayout().getHeight(), session.measured("reading").height);
            }
        }
    }

    @Test public void manualMeasurementMatchesTheTextViewsActualLayoutParameters() {
        try (ActivityController<Activity> controller = Robolectric.buildActivity(Activity.class).setup()) {
            TextView view = new TextView(controller.get());
            view.setText("Internationalization extraordinary typography demonstrates balanced hyphenation. العربية 日本語\n".repeat(5));
            view.setTextSize(19); view.setTextLocale(Locale.US); view.setIncludeFontPadding(true);
            view.setBreakStrategy(Layout.BREAK_STRATEGY_BALANCED); view.setHyphenationFrequency(Layout.HYPHENATION_FREQUENCY_FULL);
            view.setTextDirection(View.TEXT_DIRECTION_RTL); view.setTextAlignment(View.TEXT_ALIGNMENT_CENTER);
            view.setFallbackLineSpacing(true); view.setLineSpacing(5, 1.3f); view.setJustificationMode(Layout.JUSTIFICATION_MODE_INTER_WORD);
            controller.get().setContentView(view); layout(view, 220, 800);
            NativeTypographyRuntime runtime = new NativeTypographyRuntime();
            NativeTypographyRuntime.Measurement ticket = runtime.measurement(view, 220);
            assertSameLayout(view.getLayout(), ticket.layout());
            view.setMaxLines(3); view.setEllipsize(TextUtils.TruncateAt.END); layout(view, 220, 800);
            assertFalse(runtime.accepts(ticket, view, 220));
            StaticLayout clipped = runtime.measurement(view, 220).layout();
            assertSameLayout(view.getLayout(), clipped);
            assertTrue("The actual ellipsis is reproduced", clipped.getEllipsisCount(2) > 0);
        }
    }

    @Test public void appearanceReadingSpacingUsesFinalFontMetricsForEveryFontSpacingAndSize() throws Exception {
        RuntimeEnvironment.setQualifiers("w360dp-h800dp-mdpi");
        Intent intent = new Intent(RuntimeEnvironment.getApplication(), NativeVisualProbeActivity.class)
                .putExtra("screen", "typography").putExtra("case", "components").putExtra("locale", "en")
                .putExtra("appearance_candidate", true);
        try (ActivityController<NativeVisualProbeActivity> controller = Robolectric.buildActivity(NativeVisualProbeActivity.class, intent).setup()) {
            NativeVisualProbeActivity activity = controller.get(); frames(activity);
            TextView paragraph = (TextView) activity.typographyView("paragraph");
            assertReadingLineHeight(paragraph, NativeTypography.resolve("text.body", "normal").lineHeight);
            for (String size : new String[] {"normal", "large", "small"}) {
                activity.selectTypography(size); frames(activity);
                for (String font : new String[] {"serif", "system", "serif"}) {
                    for (String spacing : new String[] {"normal", "compact", "relaxed", "normal"}) {
                        activity.updateAppearance("reading", new JSONObject().put("reading_font", font).put("reading_spacing", spacing)); frames(activity);
                        assertEquals(font.equals("serif") ? Typeface.create("serif", Typeface.NORMAL) : Typeface.DEFAULT, paragraph.getTypeface());
                        assertReadingLineHeight(paragraph, spacing.equals("compact") ? 1.5f : spacing.equals("relaxed") ? 1.9f
                                : NativeTypography.resolve("text.body", size).lineHeight);
                    }
                }
            }
        }
    }

    private static void assertReadingLineHeight(TextView view, float expected) {
        Paint.FontMetrics metrics = view.getPaint().getFontMetrics();
        float actual = (metrics.descent - metrics.ascent) * view.getLineSpacingMultiplier() + view.getLineSpacingExtra();
        assertEquals(expected * view.getTextSize(), actual, .01f);
    }

    private static void assertSameLayout(Layout actual, Layout measured) {
        assertEquals(actual.getHeight(), measured.getHeight()); assertEquals(actual.getLineCount(), measured.getLineCount());
        assertEquals(actual.getAlignment(), measured.getAlignment());
        for (int i = 0; i < actual.getLineCount(); i++) {
            assertEquals(actual.getLineStart(i), measured.getLineStart(i)); assertEquals(actual.getLineEnd(i), measured.getLineEnd(i));
            assertEquals(actual.getLineTop(i), measured.getLineTop(i));
            assertEquals(actual.getParagraphDirection(i), measured.getParagraphDirection(i));
            assertEquals(actual.getLineLeft(i), measured.getLineLeft(i), .1f); assertEquals(actual.getEllipsisCount(i), measured.getEllipsisCount(i));
        }
    }

    private static void layout(View root, int width, int height) {
        root.measure(View.MeasureSpec.makeMeasureSpec(width, View.MeasureSpec.EXACTLY), View.MeasureSpec.makeMeasureSpec(height, View.MeasureSpec.EXACTLY));
        root.layout(0, 0, width, height); root.getViewTreeObserver().dispatchOnPreDraw();
    }

    private static int screenOffset(View row, View viewport) {
        int[] a = new int[2], b = new int[2]; row.getLocationOnScreen(a); viewport.getLocationOnScreen(b); return a[1] - b[1];
    }

    private static EditText firstInput(View view) {
        if (view instanceof EditText) return (EditText) view;
        if (view instanceof ViewGroup) for (int i = 0; i < ((ViewGroup) view).getChildCount(); i++) {
            EditText found = firstInput(((ViewGroup) view).getChildAt(i)); if (found != null) return found;
        }
        return null;
    }
}
