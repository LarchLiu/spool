#!/usr/bin/env bun
// 为正式隔离服务构建固定源码摘要、NDK、ABI 与页对齐的 QuickJS JNI 库。
import { createHash } from "node:crypto";
import {
  existsSync,
  lstatSync,
  mkdtempSync,
  mkdirSync,
  readFileSync,
  readdirSync,
  realpathSync,
  rmSync,
  statSync,
  writeFileSync,
} from "node:fs";
import { dirname, join } from "node:path";
import { cli, command, ROOT, SDK } from "./common.mjs";
import { spawnSync } from "node:child_process";
import { requireRunTemp } from "../../tools/test-scratch.mjs";

const VERSION = "2026-06-04";
const ARCHIVE = `quickjs-${VERSION}.tar.xz`;
const SOURCE_URL = `https://bellard.org/quickjs/${ARCHIVE}`;
// 首次集成时从官方归档实测，未经过独立签名认证。
const SOURCE_SHA256 =
  "b376e839b322978313d929fd20663b11ba58b75df5a46c126dd19ea2fa70ad2a";
const NDK_VERSION = "29.0.14206865";
const ABI = "arm64-v8a";
const API = 26;
const OUTPUT = join(
  ROOT,
  "build/android/iui-native/jni/arm64-v8a/libspool-iui.so",
);

// --host-check 只在本次自有临时目录构建并运行 JNI，不发布主机库。
const { values: args } = cli({ "host-check": { type: "boolean" } });
const temporary = requireRunTemp();
const runRoot = realpathSync(process.env.SPOOL_RUN_ROOT);
const downloadDir = mkdtempSync(join(temporary, "iui-native-quickjs-archive."));
const sourceDir = mkdtempSync(join(temporary, "iui-native-quickjs-source."));
const buildDir = mkdtempSync(join(runRoot, "iui-native-build."));
const archivePath = join(downloadDir, ARCHIVE);
const hashFile = (path) =>
  createHash("sha256").update(readFileSync(path)).digest("hex");

try {
  command(
    "curl",
    [
      "--fail",
      "--location",
      "--silent",
      "--show-error",
      "--proto",
      "=https",
      "--proto-redir",
      "=https",
      SOURCE_URL,
      "--output",
      archivePath,
    ],
    { timeout: 120000 },
  );
  const actualHash = hashFile(archivePath);
  if (actualHash !== SOURCE_SHA256)
    throw new Error(`Unexpected QuickJS archive SHA-256: ${actualHash}`);

  command("xz", ["--test", archivePath], { timeout: 120000 });
  const entries = command("tar", ["--list", "--file", archivePath])
    .stdout.trim()
    .split("\n");
  const root = `quickjs-${VERSION}`;
  if (
    entries.length === 0 ||
    entries.some((entry) => {
      const parts = entry.replace(/\/$/, "").split("/");
      return (
        entry.startsWith("/") ||
        parts[0] !== root ||
        parts.some((part) => part === ".." || part === ".")
      );
    })
  )
    throw new Error("QuickJS archive contains an unexpected path");
  const verboseEntries = command("tar", [
    "--list",
    "--verbose",
    "--file",
    archivePath,
  ])
    .stdout.trim()
    .split("\n");
  if (verboseEntries.some((entry) => /^[lhpcbs]/.test(entry)))
    throw new Error("QuickJS archive contains a non-regular entry");
  command(
    "tar",
    [
      "--extract",
      "--file",
      archivePath,
      "--directory",
      sourceDir,
      "--no-same-owner",
    ],
    { timeout: 120000 },
  );

  const quickjs = join(sourceDir, root);
  const sourceStat = lstatSync(quickjs);
  if (!sourceStat.isDirectory() || sourceStat.isSymbolicLink())
    throw new Error("QuickJS source root is not a regular directory");
  if (readFileSync(join(quickjs, "VERSION"), "utf8").trim() !== VERSION)
    throw new Error("QuickJS source VERSION does not match the pinned archive");

  const ndk = process.env.ANDROID_NDK_HOME || join(SDK, "ndk", NDK_VERSION);
  const ndkRoot = realpathSync(ndk);
  if (!statSync(join(ndkRoot, "source.properties")).isFile())
    throw new Error(`Invalid Android NDK directory: ${ndkRoot}`);
  const properties = readFileSync(join(ndkRoot, "source.properties"), "utf8");
  if (
    !new RegExp(
      `Pkg\\.Revision\\s*=\\s*${NDK_VERSION.replaceAll(".", "\\.")}(?:\\s|$)`,
    ).test(properties)
  )
    throw new Error(`Expected Android NDK ${NDK_VERSION} at ${ndkRoot}`);
  const prebuiltRoot = join(ndkRoot, "toolchains/llvm/prebuilt");
  const hosts = readdirSync(prebuiltRoot);
  if (hosts.length !== 1)
    throw new Error("Expected one installed NDK host toolchain");
  const toolchain = join(prebuiltRoot, hosts[0]);
  const androidCompiler = join(
    toolchain,
    "bin",
    `aarch64-linux-android${API}-clang`,
  );
  if (!existsSync(androidCompiler))
    throw new Error(`Missing NDK compiler: ${androidCompiler}`);
  const nativeSource = join(ROOT, "android/app/src/main/cpp/iui-engine.c");
  const definitions = `-DCONFIG_VERSION="${VERSION}"`;
  const commonFlags = [
    "-std=gnu11",
    "-fwrapv",
    "-O2",
    "-fPIC",
    "-fvisibility=hidden",
    "-D_GNU_SOURCE",
    definitions,
    `-I${quickjs}`,
    `-ffile-prefix-map=${quickjs}=quickjs-${VERSION}`,
    `-ffile-prefix-map=${ROOT}=.`,
  ];
  const sources = [
    nativeSource,
    ...["quickjs.c", "dtoa.c", "libregexp.c", "libunicode.c", "cutils.c"].map(
      (file) => join(quickjs, file),
    ),
  ];
  const hostCheck = args["host-check"];
  if (hostCheck && !["darwin", "linux"].includes(process.platform))
    throw new Error("Host JNI check supports macOS and Linux only");
  const compiler = hostCheck ? "clang" : androidCompiler;
  const hostFlags = hostCheck ? [...(process.platform === "darwin" ? ["-D_DARWIN_C_SOURCE"] : []), `-I${buildDir}`] : [];
  if (hostCheck) {
    // NDK 的 JNI 声明与 VM 无关。只复制 JNI 头文件，不引入 Android libc
    // 头文件，确保主机编译器继续使用本机系统 SDK。
    writeFileSync(
      join(buildDir, "jni.h"),
      readFileSync(join(toolchain, "sysroot/usr/include/jni.h")),
    );
  }
  command(
    compiler,
    [
      ...commonFlags,
      ...hostFlags,
      "-Wall",
      "-Wextra",
      "-Werror",
      "-Wno-unused-parameter",
      "-fsyntax-only",
      nativeSource,
    ],
    { cwd: ROOT, stdio: "inherit" },
  );
  const builtLibrary = join(
    buildDir,
    hostCheck && process.platform === "darwin"
      ? "libspool-iui.dylib"
      : "libspool-iui.so",
  );
  const linkFlags = hostCheck
    ? process.platform === "darwin"
      ? ["-dynamiclib"]
      : ["-shared", "-pthread"]
    : ["-shared", "-Wl,--no-undefined", "-Wl,-soname,libspool-iui.so", "-Wl,-z,max-page-size=16384", "-Wl,-z,common-page-size=16384"];
  command(
    compiler,
    [
      ...commonFlags,
      ...hostFlags,
      ...linkFlags,
      ...sources,
      "-lm",
      "-o",
      builtLibrary,
    ],
    { cwd: ROOT, stdio: "inherit", timeout: 600000 },
  );

  if (hostCheck) {
    let javaHome = process.env.JAVA_HOME;
    if (!javaHome && process.platform === "darwin") {
      const detected = spawnSync("/usr/libexec/java_home", [], { encoding: "utf8" });
      if (detected.status === 0) javaHome = detected.stdout.trim();
      else if (existsSync("/Applications/Android Studio.app/Contents/jbr/Contents/Home"))
        javaHome = "/Applications/Android Studio.app/Contents/jbr/Contents/Home";
    }
    const javaTool = (name) => javaHome ? join(javaHome, "bin", name) : name;
    const javaSource = join(
      ROOT,
      "android/app/src/main/java/com/cloudgeek/spool/android/NativeIUIEngine.java",
    );
    const fixture = join(ROOT, "android/tools/fixtures/IUINativeHostCheck.java");
    command(
      javaTool("javac"),
      ["-d", buildDir, javaSource, fixture],
      {
        cwd: ROOT,
        stdio: "inherit",
      },
    );
    command(
      javaTool("java"),
      [
        "-Xcheck:jni",
        "-Xss4m",
        `-Djava.io.tmpdir=${buildDir}`,
        `-Dspool.iui.library=${builtLibrary}`,
        "-cp",
        buildDir,
        "com.cloudgeek.spool.android.IUINativeHostCheck",
        join(ROOT, "build/android/iui-native/assets/iui-native/runtime.js"),
      ],
      { cwd: ROOT, stdio: "inherit", timeout: 30000 },
    );
    console.log(
      `Host JNI check used QuickJS ${VERSION}; archive SHA-256 ${actualHash}`,
    );
  } else {
    const elf = command(join(toolchain, "bin/llvm-readelf"), ["--file-header", "--program-headers", "--wide", builtLibrary]).stdout;
    const loads = elf.split("\n").filter((line) => /^\s*LOAD\s/.test(line));
    if (!/Machine:\s*AArch64/.test(elf) || loads.length === 0 || loads.some((line) => Number.parseInt(line.trim().split(/\s+/).at(-1), 16) < 16384))
      throw new Error("IUI native library must be AArch64 with 16 KiB LOAD alignment");
    const symbols = command(join(toolchain, "bin/llvm-nm"), ["--dynamic", "--defined-only", builtLibrary]).stdout;
    const jni = symbols.split("\n").filter((line) => line.includes("Java_"));
    if (jni.length !== 7 || jni.some((line) => !line.includes("Java_com_cloudgeek_spool_android_NativeIUIEngine_")))
      throw new Error("Unexpected IUI native JNI export surface");
    // 仅在编译和 ELF 边界检查成功后发布，失败时保留上次输出。
    const license = readFileSync(join(quickjs, "LICENSE"), "utf8");
    if (!license.includes("Permission is hereby granted, free of charge")) throw new Error("Unexpected QuickJS license");
    const notices = join(ROOT, "build/android/iui-native/assets/iui-native");
    mkdirSync(notices, { recursive: true });
    writeFileSync(join(notices, "QuickJS-LICENSE.txt"), license);
    writeFileSync(join(notices, "QuickJS-SOURCE.txt"), `QuickJS ${VERSION}\nSource: ${SOURCE_URL}\nSHA-256: ${SOURCE_SHA256}\nNDK: ${NDK_VERSION}\nABI: ${ABI}; Android API: ${API}; LOAD alignment: 16384 bytes\n`);
    if (existsSync(OUTPUT)) readFileSync(OUTPUT);
    mkdirSync(dirname(OUTPUT), { recursive: true });
    writeFileSync(OUTPUT, readFileSync(builtLibrary));
    console.log(
      `QuickJS ${VERSION} (${SOURCE_URL}) SHA-256 ${actualHash}; built ${ABI} API ${API} with NDK ${NDK_VERSION}: ${OUTPUT}`,
    );
  }
} finally {
  rmSync(downloadDir, { recursive: true, force: true });
  rmSync(sourceDir, { recursive: true, force: true });
  rmSync(buildDir, { recursive: true, force: true });
}
