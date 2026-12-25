---
name: intelligent-ui
description: 在 Spool 聊天回复与业务 Wiki 文档中编写轻量级交互式 UI 组件块（参数试算器、对比面板、多维度图表、交互式图解），通过 ```intelligent-ui 代码块呈现。
metadata:
  version: "1.2.0"
---

# Intelligent UI 交互组件规范

在回答“推演计算 / 参数模拟 / 方案对比 / 数据可视化 / 可操作图解”问题，或在业务 Wiki 文档中补充可交互示例时，使用独立的顶层 ` ```intelligent-ui ` 代码块输出纯 JSX 组件。

## 1. 适用时机与原则

- **适用**：多变量推演（成本、复利、吞吐、配额、排期）、参数敏感度演示、多方案切换对比、可悬停/点击检视的柱状图/折线图/饼状图、可筛选/排序的数据表。
- **不适用**：纯文字结论、静态列表、普通代码片段、简单单值公式。不要为了炫技把普通段落包装成卡片。
- **顶层独立围栏**：` ```intelligent-ui ` 必须位于 Markdown 顶层（不可嵌套在引用 `>`、列表项或外层围栏内），且必须有成对闭合围栏。

## 2. 编程模型与沙箱约束

每个 ` ```intelligent-ui ` 代码块必须导出一个默认组件函数 `export default function ...()`（也支持直接返回单根 JSX 表达式），只可使用预注入的组件与 Hook，**不可使用任何 `import`、`export` 其它符号或浏览器全局对象**。

### 唯一状态原语：`useValue(key, defaultValue)`

- `const [value, setValue] = useValue("rate", 5)`
- **跨块共享**：同一条回复（或同一篇 Wiki 文档的当前版本）内，多个 `intelligent-ui` 代码块使用相同 `key` 时自动共享并实时联动；单个块也可以单独使用 `useValue` 管理内部状态。
- **可序列化 JSON**：`value` 与 `defaultValue` 必须是 JSON 值（`string | number | boolean | null`、普通数组或普通对象，禁止函数、循环引用、`NaN`、`Infinity`）。
- **无副作用**：渲染必须是纯计算。禁止 `fetch`、`window`、`document`、`localStorage`、`setTimeout`、`eval`、`Function`、`import`。禁止使用 `className`、`style` 或原生 HTML 标签（如 `<div>`、`<span>`、`<script>`）。

## 3. 允许使用的 21 个内置组件

### 布局与展示
1. `<Stack gap="sm" | "md" | "lg">` — 纵向弹性布局容器（默认 `gap="md"`）。
2. `<Row gap="sm" | "md" | "lg" align="start" | "center" | "end" | "stretch" wrap={true}>` — 横向弹性布局容器（默认 `wrap={true}`）。
3. `<Card title="标题" subtitle="副标题" tone="default" | "info" | "success" | "warning" | "danger">` — 内容卡片容器。
4. `<Text variant="body" | "muted" | "heading" | "subheading" | "code">` — 文本展示（纯文本子节点）。
5. `<Stat label="指标名" value="数值" delta="+12%" tone="default" | "info" | "success" | "warning" | "danger" />` — 关键指标卡。
6. `<Badge tone="default" | "info" | "success" | "warning" | "danger">标签</Badge>` — 状态标签。

### 交互控件
7. `<Button label="按钮文案" onClick={() => setValue(...)} variant="primary" | "secondary" | "ghost" disabled={false} />` — 离散点击按钮（支持传 `children` 或 `label`）。
8. `<Slider label="标签" value={n} min={0} max={100} step={1} unit="%" onChange={(v) => setN(v)} />` — 数值滑块。
9. `<Select label="标签" value={v} options={[{ label: "A", value: "a" }]} onChange={(v) => setV(v)} />` — 下拉选择（最多 50 项）。
10. `<Input label="标签" value={text} placeholder="..." onChange={(v) => setText(v)} />` — 单行文本输入。
11. `<RadioGroup label="标签" value={choice} options={["A", { label: "选项 B", value: "b" }]} disabled={false} onChange={setChoice} />` — 平铺互斥单选，适合少量需要同时比较的选项；较长列表优先用 `Select`。精确契约：`label: string`、`value: string`、`options: Array<string | { label: string, value: string }>`、`disabled?: boolean`、`onChange: (value: string) => void`。字符串项同时用作标签和值；过滤空/空白标签等无效项及重复 `value`（保留首个有效项），再按原顺序最多展示前 50 项。`value` 不在展示选项中时保持无选中，不自动选择首项、初始化状态或派发事件。
12. `<Checkbox label="包含附加服务" checked={included} disabled={false} onChange={setIncluded} />` — 独立的布尔选择或本地清单。精确契约：`label: string`、`checked: boolean`、`disabled?: boolean`、`onChange: (checked: boolean) => void`；不支持隐式数组、多选组或三态。
13. `<Switch label="启用模拟模式" checked={enabled} disabled={false} onChange={setEnabled} />` — 立即影响本地展示或试算的布尔开关。Props 与 `Checkbox` 相同，不代表修改 Spool 设置或调用外部服务。

14. `<CheckboxGroup label="标签" value={choices} options={["A", { label: "选项 B", value: "b" }]} maxSelected={2} disabled={false} onChange={setChoices} />` — 受控多选集合。精确契约：`label: string`、`value: string[]`、`options: Array<string | { label: string, value: string }>`、`maxSelected?: number`、`disabled?: boolean`、`onChange: (value: string[]) => void`。沿用 `RadioGroup` 的过滤容错，按原顺序取前 50 个有效唯一项；对象项缺少标签时可用字符串值兜底，非字符串标签/值、空白标签和重复值不会变成另一选项。只选中这些展示选项中的有效值，非法/重复/未知值不形成额外选中；用户变更只返回按 `options` 顺序排列的唯一 `string[]`，挂载或 props 变化不自动调用 setter 清洗状态。`maxSelected` 默认 50，有限值取整后 clamp 到 0–50；达到上限仅禁止新增勾选，仍可取消已有勾选，不自动修剪超过上限的现值。
15. `<NumberInput label="标签" value={amount} min={0} max={100} step={0.1} placeholder="可留空" disabled={false} onChange={setAmount} />` — 可空的精确数字输入。精确契约：`label: string`、`value: number | null`、`min?: number`、`max?: number`、`step?: number`、`placeholder?: string`、`disabled?: boolean`、`onChange: (value: number | null) => void`。`step` 默认 1，只用于 ArrowUp/ArrowDown 增减，不按 step 强制取整输入。宿主用 `type="text"`、`inputMode="decimal"` 与 spinbutton 语义保留最多 128 个字符的本地草稿，允许空串、`-`、小数或指数中间态，不直接用 `type="number"` 吞掉草稿；Enter 或失焦提交，空串提交 `null`，仅完整且有限的十进制/指数数值可提交并按有限 `min`/`max` clamp；`min > max` 时忽略这对边界。非有限或非法输入恢复最近权威值，并显示三语反馈 `Enter a finite number or leave this field empty.`。Escape 撤销草稿，IME 组字期间不提交；提交是单个未确认离散事件，不排队或自动重放。
16. `<Textarea label="标签" value={note} placeholder="可输入多行" rows={4} maxLength={8192} disabled={false} onChange={setNote} />` — 多行本地文本输入。精确契约：`label: string`、`value: string`、`placeholder?: string`、`rows?: number`、`maxLength?: number`、`disabled?: boolean`、`onChange: (value: string) => void`。复用 `Input` 的最新草稿、IME 保护、确认对账与拒绝恢复；每控件至多一个未确认连续事件并仅保留最新待发草稿，迟到确认不覆盖新编辑。`rows` 默认 4，取整 clamp 到 2–12；`maxLength` 默认 8192，取整 clamp 到 1–8192，按 UTF-16 代码单元计，只约束用户编辑值；已有受控超长 `value` 原样保留，不在挂载或 props 更新时截断或自动调用 setter。高度有界、可垂直调整，Enter 只换行，不是提交按钮。
17. `<Segmented label="标签" value={mode} options={[{ label: "摘要", value: "summary" }, { label: "详情", value: "detail" }]} disabled={false} onChange={setMode} />` — 短选项的分段选值控件。精确契约：`label: string`、`value: string`、`options: Array<string | { label: string, value: string }>`、`disabled?: boolean`、`onChange: (value: string) => void`。沿用 `RadioGroup` 的过滤容错，但只展示前 8 个有效唯一项；未知值保持无选中，不自动调用 setter。使用 radio/radiogroup 语义，支持 Tab、方向键、Home/End、Space/Enter。它选择一个字符串值而非 Tabs 容器，不提供 `Tabs`/`tabpanel`，不隐藏子树或缓存执行子树。

**控件共同约束**：由 `value` / `checked` 完全受控，只在同步 `onChange` 中更新 `useValue`；宿主只传原始 JSON 值（字符串、布尔值、唯一字符串数组或数字/null），不传 DOM Event，不新增 `onToggle` 或其它事件种类。上述选择控件、`NumberInput`、`Textarea` 在 `disabled={true}` 或缺少 `onChange` 时均禁用，不在挂载或 props 更新时隐式调用 setter。`RadioGroup` / `Checkbox` / `Switch` / `CheckboxGroup` / `Segmented` / `NumberInput` 每控件至多一个未确认离散事件，等待确认期间不重复派发、不排队合并、不自动重放；拒绝、回调过期或派发未接受时恢复最近权威值并显示反馈，用户可在恢复后再次操作。`Textarea` 沿用上文连续输入语义，不套用离散提交规则。宿主提供键盘操作与无障碍名称：RadioGroup 使用 Tab/方向键/Home/End/Space，Checkbox / CheckboxGroup / Switch 使用 Tab/Space；应始终提供清晰 `label`（Checkbox / Switch 兼容纯文本 `children` 作为标签兜底），缺省名称由宿主按中/英/日补齐。RadioGroup、CheckboxGroup 与 Segmented 只有整体外框，选项无独立外框；Segmented 选中项可有轻量底色。所有交互只修改查看者的局部本地状态，不新增宿主能力、HTTP API 或 CSP 例外；Desktop/Web/PWA 共享实现，Android 生产端继续源码只读，Android probe 原生 View 仍仅 `Stack/Button/Input/Text` 四种。

### 数据表格
18. `<Table columns={[{ key: "name", label: "名称", align: "left" | "right" }]} rows={[{ name: "A", cost: 10 }]} emptyText="暂无数据" />` — 结构化数据表（最多 12 列、200 行，单元格仅支持字符串/数字/布尔值）。

### 数据图表（原生 SVG，自动适配亮/暗主题与窄屏，支持点击/悬停交互）
19. `<BarChart title="标题" data={[{ label: "Q1", value: 120 }]} unit="万" />`
    - 适用于分类对比、排名、资源配额。`title` 必填（1–160 字符）；`data` 为 `{ label: string, value: number }[]`（最多 48 项，`label` 非空唯一且 ≤ 80 字符，`value` 为有限数值，支持 0 与负数）；`unit` 可选（≤ 16 字符）。
20. `<LineChart title="标题" data={[{ label: "1月", value: 10 }, { label: "2月", value: 18 }]} unit="万" />`
    - 适用于趋势与时间序列变化。参数与约束同 `BarChart`。
21. `<PieChart title="标题" data={[{ label: "计算", value: 45 }, { label: "存储", value: 55 }]} unit="%" />`
    - 适用于占比与构成分析。`data` 最多 8 项，每项 `value >= 0` 且至少有一项 `> 0`。

可用 `tone` 枚举：`"default" | "info" | "success" | "warning" | "danger"`。图表仅在 `title`、`unit`、`data` 符合上述数值与上限约束时渲染，请保证数值有限（不要出现 `NaN` 或 `Infinity`）。

## 4. 完整示例

### 跨块联动试算与图表

```intelligent-ui
export default function ConfigPanel() {
  const [users, setUsers] = useValue("users", 500)
  const [plan, setPlan] = useValue("plan", "pro")
  const unitPrice = plan === "enterprise" ? 48 : plan === "pro" ? 20 : 8
  const monthly = users * unitPrice

  return (
    <Card title="参数配置" subtitle="拖动滑块或切换方案，下方图表自动联动">
      <Stack gap="md">
        <Slider label="团队人数" value={users} min={50} max={2000} step={50} unit="人" onChange={setUsers} />
        <Select
          label="计费方案"
          value={plan}
          options={[
            { label: "基础版（¥8/人）", value: "basic" },
            { label: "专业版（¥20/人）", value: "pro" },
            { label: "企业版（¥48/人）", value: "enterprise" },
          ]}
          onChange={setPlan}
        />
        <Row gap="md">
          <Stat label="月度估算" value={`¥${monthly.toLocaleString()}`} tone="info" />
          <Stat label="年度估算" value={`¥${(monthly * 12).toLocaleString()}`} tone="success" />
        </Row>
      </Stack>
    </Card>
  )
}
```

第二个代码块直接通过相同的 key `"users"` 读取联动值并绘制图表：

```intelligent-ui
export default function CostBreakdown() {
  const [users] = useValue("users", 500)
  const data = [
    { label: "基础版", value: users * 8 },
    { label: "专业版", value: users * 20 },
    { label: "企业版", value: users * 48 },
  ]
  return (
    <Card title="三档方案月度成本对比">
      <BarChart title="月度成本（元）" data={data} unit="元" />
    </Card>
  )
}
```

### RadioGroup：平铺比较互斥方案

少量方案需要同时可见时使用单选组；初始选择显式来自 `useValue`，不是组件自动选择。

```intelligent-ui
export default function PlanChoice() {
  const [plan, setPlan] = useValue("radioPlan", "basic")
  const monthly = plan === "pro" ? 20 : 8
  return (
    <Card title="方案比较">
      <Stack>
        <RadioGroup
          label="计费方案"
          value={plan}
          options={[
            { label: "基础版（¥8/月）", value: "basic" },
            { label: "专业版（¥20/月）", value: "pro" },
          ]}
          onChange={setPlan}
        />
        <Text>{`当前方案月费：¥${monthly}`}</Text>
      </Stack>
    </Card>
  )
}
```

### Checkbox：独立附加项试算

复选框表达一个独立布尔值，不把勾选作为真实授权或提交审批。

```intelligent-ui
export default function OptionalService() {
  const [backup, setBackup] = useValue("includeBackup", false)
  return (
    <Card title="附加服务试算">
      <Stack>
        <Checkbox label="包含备份服务（¥30/月）" checked={backup} onChange={setBackup} />
        <Text>{`本地估算月费：¥${100 + (backup ? 30 : 0)}`}</Text>
      </Stack>
    </Card>
  )
}
```

### Switch：立即切换本地展示

开关只影响此交互块的本地状态，不暗示已修改宿主或远端系统。

```intelligent-ui
export default function DetailToggle() {
  const [details, setDetails] = useValue("showDetails", false)
  return (
    <Card title="本地详情展示">
      <Stack>
        <Switch label="显示试算说明" checked={details} onChange={setDetails} />
        <Text>{details ? "估算仅包含基础服务与已选附加项，不含税费。" : "已隐藏详细说明。"}</Text>
      </Stack>
    </Card>
  )
}
```

### CheckboxGroup：选择本地比较范围

多选项共用一个数组 key，示例显式给出初值，最多选择两项，不代表提交配置。

```intelligent-ui
export default function MultiChoice() {
  const [features, setFeatures] = useValue("compareFeatures", [])
  return (
    <Card title="本地比较范围">
      <Stack>
        <CheckboxGroup
          label="参与比较的附加项（最多两项）"
          value={features}
          options={[
            { label: "备份", value: "backup" },
            { label: "监控", value: "metrics" },
            { label: "审计", value: "audit" },
          ]}
          maxSelected={2}
          onChange={setFeatures}
        />
        <Text>{features.length ? `当前范围：${features.join("、")}` : "尚未选择附加项。"}</Text>
      </Stack>
    </Card>
  )
}
```

### NumberInput：保留小数精度的本地试算

输入完整数值后按 Enter 或移出焦点提交；空白表示未指定。`step` 只影响方向键增减，不会把输入的 `12.345` 强制取整为步长倍数。

```intelligent-ui
export default function PreciseNumber() {
  const [price, setPrice] = useValue("precisePrice", null)
  return (
    <Card title="精确价格试算">
      <Stack>
        <NumberInput label="单价（元）" value={price} min={0} max={10000} step={0.01} placeholder="留空表示未指定" onChange={setPrice} />
        <Text>{price === null ? "尚未指定单价。" : `三个单位的本地估算：${price * 3} 元`}</Text>
      </Stack>
    </Card>
  )
}
```

### Textarea：多行本地备注

Enter 保留换行，输入仅用于当前查看者的本地预览，不保存为 Wiki 或发送给模型。

```intelligent-ui
export default function MultilineNote() {
  const [note, setNote] = useValue("localNote", "第一行说明\n第二行假设")
  return (
    <Card title="本地备注预览">
      <Stack>
        <Textarea label="试算备注" value={note} placeholder="输入多行说明" rows={4} maxLength={1200} onChange={setNote} />
        <Text>{note || "暂无备注。"}</Text>
      </Stack>
    </Card>
  )
}
```

### Segmented：切换一个本地展示值

分段控件只选择 `mode`，不是 Tabs；用同一个 `Text` 更新说明，不隐藏或保留额外执行子树。

```intelligent-ui
export default function ViewMode() {
  const [mode, setMode] = useValue("localViewMode", "summary")
  return (
    <Card title="本地展示模式">
      <Stack>
        <Segmented
          label="说明详略"
          value={mode}
          options={[
            { label: "摘要", value: "summary" },
            { label: "详情", value: "details" },
          ]}
          onChange={setMode}
        />
        <Text>{mode === "details" ? "详细说明：只展示本地试算假设，不修改任何宿主或远端设置。" : "摘要：所有操作仅在本地生效。"}</Text>
      </Stack>
    </Card>
  )
}
```

## 5. 反模式与注意事项

- **不要**写出未闭合围栏或把代码块缩进在列表/引用内部。
- **不要**在事件或渲染中死循环、分配超大数组或超过配额（单块节点 ≤ 500、深度 ≤ 24、单次执行需在 200ms 内完成）。Table、Select、RadioGroup、CheckboxGroup、Segmented 与图表展开后的宿主渲染成本还受整块预算限制，应优先分页或汇总，不能靠堆叠多个表绕过单表上限。
- **不要**输出 `className`、`style`、`href="javascript:..."` 或原始 HTML 标签。
- 若涉及业务 Wiki 维护，**仅在**需要交互式推演/图表时附带 `intelligent-ui` 块，并确保正文结论不依赖必须运行组件才能读懂。
