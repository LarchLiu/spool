export type PanelSide = "left" | "right";
export type PanelLayout = {
  leftOpen: boolean;
  rightOpen: boolean;
  leftWidth: number;
  rightWidth: number;
};
export const defaultPanelLayout: PanelLayout = {
  leftOpen: true,
  rightOpen: true,
  leftWidth: 298,
  rightWidth: 360,
};
export const panelLimits = {
  left: { min: 220, max: 480 },
  right: { min: 280, max: 720 },
};
export const panelStorageKey = "spool.panel-layout.v1";
export const previewSplitStorageKey = "spool.file-preview-split.v1";
export const defaultFileTreeFraction = 0.32;
export const previewSplitHandleHeight = 8;

export function previewSplitLimits(height: number) {
  const available = height - previewSplitHandleHeight;
  if (!Number.isFinite(available) || available <= 0)
    return { min: 0.15, max: 0.8 };
  return {
    min: Math.max(0.15, Math.min(120, available / 2) / available),
    max: Math.min(0.8, 1 - Math.min(160, available / 2) / available),
  };
}

export function previewTreeFraction(value: number, height = 0) {
  const { min, max } = previewSplitLimits(height);
  return Math.max(
    min,
    Math.min(max, Number.isFinite(value) ? value : defaultFileTreeFraction),
  );
}

export function parsePreviewSplit(raw: string | null) {
  try {
    const value: unknown = JSON.parse(raw || "null");
    return previewTreeFraction(
      typeof value === "number" ? value : defaultFileTreeFraction,
    );
  } catch {
    return defaultFileTreeFraction;
  }
}

export function panelWidth(side: PanelSide, value: number) {
  const { min, max } = panelLimits[side];
  return Math.max(
    min,
    Math.min(
      max,
      Number.isFinite(value) ? value : defaultPanelLayout[`${side}Width`],
    ),
  );
}

// Keep 400px for composer labels, plus its border, gutters and history scrollbar.
// Fit a rendered copy so resizing never overwrites the user's saved panel layout.
export function fitPanelLayout(
  layout: PanelLayout,
  viewportWidth: number,
  preferredSide: PanelSide = "left",
  scrollbarWidth = 0,
): PanelLayout {
  if (viewportWidth <= 900) return layout;
  const fitted = { ...layout };
  const available =
    viewportWidth -
    Math.ceil(402 + Math.max(26, viewportWidth * 0.04) * 2 + scrollbarWidth);
  const minimum = () =>
    (fitted.leftOpen ? panelLimits.left.min : 0) +
    (fitted.rightOpen ? panelLimits.right.min : 0);
  for (const side of [
    preferredSide === "left" ? "right" : "left",
    preferredSide,
  ] as const) {
    if (minimum() > available) fitted[`${side}Open`] = false;
  }
  fitted.leftWidth = Math.max(
    panelLimits.left.min,
    Math.min(layout.leftWidth, viewportWidth * 0.3),
  );
  fitted.rightWidth = Math.max(
    panelLimits.right.min,
    Math.min(layout.rightWidth, viewportWidth * 0.42),
  );
  const total =
    (fitted.leftOpen ? fitted.leftWidth : 0) +
    (fitted.rightOpen ? fitted.rightWidth : 0);
  const flexible = total - minimum();
  const shrink = flexible > 0 ? Math.max(0, total - available) / flexible : 0;
  for (const side of ["left", "right"] as const) {
    if (fitted[`${side}Open`]) {
      fitted[`${side}Width`] = Math.floor(
        fitted[`${side}Width`] -
          (fitted[`${side}Width`] - panelLimits[side].min) * shrink,
      );
    }
  }
  return fitted;
}

export function parsePanelLayout(raw: string | null): PanelLayout {
  try {
    const value = JSON.parse(raw || "null");
    if (!value || typeof value !== "object") return { ...defaultPanelLayout };
    return {
      leftOpen: typeof value.leftOpen === "boolean" ? value.leftOpen : true,
      rightOpen: typeof value.rightOpen === "boolean" ? value.rightOpen : true,
      leftWidth: panelWidth("left", value.leftWidth),
      rightWidth: panelWidth("right", value.rightWidth),
    };
  } catch {
    return { ...defaultPanelLayout };
  }
}
