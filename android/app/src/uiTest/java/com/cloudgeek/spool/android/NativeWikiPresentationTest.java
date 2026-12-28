package com.cloudgeek.spool.android;

import static org.junit.Assert.*;

import android.app.Activity;
import android.content.res.Configuration;
import android.graphics.Typeface;
import android.graphics.drawable.GradientDrawable;
import android.os.Looper;
import android.text.Editable;
import android.text.Selection;
import android.text.Spannable;
import android.text.Spanned;
import android.util.TypedValue;
import android.view.View;
import android.view.ViewGroup;
import android.widget.Button;
import android.widget.EditText;
import android.widget.FrameLayout;
import android.widget.LinearLayout;
import android.widget.ScrollView;
import android.widget.TextView;
import java.util.ArrayList;
import java.util.HashMap;
import java.util.List;
import java.util.Map;
import org.json.JSONArray;
import org.json.JSONObject;
import org.junit.Test;
import org.junit.runner.RunWith;
import org.robolectric.Robolectric;
import org.robolectric.Shadows;
import org.robolectric.android.controller.ActivityController;
import org.robolectric.annotation.Config;
import org.robolectric.annotation.GraphicsMode;
import org.robolectric.annotation.LooperMode;
import org.robolectric.util.ReflectionHelpers;

/** 正式 Wiki 窗口的原地更新；真实平台仍需独立设备验收。 */
@RunWith(org.robolectric.RobolectricTestRunner.class)
@Config(sdk = {26, 35}, qualifiers = "w1000dp-h1200dp-mdpi")
@GraphicsMode(GraphicsMode.Mode.NATIVE)
@LooperMode(LooperMode.Mode.PAUSED)
public class NativeWikiPresentationTest {
    private static final String[] DENSITIES = {"compact", "normal", "comfortable"};
    private static final String[] CORNERS = {"subtle", "normal", "rounded"};
    private static final class Environment implements AutoCloseable {
        final ActivityController<Activity> activity = Robolectric.buildActivity(Activity.class).setup().visible();
        final FrameLayout root = new FrameLayout(activity.get());
        final NativeUi ui = new NativeUi(activity.get(), false, "en");
        final NativeTypographyRuntime typography = new NativeTypographyRuntime();
        final NativeAppearanceRuntime appearance = new NativeAppearanceRuntime(typography);
        final NativeAppearancePreferences preferences;
        final Configuration original;
        String mode = "normal", theme = "light", locale = "en";
        Environment(float scale) {
            Map<String, String> saved = new HashMap<>();
            preferences = new NativeAppearancePreferences(new NativeAppearancePreferences.Storage() {
                public String read(String group) { return saved.get(group); }
                public boolean save(String group, String value) { saved.put(group, value); return true; }
            });
            original = new Configuration(root.getResources().getConfiguration());
            Configuration next = new Configuration(original); next.fontScale = scale;
            root.getResources().updateConfiguration(next, root.getResources().getDisplayMetrics());
            ui.appearanceRuntime = appearance; activity.get().setContentView(root); frames(root, 1000, 1200); publish();
        }
        void publish() {
            ui.refreshPresentation(theme.equals("dark"), locale);
            appearance.refresh(theme, new NativeTypographyPreferences.Snapshot(mode, 0), preferences.snapshot(),
                    NativeAppearanceSystem.Signals.defaults(), root.getResources().getConfiguration(), root.getResources().getDisplayMetrics(), 1000, locale);
        }
        void update(String group, JSONObject value) {
            NativeAppearancePreferences.Update result = preferences.update(group, value);
            assertTrue(result.toString(), result == NativeAppearancePreferences.Update.SAVED || result == NativeAppearancePreferences.Update.UNCHANGED); publish();
        }
        public void close() { root.getResources().updateConfiguration(original, root.getResources().getDisplayMetrics()); activity.close(); }
    }
    private static JSONObject json(Object... pairs) throws Exception {
        JSONObject value = new JSONObject(); for (int i = 0; i < pairs.length; i += 2) value.put((String) pairs[i], pairs[i + 1]); return value;
    }
    private static void frames(View root, int width, int height) {
        for (int i = 0; i < 6; i++) {
            root.measure(View.MeasureSpec.makeMeasureSpec(width, View.MeasureSpec.EXACTLY), View.MeasureSpec.makeMeasureSpec(height, View.MeasureSpec.EXACTLY));
            root.layout(0, 0, width, height); root.getViewTreeObserver().dispatchOnPreDraw(); Shadows.shadowOf(Looper.getMainLooper()).idle();
        }
    }
    private static <T extends View> List<T> views(View root, Class<T> type) {
        List<T> result = new ArrayList<>(); if (type.isInstance(root)) result.add(type.cast(root));
        if (root instanceof ViewGroup) for (int i = 0; i < ((ViewGroup) root).getChildCount(); i++) result.addAll(views(((ViewGroup) root).getChildAt(i), type)); return result;
    }
    private static TextView text(View root, String value) {
        for (TextView view : views(root, TextView.class)) if (value.contentEquals(view.getText())) return view;
        throw new AssertionError("Missing text " + value);
    }
    private static View control(View root, String label) {
        for (View view : views(root, View.class)) if (view.getContentDescription() != null && label.contentEquals(view.getContentDescription())) return view;
        throw new AssertionError("Missing control " + label);
    }
    private static void role(TextView view, String role, String mode) {
        assertEquals(TypedValue.applyDimension(TypedValue.COMPLEX_UNIT_SP, NativeTypography.resolve(role, mode).fontSizeSp,
                view.getResources().getDisplayMetrics()), view.getTextSize(), .01f);
        assertNotNull(view.getLayout());
    }
    private static int top(View view, View root) { int y = 0; while (view != root) { y += view.getTop(); view = (View) view.getParent(); } return y; }
    private static JSONObject reading(boolean enabled) throws Exception {
        return json("reading_font", enabled ? "serif" : "system", "reading_spacing", enabled ? "relaxed" : "normal", "reading_width", enabled ? "narrow" : "normal");
    }
    private static JSONObject bundle(String source) throws Exception {
        return json("project_id", "p", "account_id", "a", "project_name", "Example", "revision", json("revision_id", "v1"),
                "state", json("source_sha", "123456789abcdef", "source_dirty", true),
                "documents", new JSONArray().put(json("path", "index.md", "title", "Overview", "content", source))
                        .put(json("path", "flows/login.md", "title", "Login", "content", "# Login\n\nReady")));
    }
    private static float lineCenter(TextView view) {
        return view.getTop() + view.getTotalPaddingTop()
                + (view.getLayout().getLineTop(0) + view.getLayout().getLineBottom(0)) / 2f;
    }
    @Test public void navigationGroupTitlesAlignWithCountsAndCountsFollowThemeMetadata() throws Exception {
        for (float scale : new float[] {1, 1.3f}) try (Environment env = new Environment(scale)) {
            env.locale = "zh-CN"; env.publish();
            JSONObject value = bundle("# Overview\n\nText");
            value.getJSONArray("documents").put(json("path", "start.md", "title", "Start", "content", "# Start"));
            List<String> reads = new ArrayList<>();
            NativeWikiReader reader = new NativeWikiReader(env.ui, "p", "a", "Example", "Server",
                    (path, done) -> { reads.add(path); done.done(value, null); }, link -> fail());
            reader.show(); reader.getWindow().setLayout(360, 900);
            try {
                View root = (View) reader.shell.getParent(); frames(root, 360, 900);
                control(reader.header, NativeText.translate("Documents", env.locale)).performClick();
                frames(root, 360, 900);
                NativeDisclosureRow group = reader.navigation.findViewWithTag("wiki:Overview");
                assertNotNull(group);
                TextView count = text(group, "2");
                int requests = reads.size();
                for (String theme : new String[] {"light", "dark"}) for (String mode : NativeTypography.modes()) for (String density : DENSITIES) {
                    env.theme = theme; env.mode = mode;
                    env.update("layout", json("density", density)); frames(root, 360, 900);
                    assertEquals(NativeText.translate("Overview", env.locale), group.label.getText().toString());
                    role(group.label, "text.label", mode); role(count, "text.meta", mode);
                    assertEquals("标题与数量的真实文字行框应居中对齐", lineCenter(group.label), lineCenter(count), env.ui.dp(2));
                    assertTrue(group.label.getRight() <= count.getLeft());
                    assertEquals(NativeTypography.color(env.appearance.snapshot().palette, NativeTypography.resolve("text.meta", mode).colorRole), count.getCurrentTextColor());
                    if (count.getText() instanceof Spanned) assertEquals(0, ((Spanned) count.getText()).getSpans(0, count.length(), android.text.style.ForegroundColorSpan.class).length);
                    assertSame(count, text(group, "2")); assertTrue(group.isSelected()); assertEquals(requests, reads.size());
                }
                group.performClick(); frames(root, 360, 900); assertFalse(group.isSelected());
                group.performClick(); frames(root, 360, 900); assertTrue(group.isSelected());
                assertEquals(requests, reads.size());
            } finally { reader.dismiss(); }
        }
    }
    @Test public void wikiCountModeDoesNotChangeToolOutcomeOrDiffStatistics() throws Exception {
        try (Environment env = new Environment(1)) {
            String statistics = "Exit code 2 +12 -3";
            NativeDisclosureRow tool = new NativeDisclosureRow(env.ui, "Tool", "file-text", statistics, false, false, true, () -> fail());
            NativeDisclosureRow wiki = new NativeDisclosureRow(env.ui, "Overview", "file-text", "2", false, true, true, () -> fail());
            wiki.useMetadataStatistics(); wiki.useMetadataStatistics();
            env.root.addView(tool); env.root.addView(wiki);
            TextView summary = text(tool, statistics);
            CharSequence buffer = summary.getText();
            for (String theme : new String[] {"light", "dark"}) {
                env.theme = theme; env.publish(); frames(env.root, 360, 900);
                assertSame(buffer, summary.getText());
                Spanned rendered = (Spanned) summary.getText();
                assertEquals(3, rendered.getSpans(0, rendered.length(), android.text.style.ForegroundColorSpan.class).length);
                String[] tokens = {"Exit code 2", "+12", "-3"};
                NativeDiffPalette diff = new NativeDiffPalette(theme.equals("dark"));
                int[] colors = {env.appearance.snapshot().palette.error, diff.added, diff.deleted};
                for (int i = 0; i < tokens.length; i++) {
                    int start = statistics.indexOf(tokens[i]);
                    android.text.style.ForegroundColorSpan[] spans = rendered.getSpans(start, start + tokens[i].length(), android.text.style.ForegroundColorSpan.class);
                    assertEquals(1, spans.length);
                    android.text.TextPaint ink = new android.text.TextPaint(summary.getPaint());
                    spans[0].updateDrawState(ink); assertEquals(colors[i], ink.getColor());
                }
                wiki.bind("Overview", "file-text", "3"); frames(env.root, 360, 900);
                CharSequence count = text(wiki, "3").getText();
                if (count instanceof Spanned) assertEquals(0, ((Spanned) count).getSpans(0, count.length(), android.text.style.ForegroundColorSpan.class).length);
                assertTrue(tool.isSelected()); assertTrue(wiki.isSelected());
            }
        }
    }
    @Test public void emptyReaderUsesRolesDensityCornersAndSystemSpWithoutReplacingNodesOrRequesting() throws Exception {
        for (float scale : new float[] {1, 1.3f}) try (Environment env = new Environment(scale)) {
            JSONObject empty = bundle("").put("documents", new JSONArray()); List<String> reads = new ArrayList<>();
            NativeWikiReader reader = new NativeWikiReader(env.ui, "p", "a", "Example", "Server", (path, done) -> { reads.add(path); done.done(empty, null); }, link -> fail());
            reader.show(); reader.getWindow().setLayout(1000, 1200);
            try {
                View root = (View) reader.shell.getParent(); frames(root, 1000, 1200);
                TextView title = text(reader.body, "Your project, documented."), command = text(reader.body, "/wiki create"), caption = text(reader.body, "Use / → Wiki → Create Wiki in the project chat.");
                CharSequence buffer = title.getText(); List<View> nodes = views(reader.body, View.class); int requests = reads.size(), epoch = ReflectionHelpers.getField(reader, "viewEpoch");
                for (String mode : NativeTypography.modes()) for (int i = 0; i < DENSITIES.length; i++) for (boolean reading : new boolean[] {false, true}) {
                    env.mode = mode; env.update("layout", json("density", DENSITIES[i], "corner_style", CORNERS[i])); env.update("reading", reading(reading)); frames(root, 1000, 1200);
                    role(title, "text.title", mode); role(caption, "text.secondary", mode);
                    assertEquals(NativeCodePresentation.sizePx(command, env.appearance.snapshot()), command.getTextSize(), .01f); assertEquals(Typeface.MONOSPACE, command.getTypeface());
                    assertEquals(NativeTypefaces.weight(NativeTypography.resolve("text.secondary", mode).fontWeight), caption.getTypeface());
                    assertEquals(env.ui.dp(45 * NativeTypography.densitySpacing(DENSITIES[i])), reader.body.getPaddingTop()); assertEquals(env.ui.dp(24), reader.body.getPaddingLeft());
                    assertEquals(env.ui.dp(10 * NativeTypography.densitySpacing(DENSITIES[i])), command.getPaddingTop());
                    assertEquals(env.ui.dp(7 * NativeTypography.cornerScale(CORNERS[i])), ((GradientDrawable) command.getBackground()).getCornerRadius(), .01f);
                    assertTrue(title.getHeight() >= title.getLayout().getHeight()); assertTrue(title.getBottom() < command.getTop());
                    assertSame(buffer, title.getText()); assertEquals(nodes, views(reader.body, View.class)); assertEquals(requests, reads.size()); assertEquals(epoch, (int) ReflectionHelpers.getField(reader, "viewEpoch"));
                }
                env.theme = "dark"; env.publish(); frames(root, 1000, 1200); assertEquals(new WebPalette(true).text, title.getCurrentTextColor());
                assertEquals(nodes, views(reader.body, View.class)); assertNull(env.ui.documentPresentation); assertNull(env.ui.chatPresentation);
            } finally { reader.dismiss(); }
        }
    }
    @Test public void historyClarificationAndComparisonSelectorsStayPlainStableAndDoNotReload() throws Exception {
        try (Environment env = new Environment(1)) {
            JSONObject value = bundle("# Overview\n\nText");
            JSONObject context = json("id", "revision-task", "previous_revision_id", "Close", "requests", new JSONArray().put(json("status", "applied", "context", "Clarification prose", "text", "[Not a command](flows/login.md)", "resolution", "Resolved prose", "received_at", "Saved time", "message_ref", "m1", "files", new JSONArray().put("Close.md").put("Added"))));
            value.put("revisions", new JSONArray().put(json("revision_id", "v1", "created_at", "Today", "source_sha", "123456789abcdef", "summary", "Close", "kind", "revise", "validation", "passed", "revision_context", context))
                    .put(json("revision_id", "v0", "created_at", "Yesterday", "validation", "passed")));
            JSONObject older = bundle("# Overview\n\nText").put("documents", new JSONArray().put(json("path", "index.md", "title", "Overview", "content", "# Overview\n\nText"))
                    .put(json("path", "Removed.md", "title", "Removed", "content", "Original")));
            value.put("graph", json("nodes", new JSONArray().put(json("id", "Added", "label", "Close"))));
            List<String> reads = new ArrayList<>(); NativeWikiReader reader = new NativeWikiReader(env.ui, "p", "a", "Example", "Server", (path, done) -> { reads.add(path); done.done(path.contains("revision=v0") ? older : value, null); }, link -> fail());
            reader.show(); reader.getWindow().setLayout(1000, 1200);
            try {
                View root = (View) reader.shell.getParent(); frames(root, 1000, 1200);
                TextView sourceBaseline = text(reader.body, "Source baseline · 123456789abcdef · Working changes included"), documentProse = text(reader.body, "Text");
                Object documentBuffer = documentProse.getText(); List<View> documentNodes = views(reader.body, View.class); int documentRequests = reads.size();
                for (String locale : new String[] {"zh-CN", "ja", "en"}) {
                    env.locale = locale; env.publish(); frames(root, 1000, 1200);
                    assertEquals(NativeText.translate("Source baseline", locale) + " · 123456789abcdef · " + NativeText.translate("Working changes included", locale), sourceBaseline.getText().toString());
                    assertSame(documentBuffer, documentProse.getText()); assertEquals(documentNodes, views(reader.body, View.class)); assertEquals(documentRequests, reads.size());
                }
                control(reader.toolbar, "History").performClick(); frames(root, 1000, 1200);
                View toggle = reader.body.findViewWithTag("wiki:Revision requests and results"); toggle.performClick(); frames(root, 1000, 1200);
                TextView request = text(reader.body, "[Not a command](flows/login.md)"), clarification = text(reader.body, "Clarification prose"), task = text(reader.body, "Revision task ID · revision-task");
                Spannable buffer = (Spannable) request.getText(); Selection.setSelection(buffer, 1, 8); List<View> nodes = views(reader.body, View.class);
                int requests = reads.size(), epoch = ReflectionHelpers.getField(reader, "viewEpoch");
                for (String mode : NativeTypography.modes()) for (String density : DENSITIES) {
                    env.mode = mode; env.update("layout", json("density", density)); env.update("reading", reading(true)); frames(root, 1000, 1200);
                    role(text(reader.body, "Version history"), "text.heading.md", mode); role(task, "text.meta", mode); role(request, "text.body", mode); role(clarification, "text.body", mode);
                    assertEquals(Typeface.create("serif", Typeface.NORMAL), request.getTypeface()); assertFalse(request.getMovementMethod() instanceof android.text.method.LinkMovementMethod);
                    assertSame(buffer, request.getText()); assertEquals(1, request.getSelectionStart()); assertEquals(8, request.getSelectionEnd());
                    assertTrue(toggle.isSelected()); role(((NativeDisclosureRow) toggle).label, "text.label", mode);
                    assertEquals(NativeTypefaces.weight(NativeTypography.resolve("text.label", mode).fontWeight), ((NativeDisclosureRow) toggle).label.getTypeface());
                    assertEquals(nodes, views(reader.body, View.class)); assertEquals(requests, reads.size()); assertEquals(epoch, (int) ReflectionHelpers.getField(reader, "viewEpoch"));
                    for (NativeSelect field : views(reader.body, NativeSelect.class)) role((TextView) field.getChildAt(0), "text.ui", mode);
                }
                TextView status = text(reader.body, "Request 1 · Applied"), previous = text(reader.body, "Previous revision in this task · Close"),
                        affected = text(reader.body, "Affected documents · Close.md, Added"), historyBaseline = text(reader.body, "v1 · Source baseline 123456789abcdef"), userSummary = text(reader.body, "Close");
                for (String locale : new String[] {"zh-CN", "ja", "en"}) {
                    env.locale = locale; env.publish(); frames(root, 1000, 1200);
                    assertEquals(NativeText.translate("Request {number}", locale, "number", 1) + " · " + NativeText.translate("Applied", locale), status.getText().toString());
                    assertEquals(NativeText.translate("Revision task ID", locale) + " · revision-task", task.getText().toString());
                    assertEquals(NativeText.translate("Previous revision in this task", locale) + " · Close", previous.getText().toString());
                    assertEquals(NativeText.translate("Affected documents", locale) + " · Close.md, Added", affected.getText().toString());
                    assertEquals("v1 · " + NativeText.translate("Source baseline", locale) + " 123456789abcdef", historyBaseline.getText().toString());
                    assertEquals(NativeText.translate("Revision requests and results", locale) + " · 1", toggle.getContentDescription().toString());
                    assertEquals("Close", userSummary.getText().toString()); assertEquals("Clarification prose", clarification.getText().toString());
                    assertSame(buffer, request.getText()); assertEquals(1, request.getSelectionStart()); assertEquals(8, request.getSelectionEnd());
                    assertEquals(nodes, views(reader.body, View.class)); assertTrue(toggle.isSelected()); assertEquals(requests, reads.size()); assertEquals(epoch, (int) ReflectionHelpers.getField(reader, "viewEpoch"));
                }
                text(reader.body, "Compare").performClick(); frames(root, 1000, 1200);
                TextView added = text(reader.body, "Added · flows/login.md"), removed = text(reader.body, "Removed · Removed.md"), graph = text(reader.body, "Added · nodes/Added");
                List<View> comparedNodes = views(reader.body, View.class); int comparisonRequests = reads.size(), comparisonEpoch = ReflectionHelpers.getField(reader, "viewEpoch");
                for (String locale : new String[] {"zh-CN", "ja", "en"}) {
                    env.locale = locale; env.publish(); frames(root, 1000, 1200);
                    assertEquals(NativeText.translate("Added", locale) + " · flows/login.md", added.getText().toString());
                    assertEquals(NativeText.translate("Removed", locale) + " · Removed.md", removed.getText().toString());
                    assertEquals(NativeText.translate("Added", locale) + " · nodes/Added", graph.getText().toString());
                    assertEquals(comparedNodes, views(reader.body, View.class)); assertEquals(comparisonRequests, reads.size()); assertEquals(comparisonEpoch, (int) ReflectionHelpers.getField(reader, "viewEpoch"));
                }
            } finally { reader.dismiss(); }
        }
    }
    @Test public void inspectorOwnsLazyBindingsAndRetainsSelectionExpansionAndSemanticColors() throws Exception {
        try (Environment env = new Environment(1)) {
            // 满宽正文较短；保留足够合成尾部，让最小字号也能把 First 的真实标题行滚到顶部。
            JSONObject value = bundle("# Overview\n\n" + "Introductory words for the original reading position. ".repeat(100) + "\n\n## First\n\n" + "Paragraph words below the selected heading. ".repeat(220) + "\n\n### Second\n\n[Login](flows/login.md)\n\n[ref: src/main.go:2]"); List<String> reads = new ArrayList<>();
            NativeWikiReader reader = new NativeWikiReader(env.ui, "p", "a", "Example", "Server", (path, done) -> { reads.add(path); done.done(value, null); }, link -> fail());
            reader.show(); reader.getWindow().setLayout(1000, 1200);
            try {
                View root = (View) reader.shell.getParent(); frames(root, 1000, 1200);
                TextView documentHeading = text(reader.body, "First");
                Spannable headingBuffer = (Spannable) documentHeading.getText(); Selection.setSelection(headingBuffer, 1, 3); frames(root, 1000, 1200);
                ((NativeDocumentScroll) reader.scroll).userMoved.run();
                // Anchor the actual heading line, not the previous paragraph's collapsing margin.
                int requestedScroll = top(documentHeading, reader.scroll);
                assertTrue("目标标题位置必须可达，不能被底部夹住", requestedScroll <= reader.body.getHeight() - reader.scroll.getHeight());
                reader.scroll.scrollTo(0, requestedScroll); frames(root, 1000, 1200);
                assertEquals(requestedScroll, reader.scroll.getScrollY());
                control(reader.header, "Contents").performClick(); reader.inspector.show(false); frames(root, 1000, 1200);
                NativeWikiInspector inspector = views(reader.inspector, NativeWikiInspector.class).get(0);
                View related = inspector.findViewWithTag("wiki:Related content"), evidence = inspector.findViewWithTag("wiki:Source evidence");
                assertFalse(related.isSelected()); assertFalse(evidence.isSelected()); assertTrue(views(inspector, ScrollView.class).isEmpty());
                related.performClick(); evidence.performClick(); frames(root, 1000, 1200);
                TextView first = text(inspector, "First"), reason = text(inspector, "Document link"), source = text(inspector, "main.go:2"); List<View> nodes = views(inspector, View.class); int requests = reads.size();
                NativeDocumentAnchor anchor = NativeDocumentAnchor.capture(reader.scroll); assertNotNull(anchor);
                java.lang.ref.WeakReference<View> leaf = ReflectionHelpers.getField(anchor, "leaf");
                assertSame("开始必须锚住真实标题节点", documentHeading, leaf.get());
                assertTrue("开始 TOC 应选中真实标题", first.isSelected());
                for (String mode : NativeTypography.modes()) for (String density : DENSITIES) {
                    env.mode = mode; env.update("layout", json("density", density)); env.update("reading", reading(true)); frames(root, 1000, 1200);
                    role(first, "text.ui", mode); role(reason, "text.secondary", mode); role(source, "text.meta", mode);
                    assertEquals(NativeTypefaces.weight(400), first.getTypeface());
                    int line = documentHeading.getLayout().getLineForOffset(anchor.character);
                    assertEquals("必须保留原标题逻辑行的像素偏移", anchor.offset, top(documentHeading, reader.scroll) + documentHeading.getPaddingTop()
                            + documentHeading.getLayout().getLineTop(line) - documentHeading.getScrollY() - reader.scroll.getScrollY(), 2);
                    assertTrue("更新后的标题目标也必须可达", top(documentHeading, reader.scroll) <= reader.body.getHeight() - reader.scroll.getHeight());
                    NativeDocumentAnchor after = NativeDocumentAnchor.capture(reader.scroll); assertNotNull(after);
                    java.lang.ref.WeakReference<View> afterLeaf = ReflectionHelpers.getField(after, "leaf");
                    assertSame(documentHeading, afterLeaf.get()); assertEquals(anchor.character, after.character);
                    assertSame(headingBuffer, documentHeading.getText()); assertEquals(1, documentHeading.getSelectionStart()); assertEquals(3, documentHeading.getSelectionEnd());
                    assertTrue(mode + "/" + density + " selected First at scroll " + reader.scroll.getScrollY() + ", heading " + top(documentHeading, reader.scroll), first.isSelected());
                    assertTrue("TOC minimum touch height", first.getHeight() >= 27);
                    assertEquals(env.ui.dp(27 * NativeTypography.densitySpacing(density)), inspector.getPaddingTop());
                    assertEquals(env.ui.dp(27 * NativeTypography.densitySpacing(density)), ((ViewGroup.MarginLayoutParams) ((View) related.getParent()).getLayoutParams()).bottomMargin);
                    assertTrue(related.isSelected()); assertTrue(evidence.isSelected()); assertEquals(nodes, views(inspector, View.class)); assertEquals(requests, reads.size());
                }
                env.theme = "dark"; env.update("accessibility", json("contrast", "more", "motion", "reduce")); frames(root, 1000, 1200);
                WebPalette palette = env.appearance.snapshot().palette;
                assertEquals(palette.primary, first.getCurrentTextColor()); assertEquals(palette.muted, source.getCurrentTextColor()); assertEquals(nodes, views(inspector, View.class));
                TextView baseline = text(inspector, "Source baseline · 12345678 · Working changes included");
                for (String locale : new String[] {"zh-CN", "ja", "en"}) {
                    env.locale = locale; env.publish(); frames(root, 1000, 1200);
                    assertEquals(NativeText.translate("Source baseline", locale) + " · 12345678 · " + NativeText.translate("Working changes included", locale), baseline.getText().toString());
                    assertEquals(NativeText.translate("Source evidence", locale) + " · 1", evidence.getContentDescription().toString());
                    assertEquals("First", first.getText().toString()); assertEquals("main.go:2", source.getText().toString());
                    assertTrue(first.isSelected()); assertTrue(related.isSelected()); assertTrue(evidence.isSelected()); assertEquals(nodes, views(inspector, View.class)); assertEquals(requests, reads.size());
                }
            } finally { reader.dismiss(); }
        }
    }
    private static JSONObject agents() throws Exception { return json("can_ask", true, "agents", new JSONArray().put(json("backend", "codex", "enabled", true, "installed", true))); }
    private static JSONObject permissions() throws Exception { return json("current", "ask", "default", "ask", "modes", new JSONArray().put(json("id", "ask", "available", true))); }
    private static JSONObject conversation(String answer) throws Exception {
        return json("id", "conversation", "project_id", "p", "account_id", "a", "backend", "codex", "status", "completed", "updated_at", 1,
                "history", json("before", "older", "has_more", true), "transcript", json("parts", new JSONArray().put(json("role", "user", "kind", "text", "text", "Question"))
                        .put(json("role", "assistant", "kind", "text", "text_origin", "model", "text", answer))), "turns", new JSONArray().put(json("id", "turn", "status", "completed", "part_start", 0, "part_end", 2)));
    }
    private static final class Transport implements NativeIUIHost.Transport {
        Callback callback; final List<JSONObject> sent = new ArrayList<>();
        public void start(Callback callback) { this.callback = callback; } public void send(JSONObject request) { sent.add(request); }
        public void terminate() {} public void close() {} JSONObject latest() { return sent.get(sent.size() - 1); }
    }
    private static final class Clock implements NativeIUIHost.Clock {
        public long now() { return 0; } public NativeIUIHost.Cancellation after(long millis, Runnable task) { return () -> {}; } public void close() {}
    }
    @Test public void questionsKeepComposerEditableAnswerScopeAndRealGuestDuringAllPresentationCombinations() throws Exception {
        try (Environment env = new Environment(1.3f)) {
            String answer = "## Answer\n\nReadable paragraph.\n\n1. Ordered item.\n\n> Quoted prose.\n\n```js\nconst x = 1;\n```\n\n```intelligent-ui\nexport default () => <Input label=\"Name\" />;\n```\n";
            JSONObject snapshot = conversation(answer); List<String> reads = new ArrayList<>(), writes = new ArrayList<>();
            NativeWikiQuestions window = new NativeWikiQuestions(env.ui, "/api/project-plugins/p/wiki?account=a", (path, done) -> {
                reads.add(path); try { done.done(path.contains("/agents?") ? agents() : path.contains("/permissions?") ? permissions() : snapshot, null); } catch (Exception failure) { throw new AssertionError(failure); }
            }, (path, body, done) -> { writes.add(path); done.done(snapshot, null); }, link -> fail());
            window.bind("index.md", "Overview", "v1"); window.editor.setText("Question"); window.send.performClick();
            Transport transport = new Transport(); NativeIUIContext.Owner owner = ReflectionHelpers.getField(window, "intelligentUI");
            NativeIUIHost host = new NativeIUIHost(env.activity.get(), new NativeIUIHost.Broker(() -> transport, new Clock())); ReflectionHelpers.setField(owner, "host", host);
            env.root.addView(window, new FrameLayout.LayoutParams(-1, -1)); window.update(new NativeFloatingWindow.Bounds(12, 12, 950, 1150));
            try {
                frames(env.root, 1000, 1200);
                transport.callback.message(json("type", "ready")); JSONObject mount = transport.latest();
                JSONObject tree = json("type", "Input", "props", json("label", "Name", "value", "Saved"), "children", new JSONArray());
                transport.callback.message(json("type", "render", "requestId", mount.getLong("requestId"), "scopeId", mount.getString("scopeId"), "blockId", mount.getString("blockId"), "instanceId", mount.getString("instanceId"),
                        "revision", mount.getInt("revision"), "stateVersion", 1, "tree", tree, "scopeValues", new JSONObject(), "scopeDefaults", new JSONObject()));
                transport.callback.message(json("type", "done", "requestId", mount.getLong("requestId"), "ok", true)); frames(env.root, 1000, 1200);
                NativeIUIInput input = views(window.log, NativeIUIInput.class).get(0); input.setText("IUI draft"); input.setSelection(1, 5); Editable iui = input.getText();
                TextView paragraph = text(window.log, "Readable paragraph."); Spannable buffer = (Spannable) paragraph.getText(); Selection.setSelection(buffer, 1, 5);
                window.editor.setText("Composer draft\nSecond line"); window.editor.setSelection(2, 8); assertTrue(window.editor.requestFocus()); Editable editable = window.editor.getText(); Object composing = new Object(); editable.setSpan(composing, 3, 7, Spanned.SPAN_COMPOSING);
                frames(env.root, 1000, 1200); int requests = reads.size(), mutations = writes.size(), messages = transport.sent.size(), epoch = ReflectionHelpers.getField(window, "epoch");
                List<View> nodes = views(window.log, View.class); NativeDocumentPresentation doc = ReflectionHelpers.getField(window, "questionPresentation");
                assertSame(env.appearance, doc.appearance); assertNotSame(doc.runtime, window.presentation.runtime); assertNotSame(env.typography, doc.runtime); assertNull(window.ui.chatPresentation);
                NativeCodeBlock code = views(window.log, NativeCodeBlock.class).get(0); CharSequence codeBuffer = code.code.getText();
                for (String mode : NativeTypography.modes()) for (String density : DENSITIES) for (boolean reading : new boolean[] {false, true}) {
                    env.mode = mode; env.update("layout", json("density", density)); env.update("reading", reading(reading)); frames(env.root, 1000, 1200);
                    // 输入区模型、权限摘要沿用聊天输入区的紧凑元信息角色，不采用展开菜单的字号。
                    role(window.editor, "text.input", mode); role(window.composer.model.label, "text.meta", mode); role(window.composer.permission.label, "text.meta", mode); role(paragraph, "text.body", mode); role(text(window.log, "Answer"), "text.heading.md", mode);
                    role(text(window.toolbar, "Ask Wiki"), "text.heading.sm", mode); role(text(window.scope, "Current document · Overview"), "text.ui", mode); role(text(window.log, "You"), "text.meta", mode); role(text(window.log, "Load older messages"), "text.ui", mode);
                    assertEquals("Formal body reading family", Typeface.create(reading ? "serif" : "sans-serif", Typeface.NORMAL), paragraph.getTypeface()); assertEquals("IUI input excludes reading family", NativeTypefaces.weight(400), input.getTypeface()); assertEquals(Typeface.MONOSPACE, code.code.getTypeface());
                    assertSame(codeBuffer, code.code.getText()); assertSame(iui, input.getText()); assertEquals("IUI draft", iui.toString()); assertEquals(1, input.getSelectionStart()); assertEquals(5, input.getSelectionEnd());
                    assertSame(editable, window.editor.getText()); assertEquals(2, window.editor.getSelectionStart()); assertEquals(8, window.editor.getSelectionEnd()); assertEquals(3, editable.getSpanStart(composing)); assertEquals(7, editable.getSpanEnd(composing)); assertTrue(window.editor.hasFocus());
                    assertSame(buffer, paragraph.getText()); assertEquals(1, paragraph.getSelectionStart()); assertEquals(5, paragraph.getSelectionEnd()); assertEquals(nodes, views(window.log, View.class));
                    assertEquals(env.ui.dp(6 * NativeTypography.densitySpacing(density)), window.toolbar.getPaddingTop()); assertEquals(env.ui.dp(14), window.composer.getPaddingLeft());
                    assertTrue(window.toolbar.getHeight() >= 44); assertTrue(window.composer.getBottom() <= window.sheet.getHeight()); assertEquals(requests, reads.size()); assertEquals(mutations, writes.size()); assertEquals(messages, transport.sent.size()); assertEquals(epoch, (int) ReflectionHelpers.getField(window, "epoch"));
                    assertEquals(mount.getString("scopeId"), transport.latest().getString("scopeId"));
                }
                env.theme = "dark"; env.update("accessibility", json("contrast", "more", "motion", "reduce")); frames(env.root, 1000, 1200);
                assertEquals(env.appearance.snapshot().palette.text, paragraph.getCurrentTextColor()); assertEquals(env.appearance.snapshot().palette.muted, text(window.log, "You").getCurrentTextColor());
                assertEquals(nodes, views(window.log, View.class)); assertEquals(requests, reads.size()); assertEquals(mutations, writes.size()); assertEquals(messages, transport.sent.size());
                TextView scopeLabel = text(window.scope, "Current document · Overview");
                for (String locale : new String[] {"zh-CN", "ja", "en"}) {
                    env.locale = locale; env.publish(); frames(env.root, 1000, 1200);
                    assertEquals(NativeText.translate("Current document", locale) + " · Overview", scopeLabel.getText().toString());
                    assertSame(editable, window.editor.getText()); assertEquals(2, window.editor.getSelectionStart()); assertEquals(8, window.editor.getSelectionEnd());
                    assertEquals(3, editable.getSpanStart(composing)); assertEquals(7, editable.getSpanEnd(composing)); assertSame(iui, input.getText()); assertEquals("IUI draft", iui.toString());
                    assertSame(buffer, paragraph.getText()); assertEquals(1, paragraph.getSelectionStart()); assertEquals(5, paragraph.getSelectionEnd());
                    assertEquals(nodes, views(window.log, View.class)); assertEquals(requests, reads.size()); assertEquals(mutations, writes.size()); assertEquals(messages, transport.sent.size());
                }
            } finally { window.close(); env.root.removeView(window); host.close(); }
        }
    }
    @Test public void libraryViewAndInteractiveKeepTheirIndependentLegacyContract() throws Exception {
        try (Environment env = new Environment(1)) {
            LinearLayout legacy = env.ui.column(); env.root.addView(legacy);
            LinearLayout view = NativeMarkdown.view(env.ui, "## View heading\n\nView paragraph.", false, link -> fail());
            LinearLayout interactive = NativeMarkdown.interactive(env.ui, "## Question heading\n\nQuestion paragraph.", null, true, link -> fail());
            legacy.addView(view); legacy.addView(interactive); frames(env.root, 1000, 1200);
            TextView paragraph = text(view, "View paragraph."), question = text(interactive, "Question paragraph."); Object buffer = paragraph.getText();
            for (String mode : NativeTypography.modes()) {
                env.mode = mode; env.update("reading", reading(true)); env.update("layout", json("density", "comfortable")); frames(env.root, 1000, 1200);
                assertEquals(14, paragraph.getTextSize(), .01f); assertEquals(13, question.getTextSize(), .01f); assertEquals(17, text(interactive, "Question heading").getTextSize(), .01f);
                assertEquals(NativeTypefaces.weight(400), paragraph.getTypeface()); assertSame(buffer, paragraph.getText());
            }
        }
    }
    @Test public void questionHistoryReflowPreservesLogicalCharacterAndOriginalAnswerRoot() throws Exception {
        try (Environment env = new Environment(1)) {
            String prose = "Readable answer with stable logical characters. ".repeat(180); JSONObject snapshot = conversation("## Answer\n\n" + prose + "\n\n## End\n\nTail."); List<String> reads = new ArrayList<>();
            NativeWikiQuestions window = new NativeWikiQuestions(env.ui, "/api/project-plugins/p/wiki?account=a", (path, done) -> {
                reads.add(path); try { done.done(path.contains("/agents?") ? agents() : path.contains("/permissions?") ? permissions() : snapshot, null); } catch (Exception failure) { throw new AssertionError(failure); }
            }, (path, body, done) -> done.done(snapshot, null), link -> fail());
            env.root.addView(window); window.bind("index.md", "Overview", "v1");
            try {
                window.editor.setText("Question"); window.send.performClick(); frames(env.root, 1000, 1200);
                ScrollView history = ReflectionHelpers.getField(window, "history"); TextView paragraph = text(window.log, prose.trim()); Object buffer = paragraph.getText(); List<View> nodes = views(window.log, View.class);
                ((NativeDocumentScroll) history).userMoved.run(); history.scrollTo(0, top(paragraph, history) + paragraph.getLayout().getLineTop(8) - 9); frames(env.root, 1000, 1200);
                NativeDocumentAnchor anchor = NativeDocumentAnchor.capture(history); assertNotNull(anchor); int requests = reads.size();
                env.mode = "large"; env.update("reading", reading(true)); env.update("layout", json("density", "comfortable")); frames(env.root, 1000, 1200);
                int line = paragraph.getLayout().getLineForOffset(anchor.character);
                assertEquals(anchor.offset, top(paragraph, history) + paragraph.getPaddingTop() + paragraph.getLayout().getLineTop(line) - paragraph.getScrollY() - history.getScrollY(), 2);
                assertSame(buffer, paragraph.getText()); assertEquals(nodes, views(window.log, View.class)); assertEquals(requests, reads.size());
            } finally { window.close(); env.root.removeView(window); }
        }
    }
}
