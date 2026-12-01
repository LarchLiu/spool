import assert from "node:assert/strict";
import test from "node:test";
import { loadTaskPages } from "../src/taskflow/data-pages.ts";

const signal = () => new AbortController().signal;
const rows = (...ids) => ids.map((id) => ({ id }));

test("refresh follows the current filtered list to the same page depth", async () => {
  const path = "/tasks?status=unfinished";
  let all = rows("a", "b#", "c?", "d", "e", "f", "g");
  const requests = [];
  const read = async (url) => {
    requests.push(url);
    const after = new URL(url, "https://example.test").searchParams.get(
      "after",
    );
    const index =
      after === null ? 0 : all.findIndex(({ id }) => id === after) + 1;
    if (after !== null && index === 0) return { items: [], next_cursor: "" };
    const items = all.slice(index, index + 2);
    return {
      items,
      next_cursor: all.length > index + 2 ? items.at(-1).id : "",
    };
  };
  const first = await loadTaskPages(path, 2, read, signal());
  assert.deepEqual(first, { data: rows("a", "b#", "c?", "d"), next: "d" });
  assert.deepEqual(requests.splice(0), [path, `${path}&after=b%23`]);

  all = all.filter(({ id }) => id !== "b#");
  const refreshed = await loadTaskPages(path, 2, read, signal());
  assert.deepEqual(refreshed, { data: rows("a", "c?", "d", "e"), next: "e" });
  assert.deepEqual(requests.splice(0), [path, `${path}&after=c%3F`]);

  all = rows("a");
  assert.deepEqual(await loadTaskPages(path, 2, read, signal()), {
    data: rows("a"),
    next: "",
  });
  assert.deepEqual(requests, [path]);
});

test("board pages preserve metadata and merge items and task projections without duplicate IDs", async () => {
  const pages = [
    {
      items: rows("a", "b"),
      tasks: rows("task1"),
      collections: [],
      next_cursor: "b",
    },
    {
      items: rows("b", "c"),
      tasks: rows("task1", "task2"),
      collections: rows("collection"),
      next_cursor: "c",
    },
  ];
  const result = await loadTaskPages(
    "/project-plugins/p/kanban",
    2,
    async () => pages.shift(),
    signal(),
  );
  assert.deepEqual(result, {
    data: {
      items: rows("a", "b", "c"),
      tasks: rows("task1", "task2"),
      collections: rows("collection"),
      next_cursor: "c",
    },
    next: "c",
  });
});

test("non-page resources return the original payload without continuing", async () => {
  const data = { specs: [], reviews: [], decisions: [] };
  let reads = 0;
  const result = await loadTaskPages(
    "/tasks/task/history",
    2,
    async () => {
      reads++;
      return data;
    },
    signal(),
  );
  assert.strictEqual(result.data, data);
  assert.equal(result.next, "");
  assert.equal(reads, 1);
});

test("an aborted refresh does not request more pages or publish a partial result", async () => {
  const controller = new AbortController();
  const requests = [];
  let resolveFirstPage;
  const firstPage = new Promise((resolve) => {
    resolveFirstPage = resolve;
  });
  const loading = loadTaskPages(
    "/tasks",
    2,
    (path) => {
      requests.push(path);
      return firstPage;
    },
    controller.signal,
  );
  controller.abort();
  resolveFirstPage({ items: rows("a"), next_cursor: "a" });
  await assert.rejects(loading, { name: "AbortError" });
  assert.deepEqual(requests, ["/tasks"]);
});
