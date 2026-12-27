package com.cloudgeek.spool.android;

import static org.junit.Assert.*;
import android.app.Activity;
import android.view.*;
import android.widget.*;
import org.json.*;
import org.junit.Test;
import org.junit.runner.RunWith;
import org.robolectric.*;
import org.robolectric.annotation.Config;
import java.util.*;

@RunWith(RobolectricTestRunner.class)
@Config(sdk={26,35})
@org.robolectric.annotation.GraphicsMode(org.robolectric.annotation.GraphicsMode.Mode.NATIVE)
public class NativeWikiQuestionsTest {
    private TextView text(View root,String value){if(root instanceof TextView&&((TextView)root).getText().toString().equals(value))return (TextView)root;if(root instanceof ViewGroup)for(int i=0;i<((ViewGroup)root).getChildCount();i++){TextView found=text(((ViewGroup)root).getChildAt(i),value);if(found!=null)return found;}return null;}
    private <T extends View> List<T> views(View root,Class<T> type){List<T> result=new ArrayList<>();if(type.isInstance(root))result.add(type.cast(root));if(root instanceof ViewGroup)for(int i=0;i<((ViewGroup)root).getChildCount();i++)result.addAll(views(((ViewGroup)root).getChildAt(i),type));return result;}
    private JSONObject json(Object...pairs){JSONObject value=new JSONObject();try{for(int i=0;i+1<pairs.length;i+=2)value.put(String.valueOf(pairs[i]),pairs[i+1]);}catch(JSONException e){throw new IllegalArgumentException(e);}return value;}
    private JSONObject agents(){return json("can_ask",true,"agents",new JSONArray().put(json("backend","codex","enabled",true,"installed",true,"catalog",json("models",new JSONArray().put(json("model","fixture-model","displayName","Fixture model"))))));}
    private JSONObject permissions(){return json("default","ask","current","ask","modes",new JSONArray().put(json("id","ask","available",true)));}
    private JSONObject ready(){return json("id","conversation-123","project_id","project-123","backend","codex","status","ready","transcript",json("parts",new JSONArray()),"turns",new JSONArray());}
    private void layout(View view,int width){view.measure(View.MeasureSpec.makeMeasureSpec(width,View.MeasureSpec.EXACTLY),View.MeasureSpec.makeMeasureSpec(950,View.MeasureSpec.EXACTLY));view.layout(0,0,width,950);}
    private void noFocusHighlights(View root) {
        for (View control : views(root, View.class)) if (control.isFocusable())
            assertFalse("Unexpected focus highlight: " + control.getClass().getSimpleName() + " " + control.getContentDescription(), control.getDefaultFocusHighlightEnabled());
    }
    @Test public void floatingComposerUsesPageBreakpointsAndKeepsWebGuttersAcrossWindowResizes() throws Exception {
        RuntimeEnvironment.setQualifiers("w1200dp-h950dp-mdpi");
        for (boolean dark : new boolean[]{false, true}) try (var controller = Robolectric.buildActivity(Activity.class).setup()) {
            NativeUi ui = new NativeUi(controller.get(), dark, "en");
            NativeWikiQuestions window = new NativeWikiQuestions(ui, "/api/project-plugins/project-123/wiki",
                    (path, done) -> done.done(path.contains("/permissions?") ? permissions() : agents(), null),
                    (path, body, done) -> done.done(ready(), null), link -> {});
            controller.get().setContentView(window); window.bind("index.md", "Project overview", "version-12345678901234567890");
            for (int[] item : new int[][]{{399,375,0},{400,376,1},{411,387,1},{480,300,1},{600,300,1},{601,431,0},{601,432,1},{1200,431,0},{1200,432,1},{1200,600,1}}) {
                window.update(new NativeFloatingWindow.Bounds(12, 12, item[1], 520));
                for (int frame = 0; frame < 4; frame++) {
                    layout(window.getRootView(), ui.dp(item[0])); layout(window, ui.dp(item[0]));
                    window.getViewTreeObserver().dispatchOnPreDraw();
                }
                assertEquals("Permission at page/window " + item[0] + "/" + item[1], item[2] == 1, window.composer.permission.label.getVisibility() == View.VISIBLE);
                assertEquals("Model at page/window " + item[0] + "/" + item[1], item[2] == 1, window.composer.model.label.getVisibility() == View.VISIBLE);
                if (item[2] == 1 && item[1] >= 376) {
                    assertTrue(window.composer.permission.label.getWidth() > 0); assertTrue(window.composer.model.label.getWidth() > 0);
                }
                assertEquals(ui.dp(14), window.composer.getPaddingLeft()); assertEquals(ui.dp(10), window.composer.getPaddingTop());
                assertEquals(NativeTypography.resolve("text.input", "normal", window.editor.getWidth() - window.editor.getCompoundPaddingLeft() - window.editor.getCompoundPaddingRight() <= ui.dp(NativeTypography.NARROW_EDITOR_MAX_WIDTH), null).fontSizeSp, window.editor.getTextSize(), .01);
                assertTrue(window.composer.add.getRight() <= window.composer.permission.getLeft());
                assertTrue(window.composer.permission.getRight() <= window.composer.model.getLeft());
                assertTrue(window.composer.model.getRight() <= window.composer.send.getLeft());
                assertTrue(window.composer.send.getRight() <= window.composer.bottom.getWidth());
                assertNotNull(text(window, "Current document · Project overview")); assertNotNull(text(window, "version-12345678"));
                noFocusHighlights(window);
                if (item[0] == 400 || item[0] == 1200 && item[1] == 600) {
                    android.graphics.Bitmap image = android.graphics.Bitmap.createBitmap(ui.dp(item[0]), ui.dp(950), android.graphics.Bitmap.Config.ARGB_8888);
                    window.draw(new android.graphics.Canvas(image));
                    java.nio.file.Path output = java.nio.file.Path.of(System.getProperty("spool.ui.artifacts")); java.nio.file.Files.createDirectories(output);
                    try (java.io.OutputStream stream = java.nio.file.Files.newOutputStream(output.resolve("wiki-question-empty-" + item[0] + "-" + (dark ? "dark" : "light") + ".png"))) {
                        assertTrue(image.compress(android.graphics.Bitmap.CompressFormat.PNG, 100, stream));
                    }
                    image.recycle();
                }
            }
            window.close();
        }
    }
    @Test public void windowAndDetachedModelMenusKeepFocusWithoutHighlightsAfterModelChanges() throws Exception {
        for (boolean dark : new boolean[]{false, true}) try (var controller = Robolectric.buildActivity(Activity.class).setup()) {
            NativeUi ui = new NativeUi(controller.get(), dark, "en");
            JSONObject model = json("model", "fixture-model", "displayName", "Fixture model", "defaultReasoningEffort", "low",
                    "supportedReasoningEfforts", new JSONArray().put(json("reasoningEffort", "low")).put(json("reasoningEffort", "high")));
            JSONObject catalog = agents();
            catalog.getJSONArray("agents").getJSONObject(0).getJSONObject("catalog").getJSONArray("models").put(0, model)
                    .put(json("model", "other-model", "displayName", "Other model", "supportedReasoningEfforts", model.getJSONArray("supportedReasoningEfforts")));
            NativeWikiQuestions window = new NativeWikiQuestions(ui, "/api/project-plugins/project-123/wiki",
                    (path, done) -> done.done(path.contains("/permissions?") ? permissions() : catalog, null),
                    (path, body, done) -> done.done(ready(), null), link -> {});
            controller.get().setContentView(window); window.bind("index.md", "Overview", "version-1"); layout(window, 900);
            Shadows.shadowOf(android.os.Looper.getMainLooper()).idle();
            noFocusHighlights(window);
            window.composer.model.performClick();
            NativePopover popup = window.ui.activePopover;
            assertNotNull(popup); noFocusHighlights(popup.content.getRootView());
            View option = (View) text(popup.content, "Other model").getParent();
            option.setFocusableInTouchMode(true); assertTrue(option.requestFocus()); assertTrue(option.isFocused());
            option.performClick();
            noFocusHighlights(popup.content.getRootView());
            NativeReasoningSlider slider = views(popup.content, NativeReasoningSlider.class).get(0);
            slider.setFocusableInTouchMode(true); assertTrue(slider.requestFocus());
            assertTrue(slider.onKeyDown(KeyEvent.KEYCODE_DPAD_RIGHT, new KeyEvent(KeyEvent.ACTION_DOWN, KeyEvent.KEYCODE_DPAD_RIGHT)));
            assertEquals(1, slider.getProgress());
            assertEquals("Other model", window.composer.model.label.getText().toString());
            window.ui.dismissMenus();
            window.scope.performClick(); noFocusHighlights(window.ui.activePopover.content.getRootView()); window.ui.dismissMenus();
            window.composer.permission.performClick(); noFocusHighlights(window.ui.activePopover.content.getRootView());
            window.ui.dismissMenus(); window.close();
        }
    }
    @Test public void scopedQuestionsUseMemberChatShellAndRenderMarkdownAcrossTurns() throws Exception {
        for(boolean dark:new boolean[]{false,true})try(var controller=Robolectric.buildActivity(Activity.class).setup()){
            NativeUi ui=new NativeUi(controller.get(),dark,"zh-CN");JSONObject[] conversation={ready()};List<JSONObject> sent=new ArrayList<>();List<String> calls=new ArrayList<>();
            NativeWikiQuestions window=new NativeWikiQuestions(ui,"/api/project-plugins/project-123/wiki?account=account-123",(path,done)->{assertEquals("account-123",android.net.Uri.parse(path).getQueryParameter("account"));done.done(path.contains("/agents?")?agents():path.contains("/permissions?")?permissions():NativeChatState.copy(conversation[0]),null);},(path,body,done)->{
                calls.add(path);assertEquals("account-123",android.net.Uri.parse(path).getQueryParameter("account"));
                if(path.contains("/messages?")){sent.add(body);JSONArray parts=conversation[0].optJSONObject("transcript").optJSONArray("parts");int start=parts.length();parts.put(json("role","user","kind","text","text","/wiki ask "+body.optString("question")+"\n\n<app-context>\nWiki reader context: {}\n</app-context>"));parts.put(json("role","tool","kind","tool_result","text","Hidden tool process"));parts.put(json("role","assistant","kind","text","text","## 权限说明\n\n**成员**可以阅读。\n\n| 角色 | 权限 |\n| --- | --- |\n| 成员 | 只读 |\n\n```go\npackage access\n```\n\n[权限文档](domains/access.md)"));NativeChatState.put(conversation[0],"status","running");conversation[0].optJSONArray("turns").put(json("id", "turn-" + (122 + sent.size()), "status","running","part_start",start,"part_end",parts.length(),"attachments",NativeChatState.snapshot(body.optJSONArray("files"))));}
                if(path.contains("/stop?")){assertEquals("turn-123",body.optString("turn_id"));NativeChatState.put(conversation[0],"status","completed");NativeChatState.put(conversation[0].optJSONArray("turns").optJSONObject(conversation[0].optJSONArray("turns").length()-1),"status","stopped");}
                done.done(NativeChatState.copy(conversation[0]),null);
            },link->{});
            List<String> opened=new ArrayList<>(),loaded=new ArrayList<>();
            window.attachmentAssets(new NativeWikiQuestions.Assets(){
                public void load(NativeImageResource resource,ImageView target){loaded.add(resource.source);target.setImageDrawable(new android.graphics.drawable.ColorDrawable(ui.primary));}
                public void open(NativeImageResource resource,boolean image){opened.add(resource.name+":"+image);}
            });
            controller.get().setContentView(window);window.bind("index.md","项目业务全景","version-1");layout(window,390);Shadows.shadowOf(android.os.Looper.getMainLooper()).idle();
            assertTrue(window.editor.isShown());assertTrue(window.send.isShown());assertSame(window.sheet,window.composer.getParent());
            assertTrue(window.composer.getHeight()>0);assertTrue(window.composer.getBottom()<=window.sheet.getHeight());
            assertFalse(window.editor.getDefaultFocusHighlightEnabled());assertFalse(window.composer.model.getDefaultFocusHighlightEnabled());
            window.attachmentPicker((done,failed)->done.accept(new JSONArray().put(json("id","file-1","name","requirements.md","media_type","text/markdown","size",4,"data","dGVzdA==","excerpt","test")).put(json("id","file-2","name","screen.png","media_type","image/png","size",68,"data","iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+ip1sAAAAASUVORK5CYII="))));window.composer.add.performClick();assertEquals(2,window.composer.attachments.getChildCount());
            noFocusHighlights(window);
            assertTrue(calls.isEmpty());window.editor.setText("说明权限");assertTrue(window.send.isEnabled());window.send.performClick();assertEquals(2,calls.size());
            assertEquals("index.md",sent.get(0).optString("document"));assertEquals("version-1",sent.get(0).optString("revision"));assertEquals("requirements.md",sent.get(0).optJSONArray("files").optJSONObject(0).optString("name"));assertEquals(0,window.composer.attachments.getChildCount());
            assertNotNull(text(window.log,"说明权限"));assertNotNull(text(window.log,"权限说明"));assertEquals(NativeTypography.resolve("text.heading.md","normal").fontSizeSp,text(window.log,"权限说明").getTextSize(),.01);assertNull(text(window.log,"/wiki ask 说明权限"));assertEquals(ui.t("Stop response"),window.send.getContentDescription().toString());assertSame(window.editor,window.composer.input);assertSame(window.send,window.composer.send);
            assertNotNull(text(window.log,"requirements.md"));assertNull(text(window.log,"Hidden tool process"));assertEquals(1,views(window.log,NativeChatStatus.class).size());
            List<NativeAttachmentCard> cards=views(window.log,NativeAttachmentCard.class);assertEquals(2,cards.size());assertNull(cards.get(0).remove);assertNull(cards.get(1).remove);
            noFocusHighlights(window);
            assertTrue(loaded.stream().anyMatch(value->value.equals("/api/chats/conversation-123/attachments?id=file-2")));
            cards.get(0).open.performClick();cards.get(1).open.performClick();assertEquals(List.of("requirements.md:false","screen.png:true"),opened);
            double x=window.bounds.x;window.toolbar.getChildAt(0).dispatchKeyEvent(new KeyEvent(KeyEvent.ACTION_DOWN,KeyEvent.KEYCODE_DPAD_RIGHT));assertTrue(window.bounds.x>=x); // Phone is constrained to the viewport.
            window.hide();assertEquals(View.GONE,window.getVisibility());assertEquals(2,calls.size());window.reveal();window.send.performClick();assertTrue(calls.get(calls.size()-1).contains("/stop?"));
            assertTrue(views(window.log,NativeChatStatus.class).isEmpty());
            window.scope.performClick();((View)text(window.ui.activePopover.content,"整个 Wiki").getParent()).performClick();window.editor.setText("其他客户端呢？");window.send.performClick();assertEquals(2,sent.size());assertEquals("",sent.get(1).optString("document"));assertEquals(1,calls.stream().filter(value->value.contains("/conversations?")).count());
            assertEquals(2,views(window.log,NativeAttachmentCard.class).size());assertEquals(1,views(window.log,NativeChatStatus.class).size());
            layout(window,390);android.graphics.Bitmap image=android.graphics.Bitmap.createBitmap(390,950,android.graphics.Bitmap.Config.ARGB_8888);window.draw(new android.graphics.Canvas(image));java.nio.file.Path output=java.nio.file.Path.of(System.getProperty("spool.ui.artifacts"));java.nio.file.Files.createDirectories(output);try(java.io.OutputStream stream=java.nio.file.Files.newOutputStream(output.resolve("wiki-questions-"+(dark?"dark":"light")+".png"))){assertTrue(image.compress(android.graphics.Bitmap.CompressFormat.PNG,100,stream));}image.recycle();
            window.close();assertEquals(0,window.log.getChildCount());
        }
    }
    @Test public void dshQuestionsExposeScopedDeliveryOnlyWithServerCapabilityAndKeepStopSeparate() throws Exception {
        for (boolean capability : new boolean[]{false, true}) try (var controller = Robolectric.buildActivity(Activity.class).setup()) {
            JSONObject catalog = agents();
            catalog.put("wiki_steering", capability);
            catalog.getJSONArray("agents").getJSONObject(0).put("backend", "deepseek-harness");
            JSONObject[] conversation = {ready().put("backend", "deepseek-harness")};
            List<JSONObject> sent = new ArrayList<>(); List<String> stops = new ArrayList<>();
            boolean[] failSend = {false};
            NativeWikiQuestions window = new NativeWikiQuestions(new NativeUi(controller.get(), false, "en"),
                    "/api/project-plugins/project-123/wiki", (path, done) -> {
                        assertFalse("DSH Wiki must not request CLI permission modes", path.contains("/permissions?"));
                        done.done(path.contains("/agents?") ? catalog : NativeChatState.copy(conversation[0]), null);
                    },
                    (path, body, done) -> {
                        if (path.contains("/messages?")) {
                            if (failSend[0]) { done.done(null, new Exception("Snapshot changed")); return; }
                            sent.add(body);
                            JSONArray parts = conversation[0].optJSONObject("transcript").optJSONArray("parts");
                            parts.put(json("role", "user", "kind", "text", "text", "Wiki question:\n" + body.optString("question")));
                            NativeChatState.put(conversation[0], "status", "running");
                            NativeChatState.put(conversation[0], "updated_at", sent.size());
                            NativeChatState.put(conversation[0], "turns", new JSONArray().put(json("id", "active-wiki", "status", "running", "part_start", 0, "part_end", parts.length())));
                        }
                        if (path.contains("/stop?")) {
                            stops.add(body.optString("turn_id"));
                            NativeChatState.put(conversation[0], "status", "completed");
                            NativeChatState.put(conversation[0], "updated_at", 20);
                        }
                        done.done(NativeChatState.copy(conversation[0]), null);
                    }, link -> {});
            controller.get().setContentView(window); window.bind("index.md", "Overview", "pinned"); layout(window, 390);
            window.editor.setText("First question"); window.send.performClick();
            assertEquals(1, sent.size());
            for(String key:new String[]{"delivery","config_options","model","reasoning_effort","permission_mode","files"})assertFalse(key,sent.get(0).has(key));
            assertFalse(window.composer.permission.isEnabled()); assertEquals("No tools · Wiki snapshot only",window.composer.permission.label.getText().toString());
            assertNotNull(text(window.log, "First question")); assertNull(text(window.log, "Wiki question:\nFirst question"));
            window.editor.setText("Supplement");
            assertEquals(capability, window.supplement.isShown()); assertEquals(capability, window.queue.isShown());
            if (capability) {
                window.supplement.performClick(); assertEquals(2, sent.size()); assertEquals("", window.editor.getText().toString());
                window.editor.setText("Next question"); window.queue.performClick(); assertEquals(3, sent.size());
                for (int i = 1; i < sent.size(); i++) {
                    JSONObject input = sent.get(i); assertEquals(i == 1 ? "steer" : "queue", input.optString("delivery"));
                    assertEquals("index.md", input.optString("document")); assertEquals("pinned", input.optString("revision"));
                    for (String key : new String[]{"model", "reasoning_effort", "permission_mode"}) assertFalse(key, input.has(key));
                }
                failSend[0] = true; window.editor.setText("Keep rejected draft"); window.supplement.performClick();
                assertEquals("Keep rejected draft", window.editor.getText().toString()); assertEquals(3, sent.size());
                failSend[0] = false;
                NativeChatState.put(conversation[0], "agent_state", json("status", "recovering", "connected", false));
                NativeChatState.put(conversation[0], "updated_at", 10); window.reveal();
                assertFalse(window.supplement.isEnabled()); assertFalse(window.queue.isEnabled()); assertTrue(window.send.isEnabled());
                window.supplement.performClick(); window.queue.performClick(); assertEquals(3, sent.size());
                assertEquals("Keep rejected draft", window.editor.getText().toString());
            }
            window.editor.setText("Draft must not turn Stop into Send"); window.send.performClick();
            assertEquals(List.of("active-wiki"), stops); assertEquals(capability ? 3 : 1, sent.size());
            assertEquals("Draft must not turn Stop into Send", window.editor.getText().toString()); window.close();
        }
    }
    private View queuedRow(NativeWikiQuestions window,String id){
        for(View row:views(window.log,View.class))if(id.equals(row.getTag()))return row;
        return null;
    }
    @Test public void dshNoToolsDefaultIsLocalizedAndCannotEnableAttachmentsOrTraditionalPermissions() throws Exception {
        for(String language:new String[]{"en","zh-CN","ja"})try(var controller=Robolectric.buildActivity(Activity.class).setup()){
            NativeUi ui=new NativeUi(controller.get(),false,language);JSONObject catalog=agents();
            catalog.getJSONArray("agents").getJSONObject(0).put("backend","deepseek-harness");
            List<String> reads=new ArrayList<>();List<JSONObject> sent=new ArrayList<>();int[] picked={0};
            NativeWikiQuestions window=new NativeWikiQuestions(ui,"/api/project-plugins/project-123/wiki",(path,done)->{
                reads.add(path);
                if(path.contains("/permissions?"))done.done(null,new Exception("403: Wiki permission modes unavailable"));
                else done.done(catalog,null);
            },(path,body,done)->{
                if(path.contains("/messages?"))sent.add(body);
                done.done(NativeChatState.put(ready(),"backend","deepseek-harness"),null);
            },link->{});
            controller.get().setContentView(window);window.bind("index.md","Overview","pinned");
            window.attachmentPicker((done,failed)->{picked[0]++;done.accept(new JSONArray());});
            window.editor.setText("First no-tools question");assertTrue(window.send.isEnabled());
            String label=language.equals("zh-CN")?"无工具 · 仅 Wiki 快照":language.equals("ja")?"ツールなし · Wiki スナップショットのみ":"No tools · Wiki snapshot only";
            assertEquals(label,window.composer.permission.label.getText().toString());
            assertFalse(window.composer.permission.isEnabled());window.composer.permission.performClick();assertNull(window.ui.activePopover);
            assertFalse(window.composer.add.isEnabled());window.composer.add.performClick();assertEquals(0,picked[0]);
            window.send.performClick();assertEquals(1,sent.size());assertEquals("pinned",sent.get(0).optString("revision"));
            for(String key:new String[]{"delivery","config_options","permission_mode","reasoning_effort","model","files"})assertFalse(key,sent.get(0).has(key));
            assertFalse(reads.stream().anyMatch(path->path.contains("/permissions?")));assertNull(text(window,"403: Wiki permission modes unavailable"));
            noFocusHighlights(window);window.close();
        }
    }
    @Test public void queuedWikiQuestionsRenderFailuresAndRemainSendableAndDeletableAfterStop() throws Exception {
        for(boolean capability:new boolean[]{false,true})try(var controller=Robolectric.buildActivity(Activity.class).setup()){
            NativeUi ui=new NativeUi(controller.get(),false,"en");JSONObject catalog=agents().put("wiki_steering",capability);
            catalog.getJSONArray("agents").getJSONObject(0).put("backend","deepseek-harness");
            JSONObject[] latest={ready().put("backend","deepseek-harness").put("can_control",true)};
            List<JSONObject> actions=new ArrayList<>();boolean[] failSend={true};List<String> stops=new ArrayList<>();
            NativeWikiQuestions window=new NativeWikiQuestions(ui,"/api/project-plugins/project-123/wiki?account=account-123",(path,done)->{
                assertFalse(path.contains("/permissions?"));done.done(path.contains("/agents?")?catalog:NativeChatState.copy(latest[0]),null);
            },(path,body,done)->{
                android.net.Uri uri=android.net.Uri.parse(path);assertEquals("account-123",uri.getQueryParameter("account"));assertEquals("lazy",uri.getQueryParameter("tool_details"));
                if(path.contains("/messages?")){
                    NativeChatState.put(latest[0],"status","running");NativeChatState.put(latest[0],"updated_at",1);
                    NativeChatState.put(latest[0],"transcript",json("parts",new JSONArray().put(json("role","user","kind","text","text","Wiki question:\nFirst question"))));
                    NativeChatState.put(latest[0],"turns",new JSONArray().put(json("id","wiki-active","status","running","part_start",0,"part_end",1)));
                    NativeChatState.put(latest[0],"queued_messages",new JSONArray().put(json("id","queued-1","message","Wiki question:\nQueued follow-up","created_at",1,"send_error","Pinned snapshot changed"))
                            .put(json("id","queued-2","message","/wiki ask Another question\n\n<app-context>\nWiki reader context: {}","attachments",new JSONArray().put("requirements.md"),"created_at",2)));
                }
                if(path.contains("/stop?")){
                    stops.add(body.optString("turn_id"));NativeChatState.put(latest[0],"status","completed");NativeChatState.put(latest[0],"updated_at",2);NativeChatState.put(latest[0].optJSONArray("turns").optJSONObject(0),"status","stopped");
                }
                if(path.contains("/queue?")){
                    assertEquals("/api/project-plugins/project-123/wiki/conversations/conversation-123/queue",uri.getPath());
                    assertEquals(2,body.length());actions.add(NativeChatState.copy(body));
                    if(body.optString("action").equals("steer")&&failSend[0]){done.done(null,new Exception("Retry this queued question"));return;}
                    JSONArray kept=new JSONArray(),queue=latest[0].optJSONArray("queued_messages");
                    for(int i=0;i<queue.length();i++)if(!queue.optJSONObject(i).optString("id").equals(body.optString("id")))kept.put(queue.opt(i));
                    NativeChatState.put(latest[0],"queued_messages",kept);NativeChatState.put(latest[0],"updated_at",latest[0].optInt("updated_at")+1);
                    if(body.optString("action").equals("steer"))NativeChatState.put(latest[0],"status","running");
                }
                done.done(NativeChatState.copy(latest[0]),null);
            },link->{});
            controller.get().setContentView(window);window.bind("index.md","Overview","pinned");window.editor.setText("First question");window.send.performClick();layout(window,390);
            assertNotNull(text(window.log,"Queued messages"));assertNotNull(text(window.log,"Queued follow-up"));assertNotNull(text(window.log,"Another question"));
            assertNull(text(window.log,"Wiki question:\nQueued follow-up"));assertNotNull(text(window.log,"Attachments: requirements.md"));assertNotNull(text(window.log,"Send failed"));assertNotNull(text(window.log,"Pinned snapshot changed"));
            View failed=queuedRow(window,"queued-1"),next=queuedRow(window,"queued-2");assertNotNull(failed);assertNotNull(next);
            assertEquals(capability,text(failed,"Steer").isEnabled());assertTrue(views(failed,NativeUi.IconButton.class).get(0).isEnabled());
            assertEquals(View.GONE,text(next,"Steer").getVisibility());text(next,"Steer").performClick();assertTrue(actions.isEmpty());
            if(!capability){text(failed,"Steer").performClick();assertTrue(actions.isEmpty());}
            window.editor.setText("Keep composer draft");window.send.performClick();assertEquals(List.of("wiki-active"),stops);
            failed=queuedRow(window,"queued-1");assertNotNull(text(failed,"Send now"));assertTrue(text(failed,"Send now").isEnabled());
            next=queuedRow(window,"queued-2");assertEquals(View.VISIBLE,text(next,"Send now").getVisibility());assertTrue(text(next,"Send now").isEnabled());
            window.unbindContext();assertTrue(text(failed,"Send now").isEnabled());text(failed,"Send now").performClick();
            assertEquals(1,actions.size());assertEquals("queued-1",actions.get(0).getString("id"));assertEquals("steer",actions.get(0).getString("action"));
            assertSame(failed,queuedRow(window,"queued-1"));assertTrue(text(failed,"Send now").isEnabled());assertNotNull(text(window,"Retry this queued question"));assertEquals("Keep composer draft",window.editor.getText().toString());
            failSend[0]=false;text(failed,"Send now").performClick();assertNull(queuedRow(window,"queued-1"));assertEquals(2,actions.size());
            views(queuedRow(window,"queued-2"),NativeUi.IconButton.class).get(0).performClick();
            assertEquals(3,actions.size());assertEquals("queued-2",actions.get(2).getString("id"));assertEquals("delete",actions.get(2).getString("action"));
            assertNull(text(window.log,"Queued messages"));assertNull(queuedRow(window,"queued-2"));assertEquals("Keep composer draft",window.editor.getText().toString());
            noFocusHighlights(window);window.close();
        }
    }
    @Test public void queuedWikiActionsRespectControlRecoveryBusyAndStaleRows() throws Exception {
        try(var controller=Robolectric.buildActivity(Activity.class).setup()){
            JSONObject catalog=agents().put("wiki_steering",true);catalog.getJSONArray("agents").getJSONObject(0).put("backend","deepseek-harness");
            JSONObject[] latest={ready().put("backend","deepseek-harness").put("can_control",true)};
            List<JSONObject> actions=new ArrayList<>();NativeFileBrowser.Completion[] pending={null};
            NativeWikiQuestions window=new NativeWikiQuestions(new NativeUi(controller.get(),false,"en"),"/api/project-plugins/project-123/wiki",(path,done)->{
                assertFalse(path.contains("/permissions?"));done.done(path.contains("/agents?")?catalog:NativeChatState.copy(latest[0]),null);
            },(path,body,done)->{
                if(path.contains("/queue?")){actions.add(NativeChatState.copy(body));pending[0]=done;return;}
                if(path.contains("/messages?"))NativeChatState.put(latest[0],"queued_messages",new JSONArray().put(json("id","queued-1","message","Retained queued question")));
                done.done(NativeChatState.copy(latest[0]),null);
            },link->{});
            controller.get().setContentView(window);window.bind("index.md","Overview","pinned");window.editor.setText("First question");window.send.performClick();
            View row=queuedRow(window,"queued-1");TextView send=text(row,"Send now");NativeUi.IconButton remove=views(row,NativeUi.IconButton.class).get(0);
            latest[0].put("can_control",false);window.reveal();assertFalse(send.isEnabled());assertFalse(remove.isEnabled());send.performClick();remove.performClick();assertTrue(actions.isEmpty());
            latest[0].put("can_control",true).put("agent_state",json("status","recovering","connected",false));window.reveal();
            assertFalse(send.isEnabled());assertTrue(remove.isEnabled());send.performClick();assertTrue(actions.isEmpty());
            remove.performClick();assertEquals(1,actions.size());assertEquals("delete",actions.get(0).getString("action"));assertFalse(send.isEnabled());assertFalse(remove.isEnabled());remove.performClick();assertEquals(1,actions.size());
            pending[0].done(null,new Exception("Deletion failed"));assertNotNull(queuedRow(window,"queued-1"));assertTrue(remove.isEnabled());assertFalse(send.isEnabled());
            latest[0].remove("agent_state");latest[0].put("can_stop",false).put("status","running");window.reveal();row=queuedRow(window,"queued-1");assertFalse(window.send.isEnabled());assertTrue(text(row,"Steer").isEnabled());
            latest[0].put("status","completed").put("archived",true);window.reveal();row=queuedRow(window,"queued-1");assertFalse(text(row,"Send now").isEnabled());assertFalse(views(row,NativeUi.IconButton.class).get(0).isEnabled());
            latest[0].remove("archived");latest[0].put("queued_messages",new JSONArray());window.reveal();send.performClick();remove.performClick();assertEquals(1,actions.size());
            window.close();send.performClick();remove.performClick();assertEquals(1,actions.size());
        }
    }
    @Test public void dismissedQuestionsIgnoreLateRepliesAndFailedSendKeepsDraft() throws Exception {
        try(var controller=Robolectric.buildActivity(Activity.class).setup()){
            JSONObject conversation=ready();NativeFileBrowser.Completion[] pending=new NativeFileBrowser.Completion[1];
            NativeWikiQuestions window=new NativeWikiQuestions(new NativeUi(controller.get(),false,"en"),"/api/project-plugins/project-123/wiki?account=account-123",(path,done)->done.done(path.contains("/permissions?")?permissions():agents(),null),(path,body,done)->{if(path.contains("/messages?"))done.done(null,new Exception("Offline"));else done.done(conversation,null);},link->{});
            window.bind("index.md","Overview","version-1");window.editor.setText("Keep my question");window.send.performClick();assertEquals("Keep my question",window.editor.getText().toString());assertNotNull(text(window,"Offline"));
            NativeTurnError failure=views(window,NativeTurnError.class).get(0);assertEquals("Dismiss",failure.close.getContentDescription());failure.close.performClick();assertNull(text(window,"Offline"));assertEquals("Keep my question",window.editor.getText().toString());window.send.performClick();assertNotNull(text(window,"Offline"));
            noFocusHighlights(window);
            NativeWikiQuestions late=new NativeWikiQuestions(new NativeUi(controller.get(),false,"en"),"/api/project-plugins/project-123/wiki?account=account-123",(path,done)->pending[0]=done,(path,body,done)->{},link->{});late.close();pending[0].done(agents(),null);assertEquals(0,late.log.getChildCount());window.close();
        }
    }
    @Test public void turnFailuresStayWithTheirMessagesAndDismissLikeMainChat() throws Exception {
        try(var controller=Robolectric.buildActivity(Activity.class).setup()){
            JSONObject[] conversation={ready()};
            NativeWikiQuestions window=new NativeWikiQuestions(new NativeUi(controller.get(),false,"en"),"/api/project-plugins/project-123/wiki?account=account-123",
                    (path,done)->done.done(path.contains("/permissions?")?permissions():path.contains("/agents?")?agents():NativeChatState.copy(conversation[0]),null),
                    (path,body,done)->{
                        if(path.contains("/messages?")){
                            NativeChatState.put(conversation[0],"status","failed");
                            NativeChatState.put(conversation[0],"transcript",json("parts",new JSONArray().put(json("role","user","kind","text","text","First question")).put(json("role","assistant","kind","text","text","Partial answer"))));
                            NativeChatState.put(conversation[0],"turns",new JSONArray().put(json("id","first","status","failed","error","Agent failure","finished_at",2,"part_start",0,"part_end",2)));
                        }
                        done.done(NativeChatState.copy(conversation[0]),null);
                    },link->{});
            controller.get().setContentView(window);window.bind("index.md","Overview","version-1");window.editor.setText("First question");window.send.performClick();layout(window,390);
            NativeTurnError error=views(window.log,NativeTurnError.class).get(0);assertEquals("Agent failure",error.text.getText().toString());error.close.performClick();
            conversation[0]=new JSONObject(conversation[0].toString());window.reveal();assertEquals(View.GONE,views(window.log,NativeTurnError.class).get(0).getVisibility());
            JSONObject first=conversation[0].optJSONArray("turns").optJSONObject(0);first.put("finished_at",3);window.reveal();error=views(window.log,NativeTurnError.class).get(0);assertEquals(View.VISIBLE,error.getVisibility());error.close.performClick();
            first.put("error","Another failure");window.reveal();error=views(window.log,NativeTurnError.class).get(0);assertEquals(View.VISIBLE,error.getVisibility());error.close.performClick();
            first.remove("error");window.reveal();assertTrue(views(window.log,NativeTurnError.class).isEmpty());first.put("error","Another failure");window.reveal();assertEquals(View.VISIBLE,views(window.log,NativeTurnError.class).get(0).getVisibility());
            JSONArray parts=conversation[0].optJSONObject("transcript").optJSONArray("parts");parts.put(json("role","user","kind","text","text","Follow-up question"));
            conversation[0].optJSONArray("turns").put(json("id","next","status","failed","error","Second failure","part_start",2,"part_end",3));window.reveal();
            List<NativeTurnError> errors=views(window.log,NativeTurnError.class);assertEquals(2,errors.size());assertEquals("Another failure",errors.get(0).text.getText().toString());assertEquals("Second failure",errors.get(1).text.getText().toString());View followUp = text(window.log, "Follow-up question"); while (followUp.getParent() != window.log) followUp = (View) followUp.getParent(); assertTrue(window.log.indexOfChild(errors.get(0)) < window.log.indexOfChild(followUp));
            first.put("status","stopped");conversation[0].optJSONArray("turns").optJSONObject(1).put("status","stopped");window.reveal();assertTrue(views(window.log,NativeTurnError.class).isEmpty());
            conversation[0].optJSONArray("turns").put(json("id","empty","status","failed","error","Failed before output","part_start",3,"part_end",3));window.reveal();assertEquals("Failed before output",views(window.log,NativeTurnError.class).get(0).text.getText().toString());
            window.close();assertTrue(views(window,NativeTurnError.class).isEmpty());
        }
    }
    private JSONObject window(String id, String answer, JSONObject older, JSONObject approval, long updated) {
        JSONArray parts = new JSONArray().put(json("role", "user", "kind", "text", "text", "Question " + id))
                .put(json("role", "assistant", "kind", "text", "text", answer));
        String status = approval == null ? "completed" : "running";
        JSONObject turn = json("id", id, "status", status, "part_start", 0, "input_end", 1, "part_end", 2, "pending_approval", approval);
        return json("id", "conversation-123", "project_id", "project-123", "backend", "codex", "updated_at", updated, "status", status,
                "transcript", json("source", "codex-native", "parts", parts), "turns", new JSONArray().put(turn), "history", older);
    }
    @Test public void olderPagesUseScopedCursorAndSurviveTailPollsAndSends() {
        try (var controller = Robolectric.buildActivity(Activity.class).setup()) {
            JSONObject more = json("before", "page/+ &", "has_more", true);
            JSONObject[] latest = {window("tail", "Recent answer", more, null, 3)};
            List<NativeFileBrowser.Completion> pages = new ArrayList<>();
            List<String> cursors = new ArrayList<>();
            NativeWikiQuestions window = new NativeWikiQuestions(new NativeUi(controller.get(), false, "en"),
                    "/api/project-plugins/project-123/wiki?account=account-123", (path, done) -> {
                if (path.contains("/history?")) {
                    android.net.Uri uri = android.net.Uri.parse(path);
                    assertEquals("/api/project-plugins/project-123/wiki/conversations/conversation-123/history", uri.getPath());
                    assertEquals("account-123", uri.getQueryParameter("account"));
                    assertEquals("lazy", uri.getQueryParameter("tool_details"));
                    cursors.add(uri.getQueryParameter("before")); pages.add(done);
                } else done.done(path.contains("/agents?") ? agents() : path.contains("/permissions?") ? permissions() : latest[0], null);
            }, (path, body, done) -> done.done(path.contains("/messages?") ? latest[0] : ready(), null), link -> {});
            controller.get().setContentView(window);
            window.editor.setText("Question tail"); window.send.performClick();
            TextView older = text(window.log, "Load older messages"); older.performClick();
            assertFalse(older.isEnabled()); assertEquals(List.of("page/+ &"), cursors);
            pages.get(0).done(window("old", "Invalid page", more, null, 1), null);
            assertNull(text(window.log, "Invalid page"));
            text(window.log, "Retry loading earlier messages").performClick();
            pages.get(1).done(window("middle", "Middle answer", json("before", "oldest", "has_more", true), null, 2), null);
            assertNotNull(text(window.log, "Middle answer")); assertNotNull(text(window.log, "Recent answer"));
            window.reveal(); text(window.log, "Load older messages").performClick();
            assertEquals(List.of("page/+ &", "page/+ &", "oldest"), cursors);
            latest[0] = window("tail", "Recent answer streamed", more, null, 4); window.reveal();
            pages.get(2).done(window("old", "Oldest answer", json("has_more", false), null, 1), null);
            assertNotNull(text(window.log, "Oldest answer")); assertNotNull(text(window.log, "Recent answer streamed"));
            assertNull(text(window.log, "Load older messages"));
            latest[0] = window("tail", "Recent answer finished", json("has_more", false), null, 5);
            Shadows.shadowOf(android.os.Looper.getMainLooper()).idleFor(java.time.Duration.ofSeconds(1));
            assertNotNull(text(window.log, "Recent answer finished")); assertNotNull(text(window.log, "Oldest answer"));
            latest[0] = window("next", "New answer", more, null, 6);
            window.editor.setText("Follow up"); window.send.performClick();
            assertNotNull(text(window.log, "New answer")); assertNotNull(text(window.log, "Middle answer"));
            assertNotNull(text(window.log, "Oldest answer")); assertNull(text(window.log, "Load older messages"));
            window.close();
        }
    }
    @Test public void approvalEditorSurvivesStreamingPollAndIsReplacedForNewRequest() {
        try (var controller = Robolectric.buildActivity(Activity.class).setup()) {
            JSONArray fields = new JSONArray().put(json("name", "answer", "type", "string", "label", "Answer"));
            JSONObject approval = json("id", "request-1", "title", "Input required", "fields", fields);
            JSONObject[] latest = {window("tail", "Partial", null, approval, 2)};
            List<JSONObject> submitted = new ArrayList<>();
            NativeWikiQuestions window = new NativeWikiQuestions(new NativeUi(controller.get(), false, "en"),
                    "/api/project-plugins/project-123/wiki?account=account-123",
                    (path, done) -> done.done(path.contains("/agents?") ? agents() : path.contains("/permissions?") ? permissions() : latest[0], null),
                    (path, body, done) -> {
                        if (path.contains("/approvals?")) { submitted.add(body); done.done(null, new Exception("Try again")); }
                        else done.done(path.contains("/messages?") ? latest[0] : ready(), null);
                    }, link -> {});
            controller.get().setContentView(window);
            window.editor.setText("Question tail"); window.send.performClick(); layout(window, 390);
            NativeApprovalForm form = views(window.log, NativeApprovalForm.class).get(0);
            EditText input = views(form, EditText.class).get(0);
            assertTrue(input.requestFocus()); input.setText("Keep my answer"); input.setSelection(2, 4);
            noFocusHighlights(window);
            latest[0] = window("tail", "Partial streamed", null, NativeChatState.copy(approval), 3);
            Shadows.shadowOf(android.os.Looper.getMainLooper()).idleFor(java.time.Duration.ofSeconds(1)); layout(window, 390);
            assertNotNull(text(window.log, "Partial streamed"));
            assertSame(form, views(window.log, NativeApprovalForm.class).get(0)); assertTrue(input.isFocused());
            assertEquals("Keep my answer", input.getText().toString()); assertEquals(2, input.getSelectionStart()); assertEquals(4, input.getSelectionEnd());
            text(window.log, "Allow once").performClick();
            assertEquals("Keep my answer", submitted.get(0).optJSONObject("content").optString("answer"));
            assertTrue(text(window.log, "Allow once").isEnabled());
            latest[0] = window("tail", "Partial streamed", null, json("id", "request-2", "title", "Input required", "fields", fields), 4);
            Shadows.shadowOf(android.os.Looper.getMainLooper()).idleFor(java.time.Duration.ofSeconds(1));
            NativeApprovalForm next = views(window.log, NativeApprovalForm.class).get(0);
            assertNotSame(form, next); assertEquals("", views(next, EditText.class).get(0).getText().toString());
            noFocusHighlights(window);
            window.close();
        }
    }
    @Test public void nativeAttachmentOnlyHistoryKeepsScopedPreviewAndDownloadCards() throws Exception {
        try (var controller = Robolectric.buildActivity(Activity.class).setup()) {
            JSONObject conversation = ready();
            String base = "/api/chats/conversation-123/attachments?id=dsh%3A";
            JSONObject document = json("id", "dsh:document", "name", "native.txt", "media_type", "text/plain", "size", 42,
                    "preview_url", base + "document", "download_url", base + "document&download=1");
            JSONObject picture = json("id", "dsh:picture", "name", "native.png", "media_type", "image/png", "size", 42,
                    "preview_url", base + "picture", "download_url", base + "picture&download=1");
            JSONArray parts = new JSONArray().put(json("role", "user", "kind", "file", "attachment", document))
                    .put(json("role", "assistant", "kind", "text", "text", "Document response"))
                    .put(json("role", "user", "kind", "image", "attachment", picture))
                    .put(json("role", "assistant", "kind", "text", "text", "Image response"))
                    .put(json("role", "user", "kind", "file", "name", "legacy.txt", "file_path", "/work/legacy.txt"))
                    .put(json("role", "assistant", "kind", "text", "text", "Legacy response"));
            NativeChatState.put(conversation, "transcript", json("parts", parts));
            NativeChatState.put(conversation, "turns", new JSONArray().put(json("id", "native-turn", "part_start", 0, "part_end", parts.length(), "attachments", new JSONArray())));
            String original = parts.toString();
            NativeWikiQuestions window = new NativeWikiQuestions(new NativeUi(controller.get(), false, "en"), "/api/project-plugins/project-123/wiki",
                    (path, done) -> done.done(path.contains("/permissions?") ? permissions() : path.contains("/agents?") ? agents() : conversation, null),
                    (path, body, done) -> done.done(conversation, null), link -> {});
            List<String> loaded = new ArrayList<>(); List<NativeImageResource> opened = new ArrayList<>(); List<Boolean> imageActions = new ArrayList<>();
            window.attachmentAssets(new NativeWikiQuestions.Assets() {
                public void load(NativeImageResource resource, ImageView target) { loaded.add(resource.source); }
                public void open(NativeImageResource resource, boolean image) { opened.add(resource); imageActions.add(image); }
            });
            controller.get().setContentView(window); window.bind("index.md", "Overview", "version-1");
            window.editor.setText("Load native history"); window.send.performClick(); layout(window, 390);
            List<NativeAttachmentCard> cards = views(window.log, NativeAttachmentCard.class); assertEquals(3, cards.size());
            assertNotNull(text(window.log, "native.txt")); assertNotNull(text(window.log, "legacy.txt"));
            assertNotNull(text(window.log, "Document response")); assertNotNull(text(window.log, "Image response"));
            assertEquals(List.of(base + "picture"), loaded);
            for (NativeAttachmentCard card : cards) { assertNull(card.remove); assertTrue(card.getHeight() > 0); card.open.performClick(); }
            assertEquals(List.of(false, true, false), imageActions);
            assertEquals(base + "document", opened.get(0).source); assertEquals(base + "document&download=1", opened.get(0).downloadSource);
            assertEquals(base + "picture", opened.get(1).source); assertEquals(base + "picture&download=1", opened.get(1).downloadSource);
            assertEquals("/api/chats/conversation-123/file?path=%2Fwork%2Flegacy.txt&download=1", opened.get(2).source);
            assertEquals(original, parts.toString()); window.close();
        }
    }

    @Test public void attachmentOnlyQuestionsAndProviderFilesKeepTheirCardsWithoutToolOutput() throws Exception {
        try(var controller=Robolectric.buildActivity(Activity.class).setup()){
            JSONObject conversation=ready();
            NativeWikiQuestions window=new NativeWikiQuestions(new NativeUi(controller.get(),false,"en"),"/api/project-plugins/project-123/wiki?account=account-123",
                    (path,done)->done.done(path.contains("/permissions?")?permissions():path.contains("/agents?")?agents():conversation,null),
                    (path,body,done)->{
                        if(path.contains("/messages?")){
                            assertEquals("",body.optString("question"));
                            JSONArray parts=new JSONArray().put(json("role","user","kind","context","name","requirements.md","file_path","/work/requirements.md"))
                                    .put(json("role","tool","kind","tool_result","text","Hidden tool output"))
                                    .put(json("role","assistant","kind","text","text","Document answer"))
                                    .put(json("role","user","kind","image","name","screen.png","image_url","data:image/png;base64,AA=="))
                                    .put(json("role","assistant","kind","text","text","Image answer"));
                            NativeChatState.put(conversation,"transcript",json("parts",parts));NativeChatState.put(conversation,"turns",new JSONArray().put(json("id","turn","part_start",0,"part_end",parts.length())));
                        }
                        done.done(conversation,null);
                    },link->{});
            List<String> resources=new ArrayList<>();
            window.attachmentAssets(new NativeWikiQuestions.Assets(){public void load(NativeImageResource resource,ImageView target){resources.add(resource.source);}public void open(NativeImageResource resource,boolean image){resources.add(resource.source);}});
            controller.get().setContentView(window);window.bind("index.md","Overview","version-1");
            window.attachmentPicker((done,failed)->done.accept(new JSONArray().put(json("id","file","name","requirements.md","media_type","text/plain","size",4,"data","dGVzdA=="))));window.composer.add.performClick();window.send.performClick();layout(window,390);
            List<NativeAttachmentCard> cards=views(window.log,NativeAttachmentCard.class);assertEquals(2,cards.size());
            assertNotNull(text(window.log,"requirements.md"));assertNotNull(text(window.log,"Document answer"));assertNotNull(text(window.log,"Image answer"));assertNull(text(window.log,"Hidden tool output"));
            assertTrue(views(window.log,NativeChatStatus.class).isEmpty());assertTrue(resources.contains("data:image/png;base64,AA=="));
            cards.get(0).open.performClick();assertTrue(resources.contains("/api/chats/conversation-123/file?path=%2Fwork%2Frequirements.md&download=1"));
            assertNull(cards.get(0).remove);assertNull(cards.get(1).remove);window.close();
        }
    }
}
