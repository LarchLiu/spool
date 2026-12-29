package com.cloudgeek.spool.android;

import android.content.Context;
import android.content.res.Configuration;
import android.graphics.drawable.GradientDrawable;
import android.view.View;
import android.widget.EditText;
import android.widget.TextView;
import java.lang.ref.ReferenceQueue;
import java.lang.ref.WeakReference;
import java.util.ArrayList;
import java.util.HashMap;
import java.util.IdentityHashMap;
import java.util.Locale;
import java.util.Map;
import java.util.WeakHashMap;

/** 只更新明确由应用生成的文案与既有颜色槽，不反向翻译用户文字或重建业务树。 */
final class NativeLocalPresentation {
    private static final Object lock = new Object();
    private static final ReferenceQueue<String> queue = new ReferenceQueue<>();
    private static final Map<Key, Message> pending = new HashMap<>();
    private static final Map<Context, String> locales = new WeakHashMap<>();
    private static final Map<TextView, Label> labels = new WeakHashMap<>();
    private static final Map<TextView, Label> hints = new WeakHashMap<>();
    private static final Map<View, Label> descriptions = new WeakHashMap<>();
    private static final Map<View, Label> tooltips = new WeakHashMap<>();
    private static final Map<TextView, Ink> inks = new WeakHashMap<>();
    private static final Map<android.widget.ImageView, ImageInk> imageInks = new WeakHashMap<>();
    private static final Map<GradientDrawable, Fill> fills = new WeakHashMap<>();
    private static final Map<NativeUi, Map<View, Boolean>> views = new WeakHashMap<>();
    private static final Map<NativeUi, Map<View, WeakReference<LocaleBinding>>> localeBindings = new WeakHashMap<>();
    private static final String[] slots = {"text", "muted", "subtle", "line", "green", "primary", "primaryHover", "onPrimary",
            "surface", "sidebar", "elevated", "soft", "hover", "controlHover", "controlActive", "selected", "input", "header",
            "atmosphere", "borderStrong", "error", "errorBg", "errorBorder", "noticeBg", "noticeText", "notificationCompleted",
            "notificationFailed", "notificationApproval", "shadow", "track", "thumb"};

    private static final class Key extends WeakReference<String> {
        final int hash;
        Key(String value, boolean queued) { super(value, queued ? queue : null); hash = System.identityHashCode(value); }
        @Override public int hashCode() { return hash; }
        @Override public boolean equals(Object other) {
            return this == other || other instanceof Key && get() != null && get() == ((Key) other).get();
        }
    }
    private static final class Message {
        final WeakReference<NativeUi> owner;
        final WeakReference<Context> context;
        final String key, chinese;
        final Object[] arguments;
        final int resource;
        final Message[] parts;
        final String[] literals;
        Message(NativeUi ui, Context context, String key, String chinese, int resource, Object[] arguments) {
            owner = new WeakReference<>(ui); this.context = new WeakReference<>(context);
            this.key = key; this.chinese = chinese; this.resource = resource; this.arguments = arguments.clone();
            parts = null; literals = null;
        }
        Message(NativeUi ui, Context context, String[] values) {
            owner = new WeakReference<>(ui); this.context = new WeakReference<>(context);
            key = null; chinese = null; resource = 0; arguments = new Object[0];
            literals = values.clone(); parts = new Message[values.length];
            for (int i = 0; i < values.length; i++) parts[i] = message(values[i]);
        }
        String render(String locale) {
            if (parts != null) {
                StringBuilder value = new StringBuilder();
                for (int i = 0; i < parts.length; i++) {
                    String part = parts[i] == null ? null : parts[i].render(locale);
                    value.append(part == null ? literals[i] : part);
                }
                return value.toString();
            }
            if (resource != 0) {
                Context source = context.get();
                if (source == null) return null;
                Configuration config = new Configuration(source.getResources().getConfiguration());
                // 只读取随包语言资源；Gradle 已关闭语言拆分。此延后报告的检查只识别行级例外。
                //noinspection AppBundleLocaleChanges
                config.setLocale(Locale.forLanguageTag(locale));
                return source.createConfigurationContext(config).getString(resource, arguments);
            }
            String value = NativeText.translate(key, locale, arguments);
            return locale.startsWith("zh") && chinese != null ? chinese : value;
        }
        boolean ownedBy(NativeUi ui) {
            NativeUi source = owner.get();
            return source == ui || source == null && context.get() == ui.context;
        }
    }
    /** 回调由 View 的生命周期持有；全局登记不能反向保活业务视图。 */
    private static final class LocaleBinding implements View.OnAttachStateChangeListener {
        final NativeUi ui;
        final Runnable render;
        String locale;
        LocaleBinding(NativeUi ui, Runnable render) { this.ui = ui; this.render = render; locale = ui.locale; }
        void register(View view) {
            synchronized (lock) {
                localeBindings.computeIfAbsent(ui, ignored -> new WeakHashMap<>()).put(view, new WeakReference<>(this));
            }
        }
        void refresh() {
            if (locale.equals(ui.locale)) return;
            locale = ui.locale;
            render.run();
        }
        public void onViewAttachedToWindow(View view) { register(view); refresh(); }
        public void onViewDetachedFromWindow(View view) {
            synchronized (lock) {
                Map<View, WeakReference<LocaleBinding>> bindings = localeBindings.get(ui);
                if (bindings != null) bindings.remove(view);
            }
        }
    }
    static void onLocaleChange(NativeUi ui, View view, Runnable render) {
        LocaleBinding binding = new LocaleBinding(ui, render);
        view.addOnAttachStateChangeListener(binding);
        binding.register(view);
    }

    private static final class Label {
        final Message message;
        String value;
        Label(Message message, String value) { this.message = message; this.value = value; }
    }
    private static final class Ink {
        final WeakReference<NativeUi> ui;
        final String slot;
        int value;
        Ink(NativeUi ui, String slot, int value) { this.ui = new WeakReference<>(ui); this.slot = slot; this.value = value; }
    }
    private static final class ImageInk {
        final WeakReference<NativeUi> ui;
        final WeakReference<android.graphics.drawable.Drawable> drawable;
        final String slot;
        int value;
        ImageInk(NativeUi ui, android.widget.ImageView view, String slot) {
            this.ui = new WeakReference<>(ui); drawable = new WeakReference<>(view.getDrawable());
            this.slot = slot; value = imageTint(ui, view, slot).getDefaultColor();
        }
    }
    private static final class Fill {
        final WeakReference<NativeUi> ui;
        final String fill, border;
        int value;
        Fill(NativeUi ui, String fill, String border, int value) {
            this.ui = new WeakReference<>(ui); this.fill = fill; this.border = border; this.value = value;
        }
    }
    private static void clean() {
        Key expired; while ((expired = (Key) queue.poll()) != null) pending.remove(expired);
    }
    private static String remember(Message message, String locale) {
        String value = new String(message.render(locale));
        synchronized (lock) { clean(); pending.put(new Key(value, true), message); }
        return value;
    }
    static String text(NativeUi ui, String key, Object... arguments) {
        return remember(new Message(ui, ui.context, key, null, 0, arguments), ui.locale);
    }
    static String text(NativeUi ui, String key, String chinese) {
        return remember(new Message(ui, ui.context, key, chinese, 0, new Object[0]), ui.locale);
    }
    static String text(Context context, String locale, String key, String chinese) {
        return remember(new Message(null, context, key, chinese, 0, new Object[0]), locale);
    }
    static String resource(Context context, String locale, int id, Object... arguments) {
        return remember(new Message(null, context, null, null, id, arguments), locale);
    }
    /** 组合只继承显式产品片段的来源，原文片段即使内容相同也不翻译。 */
    static String compose(NativeUi ui, String... parts) {
        synchronized (lock) { return remember(new Message(ui, ui.context, parts), ui.locale); }
    }
    static String compose(Context context, String locale, String... parts) {
        synchronized (lock) { return remember(new Message(null, context, parts), locale); }
    }
    private static Message message(CharSequence value) {
        clean(); return value instanceof String ? pending.get(new Key((String) value, false)) : null;
    }
    static void locale(Context context, String locale, boolean replace) {
        synchronized (lock) { if (replace) locales.put(context, locale); else locales.putIfAbsent(context, locale); }
    }
    static CharSequence normalize(CharSequence value) {
        synchronized (lock) {
            Message message = message(value);
            if (message == null) return value;
            NativeUi ui = message.owner.get();
            String locale = ui == null ? locales.get(message.context.get()) : ui.locale;
            if (locale == null) return value;
            String next = message.render(locale);
            return next == null || next.contentEquals(value) ? value : remember(message, locale);
        }
    }
    static void text(TextView view, CharSequence value) {
        if (view instanceof EditText) return;
        synchronized (lock) {
            Message message = message(value);
            if (message != null) labels.put(view, new Label(message, value.toString()));
            else if (value != view.getText()) labels.remove(view);
        }
    }
    static void hint(TextView view, CharSequence value) {
        synchronized (lock) {
            Message message = message(value);
            if (message != null) hints.put(view, new Label(message, value.toString())); else hints.remove(view);
        }
    }
    static void captureHintBeforeFormatting(TextView view) {
        synchronized (lock) {
            Message message = message(view.getHint());
            if (message != null) hints.put(view, new Label(message, view.getHint().toString()));
        }
    }
    static <T extends View> T observe(NativeUi ui, T view) {
        synchronized (lock) { views.computeIfAbsent(ui, ignored -> new WeakHashMap<>()).put(view, Boolean.TRUE); }
        return view;
    }
    private static int color(WebPalette palette, String name) {
        // 显式访问字段，避免正式包 R8 混淆后按原字段名反射失败。
        switch (name) {
            case "text": return palette.text;
            case "muted": return palette.muted;
            case "subtle": return palette.subtle;
            case "line": return palette.line;
            case "green": return palette.green;
            case "primary": return palette.primary;
            case "primaryHover": return palette.primaryHover;
            case "onPrimary": return palette.onPrimary;
            case "surface": return palette.surface;
            case "sidebar": return palette.sidebar;
            case "elevated": return palette.elevated;
            case "soft": return palette.soft;
            case "hover": return palette.hover;
            case "controlHover": return palette.controlHover;
            case "controlActive": return palette.controlActive;
            case "selected": return palette.selected;
            case "input": return palette.input;
            case "header": return palette.header;
            case "atmosphere": return palette.atmosphere;
            case "borderStrong": return palette.borderStrong;
            case "error": return palette.error;
            case "errorBg": return palette.errorBg;
            case "errorBorder": return palette.errorBorder;
            case "noticeBg": return palette.noticeBg;
            case "noticeText": return palette.noticeText;
            case "notificationCompleted": return palette.notificationCompleted;
            case "notificationFailed": return palette.notificationFailed;
            case "notificationApproval": return palette.notificationApproval;
            case "shadow": return palette.shadow;
            case "track": return palette.track;
            case "thumb": return palette.thumb;
            default: throw new IllegalArgumentException(name);
        }
    }
    private static String slot(NativeUi ui, int value) {
        WebPalette palette = ui.currentPalette();
        String found = null;
        WebPalette other = new WebPalette(!ui.dark);
        for (String name : slots) if (color(palette, name) == value) {
            // 相同当前色、不同目标色不能反猜语义；显式 Domain/Chat painter 拥有该槽。
            if (found != null && color(other, found) != color(other, name)) return null;
            found = name;
        }
        return found;
    }
    static void ink(NativeUi ui, TextView view, int value) {
        synchronized (lock) {
            String name = slot(ui, value);
            if (name == null) inks.remove(view); else inks.put(view, new Ink(ui, name, value));
        }
    }
    private static android.content.res.ColorStateList imageTint(NativeUi ui, android.widget.ImageView view, String slot) {
        int value = color(ui.currentPalette(), slot);
        return view instanceof NativeUi.IconButton ? ((NativeUi.IconButton) view).tintColors(value)
                : android.content.res.ColorStateList.valueOf(value);
    }
    static void imageInk(NativeUi ui, android.widget.ImageView view, String slot) {
        synchronized (lock) { imageInks.put(view, new ImageInk(ui, view, slot)); }
    }
    static void fill(NativeUi ui, GradientDrawable view, int value, int border) {
        synchronized (lock) {
            String name = value == 0 ? null : slot(ui, value), edge = border == 0 ? null : slot(ui, border);
            if (name != null || edge != null) fills.put(view, new Fill(ui, name, edge, value));
        }
    }
    static void fill(NativeUi ui, GradientDrawable view, String slot) {
        synchronized (lock) { fills.put(view, new Fill(ui, slot, null, view.getColor().getDefaultColor())); }
    }
    static void controlBorder(NativeUi ui, GradientDrawable view) {
        synchronized (lock) { fills.put(view, new Fill(ui, "controlBorder", null, ui.controlBorder())); }
    }
    static void controlStroke(NativeUi ui, GradientDrawable view, String slot) {
        synchronized (lock) {
            Fill fill = fills.get(view);
            fills.put(view, new Fill(ui, fill == null ? null : fill.fill, slot, view.getColor().getDefaultColor()));
        }
    }
    private static void descriptions(View view, Map<View, Boolean> visited) {
        if (visited.put(view, Boolean.TRUE) != null) return;
        Message message = message(view.getContentDescription());
        if (message != null) descriptions.put(view, new Label(message, view.getContentDescription().toString()));
        else descriptions.remove(view);
        Message tooltip = message(view.getTooltipText());
        if (tooltip != null) tooltips.put(view, new Label(tooltip, view.getTooltipText().toString()));
        else tooltips.remove(view);
        if (view instanceof TextView) {
            TextView text = (TextView) view; Message hint = message(text.getHint());
            if (hint != null) hints.put(text, new Label(hint, text.getHint().toString()));
            // Autosize 的显式格式化 hint 保留已登记来源；原文 String 覆盖则按 identity 解绑。
            else if (text.getHint() == null || text.getHint() instanceof String) hints.remove(text);
            Message label = text instanceof EditText ? null : message(text.getText());
            if (label != null) labels.put(text, new Label(label, text.getText().toString()));
        }
        // 仅检查工厂显式登记的控件，不能递归扫描整份历史或第三方业务树。
    }
    static void refresh(NativeUi ui) {
        synchronized (lock) {
            clean();
            Map<View, Boolean> visited = new IdentityHashMap<>();
            Map<View, Boolean> owned = views.get(ui);
            if (owned != null) for (View view : new ArrayList<>(owned.keySet())) if (view != null) descriptions(view, visited);
            for (var entry : new ArrayList<>(labels.entrySet())) {
                TextView view = entry.getKey(); Label label = entry.getValue();
                if (view == null || !label.message.ownedBy(ui)) continue;
                if (!label.value.contentEquals(view.getText())) { labels.remove(view); continue; }
                String next = label.message.render(ui.locale);
                if (next != null && !next.equals(label.value)) { view.setText(remember(label.message, ui.locale)); label.value = next; }
            }
            for (var entry : new ArrayList<>(hints.entrySet())) {
                TextView view = entry.getKey(); Label label = entry.getValue();
                if (view == null || !label.message.ownedBy(ui)) continue;
                if (view.getHint() == null || !label.value.contentEquals(view.getHint())) { hints.remove(view); continue; }
                String next = label.message.render(ui.locale);
                if (next != null && !next.equals(label.value)) {
                    CharSequence hint = remember(label.message, ui.locale);
                    if (view instanceof NativeAutosizeInput) ((NativeAutosizeInput) view).bindHint(hint);
                    else view.setHint(hint);
                    label.value = next;
                }
            }
            for (var entry : new ArrayList<>(descriptions.entrySet())) {
                View view = entry.getKey(); Label label = entry.getValue();
                if (view == null || !label.message.ownedBy(ui)) continue;
                if (view.getContentDescription() == null || !label.value.contentEquals(view.getContentDescription())) { descriptions.remove(view); continue; }
                String next = label.message.render(ui.locale);
                if (next != null && !next.equals(label.value)) { view.setContentDescription(remember(label.message, ui.locale)); label.value = next; }
            }
            for (var entry : new ArrayList<>(tooltips.entrySet())) {
                View view = entry.getKey(); Label label = entry.getValue();
                if (view == null || !label.message.ownedBy(ui)) continue;
                if (view.getTooltipText() == null || !label.value.contentEquals(view.getTooltipText())) { tooltips.remove(view); continue; }
                String next = label.message.render(ui.locale);
                if (next != null && !next.equals(label.value)) { view.setTooltipText(remember(label.message, ui.locale)); label.value = next; }
            }
            Map<View, WeakReference<LocaleBinding>> bindings = localeBindings.get(ui);
            if (bindings != null) for (var reference : new ArrayList<>(bindings.values())) {
                LocaleBinding binding = reference.get();
                if (binding != null) binding.refresh();
            }
            WebPalette palette = ui.currentPalette();
            for (var entry : new ArrayList<>(inks.entrySet())) {
                TextView view = entry.getKey(); Ink ink = entry.getValue();
                if (view == null || ink.ui.get() != ui || view.getCurrentTextColor() != ink.value) continue;
                ink.value = color(palette, ink.slot); view.setTextColor(ink.value);
                view.setCompoundDrawableTintList(android.content.res.ColorStateList.valueOf(ink.value));
            }
            for (var entry : new ArrayList<>(imageInks.entrySet())) {
                android.widget.ImageView view = entry.getKey(); ImageInk ink = entry.getValue();
                if (view == null || ink.ui.get() != ui || view.getDrawable() != ink.drawable.get()) continue;
                android.content.res.ColorStateList tint = view.getImageTintList();
                if (tint != null && tint.getDefaultColor() != ink.value) continue;
                android.content.res.ColorStateList next = imageTint(ui, view, ink.slot);
                ink.value = next.getDefaultColor(); view.setImageTintList(next);
            }
            for (var entry : new ArrayList<>(fills.entrySet())) {
                GradientDrawable view = entry.getKey(); Fill fill = entry.getValue();
                if (view == null || fill.ui.get() != ui || view.getColor() == null || view.getColor().getDefaultColor() != fill.value) continue;
                if (fill.fill != null) { fill.value = fill.fill.equals("controlBorder") ? ui.controlBorder() : color(palette, fill.fill); view.setColor(fill.value); }
                if (fill.border != null) view.setStroke(ui.dp(1), fill.border.equals("controlBorder") ? ui.controlBorder() : color(palette, fill.border));
            }
            for (View view : visited.keySet()) {
                if (view.getBackground() != null) view.getBackground().invalidateSelf();
                view.invalidate();
            }
        }
    }
    private NativeLocalPresentation() {}
}
