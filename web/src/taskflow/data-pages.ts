function appendUnique(target: unknown[], page: unknown[], seen: Set<string>) {
  for (const row of page) {
    const id = (row as { id?: unknown } | null)?.id;
    if (typeof id === "string" && id) {
      if (seen.has(id)) continue;
      seen.add(id);
    }
    target.push(row);
  }
}

export async function loadTaskPages<T>(
  path: string,
  pageCount: number,
  read: (path: string, signal: AbortSignal) => Promise<unknown>,
  signal: AbortSignal,
): Promise<{ data: T; next: string }> {
  const items: unknown[] = [],
    tasks: unknown[] = [];
  const itemIDs = new Set<string>(),
    taskIDs = new Set<string>(),
    cursors = new Set<string>();
  let board: Record<string, unknown> | null = null,
    next = "";
  // Keep the requested depth, not old cursor IDs: anchors can move or leave
  // a filter while the list is open.
  for (let i = 0; i < pageCount; i++) {
    signal.throwIfAborted();
    const page = await read(
      next
        ? path +
            (path.includes("?") ? "&" : "?") +
            "after=" +
            encodeURIComponent(next)
        : path,
      signal,
    );
    signal.throwIfAborted();
    const record = page as Record<string, unknown> | null;
    if (!Array.isArray(record?.items) || typeof record.next_cursor !== "string")
      return { data: page as T, next: "" };
    appendUnique(items, record.items, itemIDs);
    if ("collections" in record) {
      board = record;
      if (Array.isArray(record.tasks))
        appendUnique(tasks, record.tasks, taskIDs);
    }
    next = cursors.has(record.next_cursor) ? "" : record.next_cursor;
    if (!next) break;
    cursors.add(next);
  }
  return { data: (board ? { ...board, items, tasks } : items) as T, next };
}
