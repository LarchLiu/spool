import { useState } from "react";
import { createRoot } from "react-dom/client";
import { flushSync } from "react-dom";
import { renderVNode } from "../src/intelligent-ui/components";
import { UIBlock } from "../src/intelligent-ui/UIBlock";
import { IntelligentUIContext } from "../src/intelligent-ui/context";
import type { VNode } from "../src/intelligent-ui/protocol";

// 用同步更新精确复现 rAF 排队后、执行前发生兄弟块重渲染的时序。
const root = createRoot(document.getElementById("root")!);
const calls: { handlerId: string; args: unknown[]; dispatch: number }[] = [];
let sequence = 0;
let reject = false;
let revision = 0;
let ack = 0;
let dropped = 0;
let rejectedSeqs: number[] = [];
let epoch = 0;
let handlerId = "h1";
let sliderValue = 10;
let inputValue = "original";
let queuedFrames = new Map<number, FrameRequestCallback>();
let frameSeq = 0;

function renderControls() {
  const dispatchRevision = revision;
  const dispatch = (id: string, args: unknown[]) => {
    calls.push({ handlerId: id, args, dispatch: dispatchRevision });
    return reject ? null : ++sequence;
  };
  const tree: VNode = {
    type: "Stack",
    props: {},
    children: [
      {
        type: "Slider",
        props: {
          label: "Users",
          value: sliderValue,
          onChange: { __iui_handler__: handlerId },
        },
        children: [],
      },
      {
        type: "Input",
        props: {
          label: "Note",
          value: inputValue,
          onChange: { __iui_handler__: "input" },
        },
        children: [],
      },
    ],
  };
  flushSync(() =>
    root.render(
      renderVNode(tree, {
        dispatch,
        lastAckSeq: ack,
        lastDroppedSeq: dropped,
        droppedEventSeqs: [dropped],
        rejectedEventSeqs: rejectedSeqs,
        runtimeEpoch: epoch,
        locale: "en",
      }),
    ),
  );
}

const source = `export default function App() {
  const [count, setCount] = useValue("count", 10);
  return <Card title="Controls"><Button label={String(count)} onClick={() => setCount(count + 1)} /></Card>;
}`;

function LiveBlock() {
  const [parentRevision, setParentRevision] = useState(0);
  return (
    <>
      <button onClick={() => setParentRevision((value) => value + 1)}>
        Refresh parent {parentRevision}
      </button>
      <IntelligentUIContext.Provider value={{ enabled: true, scopeId: "dynamic-label", allowEOFClose: true, locale: "en" }}>
        <UIBlock
          source={'export default function App(){const[n,set]=useValue("note","");const[v,setV]=useValue("level",0);return <Stack><Input label={"Dynamic note "+n} value={n} onChange={set}/><Slider label={"Dynamic level "+v} value={v} onChange={setV}/></Stack>}'}
          blockIndex={0} closedState="eof" showSource={false}
        >
          <pre>dynamic control labels</pre>
        </UIBlock>
      </IntelligentUIContext.Provider>
      <IntelligentUIContext.Provider
        value={{
          enabled: true,
          scopeId: "browser-regression",
          allowEOFClose: true,
          locale: "en",
        }}
      >
        <UIBlock
          source={source}
          blockIndex={0}
          closedState="eof"
          showSource={false}
        >
          <pre>{source}</pre>
        </UIBlock>
      </IntelligentUIContext.Provider>
    </>
  );
}

Object.assign(window, {
  iuiFixture: {
    calls,
    controls() {
      // 控制调度器仅用于直接渲染控件，不影响实际 Worker 测试。
      window.requestAnimationFrame = (callback) => {
        const id = ++frameSeq;
        queuedFrames.set(id, callback);
        return id;
      };
      window.cancelAnimationFrame = (id) => {
        queuedFrames.delete(id);
      };
      renderControls();
    },
    update(next: {
      handlerId?: string;
      ack?: number;
      dropped?: number;
      rejectedSeqs?: number[];
      epoch?: number;
      sliderValue?: number;
      inputValue?: string;
      reject?: boolean;
    }) {
      if (next.handlerId !== undefined) handlerId = next.handlerId;
      if (next.ack !== undefined) ack = next.ack;
      if (next.dropped !== undefined) dropped = next.dropped;
      if (next.rejectedSeqs !== undefined) rejectedSeqs = next.rejectedSeqs;
      if (next.epoch !== undefined) epoch = next.epoch;
      if (next.sliderValue !== undefined) sliderValue = next.sliderValue;
      if (next.inputValue !== undefined) inputValue = next.inputValue;
      if (next.reject !== undefined) reject = next.reject;
      revision++;
      renderControls();
    },
    flushFrames() {
      const pending = queuedFrames;
      queuedFrames = new Map();
      flushSync(() => {
        for (const callback of pending.values()) callback(performance.now());
      });
    },
    live() {
      flushSync(() => root.render(<LiveBlock />));
    },
  },
});
