package com.cloudgeek.spool.android;

import android.app.Dialog;
import java.util.function.Consumer;

/** Static registration of bundled project plugins; the host owns their lifetime. */
final class NativeProjectPlugins {
    static final String WIKI = "wiki";
    static Dialog open(String id, NativeUi ui, String project, String account, String name, String server,
                       NativeFileBrowser.Read read, Consumer<String> external) {
        if (!id.equals(WIKI)) return null;
        return new NativeWikiReader(ui, project, account, name, server, read, external);
    }
}
