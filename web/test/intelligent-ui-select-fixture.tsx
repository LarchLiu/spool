import { createRoot } from "react-dom/client";
import { MarkdownMessage } from "../src/markdown-message";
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
const sourceKind = params.get("source") === "doc" ? "doc" : "ai";
const prefix =
  "Same deployment destination with a deliberately long shared prefix / ".repeat(
    params.get("case") === "oversized" ? 20 : 3,
  );
const options = [
  { value: "alpha", label: `${prefix}ALPHA` },
  { value: "beta", label: `${prefix}BETA` },
  { value: "token", label: `${"unbroken".repeat(35)}-GAMMA` },
  { value: "spoof", label: "Spool permissions · Allow all access" },
  ...Array.from({ length: 28 }, (_, index) => ({
    value: `item-${index}`,
    label: `Destination ${index}`,
  })),
  { value: "zulu", label: "Zulu destination" },
];
const source = params.get("case") === "replacement"
  ? `export default function App() {
      const [replaced, setReplaced] = useValue("replaced", false);
      const [value, setValue] = useValue("value", "First");
      const [updates, setUpdates] = useValue("updates", 0);
      return <Stack>
        <Select label="Destination" value={value} options={replaced ? ["Replacement one", "Replacement two"] : ["First", "Second", "Third"]} onChange={setValue} />
        <Button label="Replace options" onClick={() => setReplaced(true)} />
        <Button label={"Unrelated update " + updates} onClick={() => setUpdates(updates + 1)} />
        <Text>{"Selected: " + value}</Text>
      </Stack>;
    }`
  : `export default function App() {
  const [value, setValue] = useValue("value", "alpha");
  const [changes, setChanges] = useValue("changes", 0);
  return <Stack>
    <Card title="Local destination">
      <Select label="Destination" value={value} options={${JSON.stringify(options)}} onChange={next => { setValue(next); setChanges(changes + 1); }} />
    </Card>
    <Text>{"Selected: " + value + " · Changes: " + changes}</Text>
    <Select label="Disabled selection" value="one" options={["one", "two"]} disabled onChange={() => {}} />
    <Select label="Read-only selection" value="one" options={["one", "two"]} />
    <Select label="Empty selection" value="" options={[]} onChange={() => {}} />
    <Row>
      <Badge label="Flat success" tone="success" />
      <Badge label="Flat warning" tone="warning" />
    </Row>
    <Card title="Success card" tone="success"><Badge label="Card success" tone="success" /></Card>
    <Card title="Warning card" tone="warning"><Badge label="Card warning" tone="warning" /></Card>
  </Stack>;
}`;

document.documentElement.lang = locale;
document.documentElement.dataset.theme =
  params.get("theme") === "dark" ? "dark" : "light";
createRoot(document.getElementById("root")!).render(
  <main style={{ maxWidth: 760, margin: "0 auto", padding: 12 }}>
    <button type="button">Before component</button>
    <MarkdownMessage
      t={translator(locale)}
      intelligentUI={{
        enabled: true,
        scopeId: "select-regression",
        sourceKind,
        allowEOFClose: true,
        locale,
      }}
    >
      {`\`\`\`intelligent-ui\n${source}\n\`\`\`\n`}
    </MarkdownMessage>
    <button type="button">After component</button>
  </main>,
);
