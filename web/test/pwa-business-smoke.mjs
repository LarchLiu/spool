import assert from "node:assert/strict";
import { lstat, mkdtemp, mkdir, readFile, rm, writeFile } from "node:fs/promises";
import { join, relative, isAbsolute } from "node:path";
import { fileURLToPath } from "node:url";
import { setTimeout as delay } from "node:timers/promises";
import { chromium } from "playwright";
import { resolveThemePalette } from "../src/theme-palette.ts";
import { personalizationSettingsEnabled } from "../src/personalization-settings.ts";
import { requireRunTemp } from "../../tools/test-scratch.mjs";
import { createPWASmokeLifecycle } from "./pwa-business-lifecycle.mjs";

// 不使用 *.test.mjs：仅显式启用的 Go 父测试拥有生产服务与私有数据库。
assert.equal(
  process.env.SPOOL_PWA_INSTALL,
  "1",
  "installation requires explicit opt-in",
);
assert.ok(process.env.CHROME_BIN, "CHROME_BIN is required");
const temp = requireRunTemp();
const input = JSON.parse(await Bun.stdin.text());
const { username, password, chatIDs, titles, controlPath, controlToken } =
  input;
assert.equal(typeof input.personalization, "boolean");
const personalization = input.personalization;
assert.equal(typeof input.background, "boolean");
const backgroundMode = input.background;
assert.ok(!(personalization && backgroundMode), "联合验收与隐藏探测必须分开");
if (backgroundMode) assert.equal(process.env.SPOOL_PWA_BACKGROUND, "1");
const origin = new URL(input.origin).origin;
assert.equal(new URL(origin).hostname, "127.0.0.1");
assert.equal(new URL(origin).protocol, "http:");
assert.equal(chatIDs.length, 2);
const artifactTask = process.env.SPOOL_PWA_ARTIFACT_TASK || "p5-business-pwa";
assert.match(
  artifactTask,
  /^[a-z0-9][a-z0-9-]{0,63}$/,
  "artifact task must be a bounded directory name, not a path",
);
const artifacts = fileURLToPath(
  new URL(`../../build/artifacts/${artifactTask}/`, import.meta.url),
);
assert.equal(
  relative(artifacts, input.artifacts),
  "",
  "only the owned artifact directory is writable",
);
assert.ok(isAbsolute(input.artifacts));
const artifactPath = (name) =>
  join(
    artifacts,
    (personalization
      ? "personalization-"
      : backgroundMode
        ? "background-"
        : "") + name,
  );
let artifactDirectory = fileURLToPath(new URL("../../", import.meta.url));
for (const part of ["build", "artifacts", artifactTask]) {
  artifactDirectory = join(artifactDirectory, part);
  try {
    await mkdir(artifactDirectory);
  } catch (error) {
    if (error.code !== "EEXIST") throw error;
  }
  const info = await lstat(artifactDirectory);
  assert.ok(
    info.isDirectory() && !info.isSymbolicLink(),
    "artifact directory components must be real directories, not symlinks",
  );
}
for (const name of [
  "installed.png",
  "cold-start.png",
  "offline.png",
  "restored.png",
  "work-acceptance.png",
  "failure.png",
  "report.json",
]) {
  await rm(artifactPath(name), { force: true });
}
const profile = await mkdtemp(join(temp, "pwa-business-profile-"));
const manifestId = new URL("/", origin).href;
const route = (index) =>
  new URL("/?chat=" + encodeURIComponent(chatIDs[index]), origin).href;
const clean = (error) =>
  String(error?.message || error)
    .replaceAll(password, "<redacted>")
    .replaceAll(controlToken, "<redacted>")
    .replaceAll(profile, "<owned-profile>");
const report = {
  version: 1,
  scope: personalization
    ? `正式 NewApp、完整业务入口的正式 Vite 构建、P5 组件与真实登录/导航/WS/SW；生产 gate=${personalizationSettingsEnabled}，未篡改 API 或注入全局`
    : backgroundMode
      ? "显式 opt-in 的独立真实 hidden 探测；正式 NewApp 与内嵌前端，不代替业务生命周期验收"
      : `正式 NewApp、内嵌生产前端、真实登录/导航/WS/SW；P5 gate=${personalizationSettingsEnabled}，不操作新增 P5 面板，不运行 hidden 探测`,
  productionGateEnabled: personalizationSettingsEnabled,
  testBuildGateEnabled: personalization,
  origin,
  manifestId,
  routeContract:
    "PWA.launch 显式携带 ?chat 深链；业务入口消费 query 后检查真实选中聊天，不声称默认 start_url 自动记忆最后聊天",
  installed: false,
  launches: [],
  pageErrors: [],
  blockedExternalRequests: 0,
  receivedWebSocketFrames: 0,
  loginSubmissions: 0,
  modelRequests: 0,
  cleanup: {
    uninstallAttempted: false,
    uninstalled: false,
    contextsClosed: 0,
    profileRemoved: false,
  },
};
let context,
  cdp,
  app,
  installAttempted = false,
  failure;
const lifecycle = createPWASmokeLifecycle({
  onClosed: () => report.cleanup.contextsClosed++,
  onCloseError(error) {
    report.cleanup.closeError = clean(error);
    failure ||= error;
  },
});
const liveContexts = lifecycle.contexts;
const installedPages = new WeakMap();
let currentTitle = titles[1];
const sameOrigin = (value) => {
  const url = new URL(value);
  if (url.protocol === "ws:") url.protocol = "http:";
  if (url.protocol === "wss:") url.protocol = "https:";
  return url.origin === origin;
};
const watchPage = (page) => {
  page.setDefaultTimeout(20000);
  page.setDefaultNavigationTimeout(30000);
  page.on("pageerror", (error) => {
    const message = clean(error.stack || error);
    if (
      process.env.SPOOL_PWA_SELECT_POINTER === "1" &&
      page.url().startsWith("chrome://settings")
    )
      (report.selectPointer.preferencePageErrors ||= []).push(message);
    else report.pageErrors.push(clean(error));
  });
  page.on("websocket", (socket) => {
    socket.on("framereceived", () => report.receivedWebSocketFrames++);
  });
  page.on("request", (request) => {
    const path = new URL(request.url()).pathname;
    if (path === "/api/login" && request.method() === "POST")
      report.loginSubmissions++;
    if (
      /^\/api\/chats\/[^/]+\/messages$/.test(path) &&
      request.method() === "POST"
    )
      report.modelRequests++;
  });
};
const launchChrome = async ({ cleanup = false } = {}) => {
  const next = await lifecycle.launch(
    () =>
      chromium.launchPersistentContext(profile, {
        executablePath: process.env.CHROME_BIN,
        headless: false,
        viewport: null,
        locale: "en-US",
        // 仅私有浏览器恢复 Chrome 原生后台行为，避免自动化默认值掩盖生命周期。
        ignoreDefaultArgs: backgroundMode
          ? [
              "--disable-backgrounding-occluded-windows",
              "--disable-renderer-backgrounding",
            ]
          : [],
        args: [
          "--disable-background-networking",
          "--disable-component-update",
          "--disable-sync",
          "--disable-extensions",
          "--disable-breakpad",
          "--no-first-run",
          "--no-default-browser-check",
          "--no-proxy-server",
          "--window-size=1280,960",
        ],
      }),
    { cleanup },
  );
  next.on("page", watchPage);
  next.pages().forEach(watchPage);
  await next.route("**/*", (request) => {
    if (sameOrigin(request.request().url())) return request.continue();
    report.blockedExternalRequests++;
    return request.abort("blockedbyclient");
  });
  await next.routeWebSocket("**/*", (socket) => {
    if (sameOrigin(socket.url())) socket.connectToServer();
    else {
      report.blockedExternalRequests++;
      socket.close();
    }
  });
  return next;
};
const closeChrome = async () => {
  await lifecycle.close(context); // Playwright 会等待此持久浏览器进程退出。
  context = undefined;
  cdp = undefined;
};
const windowReady = async (page, phase) => {
  const session = await context.newCDPSession(page);
  let last,
    stableKey,
    stable = 0;
  try {
    const identity = await session.send("Page.getAppId");
    const { targetInfo } = await session.send("Target.getTargetInfo");
    const { windowId, bounds } = await cdp.send("Browser.getWindowForTarget", {
      targetId: targetInfo.targetId,
    });
    let identityEvidence = "Page.getAppId";
    if (identity.appId !== manifestId) {
      // 正式离线页没有 manifest；仅允许已验证安装身份的同一 target 和原生窗口。
      assert.equal(identity.appId, undefined, "不得接受另一应用的身份");
      assert.equal(
        phase,
        "screenshot-offline.png",
        "只有正式离线回退文档可缺少 manifest",
      );
      const known = installedPages.get(page);
      assert.equal(known?.appId, manifestId, "必须先验证过本轮真实安装身份");
      assert.equal(
        known.targetId,
        targetInfo.targetId,
        "离线回退不得替换已安装 target",
      );
      assert.equal(
        known.windowId,
        windowId,
        "离线回退必须留在同一原生应用窗口",
      );
      assert.ok(
        await page.locator("#offline-title").isVisible(),
        "必须渲染正式 SW 离线页",
      );
      assert.equal(await page.evaluate(() => navigator.onLine), false);
      identityEvidence = "same-installed-target-offline-fallback";
    }
    if (bounds.windowState !== "normal")
      await cdp.send("Browser.setWindowBounds", {
        windowId,
        bounds: { windowState: "normal" },
      });
    await page.bringToFront();
    const deadline = Date.now() + 10000;
    while (Date.now() < deadline) {
      const { bounds: nativeBounds } = await cdp.send(
        "Browser.getWindowBounds",
        { windowId },
      );
      const metrics = await session.send("Page.getLayoutMetrics");
      const state = await page.evaluate(() => ({
        visibility: document.visibilityState,
        standalone: matchMedia("(display-mode: standalone)").matches,
      }));
      last = {
        phase,
        appId: manifestId,
        documentAppId: identity.appId ?? null,
        identityEvidence,
        windowId,
        nativeBounds,
        ...state,
        layout: metrics.cssLayoutViewport,
        visual: metrics.cssVisualViewport,
      };
      const drawable =
        state.visibility === "visible" &&
        state.standalone &&
        nativeBounds.windowState === "normal" &&
        nativeBounds.width > 0 &&
        nativeBounds.height > 0 &&
        last.layout.clientWidth > 0 &&
        last.layout.clientHeight > 0 &&
        last.visual.clientWidth > 0 &&
        last.visual.clientHeight > 0;
      const key = JSON.stringify(last);
      stable = drawable ? (key === stableKey ? stable + 1 : 1) : 0;
      stableKey = key;
      // 三次真实布局读回稳定后才截图；不设置虚假 viewport 或忽略截图失败。
      if (stable === 3) {
        if (identity.appId === manifestId)
          installedPages.set(page, {
            appId: manifestId,
            targetId: targetInfo.targetId,
            windowId,
          });
        (report.windowReadiness ||= []).push(last);
        return last;
      }
      await delay(100, undefined, { signal: lifecycle.signal });
    }
    throw new Error(
      "真实安装窗口未达到可见且正尺寸的稳定 CDP 布局：" + JSON.stringify(last),
    );
  } finally {
    await session.detach().catch(() => {});
  }
};
const screenshot = async (name) => {
  const state = await windowReady(app, "screenshot-" + name);
  await app.screenshot({
    path: artifactPath(name),
    // 使用实际 CDP 可视区域，避开原生窗口初始化时的零尺寸读数。
    clip: {
      x: 0,
      y: 0,
      width: Math.floor(state.visual.clientWidth),
      height: Math.floor(state.visual.clientHeight),
    },
  });
  (report.screenshots ||= []).push(name);
};
const launchApp = async (index, phase) => {
  lifecycle.check();
  const requestedURL = route(index);
  const { targetId } = await cdp.send("PWA.launch", {
    manifestId,
    url: requestedURL,
  });
  const deadline = Date.now() + 25000;
  while (Date.now() < deadline) {
    for (const page of context.pages()) {
      if (page.isClosed() || !page.url().startsWith(origin + "/")) continue;
      let session;
      try {
        if (
          !(await page.evaluate(
            () => matchMedia("(display-mode: standalone)").matches,
          ))
        )
          continue;
        session = await context.newCDPSession(page);
        const identity = await session.send("Page.getAppId");
        assert.equal(
          identity.appId,
          manifestId,
          "must belong to this profile's random-origin installed app",
        );
        const { targetInfo } = await session.send("Target.getTargetInfo");
        await windowReady(page, "launch-" + phase);
        report.launches.push({
          phase,
          requestedURL,
          requestedTarget: targetId,
          targetId: targetInfo.targetId,
          appId: identity.appId,
          standalone: true,
        });
        return page;
      } catch (error) {
        // 原生启动可能替换临时 target；不以媒体模拟冒充 standalone。
        if (
          !page.isClosed() &&
          !/Target.*closed|Execution context was destroyed/.test(String(error))
        )
          throw error;
      } finally {
        await session?.detach().catch(() => {});
      }
    }
    await delay(100, undefined, { signal: lifecycle.signal });
  }
  throw new Error("No genuine same-origin standalone app window appeared");
};
const ready = async (page, index) => {
  await page.locator(".app").waitFor();
  await page.getByRole("button", { name: "Sign out", exact: true }).waitFor();
  await page.locator(".side-foot").filter({ hasText: username }).waitFor();
  const title = index === 1 ? currentTitle : titles[index];
  await page
    .locator('.nav-chat-open[aria-current="page"] .nav-chat-title')
    .filter({ hasText: title })
    .first()
    .waitFor();
  const state = await page.evaluate(() => ({
    standalone: matchMedia("(display-mode: standalone)").matches,
    worker: navigator.serviceWorker.controller?.scriptURL,
    visibility: document.visibilityState,
    pathname: location.pathname,
    search: location.search,
  }));
  assert.equal(state.standalone, true);
  assert.equal(state.pathname, "/");
  // 正式通知路由会有意消费查询参数，后续核对实际选中的聊天。
  return {
    ...state,
    syntheticAccountVisible: true,
    selectedChat: index + 1,
    selectedTitle: title,
  };
};
const backgroundAndRename = async () => {
  const session = await context.newCDPSession(app);
  let windowId, coveringTarget;
  const background = (report.background = {
    verified: false,
    attempts: [],
    nativeWindowOnly: true,
  });
  const visibility = () => app.evaluate(() => document.visibilityState);
  const waitVisibility = (state) =>
    app.waitForFunction((value) => document.visibilityState === value, state, {
      timeout: 5000,
      polling: 100,
    });
  const attempt = async (method, act) => {
    const entry = { method, before: await visibility(), hidden: false };
    background.attempts.push(entry);
    try {
      await act();
      await waitVisibility("hidden");
      entry.hidden = true;
    } catch (error) {
      if (/permission|denied|EACCES|EPERM/i.test(String(error))) throw error;
      entry.reason = clean(error);
    }
    entry.after = await visibility();
    return entry.hidden;
  };
  try {
    await app.bringToFront();
    // 关闭 Playwright 默认的焦点模拟，而非设置隐藏状态或注入事件。
    // 保持此 CDP session 到真实窗口恢复后，避免 detach 恢复自动化覆盖。
    await session.send("Emulation.setFocusEmulationEnabled", {
      enabled: false,
    });
    background.focusEmulationDisabled = true;
    await waitVisibility("visible");
    const { targetInfo } = await session.send("Target.getTargetInfo");
    const native = await cdp.send("Browser.getWindowForTarget", {
      targetId: targetInfo.targetId,
    });
    windowId = native.windowId;
    let hidden = await attempt("native-minimize", async () => {
      await cdp.send("Browser.setWindowBounds", {
        windowId,
        bounds: { windowState: "minimized" },
      });
      background.minimizedBounds = (
        await cdp.send("Browser.getWindowBounds", { windowId })
      ).bounds;
    });
    if (!hidden) {
      await cdp.send("Browser.setWindowBounds", {
        windowId,
        bounds: { windowState: "normal" },
      });
      await app.bringToFront();
      await waitVisibility("visible");
      // 唯一备选方式：仅在同一私有浏览器创建自有窗口完整遮挡应用。
      hidden = await attempt("owned-window-occlusion", async () => {
        const { bounds } = await cdp.send("Browser.getWindowBounds", {
          windowId,
        });
        ({ targetId: coveringTarget } = await cdp.send("Target.createTarget", {
          url: "about:blank",
          newWindow: true,
          left: bounds.left,
          top: bounds.top,
          width: bounds.width,
          height: bounds.height,
        }));
        await cdp.send("Target.activateTarget", { targetId: coveringTarget });
      });
    }
    if (!hidden) {
      background.status = "skipped-environment";
      background.reason =
        "两种真实窗口方式均未产生 document.visibilityState=hidden；未注入事件、未执行后台改名，不再扩展尝试。";
      return;
    }
    assert.equal(await visibility(), "hidden");
    const response = await fetch(new URL(controlPath, origin), {
      method: "POST",
      redirect: "error",
      signal: lifecycle.signal,
      headers: { Authorization: "Bearer " + controlToken },
    });
    assert.equal(response.status, 204, "只有持令牌的控制端点可修改本夹具聊天");
    assert.equal(await visibility(), "hidden", "改名结束时页面仍须真实隐藏");
    currentTitle = "PWA synthetic renamed while hidden";
    background.hidden = true;
    background.renamedWhileHidden = true;
  } finally {
    try {
      if (coveringTarget)
        await cdp.send("Target.closeTarget", { targetId: coveringTarget });
      if (windowId !== undefined)
        await cdp.send("Browser.setWindowBounds", {
          windowId,
          bounds: { windowState: "normal" },
        });
      await app.bringToFront();
      await waitVisibility("visible");
      background.restoredVisible = true;
    } finally {
      await session.detach();
    }
  }
  await app
    .locator('.nav-chat-open[aria-current="page"] .nav-chat-title')
    .filter({ hasText: currentTitle })
    .first()
    .waitFor();
  background.navigationRefreshed = true;
  background.verified = true;
  background.status = "passed";
};
const appearanceDialog = async () => {
  const trigger = app.getByRole("button", {
    name: "Settings",
    exact: true,
  });
  // 原生缩放或窄窗口会折叠侧栏，必须等正式响应式导航提交，再打开入口。
  await app.waitForFunction(() => {
    const sidebar = document.querySelector(".sidebar");
    const opener = document.querySelector('button[aria-label="Open sidebar"]');
    return matchMedia("(max-width: 900px)").matches
      ? sidebar?.classList.contains("open") || !!opener
      : !sidebar?.classList.contains("open") && (!!opener || !sidebar?.inert);
  });
  if (await trigger.evaluate((node) => !!node.closest("[inert]")))
    await app
      .getByRole("button", { name: "Open sidebar", exact: true })
      .click();
  await trigger.click();
  const dialog = app.getByRole("dialog", {
    name: "Settings",
    exact: true,
  });
  await dialog.waitFor();
  return dialog;
};
const closeAppearance = async (dialog) => {
  await dialog
    .getByRole("button", { name: "Close settings", exact: true })
    .click();
  await dialog.waitFor({ state: "detached" });
};
const personalizationState = () =>
  app.evaluate(() => ({
    textSize: document.documentElement.dataset.textSize,
    paletteBase: document.documentElement.dataset.appearanceThemeStyle,
    accent: document.documentElement.style
      .getPropertyValue("--color-primary")
      .trim(),
  }));
const exerciseTextSizePointer = async (dialog) => {
  const evidence = (report.selectPointer = {
    phase: "首次安装态完整业务窗口",
    cases: [],
    events: [],
  });
  const trace = await app.evaluateHandle(() => {
    const events = [];
    const describe = (node) =>
      node instanceof Element
        ? node.closest('[role="option"]')?.getAttribute("data-value") ||
          node.tagName
        : null;
    const listener = (event) => {
      events.push({
        type: event.type,
        target: describe(event.target),
        related: describe(event.relatedTarget),
        focused: document.hasFocus(),
        menu: !!document.querySelector('[role="listbox"]'),
      });
      if (events.length > 120) events.shift();
    };
    const types = ["pointerdown", "pointerup", "click", "focusin", "focusout"];
    for (const type of types) document.addEventListener(type, listener, true);
    return {
      events,
      dispose() {
        for (const type of types)
          document.removeEventListener(type, listener, true);
      },
    };
  });
  const session = await context.newCDPSession(app);
  const { targetInfo } = await session.send("Target.getTargetInfo");
  const { windowId, bounds: originalBounds } = await cdp.send(
    "Browser.getWindowForTarget",
    { targetId: targetInfo.targetId },
  );
  let settings;
  const setZoom = async (factor) => {
    await settings.evaluate(async (factor) => {
      await chrome.settingsPrivate.setDefaultZoom(factor);
    }, factor);
  };
  const trigger = dialog.locator(
    '[data-personalization-field="text_size"] .custom-select-trigger',
  );
  const list = app.getByRole("listbox", { name: "Text size", exact: true });
  const rawClick = async (locator) => {
    const box = await locator.boundingBox();
    assert.ok(box);
    await app.mouse.click(box.x + box.width / 2, box.y + box.height / 2);
  };
  const select = async (value, { padding = false } = {}) => {
    await trigger.scrollIntoViewIfNeeded();
    await rawClick(trigger);
    assert.equal(await trigger.getAttribute("aria-expanded"), "true");
    const bounds = await list.boundingBox();
    assert.ok(bounds);
    if (padding) {
      // 内边距仍属于菜单；真实指针不能把后续事件穿透到模态框背景。
      await app.mouse.click(bounds.x + 2, bounds.y + bounds.height / 2);
      assert.equal(await trigger.getAttribute("aria-expanded"), "true");
      assert.equal(
        await list.evaluate((node) => node === document.activeElement),
        true,
      );
    }
    let wheel = false;
    if (await list.evaluate((node) => node.scrollHeight > node.clientHeight)) {
      await app.mouse.move(
        bounds.x + bounds.width / 2,
        bounds.y + bounds.height / 2,
      );
      await app.mouse.wheel(0, value === "large" ? 400 : -400);
      await app.waitForFunction((value) => {
        const node = document.querySelector('[role="listbox"]');
        return (
          node &&
          (value === "large"
            ? node.scrollTop + node.clientHeight >= node.scrollHeight - 1
            : node.scrollTop === 0)
        );
      }, value);
      assert.equal(await trigger.getAttribute("aria-expanded"), "true");
      wheel = true;
    }
    // 不使用 locator.click 的稳定性重试或额外帧等待掩盖快速指针时序。
    await rawClick(
      list.getByRole("option", {
        name: value === "large" ? "Large text" : "Normal",
        exact: true,
      }),
    );
    await app.waitForFunction(
      (value) => document.documentElement.dataset.textSize === value,
      value,
    );
    assert.equal(await trigger.getAttribute("aria-expanded"), "false");
    assert.equal(await list.count(), 0);
    return { value, padding, wheel, rawPointer: true };
  };
  try {
    evidence.cases.push(await select("normal", { padding: true }));
    evidence.cases.push(await select("large"));
    await closeAppearance(dialog);
    const normalDPR = await app.evaluate(() => devicePixelRatio);
    settings = await context.newPage();
    await settings.goto("chrome://settings/");
    for (const width of [1280, 640]) {
      await setZoom(1);
      await cdp.send("Browser.setWindowBounds", {
        windowId,
        bounds: { width, height: width === 640 ? 600 : 960 },
      });
      await app.bringToFront();
      await app.waitForFunction(
        ({ width, normalDPR }) =>
          innerWidth === width && devicePixelRatio === normalDPR,
        { width, normalDPR },
      );
      // 上面的读回已验证 1x 基线；不要在下一次异步缩放期间重采样它。
      const baseline = { width, dpr: normalDPR };
      for (const factor of [1, 2]) {
        (evidence.zoomAttempts ||= []).push({ width, factor, baseline });
        await setZoom(factor);
        await app.bringToFront();
        await app.waitForFunction(
          ({ factor, baseline }) =>
            devicePixelRatio === baseline.dpr * factor &&
            Math.abs(innerWidth - baseline.width / factor) <= 1,
          { factor, baseline },
          { timeout: 5000 },
        );
        // 原生 resize/媒体查询仍在切换时先核对已有窗口就绪契约；不改变菜单时序。
        await windowReady(app, `select-${width}-${factor}`);
        dialog = await appearanceDialog();
        const geometry = await app.evaluate(() => ({
          width: innerWidth,
          height: innerHeight,
          dpr: devicePixelRatio,
          standalone: matchMedia("(display-mode: standalone)").matches,
        }));
        const normal = await select("normal", { padding: true });
        const large = await select("large");
        // 快速连续开关由原始鼠标事件驱动，不人为等待动画帧。
        await rawClick(trigger);
        await rawClick(trigger);
        assert.equal(await trigger.getAttribute("aria-expanded"), "false");
        assert.equal(await list.count(), 0);
        evidence.cases.push({
          width,
          factor,
          geometry,
          normal,
          large,
          reopened: true,
          rapidToggle: true,
        });
        await closeAppearance(dialog);
      }
    }
    await setZoom(1);
    await settings.close();
    settings = undefined;
    await cdp.send("Browser.setWindowBounds", {
      windowId,
      bounds: originalBounds,
    });
    await app.bringToFront();
    dialog = await appearanceDialog();
    await trigger.click();
    const owned = await context.newPage();
    try {
      // 只移除自动化焦点覆盖以观察自有原生窗口，不注入 blur 或修改生产焦点逻辑。
      await session.send("Emulation.setFocusEmulationEnabled", {
        enabled: false,
      });
      await owned.bringToFront();
      let observedBlur = false;
      try {
        await app.waitForFunction(() => !document.hasFocus(), undefined, {
          timeout: 2000,
        });
        observedBlur = true;
      } catch (error) {
        if (error.name !== "TimeoutError") throw error;
      }
      await app.bringToFront();
      if (observedBlur) await app.waitForFunction(() => document.hasFocus());
      const menuAfterReturn =
        (await trigger.getAttribute("aria-expanded")) === "true";
      if (menuAfterReturn) await app.keyboard.press("Escape");
      evidence.focusReturn = {
        observedNativeBlur: observedBlur,
        menuAfterReturn,
      };
    } finally {
      await owned.close();
      await session.detach();
    }
    evidence.cases.push(await select("normal"));
    evidence.cases.push(await select("large"));
    evidence.verified = true;
  } finally {
    evidence.finalDOM = await app.evaluate(() => ({
      dialogs: [...document.querySelectorAll("dialog")].map((node) => ({
        className: node.className,
        open: node.open,
        modal: node.matches(":modal"),
      })),
      width: innerWidth,
      dpr: devicePixelRatio,
      active: document.activeElement?.tagName,
    }));
    if (settings) {
      await setZoom(1).catch(() => {});
      await settings.close().catch(() => {});
    }
    await session.detach().catch(() => {});
    evidence.events = await trace.evaluate((state) => {
      state.dispose();
      return state.events;
    });
    await trace.dispose();
  }
};
const exercisePersonalization = async () => {
  const composer = app.locator("#chat-message");
  await composer.fill("PWA synthetic unsent draft");
  const originalInput = await composer.elementHandle();
  try {
    const dialog = await appearanceDialog();
    await dialog
      .getByRole("heading", { name: "Personalization", exact: true })
      .waitFor();
    assert.equal(await dialog.locator(".personalization-settings").count(), 1);
    const size = dialog.locator('[data-personalization-field="text_size"]');
    await size.getByRole("button", { name: "Text size", exact: true }).click();
    await app.keyboard.press("End");
    await app.keyboard.press("Enter");
    await app.waitForFunction(
      () => document.documentElement.dataset.textSize === "large",
    );
    if (process.env.SPOOL_PWA_SELECT_POINTER === "1")
      await exerciseTextSizePointer(dialog);
    const palette = dialog.locator(
      '[data-personalization-field="theme_style"]',
    );
    await palette
      .getByRole("button", { name: "Theme style", exact: true })
      .click();
    await app.getByRole("option", { name: "Forest", exact: true }).click();
    await app.waitForFunction(
      () => document.documentElement.dataset.appearanceThemeStyle === "forest",
    );
    await dialog
      .locator(".personalization-status")
      .getByText("Personalization saved.", { exact: true })
      .waitFor();
    const imported = {
      version: 1,
      name: "PWA business synthetic",
      base: "paper",
      light: { accent: "#397257" },
    };
    await dialog.getByLabel("Import theme", { exact: true }).setInputFiles({
      name: "synthetic.json",
      mimeType: "application/json",
      buffer: Buffer.from(JSON.stringify(imported)),
    });
    const editor = app.getByRole("dialog", {
      name: "Edit custom colors",
      exact: true,
    });
    await editor.waitFor();
    await editor
      .getByRole("button", { name: "Save to library", exact: true })
      .click();
    await editor.waitFor({ state: "detached" });
    assert.equal(
      (await personalizationState()).paletteBase,
      "forest",
      "另存不能隐含应用",
    );
    const record = dialog
      .locator("[data-saved-theme]")
      .filter({ hasText: imported.name });
    await record.waitFor();
    const savedThemeID = await record.getAttribute("data-saved-theme");
    await record
      .getByRole("button", {
        name: "Apply theme: " + imported.name,
        exact: true,
      })
      .click();
    // 正式解析器会为实际背景修正强调色的可读性，不能把原始文件颜色当成最终 DOM 色值。
    const options = await app.evaluate(() => ({
      moreContrast:
        document.documentElement.dataset.appearanceContrast === "more",
      reduceTransparency:
        document.documentElement.dataset.appearanceTransparency === "reduce",
    }));
    const expectedAccent = resolveThemePalette(
      {
        theme_style: "custom",
        custom_colors: { base: imported.base, light: imported.light },
      },
      "light",
      options,
    ).colors["--color-primary"];
    await app.waitForFunction(
      (value) =>
        document.documentElement.style
          .getPropertyValue("--color-primary")
          .trim() === value,
      expectedAccent,
    );
    await record.getByLabel("Selected", { exact: true }).waitFor();
    const downloadReady = app.waitForEvent("download");
    await record
      .getByRole("button", { name: "Export theme", exact: true })
      .click();
    const download = await downloadReady;
    const exported = JSON.parse(await readFile(await download.path(), "utf8"));
    assert.equal(exported.version, imported.version);
    assert.equal(exported.name, imported.name);
    assert.equal(exported.base, imported.base);
    assert.deepEqual(exported.light, imported.light);
    assert.equal(exported.id, undefined);
    assert.equal(exported.revision, undefined);
    report.personalization = {
      verified: true,
      fullBusinessApp: true,
      testOnlyGate: !personalizationSettingsEnabled,
      productionGate: personalizationSettingsEnabled,
      savedThemeID,
      state: await personalizationState(),
      expectedRenderedAccent: expectedAccent,
      keyboardTextSize: true,
      pointerPalette: true,
      importedSavedAppliedExported: true,
      saveDidNotApply: true,
    };
    await screenshot("installed.png");
    await closeAppearance(dialog);
    assert.deepEqual(
      await originalInput.evaluate((node) => ({
        connected: node.isConnected,
        value: node.value,
      })),
      { connected: true, value: "PWA synthetic unsent draft" },
    );
    report.personalization.originalComposerAndDraftPreserved = true;
  } finally {
    await originalInput.dispose();
  }
};
const verifyPersonalization = async (phase) => {
  assert.deepEqual(await personalizationState(), report.personalization.state);
  const dialog = await appearanceDialog();
  const record = dialog
    .locator("[data-saved-theme]")
    .filter({ hasText: "PWA business synthetic" });
  await record.getByLabel("Selected", { exact: true }).waitFor();
  assert.equal(
    await record.getAttribute("data-saved-theme"),
    report.personalization.savedThemeID,
  );
  assert.equal(await dialog.locator("[data-saved-theme]").count(), 1);
  report.personalization[phase] = {
    state: await personalizationState(),
    sameSelectedTheme: true,
  };
  await closeAppearance(dialog);
};
const verifyBusinessTraffic = () => {
  assert.equal(report.loginSubmissions, 1, "business flow must retain its login");
  assert.equal(report.modelRequests, 0);
  assert.ok(
    report.receivedWebSocketFrames > 0,
    "observe real business WebSocket traffic without retaining frame contents",
  );
  assert.deepEqual(report.pageErrors, []);
};
const run = async () => {
  context = await launchChrome();
  cdp = await context.browser().newBrowserCDPSession();
  const tab = await context.newPage();
  await tab.goto(origin);
  await tab.getByLabel("Username", { exact: true }).waitFor();
  const pageCDP = await context.newCDPSession(tab);
  const manifest = await pageCDP.send("Page.getAppManifest");
  await pageCDP.detach();
  assert.deepEqual(manifest.errors, []);
  const parsed = JSON.parse(manifest.data);
  assert.equal(parsed.name, "Spool");
  assert.equal(parsed.display, "standalone");
  assert.equal(new URL(parsed.id, manifest.url).href, manifestId);
  report.manifest = {
    name: parsed.name,
    display: parsed.display,
    id: manifestId,
    url: manifest.url,
  };
  lifecycle.check();
  installAttempted = true; // CDP 安装即使部分失败，也必须尝试卸载。
  await cdp.send("PWA.install", { manifestId, installUrlOrBundleUrl: origin });
  lifecycle.check();
  report.installed = true;
  await cdp.send("PWA.changeAppUserSettings", {
    manifestId,
    displayMode: "standalone",
  });
  app = await launchApp(0, "installed-login");
  await tab.close();
  await app.getByLabel("Username", { exact: true }).fill(username);
  await app.getByLabel("Password", { exact: true }).fill(password);
  await app.getByRole("button", { name: "Enter workspace" }).click();
  report.login = await ready(app, 0);
  assert.equal(
    report.loginSubmissions,
    1,
    "login must use the real form once, with no injected cookies",
  );
  await app.waitForFunction(
    () =>
      navigator.serviceWorker.controller?.scriptURL ===
      new URL("/sw.js", location.origin).href,
  );
  report.login.worker = await app.evaluate(
    () => navigator.serviceWorker.controller.scriptURL,
  );
  if (personalization) await exercisePersonalization();
  else {
    const dialog = await appearanceDialog();
    assert.equal(
      await dialog.locator(".personalization-settings").count(),
      personalizationSettingsEnabled ? 1 : 0,
      "正式 P5 面板必须与生产门控一致",
    );
    assert.equal(
      await dialog.locator(".theme-library-panel").count(),
      personalizationSettingsEnabled ? 1 : 0,
      "正式主题库必须与生产门控一致",
    );
    report.productionGateObservedEnabled = personalizationSettingsEnabled;
    await closeAppearance(dialog);
    await screenshot("installed.png");
  }

  // 在安装态窗口中通过正式入口核查 B4/B5/C1 协商，不授予后台执行权。
  const [acceptance] = await Promise.all([
    app.waitForResponse(
      (response) =>
        new URL(response.url()).origin === origin &&
        new URL(response.url()).pathname.endsWith("/work/acceptance") &&
        response.request().method() === "POST" &&
        response.request().postDataJSON()?.operation === "list",
    ),
    app.getByRole("button", { name: "Work acceptance", exact: true }).click(),
  ]);
  assert.equal(acceptance.ok(), true);
  const capabilities = await acceptance.json();
  for (const key of ["work_overview", "work_recovery", "work_auto_recovery"])
    assert.equal(capabilities[key], true, `production work capability: ${key}`);
  const workDialog = app.getByRole("dialog", {
    name: "Work acceptance",
    exact: true,
  });
  await workDialog
    .getByText("No submitted candidates", { exact: true })
    .waitFor();
  const overview = workDialog.getByRole("region", {
    name: "Work overview",
    exact: true,
  });
  await overview
    .getByText("No work overview available", { exact: true })
    .waitFor();
  assert.equal(await workDialog.getByRole("alert").count(), 0);
  await screenshot("work-acceptance.png");
  await workDialog.getByRole("button", { name: "Close", exact: true }).click();
  await workDialog.waitFor({ state: "hidden" });
  report.workAcceptance = {
    overview: true,
    recovery: true,
    autoRecovery: true,
    authorizationGranted: false,
    screenshot: "work-acceptance.png",
  };

  // 两条指定路由均经正式业务 App 解析，不使用预览路由。
  await app.goto(route(1));
  report.secondRoute = await ready(app, 1);
  if (backgroundMode) {
    await backgroundAndRename();
    assert.equal(report.background.verified, true, report.background.reason);
    verifyBusinessTraffic();
    return;
  }
  // 普通业务生命周期和 P5 联合验收不隐式执行真实隐藏探测。
  report.background = {
    status: "not-in-scope",
    verified: false,
    optIn: "SPOOL_PWA_BACKGROUND=1",
  };
  await app.close();
  app = await launchApp(1, "window-reopened");
  report.reopened = await ready(app, 1);
  if (personalization) await verifyPersonalization("reopened");
  assert.equal(
    report.loginSubmissions,
    1,
    "reopening must retain the synthetic login",
  );

  await closeChrome();
  report.coldStart = {
    previousChromeFullyClosed: true,
    reusedOwnedProfile: true,
    sameOriginAndDatabase: true,
  };
  context = await launchChrome();
  cdp = await context.browser().newBrowserCDPSession();
  app = await launchApp(1, "chrome-cold-start");
  report.coldStart.state = await ready(app, 1);
  if (personalization) await verifyPersonalization("coldStart");
  assert.equal(
    report.coldStart.state.selectedChat,
    report.reopened.selectedChat,
  );
  assert.equal(
    report.loginSubmissions,
    1,
    "cold start must retain the synthetic login",
  );
  await app.waitForFunction(() => !!navigator.serviceWorker.controller);
  await screenshot("cold-start.png");

  await context.setOffline(true);
  await app.reload({ waitUntil: "domcontentloaded" });
  await app.locator("#offline-title").waitFor();
  assert.equal(await app.evaluate(() => navigator.onLine), false);
  report.offline = {
    title: await app.locator("#offline-title").textContent(),
    navigatorOnline: false,
    realWorkerFallback: true,
  };
  await screenshot("offline.png");
  await context.setOffline(false);
  // 正式路由会消费 ?chat；再次进入原深链来恢复选中路由，
  // 不声称默认启动入口自动记忆最后聊天。
  await app.goto(route(1));
  report.restored = await ready(app, 1);
  if (personalization) await verifyPersonalization("networkRestored");
  assert.equal(
    report.restored.selectedChat,
    report.coldStart.state.selectedChat,
  );
  assert.equal(
    report.loginSubmissions,
    1,
    "network recovery must not require signing in again",
  );
  verifyBusinessTraffic();
  await screenshot("restored.png");
  report.businessFlowVerified = true;
};

try {
  await lifecycle.run(run);
} catch (error) {
  failure = error;
  report.error = clean(error);
  if (app && !app.isClosed()) {
    await app
      .screenshot({ path: artifactPath("failure.png"), timeout: 5000 })
      .catch(() => {});
  }
} finally {
  if (lifecycle.signal.aborted) {
    // 中断已关闭业务浏览器；卸载需要单独、受管的恢复浏览器。
    context = undefined;
    cdp = undefined;
  }
  try {
    if (installAttempted) {
      report.cleanup.uninstallAttempted = true;
      if (!context || !cdp) {
        assert.equal(
          liveContexts.size,
          0,
          "原浏览器停止前不能重用同一 profile",
        );
        context = await launchChrome({ cleanup: true });
        cdp = await context.browser().newBrowserCDPSession();
      }
      await context.setOffline(false);
      await cdp.send("PWA.uninstall", { manifestId });
      report.cleanup.uninstalled = true;
    }
  } catch (error) {
    report.cleanup.uninstallError = clean(error);
    failure ||= error;
  }
  await lifecycle.closeAll();
  // 浏览器尚未确认停止时，绝不删除对应 profile。
  if (liveContexts.size === 0) {
    try {
      await rm(profile, { recursive: true, force: true });
      report.cleanup.profileRemoved = true;
    } catch (error) {
      report.cleanup.profileError = clean(error);
      failure ||= error;
    }
  }
  report.passed =
    !failure &&
    report.installed &&
    report.cleanup.uninstalled &&
    report.cleanup.profileRemoved &&
    (backgroundMode
      ? report.background?.verified === true
      : report.businessFlowVerified === true &&
        report.screenshots?.length === 5);
  try {
    await writeFile(
      artifactPath("report.json"),
      JSON.stringify(report, null, 2) + "\n",
      { mode: 0o600 },
    );
  } finally {
    lifecycle.dispose();
  }
}
console.log(
  JSON.stringify({
    passed: report.passed,
    installed: report.installed,
    ...report.cleanup,
  }),
);
if (!report.passed) {
  console.error(
    report.error ||
      report.cleanup.uninstallError ||
      report.cleanup.closeError ||
      report.cleanup.profileError ||
      "business PWA failed",
  );
  process.exitCode = 1;
}
