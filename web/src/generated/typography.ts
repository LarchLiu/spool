// 由 tools/generate-design-tokens.mjs 生成，请修改 ui/design-tokens.json，不要手工编辑。
export const textSizes = ["small","normal","large"] as const;
export const fontSizeTiers = ["xs","sm","md","lg","xl","2xl","3xl"] as const;
export const typographyRoles = ["text.meta","text.secondary","text.label","text.ui","text.body","text.input","text.heading.sm","text.heading.md","text.heading.lg","text.title","text.code"] as const;
export type TextSize = (typeof textSizes)[number];
export type FontSizeTier = (typeof fontSizeTiers)[number];
export type TypographyRole = (typeof typographyRoles)[number];
function freeze<T>(value: T): T {
  if (value && typeof value === "object") {
    Object.values(value).forEach(freeze);
    Object.freeze(value);
  }
  return value;
}
export const typographyTokens = freeze({
  "colors": {
    "error": {
      "android": "error",
      "web": "--error-text"
    },
    "link": {
      "android": "primary",
      "web": "--color-primary"
    },
    "onPrimary": {
      "android": "onPrimary",
      "web": "--color-on-primary"
    },
    "primary": {
      "android": "text",
      "web": "--text"
    },
    "secondary": {
      "android": "muted",
      "web": "--muted"
    },
    "tertiary": {
      "android": "muted",
      "web": "--muted"
    }
  },
  "defaultTextSize": "normal",
  "editor": {
    "minFontSize": 16,
    "narrowMaxWidth": 720
  },
  "fontSizes": {
    "2xl": {
      "large": 25,
      "normal": 22,
      "small": 20
    },
    "3xl": {
      "large": 29,
      "normal": 26,
      "small": 24
    },
    "lg": {
      "large": 18,
      "normal": 15,
      "small": 14
    },
    "md": {
      "large": 16,
      "normal": 14,
      "small": 13
    },
    "sm": {
      "large": 15,
      "normal": 13,
      "small": 12
    },
    "xl": {
      "large": 21,
      "normal": 18,
      "small": 16
    },
    "xs": {
      "large": 13,
      "normal": 12,
      "small": 11
    }
  },
  "fontWeights": {
    "medium": 500,
    "regular": 400,
    "semibold": 600
  },
  "fonts": {
    "mono": {
      "android": "monospace",
      "web": "ui-monospace, \"SFMono-Regular\", Consolas, \"Liberation Mono\", monospace"
    },
    "serif": {
      "android": "serif",
      "web": "ui-serif, Georgia, \"Times New Roman\", serif"
    },
    "system": {
      "android": "sans-serif",
      "web": "system-ui, -apple-system, BlinkMacSystemFont, \"Segoe UI\", sans-serif"
    }
  },
  "letterSpacing": {
    "default": 0,
    "uppercase": 0.04
  },
  "lineHeights": {
    "compact": 1.4,
    "normal": 1.5,
    "reading": 1.75,
    "relaxed": 1.65,
    "tight": 1.25
  },
  "markdownHeadings": {
    "h1": "text.heading.lg",
    "h2": "text.heading.md",
    "h3": "text.heading.sm",
    "h4": "text.heading.sm",
    "h5": "text.heading.sm",
    "h6": "text.heading.sm"
  },
  "presentation": {
    "cornerScale": {
      "normal": 1,
      "rounded": 1.5,
      "subtle": 0.5
    },
    "densitySpacing": {
      "comfortable": 1.25,
      "compact": 0.75,
      "normal": 1
    },
    "readingSpacing": {
      "compact": 1.5,
      "normal": 1.75,
      "relaxed": 1.9
    },
    "readingWidth": {
      "narrow": 40,
      "normal": 48,
      "wide": 56
    }
  },
  "roles": {
    "text.body": {
      "color": "primary",
      "font": "system",
      "letterSpacing": "default",
      "lineHeight": "reading",
      "size": "lg",
      "weight": "regular"
    },
    "text.code": {
      "color": "primary",
      "font": "mono",
      "letterSpacing": "default",
      "lineHeight": "relaxed",
      "size": "sm",
      "weight": "regular"
    },
    "text.heading.lg": {
      "color": "primary",
      "font": "system",
      "letterSpacing": "default",
      "lineHeight": "tight",
      "size": "2xl",
      "weight": "semibold"
    },
    "text.heading.md": {
      "color": "primary",
      "font": "system",
      "letterSpacing": "default",
      "lineHeight": "compact",
      "size": "xl",
      "weight": "semibold"
    },
    "text.heading.sm": {
      "color": "primary",
      "font": "system",
      "letterSpacing": "default",
      "lineHeight": "compact",
      "size": "lg",
      "weight": "semibold"
    },
    "text.input": {
      "color": "primary",
      "font": "system",
      "letterSpacing": "default",
      "lineHeight": "relaxed",
      "size": "lg",
      "weight": "regular"
    },
    "text.label": {
      "color": "primary",
      "font": "system",
      "letterSpacing": "default",
      "lineHeight": "normal",
      "size": "sm",
      "weight": "medium"
    },
    "text.meta": {
      "color": "tertiary",
      "font": "system",
      "letterSpacing": "default",
      "lineHeight": "normal",
      "size": "xs",
      "weight": "regular"
    },
    "text.secondary": {
      "color": "secondary",
      "font": "system",
      "letterSpacing": "default",
      "lineHeight": "normal",
      "size": "sm",
      "weight": "regular"
    },
    "text.title": {
      "color": "primary",
      "font": "system",
      "letterSpacing": "default",
      "lineHeight": "tight",
      "size": "3xl",
      "weight": "semibold"
    },
    "text.ui": {
      "color": "primary",
      "font": "system",
      "letterSpacing": "default",
      "lineHeight": "normal",
      "size": "md",
      "weight": "regular"
    }
  },
  "spacing": {
    "headingAfter": 0.55,
    "headingBefore": 1.2,
    "listItem": 0.25,
    "paragraph": 0.9
  },
  "version": 1,
  "widths": {
    "contentMaxWidth": {
      "unit": "px",
      "value": 900
    },
    "documentMaxWidth": {
      "unit": "px",
      "value": 900
    },
    "readingMaxWidth": {
      "unit": "em",
      "value": 48
    },
    "wideContentMaxWidth": {
      "unit": "px",
      "value": 900
    }
  }
} as const);
export type TextColorRole = keyof typeof typographyTokens.colors;
export const defaultTextSize: TextSize = typographyTokens.defaultTextSize;
export function isTextSize(value: unknown): value is TextSize {
  return typeof value === "string" && (textSizes as readonly string[]).includes(value);
}
// 读取旧数据或未知模式只回退该字段；主动写入的校验由 P2 偏好入口负责。
export function parseTextSize(value: unknown): TextSize {
  return isTextSize(value) ? value : defaultTextSize;
}
export function resolveTypography(role: TypographyRole, mode: TextSize = defaultTextSize, options: { narrowEditor?: boolean; color?: TextColorRole } = {}) {
  if (!isTextSize(mode)) throw new Error("非法文字大小模式");
  if (!Object.hasOwn(typographyTokens.roles, role)) throw new Error("未知排版角色");
  const definition = typographyTokens.roles[role];
  const colorRole = options.color ?? definition.color;
  if (!Object.hasOwn(typographyTokens.colors, colorRole)) throw new Error("未知文字颜色角色");
  const baseSize = typographyTokens.fontSizes[definition.size][mode];
  const fontSize = options.narrowEditor && role === "text.input" ? Math.max(baseSize, typographyTokens.editor.minFontSize) : baseSize;
  return Object.freeze({
    role, sizeTier: definition.size, mode, fontSize, fontSizeRem: String(fontSize / 16) + "rem",
    fontFamily: typographyTokens.fonts[definition.font].web,
    fontWeight: typographyTokens.fontWeights[definition.weight],
    lineHeight: typographyTokens.lineHeights[definition.lineHeight],
    letterSpacingEm: typographyTokens.letterSpacing[definition.letterSpacing],
    colorRole, color: "var(" + typographyTokens.colors[colorRole].web + ")",
  });
}
