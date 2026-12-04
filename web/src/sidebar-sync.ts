import {
  hasSidebarPin,
  type SidebarPins,
  type SidebarPreferences,
  type SidebarSection,
} from "./sidebar-state";

export type SidebarSnapshot = SidebarPins & {
  revision: number;
  legacy_import_pending?: boolean;
};

function canImport(value: SidebarSnapshot): boolean {
  return value.legacy_import_pending ?? value.revision === 0;
}
export type SidebarChange =
  { chat_id: string; pinned: boolean } | { initial: { pinned: string[] } };

function apply(value: SidebarSnapshot, change: SidebarChange): SidebarSnapshot {
  if ("initial" in change)
    return canImport(value)
      ? {
          ...value,
          pinned: [...new Set([
            ...value.pinned,
            ...withoutInactivePins(change.initial.pinned, value),
          ])],
        }
      : value;
  const chat = change.chat_id;
  return {
    ...value,
    pinned: change.pinned
      ? value.pinned.includes(chat) ? value.pinned : [chat, ...value.pinned]
      : value.pinned.filter((id) => id !== chat),
    inactive_native_pins: value.inactive_native_pins?.filter((id) => id !== chat),
  };
}

function withoutInactivePins(ids: string[], pins: SidebarPins): string[] {
  const inactive = new Set(pins.inactive_native_pins);
  return ids.filter((id) => !inactive.has(id));
}

// Rebase unsent operations over live snapshots. A delayed response cannot undo
// a newer revision, and each device sends explicit field changes, not a blob.
export function createSidebarSync(
  initial: SidebarPreferences,
  write: (
    change: SidebarChange,
    signal: AbortSignal,
  ) => Promise<SidebarSnapshot>,
  failed: (error: unknown) => void,
) {
  let base: SidebarSnapshot = {
    pinned: initial.pinned,
    inactive_native_pins: initial.inactive_native_pins,
    revision: -1,
  };
  let legacy = withoutInactivePins(
    initial.legacy_pinned ?? ((initial.revision ?? 0) <= 0 ? initial.pinned : []),
    initial,
  );
  let collapsed = initial.collapsed;
  let value = { ...base, collapsed, legacy_pinned: legacy };
  let ready = false,
    active = false,
    busy = false,
    generation = 0;
  let controller = new AbortController();
  const pending: SidebarChange[] = [];
  const listeners = new Set<() => void>();
  function emit() {
    if (ready && !canImport(base)) legacy = [];
    value = {
      ...pending.reduce(apply, base),
      collapsed,
      legacy_pinned: legacy,
    };
    for (const listener of listeners) listener();
  }
  function accept(snapshot: SidebarSnapshot | undefined) {
    if (
      !snapshot ||
      !Number.isSafeInteger(snapshot.revision) ||
      snapshot.revision < 0
    )
      return;
    if (!ready) {
      ready = true;
      if (canImport(snapshot) && legacy.length) {
        legacy = withoutInactivePins(legacy, snapshot);
        if (legacy.length)
          pending.unshift({ initial: { pinned: legacy.slice(0, 1000) } });
      }
    }
    if (snapshot.revision >= base.revision) base = snapshot;
    emit();
    pump();
  }
  function pump() {
    if (!active || !ready || busy || !pending.length) return;
    busy = true;
    const change = pending[0],
      token = generation;
    void write(change, controller.signal)
      .then((snapshot) => {
        if (token !== generation) return;
        pending.shift();
        if (snapshot.revision >= base.revision) base = snapshot;
      })
      .catch((error) => {
        if (token !== generation) return;
        pending.shift();
        failed(error);
      })
      .finally(() => {
        if (token !== generation) return;
        busy = false;
        emit();
        pump();
      });
  }
  function change(operation: SidebarChange) {
    pending.push(operation);
    emit();
    pump();
  }
  return {
    snapshot: () => value,
    subscribe(listener: () => void) {
      listeners.add(listener);
      return () => {
        listeners.delete(listener);
      };
    },
    accept,
    start() {
      active = true;
      controller = new AbortController();
      pump();
    },
    stop() {
      active = false;
      generation++;
      controller.abort();
      busy = false;
    },
    togglePin(chat: string) {
      const pin = !hasSidebarPin(value, chat);
      if (pin) collapsed = { ...collapsed, pinned: false };
      change({ chat_id: chat, pinned: pin });
    },
    toggleSection(section: SidebarSection) {
      collapsed = { ...collapsed, [section]: !collapsed[section] };
      emit();
    },
  };
}
