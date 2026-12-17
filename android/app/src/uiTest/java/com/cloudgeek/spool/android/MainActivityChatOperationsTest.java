package com.cloudgeek.spool.android;

import static org.junit.Assert.*;
import android.os.Looper;
import android.view.View;
import android.view.ViewGroup;
import java.util.ArrayList;
import java.util.List;
import java.util.Set;
import org.json.JSONArray;
import org.json.JSONObject;
import org.junit.Test;
import org.junit.runner.RunWith;
import org.robolectric.Shadows;
import org.robolectric.annotation.Config;
import org.robolectric.annotation.GraphicsMode;
import org.robolectric.annotation.LooperMode;

/** Actual Activity reply footers and requests, replacing only the transport. */
@RunWith(org.robolectric.RobolectricTestRunner.class)
@Config(sdk = {26,35}, shadows = {MainActivityGoalTest.ShadowClient.class, MainActivityGoalTest.ShadowSeq.class})
@GraphicsMode(GraphicsMode.Mode.NATIVE)
@LooperMode(LooperMode.Mode.PAUSED)
public class MainActivityChatOperationsTest {
    private JSONObject seed(MainActivityGoalTest.Harness h, boolean replies, boolean local) throws Exception {
        JSONArray parts = new JSONArray(), turns = new JSONArray();
        for (int i=0; i<2; i++) {
            parts.put(new JSONObject().put("role","assistant").put("kind","text").put("text","Answer "+i));
            JSONObject turn = new JSONObject().put("id","turn-"+i).put("backend","acp:antigravity").put("status","completed")
                    .put("part_start",i).put("input_end",i).put("part_end",i+1);
            if (i==1 || replies) turn.put("fork_mode",i==1 ? "session" : "reply");
            turns.put(turn);
        }
        JSONObject chat = h.<JSONObject>get("chat").put("project_id","project-one").put("title","ACP conversation").put("backend","acp:antigravity")
                .put("can_edit",true).put("local_session",local).put("turns",turns)
                .put("transcript",new JSONObject().put("source","antigravity-native").put("parts",parts))
                .put("agent_state",new JSONObject().put("capabilities",new JSONObject().put("fork",true).put("rename",true)));
        h.set("backend","acp:antigravity"); h.set("chats",new JSONArray().put(NativeChatState.copy(chat))); h.call("render");
        Shadows.shadowOf(Looper.getMainLooper()).idle(); return chat;
    }
    private List<View> labeled(View root,String label) {
        List<View> result=new ArrayList<>();
        if (label.contentEquals(root.getContentDescription()==null ? "" : root.getContentDescription())) result.add(root);
        if (root instanceof ViewGroup) for(int i=0;i<((ViewGroup)root).getChildCount();i++) result.addAll(labeled(((ViewGroup)root).getChildAt(i),label));
        return result;
    }
    private List<View> buttons(MainActivityGoalTest.Harness h,String label) {
        View root=h.get("root"); root.measure(View.MeasureSpec.makeMeasureSpec(360,View.MeasureSpec.EXACTLY),View.MeasureSpec.makeMeasureSpec(800,View.MeasureSpec.EXACTLY));
        root.layout(0,0,360,800); root.getViewTreeObserver().dispatchOnPreDraw(); Shadows.shadowOf(Looper.getMainLooper()).idle();
        return labeled(root,h.<NativeUi>get("ui").t(label));
    }
    private String envelope(int status,JSONObject body) throws Exception {return new JSONObject().put("status",status).put("body",body.toString()).toString();}
    private Set<String> keys(JSONObject value) {java.util.HashSet<String> keys=new java.util.HashSet<>();value.keys().forEachRemaining(keys::add);return keys;}

    @Test public void fullForkOnlyOnLastReplyAndTitleOffersWholeFork() throws Exception {
        for(boolean markwon:new boolean[]{false,true}) for(boolean local:new boolean[]{false,true}) try(MainActivityGoalTest.Harness h=new MainActivityGoalTest.Harness(true, markwon)) {
            seed(h,false,local);
            assertEquals(0,buttons(h,"Fork from here").size()); assertEquals(1,buttons(h,"Fork conversation").size());
            h.<NativeUi.Header>get("workspaceHeader").titleAction.performClick(); NativeChatMenu menu=h.get("chatMenu");
            assertEquals(1,labeled(menu.popup.content,h.<NativeUi>get("ui").t("Fork conversation")).size()); menu.dismiss();
            assertTrue(MainActivityGoalTest.ShadowClient.calls.isEmpty());
        }
    }
    @Test public void replyAndCompleteForkSendOnlyTheirRequiredFieldsAndOpenIndependentChat() throws Exception {
        for(boolean local:new boolean[]{false,true}) for(boolean reply:new boolean[]{false,true}) try(MainActivityGoalTest.Harness h=new MainActivityGoalTest.Harness(true, false)) {
            JSONObject chat=seed(h,true,local);
            assertEquals(1,buttons(h,"Fork from here").size()); assertEquals(1,buttons(h,"Fork conversation").size());
            View button=buttons(h,reply ? "Fork from here" : "Fork conversation").get(0); assertTrue(button.performClick());
            JSONObject fork=NativeChatState.copy(chat).put("id","fork-chat").put("title","Forked chat").put("local_session",false);
            MainActivityGoalTest.ShadowClient.response=envelope(200,fork); h.io.run();
            List<String> request=MainActivityGoalTest.ShadowClient.calls.get(0);
            assertEquals(List.of("POST","/api/chats/chat-one/fork"),request.subList(0,2));
            JSONObject body=new JSONObject(request.get(2));
            assertEquals(reply ? Set.of("backend","turn_id") : Set.of("backend"),keys(body));
            if(reply) assertEquals("turn-0",body.getString("turn_id"));
            assertEquals("fork-chat",h.<String>get("chatID"));
            JSONArray listed=h.get("chats");
            assertEquals("fork-chat",listed.getJSONObject(0).getString("id"));
            assertEquals(2,listed.length());
        }
    }
    @Test public void modeChangesRebindFootersAndReadOnlyChatsHideActions() throws Exception {
        try(MainActivityGoalTest.Harness h=new MainActivityGoalTest.Harness(true, false)) {
            JSONObject chat=seed(h,true,true);
            chat.getJSONArray("turns").getJSONObject(0).remove("fork_mode"); h.call("renderChat");
            assertEquals(0,buttons(h,"Fork from here").size()); assertEquals(1,buttons(h,"Fork conversation").size());
            chat.put("can_edit",false); h.call("renderChat"); assertEquals(0,buttons(h,"Fork conversation").size());
            chat.put("can_edit",true).put("queued_messages",new JSONArray().put(new JSONObject().put("id","queued"))); h.call("renderChat");
            View button=buttons(h,"Fork conversation").get(0); assertFalse(button.isEnabled());
            chat.remove("queued_messages");
            chat.getJSONObject("agent_state").put("pending_approval",new JSONObject().put("id","appr-1")); h.call("renderChat");
            assertFalse(buttons(h,"Fork conversation").get(0).isEnabled());
            chat.getJSONObject("agent_state").remove("pending_approval");
            chat.getJSONArray("turns").getJSONObject(1).put("pending_approval",new JSONObject().put("id","appr-2")); h.call("renderChat");
            assertFalse(buttons(h,"Fork conversation").get(0).isEnabled());
            chat.getJSONArray("turns").getJSONObject(1).remove("pending_approval");
            h.set("connected",false); h.call("renderChat");
            assertFalse(buttons(h,"Fork conversation").get(0).isEnabled());
            h.set("connected",true); h.set("chatActionPending","chat-one"); h.call("renderChat");
            assertFalse(buttons(h,"Fork conversation").get(0).isEnabled());
            h.set("chatActionPending",""); h.call("renderChat");
            assertTrue(buttons(h,"Fork conversation").get(0).isEnabled());
        }
    }
    @Test public void metadataRevocationRebindsMarkwonFooterAndBlocksStaleClick() throws Exception {
        try(MainActivityGoalTest.Harness h=new MainActivityGoalTest.Harness(true, true)) {
            JSONObject chat=seed(h,true,false);
            View oldButton=buttons(h,"Fork from here").get(0);
            JSONObject metadata=new JSONObject().put("id",chat.getString("id")).put("updated_at",100).put("can_edit",false);
            NativeChatState.Merge merge=NativeChatState.eventTracked(chat,"metadata",metadata);
            assertNull("can_edit revocation must rebind footers",merge.changedTurns);
            // Even before rebinding, clicking a previously captured button validates against current this.chat.
            h.set("chat",merge.chat);
            oldButton.performClick();
            assertTrue(h.io.jobs.isEmpty());
            assertTrue(MainActivityGoalTest.ShadowClient.calls.isEmpty());
            h.set("pendingRebinds",merge.changedTurns); h.call("renderChat");
            assertEquals(0,buttons(h,"Fork from here").size());
            assertEquals(0,buttons(h,"Fork conversation").size());
        }
    }
    @Test public void footerRetainsForkLabelBeforeButtonCreation() throws Exception {
        try(MainActivityGoalTest.Harness h=new MainActivityGoalTest.Harness(true, false)) {
            NativeUi ui=h.get("ui");
            NativeMessageFooter footer=new NativeMessageFooter(ui,false,null,"Answer",0);
            footer.forkLabel("Fork conversation");
            footer.fork(() -> {}, false);
            assertEquals(1,labeled(footer,ui.t("Fork conversation")).size());
            assertEquals(0,labeled(footer,ui.t("Fork from here")).size());
        }
    }
    @Test public void staleReplyActionAndFailuresKeepSelectionAndShowError() throws Exception {
        try(MainActivityGoalTest.Harness h=new MainActivityGoalTest.Harness(true, false)) {
            JSONObject chat=seed(h,true,true);
            View old=buttons(h,"Fork from here").get(0);
            chat.put("can_edit",false); old.performClick(); assertTrue(h.io.jobs.isEmpty());
            chat.put("can_edit",true); h.call("renderChat"); buttons(h,"Fork from here").get(0).performClick();
            MainActivityGoalTest.ShadowClient.response=envelope(409,new JSONObject().put("error","Selected reply unavailable")); h.io.run();
            assertEquals("chat-one",h.<String>get("chatID")); assertEquals(1,MainActivityGoalTest.ShadowClient.calls.size());
            assertTrue(h.<String>get("goalError").contains("Selected reply unavailable"));
        }
    }

    @Test public void renameStillWaitsForAgentConfirmation() throws Exception {
        try(MainActivityGoalTest.Harness h=new MainActivityGoalTest.Harness(true,false)) {
            JSONObject chat=seed(h,true,false);
            h.<NativeUi.Header>get("workspaceHeader").titleAction.performClick(); NativeChatMenu menu=h.get("chatMenu");
            labeled(menu.popup.content,h.<NativeUi>get("ui").t("Rename")).get(0).performClick();
            menu.dialog.name.setText("Proposed title"); menu.dialog.submit.performClick();
            assertEquals("ACP conversation",chat.getString("title"));
            MainActivityGoalTest.ShadowClient.response=envelope(409,new JSONObject().put("error","Agent rejected rename"));h.io.run();
            assertEquals("ACP conversation",h.<JSONObject>get("chat").getString("title"));assertTrue(menu.dialog.isShowing());
            menu.dialog.submit.performClick();MainActivityGoalTest.ShadowClient.response=envelope(200,NativeChatState.copy(chat).put("title","Confirmed title"));h.io.run();
            assertEquals("Confirmed title",h.<JSONObject>get("chat").getString("title"));
            assertEquals(Set.of("title"),keys(new JSONObject(MainActivityGoalTest.ShadowClient.calls.get(1).get(2))));
        }
    }
}
