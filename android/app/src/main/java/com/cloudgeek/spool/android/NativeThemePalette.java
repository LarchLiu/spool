package com.cloudgeek.spool.android;

import java.util.ArrayList;
import java.util.Collections;
import java.util.LinkedHashMap;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Map;
import java.util.Set;
import java.util.regex.Matcher;
import java.util.regex.Pattern;
import org.json.JSONObject;

/** P4 主题解析器：仅解释受限颜色表达式，绝不执行 CSS 或修改偏好。 */
final class NativeThemePalette {
    private static final List<String> BASES = List.of("spool", "paper", "mist", "forest", "graphite");
    private static final String[] TEXT_BACKGROUNDS = {"--surface", "--sidebar", "--elevated", "--input", "--soft", "--selected", "--hover", "--control-hover", "--control-active", "--header"};
    private static final String[] PRIMARY_BACKGROUNDS = {"--surface", "--sidebar", "--elevated", "--selected", "--hover"};
    private static final String[] CONTROL_BACKGROUNDS = {"--surface", "--input", "--elevated"};
    private static final Pattern VARIABLE = Pattern.compile("var\\((--[a-zA-Z0-9-]+)\\)");
    private static final Pattern MIX = Pattern.compile("color-mix\\(in srgb,\\s*var\\((--[a-zA-Z0-9-]+)\\)\\s+([0-9]+(?:\\.[0-9]+)?)%,\\s*var\\((--[a-zA-Z0-9-]+)\\)\\)");

    static final class Conflict {
        final String id, foreground, background, suggestion;
        final double ratio, target;
        Conflict(String foreground, String background, double ratio, double target, String suggestion) {
            String ink = foreground.substring(2), surface = background.substring(2);
            this.id = ink.equals("color-primary") ? "link." + surface : ink.equals("color-on-primary") ? "action." + surface
                    : ink.equals("error-text") ? "error.message" : ink.equals("notice-text") ? "notice.message"
                    : ink.equals("focus-ring") ? "focus." + surface : ink.startsWith("notification-") ? "notification." + ink.substring(13)
                    : ink.equals("control-border-strong") ? "border." + surface : ink + "." + surface;
            this.foreground = ink.equals("control-border-strong") ? "--border-strong" : foreground; this.background = background;
            this.ratio = ratio; this.target = target; this.suggestion = suggestion;
        }
    }
    static final class Result {
        final Map<String, String> colors;
        final List<Conflict> conflicts;
        final boolean fallback, dark;
        final String effectiveBase;
        final WebPalette palette;
        Result(Map<String, String> colors, List<Conflict> conflicts, boolean fallback, String base, boolean dark) {
            this.colors = Collections.unmodifiableMap(new LinkedHashMap<>(colors));
            this.conflicts = Collections.unmodifiableList(new ArrayList<>(conflicts));
            this.fallback = fallback; effectiveBase = base; this.dark = dark;
            palette = new WebPalette(dark, this.colors);
        }
        int color(String cssName) {
            double[] color = NativePaletteColor.parseColor(colors.get(cssName));
            return (int) Math.round(color[3] * 255) << 24 | (int) Math.round(color[0] * 255) << 16
                    | (int) Math.round(color[1] * 255) << 8 | (int) Math.round(color[2] * 255);
        }
    }

    static Result resolve(NativeAppearancePreferences.Snapshot preferences, boolean dark, boolean moreContrast, boolean reduceTransparency) {
        JSONObject palette = preferences.group("palette"), custom = palette.optJSONObject("custom_colors");
        return resolve(palette.optString("theme_style", "spool"), dark, custom == null ? "spool" : custom.optString("base", "spool"),
                custom == null ? Map.of() : roles(custom.optJSONObject("light")), custom == null ? Map.of() : roles(custom.optJSONObject("dark")),
                moreContrast, reduceTransparency);
    }
    /** 保存前同时校验两变体；读取旧稿与草稿预览仍允许逐变体回退。 */
    static boolean validate(JSONObject custom, boolean moreContrast) {
        Map<String, String> light = roles(custom.optJSONObject("light")), dark = roles(custom.optJSONObject("dark"));
        String base = custom.optString("base", "spool");
        for (boolean night : new boolean[] {false, true}) {
            if (resolve("custom", night, base, light, dark, false, false).fallback) return false;
            if (moreContrast && resolve("custom", night, base, light, dark, true, false).fallback) return false;
        }
        return true;
    }
    private static Map<String, String> roles(JSONObject object) {
        Map<String, String> colors = new LinkedHashMap<>();
        if (object != null) object.keys().forEachRemaining(key -> colors.put(key, object.optString(key)));
        return colors;
    }

    /** 纯数据入口便于共享跨客户端夹具；只读取当前明暗变体。 */
    static Result resolve(String style, boolean dark, String customBase, Map<String, String> light, Map<String, String> night,
            boolean moreContrast, boolean reduceTransparency) {
        if (!BASES.contains(style) && !"custom".equals(style)) throw new IllegalArgumentException("未知主题 " + style);
        String base = "custom".equals(style) ? customBase : style;
        if (!BASES.contains(base)) throw new IllegalArgumentException("未知基础主题 " + base);
        Map<String, String> raw = new LinkedHashMap<>(NativeThemeData.classic(dark)); raw.putAll(NativeThemeData.overrides(base, dark));
        Map<String, String> builtin = expressions(raw);
        calibrate(builtin, Set.of(), moreContrast, reduceTransparency);
        List<Conflict> builtinConflicts = audit(builtin, moreContrast);
        if (!builtinConflicts.isEmpty()) throw new IllegalStateException("内置主题存在对比度冲突 " + base + ": " + builtinConflicts.get(0).id);
        if (!"custom".equals(style)) return new Result(builtin, List.of(), false, base, dark);
        Map<String, String> custom = dark ? night : light;
        Map<String, String> colors = expressions(raw);
        applyCustom(colors, custom, dark);
        calibrate(colors, custom.keySet(), moreContrast, reduceTransparency);
        List<Conflict> conflicts = audit(colors, moreContrast);
        return new Result(conflicts.isEmpty() ? colors : builtin, conflicts, !conflicts.isEmpty(), base, dark);
    }

    /** 只接受 hex、单变量引用及项目已使用的双变量 sRGB mix。 */
    static Map<String, String> expressions(Map<String, String> raw) {
        Map<String, String> resolved = new LinkedHashMap<>();
        for (String name : raw.keySet()) expression(name, raw, resolved, new LinkedHashSet<>());
        return resolved;
    }
    private static String expression(String name, Map<String, String> raw, Map<String, String> resolved, Set<String> pending) {
        if (resolved.containsKey(name)) return resolved.get(name);
        if (!raw.containsKey(name) || !pending.add(name)) throw new IllegalArgumentException("未知或循环颜色引用 " + name);
        String value = raw.get(name), result;
        Matcher variable = VARIABLE.matcher(value), mix = MIX.matcher(value);
        if (value.startsWith("#")) result = NativePaletteColor.formatColor(NativePaletteColor.parseColor(value));
        else if (variable.matches()) result = expression(variable.group(1), raw, resolved, pending);
        else if (mix.matches()) {
            double first = Double.parseDouble(mix.group(2));
            if (first < 0 || first > 100) throw new IllegalArgumentException("颜色混合比例越界");
            result = NativePaletteColor.mixColor(expression(mix.group(1), raw, resolved, pending), expression(mix.group(3), raw, resolved, pending), 1 - first / 100);
        } else throw new IllegalArgumentException("不支持的颜色表达式 " + value);
        pending.remove(name); resolved.put(name, result); return result;
    }
    private static String ink(String background) {
        return NativePaletteColor.contrastRatio("#000000", background) >= NativePaletteColor.contrastRatio("#FFFFFF", background) ? "#000000" : "#FFFFFF";
    }
    private static void applyCustom(Map<String, String> colors, Map<String, String> custom, boolean dark) {
        for (Map.Entry<String, String> entry : custom.entrySet()) {
            if (!List.of("accent", "background", "sidebar", "elevated", "input", "text", "muted", "border").contains(entry.getKey())
                    || !entry.getValue().matches("#[0-9a-fA-F]{6}")) throw new IllegalArgumentException("无效自定义角色 " + entry.getKey());
        }
        if (custom.containsKey("background")) {
            String background = custom.get("background").toUpperCase(java.util.Locale.ROOT), ink = ink(background);
            colors.put("--surface", background);
            String[] roles = {"--sidebar", "--elevated", "--input", "--soft", "--hover", "--control-hover", "--control-active", "--selected", "--atmosphere"};
            double[] weights = {NativePaletteRules.backgroundSidebarMix, NativePaletteRules.backgroundElevatedMix, NativePaletteRules.backgroundInputMix,
                    NativePaletteRules.backgroundSoftMix, NativePaletteRules.backgroundHoverMix, NativePaletteRules.backgroundControlHoverMix,
                    NativePaletteRules.backgroundControlActiveMix, NativePaletteRules.backgroundSelectedMix, NativePaletteRules.backgroundAtmosphereMix};
            for (int index = 0; index < roles.length; index++) colors.put(roles[index], NativePaletteColor.mixColor(background, ink, weights[index]));
            colors.put("--line", colors.get("--control-active")); colors.put("--border-strong", colors.get("--control-active"));
            colors.put("--track", colors.get("--control-hover")); colors.put("--thumb", colors.get("--elevated"));
            double[] header = NativePaletteColor.parseColor(background); header[3] = dark ? NativePaletteRules.headerAlphaDark : NativePaletteRules.headerAlphaLight;
            colors.put("--header", NativePaletteColor.formatColor(header));
        }
        if (custom.containsKey("accent")) {
            String accent = custom.get("accent").toUpperCase(java.util.Locale.ROOT);
            colors.put("--color-primary", accent);
            colors.put("--color-primary-hover", NativePaletteColor.mixColor(accent, ink(colors.get("--surface")), NativePaletteRules.accentHoverMix));
            colors.put("--selected", NativePaletteColor.mixColor(colors.get("--surface"), accent, NativePaletteRules.accentSelectedMix));
        }
        for (String role : List.of("sidebar", "elevated", "input", "text", "muted", "border"))
            if (custom.containsKey(role)) colors.put(role.equals("border") ? "--border-strong" : "--" + role, custom.get(role).toUpperCase(java.util.Locale.ROOT));
    }
    private static List<String> backgrounds(Map<String, String> colors, String... names) {
        List<String> result = new ArrayList<>();
        for (String name : names) result.add(name.equals("--header") ? NativePaletteColor.compositeColor(colors.get(name), colors.get("--surface")) : colors.get(name));
        return result;
    }
    private static void calibrate(Map<String, String> colors, Set<String> explicit, boolean more, boolean reduceTransparency) {
        String frameBorder = colors.get("--border-strong");
        if (reduceTransparency) colors.put("--header", NativePaletteColor.compositeColor(colors.get("--header"), colors.get("--surface")));
        double target = more ? NativePaletteRules.enhancedTextContrast : NativePaletteRules.minimumTextContrast;
        for (String role : List.of("text", "muted", "subtle")) if (!explicit.contains(role))
            adjust(colors, "--" + role, backgrounds(colors, TEXT_BACKGROUNDS), target);
        adjust(colors, "--color-primary", backgrounds(colors, PRIMARY_BACKGROUNDS), target);
        adjust(colors, "--color-primary-hover", backgrounds(colors, PRIMARY_BACKGROUNDS), target);
        adjust(colors, "--color-on-primary", backgrounds(colors, "--color-primary", "--color-primary-hover"), target);
        adjust(colors, "--error-text", backgrounds(colors, "--error-bg"), target);
        adjust(colors, "--notice-text", backgrounds(colors, "--notice-bg"), target);
        colors.put("--focus-ring", readableAcross(colors.get("--color-primary"), backgrounds(colors, CONTROL_BACKGROUNDS), NativePaletteRules.minimumControlContrast));
        colors.put("--color-primary-focus", colors.get("--focus-ring"));
        if (!explicit.contains("border")) adjust(colors, "--border-strong", backgrounds(colors, CONTROL_BACKGROUNDS), NativePaletteRules.minimumControlContrast);
        for (String role : List.of("--notification-completed", "--notification-failed", "--notification-approval"))
            adjust(colors, role, backgrounds(colors, "--surface"), NativePaletteRules.minimumControlContrast);
        // 普通外框保留主题原色；必要控件边界与校验仍使用校准后的私有运行时色。
        colors.put("--control-border-strong", colors.get("--border-strong"));
        if (!more && !explicit.contains("border")) colors.put("--border-strong", frameBorder);
    }
    private static void adjust(Map<String, String> colors, String role, List<String> backgrounds, double target) {
        colors.put(role, readableAcross(colors.get(role), backgrounds, target));
    }
    private static boolean readable(String foreground, List<String> backgrounds, double target) {
        for (String background : backgrounds) if (NativePaletteColor.contrastRatio(foreground, background) < target) return false;
        return true;
    }
    static String readableAcross(String color, List<String> backgrounds, double target) {
        color = NativePaletteColor.formatColor(NativePaletteColor.parseColor(color));
        if (readable(color, backgrounds, target)) return color;
        double[] lch = NativePaletteColor.srgbToOklch(color);
        String best = color; double distance = Double.POSITIVE_INFINITY;
        for (double endpoint : new double[] {0, 1}) {
            String candidate = NativePaletteColor.oklchToSrgb(endpoint, lch[1], lch[2]);
            if (!readable(candidate, backgrounds, target)) continue;
            double out = lch[0], in = endpoint;
            for (int iteration = 0; iteration < NativePaletteRules.gamutSearchIterations; iteration++) {
                double middle = (out + in) / 2;
                String value = NativePaletteColor.oklchToSrgb(middle, lch[1], lch[2]);
                if (readable(value, backgrounds, target)) { in = middle; candidate = value; } else out = middle;
            }
            if (Math.abs(in - lch[0]) < distance) { distance = Math.abs(in - lch[0]); best = candidate; }
        }
        return best;
    }
    static List<Conflict> audit(Map<String, String> colors, boolean more) {
        List<Conflict> conflicts = new ArrayList<>();
        double text = more ? NativePaletteRules.enhancedTextContrast : NativePaletteRules.minimumTextContrast;
        for (String role : List.of("--text", "--muted")) audit(conflicts, colors, role, text, TEXT_BACKGROUNDS);
        audit(conflicts, colors, "--color-primary", text, PRIMARY_BACKGROUNDS);
        audit(conflicts, colors, "--color-on-primary", text, "--color-primary", "--color-primary-hover");
        audit(conflicts, colors, "--error-text", text, "--error-bg"); audit(conflicts, colors, "--notice-text", text, "--notice-bg");
        audit(conflicts, colors, "--focus-ring", NativePaletteRules.minimumControlContrast, CONTROL_BACKGROUNDS);
        for (String role : List.of("--notification-completed", "--notification-failed", "--notification-approval"))
            audit(conflicts, colors, role, NativePaletteRules.minimumControlContrast, "--surface");
        audit(conflicts, colors, "--subtle", text, TEXT_BACKGROUNDS);
        audit(conflicts, colors, "--control-border-strong", NativePaletteRules.minimumControlContrast, CONTROL_BACKGROUNDS);
        return Collections.unmodifiableList(conflicts);
    }
    private static void audit(List<Conflict> conflicts, Map<String, String> colors, String foreground, double target, String... backgrounds) {
        for (String background : backgrounds) {
            String resolved = backgrounds(colors, background).get(0), color = colors.get(foreground);
            double ratio = NativePaletteColor.contrastRatio(color, resolved);
            if (ratio < target) {
                String suggestion = readableAcross(color, List.of(resolved), target);
                conflicts.add(new Conflict(foreground, background, ratio, target,
                        NativePaletteColor.contrastRatio(suggestion, resolved) >= target ? suggestion : null));
            }
        }
    }
    private NativeThemePalette() {}
}
