package com.cloudgeek.spool.android;

import java.util.ArrayList;
import java.util.List;
import java.util.Locale;
import org.json.JSONArray;
import org.json.JSONObject;

/** Application-owned Wiki commands; never part of the provider's skill list. */
final class NativeWikiCommands {
    private static final String[][] ACTIONS = {
        {"create", "Create Wiki", "Analyze this project for the first time and generate documents and a graph"},
        {"update", "Update Wiki", "Compare source changes, update affected content and validate again"},
        {"revise", "Revise Wiki", "Revision results and summaries are visible to project members"},
        {"regenerate", "Regenerate Wiki", "Analyze the entire current scope again"},
        {"ask", "Ask Wiki", "Read the documents and check source code when needed to answer"},
        {"assess", "Assess changes", "Analyze the features, flows, states and clients affected by a requirement"}
    };

    private static JSONObject command(String name, String title, String description) {
        try { return new JSONObject().put("name", name).put("displayName", title).put("description", description).put("kind", "prompt").put("builtin", true); }
        catch (org.json.JSONException error) { throw new AssertionError(error); }
    }

    static JSONArray catalog(JSONArray nativeCommands) {
        JSONArray result = new JSONArray().put(command("wiki", "Wiki", "Create, maintain and ask about this project's Wiki"));
        if (nativeCommands != null) for (int i = 0; i < nativeCommands.length(); i++) {
            JSONObject item = nativeCommands.optJSONObject(i);
            if (item != null && !item.optString("name").equalsIgnoreCase("wiki")) result.put(item);
        }
        return result;
    }

    static boolean submenu(String text) {
        if (text.length() <= 5 || !text.regionMatches(true, 0, "/wiki", 0, 5) || !NativeGoalCommand.space(text.charAt(5))) return false;
        int end = 5;
        while (end < text.length() && NativeGoalCommand.space(text.charAt(end))) end++;
        while (end < text.length()) if (NativeGoalCommand.space(text.charAt(end++))) return false;
        return true;
    }
    static boolean wiki(String name) { return name.equals("wiki") || name.startsWith("wiki "); }

    static List<NativeSlashCommand> suggestions(String text) {
        String query = NativeGoalCommand.trim(text.substring(5)).toLowerCase(Locale.ROOT);
        List<NativeSlashCommand> result = new ArrayList<>();
        for (String[] action : ACTIONS) if ((action[0] + " " + action[1] + " " + action[2]).toLowerCase(Locale.ROOT).contains(query))
            result.add(new NativeSlashCommand(command("wiki " + action[0], action[1], action[2])));
        return result;
    }

    static String error(String message) {
        NativeSlashCommand.Input parsed = NativeSlashCommand.parse(message);
        if (parsed == null || !parsed.name.equalsIgnoreCase("wiki")) return "";
        int end = 0;
        while (end < parsed.arguments.length() && !NativeGoalCommand.space(parsed.arguments.charAt(end))) end++;
        String operation = parsed.arguments.substring(0, end);
        String input = NativeGoalCommand.trim(parsed.arguments.substring(end));
        for (String[] action : ACTIONS) if (action[0].equals(operation)) {
            if (input.isEmpty()) {
                if (action[0].equals("revise")) return "Describe how to revise the Wiki";
                if (action[0].equals("ask")) return "Enter a question for Wiki";
                if (action[0].equals("assess")) return "Describe the change to assess";
            }
            return "";
        }
        return "Choose a Wiki action";
    }
}
