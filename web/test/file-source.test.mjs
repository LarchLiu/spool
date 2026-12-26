import { test } from "node:test";
import assert from "node:assert/strict";
import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import {
  FileSource,
  FileSourceBoundary,
  PlainFileSource,
  centerSourceLine,
  sourceScrollAnchors,
} from "../.test-build/components/web/src/file-source.js";
import {
  protectTypographyScroll,
  updateTypographyLayout,
} from "../.test-build/components/web/src/typography-layout.js";

test("source previews use the existing single-file renderer in both themes", () => {
  for (const theme of ["light", "dark"]) {
    const html = renderToStaticMarkup(
      createElement(FileSource, {
        path: "src/example.tsx",
        contents: "export const label = <span>Hello</span>;",
        line: 1,
        theme,
      }),
    );
    assert.match(html, /<diffs-container[^>]*class="file-code-preview"/);
    assert.match(html, /<pre class="file-source"/);
    assert.match(html, /export const label = &lt;span&gt;Hello&lt;\/span&gt;;/);
    assert.doesNotMatch(html, /contenteditable|textarea/);
  }
});

test("the plain source fallback preserves blank lines, indentation and inert markup", () => {
  const html = renderToStaticMarkup(
    createElement(PlainFileSource, {
      contents: "  const value = 1;\n\n<script>alert('test')</script>\n",
      line: 3,
    }),
  );
  assert.equal((html.match(/data-line="/g) || []).length, 4);
  assert.match(html, /<code>  const value = 1;<\/code>/);
  assert.match(html, /file-source-line highlighted[^>]*data-line="3"/);
  assert.match(html, /&lt;script&gt;alert/);
  assert.doesNotMatch(html, /<script/);
  const empty = renderToStaticMarkup(
    createElement(PlainFileSource, { contents: "" }),
  );
  assert.match(empty, /data-line="1"/);
});

test("renderer failures fall back to complete readable source with the target line", () => {
  const contents = "first\nsecond\nthird";
  const boundary = new FileSourceBoundary({
    contents,
    line: 2,
    children: createElement("div", null, "Highlighted"),
  });
  assert.equal(boundary.render().props.children, "Highlighted");
  boundary.state = FileSourceBoundary.getDerivedStateFromError(
    new Error("render failed"),
  );
  const html = renderToStaticMarkup(boundary.render());
  assert.match(html, /<code>first<\/code>/);
  assert.match(html, /<code>second<\/code>/);
  assert.match(html, /<code>third<\/code>/);
  assert.match(html, /highlighted[^>]*data-line="2"/);
});

test("source navigation cancels a pending Shadow DOM reading restoration", (t) => {
  const surface = new EventTarget(),
    scroller = new EventTarget();
  Object.assign(scroller, {
    ownerDocument: { defaultView: surface },
    isConnected: true,
    scrollTop: 100,
    clientHeight: 300,
    getBoundingClientRect: () => ({ top: 200 }),
  });
  let restored = false;
  t.after(
    protectTypographyScroll(
      scroller,
      () => false,
      () => true,
      {
        capture: () => ({ id: "20", offset: 2 }),
        restore: () => {
          restored = true;
        },
      },
    ),
  );
  updateTypographyLayout(
    "source-target",
    () =>
      centerSourceLine(scroller, {
        getBoundingClientRect: () => ({ top: 600, height: 20 }),
      }),
    surface,
  );
  assert.equal(scroller.scrollTop, 360);
  assert.equal(restored, false);
});

test("unified diff 的相同行号按实际行索引与类型恢复，fallback 仍按行号恢复", () => {
  for (const shadow of [true, false]) {
    const removed = { dataset: { line: "20", lineIndex: "30,20", lineType: "deletion" },
      getBoundingClientRect: () => ({ top: 60, bottom: 90 }) };
    let top = 96;
    const added = { dataset: shadow ? { line: "20", lineIndex: "31,20", lineType: "addition" } : { line: "21" },
      getBoundingClientRect: () => ({ top, bottom: top + 30 }) };
    const rows = { querySelectorAll: () => [removed, added] };
    const scroller = { scrollTop: 500, getBoundingClientRect: () => ({ top: 100, bottom: 400 }),
      querySelector: (selector) => selector.startsWith("diffs-container")
        ? (shadow ? { shadowRoot: { querySelector: () => rows } } : null) : rows };
    const anchors = sourceScrollAnchors(scroller), captured = anchors.capture();
    assert.equal(captured.offset, -4);
    top += 50;
    anchors.restore(captured);
    assert.equal(scroller.scrollTop, 550);
  }
});

test("line navigation centers inside the preview without scrolling the conversation", () => {
  const scroller = {
    scrollTop: 100,
    clientHeight: 300,
    getBoundingClientRect: () => ({ top: 200 }),
  };
  const row = { getBoundingClientRect: () => ({ top: 600, height: 20 }) };
  centerSourceLine(scroller, row);
  assert.equal(scroller.scrollTop, 360);
});
