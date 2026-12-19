# Native agent history and tool items

How Spool reads a chat's history and turns provider tool calls into the
activity rows of the Web and Android clients. Session discovery is described
in [agent-session-lists.md](agent-session-lists.md).

## Transcript location and working directories

Claude's `system/init.cwd` is saved as a hint without searching the filesystem
on the provider's event loop. History readers check native filenames first.
For Claude, a newer record in the configured workspace or a linked worktree
can supersede a stale copy in the launch directory. Codex's native filenames
supersede renamed fallbacks. Legacy lookup samples a bounded head and tail;
it can read past the normal sample boundary to finish a large JSONL record.

Spool caches the selected path without changing conversation activity. A cache
write failure does not hide readable history, and changing the native session
ID clears the previous path and hint. Running chat snapshots and streams can
adopt a new path without duplicating the live turn. An opaque transcript source
ID lets clients discard pages from the old file without exposing its path.
Turn attribution uses byte offsets only in their original file; after a move,
it needs a provider turn ID
or a newly recorded user turn. Shared local history also requires the file's
recorded directory to still match the published project; another project's
copy is never substituted solely because it has the same session ID.

File viewing follows the latest `cwd` in the native session, collected while
indexing its history. An initialization hint or a recorded directory does not
change the configured execution directory or grant file access; file requests
still apply the project's existing workspace and permission checks.

## Antigravity native history and binding

Native Antigravity SQLite/protobuf records are the **only persistent authority**
for all agy chats: external local views, Spool-created chats and connected chats.
The read path is **native history → SDK ACP representation → shared display
projection → client**; live ACP output uses the same projection with bounded,
transient state. Spool stores necessary session/profile/cwd bindings,
configuration, status, actor metadata and approval audit, not completed prompts,
replies, thinking, tool bodies or a transcript mirror.

The reader supports current summaries/conversations and legacy
`antigravity-acp` metadata, using read-only owned snapshots of DB and live WAL.
It does not modify source DB/WAL/SHM or start/load/resume/prompt an Agent.
Malformed, unknown or oversized steps report partial history. Source identity,
profile, cwd and project/worktree permissions are checked for each view; native
steps are not JSONL offsets or automatically ACP cursors.

Users with project/local-source control permission can continue an external view
directly, retaining its chat ID, native ID and cwd. Reading remains side-effect-free;
sending or explicit preparation rechecks login, sharing, effective profile, source
identity and cwd before resuming/loading, never silently creating a new session.
Live projection and confirmed configuration apply to the original row without
changing its owner. Two Spool entry points for one verified source cannot hold
concurrent execution connections; this does not lock an external CLI.

**Connect to Spool** remains an optional metadata binding, gated by
`history_bind=true`, not a prerequisite for continuation. `POST /api/chats/native-bind`
takes only `{project_id,source_id,source_version}`, never a host path or default
feature key. The response is `{chat,binding:{status,skipped_steps}}`. Bindings are
idempotent and recheck readable source, project creation permission, version and
identity before commit. Viewer-scoped navigation hides only a fully verified local
counterpart of a visible canonical chat; it does not delete sources or globally
merge equal native IDs. A prepared zero-turn native history is a valid empty chat,
with arrays for `turns` and `transcript.parts`, not null. First SSE/GET snapshots
are validated before they enter client state.

`native_history` retains `source_id/version/status/skipped_steps?`.
`pending` means a native write is unconfirmed, `partial` describes unread steps,
and `unavailable` means a missing/unreadable source. Source removal makes history
unavailable, including after restart: no Spool transcript mirror or silent empty
chat. Spool does not create history body tables or full-text indexes.

Body display does not depend on precise actor attribution. While a live batch
remains, the snapshot contains the native prefix captured before sending plus
live turns, not an additional native copy of the tail. The step baseline is a
display boundary, never evidence of ownership. Missing `messageId` alone does not
force `pending` or prevent basic chat.

Canonical `messageId=step-<idx>` from non-replay, root-session messages with a fixed
foreground owner supplies metadata-only evidence. Every observed step must have
been displayed by the native projection, refer to one native turn and have no
competing claims. Matching text, timing or a unique new user step cannot assign
an actor. Automatic handoff also needs a complete snapshot, a native terminal
state, a finished live turn and coverage of the latest message/thinking/tool
output, with unchanged live generation and memory revision during the read.
Identity is not evidence that the body has flushed; known incomplete output stays
`pending`, while malformed or clipped history remains `partial`.

An explicit idle full `GET /api/chats/:id/history` returns a standalone native
view, without appending live bodies or assigning actors without evidence. The
unconfirmed bodies remain bounded in memory, but subsequent snapshots/new sends
do not resurrect their replaced display. Paging does not trigger this switch.
Live batches have a stable transcript source ID; switching to native changes it
and advances the in-memory client snapshot version so all clients atomically
replace the view and reject old snapshots/pages. The transport version does not
replace persistent `updated_at` in commit checks or change stored conversation
activity merely by reading history. Transient bodies and view choices do not
survive restart.

agy body search is unsupported; dedicated buttons, dialog and requests are removed
while ordinary sidebar title filtering remains. ACP profiles without readers have
live interaction only, not persistent history. OpenCode readers are future entry
points. DSH reads bound sessions through its native `session/follow` and
`session/events` APIs, with native history as the sole body source. Spool stores
session and turn metadata without a body copy; Desktop/Web and Android replace
the rendered history and reject stale pages when `native_history.version` changes.
External discovery and binding remain unavailable. See
[the DSH integration design](dsh-integration-design.zh-CN.md).
Codex/Claude are unchanged. See
[Antigravity setup and limits](acp-antigravity.zh-CN.md).

## Tool items

`internal/agent/codex_items.go` converts one native Codex tool item into a call
and its result. The same code reads the three places an item appears: live
`item/started` and `item/completed` notifications, `thread/turns/list` history,
and a rollout's `item_completed` record. Call and result carry the item ID, so
calls that run at once keep their own output.

A call keeps the provider's structured facts beside its text (`Part.Native`,
never sent to clients): status, exit code, duration, Codex's command actions
and the files of a file change. An added or deleted file arrives as content and
becomes a real diff. Claude results keep their `is_error` flag.

`ToolSummary` is what clients receive. Its kind, path and query come from, in
order: the provider's structured facts; the tool name and its literal command
(`internal/workspace/tool_kind.go`, mirrored in `web/src/tool-kind.ts` and
`NativeToolKind.java`); a generic label. Missing native actions and a generic
Codex `unknown` action use the literal command classifier, preserving individual
read/search/list/command steps in compound commands. Specific native categories
and native operation lists take precedence. The Claude Bash fallback follows
the same read/search/list/command categories; `internal/agent/testdata/README.md`
lists them. These categories are display only and take no part in permissions.

Newlines, `;`, `&&` and `||` separate operation rows. A pipeline remains one
operation: filters such as `head` preserve the source command's category and
target, so `rg TODO src | head -20` is a search in `src`. Its command and output
stay together; the provider does not supply each stage's intermediate output.

`status` is `running`, `completed`, `failed` or `declined`, and is absent when
the provider did not say. Clients show a failed or declined call as such and
leave it out of change statistics.

Live subagent rows also use `stopped` and `unknown` (progress unavailable).
They are built from live lifecycle events and bounded read-only child status
queries; native historical tool items retain their existing display behavior.
A row's `task` carries `prompt`, `started_at` (Unix milliseconds) and `steps`,
the child's latest steps, oldest first. A step is a tool call with the `kind`,
`path` and `query` of an ordinary call's summary plus its `name` and `status`,
or `kind: "message"` with the `text` the child said. A shell call that names no
target keeps its command in `text`. `duration_ms` is the provider's figure when
it gave one, and otherwise the time from `started_at` to the child's end.

## Claude background work

Claude Code's `result` ends one model turn, while its CLI process can still own
background shell commands, monitors, subagents, MCP tasks, or workflows. Spool
keeps reading while that work is live and includes notification-triggered
follow-up replies in the same running request. User messages can still be
delivered while it waits for background work. The configured idle release
timer starts after the request finishes. Stop, service shutdown, or a provider
process exit still stops local work; background tasks are not durable jobs.

For CLIs that emit `background_tasks_changed`, each payload replaces the live
task set. A live local task keeps the request open even without progress output;
off-host work and ambient WebSocket monitors do not. Older CLIs use lifecycle
events without a silence deadline. A task completion that needs follow-up keeps
the request running until its automatic reply has settled; a fixed grace period
or an idle signal cannot acknowledge that reply. Notifications received during
a reply remain pending for the next reply. Explicit ambient or `skip_transcript`
notifications do not require follow-up. A retired task with a missing terminal
edge may display `unknown`, but unknown is not evidence that active work has
finished. Shells and monitors do not appear as subagent cards.

Each submitted user message has a UUID. Spool uses lifecycle acknowledgements
and UUIDs on output and results to tell earlier, automatic, and user turns
apart. The original message and any steering messages must each settle. Task
notifications can trigger a follow-up even if they arrive before the original
result. These rules run on the shared server and apply to Desktop, Web/PWA,
and Android.

## Codex history

A Codex chat is read through app-server the way Codex's own clients view a
thread they do not own: `thread/read` for metadata, then `thread/turns/list`
with full items. Spool never calls `thread/resume` to read. A resume takes the
thread's writer lease, starts the user's MCP servers and can append to the
rollout; a read does none of these and works while another process is writing.

`agent.CodexHistory` keeps one app-server process for all reads and stops it
after two idle minutes. `internal/workspace/history_native.go` caches the newest
window of at most 16 threads, bounded by the configured history cache size
(64 MiB by default). Each response reads up to eight native pages of ten turns,
stopping after about 200 KB while preserving
whole page boundaries. Older pages are not retained in the server cache. An
unchanged rollout file reuses the native window and cached per-turn metadata.
An append refreshes the native window and scans metadata only in the new
records, retrying any incomplete last line. A window read within two seconds
of the rollout's last write may lack that write, so it is read once more after
the rollout has been quiet that long.

Same-thread internal turns with the same `rootTurnId` form one displayed
response. For example, native review stores its process on an internal turn
and its final report on the root; Spool shows one work summary using the root's
completion, followed by the report. A page boundary is extended when needed
to keep that response together. Tool, reasoning and image locators retain each
item's original turn ID, and actor/runtime bindings accept the internal IDs.

One window is read from Codex at a time, outside the store and cache locks:
other chats keep their cached windows, new turns and writes while a read
waits.

`GET /api/chats/{id}/history` carries Codex's opaque continuation cursor inside
a chat-scoped transport cursor, so paging survives cache eviction and appended
turns. Pages inside a loaded window are anchored to its turns; before its first
turn the Codex cursor continues. The live turn retains its starting window and
cursor, also in the response to stopping it. Tool details and
images and reasoning details carry a stable turn/item locator and use `thread/items/read`; older
app-servers fall back to `thread/items/list` filtered to that turn. Neither
requires walking earlier turns or loading the whole session. Chat access is
checked before these reads.

Codex `imageView` items contain only the original path. Their lazy summaries
also include a chat-scoped image URL: on preview or download, Spool reads the
matching call's saved image output from the rollout, checking both turn and
call IDs. Other tool bodies are skipped, and base64 pixels stay out of history
responses. Images remain viewable after temporary files are removed, without
granting access to their original directory or changing external-file policy.

Tool results, uploaded images and file-panel images share the raster validation
and HTTP image response implementation. Historical user images retain their
exact attachment path alongside saved pixels. If an attached file is missing,
its image, download and file-metadata requests recover those pixels on demand;
an existing file still takes precedence. Metadata includes preview and download
URLs with the current chat/worktree scope. Old upload IDs can resolve only a
matching session attachment with the original chat/ID/name path, including after
a service restart. These reads keep the usual chat and file authorization and
never recreate temporary files. Web/desktop and Android use common image-source
handling within each client and distinguish missing files, access failures,
unsupported images and transport failures, with retry in full previews.

The rollout parser (`session_transcript.go`, `session_turns.go`) remains the
reader for everything native paging cannot serve, chosen per thread:

- a legacy thread, including older sessions converted by Spool;
- a Codex without these methods, or one that is disabled;
- a Codex that cannot be started, for every thread not yet read, or a single
  thread whose read fails, for that thread (each retried after 30 seconds);
- a paginated thread that returns no turns. Codex's history index is a view
  rebuilt from the rollout by whoever writes the thread, so a missing index
  reads as an empty thread; the rollout decides.

When Codex supplies a native turn ID, both readers preserve it for actor
attribution. Legacy turns without one retain their existing file-offset
identity. A finished turn is saved under the identity its rollout records: the
announced ID where the rollout names it, otherwise the first turn begun after
the request, or the file-offset identity of a legacy rollout. A session resumed
before its rollout was located has no request offset, and keeps what was
announced. After a crash before Spool saved the native turn ID, unresolved actor
records seek directly to the saved request offset and stop at the next native
turn boundary to recover that identity and its approval actions, including when
the turn is outside the loaded native window. The recovered identity is saved,
so it is searched for once. A rollout that cannot be read leaves only that
request unattributed. This recovery does not build a full session index or
decode transcript bodies.

The native API does not report per-turn model and reasoning effort. Spool joins
them from each rollout `turn_context` by native turn ID, including on older
pages. Internal responses that omit this record can use the
`thread_settings_applied` recorded within their execution; settings applied
after completion do not overwrite historical metadata.
Metadata lookup starts at the tail and stops once the oldest requested
turn is reached; opening older pages extends the search backwards. Tool bodies
are skipped rather than decoded into transcript parts. A reverse search scans
up to 4 MiB of blocks per request, plus decoding the matching context records,
and saves its cursor if more is needed. Metadata beyond that budget remains
absent until a later request continues the search. Missing IDs never inherit
current thread settings. Cached results survive appends, including one made
while they are read; a changed file identity, truncation, same-size edit, or
changed append boundary resets them. A single tool's details need no metadata
and do not search for it.
A matching in-memory turn can fill metadata that has not reached the rollout yet.

Session conversion still reads the complete source file. An explicit external-file
request is decided from the loaded turns when they attach or reference the
file. Otherwise the source file is read, so links from older pages remain
authorized after those pages leave the cache; if it cannot be read the request
fails as unavailable rather than as denied.

Claude history is read from its JSONL files by the Go parser.

Converted records carry `spool_origin` metadata with the original agent, model
and reasoning effort. The agent used to parse and resume the file remains the
target agent; each turn's displayed source comes from its origin. Repeated
conversions preserve this metadata. Codex conversions also write native turn
boundaries, allowing native pages to join the origin by turn ID in the same
bounded metadata search used for model and effort.

Older conversions have no explicit origin. The reader recognizes their
converter-generated envelopes, including Claude user-only turns without an
assistant record, and attributes the imported prefix to the source agent.
Native turns appended after conversion retain the target agent. This does not
rewrite provider files or recover model/effort that older conversions discarded;
origins already erased by repeated older conversions cannot be reconstructed.

Web and Android keep compound steps as summary rows and expose the original
command and combined output once under “Command and output”. Full patch
updates replace earlier bodies; command output deltas still append by item ID.
A completed item is the record of its body: text that does not continue what
was streamed (reasoning sections, rewritten output) replaces it, and a
completion without output keeps the streamed output.

## Native session forks

The fork icon beside Copy below a completed agent reply creates an independent
conversation through that reply and opens it. It keeps the current session's
agent, model, reasoning level, permissions, workspace, Thread links and copied
voice attachments. The source conversation and its composer draft stay intact.
Forking is unavailable for running chats, task chats and replies without a
native identity; the user also needs chat control and project creation access.

`POST /api/chats/{id}/fork` accepts an optional `turn_id` scoped to the source
chat. Clients omit it when forking the complete conversation. Codex uses native
`thread/fork` with `lastTurnId`; Claude uses the local native SDK fork format,
including new message UUIDs and `forkedFrom` provenance. Both operations preserve
provider records without sending a model prompt. Claude forks start without
file undo history or copied subagent processes.

## ACP conversation operations

ACP rename and same-Agent fork are independently capability-gated.
Rename waits for the Agent's title confirmation. Forks use the reply footer beside
Copy across Desktop, Web/PWA and Android; the heading/menu has no fork action.
The server assigns `fork_mode: "reply" | "session"` before pagination. A complete
fork appears only below the last visible reply and sends an optional matching
`backend`, without model, effort or `turn_id`. An earlier-reply fork also sends
`turn_id`, scoped to the source chat. Both ordinary Spool and visible, controllable
Local Antigravity sessions can be forked. The result is an independent Spool chat
owned by the requesting user, subject to project creation permission.

The host stops the parent connection and loads the original session on a
short-lived connection. Antigravity CLI 1.5.28+ supports the AIR extension:
`_meta.jetbrains.air.fork = {version: 1, messageId: "step-<idx>"}`. The host
resolves the selected reply against native history, including older pages and
proven app/native aliases, and checks the actual running CLI version. Missing
anchors, unknown/older versions and changed sources fail without a tail fallback.
Sessions that invoked subagents expose only the complete fork. Complete forks
always omit the AIR anchor. No fork submits a model prompt. The new native session is independently
located and verified. Spool copies necessary configuration, project/cwd and resource
selection metadata, not history bodies, source paths, grants, approvals,
collaborators or unproven actor mappings. `remote_created_local_unsaved` means the
native fork exists; do not retry blindly or automatically delete the remote session.

**agy rewind is disabled**: native steps cannot yet be reliably mapped to ACP cursors.
The server advertises `rewind=false` and rejects GET/POST before invoking the runner;
clients do not expose rewind UI. SDK/runner protocol support
remains for future reliable mapping, not as an enabled public feature. Other ACP
profiles without reliable readers/mapping cannot promise persistent-history rewind.
Working files are not restored. Codex/Claude are unaffected. Generic cursor forks,
cross-Agent conversion, steering and native archive remain unsupported by the ACP host.

## Verification

```sh
make test-go GO_PACKAGES='./internal/agent ./internal/workspace ./internal/model'
make vet-go GO_PACKAGES='./internal/agent ./internal/workspace ./internal/model'
make test-web WEB_TESTS=./test/tool-activity.test.mjs
sh android/tools/run.sh sh android/gradlew :app:testDebugUnitTest --tests '*NativeToolKindTest' --tests '*NativeBehaviorTest'
```

`web-behavior.json` is generated from the Web code; after changing Web tool
classification run `sh tools/run.sh sync-web-behavior bun android/tools/sync-web-behavior.mjs`.

An optional smoke test reads real paginated history from the installed Codex
in an isolated `CODEX_HOME`, without model inference:

```sh
sh tools/run.sh codex-history-smoke sh -eu -c '
  SPOOL_CODEX_LIST_SMOKE="$(command -v codex)" \
    go test ./internal/agent -run TestCodexHistoryNativeSmoke -count=1
'
```
