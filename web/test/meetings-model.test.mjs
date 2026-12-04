import assert from "node:assert/strict";
import test from "node:test";
import { canControlChat } from "../.test-build/chat-state.js";
import {
  localMeetingForProject,
  matchingSegments,
  meetingChunkAt,
  meetingIndicatorState,
  meetingSelection,
  meetingTime,
  meetingTimeline,
  nextMeetingChunk,
} from "../.test-build/meetings-model.js";

const local = {
  project: "local-project",
  id: "local-meeting",
  status: "recording",
};

test("only matching recordings that are active or paused create an indicator", () => {
  assert.equal(meetingIndicatorState(local, "other-project"), undefined);
  assert.equal(meetingIndicatorState(undefined, local.project), undefined);
  assert.deepEqual(meetingIndicatorState(local, local.project), local);
  assert.equal(
    meetingIndicatorState({ ...local, status: "paused" }, local.project)
      ?.status,
    "paused",
  );
  for (const status of ["starting", "stopping"]) {
    assert.equal(
      meetingIndicatorState({ ...local, status }, local.project),
      undefined,
    );
  }
});

test("archive selection resumes the active meeting, but a deep link remains selected", () => {
  const meetings = [{ id: "archived-meeting", status: "recording" }];
  assert.equal(meetingSelection(null, local, meetings), local.id);
  const waitingForServer = { ...local, id: undefined };
  assert.equal(meetingSelection(null, waitingForServer, meetings), "");
  assert.equal(
    meetingSelection(meetings[0].id, waitingForServer, meetings),
    meetings[0].id,
  );
  assert.equal(
    meetingSelection(meetings[0].id, local, meetings),
    meetings[0].id,
  );
  assert.equal(
    meetingSelection(
      null,
      localMeetingForProject(local, "other-project"),
      meetings,
    ),
    meetings[0].id,
  );
  assert.equal(meetingSelection(null, undefined, []), "");
});

test("timeline seeks by audio offset and skips only missing intervals while playing", () => {
  const chunks = [
    { seq: 3, offset_ms: 9000, duration_ms: 3000 },
    { seq: 1, offset_ms: 0, duration_ms: 4000 },
  ];
  const timeline = meetingTimeline({
    duration_ms: 15000,
    uploaded_ms: 7000,
    chunks,
  });
  assert.deepEqual(
    timeline.chunks.map((chunk) => chunk.seq),
    [1, 3],
  );
  assert.equal(timeline.duration, 15000);
  assert.equal(timeline.hasGap, true);
  assert.equal(timeline.trailingGap, true);
  assert.equal(meetingChunkAt(timeline.chunks, 3999)?.seq, 1);
  assert.equal(meetingChunkAt(timeline.chunks, 4000), undefined);
  assert.equal(nextMeetingChunk(timeline.chunks, 4000)?.seq, 3);
  assert.equal(nextMeetingChunk(timeline.chunks, 12000), undefined);
  assert.equal(
    meetingTimeline({ duration_ms: 0, uploaded_ms: 0, chunks: [] }).hasGap,
    false,
  );
  assert.equal(meetingTime(3701000), "1:01:41");
});

test("transcript search combines locale-aware text with stable speaker identifiers", () => {
  const segments = [
    { id: "s1", text: "Résumé", speaker: "speaker-a" },
    { id: "s2", text: "Résumé", speaker: "speaker-b" },
    { id: "s3", text: "Something else" },
  ];
  assert.deepEqual(matchingSegments(segments, " RÉSUMÉ ", "speaker-b", "en"), [
    segments[1],
  ]);
  assert.deepEqual(matchingSegments(segments, "", "", "en"), segments);
  assert.deepEqual(matchingSegments(segments, "missing", "", "en"), []);
});

test("forged or obsolete chat permissions cannot enable changes to linked notes in the UI", () => {
  assert.equal(
    canControlChat(
      { project_plugin: "meetings", can_control: true, user_id: "owner" },
      "owner",
    ),
    false,
  );
  assert.equal(
    canControlChat(
      { project_plugin: "wiki", can_control: true, user_id: "owner" },
      "owner",
    ),
    true,
  );
});
