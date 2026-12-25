import { QUOTAS, type RadioOption } from "./protocol.js";

/** 多选只展示可用项；不在挂载或选项变化时隐式改写模型状态。 */
export function normalizeCheckedValues(
  raw: unknown,
  options: RadioOption[],
): string[] {
  const selected = new Set(
    Array.isArray(raw)
      ? raw.filter((value): value is string => typeof value === "string")
      : [],
  );
  return options
    .filter((option) => selected.has(option.value))
    .map((option) => option.value);
}

export function boundedInteger(
  raw: unknown,
  fallback: number,
  min: number,
  max: number,
): number {
  return typeof raw === "number" && Number.isFinite(raw)
    ? Math.min(max, Math.max(min, Math.trunc(raw)))
    : fallback;
}

export function textareaLimit(raw: unknown): number {
  return boundedInteger(
    raw,
    QUOTAS.MAX_TEXTAREA_LENGTH,
    1,
    QUOTAS.MAX_TEXTAREA_LENGTH,
  );
}

export function numberBounds(
  min: unknown,
  max: unknown,
): { min?: number; max?: number } {
  const lower =
    typeof min === "number" && Number.isFinite(min) ? min : undefined;
  const upper =
    typeof max === "number" && Number.isFinite(max) ? max : undefined;
  return lower !== undefined && upper !== undefined && lower > upper
    ? {}
    : { min: lower, max: upper };
}

export function clampNumber(
  value: number,
  bounds: { min?: number; max?: number },
): number {
  const clamped = Math.min(
    bounds.max ?? Infinity,
    Math.max(bounds.min ?? -Infinity, value),
  );
  return clamped === 0 ? 0 : clamped;
}

function decimalPlaces(value: number): number {
  const match = /^([+-]?\d+)(?:\.(\d+))?(?:[eE]([+-]?\d+))?$/.exec(
    String(value),
  );
  if (!match) return 0;
  const frac = match[2]?.length ?? 0;
  const exp = match[3] ? Number(match[3]) : 0;
  return Math.max(0, frac - exp);
}

/** 方向键按步长增减时消除二进制浮点尾数误差，同时保留手输数值本身的小数精度。 */
export function stepNumber(base: number, delta: number): number {
  const next = base + delta;
  if (!Number.isFinite(next)) return next;
  if (next === 0) return 0;
  const places = Math.max(decimalPlaces(base), decimalPlaces(delta));
  if (places > 0 && places <= 12 && Math.abs(next) < 1e15) {
    const rounded = Number(next.toFixed(places));
    return rounded === 0 ? 0 : rounded;
  }
  return next;
}

/** 完整十进制/指数才提交；空值有明确的 null 语义，中间草稿留在宿主。 */
export function parseNumberDraft(
  raw: string,
  bounds: { min?: number; max?: number },
): { ok: true; value: number | null } | { ok: false } {
  const text = raw.trim();
  if (!text) return { ok: true, value: null };
  if (
    text.length > 128 ||
    !/^[+-]?(?:\d+(?:\.\d*)?|\.\d+)(?:[eE][+-]?\d+)?$/.test(text)
  )
    return { ok: false };
  const value = Number(text);
  return Number.isFinite(value)
    ? { ok: true, value: clampNumber(value, bounds) }
    : { ok: false };
}
