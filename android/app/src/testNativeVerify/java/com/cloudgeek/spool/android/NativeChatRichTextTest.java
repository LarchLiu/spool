package com.cloudgeek.spool.android;

import static org.junit.Assert.*;

import android.app.Activity;
import android.graphics.Typeface;
import android.os.Looper;
import android.text.Editable;
import android.text.Selection;
import android.text.Spannable;
import android.text.Spanned;
import android.text.TextPaint;
import android.view.View;
import android.view.ViewGroup;
import android.widget.LinearLayout;
import android.widget.TextView;
import java.util.ArrayDeque;
import java.util.ArrayList;
import java.util.List;
import java.util.Map;
import java.util.HashMap;
import java.util.concurrent.AbstractExecutorService;
import java.util.concurrent.Future;
import java.util.concurrent.TimeUnit;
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
public class NativeChatRichTextTest {
    private static final class Worker extends AbstractExecutorService implements AutoCloseable {
        final ArrayDeque<Runnable> queue = new ArrayDeque<>();
        boolean stopped;
        int submissions;
        @Override public void execute(Runnable job) { queue.add(job); submissions++; }
        void one() throws Exception {
            while (!queue.isEmpty() && ((Future<?>) queue.peek()).isCancelled()) queue.remove();
            if (queue.isEmpty()) return;
            Runnable job = queue.remove(); Thread thread = new Thread(job, "spool-chat-rich-test"); thread.start();
            try { thread.join(10_000); assertFalse(thread.isAlive()); if (!((Future<?>) job).isCancelled()) ((Future<?>) job).get(); }
            finally { if (thread.isAlive()) { thread.interrupt(); thread.join(); } }
        }
        @Override public void shutdown() { stopped = true; }
        @Override public List<Runnable> shutdownNow() {
            stopped = true; List<Runnable> pending = new ArrayList<>(queue); queue.clear();
            for (Runnable job : pending) ((Future<?>) job).cancel(true); return pending;
        }
        @Override public boolean isShutdown() { return stopped; }
        @Override public boolean isTerminated() { return stopped && queue.isEmpty(); }
        @Override public boolean awaitTermination(long timeout, TimeUnit unit) { return isTerminated(); }
        @Override public void close() { shutdownNow(); }
    }
    private static final class Scene implements AutoCloseable {
        final ActivityController<Activity> controller;
        final LinearLayout root;
        final NativeUi ui;
        final NativeTypographyRuntime typography = new NativeTypographyRuntime();
        final NativeAppearanceRuntime appearance = new NativeAppearanceRuntime(typography);
        final NativeAppearancePreferences preferences;
        final NativeChatPresentation presentation;
        final Worker worker = new Worker();
        final NativeHistoryScroll.State state = new NativeHistoryScroll.State();
        final NativeMarkwonHistory history;
        final NativeUi.Composer composer;
        int width = 1000;
        String size = "normal", theme = "light";
        Scene() { this("en"); }
        Scene(String locale) { this(locale, "mdpi"); }
        Scene(String locale, String density) {
            RuntimeEnvironment.setQualifiers("w1000dp-h800dp-" + density);
            controller = Robolectric.buildActivity(Activity.class).setup();
            ui = new NativeUi(controller.get(), false, locale);
            root = new LinearLayout(controller.get()); root.setOrientation(LinearLayout.VERTICAL);
            Map<String, String> storage = new HashMap<>();
            preferences = new NativeAppearancePreferences(new NativeAppearancePreferences.Storage() {
                public String read(String group) { return storage.get(group); }
                public boolean save(String group, String value) { storage.put(group, value); return true; }
            });
            refresh(); presentation = new NativeChatPresentation(root, ui, typography, appearance);
            history = new NativeMarkwonHistory(ui, state, ignored -> {}, worker);
            presentation.beforeReflow = history::preserveTypographyPosition;
            root.addView(history, new LinearLayout.LayoutParams(-1, 0, 1));
            composer = ui.new Composer("Message", () -> {}, () -> {}, () -> {}, () -> {});
            root.addView(composer, new LinearLayout.LayoutParams(-1, -2));
            controller.get().setContentView(root); frames();
        }
        void refresh() {
            appearance.refresh(theme, new NativeTypographyPreferences.Snapshot(size, 0), preferences.snapshot(),
                    NativeAppearanceSystem.Signals.defaults(), root.getResources().getConfiguration(),
                    root.getResources().getDisplayMetrics(), width, ui.locale);
        }
        void reading(String font, String spacing, String width) throws Exception {
            assertEquals(NativeAppearancePreferences.Update.SAVED, preferences.update("reading", new JSONObject()
                    .put("reading_font", font).put("reading_spacing", spacing).put("reading_width", width)));
            refresh();
        }
        void resize(int next) {
            width = next; RuntimeEnvironment.setQualifiers("w" + width + "dp-h800dp-mdpi");
            controller.get().getWindow().setLayout(width, 800); refresh();
        }
        void source(String text) { history.begin(); history.markdown("answer", text); history.end(); }
        void frame() {
            root.measure(View.MeasureSpec.makeMeasureSpec(width, View.MeasureSpec.EXACTLY), View.MeasureSpec.makeMeasureSpec(800, View.MeasureSpec.EXACTLY));
            root.layout(0, 0, width, 800); root.getViewTreeObserver().dispatchOnPreDraw();
        }
        void frames() { for (int i = 0; i < 6; i++) { frame(); Shadows.shadowOf(Looper.getMainLooper()).idle(); } }
        void ready() throws Exception {
            for (int i = 0; i < 30; i++) {
                frames();
                if (worker.queue.isEmpty()) { assertEquals(0, history.metrics().getLong("precomputeFailures")); return; }
                worker.one();
            }
            fail("Production precompute must settle: " + history.metrics() + " applications=" + presentation.typography.applications);
        }
        TextView containing(String value) {
            return texts(history).stream().filter(text -> text.getText().toString().contains(value)).findFirst().orElseThrow();
        }
        @Override public void close() { history.dispose(); worker.close(); presentation.close(); controller.close(); }
    }
    private static List<TextView> texts(View view) {
        List<TextView> result = new ArrayList<>(); if (view instanceof TextView) result.add((TextView) view);
        if (view instanceof ViewGroup) for (int i = 0; i < ((ViewGroup) view).getChildCount(); i++) result.addAll(texts(((ViewGroup) view).getChildAt(i)));
        return result;
    }
    private static TextPaint run(TextView view, int offset) {
        TextPaint paint = new TextPaint(view.getPaint()); Spanned text = (Spanned) view.getText();
        for (android.text.style.MetricAffectingSpan span : text.getSpans(offset, offset + 1, android.text.style.MetricAffectingSpan.class)) span.updateMeasureState(paint);
        return paint;
    }
    @Test public void realHeadingSpansUseSharedRolesAndDoNotInheritReadingFontOrSpacing() throws Exception {
        try (Scene scene = new Scene()) {
            scene.source("# First\n\n## Second\n\n### Third\n\n#### Fourth\n\n##### Fifth\n\n###### Sixth\n\nParagraph **bold** and `code`."); scene.ready();
            scene.reading("serif", "relaxed", "narrow"); scene.ready();
            for (String size : new String[] {"small", "normal", "large"}) {
                scene.size = size; scene.refresh(); scene.ready();
                String[] titles = {"First", "Second", "Third", "Fourth", "Fifth", "Sixth"};
                for (int i = 0; i < titles.length; i++) {
                    TextView view = scene.containing(titles[i]); Spanned text = (Spanned) view.getText();
                    NativeChatPresentation.HeadingMetrics[] spans = text.getSpans(0, text.length(), NativeChatPresentation.HeadingMetrics.class);
                    assertEquals(1, spans.length); assertEquals(i + 1, spans[0].level);
                    TextPaint paint = run(view, 0); NativeTypography.TextStyle role = NativeTypography.resolve(NativeTypography.headingRole(i + 1), size);
                    assertEquals(role.fontSizeSp, paint.getTextSize(), .01f);
                    assertNotEquals(Typeface.create("serif", paint.getTypeface().getStyle()), paint.getTypeface());
                    assertTrue(view.getLayout().getHeight() >= Math.round(role.fontSizeSp * role.lineHeight));
                }
            }
            TextView paragraph = scene.containing("Paragraph");
            assertEquals(Typeface.create("serif", Typeface.NORMAL), run(paragraph, 0).getTypeface());
            assertEquals(Typeface.MONOSPACE, run(paragraph, paragraph.getText().toString().indexOf("code")).getTypeface());
            assertEquals(0, scene.history.metrics().getLong("parseErrors"));
        }
    }
    @Test public void proseWidthUsesActualBodyPaintWhileNativeWideContentAndNestedAncestorsStayWide() throws Exception {
        try (Scene scene = new Scene()) {
            scene.source("Paragraph " + "reading words ".repeat(35) + "\n\n> Quote paragraph\n>\n> - Nested reading\n>   - Deep reading\n\n```text\n" + "wide ".repeat(80) + "\n```\n\n| Header | Value |\n| --- | --- |\n| table | " + "cell ".repeat(20) + " |\n\n> Prose before code\n>\n> ```text\n> " + "nested wide ".repeat(50) + "\n> ```"); scene.ready();
            scene.reading("serif", "compact", "narrow"); scene.ready();
            TextView body = scene.containing("Paragraph"); assertEquals(600, body.getWidth());
            TextView quote = scene.containing("Quote paragraph"); assertEquals(600, quote.getWidth());
            assertTrue("A native code viewport must use the history width, not the reading cap", texts(scene.history).stream()
                    .filter(text -> text.getText().toString().contains("wide wide")).anyMatch(text -> text.getWidth() > 600));
            TextView table = scene.containing("Header");
            assertNotEquals(Typeface.create("serif", Typeface.NORMAL), table.getTypeface());
            TextView nested = scene.containing("Prose before code"); assertEquals(600, nested.getWidth());
            assertTrue("Only the prose leaf narrows inside a wide quote", scene.containing("nested wide nested wide").getWidth() > 600);
            scene.reading("system", "normal", "wide"); scene.ready(); assertEquals(840, scene.containing("Paragraph").getWidth());
            scene.resize(360); scene.history.probePosition(0); scene.ready(); assertTrue(scene.containing("Paragraph").getWidth() <= 336);
        }
    }
    @Test public void readingChoicesChangeRenderedLineBoxesAndKeepNestedHeadingAndCodeMetrics() throws Exception {
        try (Scene scene = new Scene()) {
            scene.source("> #### Nested title\n>\n> Natural " + "reading words ".repeat(40) + "\n>\n> - List with `code` and **bold**"); scene.ready();
            TextView view = scene.containing("Nested title");
            int headingHeight = view.getLayout().getLineTop(1) - view.getLayout().getLineTop(0);
            long prepared = scene.history.metrics().getLong("preparedBlocks");
            for (String font : new String[] {"serif", "system"}) for (String spacing : new String[] {"compact", "relaxed", "normal"}) {
                scene.reading(font, spacing, "narrow"); scene.ready(); view = scene.containing("Nested title");
                assertEquals(headingHeight, view.getLayout().getLineTop(1) - view.getLayout().getLineTop(0));
                int natural = view.getText().toString().indexOf("Natural");
                assertEquals(Typeface.create(NativeTypography.fontFamily(font), Typeface.NORMAL), run(view, natural).getTypeface());
                int line = view.getLayout().getLineForOffset(natural);
                assertEquals(Math.round(view.getTextSize() * NativeTypography.readingSpacing(spacing)),
                        view.getLayout().getLineTop(line + 1) - view.getLayout().getLineTop(line));
                assertEquals(Typeface.MONOSPACE, run(view, view.getText().toString().indexOf("code")).getTypeface());
                assertEquals(prepared, scene.history.metrics().getLong("preparedBlocks"));
            }
        }
    }
    @Test public void recyclingDropsViewMetricCacheButReusesSemanticBlocksWithoutParsing() throws Exception {
        try (Scene scene = new Scene()) {
            scene.history.setItemViewCacheSize(0);
            scene.source(("A cached paragraph with **bold** words.\n\n").repeat(60)); scene.ready();
            scene.history.probePosition(0); scene.ready(); scene.history.probePosition(40); scene.ready();
            long count = scene.history.metrics().getLong("typographyPrecomputes");
            long prepared = scene.history.metrics().getLong("preparedBlocks");
            scene.history.probePosition(0); scene.ready();
            assertTrue(scene.history.metrics().getLong("recycles") > 0);
            assertTrue("A recycled holder needs a new owner-bound final ticket", scene.history.metrics().getLong("typographyPrecomputes") > count);
            assertEquals("Recycling never reparses or rerenders semantic blocks", prepared, scene.history.metrics().getLong("preparedBlocks"));
            count = scene.history.metrics().getLong("typographyPrecomputes"); scene.ready();
            assertEquals("An unchanged bound row reuses its final metric result", count, scene.history.metrics().getLong("typographyPrecomputes"));
            scene.history.probePosition(40); scene.ready(); count = scene.history.metrics().getLong("typographyPrecomputes");
            scene.size = "large"; scene.theme = "dark"; scene.refresh(); scene.ready();
            scene.history.probePosition(0); scene.ready();
            assertTrue(scene.history.metrics().getLong("typographyPrecomputes") > count);
            TextView returned = scene.containing("cached paragraph");
            assertEquals(18, returned.getTextSize(), .01f);
            assertEquals("延迟进入视口的行不能恢复旧 NativeUi 配色", new WebPalette(true).text, returned.getCurrentTextColor());
        }
    }
    @Test public void formalUserRichTextReflowsWithoutReparsingAndPreservesSelectionAndCode() throws Exception {
        try (Scene scene = new Scene()) {
            NativeMessage message = new NativeMessage(scene.ui, "# User title\n\nNatural **strong** with [link](https://example.invalid) and `code`.\n\n> Quote\n>\n> - Nested", true, "User", 0, false, ignored -> {});
            scene.history.begin(); scene.history.chrome("user/heading", true, children -> children.use("message", "user", () -> message)); scene.history.end(); scene.frames();
            TextView body = texts(message.content).stream().filter(text -> text.getText().toString().startsWith("Natural")).findFirst().orElseThrow();
            Spanned original = (Spanned) body.getText(); Object link = original.getSpans(0, original.length(), android.text.style.ClickableSpan.class)[0];
            Selection.setSelection((Spannable) body.getText(), 1, 7);
            scene.reading("serif", "relaxed", "narrow"); scene.size = "large"; scene.refresh(); scene.ready();
            assertEquals(18, body.getTextSize(), .01f); assertEquals(Typeface.create("serif", Typeface.NORMAL), body.getTypeface());
            assertEquals(1, body.getSelectionStart()); assertEquals(7, body.getSelectionEnd());
            assertSame(link, ((Spanned) body.getText()).getSpans(0, body.length(), android.text.style.ClickableSpan.class)[0]);
            TextView heading = texts(message.content).stream().filter(text -> text.getText().toString().equals("User title")).findFirst().orElseThrow();
            assertEquals(NativeTypography.resolve("text.heading.lg", "large").fontSizeSp, heading.getTextSize(), .01f);
            assertNotEquals(Typeface.create("serif", Typeface.NORMAL), heading.getTypeface());
            assertEquals(0, scene.worker.submissions);
        }
    }
    @Test public void nativeListMarkersCheckboxBaselineAndQuoteColorsFollowReadingMetrics() throws Exception {
        try (Scene scene = new Scene()) {
            NativeMessage message = new NativeMessage(scene.ui,
                    "1. Ordered body\n\n- [ ] Task body\n\nSeparator paragraph\n\n- Bullet body\n\n> Quoted body",
                    true, "User", 0, false, ignored -> {});
            scene.history.begin(); scene.history.chrome("user/list", true,
                    children -> children.use("message", "user", () -> message)); scene.history.end(); scene.frames();
            scene.reading("serif", "relaxed", "narrow"); scene.size = "large"; scene.theme = "dark"; scene.refresh(); scene.ready();
            TextView number = scene.containing("1.");
            assertEquals(18, number.getTextSize(), .01f);
            assertEquals(Typeface.create("serif", Typeface.NORMAL), number.getTypeface());
            TextView task = scene.containing("Task body"); View taskRow = task;
            while (!(taskRow instanceof NativeMarkdownListItem)) taskRow = (View) taskRow.getParent();
            View checkbox = ((ViewGroup) taskRow).getChildAt(1);
            assertEquals("勾选框与阅读容器内的真实首行基线对齐", task.getBaseline() - checkbox.getHeight(), checkbox.getTop());
            View bulletRow = scene.containing("Bullet body");
            while (!(bulletRow instanceof NativeMarkdownListItem)) bulletRow = (View) bulletRow.getParent();
            View bullet = ((ViewGroup) bulletRow).getChildAt(1);
            assertTrue(bullet instanceof NativeMarkdownBullet);
            assertEquals(Math.round(18 * 1.9f), bullet.getHeight());
            TextView quote = scene.containing("Quoted body");
            assertEquals(new WebPalette(true).muted, quote.getCurrentTextColor());
            assertEquals(NativeAppearancePreferences.Update.SAVED,
                    scene.preferences.update("accessibility", new JSONObject().put("contrast", "more")));
            scene.refresh(); scene.ready();
            assertEquals(new WebPalette(true).text, quote.getCurrentTextColor());
            assertEquals("列表与配色更新不产生解析或业务工作", 0, scene.worker.submissions);
        }
    }
    @Test public void latePrecomputeRejectsTypographyWidthContentAndRecycledOwnershipButPaletteDoesNotRestartWork() throws Exception {
        try (Scene scene = new Scene()) {
            scene.source("Original paragraph."); scene.worker.one(); scene.frames();
            assertFalse(scene.worker.queue.isEmpty());
            scene.size = "large"; scene.refresh(); scene.resize(900); scene.frames();
            scene.worker.one(); Shadows.shadowOf(Looper.getMainLooper()).idle();
            assertTrue(scene.history.metrics().getLong("rejectedPrecomputes") > 0); scene.ready();
            TextView view = scene.containing("Original"); NativeTypographyRuntime.Measurement ticket = scene.typography.measurement(view, view.getWidth());
            long prepared = scene.history.metrics().getLong("preparedBlocks"); int submitted = scene.worker.submissions;
            Object document = view.getText(); android.text.Layout layout = view.getLayout();
            scene.theme = "dark"; scene.refresh(); scene.ready();
            assertEquals(submitted, scene.worker.submissions); assertSame(document, view.getText()); assertSame(layout, view.getLayout());
            assertTrue(scene.typography.accepts(ticket, view, view.getWidth())); assertEquals(prepared, scene.history.metrics().getLong("preparedBlocks"));
            scene.size = "small"; scene.refresh(); scene.frames();
            scene.source("Replacement paragraph."); scene.worker.one(); Shadows.shadowOf(Looper.getMainLooper()).idle();
            scene.history.begin(); scene.history.end(); scene.frames();
            while (!scene.worker.queue.isEmpty()) { scene.worker.one(); Shadows.shadowOf(Looper.getMainLooper()).idle(); }
            assertTrue(scene.history.metrics().getLong("rejectedPrecomputes") > 1);
            scene.source("Reused paragraph."); scene.ready(); assertEquals(14, scene.containing("Reused").getTextSize(), .01f);
        }
    }
    @Test @Config(sdk = 35) public void interactionBeforeOrAfterWorkerCompletionKeepsAPrivateSelectionBuffer() throws Exception {
        for (boolean completed : new boolean[] {false, true}) try (Scene scene = new Scene()) {
            scene.source("Selectable paragraph with **bold** words."); scene.worker.one(); scene.frames();
            assertFalse(scene.worker.queue.isEmpty());
            TextView text = scene.containing("Selectable");
            if (completed) scene.worker.one(); // 结果已投递主线程，但尚未安装。
            android.view.MotionEvent down = android.view.MotionEvent.obtain(0, 0, android.view.MotionEvent.ACTION_DOWN, 30, 10, 0);
            try { text.onTouchEvent(down); } finally { down.recycle(); }
            Selection.setSelection((Spannable) text.getText(), 1, 10);
            Object document = text.getText(); scene.ready();
            assertSame("交互之后迟到的结果不能替换选区缓冲区", document, text.getText());
            assertFalse(text.getText() instanceof android.text.PrecomputedText);
            assertEquals(1, text.getSelectionStart()); assertEquals(10, text.getSelectionEnd());
            assertEquals("electable", text.getText().subSequence(1, 10).toString());
        }
    }
    @Test public void obsoleteMetricJobsAreCancelledOnReadingChangesRecyclingAndReplacement() throws Exception {
        try (Scene scene = new Scene()) {
            scene.history.setItemViewCacheSize(0);
            scene.source(("A long paragraph " + "reading words ".repeat(20) + "\n\n").repeat(60));
            scene.worker.one(); scene.frames();
            List<Runnable> old = new ArrayList<>(scene.worker.queue); assertFalse(old.isEmpty());
            scene.reading("serif", "relaxed", "narrow"); scene.resize(900); scene.frames();
            for (Runnable job : old) assertTrue("旧字号和宽度的度量任务必须取消", ((Future<?>) job).isCancelled());
            old = new ArrayList<>(scene.worker.queue);
            scene.history.probePosition(40); scene.frames();
            assertTrue("回收或 detach 的旧行不能继续排队度量", old.stream().anyMatch(job -> ((Future<?>) job).isCancelled()));
            old = new ArrayList<>(scene.worker.queue);
            scene.source("Replacement paragraph.");
            for (Runnable job : old) assertTrue("替换正文时废弃旧生命周期的度量", ((Future<?>) job).isCancelled());
            scene.ready(); assertEquals(0, scene.history.pending());
            assertEquals("Replacement paragraph.", scene.containing("Replacement").getText().toString());
        }
    }
    @Test public void dedicatedLayoutBindingsSkipGenericMainThreadMeasurement() throws Exception {
        try (Scene scene = new Scene(); NativeTypographySession session = new NativeTypographySession(scene.root, scene.ui, scene.typography)) {
            TextView text = new TextView(scene.ui.context); text.setText("Owned worker metrics"); scene.root.addView(text);
            int[] layouts = {0}; session.bind("owned", text, "text.body", true, null, target -> layouts[0]++);
            session.refresh(new NativeTypographyPreferences.Snapshot("normal", 0)); scene.frames();
            assertTrue(layouts[0] > 0); assertEquals(0, session.measurements); assertNull(session.measured("owned"));
            TextView generic = new TextView(scene.ui.context); generic.setText("Generic metrics"); scene.root.addView(generic);
            session.bind("generic", generic, "text.body", true); scene.frames();
            assertNotNull("普通绑定仍保留手动度量缓存", session.measured("generic"));
            assertNull(session.measured("owned"));
        }
    }
    @Test public void firstOrderedListLayoutReservesLongMarkersBeforeDrawing() throws Exception {
        try (Scene scene = new Scene()) {
            scene.source("123456789. Long ordered body\n123456790. Second body"); scene.ready();
            TextView view = scene.containing("Long ordered"); Spanned text = (Spanned) view.getText();
            io.noties.markwon.core.spans.OrderedListItemSpan[] markers = text.getSpans(0, text.length(), io.noties.markwon.core.spans.OrderedListItemSpan.class);
            assertEquals(2, markers.length);
            assertTrue(markers[0].getLeadingMargin(true) >= Math.ceil(view.getPaint().measureText("123456789.")));
            int offset = text.toString().indexOf("Long ordered");
            assertTrue("首次绘制之前正文就避开编号", view.getLayout().getPrimaryHorizontal(offset) >= markers[0].getLeadingMargin(true));
            scene.size = "large"; scene.refresh(); scene.ready();
            text = (Spanned) view.getText(); markers = text.getSpans(0, text.length(), io.noties.markwon.core.spans.OrderedListItemSpan.class);
            assertTrue(markers[0].getLeadingMargin(true) >= Math.ceil(view.getPaint().measureText("123456789.")));
        }
    }
    @Test public void nativeFallbackKeepsTaskCheckboxesCompletionAndNestedContent() throws Exception {
        try (Scene scene = new Scene()) {
            String source = "- [x] Completed **task**\n\n  ```text\n  nested code\n  ```\n\n- [ ] Pending task\n\n  - Nested bullet";
            scene.source(source); scene.ready();
            assertEquals(1, scene.history.metrics().getJSONArray("nativeBlocks").length());
            for (String value : new String[] {"Completed task", "Pending task"}) {
                View row = scene.containing(value);
                while (!(row instanceof NativeMarkdownListItem)) row = (View) row.getParent();
                View checkbox = ((ViewGroup) row).getChildAt(1);
                assertEquals("markdown:input", checkbox.getTag());
                android.view.accessibility.AccessibilityNodeInfo info = checkbox.createAccessibilityNodeInfo();
                assertTrue(info.isCheckable()); assertEquals(value.startsWith("Completed"), info.isChecked()); assertFalse(info.isEnabled());
            }
            assertNotNull(scene.containing("nested code")); assertNotNull(scene.containing("Nested bullet"));
            scene.source(source.replace("[x]", "[ ]").replace("[ ] Pending", "[x] Pending")); scene.ready();
            View row = scene.containing("Completed task"); while (!(row instanceof NativeMarkdownListItem)) row = (View) row.getParent();
            assertFalse(((ViewGroup) row).getChildAt(1).createAccessibilityNodeInfo().isChecked());
            row = scene.containing("Pending task"); while (!(row instanceof NativeMarkdownListItem)) row = (View) row.getParent();
            assertTrue(((ViewGroup) row).getChildAt(1).createAccessibilityNodeInfo().isChecked());
        }
    }
    @Test public void headingBaseMetricsPrecedeInlineCodeBoldAndItalicStyles() throws Exception {
        try (Scene scene = new Scene()) {
            scene.source("# Use `command` and **bold** with *italic*"); scene.ready();
            for (String size : new String[] {"small", "normal", "large"}) {
                scene.size = size; scene.refresh(); scene.ready();
                TextView view = scene.containing("command"); Spanned text = (Spanned) view.getText();
                int offset = text.toString().indexOf("command");
                float expected = android.util.TypedValue.applyDimension(android.util.TypedValue.COMPLEX_UNIT_SP,
                        NativeTypography.resolve("text.code", size).fontSizeSp, view.getResources().getDisplayMetrics());
                TextPaint actual = run(view, offset);
                assertEquals(Typeface.MONOSPACE, actual.getTypeface()); assertEquals(expected, actual.getTextSize(), .01f);
                assertTrue(actual.getTextSize() < run(view, 0).getTextSize());
                TextPaint bold = run(view, text.toString().indexOf("bold"));
                TextPaint italic = run(view, text.toString().indexOf("italic"));
                assertTrue(bold.getTypeface().isBold() || bold.isFakeBoldText());
                assertTrue(italic.getTypeface().isItalic() || italic.getTextSkewX() != 0);
            }
        }
    }
    @Test public void densityThreeUserInlineCodeKeepsNormalBodyLineSpacing() throws Exception {
        try (Scene scene = new Scene("en", "xxhdpi")) {
            NativeMessage message = new NativeMessage(scene.ui,
                    "Body with `short` and `a_very_long_inline_code_identifier` outside. " + "Reading words. ".repeat(30),
                    true, "User", 0, false, ignored -> {});
            scene.history.begin(); scene.history.chrome("user/density", true,
                    children -> children.use("message", "user", () -> message)); scene.history.end(); scene.ready();
            TextView view = scene.containing("Body");
            assertEquals(3, view.getResources().getDisplayMetrics().density, .01);
            assertEquals(45, view.getTextSize(), .01);
            Spanned text = (Spanned) view.getText();
            NativeMarkdown.InlineCode shortCode = text.getSpans(0, text.length(), NativeMarkdown.InlineCode.class)[0];
            assertEquals(39, shortCode.paint(view.getPaint()).getTextSize(), .01);
            assertEquals(39, run(view, text.toString().indexOf("a_very_long")).getTextSize(), .01);
            assertTrue(view.getLineCount() > 1);
            float lineBox = NativeUi.cssLineBox(45, NativeTypography.readingSpacing("normal"), 3);
            assertEquals(lineBox, ((NativeTextView) view).lineBox, .01);
            assertEquals(Math.round(lineBox), view.getLayout().getLineTop(1) - view.getLayout().getLineTop(0), 1);
            scene.reading("serif", "normal", "narrow"); scene.ready();
            assertEquals(lineBox, ((NativeTextView) view).lineBox, .01);
        }
    }
    @Test public void compactUserReadingReservesInlineCodeInkAndPaddingAfterFinalMetrics() throws Exception {
        try (Scene scene = new Scene("zh-CN")) {
            NativeMessage message = new NativeMessage(scene.ui, "`中文🙂`", true, "User", 0, false, ignored -> {});
            scene.history.begin(); scene.history.chrome("user/code", true, children -> children.use("message", "user", () -> message)); scene.history.end(); scene.frames();
            TextView view = scene.containing("中文🙂");
            // 模拟回退字形的更大度量，生产代码 chip 仍使用原来的 spans 与绘制路径。
            ((Spannable) view.getText()).setSpan(new android.text.style.RelativeSizeSpan(1.8f), 0, view.length(), Spanned.SPAN_EXCLUSIVE_EXCLUSIVE);
            scene.reading("serif", "compact", "narrow");
            for (String size : new String[] {"small", "normal", "large"}) {
                scene.size = size; scene.refresh(); scene.ready();
                android.graphics.Bitmap image = android.graphics.Bitmap.createBitmap(view.getWidth(), view.getHeight(), android.graphics.Bitmap.Config.ARGB_8888);
                int[] backgrounds = {0};
                try {
                    view.draw(new android.graphics.Canvas(image) {
                        @Override public void drawRoundRect(float left, float top, float right, float bottom, float rx, float ry, android.graphics.Paint paint) {
                            if (paint.getColor() == scene.ui.soft || paint.getColor() == scene.ui.line) {
                                backgrounds[0]++; android.graphics.Rect clip = getClipBounds();
                                float border = paint.getStyle() == android.graphics.Paint.Style.STROKE ? paint.getStrokeWidth() / 2 : 0;
                                String metrics = "size=" + size + ", background=" + top + ".." + bottom + ", border=" + border + ", clip=" + clip
                                        + ", lineBox=" + ((NativeTextView) view).lineBox + ", baseline=" + view.getLayout().getLineBaseline(0);
                                assertTrue("代码背景顶部不得裁切：" + metrics, top - border >= clip.top);
                                assertTrue("代码背景底部不得裁切：" + metrics, bottom + border <= clip.bottom);
                            }
                            super.drawRoundRect(left, top, right, bottom, rx, ry, paint);
                        }
                    });
                    assertTrue(backgrounds[0] > 0);
                } finally { image.recycle(); }
            }
        }
    }
    @Test public void userReadingFontChangesRemoveOldCjkFacesButKeepInlineStylesAndSelection() throws Exception {
        try (Scene scene = new Scene("ja")) {
            java.nio.file.Path config = java.nio.file.Files.createTempFile(java.nio.file.Path.of(System.getProperty("java.io.tmpdir")), "reading-font-", ".xml");
            try {
                java.nio.file.Files.writeString(config, "<familyset><family lang='ja'><font index='0' weight='400'>NotoSansCJK-Regular.ttc</font></family></familyset>");
                scene.ui.cjkFonts = new NativeCjkFallback(config.toFile(), new java.io.File(System.getProperty("robolectric.nativeruntime.fontdir")));
                NativeMessage message = new NativeMessage(scene.ui, "日本語 **文字** [リンク](https://example.invalid) `code`", true, "User", 0, false, ignored -> {});
                scene.history.begin(); scene.history.chrome("user/cjk", true, children -> children.use("message", "user", () -> message)); scene.history.end(); scene.frames();
                TextView view = scene.containing("日本語"); Spanned text = (Spanned) view.getText();
                assertTrue(text.getSpans(0, text.length(), NativeCjkFallback.FaceSpan.class).length > 0);
                Object link = text.getSpans(0, text.length(), android.text.style.ClickableSpan.class)[0];
                Selection.setSelection((Spannable) text, 0, 3);
                scene.reading("serif", "normal", "normal"); scene.ready(); text = (Spanned) view.getText();
                assertEquals(0, text.getSpans(0, text.length(), NativeCjkFallback.FaceSpan.class).length);
                assertEquals(Typeface.create("serif", Typeface.NORMAL), run(view, 0).getTypeface());
                assertEquals(0, view.getSelectionStart()); assertEquals(3, view.getSelectionEnd());
                assertSame(link, text.getSpans(0, text.length(), android.text.style.ClickableSpan.class)[0]);
                scene.reading("system", "normal", "normal"); scene.ready(); text = (Spanned) view.getText();
                assertTrue("切回系统字体恢复原生 CJK 回退", text.getSpans(0, text.length(), NativeCjkFallback.FaceSpan.class).length > 0);
            } finally { java.nio.file.Files.delete(config); }
        }
    }
    @Test public void unchangedRowsKeepPrecomputationAfterASiblingReplacement() throws Exception {
        try (Scene scene = new Scene()) {
            scene.source("Unchanged paragraph.\n\n```text\nold code\n```"); scene.ready();
            TextView retained = scene.containing("Unchanged");
            scene.source("Unchanged paragraph.\n\n```text\nnew code\n```"); scene.ready();
            assertSame("DiffUtil 保留的首段无需重新绑定", retained, scene.containing("Unchanged"));
            long count = scene.history.metrics().getLong("typographyPrecomputes");
            scene.size = "large"; scene.refresh(); scene.ready();
            assertTrue("复用行仍消费当前生命周期的预计算", scene.history.metrics().getLong("typographyPrecomputes") > count);
            assertEquals(18, retained.getTextSize(), .01f);
        }
    }
    @Test public void readingReflowKeepsComposerDraftCompositionFocusAndRecyclerAnchor() throws Exception {
        try (Scene scene = new Scene()) {
            scene.source(("Reading paragraph with **bold** words. ".repeat(8) + "\n\n").repeat(20)); scene.ready();
            scene.history.probePosition(5); scene.ready();
            String key = scene.state.recyclerKey; long id = scene.state.recyclerId; int offset = scene.state.recyclerOffset;
            scene.composer.input.setText("Unsubmitted draft"); scene.composer.input.requestFocus(); scene.composer.input.setSelection(2, 7);
            Editable draft = scene.composer.input.getText(); Object composition = new Object(); draft.setSpan(composition, 3, 6, Spanned.SPAN_COMPOSING);
            scene.reading("serif", "relaxed", "narrow"); scene.size = "large"; scene.refresh(); scene.ready();
            assertEquals(key, scene.state.recyclerKey); assertEquals(id, scene.state.recyclerId); assertEquals(offset, scene.state.recyclerOffset); assertFalse(scene.state.following);
            assertSame(draft, scene.composer.input.getText()); assertEquals(2, scene.composer.input.getSelectionStart()); assertEquals(7, scene.composer.input.getSelectionEnd());
            assertEquals(3, draft.getSpanStart(composition)); assertEquals(6, draft.getSpanEnd(composition)); assertTrue(scene.composer.input.hasFocus());
            scene.history.reduceMotion(true); scene.history.latest(); scene.ready(); assertTrue(scene.state.following);
            scene.reading("system", "compact", "wide"); scene.ready(); assertTrue(scene.state.following);
        }
    }
}
