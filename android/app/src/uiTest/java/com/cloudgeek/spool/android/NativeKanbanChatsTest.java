package com.cloudgeek.spool.android;

import static org.junit.Assert.*;
import android.app.Activity;
import android.os.Looper;
import android.view.*;
import android.widget.*;
import java.util.*;
import org.json.*;
import org.junit.Test;
import org.junit.runner.RunWith;
import org.robolectric.*;
import org.robolectric.annotation.Config;

@RunWith(RobolectricTestRunner.class)
@Config(sdk=35)
public class NativeKanbanChatsTest {
    @Test @Config(sdk = {26, 28})
    public void hanStartsReferenceCompletionOnOlderAndroid() {
        for (String prefix : List.of("", " ", "(", "（", "看", "𠀀")) {
            String text = prefix + "#12 later";
            NativeKanbanMentions.Range range = NativeKanbanMentions.range(text, prefix.length() + 3);
            assertNotNull(text, range);
            assertEquals(prefix.length(), range.start);
            assertEquals(prefix.length() + 3, range.end);
            assertEquals("12", range.query);
        }
        for (String text : List.of("x#12", "あ#12", "🙂#12")) {
            assertNull(text, NativeKanbanMentions.range(text, text.length()));
        }
    }

    private void idle(){Shadows.shadowOf(Looper.getMainLooper()).idle();}
    private void layout(View view){view.measure(View.MeasureSpec.makeMeasureSpec(900,View.MeasureSpec.EXACTLY),View.MeasureSpec.makeMeasureSpec(900,View.MeasureSpec.EXACTLY));view.layout(0,0,900,900);}
    private View text(View root,String value){if(root instanceof TextView&&((TextView)root).getText().toString().equals(value))return root;if(root instanceof ViewGroup)for(int i=0;i<((ViewGroup)root).getChildCount();i++){View found=text(((ViewGroup)root).getChildAt(i),value);if(found!=null)return found;}return null;}

    @Test @org.robolectric.annotation.GraphicsMode(org.robolectric.annotation.GraphicsMode.Mode.NATIVE)
    public void completionInsertsAtCaretAndRetainsAgentMenu() throws Exception {
        try(var controller=Robolectric.buildActivity(Activity.class).setup()){
            NativeUi ui=new NativeUi(controller.get(),false,"en");
            NativeUi.Composer composer=ui.new Composer("Message",()->{},()->{},()->{},()->{});
            LinearLayout page=ui.column();page.addView(composer);controller.get().setContentView(page);layout(page);
            List<String> paths=new ArrayList<>();List<NativeFileBrowser.Completion> pending=new ArrayList<>();
            NativeComposerCommands.ClientMenu fallback=new NativeComposerCommands.ClientMenu(){
                public List<NativeSlashCommand> suggestions(String text){return text.startsWith("@")?List.of(new NativeSlashCommand("agent","Local agent","","bot",true,false)):null;}
                public void select(NativeSlashCommand command){} public boolean canBack(){return false;} public boolean back(){return false;} public boolean commandsEnabled(){return true;}
            };
            NativeKanbanMentions mentions=new NativeKanbanMentions(ui,composer,(path,done)->{paths.add(path);pending.add(done);},fallback);
            List<JSONObject> selectedThreads=new ArrayList<>();
            composer.commands.clientMenu=mentions;mentions.bind("account","project",true,selectedThreads);composer.commands.bind(true,false,false);
            String original = "Log mentions #12. Fix #login later";
            composer.input.requestFocus();composer.input.setText(original);composer.input.setSelection(original.indexOf("#login")+6);composer.commands.refresh();
            assertTrue(paths.get(paths.size()-1).contains("active=true&search=login"));
            String longTitle="Fix login "+"Long requirement title with acceptance details. ".repeat(30);
            pending.get(pending.size()-1).done(new JSONObject().put("items",new JSONArray().put(new JSONObject().put("id","one").put("number",12).put("title",longTitle))).put("next_cursor",""),null);
            idle();assertTrue(composer.commands.menu.isShowing());assertEquals("#12 "+longTitle,composer.commands.options.get(0).title.getText().toString());
            String completed = "Log mentions #12. Fix #12  later";
            composer.commands.select();assertEquals(completed,composer.input.getText().toString());assertEquals(completed.indexOf("  later")+1,composer.input.getSelectionStart());TextView selected=(TextView)text(composer.box,"#12 "+longTitle);assertNotNull(selected);layout(page);assertEquals("selected title is one line",1,selected.getLayout().getLineCount());assertTrue("long selected title is ellipsized; width="+selected.getWidth()+" text width="+selected.getPaint().measureText(selected.getText().toString()),selected.getLayout().getEllipsisCount(0)>0);assertEquals("#12 "+longTitle,selected.getTooltipText().toString());
            assertEquals("[\"one\"]",NativeKanbanMentions.selectedIDs(selectedThreads).toString());
            View remove = ((ViewGroup) selected.getParent()).getChildAt(2);
            assertEquals("Remove reference to #12", remove.getContentDescription());
            assertTrue(remove.performClick());
            assertEquals(completed, composer.input.getText().toString());
            assertEquals(completed.indexOf("  later")+1, composer.input.getSelectionStart());
            assertTrue(selectedThreads.isEmpty());
            assertNull(text(composer.box,"#12 "+longTitle));
            composer.input.setText(original);composer.input.setSelection(original.indexOf("#login")+6);composer.commands.refresh();
            pending.get(pending.size()-1).done(new JSONObject().put("items",new JSONArray().put(new JSONObject().put("id","one").put("number",12).put("title",longTitle))),null);
            idle();composer.commands.select();
            assertFalse(selectedThreads.isEmpty());
            String codeExample = "> ~~~\n> #12\n> ~~~\n\nUse ``code\n#12 ``";
            composer.input.setText(codeExample);
            composer.commands.refresh();
            assertNull(text(composer.box, "#12 " + longTitle));
            assertTrue(selectedThreads.isEmpty());
            composer.input.setText(codeExample + " then #12");
            composer.commands.refresh();
            assertNull("typing the same number must not revive a past selection",text(composer.box, "#12 " + longTitle));
            composer.input.setText("@local");composer.input.setSelection(6);composer.commands.refresh();assertEquals("Local agent",composer.commands.options.get(0).title.getText().toString());
            composer.input.setText("#");composer.input.setSelection(1);composer.commands.refresh();NativeFileBrowser.Completion stale=pending.get(pending.size()-1);
            mentions.bind("another-account","another-project",true);
            stale.done(new JSONObject().put("items",new JSONArray().put(new JSONObject().put("number",999).put("title","Private item"))),null);
            composer.commands.refresh();assertNull(text(composer.commands.menu.content,"#999 Private item"));
            for(String value:List.of("`#12","```go\n#12","https://example/#12","foo#12"))assertNull(value,NativeKanbanMentions.range(value,value.length()));
            composer.commands.menu.dismiss();
        }
    }

    @Test public void completionIgnoresMultilineCodeSpansAndNestedFences() {
        for (String text : List.of(
                "Use ``code\n#12 `` then #12",
                "- ````go #12\n  ```\n  #12\n  ````\n\n#12",
                "> > ~~~\r\n> > #12\r\n> > ~~~\r\n\r\n#12",
                "> ~~~\n> #12\n#12")) {
            int start = text.lastIndexOf("#12");
            for (int hidden = text.indexOf("#12"); hidden < start; hidden = text.indexOf("#12", hidden + 3)) {
                assertNull(text, NativeKanbanMentions.range(text, hidden + 3));
            }
            NativeKanbanMentions.Range visible = NativeKanbanMentions.range(text, text.length());
            assertNotNull(text, visible);
            assertEquals(start, visible.start);
            assertEquals(text.length(), visible.end);
            assertEquals("12", visible.query);
        }
        for (String unfinishedFence : List.of("> ~~~\n> #12", "> ~~~\n> #12\n")) {
            assertNull(NativeKanbanMentions.range(unfinishedFence, unfinishedFence.length()));
        }
        String afterUnmatched = "Use `code\n\nThen #12";
        assertNotNull(NativeKanbanMentions.range(afterUnmatched, afterUnmatched.length()));
    }

    @Test @org.robolectric.annotation.GraphicsMode(org.robolectric.annotation.GraphicsMode.Mode.NATIVE)
    public void linkedConversationHeaderPersistsWithoutDraftReferencesAndRejectsStaleReads() throws Exception {
        try(var controller=Robolectric.buildActivity(Activity.class).setup()){
            NativeUi ui=new NativeUi(controller.get(),false,"en");
            NativeUi.Composer composer=ui.new Composer("Message",()->{},()->{},()->{},()->{});
            LinearLayout page=ui.column();page.addView(composer);controller.get().setContentView(page);layout(page);
            List<String> paths=new ArrayList<>();List<NativeFileBrowser.Completion> pending=new ArrayList<>();
            NativeKanbanMentions mentions=new NativeKanbanMentions(ui,composer,(path,done)->{paths.add(path);pending.add(done);},null);
            List<JSONObject> selections=new ArrayList<>();composer.commands.clientMenu=mentions;composer.commands.bind(true,false,false);
            mentions.bind("account","project",true,selections);
            mentions.bindConversation("account","project","linked",new JSONArray().put("one"),true);
            assertEquals(List.of("/api/chats/linked/kanban-items"),paths);
            String longTitle="Current requirement "+"Requirement details. ".repeat(40);
            JSONObject linked=new JSONObject().put("items",new JSONArray().put(new JSONObject().put("id","one").put("number",12).put("title",longTitle)));
            pending.get(0).done(linked,null);idle();layout(page);
            TextView title=(TextView)text(composer.box,"#12 "+longTitle);assertNotNull(title);
            assertEquals(1,title.getLayout().getLineCount());assertTrue(title.getLayout().getEllipsisCount(0)>0);assertEquals("#12 "+longTitle,title.getTooltipText().toString());
            assertEquals("persistent context has no draft removal button",2,((ViewGroup)title.getParent()).getChildCount());
            composer.input.setText("Discuss this requirement");composer.commands.refresh();
            composer.input.setText("");composer.commands.refresh();
            assertNotNull(text(composer.box,"#12 "+longTitle));assertTrue(selections.isEmpty());
            mentions.bindConversation("account","project","linked",new JSONArray().put("one"),true);
            assertEquals("typing does not reload metadata",1,paths.size());
            // Hide failed metadata reads, then restore even when the returned title is unchanged.
            Shadows.shadowOf(Looper.getMainLooper()).idleFor(5,java.util.concurrent.TimeUnit.SECONDS);
            pending.get(1).done(null,new java.io.IOException("temporary failure"));idle();
            assertNull(text(composer.box,"#12 "+longTitle));
            Shadows.shadowOf(Looper.getMainLooper()).idleFor(5,java.util.concurrent.TimeUnit.SECONDS);
            pending.get(2).done(linked,null);idle();assertNotNull(text(composer.box,"#12 "+longTitle));
            Shadows.shadowOf(Looper.getMainLooper()).idleFor(5,java.util.concurrent.TimeUnit.SECONDS);
            NativeFileBrowser.Completion stale=pending.get(3);
            mentions.bindConversation("account","project","ordinary",new JSONArray(),true);
            assertNull(text(composer.box,"#12 "+longTitle));
            stale.done(linked,null);idle();assertNull(text(composer.box,"#12 "+longTitle));
            assertEquals("ordinary chats do not request linked cards",4,paths.size());
        }
    }

    @Test
    @Config(shadows = {MainActivityGoalTest.ShadowClient.class, MainActivityGoalTest.ShadowSeq.class,
            MainActivityQueueTest.ShadowRemoteAgents.class})
    @org.robolectric.annotation.GraphicsMode(org.robolectric.annotation.GraphicsMode.Mode.NATIVE)
    public void activityBindsThePersistedConversationItemsOutsideTheDraft() throws Exception {
        try(var h=new MainActivityGoalTest.Harness(true)){
            h.<JSONObject>get("chat").put("kanban_item_ids",new JSONArray().put("one"));
            h.call("updateComposer");
            MainActivityGoalTest.ShadowClient.response=envelope(200,new JSONObject().put("items",new JSONArray()
                    .put(new JSONObject().put("id","one").put("number",12).put("title","Current requirement"))));
            h.io.run();
            assertNotNull(text(h.composer().box,"#12 Current requirement"));
            assertEquals("",h.composer().input.getText().toString());
            h.composer().input.setText("Discuss this requirement");h.composer().input.setText("");
            assertNotNull(text(h.composer().box,"#12 Current requirement"));
            JSONObject previous = h.get("chat");
            JSONObject deleted = new JSONObject().put("id", previous.optString("id"))
                    .put("updated_at", previous.optLong("updated_at") + 1).put("kanban_item_ids", new JSONArray());
            org.robolectric.util.ReflectionHelpers.callInstanceMethod(h.activity, "receiveChatEvent",
                    org.robolectric.util.ReflectionHelpers.ClassParameter.from(String.class, "metadata"),
                    org.robolectric.util.ReflectionHelpers.ClassParameter.from(JSONObject.class, deleted));
            assertEquals(0, h.<JSONObject>get("chat").getJSONArray("kanban_item_ids").length());
            assertNull(text(h.composer().box,"#12 Current requirement"));
        }
    }

    @Test public void itemRowRevealsNewChatOnHoverOrFocusAndKeepsTouchAccessible() {
        try(var controller=Robolectric.buildActivity(Activity.class).setup()) {
            Activity activity=controller.get();
            Shadows.shadowOf(activity.getPackageManager()).setSystemFeature(android.content.pm.PackageManager.FEATURE_TOUCHSCREEN,false);
            NativeUi ui=new NativeUi(activity,false,"en");
            List<String> actions=new ArrayList<>();
            NativeKanbanThreadRow row=new NativeKanbanThreadRow(ui,"#12 Fix login","New chat for #12",false,true,()->actions.add("expand"),()->actions.add("create"));
            LinearLayout page=ui.column();page.setFocusableInTouchMode(true);page.addView(row,new LinearLayout.LayoutParams(-1,-2));activity.setContentView(page);layout(page);page.requestFocus();idle();
            assertEquals(0f,row.create.getAlpha(),0f);assertFalse(row.create.isClickable());
            int initial=((android.graphics.drawable.GradientDrawable)row.getBackground().getCurrent()).getColor().getDefaultColor();
            for(int action:new int[]{MotionEvent.ACTION_HOVER_ENTER,MotionEvent.ACTION_HOVER_EXIT}) {
                MotionEvent event=MotionEvent.obtain(0,0,action,1,1,0);event.setSource(InputDevice.SOURCE_MOUSE);row.dispatchHoverEvent(event);event.recycle();
                boolean hovered=action==MotionEvent.ACTION_HOVER_ENTER;
                assertEquals(hovered?1f:0f,row.create.getAlpha(),0f);assertEquals(hovered,row.create.isClickable());
                int color=((android.graphics.drawable.GradientDrawable)row.getBackground().getCurrent()).getColor().getDefaultColor();assertEquals(hovered?ui.hover:initial,color);
            }
            row.toggle.requestFocus();assertEquals(1f,row.create.getAlpha(),0f);page.requestFocus();assertEquals(0f,row.create.getAlpha(),0f);
            MotionEvent touch=MotionEvent.obtain(0,0,MotionEvent.ACTION_DOWN,1,1,0);touch.setSource(InputDevice.SOURCE_TOUCHSCREEN);row.dispatchTouchEvent(touch);touch.recycle();
            assertEquals(1f,row.create.getAlpha(),0f);assertTrue(row.create.isClickable());
            row.create.performClick();assertEquals(List.of("create"),actions);
            row.toggle.performClick();assertEquals(List.of("create","expand"),actions);
        }
    }

    @Test
    @Config(shadows = {MainActivityGoalTest.ShadowClient.class, MainActivityGoalTest.ShadowSeq.class})
    @org.robolectric.annotation.GraphicsMode(org.robolectric.annotation.GraphicsMode.Mode.NATIVE)
    public void itemChatStartsAsRemovableLocalDraftAndLinksOnlyOnSend() throws Exception {
        for (boolean remove : List.of(false, true)) try (var h = new MainActivityGoalTest.Harness(true)) {
            newThreadChat(h, "a");
            assertEquals("", h.<String>get("chatID"));
            assertNull(h.get("chat"));
            assertEquals("", h.composer().input.getText().toString());
            assertFalse(h.composer().send.isEnabled());
            TextView title = (TextView) text(h.composer().box, "#12 Selected item");
            assertNotNull(title);
            assertEquals("draft context is removable", 3, ((ViewGroup) title.getParent()).getChildCount());
            MainActivityGoalTest.ShadowClient.response = envelope(200, new JSONObject().put("default", "ask")
                    .put("modes", new JSONArray().put(new JSONObject().put("id", "ask").put("available", true))));
            while (!h.io.jobs.isEmpty()) { h.io.jobs.remove(0).run(); idle(); }
            assertTrue(MainActivityGoalTest.ShadowClient.calls.stream().noneMatch(call -> call.get(0).equals("POST")));
            if (remove) {
                assertTrue(((ViewGroup) title.getParent()).getChildAt(2).performClick());
                assertNull(text(h.composer().box, "#12 Selected item"));
            }
            MainActivityGoalTest.ShadowClient.responder = call -> {
                try { return envelope(200, h.chat("created-chat")); }
                catch (Exception error) { throw new AssertionError(error); }
            };
            h.send("Solve this requirement");
            h.io.run();
            List<List<String>> calls = MainActivityGoalTest.ShadowClient.calls;
            List<String> create = calls.stream().filter(call -> call.get(0).equals("POST") && call.get(1).equals("/api/chats")).findFirst().orElseThrow();
            assertFalse(new JSONObject(create.get(2)).has("kanban_item_id"));
            List<String> message = calls.stream().filter(call -> call.get(1).equals("/api/chats/created-chat/messages")).findFirst().orElseThrow();
            JSONObject body = new JSONObject(message.get(2));
            assertEquals("Solve this requirement", body.getString("message"));
            if (remove) assertFalse(body.has("kanban_item_ids"));
            else assertEquals("[\"a\"]", body.getJSONArray("kanban_item_ids").toString());
        }
    }

    @Test
    @Config(shadows = {MainActivityGoalTest.ShadowClient.class, MainActivityGoalTest.ShadowSeq.class})
    @org.robolectric.annotation.GraphicsMode(org.robolectric.annotation.GraphicsMode.Mode.NATIVE)
    public void itemDraftRespectsPermissionsAndCanBeReplacedWithoutSaving() throws Exception {
        try (var h = new MainActivityGoalTest.Harness(true)) {
            h.<JSONArray>get("projects").getJSONObject(0).put("can_create", false);
            newThreadChat(h, "a");
            assertEquals("chat-one", h.<String>get("chatID"));
            assertTrue(h.io.jobs.isEmpty());
            h.<JSONArray>get("projects").getJSONObject(0).put("can_create", true);
            newThreadChat(h, "a");
            newThreadChat(h, "b");
            Object draft = org.robolectric.util.ReflectionHelpers.callInstanceMethod(h.activity, "draft");
            List<JSONObject> context = org.robolectric.util.ReflectionHelpers.getField(draft, "contextThreads");
            assertEquals("b", context.get(0).getString("id"));
            assertEquals(1, context.size());
            assertTrue(MainActivityGoalTest.ShadowClient.calls.stream().noneMatch(call -> call.get(0).equals("POST")));
        }
    }

    @Test
    @Config(shadows = {MainActivityGoalTest.ShadowClient.class, MainActivityGoalTest.ShadowSeq.class,
            MainActivityQueueTest.ShadowRemoteAgents.class})
    @org.robolectric.annotation.GraphicsMode(org.robolectric.annotation.GraphicsMode.Mode.NATIVE)
    public void explicitSendAndSteerBypassKanbanCompletion() throws Exception {
        for (String delivery : List.of("send", "steer")) try (var h = new MainActivityGoalTest.Harness(true)) {
            if (delivery.equals("steer")) {
                h.<JSONObject>get("chat").put("status", "running").put("turns", new JSONArray().put(new JSONObject()
                        .put("id", "active").put("status", "running").put("user_id", "alice").put("backend", "codex")));
                h.call("renderChat");
            }
            NativeUi.Composer composer = h.composer();
            NativeMarkwonHistoryTest.layout(h.get("root"));
            composer.input.requestFocus();
            composer.input.setText("Use #log"); composer.input.setSelection(composer.input.length());
            MainActivityGoalTest.ShadowClient.response = envelope(200, new JSONObject().put("items", new JSONArray()
                    .put(new JSONObject().put("id", "a").put("number", 12).put("title", "Log item"))));
            while (!h.io.jobs.isEmpty()) { h.io.jobs.remove(0).run(); idle(); }
            assertTrue(composer.commands.menu.isShowing());
            assertEquals("#12 Log item", composer.commands.options.get(0).title.getText().toString());
            if (delivery.equals("send")) {
                assertTrue(composer.send.isEnabled());
                assertTrue(composer.send.performClick());
            } else {
                assertTrue(composer.input.dispatchKeyEvent(new KeyEvent(0, 0, KeyEvent.ACTION_DOWN,
                        KeyEvent.KEYCODE_ENTER, 0, KeyEvent.META_CTRL_ON)));
            }
            MainActivityGoalTest.ShadowClient.response = envelope(409, new JSONObject().put("error", "Mock rejection"));
            h.io.run();
            List<String> request = MainActivityGoalTest.ShadowClient.calls.get(MainActivityGoalTest.ShadowClient.calls.size() - 1);
            assertEquals(List.of("POST", "/api/chats/chat-one/messages"), request.subList(0, 2));
            assertEquals("Use #log", lastPayload().getString("message"));
            assertFalse(lastPayload().has("kanban_item_ids"));
            assertEquals(delivery.equals("steer") ? "steer" : "", lastPayload().optString("delivery"));
        }
    }

    @Test
    @Config(shadows = {MainActivityGoalTest.ShadowClient.class, MainActivityGoalTest.ShadowSeq.class,
            MainActivityQueueTest.ShadowRemoteAgents.class})
    @org.robolectric.annotation.GraphicsMode(org.robolectric.annotation.GraphicsMode.Mode.NATIVE)
    public void sendAndSteerCarryOnlyTheCurrentDraftSelection() throws Exception {
        for (boolean selected : List.of(false,true)) for (boolean upload : List.of(false,true)) for (String delivery : List.of("send","steer")) try (var h = new MainActivityGoalTest.Harness(true)) {
            if (delivery.equals("steer")) {
                h.<JSONObject>get("chat").put("status","running").put("turns",new JSONArray().put(new JSONObject()
                        .put("id","active").put("status","running").put("user_id","alice").put("backend","codex")));
                h.call("renderChat");
            }
            NativeUi.Composer composer=h.composer();NativeMarkwonHistoryTest.layout(h.get("root"));
            composer.input.requestFocus();composer.input.setText("Use #12");composer.input.setSelection(composer.input.length());
            MainActivityGoalTest.ShadowClient.response=envelope(200,new JSONObject().put("items",new JSONArray()
                    .put(new JSONObject().put("id","a").put("number",12).put("title","Selected item"))));
            while(!h.io.jobs.isEmpty()){h.io.jobs.remove(0).run();idle();}
            if(selected)composer.commands.select();
            if(upload){
                Class<?> type=Class.forName("com.cloudgeek.spool.android.MainActivity$Attachment");
                Object file=org.robolectric.util.ReflectionHelpers.callConstructor(type,
                        org.robolectric.util.ReflectionHelpers.ClassParameter.from(String.class,"notes.txt"),
                        org.robolectric.util.ReflectionHelpers.ClassParameter.from(String.class,"text/plain"),
                        org.robolectric.util.ReflectionHelpers.ClassParameter.from(byte[].class,new byte[]{65}));
                org.robolectric.util.ReflectionHelpers.<List<Object>>getField(org.robolectric.util.ReflectionHelpers.callInstanceMethod(h.activity,"draft"),"files").add(file);
                h.call("updateComposer");
            }
            String expected=composer.input.getText().toString();
            if(delivery.equals("send"))assertTrue(composer.send.performClick());
            else assertTrue(composer.input.dispatchKeyEvent(new KeyEvent(0,0,KeyEvent.ACTION_DOWN,KeyEvent.KEYCODE_ENTER,0,KeyEvent.META_CTRL_ON)));
            MainActivityGoalTest.ShadowClient.response=envelope(409,new JSONObject().put("error","Mock rejection"));h.io.run();
            JSONObject fields=upload?lastPayload().getJSONObject("fields"):lastPayload();
            assertEquals(expected,fields.getString("message"));
            if(!selected)assertFalse(fields.has("kanban_item_ids"));
            else assertEquals("[\"a\"]",upload?fields.getString("kanban_item_ids"):fields.getJSONArray("kanban_item_ids").toString());
        }
    }

    private void newThreadChat(MainActivityGoalTest.Harness h, String item) throws JSONException {
        org.robolectric.util.ReflectionHelpers.callInstanceMethod(h.activity, "newThreadChat",
                org.robolectric.util.ReflectionHelpers.ClassParameter.from(String.class, "project-one"),
                org.robolectric.util.ReflectionHelpers.ClassParameter.from(JSONObject.class, new JSONObject().put("id", item).put("number", 12).put("title", "Selected item")));
    }

    private String envelope(int status, JSONObject value) throws JSONException {
        return new JSONObject().put("status", status).put("body", value.toString()).toString();
    }

    private JSONObject lastPayload() throws JSONException {
        List<List<String>> calls = MainActivityGoalTest.ShadowClient.calls;
        return new JSONObject(calls.get(calls.size() - 1).get(2));
    }

    @Test public void relatedNavigationPreservesPagesAndDropsStaleAccountReplies() throws Exception {
        List<String> paths=new ArrayList<>();List<NativeFileBrowser.Completion> pending=new ArrayList<>();
        NativeKanbanNavigation navigation=new NativeKanbanNavigation((path,done)->{paths.add(path);pending.add(done);},()->{});
        navigation.scope("one");String path=NativeKanbanNavigation.path("project");navigation.load(path,false);
        pending.get(0).done(new JSONObject().put("items",new JSONArray().put(new JSONObject().put("id","a"))).put("next_cursor","a"),null);
        navigation.load(path,true);
        pending.get(1).done(new JSONObject().put("items",new JSONArray().put(new JSONObject().put("id","b"))).put("next_cursor","b"),null);
        assertTrue(paths.get(2).endsWith("&after=b"));
        pending.get(2).done(new JSONObject().put("items",new JSONArray().put(new JSONObject().put("id","c"))).put("next_cursor",""),null);
        assertEquals(2,navigation.page(path).getJSONArray("items").length());
        navigation.load(path,false);navigation.scope("two");
        pending.get(3).done(new JSONObject().put("items",new JSONArray().put(new JSONObject().put("id","private"))).put("next_cursor",""),null);
        assertNull(navigation.page(path));navigation.close();
    }

    @Test public void failedThreadMetadataWithoutAnErrorMessageCanBeRetried() throws Exception {
        List<NativeFileBrowser.Completion> pending=new ArrayList<>();
        NativeKanbanNavigation navigation=new NativeKanbanNavigation((path,done)->pending.add(done),()->{});
        String path=NativeKanbanNavigation.path("project");
        navigation.load(path,false);
        pending.get(0).done(null,new java.io.IOException());
        assertEquals("Unable to load threads",navigation.error(path));
        assertNull(navigation.page(path));
        navigation.load(path,false);
        assertEquals(2,pending.size());
        pending.get(1).done(new JSONObject().put("items",new JSONArray()).put("next_cursor",""),null);
        assertEquals("",navigation.error(path));
        assertNotNull(navigation.page(path));
        navigation.close();
    }

    @Test public void cardAndTableShowNumberAndOpenLocalDraft() throws Exception {
        try(var controller=Robolectric.buildActivity(Activity.class).setup()){
            NativeUi ui=new NativeUi(controller.get(),false,"en");
            JSONObject item=new JSONObject().put("id","one").put("number",12).put("title","Fix login").put("status","draft");
            JSONObject board=new JSONObject().put("items",new JSONArray().put(item)).put("collections",new JSONArray()).put("views",new JSONArray()).put("can_edit",true);
            List<String> writes=new ArrayList<>(),opened=new ArrayList<>();
            JSONObject emptyChats=new JSONObject().put("items",new JSONArray()).put("next_cursor","");
            NativeKanbanWorkspace window=new NativeKanbanWorkspace(ui,"project","owner","Example",(path,done)->done.done(path.endsWith("/chats")?emptyChats:board,null),(path,body,done)->{writes.add(path);try{done.done(new JSONObject().put("id","chat-one"),null);}catch(Exception error){throw new AssertionError(error);}});
            window.openSession=opened::add;window.newThreadChat=selected->opened.add(selected.optString("id"));window.show();idle();View root=window.getWindow().getDecorView();layout(root);
            View title=text(root,"#12 Fix login");assertNotNull(title);((View)title.getParent()).performClick();idle();
            assertNotNull(text(root,"Related chats"));View create=text(root,"New chat for #12");assertNotNull(create);create.performClick();
            assertTrue(writes.isEmpty());assertEquals(List.of("one"),opened);
            window.dismiss();
        }
    }

    @Test public void eachDetailsOpensTheSelectedItemWithoutCreatingAChat() throws Exception {
        try (var controller = Robolectric.buildActivity(Activity.class).setup()) {
            NativeUi ui = new NativeUi(controller.get(), false, "en");
            JSONObject a = new JSONObject().put("id", "a").put("number", 1).put("title", "First item").put("status", "draft");
            JSONObject b = new JSONObject().put("id", "b").put("number", 2).put("title", "Second item").put("status", "draft");
            JSONObject board = new JSONObject().put("items", new JSONArray().put(a).put(b)).put("can_edit", true);
            JSONObject emptyChats = new JSONObject().put("items", new JSONArray());
            List<NativeFileBrowser.Completion> pending = new ArrayList<>();
            List<String> writes = new ArrayList<>(), opened = new ArrayList<>();
            NativeKanbanWorkspace window = new NativeKanbanWorkspace(ui, "project", "owner", "Example",
                    (path, done) -> done.done(path.endsWith("/chats") ? emptyChats : board, null),
                    (path, body, done) -> { writes.add(path); pending.add(done); });
            window.openSession = opened::add;
            window.newThreadChat = item -> opened.add(item.optString("id"));
            window.show(); idle();
            try {
                View root = window.getWindow().getDecorView();
                layout(root);
                ((View) text(root, "#1 First item").getParent()).performClick();
                View firstCreate = text(root, "New chat for #1");
                assertTrue(firstCreate.performClick());
                assertTrue(firstCreate.isEnabled());
                assertTrue(text(root, "Back").performClick());
                layout(root);
                ((View) text(root, "#2 Second item").getParent()).performClick();
                View secondCreate = text(root, "New chat for #2");
                assertTrue(secondCreate.performClick());
                assertTrue(secondCreate.isEnabled());

                assertEquals(List.of("a", "b"), opened);
                assertTrue(writes.isEmpty());
                assertTrue(pending.isEmpty());
            } finally {
                window.dismiss();
            }
        }
    }
}
