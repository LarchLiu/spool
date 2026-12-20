import { api, APIError, setCSRF } from "./api";
import { appURL } from "./app-path";
import type {
  MeetingChunkPage,
  MeetingCollection,
  MeetingDetail,
  MeetingDialoguePage,
  MeetingDialogueReview,
  MeetingSegmentPage,
  MeetingNotes,
  MeetingNotesAgent,
  MeetingNotesLink,
  MeetingSuggestion,
} from "./meetings-model";
import { meetingConfigRequest, type MeetingModelSelection, type MeetingConfigValues, type MeetingWorkflow } from "./meetings-model";

export class MeetingAccountChanged extends Error {}

export async function meetingRead<T>(signal: AbortSignal | undefined, read: (signal: AbortSignal) => Promise<T>) {
  signal?.throwIfAborted();
  const request = new AbortController();
  const cancel = () => request.abort(signal?.reason);
  signal?.addEventListener("abort", cancel, { once: true });
  const timer = setTimeout(() => request.abort(), 15_000);
  try {
    return await read(request.signal);
  } finally {
    clearTimeout(timer);
    signal?.removeEventListener("abort", cancel);
  }
}

type Identity = { user: { id: string }; csrf: string; meetings_api?: boolean };
export async function meetingIdentity(account: string, signal?: AbortSignal) {
  const me = await meetingRead(signal, (readSignal) => api<Identity>("/me", undefined, readSignal));
  if (account && me.user.id !== account) throw new MeetingAccountChanged();
  setCSRF(me.csrf);
  return me;
}

export type MeetingPatch = {
  title?: string;
};

type DetailRequest = <T>(
  suffix: string,
  query: Record<string, string>,
  signal: AbortSignal,
) => Promise<T>;

type DetailCursor = { after: string } | { since: string; through: string };
const detailKinds = ["chunks", "segments"] as const;
type DetailKind = (typeof detailKinds)[number];
type DetailPages = Partial<Record<DetailKind, DetailCursor>>;
const detailKeys = {
  chunks: { since: "chunk_since", revision: "chunk_revision", next: "next_chunk_revision", after: "next_chunk_seq" },
  segments: { since: "segment_since", revision: "segment_revision", next: "next_segment_revision", after: "next_segment_cursor" },
} as const;

export type MeetingDetailUpdate = {
  detail: MeetingDetail;
  moreChunks: boolean;
  moreSegments: boolean;
};

function detailCursor(
  after: string | number | undefined,
  since: number | undefined,
  through: number | undefined,
): DetailCursor | undefined {
  if (since !== undefined) {
    if (!Number.isSafeInteger(since) || through === undefined || since > through)
      throw new Error("Invalid meeting detail cursor");
    return { since: String(since), through: String(through) };
  }
  if (after) return { after: String(after) };
}

function compareSegments(a: MeetingDetail["segments"][number], b: typeof a) {
  return a.start_ms - b.start_ms || a.end_ms - b.end_ms ||
    (a.id < b.id ? -1 : a.id > b.id ? 1 : 0);
}

// One reader per mounted detail. Keep partially downloaded pages across polls
// and retries; each stream advances independently once its current range is read.
export function meetingDetailReader(request: DetailRequest) {
  let detail: MeetingDetail | undefined;
  let pages: DetailPages = {};
  const reset = () => { detail = undefined; pages = {}; };
  function merge(page: Partial<Pick<MeetingDetail, "chunks" | "segments">>, delta: boolean) {
    if (!detail) return;
    let { chunks, segments } = detail;
    if (page.chunks?.length) {
      if (delta) {
        const rows = new Map(chunks.map((c) => [c.seq, c]));
        for (const row of page.chunks) rows.set(row.seq, row);
        chunks = [...rows.values()].sort((a, b) => a.seq - b.seq);
      } else chunks = [...chunks, ...page.chunks];
    }
    if (page.segments?.length) {
      if (delta) {
        const rows = new Map(segments.map((s) => [s.id, s]));
        for (const row of page.segments) rows.set(row.id, row);
        segments = [...rows.values()].sort(compareSegments);
      } else segments = [...segments, ...page.segments];
    }
    if (chunks !== detail.chunks || segments !== detail.segments)
      detail = { ...detail, chunks, segments };
  }
  return {
    reset,
    async poll(signal: AbortSignal, publish: (update: MeetingDetailUpdate) => void) {
      const emit = () => {
        if (detail) publish({ detail, moreChunks: !!pages.chunks, moreSegments: !!pages.segments });
      };
      const pending = !!(pages.chunks || pages.segments);
      let query: Record<string, string> = pending ? { metadata: "1" } : {};
      for (const kind of detailKinds) {
        const keys = detailKeys[kind];
        const revision = detail?.[keys.revision];
        if (!pages[kind] && revision !== undefined) query[keys.since] = String(revision);
      }
      let head: MeetingDetail;
      try {
        head = await request<MeetingDetail>("", query, signal);
      } catch (e) {
        if (!(e instanceof APIError) || e.status !== 409 || !(query.chunk_since || query.segment_since)) throw e;
        signal.throwIfAborted();
        reset();
        query = {};
        head = await request<MeetingDetail>("", query, signal);
      }
      signal.throwIfAborted();
      const delta = !!(query.chunk_since || query.segment_since) && head.chunk_revision !== undefined && head.segment_revision !== undefined;
      const retain = delta || !!query.metadata;
      const chunkRevision = pages.chunks ? detail?.chunk_revision : head.chunk_revision;
      const segmentRevision = pages.segments ? detail?.segment_revision : head.segment_revision;
      for (const kind of detailKinds) {
        const keys = detailKeys[kind];
        if (!pages[kind] && (!query.metadata || query[keys.since]))
          pages[kind] = detailCursor(head[keys.after], head[keys.next], head[keys.revision]);
      }
      detail = {
        ...meetingDetailMetadata(head),
        chunk_revision: chunkRevision,
        segment_revision: segmentRevision,
        chunks: retain ? detail?.chunks ?? [] : head.chunks,
        segments: retain ? detail?.segments ?? [] : head.segments,
      };
      if (delta) merge({ chunks: query.chunk_since ? head.chunks : [], segments: query.segment_since ? head.segments : [] }, true);
      emit();
      const stopped = new AbortController();
      const stop = () => stopped.abort();
      signal.addEventListener("abort", stop, { once: true });
      const pageSignal = stopped.signal;
      let accessError: APIError | undefined;
      const results = await Promise.allSettled(detailKinds.map(async (kind) => {
        try {
          for (let cursor = pages[kind]; cursor; cursor = pages[kind]) {
            pageSignal.throwIfAborted();
            const page = await request<MeetingChunkPage & MeetingSegmentPage>(`/${kind}`, cursor, pageSignal);
            pageSignal.throwIfAborted();
            const next = kind === "chunks"
              ? detailCursor(page.next_chunk_seq, page.next_chunk_revision, detail?.chunk_revision)
              : detailCursor(page.next_segment_cursor, page.next_segment_revision, detail?.segment_revision);
            if (next && !advancesDetailCursor(kind, next, cursor))
              throw new Error("Invalid meeting page cursor");
            pages[kind] = next;
            merge(page, "since" in cursor);
            emit();
          }
        } catch (error) {
          if (!pageSignal.aborted && error instanceof APIError && [401, 403, 404].includes(error.status)) {
            accessError = error;
            stopped.abort();
          }
          throw error;
        }
      }));
      signal.removeEventListener("abort", stop);
      if (accessError) throw accessError;
      for (const result of results) if (result.status === "rejected") throw result.reason;
    },
  };
}

function meetingDetailMetadata(head: MeetingDetail) {
  const { chunks, segments, next_chunk_seq, next_segment_cursor,
    next_chunk_revision, next_segment_revision, ...metadata } = head;
  return { ...metadata, notes_chat_id: metadata.notes_chat_id, stale: metadata.stale };
}

function advancesDetailCursor(kind: keyof DetailPages, next: DetailCursor, cursor: DetailCursor) {
  if ("since" in next && "since" in cursor) return Number(next.since) > Number(cursor.since);
  if ("after" in next && "after" in cursor)
    return kind === "chunks" ? Number(next.after) > Number(cursor.after) : compareSegmentCursors(next.after, cursor.after) > 0;
  return false;
}

function compareSegmentCursors(a: string, b: string) {
  const [startA, endA, ...idA] = a.split(".");
  const [startB, endB, ...idB] = b.split(".");
  return compareSegments(
    { start_ms: Number(startA), end_ms: Number(endA), id: idA.join("."), text: "" },
    { start_ms: Number(startB), end_ms: Number(endB), id: idB.join("."), text: "" },
  );
}

export async function meetingDialoguePages(
  read: (after?: number) => Promise<MeetingDialoguePage>,
  head: MeetingDialoguePage,
  count: number,
  previous: MeetingDialoguePage[] | undefined,
  signal: AbortSignal,
): Promise<MeetingDialoguePage[]> {
  for (let attempt = 0; attempt < 2; attempt++) {
    signal.throwIfAborted();
    const pages = [head];
    if (head.status !== "complete") return pages;
    if (previous?.[0].status === "complete" && previous[0].revision === head.revision)
      pages.push(...previous.slice(1, count));
    while (pages.length < count) {
      const last = pages[pages.length - 1];
      if (last.next === undefined) return pages;
      const priorCursor = pages[pages.length - 2]?.next;
      if (!Number.isSafeInteger(last.next) || (priorCursor !== undefined && last.next <= priorCursor))
        throw new Error("meetings.connectionLost");
      signal.throwIfAborted();
      const page = await read(last.next);
      signal.throwIfAborted();
      if (page.status !== "complete" || page.revision !== head.revision) break;
      pages.push(page);
    }
    if (pages.length === count) return pages;
    signal.throwIfAborted();
    // The review may finish while a continuation is being read. Never combine
    // assignments from two revisions; start over from a fresh first page.
    head = await read();
    signal.throwIfAborted();
  }
  throw new Error("meetings.connectionLost");
}

function meetingModelRequest(selection: MeetingModelSelection) {
  const { backend, model, effort } = selection;
  return { backend, model, reasoning_effort: effort, ...meetingConfigRequest(selection) };
}

export function meetingsAPI(project: string, account: string) {
  const base = `/project-plugins/${encodeURIComponent(project)}/meetings`;
  function path(id = "", suffix = "") {
    return `${base}${id ? "/" + encodeURIComponent(id) : ""}${suffix}?${new URLSearchParams({ account })}`;
  }
  return {
    configScope: `${globalThis.location?.origin || ""}\0${account}\0${project}`,
    projectID: project,
    list: (signal: AbortSignal) =>
      api<MeetingCollection>(path(), undefined, signal),
    detail: (id: string) => meetingDetailReader((suffix, query, signal) =>
      api(`${path(id, suffix)}&${new URLSearchParams(query)}`, undefined, signal),
    ),
    audio: (id: string, seq: number) =>
      appURL(`/api${path(id, `/audio/${seq}`)}`),
    dialogue: (id: string, signal: AbortSignal, after?: number) =>
      api<MeetingDialoguePage>(
        path(id, "/dialogue") + (after === undefined ? "" : `&${new URLSearchParams({ after: String(after) })}`),
        undefined,
        signal,
      ),
    async generateDialogue(
      id: string,
      speakerCount: number,
      speakerNames: string[],
      selection: MeetingModelSelection,
      signal: AbortSignal,
    ) {
      await meetingIdentity(account, signal);
      return api<unknown>(
        path(id, "/dialogue"),
        { speaker_count: speakerCount, ...(speakerNames.some(Boolean) && { speaker_names: speakerNames }), ...meetingModelRequest(selection) },
        signal,
      );
    },
    async renameDialogueSpeakers(id: string, speakerNames: string[], signal: AbortSignal) {
      await meetingIdentity(account, signal);
      return api<{ speaker_names: string[] }>(path(id, "/dialogue"), { speaker_names: speakerNames }, signal, "PATCH");
    },
    dialogueReview: (id: string, signal: AbortSignal) =>
      api<MeetingDialogueReview>(path(id, "/dialogue-review"), undefined, signal),
    notesResult: (id: string, signal: AbortSignal) =>
      api<MeetingNotes>(path(id, "/notes"), undefined, signal),
    async notesAgents(id: string, signal: AbortSignal, workflow: MeetingWorkflow = "notes", configOptions: MeetingConfigValues = {}) {
      const query = new URLSearchParams();
      if (workflow !== "notes") query.set("workflow", workflow);
      if (Object.keys(configOptions).length) query.set("config_options", JSON.stringify(configOptions));
      try {
        return await api<{ agents: MeetingNotesAgent[] }>(
          path(id, "/notes/agents") + (query.size ? `&${query}` : ""),
          undefined,
          signal,
        );
      } catch (error) {
        // 区分同一账号缺少会议管理权限与窗口所属账号已经变更。
        if (error instanceof APIError && error.status === 403)
          await meetingIdentity(account, signal);
        throw error;
      }
    },
    async saveDraft(
      id: string,
      chatID: string,
      suggestionIndex: number,
      draft: MeetingSuggestion,
      signal: AbortSignal,
    ) {
      await meetingIdentity(account, signal);
      return api<{ id: string }>(
        path(id, "/notes/drafts"),
        { ...draft, notes_chat_id: chatID, suggestion_index: suggestionIndex },
        signal,
      );
    },
    async patch(id: string, patch: MeetingPatch, signal: AbortSignal) {
      await meetingIdentity(account, signal);
      return api<unknown>(path(id), patch, signal, "PATCH");
    },
    async notes(
      id: string,
      selection: MeetingModelSelection,
      signal: AbortSignal,
      retryChatID?: string,
    ) {
      await meetingIdentity(account, signal);
      return api<MeetingNotesLink>(
        path(id, "/notes"),
        { ...meetingModelRequest(selection), ...(retryChatID && { retry_chat_id: retryChatID }) },
        signal,
      );
    },
  };
}
