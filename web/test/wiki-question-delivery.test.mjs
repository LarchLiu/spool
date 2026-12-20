import { test } from "node:test";
import assert from "node:assert/strict";
import { wikiQuestionSubmission } from "../src/wiki/host.ts";

const question = { question: "Explain", document: "index.md", revision: "pinned", model: "model", backend: "deepseek-harness", reasoning_effort: "high", permission_mode: "read-only", files: [] };

test("ordinary Wiki questions omit the new delivery field", () => {
  const value = wikiQuestionSubmission(question);
  assert.equal(Object.hasOwn(value, "delivery"), false);
  assert.equal(value.model, "model");
  assert.equal(value.permission_mode, "read-only");
});

test("running Wiki question delivery preserves evidence but never reconfigures", () => {
  for (const delivery of ["steer", "queue"]) {
    const value = wikiQuestionSubmission(question, delivery);
    assert.deepEqual(value, { question: "Explain", document: "index.md", revision: "pinned", backend: "deepseek-harness", files: [], delivery });
    for (const field of ["model", "reasoning_effort", "permission_mode"]) assert.equal(Object.hasOwn(value, field), false);
  }
});
