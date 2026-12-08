import test from "node:test";
import assert from "node:assert/strict";
import {
  itemReferenceAt,
  itemReferences,
  insertItemReference,
  selectedItemReferences,
  mergeItemReferences,
} from "../src/kanban/references.ts";

test("only explicit selections survive edits; plain numbers never create or revive them", () => {
  const first = { id: "one", number: 12 }, second = { id: "two", number: 13 };
  assert.deepEqual(selectedItemReferences("Use #12 and #13"), []);
  assert.deepEqual(selectedItemReferences("Use #12 and #13", [first]), [first]);
  let selected = selectedItemReferences("Use #12 and #13", [first, second]);
  selected = selectedItemReferences("Use #13", selected);
  assert.deepEqual(selectedItemReferences("Use #12 and #13", selected), [second]);
  selected = selectedItemReferences("", selected);
  assert.deepEqual(selectedItemReferences("Use #12 and #13", selected), []);
  assert.deepEqual(mergeItemReferences([first], [first, second]), [first, second]);
});

test("# opens completion at the caret, including mid-message editing", () => {
  assert.deepEqual(itemReferenceAt("Review #release later", 15), {
    start: 7,
    end: 15,
    query: "release",
  });
  assert.deepEqual(itemReferenceAt("#12", 3), {
    start: 0,
    end: 3,
    query: "12",
  });
  assert.deepEqual(itemReferenceAt("See (#", 6), {
    start: 5,
    end: 6,
    query: "",
  });
  for (const text of [
    "https://example/#12",
    "foo#12",
    "`#12",
    "```go\n#12",
    "#1 ",
  ])
    assert.equal(itemReferenceAt(text, text.length), null, text);
});

test("selection inserts a stable reference and preserves the surrounding draft", () => {
  const text = "Review #release later";
  assert.deepEqual(insertItemReference(text, itemReferenceAt(text, 15), 12), {
    text: "Review #12  later",
    caret: 11,
  });
});

test("only ordinary item references can retain selected cards", () => {
  const text =
    "解决#12，参考 #13。 `#12`\n```\n#12\n```\nhttps://example/#12 #123abc";
  assert.deepEqual(
    itemReferences(text).map((item) => item.number),
    [12, 13],
  );
  assert.deepEqual(
    itemReferences("~~~\n#12\n~~~\n#13").map((item) => item.number),
    [13],
  );
});

test("multiline code spans and nested fences exclude completion and draft links", () => {
  for (const text of [
    "Use ``code\n#12 `` then #12",
    "- ````go #12\n  ```\n  #12\n  ````\n\n#12",
    "> > ~~~\r\n> > #12\r\n> > ~~~\r\n\r\n#12",
    "> ~~~\n> #12\n#12",
  ]) {
    const start = text.lastIndexOf("#12");
    for (
      let hidden = text.indexOf("#12");
      hidden < start;
      hidden = text.indexOf("#12", hidden + 3)
    ) {
      assert.equal(itemReferenceAt(text, hidden + 3), null, text);
    }
    assert.deepEqual(itemReferenceAt(text, text.length), {
      start,
      end: text.length,
      query: "12",
    });
    assert.deepEqual(itemReferences(text), [
      { number: 12, start, end: text.length },
    ]);
  }
  assert.equal(itemReferenceAt("> ~~~\n> #12", 11), null);
  const afterUnmatched = "Use `code\n\nThen #12";
  assert.equal(
    itemReferenceAt(afterUnmatched, afterUnmatched.length)?.query,
    "12",
  );
});
