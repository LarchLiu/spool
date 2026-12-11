import test from "node:test";
import assert from "node:assert/strict";
import {
  threadReferenceAt,
  threadReferences,
  insertThreadReference,
  selectedThreadReferences,
  mergeThreadReferences,
  optionalKanbanThreadIDs,
} from "../src/kanban/references.ts";

test("only explicit selections survive edits; plain numbers never create or revive them", () => {
  const first = { id: "one", number: 12 }, second = { id: "two", number: 13 };
  assert.deepEqual(selectedThreadReferences("Use #12 and #13"), []);
  assert.deepEqual(selectedThreadReferences("Use #12 and #13", [first]), [first]);
  let selected = selectedThreadReferences("Use #12 and #13", [first, second]);
  selected = selectedThreadReferences("Use #13", selected);
  assert.deepEqual(selectedThreadReferences("Use #12 and #13", selected), [second]);
  selected = selectedThreadReferences("", selected);
  assert.deepEqual(selectedThreadReferences("Use #12 and #13", selected), []);
  assert.deepEqual(mergeThreadReferences([first], [first, second]), [first, second]);
});

test("# opens completion at the caret, including mid-message editing", () => {
  assert.deepEqual(threadReferenceAt("Review #release later", 15), {
    start: 7,
    end: 15,
    query: "release",
  });
  assert.deepEqual(threadReferenceAt("#12", 3), {
    start: 0,
    end: 3,
    query: "12",
  });
  assert.deepEqual(threadReferenceAt("See (#", 6), {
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
    assert.equal(threadReferenceAt(text, text.length), null, text);
});

test("leading hashes use the same caret rules as references inside a draft", () => {
  for (const prefix of ["", "Discuss "]) {
    const text = `${prefix}# 原草稿🙂\n末尾`;
    const caret = prefix.length + 1;
    assert.deepEqual(threadReferenceAt(text, caret), { start: prefix.length, end: caret, query: "" });
    assert.deepEqual(insertThreadReference(text, threadReferenceAt(text, caret), 12), {
      text: `${prefix}#12  原草稿🙂\n末尾`, caret: prefix.length + 4,
    });
    for (const position of [prefix.length, caret + 1, text.length])
      assert.equal(threadReferenceAt(text, position), null);
  }
  assert.deepEqual(threadReferenceAt("#", 1), { start: 0, end: 1, query: "" });
  assert.equal(threadReferenceAt("#", 0), null);
  assert.equal(threadReferenceAt("# draft", -1), null);
  assert.equal(threadReferenceAt("# draft", 8), null);
});

test("selection inserts a stable reference and preserves the surrounding draft", () => {
  const text = "Review #release later";
  assert.deepEqual(insertThreadReference(text, threadReferenceAt(text, 15), 12), {
    text: "Review #12  later",
    caret: 11,
  });
});

test("only ordinary item references can retain selected cards", () => {
  const text =
    "解决#12，参考 #13。 `#12`\n```\n#12\n```\nhttps://example/#12 #123abc";
  assert.deepEqual(
    threadReferences(text).map((item) => item.number),
    [12, 13],
  );
  assert.deepEqual(
    threadReferences("~~~\n#12\n~~~\n#13").map((item) => item.number),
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
      assert.equal(threadReferenceAt(text, hidden + 3), null, text);
    }
    assert.deepEqual(threadReferenceAt(text, text.length), {
      start,
      end: text.length,
      query: "12",
    });
    assert.deepEqual(threadReferences(text), [
      { number: 12, start, end: text.length },
    ]);
  }
  assert.equal(threadReferenceAt("> ~~~\n> #12", 11), null);
  const afterUnmatched = "Use `code\n\nThen #12";
  assert.equal(
    threadReferenceAt(afterUnmatched, afterUnmatched.length)?.query,
    "12",
  );
});

test("optionalKanbanThreadIDs omits empty selections and deduplicates non-empty ones", () => {
  assert.deepEqual(optionalKanbanThreadIDs(), {});
  assert.deepEqual(optionalKanbanThreadIDs([]), {});
  assert.deepEqual(optionalKanbanThreadIDs([{ id: "" }]), {});
  assert.equal("kanban_item_ids" in optionalKanbanThreadIDs([]), false);
  assert.deepEqual(
    optionalKanbanThreadIDs([{ id: "one" }, { id: "one" }, { id: "two" }]),
    { kanban_item_ids: ["one", "two"] },
  );
});
