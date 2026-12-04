import { api, APIError, setCSRF } from "./api";
import { appURL } from "./app-path";
import type {
  MeetingChunkPage,
  MeetingCollection,
  MeetingDetail,
  MeetingSegmentPage,
  MeetingNotes,
  MeetingNotesAgent,
  MeetingNotesLink,
  MeetingSuggestion,
} from "./meetings-model";
import { boardPath } from "./taskflow/client";
import type { Backend } from "./types";

export class MeetingAccountChanged extends Error {}

type Identity = { user: { id: string }; csrf: string };
export async function meetingIdentity(account: string, signal?: AbortSignal) {
  const me = await api<Identity>("/me", undefined, signal);
  if (account && me.user.id !== account) throw new MeetingAccountChanged();
  setCSRF(me.csrf);
  return me.user.id;
}

export type MeetingPatch = {
  title?: string;
  speaker_id?: string;
  speaker_name?: string;
  segment_id?: string;
  segment_speaker?: string;
};

export function meetingsAPI(project: string, account: string) {
  const base = `/project-plugins/${encodeURIComponent(project)}/meetings`;
  function path(id = "", suffix = "") {
    return `${base}${id ? "/" + encodeURIComponent(id) : ""}${suffix}?${new URLSearchParams({ account })}`;
  }
  return {
    list: (signal: AbortSignal) =>
      api<MeetingCollection>(path(), undefined, signal),
    async detail(id: string, signal: AbortSignal) {
      const detail = await api<MeetingDetail>(path(id), undefined, signal);
      const pagePath = (kind: string, after: string) =>
        `${path(id, `/${kind}`)}&${new URLSearchParams({ after })}`;
      await Promise.all([
        (async () => {
          let after = detail.next_chunk_seq;
          while (after) {
            const page = await api<MeetingChunkPage>(
              pagePath("chunks", String(after)),
              undefined,
              signal,
            );
            detail.chunks.push(...page.chunks);
            if (
              page.next_chunk_seq !== undefined &&
              page.next_chunk_seq <= after
            )
              throw new Error("Invalid meeting chunk cursor");
            after = page.next_chunk_seq;
          }
        })(),
        (async () => {
          const seen = new Set<string>();
          let after = detail.next_segment_cursor;
          while (after) {
            if (seen.has(after))
              throw new Error("Invalid meeting segment cursor");
            seen.add(after);
            const page = await api<MeetingSegmentPage>(
              pagePath("segments", after),
              undefined,
              signal,
            );
            detail.segments.push(...page.segments);
            after = page.next_segment_cursor;
          }
        })(),
      ]);
      return detail;
    },
    audio: (id: string, seq: number) =>
      appURL(`/api${path(id, `/audio/${seq}`)}`),
    notesResult: (id: string, signal: AbortSignal) =>
      api<MeetingNotes>(path(id, "/notes"), undefined, signal),
    async notesAgents(id: string, signal: AbortSignal) {
      try {
        return await api<{ agents: MeetingNotesAgent[] }>(
          path(id, "/notes/agents"),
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
    async saveDraft(draft: MeetingSuggestion, signal: AbortSignal) {
      await meetingIdentity(account, signal);
      return api<unknown>(
        `${boardPath(project)}/items?${new URLSearchParams({ account })}`,
        { ...draft, status: "draft" },
        signal,
      );
    },
    async patch(id: string, patch: MeetingPatch, signal: AbortSignal) {
      await meetingIdentity(account, signal);
      return api<unknown>(path(id), patch, signal, "PATCH");
    },
    async notes(
      id: string,
      backend: Backend,
      signal: AbortSignal,
      retryChatID?: string,
    ) {
      await meetingIdentity(account, signal);
      return api<MeetingNotesLink>(
        path(id, "/notes"),
        { backend, ...(retryChatID && { retry_chat_id: retryChatID }) },
        signal,
      );
    },
  };
}
