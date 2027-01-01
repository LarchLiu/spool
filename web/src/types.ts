import type { AvatarConfig } from "./avatar";
import type { NamedPerson } from "./user-name";

// 旧宿主和导入历史可缺省。序号与总数基于调用者完整账本的不同任务，
// 不是近期调用窗口内的位置。
export type RemoteCallGroupMetadata = {
  group_title?: string;
  round_number?: number;
  total_rounds?: number;
  history_truncated?: boolean;
};

export type Backend = "codex" | "claude" | "deepseek-harness" | `acp:${string}`;
export type AgentCapabilities = { config?: boolean; config_catalog?: boolean; resume?: boolean; rename?: boolean; delete?: boolean; archive?: boolean; mcp?: boolean; media?: boolean; steering?: boolean; fork?: boolean; fork_from_reply?: boolean; history_bind?: boolean; library_mcp?: boolean; library_stdio?: boolean; library_sse?: boolean; library_skills?: boolean; commands?: boolean; native_skills?: boolean; command_catalog_while_busy?: boolean };
export type AgentConfigOption = { id: string; name: string; description?: string; category?: string; type: string; current_value: string | boolean | null; options?: { value: string; name: string; group?: string; description?: string }[] };
export type AgentConfigCatalog = { source: "confirmed" | "candidate" | "unavailable"; config_options: AgentConfigOption[]; history_config_options?: AgentConfigOption[]; scope?: string };
export type AgentConfigSelection = {
  backend: Backend;
  scope?: string;
  values: Record<string, string | boolean>;
  // 仅本地保留选择时的分区；目录删掉配置 ID 后仍能独立撤回权限和模型草稿。
  sections?: Record<string, "model" | "permission">;
  // 仅本地记录本次草稿创建的聊天；目录指纹确认后才能迁移作用域。
  adoption?: { identity: string; chatID: string; catalogScope: string };
};
export type AgentState = { status: string; connected: boolean; cleanup?: string; capabilities?: AgentCapabilities; config_options?: AgentConfigOption[]; error?: string; pending_approval?: ApprovalRequest; commands_revision?: string };
export type User = NamedPerson & {
  username: string;
  admin?: boolean;
  avatar?: AvatarConfig;
};
export type LibrarySummary = {
  id: string;
  kind: "mcp" | "skill";
  name: string;
  description?: string;
  enabled: boolean;
  revision: string;
  transport?: string;
};
export type Project = {
  id: string;
  name: string;
  summary?: EntitySummary;
  library?: LibrarySummary[];
  archived: boolean;
  directory_revision?: string;
  shared_chats: boolean;
  shared_local_chats?: boolean;
  allow_external_files?: boolean;
  can_create?: boolean;
  can_upload?: boolean;
};
export type ProjectFileEntry = {
  name: string;
  path: string;
  kind: "file" | "directory";
  size?: number;
};
export type SessionWorkspace = {
  path: string;
  branch?: string;
  commit?: string;
  kind: "main" | "worktree" | "directory";
  available: boolean;
};
export type SessionWorkspaceView = SessionWorkspace & {
  workspaces?: SessionWorkspace[];
  turn_id?: string;
};
export type ProjectDirectory = {
  path: string;
  entries: ProjectFileEntry[];
  truncated: boolean;
};
export type ProjectFile = {
  preview_url?: string;
  download_url?: string;
  external?: boolean;
  path: string;
  name: string;
  size: number;
  kind: "text" | "image" | "binary";
  media_type: string;
  content: string | null;
  truncated: boolean;
};
export type Effort = { reasoningEffort: string; description: string };
export type EntitySummary = {
  text: string;
  version: string;
  updated_at: number;
  backend?: Backend;
  model?: string;
};
export type Model = {
  model: string;
  displayName: string;
  description?: string;
  summary?: EntitySummary;
  defaultReasoningEffort: string;
  supportedReasoningEfforts: Effort[];
};
export type Catalog = {
  models: Model[];
  defaultModel: string;
  defaultEffort: string;
  commands?: AgentCommand[];
  commandSource?: "native" | "protocol";
};
export type AgentCommand = {
  name: string;
  displayName?: string;
  description: string;
  argumentHint?: string;
  argumentPolicy?: string;
  executionMode?: string;
  aliases?: string[];
  builtin: boolean;
  kind: "control" | "prompt" | "client" | "skill";
  scope?: string;
  pluginId?: string;
};
export type Agent = {
  backend: Backend;
  display_name?: string;
  transport?: string;
  capabilities?: AgentCapabilities;
  discovery_state?: string;
  cleanup?: string;
  summary?: EntitySummary;
  enabled: boolean;
  installed: boolean;
  version: string;
  config_revision?: string;
  catalog: Catalog;
  error?: string;
  checked_at: number;
};
export type Attachment = {
  id: string;
  name: string;
  media_type: string;
  size: number;
  preview_url?: string;
  download_url?: string;
  excerpt?: string;
  file_path?: string;
};
export type LibraryMCPSelection = { ids: string[] };
export type ChatLibraryCatalog = {
  version: 1;
  mcps: LibrarySummary[];
  default_mcp_ids: string[];
  selected_mcp_ids: string[];
};
export type LibraryMCPResponse = {
  updated_at?: number;
  library_mcp_selection: LibraryMCPSelection | null;
  selected_mcp_ids: string[];
};
export type PermissionCatalog = {
  backend: Backend;
  commands_ready?: boolean;
  default?: string;
  current?: string;
  commandSource?: "native" | "protocol";
  modes: { id: string; available: boolean; reason?: string }[];
  approval_policy?: string;
  sandbox?: string;
  commands?: AgentCommand[];
  library?: ChatLibraryCatalog;
};
export type ApprovalRequest = {
  id: string;
  title: string;
  detail?: string;
  detail_i18n?: { key: string; args?: Record<string, string> }[];
  reason?: string;
  url?: string;
  fields?: ApprovalField[];
  kind?: "input" | "permission";
  decisions?: ApprovalDecision[];
  schema?: Record<string, unknown>;
  json_form?: boolean;
  feedback?: boolean;
  default_to_no?: boolean;
  unavailable?: string;
};
export type ApprovalDecision = {
  id: string;
  label: string;
  description?: string;
  kind: "approve" | "deny" | "cancel" | "submit";
};
export type ApprovalField = {
  name: string;
  label: string;
  description?: string;
  type: "string" | "boolean" | "integer" | "number" | "array" | "json";
  format?: string;
  /** 只要求字段存在；非空约束须显式使用 min_length。 */
  required?: boolean;
  options?: { value: string; label: string; description?: string }[];
  default?: unknown;
  minimum?: number;
  maximum?: number;
  min_length?: number;
  max_length?: number;
  min_items?: number;
  max_items?: number;
  allow_other?: boolean;
  secret?: boolean;
  /** 仅用于展示；私密多行值必须保留换行。 */
  multiline?: boolean;
  step?: number;
};
export type VoiceMessage = {
  id: string;
  url: string;
  media_type: string;
  size: number;
  duration_ms: number;
  waveform: number[];
  language?: string;
};
export type ASRCapability = {
  enabled: boolean;
  installed: boolean;
  ready: boolean;
  dialogue_installed?: boolean;
  dialogue_ready?: boolean;
  max_duration_ms: number;
  max_bytes: number;
};
export type TranscriptPart = {
  input_id?: string;
  user_id?: string;
  client_message_id?: string;
  id?: string;
  timestamp?: number;
  // A steering message its model has yet to take in; it may be withdrawn.
  pending?: boolean;
  phase?: "commentary" | "final_answer";
  role: "user" | "assistant" | "tool" | "system";
  kind: "text" | "thinking" | "tool_use" | "tool_result" | "context" | "image" | "file" | "continuation" | "work_acceptance" | "work_progress";
  text_origin?: "model" | "local_command";
  image_url?: string;
  file_path?: string;
  attachment?: Attachment;
  images?: string[];
  name?: string;
  text: string;
  cut?: number;
  model?: string;
  tool?: ToolSummary;
  voice?: VoiceMessage;
};
export type ToolSummary = {
  ref?: string;
  href?: string;
  version: string;
  bytes: number;
  kind:
    | "read"
    | "write"
    | "create"
    | "delete"
    | "search"
    | "list"
    | "web"
    | "shell"
    | "thinking"
    | "image"
    | "task"
    | "other";
  path?: string;
  image_paths?: string[];
  image_count?: number;
  image_urls?: string[];
  query?: string;
  preview?: string;
  stats?: string;
  changes?: { additions: number; deletions: number };
  operations?: ToolOperation[];
  // What the provider reported about the call. A status may arrive on the
  // call or on its result; absent means the provider did not say.
  status?: "running" | "completed" | "failed" | "declined" | "stopped" | "unknown";
  exit_code?: number;
  duration_ms?: number;
  files?: ToolFile[];
  task?: {
    id: string;
    // 当前活动状态；省略时保留原生任务行为，未知未来值按不可用展示。
    work_state?: string;
    parent_id?: string;
    agent_type?: string;
    background?: boolean;
    prompt?: string;
    summary?: string;
    last_tool?: string;
    tool_uses?: number;
    tokens?: number;
    // When the child was first seen, in Unix milliseconds.
    started_at?: number;
    steps?: TaskStep[];
  };
};
// One of a child's latest steps: a tool call read like any other call, or
// (kind "message") something the child said.
export type TaskStep = {
  kind: ToolSummary["kind"] | "message";
  name?: string;
  path?: string;
  query?: string;
  text?: string;
  status?: ToolSummary["status"];
};
// Display-only input summaries. Compound commands have no per-operation output.
export type ToolOperation = {
  kind: ToolSummary["kind"];
  command: string;
  path?: string;
  query?: string;
};
export type ToolFile = {
  path: string;
  kind: "create" | "write" | "delete";
  move_path?: string;
  additions: number;
  deletions: number;
};
export type Transcript = {
  parts: TranscriptPart[];
  cut?: boolean;
  source?: string;
  source_id?: string;
  captured?: number;
};
export type Turn = {
  id: string;
  fork_mode?: "reply" | "session";
  // Client-only identity retained when optimistic/live IDs become server/native IDs.
  render_key?: string;
  user_id?: string;
  actions?: TurnAction[];
  native_turn_id?: string;
  native_prompt_id?: string;
  backend?: Backend;
  part_start: number;
  input_end: number;
  part_end: number;
  started_at: number;
  finished_at?: number;
  status: string;
  compacting?: boolean;
  model?: string;
  requested_model?: string;
  reasoning_effort?: string;
  error?: string;
  permission_mode?: string;
  attachments?: Attachment[];
  pending_approval?: ApprovalRequest;
  approval_waiting?: boolean;
};
export type TurnAction = {
  id: string;
  user_id: string;
  kind: "stop" | "approve" | "deny" | "cancel" | "respond" | "review_handoff";
  approval_id?: string;
  summary?: string;
  source?: "policy" | "agent" | "work_turn";
  agent?: Backend;
  created_at: number;
};
export type NativeHistory = {
  source_id: string;
  version: string;
  status: "available" | "complete" | "partial" | "unavailable" | "pending";
  skipped_steps?: number;
  /** Legacy metadata only; does not imply a stored copy of history bodies. */
};
export type Chat = {
  archived?: boolean;
  native_history?: NativeHistory | null;
  native_session_id?: string;
  agent_state?: AgentState;
  library_mcp_selection?: LibraryMCPSelection | null;
  kanban_item_ids?: string[];
  origin_kind?: "user" | "local" | "project_plugin" | "agent_delegation";
  local_session?: boolean;
  can_control?: boolean;
  can_edit?: boolean;
  can_stop?: boolean;
  can_delete?: boolean;
  participants?: { id: string }[];
  history?: { before?: string; has_more?: boolean; error?: string };
  automation_chat?: boolean;
  project_plugin?: string;
  collaborator_ids?: string[];
  artifacts?: { type: "pull_request"; url: string }[];
  id: string;
  user_id?: string;
  project_id: string;
  title: string;
  backend: Backend;
  status: string;
  model?: string;
  reasoning_effort?: string;
  permission_mode?: string;
  transcript: Transcript;
  turns: Turn[];
  updated_at: number;
  queued_messages?: QueuedMessage[];
  command_results?: CommandResult[];
  command_operation?: CommandOperation | null;
};
export type CommandOperation = {
  kind?: "goal";
  id: string;
  command: string;
  status: "preparing" | "running" | "cancelling";
  started_at: number;
};
export type CommandResult = {
  kind?: "goal";
  id: string;
  status?: "completed" | "failed" | "stopped" | "unknown";
  history_status?: "confirmed" | "unverified";
  client_message_id?: string;
  command: string;
  message: string;
  created_at: number;
};
export type QueuedMessage = {
  kanban_item_ids?: string[];
  id: string;
  client_message_id?: string;
  delivery_status?: "sending" | "failed";
  send_error?: string;
  user_id?: string;
  message: string;
  attachments?: string[];
  voice?: VoiceMessage;
  created_at: number;
};
export type ChatMetadata = Pick<
  Chat,
  | "id"
  | "updated_at"
  | "automation_chat"
  | "project_plugin"
  | "kanban_item_ids"
  | "origin_kind"
  | "collaborator_ids"
  | "artifacts"
  | "participants"
  | "can_control"
  | "can_edit"
  | "can_stop"
  | "can_delete"
  | "library_mcp_selection"
  | "command_results"
  | "command_operation"
  | "agent_state"
  | "native_history"
  | "archived"
> & Partial<Pick<Chat, "backend" | "model" | "reasoning_effort" | "permission_mode">> & { title?: string };
export type Online = {
  id: string;
  state: string;
  devices: number;
};
