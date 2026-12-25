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
const options = [
  { label: "Backup", value: "backup" },
  { label: "Audit", value: "audit" },
  { label: "A very long option / " + "longword".repeat(15), value: "long" },
];
const modes = [
  { label: "Summary", value: "summary" },
  { label: "Details", value: "details" },
];
const prefix = `export default function Forms(){
  const[selected,setSelected]=useValue('selected',[]);
  const[amount,setAmount]=useValue('amount',5);
  const[notes,setNotes]=useValue('notes','Initial note');
  const[mode,setMode]=useValue('mode','summary');
  return <Stack>
    <CheckboxGroup label="Extras" value={selected} options={${JSON.stringify(options)}} maxSelected={2} onChange={setSelected}/>
    <NumberInput label="Amount" value={amount} min={-10} max={100} step={0.5} onChange={next=>{setAmount(next);if(next===13)throw Error('Rejected amount')}}/>
    <Textarea label="Notes" value={notes} rows={3} maxLength={100} onChange={next=>{setNotes(next);if(next==='bad')throw Error('Rejected notes')}}/>
    <Segmented label="View" value={mode} options={${JSON.stringify(modes)}} onChange={setMode}/>
    <Text>{'State:'+JSON.stringify([selected,amount,notes,mode])}</Text>`;
const suffix = `<CheckboxGroup label="Disabled extras" options={['Disabled']} disabled onChange={()=>{}}/>
  <NumberInput label="Read-only number" value={1}/><Textarea label="Read-only notes" value="Saved"/>
  <Segmented label="Disabled view" options={['Disabled']} disabled onChange={()=>{}}/>
  <CheckboxGroup options={['Only extra']}/><NumberInput/><Textarea/><Segmented options={['Only view']}/></Stack>}`;

type State = {
  selected: string[];
  amount: number | null;
  notes: string;
  mode: string;
  ack: number;
  epoch: number;
  rejected: number[];
  dropped: number[];
  rejectDispatch: boolean;
  handler: string;
};
const initial: State = {
  selected: [],
  amount: 5,
  notes: "Initial note",
  mode: "summary",
  ack: 0,
  epoch: 0,
  rejected: [],
  dropped: [],
  rejectDispatch: false,
  handler: "h1",
};
const calls: { handler: string; args: JsonValue[] }[] = [];
let sequence = 0;
let update: (next: Partial<State>) => void = () => {};
let complete = () => {};
function DirectForms() {
  const [state, setState] = useState(initial);
  update = (next) => setState((current) => ({ ...current, ...next }));
  const handler = { __iui_handler__: state.handler };
  const tree: VElement = {
    type: "Stack",
    props: {},
    children: [
      {
        type: "CheckboxGroup",
        props: {
          label: "Extras",
          value: state.selected,
          options,
          maxSelected: 2,
          onChange: handler,
        },
        children: [],
      },
      {
        type: "NumberInput",
        props: {
          label: "Amount",
          value: state.amount,
          min: -10,
          max: 100,
          step: 0.5,
          onChange: handler,
        },
        children: [],
      },
      {
        type: "Textarea",
        props: {
          label: "Notes",
          value: state.notes,
          maxLength: 100,
          rows: 3,
          onChange: handler,
        },
        children: [],
      },
      {
        type: "Segmented",
        props: {
          label: "View",
          value: state.mode,
          options: modes,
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
          return state.rejectDispatch ? null : ++sequence;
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
function WorkerForms() {
  const [streaming, setStreaming] = useState(true);
  complete = () => setStreaming(false);
  return (
    <MarkdownMessage
      t={translator(locale)}
      intelligentUI={{
        enabled: true,
        scopeId: "forms-worker",
        sourceKind: "ai",
        locale,
        streaming,
        allowEOFClose: !streaming,
      }}
    >
      {"```intelligent-ui\n" + prefix + (streaming ? "" : suffix + "\n```\n")}
    </MarkdownMessage>
  );
}
Object.assign(window, {
  iuiForms: {
    calls,
    update: (next: Partial<State>) => update(next),
    complete: () => complete(),
  },
});
createRoot(document.getElementById("root")!).render(
  <main style={{ maxWidth: 680, margin: "0 auto", padding: 12 }}>
    <button type="button">Before forms</button>
    {params.get("mode") === "direct" ? <DirectForms /> : <WorkerForms />}
    <button type="button">After forms</button>
  </main>,
);
