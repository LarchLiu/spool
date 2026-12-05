import assert from "node:assert/strict";
import test from "node:test";

const originalNavigator = Object.getOwnPropertyDescriptor(globalThis, "navigator");
Object.defineProperty(globalThis, "navigator", { configurable: true, value: { languages: ["en"] } });
const { meetingDetailReader, meetingDialoguePages } = await import("../src/meetings-api.ts");
const { APIError } = await import("../src/api.ts");
const { meetingDialogueSpeakerName } = await import("../src/meetings-model.ts");
if (originalNavigator) Object.defineProperty(globalThis, "navigator", originalNavigator);
else delete globalThis.navigator;

const chunk = (seq) => ({ seq, offset_ms: seq * 1_000, duration_ms: 1_000 });
const segment = (id, start_ms, text = id) => ({ id, start_ms, end_ms: start_ms + 1000, text });
const head = {
  id: "meeting-1", title: "Initial title", status: "recording", can_manage: true,
  notes_chat_id: "notes-1", chunk_revision: 3, segment_revision: 10,
  chunks: [chunk(1)], segments: [segment("s1", 1000)],
  next_chunk_seq: 1, next_segment_cursor: "1000.2000.s1",
};
const emptyPages = { chunks: [], segments: [] };

test("dialogue speaker names match the server's Unicode whitespace, control and length rules", () => {
  const name = "𠮷".repeat(80);
  assert.deepEqual(meetingDialogueSpeakerName(`\u0085 ${name}\t　`), { name, error: undefined });
  assert.deepEqual(meetingDialogueSpeakerName("\u0085 "), { name: "", error: undefined });
  const withBOM = "\uFEFFAda";
  assert.deepEqual(meetingDialogueSpeakerName(withBOM), { name: withBOM, error: undefined });
  assert.equal(meetingDialogueSpeakerName(`${name}𠮷`).error, "tooLong");
  for (const control of ["\t", "\n", "\u001f", "\u007f", "\u0085"]) {
    assert.equal(meetingDialogueSpeakerName(`A${control}da`).error, "control");
  }
});

function deferred() {
  let resolve;
  const promise = new Promise((pass) => { resolve = pass; });
  return { promise, resolve };
}

test("publishes the head and successful stream even when the other tail fails, then refreshes metadata and retries only the failed cursor", async () => {
  const wait = deferred();
  const requests = [];
  const updates = [];
  let failTail = true;
  const reader = meetingDetailReader(async (suffix, query) => {
    requests.push([suffix, query]);
    if (!suffix && query.metadata) return { ...emptyPages, title: "Updated title", status: "complete", can_manage: false,
      chunk_revision: 3, segment_revision: 11, segments: [segment("newly-caught-up", 5000)] };
    if (!suffix && query.chunk_since) {
      return {
        ...emptyPages, title: "Updated title", status: "complete", can_manage: false,
        chunk_revision: 4, segment_revision: 12,
        chunks: [chunk(2)], segments: [segment("s1", 1000, "Edited"), segment("s0", 0)],
      };
    }
    if (!suffix) return head;
    if (suffix === "/chunks") {
      if (failTail) {
        await wait.promise;
        throw new Error("chunk page unavailable");
      }
      return { chunks: [chunk(3)] };
    }
    return { segments: [segment("s2", 3000)] };
  });
  const poll = () => reader.poll(new AbortController().signal, (result) => updates.push(result));
  const first = poll();
  await new Promise(queueMicrotask);
  assert.equal(updates[0].detail.title, "Initial title");
  assert.equal(updates[0].moreSegments, true);
  assert.deepEqual(updates.at(-1).detail.segments.map((item) => item.id), ["s1", "s2"]);
  assert.equal(updates.at(-1).moreChunks, true);
  wait.resolve();
  await assert.rejects(first, /unavailable/);

  failTail = false;
  await poll();
  assert.equal(updates.at(-2).detail.title, "Updated title");
  assert.equal(updates.at(-2).detail.can_manage, false);
  assert.equal(updates.at(-2).detail.notes_chat_id, undefined);
  assert.equal(updates.at(-2).detail.segments.at(-1).id, "newly-caught-up");
  assert.equal(updates.at(-1).moreChunks, false);
  await poll();
  assert.deepEqual(updates.at(-1).detail.segments.map((item) => item.text), ["s0", "Edited", "s2", "newly-caught-up"]);
  assert.deepEqual(updates.at(-1).detail.chunks.map((item) => item.seq), [1, 2, 3]);
  assert.deepEqual(requests, [
    ["", {}], ["/chunks", { after: "1" }], ["/segments", { after: "1000.2000.s1" }],
    ["", { metadata: "1", segment_since: "10" }], ["/chunks", { after: "1" }],
    ["", { chunk_since: "3", segment_since: "11" }],
  ]);
});

test("bounds delta tails to the advertised revision and drops the previous detail on access failure/reset", async () => {
  const requests = [];
  let denied = false, restored = false;
  const reader = meetingDetailReader(async (suffix, query) => {
    requests.push([suffix, query]);
    if (suffix) {
      if (denied) throw new APIError("Project access revoked", 404);
      return { segments: [segment("s3", 4000)] };
    }
    if (query.segment_since) {
      if (restored) throw new APIError("Reload detail", 409);
      return { ...head, ...emptyPages, next_chunk_seq: undefined, next_segment_cursor: undefined,
        segment_revision: 12, next_segment_revision: 11, segments: [segment("s2", 2000)] };
    }
    return { ...head, ...emptyPages, next_chunk_seq: undefined, next_segment_cursor: undefined,
      segments: [segment(restored ? "new" : "s1", 1000)] };
  });
  let current;
  const poll = () => reader.poll(new AbortController().signal, (result) => { current = result; });
  await poll();
  await poll();
  assert.deepEqual(current.detail.segments.map((row) => row.id), ["s1", "s2", "s3"]);
  assert.deepEqual(requests.at(-1), ["/segments", { since: "11", through: "12" }]);
  denied = true;
  await assert.rejects(poll, { status: 404 });
  reader.reset();
  await poll();
  assert.deepEqual(requests.at(-1), ["", {}]);
  restored = true;
  await poll();
  assert.deepEqual(current.detail.segments.map((row) => row.id), ["new"]);
});

const dialoguePage = (revision, id, speaker, next) => ({
  status: "complete", can_generate: false, max_speakers: 16, speaker_count: 3, revision,
  segments: [{ id, text: `Line ${id}`, start_ms: id * 1000, end_ms: id * 1000 + 1000, speaker, original_speaker: 0 }],
  next,
});

test("dialogue pagination never blends assignments across review revisions", async () => {
  const requests = [];
  const freshHead = dialoguePage(2, 1, 2, 1);
  const freshTail = dialoguePage(2, 2, 3);
  const read = async (after) => {
    requests.push(after);
    return after === undefined ? freshHead : freshTail;
  };
  const signal = new AbortController().signal;
  const result = await meetingDialoguePages(read, dialoguePage(1, 1, 1, 1), 2, undefined, signal);
  assert.deepEqual(requests, [1, undefined, 1]);
  assert.deepEqual(result, [freshHead, freshTail]);
  requests.length = 0;
  assert.deepEqual(await meetingDialoguePages(read, freshHead, 2, result, signal), result);
  assert.deepEqual(requests, [], "steady polls do not download previously opened tail pages");
});

test("dialogue pagination stops on repeated cursors and aborts late pages", async () => {
  const head = dialoguePage(1, 1, 1, 1);
  const controller = new AbortController();
  let requests = 0;
  await assert.rejects(meetingDialoguePages(async () => {
    requests++;
    return dialoguePage(1, 2, 2, 1);
  }, head, 3, undefined, controller.signal), /meetings.connectionLost/);
  assert.equal(requests, 1);

  const wait = deferred();
  const read = meetingDialoguePages(() => wait.promise, head, 2, undefined, controller.signal);
  controller.abort();
  wait.resolve(dialoguePage(1, 2, 2));
  await assert.rejects(read, { name: "AbortError" });
});

test("navigation cancellation prevents late pages from publishing", async () => {
  const wait = deferred();
  const controller = new AbortController();
  const updates = [];
  const reader = meetingDetailReader(async (suffix) => suffix ? wait.promise : { ...head, next_chunk_seq: undefined });
  const poll = reader.poll(controller.signal, (result) => updates.push(result));
  await new Promise(queueMicrotask);
  assert.equal(updates.length, 1);
  controller.abort();
  wait.resolve({ segments: [segment("private-late-segment", 10000)] });
  await assert.rejects(poll, { name: "AbortError" });
  assert.equal(updates.length, 1);
});
