import { defineConfig } from "vite";
import react from "@vitejs/plugin-react";
export default defineConfig({
  base: "./",
  plugins: [react()],
  worker: {
    format: "es",
  },
  // 预构建 Worker 依赖，避免开发模式下首次渲染交互组件触发整页刷新。
  optimizeDeps: {
    include: [
      "quickjs-emscripten-core",
      "@jitl/quickjs-wasmfile-release-sync",
      "sucrase",
      "sucrase/dist/esm/parser/index.js",
      "sucrase/dist/esm/parser/tokenizer/types.js",
      "@lezer/javascript",
    ],
  },
  server: {
    port: 9981,
    strictPort: true,
    fs: { allow: [".."] },
    proxy: {
      "/api": {
        target: "http://127.0.0.1:59001",
        // Go compares Origin with Host; preserve the browser's dev-server host.
        changeOrigin: false,
        ws: true,
      },
    },
  },
  build: {
    outDir: "../frontend",
    emptyOutDir: true,
    rollupOptions: {
      input: {
        chat: "index.html",
        desktop: "desktop.html",
        servers: "servers.html",
        wiki: "wiki.html",
        kanban: "kanban.html",
        meetings: "meetings.html",
        remoteDesktop: "remote-desktop.html",
        screenshot: "screenshot.html",
      },
    },
  },
});
