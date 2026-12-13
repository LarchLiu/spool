package com.cloudgeek.spool.android;

import static org.junit.Assert.*;
import java.util.List;
import org.json.JSONArray;
import org.json.JSONObject;
import org.junit.Test;
import org.junit.runner.RunWith;
import org.robolectric.RuntimeEnvironment;
import org.robolectric.annotation.Config;

@RunWith(org.robolectric.RobolectricTestRunner.class)
@Config(sdk = {26, 35})
public class NativeAntigravityHistoryTest {
    @Test public void httpTransportGateRetainsUnsupportedSelectionForRemoval() throws Exception {
        NativeUi ui = new NativeUi(RuntimeEnvironment.getApplication(), false);
        JSONObject catalog = new JSONObject("{version:1,mcps:[{id:'http',kind:'mcp',name:'HTTP',enabled:true,transport:'http'},{id:'stdio',kind:'mcp',name:'Stdio',enabled:true,transport:'stdio'},{id:'legacy',kind:'mcp',name:'Legacy',enabled:true}],default_mcp_ids:['stdio']}");
        JSONObject filtered = NativeLibraryMcps.forBackend(catalog, "acp:antigravity");
        assertTrue(NativeLibraryMcps.find(filtered, "http").getBoolean("enabled"));
        assertFalse(NativeLibraryMcps.find(filtered, "stdio").getBoolean("enabled"));
        assertFalse(NativeLibraryMcps.find(filtered, "legacy").getBoolean("enabled"));
        assertTrue(NativeLibraryMcps.find(catalog, "stdio").getBoolean("enabled"));
        List<NativeSlashCommand> options = NativeLibraryMcps.options(ui, filtered, new JSONArray().put("stdio"), false);
        for (NativeSlashCommand item : options) {
            if (item.name.equals("library-mcp:stdio")) { assertTrue(item.enabled); assertEquals("Only HTTP MCP is supported by this agent", item.description); }
            if (item.name.equals("library-mcp:legacy")) assertFalse(item.enabled);
        }
    }
}
