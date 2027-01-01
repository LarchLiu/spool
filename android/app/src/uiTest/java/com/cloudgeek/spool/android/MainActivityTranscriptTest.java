package com.cloudgeek.spool.android;

import static org.junit.Assert.*;
import android.os.Looper;
import android.text.Selection;
import android.text.Spannable;
import android.view.View;
import android.view.ViewGroup;
import android.widget.Button;
import android.widget.LinearLayout;
import android.widget.TextView;
import java.time.Duration;
import java.util.ArrayList;
import java.util.List;
import org.json.JSONArray;
import org.json.JSONObject;
import org.junit.Test;
import org.junit.runner.RunWith;
import org.robolectric.Shadows;
import org.robolectric.annotation.Config;
import org.robolectric.annotation.GraphicsMode;
import org.robolectric.annotation.LooperMode;
import org.robolectric.util.ReflectionHelpers;

/** Keyed production Activity updates; only the Go transport boundary is shadowed. */
@RunWith(org.robolectric.RobolectricTestRunner.class)
@Config(sdk = {26,35}, shadows = {MainActivityGoalTest.ShadowClient.class, MainActivityGoalTest.ShadowSeq.class})
@GraphicsMode(GraphicsMode.Mode.NATIVE)
@LooperMode(LooperMode.Mode.PAUSED)
public class MainActivityTranscriptTest {
    private JSONObject chat() throws Exception {
        JSONArray turns = new JSONArray(), parts = new JSONArray();
        for (int i = 0; i < 2; i++) {
            parts.put(new JSONObject().put("role","user").put("kind","text").put("text", i == 0 ? "Long prompt\n".repeat(16) : "Next prompt"));
            parts.put(new JSONObject().put("role","assistant").put("kind","text").put("phase","final_answer").put("text","Selectable answer " + i));
            turns.put(new JSONObject().put("id","turn-"+i).put("user_id","alice").put("backend","codex").put("status", i == 0 ? "completed" : "running")
                    .put("started_at",1000).put("finished_at", i == 0 ? 2000 : 0).put("part_start",i*2).put("input_end",i*2+1).put("part_end",i*2+2));
        }
        return new JSONObject().put("id","chat-one").put("title","Title").put("project_id","project-one").put("backend","codex").put("can_control",true)
                .put("turns",turns).put("status","running").put("transcript",new JSONObject().put("parts",parts));
    }
    private void layout(MainActivityGoalTest.Harness h) {
        View root = h.get("root"); root.measure(View.MeasureSpec.makeMeasureSpec(360,View.MeasureSpec.EXACTLY),View.MeasureSpec.makeMeasureSpec(800,View.MeasureSpec.EXACTLY));
        root.layout(0,0,360,800); root.getViewTreeObserver().dispatchOnPreDraw();
    }
    private void show(MainActivityGoalTest.Harness h, JSONObject value) { h.set("chat",value); h.call("renderChat"); layout(h); }

    @Test public void workRecoverySourceIsNotAHumanUserRowAndLaterHumanInputKeepsItsOwnIdentity() throws Exception {
        for (boolean markwon : new boolean[] {false, true}) for (String locale : new String[] {"en", "zh-CN", "ja"}) try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true, markwon)) {
            h.set("language", locale); h.call("render");
            JSONObject value = chat(), turn = value.getJSONArray("turns").getJSONObject(0);
            JSONArray parts = new JSONArray().put(new JSONObject("{role:'user',kind:'text',text:'Host recovery prompt'}"))
                    .put(new JSONObject("{role:'assistant',kind:'text',phase:'final_answer',text:'Verified recovery result'}"));
            turn.put("actor_kind", "work_recovery").put("user_id", "alice").put("status", "running").put("part_end", parts.length());
            value.put("turns", new JSONArray().put(turn)).getJSONObject("transcript").put("parts", parts); show(h, value);
            NativeMarkwonHistory history = h.get("markwonHistory"); if (history != null) { history.scrollToPosition(0); NativeMarkwonHistoryTest.await(history); }
            View content = markwon ? history : h.get("historyContent"); String label = NativeText.translate("work.autoRecovery.actor", locale);
            assertNotNull(text(content, label + "\n" + NativeText.translate("work.autoRecovery.actorHint", locale))); assertEquals(0, views(content, NativeUserRow.class).size()); assertMissingText(content, "Host recovery prompt"); assertNotNull(text(content, "Verified recovery result"));
            parts.put(new JSONObject("{role:'user',kind:'text',user_id:'alice',text:'Human takeover input',timestamp:4000}")); turn.put("part_end", parts.length()); show(h, value); if (history != null) { history.scrollToPosition(0); NativeMarkwonHistoryTest.await(history); }
            List<NativeUserRow> users = views(content, NativeUserRow.class); assertEquals(1, users.size()); assertNotNull(text(users.get(0), "Human takeover input")); assertMissingText(content, "Host recovery prompt");
            assertNotNull(text(content, label + "\n" + NativeText.translate("work.autoRecovery.actorHint", locale)));
        }
    }

    @Test public void steeringInputsAndEarlierAnswersShareOneCollapsibleProcessWithTheirOwnFiles() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true, false)) {
            JSONObject value = chat();
            JSONArray parts = new JSONArray()
                    .put(new JSONObject("{role:'user',kind:'text',text:'Initial request',timestamp:1000}"))
                    .put(new JSONObject("{role:'assistant',kind:'text',phase:'final_answer',text:'First answer'}"))
                    .put(new JSONObject("{role:'user',kind:'text',text:'Follow up',timestamp:4000}"))
                    .put(new JSONObject("{role:'user',kind:'context',name:'notes.txt',file_path:'/fixture/notes.txt',text:'notes.txt'}"))
                    .put(new JSONObject("{role:'assistant',kind:'text',phase:'final_answer',text:'Second answer'}"));
            JSONObject turn = value.getJSONArray("turns").getJSONObject(0);
            turn.put("part_end", parts.length()).put("status", "running").remove("finished_at");
            turn.put("attachments", new JSONArray("[{id:'upload',name:'first.txt',media_type:'text/plain'}]"));
            value.put("turns", new JSONArray().put(turn)).getJSONObject("transcript").put("parts", parts);
            show(h, value);
            LinearLayout content = h.get("historyContent");
            List<NativeUserRow> users = views(content, NativeUserRow.class);
            List<NativeTurn> responses = views(content, NativeTurn.class);
            assertEquals(1, users.size()); assertEquals(1, responses.size());
            assertNotNull(text(users.get(0), "Initial request")); assertMissingText(content, "Follow up");
            assertMissingText(content, "First answer"); assertNotNull(text(responses.get(0), "Second answer"));
            assertEquals(1, users.get(0).attachments.getChildCount()); assertNotNull(text(users.get(0).attachments, "first.txt"));
            ((View) responses.get(0).activity.summaryLabel.getParent()).performClick(); layout(h);
            users = views(content, NativeUserRow.class); assertEquals(2, users.size());
            assertNotNull(text(users.get(1), "Follow up")); assertNotNull(text(responses.get(0).activity, "First answer"));
            assertEquals(1, users.get(1).attachments.getChildCount()); assertNotNull(text(users.get(1).attachments, "notes.txt"));
            assertTrue(content.indexOfChild(users.get(0)) < content.indexOfChild(responses.get(0)));
            assertTrue(views(responses.get(0).activity, NativeUserRow.class).contains(users.get(1)));
            assertFalse(users.get(1).message.footer.time.getText().toString().isEmpty());
            assertEquals(4000L, (long) ReflectionHelpers.getField(users.get(1).message.footer, "timestamp"));
            assertEquals(users.get(0).getWidth(), users.get(1).getWidth());
            int[] firstPosition = new int[2], followPosition = new int[2];
            users.get(0).content.getLocationOnScreen(firstPosition); users.get(1).content.getLocationOnScreen(followPosition);
            assertEquals(firstPosition[0] + users.get(0).content.getWidth(), followPosition[0] + users.get(1).content.getWidth());
            assertTrue(users.get(1).content.getRight() > users.get(1).getWidth()/2);
            parts.put(new JSONObject("{role:'user',kind:'text',text:'Third request'}")); turn.put("part_end", parts.length());
            show(h, value);
            List<NativeUserRow> next = views(content, NativeUserRow.class);
            assertEquals(3, next.size()); assertSame(users.get(0), next.get(0)); assertSame(users.get(1), next.get(1));
            assertSame(responses.get(0), views(content, NativeTurn.class).get(0));
            assertNotNull(text(next.get(2), "Third request"));
            assertNotNull(text(responses.get(0).activity, "Second answer"));
            assertTrue(responses.get(0).activity.summaryLabel.getText().toString().startsWith("Working for"));
            assertEquals("Original turn state stays running", "running", turn.optString("status"));
            parts.put(new JSONObject("{role:'assistant',kind:'text',phase:'final_answer',text:'Third answer'}"));
            turn.put("part_end", parts.length()).put("status", "completed").put("finished_at", 6000); show(h, value);
            assertEquals(1, views(content, NativeUserRow.class).size()); assertEquals(1, views(content, NativeTurn.class).size());
            assertMissingText(content, "Follow up"); assertMissingText(content, "Third request"); assertMissingText(content, "First answer");
            assertNotNull(text(content, "Third answer"));
            ((View) responses.get(0).activity.summaryLabel.getParent()).performClick(); layout(h);
            assertEquals(3, views(content, NativeUserRow.class).size());
            NativeUserRow followup = views(content, NativeUserRow.class).get(1);
            ((NativeAttachmentCard) followup.attachments.getChildAt(0)).open.performClick();
            assertEquals("/fixture/notes.txt", h.<NativeFileBrowser>get("fileBrowser").state.target.path);
        }
    }

    @Test public void nativeHistoricalImageAndFileAttachmentsRenderWithoutUploadMetadataAndKeepClickOwnership() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true, false)) {
            android.graphics.Bitmap bitmap = android.graphics.Bitmap.createBitmap(16, 8, android.graphics.Bitmap.Config.ARGB_8888);
            bitmap.eraseColor(0xff52704a); java.io.ByteArrayOutputStream encoded = new java.io.ByteArrayOutputStream(); bitmap.compress(android.graphics.Bitmap.CompressFormat.PNG, 100, encoded); bitmap.recycle();
            String source = "data:image/png;base64," + android.util.Base64.encodeToString(encoded.toByteArray(), android.util.Base64.NO_WRAP);
            List<Runnable> jobs = new ArrayList<>(); h.set("fileImages", new NativeImages(jobs::add, path -> { throw new AssertionError("Historical image must use persisted pixels"); }));
            JSONObject page = chat(), turn = page.getJSONArray("turns").getJSONObject(0);
            JSONArray parts = page.getJSONObject("transcript").getJSONArray("parts");
            parts.put(0, new JSONObject().put("role", "user").put("kind", "image").put("name", "screen.png").put("image_url", source).put("text", "[image]"));
            parts.put(1, new JSONObject().put("role", "user").put("kind", "context").put("name", "notes.txt").put("file_path", "/fixture/notes.txt").put("text", "notes.txt"));
            show(h, page);
            NativeUserRow row = views(h.get("historyContent"), NativeUserRow.class).get(0);
            assertNotNull(row.attachments); assertEquals(2, row.attachments.getChildCount()); assertTrue(row.attachments.getHeight() > 0);
            NativeAttachmentCard image = (NativeAttachmentCard) row.attachments.getChildAt(0), file = (NativeAttachmentCard) row.attachments.getChildAt(1);
            assertTrue(image.getWidth() > 0); assertTrue(image.image.getHeight() > 0); assertNotNull(text(file, "notes.txt"));
            assertEquals(1, jobs.size()); jobs.remove(0).run(); Shadows.shadowOf(Looper.getMainLooper()).idle(); assertNotNull(image.image.getDrawable());
            image.open.performClick(); NativeImagePreview preview = h.get("imagePreview"); assertNotNull(preview); assertEquals("Preview screen.png", preview.content.getContentDescription());
            jobs.remove(0).run(); Shadows.shadowOf(Looper.getMainLooper()).idle(); assertNotNull(preview.content.image.getDrawable()); h.call("closeImagePreview");
            file.open.performClick();
            NativeFileBrowser browser = h.get("fileBrowser"); assertNotNull(browser);
            assertEquals("/fixture/notes.txt", browser.state.target.path);
            assertTrue("Opening the attachment must not request a download", MainActivityGoalTest.ShadowClient.calls.isEmpty());
            assertFalse(h.io.jobs.isEmpty());
            h.set("chatID", "another-chat"); image.open.performClick(); assertNull(h.get("imagePreview"));
        }
    }

    @Test public void attachmentOnlyDSHHistoryRendersCardsAndDownloadsOriginalAttachments() throws Exception {
        for (String kind : new String[]{"image", "file"}) try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true, false)) {
            JSONObject page = chat();
            String name = kind.equals("image") ? "native.png" : "native.txt";
            String previewPath = "/api/chats/chat-one/attachments?id=dsh%3Anative", downloadPath = previewPath + "&download=1";
            JSONObject attachment = new JSONObject().put("id", "dsh:native").put("name", name)
                    .put("media_type", kind.equals("image") ? "image/png" : "text/plain").put("size", 42)
                    .put("preview_url", previewPath).put("download_url", downloadPath);
            JSONArray parts = new JSONArray().put(new JSONObject().put("role", "user").put("kind", kind).put("attachment", attachment))
                    .put(new JSONObject().put("role", "assistant").put("kind", "text").put("phase", "final_answer").put("text", "Native response"));
            JSONObject turn = page.getJSONArray("turns").getJSONObject(0);
            turn.put("part_start", 0).put("input_end", 1).put("part_end", parts.length()).put("attachments", new JSONArray()).put("backend", "dsh");
            page.put("backend", "dsh").put("turns", new JSONArray().put(turn)).getJSONObject("transcript").put("parts", parts);
            List<Runnable> jobs = new ArrayList<>();
            h.set("fileImages", new NativeImages(jobs::add, path -> { throw new AssertionError("The scoped thumbnail is queued, not fetched by this test"); }));
            String original = parts.toString(); show(h, page);
            List<NativeUserRow> users = views(h.get("historyContent"), NativeUserRow.class);
            assertEquals(1, users.size()); NativeUserRow row = users.get(0);
            assertEquals(View.VISIBLE, row.getVisibility()); assertTrue(row.getHeight() > 0);
            assertNotNull(row.attachments); assertEquals(1, row.attachments.getChildCount());
            NativeAttachmentCard card = (NativeAttachmentCard) row.attachments.getChildAt(0);
            assertTrue(card.getWidth() > 0); assertTrue(card.getHeight() > 0);
            if (kind.equals("file")) assertNotNull(text(card, name)); else assertEquals(1, jobs.size());
            card.open.performClick();
            if (kind.equals("image")) {
                NativeImagePreview preview = h.get("imagePreview"); assertNotNull(preview);
                assertEquals("Preview " + name, preview.content.getContentDescription());
                preview.content.download.performClick();
            }
            Object pending = h.get("pendingDownload"); assertNotNull(pending);
            assertEquals(downloadPath, ReflectionHelpers.<String>getField(pending, "path"));
            assertEquals(original, parts.toString());
        }
    }

    @Test public void toolImageFileURLsUseDecodedLocalPathsForThumbnailsAndPreview() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true, false)) {
            android.graphics.Bitmap bitmap = android.graphics.Bitmap.createBitmap(16, 8, android.graphics.Bitmap.Config.ARGB_8888);
            bitmap.eraseColor(0xff52704a); java.io.ByteArrayOutputStream encoded = new java.io.ByteArrayOutputStream();
            bitmap.compress(android.graphics.Bitmap.CompressFormat.PNG, 100, encoded); bitmap.recycle();
            List<Runnable> jobs = new ArrayList<>(); List<String> requests = new ArrayList<>();
            h.set("fileImages", new NativeImages(jobs::add, path -> { requests.add(path); return new NativeFileData("image/png", encoded.toByteArray()); }));
            String[] paths = {"file:///fixture/company-sale.png", "file://localhost/fixture/company%20receipt.png",
                    "file:///fixture/%E8%B5%94%E4%BB%98%2B50%25.png", "/fixture/settlement-bank-payment.png", "build/artifacts/relative.png"};
            JSONObject page = chat(); JSONArray parts = page.getJSONObject("transcript").getJSONArray("parts");
            for (int i = 0; i < paths.length; i++) parts.put(3 + i, new JSONObject().put("role", "assistant").put("kind", "tool_use")
                    .put("id", "image-" + i).put("name", "view_image").put("text", "")
                    .put("tool", new JSONObject().put("kind", "image").put("image_paths", new JSONArray().put(paths[i]))));
            page.getJSONArray("turns").getJSONObject(1).put("part_end", parts.length());
            show(h, page); NativeViewedImages grid = views(h.get("historyContent"), NativeViewedImages.class).get(0);
            assertEquals(paths.length, grid.getChildCount()); assertEquals(paths.length, jobs.size());
            while (!jobs.isEmpty()) jobs.remove(0).run(); Shadows.shadowOf(Looper.getMainLooper()).idle();
            List<String> requestedPaths = new ArrayList<>();
            for (String request : requests) {
                assertEquals("/api/chats/chat-one/file", android.net.Uri.parse(request).getPath());
                assertEquals("1", android.net.Uri.parse(request).getQueryParameter("image"));
                requestedPaths.add(android.net.Uri.parse(request).getQueryParameter("path"));
            }
            assertEquals(List.of("/fixture/company-sale.png", "/fixture/company receipt.png", "/fixture/赔付+50%.png",
                    "/fixture/settlement-bank-payment.png", "build/artifacts/relative.png"), requestedPaths);
            for (android.widget.ImageView image : views(grid, android.widget.ImageView.class)) assertNotNull(image.getDrawable());
            grid.getChildAt(0).performClick(); NativeImagePreview preview = h.get("imagePreview"); assertNotNull(preview);
            assertEquals(1, jobs.size()); jobs.remove(0).run(); Shadows.shadowOf(Looper.getMainLooper()).idle();
            assertEquals(requests.get(0), requests.get(requests.size() - 1)); assertNotNull(preview.content.image.getDrawable());
        }
    }

    @Test public void toolImagePathsRejectRemoteAndMalformedFileURLs() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true, false)) {
            List<Runnable> jobs = new ArrayList<>();
            h.set("fileImages", new NativeImages(jobs::add, path -> { throw new AssertionError("Invalid image path reached transport: " + path); }));
            String[] paths = {"https://example.com/image.png", "file://remote-host/fixture/image.png",
                    "file:///fixture/bad%00.png", "file:///fixture/bad%.png", "//remote-host/image.png"};
            JSONObject page = chat(); JSONArray parts = page.getJSONObject("transcript").getJSONArray("parts");
            for (int i = 0; i < paths.length; i++) parts.put(3 + i, new JSONObject().put("role", "assistant").put("kind", "tool_use")
                    .put("id", "image-" + i).put("name", "view_image").put("text", "")
                    .put("tool", new JSONObject().put("kind", "image").put("image_paths", new JSONArray().put(paths[i]))));
            page.getJSONArray("turns").getJSONObject(1).put("part_end", parts.length());
            show(h, page); NativeViewedImages grid = views(h.get("historyContent"), NativeViewedImages.class).get(0);
            assertEquals(paths.length, grid.getChildCount()); assertTrue(jobs.isEmpty());
            for (int i = 0; i < grid.getChildCount(); i++) {
                assertEquals(View.VISIBLE, ((ViewGroup) grid.getChildAt(i)).getChildAt(1).getVisibility());
                grid.getChildAt(i).performClick(); assertNull(h.get("imagePreview"));
            }
            assertTrue(jobs.isEmpty());
        }
    }

    @Test public void toolImagePixelsUseCapturedChatAPIAndPreviewIgnoresRetiredOrForeignReferences() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true, false)) {
            List<Runnable> jobs = new ArrayList<>(); List<String> requests = new ArrayList<>();
            h.set("fileImages", new NativeImages(jobs::add, path -> { requests.add(path); throw new java.io.IOException("Missing fixture image"); }));
            JSONObject page = chat(); JSONArray parts = page.getJSONObject("transcript").getJSONArray("parts");
            String source = "/api/chats/chat-one/tool-image?ref=" + "a".repeat(64) + "&index=0";
            parts.put(3, new JSONObject().put("role","assistant").put("kind","tool_use").put("id","image-call").put("name","view_image").put("text","")
                    .put("tool",new JSONObject().put("kind","image").put("image_paths",new JSONArray().put("/removed/picture.png"))));
            parts.put(new JSONObject().put("role","tool").put("kind","tool_result").put("id","image-call").put("text","")
                    .put("tool",new JSONObject().put("image_urls",new JSONArray().put(source))));
            page.getJSONArray("turns").getJSONObject(1).put("part_end",5);
            show(h,page); NativeViewedImages grid = views(h.get("historyContent"), NativeViewedImages.class).get(0); View open = grid.getChildAt(0);
            assertEquals(1,jobs.size()); jobs.remove(0).run(); Shadows.shadowOf(Looper.getMainLooper()).idle(); assertEquals(List.of(source),requests);
            open.performClick(); NativeImagePreview preview = h.get("imagePreview"); assertNotNull(preview); assertEquals("Preview picture.png",preview.content.getContentDescription());
            jobs.remove(0).run(); Shadows.shadowOf(Looper.getMainLooper()).idle(); assertEquals(List.of(source,source),requests); h.call("closeImagePreview");
            h.set("chatID","another-chat"); open.performClick(); assertNull(h.get("imagePreview")); assertTrue(MainActivityGoalTest.ShadowClient.calls.isEmpty());
            h.set("chatID","chat-one"); parts.getJSONObject(3).getJSONObject("tool").put("image_paths",new JSONArray());
            parts.getJSONObject(4).getJSONObject("tool").put("image_urls",new JSONArray().put(source.replace("chat-one","foreign-chat")));
            show(h,page); assertTrue(jobs.isEmpty()); assertEquals(2,requests.size());
            views(h.get("historyContent"), NativeViewedImages.class).get(0).getChildAt(0).performClick(); assertNull(h.get("imagePreview"));
        }
    }

    @Test public void nativeToolImagesPreviewSavedPixelsAfterTheOriginalFileWasRemoved() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true, false)) {
            android.graphics.Bitmap bitmap = android.graphics.Bitmap.createBitmap(16, 8, android.graphics.Bitmap.Config.ARGB_8888);
            bitmap.eraseColor(0xff52704a); java.io.ByteArrayOutputStream encoded = new java.io.ByteArrayOutputStream();
            bitmap.compress(android.graphics.Bitmap.CompressFormat.PNG, 100, encoded); bitmap.recycle();
            String ref = "native-tool-" + java.util.Base64.getUrlEncoder().withoutPadding().encodeToString(
                    "{\"c\":\"chat-one\",\"t\":\"native-turn\",\"i\":\"image-call\",\"k\":\"tool_result\"}".getBytes(java.nio.charset.StandardCharsets.UTF_8));
            String source = "/api/chats/chat-one/tool-image?ref=" + ref + "&index=0";
            List<Runnable> jobs = new ArrayList<>(); List<String> requests = new ArrayList<>();
            h.set("fileImages", new NativeImages(jobs::add, path -> {
                assertEquals("Saved tool pixels must take precedence over the removed file", source, path);
                requests.add(path); return new NativeFileData("image/png", encoded.toByteArray());
            }));
            JSONObject page = chat(); JSONArray parts = page.getJSONObject("transcript").getJSONArray("parts");
            parts.put(3, new JSONObject().put("role", "assistant").put("kind", "tool_use").put("id", "image-call").put("name", "functions.view_image").put("text", "")
                    .put("tool", new JSONObject().put("kind", "image").put("image_paths", new JSONArray().put("/removed/temp/screenshot.png")).put("image_urls", new JSONArray().put(source))));
            page.getJSONArray("turns").getJSONObject(1).put("part_end", 4);
            show(h, page); NativeViewedImages grid = views(h.get("historyContent"), NativeViewedImages.class).get(0);
            assertEquals(1, jobs.size()); jobs.remove(0).run(); Shadows.shadowOf(Looper.getMainLooper()).idle();
            assertNotNull(views(grid, android.widget.ImageView.class).get(0).getDrawable());
            grid.getChildAt(0).performClick(); NativeImagePreview preview = h.get("imagePreview"); assertNotNull(preview);
            assertEquals(1, jobs.size()); jobs.remove(0).run(); Shadows.shadowOf(Looper.getMainLooper()).idle();
            assertNotNull(preview.content.image.getDrawable()); assertEquals(View.GONE, preview.content.status.getVisibility());
            assertEquals(List.of(source, source), requests); h.call("closeImagePreview");
            parts.getJSONObject(3).getJSONObject("tool").put("image_paths", new JSONArray());
            parts.getJSONObject(3).getJSONObject("tool").put("image_urls", new JSONArray().put(source.replace("chat-one", "foreign-chat")));
            show(h, page); assertTrue(jobs.isEmpty());
            views(h.get("historyContent"), NativeViewedImages.class).get(0).getChildAt(0).performClick(); assertNull(h.get("imagePreview"));
        }
    }

    @Test public void providerOnlyInputHasNoEmptyUserRowAndCompactionRebindsWithoutTextChanges() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true, false)) {
            JSONObject value = chat();
            JSONArray parts = value.getJSONObject("transcript").getJSONArray("parts");
            parts.getJSONObject(0).put("role", "assistant").put("text", "Historical answer");
            JSONObject turn = value.getJSONArray("turns").getJSONObject(1);
            turn.put("compacting", false);
            show(h, value);
            assertEquals(1, views(h.get("historyContent"), NativeUserRow.class).size());
            NativeTurn response = views(h.get("historyContent"), NativeTurn.class).get(1);
            assertFalse(response.activity.summaryLabel.getText().toString().contains("Compacting context"));
            turn.put("compacting", true);
            show(h, value);
            assertSame(response, views(h.get("historyContent"), NativeTurn.class).get(1));
            assertTrue(response.activity.summaryLabel.getText().toString().contains("Compacting context"));
            turn.put("compacting", false);
            show(h, value);
            assertFalse(response.activity.summaryLabel.getText().toString().contains("Compacting context"));
        }
    }
    private <T extends View> List<T> views(View parent, Class<T> type) {
        List<T> result = new ArrayList<>();
        if (type.isInstance(parent)) result.add(type.cast(parent));
        if (parent instanceof ViewGroup) for(int i=0;i<((ViewGroup)parent).getChildCount();i++) result.addAll(views(((ViewGroup)parent).getChildAt(i),type));
        return result;
    }
    private TextView text(View parent, String value) {
        for (TextView text : views(parent,TextView.class)) if (text.getText().toString().startsWith(value)) return text;
        throw new AssertionError("Missing text " + value);
    }
    private void assertMissingText(View parent, String value) {
        for (TextView text : views(parent,TextView.class)) assertFalse("Unexpected text " + value, text.getText().toString().startsWith(value));
    }

    @Test public void settingsOverlayKeepsTranscriptEditorSelectionAndScrollTree() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true, false)) {
            show(h, chat()); View root = h.get("root"), history = h.get("history"), composer = h.get("composer");
            LinearLayout content = h.get("historyContent"); NativeUserRow first = views(content, NativeUserRow.class).get(0);
            first.message.toggle.performClick(); layout(h);
            TextView answer = text(content, "Selectable answer"); Object document = answer.getText();
            Selection.setSelection((Spannable) document, 2, 7);
            h.call("openSettings"); NativeSettings dialog = h.get("settingsDialog"); assertTrue(dialog.isShowing());
            assertSame(root, h.get("root")); assertSame(history, h.get("history")); assertSame(composer, h.get("composer"));
            assertSame(document, answer.getText()); assertEquals(7, answer.getSelectionEnd());
            h.call("openSettings"); assertSame(dialog, h.get("settingsDialog"));
            dialog.content.close.performClick();
            assertNull(h.get("settingsDialog")); assertNull(h.get("connectionSettings")); assertFalse(h.<Boolean>get("settingsOpen"));
            assertSame(root, h.get("root")); assertSame(content, h.get("historyContent")); assertSame(composer, h.get("composer"));
            assertSame(document, answer.getText()); assertEquals(2, answer.getSelectionStart()); assertTrue(first.message.content.expanded);
            assertTrue(MainActivityGoalTest.ShadowClient.calls.isEmpty());
        }
    }

    @Test public void scrollingUserAndAgentMessagesNeverPaintOverTheWorkspaceHeader() throws Exception {
        for (String theme : new String[] {"light", "dark"}) try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true, false)) {
            h.set("theme", theme); h.call("render");
            JSONObject value = chat();
            value.getJSONObject("transcript").getJSONArray("parts").getJSONObject(1).put("text", "Agent response\n\n".repeat(80));
            show(h, value);
            views(h.get("historyContent"), NativeUserRow.class).get(0).message.toggle.performClick();
            layout(h);
            View root = h.get("root");
            androidx.core.widget.NestedScrollView history = h.get("history");
            NativeUi.Header header = h.get("workspaceHeader");
            int[] expected = null;
            for (int top : new int[] {0, 40, 100, 250, 500, 800, 1200}) {
                history.scrollTo(0, top);
                android.graphics.Bitmap image = android.graphics.Bitmap.createBitmap(root.getWidth(), root.getHeight(), android.graphics.Bitmap.Config.ARGB_8888);
                try {
                    root.draw(new android.graphics.Canvas(image));
                    int[] pixels = new int[root.getWidth() * (header.getHeight() + 1)];
                    image.getPixels(pixels, 0, root.getWidth(), 0, 0, root.getWidth(), header.getHeight() + 1);
                    if (expected == null) expected = pixels;
                    else assertArrayEquals(theme + " header changed at scroll " + top, expected, pixels);
                } finally { image.recycle(); }
            }
            assertTrue("The fixture must actually scroll past both message types", history.getScrollY() >= 1200);
        }
    }

    @Test public void unchangedComposerAndPresenceUpdatesKeepTextHintsIconsAndAvatarTrees() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true, false)) {
            show(h, chat()); NativeUi.Composer composer = h.composer(); NativeUi.Header header = h.get("workspaceHeader");
            Object hint = composer.input.getHint(), label = composer.model.label.getText(), icon = composer.model.symbol.getDrawable();
            View people = header.online.getChildAt(0);
            for (int i = 0; i < 8; i++) { h.call("updateComposer"); h.call("updateHeaderPeople"); layout(h); }
            assertSame(hint, composer.input.getHint()); assertSame(label, composer.model.label.getText());
            assertSame(icon, composer.model.symbol.getDrawable()); assertSame(people, header.online.getChildAt(0));
        }
    }

    @Test public void productionLongTranscriptUsesViewportRowsAndRebindsOffscreenDataOnReturn() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true, false)) {
            JSONObject value = chat(); JSONArray parts = new JSONArray(), turns = new JSONArray();
            for (int i = 0; i < 100; i++) {
                parts.put(new JSONObject().put("role", "user").put("kind", "text").put("text", "Prompt " + i));
                parts.put(new JSONObject().put("role", "assistant").put("kind", "text").put("phase", "final_answer").put("text", "Answer " + i));
                turns.put(new JSONObject().put("id", "long-" + i).put("status", "completed").put("part_start", i * 2).put("input_end", i * 2 + 1).put("part_end", i * 2 + 2));
            }
            value.put("status", "completed").put("turns", turns).put("transcript", new JSONObject().put("parts", parts));
            show(h, value); for (int i = 0; i < 8; i++) layout(h);
            LinearLayout content = h.get("historyContent"); assertEquals(100, content.getChildCount());
            assertTrue(content.getChildAt(0) instanceof NativeTranscriptViewport.Row);
            assertTrue("Only visible user rows are mounted", views(content, NativeUserRow.class).size() < 20);
            parts.getJSONObject(1).put("text", "Updated offscreen answer"); h.call("renderChat");
            for (int i = 0; i < 8; i++) layout(h);
            h.<androidx.core.widget.NestedScrollView>get("history").scrollTo(0, 0); for (int i = 0; i < 8; i++) layout(h);
            assertNotNull(text(content, "Updated offscreen answer"));
            assertEquals(200, h.<JSONObject>get("chat").getJSONObject("transcript").getJSONArray("parts").length());
            assertTrue(views(content, NativeUserRow.class).size() < 20);
            NativeUserRow first = views(content, NativeUserRow.class).get(0);
            TextView answer = text(content, "Updated offscreen answer"); Object document = answer.getText();
            h.<androidx.core.widget.NestedScrollView>get("history").scrollTo(0, 2000); for (int i = 0; i < 8; i++) layout(h);
            assertFalse(first.isAttachedToWindow());
            h.<androidx.core.widget.NestedScrollView>get("history").scrollTo(0, 0); for (int i = 0; i < 8; i++) layout(h);
            assertSame(first, views(content, NativeUserRow.class).get(0));
            assertSame(answer, text(content, "Updated offscreen answer")); assertSame(document, answer.getText());
        }
    }

    @Test public void streamingAndMetadataKeepOtherDocumentsExpansionSelectionAndCopyFeedback() throws Exception {
        try(MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true, false)) {
            JSONObject value = chat(); show(h,value);
            LinearLayout content=h.get("historyContent"); List<NativeUserRow> users=views(content,NativeUserRow.class); List<NativeTurn> responses=views(content,NativeTurn.class);
            NativeUserRow first=users.get(0); first.message.toggle.performClick(); layout(h); assertTrue(first.message.content.expanded);
            TextView selected=text(first,"Long prompt"); Object document=selected.getText(); Selection.setSelection((Spannable)document,2,8);
            TextView answer=text(responses.get(0),"Selectable answer"); Object answerDocument=answer.getText(); Selection.setSelection((Spannable)answerDocument,1,5);
            first.message.footer.copy.performClick(); assertEquals("Message copied",first.message.footer.copy.getContentDescription());
            value.getJSONObject("transcript").getJSONArray("parts").getJSONObject(3).put("text","New streaming answer");
            show(h,value); assertEquals(users,views(content,NativeUserRow.class)); assertEquals(responses,views(content,NativeTurn.class));
            assertSame(document,selected.getText()); assertEquals(2,selected.getSelectionStart()); assertEquals(8,selected.getSelectionEnd());
            assertSame(answerDocument,answer.getText()); assertEquals(1,answer.getSelectionStart()); assertTrue(first.message.content.expanded);
            assertEquals("Message copied",first.message.footer.copy.getContentDescription());
            JSONObject clone=new JSONObject(value.toString()).put("title","Metadata only").put("updated_at",99);
            clone.getJSONArray("turns").getJSONObject(0).put("model","new-model"); show(h,clone);
            assertSame(responses.get(0),views(content,NativeTurn.class).get(0)); assertSame(answerDocument,answer.getText());
            assertSame(document,selected.getText()); assertEquals("Message copied",first.message.footer.copy.getContentDescription());
            Shadows.shadowOf(Looper.getMainLooper()).idleFor(Duration.ofMillis(2001)); assertEquals("Copy message",first.message.footer.copy.getContentDescription());
        }
    }

    @Test public void historyRebasesPartsWithoutDetachingExistingNodesOrReplacingTheirDocuments() throws Exception {
        try(MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true, false)) {
            JSONObject value=chat(); show(h,value); LinearLayout content=h.get("historyContent");
            NativeUserRow first=views(content,NativeUserRow.class).get(0); NativeTurn response=views(content,NativeTurn.class).get(0);
            TextView answer=text(response,"Selectable answer"); Object document=answer.getText(); Selection.setSelection((Spannable)document,2,6);
            java.util.concurrent.atomic.AtomicInteger detached=new java.util.concurrent.atomic.AtomicInteger();
            first.addOnAttachStateChangeListener(new View.OnAttachStateChangeListener(){public void onViewAttachedToWindow(View view){} public void onViewDetachedFromWindow(View view){detached.incrementAndGet();}});
            JSONObject older=chat(); older.getJSONArray("turns").getJSONObject(0).put("id","older-0"); older.getJSONArray("turns").getJSONObject(1).put("id","older-1");
            show(h,NativeChatState.prepend(value,older));
            assertSame(first,views(content,NativeUserRow.class).get(2)); assertSame(response,views(content,NativeTurn.class).get(2));
            assertSame(document,answer.getText()); assertEquals(2,answer.getSelectionStart()); assertEquals(0,detached.get());
        }
    }

    @Test public void profileRefreshRebindsNameAndLocalAvatarWithoutLosingSelectionOrCopyState() throws Exception {
        try(MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true, false)) {
            h.set("user",new JSONObject().put("id","alice").put("nickname","Original").put("avatar",NativeAvatars.options("clay","one")));
            JSONObject value=chat(); show(h,value); NativeUserRow row=views(h.get("historyContent"),NativeUserRow.class).get(0);
            TextView selected=text(row,"Long prompt"); Object document=selected.getText(); Selection.setSelection((Spannable)document,2,7);
            row.message.footer.copy.performClick(); View avatar=row.getChildAt(1);
            JSONObject update=new JSONObject().put("revision",5).put("people",new JSONArray().put(new JSONObject().put("id","alice").put("nickname","Renamed").put("avatar",NativeAvatars.options("pixel-art","two"))));
            ReflectionHelpers.callInstanceMethod(h.activity,"workspaceEvent",ReflectionHelpers.ClassParameter.from(String.class,"profiles"),ReflectionHelpers.ClassParameter.from(String.class,update.toString()),ReflectionHelpers.ClassParameter.from(int.class,h.<Integer>get("workspaceEpoch")));
            layout(h); assertSame(row,views(h.get("historyContent"),NativeUserRow.class).get(0)); assertSame(avatar,row.getChildAt(1));
            assertEquals("Renamed",row.message.footer.author.getText().toString()); assertEquals("Renamed",row.getContentDescription());
            assertTrue(avatar.getTag().toString().contains("pixel-art")); assertSame(document,selected.getText()); assertEquals(7,selected.getSelectionEnd());
            assertEquals("Message copied",row.message.footer.copy.getContentDescription()); assertTrue(MainActivityGoalTest.ShadowClient.calls.isEmpty());
        }
    }

    @Test public void terminalMetadataKeepsUnchangedAnswerAndUpdatesTimestampButChangedTextIsNeverStale() throws Exception {
        try(MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true, false)) {
            JSONObject value=chat(); show(h,value); NativeTurn response=views(h.get("historyContent"),NativeTurn.class).get(1);
            NativeMessage message=views(response,NativeMessage.class).get(0); TextView selected=text(message,"Selectable answer 1"); Object document=selected.getText();
            Selection.setSelection((Spannable)document,2,8); message.footer.copy.performClick();
            value.getJSONArray("turns").getJSONObject(1).put("status","completed").put("finished_at",3000); show(h,value);
            assertSame(message,views(response,NativeMessage.class).get(0)); assertSame(document,selected.getText()); assertEquals(8,selected.getSelectionEnd());
            assertEquals("Message copied",message.footer.copy.getContentDescription()); assertSame(message.footer,message.footer.time.getParent());
            value.getJSONObject("transcript").getJSONArray("parts").getJSONObject(3).put("text","Actually changed answer"); show(h,value);
            NativeMessage replacement=views(response,NativeMessage.class).get(0); assertSame("Web retains the answer/footer when its text changes",message,replacement);
            assertEquals("Message copied",replacement.footer.copy.getContentDescription());
            replacement.footer.copy.performClick(); android.content.ClipboardManager clipboard=(android.content.ClipboardManager)h.activity.getSystemService(android.content.Context.CLIPBOARD_SERVICE);
            assertEquals("Actually changed answer",clipboard.getPrimaryClip().getItemAt(0).getText().toString());
        }
    }

    @Test public void realActivityToolSnapshotsKeepTheirMountedInputAndOutputUntilFinalAnswerCollapsesProcess() throws Exception {
        try(MainActivityGoalTest.Harness h=new MainActivityGoalTest.Harness(true, false)) {
            JSONObject value=chat();JSONArray parts=value.getJSONObject("transcript").getJSONArray("parts");JSONObject turn=value.getJSONArray("turns").getJSONObject(1);
            parts.put(3,new JSONObject().put("role","assistant").put("kind","tool_use").put("id","read-one").put("name","read_file").put("text","{\"file_path\":\"src/example.ts\"}"));show(h,value);
            NativeTurn response=views(h.get("historyContent"),NativeTurn.class).get(1);NativeActivityList activity=response.activity;
            TextView title=text(activity,"Read src/example.ts");((View)title.getParent()).performClick();layout(h);NativeToolDetail detail=views(activity,NativeToolDetail.class).get(0);TextView input=text(detail,"{\"file_path\"");Object document=input.getText();Selection.setSelection((Spannable)document,1,6);
            parts.put(new JSONObject().put("role","tool").put("kind","tool_result").put("text","First result"));turn.put("part_end",5);show(h,value);assertSame(activity,response.activity);assertSame(detail,views(activity,NativeToolDetail.class).get(0));assertSame(document,input.getText());assertEquals(6,input.getSelectionEnd());TextView output=text(detail,"First result");
            parts.getJSONObject(4).put("text","First result with live tail");turn.put("model","updated-model");show(h,value);assertSame(activity,response.activity);assertSame(output,text(detail,"First result with live tail"));assertSame(document,input.getText());assertEquals(6,input.getSelectionEnd());
            parts.put(new JSONObject().put("role","assistant").put("kind","text").put("phase","final_answer").put("text","Final answer"));turn.put("part_end",6);show(h,value);assertSame(activity,response.activity);assertTrue(views(activity,NativeToolDetail.class).isEmpty());assertFalse(detail.isAttachedToWindow());assertNotNull(text(response,"Final answer"));assertTrue(MainActivityGoalTest.ShadowClient.calls.isEmpty());
        }
    }

    @Test public void changedPromptsAndAttachmentsRetainMountedUserFooterDocumentsAndUnchangedImages() throws Exception {
        try(MainActivityGoalTest.Harness h=new MainActivityGoalTest.Harness(true, false)) {
            List<Runnable> loads=new ArrayList<>();h.set("fileImages",new NativeImages(loads::add,path->{throw new AssertionError("Do not execute image API in identity test");}));
            JSONObject value=chat(),turn=value.getJSONArray("turns").getJSONObject(0),image=new JSONObject("{id:'a',name:'old.png',media_type:'image/png'}"),file=new JSONObject("{id:'b',name:'note.txt',media_type:'text/plain',excerpt:'Original excerpt'}");
            turn.put("attachments",new JSONArray().put(image).put(file));show(h,value);NativeUserRow row=views(h.get("historyContent"),NativeUserRow.class).get(0);NativeMessage message=row.message;
            message.toggle.performClick();layout(h);TextView selected=text(row,"Long prompt");Object document=selected.getText();Selection.setSelection((Spannable)document,2,8);message.footer.copy.performClick();
            NativeAttachmentCards cards=row.attachments;NativeAttachmentCard first=(NativeAttachmentCard)cards.getChildAt(0),second=(NativeAttachmentCard)cards.getChildAt(1);View imageView=first.image;Object drawable=first.image.getDrawable();assertEquals(1,loads.size());
            value.getJSONObject("transcript").getJSONArray("parts").getJSONObject(0).put("text","Long prompt\n".repeat(16)+"\nUpdated tail");image.put("name","latest.png");file.put("excerpt","Updated excerpt");turn.put("attachments",new JSONArray().put(file).put(image));turn.put("started_at",3000);show(h,value);
            assertSame(row,views(h.get("historyContent"),NativeUserRow.class).get(0));assertSame(cards,row.attachments);assertSame(second,cards.getChildAt(0));assertSame(first,cards.getChildAt(1));assertSame(imageView,first.image);assertSame(drawable,first.image.getDrawable());assertEquals(1,loads.size());
            assertSame(document,selected.getText());assertEquals(8,selected.getSelectionEnd());assertTrue(message.content.expanded);assertEquals("Message copied",message.footer.copy.getContentDescription());assertNotNull(text(second,"Updated excerpt"));
            first.open.performClick();NativeImagePreview preview=h.get("imagePreview");assertNotNull(preview);assertEquals("Preview latest.png",preview.content.getContentDescription());h.call("closeImagePreview");
            turn.put("attachments",new JSONArray());show(h,value);assertNull(row.attachments);first.open.performClick();assertNull(h.get("imagePreview"));assertSame(document,selected.getText());assertEquals(8,selected.getSelectionEnd());
            View bubble=message.bubble;value.getJSONObject("transcript").getJSONArray("parts").getJSONObject(0).put("text","");show(h,value);
            assertNull("No text/files means the entire user row unmounts, as on Web",row.getParent());assertEquals(1,views(h.get("historyContent"),NativeUserRow.class).size());assertEquals(2,views(h.get("historyContent"),NativeTurn.class).size());
            value.getJSONObject("transcript").getJSONArray("parts").getJSONObject(0).put("text","Long prompt\n".repeat(16));show(h,value);
            NativeUserRow restored=views(h.get("historyContent"),NativeUserRow.class).get(0);assertNotSame(row,restored);assertNotSame(bubble,restored.message.bubble);assertFalse(restored.message.content.expanded);assertEquals("Copy message",restored.message.footer.copy.getContentDescription());assertTrue(MainActivityGoalTest.ShadowClient.calls.isEmpty());
        }
    }

    @Test public void retiredOrBackgroundAttachmentControlsCannotPreviewAnotherSelectionOrRevokedWorkspace() throws Exception {
        try(MainActivityGoalTest.Harness h=new MainActivityGoalTest.Harness(true, false)) {
            h.set("fileImages",new NativeImages(task->{},path->{throw new AssertionError("No image API in click-ownership test");}));JSONObject value=chat();value.getJSONArray("turns").getJSONObject(0).put("attachments",new JSONArray("[{id:'a',name:'image.png',media_type:'image/png'}]"));show(h,value);
            NativeUserRow row=views(h.get("historyContent"),NativeUserRow.class).get(0);View open=((NativeAttachmentCard)row.attachments.getChildAt(0)).open;
            h.controller.pause().stop();open.performClick();assertNull(h.get("imagePreview"));h.controller.start().resume();h.set("foreground",true);
            h.set("selectionEpoch",h.<Integer>get("selectionEpoch")+1);open.performClick();assertNull(h.get("imagePreview"));show(h,value);open.performClick();assertNotNull(h.get("imagePreview"));h.call("closeImagePreview");
            h.call("render");open.performClick();assertNull(h.get("imagePreview"));NativeUserRow current=views(h.get("historyContent"),NativeUserRow.class).get(0);View next=((NativeAttachmentCard)current.attachments.getChildAt(0)).open;
            h.set("user",null);next.performClick();assertNull(h.get("imagePreview"));assertTrue(MainActivityGoalTest.ShadowClient.calls.isEmpty());
        }
    }

    @Test public void approvalsStayKeyedAndRetiredButtonsCannotSubmitForAnotherApprovalOrChat() throws Exception {
        try(MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true, false)) {
            JSONObject value=chat(); JSONObject turn=value.getJSONArray("turns").getJSONObject(1);
            turn.put("pending_approval",new JSONObject().put("id","approval-one").put("title","Review action").put("detail","Detail")); show(h,value);
            Button old=textButton(h.get("historyContent"),"Allow once"); show(h,new JSONObject(value.toString())); assertSame(old,textButton(h.get("historyContent"),"Allow once"));
            turn.put("pending_approval",new JSONObject().put("id","approval-two").put("title","New review")); show(h,value); Button current=textButton(h.get("historyContent"),"Allow once");
            old.performClick(); assertTrue(h.io.jobs.isEmpty()); current.performClick(); assertEquals(1,h.io.jobs.size()); h.io.run();
            List<String> call=MainActivityGoalTest.ShadowClient.calls.get(0); assertEquals("/api/chats/chat-one/approvals",call.get(1)); assertEquals("approval-two",new JSONObject(call.get(2)).getString("id"));
            ReflectionHelpers.callInstanceMethod(h.activity,"openChat",ReflectionHelpers.ClassParameter.from(String.class,"other-chat"));
            int pendingReads = h.io.jobs.size(), requests = MainActivityGoalTest.ShadowClient.calls.size();
            current.performClick();
            assertEquals("Retired approval cannot enqueue work for the new chat", pendingReads, h.io.jobs.size());
            assertEquals(requests, MainActivityGoalTest.ShadowClient.calls.size());
        }
    }
    private Button textButton(View parent,String value) { for(Button button:views(parent,Button.class))if(button.getText().toString().equals(value))return button; throw new AssertionError(value); }

    @Test public void lastTurnToolDisclosuresPreserveReadingPositionUntilTheReaderReturnsToLatest() throws Exception {
        for (boolean virtual : new boolean[] {false, true}) for (boolean running : new boolean[] {false, true})
                try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true, false)) {
            JSONObject value = chat(), turn = value.getJSONArray("turns").getJSONObject(1);
            JSONArray parts = value.getJSONObject("transcript").getJSONArray("parts");
            parts.getJSONObject(1).put("text", "Earlier response paragraph.\n\n".repeat(60));
            parts.put(3, new JSONObject().put("role", "assistant").put("kind", "thinking").put("text", "Reasoning detail paragraph.\n\n".repeat(40)));
            if (virtual) {
                JSONArray padded = new JSONArray().put(parts.getJSONObject(0));
                for (int i = 0; i < 260; i++) padded.put(new JSONObject().put("role", "assistant").put("kind", "thinking").put("text", "Earlier reasoning " + i));
                padded.put(parts.getJSONObject(1)).put(parts.getJSONObject(2)).put(parts.getJSONObject(3));
                parts = padded; value.getJSONObject("transcript").put("parts", parts);
                value.getJSONArray("turns").getJSONObject(0).put("part_end", 262);
                turn.put("part_start", 262).put("input_end", 263);
                turn.put("part_end", parts.length());
            }
            turn.put("status", running ? "running" : "completed");
            show(h, value); for (int i = 0; i < 5; i++) layout(h);
            androidx.core.widget.NestedScrollView scroll = h.get("history"); View content = h.get("historyContent");
            NativeHistoryScroll.State state = h.get("historyScrollState");
            List<NativeTurn> mounted = views(content, NativeTurn.class);
            NativeActivityList activity = mounted.get(mounted.size() - 1).activity;
            if (!running) {
                int top = scroll.getScrollY(); ((View) activity.summaryLabel.getParent()).performClick();
                for (int i = 0; i < 5; i++) layout(h);
                assertEquals("Opening the last completed process must keep its heading in place", top, scroll.getScrollY());
            }
            h.<NativeComposerDock>get("composerDock").latest.performClick();
            Shadows.shadowOf(Looper.getMainLooper()).idleFor(Duration.ofMillis(400));
            assertTrue(state.following);
            NativeDisclosureRow tool = views(activity, NativeDisclosureRow.class).get(1);
            int top = scroll.getScrollY(), headingY = screenY(tool);
            tool.performClick(); for (int i = 0; i < 5; i++) layout(h);
            assertEquals("Opening a tool must not follow its newly expanded bottom", top, scroll.getScrollY());
            assertEquals(headingY, screenY(tool)); assertFalse(state.following);
            tool.performClick(); for (int i = 0; i < 5; i++) layout(h);
            assertEquals(Math.min(top, content.getHeight() - scroll.getHeight()), scroll.getScrollY());
            assertFalse("Clamping a collapsed document must not restart following", state.following);
            tool.performClick(); for (int i = 0; i < 5; i++) layout(h);
            assertEquals(top, scroll.getScrollY());
            parts.put(new JSONObject().put("role", "assistant").put("kind", "text").put("phase", "commentary").put("text", "New streamed output.\n\n".repeat(20)));
            turn.put("part_end", parts.length()); show(h, value); for (int i = 0; i < 5; i++) layout(h);
            assertEquals("Live updates must leave an inspected tool in place", top, scroll.getScrollY());
            h.<NativeComposerDock>get("composerDock").latest.performClick();
            Shadows.shadowOf(Looper.getMainLooper()).idleFor(Duration.ofMillis(400));
            assertEquals(content.getHeight() - scroll.getHeight(), scroll.getScrollY()); assertTrue(state.following);
            parts.put(new JSONObject().put("role", "assistant").put("kind", "text").put("phase", "commentary").put("text", "More streamed output.\n\n".repeat(10)));
            turn.put("part_end", parts.length()); show(h, value); for (int i = 0; i < 5; i++) layout(h);
            assertEquals("Returning to latest must resume normal following", content.getHeight() - scroll.getHeight(), scroll.getScrollY());
        }
    }

    private int screenY(View view) { int[] position = new int[2]; view.getLocationOnScreen(position); return position[1]; }

    @Test public void lastTurnLazyToolResponseDoesNotResumeFollowingAfterTheLoadingPlaceholder() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true, false)) {
            List<Runnable> jobs = new ArrayList<>(); String body = "Delayed command output\n".repeat(50);
            h.<NativeUi>get("ui").toolDetails = new NativeToolDetails(jobs::add, Runnable::run, path -> new JSONObject()
                    .put("text", body).put("offset", 0).put("next", body.length()).put("total", body.length()).put("version", "v1"));
            JSONObject value = chat(); JSONArray parts = value.getJSONObject("transcript").getJSONArray("parts");
            parts.getJSONObject(1).put("text", "Earlier response paragraph.\n\n".repeat(60));
            parts.put(3, new JSONObject().put("role", "assistant").put("kind", "tool_use").put("name", "exec_command").put("text", "")
                    .put("tool", new JSONObject().put("kind", "shell").put("version", "v1").put("ref", "a".repeat(64))
                            .put("href", "/chats/chat-one/tool-detail?ref=" + "a".repeat(64))));
            show(h, value); for (int i = 0; i < 5; i++) layout(h);
            androidx.core.widget.NestedScrollView scroll = h.get("history"); NativeHistoryScroll.State state = h.get("historyScrollState");
            NativeActivityList activity = views(h.get("historyContent"), NativeTurn.class).get(1).activity;
            NativeDisclosureRow tool = views(activity, NativeDisclosureRow.class).get(1);
            int top = scroll.getScrollY(), headingY = screenY(tool);
            assertTrue(state.following); tool.performClick(); for (int i = 0; i < 5; i++) layout(h);
            assertEquals(top, scroll.getScrollY()); assertFalse("The small loading placeholder must not restart following", state.following);
            Shadows.shadowOf(Looper.getMainLooper()).idle(); assertEquals(1, jobs.size()); jobs.remove(0).run();
            for (int i = 0; i < 5; i++) layout(h);
            assertEquals("A delayed body must expand below the same heading", top, scroll.getScrollY());
            assertEquals(headingY, screenY(tool)); assertFalse(state.following);
            tool.performClick(); for (int i = 0; i < 5; i++) layout(h);
            assertEquals(top, scroll.getScrollY()); assertFalse(state.following);
        }
    }

    @Test public void lastTurnImageAndToolGroupTogglesKeepTheirHeadingsInPlace() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true, false)) {
            h.set("fileImages", new NativeImages(task -> {}, path -> { throw new AssertionError("No image reads in scroll test"); }));
            JSONObject value = chat(); JSONArray parts = value.getJSONObject("transcript").getJSONArray("parts");
            parts.getJSONObject(1).put("text", "Earlier response paragraph.\n\n".repeat(60));
            parts.put(3, new JSONObject().put("role", "assistant").put("kind", "tool_use").put("name", "Read").put("text", "{\"file_path\":\"first.txt\"}"));
            parts.put(new JSONObject().put("role", "assistant").put("kind", "tool_use").put("name", "Read").put("text", "{\"file_path\":\"second.txt\"}"));
            parts.put(new JSONObject().put("role", "assistant").put("kind", "tool_use").put("name", "view_image").put("text", "{\"path\":\"/fixture/image.png\"}"));
            value.getJSONArray("turns").getJSONObject(1).put("part_end", parts.length());
            show(h, value); for (int i = 0; i < 5; i++) layout(h);
            NativeActivityList activity = views(h.get("historyContent"), NativeTurn.class).get(1).activity;
            androidx.core.widget.NestedScrollView scroll = h.get("history"); View content = h.get("historyContent");
            NativeHistoryScroll.State state = h.get("historyScrollState");
            for (String label : new String[] {"Read files", "Viewed 1 image"}) {
                NativeDisclosureRow heading = null;
                for (NativeDisclosureRow row : views(activity, NativeDisclosureRow.class)) if (row.label.getText().toString().equals(label)) heading = row;
                assertNotNull(heading);
                h.<NativeHistoryScroll>get("historyScroll").latest(); Shadows.shadowOf(Looper.getMainLooper()).idleFor(Duration.ofMillis(400));
                assertTrue(state.following);
                for (int i = 0; i < 4; i++) {
                    int top = scroll.getScrollY(), headingY = screenY(heading); heading.performClick();
                    for (int frame = 0; frame < 5; frame++) layout(h);
                    int expected = Math.min(top, content.getHeight() - scroll.getHeight());
                    assertEquals(label + " toggle " + i, expected, scroll.getScrollY());
                    if (expected == top) assertEquals(headingY, screenY(heading));
                    assertFalse(state.following);
                }
            }
        }
    }

    @Test public void latestIsWiredToTheCurrentActivitySurfaceAndOldOrBackgroundButtonsAreInert() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true, false)) {
            JSONObject value = chat();
            // 明确建立远离底部的历史，不依赖某个字号下短提示词展开后的偶然高度。
            value.getJSONObject("transcript").getJSONArray("parts").getJSONObject(1)
                    .put("text", "Earlier response paragraph.\n\n".repeat(60));
            show(h, value); for (int i = 0; i < 5; i++) layout(h);
            NativeComposerDock old = h.get("composerDock");
            androidx.core.widget.NestedScrollView scroll = h.get("history");
            assertTrue("The fixture must provide scrollable history", scroll.canScrollVertically(-1));
            assertEquals(View.GONE, old.latest.getVisibility());
            scroll.scrollTo(0, 0);
            assertTrue(scroll.canScrollVertically(1)); assertEquals(View.VISIBLE, old.latest.getVisibility());
            old.latest.performClick(); Shadows.shadowOf(Looper.getMainLooper()).idleFor(Duration.ofMillis(400));
            assertEquals(h.<View>get("historyContent").getHeight() - scroll.getHeight(), scroll.getScrollY());
            assertEquals(View.GONE, old.latest.getVisibility());
            h.call("render"); for (int i = 0; i < 5; i++) layout(h);
            androidx.core.widget.NestedScrollView next = h.get("history");
            NativeComposerDock current = h.get("composerDock"); assertNotSame(old, current);
            next.scrollTo(0, 0); assertEquals(View.VISIBLE, current.latest.getVisibility());
            old.latest.performClick(); Shadows.shadowOf(Looper.getMainLooper()).idleFor(Duration.ofMillis(400));
            assertEquals(0, next.getScrollY()); assertEquals(View.VISIBLE, current.latest.getVisibility());
            current.latest.performClick(); Shadows.shadowOf(Looper.getMainLooper()).idleFor(Duration.ofMillis(400));
            assertEquals(h.<View>get("historyContent").getHeight() - next.getHeight(), next.getScrollY());
            assertEquals(View.GONE, current.latest.getVisibility());
            next.scrollTo(0, 0); assertEquals(View.VISIBLE, current.latest.getVisibility());
            h.controller.pause().stop(); current.latest.performClick();
            Shadows.shadowOf(Looper.getMainLooper()).idleFor(Duration.ofMillis(400)); assertEquals(0, next.getScrollY());
        }
    }

    @Test public void shortHistoryDoesNotOfferScrollToLatest() throws Exception {
        try (MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true, false)) {
            JSONObject value = chat();
            value.put("status", "completed").put("turns", new JSONArray().put(value.getJSONArray("turns").getJSONObject(0)));
            value.getJSONObject("transcript").put("parts", new JSONArray()
                    .put(new JSONObject("{role:'user',kind:'text',text:'Short request'}"))
                    .put(new JSONObject("{role:'assistant',kind:'text',phase:'final_answer',text:'Short answer'}")));
            show(h, value); for (int i = 0; i < 5; i++) layout(h);
            androidx.core.widget.NestedScrollView scroll = h.get("history"); scroll.scrollTo(0, 0);
            assertFalse(scroll.canScrollVertically(1));
            assertEquals(View.GONE, h.<NativeComposerDock>get("composerDock").latest.getVisibility());
        }
    }

    @Test public void stoppedErrorsAreHiddenAndRetiredTurnViewsAreRemoved() throws Exception {
        try(MainActivityGoalTest.Harness h = new MainActivityGoalTest.Harness(true, false)) {
            JSONObject value=chat(); value.getJSONArray("turns").getJSONObject(1).put("error","Failure text"); show(h,value); TextView error=text(h.get("historyContent"),"Failure text");
            value.getJSONArray("turns").getJSONObject(1).put("status","stopped"); show(h,value); assertFalse(error.isAttachedToWindow());
            NativeUserRow retired=views(h.get("historyContent"),NativeUserRow.class).get(0); value.getJSONArray("turns").remove(0); show(h,value); assertNull(retired.getParent());
            assertEquals(1,views(h.get("historyContent"),NativeTurn.class).size());
        }
    }
}
