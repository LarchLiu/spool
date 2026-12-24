---
name: intelligent-ui
description: 在 Spool 聊天回复与业务 Wiki 文档中编写轻量级交互式 UI 组件块（参数试算器、对比面板、多维度图表、交互式图解），通过 ```intelligent-ui 代码块呈现。
metadata:
  version: "1.0.0"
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

## 3. 允许使用的 14 个内置组件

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

### 数据表格
11. `<Table columns={[{ key: "name", label: "名称", align: "left" | "right" }]} rows={[{ name: "A", cost: 10 }]} emptyText="暂无数据" />` — 结构化数据表（最多 12 列、200 行，单元格仅支持字符串/数字/布尔值）。

### 数据图表（原生 SVG，自动适配亮/暗主题与窄屏，支持点击/悬停交互）
12. `<BarChart title="标题" data={[{ label: "Q1", value: 120 }]} unit="万" />`
    - 适用于分类对比、排名、资源配额。`title` 必填（1–160 字符）；`data` 为 `{ label: string, value: number }[]`（最多 48 项，`label` 非空唯一且 ≤ 80 字符，`value` 为有限数值，支持 0 与负数）；`unit` 可选（≤ 16 字符）。
13. `<LineChart title="标题" data={[{ label: "1月", value: 10 }, { label: "2月", value: 18 }]} unit="万" />`
    - 适用于趋势与时间序列变化。参数与约束同 `BarChart`。
14. `<PieChart title="标题" data={[{ label: "计算", value: 45 }, { label: "存储", value: 55 }]} unit="%" />`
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

## 5. 反模式与注意事项

- **不要**写出未闭合围栏或把代码块缩进在列表/引用内部。
- **不要**在事件或渲染中死循环、分配超大数组或超过配额（单块节点 ≤ 500、深度 ≤ 24、单次执行需在 200ms 内完成）。Table、Select 与图表展开后的宿主渲染成本还受整块预算限制，应优先分页或汇总，不能靠堆叠多个表绕过单表上限。
- **不要**输出 `className`、`style`、`href="javascript:..."` 或原始 HTML 标签。
- 若涉及业务 Wiki 维护，**仅在**需要交互式推演/图表时附带 `intelligent-ui` 块，并确保正文结论不依赖必须运行组件才能读懂。
