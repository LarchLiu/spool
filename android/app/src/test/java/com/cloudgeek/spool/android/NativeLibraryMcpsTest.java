package com.cloudgeek.spool.android;

import org.json.JSONArray;
import org.json.JSONObject;
import org.junit.Test;
import org.junit.runner.RunWith;
import org.robolectric.RobolectricTestRunner;

import static org.junit.Assert.assertEquals;
import static org.junit.Assert.assertFalse;
import static org.junit.Assert.assertNotNull;
import static org.junit.Assert.assertTrue;

@RunWith(RobolectricTestRunner.class)
public class NativeLibraryMcpsTest {
    private static final String DSH = "deepseek-harness";

    @Test
    public void dshCapabilitiesGateTransportsAndDisableSse() throws Exception {
        JSONObject bridgeOff = new JSONObject()
                .put("commands", true)
                .put("native_skills", true);
        JSONObject bridgeOn = new JSONObject()
                .put("commands", true)
                .put("native_skills", true)
                .put("mcp", true)
                .put("library_mcp", true)
                .put("library_stdio", true)
                .put("library_sse", false)
                .put("library_skills", true);

        assertFalse(NativeLibraryMcps.supported(DSH, bridgeOff));
        assertTrue(NativeLibraryMcps.supported(DSH, bridgeOn));

        assertTrue(NativeLibraryMcps.transportSupported(DSH, "http", bridgeOn));
        assertTrue(NativeLibraryMcps.transportSupported(DSH, "stdio", bridgeOn));
        assertFalse(NativeLibraryMcps.transportSupported(DSH, "sse", bridgeOn));
        assertFalse(NativeLibraryMcps.transportSupported(DSH, "http", bridgeOff));
        assertFalse(NativeLibraryMcps.transportSupported(DSH, "stdio", bridgeOff));

        JSONObject library = new JSONObject()
                .put("version", 1)
                .put("default_mcp_ids", new JSONArray().put("http-1"))
                .put("selected_mcp_ids", new JSONArray().put("http-1"))
                .put("mcps", new JSONArray()
                        .put(new JSONObject().put("id", "http-1").put("kind", "mcp").put("name", "Docs HTTP").put("enabled", true).put("transport", "http"))
                        .put(new JSONObject().put("id", "stdio-1").put("kind", "mcp").put("name", "Helper Stdio").put("enabled", true).put("transport", "stdio"))
                        .put(new JSONObject().put("id", "sse-1").put("kind", "mcp").put("name", "Legacy SSE").put("enabled", true).put("transport", "sse")));

        JSONObject gated = NativeLibraryMcps.forBackend(library, DSH, bridgeOn);
        assertNotNull(gated);
        JSONArray mcps = gated.getJSONArray("mcps");
        assertTrue(mcps.getJSONObject(0).getBoolean("enabled"));
        assertFalse(mcps.getJSONObject(0).optBoolean("unsupported_transport"));
        assertTrue(mcps.getJSONObject(1).getBoolean("enabled"));
        assertFalse(mcps.getJSONObject(1).optBoolean("unsupported_transport"));
        assertFalse(mcps.getJSONObject(2).getBoolean("enabled"));
        assertTrue(mcps.getJSONObject(2).optBoolean("unsupported_transport"));
    }

    @Test
    public void libraryCapabilityChangesIgnoreDefaultsAndUnrelatedAgentFlags() throws Exception {
        assertFalse(NativeLibraryMcps.libraryCapabilitiesChanged(null, new JSONObject().put("library_skills", false)));
        assertFalse(NativeLibraryMcps.libraryCapabilitiesChanged(new JSONObject().put("commands", true), new JSONObject().put("config", true)));
        for (String name : new String[] {"library_mcp", "library_stdio", "library_sse", "library_skills"}) {
            JSONObject enabled = new JSONObject().put(name, true);
            assertTrue(name, NativeLibraryMcps.libraryCapabilitiesChanged(null, enabled));
            assertTrue(name, NativeLibraryMcps.libraryCapabilitiesChanged(enabled, new JSONObject().put(name, false)));
            assertFalse(name, NativeLibraryMcps.libraryCapabilitiesChanged(enabled, NativeChatState.copy(enabled)));
        }
    }

    @Test
    public void dshLibraryCatalogAndSkillsValidation() throws Exception {
        JSONObject validLibrary = new JSONObject()
                .put("version", 1)
                .put("mcps", new JSONArray())
                .put("default_mcp_ids", new JSONArray())
                .put("selected_mcp_ids", new JSONArray());
        JSONObject validPermissions = new JSONObject()
                .put("backend", DSH)
                .put("library", validLibrary)
                .put("commands", new JSONArray()
                        .put(new JSONObject().put("name", "plan").put("kind", "control").put("scope", "native").put("builtin", true))
                        .put(new JSONObject().put("name", "library:audit-1").put("kind", "skill").put("scope", "library").put("description", "Audit"))
                        .put(new JSONObject().put("name", "bad-name").put("kind", "skill").put("scope", "library").put("description", "Bad")));

        assertTrue(NativeLibraryMcps.validDSHLibraryCatalog(new JSONObject().put("backend", DSH)));
        assertTrue(NativeLibraryMcps.validDSHLibraryCatalog(validPermissions));
        assertFalse(NativeLibraryMcps.validDSHLibraryCatalog(new JSONObject().put("library", new JSONObject().put("version", 1))));
        assertFalse(NativeLibraryMcps.validDSHLibraryCatalog(new JSONObject().put("library", new JSONObject().put("version", 2).put("mcps", new JSONArray()).put("default_mcp_ids", new JSONArray()).put("selected_mcp_ids", new JSONArray()))));

        JSONArray commands = validPermissions.getJSONArray("commands");
        assertFalse(NativeLibraryMcps.isDSHLibrarySkill(commands.getJSONObject(0)));
        assertTrue(NativeLibraryMcps.isDSHLibrarySkill(commands.getJSONObject(1)));
        assertFalse(NativeLibraryMcps.isDSHLibrarySkill(commands.getJSONObject(2)));

        assertEquals(0, NativeLibraryMcps.skills(validPermissions, false).length());
        JSONArray skills = NativeLibraryMcps.skills(validPermissions, true);
        assertEquals(1, skills.length());
        assertEquals("library:audit-1", skills.getJSONObject(0).getString("name"));
    }
}
