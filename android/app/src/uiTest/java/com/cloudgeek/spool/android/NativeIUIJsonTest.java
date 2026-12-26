package com.cloudgeek.spool.android;

import static org.junit.Assert.*;

import java.nio.charset.StandardCharsets;
import org.json.JSONArray;
import org.json.JSONObject;
import org.junit.Test;
import org.junit.runner.RunWith;
import org.robolectric.annotation.Config;

/** 核对共享 JSON 协议的实际编码、配额字节数与解析后的字符串身份。 */
@RunWith(org.robolectric.RobolectricTestRunner.class)
@Config(sdk = 35)
public class NativeIUIJsonTest {
    @Test public void stringEncodingMatchesWellFormedJsonAndRoundTripsEveryCodeUnit() throws Exception {
        String[] values = {"", "/", "\\/", "\"\\\b\f\n\r\t\u0000", "\ud800", "\udc00", "\ud800x\udc00", "\ud83d\ude00", "中文\u2028\u2029"};
        String[] expected = {"\"\"", "\"/\"", "\"\\\\/\"", "\"\\\"\\\\\\b\\f\\n\\r\\t\\u0000\"", "\"\\ud800\"", "\"\\udc00\"", "\"\\ud800x\\udc00\"", "\"\ud83d\ude00\"", "\"中文\u2028\u2029\""};
        for (int index = 0; index < values.length; index++) {
            assertEquals("JSON 编码必须遵循共享字符串语义", expected[index], NativeIUIJson.stringify(values[index]));
            assertEquals(expected[index].getBytes(StandardCharsets.UTF_8).length, NativeIUIJson.bytes(values[index]));
            assertEquals(values[index], new JSONArray("[" + new String(NativeIUIJson.encode(values[index]), StandardCharsets.UTF_8) + "]").getString(0));
        }
        JSONObject object = new JSONObject().put("\ud800/", new JSONArray().put("\\/\udc00").put(JSONObject.NULL).put(true));
        JSONObject decoded = new JSONObject(new String(NativeIUIJson.encode(object), StandardCharsets.UTF_8));
        assertEquals("\\/\udc00", decoded.getJSONArray("\ud800/").getString(0));
        assertTrue(decoded.getJSONArray("\ud800/").isNull(1)); assertTrue(decoded.getJSONArray("\ud800/").getBoolean(2));
    }

    @Test public void numberEncodingAndQuotaUseEcmaScriptDecimalAndExponentBoundaries() throws Exception {
        double[] values = {10000000d, 1e-6, 1e-7, 1e20, 1e21, 1e23, Double.MIN_VALUE, Double.MAX_VALUE,
                -0d, -1e21, 1000000000000000128d, .30000000000000004};
        String[] expected = {"10000000", "0.000001", "1e-7", "100000000000000000000", "1e+21", "1e+23", "5e-324", "1.7976931348623157e+308",
                "0", "-1e+21", "1000000000000000100", "0.30000000000000004"};
        JSONArray array = new JSONArray();
        for (int index = 0; index < values.length; index++) {
            array.put(values[index]);
            assertEquals(expected[index], NativeIUIJson.stringify(values[index]));
            assertEquals(expected[index].length(), NativeIUIJson.bytes(values[index]));
        }
        String json = "[" + String.join(",", expected) + "]";
        assertEquals(json, NativeIUIJson.stringify(array)); assertEquals(json.length(), NativeIUIJson.bytes(array));
        JSONArray decoded = new JSONArray(new String(NativeIUIJson.encode(array), StandardCharsets.UTF_8));
        for (int index = 0; index < values.length; index++) assertEquals(values[index], decoded.getDouble(index), 0);
    }

    @Test public void invalidValuesFailBeforeTransportEncoding() {
        assertThrows(IllegalArgumentException.class, () -> NativeIUIJson.encode(Double.NaN));
        assertThrows(IllegalArgumentException.class, () -> NativeIUIJson.encode(Double.POSITIVE_INFINITY));
        assertThrows(IllegalArgumentException.class, () -> NativeIUIJson.encode(new Object()));
        JSONArray cycle = new JSONArray(); cycle.put(cycle);
        assertThrows(IllegalArgumentException.class, () -> NativeIUIJson.encode(cycle));
    }
}
