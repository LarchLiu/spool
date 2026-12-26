package com.cloudgeek.spool.android;

import static org.junit.Assert.*;
import android.app.Activity;
import android.view.View;
import android.view.ViewGroup;
import android.widget.LinearLayout;
import java.util.ArrayList;
import java.util.List;
import org.commonmark.node.Node;
import org.commonmark.parser.IncludeSourceSpans;
import org.commonmark.parser.Parser;
import org.json.JSONArray;
import org.json.JSONObject;
import org.junit.Test;
import org.junit.runner.RunWith;
import org.robolectric.Robolectric;
import org.robolectric.annotation.Config;

@RunWith(org.robolectric.RobolectricTestRunner.class)
@Config(sdk = {26, 35})
public class NativeIUIAdmissionTest {
    private final Parser parser = Parser.builder().includeSourceSpans(IncludeSourceSpans.BLOCKS_AND_INLINES).build();
    private JSONObject part(String text, String origin, String phase) throws Exception {
        JSONObject part = new JSONObject().put("role", "assistant").put("kind", "text").put("text", text).put("id", "answer");
        if (origin != null) part.put("text_origin", origin);
        if (phase != null) part.put("phase", phase);
        return part;
    }
    private NativeTurnPresentation response(String status, JSONObject... parts) throws Exception {
        JSONArray all = new JSONArray(); for (JSONObject part : parts) all.put(part);
        return NativeTurnPresentation.response(all, 0, all.length(), new JSONObject().put("status", status));
    }
    @Test public void everyFragmentIncludingWhitespaceMustBeModelAndUncut() throws Exception {
        JSONObject first = part("```intelligent-ui", "model", "final_answer");
        JSONObject whitespace = part("\n", "model", null);
        JSONObject last = part("export default () => <Text>Hi</Text>;\n```", "model", null);
        NativeTurnPresentation value = response("running", first, whitespace, last);
        assertTrue(value.allModelAnswer); assertEquals(3, value.answerParts.size());
        assertEquals(first.getString("text") + "\n" + last.getString("text"), value.answer);
        for (String origin : new String[] {"local_command", "unknown", ""}) {
            whitespace.put("text_origin", origin); assertFalse(response("running", first, whitespace, last).allModelAnswer);
        }
        whitespace.remove("text_origin"); assertFalse(response("completed", first, whitespace, last).allModelAnswer);
        whitespace.put("text_origin", "model"); last.put("cut", true);
        assertFalse(response("completed", first, whitespace, last).allModelAnswer);
    }
    @Test public void runningUnphasedModelBodyStreamsButCommentaryAndCommandsStayReadonly() throws Exception {
        JSONObject model = part("Model body", "model", null);
        assertEquals("Model body", response("running", model).answer);
        assertTrue(response("running", model).allModelAnswer);
        assertEquals("", response("running", part("Command", "local_command", null)).answer);
        assertEquals("", response("running", part("Unknown", null, null)).answer);
        assertEquals("", response("running", part("Progress", "model", "commentary")).answer);
        assertFalse(response("completed", part("Command", "local_command", "final_answer")).allModelAnswer);
    }
    @Test public void fenceInspectionDistinguishesNewlineEofOpenAndInvalidSource() {
        String head = "```intelligent-ui\nexport default () => <Text>Hi</Text>;\n";
        assertEquals("open", NativeIUIContext.fenceState(parser.parse(head).getFirstChild(), head, 0));
        for (String suffix : new String[] {"```", "```\n", "````\r\n"}) {
            String source = head + suffix;
            assertEquals(suffix.endsWith("\n") ? "newline" : "eof", NativeIUIContext.fenceState(parser.parse(source).getFirstChild(), source, 0));
        }
        String tilde = "~~~intelligent-ui\ntext\n~~~~\n";
        assertEquals("newline", NativeIUIContext.fenceState(parser.parse(tilde).getFirstChild(), tilde, 0));
        assertEquals("invalid", NativeIUIContext.fenceState(parser.parse("ordinary").getFirstChild(), "ordinary", 0));
        Node node = parser.parse(head).getFirstChild(); assertEquals("invalid", NativeIUIContext.fenceState(node, "", 0));
    }
    @Test public void scopeIdentityIsBoundedAndPreservesUtf16DifferencesWithoutLeakingBodies() {
        NativeIUIContext.Owner owner = new NativeIUIContext.Owner(org.robolectric.RuntimeEnvironment.getApplication());
        String body = "private-body".repeat(100_000);
        NativeIUIContext first = owner.scope("doc", false, "server", "account", body);
        NativeIUIContext second = owner.scope("doc", false, "server", "account", body);
        assertTrue(first.sameScope(second)); assertTrue(first.scopeId.length() < 512); assertFalse(first.scopeId.contains("private-body"));
        assertFalse(owner.scope("doc", false, "\ud800").sameScope(owner.scope("doc", false, "\ufffd")));
        owner.reset(); assertFalse(first.valid()); assertFalse(first.sameScope(owner.scope("doc", false, "server", "account", body)));
    }
    @Test public void onlyTopLevelFencesReceiveContextAndCompletedOpenFenceStaysSource() {
        try (var controller = Robolectric.buildActivity(Activity.class).setup()) {
            NativeUi ui = new NativeUi(controller.get(), false, "en");
            NativeIUIContext context = ui.intelligentUI.scope("ai", true, false, "chat", "turn");
            String source = "```intelligent-ui\nexport default () => <Text>Hi</Text>;\n```\n\n> ```intelligent-ui\n> nested\n> ```\n";
            LinearLayout root = NativeMarkdown.interactive(ui, source, context, false, ignored -> {});
            List<NativeCodeBlock> blocks = codes(root); assertEquals(2, blocks.size());
            assertEquals(View.VISIBLE, blocks.get(0).sourceToggle.getVisibility());
            assertEquals(View.GONE, blocks.get(1).sourceToggle.getVisibility());
            NativeCodeBlock original = blocks.get(0);
            NativeMarkdown.bind(root, source + "\nMore text", ui.intelligentUI.scope("ai", false, true, "chat", "turn"));
            assertSame(original, codes(root).get(0));
            String open = "```intelligent-ui\nexport default () => <Text>Hi</Text>;";
            NativeMarkdown.bind(root, open, ui.intelligentUI.scope("ai", false, true, "chat", "turn"));
            assertEquals(View.GONE, codes(root).get(0).sourceToggle.getVisibility());
            ui.intelligentUI.reset(); assertFalse(context.valid());
        }
    }
    private static List<NativeCodeBlock> codes(View root) {
        List<NativeCodeBlock> result = new ArrayList<>(); collect(root, result); return result;
    }
    private static void collect(View root, List<NativeCodeBlock> result) {
        if (root instanceof NativeCodeBlock) result.add((NativeCodeBlock) root);
        else if (root instanceof ViewGroup) for (int i = 0; i < ((ViewGroup) root).getChildCount(); i++) collect(((ViewGroup) root).getChildAt(i), result);
    }
}
