#!/usr/bin/env bun
// 打包可信控制器与共享 guest 协议；仅作为隔离服务资源，不创建 WebView 入口。
import { mkdirSync, readFileSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { ROOT, requireRunTmp } from "./common.mjs";

requireRunTmp();
const output = join(ROOT, "build/android/iui-native/assets/iui-native");
const bundle = await Bun.build({
  entrypoints: [join(ROOT, "android/tools/iui-native-runtime.ts")],
  target: "browser",
  format: "iife",
  minify: false,
});
if (!bundle.success)
  throw new AggregateError(bundle.logs, "IUI native runtime bundle failed");
// QuickJS 不提供浏览器 TextEncoder，字节配额仍使用共享协议的 UTF-8 语义。
const encoding = `globalThis.TextEncoder=class TextEncoder{encode(value){const out=[];for(const ch of String(value)){let cp=ch.codePointAt(0);if(cp>=0xD800&&cp<=0xDFFF)cp=0xFFFD;if(cp<128)out.push(cp);else if(cp<2048)out.push(192|(cp>>6),128|(cp&63));else if(cp<65536)out.push(224|(cp>>12),128|((cp>>6)&63),128|(cp&63));else out.push(240|(cp>>18),128|((cp>>12)&63),128|((cp>>6)&63),128|(cp&63));}return new Uint8Array(out);}};\n`;
const source = encoding + (await bundle.outputs[0].text());
if (new TextEncoder().encode(source).length > 8 * 1024 * 1024)
  throw new Error("IUI native trusted runtime exceeds asset budget");
mkdirSync(output, { recursive: true });
writeFileSync(join(output, "runtime.js"), source);
// 仅随可信 bundle 分发的依赖；保留各自原始许可证与版权声明。
const packages = ["@lezer/common", "@lezer/lr", "@lezer/highlight", "@lezer/javascript", "sucrase",
  "@jridgewell/gen-mapping", "@jridgewell/resolve-uri", "@jridgewell/sourcemap-codec", "@jridgewell/trace-mapping",
  "ts-interface-checker", "lines-and-columns"];
const notices = packages.map(name => {
  const directory = join(ROOT, "web/node_modules", name);
  const metadata = JSON.parse(readFileSync(join(directory, "package.json"), "utf8"));
  return `${metadata.name} ${metadata.version}\n\n${readFileSync(join(directory, "LICENSE"), "utf8").trim()}\n`;
});
writeFileSync(join(output, "THIRD-PARTY-NOTICES.txt"), notices.join("\n----------------------------------------\n\n"));
console.log("Built isolated-service IUI native runtime and dependency notices");
