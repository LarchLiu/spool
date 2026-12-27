import { fileURLToPath } from "node:url";
import { defineConfig } from "vite";
import react from "@vitejs/plugin-react";
import fixtures from "../ui/typography-fixtures.json";

// 独立开发服务器：不加载正式入口、API 代理或设备偏好。
export default defineConfig({
  root: fileURLToPath(new URL(".", import.meta.url)),
  appType: "custom",
  plugins: [
    react(),
    {
      name: "spool-typography-preview",
      config(_config, environment) {
        if (environment.command !== "serve") {
          throw new Error("排版预览仅供开发和测试使用，不能构建为生产资源。");
        }
      },
      configureServer(server) {
        server.middlewares.use(async (req, res, next) => {
          const path = new URL(req.url || "/", "http://localhost").pathname;
          // 生产看板使用真实读取路径，但此服务器只提供合成数据。
          if (path.startsWith("/api/")) {
            res.setHeader("Content-Type", "application/json");
            res.setHeader("Cache-Control", "no-store");
            if (req.method === "GET" && path === "/api/profiles") {
              res.end(JSON.stringify({ revision: 1, people: [] }));
            } else if (
              req.method === "GET" &&
              path === "/api/project-plugins/typography-preview/kanban"
            ) {
              const query = new URL(req.url || "/", "http://localhost")
                .searchParams;
              const locale = query.get("search");
              const sample =
                fixtures.samples[
                  locale === "en" || locale === "ja" ? locale : "zh-CN"
                ];
              res.end(
                JSON.stringify({
                  items: ["draft", "ready", "review"].map((status, index) => ({
                    id: `typography-task-${index}`,
                    number: index + 1,
                    project_id: "typography-preview",
                    version: 1,
                    content_version: 1,
                    title: sample.task,
                    description: sample.paragraph,
                    acceptance: sample.secondary,
                    status,
                    priority: "medium",
                    assignee: "",
                    labels: [],
                    collections: [],
                    archived: false,
                    deleted: false,
                    updated_at: Date.parse(fixtures.timestamp) / 1000,
                  })),
                  collections: [],
                  views: [],
                  can_edit: false,
                }),
              );
            } else {
              res.statusCode = 403;
              res.end(
                JSON.stringify({
                  error: "开发预览禁止访问真实 API 或保存数据。",
                }),
              );
            }
            return;
          }
          if (path.endsWith(".html")) {
            res.statusCode = 404;
            res.end("独立预览不提供生产页面。");
            return;
          }
          if (
            path !== "/" &&
            path !== "/dev/typography" &&
            path !== "/dev/chat-presentation" &&
            path !== "/dev/personalization" &&
            path !== "/dev/document-presentation"
          )
            return next();
          try {
            const html = await server.transformIndexHtml(
              path,
              `<!doctype html>
<html lang="zh-CN"><head><meta charset="UTF-8"><meta name="viewport" content="width=device-width, initial-scale=1"><title>Spool 排版开发预览</title></head>
<body><div id="root"></div><script type="module" src="/src/dev/typography-bootstrap.ts"></script></body></html>`,
            );
            res.setHeader("Content-Type", "text/html; charset=utf-8");
            res.setHeader("Cache-Control", "no-store");
            res.end(html);
          } catch (error) {
            next(error);
          }
        });
      },
    },
  ],
  worker: { format: "es" },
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
    host: "127.0.0.1",
    port: 9982,
    strictPort: true,
    fs: { allow: [fileURLToPath(new URL("..", import.meta.url))] },
  },
});
