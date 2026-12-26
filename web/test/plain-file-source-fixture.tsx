import { createElement } from "react";
import { createRoot } from "react-dom/client";
import { flushSync } from "react-dom";
import { PlainFileSource } from "../src/file-source";

/** 浏览器测试直接使用正式 fallback，不依赖强制触发 renderer 错误。 */
export function mountPlainSource() {
  const mount = document.createElement("div");
  document.body.append(mount);
  const root = createRoot(mount);
  flushSync(() =>
    root.render(
      createElement(PlainFileSource, { contents: "first\nsecond", line: 2 }),
    ),
  );
  return {
    mount,
    close() {
      root.unmount();
      mount.remove();
    },
  };
}
