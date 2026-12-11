package com.cloudgeek.spool.android;

import static org.junit.Assert.*;

import android.content.ClipboardManager;
import android.content.Context;
import android.graphics.Path;
import android.graphics.RectF;
import android.os.Bundle;
import android.os.SystemClock;
import android.text.Selection;
import android.text.Spannable;
import android.text.SpannableStringBuilder;
import android.view.MotionEvent;
import android.view.View;
import android.view.accessibility.AccessibilityNodeInfo;
import android.widget.TextView;
import androidx.core.widget.TextViewCompat;
import org.junit.Test;
import org.junit.runner.RunWith;
import org.robolectric.annotation.Config;
import org.robolectric.annotation.GraphicsMode;
import org.robolectric.annotation.Implementation;
import org.robolectric.annotation.Implements;
import org.robolectric.annotation.LooperMode;

@RunWith(org.robolectric.RobolectricTestRunner.class)
@Config(sdk = {26, 28, 34, 35})
@GraphicsMode(GraphicsMode.Mode.NATIVE)
@LooperMode(LooperMode.Mode.PAUSED)
public class NativeTextSelectionTest {
    @Implements(value = android.widget.Magnifier.class, minSdk = 28)
    public static class SurfaceFreeMagnifier {
        // Robolectric has no popup surface/insets for the magnifier. Keep all
        // Editor selection/drag code real; only skip the surface-backed popup.
        @Implementation protected void show(float x, float y) {}
        @Implementation protected void show(float x, float y, float windowX, float windowY) {}
        @Implementation protected void dismiss() {}
        @Implementation protected android.graphics.Point getPosition() { return null; }
    }

    private static TextView reference(TextView text) {
        TextView reference = new TextView(text.getContext());
        TextViewCompat.setTextMetricsParams(reference, TextViewCompat.getTextMetricsParams(text));
        reference.setIncludeFontPadding(text.getIncludeFontPadding());
        reference.setLineSpacing(text.getLineSpacingExtra(), text.getLineSpacingMultiplier());
        reference.setPadding(text.getPaddingLeft(), text.getPaddingTop(), text.getPaddingRight(), text.getPaddingBottom());
        reference.setText(new SpannableStringBuilder(text.getText()));
        reference.measure(View.MeasureSpec.makeMeasureSpec(text.getWidth(), View.MeasureSpec.EXACTLY),
                View.MeasureSpec.makeMeasureSpec(0, View.MeasureSpec.UNSPECIFIED));
        return reference;
    }

    private static float[] point(View root, TextView text, TextView reference, int offset) {
        android.text.Layout layout = reference.getLayout();
        int line = layout.getLineForOffset(offset);
        float x = (layout.getPrimaryHorizontal(offset) + layout.getPrimaryHorizontal(offset + 1)) / 2;
        float y = (layout.getLineTop(line) + layout.getLineBottom(line)) / 2f;
        int[] parent = new int[2], child = new int[2];
        root.getLocationOnScreen(parent); text.getLocationOnScreen(child);
        return new float[] {child[0] - parent[0] + text.getTotalPaddingLeft() - text.getScrollX() + x,
                child[1] - parent[1] + text.getTotalPaddingTop() - text.getScrollY() + y};
    }

    private static RectF highlight(TextView text, int start, int end) {
        Path path = new Path();
        text.getLayout().getSelectionPath(start, end, path);
        RectF bounds = new RectF(); path.computeBounds(bounds, true); return bounds;
    }

    private static void assertGeometry(TextView text, TextView reference, int start, int end) {
        for (int offset : new int[] {start, end}) {
            assertEquals("Selection handle must align with the rendered glyph at " + offset,
                    reference.getLayout().getPrimaryHorizontal(offset), text.getLayout().getPrimaryHorizontal(offset), .01f);
        }
        assertEquals("The visible selection must cover exactly the copied characters",
                highlight(reference, start, end), highlight(text, start, end));
    }

    private static void assertCopy(TextView text, String expected) {
        assertTrue(text.onTextContextMenuItem(android.R.id.copy));
        ClipboardManager clipboard = (ClipboardManager) text.getContext().getSystemService(Context.CLIPBOARD_SERVICE);
        assertEquals(expected, clipboard.getPrimaryClip().getItemAt(0).getText().toString());
    }

    private static String selected(TextView text) {
        int start = text.getSelectionStart(), end = text.getSelectionEnd();
        assertTrue("A long press must retain a nonempty selection: " + start + "/" + end, start >= 0 && end >= 0 && start != end);
        return text.getText().subSequence(Math.min(start, end), Math.max(start, end)).toString();
    }

    @Test public void longPressReleaseCopiesTheWordUnderTheFinger() throws Exception {
        try (NativeMarkwonInteractionTest.Fixture f = new NativeMarkwonInteractionTest.Fixture()) {
            f.source("First paragraph.\n\nBefore selected after.\n\nLast paragraph."); f.ready();
            TextView text = NativeMarkwonHistoryTest.texts(f.history).stream()
                    .filter(t -> t.getText().toString().equals("Before selected after.")).findFirst().orElseThrow();
            TextView untouched = NativeMarkwonHistoryTest.texts(f.history).get(0);
            Object untouchedDocument = untouched.getText();
            int width = text.getWidth(), height = text.getHeight(), top = text.getTop();
            // Use a normally shaped reference for the glyph actually under the finger;
            // the precomputed layout's cursor geometry is the behavior under test.
            TextView reference = reference(text);
            float[] at = point(f.history, text, reference, 9);
            long now = SystemClock.uptimeMillis();
            NativeMarkwonInteractionTest.touch(f.history, now, now, MotionEvent.ACTION_DOWN, at[0], at[1]);
            assertTrue(text.performLongClick());
            assertEquals("selected", selected(text));
            NativeMarkwonInteractionTest.touch(f.history, now, now + 600, MotionEvent.ACTION_UP, at[0], at[1]);
            assertEquals("selected", selected(text));
            assertGeometry(text, reference, 7, 15);
            Object document = text.getText();
            f.source("First paragraph.\n\nBefore selected after.\n\nLast paragraph grows while the reader selects text."); f.ready();
            assertSame("Streaming elsewhere must preserve the selected document", document, text.getText());
            assertEquals("selected", selected(text));
            assertEquals(width, text.getWidth()); assertEquals(height, text.getHeight()); assertEquals(top, text.getTop());
            assertSame("Other rows retain their prepared document", untouchedDocument, untouched.getText());
            assertCopy(text, "selected");
            assertTrue(f.opened.isEmpty());
        }
    }

    @Test public void accessibilitySelectionHighlightsAndCopiesTheSameCjkAndEmojiRange() throws Exception {
        try (NativeMarkwonInteractionTest.Fixture f = new NativeMarkwonInteractionTest.Fixture()) {
            f.source("前面的文字用于换行。中文、English 和表情 😀 应保持选区一致。".repeat(3)); f.ready();
            TextView text = NativeMarkwonHistoryTest.texts(f.history).get(0), reference = reference(text);
            String value = text.getText().toString();
            int start = value.indexOf("中文"), end = value.lastIndexOf("😀") + "😀".length();
            assertTrue(text.requestFocus());
            Bundle arguments = new Bundle();
            arguments.putInt(AccessibilityNodeInfo.ACTION_ARGUMENT_SELECTION_START_INT, start);
            arguments.putInt(AccessibilityNodeInfo.ACTION_ARGUMENT_SELECTION_END_INT, end);
            assertTrue(text.performAccessibilityAction(AccessibilityNodeInfo.ACTION_SET_SELECTION, arguments));
            assertEquals(value.substring(start, end), selected(text));
            assertGeometry(text, reference, start, end);
            assertCopy(text, value.substring(start, end));
        }
    }

    @Test @Config(shadows = SurfaceFreeMagnifier.class)
    public void draggingAfterLongPressCopiesTheExtendedVisibleRange() throws Exception {
        try (NativeMarkwonInteractionTest.Fixture f = new NativeMarkwonInteractionTest.Fixture()) {
            f.source("Before selected after."); f.ready();
            TextView text = NativeMarkwonHistoryTest.texts(f.history).get(0), reference = reference(text);
            float[] down = point(f.history, text, reference, 9), end = point(f.history, text, reference, 19);
            long now = SystemClock.uptimeMillis();
            NativeMarkwonInteractionTest.touch(f.history, now, now, MotionEvent.ACTION_DOWN, down[0], down[1]);
            assertTrue(text.performLongClick());
            NativeMarkwonInteractionTest.touch(f.history, now, now + 600, MotionEvent.ACTION_MOVE, end[0], end[1]);
            NativeMarkwonInteractionTest.touch(f.history, now, now + 650, MotionEvent.ACTION_UP, end[0], end[1]);
            assertEquals("selected after", selected(text));
            assertGeometry(text, reference, 7, 21);
            assertCopy(text, "selected after");
            assertTrue(f.opened.isEmpty());
        }
    }

    @Test public void contextMenuCopyPreservesAnExistingReversedSelectionAndLinkSpans() throws Exception {
        try (NativeMarkwonInteractionTest.Fixture f = new NativeMarkwonInteractionTest.Fixture()) {
            f.source("Before **selected words** and [a link](https://example.com) after."); f.ready();
            TextView text = NativeMarkwonHistoryTest.texts(f.history).get(0);
            assertTrue(text.requestFocus());
            Selection.setSelection((Spannable) text.getText(), 17, 7);
            assertCopy(text, "selected w");
            assertEquals(1, ((android.text.Spanned) text.getText()).getSpans(0, text.length(), android.text.style.URLSpan.class).length);
            NativeMarkwonInteractionTest.tapLink(f.history, text, "https://example.com");
            assertEquals(java.util.List.of("https://example.com"), f.opened);
        }
    }
}
