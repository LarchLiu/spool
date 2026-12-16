# Native agent session lists

Go's `agent.SessionLister` returns provider-owned session metadata through
`ListSessions(context.Context, ListSessionsOptions)`. Transcript bodies remain
in the provider history store. Spool applies project/worktree ownership, sharing
permissions, exclusion of Spool-created sessions, and the latest-20 window across
enabled providers after discovery. The existing 10-second refresh interval remains.

Only enabled providers are listed. Discovery also refreshes native metadata for
Spool-created chats, even when sharing local sessions is disabled. Discovery runs outside the lock used by page
requests: a request never waits for another caller's discovery, and a navigation
event follows any change. The recent-session pass reads at most 2000 entries per
provider. Archive metadata is read separately so an old archived
chat cannot reappear when it falls outside that window.

## Codex

`CodexSessionLister` initializes an app-server connection using the configured
Codex executable and calls `thread/list`, following `nextCursor` until the
requested limit or the end. It closes the server's input and waits briefly for a
normal exit before reaping its process group.
It sorts by `updated_at`, includes all model providers, and explicitly selects
`cli`, `vscode`, `exec`, `appServer`, and `unknown` sources. Archived, ephemeral,
and subagent sessions are excluded; a subagent is recognized from the structure
of `source`, not from text inside it. Listing does not start/resume a thread or
send a model request.

Native names take precedence over previews; a preview title is provisional. Native timestamps in seconds are
converted to milliseconds. Spool does not scan Codex rollout directories for
listing. A separate `thread/list(archived=true)` catalogue supplies archive state
for Spool-created chats; the normal list uses `archived=false`. A separate native
Pinned-section listing includes pins outside the recent-session limit. Native
section changes invalidate sidebar navigation; see [sidebar preferences](sidebar-preferences.md).
The server's default JSONL metadata-repair behavior is retained, so
histories missing from its state database can still be discovered.

Codex may compress cold rollout files from `.jsonl` to `.jsonl.zst` while leaving
the logical JSONL path in its index. Transcript resolution recognizes both and
prefers the plain sibling when Codex materializes it on resume. Ownership checks,
fallback history, per-turn metadata, conversion, file references and embedded
images read decoded bytes. Shared histories validate and read the same opened
file. Ownership checks, paged turn metadata, and image recovery stream without
writing to disk. Full fallback history shares a cancellable decoded snapshot
between indexing and turn reads (up to 256 MiB per snapshot, at most two at once),
and removes it when the read finishes. Compression alone does not replace the
client's history source or change archive state. Provider files remain unchanged.

## Claude

`ClaudeSessionLister` implements the local-filesystem behavior of
`@anthropic-ai/claude-agent-sdk` **0.3.326** in Go. It does not require the Claude
CLI, a JavaScript runtime, or a watcher:

- Resolve `CLAUDE_CONFIG_DIR` (default `~/.claude`) and enumerate project session
  files. Optional directory filtering includes git worktrees by default and
  recognizes truncated/hashed project directories.
- Validate UUID filenames, order candidates by modification time, sample up to
  64 KiB from each end, and extract SDK-style metadata. Honor custom-title
  sidecars, title priority, relocation, and continuation records.
- Filter sidechains, optionally exclude programmatic/daemon sessions, deduplicate
  IDs, and apply offset/limit after filtering.
- Read the SDK's `archived.json` sidecar and return its `archived` metadata.
  A newer human prompt unarchives the session; tool results and background output
  do not. Spool excludes sessions using that native field. An extra sidecar pass
  includes archives older than the recent-session window.

The SDK's custom `sessionStore` hook is outside the local-filesystem adapter.
Unknown optional creation times stay zero in the adapter; Spool uses the update
time when projecting these into its database.

Spool departs from the SDK where its own list needs it: the session ID keeps the
transcript file name's letter case, a `cwd` missing from the head sample is taken
from the tail, and `IncludeUntitled` keeps sessions without a derivable title,
which Spool shows under the provider label. `NewClaudeSessionLister` reuses the
result for a transcript whose file and sidecar are unchanged, so a refresh only
stats files.

Discovery and opened history store titles in one form: a single line of at most
200 bytes. A sampled title that complete history would replace (for example a
last prompt when a summary record exists) is provisional and never overwrites
the title confirmed by opening the chat.

`LocalSessionIndex` tracks file identity/size/modification time and native update
time to invalidate opened history, including replacement at the same timestamp.
A provider error retains its last successful snapshot for up to five minutes and
is retried once a minute; successful empty results remove that provider's old
entries. Each outage and recovery is logged once, naming only the provider. Shutdown cancels and waits for discovery
before closing the database.

For large Claude histories, sampled AI titles remain provisional so they cannot
replace a custom title confirmed by reading the complete history. Opening a chat
also checks current tail/sidecar rename metadata independently of cached turns.

## Antigravity

`AntigravitySessionLister` reads metadata without starting agy. It uses
`GEMINI_HOME` (default `~/.gemini`) and supports the current SQLite summaries and
conversation DB layout plus legacy `.meta` sidecars. DB/WAL snapshots belong to
the current owned temporary run; the source is not opened for writing.

Only an enabled Antigravity profile participates in discovery. Shared views obey
project/worktree and private nested-directory boundaries and are keyed by source
path/format as well as native ID. Users with project/local-source control permission
can continue the original chat/native session directly, without a personal copy.
Reading history never starts agy; sending or explicit preparation revalidates the
source and resumes/loads that session, never silently replacing it with a new one.

Navigation suppresses a local counterpart only when the current viewer can see a
canonical Spool chat with matching project, native ID, path/cwd, instance, identity,
format and effective profile. Discovery and source handles remain intact. A prepared
zero-turn session also has one entry once its source is located; different instances
or private canonical chats invisible to that viewer do not hide shared sources.
**Connect to Spool** remains an optional metadata binding via
`POST /api/chats/native-bind` when `history_bind=true`, not a continuation prerequisite.
External and connected views both read native records
through ACP and the shared display projection, without a history body copy. Missing
sources are unavailable, not empty chats or SQLite fallbacks. Live batches show
the pre-send native prefix plus one live view, not a duplicate native tail. Known
unconfirmed step/output writes report `pending`; missing message IDs alone do
not block basic chat. An idle full history reload replaces the display with a
standalone native view, without guessing actors or persisting live bodies.
Body search and agy rewind
are unavailable; ordinary sidebar title filtering and native full fork remain.
OpenCode readers are future entry points. DSH discovery is planned separately
through its native API in [the DSH integration design](dsh-integration-design.zh-CN.md)
and is not implemented; Codex/Claude remain unchanged. See
[Antigravity history and binding](agent-session-history.md#antigravity-native-history-and-binding).

## Native archive actions

The chat-title menu posts to `/api/chats/:id/archive`. Codex uses `thread/archive`;
Claude implements the SDK's local `archiveSession(sessionId)` contract, atomically
writing `{archived:true,at,by:"sdk"}` beside every nonempty local copy of that
session. Neither sends a model prompt or changes transcript contents. Claude Code
versions are not checked.

After native success, Spool refreshes the provider catalogue and returns the
resulting navigation. It stores no independent archive flag or tombstone. Native
unarchiving is reflected by subsequent refreshes. Provider failures keep the
current view and show an error; a successful archive followed by a failed list
refresh has a distinct error message. Chats with running work or queued messages
must become idle before archiving. Archive operations reserve their chat during
native I/O and participate in shutdown cancellation.

## Native delete actions

The chat-title menu asks for confirmation before posting to
`/api/chats/:id/delete`. Codex calls `thread/delete`, which permanently removes
the thread and its spawned descendants. For Claude, Spool resolves and verifies
the selected transcript, then removes that copy and its session/subagent data.
If the selected file cannot be verified, Spool does not delete a different copy
with the same ID. A chat without a native session only has its Spool records
removed.

After native deletion, Spool reloads the provider catalogue, removes the chat's
local metadata and cached history, and returns the resulting navigation. The
client applies that navigation directly. Evicting the deleted session from the
discovery cache prevents a provider outage from restoring an old projection;
there is no persistent deletion flag. Native failures leave the chat intact and
show an error. List-refresh failures after deletion receive a distinct message.
Running work and queued messages must finish or be removed before deletion;
deletion reserves the chat and participates in shutdown cancellation.

## Verification

Opened history, native pagination and tool activity projection are described in
[agent-session-history.md](agent-session-history.md).

Run ordinary offline tests and vet with the repository's scoped targets:

```sh
make test-go GO_PACKAGES='./internal/agent ./internal/workspace'
make vet-go GO_PACKAGES='./internal/agent ./internal/workspace'
make test-race GO_PACKAGES='./internal/agent ./internal/workspace'
```

The optional SDK parity check downloads the pinned npm package into the owned
run directory, verifies its pinned sha512 integrity before extraction, and compares both implementations on the same synthetic history:

```sh
sh tools/run.sh claude-list-parity bun tools/check-claude-session-list.mjs
```

An optional real Codex app-server smoke test uses a synthetic rollout and an
isolated `CODEX_HOME`, without model inference:

```sh
sh tools/run.sh codex-list-smoke sh -eu -c '
  SPOOL_CODEX_LIST_SMOKE="$(command -v codex)" \
    go test ./internal/agent -run "TestCodex(SessionList|Archive)NativeSmoke" -count=1
'
```

The SDK is a verification dependency only. Updating its pinned version requires
updating the integrity value, reviewing changes to `listSessions` and rerunning the parity corpus.
