package com.cloudgeek.spool.android;

import java.text.Collator;
import java.util.ArrayList;
import java.util.List;
import java.util.Locale;
import org.json.JSONArray;
import org.json.JSONObject;

/** The same catalog, parsing and suggestion order as Web slash-commands.ts. */
final class NativeSlashCommand {
    final String name, displayName, description, argumentHint, argumentPolicy, executionMode, kind, scope, pluginId;
    final boolean local, enabled, next;
    private final boolean nativeControl, executionModeDeclared;
    private final String localIcon;
    private String localSource = "";
    final List<String> aliases = new ArrayList<>();

    NativeSlashCommand(JSONObject value) { this(value, false); }

    private NativeSlashCommand(JSONObject value, boolean nativeControls) {
        nativeControl = nativeControls && "control".equals(value.optString("kind")) && "native".equals(value.optString("scope")) && value.optBoolean("builtin");
        local = false; enabled = true; next = !nativeControl && value.optString("name").equals("wiki"); localIcon = "";
        name = value.optString("name"); displayName = value.optString("displayName");
        description = value.optString("description"); argumentHint = value.optString("argumentHint");
        argumentPolicy = value.optString("argumentPolicy"); executionMode = value.optString("executionMode"); executionModeDeclared = value.has("executionMode");
        kind = value.optString("kind"); scope = value.optString("scope"); pluginId = value.optString("pluginId");
        JSONArray values = value.optJSONArray("aliases");
        if (values != null) for (int i = 0; i < values.length(); i++) aliases.add(values.optString(i));
    }

    NativeSlashCommand(String name, String title, String detail, String icon, boolean enabled, boolean next) {
        this.name = name; displayName = title; description = detail; localIcon = icon;
        this.enabled = enabled; this.next = next; local = true; nativeControl = executionModeDeclared = false;
        argumentHint = argumentPolicy = executionMode = scope = pluginId = ""; kind = "client";
    }

    NativeSlashCommand(String name, String title, String detail, String icon, boolean enabled, boolean next, String source) {
        this(name, title, detail, icon, enabled, next); localSource = source;
    }

    static List<NativeSlashCommand> catalog(JSONArray values) { return catalog(values, false); }

    static List<NativeSlashCommand> catalog(JSONArray values, boolean nativeControls) {
        List<NativeSlashCommand> commands = new ArrayList<>();
        if (values != null) for (int i = 0; i < values.length(); i++) {
            JSONObject value = values.optJSONObject(i);
            if (value == null) continue;
            String name = value.optString("name");
            NativeSlashCommand command = new NativeSlashCommand(value, nativeControls);
            if (!name.isEmpty() && (command.nativeControl || !name.equalsIgnoreCase("mcp"))) commands.add(command);
        }
        return commands;
    }

    /** 命令前缀属于协议语法，不随界面语言翻译。 */
    static String prefix(String name) { return "/" + name + " "; }

    static boolean supportedPolicy(String policy) {
        return "none".equals(policy) || "optional_off".equals(policy) || "plan".equals(policy) || "optional_token".equals(policy) || "required_text".equals(policy) || "goal_control".equals(policy) || "goal".equals(policy);
    }

    static boolean supportedExecutionMode(String mode) { return "operation".equals(mode); }

    boolean operation() { return nativeControl && "operation".equals(executionMode); }

    boolean isNativeControl() { return nativeControl; }

    boolean runsAsMessage(String message, Input slash) {
        return runsAsMessage(message, slash, false);
    }

    boolean runsAsMessage(String message, Input slash, boolean hasAttachments) {
        if (!nativeControl) return false;
        if ("goal".equals(argumentPolicy) && operation()) {
            if (!validateNativeControl(message, slash, hasAttachments).isEmpty()) return false;
            return !slash.arguments.isEmpty() && !"clear".equalsIgnoreCase(slash.arguments) && !"pause".equalsIgnoreCase(slash.arguments);
        }
        if ("plan".equals(argumentPolicy) && !operation()) {
            if (!validateNativeControl(message, slash, hasAttachments).isEmpty()) return false;
            if (slash.arguments.isEmpty()) return hasAttachments;
            return !"off".equals(slash.arguments);
        }
        return false;
    }

    private boolean isNativePlan() {
        return nativeControl && !operation() && (argumentPolicy.isEmpty() || "optional_off".equals(argumentPolicy) || "plan".equals(argumentPolicy));
    }

    private static String stripLeadingHorizontalSpace(String value) {
        int start = 0;
        while (start < value.length() && (value.charAt(start) == ' ' || value.charAt(start) == '\t')) start++;
        return value.substring(start);
    }

    String validateNativeControl(String message, Input slash) {
        return validateNativeControl(message, slash, false);
    }

    String validateNativeControl(String message, Input slash, boolean hasAttachments) {
        String trimmed = NativeGoalCommand.trim(message);
        String rawInput = trimmed.length() > slash.name.length() + 1 ? trimmed.substring(slash.name.length() + 1) : "";
        if (executionModeDeclared && (!supportedExecutionMode(executionMode) || !nativeControl)
                || operation() && !"none".equals(argumentPolicy) && !"goal_control".equals(argumentPolicy) && !"goal".equals(argumentPolicy)) return "This command's execution mode is unsupported.";
        if (!nativeControl) return "No matching agent commands";
        String policy = argumentPolicy.isEmpty() ? "optional_off" : argumentPolicy;
        if ("plan".equals(policy)) {
            if (operation()) return "This command's execution mode is unsupported.";
            if (!rawInput.isEmpty()) {
                char first = rawInput.charAt(0);
                if (first != ' ' && first != '\t' && first != '\r' && first != '\n') return "Invalid native control command";
            }
            if ("off".equals(slash.arguments)) {
                if (hasAttachments) return "Attachments cannot accompany /plan off.";
                if (rawInput.isEmpty() || (rawInput.charAt(0) != ' ' && rawInput.charAt(0) != '\t')
                        || !stripLeadingHorizontalSpace(rawInput).equals("off"))
                    return "Invalid native control command";
                return "";
            }
            if (slash.arguments.isEmpty()) {
                if (hasAttachments) return "";
                if (!rawInput.isEmpty() && ((rawInput.charAt(0) != ' ' && rawInput.charAt(0) != '\t')
                        || !stripLeadingHorizontalSpace(rawInput).isEmpty()))
                    return "Invalid native control command";
                return "";
            }
            return "";
        }
        if (hasAttachments) return "Agent commands do not accept attachments";
        if ("goal".equals(policy)) {
            if (!operation()) return "This command's execution mode is unsupported.";
            if (!rawInput.isEmpty()) {
                char first = rawInput.charAt(0);
                if (first != ' ' && first != '\t' && first != '\r' && first != '\n') return "Invalid native control command";
            }
            if (slash.arguments.isEmpty() || "clear".equalsIgnoreCase(slash.arguments) || "pause".equalsIgnoreCase(slash.arguments)) {
                if (!rawInput.isEmpty() && (rawInput.charAt(0) != ' ' && rawInput.charAt(0) != '\t'
                        || rawInput.indexOf('\r') >= 0 || rawInput.indexOf('\n') >= 0))
                    return "Invalid native control command";
                return "";
            }
            if ("resume".equalsIgnoreCase(slash.arguments)) {
                if (rawInput.isEmpty() || rawInput.charAt(0) != ' ' && rawInput.charAt(0) != '\t'
                        || rawInput.indexOf('\r') >= 0 || rawInput.indexOf('\n') >= 0)
                    return "Invalid native control command";
                return "";
            }
            if ("edit".equalsIgnoreCase(slash.arguments)) return "Goal editing requires a replacement objective.";
            return "";
        }
        if ("goal_control".equals(policy)) {
            if (!operation()) return "This command's execution mode is unsupported.";
            if (!rawInput.isEmpty() && (rawInput.charAt(0) != ' ' && rawInput.charAt(0) != '\t'
                    || rawInput.indexOf('\r') >= 0 || rawInput.indexOf('\n') >= 0)
                    || !slash.arguments.isEmpty() && !"clear".equalsIgnoreCase(slash.arguments) && !"pause".equalsIgnoreCase(slash.arguments))
                return "DSH goal currently supports viewing, clear, and pause. Creating, editing, or resuming model work is unavailable.";
            return "";
        }
        if ("none".equals(policy)) return slash.arguments.isEmpty() ? "" : "This command does not accept arguments.";
        if ("optional_off".equals(policy)) {
            if (!rawInput.isEmpty() && ((rawInput.charAt(0) != ' ' && rawInput.charAt(0) != '\t')
                    || !stripLeadingHorizontalSpace(rawInput).equals("off"))) {
                return "DSH plan mode only supports no argument or off.";
            }
            return "";
        }
        if ("optional_token".equals(policy)) {
            if (message.indexOf('\r') >= 0 || message.indexOf('\n') >= 0) {
                return "This command accepts at most one argument.";
            }
            if (!rawInput.isEmpty() && rawInput.charAt(0) != ' ' && rawInput.charAt(0) != '\t') {
                return "This command accepts at most one argument.";
            }
            // 预设 key 可以包含内部空白，具体有效值交给服务端的原生目录验证。
            return "";
        }
        if ("required_text".equals(policy)) {
            if (rawInput.isEmpty()) return "This command requires an argument.";
            char first = rawInput.charAt(0);
            if ((first != ' ' && first != '\t' && first != '\r' && first != '\n') || slash.arguments.isEmpty()) {
                return "This command requires an argument.";
            }
            return "";
        }
        return "This command's argument policy is unsupported.";
    }

    static final class Input {
        final String name, arguments;
        Input(String name, String arguments) { this.name = name; this.arguments = arguments; }
    }

    static Input parse(String message) {
        String value = NativeGoalCommand.trim(message);
        if (!value.startsWith("/")) return null;
        int end = 1;
        while (end < value.length() && !NativeGoalCommand.space(value.charAt(end))) end++;
        String name = value.substring(1, end);
        if (name.isEmpty() || name.indexOf('/') >= 0 || name.indexOf('\\') >= 0 || name.indexOf('`') >= 0 || name.indexOf('"') >= 0) return null;
        return new Input(name, NativeGoalCommand.trim(value.substring(end)));
    }

    // 有效 slash 命令留待下一轮执行；损坏的 Library 保留令牌也不能当普通文本 steer。
    static boolean supportsSteer(String message) {
        return parse(message) == null && !NativeGoalCommand.trim(message).startsWith("/library:");
    }

    static NativeSlashCommand find(List<NativeSlashCommand> commands, String name) {
        if (name.equalsIgnoreCase("wiki")) name = "wiki";
        for (NativeSlashCommand command : commands) if (command.name.equals(name)) return command;
        for (NativeSlashCommand command : commands) if (command.aliases.contains(name)) return command;
        return null;
    }

    // 只有文档开头的 ASCII 前缀可保留完整草稿；后缀不参与命令筛选。
    static String draftSuffix(String message) { return message.startsWith("/ ") ? message.substring(2) : null; }

    static List<NativeSlashCommand> suggestions(String message, List<NativeSlashCommand> commands) {
        if (draftSuffix(message) != null) message = "/";
        if (!message.startsWith("/")) return null;
        for (int i = 1; i < message.length(); i++) if (NativeGoalCommand.space(message.charAt(i)) || message.charAt(i) == '/' || message.charAt(i) == '\\') return null;
        String query = message.substring(1).toLowerCase(Locale.ROOT);
        List<NativeSlashCommand> result = new ArrayList<>();
        for (NativeSlashCommand command : commands) {
            boolean matches = command.name.toLowerCase(Locale.ROOT).contains(query) || command.displayName.toLowerCase(Locale.ROOT).contains(query)
                    || command.description.toLowerCase(Locale.ROOT).contains(query);
            for (String alias : command.aliases) matches |= alias.toLowerCase(Locale.ROOT).contains(query);
            if (matches) result.add(command);
        }
        Collator order = Collator.getInstance(Locale.ENGLISH);
        result.sort((first, second) -> {
            int group = Boolean.compare(first.skill(), second.skill());
            if (group != 0) return group;
            int rank = Integer.compare(first.rank(query), second.rank(query));
            if (rank != 0) return rank;
            int label = order.compare(first.displayName.isEmpty() ? first.name : first.displayName, second.displayName.isEmpty() ? second.name : second.displayName);
            return label != 0 ? label : order.compare(first.name, second.name);
        });
        return result;
    }

    boolean skill() { return kind.equals("skill"); }
    private int rank(String query) {
        if (name.startsWith(query)) return 0;
        for (String alias : aliases) if (alias.startsWith(query)) return 1;
        return 2;
    }

    String title(NativeUi ui) {
        if (local) return displayName;
        if (nativeControl) {
            if (isNativePlan()) return ui.t("Plan mode");
            String fallback = name.equals("permission") ? "Permission preset" : name.equals("feedback") ? "Feedback" : "/" + name;
            return ui.t(displayName.isEmpty() ? fallback : displayName);
        }
        if (NativeWikiCommands.wiki(name)) return ui.t(displayName);
        if (skill()) return displayName.isEmpty() ? name : displayName;
        switch (name) {
            case "goal": return ui.t("Goal");
            case "plan": return ui.t("Plan mode");
            case "review": case "code-review": return ui.t("Code review");
            case "loop": return ui.t("Loop");
            case "deep-research": return ui.t("Deep research");
            default: return "/" + name;
        }
    }
    String usage(NativeUi ui) {
        return "/" + name + (argumentHint.isEmpty() ? "" : " " + (nativeControl ? ui.t(argumentHint) : argumentHint));
    }
    String detail(NativeUi ui) {
        if (local) return description;
        if (nativeControl) {
            String usage = usage(ui);
            if (isNativePlan()) return usage + " · " + ui.t("Turn plan mode on");
            return description.isEmpty() ? usage : usage + " · " + ui.t(description);
        }
        if (NativeWikiCommands.wiki(name)) return ui.t(description);
        if (!skill()) switch (name) {
            case "goal": return ui.t("Set a goal to keep pursuing");
            case "plan": return ui.t("Turn plan mode on");
            case "review": case "code-review": return ui.t("Review uncommitted changes or compare against a branch");
        }
        return description;
    }
    String source(NativeUi ui) {
        if (local) return localSource;
        // Library pluginId is the resource identity, not a provider plugin or file path.
        if (scope.equals("library")) return ui.t("Library");
        String source;
        switch (scope) {
            case "": source = ""; break;
            case "user": source = ui.t("Personal"); break;
            case "repo": source = ui.t("Project"); break;
            case "library": source = ui.t("Library"); break;
            case "admin": source = ui.t("Administrator"); break;
            case "native": source = ui.t("Native"); break;
            default: source = ui.t("System");
        }
        return source + (source.isEmpty() || pluginId.isEmpty() ? "" : " · ") + (pluginId.isEmpty() ? "" : ui.t("From {plugin}", "plugin", pluginId));
    }
    String icon() {
        if (local) return localIcon;
        if (nativeControl) {
            if ("goal_control".equals(argumentPolicy) || "goal".equals(argumentPolicy)) return "goal";
            if (operation()) return "minimize-2";
            if (isNativePlan()) return "lightbulb";
            return "optional_token".equals(argumentPolicy) ? "shield-check" : "command-terminal";
        }
        if (NativeWikiCommands.wiki(name)) return "book-open";
        if (skill()) return "package";
        switch (name) {
            case "goal": return "goal";
            case "plan": return "lightbulb";
            case "review": case "code-review": return "bug";
            case "loop": return "repeat-2";
            case "deep-research": return "scan-search";
            default: return "command-terminal";
        }
    }
}
