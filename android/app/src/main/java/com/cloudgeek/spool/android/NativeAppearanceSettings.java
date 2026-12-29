package com.cloudgeek.spool.android;

import java.util.List;

/** 由 ui/appearance-settings.json 生成；选项、文案键和图标不在 Android 手工复制。 */
final class NativeAppearanceSettings {
    static final class Option {
        final String value, label;
        Option(String value, String label) { this.value = value; this.label = label; }
    }
    static final class Field {
        final String id, label;
        final List<Option> options;
        final boolean enabled;
        Field(String id, String label, List<Option> options, boolean enabled) {
            this.id = id; this.label = label; this.options = options; this.enabled = enabled;
        }
    }
    static final class Group {
        final String id, label, icon, resetLabel, help;
        final List<Field> fields;
        Group(String id, String label, String icon, String resetLabel, String help, List<Field> fields) {
            this.id = id; this.label = label; this.icon = icon;
            this.resetLabel = resetLabel; this.help = help; this.fields = fields;
        }
    }
    static final Field TEXT_SIZE = new Field("text_size", "Text size", List.of(new Option("small", "Small text"), new Option("normal", "Normal"), new Option("large", "Large text")), true);
    static final List<Group> GROUPS = List.of(
        new Group("palette", "Theme style", "palette", "Restore classic colors", "Colors do not change your text size, reading preferences, or display mode.", List.of(
            new Field("theme_style", "Theme style", List.of(new Option("spool", "Classic"), new Option("paper", "Warm paper"), new Option("mist", "Mist blue"), new Option("forest", "Forest"), new Option("graphite", "Graphite")), true))),
        new Group("reading", "Text and reading", "book-open", "Restore this group", "Reading font and spacing affect prose, not controls, inputs, code, or wide tables.", List.of(
            new Field("reading_font", "Reading font", List.of(new Option("system", "System font"), new Option("serif", "Serif")), true),
            new Field("reading_spacing", "Reading line spacing", List.of(new Option("compact", "Compact"), new Option("normal", "Normal"), new Option("relaxed", "Relaxed")), true),
            new Field("reading_width", "Reading width", List.of(new Option("narrow", "Narrow"), new Option("normal", "Normal"), new Option("wide", "Wide")), false))),
        new Group("code", "Code appearance", "code", "Restore this group", "Code size and colors are independent of reading settings. Inline code keeps the surrounding line height.", List.of(
            new Field("code_size", "Code text size", List.of(new Option("smaller", "One step smaller"), new Option("inherit", "Follow text size"), new Option("larger", "One step larger")), true),
            new Field("code_theme", "Code colors", List.of(new Option("auto", "Follow display mode"), new Option("theme", "Follow theme colors"), new Option("light", "Light"), new Option("dark", "Dark")), true))),
        new Group("layout", "Interface details", "panels-top-left", "Restore this group", "Density changes spacing without reducing text size or minimum touch targets.", List.of(
            new Field("density", "Interface density", List.of(new Option("compact", "Compact"), new Option("normal", "Normal"), new Option("comfortable", "Comfortable")), true),
            new Field("bubble_style", "Message bubble style", List.of(new Option("auto", "Follow theme"), new Option("neutral", "Neutral"), new Option("tinted", "Theme tint")), true),
            new Field("corner_style", "Corner style", List.of(new Option("subtle", "Subtle corners"), new Option("normal", "Normal"), new Option("rounded", "Rounded")), true))),
        new Group("accessibility", "Accessibility display", "accessibility", "Restore this group", "System accessibility requirements always take priority. Follow system uses platform defaults when no system signal is available.", List.of(
            new Field("contrast", "Increased contrast", List.of(new Option("system", "Follow system"), new Option("more", "More contrast")), true),
            new Field("motion", "Motion effects", List.of(new Option("system", "Follow system"), new Option("reduce", "Reduce motion")), true),
            new Field("transparency", "Transparency effects", List.of(new Option("system", "Follow system"), new Option("reduce", "Reduce transparency")), true)))
    );
    static boolean fieldEnabled(String groupId, String fieldId) {
        for (Group group : GROUPS) if (group.id.equals(groupId))
            for (Field field : group.fields) if (field.id.equals(fieldId)) return field.enabled;
        return false;
    }
}
