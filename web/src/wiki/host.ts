import type { Translator } from "../i18n";
import type { Locale } from "../preferences";
import type { Agent, Backend, Chat, ProjectFile } from "../types";
import type { WikiBundle, SourceRef } from "./model";
import type { PermissionRequest } from "../permission-picker";

export type WikiQuestion = {
  question: string;
  document: string;
  revision: string;
  model?: string;
  backend: Backend;
  reasoning_effort?: string;
  permission_mode?: string;
  files: File[];
  delivery?: "steer" | "queue";
};

// 运行中补充不重新配置模型或权限，也不触发要求空闲的目录探测。
export function wikiQuestionSubmission(input: WikiQuestion, delivery?: "steer" | "queue"): WikiQuestion {
  const { delivery: _delivery, model, reasoning_effort, permission_mode, ...question } = input;
  return delivery ? { ...question, delivery } : { ...question, model, reasoning_effort, permission_mode };
}

// Scoped host bridge; ordinary chat execution is exposed only after a question.
// The module cannot configure providers or access another project/window.
export interface WikiHost {
  project: string;
  account: string;
  server: string;
  t: Translator;
  locale: Locale;
  read(revision: string, signal: AbortSignal): Promise<WikiBundle>;
  source(ref: SourceRef, signal: AbortSignal): Promise<ProjectFile>;
  questions: {
    agents(signal: AbortSignal): Promise<{ agents: Agent[]; can_ask: boolean; wiki_steering?: boolean }>;
    permissions: PermissionRequest;
    create(backend: Backend): Promise<Chat>;
    read(id: string, signal: AbortSignal): Promise<Chat>;
    history(id: string, before: string, signal: AbortSignal): Promise<Chat>;
    send(id: string, input: WikiQuestion): Promise<Chat>;
    queue(id: string, input: { id: string; action: "steer" | "delete" }): Promise<Chat>;
    stop(id: string, turn: string): Promise<Chat>;
    approve(id: string, input: Record<string, unknown>): Promise<unknown>;
  };
}
