import { rm } from "node:fs/promises";
import { join } from "node:path";
import { fileURLToPath } from "node:url";
import { createServer } from "vite";
import { createScratch } from "../../tools/test-scratch.mjs";
import { stagedSnapshotPlugin } from "./staged-snapshot.mjs";

// Browser fixtures have no native OnWillNavigate guard. A routed 204 still
// 会取消 WebKit 中未完成的请求，因此替换这些原生导航副作用。
// runtime.test.mjs 和原生 Desktop 冒烟测试覆盖该桥接。
export function mockDesktopNavigation() {
  const runtime = fileURLToPath(new URL("../src/runtime.ts", import.meta.url));
  const id = "\0spool-test-desktop-navigation";
  return {
    name: "spool-test-desktop-navigation",
    enforce: "pre",
    async resolveId(source, importer) {
      if (!/^\.\/runtime(?:\.[jt]s)?$/.test(source)) return;
      const resolved = await this.resolve(source, importer, { skipSelf: true });
      if (resolved?.id === runtime) return id;
    },
    load(source) {
      if (source !== id) return;
      return `export * from ${JSON.stringify(runtime)};
import { notifyDesktopViewChanged as sendDesktopView } from ${JSON.stringify(runtime)};
export async function notifyDesktopSessionChanged() {}
const viewSurfaces = new WeakMap();
export function notifyDesktopViewChanged(chat, sessionChanged, surface = globalThis) {
  if (!viewSurfaces.has(surface)) viewSurfaces.set(surface, {
    spoolDesktop: surface.spoolDesktop,
    spoolDesktopViewAck: surface.spoolDesktopViewAck,
    addEventListener: surface.addEventListener.bind(surface),
    removeEventListener: surface.removeEventListener.bind(surface),
    location: { assign: (target) => surface.spoolTestDesktopView?.(target) },
  });
  return sendDesktopView(chat, sessionChanged, viewSurfaces.get(surface));
}
export function notifyDesktopServerHeartbeat() {}
export function notifyDesktopServerState() {}
export function reportDesktopServerState() { return () => {}; }
export function notifyDesktopServerReady(state, selection, surface, authenticated = state === 'connected') { window.dispatchEvent(new CustomEvent('spool:server-ready-ack', {detail: {state, selection, authenticated}})); }
export function notifyDesktopSidebarWidth() {}
export function notifyDesktopServerName() {}
export function notifyDesktopFederationTargets() {}`;
    },
  };
}

// A test Vite server with different options invalidates the development
// server's optimized modules if both use node_modules/.vite. Each fixture
// owns its cache and closes Vite before removing it. Honor the owning run's
// TMPDIR so its cleanup also covers interrupted fixture teardown.
export async function createTestViteServer(t, options) {
  const scratch = await createScratch("vite-test");
  let server;
  try {
    server = await createServer({
      ...options,
      plugins: [
        ...(process.env.SPOOL_TEST_STAGED === "1" ? [stagedSnapshotPlugin()] : []),
        ...(options.plugins ?? []),
      ],
      cacheDir: join(scratch, "cache"),
    });
  } catch (error) {
    await rm(scratch, { recursive: true, force: true });
    throw error;
  }
  t.after(async () => {
    try {
      await server.close();
    } finally {
      await rm(scratch, { recursive: true, force: true });
    }
  });
  return server;
}
