export type WikiSidebarWidths = { left: number; right: number };
export const defaultWikiWidths: WikiSidebarWidths = { left: 250, right: 250 };
export const wikiSidebarLimits = { min: 220, max: 480 };
export const minimumWikiContentWidth = 440;

export function parseWikiWidths(raw: string | null): WikiSidebarWidths {
  try {
    const value = JSON.parse(raw || "null");
    const width = (side: keyof WikiSidebarWidths) =>
      typeof value?.[side] === "number" && Number.isFinite(value[side])
        ? Math.max(
            wikiSidebarLimits.min,
            Math.min(wikiSidebarLimits.max, value[side]),
          )
        : defaultWikiWidths[side];
    return { left: width("left"), right: width("right") };
  } catch {
    return { ...defaultWikiWidths };
  }
}

// Fit only the displayed widths. Narrowing the window must not replace the
// user's saved sizes, and drawers do not consume the article's layout space.
export function fitWikiWidths(
  widths: WikiSidebarWidths,
  viewport: number,
): WikiSidebarWidths {
  if (viewport <= 720) return widths;
  const rightVisible = viewport > 1150;
  const available = viewport - minimumWikiContentWidth;
  const minimum = wikiSidebarLimits.min * (rightVisible ? 2 : 1);
  const total = widths.left + (rightVisible ? widths.right : 0);
  const flexible = total - minimum;
  const shrink = flexible > 0 ? Math.max(0, total - available) / flexible : 0;
  return {
    left: Math.floor(
      widths.left - (widths.left - wikiSidebarLimits.min) * shrink,
    ),
    right: rightVisible
      ? Math.floor(
          widths.right - (widths.right - wikiSidebarLimits.min) * shrink,
        )
      : widths.right,
  };
}
