import { appBasePath } from "./app-path";
import { parseThemeFile, type ThemeFile } from "./theme-file";
import type { AppearancePreferences } from "./appearance-preferences";

export type ThemeLibraryRecord = Readonly<{
  id: string;
  theme: ThemeFile;
  revision: number;
}>;
export type ThemeLibrarySnapshot = Readonly<{
  themes: readonly ThemeLibraryRecord[];
  status: "saved" | "pending" | "failed" | "read-only";
  error: string;
  available: boolean;
}>;
export type StoredThemeLibrary = {
  themes: readonly ThemeLibraryRecord[];
  sequence?: number;
  read_only?: boolean;
  error?: string;
  record?: ThemeLibraryRecord;
};
export type ThemeLibraryCommand =
  | { kind: "create"; theme: ThemeFile }
  | { kind: "rename"; id: string; name: string; expectedRevision: number }
  | { kind: "duplicate" | "remove"; id: string; expectedRevision: number };
export type ThemeLibraryChannel = {
  read(): StoredThemeLibrary | undefined;
  write?(
    command: ThemeLibraryCommand,
  ): StoredThemeLibrary | Promise<StoredThemeLibrary>;
  subscribe(refresh: () => void): () => void;
  reload?(): StoredThemeLibrary | Promise<StoredThemeLibrary>;
};
export type ThemeLibraryStore = ReturnType<typeof createThemeLibrary>;
export const themeLibraryStorageKey = "spool.theme-library.v1";
export function scopedThemeLibraryKey(pathname?: string): string {
  const base = appBasePath(pathname);
  return (base === "/" ? "" : base) + themeLibraryStorageKey;
}
function freezeRecords(
  themes: readonly ThemeLibraryRecord[],
): readonly ThemeLibraryRecord[] {
  const ids = new Set<string>();
  return Object.freeze(
    themes.map((record) => {
      if (
        !record ||
        typeof record.id !== "string" ||
        !/^[A-Za-z0-9_-]{1,128}$/.test(record.id) ||
        ids.has(record.id) ||
        !Number.isSafeInteger(record.revision) ||
        record.revision < 1
      )
        throw new Error("非法本地主题记录。");
      ids.add(record.id);
      return Object.freeze({
        id: record.id,
        revision: record.revision,
        theme: parseThemeFile(JSON.stringify(record.theme)),
      });
    }),
  );
}
export function createThemeLibrary(channel: ThemeLibraryChannel) {
  let snapshot: ThemeLibrarySnapshot = Object.freeze({
    themes: Object.freeze([]),
    status: channel.write ? "saved" : "read-only",
    error: "",
    available: false,
  });
  let sequence = -1,
    pending = 0,
    disposed = false;
  let readOnly = !channel.write;
  let queue = Promise.resolve();
  const listeners = new Set<() => void>();
  function publish(
    status: ThemeLibrarySnapshot["status"],
    error = "",
    themes = snapshot.themes,
    available = snapshot.available,
  ) {
    if (
      disposed ||
      JSON.stringify([themes, status, error, available]) ===
        JSON.stringify([
          snapshot.themes,
          snapshot.status,
          snapshot.error,
          snapshot.available,
        ])
    )
      return;
    snapshot = Object.freeze({ themes, status, error, available });
    for (const listener of listeners) listener();
  }
  function accept(value: StoredThemeLibrary | undefined) {
    if (!value) return;
    if (value.error) throw new Error(value.error);
    if (
      value.sequence !== undefined &&
      (!Number.isSafeInteger(value.sequence) ||
        value.sequence < 0 ||
        value.sequence < sequence)
    )
      return;
    const themes = value.read_only
      ? snapshot.themes
      : freezeRecords(value.themes);
    if (value.sequence !== undefined) sequence = value.sequence;
    readOnly = !channel.write || !!value.read_only;
    publish(
      readOnly ? "read-only" : pending ? "pending" : "saved",
      value.read_only ? "较新版本的主题库只读，未覆盖原数据。" : "",
      themes,
      !value.read_only,
    );
  }
  function refresh() {
    if (disposed) return;
    try {
      accept(channel.read());
    } catch {
      publish("failed", "无法读取本地主题库，已保留最后成功值。");
    }
  }
  function reload() {
    refresh();
    if (disposed || !channel.reload) return;
    return Promise.resolve()
      .then(() => channel.reload!())
      .then(accept)
      .catch(() => publish("failed", "无法读取本地主题库，已保留最后成功值。"));
  }
  const stop = channel.subscribe(refresh);
  refresh();
  function mutate(
    command: ThemeLibraryCommand,
  ): Promise<ThemeLibraryRecord | undefined> {
    if (disposed || !channel.write)
      return Promise.reject(new Error("主题库只读。"));
    pending++;
    const operation = queue.then(async () => {
      try {
        // 每次执行前读取权威版本，故障或未来版本绝不能用缓存覆盖。
        accept(channel.read());
        if (readOnly) throw new Error("主题库只读。");
        const result = await channel.write!(command);
        accept(result);
        return result.record ? freezeRecords([result.record])[0] : undefined;
      } catch (error) {
        publish(
          "failed",
          error instanceof Error ? error.message : "主题库保存失败。",
        );
        throw error;
      } finally {
        pending--;
        if (!pending && snapshot.status === "pending")
          publish(readOnly ? "read-only" : "saved");
      }
    });
    queue = operation.then(
      () => {},
      () => {},
    );
    publish("pending");
    return operation;
  }
  return {
    getSnapshot: () => snapshot,
    subscribe(listener: () => void) {
      listeners.add(listener);
      return () => {
        listeners.delete(listener);
      };
    },
    refresh: reload,
    destroy() {
      disposed = true;
      stop();
      listeners.clear();
    },
    async create(theme: ThemeFile) {
      return (await mutate({
        kind: "create",
        theme: parseThemeFile(JSON.stringify(theme)),
      }))!;
    },
    async rename(id: string, name: string, expectedRevision: number) {
      return (await mutate({ kind: "rename", id, name, expectedRevision }))!;
    },
    async duplicate(id: string, expectedRevision: number) {
      return (await mutate({ kind: "duplicate", id, expectedRevision }))!;
    },
    async remove(id: string, expectedRevision: number) {
      await mutate({ kind: "remove", id, expectedRevision });
    },
  };
}

// 只对成功读取、可识别的完整库判断缺失；不把未来版本或暂时故障当删除。
export function appearanceWithThemeLibrary(
  preferences: AppearancePreferences,
  library: ThemeLibrarySnapshot,
): AppearancePreferences {
  const id = preferences.palette.active_theme_id;
  if (
    preferences.palette.theme_style !== "custom" ||
    !id ||
    !library.available ||
    library.themes.some((record) => record.id === id)
  )
    return preferences;
  return Object.freeze({
    ...preferences,
    palette: Object.freeze({
      ...preferences.palette,
      theme_style: "spool" as const,
      active_theme_id: undefined,
    }),
  });
}

// 库修改和已存主题选择共用同一作用域互斥；事务内回调必须同步完成。
export function withBrowserThemeLibraryLock<T>(
  surface: Window,
  work: () => T,
  allowUnlocked = false,
): T | Promise<T> {
  const key = scopedThemeLibraryKey(surface.location?.pathname ?? "/");
  const locks = surface.navigator?.locks;
  if (locks) return locks.request(key, work);
  if (!surface.indexedDB) {
    if (allowUnlocked) return work();
    throw new Error("此浏览器不支持安全的跨窗口主题修改。");
  }
  // 非安全上下文的 IndexedDB readwrite 事务提供跨窗口串行化，不保存主题内容。
  return new Promise((resolve, reject) => {
    const opening = surface.indexedDB.open(key + ".locks", 1);
    opening.onupgradeneeded = () => opening.result.createObjectStore("lock");
    opening.onerror = () =>
      reject(opening.error ?? new Error("无法锁定本地主题库。"));
    opening.onsuccess = () => {
      const database = opening.result;
      let transaction: IDBTransaction;
      try {
        transaction = database.transaction("lock", "readwrite");
      } catch (error) {
        database.close();
        reject(error);
        return;
      }
      let result: T;
      let failure: unknown;
      transaction.oncomplete = () => {
        database.close();
        resolve(result);
      };
      transaction.onabort = () => {
        database.close();
        reject(
          failure ?? transaction.error ?? new Error("本地主题事务已中止。"),
        );
      };
      const request = transaction.objectStore("lock").get("mutex");
      request.onsuccess = () => {
        try {
          result = work();
        } catch (error) {
          failure = error;
          transaction.abort();
        }
      };
    };
  });
}

export function browserThemeLibraryChannel(
  surface: Window,
): ThemeLibraryChannel {
  const key = scopedThemeLibraryKey(surface.location?.pathname ?? "/"),
    prefix = key + ".record.";
  let storage: Storage | undefined;
  try {
    storage = surface.localStorage;
  } catch {
    /* 禁用存储时不假报主题已保存。 */
  }
  function read(): StoredThemeLibrary {
    if (!storage) throw new Error("本地主题存储不可用。");
    const metadata = storage.getItem(key);
    if (metadata !== null) {
      const value = JSON.parse(metadata);
      if (!value || value.version !== 1) return { themes: [], read_only: true };
    }
    const themes: ThemeLibraryRecord[] = [];
    for (let index = 0; index < storage.length; index++) {
      const name = storage.key(index);
      if (!name?.startsWith(prefix)) continue;
      const value = JSON.parse(storage.getItem(name)!);
      if (!value || value.version !== 1) return { themes: [], read_only: true };
      // 文件原文单独保存为字符串，读取仍走专用 parser，不先 JSON.parse 丢掉重复键。
      let theme: ThemeFile;
      try {
        theme = parseThemeFile(value.theme_json);
      } catch (error) {
        // 这里只辨认不支持的版本，不采用普通 JSON 解析的配色结果。
        try {
          const raw = JSON.parse(value.theme_json);
          if (raw && raw.version !== undefined && raw.version !== 1)
            return { themes: [], read_only: true };
        } catch {
          /* 损坏原文仍由专用 parser 的错误处理。 */
        }
        throw error;
      }
      const record = freezeRecords([
        { id: value.id, revision: value.revision, theme },
      ])[0];
      if (name !== prefix + record.id) throw new Error("主题记录标识不匹配。");
      themes.push(record);
    }
    themes.sort((a, b) => a.id.localeCompare(b.id));
    return { themes };
  }
  function newID(): string {
    if (surface.crypto?.randomUUID) return surface.crypto.randomUUID();
    // 局域网 HTTP 没有 randomUUID，但仍可用 getRandomValues 生成稳定随机标识。
    if (!surface.crypto?.getRandomValues)
      throw new Error("此浏览器无法生成本地主题标识。");
    return Array.from(
      surface.crypto.getRandomValues(new Uint8Array(16)),
      (byte) => byte.toString(16).padStart(2, "0"),
    ).join("");
  }
  function change(command: ThemeLibraryCommand): StoredThemeLibrary {
    const before = read();
    if (before.read_only) throw new Error("较新版本主题库只读。");
    let record: ThemeLibraryRecord | undefined;
    if (command.kind === "create")
      record = {
        id: newID(),
        theme: parseThemeFile(JSON.stringify(command.theme)),
        revision: 1,
      };
    else {
      const current = before.themes.find((item) => item.id === command.id);
      if (
        !current ||
        !Number.isSafeInteger(command.expectedRevision) ||
        current.revision !== command.expectedRevision
      )
        throw new Error("主题已被其他窗口修改或删除，请刷新后重试。");
      if (
        command.kind === "rename" &&
        current.revision >= Number.MAX_SAFE_INTEGER
      )
        throw new Error("主题修订版本已达上限。");
      if (command.kind === "rename")
        record = {
          ...current,
          revision: current.revision + 1,
          theme: parseThemeFile(
            JSON.stringify({ ...current.theme, name: command.name }),
          ),
        };
      if (command.kind === "duplicate")
        record = {
          id: newID(),
          revision: 1,
          theme: current.theme,
        };
      if (command.kind === "remove") storage!.removeItem(prefix + current.id);
    }
    if (record)
      storage!.setItem(
        prefix + record.id,
        JSON.stringify({
          version: 1,
          id: record.id,
          revision: record.revision,
          theme_json: JSON.stringify(record.theme),
        }),
      );
    // 每记录独立键；其他窗口修改不同主题时不会互相覆盖集合。
    surface.dispatchEvent(new Event("spool:theme-library-changed"));
    return { ...read(), record };
  }
  return {
    read,
    write(command) {
      return withBrowserThemeLibraryLock(
        surface,
        () => change(command),
        command.kind === "create" || command.kind === "duplicate",
      );
    },
    subscribe(refresh) {
      const changed = (event: StorageEvent) => {
        if (
          event.storageArea === storage &&
          (event.key === null ||
            event.key === key ||
            event.key.startsWith(prefix))
        )
          refresh();
      };
      const visible = () => {
        if (surface.document.visibilityState !== "hidden") refresh();
      };
      surface.addEventListener("storage", changed);
      surface.addEventListener("spool:theme-library-changed", refresh);
      surface.addEventListener("focus", refresh);
      surface.addEventListener("pageshow", refresh);
      surface.document.addEventListener("visibilitychange", visible);
      return () => {
        surface.removeEventListener("storage", changed);
        surface.removeEventListener("spool:theme-library-changed", refresh);
        surface.removeEventListener("focus", refresh);
        surface.removeEventListener("pageshow", refresh);
        surface.document.removeEventListener("visibilitychange", visible);
      };
    },
  };
}

export function readBrowserTheme(
  surface: Window,
  id: string,
): ThemeLibraryRecord {
  const library = browserThemeLibraryChannel(surface).read();
  if (!library || library.read_only) throw new Error("主题库只读或不可用。");
  const record = library.themes.find((item) => item.id === id);
  if (!record) throw new Error("主题已删除，请刷新后重试。");
  return record;
}
