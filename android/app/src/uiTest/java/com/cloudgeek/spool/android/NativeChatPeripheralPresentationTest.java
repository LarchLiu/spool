package com.cloudgeek.spool.android;

import static org.junit.Assert.*;

import android.app.Activity;
import android.os.Looper;
import android.text.Editable;
import android.text.Selection;
import android.text.Spannable;
import android.util.TypedValue;
import android.view.View;
import android.view.ViewGroup;
import android.widget.EditText;
import android.widget.LinearLayout;
import android.widget.TextView;
import java.util.HashMap;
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

/** Real peripheral Views consume the host snapshot without replaying their business operations. */
@RunWith(org.robolectric.RobolectricTestRunner.class)
@Config(sdk = {26, 35})
@GraphicsMode(GraphicsMode.Mode.NATIVE)
@LooperMode(LooperMode.Mode.PAUSED)
public class NativeChatPeripheralPresentationTest {
    private static final class Harness implements AutoCloseable {
        final ActivityController<Activity> controller;
        final NativeUi ui;
        final LinearLayout root;
        final NativeAppearancePreferences preferences;
        final NativeAppearanceRuntime appearance = new NativeAppearanceRuntime(new NativeTypographyRuntime());
        final NativeChatPresentation chat;
        long sequence;
        String theme = "light";
        Harness() {
            RuntimeEnvironment.setQualifiers("w360dp-h800dp-mdpi");
            controller = Robolectric.buildActivity(Activity.class).setup();
            ui = new NativeUi(controller.get(), false, "en");
            root = ui.column();
            Map<String, String> values = new HashMap<>();
            preferences = new NativeAppearancePreferences(new NativeAppearancePreferences.Storage() {
                public String read(String group) { return values.get(group); }
                public boolean save(String group, String value) { values.put(group, value); return true; }
            });
            refresh("normal");
            chat = new NativeChatPresentation(root, ui, new NativeTypographyRuntime(), appearance);
            controller.get().setContentView(root);
        }
        void refresh(String mode) {
            appearance.refresh(theme, new NativeTypographyPreferences.Snapshot(mode, ++sequence), preferences.snapshot(),
                    NativeAppearanceSystem.Signals.defaults(), root.getResources().getConfiguration(),
                    root.getResources().getDisplayMetrics(), 360, ui.locale);
        }
        void update(String mode, String density) throws Exception {
            preferences.update("layout", new JSONObject().put("density", density));
            refresh(mode); frames(root);
        }
        public void close() { chat.close(); controller.pause().stop().destroy(); }
    }
    private static void frames(View view) {
        for (int i = 0; i < 4; i++) {
            view.measure(View.MeasureSpec.makeMeasureSpec(360, View.MeasureSpec.EXACTLY),
                    View.MeasureSpec.makeMeasureSpec(800, View.MeasureSpec.AT_MOST));
            view.layout(0, 0, view.getMeasuredWidth(), view.getMeasuredHeight());
            view.getViewTreeObserver().dispatchOnPreDraw();
            Shadows.shadowOf(Looper.getMainLooper()).idle();
        }
    }
    private static void size(TextView view, float sp) {
        assertEquals(TypedValue.applyDimension(TypedValue.COMPLEX_UNIT_SP, sp,
                view.getResources().getDisplayMetrics()), view.getTextSize(), .02f);
        assertNotNull(view.getLayout());
        assertTrue(view.getHeight() >= view.getCompoundPaddingTop() + view.getCompoundPaddingBottom()
                + view.getLayout().getHeight());
    }
    private static EditText input(View view) {
        if (view instanceof EditText) return (EditText) view;
        if (view instanceof ViewGroup) for (int i = 0; i < ((ViewGroup) view).getChildCount(); i++) {
            EditText found = input(((ViewGroup) view).getChildAt(i)); if (found != null) return found;
        }
        return null;
    }
    private static EditText namedInput(View view, String description) {
        if (view instanceof EditText && description.equals(String.valueOf(view.getContentDescription()))) return (EditText) view;
        if (view instanceof ViewGroup) for (int i = 0; i < ((ViewGroup) view).getChildCount(); i++) {
            EditText found = namedInput(((ViewGroup) view).getChildAt(i), description); if (found != null) return found;
        }
        return null;
    }
    private static Object field(Object target, String name) throws Exception {
        java.lang.reflect.Field field = target.getClass().getDeclaredField(name);
        field.setAccessible(true); return field.get(target);
    }

    @Test public void peopleVoiceQueueAndNoticesUseDistinctRolesAndKeepOriginalTranscript() throws Exception {
        try (Harness h = new Harness()) {
            AtomicInteger operations = new AtomicInteger();
            NativePeopleMessage people = new NativePeopleMessage(h.ui,
                    new JSONObject("{text:'中日 English transcript',sent_at:1}"), new JSONObject("{id:'alice',name:'Alice'}"), false);
            NativeVoiceBubble voice = new NativeVoiceBubble(h.ui);
            JSONObject data = new JSONObject("{id:'voice',duration_ms:65000,waveform:[15,40,90]}");
            voice.bind(data, "中日 English voice transcript", false, null, null); voice.toggleTranscript();
            NativeVoiceBar bar = new NativeVoiceBar(h.ui, operations::incrementAndGet, operations::incrementAndGet);
            bar.bind(true, false, null);
            NativeQueuedMessages queue = new NativeQueuedMessages(h.ui, id -> operations.incrementAndGet(),
                    id -> operations.incrementAndGet(), id -> operations.incrementAndGet(), (id, before) -> operations.incrementAndGet());
            queue.bind(new JSONArray("[{id:'queue',message:'Queued text',attachments:['Back.md'],send_error:'Back failed'}]"), true, false);
            NativeHistoryNotice notice = new NativeHistoryNotice(h.ui, true, false, true, operations::incrementAndGet);
            h.root.addView(people); h.root.addView(voice); h.root.addView(bar); h.root.addView(queue); h.root.addView(notice);
            frames(h.root);
            people.text.setText(people.text.getText(), TextView.BufferType.SPANNABLE);
            Spannable transcript = (Spannable) people.text.getText(); Selection.setSelection(transcript, 1, 6);
            Object bars = field(voice.waveform, "bars");
            String source = data.toString();
            float[] body = {14, 15, 18}, meta = {11, 12, 13}, control = {13, 14, 16}, input = {16, 16, 18};
            String[] modes = {"small", "normal", "large"};
            String[] densities = {"compact", "normal", "comfortable"};
            for (int i = 0; i < modes.length; i++) for (String density : densities) {
                h.update(modes[i], density);
                size(people.text, body[i]); size(people.time, meta[i]); size(voice.durationView, meta[i]);
                size(voice.transcriptView, body[i]); size((TextView) bar.getChildAt(0), input[i]);
                size(notice.retry, control[i]);
                assertEquals(density.equals("compact") ? 6 : density.equals("comfortable") ? 10 : 8, people.bubble.getPaddingTop());
                assertEquals(people.bubble.getPaddingTop(), people.bubble.getPaddingBottom());
                assertEquals(10, people.bubble.getPaddingLeft());
                assertSame(transcript, people.text.getText()); assertEquals(1, Selection.getSelectionStart(transcript));
                assertEquals(6, Selection.getSelectionEnd(transcript)); assertTrue(voice.isTranscriptVisible());
                assertSame(bars, field(voice.waveform, "bars")); assertEquals(source, data.toString());
                assertEquals(1, queue.rows()); assertEquals(0, operations.get());
                assertTrue(queue.getChildAt(0).getHeight() >= NativeQueuedMessages.ROW_HEIGHT_DP);
                assertNull(NativeDomainPresentation.find(h.ui));
            }
            for (String locale : new String[] {"zh-CN", "ja", "en"}) {
                h.ui.refreshPresentation(false, locale); h.refresh("normal"); frames(h.root);
                assertEquals(NativeText.translate("Queued messages", locale), queue.getContentDescription().toString());
                assertNotNull(described(queue, NativeText.translate("Attachments", locale) + ": Back.md"));
                View failure = described(queue, NativeText.translate("Send failed", locale) + ": Back failed");
                assertNotNull(failure); assertEquals("Back failed", failure.getTooltipText().toString());
                assertSame(transcript, people.text.getText()); assertEquals(0, operations.get());
            }
        }
    }

    @Test public void openQueueEditorAndApprovalInputsKeepEditableSelectionAndRealPermissions() throws Exception {
        try (Harness h = new Harness()) {
            AtomicInteger reads = new AtomicInteger(), submits = new AtomicInteger();
            NativeQueuedVoiceEditor editor = new NativeQueuedVoiceEditor(h.ui, "project",
                    new JSONObject("{message:'Original queued draft',kanban_item_ids:[]}"),
                    (path, done) -> reads.incrementAndGet(), (message, ids) -> submits.incrementAndGet());
            editor.draft(new JSONObject("{can_select:false,items:[]}"), "Original queued draft");
            editor.show(); frames(editor.getWindow().getDecorView());
            EditText queued = input(editor.body); assertNotNull(queued); queued.requestFocus(); queued.setSelection(2, 8);
            Editable original = queued.getText();
            JSONObject request = new JSONObject("{fields:[{name:'secret',label:'Secret',type:'string',secret:true,multiline:true,default:'line one\\nline two'},{name:'json',label:'JSON input',type:'json',default:'{}'}]}");
            NativeApprovalForm form = new NativeApprovalForm(h.ui, request); h.root.addView(form); frames(h.root);
            EditText secret = input(form); assertNotNull(secret); secret.setSelection(1, 5);
            Editable secretBuffer = secret.getText(); Object mask = secret.getTransformationMethod();
            EditText json = namedInput(form, "JSON input"); assertNotNull(json);
            Editable jsonBuffer = json.getText();
            JSONObject values = form.content(); form.setEnabled(false);
            for (String mode : new String[] {"small", "normal", "large"}) for (String density : new String[] {"compact", "normal", "comfortable"}) {
                h.update(mode, density); frames(editor.getWindow().getDecorView());
                size(queued, mode.equals("large") ? 18 : 16);
                assertTrue(editor.isShowing()); assertSame(original, queued.getText());
                assertEquals(2, queued.getSelectionStart()); assertEquals(8, queued.getSelectionEnd());
                assertSame(secretBuffer, secret.getText()); assertSame(mask, secret.getTransformationMethod());
                assertEquals(1, secret.getSelectionStart()); assertEquals(5, secret.getSelectionEnd());
                assertFalse(secret.isEnabled()); assertEquals(values.toString(), form.content().toString());
                assertSame(jsonBuffer, json.getText());
                assertEquals(android.graphics.Typeface.create("monospace", android.graphics.Typeface.NORMAL), json.getTypeface());
                assertEquals(0, reads.get()); assertEquals(0, submits.get());
            }
            editor.dismiss(); float last = queued.getTextSize(); h.update("small", "normal");
            assertEquals(last, queued.getTextSize(), .01f);
        }
    }

    @Test public void independentToolAndAttachmentChromeRemeasuresWithoutReloadingOrChangingImages() throws Exception {
        try (Harness h = new Harness()) {
            AtomicInteger actions = new AtomicInteger();
            NativeAttachmentCard card = new NativeAttachmentCard(h.ui, "very-long-source.java", "text/plain", "class Sample {}",
                    null, actions::incrementAndGet, null);
            NativeCommandNotice command = new NativeCommandNotice(h.ui, "status\n中日 English output", actions::incrementAndGet);
            NativeApprovalActions approvals = new NativeApprovalActions(h.ui, new JSONObject(), new TextView(h.ui.context),
                    choice -> actions.incrementAndGet());
            h.root.addView(card, card.getLayoutParams()); h.root.addView(command); h.root.addView(approvals);
            frames(h.root); TextView filename = (TextView) field(card, "filename"); Object buffer = command.text.getText();
            for (String mode : new String[] {"small", "normal", "large"}) {
                h.update(mode, "comfortable");
                size(filename, mode.equals("small") ? 13 : mode.equals("normal") ? 14 : 16);
                size(command.text, mode.equals("small") ? 12 : mode.equals("normal") ? 13 : 15);
                assertSame(buffer, command.text.getText()); assertNull(card.image); assertEquals(0, actions.get());
                assertTrue(approvals.getHeight() >= 34);
            }
            android.text.Spanned summary = (android.text.Spanned) NativeTurn.summary(h.ui,
                    new JSONObject("{status:'completed',backend:'codex',model:'sample'}"), true, 1);
            android.text.style.ForegroundColorSpan metadata = summary.getSpans(0, summary.length(), android.text.style.ForegroundColorSpan.class)[0];
            android.text.TextPaint ink = new android.text.TextPaint();
            h.appearance.refresh("dark", new NativeTypographyPreferences.Snapshot("large", ++h.sequence), h.preferences.snapshot(),
                    NativeAppearanceSystem.Signals.defaults(), h.root.getResources().getConfiguration(), h.root.getResources().getDisplayMetrics(), 360, "en");
            metadata.updateDrawState(ink); assertEquals(new WebPalette(true).muted, ink.getColor());
            for (String shape : new String[] {"subtle", "normal", "rounded"}) {
                h.preferences.update("layout", new JSONObject().put("corner_style", shape)); h.refresh("large"); frames(h.root);
                float expected = shape.equals("subtle") ? 5 : shape.equals("rounded") ? 14 : 9;
                assertEquals(expected, ((android.graphics.drawable.GradientDrawable) card.getBackground()).getCornerRadius(), .01f);
                assertNull(card.image); assertEquals(0, actions.get());
            }
        }
    }

    @Test public void permissionConfirmationAndReasoningSelectionStayOpenWithoutInvokingAgentOperations() throws Exception {
        try (Harness h = new Harness()) {
            AtomicInteger operations = new AtomicInteger();
            NativePermissionMenu permission = new NativePermissionMenu(h.ui, "codex", "ask",
                    new JSONObject("{modes:[{id:'ask',available:true},{id:'fullAccess',available:true}]}"),
                    false, false, id -> operations.incrementAndGet(), operations::incrementAndGet);
            TextView anchor = h.ui.text("Permissions", 14, h.ui.text); h.root.addView(anchor); frames(h.root);
            permission.show(anchor); frames(permission.popover.content);
            permission.findViewWithTag("option:fullAccess").performClick(); frames(permission.popover.content);
            View warning = permission.findViewWithTag("confirmation"); assertNotNull(warning);
            LinearLayout section = h.ui.column(); h.root.addView(section);
            NativeReasoningSlider reasoning = NativeReasoningSlider.addSection(h.ui, section, "Medium", "Reasoning", "",
                    "Less", "More", 3, 1, true, selected -> { operations.incrementAndGet(); return "Changed"; });
            frames(h.root);
            for (String mode : new String[] {"small", "normal", "large"}) {
                h.update(mode, "comfortable"); frames(permission.popover.content);
                assertTrue(permission.popover.isShowing()); assertSame(warning, permission.findViewWithTag("confirmation"));
                assertEquals(1, reasoning.getProgress()); assertEquals(2, reasoning.getMax()); assertEquals(0, operations.get());
            }
            permission.popover.dismiss();
        }
    }

    private static TextView text(View view, String value) {
        if (view instanceof TextView && value.contentEquals(((TextView) view).getText())) return (TextView) view;
        if (view instanceof ViewGroup) for (int i = 0; i < ((ViewGroup) view).getChildCount(); i++) {
            TextView found = text(((ViewGroup) view).getChildAt(i), value); if (found != null) return found;
        }
        return null;
    }
    private static void press(NativeUi.Composer composer, int code) {
        assertTrue(composer.input.dispatchKeyEvent(new android.view.KeyEvent(android.view.KeyEvent.ACTION_DOWN, code)));
        assertTrue(composer.input.dispatchKeyEvent(new android.view.KeyEvent(android.view.KeyEvent.ACTION_UP, code)));
        Shadows.shadowOf(Looper.getMainLooper()).idle();
    }

    @Test public void commandMcpChromeKeepsOpenMenuDraftSelectionWatchersAndLibraryRequests() throws Exception {
        try (Harness h = new Harness()) {
            AtomicInteger writes = new AtomicInteger(), submits = new AtomicInteger(), queries = new AtomicInteger(), edits = new AtomicInteger();
            NativeUi.Composer composer = h.ui.new Composer("Message", () -> {}, () -> {}, () -> {}, submits::incrementAndGet);
            h.root.addView(composer); frames(h.root);
            composer.commands.clientMenu = new NativeComposerCommands.ClientMenu() {
                public java.util.List<NativeSlashCommand> suggestions(String value) { queries.incrementAndGet(); return null; }
                public void select(NativeSlashCommand command) { writes.incrementAndGet(); }
                public boolean canBack() { return false; } public boolean back() { return false; }
                public boolean commandsEnabled() { return true; }
            };
            composer.input.addTextChangedListener(new android.text.TextWatcher() {
                public void beforeTextChanged(CharSequence value, int start, int count, int after) {}
                public void onTextChanged(CharSequence value, int start, int before, int count) { edits.incrementAndGet(); }
                public void afterTextChanged(Editable value) {}
            });
            JSONObject library = new JSONObject("{version:1,mcps:[{id:'default',kind:'mcp',name:'Back',enabled:true},{id:'extra',kind:'mcp',name:'Extra',enabled:true}],default_mcp_ids:['default']}");
            composer.commands.catalog("codex", new JSONArray("[{name:'goal',kind:'prompt'},{name:'docs',kind:'skill',scope:'library'}]"));
            composer.commands.library("scope", library, null, true, false, (id, selected) -> writes.incrementAndGet(), writes::incrementAndGet);
            composer.commands.bind(true, false, false); composer.input.requestFocus(); composer.input.setText("/goal original draft");
            composer.commands.error(h.ui.t("Goal commands do not accept attachments"), writes::incrementAndGet);
            composer.commands.notice("original command result", writes::incrementAndGet);
            composer.commands.openLibrary(); frames(h.root); frames(composer.commands.menu.content);
            press(composer, android.view.KeyEvent.KEYCODE_DPAD_DOWN);
            composer.input.setSelection(2, 8);
            Editable document = composer.input.getText(); Object composing = new Object();
            document.setSpan(composing, 2, 8, android.text.Spanned.SPAN_COMPOSING | android.text.Spanned.SPAN_EXCLUSIVE_EXCLUSIVE);
            LinearLayout chips = composer.commands.libraryStatus;
            View pill = chips.getChildAt(1), remove = ((ViewGroup) pill).getChildAt(1);
            NativeSlashCommandMenu first = composer.commands.options.get(0), active = composer.commands.options.get(1);
            Object result = composer.commands.notice.text.getText(); String catalog = library.toString();
            frames(h.root); frames(composer.commands.menu.content);
            int beforeEdits = edits.get(), beforeQueries = queries.get();
            float[] control = {13, 14, 16}, secondary = {12, 13, 15}, meta = {11, 12, 13};
            String[] modes = {"small", "normal", "large"};
            for (int i = 0; i < modes.length; i++) for (String density : new String[] {"compact", "normal", "comfortable"}) {
                h.update(modes[i], density); frames(composer.commands.menu.content);
                assertTrue(composer.commands.menu.isShowing()); assertTrue(composer.commands.libraryMenuShowing());
                assertSame(first, composer.commands.options.get(0)); assertSame(active, composer.commands.options.get(1));
                assertTrue(first.checked); assertFalse(active.checked); assertTrue(active.isSelected());
                assertSame(chips, composer.commands.libraryStatus); assertSame(pill, chips.getChildAt(1));
                assertTrue(remove.isEnabled()); assertEquals(16, remove.getWidth());
                assertSame(document, composer.input.getText()); assertEquals(2, composer.input.getSelectionStart()); assertEquals(8, composer.input.getSelectionEnd());
                assertEquals(2, document.getSpanStart(composing)); assertEquals(8, document.getSpanEnd(composing));
                assertSame(result, composer.commands.notice.text.getText()); assertEquals(catalog, library.toString());
                assertEquals(beforeEdits, edits.get()); assertEquals(beforeQueries, queries.get()); assertEquals(0, writes.get()); assertEquals(0, submits.get());
                assertEquals(View.VISIBLE, composer.commands.hint.getVisibility()); size(composer.commands.hint, meta[i]);
                size(active.title, control[i]); size(active.detail, secondary[i]); size(first.source, meta[i]);
                size((TextView) ((ViewGroup) pill).getChildAt(0), secondary[i]); size(composer.commands.error, secondary[i]);
                assertEquals(density.equals("compact") ? 9 : density.equals("comfortable") ? 15 : 12, chips.getPaddingTop());
                assertEquals(density.equals("compact") ? 3 : density.equals("comfortable") ? 5 : 4, pill.getPaddingTop());
                assertTrue(active.getHeight() >= 28); assertNull(NativeDomainPresentation.find(h.ui));
            }
            h.ui.refreshPresentation(true, "ja"); h.theme = "dark"; h.refresh("large"); frames(h.root); frames(composer.commands.menu.content);
            assertEquals("Back", first.title.getText().toString()); assertEquals(new WebPalette(true).muted, active.detail.getCurrentTextColor());
            assertTrue(active.isSelected()); assertSame(document, composer.input.getText());
            assertEquals(beforeEdits, edits.get()); assertEquals(beforeQueries, queries.get()); assertEquals(0, writes.get());
            composer.commands.menu.dismiss(); float detached = active.title.getTextSize(); h.update("small", "normal");
            assertEquals(detached, active.title.getTextSize(), .01f);
        }
    }

    @Test public void threadChipsAndOutstandingCompletionKeepTheirRequestAndOriginalSelection() throws Exception {
        try (Harness h = new Harness()) {
            AtomicInteger reads = new AtomicInteger(), sends = new AtomicInteger(); java.util.List<Runnable> pending = new java.util.ArrayList<>();
            NativeUi.Composer composer = h.ui.new Composer("Message", () -> {}, () -> {}, () -> {}, sends::incrementAndGet);
            h.root.addView(composer); frames(h.root); composer.input.setText("#1 tail"); composer.input.setSelection(2);
            NativeKanbanMentions mentions = new NativeKanbanMentions(h.ui, composer, (path, done) -> {
                reads.incrementAndGet(); pending.add(() -> {
                    try { done.done(new JSONObject("{items:[{id:'thread',number:1,title:'Original thread'}]}"), null); }
                    catch (org.json.JSONException error) { throw new AssertionError(error); }
                });
            }, null);
            java.util.List<JSONObject> chosen = new java.util.ArrayList<>(); JSONObject thread = new JSONObject("{id:'thread',number:1,title:'Original thread'}"); chosen.add(thread);
            composer.commands.clientMenu = mentions; mentions.bind("scope", "project", true, chosen, new java.util.ArrayList<>());
            composer.commands.bind(true, false, false); composer.input.requestFocus(); composer.commands.refresh(); frames(h.root); frames(composer.commands.menu.content);
            assertEquals(1, reads.get()); assertEquals(1, pending.size()); Editable draft = composer.input.getText();
            TextView chip = text(h.root, "#1 Original thread"); assertNotNull(chip); View pill = (View) chip.getParent();
            NativeSlashCommandMenu loading = composer.commands.options.get(0); assertFalse(loading.isEnabled());
            for (String mode : new String[] {"small", "normal", "large"}) for (String density : new String[] {"compact", "normal", "comfortable"}) {
                h.update(mode, density); frames(composer.commands.menu.content);
                assertSame(chip, text(h.root, "#1 Original thread")); size(chip, mode.equals("small") ? 12 : mode.equals("large") ? 15 : 13);
                assertEquals(density.equals("compact") ? 3 : density.equals("comfortable") ? 5 : 4, pill.getPaddingTop());
                assertSame(draft, composer.input.getText()); assertEquals(2, composer.input.getSelectionStart());
                assertSame(thread, chosen.get(0)); assertSame(loading, composer.commands.options.get(0)); assertTrue(composer.commands.menu.isShowing());
                assertEquals(1, reads.get()); assertEquals(1, pending.size()); assertEquals(0, sends.get());
            }
            pending.remove(0).run(); frames(composer.commands.menu.content); composer.commands.options.get(0).performClick();
            assertSame(draft, composer.input.getText()); assertEquals("#1  tail", draft.toString()); assertEquals(3, composer.input.getSelectionStart());
            assertEquals("thread", chosen.get(0).getString("id")); assertEquals(1, reads.get()); assertEquals(0, sends.get());
            composer.commands.menu.dismiss();
        }
    }

    @Test public void pendingPrepareRowRemeasuresWithoutRetryingOrReplacingItsDocument() throws Exception {
        try (Harness h = new Harness()) {
            AtomicInteger prepares = new AtomicInteger(), sends = new AtomicInteger(); Runnable prepare = prepares::incrementAndGet;
            NativeUi.Composer composer = h.ui.new Composer("Message", () -> {}, () -> {}, () -> {}, sends::incrementAndGet);
            // Commands open above their anchor. Give this fixture the real bottom-composer viewport,
            // rather than leaving the entire prepare popup clipped above a zero-top anchor.
            h.root.addView(new View(h.ui.context), new LinearLayout.LayoutParams(-1, 0, 1));
            h.root.addView(composer); frames(h.root);
            composer.commands.catalog("deepseek-harness", new JSONArray(), "Catalog unavailable");
            composer.commands.prepareAgent(true, true, prepare); composer.commands.bind(true, false, false);
            composer.input.requestFocus(); composer.input.setText("/"); composer.input.setSelection(1);
            frames(h.root); frames(composer.commands.menu.content);
            LinearLayout row = composer.commands.prepareRow; assertNotNull(row); assertFalse(row.isEnabled());
            TextView label = text(row, "Preparing Agent…"); assertNotNull(label); Editable document = composer.input.getText();
            assertSame(composer.commands.menu.presentation.ui, composer.commands.menu.ui);
            assertSame(h.appearance, composer.commands.menu.presentation.appearanceRuntime());
            assertTrue(label.isAttachedToWindow()); assertSame(row, label.getParent());
            assertTrue(label.getGlobalVisibleRect(new android.graphics.Rect()));
            assertSame(composer.commands.menu.content.getViewTreeObserver(), field(composer.commands.menu.presentation.typography, "observer"));
            assertEquals(1, composer.input.getSelectionStart()); assertEquals(1, composer.input.getSelectionEnd());
            for (String mode : new String[] {"small", "normal", "large"}) for (String density : new String[] {"compact", "normal", "comfortable"}) {
                h.update(mode, density); frames(composer.commands.menu.content);
                assertSame(row, composer.commands.prepareRow); assertTrue(composer.commands.menu.isShowing()); assertTrue(row.isSelected());
                assertFalse(row.isEnabled()); size(label, mode.equals("small") ? 13 : mode.equals("large") ? 16 : 14);
                assertTrue(row.getHeight() >= 36); assertSame(document, composer.input.getText()); assertEquals("/", document.toString());
                assertEquals(1, composer.input.getSelectionStart()); assertEquals(0, prepares.get()); assertEquals(0, sends.get());
            }
            android.content.res.Configuration original = new android.content.res.Configuration(h.root.getResources().getConfiguration());
            android.util.DisplayMetrics metrics = new android.util.DisplayMetrics(); metrics.setTo(h.root.getResources().getDisplayMetrics());
            try {
                android.content.res.Configuration scaled = new android.content.res.Configuration(original); scaled.fontScale = 1.4f;
                h.root.getResources().updateConfiguration(scaled, metrics); h.update("large", "comfortable"); frames(composer.commands.menu.content);
                size(label, 16); assertSame(row, composer.commands.prepareRow); assertSame(document, composer.input.getText());
                assertEquals(0, prepares.get()); assertEquals(0, sends.get());
            } finally { h.root.getResources().updateConfiguration(original, metrics); }
            press(composer, android.view.KeyEvent.KEYCODE_TAB); assertEquals(0, prepares.get()); assertSame(document, composer.input.getText());
            composer.commands.prepareAgent(true, false, prepare); composer.commands.prepareRow.performClick();
            assertEquals(1, prepares.get()); assertEquals(0, sends.get()); assertSame(document, composer.input.getText());
            composer.commands.menu.dismiss();
        }
    }

    @Test public void renameOperatorTaskAndDeliveryChromeKeepRequestsAndExistingActivityBuffers() throws Exception {
        try (Harness h = new Harness()) {
            AtomicInteger operations = new AtomicInteger();
            NativeActivityList list = new NativeActivityList(h.ui, java.util.Collections.<NativeActivityModel.Activity>emptyList(),
                    "Completed summary", false, new NativeActivityList.State(), link -> operations.incrementAndGet());
            NativeDisclosureRow task = new NativeDisclosureRow(h.ui, "Task", "bot", "", false, false, true, operations::incrementAndGet);
            NativeActivityModel.Activity activity = new NativeActivityModel.Activity(); activity.kind = "task"; activity.label = "Task";
            activity.use = new JSONObject("{tool:{kind:'task',status:'completed',duration_ms:2000,task:{summary:'Original task summary',background:true,agent_type:'worker',tool_uses:1}}}");
            task.bindTask(activity, true);
            NativeDeliveryStatus delivery = new NativeDeliveryStatus(h.ui, "failed", operations::incrementAndGet);
            android.widget.ScrollView raw = NativeActivityList.raw(h.ui, "original raw code\nsecond line");
            NativeChatOperators operators = new NativeChatOperators(h.ui, java.util.List.of(new JSONObject("{id:'alice',nickname:'Alice'}")));
            h.root.addView(list); h.root.addView(task); h.root.addView(delivery); h.root.addView(raw); h.root.addView(operators); frames(h.root);
            list.summaryLabel.setText(list.summaryLabel.getText(), TextView.BufferType.SPANNABLE);
            Spannable summary = (Spannable) list.summaryLabel.getText(); Selection.setSelection(summary, 1, 5);
            TextView code = (TextView) raw.getChildAt(0); Object originalCode = code.getText(); String originalTask = activity.use.toString();
            operators.performClick(); frames(operators.popup.content);
            TextView operator = text(operators.popup.content, "Alice"); assertNotNull(operator);
            for (String mode : new String[] {"small", "normal", "large"}) {
                h.update(mode, "comfortable"); frames(operators.popup.content);
                size(operator, mode.equals("small") ? 13 : mode.equals("large") ? 16 : 14);
                assertTrue(operators.popup.isShowing()); assertEquals(0, operations.get());
            }
            operators.popup.dismiss();
            NativeChatMenu menu = new NativeChatMenu(h.ui, "Rename", new NativeChatMenu.Actions() {
                public boolean canManage() { return true; } public boolean canDelete() { return true; }
                public boolean hasPin() { return false; } public void togglePin() { operations.incrementAndGet(); }
                public void rename(String value, java.util.function.Consumer<Exception> done) { operations.incrementAndGet(); }
                public void archive(java.util.function.Consumer<Exception> done) { operations.incrementAndGet(); }
                public void delete(java.util.function.Consumer<Exception> done) { operations.incrementAndGet(); }
            }, error -> operations.incrementAndGet());
            menu.popup.content.getChildAt(0).performClick(); NativeChatMenu.ChatDialog rename = menu.dialog; assertTrue(rename.isShowing());
            rename.name.setText("Rename"); rename.name.setSelection(1, 4); Editable name = rename.name.getText();
            for (String mode : new String[] {"small", "normal", "large"}) for (String density : new String[] {"compact", "normal", "comfortable"}) {
                h.update(mode, density); frames(rename.getWindow().getDecorView());
                float secondary = mode.equals("small") ? 12 : mode.equals("large") ? 15 : 13;
                float meta = mode.equals("small") ? 11 : mode.equals("large") ? 13 : 12;
                size(list.summaryLabel, secondary); size(task.label, secondary); size(text(task, "Original task summary"), secondary);
                size(text(task, "Background"), meta); size(text(delivery, "Send failed"), secondary);
                size(text(delivery, "Edit message"), mode.equals("small") ? 13 : mode.equals("large") ? 16 : 14);
                size(code, secondary); size(rename.name, mode.equals("large") ? 18 : 16);
                assertSame(summary, list.summaryLabel.getText()); assertEquals(1, Selection.getSelectionStart(summary)); assertEquals(5, Selection.getSelectionEnd(summary));
                assertSame(originalCode, code.getText()); assertEquals(originalTask, activity.use.toString()); assertTrue(task.isSelected());
                assertTrue(rename.isShowing()); assertSame(name, rename.name.getText()); assertEquals(1, rename.name.getSelectionStart()); assertEquals(4, rename.name.getSelectionEnd());
                assertTrue(rename.name.isEnabled()); assertTrue(rename.submit.isEnabled()); assertEquals(0, operations.get());
            }
            h.ui.refreshPresentation(false, "ja"); h.refresh("large"); frames(rename.getWindow().getDecorView());
            assertEquals("Rename", rename.name.getText().toString()); assertSame(name, rename.name.getText()); assertEquals(0, operations.get());
            menu.dismiss(); operators.deactivate();
            composedPeripheralLabels(h);
        }
    }

    private static View described(View root, String value) {
        if (value.contentEquals(root.getContentDescription() == null ? "" : root.getContentDescription())) return root;
        if (root instanceof ViewGroup) for (int i = 0; i < ((ViewGroup) root).getChildCount(); i++) {
            View found = described(((ViewGroup) root).getChildAt(i), value); if (found != null) return found;
        }
        return null;
    }
    private static void composedPeripheralLabels(Harness h) throws Exception {
        // This is a separate composition scenario. Its real Spinner rows need the viewport,
        // not the space left below the earlier activity, task, delivery and rename fixture.
        h.root.removeAllViews(); frames(h.root);
        h.ui.refreshPresentation(false, "en"); h.refresh("normal");
        AtomicInteger requests = new AtomicInteger(), changes = new AtomicInteger();
        NativeTurnActions audit = new NativeTurnActions(h.ui); JSONArray records = new JSONArray();
        for (int i = 0; i < 6; i++) records.put(new JSONObject().put("id", "a" + i).put("user_id", "Back").put("summary", "Original record").put("kind", "approve"));
        audit.bind(records); h.root.addView(audit); NativeDisclosureRow more = (NativeDisclosureRow) audit.getChildAt(0);
        TextView auditRecord = (TextView) ((ViewGroup) audit.getChildAt(1)).getChildAt(1);
        JSONObject tree = new JSONObject("{root_session_id:'root',subagents:[{id:'child',parent_id:'root',name:'Back',mode:'continuable',active:true,can_select_model:true,model:{provider:'provider',model:'reasoner'}}],models:[{provider:'provider',model:'reasoner',name:'Back',efforts:['low','high'],default_effort:'high'}]}");
        NativeDSHSubagents dsh = new NativeDSHSubagents(h.ui, "chat", "root", new NativeDSHSubagents.Actions() {
            public boolean current() { return true; }
            public void request(String path, JSONObject body, java.util.function.Consumer<JSONObject> done, java.util.function.Consumer<Exception> failed) {
                requests.incrementAndGet(); assertNull(body); done.accept(tree);
            }
        });
        h.root.addView(dsh); dsh.writable(true); dsh.start(); dsh.getChildAt(0).performClick(); frames(dsh);
        android.widget.Spinner effort = (android.widget.Spinner) described(dsh, "Reasoning effort: Back"); assertNotNull(effort);
        int selection = effort.getSelectedItemPosition(); Object adapter = effort.getAdapter();
        NativeUi.Composer composer = h.ui.new Composer("Message", () -> {}, () -> {}, () -> {}, changes::incrementAndGet);
        h.root.addView(composer); frames(h.root);
        JSONObject call = new JSONObject("{server:'local',history_only:true,group_title:'Original call',round_number:1,total_rounds:1,task:{task_id:'task',conversation_id:'conversation',project_name:'Back',agent:'codex',status:'completed'}}");
        NativeRemoteAgents remote = new NativeRemoteAgents(new NativeRemoteAgents.Host() {
            public void request(JSONObject input, java.util.function.Consumer<Object> done, java.util.function.Consumer<Exception> failed) {
                requests.incrementAndGet(); assertEquals("calls", input.optString("operation")); done.accept(new JSONArray().put(call));
            }
            public void parent(java.util.function.Consumer<String> done, java.util.function.Consumer<Exception> failed) { changes.incrementAndGet(); }
            public void changed() { changes.incrementAndGet(); } public void error(Exception failure) { throw new AssertionError(failure); }
            public void open(String url) { changes.incrementAndGet(); } public void openChat(String id) { changes.incrementAndGet(); }
        });
        remote.attach(h.ui, composer); remote.bind("scope", "chat", true, true, true, false, false, new JSONArray());
        java.lang.reflect.Method refresh = NativeRemoteAgents.class.getDeclaredMethod("refreshCalls"); refresh.setAccessible(true); refresh.invoke(remote);
        LinearLayout controls = (LinearLayout) field(remote, "controls"); controls.getChildAt(0).performClick();
        NativeDialog calls = (NativeDialog) field(remote, "dialog"); frames(calls.getWindow().getDecorView());
        TextView callRow = (TextView) calls.body.getChildAt(1);
        int beforeRequests = requests.get(), beforeChanges = changes.get(); String originalTree = tree.toString(), originalCall = call.toString(), originalRecords = records.toString();
        try {
            for (String locale : new String[] {"zh-CN", "ja", "en"}) {
                h.ui.refreshPresentation(false, locale); h.refresh("normal"); frames(h.root); frames(dsh); frames(calls.getWindow().getDecorView());
                assertEquals(NativeText.translate("Show more", locale) + " (1)", more.label.getText().toString());
                assertEquals(more.label.getText().toString(), more.getContentDescription().toString());
                assertSame(auditRecord, ((ViewGroup) audit.getChildAt(1)).getChildAt(1));
                assertEquals(NativeText.translate("Approved by {name}", locale).replace("{name}", "Back")
                        + " · Original record", auditRecord.getText().toString());
                assertEquals(auditRecord.getText().toString(), auditRecord.getContentDescription().toString());
                assertEquals(NativeText.translate("Reasoning effort", locale) + ": Back", effort.getContentDescription().toString());
                assertSame(adapter, effort.getAdapter()); assertEquals(selection, effort.getSelectedItemPosition()); assertNotNull(text(dsh, "Back"));
                assertSame(callRow, calls.body.getChildAt(1)); assertTrue(calls.isShowing());
                assertTrue(callRow.getText().toString(), callRow.getText().toString().contains(NativeText.translate("Local", locale) + " / Back"));
                assertTrue(callRow.getText().toString().startsWith("Original call\n"));
                assertEquals(originalTree, tree.toString()); assertEquals(originalCall, call.toString()); assertEquals(originalRecords, records.toString());
                assertEquals(beforeRequests, requests.get()); assertEquals(beforeChanges, changes.get()); assertFalse(more.isSelected());
            }
        } finally { remote.suspend(); dsh.dispose(); }
    }

    @Test public void previewHostsKeepOriginalBitmapVectorAndCodeWithoutReloadingMedia() throws Exception {
        try (Harness h = new Harness()) {
            AtomicInteger loads = new AtomicInteger(), actions = new AtomicInteger();
            android.graphics.Bitmap bitmap = android.graphics.Bitmap.createBitmap(60, 40, android.graphics.Bitmap.Config.ARGB_8888);
            NativeImagePreview image = new NativeImagePreview(h.ui, "original-image.png", actions::incrementAndGet);
            NativeMermaidPreview mermaid = new NativeMermaidPreview(h.ui);
            try {
                image.content.image.setImageBitmap(bitmap); image.content.loaded(null); image.show(); frames(image.getWindow().getDecorView());
                String source = "flowchart LR\n A --> B";
                NativeMermaidCache.Image vector = NativeMermaidCache.decode("<svg xmlns='http://www.w3.org/2000/svg' viewBox='0 0 200 100'><rect width='200' height='100' fill='#ff0000'/></svg>");
                h.ui.mermaidCache.put(h.ui.mermaidCache.key(source, false), vector);
                mermaid.bind(source); mermaid.show(); frames(mermaid.getWindow().getDecorView());
                assertTrue(mermaid.diagram.getChildAt(0) instanceof NativeMermaidImage); View picture = mermaid.diagram.getChildAt(0);
                mermaid.source.setText(mermaid.source.getText(), TextView.BufferType.SPANNABLE);
                Spannable code = (Spannable) mermaid.source.getText(); Selection.setSelection(code, 1, 6);
                Object drawable = image.content.image.getDrawable();
                NativeViewedImages thumbnails = new NativeViewedImages(h.ui, new NativeTranscriptImages() {
                    public void load(android.widget.ImageView target, String path, String resource, int edge, java.util.function.Consumer<Exception> done) {
                        loads.incrementAndGet(); target.setImageBitmap(bitmap); done.accept(resource.equals("missing") ? new java.io.IOException("Missing") : null);
                    }
                    public void preview(String path, String resource, String name) { actions.incrementAndGet(); }
                });
                NativeActivityModel.Group group = new NativeActivityModel.Group(); group.kind = "image";
                NativeActivityModel.Activity pictures = new NativeActivityModel.Activity(); pictures.images.addAll(java.util.List.of("/first.png", "/missing.png"));
                pictures.imageURLs.addAll(java.util.List.of("original", "missing")); group.activities.add(pictures);
                thumbnails.bind(group); h.root.addView(thumbnails); frames(h.root);
                View tile = thumbnails.getChildAt(0); Object thumbnail = ((android.widget.ImageView) ((ViewGroup) tile).getChildAt(0)).getDrawable();
                for (String mode : new String[] {"small", "normal", "large"}) for (String density : new String[] {"compact", "normal", "comfortable"}) {
                    h.update(mode, density); frames(image.getWindow().getDecorView()); frames(mermaid.getWindow().getDecorView());
                    size(text(image.content.toolbar, "original-image.png"), mode.equals("small") ? 13 : mode.equals("large") ? 16 : 14);
                    float meta = mode.equals("small") ? 11 : mode.equals("large") ? 13 : 12;
                    size(text(thumbnails, "missing.png"), meta);
                    assertEquals(TypedValue.applyDimension(TypedValue.COMPLEX_UNIT_SP, mode.equals("small") ? 12 : mode.equals("large") ? 15 : 13,
                            mermaid.source.getResources().getDisplayMetrics()), mermaid.source.getTextSize(), .02f);
                    assertSame(code, mermaid.source.getText()); assertEquals(1, Selection.getSelectionStart(code)); assertEquals(6, Selection.getSelectionEnd(code));
                    assertSame(picture, mermaid.diagram.getChildAt(0)); assertSame(drawable, image.content.image.getDrawable()); assertTrue(image.content.image.isReady());
                    assertSame(tile, thumbnails.getChildAt(0)); assertSame(thumbnail, ((android.widget.ImageView) ((ViewGroup) tile).getChildAt(0)).getDrawable());
                    assertEquals(80, tile.getWidth()); assertEquals(80, tile.getHeight()); assertEquals(2, loads.get()); assertEquals(0, actions.get());
                    assertTrue(image.isShowing()); assertTrue(mermaid.isShowing()); assertFalse(bitmap.isRecycled());
                }
            } finally { mermaid.dismiss(); image.dismiss(); bitmap.recycle(); }
        }
    }

    @Test public void systemFontScaleUsesRealSPAndDoesNotReplaceThePeopleEditor() throws Exception {
        try (Harness h = new Harness()) {
            NativePeopleModel model = new NativePeopleModel();
            AtomicInteger drafts = new AtomicInteger(), sends = new AtomicInteger();
            NativePeoplePanel people = new NativePeoplePanel(h.ui, model, id -> new JSONObject(), null,
                    bounds -> {}, id -> {}, value -> drafts.incrementAndGet(), sends::incrementAndGet,
                    () -> {}, () -> {}, () -> {});
            h.root.addView(people, new LinearLayout.LayoutParams(-1, 700)); frames(h.root);
            people.editor.setText("中日 English draft\nSecond line"); people.editor.requestFocus(); people.editor.setSelection(2, 8);
            Editable buffer = people.editor.getText(); int initial = drafts.get();
            android.content.res.Configuration original = new android.content.res.Configuration(h.root.getResources().getConfiguration());
            android.util.DisplayMetrics metrics = new android.util.DisplayMetrics(); metrics.setTo(h.root.getResources().getDisplayMetrics());
            try {
                android.content.res.Configuration large = new android.content.res.Configuration(original); large.fontScale = 1.4f;
                h.root.getResources().updateConfiguration(large, metrics);
                h.update("large", "compact"); size(people.editor, 18);
                assertSame(buffer, people.editor.getText()); assertEquals(2, people.editor.getSelectionStart());
                assertEquals(8, people.editor.getSelectionEnd()); assertEquals(initial, drafts.get()); assertEquals(0, sends.get());
                assertTrue(people.editor.getHeight() >= people.editor.getLineHeight() * people.editor.getLineCount()
                        + people.editor.getCompoundPaddingTop() + people.editor.getCompoundPaddingBottom());
            } finally { h.root.getResources().updateConfiguration(original, metrics); }
        }
    }
}
