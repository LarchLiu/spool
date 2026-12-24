import { flushSync } from "react-dom";
import { createRoot } from "react-dom/client";
import { TurnResponse } from "../src/tool-activity";
import { translator } from "../src/i18n";
import { resetIntelligentUIRuntimeHost } from "../src/intelligent-ui/runtime-host";
import type { TranscriptPart } from "../src/types";
import "../src/style.css";

const root = createRoot(document.getElementById("root")!);
const t = translator("en");
const first = `\`\`\`intelligent-ui
export default function First() {
  const [count, setCount] = useValue("count", 100);
  return <Button label={"First " + count} onClick={() => setCount(count + 1)} />;
}
\`\`\`
`;
const second = `\`\`\`intelligent-ui
export default function Second() {
  const [count, setCount] = useValue("second", 200);
  const [note, setNote] = useValue("note", "");
  return <Stack><Button label={"Second " + count} onClick={() => setCount(count + 1)} /><Input label="Composition" value={note} onChange={setNote} /><Text>{"Saved: " + note}</Text></Stack>;
}
\`\`\`
`;
const draft: TranscriptPart = {
  id: "draft",
  role: "assistant",
  kind: "text",
  phase: "commentary",
  text_origin: "model",
  text: '\n```intelligent-ui\nexport default () => { const [n] = useValue("count", 1); return <Text>{"Draft " + n}</Text>; };\n```\n',
};
let texts: string[] = [];
let running = true;
function render() {
  const parts: TranscriptPart[] = [
    draft,
    ...texts.map((text) => ({
      id: "shared-message",
      role: "assistant" as const,
      kind: "text" as const,
      text_origin: "model" as const,
      text,
      ...(running ? {} : { phase: "final_answer" }),
    })),
  ];
  flushSync(() =>
    root.render(
      <TurnResponse
        parts={parts}
        running={running}
        summary={running ? "Working" : "Completed"}
        t={t}
        locale="en"
        intelligentUI={{
          scopeId: "response-regression",
          allowEOFClose: !running,
        }}
      />,
    ),
  );
}
Object.assign(window, {
  iuiResponse: {
    start(split = false) {
      flushSync(() => root.render(null));
      resetIntelligentUIRuntimeHost();
      running = true;
      // 保留真正不完整的 JSX，而非仅去掉围栏；完整 JSX 现在会提前预览。
      const splitAt = second.indexOf("return <Stack>") + "return <Stack>".length;
      texts = split ? [first, second.slice(0, splitAt)] : [first, second];
      render();
    },
    leave() {
      flushSync(() => root.render(null));
    },
    returnToChat() {
      render();
    },
    closeFence() {
      const splitAt = second.indexOf("return <Stack>") + "return <Stack>".length;
      texts.push(second.slice(splitAt));
      render();
    },
    finish() {
      texts = [texts.join("")];
      running = false;
      render();
    },
  },
});
