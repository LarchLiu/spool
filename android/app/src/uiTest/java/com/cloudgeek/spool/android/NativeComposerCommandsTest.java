package com.cloudgeek.spool.android;

import static org.junit.Assert.*;

import android.app.Activity;
import android.graphics.Bitmap;
import android.graphics.Canvas;
import android.graphics.Rect;
import android.os.Looper;
import android.text.Editable;
import android.text.Spannable;
import android.view.KeyEvent;
import android.view.View;
import android.view.ViewGroup;
import android.view.inputmethod.BaseInputConnection;
import android.widget.LinearLayout;
import android.widget.PopupWindow;
import android.widget.TextView;
import java.io.File;
import java.io.FileOutputStream;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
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
import org.robolectric.util.ReflectionHelpers;

@RunWith(org.robolectric.RobolectricTestRunner.class)
@Config(sdk = {26, 35})
@GraphicsMode(GraphicsMode.Mode.NATIVE)
public class NativeComposerCommandsTest {
    private JSONObject command(String name, String kind) {
        try { return new JSONObject().put("name", name).put("kind", kind).put("description", name); }
        catch (Exception error) { throw new AssertionError(error); }
    }

    private void layout(View view, int width, int height) {
        view.measure(View.MeasureSpec.makeMeasureSpec(width, View.MeasureSpec.EXACTLY),
                View.MeasureSpec.makeMeasureSpec(height, View.MeasureSpec.EXACTLY));
        view.layout(0, 0, width, height);
    }

    private void idle() { Shadows.shadowOf(Looper.getMainLooper()).idle(); }

    private LinearLayout page(Activity activity, NativeUi ui, NativeUi.Composer composer) {
        LinearLayout page = ui.workspace();
        page.setFocusableInTouchMode(true);
        page.addView(new View(ui.context), new LinearLayout.LayoutParams(-1, 0, 1));
        page.addView(composer);
        activity.setContentView(page);
        layout(page, ui.dp(360), ui.dp(800));
        composer.commands.catalog("codex", new JSONArray().put(command("goal", "prompt")));
        page.requestFocus(); idle();
        return page;
    }

    private void open(NativeUi.Composer composer, String value) {
        composer.commands.bind(true, false, false);
        composer.input.requestFocus(); composer.input.setText(value); idle();
        assertTrue(composer.commands.menu.isShowing());
    }

    private void key(NativeUi.Composer composer, int key, int meta) {
        long time = android.os.SystemClock.uptimeMillis();
        assertTrue(composer.input.dispatchKeyEvent(new KeyEvent(time, time, KeyEvent.ACTION_DOWN, key, 0, meta)));
        assertTrue(composer.input.dispatchKeyEvent(new KeyEvent(time, time, KeyEvent.ACTION_UP, key, 0, meta)));
        idle();
    }

    @Test public void librarySkillKeepsNativeIdentityAndLocalizedSource() throws Exception {
        try (ActivityController<Activity> controller = Robolectric.buildActivity(Activity.class).setup()) {
            NativeUi ui = new NativeUi(controller.get(), false, "en");
            NativeSlashCommand command = new NativeSlashCommand(command("docs", "skill").put("scope", "library").put("displayName", "Docs"));
            assertTrue(command.skill()); assertEquals("docs", command.name); assertEquals("package", command.icon());
            assertEquals("Library", command.source(ui)); assertEquals("Docs", command.title(ui));
            assertEquals("资源库", NativeText.translate("Library", "zh-CN"));
            assertEquals("ライブラリ", NativeText.translate("Library", "ja"));
            java.util.List<NativeSlashCommand> catalog = NativeSlashCommand.catalog(new JSONArray().put(command("docs", "skill").put("scope", "library")));
            assertSame(catalog.get(0), NativeSlashCommand.find(catalog, "docs"));
            assertEquals("docs", NativeSlashCommand.suggestions("/doc", catalog).get(0).name);
            assertEquals("library", catalog.get(0).scope);
        }
    }

    @Test public void compactMenuLocalizesOperationSemanticsAndRejectsArguments() throws Exception {
        try (ActivityController<Activity> controller = Robolectric.buildActivity(Activity.class).setup()) {
            JSONObject definition = command("compact", "control").put("scope", "native").put("builtin", true)
                    .put("argumentPolicy", "none").put("executionMode", "operation").put("displayName", "Compact context")
                    .put("description", "Compact older conversation history");
            NativeSlashCommand compact = NativeSlashCommand.catalog(new JSONArray().put(definition), true).get(0);
            String[][] expected = {{"en", "Compact context"}, {"zh-CN", "压缩上下文"}, {"ja", "コンテキストを圧縮"}};
            for (String[] language : expected) {
                NativeUi ui = new NativeUi(controller.get(), false, language[0]);
                NativeSlashCommandMenu row = new NativeSlashCommandMenu(ui, compact, false, () -> {});
                assertEquals(language[1], row.title.getText().toString());
                assertEquals("/compact · " + NativeText.translate("Compact older conversation history", language[0]), row.detail.getText().toString());
                assertTrue(row.getContentDescription().toString().contains("/compact"));
                assertTrue(row.getContentDescription().toString().contains(language[1]));
                assertEquals("minimize-2", compact.icon()); assertTrue(compact.operation());
            }
            for (String text : java.util.List.of("/compact", " /compact  ", "/compact\n"))
                assertEquals(text, "", compact.validateNativeControl(text, NativeSlashCommand.parse(text)));
            for (String text : java.util.List.of("/compact extra", "/compact\nextra", "/compact　extra"))
                assertEquals(text, "This command does not accept arguments.", compact.validateNativeControl(text, NativeSlashCommand.parse(text)));
            for (Object mode : java.util.List.of("immediate", "short", "", JSONObject.NULL)) {
                NativeSlashCommand unknown = NativeSlashCommand.catalog(new JSONArray().put(NativeChatState.copy(definition).put("executionMode", mode)), true).get(0);
                assertEquals("This command's execution mode is unsupported.", unknown.validateNativeControl("/compact", NativeSlashCommand.parse("/compact")));
            }
            NativeSlashCommand renamed = NativeSlashCommand.catalog(new JSONArray().put(NativeChatState.copy(definition).put("name", "shrink")), true).get(0);
            assertTrue(renamed.operation()); assertEquals("", renamed.validateNativeControl("/shrink", NativeSlashCommand.parse("/shrink")));
            assertEquals("This command does not accept arguments.", renamed.validateNativeControl("/shrink extra", NativeSlashCommand.parse("/shrink extra")));
            JSONObject shortDefinition = NativeChatState.copy(definition); shortDefinition.remove("executionMode");
            NativeSlashCommand shortControl = NativeSlashCommand.catalog(new JSONArray().put(shortDefinition), true).get(0);
            assertFalse(shortControl.operation()); assertEquals("", shortControl.validateNativeControl("/compact", NativeSlashCommand.parse("/compact")));
            NativeSlashCommand skill = NativeSlashCommand.catalog(new JSONArray().put(command("compact", "skill").put("scope", "native")), true).get(0);
            assertTrue(skill.skill()); assertFalse(skill.operation()); assertEquals("package", skill.icon());
            NativeSlashCommand badSkill = NativeSlashCommand.catalog(new JSONArray().put(command("compact", "skill").put("scope", "native").put("executionMode", "operation")), true).get(0);
            assertEquals("This command's execution mode is unsupported.", badSkill.validateNativeControl("/compact", NativeSlashCommand.parse("/compact")));
        }
    }

    @Test public void nativeControlsLocalizeNamesDescriptionsAndHintsWithoutChangingCommandTokens() throws Exception {
        String[][] expected = {
                {"zh-CN", "权限预设", "反馈", "[预设]", "<内容>", "查看或切换权限预设（沙箱模式与审批策略）", "记录当前会话的反馈"},
                {"en", "Permission preset", "Feedback", "[preset]", "<text>", "View or switch the permission preset (sandbox mode + approval policy)", "Record feedback about this session"},
                {"ja", "権限プリセット", "フィードバック", "[プリセット]", "<内容>", "権限プリセットを確認・切り替え（サンドボックスモードと承認ポリシー）", "このセッションのフィードバックを記録"},
        };
        try (ActivityController<Activity> controller = Robolectric.buildActivity(Activity.class).setup()) {
            for (String[] language : expected) {
                NativeUi ui = new NativeUi(controller.get(), false, language[0]);
                for (boolean renamed : new boolean[] {false, true}) {
                    JSONObject permission = command(renamed ? "access" : "permission", "control").put("scope", "native").put("builtin", true)
                            .put("argumentPolicy", "optional_token").put("argumentHint", "[preset]")
                            .put("description", "Switch the permission preset (sandbox mode + approval policy)");
                    JSONObject feedback = command(renamed ? "report" : "feedback", "control").put("scope", "native").put("builtin", true)
                            .put("argumentPolicy", "required_text").put("argumentHint", "<text>").put("description", "Record feedback about this session");
                    if (renamed) { permission.put("displayName", "Permission preset"); feedback.put("displayName", "Feedback"); }
                    java.util.List<NativeSlashCommand> commands = NativeSlashCommand.catalog(new JSONArray().put(permission).put(feedback), true);
                    for (int i = 0; i < commands.size(); i++) {
                        NativeSlashCommand command = commands.get(i);
                        NativeSlashCommandMenu row = new NativeSlashCommandMenu(ui, command, false, () -> {});
                        String usage = "/" + command.name + " " + language[3 + i];
                        assertEquals(language[1 + i], row.title.getText().toString());
                        assertEquals(usage + " · " + language[5 + i], row.detail.getText().toString());
                        assertTrue(row.getContentDescription().toString().contains(usage));
                        assertTrue(row.getContentDescription().toString().contains(language[1 + i]));
                        assertTrue(row.getContentDescription().toString().contains(language[5 + i]));
                        assertEquals(i == 0 ? "shield-check" : "command-terminal", command.icon());
                    }
                }
            }
            NativeUi ui = new NativeUi(controller.get(), false, "zh-CN");
            NativeSlashCommand custom = NativeSlashCommand.catalog(new JSONArray().put(command("custom", "control").put("scope", "native").put("builtin", true)
                    .put("argumentPolicy", "required_text").put("displayName", "Custom control").put("argumentHint", "<custom>").put("description", "Custom description")), true).get(0);
            assertEquals("Custom control", custom.title(ui));
            assertEquals("/custom <custom> · Custom description", custom.detail(ui));
            NativeSlashCommand skill = NativeSlashCommand.catalog(new JSONArray().put(command("custom-skill", "skill").put("scope", "native")
                    .put("displayName", "Feedback").put("description", "Record feedback about this session")), true).get(0);
            assertEquals("Feedback", skill.title(ui));
            assertEquals("Record feedback about this session", skill.detail(ui));
        }
    }

    @Test public void optionalTokenAcceptsCompletePresetKeysAndKeepsCommandBoundaries() throws Exception {
        JSONObject definition = command("permission", "control").put("scope", "native").put("builtin", true)
                .put("argumentPolicy", "optional_token");
        NativeSlashCommand permission = NativeSlashCommand.catalog(new JSONArray().put(definition), true).get(0);
        String longPreset = "权限预设".repeat(40);
        assertTrue(longPreset.getBytes(StandardCharsets.UTF_8).length > 128);
        for (String preset : java.util.List.of("", "read only", "read\tonly", "read only preset suffix", longPreset)) {
            String text = " \t/permission \t" + preset + "　 ";
            NativeSlashCommand.Input parsed = NativeSlashCommand.parse(text);
            assertNotNull(text, parsed);
            assertEquals(preset, parsed.arguments);
            assertEquals(text, "", permission.validateNativeControl(text, parsed));
        }
        // 只接受 ASCII 命令分隔符，CR/LF 即使位于 trim 的边界也不能放行。
        for (String text : java.util.List.of("/permission read-only", "/permission read-only",
                "/permission\nread-only", "/permission read\ronly", "/permission read-only\r\n", "\n/permission")) {
            NativeSlashCommand.Input parsed = NativeSlashCommand.parse(text);
            assertNotNull(text, parsed);
            assertEquals(text, "This command accepts at most one argument.", permission.validateNativeControl(text, parsed));
        }
        NativeSlashCommand unknown = NativeSlashCommand.catalog(new JSONArray().put(
                NativeChatState.copy(definition).put("argumentPolicy", "arbitrary_exec")), true).get(0);
        assertFalse(NativeSlashCommand.supportedPolicy(unknown.argumentPolicy));
        assertEquals("This command's argument policy is unsupported.", unknown.validateNativeControl(
                "/permission read only", NativeSlashCommand.parse("/permission read only")));
    }

    @Test public void mcpSubmenuKeepsDraftFocusAndChecksIndependentOfActiveSelection() throws Exception {
        RuntimeEnvironment.setQualifiers("w360dp-h800dp-mdpi");
        try (ActivityController<Activity> controller = Robolectric.buildActivity(Activity.class).setup()) {
            NativeUi ui = new NativeUi(controller.get(), false, "en"); AtomicInteger sends = new AtomicInteger();
            NativeUi.Composer composer = ui.new Composer("Message", () -> {}, () -> {}, () -> {}, sends::incrementAndGet);
            page(controller.get(), ui, composer);
            JSONObject library = new JSONObject("{version:1,mcps:[{id:'default',kind:'mcp',name:'Default',description:'Search',enabled:true},{id:'extra',kind:'mcp',name:'Extra',enabled:true},{id:'off',kind:'mcp',name:'Off',enabled:false}],default_mcp_ids:['default'],selected_mcp_ids:['default']}");
            JSONObject[] selection = {null}; AtomicInteger writes = new AtomicInteger();
            java.util.function.BiConsumer<String, Boolean> toggle = new java.util.function.BiConsumer<>() {
                public void accept(String id, Boolean selected) {
                    writes.incrementAndGet(); selection[0] = NativeLibraryMcps.toggle(NativeLibraryMcps.selected(library, selection[0]), id, selected);
                    composer.commands.library("scope", library, selection[0], true, false, this, () -> {
                        selection[0] = null; composer.commands.library("scope", library, null, true, false, this, () -> {});
                    });
                }
            };
            Runnable restore = () -> { selection[0] = null; composer.commands.library("scope", library, null, true, false, toggle, () -> {}); };
            composer.commands.library("scope", library, null, true, false, toggle, restore);
            open(composer, "/MCP"); composer.commands.options.get(0).performClick(); idle();
            assertEquals("/", composer.input.getText().toString()); assertEquals(4, composer.commands.options.size());
            assertEquals("MCP 菜单只保留返回、资源选项和完成入口", composer.commands.options.size() + 2, composer.commands.menu.content.getChildCount());
            NativeSlashCommandMenu first = composer.commands.options.get(0);
            assertTrue(first.createAccessibilityNodeInfo().isCheckable()); assertTrue(first.createAccessibilityNodeInfo().isChecked());
            assertEquals("Project default", first.source.getText().toString()); assertFalse(composer.commands.options.get(2).isEnabled());
            key(composer, KeyEvent.KEYCODE_DPAD_DOWN, 0);
            assertFalse(composer.commands.options.get(1).checked); assertTrue(composer.commands.options.get(1).isSelected());
            key(composer, KeyEvent.KEYCODE_ENTER, 0);
            assertEquals("[\"default\",\"extra\"]", selection[0].getJSONArray("ids").toString());
            assertTrue(composer.commands.options.get(1).checked); assertTrue(composer.commands.options.get(1).isSelected());
            assertTrue(composer.commands.menu.isShowing()); assertTrue(composer.input.hasFocus());
            composer.commands.options.get(0).performClick(); assertEquals("[\"extra\"]", selection[0].getJSONArray("ids").toString());
            composer.commands.options.get(3).performClick(); assertNull(selection[0]); assertTrue(composer.commands.options.get(0).checked);
            key(composer, KeyEvent.KEYCODE_DPAD_LEFT, 0); assertEquals("/", composer.input.getText().toString());
            assertTrue(composer.commands.options.stream().anyMatch(row -> row.title.getText().toString().equals("MCPs")));
            composer.input.setText("normal draft"); composer.input.setSelection(3);
            composer.commands.bind(true, false, true); composer.commands.openLibrary(); idle();
            assertTrue(composer.commands.menu.isShowing()); assertEquals("normal draft", composer.input.getText().toString()); assertEquals(3, composer.input.getSelectionStart());
            composer.commands.options.get(0).performClick(); assertEquals("normal draft", composer.input.getText().toString());
            assertTrue(composer.commands.menu.isShowing()); assertEquals(0, sends.get()); assertEquals(3, writes.get());
            composer.commands.library("other-account", library, null, true, false, toggle, restore); assertFalse(composer.commands.menu.isShowing());
            composer.commands.library("other-account", null, null, true, false, toggle, restore); assertNull(composer.commands.libraryStatus);
        }
    }

    @Test public void effectiveMcpChipsStayInsideBoxAboveInputAndHideOnlyWhenEmpty() throws Exception {
        RuntimeEnvironment.setQualifiers("w360dp-h800dp-mdpi");
        try (ActivityController<Activity> controller = Robolectric.buildActivity(Activity.class).setup()) {
            NativeUi ui = new NativeUi(controller.get(), false, "en");
            NativeUi.Composer composer = ui.new Composer("Message Claude", () -> {}, () -> {}, () -> {}, () -> {});
            composer.model.bind("Default model", "claude", "Choose model");
            composer.permission.bind("Default", "shield-question", "Permissions"); composer.send.setEnabled(false);
            LinearLayout page = page(controller.get(), ui, composer);
            JSONObject library = new JSONObject("{version:1,mcps:[{id:'tools',kind:'mcp',name:'Project tools',enabled:true}],default_mcp_ids:[],selected_mcp_ids:[]}");
            JSONObject chosen = NativeLibraryMcps.selection(new JSONArray("['tools']"));
            int emptyHeight = composer.box.getHeight();
            composer.commands.library("scope", library, null, true, false, (id, selected) -> {}, () -> {});
            assertNull("只有资源库候选时不显示胶囊", composer.commands.libraryStatus);
            assertSame("保留原固定工具栏", composer.box, composer.bottom.getParent());
            open(composer, "/ "); layout(page, ui.dp(360), ui.dp(800)); assertEquals(emptyHeight, composer.box.getHeight());
            mcpRoot(composer).performClick(); idle();
            assertTrue(composer.commands.libraryMenuShowing());
            assertNull("打开菜单不应自动配置 MCP", composer.commands.libraryStatus);
            composer.commands.menu.dismiss(); idle();
            library.put("default_mcp_ids", new JSONArray("['tools']"));
            composer.commands.library("scope", library, null, true, false, (id, selected) -> {}, () -> {});
            LinearLayout status = composer.commands.libraryStatus;
            assertNotNull("项目默认配置也应显示胶囊", status); assertSame(composer.box, status.getParent());
            assertTrue(composer.box.indexOfChild(status) < composer.box.indexOfChild(composer.attachmentScroll));
            assertTrue(composer.box.indexOfChild(status) < composer.box.indexOfChild(composer.input));
            layout(page, ui.dp(360), ui.dp(800));
            assertTrue("胶囊必须位于文本输入区上方", status.getBottom() <= composer.input.getTop());
            assertTrue("胶囊顶部应有留白", status.getTop() + status.getChildAt(0).getTop() >= ui.dp(12));
            assertTrue(status.getLeft() >= 0 && status.getRight() <= composer.box.getWidth());
            assertTrue(composer.box.getHeight() > emptyHeight);
            assertEquals("只显示数量入口和名称胶囊，不显示额外提示", 2, status.getChildCount());
            assertEquals(status.getChildAt(0).getTop(), status.getChildAt(1).getTop());
            assertTrue(status.getChildAt(1).getLeft() >= status.getChildAt(0).getRight() + ui.dp(6));
            assertEquals("MCPs · 1", ((TextView) ((LinearLayout) status.getChildAt(0)).getChildAt(1)).getText().toString());
            page.requestFocus(); idle(); snapshot(ui, composer, "native-mcp-composer-360-light");
            composer.commands.library("scope", library, chosen, true, false, (id, selected) -> {}, () -> {});
            assertNotNull("显式选择同一默认 MCP 时仍显示", composer.commands.libraryStatus);
            composer.commands.library("scope", library, NativeLibraryMcps.selection(new JSONArray()), true, false, (id, selected) -> {}, () -> {});
            assertNull("显式空选择覆盖项目默认配置并隐藏胶囊", composer.commands.libraryStatus);
            assertNull(status.getParent());
            layout(page, ui.dp(360), ui.dp(800)); assertEquals(emptyHeight, composer.box.getHeight());
            composer.commands.library("scope", library, null, true, false, (id, selected) -> {}, () -> {});
            assertNotNull("恢复项目默认后重新显示", composer.commands.libraryStatus);
            library.put("default_mcp_ids", new JSONArray());
            composer.commands.library("scope", library, null, true, false, (id, selected) -> {}, () -> {});
            assertNull("项目和会话都未配置时隐藏", composer.commands.libraryStatus);
            composer.commands.library("scope", library, chosen, true, false, (id, selected) -> {}, () -> {});
            assertNotNull("项目无默认配置时仍显示用户选择", composer.commands.libraryStatus);
            composer.commands.library("scope", library, chosen, false, false, (id, selected) -> {}, () -> {});
            assertNull("只读输入框不显示操作控件", composer.commands.libraryStatus);
        }
    }

    private void snapshot(NativeUi ui, View view, String name) throws Exception {
        if (android.os.Build.VERSION.SDK_INT != 35) return;
        File target = new File(System.getProperty("spool.ui.artifacts"), name + ".png"); Files.createDirectories(target.getParentFile().toPath());
        Bitmap image = Bitmap.createBitmap(view.getWidth(), view.getHeight(), Bitmap.Config.ARGB_8888);
        try {
            Canvas canvas = new Canvas(image); canvas.drawColor(ui.surface); view.draw(canvas);
            try (FileOutputStream output = new FileOutputStream(target)) { assertTrue(image.compress(Bitmap.CompressFormat.PNG, 100, output)); }
        } finally { image.recycle(); }
    }

    @Test public void mcpPillsWrapOnlyWhenNeededAndKeepLongNamesRemovable() throws Exception {
        for (String density : new String[] {"mdpi", "420dpi"}) for (boolean dark : new boolean[] {false, true}) {
            RuntimeEnvironment.setQualifiers("w900dp-h800dp-" + density);
            try (ActivityController<Activity> controller = Robolectric.buildActivity(Activity.class).setup()) {
                NativeUi ui = new NativeUi(controller.get(), dark, "en");
                NativeUi.Composer composer = ui.new Composer("Message Claude", () -> {}, () -> {}, () -> {}, () -> {});
                composer.model.bind("Default model", "claude", "Choose model"); composer.permission.bind("Default", "shield-question", "Permissions"); composer.send.setEnabled(false);
                LinearLayout page = page(controller.get(), ui, composer);
                JSONObject library = new JSONObject("{version:1,mcps:[{id:'tools',kind:'mcp',name:'Tools',enabled:true},{id:'extra',kind:'mcp',name:'Extra',enabled:true}],default_mcp_ids:['tools']}");
                AtomicInteger writes = new AtomicInteger();
                composer.commands.library("scope", library, NativeLibraryMcps.selection(new JSONArray("['tools','extra']")), true, false,
                        (id, selected) -> { assertEquals("extra", id); assertFalse(selected); writes.incrementAndGet(); }, () -> {});
                LinearLayout status = composer.commands.libraryStatus;
                for (int width : new int[] {900, 360}) {
                    layout(page, ui.dp(width), ui.dp(800));
                    assertEquals(3, status.getChildCount());
                    for (int i = 1; i < status.getChildCount(); i++) assertEquals("宽度足够时所有胶囊保持同行", status.getChildAt(0).getTop(), status.getChildAt(i).getTop());
                }
                int singleRowHeight = status.getHeight();
                if (density.equals("mdpi") && dark) snapshot(ui, composer, "native-mcp-composer-360-dark");
                layout(page, ui.dp(220), ui.dp(800));
                assertTrue("空间不足时自动换行", status.getHeight() > singleRowHeight);
                library.getJSONArray("mcps").getJSONObject(1).put("name", "A very long MCP resource name that must not hide its removal button");
                composer.commands.library("scope", library, NativeLibraryMcps.selection(new JSONArray("['tools','extra']")), true, false,
                        (id, selected) -> { assertEquals("extra", id); assertFalse(selected); writes.incrementAndGet(); }, () -> {});
                layout(page, ui.dp(220), ui.dp(800)); status = composer.commands.libraryStatus;
                for (int i = 0; i < status.getChildCount(); i++) {
                    View child = status.getChildAt(i);
                    assertTrue(child.getLeft() >= status.getPaddingLeft()); assertTrue(child.getRight() <= status.getWidth() - status.getPaddingRight());
                    assertTrue(child.getBottom() <= status.getHeight());
                }
                LinearLayout chip = (LinearLayout) status.getChildAt(2); View remove = chip.getChildAt(1);
                assertEquals(ui.dp(16), remove.getWidth()); assertTrue(remove.getRight() <= chip.getWidth() - chip.getPaddingRight());
                assertTrue(chip.getChildAt(0).getWidth() > 0); assertTrue(status.getBottom() <= composer.input.getTop());
                if (density.equals("mdpi") && !dark) snapshot(ui, composer, "native-mcp-composer-220-light");
                assertTrue(remove.performClick()); assertEquals(1, writes.get());
                composer.commands.library("scope", library, NativeLibraryMcps.selection(new JSONArray("['tools','extra']")), true, true, (id, selected) -> writes.incrementAndGet(), () -> {});
                assertFalse(composer.commands.libraryStatus.getChildAt(0).isEnabled());
                assertFalse(((LinearLayout) composer.commands.libraryStatus.getChildAt(2)).getChildAt(1).isEnabled());
            }
        }
    }

    @Test public void draftPrefixSelectsEmptyMcpsWithoutChangingDraftOrComposerHeight() throws Exception {
        for (boolean explicit : new boolean[] {false, true}) {
            RuntimeEnvironment.setQualifiers("w360dp-h800dp-mdpi");
            try (ActivityController<Activity> controller = Robolectric.buildActivity(Activity.class).setup()) {
                NativeUi ui = new NativeUi(controller.get(), false, "en"); AtomicInteger sends = new AtomicInteger(), writes = new AtomicInteger();
                NativeUi.Composer composer = ui.new Composer("Message", () -> {}, () -> {}, () -> {}, sends::incrementAndGet);
                LinearLayout page = page(controller.get(), ui, composer);
                composer.commands.bind(true, false, false); String draft = "  中文🙂\n/goal 原稿\n末尾 \t"; composer.input.setText(draft); composer.input.setSelection(3, 7);
                Editable document = composer.input.getText(); layout(page, ui.dp(360), ui.dp(800)); int emptyHeight = composer.box.getHeight();
                JSONObject library = new JSONObject("{version:1,mcps:[{id:'tools',kind:'mcp',name:'Tools',enabled:true}],default_mcp_ids:[]}");
                if (explicit) library.put("default_mcp_ids", new JSONArray("['tools']"));
                JSONObject[] selection = {explicit ? NativeLibraryMcps.selection(new JSONArray()) : null};
                java.util.function.BiConsumer<String, Boolean> toggle = new java.util.function.BiConsumer<>() {
                    public void accept(String id, Boolean selected) {
                        writes.incrementAndGet(); selection[0] = NativeLibraryMcps.toggle(NativeLibraryMcps.selected(library, selection[0]), id, selected);
                        composer.commands.library("scope", library, selection[0], true, false, this, () -> {});
                    }
                };
                composer.commands.library("scope", library, selection[0], true, false, toggle, () -> {});
                assertSame("原固定工具栏不增加按钮或包装", composer.box, composer.bottom.getParent()); assertNull(composer.commands.libraryStatus);
                composer.input.requestFocus(); document.insert(0, "/ "); composer.input.setSelection(5, 9); idle();
                assertTrue(composer.commands.menu.isShowing()); NativeSlashCommandMenu root = mcpRoot(composer);
                assertEquals("Select MCPs for this chat", root.detail.getText().toString());
                if (explicit) { key(composer, KeyEvent.KEYCODE_DPAD_DOWN, 0); key(composer, KeyEvent.KEYCODE_TAB, 0); }
                else assertTrue(root.performClick());
                idle(); assertTrue(composer.commands.menu.isShowing()); assertTrue(composer.commands.libraryMenuShowing());
                assertSame(document, composer.input.getText()); assertEquals(draft, document.toString());
                assertEquals(3, composer.input.getSelectionStart()); assertEquals(7, composer.input.getSelectionEnd()); assertEquals(0, writes.get());
                assertFalse(composer.commands.options.get(0).checked); composer.commands.options.get(0).performClick(); idle();
                assertEquals("[\"tools\"]", selection[0].getJSONArray("ids").toString()); assertEquals(1, writes.get());
                assertNotNull(composer.commands.libraryStatus);
                mcpDone(composer).performClick(); idle(); assertFalse(composer.commands.menu.isShowing());
                LinearLayout chip = (LinearLayout) composer.commands.libraryStatus.getChildAt(1); chip.getChildAt(1).performClick(); idle();
                assertEquals("[]", selection[0].getJSONArray("ids").toString()); assertNull(composer.commands.libraryStatus);
                layout(page, ui.dp(360), ui.dp(800)); assertEquals(emptyHeight, composer.box.getHeight());
                assertSame(document, composer.input.getText()); assertEquals(3, composer.input.getSelectionStart()); assertEquals(7, composer.input.getSelectionEnd());
                assertEquals(0, sends.get()); assertEquals(2, writes.get());
            }
        }
    }

    @Test public void draftPrefixHonorsPendingUnavailableAndStaleMcpActions() throws Exception {
        try (ActivityController<Activity> controller = Robolectric.buildActivity(Activity.class).setup()) {
            NativeUi ui = new NativeUi(controller.get(), false, "en"); AtomicInteger writes = new AtomicInteger();
            NativeUi.Composer composer = ui.new Composer("Message", () -> {}, () -> {}, () -> {}, () -> {});
            page(controller.get(), ui, composer);
            JSONObject library = new JSONObject("{version:1,mcps:[{id:'tools',kind:'mcp',name:'Tools',enabled:true}],default_mcp_ids:[]}");
            composer.commands.library("scope", library, null, true, true, (id, selected) -> writes.incrementAndGet(), writes::incrementAndGet);
            open(composer, "/ ordinary draft"); composer.input.setSelection(5); mcpRoot(composer).performClick(); idle();
            assertTrue(composer.commands.libraryMenuShowing()); assertFalse(composer.commands.options.get(0).isEnabled());
            composer.commands.options.get(0).performClick(); assertEquals(0, writes.get()); mcpDone(composer).performClick(); idle();
            composer.commands.library("scope", library, null, true, false, (id, selected) -> writes.incrementAndGet(), writes::incrementAndGet);
            open(composer, "/ ordinary draft"); NativeSlashCommandMenu stale = mcpRoot(composer);
            for (JSONObject unavailable : new JSONObject[] {null, new JSONObject("{version:1,mcps:[],default_mcp_ids:[]}")}) {
                composer.commands.library("scope", unavailable, null, true, false, (id, selected) -> writes.incrementAndGet(), writes::incrementAndGet);
                assertTrue(composer.commands.options.stream().noneMatch(row -> row.title.getText().toString().equals("MCPs")));
                stale.performClick(); idle(); assertFalse(composer.commands.libraryMenuShowing()); assertEquals("/ ordinary draft", composer.input.getText().toString());
            }
            composer.commands.library("scope", library, null, false, false, (id, selected) -> writes.incrementAndGet(), writes::incrementAndGet);
            stale.performClick(); idle(); assertFalse(composer.commands.libraryMenuShowing()); assertEquals("/ ordinary draft", composer.input.getText().toString());
            assertEquals(0, writes.get());
        }
    }

    @Test public void selectedMcpStatusPickerKeepsVoiceRecordingAndPreviewOnClose() throws Exception {
        for (String state : new String[] {"voice", "recording", "preview"}) for (boolean outside : new boolean[] {false, true}) {
            RuntimeEnvironment.setQualifiers("w360dp-h800dp-mdpi");
            try (ActivityController<Activity> controller = Robolectric.buildActivity(Activity.class).setup()) {
                NativeUi ui = new NativeUi(controller.get(), false, "en"); AtomicInteger voiceActions = new AtomicInteger(), sends = new AtomicInteger();
                NativeUi.Composer composer = ui.new Composer("Message", () -> {}, () -> {}, () -> {}, sends::incrementAndGet,
                        voiceActions::incrementAndGet, voiceActions::incrementAndGet, voiceActions::incrementAndGet, voiceActions::incrementAndGet, voiceActions::incrementAndGet);
                LinearLayout page = page(controller.get(), ui, composer); composer.input.setText("retained draft"); composer.input.setSelection(3);
                NativeVoiceRecorder.RecordedVoice clip = state.equals("preview") ? new NativeVoiceRecorder.RecordedVoice(new byte[0], 3000, new int[] {25, 75}, null) : null;
                composer.bindVoice(true, true, state.equals("recording"), clip); composer.input.setEnabled(false);
                composer.voiceBar.updateElapsed(2500); composer.send.setKind(clip == null ? "mic" : "send"); composer.bindVoiceHoldAction();
                composer.commands.bind(true, false, false); layout(page, ui.dp(360), ui.dp(800));
                String timer = composer.voiceBar.timerView.getText().toString();
                JSONObject library = new JSONObject("{version:1,mcps:[{id:'tools',kind:'mcp',name:'Tools',enabled:true}],default_mcp_ids:['tools']}");
                composer.commands.library("scope", library, null, true, false, (id, selected) -> {}, () -> {});
                layout(page, ui.dp(360), ui.dp(800)); int height = composer.box.getHeight();
                composer.commands.libraryStatus.getChildAt(0).performClick(); idle();
                assertTrue(state, composer.commands.menu.isShowing()); assertNotNull(composer.commands.libraryStatus);
                if (outside) composer.commands.menu.dismiss(); else mcpDone(composer).performClick(); idle();
                assertFalse(composer.commands.libraryMenuShowing()); assertFalse(composer.commands.menu.isShowing());
                assertEquals("retained draft", composer.input.getText().toString()); assertEquals(3, composer.input.getSelectionStart());
                assertEquals(View.GONE, composer.input.getVisibility()); assertFalse(composer.input.isEnabled());
                assertEquals(View.VISIBLE, composer.voiceBar.getVisibility()); assertEquals(clip != null, composer.hasVoiceClip);
                assertEquals(state.equals("recording"), ReflectionHelpers.getField(composer, "voiceFinishing"));
                assertSame(clip, ReflectionHelpers.getField(composer.voiceBar, "preview")); assertEquals(timer, composer.voiceBar.timerView.getText().toString());
                assertEquals(clip == null ? "mic" : "send", ReflectionHelpers.getField(composer.send, "kind"));
                layout(page, ui.dp(360), ui.dp(800)); assertEquals(height, composer.box.getHeight());
                assertEquals(0, voiceActions.get()); assertEquals(0, sends.get());
            }
        }
    }

    private NativeSlashCommandMenu mcpRoot(NativeUi.Composer composer) {
        return composer.commands.options.stream().filter(row -> row.title.getText().toString().equals("MCPs")).findFirst().orElseThrow();
    }

    @Test public void draftPrefixQueriesOnlyRootAndLeavesExistingParsingUnchanged() throws Exception {
        java.util.List<NativeSlashCommand> catalog = NativeSlashCommand.catalog(new JSONArray()
                .put(command("goal", "prompt")).put(command("docs", "skill")));
        java.util.List<NativeSlashCommand> root = NativeSlashCommand.suggestions("/", catalog);
        for (String draft : new String[] {"", "普通草稿🙂", "  多行\n/goal arg\n#thread @remote \t", "/ 原稿"}) {
            assertEquals(draft, NativeSlashCommand.draftSuffix("/ " + draft));
            assertEquals(root, NativeSlashCommand.suggestions("/ " + draft, catalog)); assertNull(NativeSlashCommand.parse("/ " + draft));
        }
        for (String text : new String[] {"ordinary draft", " / 原稿", "text / 原稿", "/\t原稿", "/\n原稿", "/　原稿", "/goal arg", "/tmp/file"}) {
            assertNull(text, NativeSlashCommand.draftSuffix(text)); assertNull(text, NativeSlashCommand.suggestions(text, catalog));
        }
        assertNull(NativeSlashCommand.draftSuffix("/原稿")); assertTrue(NativeSlashCommand.suggestions("/原稿", catalog).isEmpty());
        assertEquals("goal", NativeSlashCommand.parse("/goal arg").name); assertEquals("arg", NativeSlashCommand.parse("/goal arg").arguments);
        assertNull(NativeSlashCommand.parse("/tmp/file"));
        try (ActivityController<Activity> controller = Robolectric.buildActivity(Activity.class).setup()) {
            NativeUi ui = new NativeUi(controller.get(), false, "en"); AtomicInteger sends = new AtomicInteger();
            NativeUi.Composer composer = ui.new Composer("Message", () -> {}, () -> {}, () -> {}, sends::incrementAndGet); page(controller.get(), ui, composer);
            composer.commands.clientMenu = new NativeComposerCommands.ClientMenu() {
                public java.util.List<NativeSlashCommand> suggestions(String text) { if (NativeSlashCommand.draftSuffix(text) != null) throw new AssertionError("草稿后缀不能触发远程或 thread 查询"); return null; }
                public void select(NativeSlashCommand command) {} public boolean canBack() { return false; } public boolean back() { return false; } public boolean commandsEnabled() { return true; }
            };
            open(composer, "/ 原稿\n#thread @remote"); key(composer, KeyEvent.KEYCODE_ESCAPE, 0);
            assertEquals("/ 原稿\n#thread @remote", composer.input.getText().toString()); assertFalse(composer.commands.menu.isShowing());
            composer.commands.bind(true, false, false); assertFalse(composer.commands.menu.isShowing()); assertEquals(0, sends.get());
            composer.commands.clientMenu = null;
        }
    }

    @Test public void draftPrefixCompletesCommandsSkillsAndWikiWithoutLosingSuffixOrSelection() throws Exception {
        for (String name : new String[] {"goal", "library:docs-id", "mcps", "wiki"}) for (String draft : new String[] {"", "  原稿🙂\n/goal arg\n尾部 \t"})
            try (ActivityController<Activity> controller = Robolectric.buildActivity(Activity.class).setup()) {
                NativeUi ui = new NativeUi(controller.get(), false, "en"); AtomicInteger sends = new AtomicInteger();
                NativeUi.Composer composer = ui.new Composer("Message", () -> {}, () -> {}, () -> {}, sends::incrementAndGet); page(controller.get(), ui, composer);
                composer.commands.catalog("codex", new JSONArray().put(command(name, name.equals("library:docs-id") || name.equals("mcps") ? "skill" : "prompt").put("displayName", name)));
                open(composer, "/ " + draft); Editable document = composer.input.getText();
                int start = Math.min(5, document.length()), end = Math.min(9, document.length()); composer.input.setSelection(start, end);
                assertEquals(1, composer.commands.options.size());
                if (name.equals("goal")) key(composer, KeyEvent.KEYCODE_TAB, 0); else composer.commands.options.get(0).performClick(); idle();
                String prefix = "/" + name + " "; assertSame(document, composer.input.getText()); assertEquals(prefix + draft, document.toString());
                assertEquals(Math.max(0, start - 2) + prefix.length(), composer.input.getSelectionStart());
                assertEquals(Math.max(0, end - 2) + prefix.length(), composer.input.getSelectionEnd());
                assertFalse(composer.commands.menu.isShowing()); assertEquals(0, sends.get());
            }
    }

    @Test public void draftPrefixCompletionHonorsComposerLengthLimitWithoutLosingDraftOrSelection() throws Exception {
        for (int remaining : new int[] {0, 3, 4})
            try (ActivityController<Activity> controller = Robolectric.buildActivity(Activity.class).setup()) {
                NativeUi ui = new NativeUi(controller.get(), false, "en"); AtomicInteger sends = new AtomicInteger();
                NativeUi.Composer composer = ui.new Composer("Message", () -> {}, () -> {}, () -> {}, sends::incrementAndGet); page(controller.get(), ui, composer);
                assertEquals(131072, ((android.text.InputFilter.LengthFilter) composer.input.getFilters()[0]).getMax());
                String tail = "  中文🙂\n尾部 \t", draft = "x".repeat(131072 - 2 - remaining - tail.length()) + tail;
                open(composer, "/ " + draft); Editable document = composer.input.getText();
                int start = document.length() - 5, end = document.length(); composer.input.setSelection(start, end);
                if (remaining == 3) composer.commands.options.get(0).performClick();
                else key(composer, remaining == 0 ? KeyEvent.KEYCODE_TAB : KeyEvent.KEYCODE_ENTER, 0);
                idle(); boolean fits = remaining == 4;
                assertSame(document, composer.input.getText()); assertEquals(fits ? "/goal " + draft : "/ " + draft, document.toString());
                assertEquals(start + (fits ? 4 : 0), composer.input.getSelectionStart());
                assertEquals(end + (fits ? 4 : 0), composer.input.getSelectionEnd());
                assertEquals(!fits, composer.commands.menu.isShowing()); assertTrue(composer.input.hasFocus()); assertEquals(0, sends.get());
            }
    }

    @Test public void draftPrefixCompletionHonorsInstalledLengthFilterForLongSkillNames() throws Exception {
        String name = "library:docs-id", prefix = "/" + name + " ", draft = "原稿🙂\n尾部 \t";
        for (int limit : new int[] {prefix.length() - 1, prefix.length() + draft.length() - 1, prefix.length() + draft.length()})
            try (ActivityController<Activity> controller = Robolectric.buildActivity(Activity.class).setup()) {
                NativeUi ui = new NativeUi(controller.get(), false, "en");
                NativeUi.Composer composer = ui.new Composer("Message", () -> {}, () -> {}, () -> {}, () -> {}); page(controller.get(), ui, composer);
                composer.input.setFilters(new android.text.InputFilter[] {new android.text.InputFilter.LengthFilter(limit)});
                composer.commands.catalog("codex", new JSONArray().put(command(name, "skill")));
                open(composer, "/ " + draft); Editable document = composer.input.getText(); composer.input.setSelection(1, document.length());
                composer.commands.options.get(0).performClick(); idle(); boolean fits = limit == prefix.length() + draft.length();
                assertSame(document, composer.input.getText()); assertEquals(fits ? prefix + draft : "/ " + draft, document.toString());
                assertEquals(fits ? prefix.length() : 1, composer.input.getSelectionStart());
                assertEquals(document.length(), composer.input.getSelectionEnd()); assertEquals(!fits, composer.commands.menu.isShowing());
            }
    }

    @Test public void draftPrefixMcpRemovalStillWorksAtInstalledLengthLimit() throws Exception {
        try (ActivityController<Activity> controller = Robolectric.buildActivity(Activity.class).setup()) {
            NativeUi ui = new NativeUi(controller.get(), false, "en");
            NativeUi.Composer composer = ui.new Composer("Message", () -> {}, () -> {}, () -> {}, () -> {}); page(controller.get(), ui, composer);
            String draft = "原稿🙂\n \t";
            composer.input.setFilters(new android.text.InputFilter[] {new android.text.InputFilter.LengthFilter(draft.length() + 2)});
            composer.commands.library("scope", new JSONObject("{version:1,mcps:[{id:'tools',kind:'mcp',name:'Tools',enabled:true}],default_mcp_ids:[]}"), null, true, false, (id, selected) -> {}, () -> {});
            open(composer, "/ " + draft); Editable document = composer.input.getText(); composer.input.setSelection(1, document.length());
            mcpRoot(composer).performClick(); idle();
            assertSame(document, composer.input.getText()); assertEquals(draft, document.toString());
            assertEquals(0, composer.input.getSelectionStart()); assertEquals(draft.length(), composer.input.getSelectionEnd());
            assertTrue(composer.commands.libraryMenuShowing()); assertTrue(composer.commands.menu.isShowing());
            mcpDone(composer).performClick(); idle(); assertEquals(draft, document.toString());
        }
    }

    @Test public void draftPrefixMcpPreservesMultilineSuffixAndAdjustedSelectionOnEveryClosePath() throws Exception {
        for (String close : new String[] {"back", "escape", "done", "outside", "blur"}) for (int[] selection : new int[][] {{0, 1}, {5, 9}})
            try (ActivityController<Activity> controller = Robolectric.buildActivity(Activity.class).setup()) {
                NativeUi ui = new NativeUi(controller.get(), false, "en"); AtomicInteger sends = new AtomicInteger();
                NativeUi.Composer composer = ui.new Composer("Message", () -> {}, () -> {}, () -> {}, sends::incrementAndGet); LinearLayout page = page(controller.get(), ui, composer);
                JSONObject library = new JSONObject("{version:1,mcps:[{id:'tools',kind:'mcp',name:'Tools',enabled:true}],default_mcp_ids:[]}");
                composer.commands.library("scope", library, null, true, false, (id, selected) -> {}, () -> {});
                String draft = "  原稿🙂\n/goal arg\n#thread @remote \t"; open(composer, "/ " + draft); Editable document = composer.input.getText();
                composer.input.setSelection(selection[0], selection[1]); mcpRoot(composer).performClick(); idle();
                assertTrue(composer.commands.libraryMenuShowing()); assertSame(document, composer.input.getText()); assertEquals(draft, document.toString());
                if (close.equals("back")) key(composer, KeyEvent.KEYCODE_DPAD_LEFT, 0);
                else if (close.equals("escape")) key(composer, KeyEvent.KEYCODE_ESCAPE, 0);
                else if (close.equals("done")) { mcpDone(composer).performClick(); idle(); }
                else if (close.equals("outside")) { composer.commands.menu.dismiss(); idle(); }
                else { page.requestFocus(); idle(); }
                assertFalse(close, composer.commands.libraryMenuShowing()); assertFalse(close, composer.commands.menu.isShowing());
                assertEquals(draft, document.toString()); assertEquals(Math.max(0, selection[0] - 2), composer.input.getSelectionStart());
                assertEquals(Math.max(0, selection[1] - 2), composer.input.getSelectionEnd()); assertEquals(0, sends.get());
            }
    }

    private NativeSlashCommandMenu mcpDone(NativeUi.Composer composer) {
        for (int i = 0; i < composer.commands.menu.content.getChildCount(); i++) {
            View child = composer.commands.menu.content.getChildAt(i);
            if (child instanceof NativeSlashCommandMenu row && row.title.getText().toString().equals("Done")) return row;
        }
        throw new AssertionError("MCP 完成按钮不存在");
    }

    @Test public void mcpSlashEntrySearchAndDismissalMatchWebWithoutSubmitting() throws Exception {
        for (String close : new String[] {"back", "escape", "done", "outside", "blur"})
            try (ActivityController<Activity> controller = Robolectric.buildActivity(Activity.class).setup()) {
                NativeUi ui = new NativeUi(controller.get(), false, "en"); AtomicInteger sends = new AtomicInteger(), writes = new AtomicInteger();
                NativeUi.Composer composer = ui.new Composer("Message", () -> {}, () -> {}, () -> {}, sends::incrementAndGet);
                LinearLayout page = page(controller.get(), ui, composer);
                JSONObject library = new JSONObject("{version:1,mcps:[{id:'default',kind:'mcp',name:'Default',enabled:true},{id:'extra',kind:'mcp',name:'Extra',enabled:true}],default_mcp_ids:['default']}");
                JSONObject[] selection = {null};
                java.util.function.BiConsumer<String, Boolean> toggle = new java.util.function.BiConsumer<>() {
                    public void accept(String id, Boolean selected) {
                        writes.incrementAndGet(); selection[0] = NativeLibraryMcps.toggle(NativeLibraryMcps.selected(library, selection[0]), id, selected);
                        composer.commands.library("scope", library, selection[0], true, false, this, () -> {});
                    }
                };
                composer.commands.library("scope", library, null, true, false, toggle, () -> writes.addAndGet(100));
                open(composer, "/MCP"); key(composer, KeyEvent.KEYCODE_DPAD_RIGHT, 0);
                assertEquals("/", composer.input.getText().toString()); assertEquals(1, composer.input.getSelectionStart());
                assertTrue(composer.commands.libraryMenuShowing()); assertEquals(3, composer.commands.options.size());
                key(composer, KeyEvent.KEYCODE_ENTER, KeyEvent.META_CTRL_ON);
                key(composer, KeyEvent.KEYCODE_ENTER, KeyEvent.META_ALT_ON);
                assertEquals(0, sends.get()); assertTrue(composer.commands.menu.isShowing());
                composer.input.setText("/no matching resource"); idle();
                assertEquals(1, composer.commands.options.size());
                key(composer, KeyEvent.KEYCODE_ENTER, 0); key(composer, KeyEvent.KEYCODE_TAB, 0);
                assertEquals("/no matching resource", composer.input.getText().toString());
                assertEquals(0, sends.get()); assertEquals(0, writes.get());
                composer.input.setText("/ EXTRA "); idle();
                assertEquals(2, composer.commands.options.size()); assertEquals("Extra", composer.commands.options.get(0).title.getText().toString());
                composer.commands.options.get(0).performClick(); idle();
                assertEquals("/ EXTRA ", composer.input.getText().toString()); assertTrue(composer.commands.options.get(0).checked);
                assertEquals(1, writes.get()); assertEquals("[\"default\",\"extra\"]", selection[0].getJSONArray("ids").toString());
                if (close.equals("back")) key(composer, KeyEvent.KEYCODE_DPAD_LEFT, 0);
                else if (close.equals("escape")) key(composer, KeyEvent.KEYCODE_ESCAPE, 0);
                else if (close.equals("done")) { mcpDone(composer).performClick(); idle(); }
                else if (close.equals("outside")) { composer.commands.menu.dismiss(); idle(); }
                else { page.requestFocus(); idle(); }
                assertFalse(close, composer.commands.libraryMenuShowing());
                assertEquals(close, close.equals("back") ? "/" : "", composer.input.getText().toString());
                assertEquals(close, close.equals("back"), composer.commands.menu.isShowing());
                if (close.equals("back")) assertTrue(composer.commands.options.stream().anyMatch(row -> row.title.getText().toString().equals("MCPs")));
                composer.commands.bind(true, false, false); idle();
                assertEquals(close, close.equals("back"), composer.commands.menu.isShowing());
                assertEquals(0, sends.get()); assertEquals(1, writes.get());
            }
    }

    @Test public void mcpStatusEntryKeepsOrdinaryDraftAndCursorOnEveryClosePath() throws Exception {
        for (boolean empty : new boolean[] {false, true}) for (String close : new String[] {"back", "escape", "done", "outside", "blur"})
            try (ActivityController<Activity> controller = Robolectric.buildActivity(Activity.class).setup()) {
                NativeUi ui = new NativeUi(controller.get(), false, "en"); AtomicInteger sends = new AtomicInteger();
                NativeUi.Composer composer = ui.new Composer("Message", () -> {}, () -> {}, () -> {}, sends::incrementAndGet);
                LinearLayout page = page(controller.get(), ui, composer);
                JSONObject library = new JSONObject("{version:1,mcps:[{id:'tools',kind:'mcp',name:'Tools',enabled:true}],default_mcp_ids:['tools']}");
                if (empty) library.put("default_mcp_ids", new JSONArray());
                composer.commands.library("scope", library, null, true, false, (id, selected) -> {}, () -> {});
                composer.commands.bind(true, false, true); composer.input.setText("ordinary draft"); composer.input.setSelection(3);
                if (empty) composer.commands.openLibrary();
                else composer.commands.libraryStatus.getChildAt(0).performClick();
                idle(); assertTrue(composer.commands.menu.isShowing());
                if (close.equals("back")) key(composer, KeyEvent.KEYCODE_DPAD_LEFT, 0);
                else if (close.equals("escape")) key(composer, KeyEvent.KEYCODE_ESCAPE, 0);
                else if (close.equals("done")) { mcpDone(composer).performClick(); idle(); }
                else if (close.equals("outside")) { composer.commands.menu.dismiss(); idle(); }
                else { page.requestFocus(); idle(); }
                assertEquals(close, "ordinary draft", composer.input.getText().toString()); assertEquals(close, 3, composer.input.getSelectionStart());
                assertFalse(composer.commands.libraryMenuShowing()); assertFalse(composer.commands.menu.isShowing()); assertEquals(0, sends.get());
            }
    }

    @Test public void selectedUnavailableMcpCanBeRemovedButCannotBeAddedAndPendingDisablesWrites() throws Exception {
        try (ActivityController<Activity> controller = Robolectric.buildActivity(Activity.class).setup()) {
            NativeUi ui = new NativeUi(controller.get(), false, "en"); NativeUi.Composer composer = ui.new Composer("Message", () -> {}, () -> {}, () -> {}, () -> {});
            page(controller.get(), ui, composer);
            JSONObject library = new JSONObject("{version:1,mcps:[{id:'off',kind:'mcp',name:'Off',enabled:false}],default_mcp_ids:[]}");
            JSONObject selection = NativeLibraryMcps.selection(new JSONArray("['missing','off']")); AtomicInteger writes = new AtomicInteger();
            composer.commands.library("scope", library, selection, true, false, (id, selected) -> { assertFalse(selected); writes.incrementAndGet(); }, () -> {});
            composer.commands.bind(true, false, true); composer.commands.openLibrary(); idle();
            assertTrue(composer.commands.options.get(0).isEnabled()); assertTrue(composer.commands.options.get(1).isEnabled());
            assertEquals("Unavailable", composer.commands.options.get(1).detail.getText().toString());
            composer.commands.options.get(1).performClick(); assertEquals(1, writes.get());
            composer.commands.library("scope", library, selection, true, true, (id, selected) -> writes.incrementAndGet(), () -> {});
            assertFalse(composer.commands.options.get(0).isEnabled()); composer.commands.options.get(0).performClick(); assertEquals(1, writes.get());
            composer.commands.library("scope", library, null, true, false, (id, selected) -> writes.incrementAndGet(), () -> {});
            assertFalse(composer.commands.options.get(0).isEnabled()); assertEquals(2, composer.commands.options.size());
        }
    }

    @Test public void runningSlashMenusKeepFullCatalogAndPrefixDraftSelection() throws Exception {
        for (boolean withMcps : new boolean[] {false, true}) try (ActivityController<Activity> controller = Robolectric.buildActivity(Activity.class).setup()) {
            NativeUi ui = new NativeUi(controller.get(), false, "en"); AtomicInteger sends = new AtomicInteger();
            NativeUi.Composer composer = ui.new Composer("Message", () -> {}, () -> {}, () -> {}, sends::incrementAndGet);
            page(controller.get(), ui, composer);
            composer.commands.catalog("codex", NativeWikiCommands.catalog(new JSONArray().put(command("goal", "prompt"))
                    .put(command("docs", "skill").put("displayName", "Docs")).put(command("mcps", "skill").put("displayName", "Native MCP skill"))));
            if (withMcps) composer.commands.library("scope", new JSONObject("{version:1,mcps:[{id:'tools',kind:'mcp',name:'Tools',enabled:true}],default_mcp_ids:['tools']}"), null, true, false, (id, selected) -> {}, () -> {});
            open(composer, "/"); composer.commands.bind(true, false, true);
            assertTrue(composer.commands.menu.isShowing()); assertEquals(withMcps ? 5 : 4, composer.commands.options.size());
            for (String title : new String[] {"Goal", "Docs", "Wiki", "Native MCP skill"})
                assertTrue(title, composer.commands.options.stream().anyMatch(row -> row.title.getText().toString().equals(title)));
            composer.input.setText("/wiki "); idle(); assertTrue(composer.commands.menu.isShowing()); assertEquals(6, composer.commands.options.size());
            composer.input.setText("/ 原稿🙂\n尾部"); composer.input.setSelection(5, 9); Editable document = composer.input.getText();
            composer.commands.options.stream().filter(row -> row.title.getText().toString().equals("Docs")).findFirst().orElseThrow().performClick();
            assertSame(document, composer.input.getText()); assertEquals("/docs 原稿🙂\n尾部", document.toString());
            assertEquals(9, composer.input.getSelectionStart()); assertEquals(13, composer.input.getSelectionEnd()); assertEquals(0, sends.get());
            if (withMcps) {
                composer.input.setText("/ 原稿🙂\n尾部"); composer.input.setSelection(5, 9); document = composer.input.getText(); mcpRoot(composer).performClick(); idle();
                assertTrue(composer.commands.libraryMenuShowing()); assertEquals("原稿🙂\n尾部", document.toString());
                assertEquals(3, composer.input.getSelectionStart()); assertEquals(7, composer.input.getSelectionEnd());
                assertEquals("MCP 子菜单不添加下一轮生效提示", composer.commands.options.size() + 2, composer.commands.menu.content.getChildCount());
                composer.commands.bind(true, false, true); assertTrue(composer.commands.menu.isShowing()); assertEquals(0, sends.get());
            }
        }
    }

    @Test public void runningThreadMenuKeepsCursorTriggerSelectionAndReadOnlyPostingGuards() throws Exception {
        try (ActivityController<Activity> controller = Robolectric.buildActivity(Activity.class).setup()) {
            NativeUi ui = new NativeUi(controller.get(), false, "en"); AtomicInteger sends = new AtomicInteger(), queries = new AtomicInteger();
            NativeUi.Composer composer = ui.new Composer("Message", () -> {}, () -> {}, () -> {}, sends::incrementAndGet); page(controller.get(), ui, composer);
            java.util.List<JSONObject> selected = new java.util.ArrayList<>();
            JSONObject result = new JSONObject("{items:[{id:'thread',number:12,title:'Thread'}]}");
            NativeKanbanMentions mentions = new NativeKanbanMentions(ui, composer, (path, done) -> {
                queries.incrementAndGet(); done.done(result, null);
            }, null);
            composer.commands.clientMenu = mentions; mentions.bind("scope", "project", true, selected, new java.util.ArrayList<>());
            composer.commands.bind(true, false, true); composer.input.requestFocus(); composer.input.setText("原稿 #1 尾部"); composer.input.setSelection(5); idle();
            assertTrue(composer.commands.menu.isShowing()); assertEquals("#12 Thread", composer.commands.options.get(0).title.getText().toString());
            assertEquals(1, queries.get()); key(composer, KeyEvent.KEYCODE_TAB, 0);
            assertEquals("原稿 #12  尾部", composer.input.getText().toString()); assertEquals(7, composer.input.getSelectionStart());
            assertEquals("thread", selected.get(0).getString("id")); assertEquals(0, sends.get());
            composer.input.setText("原稿 #1 尾部"); composer.input.setSelection(composer.input.length()); idle(); assertFalse("光标不在引用处不触发菜单", composer.commands.menu.isShowing());
            composer.input.setSelection(5); idle(); assertTrue(composer.commands.menu.isShowing());
            composer.commands.bind(true, true, true); assertFalse("提交中不显示菜单", composer.commands.menu.isShowing());
            composer.commands.bind(false, false, true); assertFalse("只读状态不显示菜单", composer.commands.menu.isShowing());
        }
    }

    @Test public void wikiHasSixActionsAboveSkillsAndSelectionNeverSubmits() {
        RuntimeEnvironment.setQualifiers("w360dp-h800dp-mdpi");
        for (String backend : new String[]{"codex", "deepseek-harness"}) try (ActivityController<Activity> controller = Robolectric.buildActivity(Activity.class).setup()) {
            NativeUi ui = new NativeUi(controller.get(), false);
            AtomicInteger submits = new AtomicInteger();
            NativeUi.Composer composer = ui.new Composer("Message", () -> {}, () -> {}, () -> {}, submits::incrementAndGet);
            page(controller.get(), ui, composer);
            composer.commands.catalog(backend, NativeWikiCommands.catalog(new JSONArray().put(command("docs", "skill")).put(command("Wiki", "skill"))));
            composer.commands.prepareAgent(true, false, () -> fail("Wiki submenu must not prepare the native catalog"));
            open(composer, "/");
            assertEquals("Wiki", composer.commands.options.get(0).title.getText().toString());
            key(composer, KeyEvent.KEYCODE_DPAD_RIGHT, 0);
            assertEquals("/wiki ", composer.input.getText().toString());
            assertEquals(6, composer.commands.options.size());
            assertNull(composer.commands.prepareRow);
            String[] labels = {"Create Wiki", "Update Wiki", "Revise Wiki", "Regenerate Wiki", "Ask Wiki", "Assess changes"};
            for (int i = 0; i < labels.length; i++) assertEquals(labels[i], composer.commands.options.get(i).title.getText().toString());
            assertEquals("Revision results and summaries are visible to project members", composer.commands.options.get(2).detail.getText().toString());
            assertEquals("修订结果和摘要对项目成员可见", NativeText.translate("Revision results and summaries are visible to project members", "zh-CN"));
            key(composer, KeyEvent.KEYCODE_DPAD_LEFT, 0);
            assertEquals("/", composer.input.getText().toString());
            key(composer, KeyEvent.KEYCODE_ENTER, 0);
            key(composer, KeyEvent.KEYCODE_DPAD_DOWN, 0);
            key(composer, KeyEvent.KEYCODE_ENTER, 0);
            assertEquals("/wiki update ", composer.input.getText().toString());
            assertFalse(composer.commands.menu.isShowing());
            open(composer, "/wiki revi");
            assertEquals(1, composer.commands.options.size());
            key(composer, KeyEvent.KEYCODE_TAB, 0);
            assertEquals("/wiki revise ", composer.input.getText().toString());
            open(composer, "/Wiki\u3000as");
            assertEquals(2, composer.commands.options.size());
            key(composer, KeyEvent.KEYCODE_TAB, 0);
            assertEquals("/wiki ask ", composer.input.getText().toString());
            assertEquals(0, submits.get());
            assertEquals("创建 Wiki", NativeText.translate("Create Wiki", "zh-CN"));
            assertEquals("修订 Wiki", NativeText.translate("Revise Wiki", "zh-CN"));
            assertEquals("Describe how to revise the Wiki", NativeWikiCommands.error("/wiki revise\n\t"));
            assertEquals("", NativeWikiCommands.error("/wiki revise\u3000补充 Android 入口"));
            assertEquals("Enter a question for Wiki", NativeWikiCommands.error("/wiki ask\u3000"));
            assertEquals("Describe the change to assess", NativeWikiCommands.error("/wiki assess\n\t"));
            assertEquals("", NativeWikiCommands.error("/Wiki ask\u3000如何创建项目？"));
        }
    }

    @Test public void suggestionsKeepTheEditorAndImeFocusAndHonorWebKeyboardRules() {
        RuntimeEnvironment.setQualifiers("w360dp-h800dp-mdpi");
        try (ActivityController<Activity> controller = Robolectric.buildActivity(Activity.class).setup()) {
            NativeUi ui = new NativeUi(controller.get(), false);
            AtomicInteger submits = new AtomicInteger();
            NativeUi.Composer composer = ui.new Composer("Message", () -> {}, () -> {}, () -> {}, submits::incrementAndGet);
            page(controller.get(), ui, composer);
            for (String value : new String[] {"/", "/g", "/go", "/goa", "/goal"}) {
                open(composer, value);
                PopupWindow popup = ReflectionHelpers.getField(composer.commands.menu, "window");
                assertFalse(popup.isFocusable()); assertEquals(PopupWindow.INPUT_METHOD_NEEDED, popup.getInputMethodMode());
                assertTrue(composer.input.hasFocus());
                key(composer, KeyEvent.KEYCODE_DPAD_DOWN, 0); key(composer, KeyEvent.KEYCODE_DPAD_UP, 0);
                assertEquals(value, composer.input.getText().toString());
                key(composer, KeyEvent.KEYCODE_TAB, 0);
                assertEquals("/goal ", composer.input.getText().toString());
                assertEquals(6, composer.input.getSelectionStart()); assertTrue(composer.input.hasFocus());
                assertFalse(composer.commands.menu.isShowing());
            }
            open(composer, "/go"); key(composer, KeyEvent.KEYCODE_ENTER, 0);
            assertEquals("/goal ", composer.input.getText().toString()); assertEquals(0, submits.get());
            open(composer, "/go");
            composer.input.setSelection(composer.input.length());
            composer.input.dispatchKeyEvent(new KeyEvent(0, 0, KeyEvent.ACTION_DOWN, KeyEvent.KEYCODE_ENTER, 0, KeyEvent.META_SHIFT_ON));
            composer.input.dispatchKeyEvent(new KeyEvent(0, 0, KeyEvent.ACTION_UP, KeyEvent.KEYCODE_ENTER, 0, KeyEvent.META_SHIFT_ON));
            assertEquals("/go\n", composer.input.getText().toString()); assertEquals(0, submits.get());
            open(composer, "/go"); key(composer, KeyEvent.KEYCODE_ESCAPE, 0);
            assertFalse(composer.commands.menu.isShowing()); composer.commands.bind(true, false, false);
            assertFalse("Rebinding must not undo Escape", composer.commands.menu.isShowing());
            composer.input.setText("/g"); idle(); assertTrue(composer.commands.menu.isShowing());
            composer.commands.options.get(0).performClick(); assertEquals("/goal ", composer.input.getText().toString());
            assertTrue(composer.input.hasFocus()); assertFalse(composer.commands.menu.isShowing());
            composer.input.setText("ordinary draft"); key(composer, KeyEvent.KEYCODE_ENTER, KeyEvent.META_META_ON);
            key(composer, KeyEvent.KEYCODE_ENTER, KeyEvent.META_ALT_ON); assertEquals(2, submits.get());
            composer.commands.bind(true, false, true); key(composer, KeyEvent.KEYCODE_ENTER, KeyEvent.META_META_ON);
            composer.commands.bind(true, true, false); key(composer, KeyEvent.KEYCODE_ENTER, KeyEvent.META_ALT_ON);
            composer.commands.bind(false, false, false); key(composer, KeyEvent.KEYCODE_ENTER, KeyEvent.META_META_ON);
            assertEquals("Keyboard send cannot stop a turn or bypass writable/posting state", 2, submits.get());
            // While a turn runs, Alt+Enter queues the draft and Cmd/Ctrl+Enter steers it into the turn.
            AtomicInteger queued = new AtomicInteger(), steered = new AtomicInteger();
            composer.commands.queue = queued::incrementAndGet; composer.commands.steer = steered::incrementAndGet;
            composer.commands.bind(true, false, true);
            key(composer, KeyEvent.KEYCODE_ENTER, KeyEvent.META_ALT_ON); assertEquals(1, queued.get()); assertEquals(0, steered.get());
            key(composer, KeyEvent.KEYCODE_ENTER, KeyEvent.META_META_ON); key(composer, KeyEvent.KEYCODE_ENTER, KeyEvent.META_CTRL_ON);
            assertEquals(1, queued.get()); assertEquals(2, steered.get()); assertEquals(2, submits.get());
            // A hardware Enter sends; the touch keyboard's Enter stays a line break, as does Shift+Enter.
            composer.commands.bind(true, false, false);
            KeyEvent hardware = new KeyEvent(0, 0, KeyEvent.ACTION_DOWN, KeyEvent.KEYCODE_ENTER, 0, 0, 7, 0);
            assertTrue(composer.input.dispatchKeyEvent(hardware));
            composer.input.dispatchKeyEvent(KeyEvent.changeAction(hardware, KeyEvent.ACTION_UP)); idle();
            assertEquals(3, submits.get()); assertEquals("ordinary draft", composer.input.getText().toString());
        }
    }

    @Test public void suggestionsAreExactAndCompositionOrLifecycleCannotSubmitOrLeaveAPopup() {
        RuntimeEnvironment.setQualifiers("w360dp-h800dp-mdpi");
        try (ActivityController<Activity> controller = Robolectric.buildActivity(Activity.class).setup()) {
            NativeUi ui = new NativeUi(controller.get(), false); AtomicInteger submits = new AtomicInteger();
            NativeUi.Composer composer = ui.new Composer("Message", () -> {}, () -> {}, () -> {}, submits::incrementAndGet);
            LinearLayout page = page(controller.get(), ui, composer);
            open(composer, "/go");
            for (String value : new String[] {" /go", "/go ", "/go\n", "text /go", "/tmp/file"}) {
                composer.input.setText(value); idle(); assertFalse(composer.commands.menu.isShowing());
            }
            open(composer, "/go");
            android.view.inputmethod.InputConnection connection = composer.input.onCreateInputConnection(new android.view.inputmethod.EditorInfo());
            connection.setComposingRegion(0, 3);
            assertTrue(BaseInputConnection.getComposingSpanStart(composer.input.getText()) >= 0);
            Object listeners = ReflectionHelpers.getField(composer.input, "mListenerInfo");
            View.OnKeyListener listener = ReflectionHelpers.getField(listeners, "mOnKeyListener");
            for (int key : new int[] {KeyEvent.KEYCODE_ENTER, KeyEvent.KEYCODE_TAB, KeyEvent.KEYCODE_ESCAPE})
                assertFalse(listener.onKey(composer.input, key, new KeyEvent(0, 0, KeyEvent.ACTION_DOWN, key, 0, KeyEvent.META_META_ON)));
            assertEquals("/go", composer.input.getText().toString()); assertEquals(0, submits.get());
            BaseInputConnection.removeComposingSpans((Spannable) composer.input.getText());
            composer.commands.bind(true, true, false); assertFalse(composer.commands.menu.isShowing());
            composer.commands.bind(true, false, true); assertTrue("运行中保留完整 slash 菜单", composer.commands.menu.isShowing());
            composer.commands.bind(false, false, false); assertFalse(composer.commands.menu.isShowing());
            open(composer, "/go"); page.requestFocus(); idle(); assertFalse(composer.commands.menu.isShowing());
            open(composer, "/go");
            NativePopover other = NativePopover.model(ui); other.content.addView(ui.text("Other menu", 12, ui.text));
            other.show(composer.model, true); assertFalse(composer.commands.menu.isShowing()); other.dismiss();
            composer.input.setText("/g"); idle(); assertTrue(composer.commands.menu.isShowing());
            page.removeView(composer); idle(); assertFalse(composer.commands.menu.isShowing()); assertNull(ui.activePopover);
        }
    }

    @Test public void hintsNoticesAndErrorsRetainSharedTranslationsSelectionScrollingAndDismissal() {
        RuntimeEnvironment.setQualifiers("w360dp-h800dp-mdpi");
        try (ActivityController<Activity> controller = Robolectric.buildActivity(Activity.class).setup()) {
            for (String locale : new String[] {"en", "zh-CN", "ja"}) {
                NativeUi ui = new NativeUi(controller.get(), false, locale); ui.cjkFonts = NativeCjkFallbackTest.runtimeFonts();
                NativeUi.Composer composer = ui.new Composer("Message", () -> {}, () -> {}, () -> {}, () -> {});
                LinearLayout page = page(controller.get(), ui, composer);
                open(composer, "/go");
                composer.input.setText("/goal fix tests");
                assertEquals(View.VISIBLE, composer.commands.hint.getVisibility());
                assertEquals(ui.t("/goal <condition> · /goal to view · /goal clear to remove"), composer.commands.hint.getText().toString());
                assertEquals(ui.t("Set a goal to keep pursuing"), composer.commands.options.get(0).detail.getText().toString());
                assertNotNull(composer.commands.options.get(0).symbol.getDrawable());
                assertTrue(composer.commands.options.get(0).createAccessibilityNodeInfo().isSelected());
                AtomicInteger dismissals = new AtomicInteger();
                String result = String.join("\n", java.util.Collections.nCopies(24, "Keep the original native session."));
                composer.commands.notice(result, dismissals::incrementAndGet);
                composer.commands.error(ui.t("Goal commands do not accept attachments"), () -> {});
                layout(page, 360, 800);
                assertEquals(ui.dp(180), composer.commands.notice.getHeight());
                assertTrue(composer.commands.notice.text.isTextSelectable());
                assertTrue(composer.commands.notice.row.getHeight() > composer.commands.notice.getHeight());
                assertEquals(ui.t("Dismiss"), composer.commands.notice.close.getContentDescription());
                composer.commands.notice.close.performClick(); assertEquals(1, dismissals.get());
                assertEquals(View.ACCESSIBILITY_LIVE_REGION_ASSERTIVE, composer.commands.error.getAccessibilityLiveRegion());
                composer.commands.notice("", () -> {}); composer.commands.error("", () -> {});
                assertNull(composer.commands.notice); assertNull(composer.commands.error);
                assertSame(composer.box, composer.getChildAt(0));
                composer.input.setText("ordinary draft"); assertEquals(View.GONE, composer.commands.hint.getVisibility());
            }
        }
    }

    @Test public void catalogSearchGroupsSkillsSupportsAliasesAndKeyboardSelectionWithoutMovingFocus() throws Exception {
        RuntimeEnvironment.setQualifiers("w360dp-h800dp-mdpi");
        try (ActivityController<Activity> controller = Robolectric.buildActivity(Activity.class).setup()) {
            NativeUi ui = new NativeUi(controller.get(), false);
            NativeUi.Composer composer = ui.new Composer("Message", () -> {}, () -> {}, () -> {}, () -> {});
            page(controller.get(), ui, composer);
            JSONArray catalog = new JSONArray("[{name:'goal',kind:'prompt',description:'Set a goal'},{name:'code-review',kind:'prompt',aliases:['review'],description:'Inspect changes'},"
                    + "{name:'repo:check',displayName:'Project check',kind:'skill',description:'Verify tests',scope:'repo',pluginId:'checks'}]");
            composer.commands.catalog("claude", catalog); open(composer, "/");
            assertEquals(3, composer.commands.options.size());
            assertEquals("Code review", composer.commands.options.get(0).title.getText().toString());
            assertEquals("Project check", composer.commands.options.get(2).title.getText().toString());
            assertEquals("Project · From checks", composer.commands.options.get(2).source.getText().toString());
            key(composer, KeyEvent.KEYCODE_DPAD_UP, 0); assertTrue(composer.commands.options.get(2).isSelected());
            composer.input.setText("ordinary text"); open(composer, "/");
            assertTrue(composer.commands.options.get(0).isSelected()); assertFalse(composer.commands.options.get(2).isSelected());
            key(composer, KeyEvent.KEYCODE_DPAD_UP, 0);
            assertTrue(composer.input.hasFocus()); key(composer, KeyEvent.KEYCODE_ENTER, 0);
            assertEquals("/repo:check ", composer.input.getText().toString());
            open(composer, "/rev"); assertEquals(1, composer.commands.options.size()); key(composer, KeyEvent.KEYCODE_TAB, 0);
            assertEquals("/code-review ", composer.input.getText().toString());
            open(composer, "/verify"); assertEquals(1, composer.commands.options.size());
            assertEquals("Project check", composer.commands.options.get(0).title.getText().toString());
            open(composer, "/missing"); assertTrue(composer.commands.options.isEmpty());
            assertEquals("No matching agent commands", ((TextView) composer.commands.menu.content.getChildAt(0)).getText().toString());
            composer.commands.catalog("codex", new JSONArray("[{name:'plan',kind:'control'}]")); open(composer, "/");
            assertEquals(1, composer.commands.options.size()); assertEquals("Plan mode", composer.commands.options.get(0).title.getText().toString());
            assertTrue(composer.input.hasFocus());
        }
    }

    @Test public void parsingSearchAndAliasResolutionFollowActualWebBehavior() throws Exception {
        JSONObject fixture;
        try (java.io.InputStream input = getClass().getResourceAsStream("/web-behavior.json")) {
            fixture = new JSONObject(new String(input.readAllBytes(), StandardCharsets.UTF_8));
        }
        java.util.List<NativeSlashCommand> catalog = NativeSlashCommand.catalog(fixture.getJSONArray("commandCatalog"));
        JSONArray cases = fixture.getJSONArray("agentCommandCases");
        for (int i = 0; i < cases.length(); i++) {
            JSONObject sample = cases.getJSONObject(i); String text = sample.getString("text");
            NativeSlashCommand.Input parsed = NativeSlashCommand.parse(text);
            if (sample.isNull("parsed")) assertNull(text, parsed);
            else {
                assertNotNull(text, parsed); assertEquals(text, sample.getJSONObject("parsed").getString("name"), parsed.name);
                assertEquals(text, sample.getJSONObject("parsed").getString("arguments"), parsed.arguments);
            }
            java.util.List<NativeSlashCommand> suggestions = NativeSlashCommand.suggestions(text, catalog);
            if (sample.isNull("suggestions")) assertNull(text, suggestions);
            else {
                assertNotNull(text, suggestions); JSONArray actual = new JSONArray();
                for (NativeSlashCommand command : suggestions) actual.put(command.name);
                assertEquals(text, sample.getJSONArray("suggestions").toString(), actual.toString());
            }
            NativeSlashCommand found = NativeSlashCommand.find(catalog, parsed == null ? "" : parsed.name);
            assertEquals(text, sample.isNull("resolved") ? null : sample.getString("resolved"), found == null ? null : found.name);
        }
    }

    @Test public void longCatalogScrollsTheKeyboardSelectionInsideTheBoundedMenu() throws Exception {
        RuntimeEnvironment.setQualifiers("w360dp-h800dp-mdpi");
        try (ActivityController<Activity> controller = Robolectric.buildActivity(Activity.class).setup()) {
            NativeUi ui = new NativeUi(controller.get(), false);
            NativeUi.Composer composer = ui.new Composer("Message", () -> {}, () -> {}, () -> {}, () -> {});
            page(controller.get(), ui, composer); JSONArray commands = new JSONArray();
            for (int i = 0; i < 40; i++) commands.put(command("skill-" + String.format(java.util.Locale.ROOT, "%02d", i), "skill"));
            composer.commands.catalog("codex", commands); open(composer, "/");
            NativePopupFrame frame = ReflectionHelpers.getField(composer.commands.menu, "frame");
            layout(frame, frame.window.width(), frame.window.height()); assertTrue(frame.panel.height() <= ui.dp(320));
            key(composer, KeyEvent.KEYCODE_DPAD_UP, 0);
            android.widget.ScrollView scroll = ReflectionHelpers.getField(composer.commands.menu, "scroll");
            assertTrue(scroll.getScrollY() > 0); assertTrue(composer.input.hasFocus());
            key(composer, KeyEvent.KEYCODE_TAB, 0); assertEquals("/skill-39 ", composer.input.getText().toString());
        }
    }

    @Test public void nonFocusableCommandPopupFollowsTheSameComposerThroughSafeWindowResizes() {
        for (String density : new String[] {"mdpi", "420dpi", "xxhdpi"}) {
            RuntimeEnvironment.setQualifiers("w900dp-h800dp-" + density);
            try (ActivityController<Activity> controller = Robolectric.buildActivity(Activity.class).setup()) {
                NativeUi ui = new NativeUi(controller.get(), false, "ja"); ui.cjkFonts = NativeCjkFallbackTest.runtimeFonts();
                NativeUi.Composer composer = ui.new Composer("Message", () -> {}, () -> {}, () -> {}, () -> {});
                LinearLayout page = page(controller.get(), ui, composer); open(composer, "/go");
                for (int[] size : new int[][] {{360, 800}, {220, 500}, {900, 500}, {360, 560}}) {
                    layout(page, ui.dp(size[0]), ui.dp(size[1]));
                    page.getViewTreeObserver().dispatchOnGlobalLayout(); idle();
                    NativePopupFrame frame = ReflectionHelpers.getField(composer.commands.menu, "frame");
                    layout(frame, frame.window.width(), frame.window.height());
                    int[] anchor = new int[2]; composer.box.getLocationOnScreen(anchor);
                    assertEquals(composer.box.getWidth() - ui.dp(2), frame.panel.width());
                    assertEquals(anchor[0] + ui.dp(1), frame.window.left + frame.panel.left);
                    assertEquals(anchor[1] + ui.dp(1) - frame.panel.height() - ui.dp(8), frame.window.top + frame.panel.top);
                    assertTrue(composer.input.hasFocus()); assertEquals("/go", composer.input.getText().toString());
                    assertTrue(composer.commands.options.get(0).detail.getWidth() >= 0);
                }
                page.removeView(composer); idle();
                assertFalse(composer.commands.menu.isShowing()); assertNull(ui.activePopover);
                assertNull(ReflectionHelpers.getField(composer.commands.menu, "observer"));
            }
        }
    }

    private JSONObject box(ViewGroup root, View view, int x, int y) throws Exception {
        Rect rect = new Rect(0, 0, view.getWidth(), view.getHeight()); root.offsetDescendantRectToMyCoords(view, rect);
        return new JSONObject().put("x", rect.left + x).put("y", rect.top + y).put("width", rect.width()).put("height", rect.height());
    }
    private JSONObject text(ViewGroup root, TextView view, int x, int y) throws Exception {
        return box(root, view, x, y).put("text", view.getText().toString()).put("color", view.getCurrentTextColor());
    }
}
