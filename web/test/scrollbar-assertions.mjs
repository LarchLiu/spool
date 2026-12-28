import assert from "node:assert/strict";

// 检查真实溢出区域（包括代码 Shadow DOM），不是匹配 CSS 源码声明。
export async function assertThinScrollbars(page, mode) {
  const { scrollers, nativeSize } = await page.evaluate(() => {
    // 标准 thin 由浏览器决定实际厚度，不能把 WebKit 后备的 6px 当作其占位尺寸。
    const probe = document.createElement("div");
    probe.style.cssText =
      "position:fixed;left:-1000px;top:0;width:100px;height:100px;overflow:scroll;visibility:hidden;scrollbar-color:black transparent;scrollbar-width:auto";
    document.body.append(probe);
    let nativeSize;
    try {
      const normal = probe.offsetWidth - probe.clientWidth;
      probe.style.scrollbarWidth = "thin";
      nativeSize = { normal, thin: probe.offsetWidth - probe.clientWidth };
    } finally {
      probe.remove();
    }
    const nodes = [];
    const walk = (root) => {
      for (const node of root.querySelectorAll("*")) {
        nodes.push(node);
        if (node.shadowRoot) walk(node.shadowRoot);
      }
    };
    walk(document);
    const scrollers = nodes.flatMap((node) => {
      const style = getComputedStyle(node);
      const vertical =
        /^(auto|scroll)$/.test(style.overflowY) &&
        node.scrollHeight > node.clientHeight + 1;
      const horizontal =
        /^(auto|scroll)$/.test(style.overflowX) &&
        node.scrollWidth > node.clientWidth + 1;
      if ((!vertical && !horizontal) || !node.getClientRects().length) return [];
      const bar = getComputedStyle(node, "::-webkit-scrollbar");
      const thumb = getComputedStyle(node, "::-webkit-scrollbar-thumb");
      return [{
        name: node.className || node.tagName,
        shadow: node.getRootNode() instanceof ShadowRoot,
        width: style.scrollbarWidth,
        color: style.scrollbarColor,
        fallbackWidth: bar.width,
        fallbackHeight: bar.height,
        radius: thumb.borderRadius,
        vertical,
        horizontal,
        // overlay 滚动条不占布局空间；非 overlay 也不能退回粗条。
        gutter: vertical
          ? node.offsetWidth - node.clientWidth -
            parseFloat(style.borderLeftWidth) - parseFloat(style.borderRightWidth)
          : 0,
        horizontalGutter: horizontal
          ? node.offsetHeight - node.clientHeight -
            parseFloat(style.borderTopWidth) - parseFloat(style.borderBottomWidth)
          : 0,
      }];
    });
    return { scrollers, nativeSize };
  });
  assert.ok(nativeSize.thin <= nativeSize.normal, "浏览器的细条不能比默认条更粗");
  const visible = scrollers.filter((entry) => entry.width !== "none");
  assert.ok(visible.length > 0, "必须存在真实溢出的生产滚动区域");
  const thumb = mode === "dark" ? "rgb(65, 66, 61)" : "rgb(218, 221, 211)";
  for (const entry of visible) {
    assert.equal(entry.width, "thin", `${entry.name} 不能使用默认粗条`);
    assert.equal(entry.color, `${thumb} rgba(0, 0, 0, 0)`, `${entry.name} 配色必须统一`);
    assert.equal(entry.fallbackWidth, "6px", `${entry.name} WebKit 纵条`);
    assert.equal(entry.fallbackHeight, "6px", `${entry.name} WebKit 横条`);
    assert.equal(entry.radius, "3px", `${entry.name} 滑块圆角`);
    assert.ok(
      entry.gutter <= nativeSize.thin + 1,
      `${entry.name} 实际纵条占位不能超过浏览器细条：${entry.gutter}/${nativeSize.thin}`,
    );
    assert.ok(
      entry.horizontalGutter <= nativeSize.thin + 1,
      `${entry.name} 实际横条占位不能超过浏览器细条：${entry.horizontalGutter}/${nativeSize.thin}`,
    );
  }
  return scrollers;
}
