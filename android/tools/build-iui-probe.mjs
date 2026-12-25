#!/usr/bin/env bun
// 构建验证专用资源；不进入生产 APK，不执行模型输入，不改变生产沙箱。
import { mkdirSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { ROOT, requireRunTmp } from "./common.mjs";
import { GUEST_PRELUDE } from "../../web/src/intelligent-ui/sandbox-core.ts";
requireRunTmp();
const output = join(ROOT, "build/android/iui-probe/assets/iui");
mkdirSync(output, { recursive: true });
const bundle = await Bun.build({
  entrypoints: [join(ROOT, "android/tools/iui-probe-compiler.ts")],
  target: "browser",
  format: "iife",
  minify: false,
});
if (!bundle.success)
  throw new AggregateError(bundle.logs, "IUI compiler bundle failed");
// QuickJS 不提供浏览器 TextEncoder；此有界 UTF-8 编码适配仅用于复用生产字节配额函数。
const encoding = `globalThis.TextEncoder=class TextEncoder{encode(value){const out=[];for(const ch of String(value)){let cp=ch.codePointAt(0);if(cp>=0xD800&&cp<=0xDFFF)cp=0xFFFD;if(cp<128)out.push(cp);else if(cp<2048)out.push(192|(cp>>6),128|(cp&63));else if(cp<65536)out.push(224|(cp>>12),128|((cp>>6)&63),128|(cp&63));else out.push(240|(cp>>18),128|((cp>>12)&63),128|((cp>>6)&63),128|(cp&63));}return new Uint8Array(out);}};\n`;
writeFileSync(
  join(output, "compiler.js"),
  encoding + (await bundle.outputs[0].text()),
);
writeFileSync(join(output, "prelude.js"), GUEST_PRELUDE);
console.log("Built verification-only compiler and production guest prelude");
