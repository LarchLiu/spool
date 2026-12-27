import { useState } from "react";
import { createRoot } from "react-dom/client";
import { SegmentedTabs } from "../src/segmented-tabs";
import "../src/segmented-tabs.css";
import { MarkdownMessage } from "../src/markdown-message";
import { PieChart } from "../src/intelligent-ui/charts";

import { translator } from "../src/i18n";
import type { Locale } from "../src/preferences";
import { typographyPreferences } from "../src/typography";
import { appearancePreferences, documentAppearance } from "../src/appearance";
import "../src/style.css";

/** 正式 tabs 用于退出检查；不复制组件的键盘、选中或滚动实现。 */
export function mountExitTabs() {
  const host = document.createElement("div");
  host.style.padding = "12px";
  document.body.append(host);
  function Tabs() {
    const [value, setValue] = useState("one");
    return (
      <SegmentedTabs
        label="P4 tabs"
        value={value}
        onChange={setValue}
        options={[
          { value: "one", label: "First 中文 日本語" },
          {
            value: "two",
            label: "Second long accessible tab name 中文 日本語",
          },
        ]}
      />
    );
  }
  createRoot(host).render(<Tabs />);
}

/** 复用正式图表验证业务数据过滤，不通过重新挂载来切配色。 */
export function mountChartIdentity() {
  const host = document.createElement("div");
  document.body.append(host);
  const root = createRoot(host);
  const update = (labels: string[], value = 10) =>
    root.render(
      <PieChart
        title="Stable identity"
        data={labels.map((label) => ({ label, value }))}
      />,
    );
  update(["A", "B", "C"]);
  return update;
}

// 使用生产 Markdown 围栏渲染、应用 CSS、可见性观察器与 module Worker/QuickJS。
// 不使用合成 composition 事件或真实应用数据。
const source = `export default function App() {
  const [count, setCount] = useValue("count", 0);
  const [users, setUsers] = useValue("users", 10);
  const [note, setNote] = useValue("note", "");
  const [plan, setPlan] = useValue("plan", "starter");
  return <Stack>
    <Card title="Local controls" subtitle="Keyboard and narrow-screen acceptance" tone="info">
      <Stack>
        <Button label={"Run locally · " + count} variant="primary" onClick={() => setCount(count + 1)} />
        <Slider label="Users" min={0} max={100} step={5} value={users} unit="people" onChange={setUsers} />
        <Input label="Local note" placeholder="Type a note" value={note} onChange={setNote} />
        <Select label="Plan" value={plan} options={[
          {value: "starter", label: "Starter"},
          {value: "team", label: "Team"},
          {value: "enterprise", label: "Enterprise · a deliberately long option label for a narrow screen"}
        ]} onChange={setPlan} />
        <Button label="Unavailable action" disabled={true} onClick={() => setCount(count + 1)} />
        <Text>{"Selection: " + plan + " · Users: " + users + " · Note: " + note}</Text>
      </Stack>
    </Card>
    <Row>
      <Card title="Success" tone="success"><Badge label="Ready locally" tone="success" /></Card>
      <Card title="Warning" tone="warning"><Badge label="Review inputs" tone="warning" /></Card>
      <Card title="Danger" tone="danger"><Badge label="No network access" tone="danger" /></Card>
    </Row>
    <Card title="Narrow-screen content">
      <Stack>
        <Button label="A-very-long-unbroken-local-action-label-that-must-remain-readable-on-a-narrow-screen" onClick={() => setCount(count + 1)} />
        <Badge label="A-very-long-unbroken-badge-label-that-must-wrap-within-the-card" />
        <Text>{"X".repeat(120)}</Text>
        <Table columns={[{key: "name", label: "Item"}, {key: "description", label: "Description"}]} rows={[
          {name: "Local only", description: "A wide table scrolls inside its own region, never the page"}
        ]} />
      </Stack>
    </Card>
  </Stack>;
}`;

const unnamedSource = `export default function App() {
  const [value, setValue] = useValue("value", 10);
  return <Card title="Unnamed controls"><Stack>
    <Button onClick={() => setValue(value + 1)} />
    <Slider value={value} onChange={setValue} />
    <Input value={String(value)} onChange={() => {}} />
    <Select value="one" options={["one", "two"]} onChange={() => {}} />
  </Stack></Card>;
}`;
const params = new URLSearchParams(location.search);
// 本地合成验收只通过现有偏好通道更新，不触碰用户数据或重新渲染宿主。
const messages: unknown[] = [];
const post = Worker.prototype.postMessage;
Worker.prototype.postMessage = function (message: unknown, ...args: unknown[]) {
  messages.push(message);
  return Reflect.apply(post, this, [message, ...args]);
};
Object.assign(window, {
  iuiPresentation: {
    typography: typographyPreferences(),
    appearance: appearancePreferences(),
    messages,
  },
});
const presentationSource = source.replace(
  "<Row>",
  `<Card title="All published primitives"><Stack>
  <Text variant="muted">Muted reading</Text>
  <Text variant="heading">Primary heading</Text>
  <Text variant="subheading">Secondary heading</Text>
  <Text variant="code">const local = 1;</Text>
  <Stat label="Local total" value={42} delta="Stable locally" />
  <Row><Stat label="Info total" value={11} tone="info" /><Stat label="Success total" value={22} tone="success" /><Stat label="Warning total" value={33} tone="warning" /><Stat label="Danger total" value={44} tone="danger" /></Row>
  <Textarea label="Long note" value={note} onChange={setNote} />
  <NumberInput label="Seats" value={users} min={0} max={100} onChange={setUsers} />
  <Checkbox label="Local checkbox" checked={false} onChange={() => {}} />
  <Switch label="Local switch" checked={true} onChange={() => {}} />
  <CheckboxGroup label="Local choices" value={["one"]} options={["one", "two"]} onChange={() => {}} />
  <RadioGroup label="Local radios" value="one" options={["one", "two"]} onChange={() => {}} />
  <Segmented label="Local segments" value="one" options={["one", "two"]} onChange={() => {}} />
  <BarChart title="Local bars" data={[{label:"One",value:10},{label:"Two",value:20}]} />
  <LineChart title="Local line" data={[{label:"One",value:10},{label:"Two",value:20}]} />
  <PieChart title="Local pie" data={[{label:"One",value:10},{label:"Two",value:10},{label:"Three",value:10}]} />
</Stack></Card><Row>`,
);
const locale: Locale =
  params.get("locale") === "zh-CN"
    ? "zh-CN"
    : params.get("locale") === "ja"
      ? "ja"
      : "en";
const content = params.has("error")
  ? "export default function App() { throw new Error('Local render error'); }"
  : params.has("unnamed")
    ? unnamedSource
    : params.has("p3")
      ? presentationSource
      : source;
document.documentElement.lang = locale;
const theme = params.get("theme") === "dark" ? "dark" : "light";
document.documentElement.dataset.theme = theme;
documentAppearance().setTheme(theme);
createRoot(document.getElementById("root")!).render(
  <main
    className={params.has("p3") ? "assistant-text" : undefined}
    style={{ maxWidth: 760, margin: "0 auto", padding: 12 }}
  >
    <MarkdownMessage
      t={translator(locale)}
      intelligentUI={{
        enabled: true,
        scopeId: "appearance-acceptance",
        sourceKind: "ai",
        allowEOFClose: true,
        locale,
      }}
    >
      {`\`\`\`intelligent-ui\n${content}\n\`\`\`\n${params.has("p4") ? "\n```mermaid\nflowchart LR\n  A[Start] --> B[Finish]\n  classDef fixed fill:#8a30a1,stroke:#2a1133,color:#fff\n  class A fixed\n```\n" : ""}`}
    </MarkdownMessage>
    <button type="button">After component</button>
  </main>,
);
