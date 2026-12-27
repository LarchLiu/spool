import { appBasePath } from "./app-path";
import {
  defaultTextSize,
  isTextSize,
  parseTextSize,
  type TextSize,
} from "./generated/typography";

export const typographyStorageKey = "spool.typography.v1";
export function scopedTypographyKey(pathname?: string) {
  const base = appBasePath(pathname);
  return (base === "/" ? "" : base) + typographyStorageKey;
}
export type StoredTypography = { text_size: unknown; sequence?: number };
export type TypographySnapshot = Readonly<{
  textSize: TextSize;
  status: "saved" | "pending" | "page-only" | "failed" | "read-only";
  error: string;
}>;
export type TypographyChannel = {
  read: () => StoredTypography | undefined;
  write?: (
    mode: TextSize,
  ) => void | StoredTypography | Promise<void | StoredTypography>;
  subscribe: (refresh: () => void) => () => void;
  allowPageOnly?: boolean;
};

// 同一个入口串行提交；旧响应只更新已保存基线，不覆盖较新的本页选择。
export function createTypographyPreferences(channel: TypographyChannel) {
  let snapshot: TypographySnapshot = Object.freeze({
    textSize: defaultTextSize,
    status: channel.write ? "saved" : "read-only",
    error: "",
  });
  let saved = defaultTextSize;
  let sequence = -1;
  let request = 0;
  let pending = false;
  let pageOnly = false;
  let disposed = false;
  let queue: Promise<void> = Promise.resolve();
  let latestOperation: Promise<void> = queue;
  const listeners = new Set<() => void>();
  function publish(
    textSize: TextSize,
    status: TypographySnapshot["status"],
    error = "",
  ) {
    if (
      disposed ||
      (snapshot.textSize === textSize &&
        snapshot.status === status &&
        snapshot.error === error)
    )
      return;
    snapshot = Object.freeze({ textSize, status, error });
    for (const listener of listeners) listener();
  }
  function accept(value: StoredTypography | undefined) {
    if (value?.sequence !== undefined) {
      if (
        !Number.isSafeInteger(value.sequence) ||
        value.sequence < 0 ||
        value.sequence <= sequence
      )
        return false;
      sequence = value.sequence;
    }
    saved = parseTextSize(value?.text_size);
    return true;
  }
  function refresh() {
    try {
      const accepted = accept(channel.read());
      pageOnly = false;
      if (accepted && !pending)
        publish(saved, channel.write ? "saved" : "read-only");
    } catch {
      if (!pending) {
        pageOnly = !!channel.allowPageOnly;
        publish(
          pageOnly ? snapshot.textSize : saved,
          pageOnly ? "page-only" : "failed",
          "无法读取本地文字大小。",
        );
      }
    }
  }
  // 必须先订阅再取初值，避免宿主事件落在两者之间。
  const stop = channel.subscribe(refresh);
  refresh();
  function update(value: unknown): Promise<void> {
    if (!isTextSize(value))
      return Promise.reject(new Error("非法文字大小模式。"));
    if (disposed) return Promise.reject(new Error("排版偏好入口已关闭。"));
    if (!channel.write)
      return Promise.reject(new Error("此窗口只能读取宿主文字大小。"));
    // 显式选择必须基于最新存储，不能让尚未送达的跨页事件吞掉重置。
    if (!pending) refresh();
    if (value === snapshot.textSize && snapshot.status !== "failed")
      return pending ? latestOperation : queue;
    const id = ++request;
    pending = true;
    const operation = queue.then(async () => {
      try {
        const result = await channel.write!(value);
        if (result) accept(result);
        else saved = value;
        pageOnly = false;
        if (id === request) {
          pending = false;
          publish(saved, "saved");
        }
      } catch (error) {
        if (id === request) {
          pending = false;
          publish(
            pageOnly ? value : saved,
            pageOnly ? "page-only" : "failed",
            pageOnly
              ? "存储不可用，仅本页生效。"
              : "文字大小保存失败，已恢复最后成功值。",
          );
        }
        if (!pageOnly) throw error;
      }
    });
    latestOperation = operation;
    queue = operation.catch(() => {});
    publish(value, "pending");
    return operation;
  }
  return {
    getSnapshot: () => snapshot,
    subscribe: (listener: () => void) => {
      listeners.add(listener);
      return () => {
        listeners.delete(listener);
      };
    },
    update,
    reset: () => update(defaultTextSize),
    refresh,
    destroy: () => {
      disposed = true;
      stop();
      listeners.clear();
    },
  };
}

export function browserTypographyChannel(
  surface: Window,
  key = scopedTypographyKey(surface.location.pathname),
): TypographyChannel {
  let storage: Storage | undefined;
  try {
    storage = surface.localStorage;
  } catch {
    /* 浏览器可能禁用存储；不得改用另一套持久化来源。 */
  }
  return {
    allowPageOnly: true,
    read: () => {
      if (!storage) throw new Error("存储不可用");
      const raw = storage.getItem(key);
      try {
        return JSON.parse(raw ?? "null") ?? undefined;
      } catch {
        return undefined;
      }
    },
    write: (mode) => {
      if (!storage) throw new Error("存储不可用");
      storage.setItem(key, JSON.stringify({ text_size: mode }));
    },
    subscribe: (refresh) => {
      const changed = (event: StorageEvent) => {
        if (
          event.storageArea === storage &&
          (event.key === key || event.key === null)
        )
          refresh();
      };
      const visible = () => {
        if (surface.document.visibilityState !== "hidden") refresh();
      };
      surface.addEventListener("storage", changed);
      surface.addEventListener("focus", refresh);
      surface.addEventListener("pageshow", refresh);
      surface.document.addEventListener("visibilitychange", visible);
      return () => {
        surface.removeEventListener("storage", changed);
        surface.removeEventListener("focus", refresh);
        surface.removeEventListener("pageshow", refresh);
        surface.document.removeEventListener("visibilitychange", visible);
      };
    },
  };
}
