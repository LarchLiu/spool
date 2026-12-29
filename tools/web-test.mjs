#!/usr/bin/env bun
// Partition default Web tests so visual presentation suites stay local while
// explicit WEB_TESTS selections always run unfiltered.
import { spawn } from "node:child_process";
import { readdirSync } from "node:fs";
import { constants } from "node:os";
import { join, resolve } from "node:path";
import { fileURLToPath } from "node:url";

export const LOCAL_VISUAL_TESTS = Object.freeze([
  "./test/appearance-dynamic.browser.test.mjs",
  "./test/appearance-exit.browser.test.mjs",
  "./test/chat-presentation-regressions.browser.test.mjs",
  "./test/chat-presentation.browser.test.mjs",
  "./test/chrome-presentation.browser.test.mjs",
  "./test/custom-select.browser.test.mjs",
  "./test/derived-presentation.browser.test.mjs",
  "./test/document-presentation.browser.test.mjs",
  "./test/domain-presentation.browser.test.mjs",
  "./test/palette-presentation.browser.test.mjs",
  "./test/personalization-accessibility.browser.test.mjs",
  "./test/personalization-settings.browser.test.mjs",
  "./test/theme-editor.browser.test.mjs",
  "./test/theme-palette.browser.test.mjs",
  "./test/typography-calibration.browser.test.mjs",
  "./test/typography-dynamic.browser.test.mjs",
  "./test/typography-preview.browser.test.mjs",
  "./test/typography-preview.test.mjs",
]);

const visualSet = new Set(LOCAL_VISUAL_TESTS);
const defaultWebDir = fileURLToPath(new URL("../web", import.meta.url));
const exitStatus = (code, signal) => code ?? (signal ? 128 + constants.signals[signal] : 1);

function normalizeTarget(target) {
  const clean = target.replace(/\\/g, "/").replace(/\/+$/, "");
  if (clean === "." || clean === "./test" || clean === "test") return clean;
  return clean.startsWith("./") ? clean : `./${clean}`;
}

export function resolveWebTests(mode, targets = [], { webDir = defaultWebDir } = {}) {
  if (!["ci", "visual"].includes(mode)) {
    throw new Error(`Unknown web test mode: ${mode ?? "(missing)"}`);
  }
  const normalized = targets.map(normalizeTarget).filter(Boolean);
  const isDefaultScope = normalized.length === 0 || (normalized.length === 1 && (normalized[0] === "./test" || normalized[0] === "test"));

  if (!isDefaultScope) {
    // Bun accepts path patterns and CLI flags here. Preserve argv so options
    // such as --test-name-pattern and their values do not become file paths.
    return { files: [...targets], skippedVisual: 0 };
  }
  if (mode === "visual") {
    return { files: [...LOCAL_VISUAL_TESTS], skippedVisual: 0 };
  }

  const allTests = readdirSync(join(webDir, "test"), { withFileTypes: true })
    .filter((entry) => entry.isFile() && entry.name.endsWith(".test.mjs"))
    .map((entry) => `./test/${entry.name}`)
    .sort();
  const files = allTests.filter((file) => !visualSet.has(file));
  const skippedVisual = allTests.length - files.length;
  return { files, skippedVisual };
}

async function run(mode, targets) {
  if (!["ci", "visual"].includes(mode)) {
    console.error("Usage: bun tools/web-test.mjs <ci|visual> [test paths relative to web/]");
    return 2;
  }
  const { files, skippedVisual } = resolveWebTests(mode, targets, { webDir: resolve(process.cwd()) });
  if (files.length === 0) {
    console.error(`No web test files selected for mode: ${mode}`);
    return 1;
  }
  if (skippedVisual > 0) {
    console.log(`[web-test] Skipping ${skippedVisual} local visual test files (run make test-web-visual to include them).`);
  }
  const jobs = process.env.WEB_TEST_JOBS || "2";
  const child = spawn(process.execPath, ["test", `--parallel=${jobs}`, ...files], { stdio: "inherit" });
  const handlers = ["SIGINT", "SIGTERM"].map((signal) => {
    const handler = () => child.kill(signal);
    process.on(signal, handler);
    return [signal, handler];
  });
  try {
    return await new Promise((resolveExit) => {
      child.once("error", (error) => {
        console.error(error.message);
        resolveExit(1);
      });
      child.once("close", (code, signal) => resolveExit(exitStatus(code, signal)));
    });
  } finally {
    for (const [signal, handler] of handlers) process.removeListener(signal, handler);
  }
}

if (import.meta.main) {
  const [mode, ...targets] = process.argv.slice(2);
  process.exitCode = await run(mode, targets);
}
