// 在加载任何生产组件之前隔离整个预览文档的存储。
// Wiki 等组件可能隐式保存布局；仅不调用外观设置入口并不足以隔离偏好。
if (!import.meta.env.DEV) throw new Error("排版预览不能在生产环境运行。");

class PreviewStorage implements Storage {
  #values = new Map<string, string>();
  get length() {
    return this.#values.size;
  }
  clear() {
    this.#values.clear();
  }
  getItem(key: string) {
    return this.#values.get(String(key)) ?? null;
  }
  key(index: number) {
    return [...this.#values.keys()][index] ?? null;
  }
  removeItem(key: string) {
    this.#values.delete(String(key));
  }
  setItem(key: string, value: string) {
    this.#values.set(String(key), String(value));
  }
  [name: string]: unknown;
}

for (const name of ["localStorage", "sessionStorage"] as const) {
  Object.defineProperty(window, name, {
    configurable: true,
    value: new PreviewStorage(),
  });
}

if (location.pathname === "/dev/personalization")
  void import("./personalization-preview");
else if (location.pathname === "/dev/chat-presentation")
  void import("./chat-presentation-preview");
else if (location.pathname === "/dev/document-presentation")
  void import("./document-presentation-preview");
else void import("./typography-preview");
