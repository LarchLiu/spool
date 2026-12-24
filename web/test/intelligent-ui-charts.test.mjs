import assert from "node:assert/strict";
import test from "node:test";
import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import {
  BarChart,
  LineChart,
  PieChart,
} from "../src/intelligent-ui/charts.tsx";

function render(Component, values, props = {}) {
  const data = values.map((value, i) => ({ label: "Q" + (i + 1), value }));
  return renderToStaticMarkup(
    createElement(Component, { title: "Sales", data, ...props }),
  );
}

test("bars straddle zero and lines keep the original point order", () => {
  const bars = render(BarChart, [-1, 3], { unit: "kg" });
  assert.match(bars, /<rect [^>]*y="75%" height="25%"/);
  assert.match(bars, /<rect [^>]*y="0%" height="75%"/);
  assert.match(bars, /aria-label="Q1 · -1 kg"/);
  const line = render(LineChart, [3, -1]);
  assert.match(line, /<line x1="25%" y1="0%" x2="75%" y2="100%"/);
  assert.match(render(LineChart, [0]), /<circle [^>]*cy="50%"/);
  for (const Chart of [BarChart, LineChart]) {
    assert.doesNotMatch(
      render(Chart, [-Number.MAX_VALUE, Number.MAX_VALUE]),
      /NaN|Infinity/,
    );
  }
});

test("pie shares stay finite and zero values keep their legend entries", () => {
  const pie = render(PieChart, [Number.MAX_VALUE, 0, Number.MAX_VALUE]);
  assert.equal(pie.match(/50%/g).length, 2);
  assert.equal(pie.match(/<button/g).length, 3);
  assert.equal(pie.match(/<circle/g).length, 2);
  assert.match(render(PieChart, [7]), /100%/);
  assert.match(render(PieChart, [0, 0], { locale: "zh-CN" }), /暂无图表数据/);
  assert.match(
    render(PieChart, [-1, 2], { locale: "ja" }),
    /グラフのデータが無効です/,
  );
});

test("chart inputs are bounded and labels stay plain text", () => {
  for (const Chart of [BarChart, LineChart, PieChart]) {
    const limit = Chart === PieChart ? 8 : 48;
    assert.match(render(Chart, Array(limit).fill(1)), /<svg/);
    assert.match(render(Chart, []), /No chart data/);
    for (const values of [[NaN], [Infinity], ["3"], Array(limit + 1).fill(1)]) {
      assert.match(render(Chart, values), /Invalid chart data/);
    }
    for (const data of [
      null,
      [null],
      [
        { label: "A", value: 1 },
        { label: " A ", value: 2 },
      ],
    ]) {
      assert.match(render(Chart, [], { data }), /Invalid chart data/);
    }
    const html = render(Chart, [], {
      data: [{ label: "<script>bad</script>", value: 1 }],
      dangerouslySetInnerHTML: { __html: "<iframe></iframe>" },
    });
    assert.match(html, /&lt;script&gt;bad/);
    assert.doesNotMatch(html, /<script|<iframe/);
  }
});
