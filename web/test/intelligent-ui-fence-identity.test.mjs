import assert from "node:assert/strict";
import test from "node:test";
import { unified } from "unified";
import remarkParse from "remark-parse";
import { remarkIntelligentUI } from "../src/intelligent-ui/remark-intelligent-ui.ts";

const fence = "```intelligent-ui\n";
const source = "<Stack><Text>正文</Text></Stack>";

test("缺少或伪造位置的恢复节点不获得交互执行标记", () => {
  for (const position of [
    undefined,
    { start: { offset: -1 }, end: { offset: 10 } },
    { start: { offset: 0 }, end: { offset: 1000 } },
    { start: { offset: 0.5 }, end: { offset: 10 } },
    { start: { offset: 0 }, end: { offset: 12 } },
  ]) {
    const raw =
      position?.start.offset === 0 && position?.end.offset === 12
        ? "ordinary text"
        : fence + source;
    const node = {
      type: "code",
      lang: "intelligent-ui",
      value: source,
      position,
    };
    remarkIntelligentUI()({ type: "root", children: [node] }, { value: raw });
    assert.equal(
      node.data?.hProperties?.["data-intelligent-ui-index"],
      undefined,
    );
  }
});

test("定位必须与真实 intelligent-ui 开围栏匹配", () => {
  for (const raw of [
    "```javascript\n" + source,
    "```\n" + source,
    "~~~text\n" + source,
  ]) {
    const node = {
      type: "code",
      lang: "intelligent-ui",
      value: source,
      position: { start: { offset: 0 }, end: { offset: raw.length } },
    };
    remarkIntelligentUI()({ type: "root", children: [node] }, { value: raw });
    assert.equal(
      node.data?.hProperties?.["data-intelligent-ui-index"],
      undefined,
    );
  }
});

test("围栏逐字符到达时原始身份保持追加，代码值回收不改变身份关系", () => {
  const processor = unified().use(remarkParse).use(remarkIntelligentUI);
  let previous = "";
  for (const ending of ["", "\n`", "\n``", "\n```", "\n```\n"]) {
    const raw = fence + source + ending;
    const node = processor.runSync(processor.parse(raw), { value: raw })
      .children[0];
    const props = node.data.hProperties;
    assert.equal(props["data-intelligent-ui-index"], "0");
    const identity = raw.slice(
      Number(props["data-intelligent-ui-start"]),
      Number(props["data-intelligent-ui-end"]),
    );
    assert.ok(identity.startsWith(previous));
    previous = identity;
    if (ending === "\n``") assert.equal(node.value, source + ending);
    if (ending === "\n```\n") assert.equal(node.value, source);
  }
});
