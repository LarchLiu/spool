package com.cloudgeek.spool.android;

import static org.junit.Assert.*;
import android.app.Activity;
import android.content.Intent;
import java.io.ByteArrayInputStream;
import java.io.IOException;
import java.io.InputStream;
import java.nio.charset.StandardCharsets;
import org.junit.Test;
import org.junit.runner.RunWith;
import org.robolectric.Robolectric;
import org.robolectric.Shadows;
import org.robolectric.annotation.Config;

@RunWith(org.robolectric.RobolectricTestRunner.class)
@Config(sdk = 35)
public class NativeThemeDocumentsTest {
    private static byte[] json() { return "{\"version\":1,\"name\":\"Shared\",\"base\":\"spool\"}".getBytes(StandardCharsets.UTF_8); }
    @Test public void streamEnforcesByteBoundaryBeforeParsingAndRejectsMalformedUtf8AndDuplicateKeys() throws Exception {
        assertEquals("Shared", NativeThemeDocuments.read(new ByteArrayInputStream(json())).name);
        byte[] bom = ("\uFEFF" + new String(json(), StandardCharsets.UTF_8)).getBytes(StandardCharsets.UTF_8);
        assertEquals("Shared", NativeThemeDocuments.read(new ByteArrayInputStream(bom)).name);
        byte[] exact = new byte[65_536]; java.util.Arrays.fill(exact, (byte) ' '); System.arraycopy(json(), 0, exact, 0, json().length);
        assertEquals("Shared", NativeThemeDocuments.read(new ByteArrayInputStream(exact)).name);
        final int[] read = {0};
        InputStream endless = new InputStream() {
            public int read() { read[0]++; return ' '; }
            public int read(byte[] bytes, int start, int length) { read[0] += length; java.util.Arrays.fill(bytes, start, start + length, (byte) ' '); return length; }
        };
        assertThrows(IOException.class, () -> NativeThemeDocuments.read(endless)); assertEquals(65_537, read[0]);
        assertThrows(IOException.class, () -> NativeThemeDocuments.read(new ByteArrayInputStream(new byte[] {(byte) 0xC3, (byte) 0x28})));
        assertThrows(IOException.class, () -> NativeThemeDocuments.read(new ByteArrayInputStream("{\"version\":1,\"name\":\"a\",\"name\":\"b\",\"base\":\"spool\"}".getBytes(StandardCharsets.UTF_8))));
    }
    @Test public void systemDocumentIntentsUseJsonAndExportOnlyThemeFile() {
        try (var controller = Robolectric.buildActivity(Activity.class).setup()) {
            Activity activity = controller.get(); NativeThemeDocuments documents = NativeThemeDocuments.get(activity); Object client = new Object();
            documents.open(client, theme -> fail("Picker is not confirmation"), key -> {});
            var open = Shadows.shadowOf(activity).getNextStartedActivityForResult();
            assertEquals(Intent.ACTION_OPEN_DOCUMENT, open.intent.getAction()); assertEquals("application/json", open.intent.getType()); assertEquals(NativeThemeDocuments.OPEN, open.requestCode);
            NativeThemeFile.Theme theme = NativeThemeFile.parse(new String(json(), StandardCharsets.UTF_8));
            documents.export(client, theme, key -> {});
            var create = Shadows.shadowOf(activity).getNextStartedActivityForResult();
            assertEquals(Intent.ACTION_CREATE_DOCUMENT, create.intent.getAction()); assertEquals("Shared.json", create.intent.getStringExtra(Intent.EXTRA_TITLE));
            assertEquals(3, NativeThemeLibrary.json(theme).length()); assertFalse(NativeThemeLibrary.json(theme).has("id")); assertFalse(NativeThemeLibrary.json(theme).has("revision"));
            NativeThemeDocuments.close(activity);
        }
    }
}
