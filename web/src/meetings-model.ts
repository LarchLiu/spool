import type { Agent, Backend } from "./types";

export type MeetingStatus =
  "recording" | "processing" | "complete" | "interrupted";

export type MeetingSummary = {
  id: string;
  title: string;
  device: string;
  status: MeetingStatus;
  created_at: number;
  duration_ms: number;
  uploaded_ms: number;
  can_manage: boolean;
  stale?: boolean;
};

export type MeetingCollection = {
  meetings: MeetingSummary[];
  can_record: boolean;
  can_manage_recordings?: boolean;
};
export type MeetingSegment = {
  id: string;
  start_ms: number;
  end_ms: number;
  text: string;
  speaker?: string;
};
export type MeetingChunk = {
  seq: number;
  offset_ms: number;
  duration_ms: number;
};
export type MeetingChunkPage = {
  chunks: MeetingChunk[];
  next_chunk_seq?: number;
  next_chunk_revision?: number;
};
export type MeetingSegmentPage = {
  segments: MeetingSegment[];
  next_segment_cursor?: string;
  next_segment_revision?: number;
};
export type MeetingDetail = MeetingSummary &
  MeetingChunkPage &
  MeetingSegmentPage & {
    speakers: Record<string, string>;
    notes_chat_id?: string;
    chunk_revision?: number;
    segment_revision?: number;
  };

export const meetingDialogueSpeakerNameLimit = 80;

export function meetingDialogueSpeakerName(draft: string) {
  // Match Go's strings.TrimSpace and unicode.IsControl, including NEL and excluding BOM from trim.
  const name = draft.replace(/^\p{White_Space}+|\p{White_Space}+$/gu, "");
  const error = [...name].length > meetingDialogueSpeakerNameLimit ? "tooLong"
    : /\p{Cc}/u.test(name) ? "control" : undefined;
  return { name, error };
}

export type MeetingDialogueStatus = "idle" | "pending" | "running" | "complete" | "failed";
export type MeetingDialogueSegment = Omit<MeetingSegment, "id" | "speaker"> & {
  id: number;
  speaker: number;
  original_speaker: number;
};
export type MeetingDialoguePage = {
  status: MeetingDialogueStatus;
  can_generate: boolean;
  max_speakers: number;
  max_duration_ms?: number;
  /** Detected count for completed drafts, requested count while generating or on failure. */
  speaker_count?: number;
  requested_speaker_count?: number;
  detected_speaker_count?: number;
  speaker_names?: string[];
  can_edit_speaker_names: boolean;
  revision: number;
  segments: MeetingDialogueSegment[];
  next?: number;
};
export type MeetingDialogueReview = {
  status: MeetingDialogueStatus;
  backend?: Backend;
  model?: string;
  updated_count?: number;
};

export type MeetingSuggestion = { title: string; description?: string };
export type MeetingNotesAgent = Pick<Agent, "backend" | "catalog" | "enabled" | "installed">;
export type MeetingNotesLink = {
  notes_chat_id: string;
  backend?: Backend;
  model?: string;
  reasoning_effort?: string;
  input_source?: "dialogue" | "transcript" | "transcript_fallback";
};
export type MeetingNotes = MeetingNotesLink & {
  status: string;
  can_edit?: boolean;
  notes?: string;
  task_suggestions?: MeetingSuggestion[];
  saved_drafts?: Record<number, string>;
};

export type LocalMeetingState = {
  id?: string;
  project: string;
  status: "starting" | "recording" | "paused" | "stopping";
  elapsed_ms: number;
  uploaded_ms: number;
  pending_ms: number;
  waveform?: number[];
  error?: string;
  can_retry: boolean;
  can_discard?: boolean;
  local_id?: string;
};

export type LocalMeetingSnapshot = {
  supported: boolean;
  state?: LocalMeetingState;
};

export function localMeetingForProject(
  state: LocalMeetingState | undefined,
  project: string,
) {
  return state?.project === project ? state : undefined;
}

export function meetingIndicatorState(
  state: LocalMeetingState | undefined,
  project: string,
) {
  const local = localMeetingForProject(state, project);
  return local?.status === "recording" || local?.status === "paused"
    ? local
    : undefined;
}

export function meetingSelection(
  explicit: string | null,
  local: LocalMeetingState | undefined,
  meetings: MeetingSummary[],
) {
  return explicit ?? (local ? (local.id ?? "") : (meetings[0]?.id ?? ""));
}

export function meetingTime(ms: number) {
  const seconds = Math.floor(Math.max(0, ms) / 1000);
  const n = (value: number) => String(value).padStart(2, "0");
  const hours = Math.floor(seconds / 3600);
  return (
    (hours ? `${hours}:` : "") +
    `${n(Math.floor(seconds / 60) % 60)}:${n(seconds % 60)}`
  );
}

export function meetingTimeline(
  meeting: Pick<MeetingDetail, "chunks" | "duration_ms" | "uploaded_ms">,
) {
  const chunks = [...(meeting.chunks ?? [])].sort(
    (a, b) => a.offset_ms - b.offset_ms || a.seq - b.seq,
  );
  let end = 0;
  let hasGap = false;
  for (const chunk of chunks) {
    if (chunk.offset_ms > end + 1) hasGap = true;
    end = Math.max(end, chunk.offset_ms + chunk.duration_ms);
  }
  const duration = Math.max(meeting.duration_ms, meeting.uploaded_ms, end);
  return {
    chunks,
    duration,
    hasGap,
    trailingGap: chunks.length > 0 && duration > end + 1,
  };
}

// Seeking into a hole leaves the requested position intact until playback is
// started. Playing from a hole skips to the next part that actually exists.
export function meetingChunkAt(chunks: MeetingChunk[], at: number) {
  return chunks.find(
    (chunk) =>
      at >= chunk.offset_ms && at < chunk.offset_ms + chunk.duration_ms,
  );
}

export function nextMeetingChunk(chunks: MeetingChunk[], at: number) {
  return (
    meetingChunkAt(chunks, at) ?? chunks.find((chunk) => chunk.offset_ms > at)
  );
}

export function matchingSegments(
  segments: MeetingSegment[],
  search: string,
  speaker: string,
  locale: string,
) {
  const term = search.trim().toLocaleLowerCase(locale);
  return segments.filter(
    (segment) =>
      (!speaker || segment.speaker === speaker) &&
      (!term || segment.text.toLocaleLowerCase(locale).includes(term)),
  );
}
