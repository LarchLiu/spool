package com.cloudgeek.spool.android;

import android.app.Dialog;
import java.util.function.Consumer;

/** Static registration of bundled project plugins; the host owns their lifetime. */
final class NativeProjectPlugins {
    static final String WIKI = "wiki";
    static final String KANBAN = "kanban", TASKS = "tasks", MEETINGS = "meetings";
    static Dialog open(String id, NativeUi ui, String project, String account, String name, String server,
                       NativeFileBrowser.Read read, NativeFileBrowser.Write write, Consumer<String> external) {
        if (id.equals(KANBAN) || id.equals(TASKS)) {
            NativeTaskWorkspace tasks = new NativeTaskWorkspace(ui, project, account, name, id, read, write);
            tasks.openExternal = external;
            return tasks;
        }
        if (!id.equals(WIKI)) return null;
        return new NativeWikiReader(ui, project, account, name, server, read, write, external);
    }
}
