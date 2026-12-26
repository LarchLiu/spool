package com.cloudgeek.spool.android;

import java.math.BigDecimal;
import java.math.MathContext;
import java.math.RoundingMode;
import java.nio.charset.StandardCharsets;
import java.util.Iterator;
import org.json.JSONArray;
import org.json.JSONObject;

/** 共享 JSON.stringify 的配额与字符串编码；IPC 帧仍独立检查编码后的长度。 */
final class NativeIUIJson {
    private NativeIUIJson() { }

    static int bytes(Object value) { return encode(value).length; }

    static byte[] encode(Object value) { return stringify(value).getBytes(StandardCharsets.UTF_8); }

    static String stringify(Object value) {
        StringBuilder result = new StringBuilder();
        append(result, value, 0);
        return result.toString();
    }

    private static void append(StringBuilder result, Object value, int depth) {
        if (depth > 96) throw new IllegalArgumentException("IUI JSON depth limit");
        if (value == null || value == JSONObject.NULL) result.append("null");
        else if (value instanceof String) quote(result, (String) value);
        else if (value instanceof Boolean) result.append(value);
        else if (value instanceof Number) {
            double number = ((Number) value).doubleValue();
            if (!Double.isFinite(number)) throw new IllegalArgumentException("IUI nonfinite JSON");
            result.append(numberText(number));
        } else if (value instanceof JSONArray) {
            JSONArray array = (JSONArray) value;
            result.append('[');
            for (int index = 0; index < array.length(); index++) {
                if (index != 0) result.append(',');
                append(result, array.opt(index), depth + 1);
            }
            result.append(']');
        } else if (value instanceof JSONObject) {
            JSONObject object = (JSONObject) value;
            result.append('{');
            boolean first = true;
            for (Iterator<String> keys = object.keys(); keys.hasNext();) {
                String key = keys.next();
                if (!first) result.append(',');
                first = false;
                quote(result, key); result.append(':'); append(result, object.opt(key), depth + 1);
            }
            result.append('}');
        } else throw new IllegalArgumentException("IUI unsupported JSON");
    }

    private static void quote(StringBuilder result, String value) {
        String json = JSONObject.quote(value);
        for (int index = 0; index < json.length(); index++) {
            char ch = json.charAt(index);
            if (ch == '\\' && index + 1 < json.length()) {
                char next = json.charAt(++index);
                // org.json 额外转义斜杠，JSON.stringify 不转义；其它已有转义保持不变。
                if (next != '/') result.append('\\');
                result.append(next);
            } else if (Character.isHighSurrogate(ch) && index + 1 < json.length() && Character.isLowSurrogate(json.charAt(index + 1))) {
                result.append(ch).append(json.charAt(++index));
            } else if (Character.isSurrogate(ch)) {
                // UTF-8 编码器会替换孤立码元；well-formed JSON.stringify 使用 Unicode 转义。
                result.append("\\u");
                for (int shift = 12; shift >= 0; shift -= 4) result.append("0123456789abcdef".charAt((ch >> shift) & 15));
            } else result.append(ch);
        }
    }

    /** 使用可往返到同一 double 的最短、最近十进制表示，与 ECMAScript String(number) 一致。 */
    static String numberText(double number) {
        if (number == 0) return "0";
        if (Math.abs(number) <= 9007199254740991d && number == Math.rint(number)) return Long.toString((long) number);
        BigDecimal exact = new BigDecimal(number), shortest = exact;
        for (int precision = 1; precision <= 17; precision++) {
            shortest = exact.round(new MathContext(precision, RoundingMode.HALF_EVEN));
            if (shortest.doubleValue() == number) break;
        }
        shortest = shortest.stripTrailingZeros();
        int exponent = shortest.precision() - shortest.scale() - 1;
        if (exponent >= -6 && exponent < 21) return shortest.toPlainString();
        String digits = shortest.unscaledValue().abs().toString();
        return (number < 0 ? "-" : "") + digits.charAt(0) + (digits.length() == 1 ? "" : "." + digits.substring(1))
                + "e" + (exponent >= 0 ? "+" : "") + exponent;
    }
}
