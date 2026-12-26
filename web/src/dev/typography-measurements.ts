export function measureTypography(root: HTMLElement) {
  const round = (value: number) => Math.round(value * 100) / 100;
  const nodes = [...root.querySelectorAll<HTMLElement>("[data-typography]")];
  const targets = nodes.flatMap((element) => {
    const id = element.dataset.typography!;
    const descendants = [
      ...element.querySelectorAll<HTMLElement>(
        "h1, h2, h3, h4, h5, h6, p, pre, code, th, td, input, textarea, button, .iui-label, .iui-card-title",
      ),
    ];
    // 第三方控件的字体可能在 Shadow DOM 内，不以宿主字号代替实际内容。
    const shadows: HTMLElement[] = [];
    const visit = (parent: Element | ShadowRoot) => {
      for (const child of parent.querySelectorAll<HTMLElement>("*")) {
        if (child.shadowRoot) {
          shadows.push(
            ...child.shadowRoot.querySelectorAll<HTMLElement>(
              "pre, code, [data-line], [data-column-content]",
            ),
          );
          visit(child.shadowRoot);
        }
      }
    };
    visit(element);
    return [element, ...descendants, ...shadows].map((target, index) => ({
      target,
      id: index ? `${id}/${index}:${target.tagName.toLowerCase()}` : id,
    }));
  });
  const measurements = targets.map(({ target, id }) => {
    const style = getComputedStyle(target);
    const box = target.getBoundingClientRect();
    const tops = new Set<number>();
    const walker = document.createTreeWalker(target, NodeFilter.SHOW_TEXT);
    let node: Node | null;
    while ((node = walker.nextNode())) {
      if (!node.textContent?.trim()) continue;
      const range = document.createRange();
      range.selectNodeContents(node);
      for (const rect of range.getClientRects()) {
        if (rect.width && rect.height) tops.add(Math.round(rect.top));
      }
    }
    const scrollingX = target.scrollWidth > target.clientWidth + 1;
    const scrollingY = target.scrollHeight > target.clientHeight + 1;
    const input =
      target instanceof HTMLInputElement ||
      target instanceof HTMLTextAreaElement;
    return {
      id,
      text: (input ? target.value : target.textContent || "").slice(0, 160),
      fontFamily: style.fontFamily,
      fontSize: style.fontSize,
      fontWeight: style.fontWeight,
      lineHeight: style.lineHeight,
      letterSpacing: style.letterSpacing,
      color: style.color,
      width: round(box.width),
      height: round(box.height),
      availableWidth: round(
        Math.max(
          0,
          target.clientWidth -
            parseFloat(style.paddingLeft) -
            parseFloat(style.paddingRight),
        ),
      ),
      textLineTops: tops.size,
      scrollWidth: target.scrollWidth,
      scrollHeight: target.scrollHeight,
      overflowX: style.overflowX,
      overflowY: style.overflowY,
      horizontalOverflow: scrollingX,
      verticalOverflow: scrollingY,
      clippedX: scrollingX && ["hidden", "clip"].includes(style.overflowX),
      clippedY: scrollingY && ["hidden", "clip"].includes(style.overflowY),
      // 包括预期的长名称省略、八行折叠和可滚动代码；P0 记录而不混同为回归。
      shadowDOM: target.getRootNode() instanceof ShadowRoot,
    };
  });
  const history = root.querySelector<HTMLElement>("[data-typography-history]");
  const viewportTop = history?.getBoundingClientRect().top ?? 0;
  const anchor =
    history &&
    [...history.querySelectorAll<HTMLElement>("[data-anchor-id]")].find(
      (element) => element.getBoundingClientRect().bottom > viewportTop,
    );
  return {
    viewport: {
      width: window.innerWidth,
      height: window.innerHeight,
      devicePixelRatio: window.devicePixelRatio,
    },
    pageHorizontalOverflow: Math.max(
      0,
      document.documentElement.scrollWidth -
        document.documentElement.clientWidth,
    ),
    measurements,
    reading: history
      ? {
          anchorId: anchor?.dataset.anchorId ?? null,
          offset: anchor
            ? round(anchor.getBoundingClientRect().top - viewportTop)
            : null,
          followingLatest:
            history.scrollHeight - history.clientHeight - history.scrollTop <=
            2,
          scrollTop: round(history.scrollTop),
        }
      : null,
  };
}
