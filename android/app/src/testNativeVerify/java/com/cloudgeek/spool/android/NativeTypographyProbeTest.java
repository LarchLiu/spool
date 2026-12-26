package com.cloudgeek.spool.android;

import static org.junit.Assert.*;

import android.content.Intent;
import android.os.Looper;
import android.view.View;
import java.nio.charset.StandardCharsets;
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

/** 验证真实 nativeVerify 资产和 View 布局，不匹配生产源码或 CSS 声明。 */
@RunWith(org.robolectric.RobolectricTestRunner.class)
@Config(sdk = 35)
@GraphicsMode(GraphicsMode.Mode.NATIVE)
@LooperMode(LooperMode.Mode.PAUSED)
public class NativeTypographyProbeTest {
    private JSONObject fixture() throws Exception {
        try (java.io.InputStream input = RuntimeEnvironment.getApplication().getAssets().open("typography-fixtures.json")) {
            return new JSONObject(new String(input.readAllBytes(), StandardCharsets.UTF_8));
        }
    }

    @Test public void sharedFixtureIsAvailableOnlyToTheVerificationScene() throws Exception {
        JSONObject fixture = fixture();
        assertEquals(1, fixture.getInt("version"));
        java.time.Instant.parse(fixture.getString("timestamp"));
        JSONObject samples = fixture.getJSONObject("samples");
        assertEquals(3, samples.length());
        for (String locale : new String[] {"zh-CN", "en", "ja"}) {
            JSONObject sample = samples.getJSONObject(locale);
            for (String key : new String[] {"title", "paragraph", "heading", "secondary", "action", "input", "note",
                    "navigation", "meeting", "speaker", "task", "quote"}) assertFalse(sample.getString(key).isEmpty());
        }
        String[] permissions = RuntimeEnvironment.getApplication().getPackageManager()
                .getPackageInfo(RuntimeEnvironment.getApplication().getPackageName(), android.content.pm.PackageManager.GET_PERMISSIONS).requestedPermissions;
        if (permissions != null) for (String permission : permissions) assertNotEquals(android.Manifest.permission.INTERNET, permission);
    }

    @Test public void currentNativeScenesMeasureAllSyntheticLocales() throws Exception {
        RuntimeEnvironment.setQualifiers("w360dp-h800dp-mdpi");
        JSONObject fixture = fixture();
        for (String locale : new String[] {"zh-CN", "en", "ja"}) for (String scene : new String[] {"components", "markwon", "iui"}) {
            Intent intent = new Intent(RuntimeEnvironment.getApplication(), NativeVisualProbeActivity.class)
                    .putExtra("screen", "typography").putExtra("locale", locale).putExtra("case", scene).putExtra("dark", locale.equals("ja"));
            try (ActivityController<NativeVisualProbeActivity> controller = Robolectric.buildActivity(NativeVisualProbeActivity.class, intent).setup()) {
                NativeVisualProbeActivity activity = controller.get();
                View content = activity.findViewById(android.R.id.content);
                JSONObject snapshot = null;
                // 驱动真实布局与生产异步 Markwon 解析器，等待已提交的渲染帧。
                for (int frame = 0; frame < 200; frame++) {
                    Shadows.shadowOf(Looper.getMainLooper()).idle();
                    NativeMarkwonHistoryTest.layout(content);
                    snapshot = activity.snapshot();
                    JSONObject typography = snapshot.getJSONObject("typography");
                    assertFalse(typography.optString("error"), typography.has("error"));
                    if (frame >= 4 && typography.getBoolean("ready")) break;
                    Thread.sleep(10);
                }
                assertNotNull(snapshot);
                assertTrue(scene + "/" + locale + " must reach a rendered frame", snapshot.getJSONObject("typography").getBoolean("ready"));
                assertEquals(locale, snapshot.getString("locale"));
                assertEquals(fixture.getInt("version"), snapshot.getJSONObject("fixture").getInt("version"));
                assertEquals(fixture.getString("timestamp"), snapshot.getJSONObject("fixture").getString("timestamp"));
                JSONObject sample = fixture.getJSONObject("samples").getJSONObject(locale);
                JSONObject texts = snapshot.getJSONObject("textViews");
                boolean input = false, paragraph = false, note = false, accessibleNavigation = false;
                for (java.util.Iterator<String> keys = texts.keys(); keys.hasNext();) {
                    JSONObject text = texts.getJSONObject(keys.next());
                    assertTrue(text.getDouble("fontSizePx") > 0);
                    assertTrue(text.getDouble("fontSizeSp") > 0);
                    assertTrue(text.getInt("lineHeightPx") > 0);
                    JSONArray lines = text.getJSONArray("lines");
                    for (int line = 0; line < lines.length(); line++) {
                        JSONObject metrics = lines.getJSONObject(line);
                        assertTrue(metrics.getInt("end") >= metrics.getInt("start"));
                        assertTrue(metrics.getInt("height") > 0);
                        assertTrue(metrics.has("baseline") && metrics.has("screenBaselineY") && metrics.has("width"));
                        assertTrue(metrics.getInt("ellipsisStart") >= 0 && metrics.getInt("ellipsisCount") >= 0);
                    }
                    String value = text.getString("text");
                    if (text.getString("type").equals("NativeAutosizeInput")) {
                        assertEquals(sample.getString("input"), value); assertTrue(lines.length() >= 3); input = true;
                    }
                    paragraph |= value.equals(sample.getString("paragraph"));
                    note |= value.equals(sample.getString("note")) && text.getString("type").equals("NativeIUIInput") && text.getBoolean("enabled");
                    accessibleNavigation |= value.equals(sample.getString("navigation"))
                            && text.getString("contentDescription").equals(value);
                }
                assertTrue("The production composer must retain the synthetic draft", input);
                assertTrue("The fixture paragraph must actually render", paragraph);
                if (scene.equals("components")) assertTrue("A truncated label retains its full accessible name", accessibleNavigation);
                if (scene.equals("iui")) assertTrue("The native IUI input must render fixture content", note);
                if (scene.equals("markwon")) {
                    assertEquals("markwon-recycler", snapshot.getString("markdownRenderer"));
                    assertTrue(snapshot.getBoolean("productionDefault"));
                    JSONObject metrics = snapshot.getJSONObject("typography").getJSONObject("markwon");
                    assertEquals(0, metrics.getInt("parseErrors")); assertEquals(0, metrics.getInt("pendingParses"));
                    assertTrue(metrics.getInt("blocks") > 0);
                }
            }
        }
    }
}
