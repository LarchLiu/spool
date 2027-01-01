import assert from "node:assert/strict";
import test from "node:test";
import { mkdir, rm } from "node:fs/promises";
import { fileURLToPath } from "node:url";
import { chromium } from "playwright";
import { createTestViteServer } from "./vite-fixture.mjs";
import { createScratch } from "../../tools/test-scratch.mjs";
import { contrastRatio } from "../src/palette-color.ts";
import { assertThinScrollbars } from "./scrollbar-assertions.mjs";

const chrome = process.env.CHROME_BIN;
const options = { skip: !chrome, timeout: 120000 };
const artifacts = fileURLToPath(
  new URL("../../build/artifacts/web-p3-chrome/", import.meta.url),
);
const modes = [
  ["small", 13, 12, 11, 14, 24],
  ["normal", 14, 13, 12, 15, 26],
  ["large", 16, 15, 13, 18, 29],
];
const settle = (page) =>
  page.evaluate(
    () =>
      new Promise((resolve) =>
        requestAnimationFrame(() =>
          requestAnimationFrame(() => requestAnimationFrame(resolve)),
        ),
      ),
  );
// Only the read-only module server is shared; every test owns its browser state.
const server = chrome ? await createTestViteServer(test, {
  root: fileURLToPath(new URL("..", import.meta.url)),
  configFile: false,
  appType: "custom",
  logLevel: "error",
  esbuild: { jsx: "automatic" },
  plugins: [
    {
      name: "chrome-presentation-fixture",
      configureServer(server) {
        server.middlewares.use((req, res, next) => {
          const path = new URL(req.url || "/", "http://127.0.0.1").pathname;
          if (path === "/fixture.wav") {
            const wav = Buffer.alloc(44 + 16000 * 2 * 60);
            wav.write("RIFF", 0);
            wav.writeUInt32LE(wav.length - 8, 4);
            wav.write("WAVEfmt ", 8);
            wav.writeUInt32LE(16, 16);
            wav.writeUInt16LE(1, 20);
            wav.writeUInt16LE(1, 22);
            wav.writeUInt32LE(16000, 24);
            wav.writeUInt32LE(32000, 28);
            wav.writeUInt16LE(2, 32);
            wav.writeUInt16LE(16, 34);
            wav.write("data", 36);
            wav.writeUInt32LE(wav.length - 44, 40);
            res.setHeader("Content-Type", "audio/wav");
            res.end(wav);
            return;
          }
          if (path === "/fixture-remote") {
            res.setHeader("Content-Type", "text/html");
            res.end(
              '<!doctype html><h1 style="font-size:17px;font-family:serif">Opaque remote original</h1>',
            );
            return;
          }
          if (path !== "/chrome-fixture") return next();
          res.setHeader("Content-Type", "text/html");
          res.end(
            '<!doctype html><html><head><meta name="viewport" content="width=device-width,initial-scale=1"></head><body><div id="root"></div><script type="module" src="/test/chrome-presentation-fixture.tsx"></script></body></html>',
          );
        });
      },
    },
  ],
  optimizeDeps: {
    include: [
      "react",
      "react-dom",
      "react-dom/client",
      "react/jsx-runtime",
      "@lezer/javascript",
    ],
  },
  server: {
    host: "127.0.0.1",
    port: 0,
    watch: null,
    hmr: false,
    fs: { allow: [fileURLToPath(new URL("../..", import.meta.url))] },
  },
}) : null;
if (server) await server.listen();

async function start(t, domain, params = {}, launchOptions = {}) {
  const profile = await createScratch("chrome-presentation-profile");
  let context;
  try {
    context = await chromium.launchPersistentContext(profile, {
      executablePath: chrome,
      headless: true,
      viewport: { width: 1280, height: 920 },
      locale: "en-US",
      ...launchOptions,
    });
  } catch (error) {
    await rm(profile, { recursive: true, force: true });
    throw error;
  }
  t.after(async () => {
    try {
      await context.close();
    } finally {
      await rm(profile, { recursive: true, force: true });
    }
  });
  const page = await context.newPage();
  page.setDefaultTimeout(10000);
  const errors = [],
    external = [],
    remote = [];
  page.on("pageerror", (error) => errors.push(error.message));
  page.on("request", (request) => {
    const url = new URL(request.url());
    if (
      !/^(127\.0\.0\.1|localhost)$/.test(url.hostname) &&
      !["data:", "blob:"].includes(url.protocol)
    )
      external.push(request.url());
    if (url.pathname === "/fixture-remote") remote.push(request.url());
  });
  await page.addInitScript(() => {
    const AudioOriginal = window.Audio;
    window.fixtureAudio = [];
    window.Audio = new Proxy(AudioOriginal, {
      construct(target, args) {
        const audio = Reflect.construct(target, args);
        window.fixtureAudio.push(audio);
        return audio;
      },
    });
  });
  const origin = server.resolvedUrls.local[0];
  await page.goto(
    origin + "chrome-fixture?" + new URLSearchParams({ domain, ...params }),
  );
  await page.waitForFunction(() => !!window.chromeFixture);
  await settle(page);
  return { page, context, origin, errors, external, remote };
}
test(
  "无障碍外框：默认关闭，通过正式设置开启和关闭后立即更新选中与键盘描边",
  options,
  async (t) => {
    const { page, errors, external } = await start(t, "settings");
    await page.locator(".side-foot").getByRole("button", { name: "Settings", exact: true }).click();
    const dialog = page.locator(".appearance-dialog");
    await dialog.waitFor();
    await page.locator(".personalization-settings summary").filter({ hasText: "Accessibility display" }).click();
    const selected = page.locator('.theme-options button[aria-pressed="true"]');
    const screenshots = fileURLToPath(new URL("../../build/artifacts/accessibility-outlines/", import.meta.url));
    await mkdir(screenshots, { recursive: true });
    for (const mode of ["light", "dark"]) {
      await theme(page, mode);
      const geometry = await selected.evaluate(node => {
        window.selectedOutlineNode = node;
        const rect = node.getBoundingClientRect();
        return { width: rect.width, height: rect.height };
      });
      for (const state of ["initial", "on", "off"]) {
        if (state !== "initial") {
          await page.getByRole("button", { name: "Increased contrast", exact: true }).click();
          await page.getByRole("option", { name: state === "on" ? "More contrast" : "Follow system", exact: true }).click();
        }
        const enabled = state === "on";
        await page.waitForFunction(enabled => document.documentElement.dataset.appearanceContrast === (enabled ? "more" : "system"), enabled);
        await page.keyboard.press("Tab");
        await selected.focus();
        const result = await selected.evaluate(node => {
          const style = getComputedStyle(node), rect = node.getBoundingClientRect();
          return {
            same: node === window.selectedOutlineNode,
            active: node === document.activeElement,
            keyboard: node.matches(":focus-visible"),
            outline: style.outlineStyle,
            outlineWidth: parseFloat(style.outlineWidth),
            border: style.borderTopColor,
            ordinaryBorder: getComputedStyle(node.parentElement.querySelector('button[aria-pressed="false"]')).borderTopColor,
            checked: !!node.querySelector(".selected-check"),
            width: rect.width, height: rect.height,
          };
        });
        assert.deepEqual([result.same, result.active, result.keyboard, result.checked], [true, true, true, true]);
        assert.equal(result.outline, enabled ? "solid" : "none");
        assert.equal(result.outlineWidth, enabled ? 2 : 0);
        assert.notEqual(result.border, "rgba(0, 0, 0, 0)", "组件自身细边框始终保留");
        assert.equal(result.border === result.ordinaryBorder, !enabled, "仅选中强调色与键盘外圈同时受控");
        assert.deepEqual({ width: result.width, height: result.height }, geometry, "开关不改变控件几何或重建节点");
        await page.screenshot({ path: screenshots + `${mode}-${state}.png` });
      }
    }
    await page.emulateMedia({ forcedColors: "active" });
    await selected.focus();
    assert.equal(await selected.evaluate(node => getComputedStyle(node).outlineStyle), "solid", "系统强制无障碍显示仍优先");
    await page.emulateMedia({ forcedColors: "none" });
    await domain(page, "group");
    const member = page.locator(".people-group-members label").first();
    await member.locator('input[type="checkbox"]').check();
    await member.evaluate(node => { window.outlineMemberNode = node; });
    for (const contrast of ["system", "more", "system"]) {
      await change(page, "normal", { accessibility: { contrast } });
      assert.equal(await member.evaluate(node => getComputedStyle(node).borderTopColor === "rgba(0, 0, 0, 0)"), contrast === "system");
      assert.equal(await member.evaluate(node => node === window.outlineMemberNode), true);
      assert.equal(await member.locator('input[type="checkbox"]').isChecked(), true);
    }
    assert.deepEqual(errors, []);
    assert.deepEqual(external, []);
  },
);

test(
  "滚动条：侧栏与文件预览统一细条、亮暗配色和圆角，不影响滚动与主题控件",
  options,
  async (t) => {
    const { page, errors, external } = await start(t, "git", {}, {
      // Headless 默认隐藏滚动条；本用例必须渲染真实条形供截图复核。
      ignoreDefaultArgs: ["--hide-scrollbars"],
    });
    await page.locator(".git-file-row").first().click();
    await page.locator(".git-diff-line code").first().waitFor();
    const preview = page.locator(".file-preview-scroll");
    const scroll = await preview.evaluate((node) => {
      node.scrollTop = 160;
      node.scrollLeft = 80;
      window.scrollbarPreview = node;
      return { top: node.scrollTop, left: node.scrollLeft };
    });
    assert.ok(scroll.top > 0 && scroll.left > 0, "真实文件预览必须能双轴滚动");
    const screenshotPath = fileURLToPath(
      new URL("../../build/artifacts/web-scrollbar-style/", import.meta.url),
    );
    await mkdir(screenshotPath, { recursive: true });
    const variants = {
      light: { thumb: "rgb(218, 221, 211)", track: "rgba(0, 0, 0, 0)" },
      dark: { thumb: "rgb(65, 66, 61)", track: "rgba(0, 0, 0, 0)" },
    };
    for (const [mode, expected] of Object.entries(variants)) {
      await theme(page, mode);
      for (const style of ["spool", "paper", "mist", "forest", "graphite", "custom"]) {
        await change(page, "normal", { palette: {
          theme_style: style,
          ...(style === "custom" ? { custom_colors: {
            base: "spool",
            light: { border: "#767676" },
            dark: { border: "#aaaaaa" },
          } } : {}),
        } });
        const result = await preview.evaluate((node) => {
          const bar = getComputedStyle(node, "::-webkit-scrollbar");
          const thumb = getComputedStyle(node, "::-webkit-scrollbar-thumb");
          const track = getComputedStyle(node, "::-webkit-scrollbar-track");
          const corner = getComputedStyle(node, "::-webkit-scrollbar-corner");
          return {
            width: bar.width, height: bar.height,
            thumb: thumb.backgroundColor, track: track.backgroundColor,
            corner: corner.backgroundColor, radius: thumb.borderRadius,
            border: thumb.borderTopWidth,
            clip: thumb.backgroundClip, top: node.scrollTop, left: node.scrollLeft,
            sameNode: node === window.scrollbarPreview,
          };
        });
        assert.deepEqual(result, {
          width: "6px", height: "6px", thumb: expected.thumb,
          track: expected.track, corner: expected.track, radius: "3px",
          border: "0px", clip: "border-box",
          ...scroll, sameNode: true,
        }, `${mode}/${style}`);
        if (style === "custom") {
          assert.equal(await page.evaluate(() =>
            getComputedStyle(document.documentElement).getPropertyValue("--border-strong").trim(),
          ), mode === "light" ? "#767676" : "#AAAAAA", "控件仍使用自定义主题边框色");
        }
      }
      await preview.hover();
      await page.screenshot({ path: screenshotPath + `file-preview-${mode}.png` });
    }
    await domain(page, "settings");
    // 生产侧栏会限制近期会话数量；用短视口制造真实溢出，不增加虚构菜单行。
    await page.setViewportSize({ width: 1280, height: 520 });
    await settle(page);
    const sidebar = page.locator(".sidebar-scroll");
    assert.ok(await sidebar.evaluate(node => node.scrollHeight > node.clientHeight));
    for (const [mode, expected] of Object.entries(variants)) {
      await theme(page, mode);
      for (const style of ["spool", "paper", "mist", "forest", "graphite"]) {
        await change(page, "normal", { palette: { theme_style: style } });
        assert.deepEqual(await sidebar.evaluate(node => {
          const computed = getComputedStyle(node);
          return { width: computed.scrollbarWidth, color: computed.scrollbarColor };
        }), { width: "thin", color: `${expected.thumb} rgba(0, 0, 0, 0)` }, `${mode}/${style}`);
      }
      await sidebar.evaluate(node => { node.scrollTop = 0; });
      await sidebar.hover();
      await page.mouse.wheel(0, 200);
      await page.waitForFunction(() => document.querySelector(".sidebar-scroll").scrollTop > 0);
      await page.screenshot({ path: screenshotPath + `sidebar-${mode}.png` });
    }
    await page.emulateMedia({ forcedColors: "active" });
    assert.equal(await sidebar.evaluate(node => getComputedStyle(node).scrollbarColor), "auto", "强制色交给系统显示滚动条");
    assert.deepEqual(errors, []);
    assert.deepEqual(external, []);
  },
);

test(
  "统一滚动条：Wiki、问答、设置弹窗与代码滚动区域保持细条且不暴露隐藏标签栏",
  options,
  async (t) => {
    const { page, errors, external } = await start(t, "wiki", {}, { ignoreDefaultArgs: ["--hide-scrollbars"] });
    const screenshots = fileURLToPath(new URL("../../build/artifacts/unified-scrollbars/", import.meta.url));
    await mkdir(screenshots, { recursive: true });
    for (const name of ["wiki", "question", "git", "settings"]) {
      await domain(page, name);
      if (name === "wiki") await page.locator(".wiki-article p").first().waitFor();
      if (name === "question") await page.locator(".wiki-question-message.assistant p").first().waitFor();
      if (name === "git") {
        await page.locator(".git-file-row").first().click();
        await page.locator(".git-diff-line code").first().waitFor();
      }
      if (name === "settings") await page.locator(".side-foot").getByRole("button", { name: "Settings", exact: true }).click();
      await page.setViewportSize({ width: 900, height: 520 });
      for (const mode of ["light", "dark"]) {
        await theme(page, mode);
        await assertThinScrollbars(page, mode);
        const scroller = page.locator({ wiki: ".wiki-reading-scroll", question: ".wiki-question-log", git: ".file-preview-scroll", settings: ".appearance-dialog" }[name]);
        await scroller.evaluate(node => { node.scrollTop = 120; });
        assert.ok(await scroller.evaluate(node => node.scrollTop > 0), `${name} 仍可正常滚动`);
        await scroller.hover();
        await page.screenshot({ path: screenshots + `${name}-${mode}.png` });
      }
      assert.equal(await page.locator(".segmented-tabs-viewport").evaluateAll(nodes => nodes.every(node => getComputedStyle(node).scrollbarWidth === "none")), true, "隐藏标签栏仍保持隐藏");
      if (name === "settings") await page.keyboard.press("Escape");
    }
    assert.deepEqual(errors, []);
    assert.deepEqual(external, []);
  },
);

test(
  "输入框边界：普通文本字段采用弹窗柔和细边框，Git 暂存复选框仍独立校准",
  options,
  async (t) => {
    const { page, errors, external } = await start(t, "approval");
    await mkdir(artifacts, { recursive: true });
    for (const [name, selector] of [
      ["approval", '.approval-field textarea, .approval-field input:not([type="checkbox"]):not([type="hidden"])'],
      ["layout", ".file-sidebar-search"],
      ["wiki", ".wiki-search"],
      ["login", ".login-panel input"],
      ["group", ".people-group-name input"],
      ["direct", ".direct-message-composer textarea"],
      ["web", ".web-panel-address input"],
      ["git", ".git-stage-box"],
    ]) {
      await domain(page, name);
      if (name === "layout") await page.getByRole("button", { name: "Search files", exact: true }).click();
      const fields = page.locator(selector);
      await fields.first().waitFor();
      assert.ok(await fields.count() > 0);
      for (const mode of ["light", "dark"]) {
        await theme(page, mode);
        for (const [style, contrast] of [
          ["spool", "system"], ["paper", "system"], ["mist", "system"],
          ["forest", "system"], ["graphite", "system"], ["spool", "more"], ["custom", "system"],
        ]) {
          await change(page, "normal", { palette: { theme_style: style,
            ...(style === "custom" ? { custom_colors: { base: "spool", light: { border: "#767676" }, dark: { border: "#aaaaaa" } } } : {}),
          }, accessibility: { contrast } });
          const borders = await fields.evaluateAll(nodes => nodes.map(node => {
            const computed = getComputedStyle(node);
            const probe = document.createElement("span");
            probe.style.color = "var(--border-strong)"; node.parentElement.append(probe);
            const frame = getComputedStyle(probe).color; probe.remove();
            return { border: computed.borderTopColor, background: computed.backgroundColor,
              width: computed.borderTopWidth, style: computed.borderTopStyle, frame };
          }));
          const hex = color => "#" + color.match(/\d+/g).slice(0, 3).map(channel => Number(channel).toString(16).padStart(2, "0")).join("");
          for (const { border, background, width, style: kind, frame } of borders) {
            assert.deepEqual([width, kind], ["1px", "solid"]);
            if (name === "git") assert.ok(contrastRatio(hex(border), hex(background)) >= 3, `${name}/${mode}/${style}: ${border}/${background}`);
            else assert.equal(border, frame, `${name}/${mode}/${style} 基础边框与模型、权限弹窗共用颜色`);
          }
          if (style === "spool" && contrast === "system" && ["approval", "login"].includes(name))
            await page.screenshot({ path: artifacts + `ordinary-input-${name}-${mode}.png` });
        }
      }
    }
    assert.deepEqual(errors, []);
    assert.deepEqual(external, []);
  },
);

test(
  "输入框主动作：发送、停止和录音在深色模式下为白色，明暗模式禁用灰色一致且可立即恢复",
  options,
  async (t) => {
    const { page, errors, external } = await start(t, "composer-actions");
    const actions = page.locator(".send");
    const disabledColor = "rgb(187, 187, 184)";
    assert.equal(await actions.count(), 6);
    const screenshotPath = fileURLToPath(new URL("../../build/artifacts/composer-action-icons/", import.meta.url));
    await mkdir(screenshotPath, { recursive: true });
    for (const mode of ["dark", "light", "dark"]) {
      await theme(page, mode);
      for (const style of ["spool", "paper", "mist", "forest", "graphite", "custom"]) {
        await change(page, "normal", { palette: {
          theme_style: style,
          ...(style === "custom" ? { custom_colors: {
            base: "spool", light: { accent: "#346644" }, dark: { background: "#000000", accent: "#FFFFFF" },
          } } : {}),
        } });
        await page.mouse.move(1200, 900);
        const result = await actions.evaluateAll((nodes) => nodes.map(node => {
          const computed = getComputedStyle(node), svg = getComputedStyle(node.querySelector("svg"));
          // 用浏览器解析主题颜色，避免 #RRGGBB 与 rgb() 序列化差异影响断言。
          const paletteColor = (name) => {
            const probe = document.createElement("span");
            probe.style.color = `var(${name})`; node.append(probe);
            const value = getComputedStyle(probe).color; probe.remove(); return value;
          };
          return {
            state: node.closest("[data-composer-action]").dataset.composerAction,
            color: computed.color, stroke: svg.stroke, fill: svg.fill,
            background: computed.backgroundColor, opacity: computed.opacity,
            disabled: node.disabled, busy: node.getAttribute("aria-busy"),
            foreground: paletteColor("--color-on-primary"),
            expectedBackground: paletteColor(node.disabled ? "--control-border-strong" : "--color-primary"),
            otherColor: getComputedStyle(node.closest("form").querySelector(".icon")).color,
            expectedOtherColor: paletteColor("--muted"),
          };
        }));
        for (const item of result) {
          const expected = item.disabled ? disabledColor : mode === "dark" ? "rgb(255, 255, 255)" : item.foreground;
          if (!item.disabled && mode === "light") {
            const hex = color => "#" + color.match(/\d+/g).slice(0, 3).map(channel => Number(channel).toString(16).padStart(2, "0")).join("");
            assert.ok(contrastRatio(hex(item.color), hex(item.background)) >= 3, `${mode}/${style}/${item.state} 图标与背景保持对比度`);
          }
          assert.equal(item.color, expected, `${mode}/${style}/${item.state}`);
          assert.equal(item.stroke, expected, `${item.state} 描边继承按钮前景`);
          if (item.state === "stop") assert.equal(item.fill, expected, "停止方块填充也必须继承主动作前景");
          assert.equal(item.background, item.expectedBackground, "背景仍跟随当前主题和禁用状态");
          assert.equal(item.opacity, "1");
          assert.equal(item.disabled, item.state === "stopping");
          assert.equal(item.busy, item.state === "stopping" ? "true" : null);
          assert.equal(item.otherColor, item.expectedOtherColor, "其他输入区图标不强制改白");
        }
        const send = page.getByRole("button", { name: "Send message", exact: true });
        await send.hover();
        assert.equal(await send.evaluate(node => {
          const computed = getComputedStyle(node);
          const probe = document.createElement("span");
          probe.style.backgroundColor = "var(--color-primary-hover)";
          probe.style.color = document.documentElement.dataset.theme === "dark" ? "#fff" : "var(--color-on-primary)";
          node.append(probe);
          const expected = getComputedStyle(probe); const background = expected.backgroundColor, color = expected.color;
          probe.remove();
          return computed.backgroundColor === background && computed.color === color && getComputedStyle(node.querySelector("svg")).stroke === color;
        }), true, "hover 仍使用主题背景反馈且不改变图标颜色");
        if (style === "spool") await page.screenshot({ path: screenshotPath + `${mode}.png` });
      }
      await page.evaluate(() => {
        window.composerActionNodes = [...document.querySelectorAll(".send")];
        window.chromeFixture.disableActions(true);
      });
      await settle(page);
      assert.deepEqual(await actions.evaluateAll((nodes, expected) => nodes.map((node, index) => {
        const style = getComputedStyle(node), icon = getComputedStyle(node.querySelector("svg"));
        const stopping = node.closest("[data-composer-action]").dataset.composerAction === "stop";
        return node === window.composerActionNodes[index] && node.disabled &&
          style.color === expected && icon.stroke === expected && (!stopping || icon.fill === expected);
      }), disabledColor), Array(6).fill(true), "所有主动作禁用后使用相同灰色，停止图标填充一致且不重建按钮节点");
      await page.screenshot({ path: screenshotPath + `${mode}-disabled.png` });
      await page.evaluate(() => window.chromeFixture.disableActions(false));
      await settle(page);
      assert.deepEqual(await actions.evaluateAll(nodes => nodes.map((node, index) => {
        const probe = document.createElement("span");
        probe.style.color = document.documentElement.dataset.theme === "dark" ? "#fff" : "var(--color-on-primary)";
        node.append(probe);
        const foreground = getComputedStyle(probe).color; probe.remove();
        const state = node.closest("[data-composer-action]").dataset.composerAction;
        const enabled = state !== "stopping";
        return node === window.composerActionNodes[index] && node.disabled === !enabled &&
          (!enabled || getComputedStyle(node).color === foreground);
      })), Array(6).fill(true), "恢复可用状态时立即恢复深色白色或浅色主题前景");
    }
    await page.emulateMedia({ colorScheme: "dark" });
    await settle(page);
    await page.evaluate(() => { delete document.documentElement.dataset.theme; });
    assert.deepEqual(await actions.evaluateAll(nodes => nodes.filter(node => !node.disabled).map(node =>
      [getComputedStyle(node).color, getComputedStyle(node.querySelector("svg")).stroke])),
      Array.from({ length: 5 }, () => ["rgb(255, 255, 255)", "rgb(255, 255, 255)"]), "跟随系统暗色的首屏图标也为白色");
    await page.getByRole("button", { name: "Send message", exact: true }).click();
    await page.getByRole("button", { name: "Stop response", exact: true }).click();
    assert.deepEqual(await page.evaluate(() => window.chromeFixture.operations), ["send", "stop"]);
    await page.emulateMedia({ forcedColors: "active" });
    assert.equal(await actions.first().evaluate(node => getComputedStyle(node).forcedColorAdjust), "auto");
    assert.deepEqual(errors, []);
    assert.deepEqual(external, []);
  },
);

test(
  "普通外框：设置、头像、群选择和私聊采用与权限弹窗一致的柔和边界",
  options,
  async (t) => {
    const { page, errors, external } = await start(t, "settings");
    const themes = [
      ["spool", "rgb(218, 221, 211)", "rgb(65, 66, 61)"],
      ["paper", "rgb(214, 200, 178)", "rgb(81, 69, 53)"],
      ["mist", "rgb(200, 214, 224)", "rgb(58, 80, 97)"],
      ["forest", "rgb(200, 216, 190)", "rgb(64, 86, 58)"],
      ["graphite", "rgb(209, 209, 209)", "rgb(69, 69, 69)"],
    ];
    for (const [name, selector] of [
      ["settings", ".appearance-dialog"], ["avatar", ".avatar-dialog"],
      ["group", ".people-group-picker"], ["direct", ".direct-message-panel"],
    ]) {
      await domain(page, name);
      if (name === "settings") await page.locator(".side-foot").getByRole("button", { name: "Settings", exact: true }).click();
      const surface = page.locator(selector);
      await surface.waitFor();
      const original = await surface.evaluate(node => {
        window.borderSurface = node;
        const computed = getComputedStyle(node);
        return { radius: computed.borderRadius, width: node.getBoundingClientRect().width };
      });
      for (const [mode, index] of [["light", 1], ["dark", 2]]) {
        await theme(page, mode);
        for (const entry of themes) {
          await change(page, "normal", { palette: { theme_style: entry[0] } });
          assert.deepEqual(await surface.evaluate(node => {
            const computed = getComputedStyle(node);
            return {
              same: node === window.borderSurface,
              colors: ["Top", "Right", "Bottom", "Left"].map(side => computed[`border${side}Color`]),
              widths: ["Top", "Right", "Bottom", "Left"].map(side => computed[`border${side}Width`]),
              style: computed.borderTopStyle, radius: computed.borderRadius,
              width: node.getBoundingClientRect().width,
            };
          }), { same: true, colors: Array(4).fill(entry[index]), widths: Array(4).fill("1px"), style: "solid", ...original }, `${name}/${mode}/${entry[0]}`);
        }
      }
    }
    assert.deepEqual(errors, []);
    assert.deepEqual(external, []);
  },
);

test(
  "Web 侧栏统一设置：单个滑杆入口保留外观、语言与当前账户设置",
  options,
  async t => {
    const {page, origin, errors, external} = await start(t, "settings");
    const footer = page.locator(".side-foot");
    const trigger = footer.getByRole("button", {name: "Settings", exact: true});
    assert.equal(await trigger.count(), 1);
    assert.equal(await footer.getByRole("button", {name: "Server settings", exact: true}).count(), 0);
    assert.equal(await footer.getByRole("button", {name: "Appearance and language", exact: true}).count(), 0);
    assert.equal(await trigger.locator("svg.lucide-settings2").count(), 1);
    await trigger.click();
    const dialog = page.getByRole("dialog", {name: "Settings", exact: true});
    await dialog.waitFor();
    assert.equal(await page.locator("dialog[open]").count(), 1);
    assert.equal(await dialog.getByRole("button", {name: "Language", exact: true}).count(), 1);
    assert.equal(await dialog.locator('[data-personalization-field="text_size"]').count(), 1);
    const appearanceTab = dialog.getByRole("tab", {name: "Appearance and language", exact: true});
    const delegationTab = dialog.getByRole("tab", {name: "Delegation and approvals", exact: true});
    const appearancePanel = dialog.getByRole("tabpanel", {name: "Appearance and language", exact: true});
    assert.equal(await appearanceTab.getAttribute("aria-selected"), "true");
    assert.equal(await dialog.getByRole("switch").count(), 0);
    assert.deepEqual(await page.evaluate(() => window.chromeFixture.requests.filter(request => request.includes("delegation-preferences"))), []);
    await appearanceTab.focus();
    await page.keyboard.press("Tab");
    assert.equal(await appearancePanel.evaluate(node => node === document.activeElement), true);
    await appearanceTab.focus();
    await page.keyboard.press("ArrowRight");
    assert.equal(await delegationTab.getAttribute("aria-selected"), "true");
    assert.equal(await delegationTab.evaluate(node => node === document.activeElement), true);
    assert.equal(await appearancePanel.count(), 0);
    const server = dialog.getByRole("tabpanel", {name: "Delegation and approvals", exact: true});
    assert.match(await server.textContent(), /Synthetic server · Person/);
    const toggle = server.getByRole("switch").first();
    await toggle.waitFor();
    assert.equal(await toggle.getAttribute("aria-checked"), "false");
    await toggle.click();
    await page.waitForFunction(() => document.querySelector('.delegation-preferences [role="switch"]')?.getAttribute("aria-checked") === "true");
    assert.deepEqual(await page.evaluate(() => window.chromeFixture.requests.filter(request => request.includes("delegation-preferences"))), ["GET:/api/delegation-preferences", "POST:/api/delegation-preferences"]);
    await delegationTab.focus();
    await page.keyboard.press("ArrowLeft");
    assert.equal(await appearanceTab.getAttribute("aria-selected"), "true");
    assert.equal(await dialog.getByRole("switch").count(), 0);
    await dialog.getByRole("button", {name: "Dark", exact: true}).click();
    assert.equal(await dialog.getByRole("button", {name: "Dark", exact: true}).getAttribute("aria-pressed"), "true");
    await page.setViewportSize({width: 390, height: 844});
    await settle(page);
    const geometry = await dialog.evaluate(node => ({width: node.getBoundingClientRect().width, overflow: node.scrollWidth - node.clientWidth}));
    assert.ok(geometry.width <= 390);
    assert.ok(geometry.overflow <= 1);
    const tabsFit = await dialog.getByRole("tablist").evaluate(node => {
      const viewport = node.querySelector(".segmented-tabs-viewport").getBoundingClientRect();
      return [...node.querySelectorAll('[role="tab"]')].every(tab => {
        const box = tab.getBoundingClientRect(), label = tab.querySelector(".segmented-tab-label");
        return box.left >= viewport.left - 1 && box.right <= viewport.right + 1 && label.scrollWidth <= label.clientWidth + 1;
      });
    });
    assert.equal(tabsFit, true, "窄屏两类标签和完整文字都必须留在可视区内");
    await page.keyboard.press("Escape");
    await dialog.waitFor({state: "detached"});
    assert.equal(await trigger.evaluate(node => node === document.activeElement), true);
    await trigger.click();
    await dialog.waitFor();
    assert.equal(await appearanceTab.getAttribute("aria-selected"), "true");
    await delegationTab.click();
    assert.equal(await toggle.getAttribute("aria-checked"), "true");
    const screenshotPath = fileURLToPath(new URL("../../build/artifacts/web-sidebar-settings/", import.meta.url));
    await mkdir(screenshotPath, {recursive: true});
    await dialog.screenshot({path: screenshotPath + "delegation-tab.png"});
    await appearanceTab.click();
    await dialog.screenshot({path: screenshotPath + "appearance-tab.png"});
    await dialog.getByRole("button", {name: "Close settings", exact: true}).click();
    await footer.screenshot({path: screenshotPath + "footer.png"});
    await page.goto(origin + "chrome-fixture?domain=settings-logged-out");
    const loggedOutTrigger = page.locator(".side-foot").getByRole("button", {name: "Settings", exact: true});
    assert.equal(await loggedOutTrigger.count(), 1);
    await loggedOutTrigger.click();
    const loggedOutDialog = page.getByRole("dialog", {name: "Settings", exact: true});
    await loggedOutDialog.waitFor();
    assert.equal(await loggedOutDialog.locator(".appearance-server-settings").count(), 0);
    assert.equal(await loggedOutDialog.getByRole("tablist").count(), 0);
    assert.equal(await loggedOutDialog.getByRole("button", {name: "Language", exact: true}).count(), 1);
    assert.deepEqual(errors, []);
    assert.deepEqual(external, []);
  },
);

test(
  "屏蔽正文宽度：Wiki 问答、私聊、语音与更新说明的旧值不改变原布局",
  options,
  async (t) => {
    const { page, origin, errors, external } = await start(t, "wiki");
    for (const [domain, selector] of [
      ["wiki", ".wiki-article p"],
      ["question", ".wiki-question-message p"],
      ["direct", ".direct-message p"],
      ["voice", ".voice-transcript"],
      [
        "release",
        ".settings-release-markdown p, .settings-release-markdown li, .settings-release-markdown blockquote",
      ],
    ]) {
      let original;
      for (const width of ["narrow", "normal", "wide"]) {
        await page.goto(
          origin +
            "chrome-fixture?" +
            new URLSearchParams({ domain, "saved-reading-width": width }),
        );
        if (domain === "voice")
          await page
            .getByRole("button", { name: "Show transcript", exact: true })
            .click();
        await page.locator(selector).first().waitFor();
        await settle(page);
        const geometry = await page
          .locator(selector)
          .evaluateAll((nodes) =>
            nodes
              .slice(0, 8)
              .map((node) => ({
                width: node.getBoundingClientRect().width,
                height: node.getBoundingClientRect().height,
              })),
          );
        if (original)
          assert.deepEqual(geometry, original, domain + "/" + width);
        else original = geometry;
        assert.equal(
          await page.evaluate(
            () =>
              JSON.parse(localStorage.getItem("spool.appearance.v1.reading"))
                .reading.reading_width,
          ),
          width,
        );
        assert.equal(
          await page.evaluate(
            () =>
              window.chromeFixture.snapshot().preferences.reading.reading_width,
          ),
          width,
        );
      }
    }
    assert.deepEqual(errors, []);
    assert.deepEqual(external, []);
  },
);

test(
  "三栏顶栏：Web/PWA 与 Desktop 字号、密度和文件搜索变化后分割线保持对齐",
  options,
  async (t) => {
    const { page, errors } = await start(t, "layout");
    const geometry = () => page.evaluate(() => {
      const headers = [".sidebar > .brand", ".workspace > header", ".file-sidebar-header"]
        .map(selector => document.querySelector(selector).getBoundingClientRect());
      const main = headers[1];
      const children = [...document.querySelectorAll(".workspace > header .chat-title-trigger, .heading-project-new, .file-sidebar-header input")]
        .map(node => node.getBoundingClientRect());
      return {
        tops: headers.map(rect => rect.top),
        bottoms: headers.map(rect => rect.bottom),
        children: children.map(rect => ({ top: rect.top, bottom: rect.bottom })),
        contentsFit: children.every(rect => rect.top >= main.top && rect.bottom <= main.bottom),
      };
    });
    // Every client keeps all size/density pairs; root size and theme rotate.
    for (const [clientIndex, client] of ["Web/PWA", "Desktop"].entries()) {
      await page.evaluate(client => {
        if (client === "Desktop") document.documentElement.dataset.desktopPlatform = "darwin";
        else delete document.documentElement.dataset.desktopPlatform;
      }, client);
      for (const [modeIndex, [mode]] of modes.entries())
        for (const [densityIndex, density] of ["compact", "normal", "comfortable"].entries()) {
          const rootSize = (clientIndex + modeIndex + densityIndex) % 2 ? 32 : 16;
          await page.evaluate(size => { document.documentElement.style.fontSize = `${size}px`; }, rootSize);
          await theme(page, (modeIndex + densityIndex) % 2 ? "dark" : "light");
          await change(page, mode, { layout: { density } });
          const result = await geometry();
          assert.ok(Math.max(...result.tops) - Math.min(...result.tops) <= 1, JSON.stringify({ client, rootSize, mode, density, result }));
          assert.ok(Math.max(...result.bottoms) - Math.min(...result.bottoms) <= 1, JSON.stringify({ client, rootSize, mode, density, result }));
          assert.equal(result.contentsFit, true, "不能靠裁掉标题、项目按钮或搜索输入来对齐：" + JSON.stringify({ client, rootSize, mode, density, result }));
        }
    }
    await change(page, "large", { accessibility: { contrast: "more" } });
    const title = page.locator(".chat-title-trigger");
    await title.focus();
    assert.equal(await title.evaluate(node => {
      const style = getComputedStyle(node), rect = node.getBoundingClientRect();
      const header = node.closest("header").getBoundingClientRect();
      const outset = parseFloat(style.outlineWidth) + parseFloat(style.outlineOffset);
      return style.outlineStyle === "solid" && rect.top - outset >= header.top && rect.bottom + outset <= header.bottom;
    }), true, "顶边标题的完整键盘焦点描边必须留在窗口内");
    await page.getByRole("button", { name: "Search files", exact: true }).click();
    const search = page.getByRole("searchbox", { name: "Search files", exact: true });
    await search.fill("中文 draft");
    await change(page, "large", { layout: { density: "comfortable" } });
    const result = await geometry();
    assert.ok(Math.max(...result.bottoms) - Math.min(...result.bottoms) <= 1);
    assert.equal(result.contentsFit, true);
    assert.equal(await search.inputValue(), "中文 draft");
    assert.equal(await search.evaluate(node => node === document.activeElement), true);
    await page.keyboard.press("Escape");
    assert.equal(await search.count(), 0);
    assert.equal(await page.getByRole("button", { name: "Search files", exact: true }).evaluate(node => node === document.activeElement), true);
    assert.deepEqual(errors, []);
    await mkdir(artifacts, { recursive: true });
    await page.screenshot({ path: artifacts + "aligned-chat-headers.png" });
  },
);

test(
  "三栏顶栏：浏览器最小字号扩大真实行框时仍完整显示内容",
  options,
  async (t) => {
    const { page, errors } = await start(t, "layout", {}, {
      args: ["--blink-settings=minimumFontSize=24,minimumLogicalFontSize=24"],
    });
    const measure = () => page.evaluate(() => {
      const headers = [".sidebar > .brand", ".workspace > header", ".file-sidebar-header"]
        .map(selector => document.querySelector(selector).getBoundingClientRect());
      const content = [...document.querySelectorAll(".chat-title-trigger strong, .heading-project-name, .file-sidebar-title strong")]
        .map(node => {
          const range = document.createRange(); range.selectNodeContents(node);
          const rect = range.getBoundingClientRect();
          const header = node.closest("header").getBoundingClientRect();
          return { height: rect.height, fits: rect.top >= header.top && rect.bottom <= header.bottom };
        });
      return { bottoms: headers.map(rect => rect.bottom), content };
    });
    assert.ok((await measure()).content[0].height > 20, "必须实际启用浏览器最小字号，而非只改根 rem");
    for (const [mode] of modes) for (const density of ["compact", "normal", "comfortable"]) {
      await change(page, mode, { layout: { density } });
      const result = await measure();
      assert.ok(Math.max(...result.bottoms) - Math.min(...result.bottoms) <= 1, JSON.stringify(result));
      assert.ok(result.content.every(item => item.fits), JSON.stringify({ mode, density, result }));
    }
    assert.deepEqual(errors, []);
  },
);

test(
  "输入框：搜索、登录、地址、Git 与群名称聚焦不画外圈，按钮仍保留键盘焦点",
  options,
  async (t) => {
    const { page, errors } = await start(t, "layout");
    const cases = [
      ["layout", ".file-sidebar-search input"],
      ["login", ".login-panel input"],
      ["web", ".web-panel-address input"],
      ["git", ".git-commit-message"],
      ["group", ".people-group-name input"],
    ];
    for (const forced of [false, true]) {
      await page.emulateMedia({ forcedColors: forced ? "active" : "none" });
      for (const [name, selector] of cases) {
        await domain(page, name);
        if (name === "layout") {
          const trigger = page.getByRole("button", { name: "Search files", exact: true });
          if (await trigger.count()) await trigger.click();
        }
        const field = page.locator(selector).first();
        await field.waitFor();
        await field.fill("Draft 中文");
        await field.evaluate(node => node.blur());
        const measure = () => field.evaluate((node, forced) => {
          const style = getComputedStyle(node), rect = node.getBoundingClientRect();
          const shell = node.closest(".file-sidebar-search");
          return {
            focused: document.activeElement === node,
            outline: style.outlineStyle,
            width: rect.width, height: rect.height,
            border: ["Top", "Right", "Bottom", "Left"].map(side => {
              const width = style[`border${side}Width`], kind = style[`border${side}Style`];
              // 强制色允许系统调整原有边框颜色，但不能增加边框宽度或额外外圈。
              return [width, kind, !forced && parseFloat(width) > 0 && kind !== "none" ? style[`border${side}Color`] : null];
            }),
            shadow: style.boxShadow,
            ink: style.color,
            hint: getComputedStyle(node, "::placeholder").color,
            hintOpacity: getComputedStyle(node, "::placeholder").opacity,
            hasHint: !!node.getAttribute("placeholder"),
            shellOutline: shell ? getComputedStyle(shell).outlineStyle : "none",
          };
        }, forced);
        const before = await measure();
        await page.keyboard.press("Tab");
        await field.focus();
        const after = await measure();
        assert.equal(after.focused, true);
        assert.equal(after.outline, "none", `${name}/${forced} 不额外描边`);
        assert.equal(after.shellOutline, "none");
        if (after.hasHint) {
          assert.notEqual(after.hint, after.ink, `${name}/${forced} 的提示语不能像已输入正文`);
          assert.equal(after.hintOpacity, "1", "不用降低整体透明度伪造提示色");
        }
        for (const key of ["width", "height", "border", "shadow"])
          assert.deepEqual(after[key], before[key], `${name}/${forced} 聚焦不改变 ${key}`);
        assert.equal(await field.inputValue(), "Draft 中文");
        await field.evaluate(node => { node.readOnly = true; node.blur(); });
        await page.keyboard.press("Tab");
        await field.focus();
        assert.deepEqual(await field.evaluate(node => {
          const style = getComputedStyle(node);
          return [document.activeElement === node, node.matches(":focus-visible"), style.outlineStyle, parseFloat(style.outlineWidth)];
        }), [true, true, forced ? "solid" : "none", forced ? 2 : 0], `${name}/${forced} 只读字段保留真实焦点，外圈遵循无障碍模式`);
        assert.equal(await field.inputValue(), "Draft 中文");
      }
    }
    const button = page.getByRole("button").filter({ visible: true }).first();
    await button.focus();
    assert.equal(await button.evaluate(node => document.activeElement === node && getComputedStyle(node).outlineStyle === "solid" && parseFloat(getComputedStyle(node).outlineWidth) >= 2), true);
    assert.deepEqual(errors, []);
  },
);

async function change(page, mode, patch = {}) {
  await page.evaluate(
    ([mode, patch]) => window.chromeFixture.change(mode, patch),
    [mode, patch],
  );
  await settle(page);
}
async function domain(page, name) {
  await page.evaluate((name) => window.chromeFixture.setDomain(name), name);
  await settle(page);
}
async function theme(page, value) {
  await page.evaluate((value) => window.chromeFixture.theme(value), value);
  await settle(page);
  assert.equal(
    await page.evaluate(() => document.documentElement.dataset.theme),
    value,
    "check the actual production DOM theme, not just a fixture variable",
  );
}
const counts = (page) =>
  page.evaluate(() => [
    window.chromeFixture.requests.length,
    window.chromeFixture.operations.length,
  ]);
async function text(page, selector) {
  return page
    .locator(selector)
    .first()
    .evaluate((el) => {
      const s = getComputedStyle(el),
        r = el.getBoundingClientRect();
      return {
        size: parseFloat(s.fontSize),
        line: parseFloat(s.lineHeight),
        family: s.fontFamily,
        height: r.height,
        inline: s.paddingLeft,
        block: parseFloat(s.paddingTop),
        weight: s.fontWeight,
        color: s.color,
        background: s.backgroundColor,
      };
    });
}
const systemFont = (value) =>
  assert.ok(
    !/(?:^|,)\s*(?:ui-serif|serif)(?:,|$)/.test(value.family),
    JSON.stringify(value),
  );
async function input(page, selector) {
  const node = page.locator(selector).first();
  await node.fill("Draft 中文 日本語 I/l/1");
  await node.evaluate((el) => {
    el.focus({ preventScroll: true });
    el.setSelectionRange(3, 9);
    window.chromeInput = el;
  });
  return node;
}
async function preserved(node) {
  assert.deepEqual(
    await node.evaluate((el) => [
      el === window.chromeInput,
      el.value,
      document.activeElement === el,
      el.selectionStart,
      el.selectionEnd,
    ]),
    [true, "Draft 中文 日本語 I/l/1", true, 3, 9],
  );
}
async function noOverflow(page) {
  assert.ok(
    await page.evaluate(
      () => document.documentElement.scrollWidth <= innerWidth + 1,
    ),
    "no page overflow; wide source and remote content scroll within their own surface",
  );
}
async function anchor(page, pane, selector, index) {
  await page
    .locator(pane)
    .first()
    .evaluate(
      (el, [selector, index]) => {
        const target = el.querySelectorAll(selector)[index];
        el.scrollTop +=
          target.getBoundingClientRect().top - el.getBoundingClientRect().top;
        window.chromeAnchor = target;
        window.chromeAnchorOffset =
          target.getBoundingClientRect().top - el.getBoundingClientRect().top;
      },
      [selector, index],
    );
  await settle(page);
}
async function anchorPreserved(page, pane) {
  const delta = await page
    .locator(pane)
    .first()
    .evaluate(
      (el) =>
        window.chromeAnchor.getBoundingClientRect().top -
        el.getBoundingClientRect().top -
        window.chromeAnchorOffset,
    );
  assert.ok(Math.abs(delta) < 2, `logical anchor moved ${delta}px`);
}
async function matrix(page, verify, { reading = true } = {}) {
  // Each surface keeps all size/density pairs and both widths for every size
  // and density. Width and theme rotate instead of repeating the full product.
  for (const [widthIndex, width] of [320, 1280].entries()) {
    await page.setViewportSize({ width, height: 920 });
    await settle(page);
    for (const appearance of ["light", "dark"]) {
      await theme(page, appearance);
      for (const [
        modeIndex,
        [mode, ui, label, meta, body, title],
      ] of modes.entries())
        for (const [densityIndex, density] of [
          "compact",
          "normal",
          "comfortable",
        ].entries()) {
          if (widthIndex !== (modeIndex + densityIndex) % 2) continue;
          const selectedTheme =
            (modeIndex + 2 * densityIndex) % 2 ? "dark" : "light";
          if (appearance !== selectedTheme) continue;
          await change(page, mode, {
            layout: { density },
            ...(reading
              ? {
                  reading: {
                    reading_font: "serif",
                    reading_spacing: "relaxed",
                    reading_width: "narrow",
                  },
                }
              : {}),
          });
          await verify({
            width,
            appearance,
            mode,
            ui,
            label,
            meta,
            body,
            title,
            density,
          });
          await noOverflow(page);
        }
    }
  }
}

test(
  "P3 remaining chrome: Wiki history, revision requests, inspector and empty body use production roles and anchors",
  options,
  async (t) => {
    const { page, errors, external } = await start(t, "wiki");
    await page.locator(".wiki-article p").first().waitFor();
    await page.getByRole("button", { name: "History", exact: true }).click();
    await page.locator(".wiki-revision").first().waitFor();
    await page.locator(".wiki-revision-requests summary").first().click();
    const original = await counts(page);
    await matrix(page, async ({ ui, label, meta, body, title }) => {
      assert.equal((await text(page, ".wiki-history-page h1")).size, title);
      assert.equal((await text(page, ".wiki-revision strong")).size, label);
      assert.equal((await text(page, ".wiki-revision small")).size, meta);
      assert.equal((await text(page, ".wiki-text-button")).size, ui);
      assert.equal(
        (await text(page, ".wiki-revision-requests blockquote")).size,
        body,
      );
      systemFont(await text(page, ".wiki-text-button"));
      assert.equal(
        await page
          .locator(".wiki-revision-requests")
          .first()
          .evaluate((el) => el.open),
        true,
      );
    });
    assert.deepEqual(await counts(page), original);
    await anchor(page, ".wiki-reading-scroll", ".wiki-revision > div > p", 9);
    await change(page, "small", { layout: { density: "compact" } });
    await anchorPreserved(page, ".wiki-reading-scroll");
    await page
      .getByRole("button", { name: "Read", exact: true })
      .first()
      .click();
    await page
      .getByRole("button", { name: "Contents", exact: true })
      .click()
      .catch(() => {});
    assert.equal((await text(page, ".wiki-inspector h2")).size, 12);
    await page.evaluate(() => window.chromeFixture.empty(true));
    await page.getByRole("button", { name: "Refresh", exact: true }).click();
    await page.locator(".wiki-empty h2").waitFor();
    await change(page, "large");
    assert.equal((await text(page, ".wiki-empty h2")).size, 25);
    assert.equal((await text(page, ".wiki-empty p")).size, 15);
    await mkdir(artifacts, { recursive: true });
    await page.screenshot({ path: artifacts + "wiki-empty.png" });
    assert.deepEqual(errors, []);
    assert.deepEqual(external, []);
  },
);

test(
  "P3 remaining chrome: Wiki question retains original draft, selection, history anchor and shared Markdown boundary",
  options,
  async (t) => {
    const { page, errors } = await start(t, "question");
    await page.locator(".wiki-question-message.assistant p").first().waitFor();
    const draft = await input(page, 'textarea[aria-label="Ask a question"]');
    const original = await counts(page);
    const message = page.locator(".wiki-question-message.assistant");
    await message.evaluate((el) => (window.chromeMessage = el));
    await matrix(page, async ({ width, ui, meta, body }) => {
      assert.equal(
        (await text(page, ".wiki-question-context .custom-select-trigger"))
          .size,
        ui,
      );
      assert.equal(
        (await text(page, ".wiki-question-message > small")).size,
        meta,
      );
      const p = await text(page, ".wiki-question-message.assistant p");
      assert.equal(p.size, body);
      assert.ok(Math.abs(p.line - body * 1.9) < 0.5);
      assert.equal(
        (await text(page, 'textarea[aria-label="Ask a question"]')).size,
        width === 320 ? Math.max(16, body) : body,
      );
      systemFont(await text(page, 'textarea[aria-label="Ask a question"]'));
      await preserved(draft);
      assert.equal(
        await message.evaluate((el) => el === window.chromeMessage),
        true,
      );
    });
    assert.deepEqual(await counts(page), original);
    await anchor(
      page,
      ".wiki-question-log",
      ".wiki-question-message.assistant p",
      9,
    );
    await change(page, "small", { layout: { density: "compact" } });
    await anchorPreserved(page, ".wiki-question-log");
    await page
      .locator(".wiki-question-log")
      .evaluate((el) => (el.scrollTop = el.scrollHeight));
    await settle(page);
    await change(page, "large");
    assert.ok(
      await page
        .locator(".wiki-question-log")
        .evaluate((el) => el.scrollHeight - el.scrollTop - el.clientHeight < 2),
    );
    assert.deepEqual(errors, []);
  },
);

test("Git MM 状态码在不同字号、窄右栏与文本缩放下完整显示", options, async (t) => {
  const { page, errors } = await start(t, "git");
  const status = page.locator(".git-file-status").filter({ hasText: /^MM$/ });
  assert.equal(await status.count(), 2, "同一文件的暂存与未暂存状态都保留两列");
  await status.evaluateAll(nodes => window.gitStatusNodes = nodes);
  const before = await counts(page);
  for (const mode of ["small", "normal", "large"]) for (const scale of [1, 1.5]) {
    await page.setViewportSize({ width: 380, height: 920 });
    await change(page, mode);
    await page.evaluate(scale => document.documentElement.style.fontSize = `${16 * scale}px`, scale);
    await settle(page);
    const values = await status.evaluateAll(nodes => nodes.map((node, index) => {
      const range = document.createRange(); range.selectNodeContents(node);
      const glyphs = range.getBoundingClientRect(), box = node.getBoundingClientRect();
      return { text: node.textContent, same: node === window.gitStatusNodes[index],
        width: box.width, glyphWidth: glyphs.width, left: glyphs.left - box.left, right: glyphs.right - box.right,
        name: node.closest(".git-file-row").querySelector(".git-file-name").textContent };
    }));
    for (const value of values) {
      assert.equal(value.text, "MM"); assert.equal(value.same, true);
      assert.equal(value.name, "file-0.ts");
      assert.ok(value.left >= -.5 && value.right <= .5, `${mode}/${scale}: ${JSON.stringify(value)}`);
    }
    assert.deepEqual(await counts(page), before);
    if (mode === "normal" && scale === 1) {
      await mkdir(artifacts, { recursive: true });
      await page.screenshot({ path: artifacts + "git-status-normal.png" });
    }
  }
  assert.deepEqual(errors, []);
});

test(
  "P3 remaining chrome: Git draft, history, remote menu and dual-axis diff remain stable without reads or writes",
  options,
  async (t) => {
    const { page, errors } = await start(t, "git");
    await page.locator(".git-file-row").first().waitFor();
    const draft = await input(page, ".git-commit-message");
    const original = await counts(page);
    await matrix(page, async ({ width, ui, meta, body }) => {
      assert.equal((await text(page, ".git-file-row")).size, ui);
      assert.equal((await text(page, ".git-file-directory")).size, meta);
      assert.equal(
        (await text(page, ".git-commit-message")).size,
        width === 320 ? Math.max(16, body) : body,
      );
      assert.ok((await text(page, ".git-file-row")).height >= 30);
      await preserved(draft);
    });
    assert.deepEqual(await counts(page), original);
    await page.locator(".git-remote-split .custom-select-trigger").click();
    const menu = page.locator(".custom-select-menu");
    await menu.waitFor();
    await menu.evaluate((el) => {
      window.chromeMenu = el;
      window.chromeMenuFocus = document.activeElement;
    });
    const menuCounts = await counts(page);
    await change(page, "small", { layout: { density: "comfortable" } });
    assert.deepEqual(
      await menu.evaluate((el) => [
        el === window.chromeMenu,
        document.activeElement === window.chromeMenuFocus,
        el.getBoundingClientRect().bottom <= innerHeight,
      ]),
      [true, true, true],
    );
    assert.deepEqual(await counts(page), menuCounts);
    await page.keyboard.press("Escape");
    await page.locator(".git-file-row").first().click();
    await page.locator(".git-diff-line code").first().waitFor();
    const diffCounts = await counts(page);
    await page.locator(".git-diff-source").evaluate((el) => {
      window.chromeDiff = el;
      const node = el.querySelector("code").firstChild;
      getSelection().setBaseAndExtent(node, 1, node, 9);
      window.chromeDiffSelection = getSelection().toString();
    });
    await anchor(page, ".file-preview-scroll", ".git-diff-line", 24);
    await page.locator(".file-preview-scroll").evaluate((el) => {
      el.scrollLeft = 80;
      window.chromeHorizontal = el.scrollLeft;
    });
    await change(page, "small", {
      code: { code_theme: "dark", code_size: "larger" },
      layout: { density: "compact" },
    });
    await anchorPreserved(page, ".file-preview-scroll");
    assert.equal((await text(page, ".git-diff-line code")).size, 13);
    assert.equal((await text(page, ".git-diff-source")).line, 13 * 1.65);
    assert.equal(
      (await text(page, ".git-diff-line.add")).background,
      "rgb(24, 45, 34)",
    );
    assert.deepEqual(
      await page
        .locator(".git-diff-source")
        .evaluate((el) => [
          el === window.chromeDiff,
          getSelection().toString() === window.chromeDiffSelection,
          el.parentElement.scrollLeft === window.chromeHorizontal,
        ]),
      [true, true, true],
    );
    assert.deepEqual(await counts(page), diffCounts);
    await page.getByRole("button", { name: "Close diff", exact: true }).click();
    await page.getByRole("tab", { name: "History", exact: true }).click();
    await page.locator(".git-history-list strong").first().waitFor();
    await anchor(page, ".file-tree-pane", ".git-history-list > button", 10);
    const historyCounts = await counts(page);
    await change(page, "large", { layout: { density: "comfortable" } });
    await anchorPreserved(page, ".file-tree-pane");
    assert.deepEqual(await counts(page), historyCounts);
    await mkdir(artifacts, { recursive: true });
    await page.screenshot({ path: artifacts + "git-history.png" });
    assert.deepEqual(errors, []);
  },
);

for (const [kind, resume] of [
  ["typography", "wheel"],
  ["density", "business"],
  ["typography", "scroll"],
  ["density", "keyboard"],
]) {
  test(
    `Git 分页：${kind} 重排不加载下一页，${resume} 后恢复`,
    options,
    async (t) => {
      const { page, errors, external } = await start(t, "git", {
        git_page_size: "12",
      });
      await page.locator(".git-file-row").first().waitFor();
      await change(page, "large", { layout: { density: "comfortable" } });
      await page.getByRole("tab", { name: "History", exact: true }).click();
      await page.waitForFunction(
        () =>
          document.querySelectorAll(".git-history-list > button").length === 24,
      );
      await settle(page);
      const pane = page.locator(".file-tree-pane");
      const initial = await page.evaluate(() =>
        window.chromeFixture.requests.filter((path) =>
          path.includes("view=history"),
        ),
      );
      assert.equal(initial.length, 2, "初次短列表仍自动分页填充视口");
      assert.ok(initial[1].endsWith("&cursor=12"));
      await pane.evaluate((el) => {
        // 禁用浏览器自动锚定，保留正式阅读位置恢复及原生交叉通知。
        el.style.overflowAnchor = "none";
        const marker = el.querySelector(".git-history-end");
        el.scrollTop +=
          marker.getBoundingClientRect().top -
          el.getBoundingClientRect().bottom -
          120;
        window.gitPaginationScroll = el.scrollTop;
        window.gitMarkerVisible = undefined;
        window.gitMarkerEntered = false;
        const observer = new IntersectionObserver(
          (entries) => {
            window.gitMarkerVisible = entries.some(
              (entry) => entry.isIntersecting,
            );
            window.gitMarkerEntered ||= window.gitMarkerVisible;
          },
          { root: el, rootMargin: "0px 0px 80px 0px" },
        );
        window.gitPaginationObserver = observer;
        observer.observe(marker);
      });
      await page.waitForFunction(() => window.gitMarkerVisible === false);
      const before = await counts(page);
      if (kind === "typography") await change(page, "small");
      else await change(page, "large", { layout: { density: "compact" } });
      await page.waitForFunction(() => window.gitMarkerEntered);
      await settle(page);
      await settle(page);
      assert.notEqual(
        await pane.evaluate((el) => el.scrollTop),
        await page.evaluate(() => window.gitPaginationScroll),
        "正式恢复确实调整阅读位置",
      );
      assert.deepEqual(
        await counts(page),
        before,
        "布局批次结束及迟到交叉通知都不分页",
      );
      // 批次结束后再制造原生交叉通知，不能只在几个恢复帧内保护。
      const marker = page.locator(".git-history-end");
      await marker.evaluate((el) => {
        el.style.transform = "translateY(2000px)";
      });
      await page.waitForFunction(() => window.gitMarkerVisible === false);
      await marker.evaluate((el) => {
        el.style.transform = "";
      });
      await page.waitForFunction(() => window.gitMarkerVisible === true);
      await settle(page);
      assert.deepEqual(
        await counts(page),
        before,
        "迟到的交叉通知仍不能恢复分页",
      );
      await theme(page, "dark");
      await pane.evaluate((el) => {
        el.tabIndex = 0;
        el.focus({ preventScroll: true });
      });
      await page.keyboard.press("Shift");
      assert.deepEqual(
        await counts(page),
        before,
        "绘制更新和无滚动意图的按键不恢复分页",
      );
      if (resume === "wheel") {
        const box = await pane.boundingBox();
        await page.mouse.move(box.x + box.width / 2, box.y + box.height / 2);
        await page.mouse.wheel(0, 40);
      } else if (resume === "keyboard") {
        await page.keyboard.press("ArrowDown");
      } else if (resume === "scroll") {
        await pane.evaluate((el) => {
          el.scrollTop += 20;
        });
      } else {
        // 正式 focus 轮询接收新历史快照，属于业务更新，而非展示恢复。
        await page.evaluate(() => window.dispatchEvent(new Event("focus")));
      }
      await page.waitForFunction(
        () =>
          document.querySelectorAll(".git-history-list > button").length === 36,
      );
      assert.equal(
        await page.evaluate(
          () =>
            window.chromeFixture.requests.filter(
              (path) =>
                path.includes("view=history") && path.endsWith("&cursor=24"),
            ).length,
        ),
        1,
        "哨兵持续可见时恢复后仍恰好加载下一页",
      );
      await pane.evaluate((el) => {
        el.scrollTop = el.scrollHeight;
      });
      await page.waitForFunction(
        () =>
          document.querySelectorAll(".git-history-list > button").length === 48,
      );
      await page.evaluate(() => window.gitPaginationObserver.disconnect());
      assert.deepEqual(errors, []);
      assert.deepEqual(external, []);
    },
  );
}

test(
  "P3 remaining chrome: WebPanel host input responds, while its opaque remote frame remains unchanged",
  options,
  async (t) => {
    const { page, origin, errors, remote } = await start(t, "web");
    const draft = await input(page, 'input[aria-label="Web address"]');
    const original = await counts(page);
    await matrix(page, async ({ width, body }) => {
      const field = await text(page, 'input[aria-label="Web address"]');
      assert.equal(field.size, width === 320 ? Math.max(16, body) : body);
      systemFont(field);
      assert.ok(field.height >= 32);
      await preserved(draft);
    });
    assert.deepEqual(await counts(page), original);
    await draft.fill(origin + "fixture-remote");
    await page
      .getByRole("button", { name: "Go to address", exact: true })
      .click();
    const remoteFrame = page.frameLocator(".web-panel-frame");
    await remoteFrame.locator("h1").waitFor();
    await page
      .locator(".web-panel-frame")
      .evaluate((el) => (window.chromeRemoteFrame = el));
    await change(page, "small", {
      reading: { reading_font: "serif", reading_spacing: "relaxed" },
    });
    assert.equal(
      await remoteFrame
        .locator("h1")
        .evaluate((el) => getComputedStyle(el).fontSize),
      "17px",
    );
    assert.equal(
      await page
        .locator(".web-panel-frame")
        .evaluate(
          (el) =>
            el === window.chromeRemoteFrame &&
            !el.sandbox.contains("allow-same-origin"),
        ),
      true,
    );
    assert.equal(remote.length, 1);
    assert.deepEqual(errors, []);
  },
);

test("工具信息、任务说明与审批正文跟随应用主题，真正代码保留独立配色", options, async (t) => {
  const { page, errors, external } = await start(t, "tool-raw");
  for (const name of ["tool-raw", "tool-task", "approval"]) {
    await domain(page, name);
    const root = name === "approval" ? ".approval-card" : ".tool-detail";
    if (name === "approval") await page.locator(root + " details").evaluateAll(nodes => nodes.forEach(node => node.open = true));
    const info = page.locator(root + " pre:not(.markdown pre, .tool-diff pre)");
    assert.ok(await info.count() >= (name === "tool-raw" ? 2 : name === "approval" ? 3 : 1));
    await info.evaluateAll(nodes => {
      window.infoNodes = nodes;
      getSelection().setBaseAndExtent(nodes[0].firstChild, 1, nodes[0].firstChild, 10);
      window.infoSelection = getSelection().toString();
    });
    const before = await counts(page);
    for (const mode of ["light", "dark"]) for (const style of ["mist", "forest", "custom"]) {
      await theme(page, mode);
      for (const codeTheme of ["dark", "light", "theme"]) {
        await change(page, "normal", {
          palette: { theme_style: style, custom_colors: {
            base: "spool",
            light: { background: "#C8DAEA", input: "#D4E3EF", elevated: "#E0EAF2", text: "#192B3D" },
            dark: { background: "#21384C", input: "#1A3042", elevated: "#243E53", text: "#D2E5F5" },
          } },
          code: { code_size: "larger", code_theme: codeTheme },
        });
        const values = await info.evaluateAll((nodes, approval) => nodes.map((node, index) => {
          const css = getComputedStyle(node), probe = document.createElement("span");
          probe.style.color = "var(--text)";
          probe.style.backgroundColor = approval ? "var(--elevated)" : "var(--input)";
          node.parentElement.append(probe);
          const expected = getComputedStyle(probe);
          const result = { color: css.color, expectedColor: expected.color, expectedBackground: expected.backgroundColor,
            selection: getComputedStyle(node, "::selection").backgroundColor, scheme: css.colorScheme,
            same: node === window.infoNodes[index], size: parseFloat(css.fontSize) };
          probe.style.backgroundColor = "var(--selected)";
          result.expectedSelection = getComputedStyle(probe).backgroundColor;
          probe.remove();
          let surface = node;
          while (surface && getComputedStyle(surface).backgroundColor === "rgba(0, 0, 0, 0)") surface = surface.parentElement;
          result.background = getComputedStyle(surface).backgroundColor;
          return result;
        }), name === "approval");
        for (const value of values) {
          assert.equal(value.color, value.expectedColor, `${name} ${mode} ${style}`);
          assert.equal(value.background, value.expectedBackground, `${name} ${mode} ${style}`);
          assert.equal(value.selection, value.expectedSelection);
          assert.equal(value.scheme, mode);
          assert.equal(value.size, 14);
          assert.equal(value.same, true);
        }
        assert.equal(await page.evaluate(() => getSelection().toString() === window.infoSelection), true);
        if (name === "tool-task") {
          const code = await text(page, ".markdown pre");
          assert.equal(await page.locator(".markdown pre").evaluate(node => getComputedStyle(node).colorScheme), codeTheme === "theme" ? mode : codeTheme);
          if (codeTheme === "theme") {
            assert.equal(code.background, values[0].background); assert.equal(code.color, values[0].color);
          } else {
            assert.notEqual(code.background, values[0].background); assert.notEqual(code.color, values[0].color);
          }
          assert.equal(await page.locator(".tool-task-steps").count(), 1);
        }
      }
      if (name === "tool-task" && style === "mist") {
        await mkdir(artifacts, { recursive: true });
        await page.screenshot({ path: artifacts + `tool-information-${mode}.png` });
      }
    }
    assert.deepEqual(await counts(page), before);
  }
  assert.deepEqual(errors, []);
  assert.deepEqual(external, []);
});

test(
  "P3 remaining chrome: standalone login, people, avatar, pairing, approval, tool and download use real controls",
  options,
  async (t) => {
    const { page, errors, external } = await start(t, "group");
    const cases = [
      [
        "group",
        ".people-group-picker",
        ".people-group-notice",
        "secondary",
        ".people-group-name input",
      ],
      [
        "login",
        ".wiki-login-dialog",
        ".login-panel label",
        "label",
        ".login-panel input[name='username']",
      ],
      ["avatar", ".avatar-dialog", ".avatar-preview p", "secondary"],
      ["pairing", ".adb-pairing-dialog", ".adb-pairing-countdown", "secondary"],
      [
        "approval",
        ".approval-card",
        ".approval-card",
        "ui",
        ".approval-card input:not([type='checkbox'])",
      ],
      ["tool", ".tool-detail", ".tool-detail-label", "meta"],
      ["tool-raw", ".tool-detail", ".tool-detail-label", "meta"],
      [
        "download",
        ".file-download-status",
        ".file-download-status",
        "secondary",
      ],
    ];
    for (const [name, root, selector, role, field] of cases) {
      await domain(page, name);
      await page.locator(root).first().waitFor();
      await change(page, "normal", {
        code: { code_size: "inherit", code_theme: "auto" },
      });
      const draft = field ? await input(page, field) : undefined;
      const before = await counts(page);
      await page
        .locator(root)
        .first()
        .evaluate((el) => (window.chromeSurface = el));
      await matrix(page, async ({ mode, ui, label, meta }) => {
        if (name === "approval" || name === "tool-raw") {
          const code = await text(page, root + " pre");
          assert.equal(code.size, { small: 12, normal: 13, large: 15 }[mode]);
          assert.ok(Math.abs(code.line - code.size * 1.65) < 0.5);
          assert.match(code.family, /monospace/);
        }
        assert.equal(
          (await text(page, selector)).size,
          { ui, label, meta, secondary: label }[role],
          name,
        );
        systemFont(await text(page, selector));
        if (draft) await preserved(draft);
        assert.equal(
          await page
            .locator(root)
            .first()
            .evaluate((el) => el === window.chromeSurface),
          true,
        );
      });
      if (name === "approval" || name === "tool-raw") {
        const pre = page.locator(root + " pre").first();
        await pre.evaluate((el) => {
          window.chromeCode = el;
          getSelection().setBaseAndExtent(el.firstChild, 1, el.firstChild, 10);
          window.chromeCodeSelection = getSelection().toString();
        });
        await theme(page, "light");
        await change(page, "normal", {
          code: { code_size: "larger", code_theme: "dark" },
        });
        const dark = await text(page, root + " pre");
        assert.equal(dark.size, 14);
        assert.equal(
          await pre.evaluate((el) => getComputedStyle(el).colorScheme),
          "light",
        );
        await change(page, "normal", {
          code: { code_size: "larger", code_theme: "light" },
        });
        const light = await text(page, root + " pre");
        assert.equal(light.background, dark.background);
        assert.equal(light.color, dark.color);
        assert.deepEqual(
          await pre.evaluate((el) => [
            el === window.chromeCode,
            getSelection().toString() === window.chromeCodeSelection,
          ]),
          [true, true],
        );
      }
      assert.deepEqual(
        await counts(page),
        before,
        name + " keeps its business and window state",
      );
    }
    assert.deepEqual(errors, []);
    assert.deepEqual(external, []);
  },
);

test(
  "P3 remaining chrome: direct messages and active real audio retain reading anchor, selection and playback",
  options,
  async (t) => {
    const { page, errors } = await start(t, "direct");
    const draft = await input(page, ".direct-message-composer textarea");
    await anchor(page, ".direct-message-log", ".direct-message", 9);
    const before = await counts(page);
    await change(page, "large", {
      reading: { reading_font: "serif", reading_spacing: "relaxed" },
      layout: { density: "compact" },
    });
    await preserved(draft);
    await anchorPreserved(page, ".direct-message-log");
    assert.equal((await text(page, ".direct-message p")).size, 18);
    for (const background of ["#000000", "#FFFFFF"]) {
      await change(page, "large", {
        palette: {
          theme_style: "custom",
          custom_colors: {
            base: "spool",
            light: { background, accent: "#FFFF00" },
          },
        },
      });
      await preserved(draft);
      await anchorPreserved(page, ".direct-message-log");
      const colors = await page
        .locator(".direct-message.own .direct-message-bubble")
        .first()
        .evaluate((bubble) => {
          const ctx = document.createElement("canvas").getContext("2d");
          const pixel = (color) => {
            ctx.clearRect(0, 0, 1, 1);
            ctx.fillStyle = color;
            ctx.fillRect(0, 0, 1, 1);
            return (
              "#" +
              [...ctx.getImageData(0, 0, 1, 1).data]
                .slice(0, 3)
                .map((value) => value.toString(16).padStart(2, "0"))
                .join("")
            );
          };
          return {
            foreground: pixel(
              getComputedStyle(bubble.querySelector("p")).color,
            ),
            background: pixel(getComputedStyle(bubble).backgroundColor),
          };
        });
      assert.ok(contrastRatio(colors.foreground, colors.background) >= 4.5);
      assert.deepEqual(await counts(page), before);
    }
    assert.deepEqual(await counts(page), before);
    await domain(page, "voice");
    await page.locator(".voice-play-btn").click();
    await page.waitForFunction(
      () =>
        window.fixtureAudio.length === 1 &&
        !window.fixtureAudio[0].paused &&
        window.fixtureAudio[0].readyState >= 1,
    );
    await page
      .getByRole("button", { name: "Show transcript", exact: true })
      .click();
    const src = await page.evaluate(() => window.fixtureAudio[0].src);
    await matrix(page, async ({ meta, body }) => {
      assert.equal((await text(page, ".voice-duration")).size, meta);
      assert.equal((await text(page, ".voice-transcript")).size, body);
      assert.equal(
        await page.evaluate(
          () =>
            window.fixtureAudio.length === 1 && !window.fixtureAudio[0].paused,
        ),
        true,
      );
    });
    assert.equal(await page.evaluate(() => window.fixtureAudio[0].src), src);
    assert.deepEqual(errors, []);
  },
);

test(
  "Action menu: short viewport keeps large-text actions reachable without dismissing internal scroll",
  options,
  async (t) => {
    const { page, errors } = await start(t, "menu");
    await page.setViewportSize({ width: 640, height: 180 });
    await change(page, "large", { layout: { density: "comfortable" } });
    await page.getByRole("button", { name: "Chat options: Chat 中文 日本語" }).click();
    const menu = page.getByRole("menu");
    await menu.waitFor();
    assert.equal(await menu.evaluate((el) => el.scrollHeight > el.clientHeight), true);
    await menu.evaluate((el) => { el.scrollTop = el.scrollHeight; });
    await settle(page);
    assert.equal(await menu.isVisible(), true);
    await page.keyboard.press("End");
    await settle(page);
    assert.deepEqual(await menu.evaluate((el) => {
      const bounds = el.getBoundingClientRect();
      const items = el.querySelectorAll("button:not(:disabled)");
      const last = items[items.length - 1];
      return [bounds.top >= 0, bounds.bottom <= innerHeight,
        document.activeElement === last, last.getBoundingClientRect().bottom <= bounds.bottom];
    }), [true, true, true, true]);
    await page.keyboard.press("Escape");
    assert.equal(await menu.count(), 0);
    assert.deepEqual(errors, []);
  },
);

test(
  "P3 remaining chrome: real chat action portal and Desktop server tabs remain reachable during typography changes",
  options,
  async (t) => {
    const { page, errors } = await start(t, "menu");
    await page
      .getByRole("button", { name: "Chat options: Chat 中文 日本語" })
      .click();
    const menu = page.locator(".chat-title-menu");
    await menu.waitFor();
    await menu.evaluate((el) => {
      window.chromeMenu = el;
      window.chromeMenuFocus = document.activeElement;
    });
    const before = await counts(page);
    await change(page, "large", { layout: { density: "comfortable" } });
    assert.equal((await text(page, ".chat-title-menu button")).size, 16);
    assert.deepEqual(
      await menu.evaluate((el) => [
        el === window.chromeMenu,
        document.activeElement === window.chromeMenuFocus,
        el.getBoundingClientRect().bottom <= innerHeight,
      ]),
      [true, true, true],
    );
    assert.deepEqual(await counts(page), before);
    await page.keyboard.press("Escape");
    await domain(page, "sidebar");
    await page.locator(".desktop-server-tabs .segmented-tab").first().waitFor();
    const tabs = page.locator(".desktop-server-tabs");
    await tabs.evaluate((el) => (window.chromeServerTabs = el));
    const original = await counts(page);
    await matrix(page, async ({ ui }) => {
      assert.equal(
        (await text(page, ".desktop-server-tabs .segmented-tab")).size,
        ui,
      );
      assert.ok(
        (await text(page, ".desktop-server-tabs .segmented-tab")).height >= 32,
      );
      assert.equal(
        await tabs.evaluate((el) => el === window.chromeServerTabs),
        true,
      );
    });
    assert.deepEqual(await counts(page), original);
    assert.deepEqual(errors, []);
  },
);

test(
  "P3 remaining chrome: actual Chrome 200% default text and page zoom reflow production surfaces, never deviceScaleFactor",
  options,
  async (t) => {
    const { page, context, errors } = await start(t, "group");
    const settings = await context.newPage();
    await settings.goto("chrome://settings/");
    const setFont = (size) =>
      settings.evaluate(
        (size) =>
          new Promise((resolve) =>
            chrome.settingsPrivate.setPref(
              "webkit.webprefs.default_font_size",
              size,
              undefined,
              () => resolve(),
            ),
          ),
        size,
      );
    const setZoom = (factor) =>
      settings.evaluate(async (factor) => {
        await chrome.settingsPrivate.setDefaultZoom(factor);
        return new Promise((resolve) =>
          chrome.settingsPrivate.getDefaultZoom(resolve),
        );
      }, factor);
    for (const [fontSize, zoom] of [
      [32, 1],
      [16, 2],
    ]) {
      await setFont(fontSize);
      assert.equal(await setZoom(zoom), zoom);
      await page.bringToFront();
      await settle(page);
      const actual = await page.evaluate(() => ({
        root: getComputedStyle(document.documentElement).fontSize,
        width: innerWidth,
        dpr: devicePixelRatio,
        visualScale: visualViewport.scale,
      }));
      assert.equal(actual.root, fontSize + "px");
      assert.equal(actual.width, 1280 / zoom);
      assert.equal(actual.dpr, zoom);
      assert.equal(
        actual.visualScale,
        1,
        "native page zoom is not pinch emulation",
      );
      // Single-line and multiline controls represent the already-covered
      // production surfaces under real Chrome text and page scaling.
      for (const [name, selector] of [
        ["group", ".people-group-name input"],
        ["question", "textarea[aria-label='Ask a question']"],
      ]) {
        await domain(page, name);
        await page.locator(selector).first().waitFor();
        const draft = await input(page, selector);
        const before = await counts(page);
        await change(page, "large", { layout: { density: "compact" } });
        await preserved(draft);
        await noOverflow(page);
        const metric = await text(page, selector);
        assert.equal(
          metric.size,
          (18 * fontSize) / 16,
          name + " uses root rem under real browser text scaling",
        );
        assert.ok(
          metric.height >= metric.line,
          name + " retains a complete text line",
        );
        assert.deepEqual(await counts(page), before);
      }
      await mkdir(artifacts, { recursive: true });
      await page.screenshot({
        path:
          artifacts +
          (fontSize === 32 ? "native-text-200.png" : "native-page-200.png"),
      });
    }
    assert.deepEqual(errors, []);
  },
);

test(
  "P4：Git 行号/正负号属于代码色域，同 mode 反色 UI 不丢 diff 选区或重发业务请求",
  options,
  async (t) => {
    const { page, errors } = await start(t, "git");
    await page.locator(".git-file-row").first().click();
    await page.locator(".git-diff-line code").first().waitFor();
    const originalCounts = await counts(page);
    await page.locator(".git-diff-source").evaluate((node) => {
      const text = node.querySelector("code").firstChild;
      getSelection().setBaseAndExtent(text, 9, text, 1);
      window.p4Diff = { node, text, selected: getSelection().toString() };
    });
    for (const code_theme of ["light", "dark"])
      for (const background of ["#000000", "#FFFFFF"]) {
        await change(page, "normal", {
          code: { code_theme },
          palette: {
            theme_style: "custom",
            custom_colors: {
              base: "spool",
              light: {
                background,
                muted: background === "#000000" ? "#FFFFFF" : "#000000",
              },
            },
          },
        });
        const result = await page
          .locator(".git-diff-source")
          .evaluate((source) => {
            const before = window.p4Diff,
              selection = getSelection();
            const canvas = document.createElement("canvas"),
              ctx = canvas.getContext("2d");
            const hex = () =>
              "#" +
              [...ctx.getImageData(0, 0, 1, 1).data]
                .slice(0, 3)
                .map((value) => value.toString(16).padStart(2, "0"))
                .join("");
            const pairs = [
              ...source.querySelectorAll(".git-line-number,.git-line-sign"),
            ]
              .filter((node) => node.textContent.trim())
              .map((node) => {
                ctx.clearRect(0, 0, 1, 1);
                ctx.fillStyle = getComputedStyle(source).backgroundColor;
                ctx.fillRect(0, 0, 1, 1);
                ctx.fillStyle = getComputedStyle(
                  node.parentElement,
                ).backgroundColor;
                ctx.fillRect(0, 0, 1, 1);
                const bg = hex();
                ctx.fillStyle = getComputedStyle(node).color;
                ctx.fillRect(0, 0, 1, 1);
                return { fg: hex(), bg, marker: node.textContent };
              });
            return {
              pairs,
              same: source === before.node && before.text.isConnected,
              selection: selection.toString(),
              expected: before.selected,
              backwards:
                selection.anchorNode === before.text &&
                selection.anchorOffset === 9 &&
                selection.focusOffset === 1,
            };
          });
        assert.ok(result.pairs.length > 5);
        assert.ok(result.pairs.some((pair) => pair.marker === "+"));
        assert.ok(
          result.pairs.some((pair) => ["-", "−"].includes(pair.marker)),
        );
        for (const pair of result.pairs)
          assert.ok(
            contrastRatio(pair.fg, pair.bg) >= 4.5,
            JSON.stringify(pair),
          );
        assert.equal(result.same, true);
        assert.equal(result.selection, result.expected);
        assert.equal(result.backwards, true);
        assert.deepEqual(await counts(page), originalCounts);
      }
    assert.deepEqual(errors, []);
  },
);
