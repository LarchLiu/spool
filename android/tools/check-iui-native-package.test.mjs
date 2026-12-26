import assert from "node:assert/strict";
import test from "node:test";
import { checkNativeElf, dexDefinitions } from "./check-iui-native-package.mjs";

function elf() {
  const names = ["call", "close", "create", "evaluate", "initialize", "release", "retain"].map(name => "Java_com_cloudgeek_spool_android_NativeIUIEngine_" + name);
  const strings = Buffer.from("\0" + names.join("\0") + "\0");
  const data = Buffer.alloc(2048);
  Buffer.from([127, 69, 76, 70, 2, 1]).copy(data);
  data.writeUInt16LE(183, 18);
  data.writeBigUInt64LE(64n, 32);
  data.writeBigUInt64LE(128n, 40);
  data.writeUInt16LE(56, 54); data.writeUInt16LE(1, 56);
  data.writeUInt16LE(64, 58); data.writeUInt16LE(3, 60);
  data.writeUInt32LE(1, 64); data.writeBigUInt64LE(16384n, 112);
  // 第二段是动态符号表，第三段是字符串表。
  data.writeUInt32LE(11, 196);
  data.writeBigUInt64LE(320n, 216); data.writeBigUInt64LE(BigInt(names.length * 24), 224);
  data.writeUInt32LE(2, 232); data.writeBigUInt64LE(24n, 248);
  data.writeBigUInt64LE(512n, 280); strings.copy(data, 512);
  let nameOffset = 1;
  for (let i = 0; i < names.length; i++) {
    const at = 320 + 24 * i;
    data.writeUInt32LE(nameOffset, at); data[at + 4] = 0x12; data.writeUInt16LE(1, at + 6);
    nameOffset += names[i].length + 1;
  }
  return data;
}

test("检查动态 JNI 定义和 16 KiB LOAD，而不是只搜索符号字符串", () => {
  const bytes = elf();
  assert.equal(checkNativeElf(bytes).exports.length, 7);
  const noExport = Buffer.from(bytes); noExport.writeUInt16LE(0, 326);
  assert.throws(() => checkNativeElf(noExport), /导出面/);
  const hidden = Buffer.from(bytes); hidden[325] = 2;
  assert.throws(() => checkNativeElf(hidden), /导出面/);
  const smallPage = Buffer.from(bytes); smallPage.writeBigUInt64LE(4096n, 112);
  assert.throws(() => checkNativeElf(smallPage), /16 KiB/);
  const incongruent = Buffer.from(bytes); incongruent.writeBigUInt64LE(1n, 80);
  assert.throws(() => checkNativeElf(incongruent), /偏移与地址/);
});

function dex() {
  const bytes = Buffer.alloc(1024);
  bytes.write("dex\n035\0");
  const strings = ["LProbe;", "Ljava/lang/String;", "V", "emit", "evaluate"];
  bytes.writeUInt32LE(strings.length, 0x38); bytes.writeUInt32LE(0x70, 0x3c);
  let position = 320;
  for (let i = 0; i < strings.length; i++) {
    bytes.writeUInt32LE(position, 0x70 + 4 * i);
    bytes[position++] = strings[i].length;
    position += bytes.write(strings[i] + "\0", position);
  }
  bytes.writeUInt32LE(3, 0x40); bytes.writeUInt32LE(0x90, 0x44);
  for (let i = 0; i < 3; i++) bytes.writeUInt32LE(i, 0x90 + 4 * i);
  bytes.writeUInt32LE(2, 0x48); bytes.writeUInt32LE(0xa0, 0x4c);
  bytes.writeUInt32LE(2, 0xa4); bytes.writeUInt32LE(0x100, 0xa8);
  bytes.writeUInt32LE(1, 0xb0);
  bytes.writeUInt32LE(1, 0x100); bytes.writeUInt16LE(1, 0x104);
  bytes.writeUInt32LE(2, 0x58); bytes.writeUInt32LE(0xc0, 0x5c);
  bytes.writeUInt32LE(3, 0xc4);
  bytes.writeUInt16LE(1, 0xca); bytes.writeUInt32LE(4, 0xcc);
  bytes.writeUInt32LE(1, 0x60); bytes.writeUInt32LE(0xd0, 0x64);
  bytes.writeUInt32LE(0x110, 0xdc); bytes.writeUInt32LE(0x120, 0xe8);
  bytes.writeUInt32LE(1, 0x110); bytes.writeUInt16LE(0, 0x114);
  // 两个字段、一个 direct native 和一个 virtual 实现；method 索引在两组中分别累计。
  Buffer.from([1, 1, 1, 1, 0, 1, 0, 1, 1, 0x88, 2, 0, 0, 1, 0xa0, 4]).copy(bytes, 0x120);
  return bytes;
}

test("DEX 检查读取类、接口、实际方法定义和完整签名", () => {
  const [type] = dexDefinitions(dex());
  assert.equal(type.name, "LProbe;");
  assert.deepEqual(type.interfaces, ["LProbe;"]);
  assert.deepEqual(type.methods.map(({ name, signature, flags, code }) => ({ name, signature, flags, code })), [
    { name: "evaluate", signature: "()Ljava/lang/String;", flags: 0x108, code: 0 },
    { name: "emit", signature: "(Ljava/lang/String;)V", flags: 1, code: 0x220 },
  ]);
});

test("DEX 未定义方法不能凭引用通过，畸形输入明确失败", () => {
  const bytes = dex(); bytes.writeUInt32LE(0, 0xe8);
  assert.deepEqual(dexDefinitions(bytes)[0].methods, []);
  assert.throws(() => dexDefinitions(Buffer.alloc(112)), /DEX/);
});
