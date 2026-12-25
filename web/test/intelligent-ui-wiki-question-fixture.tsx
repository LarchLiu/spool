import { useState } from "react";
import { createRoot } from "react-dom/client";
import { flushSync } from "react-dom";
import { WikiQuestionWindow } from "../src/wiki/question-window";
import type { WikiHost } from "../src/wiki/host";
import type { Chat } from "../src/types";
import { translator } from "../src/i18n";
import { APIError } from "../src/api";
import "../src/style.css";
import "../src/wiki/reader.css";

const fence = (code: string) => "```intelligent-ui\n" + code + "\n```\n";
const counter = (label: string) => `export default function Counter(){
 const[count,setCount]=useValue("count",0);
 return <Button label={"${label} "+count} onClick={()=>setCount(count+1)}/>;
}`;
const source =
  fence(counter("Wiki answer")) +
  "\n" +
  fence(`export default function Linked(){
 const[count]=useValue("count",0);return <Text>{"Linked "+count}</Text>;
}`);
let snapshot: Chat;
let failure = 0;
let reads = 0;
let version = 0;
function update(
  text = source,
  status = "completed",
  extra: Record<string, unknown> = {},
) {
  const turnID =
    snapshot?.turns[0].status === "running"
      ? snapshot.turns[0].id
      : `turn-${version}`;
  const parts = [
    { role: "user", kind: "text", text: "Wiki question:\nExample question" },
    {
      role: "assistant",
      kind: "text",
      id: "answer",
      text_origin: "model",
      text,
      ...extra,
    },
  ];
  snapshot = {
    id: "wiki-question-fixture",
    project_id: "project-fixture",
    backend: "deepseek-harness",
    project_plugin: "wiki",
    origin_kind: "project_plugin",
    title: "Wiki fixture",
    status,
    updated_at: ++version,
    can_control: true,
    transcript: { captured: parts.length, parts, source: "dsh-native" },
    turns: [
      {
        id: turnID,
        status,
        started_at: 1,
        part_start: 0,
        input_end: 1,
        part_end: parts.length,
      },
    ],
  } as Chat;
}
update();
const host: WikiHost = {
  project: "project-fixture",
  account: "account-fixture",
  server: "local",
  locale: "en",
  t: translator("en"),
  read: async () => {
    throw new Error("Wiki bundle not used by question window");
  },
  source: async () => {
    throw new Error("No source request expected");
  },
  questions: {
    async agents() {
      return {
        can_ask: true,
        wiki_steering: true,
        agents: [
          {
            backend: "deepseek-harness",
            enabled: true,
            installed: true,
            catalog: {
              models: [{ model: "fixture-model", displayName: "Fixture" }],
            },
          },
        ],
      } as never;
    },
    permissions: async () =>
      ({
        default: "read-only",
        current: "read-only",
        modes: [{ id: "read-only", available: true }],
      }) as never,
    async read() {
      reads++;
      if (failure) throw new APIError("Fixture access revoked", failure);
      return structuredClone(snapshot);
    },
    async create() {
      return structuredClone(snapshot);
    },
    async history() {
      return structuredClone(snapshot);
    },
    async send() {
      throw new Error("Interaction must not send a question");
    },
    async queue() {
      throw new Error("Interaction must not queue a question");
    },
    async stop() {
      update(source, "stopped");
      return structuredClone(snapshot);
    },
    async approve() {
      throw new Error("No approval expected");
    },
  },
};
function App() {
  const [open, setOpen] = useState(true);
  const [identity, setIdentity] = useState(host);
  Object.assign(window, {
    wikiQuestionUI: {
      source,
      counter,
      fence,
      update,
      snapshot: () => snapshot,
      set(parts: Chat["transcript"]["parts"], status = "completed") {
        snapshot = {
          ...snapshot,
          status,
          updated_at: ++version,
          transcript: { captured: parts.length, parts, source: "dsh-native" },
          turns: [{ ...snapshot.turns[0], status, part_end: parts.length }],
        };
      },
      identity(fields: Partial<WikiHost>) {
        flushSync(() => setIdentity({ ...host, ...fields }));
      },
      open(value: boolean) {
        flushSync(() => setOpen(value));
      },
      revoke(status: number) {
        failure = status;
      },
      reads: () => reads,
    },
  });
  return (
    <div className="wiki-shell">
      <WikiQuestionWindow
        host={identity}
        open={open}
        initialChatID={snapshot.id}
        document={{ path: "index.md", title: "Overview" }}
        revision="revision"
        components={{}}
        onClose={() => setOpen(false)}
        onChatChange={() => {}}
      />
    </div>
  );
}
const root = createRoot(document.getElementById("root")!);
flushSync(() => root.render(<App />));
