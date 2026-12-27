package com.cloudgeek.spool.android;

import java.util.Collections;
import java.util.HashSet;
import java.util.LinkedHashMap;
import java.util.Map;
import java.util.Set;
import java.util.regex.Matcher;
import java.util.regex.Pattern;

/** 主题文件 v1 的纯 JVM 严格解析器，不读取偏好或依赖 Android 运行时。 */
public final class NativeThemeFile {
    private static final int MAXIMUM_BYTES = 65_536;
    private static final Set<String> BASES = Set.of("spool", "paper", "mist", "forest", "graphite");
    private static final Set<String> ROLES = Set.of(
            "accent", "background", "sidebar", "elevated", "input", "text", "muted", "border");
    private static final Pattern NUMBER = Pattern.compile("-?(?:0|[1-9][0-9]*)(?:\\.[0-9]+)?(?:[eE][+-]?[0-9]+)?");
    private static final Pattern COLOR = Pattern.compile("#[0-9a-fA-F]{6}");

    private NativeThemeFile() {}

    /** 仅包含已验证的声明式字段；未提供的变体保持 null，已提供的空变体保持空映射。 */
    public static final class Theme {
        public final int version = 1;
        public final String name;
        public final String base;
        public final Map<String, String> light;
        public final Map<String, String> dark;

        private Theme(String name, String base, Map<String, String> light, Map<String, String> dark) {
            this.name = name;
            this.base = base;
            this.light = light == null ? null : Collections.unmodifiableMap(new LinkedHashMap<>(light));
            this.dark = dark == null ? null : Collections.unmodifiableMap(new LinkedHashMap<>(dark));
        }
    }

    public static Theme parse(String text) {
        if (text == null) throw new IllegalArgumentException("主题文件必须是字符串。");
        if (text.length() > MAXIMUM_BYTES) throw new IllegalArgumentException("主题文件不能超过 65536 字节。");
        checkUnicode(text);
        return new Parser(text).parse();
    }

    // 不让 UTF-8 编码器把未配对代理项替换为其他字符；原文和解码后的字符串都检查。
    private static void checkUnicode(String text) {
        int bytes = 0;
        for (int index = 0; index < text.length(); index++) {
            char unit = text.charAt(index);
            if (unit <= 0x7f) bytes++;
            else if (unit <= 0x7ff) bytes += 2;
            else if (Character.isHighSurrogate(unit)) {
                if (++index >= text.length() || !Character.isLowSurrogate(text.charAt(index))) {
                    throw new IllegalArgumentException("主题文件包含未配对的 Unicode 代理项。");
                }
                bytes += 4;
            } else if (Character.isLowSurrogate(unit)) {
                throw new IllegalArgumentException("主题文件包含未配对的 Unicode 代理项。");
            } else bytes += 3;
            if (bytes > MAXIMUM_BYTES) throw new IllegalArgumentException("主题文件不能超过 65536 字节。");
        }
    }

    // 与 Web 的 String.trim() 保持一致；Java 的 trim()/strip() 都不覆盖同一组空白。
    private static boolean trimSpace(char unit) {
        return unit >= 0x0009 && unit <= 0x000d || unit == 0x0020 || unit == 0x00a0
                || unit == 0x1680 || unit >= 0x2000 && unit <= 0x200a || unit == 0x2028
                || unit == 0x2029 || unit == 0x202f || unit == 0x205f || unit == 0x3000 || unit == 0xfeff;
    }

    private static String name(String raw) {
        // 在 trim 前检查，拒绝首尾的制表符、换行以及所有 Cc 控制字符。
        for (int index = 0; index < raw.length(); index++) {
            char unit = raw.charAt(index);
            if (unit <= 0x001f || unit >= 0x007f && unit <= 0x009f) {
                throw new IllegalArgumentException("主题名称不能包含控制字符。");
            }
        }
        int start = 0, end = raw.length();
        while (start < end && trimSpace(raw.charAt(start))) start++;
        while (end > start && trimSpace(raw.charAt(end - 1))) end--;
        String result = raw.substring(start, end);
        int length = result.codePointCount(0, result.length());
        if (length < 1 || length > 64) throw new IllegalArgumentException("主题名称必须为 1 至 64 个 Unicode 码点。");
        return result;
    }

    @FunctionalInterface
    private interface Member {
        void read(String key);
    }

    // 语法只有顶层与配色两层对象；未知值立即拒绝，不递归遍历攻击者构造的嵌套数据。
    private static final class Parser {
        private final String text;
        private int position;

        Parser(String text) {
            this.text = text;
        }

        Theme parse() {
            final Set<String> present = new HashSet<>();
            final String[] values = new String[2];
            final Map<String, Map<String, String>> variants = new LinkedHashMap<>();
            object(key -> {
                present.add(key);
                switch (key) {
                    case "version":
                        version();
                        break;
                    case "name":
                        values[0] = name(string());
                        break;
                    case "base":
                        values[1] = string();
                        if (!BASES.contains(values[1])) throw new IllegalArgumentException("未知的主题基础配色。");
                        break;
                    case "light":
                    case "dark":
                        variants.put(key, colors());
                        break;
                    default:
                        throw new IllegalArgumentException("主题文件包含未知字段。");
                }
            });
            space();
            if (position != text.length()) throw invalidJSON();
            if (!present.containsAll(Set.of("version", "name", "base"))) {
                throw new IllegalArgumentException("主题文件缺少 version、name 或 base。");
            }
            return new Theme(values[0], values[1], variants.get("light"), variants.get("dark"));
        }

        private Map<String, String> colors() {
            Map<String, String> colors = new LinkedHashMap<>();
            object(key -> {
                if (!ROLES.contains(key)) throw new IllegalArgumentException("主题配色包含未知角色。");
                String color = string();
                if (!COLOR.matcher(color).matches()) throw new IllegalArgumentException("主题颜色只接受不透明的 #RRGGBB。");
                // 已限制为 ASCII 十六进制，避免默认 Locale 改变规范化行为。
                colors.put(key, color.toUpperCase(java.util.Locale.ROOT));
            });
            return colors;
        }

        private void object(Member member) {
            symbol('{');
            Set<String> keys = new HashSet<>();
            space();
            if (take('}')) return;
            while (true) {
                String key = string();
                if (!keys.add(key)) throw new IllegalArgumentException("主题文件包含重复的 JSON 键。");
                symbol(':');
                member.read(key);
                space();
                if (take('}')) return;
                symbol(',');
            }
        }

        private String string() {
            symbol('"');
            StringBuilder result = new StringBuilder();
            while (position < text.length()) {
                char unit = text.charAt(position++);
                if (unit == '"') {
                    String decoded = result.toString();
                    checkUnicode(decoded);
                    return decoded;
                }
                if (unit < 0x20) throw invalidJSON();
                if (unit != '\\') {
                    result.append(unit);
                    continue;
                }
                if (position >= text.length()) throw invalidJSON();
                char escape = text.charAt(position++);
                switch (escape) {
                    case '"':
                    case '\\':
                    case '/':
                        result.append(escape);
                        break;
                    case 'b': result.append('\b'); break;
                    case 'f': result.append('\f'); break;
                    case 'n': result.append('\n'); break;
                    case 'r': result.append('\r'); break;
                    case 't': result.append('\t'); break;
                    case 'u':
                        int value = 0;
                        if (position + 4 > text.length()) throw invalidJSON();
                        for (int index = 0; index < 4; index++) {
                            char digit = text.charAt(position++);
                            int number = digit >= '0' && digit <= '9' ? digit - '0'
                                    : digit >= 'a' && digit <= 'f' ? digit - 'a' + 10
                                    : digit >= 'A' && digit <= 'F' ? digit - 'A' + 10 : -1;
                            if (number < 0) throw invalidJSON();
                            value = value * 16 + number;
                        }
                        result.append((char) value);
                        break;
                    default:
                        throw invalidJSON();
                }
            }
            throw invalidJSON();
        }

        private void version() {
            space();
            Matcher matcher = NUMBER.matcher(text).region(position, text.length());
            if (!matcher.lookingAt()) throw invalidJSON();
            String token = matcher.group();
            position = matcher.end();
            // 接受数学上恰好等于 1 的合法数字写法，避免 Double 把未知版本舍入成 1。
            int exponentAt = token.indexOf('e');
            if (exponentAt < 0) exponentAt = token.indexOf('E');
            String mantissa = exponentAt < 0 ? token : token.substring(0, exponentAt);
            String exponent = exponentAt < 0 ? "0" : token.substring(exponentAt + 1);
            int point = mantissa.indexOf('.');
            int fraction = point < 0 ? 0 : mantissa.length() - point - 1;
            String digits = mantissa.replace(".", "");
            int end = digits.length(), start = 0;
            while (end > 0 && digits.charAt(end - 1) == '0') end--;
            while (start < end && digits.charAt(start) == '0') start++;
            // 指数只需与文档长度范围内的整数比较，转换指数不会引入小数舍入。
            if (!digits.substring(start, end).equals("1")
                    || Double.parseDouble(exponent) != fraction - (digits.length() - end)) {
                throw new IllegalArgumentException("不支持此主题文件版本。");
            }
        }

        private void space() {
            while (position < text.length()) {
                char unit = text.charAt(position);
                if (unit != ' ' && unit != '\t' && unit != '\n' && unit != '\r') return;
                position++;
            }
        }

        private boolean take(char unit) {
            if (position >= text.length() || text.charAt(position) != unit) return false;
            position++;
            return true;
        }

        private void symbol(char unit) {
            space();
            if (!take(unit)) throw invalidJSON();
        }

        private IllegalArgumentException invalidJSON() {
            return new IllegalArgumentException("主题文件必须是严格的 JSON 对象。");
        }
    }
}
