import { defineConfig } from "vite";
import react from "@vitejs/plugin-react";
export default defineConfig({
  base: "./",
  plugins: [react()],
  worker: {
    format: "es",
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
