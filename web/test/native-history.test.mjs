import assert from "node:assert/strict";
import test from "node:test";
import { libraryMCPAvailable } from "../src/agent-presentation.ts";
import {
  libraryMCPTransportCatalog,
  libraryMCPItems,
  optionalLibraryMCPIDs,
} from "../src/chat-library.ts";

const chat = { backend: "acp:antigravity" };

test("第三方HTTP MCP单独协商，不根据旧mcp开放", () => {
  assert.equal(
    libraryMCPAvailable(chat.backend, { capabilities: { mcp: true } }),
    false,
  );
  assert.equal(
    libraryMCPAvailable(chat.backend, { capabilities: { library_mcp: true } }),
    true,
  );
  assert.equal(
    libraryMCPAvailable(
      chat.backend,
      { status: "not_prepared", capabilities: { library_mcp: false } },
      { capabilities: { library_mcp: true } },
    ),
    true,
  );
  assert.deepEqual(optionalLibraryMCPIDs({ ids: ["http"] }, chat.backend), {});
  assert.deepEqual(optionalLibraryMCPIDs({ ids: [] }, chat.backend, true), {
    library_mcp_ids: [],
  });
  assert.deepEqual(optionalLibraryMCPIDs(null, chat.backend, true), {});
  const catalog = {
    version: 1,
    mcps: ["http", "stdio", "sse", ""].map((transport, index) => ({
      id: String(index),
      kind: "mcp",
      name: transport,
      enabled: true,
      transport,
    })),
    default_mcp_ids: ["1"],
    selected_mcp_ids: ["1"],
  };
  const filtered = libraryMCPTransportCatalog(
    catalog,
    chat.backend,
    "Only HTTP MCP is supported by this agent",
  );
  assert.deepEqual(
    filtered.mcps.map((item) => item.enabled),
    [true, false, false, false],
  );
  assert.deepEqual(filtered.default_mcp_ids, ["1"]);
  assert.equal(
    libraryMCPItems(filtered, ["missing"]).find((item) => item.id === "missing")
      .enabled,
    false,
  );
  assert.equal(catalog.mcps[1].enabled, true);
  assert.equal(libraryMCPTransportCatalog(catalog, "codex", "reason"), catalog);
});
