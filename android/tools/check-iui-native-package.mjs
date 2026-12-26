#!/usr/bin/env bun
// 检查实际 APK 的隔离服务、固定 JNI/回调名称及随包运行时，不安装应用。
import assert from "node:assert/strict";
import { createHash } from "node:crypto";
import { readFileSync } from "node:fs";
import { join } from "node:path";
import { pathToFileURL } from "node:url";
import { readZip } from "../../tools/archive.mjs";
import { ROOT, SDK, cli, command, writeJson } from "./common.mjs";

const ENGINE = "Lcom/cloudgeek/spool/android/NativeIUIEngine;";
const SINK = "Lcom/cloudgeek/spool/android/NativeIUIEngine$Sink;";
const JNI = new Map([
  ["create", "(II)J"],
  ["evaluate", "(JLjava/lang/String;I)Ljava/lang/String;"],
  ["retain", "(JLjava/lang/String;I)J"],
  ["call", "(JJLjava/lang/String;I)Ljava/lang/String;"],
  ["release", "(JJ)V"],
  ["close", "(J)V"],
  ["initialize", `(JLjava/lang/String;${SINK})J`],
]);
const ASSETS = ["runtime.js", "QuickJS-LICENSE.txt", "QuickJS-SOURCE.txt", "THIRD-PARTY-NOTICES.txt"];
const hash = bytes => createHash("sha256").update(bytes).digest("hex");

// 检查定义而非仅搜索 DEX 字符串，避免被未使用的方法引用误导。
export function dexDefinitions(data) {
  assert.equal(data.toString("ascii", 0, 4), "dex\n", "不是 DEX 文件");
  const uleb = cursor => {
    let value = 0, shift = 0, byte;
    do {
      assert.ok(cursor.at < data.length && shift < 35, "无效 DEX ULEB128");
      byte = data[cursor.at++]; value += (byte & 127) * 2 ** shift; shift += 7;
    } while (byte & 128);
    return value;
  };
  const strings = Array.from({ length: data.readUInt32LE(0x38) }, (_, i) => {
    const cursor = { at: data.readUInt32LE(data.readUInt32LE(0x3c) + 4 * i) };
    uleb(cursor);
    const end = data.indexOf(0, cursor.at);
    assert.ok(end >= cursor.at, "未终止的 DEX 字符串");
    return data.toString("utf8", cursor.at, end);
  });
  const types = Array.from({ length: data.readUInt32LE(0x40) }, (_, i) => strings[data.readUInt32LE(data.readUInt32LE(0x44) + 4 * i)]);
  const typeList = offset => offset === 0 ? [] : Array.from({ length: data.readUInt32LE(offset) }, (_, i) => types[data.readUInt16LE(offset + 4 + 2 * i)]);
  const prototypes = Array.from({ length: data.readUInt32LE(0x48) }, (_, i) => {
    const at = data.readUInt32LE(0x4c) + i * 12;
    return `(${typeList(data.readUInt32LE(at + 8)).join("")})${types[data.readUInt32LE(at + 4)]}`;
  });
  const methods = Array.from({ length: data.readUInt32LE(0x58) }, (_, i) => {
    const at = data.readUInt32LE(0x5c) + i * 8;
    return { owner: types[data.readUInt16LE(at)], name: strings[data.readUInt32LE(at + 4)], signature: prototypes[data.readUInt16LE(at + 2)] };
  });
  return Array.from({ length: data.readUInt32LE(0x60) }, (_, i) => {
    const at = data.readUInt32LE(0x64) + 32 * i;
    const result = { name: types[data.readUInt32LE(at)], interfaces: typeList(data.readUInt32LE(at + 12)), methods: [] };
    const cursor = { at: data.readUInt32LE(at + 24) };
    if (!cursor.at) return result;
    const staticFields = uleb(cursor), instanceFields = uleb(cursor), direct = uleb(cursor), virtual = uleb(cursor);
    for (let n = 0; n < staticFields + instanceFields; n++) { uleb(cursor); uleb(cursor); }
    for (const count of [direct, virtual]) {
      let index = 0;
      for (let n = 0; n < count; n++) {
        index += uleb(cursor);
        result.methods.push({ ...methods[index], flags: uleb(cursor), code: uleb(cursor) });
      }
    }
    return result;
  });
}

export function checkNativeElf(data) {
  assert.ok(data.subarray(0, 6).equals(Buffer.from([127, 69, 76, 70, 2, 1])) && data.readUInt16LE(18) === 183, "IUI JNI 必须为 AArch64 ELF64");
  const alignments = [];
  for (let i = 0; i < data.readUInt16LE(56); i++) {
    const at = Number(data.readBigUInt64LE(32)) + i * data.readUInt16LE(54);
    if (data.readUInt32LE(at) !== 1) continue;
    const alignment = Number(data.readBigUInt64LE(at + 48));
    assert.ok(alignment >= 16384, "IUI JNI 缺少 16 KiB LOAD 对齐");
    assert.equal(data.readBigUInt64LE(at + 16) % 16384n, data.readBigUInt64LE(at + 8) % 16384n, "IUI JNI LOAD 偏移与地址不对齐");
    alignments.push(alignment);
  }
  assert.ok(alignments.length, "IUI JNI 缺少 LOAD 段");
  const sections = Array.from({ length: data.readUInt16LE(60) }, (_, i) => Number(data.readBigUInt64LE(40)) + i * data.readUInt16LE(58));
  const exports = [];
  for (const at of sections) {
    if (data.readUInt32LE(at + 4) !== 11) continue;
    const start = Number(data.readBigUInt64LE(at + 24)), size = Number(data.readBigUInt64LE(at + 32)), step = Number(data.readBigUInt64LE(at + 56));
    const names = Number(data.readBigUInt64LE(sections[data.readUInt32LE(at + 40)] + 24));
    assert.ok(step >= 24, "无效 ELF 动态符号表");
    for (let position = start; position < start + size; position += step) {
      if (!data.readUInt16LE(position + 6) || ![1, 2].includes(data[position + 4] >> 4) || ![0, 3].includes(data[position + 5] & 3)) continue;
      const begin = names + data.readUInt32LE(position), end = data.indexOf(0, begin);
      assert.ok(end >= begin, "未终止的 ELF 符号");
      const name = data.toString("utf8", begin, end);
      if (name.startsWith("Java_")) exports.push(name);
    }
  }
  assert.deepEqual(exports.sort(), [...JNI.keys()].map(name => "Java_com_cloudgeek_spool_android_NativeIUIEngine_" + name).sort(), "IUI JNI 导出面漂移");
  return { alignments, exports };
}

export function checkPackage(apkPath, variant = "debug") {
  assert.ok(["debug", "release"].includes(variant), "仅检查正式 Debug/Release 构建");
  const bytes = readFileSync(apkPath), apk = readZip(bytes), names = [...apk.keys()];
  const assets = {};
  assert.deepEqual(names.filter(name => name.startsWith("assets/iui-native/")).sort(), ASSETS.map(name => "assets/iui-native/" + name).sort(), "正式 IUI 资源缺失或残留");
  for (const name of ASSETS) {
    const contents = apk.get("assets/iui-native/" + name).read();
    assert.ok(contents.equals(readFileSync(join(ROOT, "build/android/iui-native/assets/iui-native", name))), "随包资源与构建输出不符：" + name);
    assets[name] = { bytes: contents.length, sha256: hash(contents) };
  }
  assert.ok(assets["runtime.js"].bytes > 0 && assets["runtime.js"].bytes <= 8 * 1024 * 1024, "可信 runtime 资源超限");
  assert.match(apk.get("assets/iui-native/QuickJS-SOURCE.txt").read().toString(), /SHA-256: b376e839b322978313d929fd20663b11ba58b75df5a46c126dd19ea2fa70ad2a/);
  assert.match(apk.get("assets/iui-native/QuickJS-LICENSE.txt").read().toString(), /Permission is hereby granted, free of charge/);
  const manifest = command(join(SDK, "build-tools/36.1.0/aapt2"), ["dump", "xmltree", apkPath, "--file", "AndroidManifest.xml"]).stdout;
  const services = manifest.split(/(?=^\s*E: )/m).filter(section => /^\s*E: service\b/.test(section) && section.includes('="com.cloudgeek.spool.android.NativeIUIService"'));
  assert.equal(services.length, 1, "正式 APK 必须且只能声明一个 IUI 隔离服务");
  assert.match(services[0], /:exported\([^)]*\)=false/);
  assert.match(services[0], /:isolatedProcess\([^)]*\)=true/);
  assert.match(services[0], /:process\([^)]*\)=":iui_native"/);
  assert.ok(!/NativeIUIProbe/.test(manifest) && !names.some(name => name.startsWith("assets/iui/") || name.endsWith("libspool-iui-probe.so")), "正式 APK 混入旧验证原型");
  const classes = names.filter(name => /^classes\d*\.dex$/.test(name)).flatMap(name => dexDefinitions(apk.get(name).read()));
  assert.ok(!classes.some(type => type.name.includes("NativeIUIProbe")), "正式 DEX 混入旧验证原型");
  const engine = classes.find(type => type.name === ENGINE);
  assert.ok(engine, "JNI 引擎类被删除或改名");
  const nativeMethods = engine.methods.filter(method => method.flags & 0x100);
  assert.equal(nativeMethods.length, JNI.size, "JNI 方法数漂移");
  for (const [name, signature] of JNI) assert.ok(nativeMethods.some(method => method.name === name && method.signature === signature && (method.flags & 8) && !method.code), "JNI 方法被压缩改名或签名漂移：" + name);
  const sink = classes.find(type => type.name === SINK);
  assert.ok(sink?.methods.some(method => method.name === "emit" && method.signature === "(Ljava/lang/String;)V"), "Sink.emit 声明被删除或改名");
  const implementations = classes.filter(type => type.interfaces.includes(SINK));
  assert.ok(implementations.length, "缺少实际 Sink 实现");
  for (const type of implementations) assert.ok(type.methods.some(method => method.name === "emit" && method.signature === "(Ljava/lang/String;)V" && (method.flags & 1) && method.code), "Sink 实现回调被删除或改名：" + type.name);
  const library = apk.get("lib/arm64-v8a/libspool-iui.so")?.read();
  assert.ok(library, "缺少正式 IUI JNI 库");
  assert.deepEqual(names.filter(name => /^lib\/[^/]+\/libspool-iui\.so$/.test(name)), ["lib/arm64-v8a/libspool-iui.so"], "IUI 发布 ABI 漂移");
  const task = "strip" + variant[0].toUpperCase() + variant.slice(1) + "DebugSymbols";
  assert.ok(library.equals(readFileSync(join(ROOT, "build/android/gradle/app/intermediates/stripped_native_libs", variant, task, "out/lib/arm64-v8a/libspool-iui.so"))), "随包 JNI 与 Gradle strip 输出不符");
  return { variant, apkSHA256: hash(bytes), isolatedService: { exported: false, isolatedProcess: true, process: ":iui_native" }, assets, native: { sha256: hash(library), ...checkNativeElf(library) }, preservedJNIMethods: [...JNI.keys()], preservedSinkImplementations: implementations.map(type => type.name), legacyProbeIncluded: false };
}

if (import.meta.url === pathToFileURL(process.argv[1]).href) {
  const { values } = cli({ variant: { type: "string", default: "debug" }, apk: { type: "string" }, report: { type: "string" } });
  const apkPath = values.apk ?? join(ROOT, "build/android/gradle/app/outputs/apk", values.variant, values.variant === "release" ? "app-release-unsigned.apk" : "app-debug.apk");
  const report = checkPackage(apkPath, values.variant);
  if (values.report) writeJson(values.report, report);
  console.log(JSON.stringify(report, null, 2));
}
