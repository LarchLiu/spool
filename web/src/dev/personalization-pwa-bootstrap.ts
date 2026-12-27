// 安装态验证使用自有临时 profile 的真实存储；不能加载会替换存储的内存预览 bootstrap。
if (!import.meta.env.DEV || document.documentElement.dataset.p5Pwa !== "true")
  throw new Error("PWA 验证只允许从独立开发入口加载。");

await import("./personalization-preview");
await navigator.serviceWorker.register("/sw.js", { scope: "/" });
await navigator.serviceWorker.ready;
if (!navigator.serviceWorker.controller) {
  await new Promise<void>((resolve) => {
    navigator.serviceWorker.addEventListener(
      "controllerchange",
      () => resolve(),
      { once: true },
    );
  });
}
document.documentElement.dataset.pwaReady = "true";
export {};
