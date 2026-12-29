package com.cloudgeek.spool.android;

import static org.junit.Assert.*;
import android.app.Activity;
import android.graphics.Bitmap;
import android.graphics.Canvas;
import android.graphics.Paint;
import android.os.Looper;
import android.text.Selection;
import android.text.Spannable;
import android.text.style.TabStopSpan;
import android.view.View;
import android.view.ViewGroup;
import android.widget.FrameLayout;
import android.widget.HorizontalScrollView;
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
public class NativeDocumentPresentationTest {
    private static final class Environment implements AutoCloseable {
        final ActivityController<Activity> activity = Robolectric.buildActivity(Activity.class).setup();
        final FrameLayout root = new FrameLayout(activity.get());
        final NativeUi ui = new NativeUi(activity.get(), false, "en");
        final NativeTypographyRuntime typography = new NativeTypographyRuntime();
        final NativeAppearanceRuntime appearance = new NativeAppearanceRuntime(typography);
        final NativeAppearancePreferences preferences;
        final NativeChatPresentation chat;
        String mode = "normal", theme = "light";
        Environment() {
            Map<String, String> values = new HashMap<>();
            preferences = new NativeAppearancePreferences(new NativeAppearancePreferences.Storage() {
                public String read(String group) { return values.get(group); }
                public boolean save(String group, String value) { values.put(group, value); return true; }
            });
            activity.get().setContentView(root); frames(root, 600, 800); publish();
            chat = new NativeChatPresentation(root, ui, typography, appearance);
        }
        void publish() {
            appearance.refresh(theme, new NativeTypographyPreferences.Snapshot(mode, 1), preferences.snapshot(),
                    NativeAppearanceSystem.Signals.defaults(), root.getResources().getConfiguration(),
                    root.getResources().getDisplayMetrics(), root.getWidth(), "en");
        }
        void update(String group, JSONObject value) { assertEquals(NativeAppearancePreferences.Update.SAVED, preferences.update(group, value)); publish(); }
        public void close() { chat.close(); activity.close(); }
    }
    private static void frames(View root, int width, int height) {
        for (int i = 0; i < 6; i++) {
            root.measure(View.MeasureSpec.makeMeasureSpec(width, View.MeasureSpec.EXACTLY), View.MeasureSpec.makeMeasureSpec(height, View.MeasureSpec.EXACTLY));
            root.layout(0, 0, width, height); root.getViewTreeObserver().dispatchOnPreDraw();
            Shadows.shadowOf(Looper.getMainLooper()).idle();
        }
    }
    private static <T extends View> T child(View root, Class<T> type) {
        if (type.isInstance(root)) return type.cast(root);
        if (root instanceof ViewGroup) for (int i = 0; i < ((ViewGroup) root).getChildCount(); i++) {
            T found = child(((ViewGroup) root).getChildAt(i), type); if (found != null) return found;
        }
        return null;
    }
    private static TextView text(View root, String prefix) {
        if (root instanceof TextView && ((TextView) root).getText().toString().startsWith(prefix)) return (TextView) root;
        if (root instanceof ViewGroup) for (int i = 0; i < ((ViewGroup) root).getChildCount(); i++) {
            TextView found = text(((ViewGroup) root).getChildAt(i), prefix); if (found != null) return found;
        }
        return null;
    }
    private static int top(View view, View root) {
        int y = 0;
        while (view != root) { y += view.getTop(); view = (View) view.getParent(); }
        return y;
    }
    private static JSONObject reading() throws Exception { return new JSONObject("{reading_font:serif,reading_spacing:relaxed,reading_width:narrow}"); }
    private static JSONObject code(String size, String theme) throws Exception { return new JSONObject().put("code_size", size).put("code_theme", theme); }

    @Test @Config(qualifiers = "w1000dp-h800dp-mdpi")
    public void chatWikiAndUserFillTheirContainersRegardlessOfLegacyReadingWidth() throws Exception {
        try (Environment env = new Environment()) {
            LinearLayout column = env.ui.column(); env.root.addView(column, new FrameLayout.LayoutParams(-1, -2));
            LinearLayout assistant = NativeMarkdown.chatAssistantMessage(env.ui, "Assistant paragraph. ".repeat(20), link -> fail());
            LinearLayout user = NativeMarkdown.chatUserMessage(env.ui, "User paragraph. ".repeat(20), link -> fail());
            NativeActivityModel.Activity activity = new NativeActivityModel.Activity();
            activity.kind = "read"; activity.label = "Read example.ts";
            NativeActivityList tools = new NativeActivityList(env.ui, List.of(activity), "Completed tools", false, new NativeActivityList.State(), link -> fail());
            column.addView(tools); column.addView(assistant); column.addView(user); frames(env.root, 1000, 800);
            TextView paragraph = text(assistant, "Assistant paragraph."), userParagraph = text(user, "User paragraph.");
            Spannable buffer = (Spannable) paragraph.getText(); Selection.setSelection(buffer, 1, 8);
            JSONObject bundle = new JSONObject().put("project_id", "p").put("account_id", "a").put("project_name", "Example")
                    .put("revision", new JSONObject().put("revision_id", "v1"))
                    .put("documents", new JSONArray().put(new JSONObject().put("path", "index.md").put("title", "Wiki").put("content", "Wiki paragraph. ".repeat(20))));
            NativeWikiReader reader = new NativeWikiReader(env.ui, "p", "a", "Example", "Server", (path, done) -> done.done(bundle, null), link -> fail());
            reader.show(); reader.getWindow().setLayout(1000, 800);
            try {
                View wikiRoot = (View) reader.shell.getParent(); frames(wikiRoot, 1000, 800);
                TextView wiki = text(reader.body, "Wiki paragraph."); assertNotNull(wiki);
                Spannable wikiBuffer = (Spannable) wiki.getText(), userBuffer = (Spannable) userParagraph.getText();
                Selection.setSelection(wikiBuffer, 1, 8); Selection.setSelection(userBuffer, 1, 8);
                NativeDocumentPresentation document = ReflectionHelpers.getField(reader, "presentation");
                for (String mode : NativeTypography.modes()) {
                    env.mode = mode; env.publish();
                    frames(env.root, 1000, 800); frames(wikiRoot, 1000, 800);
                    long typographyRevision = env.typography.revision(), layoutRevision = env.typography.layoutRevision();
                    long documentTypography = document.runtime.revision(), documentLayout = document.runtime.layoutRevision();
                    int assistantLines = paragraph.getLineCount(), wikiLines = wiki.getLineCount(), userLines = userParagraph.getLineCount();
                    for (String width : List.of("narrow", "normal", "wide")) {
                        env.preferences.update("reading", new JSONObject().put("reading_width", width)); env.publish();
                        frames(env.root, 1000, 800); frames(wikiRoot, 1000, 800);
                        assertEquals("助手正文与工具外层使用同一列宽", tools.getWidth(), paragraph.getWidth());
                        assertEquals(assistant.getWidth(), paragraph.getWidth());
                        assertEquals("Wiki 正文填满可用容器", ((View) wiki.getParent()).getWidth(), wiki.getWidth());
                        assertEquals("用户正文填满可用容器", ((View) userParagraph.getParent()).getWidth(), userParagraph.getWidth());
                        assertEquals(assistantLines, paragraph.getLineCount()); assertEquals(wikiLines, wiki.getLineCount()); assertEquals(userLines, userParagraph.getLineCount());
                        assertEquals(typographyRevision, env.typography.revision()); assertEquals(layoutRevision, env.typography.layoutRevision());
                        assertEquals(documentTypography, document.runtime.revision()); assertEquals(documentLayout, document.runtime.layoutRevision());
                        assertEquals(width, env.preferences.snapshot().value("reading", "reading_width"));
                        assertSame(buffer, paragraph.getText()); assertSame(wikiBuffer, wiki.getText()); assertSame(userBuffer, userParagraph.getText());
                        assertEquals(1, paragraph.getSelectionStart()); assertEquals(8, paragraph.getSelectionEnd());
                        assertEquals(1, wiki.getSelectionStart()); assertEquals(8, wiki.getSelectionEnd());
                        assertEquals(1, userParagraph.getSelectionStart()); assertEquals(8, userParagraph.getSelectionEnd());
                    }
                }
            } finally { reader.dismiss(); }
        }
    }
    @Test @Config(qualifiers = "w1000dp-h800dp-mdpi")
    public void userBubbleKeepsOriginalCapPaddingAndFoldAcrossLegacyWidthValues() throws Exception {
        try (Environment env = new Environment()) {
            env.update("reading", new JSONObject().put("reading_width", "narrow"));
            NativeMessage message = new NativeMessage(env.ui, "User paragraph with readable words. ".repeat(160), true, "User", 0, false, link -> fail());
            env.root.addView(message, new FrameLayout.LayoutParams(-1, -2)); frames(env.root, 1000, 800);
            TextView paragraph = text(message.content, "User paragraph"); assertNotNull(paragraph);
            Spannable buffer = (Spannable) paragraph.getText(); Selection.setSelection(buffer, 1, 8); frames(env.root, 1000, 800);
            assertEquals(env.ui.dp(680), message.bubble.getWidth());
            assertEquals(env.ui.dp(17), message.bubble.getPaddingLeft()); assertEquals(env.ui.dp(17), message.bubble.getPaddingRight());
            assertEquals(env.ui.dp(13), message.bubble.getPaddingTop()); assertEquals(env.ui.dp(13), message.bubble.getPaddingBottom());
            assertEquals(Math.round(env.chat.readingLineBox() * 8), message.content.getHeight());
            android.widget.Button toggle = message.toggle;
            for (boolean expanded : new boolean[] {false, true}) {
                if (expanded) { toggle.performClick(); frames(env.root, 1000, 800); }
                int bubbleWidth = message.bubble.getWidth(), bubbleHeight = message.bubble.getHeight(), clipHeight = message.content.getHeight();
                if (expanded) assertTrue(clipHeight > Math.round(env.chat.readingLineBox() * 8));
                for (String width : List.of("normal", "wide", "narrow")) {
                    env.preferences.update("reading", new JSONObject().put("reading_width", width)); env.publish(); frames(env.root, 1000, 800);
                    assertEquals(bubbleWidth, message.bubble.getWidth()); assertEquals(bubbleHeight, message.bubble.getHeight());
                    assertEquals(clipHeight, message.content.getHeight()); assertEquals(expanded, message.content.expanded);
                    assertEquals(env.ui.dp(17), message.bubble.getPaddingLeft()); assertEquals(env.ui.dp(13), message.bubble.getPaddingTop());
                    assertEquals(((View) paragraph.getParent()).getWidth(), paragraph.getWidth());
                    assertSame(toggle, message.toggle); assertSame(message.bubble, toggle.getParent()); assertEquals(View.VISIBLE, toggle.getVisibility());
                    assertSame(buffer, paragraph.getText()); assertEquals(1, paragraph.getSelectionStart()); assertEquals(8, paragraph.getSelectionEnd());
                }
            }
            toggle.performClick(); frames(env.root, 1000, 800);
            assertFalse(message.content.expanded); assertEquals(Math.round(env.chat.readingLineBox() * 8), message.content.getHeight());
        }
    }

    @Test public void fallbackGeometryUsesCurrentRolePixelsWithoutReplacingBlocksOrSelections() throws Exception {
        for (float scale : new float[] {1f, 1.3f}) try (Environment env = new Environment()) {
            android.content.res.Resources resources = env.root.getResources();
            android.content.res.Configuration original = new android.content.res.Configuration(resources.getConfiguration());
            android.content.res.Configuration scaled = new android.content.res.Configuration(original); scaled.fontScale = scale;
            resources.updateConfiguration(scaled, resources.getDisplayMetrics());
            try {
                LinearLayout markdown = NativeMarkdown.chatAssistantMessage(env.ui, "# Heading\n\nParagraph.\n\n> Quote.\n\n1. Ordered first.\n2. Ordered second.\n\n- Bullet.\n", ignored -> fail("排版不能打开链接"));
                env.root.addView(markdown, new FrameLayout.LayoutParams(-1, -2)); frames(env.root, 600, 800);
                TextView paragraph = text(markdown, "Paragraph."), heading = text(markdown, "Heading");
                Spannable buffer = (Spannable) paragraph.getText(); Selection.setSelection(buffer, 1, 5);
                View quote = markdown.findViewWithTag("markdown:blockquote"), ordered = markdown.findViewWithTag("markdown:ol");
                View first = ((ViewGroup) ordered).getChildAt(0), second = ((ViewGroup) ordered).getChildAt(1);
                env.update("reading", reading());
                for (String mode : NativeTypography.modes()) {
                    env.mode = mode; env.publish(); frames(env.root, 600, 800);
                    assertSame(paragraph, text(markdown, "Paragraph.")); assertSame(buffer, paragraph.getText());
                    assertSame(quote, markdown.findViewWithTag("markdown:blockquote")); assertSame(ordered, markdown.findViewWithTag("markdown:ol"));
                    assertSame(first, ((ViewGroup) ordered).getChildAt(0)); assertSame(second, ((ViewGroup) ordered).getChildAt(1));
                    assertEquals(1, paragraph.getSelectionStart()); assertEquals(5, paragraph.getSelectionEnd());
                    float body = android.util.TypedValue.applyDimension(android.util.TypedValue.COMPLEX_UNIT_SP,
                            NativeTypography.resolve("text.body", mode).fontSizeSp, resources.getDisplayMetrics());
                    assertEquals(body, paragraph.getTextSize(), .01);
                    assertEquals(body * 1.7f, first.getLeft(), 1);
                    assertEquals(body * NativeTypography.spacing("listItem"), second.getTop() - first.getBottom(), 1);
                    int quoteLeft = 0; View quoteText = text(quote, "Quote.");
                    while (quoteText != quote) { quoteLeft += quoteText.getLeft(); quoteText = (View) quoteText.getParent(); }
                    assertEquals(env.ui.dp(3) + body, quoteLeft, 1);
                    float expected = heading.getTextSize() * NativeTypography.spacing("headingAfter");
                    assertEquals(expected, top(paragraph, markdown) - top(heading, markdown) - NativeMarkdownFlow.contentHeight(heading), 1);
                    assertSame(env.chat, env.ui.chatPresentation);
                }
                NativeMarkdown.bind(markdown, "# Heading\n\nParagraph.\n\n> Quote.\n\n1. Ordered first.\n2. Ordered second.\n\n- Bullet.\n\nTail.");
                env.mode = "small"; env.publish(); frames(env.root, 600, 800);
                assertSame(paragraph, text(markdown, "Paragraph.")); assertSame(buffer, paragraph.getText());
                assertEquals(1, paragraph.getSelectionStart()); assertEquals(5, paragraph.getSelectionEnd());
            } finally { resources.updateConfiguration(original, resources.getDisplayMetrics()); }
        }
    }

    @Test public void wikiReadingKeepsParagraphBufferSelectionLogicalLineAndMainRuntimeWithoutRequests() throws Exception {
        try (Environment env = new Environment()) {
            String source = "# Wiki\n\n" + "First paragraph with 中文 and long mixed language words. ".repeat(50)
                    + "\n\n## Next\n\n" + "Second paragraph content. ".repeat(70) + "\n\n### Third\n\nEnd.\n\n#### Four\n\n##### Five\n\n###### Six";
            JSONObject bundle = new JSONObject().put("project_id", "p").put("account_id", "a").put("project_name", "Example")
                    .put("revision", new JSONObject().put("revision_id", "v1"))
                    .put("documents", new JSONArray().put(new JSONObject().put("path", "index.md").put("title", "Wiki").put("content", source)));
            List<String> requests = new ArrayList<>();
            NativeWikiReader reader = new NativeWikiReader(env.ui, "p", "a", "Example", "Server", (path, done) -> { requests.add(path); done.done(bundle, null); }, link -> {});
            reader.show(); reader.getWindow().setLayout(400, 800);
            try {
                View root = (View) reader.shell.getParent(); frames(root, 400, 800);
                LinearLayout markdown = ReflectionHelpers.getField(reader, "documentMarkdown");
                TextView paragraph = text(markdown, "First paragraph"); assertNotNull(paragraph);
                Spannable buffer = (Spannable) paragraph.getText();
                int line = 8, selectedStart = paragraph.getLayout().getLineStart(line) + 1, selectedEnd = selectedStart + 6;
                Selection.setSelection(buffer, selectedStart, selectedEnd);
                frames(root, 400, 800); // 用户滚动前先等待 TextView 完成新选区的原生揭示。
                ((NativeDocumentScroll) reader.scroll).userMoved.run();
                reader.scroll.scrollTo(0, top(paragraph, reader.scroll) + paragraph.getPaddingTop() + paragraph.getLayout().getLineTop(line) - 9);
                frames(root, 400, 800);
                NativeDocumentAnchor captured = NativeDocumentAnchor.capture(reader.scroll);
                assertNotNull(captured);
                int character = captured.character;
                assertTrue(reader.scroll.getScrollY() > 0);
                // 原生可选文本可能先揭示其选区；保护实际可见的逻辑行，而非预设旧像素。
                List<String> before = new ArrayList<>(requests);
                env.mode = "large"; env.publish(); env.update("reading", reading());
                long mainLayout = env.typography.layoutRevision(); frames(root, 400, 800);
                assertSame(markdown, ReflectionHelpers.getField(reader, "documentMarkdown")); assertSame(buffer, paragraph.getText());
                assertEquals(selectedStart, paragraph.getSelectionStart()); assertEquals(selectedEnd, paragraph.getSelectionEnd());
                assertEquals(NativeTypography.resolve("text.body", "large").fontSizeSp, paragraph.getTextSize(), .01);
                int newLine = paragraph.getLayout().getLineForOffset(character);
                assertEquals(captured.offset, top(paragraph, reader.scroll) + paragraph.getPaddingTop() + paragraph.getLayout().getLineTop(newLine) - paragraph.getScrollY() - reader.scroll.getScrollY(), 2);
                assertEquals(before, requests); assertSame(env.chat, env.ui.chatPresentation); assertEquals(mainLayout, env.typography.layoutRevision());
                reader.scroll.scrollTo(0, 0); frames(root, 400, 800);
                TextView heading = text(markdown, "Wiki");
                assertEquals(NativeTypography.resolve(NativeTypography.headingRole(1), "large").fontSizeSp, heading.getTextSize(), .01);
                // 延迟标题真正进入视口后也必须消费相同角色；主动跳转取消上一轮恢复。
                ReflectionHelpers.callInstanceMethod(reader, "jump", ReflectionHelpers.ClassParameter.from(View.class, text(markdown, "Six")));
                frames(root, 400, 800);
                assertEquals(NativeTypography.resolve(NativeTypography.headingRole(6), "large").fontSizeSp, text(markdown, "Six").getTextSize(), .01);
                assertEquals(selectedStart, paragraph.getSelectionStart()); assertEquals(selectedEnd, paragraph.getSelectionEnd());
                assertEquals(before, requests);
                reader.getWindow().setLayout(1000, 800);
                reader.scroll.scrollTo(0, 0); frames(root, 1000, 800);
                assertEquals(android.graphics.Typeface.create("serif", android.graphics.Typeface.NORMAL), paragraph.getTypeface());
                assertEquals("旧 narrow 值不再限制 Wiki 正文宽度", ((View) paragraph.getParent()).getWidth(), paragraph.getWidth());
                assertTrue(paragraph.getLayout().getLineTop(1) - paragraph.getLayout().getLineTop(0)
                        >= paragraph.getTextSize() * NativeTypography.readingSpacing("relaxed") - 2);
                assertEquals(mainLayout, env.typography.layoutRevision());
            } finally { reader.dismiss(); }
            assertEquals(1, ((List<?>) ReflectionHelpers.getField(env.appearance, "listeners")).size());
        }
    }

    @Test public void migratedWikiAndDesktopWindowsKeepTheirContentAndUseResolvedSystemBarInk() throws Exception {
        try (Environment env = new Environment()) {
            JSONObject bundle = new JSONObject().put("project_id", "p").put("account_id", "a").put("project_name", "Example")
                    .put("revision", new JSONObject().put("revision_id", "v1"))
                    .put("documents", new JSONArray().put(new JSONObject().put("path", "index.md").put("title", "Wiki").put("content", "# Wiki\n\nRetained paragraph.")));
            List<String> requests = new ArrayList<>(); List<Runnable> io = new ArrayList<>();
            NativeDesktopConnection.Transport transport = new NativeDesktopConnection.Transport() {
                public JSONObject request(String path, boolean post) { throw new AssertionError("Window palettes must not request remote content"); }
                public NativeDesktopConnection.Wire open(String token, NativeDesktopConnection.Listener listener) { throw new AssertionError("No remote connection in a shell test"); }
            };
            for (boolean remote : new boolean[] {false, true}) {
                env.preferences.update("palette", new JSONObject().put("theme_style", "spool")); env.publish();
                android.app.Dialog dialog = remote ? new NativeDesktopDialog(env.ui, transport, io::add, () -> {})
                        : new NativeWikiReader(env.ui, "p", "a", "Example", "Server", (path, done) -> { requests.add(path); done.done(bundle, null); }, link -> {});
                dialog.show(); dialog.getWindow().setLayout(600, 800);
                try {
                    android.view.Window window = dialog.getWindow(); View decor = window.getDecorView();
                    View content = ((ViewGroup) decor.findViewById(android.R.id.content)).getChildAt(0);
                    frames(decor, 600, 800);
                    TextView paragraph = remote ? null : text(content, "Retained paragraph");
                    if (!remote) assertNotNull(paragraph);
                    CharSequence buffer = paragraph == null ? null : paragraph.getText();
                    int pendingIO = io.size(), reads = requests.size();
                    int light = View.SYSTEM_UI_FLAG_LIGHT_STATUS_BAR | View.SYSTEM_UI_FLAG_LIGHT_NAVIGATION_BAR;
                    int retained = View.SYSTEM_UI_FLAG_LAYOUT_STABLE;
                    decor.setSystemUiVisibility(decor.getSystemUiVisibility() | retained);
                    for (String mode : new String[] {"dark", "light"}) {
                        env.theme = mode; env.publish(); frames(decor, 600, 800); env.publish();
                        long typography = env.typography.revision(), layout = env.typography.layoutRevision();
                        float size = paragraph == null ? 0 : paragraph.getTextSize();
                        String first = mode.equals("dark") ? "#FFFFFF" : "#000000", second = mode.equals("dark") ? "#000000" : "#FFFFFF";
                        for (String background : new String[] {first, second, first}) {
                            JSONObject variant = new JSONObject().put("background", background).put("accent", background.equals("#FFFFFF") ? "#000000" : "#FFFFFF");
                            env.update("palette", new JSONObject().put("theme_style", "custom").put("custom_colors",
                                    new JSONObject().put("base", "spool").put("light", variant).put("dark", variant)));
                            int surface = android.graphics.Color.parseColor(background);
                            assertFalse(env.appearance.snapshot().themePalette.fallback);
                            // 透明系统栏后的窗口底层必须同步，不能只给已避开安全区的 shell 着色。
                            int barColor = android.os.Build.VERSION.SDK_INT >= 35 ? android.graphics.Color.TRANSPARENT : surface;
                            assertEquals(barColor, window.getStatusBarColor()); assertEquals(barColor, window.getNavigationBarColor());
                            assertEquals(surface, ((android.graphics.drawable.ColorDrawable) decor.getBackground()).getColor());
                            assertEquals(background.equals("#FFFFFF") ? light : 0, decor.getSystemUiVisibility() & light);
                            assertEquals(retained, decor.getSystemUiVisibility() & retained);
                            assertSame(content, ((ViewGroup) decor.findViewById(android.R.id.content)).getChildAt(0));
                            assertEquals(typography, env.typography.revision()); assertEquals(layout, env.typography.layoutRevision());
                            if (paragraph != null) { assertSame(buffer, paragraph.getText()); assertEquals(size, paragraph.getTextSize(), .01f); }
                            frames(decor, 600, 800);
                            boolean requested = content.isLayoutRequested(); NativeWindow.palette(window, env.appearance.snapshot().palette);
                            assertEquals("重复系统栏绘制不能请求内容重新布局", requested, content.isLayoutRequested());
                            if (remote) {
                                NativeDesktopDialog desktop = (NativeDesktopDialog) dialog;
                                desktop.setFullscreen(true); desktop.setFullscreen(false);
                                assertEquals(background.equals("#FFFFFF") ? light : 0, decor.getSystemUiVisibility() & light);
                                decor.setSystemUiVisibility(decor.getSystemUiVisibility() | retained);
                            }
                            assertEquals(pendingIO, io.size()); assertEquals(reads, requests.size());
                        }
                    }
                } finally { dialog.dismiss(); }
            }
        }
    }

    @Test public void filePreviewKeepsSourceTargetAndAxesThenReadingRootDuringPreferenceUpdates() throws Exception {
        try (Environment env = new Environment()) {
            NativeFilePreview preview = new NativeFilePreview(env.ui, "p", null, value -> {}, value -> {}, value -> {}, () -> {});
            env.root.addView(preview, new FrameLayout.LayoutParams(-1, -1));
            String source = "\tconst value = '" + "wide ".repeat(100) + "';\n";
            JSONObject file = new JSONObject().put("kind", "text").put("path", "README.md").put("name", "README.md").put("content", source.repeat(90));
            preview.bind(file, new NativeFileTarget("README.md", 40, 0), ""); frames(env.root, 600, 800);
            NativeFileSource text = child(preview, NativeFileSource.class); assertNotNull(text);
            Spannable buffer = (Spannable) text.getText(); Selection.setSelection(buffer, 1, 6);
            HorizontalScrollView horizontal = (HorizontalScrollView) text.getParent(); horizontal.scrollTo(120, 0);
            preview.scroll.scrollTo(0, text.getPaddingTop() + text.getLayout().getLineTop(39) - 20);
            int oldLine = text.targetHeight(), oldGutter = text.getPaddingLeft();
            env.update("code", code("larger", "dark")); frames(env.root, 600, 800);
            assertSame(text, child(preview, NativeFileSource.class)); assertSame(buffer, text.getText());
            assertEquals(1, text.getSelectionStart()); assertEquals(6, text.getSelectionEnd()); assertEquals(120, horizontal.getScrollX());
            assertTrue(text.targetHeight() > oldLine); assertTrue(text.getPaddingLeft() > oldGutter); assertEquals(40, text.targetLine);
            assertEquals(20, text.targetTop() - preview.scroll.getScrollY(), 2);
            assertEquals(new NativeSourcePalette(true).foreground, text.getCurrentTextColor());
            preview.mode.getChildAt(1).performClick(); frames(env.root, 600, 800);
            View markdown = preview.scroll.getChildAt(0); TextView paragraph = child(markdown, TextView.class);
            Object paragraphBuffer = paragraph.getText(); env.update("reading", reading()); frames(env.root, 600, 800);
            assertSame(markdown, preview.scroll.getChildAt(0)); assertSame(paragraphBuffer, paragraph.getText());
            assertTrue(preview.mode.getChildAt(1).isSelected());
        }
    }

    @Test @Config(qualifiers = "w1000dp-h800dp-mdpi")
    public void filePreviewProseIgnoresLegacyWidthsAndRetainsInsetSelectionAndReadingPosition() throws Exception {
        try (Environment env = new Environment()) {
            env.update("reading", new JSONObject().put("reading_width", "narrow"));
            NativeFilePreview preview = new NativeFilePreview(env.ui, "p", null, value -> {}, value -> {}, value -> {}, () -> {});
            env.root.addView(preview, new FrameLayout.LayoutParams(-1, -1));
            JSONObject file = new JSONObject().put("kind", "text").put("path", "README.md").put("name", "README.md")
                    .put("content", "Readable paragraph with stable words. ".repeat(160));
            preview.bind(file, new NativeFileTarget("README.md", 0, 0), ""); preview.mode.getChildAt(1).performClick(); frames(env.root, 1000, 800);
            View markdown = preview.scroll.getChildAt(0); TextView paragraph = text(markdown, "Readable paragraph"); assertNotNull(paragraph);
            Spannable buffer = (Spannable) paragraph.getText(); Selection.setSelection(buffer, 1, 6); frames(env.root, 1000, 800);
            ((NativeDocumentScroll) preview.scroll).userMoved.run(); preview.scroll.scrollTo(0, 220); frames(env.root, 1000, 800);
            NativeDocumentPresentation presentation = ReflectionHelpers.getField(preview, "presentation");
            long typographyRevision = presentation.runtime.revision(), layoutRevision = presentation.runtime.layoutRevision();
            int lines = paragraph.getLineCount(), height = paragraph.getHeight(), position = preview.scroll.getScrollY();
            View box = (View) paragraph.getParent();
            assertEquals(env.ui.dp(18), box.getLeft()); assertEquals(env.ui.dp(8), box.getTop());
            for (String width : List.of("normal", "wide", "narrow")) {
                env.preferences.update("reading", new JSONObject().put("reading_width", width)); env.publish(); frames(env.root, 1000, 800);
                assertEquals("文档预览正文填满原有 inset 内的容器", box.getWidth(), paragraph.getWidth());
                assertEquals(markdown.getWidth() - env.ui.dp(36), box.getWidth());
                assertEquals(env.ui.dp(18), box.getLeft()); assertEquals(env.ui.dp(8), box.getTop());
                assertEquals(lines, paragraph.getLineCount()); assertEquals(height, paragraph.getHeight()); assertEquals(position, preview.scroll.getScrollY());
                assertEquals(typographyRevision, presentation.runtime.revision()); assertEquals(layoutRevision, presentation.runtime.layoutRevision());
                assertSame(markdown, preview.scroll.getChildAt(0)); assertSame(buffer, paragraph.getText());
                assertEquals(1, paragraph.getSelectionStart()); assertEquals(6, paragraph.getSelectionEnd());
                assertEquals(width, env.preferences.snapshot().value("reading", "reading_width"));
            }
        }
    }

    @Test public void codeBlockMovesGeneratedTierAndRetainsBufferTabsSelectionCopyAndRejectsOldThemeJob() throws Exception {
        try (Environment env = new Environment()) {
            List<Runnable> tasks = new ArrayList<>(); List<String> copied = new ArrayList<>();
            env.ui.syntax = new NativeSyntax(tasks::add, (language, source, dark) -> List.of(new NativeSyntaxEngine.Line(0, source.length(),
                    List.of(new NativeSyntaxEngine.Run(1, 6, dark ? 0xffaabbcc : 0xff112233, 0)))), () -> {});
            NativeCodeBlock block = new NativeCodeBlock(env.ui, env.ui.text, 14, copied::add);
            block.bind("js", "\tconst value = 1;\n" + "long ".repeat(100)); env.root.addView(block); frames(env.root, 600, 800);
            Spannable buffer = (Spannable) block.code.getText(); Selection.setSelection(buffer, 1, 6);
            int tab = buffer.getSpans(0, buffer.length(), TabStopSpan.class)[0].getTabStop(); float height = NativeUi.cssTextHeight(block.code);
            block.scroll.scrollTo(120, 0); int jobs = tasks.size(); assertEquals(1, jobs);
            tasks.get(0).run();
            env.mode = "large"; env.publish(); env.update("code", code("larger", "dark"));
            Shadows.shadowOf(Looper.getMainLooper()).idle(); frames(env.root, 600, 800);
            assertSame(buffer, block.code.getText()); assertEquals(1, block.code.getSelectionStart()); assertEquals(6, block.code.getSelectionEnd());
            assertTrue(buffer.getSpans(0, buffer.length(), TabStopSpan.class)[0].getTabStop() > tab);
            assertTrue(NativeUi.cssTextHeight(block.code) > height); assertEquals(120, block.scroll.getScrollX());
            assertEquals(0, buffer.getSpans(0, buffer.length(), android.text.style.ForegroundColorSpan.class).length);
            tasks.get(jobs).run(); Shadows.shadowOf(Looper.getMainLooper()).idle();
            assertEquals(0xffaabbcc, buffer.getSpans(0, buffer.length(), android.text.style.ForegroundColorSpan.class)[0].getForegroundColor());
            block.copy.performClick(); assertEquals(block.code.getText().toString(), copied.get(0));
            for (String mode : NativeTypography.modes()) for (String choice : new String[] {"smaller", "inherit", "larger"}) {
                env.mode = mode; env.publish(); env.preferences.update("code", code(choice, "dark")); env.publish();
                String[] tiers = NativeTypography.tiers(); int base = java.util.Arrays.asList(tiers).indexOf(NativeTypography.resolve("text.code", mode).sizeTier);
                int shift = choice.equals("smaller") ? -1 : choice.equals("larger") ? 1 : 0;
                assertEquals(NativeTypography.fontSize(tiers[Math.max(0, Math.min(tiers.length - 1, base + shift))], mode), block.code.getTextSize(), .01);
                assertSame(buffer, block.code.getText());
            }
            env.ui.syntax.close();
        }
    }

    private static List<View> canvases(View root) {
        List<View> result = new ArrayList<>();
        if (root.getClass().getSimpleName().equals("Code")) result.add(root);
        if (root instanceof ViewGroup) for (int i = 0; i < ((ViewGroup) root).getChildCount(); i++) result.addAll(canvases(((ViewGroup) root).getChildAt(i)));
        return result;
    }
    private static void draw(View view) {
        Bitmap image = Bitmap.createBitmap(Math.max(1, view.getWidth()), Math.max(1, view.getHeight()), Bitmap.Config.ARGB_8888);
        try { view.draw(new Canvas(image)); } finally { image.recycle(); }
    }
    @Test public void bothDiffCanvasesRecomputeGeometryWithoutChangingRowsNumbersRawStateOrPaletteRevisionMetrics() throws Exception {
        try (Environment env = new Environment()) {
            String source = "diff --git a/file.js b/file.js\n--- a/file.js\n+++ b/file.js\n@@ -100,2 +100,2 @@\n context\n-\told value\n+\tnew value\n";
            LinearLayout column = new LinearLayout(env.ui.context); column.setOrientation(LinearLayout.VERTICAL);
            NativeUnifiedDiff unified = new NativeUnifiedDiff(env.ui, source);
            NativePatchView.State state = new NativePatchView.State(); state.rawOpen = true;
            NativePatchView patch = (NativePatchView) NativePatchView.render(env.ui, source, false, state); state.rawOpen = true;
            column.addView(unified); column.addView(patch); env.root.addView(column); frames(env.root, 600, 800);
            List<View> codes = canvases(patch); assertEquals(2, codes.size());
            List<NativeUnifiedDiff.Row> rows = new ArrayList<>(unified.rows);
            List<NativeDiffLayout.Row> patchRows = ReflectionHelpers.getField(codes.get(0), "rows");
            int oldLine = ReflectionHelpers.getField(codes.get(0), "lineHeight"), oldWidth = ReflectionHelpers.getField(codes.get(0), "contentWidth");
            env.update("code", code("larger", "auto")); frames(env.root, 600, 800);
            assertEquals(rows, unified.rows); assertSame(patchRows, ReflectionHelpers.getField(codes.get(0), "rows"));
            assertTrue((int) ReflectionHelpers.getField(codes.get(0), "lineHeight") > oldLine);
            assertTrue((int) ReflectionHelpers.getField(codes.get(0), "contentWidth") > oldWidth);
            assertArrayEquals((int[]) ReflectionHelpers.getField(codes.get(0), "tops"), (int[]) ReflectionHelpers.getField(codes.get(1), "tops"));
            int gutterWidth = ReflectionHelpers.getField(codes.get(1), "gutterWidth"); assertEquals(gutterWidth, codes.get(1).getLayoutParams().width);
            assertEquals(100, patchRows.get(1).old.number); assertEquals(100, patchRows.get(1).next.number); assertTrue(state.rawOpen);
            long typography = env.typography.revision(), layout = env.typography.layoutRevision(); int line = ReflectionHelpers.getField(codes.get(0), "lineHeight");
            env.update("code", code("larger", "dark")); frames(env.root, 600, 800);
            assertEquals(typography, env.typography.revision()); assertEquals(layout, env.typography.layoutRevision());
            assertEquals(line, (int) ReflectionHelpers.getField(codes.get(0), "lineHeight"));
            assertEquals(new NativeDiffPalette(true).bg, ((NativeDiffPalette) ReflectionHelpers.getField(patch, "palette")).bg);
            assertEquals(new NativeDiffPalette(true).fg, ((NativeDiffPalette) ReflectionHelpers.getField(unified, "palette")).fg);
            draw(unified); draw(patch); assertEquals(codes, canvases(patch));
        }
    }

    @Test public void selectableParagraphTouchCancelsPendingRestoreBeforeChildHandlesTheGesture() throws Exception {
        try (Environment env = new Environment()) {
            NativeFilePreview preview = new NativeFilePreview(env.ui, "p", null, value -> {}, value -> {}, value -> {}, () -> {});
            env.root.addView(preview, new FrameLayout.LayoutParams(-1, -1));
            JSONObject file = new JSONObject().put("kind", "text").put("path", "README.md").put("name", "README.md")
                    .put("content", "Selectable paragraph with long readable words. ".repeat(160));
            preview.bind(file, new NativeFileTarget("README.md", 0, 0), ""); preview.mode.getChildAt(1).performClick(); frames(env.root, 600, 800);
            TextView paragraph = child(preview.scroll, TextView.class); assertTrue(paragraph.isTextSelectable());
            preview.scroll.scrollTo(0, 220); env.mode = "large"; env.publish();
            NativeDocumentPresentation presentation = ReflectionHelpers.getField(preview, "presentation");
            assertNotNull(ReflectionHelpers.getField(presentation, "pending"));
            long now = android.os.SystemClock.uptimeMillis();
            android.view.MotionEvent down = android.view.MotionEvent.obtain(now, now, android.view.MotionEvent.ACTION_DOWN, 40, 60, 0);
            android.view.MotionEvent move = android.view.MotionEvent.obtain(now, now + 20, android.view.MotionEvent.ACTION_MOVE, 40, 50, 0);
            android.view.MotionEvent cancel = android.view.MotionEvent.obtain(now, now + 40, android.view.MotionEvent.ACTION_CANCEL, 40, 50, 0);
            try { preview.scroll.dispatchTouchEvent(down); preview.scroll.dispatchTouchEvent(move); preview.scroll.dispatchTouchEvent(cancel); }
            finally { down.recycle(); move.recycle(); cancel.recycle(); }
            assertNull(ReflectionHelpers.getField(presentation, "pending"));
            preview.scroll.scrollTo(0, 350); frames(env.root, 600, 800); assertEquals(350, preview.scroll.getScrollY());
        }
    }

    @Test public void activeModeAndTargetNavigationRejectOldViewAndContentAnchors() throws Exception {
        try (Environment env = new Environment()) {
            NativeFilePreview preview = new NativeFilePreview(env.ui, "p", null, value -> {}, value -> {}, value -> {}, () -> {});
            env.root.addView(preview, new FrameLayout.LayoutParams(-1, -1));
            JSONObject file = new JSONObject().put("kind", "text").put("path", "README.md").put("name", "README.md")
                    .put("content", ("Readable paragraph. ".repeat(10) + "\n").repeat(90));
            preview.bind(file, new NativeFileTarget("README.md", 0, 0), ""); preview.mode.getChildAt(1).performClick(); frames(env.root, 600, 800);
            preview.scroll.scrollTo(0, 220); NativeDocumentAnchor reading = NativeDocumentAnchor.capture(preview.scroll); assertNotNull(reading);
            env.mode = "large"; env.publish(); preview.mode.getChildAt(0).performClick(); frames(env.root, 600, 800);
            assertFalse(reading.restore(preview.scroll)); assertTrue(preview.mode.getChildAt(0).isSelected());
            NativeFileSource old = child(preview, NativeFileSource.class); preview.scroll.scrollTo(0, 220);
            NativeDocumentAnchor sourceAnchor = NativeDocumentAnchor.capture(preview.scroll); assertNotNull(sourceAnchor);
            env.update("code", code("larger", "auto")); preview.bind(file, new NativeFileTarget("README.md", 35, 0), ""); frames(env.root, 600, 800);
            NativeFileSource source = child(preview, NativeFileSource.class); assertNotSame(old, source); assertEquals(35, source.targetLine);
            int y = preview.scroll.getScrollY(); assertFalse(sourceAnchor.restore(preview.scroll)); assertEquals(y, preview.scroll.getScrollY());
            assertEquals((preview.scroll.getHeight() - source.targetHeight()) / 2, source.targetTop() - y, 2);
            NativeDocumentAnchor content = NativeDocumentAnchor.capture(preview.scroll); assertNotNull(content);
            source.setText("Different content\n".repeat(90)); frames(env.root, 600, 800); assertFalse(content.restore(preview.scroll));
        }
    }

    private static void assertInlinePaint(TextView view, float expected) {
        android.text.Spanned text = (android.text.Spanned) view.getText();
        NativeMarkdown.InlineCode[] shortCode = text.getSpans(0, text.length(), NativeMarkdown.InlineCode.class);
        for (NativeMarkdown.InlineCode span : shortCode) {
            assertEquals(expected, span.paint(view.getPaint()).getTextSize(), .01);
            Paint bold = new Paint(view.getPaint()); bold.setTypeface(android.graphics.Typeface.DEFAULT_BOLD);
            assertTrue(span.paint(bold).getTypeface().isBold());
        }
        NativeCodePresentation.InlineMetrics[] longCode = text.getSpans(0, text.length(), NativeCodePresentation.InlineMetrics.class);
        for (NativeCodePresentation.InlineMetrics span : longCode) {
            android.text.TextPaint paint = new android.text.TextPaint(view.getPaint());
            int index = text.getSpanStart(span);
            for (android.text.style.MetricAffectingSpan metric : text.getSpans(index, index + 1, android.text.style.MetricAffectingSpan.class)) metric.updateMeasureState(paint);
            assertEquals(expected, paint.getTextSize(), .01);
        }
        assertTrue(shortCode.length + longCode.length > 0);
    }
    @Test public void shortAndLongInlineCodeUseImmutableSharedTiersInsideChatAndDocumentBuffers() throws Exception {
        try (Environment env = new Environment()) {
            String source = "Body with `short` and `a_very_long_inline_code_identifier` outside.";
            LinearLayout chat = NativeMarkdown.chatUserMessage(env.ui, source, value -> {}); env.root.addView(chat);
            ScrollView scroll = new NativeDocumentScroll(env.ui.context); NativeDocumentPresentation document = new NativeDocumentPresentation(env.ui, scroll, scroll);
            try {
                LinearLayout markdown = NativeMarkdown.document(document.ui, source, null, value -> {}); scroll.addView(markdown); env.root.addView(scroll);
                frames(env.root, 600, 800); TextView body = text(chat, "Body"), reading = text(markdown, "Body");
                Spannable buffer = (Spannable) body.getText(), documentBuffer = (Spannable) reading.getText();
                Selection.setSelection(buffer, 2, 6); Selection.setSelection(documentBuffer, 2, 6);
                for (String mode : NativeTypography.modes()) {
                    env.mode = mode; env.publish(); frames(env.root, 600, 800);
                    float chatLine = ((NativeTextView) body).lineBox, readingLine = ((NativeTextView) reading).lineBox;
                    for (String choice : new String[] {"smaller", "inherit", "larger"}) {
                        env.preferences.update("code", code(choice, "dark")); env.publish(); frames(env.root, 600, 800);
                        float expected = NativeCodePresentation.sizePx(body, env.appearance.snapshot());
                        assertInlinePaint(body, expected); assertInlinePaint(reading, expected);
                        assertEquals(chatLine, ((NativeTextView) body).lineBox, .01); assertEquals(readingLine, ((NativeTextView) reading).lineBox, .01);
                        assertSame(buffer, body.getText()); assertSame(documentBuffer, reading.getText());
                        assertEquals(2, body.getSelectionStart()); assertEquals(6, body.getSelectionEnd()); assertEquals(2, reading.getSelectionStart());
                        assertEquals(new WebPalette(false).text, body.getCurrentTextColor());
                    }
                }
            } finally { document.close(); }
        }
    }
    @Test @Config(qualifiers = "w600dp-h800dp-xxhdpi")
    public void documentInlineCodeMeasuresPixelSpansWithoutInflatingDensityThreeLineBoxes() throws Exception {
        try (Environment env = new Environment()) {
            ScrollView scroll = new NativeDocumentScroll(env.ui.context);
            try (NativeDocumentPresentation document = new NativeDocumentPresentation(env.ui, scroll, scroll)) {
                LinearLayout markdown = NativeMarkdown.document(document.ui,
                        "Body with `short` and `a_very_long_inline_code_identifier` outside. " + "Reading words. ".repeat(30), null, value -> {});
                scroll.addView(markdown); env.root.addView(scroll); frames(env.root, 600, 800);
                TextView body = text(markdown, "Body");
                assertEquals(3, body.getResources().getDisplayMetrics().density, .01);
                assertEquals(45, body.getTextSize(), .01); assertInlinePaint(body, 39);
                assertTrue(body.getLineCount() > 1);
                float lineBox = NativeUi.cssLineBox(45, NativeTypography.readingSpacing("normal"), 3);
                assertEquals(lineBox, ((NativeTextView) body).lineBox, .01);
                assertEquals(Math.round(lineBox), body.getLayout().getLineTop(1) - body.getLayout().getLineTop(0), 1);
            }
        }
    }
    private static int registered(View root, Object listener) {
        Object callbacks = ReflectionHelpers.getField(root.getViewTreeObserver(), "mOnPreDrawListeners");
        if (callbacks == null) return 0;
        List<?> data = ReflectionHelpers.getField(callbacks, "mData");
        return (int) data.stream().filter(value -> value == listener).count();
    }
    @Test public void filePreviewDetachRemovesSharedObserverListenersAndReattachResumesExactlyOnce() throws Exception {
        try (Environment env = new Environment()) {
            NativeFilePreview preview = new NativeFilePreview(env.ui, "p", null, value -> {}, value -> {}, value -> {}, () -> {});
            NativeDocumentPresentation document = ReflectionHelpers.getField(preview, "presentation");
            NativeDomainPresentation chrome = preview.shellPresentation;
            assertSame(env.appearance, chrome.appearanceRuntime()); assertSame(env.appearance, document.appearance);
            assertNotSame(chrome.runtime, document.runtime); assertNotSame(chrome.ui, document.ui);
            Object restore = ReflectionHelpers.getField(document, "restore");
            JSONObject file = new JSONObject().put("kind", "text").put("path", "README.md").put("name", "README.md")
                    .put("content", "Readable paragraph with text. ".repeat(80));
            preview.bind(file, new NativeFileTarget("README.md", 0, 0), ""); preview.mode.getChildAt(1).performClick();
            assertEquals(0, registered(preview, document.typography)); assertEquals(0, registered(preview, chrome.typography));
            assertEquals(1, ((List<?>) ReflectionHelpers.getField(env.appearance, "listeners")).size());
            for (int i = 0; i < 3; i++) {
                env.root.addView(preview, new FrameLayout.LayoutParams(-1, -1)); frames(env.root, 600, 800);
                assertEquals(1, registered(env.root, document.typography)); assertEquals(1, registered(env.root, restore));
                assertEquals(1, registered(env.root, chrome.typography));
                assertEquals(3, ((List<?>) ReflectionHelpers.getField(env.appearance, "listeners")).size());
                TextView body = text(preview.scroll, "Readable");
                assertEquals(NativeTypography.resolve("text.body", env.mode).fontSizeSp, body.getTextSize(), .01);
                env.root.removeView(preview);
                assertEquals(0, registered(env.root, document.typography)); assertEquals(0, registered(env.root, restore)); assertEquals(0, registered(env.root, chrome.typography));
                assertEquals(1, ((List<?>) ReflectionHelpers.getField(env.appearance, "listeners")).size());
                int applications = document.typography.applications, chromeApplications = chrome.typography.applications;
                env.mode = env.mode.equals("large") ? "normal" : "large"; env.publish(); frames(env.root, 600, 800);
                assertEquals("已释放预览不能收到公共 observer 的排版回调", applications, document.typography.applications);
                assertEquals("已释放 chrome 不能收到公共 observer 的排版回调", chromeApplications, chrome.typography.applications);
            }
            document.close(); env.root.addView(preview); frames(env.root, 600, 800);
            assertEquals(0, registered(env.root, document.typography)); assertEquals(0, registered(env.root, restore)); assertEquals(1, registered(env.root, chrome.typography));
            assertEquals("仅关闭阅读 session，chrome 仍有独立作用域", 2, ((List<?>) ReflectionHelpers.getField(env.appearance, "listeners")).size());
            chrome.close(); env.root.removeView(preview); env.root.addView(preview); frames(env.root, 600, 800);
            assertEquals(0, registered(env.root, document.typography)); assertEquals(0, registered(env.root, restore)); assertEquals(0, registered(env.root, chrome.typography));
            assertEquals(1, ((List<?>) ReflectionHelpers.getField(env.appearance, "listeners")).size());
        }
    }
    @Test @Config(qualifiers = "en-w600dp-h800dp-mdpi")
    public void sourceCodeKeepsUiLocaleWithAndWithoutPresentationAndAcrossCodeSizeUpdates() throws Exception {
        try (Environment env = new Environment()) {
            for (String locale : new String[] {"ja", "zh-CN"}) {
                NativeUi ui = new NativeUi(env.ui.context, false, locale);
                NativeFileSource standalone = new NativeFileSource(ui, "example.txt", "日本語代码\n", 1);
                assertEquals(java.util.Locale.forLanguageTag(locale), standalone.getTextLocale());
                ui.chatPresentation = env.chat;
                NativeFilePreview preview = new NativeFilePreview(ui, "p", null, value -> {}, value -> {}, value -> {}, () -> {});
                env.root.addView(preview, new FrameLayout.LayoutParams(-1, -1));
                preview.bind(new JSONObject().put("kind", "text").put("path", "example.txt").put("name", "example.txt")
                        .put("content", "日本語代码\n"), new NativeFileTarget("example.txt", 1, 0), "");
                frames(env.root, 600, 800); NativeFileSource source = child(preview, NativeFileSource.class);
                Spannable buffer = (Spannable) source.getText(); Selection.setSelection(buffer, 1, 3);
                for (String size : new String[] {"smaller", "larger", "inherit"}) {
                    env.update("code", code(size, "auto")); frames(env.root, 600, 800);
                    assertEquals(java.util.Locale.forLanguageTag(locale), source.getTextLocale());
                    assertEquals(java.util.Locale.forLanguageTag(locale), source.getPaint().getTextLocale());
                    assertEquals(android.graphics.Typeface.MONOSPACE, source.getTypeface());
                    assertSame(buffer, source.getText()); assertEquals(1, source.getSelectionStart()); assertEquals(3, source.getSelectionEnd());
                }
                env.root.removeView(preview);
            }
        }
    }

    private static void awaitPrecomputed(NativeMarkwonHistory history, View root, TextView text) throws Exception {
        for (int i = 0; i < 100 && !NativeCodePresentation.precomputed(text.getText()); i++) {
            frames(root, 600, 800); Thread.sleep(5);
        }
        assertTrue("实际 Markwon 视图必须已接收预计算文字", NativeCodePresentation.precomputed(text.getText()));
        assertTrue(history.metrics().getLong("typographyPrecomputes") > 0);
    }
    @Test public void markwonInlineRunsRetainSelectedBufferAndUseFrozenSizeAcrossModesAndCodeChoices() throws Exception {
        try (Environment env = new Environment()) {
            NativeMarkwonHistory history = new NativeMarkwonHistory(env.ui, new NativeHistoryScroll.State(), value -> {}); env.root.addView(history);
            try {
                history.begin(); history.markdown("inline", "Body with `short` and `a_very_long_inline_code_identifier` outside."); history.end();
                NativeMarkwonHistoryTest.await(history); frames(env.root, 600, 800);
                NativeMarkwonTextView body = child(history, NativeMarkwonTextView.class); assertNotNull(body);
                awaitPrecomputed(history, env.root, body);
                android.text.Spanned initial = (android.text.Spanned) body.getText();
                NativeCodePresentation.InlineMetrics original = initial.getSpans(0, initial.length(), NativeCodePresentation.InlineMetrics.class)[0];
                float originalSize = original.size;
                env.update("code", code("larger", "dark")); frames(env.root, 600, 800);
                awaitPrecomputed(history, env.root, body); assertEquals(originalSize, original.size, .01);
                assertInlinePaint(body, NativeCodePresentation.sizePx(body, env.appearance.snapshot()));
                body.performLongClick(); Spannable buffer = (Spannable) body.getText(); Selection.setSelection(buffer, 2, 6);
                for (String mode : NativeTypography.modes()) for (String choice : new String[] {"smaller", "inherit", "larger"}) {
                    env.mode = mode; env.preferences.update("code", code(choice, "dark")); env.publish(); frames(env.root, 600, 800);
                    assertSame(buffer, body.getText()); assertEquals(2, body.getSelectionStart()); assertEquals(6, body.getSelectionEnd());
                    assertInlinePaint(body, NativeCodePresentation.sizePx(body, env.appearance.snapshot()));
                    assertEquals(NativeTypography.resolve("text.body", mode).fontSizeSp, body.getTextSize(), .01);
                }
                assertEquals(0, history.metrics().getLong("parseErrors"));
            } finally { history.dispose(); }
        }
    }

    private static void assertInlineBackgrounds(TextView body, int color) {
        Bitmap image = Bitmap.createBitmap(body.getWidth(), body.getHeight(), Bitmap.Config.ARGB_8888);
        int[] backgrounds = {0};
        try {
            NativeInlineCodeBackground.draw(body, new Canvas(image) {
                @Override public void drawRoundRect(float left, float top, float right, float bottom, float rx, float ry, Paint paint) {
                    backgrounds[0]++;
                    assertEquals("保留行内代码的背景必须使用当前主题", color, paint.getColor());
                    super.drawRoundRect(left, top, right, bottom, rx, ry, paint);
                }
            });
            assertEquals(2, backgrounds[0]);
        } finally { image.recycle(); }
    }
    @Test public void mountedDocumentInlineBackgroundsFollowPaletteOnlyChanges() throws Exception {
        try (Environment env = new Environment()) {
            ScrollView scroll = new ScrollView(env.ui.context);
            NativeDocumentPresentation document = new NativeDocumentPresentation(env.ui, scroll, scroll);
            try {
                LinearLayout markdown = NativeMarkdown.document(document.ui,
                        "Body with `a_long_inline_code_identifier` and `another_long_identifier`.", null, value -> {});
                scroll.addView(markdown); env.root.addView(scroll); frames(env.root, 600, 800);
                TextView body = text(markdown, "Body"); assertNotNull(body);
                Spannable buffer = (Spannable) body.getText(); Selection.setSelection(buffer, 2, 6);
                long revision = document.runtime.revision();
                for (String theme : new String[] {"dark", "light", "dark"}) {
                    env.theme = theme; env.publish();
                    assertEquals(revision, document.runtime.revision()); assertSame(buffer, body.getText());
                    assertEquals(2, body.getSelectionStart()); assertEquals(6, body.getSelectionEnd());
                    assertEquals(env.appearance.snapshot().palette.text, body.getCurrentTextColor());
                    assertInlineBackgrounds(body, env.appearance.snapshot().palette.soft);
                }
            } finally { document.close(); }
        }
    }
    @Test public void retainedMarkwonInlineBackgroundsFollowThemesAfterReattachment() throws Exception {
        try (Environment env = new Environment()) {
            env.theme = "dark"; env.publish();
            MainActivityGoalTest.Queue parser = new MainActivityGoalTest.Queue();
            NativeMarkwonHistory history = new NativeMarkwonHistory(env.ui, new NativeHistoryScroll.State(), value -> {}, parser);
            env.root.addView(history);
            try {
                history.begin(); history.markdown("inline", "Body with `main` and `a_long_inline_code_identifier` outside."); history.end();
                parser.run(); frames(env.root, 600, 800);
                NativeMarkwonTextView body = child(history, NativeMarkwonTextView.class); assertNotNull(body);
                // 旧颜色 ticket 仍可复用度量，迟到结果发布前必须更新非度量背景。
                assertEquals(1, parser.jobs.size()); env.theme = "light"; env.publish(); parser.run(); frames(env.root, 600, 800);
                assertTrue(NativeCodePresentation.precomputed(body.getText()));
                assertInlineBackgrounds(body, env.appearance.snapshot().palette.soft);
                CharSequence prepared = body.getText();
                env.theme = "dark"; env.publish();
                assertSame(prepared, body.getText()); assertInlineBackgrounds(body, env.appearance.snapshot().palette.soft);
                body.performLongClick(); Spannable buffer = (Spannable) body.getText(); Selection.setSelection(buffer, 2, 6);
                long preparedBlocks = history.metrics().getLong("preparedBlocks");
                for (String theme : new String[] {"light", "dark", "light"}) {
                    env.root.removeView(history); env.theme = theme; env.publish();
                    env.root.addView(history); frames(env.root, 600, 800);
                    assertSame(buffer, body.getText()); assertEquals(2, body.getSelectionStart()); assertEquals(6, body.getSelectionEnd());
                    assertEquals(env.appearance.snapshot().palette.text, body.getCurrentTextColor());
                    assertInlineBackgrounds(body, env.appearance.snapshot().palette.soft);
                }
                assertEquals("配色恢复不能重解析历史", preparedBlocks, history.metrics().getLong("preparedBlocks"));
            } finally { history.dispose(); parser.shutdownNow(); }
        }
    }

    @Test public void ordinaryMarkdownAndInteractiveRemainOutsideFormalReadingRoles() throws Exception {
        try (Environment env = new Environment()) {
            ScrollView scroll = new ScrollView(env.ui.context); NativeDocumentPresentation doc = new NativeDocumentPresentation(env.ui, scroll, scroll);
            try {
                LinearLayout plain = NativeMarkdown.view(doc.ui, "# Legacy\n\nParagraph", false, value -> {});
                LinearLayout interactive = NativeMarkdown.interactive(doc.ui, "Paragraph", null, false, value -> {});
                float before = text(plain, "Paragraph").getTextSize(), other = text(interactive, "Paragraph").getTextSize();
                LinearLayout both = new LinearLayout(env.ui.context); both.setOrientation(LinearLayout.VERTICAL); both.addView(plain); both.addView(interactive);
                scroll.addView(both); env.root.addView(scroll); frames(env.root, 600, 800);
                env.mode = "large"; env.publish(); env.update("reading", reading()); frames(env.root, 600, 800);
                assertEquals(before, text(plain, "Paragraph").getTextSize(), .01); assertEquals(other, text(interactive, "Paragraph").getTextSize(), .01);
            } finally { doc.close(); }
        }
    }
}
