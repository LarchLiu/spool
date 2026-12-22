// 原生设置页在关闭、重开和切服时会重挂载 React 控件，但已发出的写入仍在执行。
// 按目标服务器保留写入队列；新控件先等队列结束，再读取可编辑的权威偏好。
const pendingWrites = new Map<string, Promise<void>>();

export function saveServerDelegationPreferences<T>(
  serverID: string,
  write: () => Promise<T>,
): Promise<T> {
  const previous = pendingWrites.get(serverID);
  const result = (async () => {
    await previous;
    return write();
  })();
  const settled = result.then(
    () => {},
    () => {},
  );
  pendingWrites.set(serverID, settled);
  void settled.then(() => {
    if (pendingWrites.get(serverID) === settled) pendingWrites.delete(serverID);
  });
  return result;
}

function waitForWrite(
  write: Promise<void>,
  signal?: AbortSignal,
): Promise<void> {
  signal?.throwIfAborted();
  if (!signal) return write;
  return new Promise((resolve, reject) => {
    const aborted = () => {
      signal.removeEventListener("abort", aborted);
      reject(signal.reason);
    };
    const finished = () => {
      signal.removeEventListener("abort", aborted);
      resolve();
    };
    signal.addEventListener("abort", aborted, { once: true });
    void write.then(finished);
  });
}

export async function waitForServerDelegationWrites(
  serverID: string,
  signal?: AbortSignal,
): Promise<void> {
  let write: Promise<void> | undefined;
  while ((write = pendingWrites.get(serverID)))
    await waitForWrite(write, signal);
  signal?.throwIfAborted();
}
