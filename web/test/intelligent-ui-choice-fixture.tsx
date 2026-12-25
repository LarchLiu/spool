import { useState } from "react";
import { createRoot } from "react-dom/client";
import { MarkdownMessage } from "../src/markdown-message";
import { renderVNode } from "../src/intelligent-ui/components";
import type { JsonValue, VElement } from "../src/intelligent-ui/protocol";
import { translator } from "../src/i18n";
import type { Locale } from "../src/preferences";
import "../src/style.css";

const params = new URLSearchParams(location.search);
const locale: Locale =
  params.get("locale") === "zh-CN"
    ? "zh-CN"
    : params.get("locale") === "ja"
      ? "ja"
      : "en";
document.documentElement.dataset.theme =
  params.get("theme") === "dark" ? "dark" : "light";
const longLabel =
  "A deliberately long option description with no clipping / " +
  "longword".repeat(20);
const options = [
  { label: "Basic", value: "basic" },
  { label: "Pro", value: "pro" },
  { label: longLabel, value: "long" },
];
const prefix = `export default function Choices(){
  const [plan,setPlan]=useValue('plan','basic');
  const [backup,setBackup]=useValue('backup',false);
  const [mirror,setMirror]=useValue('backup',false);
  return <Stack>
    <RadioGroup label="Plan" value={plan} options={${JSON.stringify(options)}} onChange={setPlan}/>
    <Checkbox label="Backups" checked={backup} onChange={next=>{setBackup(next);if(plan==='pro' && next)throw Error('Synthetic choice rejection');}}/>
    <Switch label="Mirror backups" checked={mirror} onChange={setMirror}/>
    <Text>{plan+':'+String(backup)}</Text>`;
const extras = `<Checkbox label="Disabled checkbox" checked={false} disabled onChange={()=>{}}/>
  <Switch label="Read-only switch" checked={true}/>
  <RadioGroup label="Empty choices" options={[]} onChange={()=>{}}/>
  <Checkbox checked={false}/><Switch checked={false}/><RadioGroup options={['Only option']}/>`;

type State = {
  value: string;
  checked: boolean;
  ack: number;
  epoch: number;
  rejected: number[];
  dropped: number[];
  rejectDispatch: boolean;
  handler: string;
};
const initial: State = {
  value: "basic",
  checked: false,
  ack: 0,
  epoch: 0,
  rejected: [],
  dropped: [],
  rejectDispatch: false,
  handler: "h1",
};
const calls: { handler: string; args: JsonValue[] }[] = [];
let nextSeq = 0;
let update: (next: Partial<State>) => void = () => {};
let complete = () => {};

function DirectChoices() {
  const [state, setState] = useState(initial);
  update = (next) => setState((current) => ({ ...current, ...next }));
  const handler = { __iui_handler__: state.handler };
  const tree: VElement = {
    type: "Stack",
    props: {},
    children: [
      {
        type: "RadioGroup",
        props: {
          label: "Plan",
          value: state.value,
          options,
          onChange: handler,
        },
        children: [],
      },
      {
        type: "Checkbox",
        props: { label: "Backups", checked: state.checked, onChange: handler },
        children: [],
      },
      {
        type: "Switch",
        props: {
          label: "Mirror backups",
          checked: state.checked,
          onChange: handler,
        },
        children: [],
      },
    ],
  };
  return (
    <div className="iui-root">
      {renderVNode(tree, {
        dispatch(handler, args) {
          calls.push({ handler, args });
          return state.rejectDispatch ? null : ++nextSeq;
        },
        lastAckSeq: state.ack,
        runtimeEpoch: state.epoch,
        rejectedEventSeqs: state.rejected,
        droppedEventSeqs: state.dropped,
        locale,
      })}
    </div>
  );
}
function WorkerChoices() {
  const [streaming, setStreaming] = useState(true);
  complete = () => setStreaming(false);
  return (
    <MarkdownMessage
      t={translator(locale)}
      intelligentUI={{
        enabled: true,
        scopeId: "choice-worker",
        sourceKind: "ai",
        locale,
        streaming,
        allowEOFClose: !streaming,
      }}
    >
      {"```intelligent-ui\n" +
        prefix +
        (streaming ? "" : extras + "</Stack>;}\n```\n")}
    </MarkdownMessage>
  );
}
Object.assign(window, {
  iuiChoices: {
    calls,
    update: (next: Partial<State>) => update(next),
    complete: () => complete(),
  },
});
createRoot(document.getElementById("root")!).render(
  <main style={{ maxWidth: 680, margin: "0 auto", padding: 12 }}>
    <button type="button">Before choices</button>
    {params.get("mode") === "direct" ? <DirectChoices /> : <WorkerChoices />}
    <button type="button">After choices</button>
  </main>,
);
