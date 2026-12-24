import { flushSync } from "react-dom";
import { createRoot } from "react-dom/client";
import { MarkdownMessage } from "../src/markdown-message";
import { translator } from "../src/i18n";
import "../src/style.css";

const root = createRoot(document.getElementById("root")!);
const t = translator("en");
let markdown = "";
let scopeId = "streaming-acceptance";
let state: "streaming" | "complete" | "stopped" | "failed" = "streaming";

// 仅控制收到的 Markdown 和公开配置；可见性、编译、状态、事件与销毁均走生产链路。
export default function StreamingFixture() {
  return (
    <main
      data-turn-state={state}
      style={{ maxWidth: 1000, margin: "0 auto", padding: 12 }}
    >
      <MarkdownMessage
        t={t}
        intelligentUI={{
          enabled: state !== "stopped" && state !== "failed",
          scopeId,
          sourceKind: "ai",
          streaming: state === "streaming",
          allowEOFClose: false,
          locale: "en",
        }}
      >
        {markdown}
      </MarkdownMessage>
    </main>
  );
}

function render() {
  flushSync(() => root.render(<StreamingFixture />));
}

Object.assign(window, {
  iuiStreaming: {
    append(chunk: string) {
      markdown += chunk;
      render();
    },
    replace(next: string, options: { scopeId?: string } = {}) {
      markdown = next;
      scopeId = options.scopeId ?? scopeId;
      state = "streaming";
      render();
    },
    finish(tail = "") {
      markdown += tail;
      state = "complete";
      render();
    },
    stop(reason: "stopped" | "failed" = "stopped") {
      state = reason;
      render();
    },
  },
});

render();
