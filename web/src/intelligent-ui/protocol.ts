export type JsonPrimitive = string | number | boolean | null;
export type JsonValue =
  JsonPrimitive | JsonValue[] | { [key: string]: JsonValue };

export const ALLOWED_COMPONENTS = [
  "Stack",
  "Row",
  "Card",
  "Text",
  "Stat",
  "Badge",
  "Button",
  "Slider",
  "Select",
  "RadioGroup",
  "Checkbox",
  "Switch",
  "CheckboxGroup",
  "Segmented",
  "NumberInput",
  "Textarea",
  "Input",
  "Table",
  "BarChart",
  "LineChart",
  "PieChart",
] as const;

export type AllowedComponent = (typeof ALLOWED_COMPONENTS)[number];

export const ALLOWED_COMPONENT_SET = new Set<string>(ALLOWED_COMPONENTS);

export const QUOTAS = {
  MAX_SOURCE_BYTES: 64 * 1024,
  MAX_NODES: 500,
  MAX_DEPTH: 24,
  MAX_TREE_BYTES: 256 * 1024,
  MAX_HANDLERS: 64,
  MAX_EVENT_ARG_BYTES: 16 * 1024,
  MAX_SCOPE_KEYS: 64,
  MAX_SCOPE_VALUE_BYTES: 64 * 1024,
  MAX_SCOPE_TOTAL_BYTES: 256 * 1024,
  MAX_TOTAL_SNAPSHOT_BYTES: 4 * 1024 * 1024,
  MAX_CACHED_SCOPES: 32,
  MAX_ACTIVE_BLOCKS: 12,
  MAX_SELECT_OPTIONS: 50,
  MAX_RADIO_OPTIONS: 50,
  MAX_CHECKBOX_OPTIONS: 50,
  MAX_SEGMENTED_OPTIONS: 8,
  MAX_TEXTAREA_LENGTH: 8192,
  MAX_TABLE_COLUMNS: 12,
  MAX_TABLE_ROWS: 200,
  MAX_RENDER_COST: 12_000,
  SOFT_INTERRUPT_MS: 200,
  HARD_WATCHDOG_MS: 800,
  MAX_RESTARTS_PER_MIN: 2,
  RESTART_WINDOW_MS: 60_000,
  QUICKJS_MEMORY_BYTES: 16 * 1024 * 1024,
  QUICKJS_STACK_BYTES: 512 * 1024,
} as const;

export const HANDLER_MARKER = "__iui_handler__" as const;

export type HandlerRef = {
  [HANDLER_MARKER]: string;
};

export type VPropValue = JsonValue | HandlerRef;

export type VElement = {
  type: AllowedComponent;
  props: Record<string, VPropValue>;
  children: VNode[];
};

export type VNode = VElement | string | number;

export type ExecutionPhase = "compile" | "render" | "event";

export type WorkerRequest =
  | {
      type: "mount";
      requestId: number;
      scopeId: string;
      blockId: string;
      instanceId: string;
      source: string;
      /** 未闭合围栏仅执行经过结构补齐的有效前缀。 */
      pending?: boolean;
      revision?: number;
      initialValues?: Record<string, JsonValue>;
      /** 声明初值独立于可变当前值，随宿主快照恢复。 */
      initialDefaults?: Record<string, JsonValue>;
    }
  | {
      type: "update";
      requestId: number;
      scopeId: string;
      blockId: string;
      instanceId: string;
      source: string;
      pending?: boolean;
      revision?: number;
      initialValues?: Record<string, JsonValue>;
      /** 声明初值独立于可变当前值，随宿主快照恢复。 */
      initialDefaults?: Record<string, JsonValue>;
    }
  | {
      type: "event";
      requestId: number;
      scopeId: string;
      blockId: string;
      instanceId: string;
      handlerId: string;
      eventSeq: number;
      args: JsonValue[];
    }
  | {
      type: "unmount";
      requestId: number;
      scopeId: string;
      blockId: string;
      instanceId: string;
    }
  | {
      /** Restore host-acknowledged state after revoking an in-flight event. */
      type: "restoreScope";
      requestId: number;
      scopeId: string;
      blockId: string;
      instanceId: string;
      values: Record<string, JsonValue>;
      defaults?: Record<string, JsonValue>;
    }
  | {
      type: "disposeScope";
      requestId: number;
      scopeId: string;
    };

export type WorkerResponse =
  | {
      /** 尚无可执行前缀，或候选被拒绝；不会撤销上一版已接受的画面。 */
      type: "pending";
      requestId: number;
      scopeId: string;
      blockId: string;
      instanceId: string;
      revision?: number;
    }
  | {
      type: "ready";
    }
  | {
      type: "boot_error";
      message: string;
    }
  | {
      type: "started";
      requestId: number;
      scopeId: string;
      blockId: string;
      instanceId: string;
      phase: ExecutionPhase;
    }
  | {
      type: "finished";
      requestId: number;
      scopeId: string;
      blockId: string;
      instanceId: string;
      phase: ExecutionPhase;
    }
  | {
      type: "render";
      requestId: number;
      /** 已接受的源码修订；事件触发的重绘继续携带该版本。 */
      revision?: number;
      scopeId: string;
      blockId: string;
      instanceId: string;
      stateVersion: number;
      ackSeq?: number;
      tree: VNode | null;
      scopeValues?: Record<string, JsonValue>;
      scopeDefaults?: Record<string, JsonValue>;
      defaultConflicts?: string[];
    }
  | {
      type: "error";
      requestId: number;
      scopeId: string;
      blockId: string;
      instanceId: string;
      phase: ExecutionPhase;
      message: string;
      /** 源码、执行或资源硬限制命中后，仅允许用户手动重试。 */
      hard?: boolean;
      ackSeq?: number;
    }
  | {
      type: "commit";
      requestId: number;
      scopeId: string;
      blockId: string;
      instanceId: string;
      stateVersion: number;
      scopeValues: Record<string, JsonValue>;
      scopeDefaults?: Record<string, JsonValue>;
    }
  | {
      type: "ack";
      requestId: number;
      scopeId: string;
      blockId: string;
      instanceId: string;
      ackSeq: number;
    }
  | {
      type: "done";
      requestId: number;
      ok: boolean;
      message?: string;
    };

const FORBIDDEN_KEYS = new Set(["__proto__", "constructor", "prototype"]);

const FORBIDDEN_PROP_KEYS = new Set([
  "__proto__",
  "constructor",
  "prototype",
  "className",
  "class",
  "style",
  "dangerouslySetInnerHTML",
  "innerHTML",
  "outerHTML",
  "href",
  "src",
  "srcDoc",
]);

const ALLOWED_EVENT_PROPS = new Set(["onClick", "onChange"]);

export function byteLength(text: string): number {
  return new TextEncoder().encode(text).byteLength;
}

export type RadioOption = { label: string; value: string };

/** 单选组只显示有效且 value 唯一的选项；不把非法值转换成另一个选择。 */
export function normalizeRadioOptions(
  raw: unknown,
  limit: number = QUOTAS.MAX_RADIO_OPTIONS,
): RadioOption[] {
  if (!Array.isArray(raw)) return [];
  const options: RadioOption[] = [];
  const seen = new Set<string>();
  for (const item of raw) {
    if (options.length >= limit) break;
    const value = typeof item === "string" ? item : item?.value;
    const label = typeof item === "string" ? item : (item?.label ?? value);
    if (
      typeof value !== "string" ||
      typeof label !== "string" ||
      !label.trim() ||
      seen.has(value)
    )
      continue;
    seen.add(value);
    options.push({ label, value });
  }
  return options;
}

export function isHandlerRef(value: unknown): value is HandlerRef {
  if (!value || typeof value !== "object" || Array.isArray(value)) return false;
  const keys = Object.keys(value);
  return (
    keys.length === 1 &&
    keys[0] === HANDLER_MARKER &&
    typeof (value as HandlerRef)[HANDLER_MARKER] === "string" &&
    (value as HandlerRef)[HANDLER_MARKER].length > 0
  );
}

/** 仅由宿主配额检查构造，guest 的异常文本不能伪造资源分类。 */
export class ResourceLimitError extends Error {}

export function sanitizeJsonValue(
  value: unknown,
  maxBytes?: number,
  depth = 0,
):
  | { ok: true; value: JsonValue; error?: undefined; resource?: undefined }
  | { ok: false; value?: undefined; error: string; resource?: true } {
  if (depth > 16) {
    return {
      ok: false,
      error: "JSON value exceeds maximum nesting depth",
      resource: true,
    };
  }
  if (value === null) return { ok: true, value: null };
  if (typeof value === "boolean" || typeof value === "string") {
    if (
      maxBytes !== undefined &&
      byteLength(JSON.stringify(value)) > maxBytes
    ) {
      return {
        ok: false,
        error: "JSON value exceeds byte limit",
        resource: true,
      };
    }
    return { ok: true, value };
  }
  if (typeof value === "number") {
    if (!Number.isFinite(value)) {
      return { ok: false, error: "Non-finite number is not allowed" };
    }
    return { ok: true, value };
  }
  if (Array.isArray(value)) {
    const out: JsonValue[] = [];
    for (let i = 0; i < value.length; i++) {
      const item = sanitizeJsonValue(value[i], undefined, depth + 1);
      if (!item.ok) return item;
      out.push(item.value);
    }
    if (maxBytes !== undefined && byteLength(JSON.stringify(out)) > maxBytes) {
      return {
        ok: false,
        error: "JSON value exceeds byte limit",
        resource: true,
      };
    }
    return { ok: true, value: out };
  }
  if (typeof value === "object") {
    const out: { [key: string]: JsonValue } = Object.create(null);
    const plain: { [key: string]: JsonValue } = {};
    for (const key of Object.keys(value as Record<string, unknown>)) {
      if (FORBIDDEN_KEYS.has(key)) {
        return { ok: false, error: `Forbidden key: ${key}` };
      }
      const raw = (value as Record<string, unknown>)[key];
      if (raw === undefined) continue;
      const entry = sanitizeJsonValue(raw, undefined, depth + 1);
      if (!entry.ok) return entry;
      out[key] = entry.value;
      plain[key] = entry.value;
    }
    if (
      maxBytes !== undefined &&
      byteLength(JSON.stringify(plain)) > maxBytes
    ) {
      return {
        ok: false,
        error: "JSON value exceeds byte limit",
        resource: true,
      };
    }
    return { ok: true, value: plain };
  }
  return { ok: false, error: `Unsupported value type: ${typeof value}` };
}

export function validateTree(
  raw: unknown,
):
  | { ok: true; tree: VNode | null; error?: undefined; resource?: undefined }
  | { ok: false; tree?: undefined; error: string; resource?: true } {
  if (raw === null || raw === undefined || raw === false || raw === true) {
    return { ok: true, tree: null };
  }
  let nodeCount = 0;
  let handlerCount = 0;
  let renderCost = 0;

  function charge(cost: number): void {
    renderCost += cost;
    if (renderCost > QUOTAS.MAX_RENDER_COST) {
      throw new ResourceLimitError(
        `UI render cost exceeds limit (${QUOTAS.MAX_RENDER_COST})`,
      );
    }
  }

  function visit(node: unknown, depth: number): VNode | null {
    if (node === null || node === undefined || typeof node === "boolean") {
      return null;
    }
    if (depth > QUOTAS.MAX_DEPTH) {
      throw new ResourceLimitError(
        `UI tree depth exceeds limit (${QUOTAS.MAX_DEPTH})`,
      );
    }
    if (typeof node === "string") {
      nodeCount++;
      if (nodeCount > QUOTAS.MAX_NODES) {
        throw new ResourceLimitError(
          `UI tree node count exceeds limit (${QUOTAS.MAX_NODES})`,
        );
      }
      return node;
    }
    if (typeof node === "number") {
      if (!Number.isFinite(node)) {
        throw new Error("Non-finite number in UI tree");
      }
      nodeCount++;
      if (nodeCount > QUOTAS.MAX_NODES) {
        throw new ResourceLimitError(
          `UI tree node count exceeds limit (${QUOTAS.MAX_NODES})`,
        );
      }
      return node;
    }
    if (!node || typeof node !== "object" || Array.isArray(node)) {
      throw new Error("Invalid UI tree node");
    }
    const candidate = node as {
      type?: unknown;
      props?: unknown;
      children?: unknown;
    };
    if (
      typeof candidate.type !== "string" ||
      !ALLOWED_COMPONENT_SET.has(candidate.type)
    ) {
      throw new Error(`Component not allowed: ${String(candidate.type)}`);
    }
    nodeCount++;
    if (nodeCount > QUOTAS.MAX_NODES) {
      throw new ResourceLimitError(
        `UI tree node count exceeds limit (${QUOTAS.MAX_NODES})`,
      );
    }
    const props: Record<string, VPropValue> = {};
    if (
      candidate.props &&
      typeof candidate.props === "object" &&
      !Array.isArray(candidate.props)
    ) {
      for (const key of Object.keys(
        candidate.props as Record<string, unknown>,
      )) {
        if (FORBIDDEN_PROP_KEYS.has(key)) continue;
        const val = (candidate.props as Record<string, unknown>)[key];
        if (val === undefined) continue;
        if (isHandlerRef(val)) {
          if (!ALLOWED_EVENT_PROPS.has(key)) continue;
          handlerCount++;
          if (handlerCount > QUOTAS.MAX_HANDLERS) {
            throw new ResourceLimitError(
              `UI tree handler count exceeds limit (${QUOTAS.MAX_HANDLERS})`,
            );
          }
          props[key] = { [HANDLER_MARKER]: val[HANDLER_MARKER] };
        } else {
          const clean = sanitizeJsonValue(val);
          if (!clean.ok) {
            throw new (clean.resource ? ResourceLimitError : Error)(
              `Invalid prop "${key}": ${clean.error}`,
            );
          }
          props[key] = clean.value;
        }
      }
    }
    // 虚拟节点会展开为多个受信 DOM；按整个块累计，不能仅限制单个 Table。
    charge(16);
    if (candidate.type === "Table") {
      const columns = Array.isArray(props.columns)
        ? Math.min(props.columns.length, QUOTAS.MAX_TABLE_COLUMNS)
        : 0;
      const rows = Array.isArray(props.rows)
        ? Math.min(props.rows.length, QUOTAS.MAX_TABLE_ROWS)
        : 0;
      charge(8 + columns * 2 + Math.max(1, rows) * (1 + columns * 2));
    } else if (candidate.type === "Select") {
      charge(
        8 *
          Math.min(
            Array.isArray(props.options) ? props.options.length : 0,
            QUOTAS.MAX_SELECT_OPTIONS,
          ),
      );
    } else if (
      ["RadioGroup", "CheckboxGroup", "Segmented"].includes(candidate.type)
    ) {
      const limit = candidate.type === "Segmented"
        ? QUOTAS.MAX_SEGMENTED_OPTIONS
        : candidate.type === "CheckboxGroup"
          ? QUOTAS.MAX_CHECKBOX_OPTIONS
          : QUOTAS.MAX_RADIO_OPTIONS;
      charge(8 * normalizeRadioOptions(props.options, limit).length);
    } else if (["BarChart", "LineChart", "PieChart"].includes(candidate.type)) {
      charge(
        64 +
          16 * Math.min(Array.isArray(props.data) ? props.data.length : 0, 48),
      );
    }
    const children: VNode[] = [];
    if (Array.isArray(candidate.children)) {
      for (const rawChild of candidate.children) {
        const child = visit(rawChild, depth + 1);
        if (child !== null) children.push(child);
      }
    }
    return {
      type: candidate.type as AllowedComponent,
      props,
      children,
    };
  }

  try {
    const tree = visit(raw, 0);
    if (tree !== null) {
      const bytes = byteLength(JSON.stringify(tree));
      if (bytes > QUOTAS.MAX_TREE_BYTES) {
        return {
          ok: false,
          error: `Serialized UI tree exceeds limit (${QUOTAS.MAX_TREE_BYTES} bytes)`,
          resource: true,
        };
      }
    }
    return { ok: true, tree };
  } catch (err) {
    return {
      ok: false,
      error: err instanceof Error ? err.message : String(err),
      ...(err instanceof ResourceLimitError ? { resource: true as const } : {}),
    };
  }
}
