import { readFileSync } from "node:fs";
import { fileURLToPath } from "node:url";
import { defineConfig } from "vite";
import react from "@vitejs/plugin-react";
import typography from "./typography-preview.config.mjs";

// 只在显式安装测试中暴露持久化预览，不连接正式 API 或使用用户 profile。
export default defineConfig({
  ...typography,
  plugins: [
    react(),
    {
      name: "spool-p5-pwa-verification",
      config(_config, environment) {
        if (
          environment.command !== "serve" ||
          process.env.SPOOL_PWA_INSTALL !== "1" ||
          !process.env.SPOOL_RUN_ROOT
        )
          throw new Error(
            "PWA 验证必须在自有 run 中显式设置 SPOOL_PWA_INSTALL=1，不能用于生产构建。",
          );
      },
      configureServer(server) {
        server.middlewares.use(async (req, res, next) => {
          const path = new URL(req.url || "/", "http://localhost").pathname;
          if (path.startsWith("/api/")) {
            res.statusCode = 403;
            res.end("PWA 验证不连接业务服务。");
            return;
          }
          if (path === "/manifest.webmanifest") {
            const manifest = JSON.parse(
              readFileSync(
                new URL("./public/manifest.webmanifest", import.meta.url),
                "utf8",
              ),
            );
            // 仅改测试名称以免与用户已安装的正式应用混淆，其余身份、显示、图标沿用正式配置。
            manifest.name = manifest.short_name = "Spool P5 Verify";
            res.setHeader("Content-Type", "application/manifest+json");
            res.setHeader("Cache-Control", "no-store");
            res.end(JSON.stringify(manifest));
            return;
          }
          if (path === "/") {
            try {
              const html = await server.transformIndexHtml(
                path,
                `<!doctype html>
<html lang="zh-CN" data-p5-pwa="true"><head><meta charset="UTF-8"><meta name="viewport" content="width=device-width, initial-scale=1"><link rel="manifest" href="/manifest.webmanifest"><link rel="icon" href="/favicon.png"><title>Spool P5 Verify</title></head>
<body><div id="root"></div><script type="module" src="/src/dev/personalization-pwa-bootstrap.ts"></script></body></html>`,
              );
              res.setHeader("Content-Type", "text/html; charset=utf-8");
              res.setHeader("Cache-Control", "no-store");
              res.end(html);
            } catch (error) {
              next(error);
            }
            return;
          }
          // 离线页和 SW 直接使用正式 public 产物；不提供其他正式页面。
          if (path.endsWith(".html") && path !== "/offline.html") {
            res.statusCode = 404;
            res.end("仅提供隔离 PWA 验证页。");
            return;
          }
          next();
        });
      },
    },
  ],
  root: fileURLToPath(new URL(".", import.meta.url)),
  server: { ...typography.server, port: 0, strictPort: false },
});
