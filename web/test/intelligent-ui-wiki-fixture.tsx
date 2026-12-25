import { flushSync } from "react-dom";
import { createRoot } from "react-dom/client";
import { WikiReader } from "../src/wiki/reader";
import type { WikiHost } from "../src/wiki/host";
import type { WikiBundle, Revision } from "../src/wiki/model";
import { translator } from "../src/i18n";
import { getIntelligentUIRuntimeHost } from "../src/intelligent-ui/runtime-host";
import "../src/style.css";
import "../src/wiki/reader.css";

const root = createRoot(document.getElementById("root")!);
const fence = (code: string) => "```intelligent-ui\n" + code + "\n```\n";
const sections = Array.from({ length: 16 }, (_, index) => {
  const text = `Section ${index} explains a stable business rule independently of the interactive example. `;
  return (
    `## Section ${index}\n\n${text.repeat(3)}\n\n` +
    fence(`export default function Example(){
    const[env,setEnv]=useValue("environment","staging");
    const[count,setCount]=useValue("count-${index}",0);
    return <Stack>
      <Select label="Environment ${index}" value={env} options={["staging","production"]} onChange={setEnv}/>
      <Button label={"Section ${index}: "+count} onClick={()=>setCount(count+1)}/>
      <Text>{"Saved environment ${index}: "+env}</Text>
      ${Array.from({ length: 6 }, (_, row) => `<Card title="Example ${index}.${row}"><Text>${text.repeat(3)}</Text></Card>`).join("\n")}
      <Text>[ref: src/inside-${index}.ts:4]</Text>
    </Stack>;
  }`)
  );
});
const original =
  "# Interactive Wiki\n\nIntroduction survives copying and printing. [ref: src/outside.ts:3]\n\n" +
  "Existing [[ref: src/linked.ts:9]](https://example.invalid/guide) stays a link.\n\n" +
  "Inline `[ref: src/inline.ts:7]` stays code.\n\n" +
  sections.join("\n") +
  "\n## Final Notes\n\nFinal notes survive printing after every interactive block.\n";
const revision = (id: string): Revision => ({
  revision_id: id,
  parent_revision_id: "",
  kind: "create",
  created_at: "2026-12-25T10:00:00Z",
  source_sha: "fixture",
  source_dirty: false,
  validation: "passed",
  summary: id,
});
let latest: WikiBundle = {
  project_id: "wiki-fixture-project",
  account_id: "wiki-fixture-account",
  project_name: "Interactive Wiki Fixture",
  status: "published",
  updating: false,
  state: {
    revision_id: "r1",
    source_sha: "fixture",
    source_dirty: false,
    updated_at: "2026-12-25T10:00:00Z",
  },
  revision: revision("r1"),
  revisions: [revision("r1")],
  documents: [
    { path: "index.md", title: "Overview", content: original },
    { path: "other.md", title: "Other", content: "# Other\n\nOther document." },
  ],
  graph: {},
  changes: "",
};
const requests: string[] = [];
const sourceRequests: string[] = [];
const host: WikiHost = {
  project: latest.project_id,
  account: latest.account_id,
  server: "local",
  locale: "en",
  t: translator("en"),
  async read(id) {
    requests.push(id);
    return structuredClone(latest);
  },
  async source(ref) {
    sourceRequests.push(ref.path);
    return {
      path: ref.path,
      content: "source fixture",
      media_type: "text/plain",
    } as never;
  },
  questions: {} as WikiHost["questions"],
};
function show() {
  flushSync(() => root.render(<WikiReader host={host} />));
}

Object.assign(window, {
  iuiWiki: {
    original,
    sections,
    requests,
    sourceRequests,
    show,
    leave() {
      flushSync(() => root.render(null));
    },
    update(status: WikiBundle["status"], id: string, suffix = "") {
      latest = {
        ...latest,
        status,
        revision: id ? revision(id) : null,
        revisions: id ? [revision(id)] : [],
        state: { ...latest.state, revision_id: id },
        documents: latest.documents.map((doc) =>
          doc.path === "index.md"
            ? { ...doc, content: original + suffix }
            : doc,
        ),
      };
    },
    async evictInactiveWiki() {
      // 生产默认4MiB预算；每scope当前值与声明初值合计约224KiB，只用公开订阅制造快照压力。
      const runtime = getIntelligentUIRuntimeHost();
      for (let index = 0; index < 21; index++) {
        await new Promise<void>((resolve, reject) => {
          let sub: { unsubscribe(): void };
          const timer = setTimeout(() => {
            sub.unsubscribe();
            reject(Error("snapshot pressure timed out"));
          }, 10000);
          sub = runtime.subscribe(
            `wiki-budget-${index}`,
            "pressure",
            `export default function Pressure(){
            for(let i=0;i<2;i++)useValue("payload-"+i,"x".repeat(56000));return <Text>Snapshot pressure</Text>;
          }`,
            (snapshot) => {
              if (
                snapshot.status === "error" ||
                snapshot.status === "unsupported"
              ) {
                clearTimeout(timer);
                queueMicrotask(() => {
                  sub.unsubscribe();
                  reject(Error(snapshot.error ?? "snapshot pressure failed"));
                });
              } else if (snapshot.status === "ready") {
                clearTimeout(timer);
                queueMicrotask(() => {
                  sub.unsubscribe();
                  resolve();
                });
              }
            },
          );
        });
      }
    },
  },
});
show();
