# Library

[简体中文](library.zh-CN.md)

Library stores reusable MCP configurations and Skill files on the machine hosting
Spool. Projects reference entries by ID; entries are not copied into a project's
native configuration. It uses Spool's existing provider-neutral adapters and does
not install another provider SDK. There is no marketplace or automatic download.

## Manage entries on Desktop

Open **Settings → Library** in the local Desktop app. **MCPs** and **Skills** are
separate categories. Create or select an entry, edit its name and description,
choose whether it is enabled, and save using the settings changes controls.
The editor shows project references. Unbind an entry from every project before
deleting it; archived projects also protect referenced entries from deletion.
Validation and import failures leave the editable draft intact.

The Library editor is available only in the exact local Desktop settings WebView;
there is no HTTP administration fallback. Administrators can also manage MCP entries
from Desktop, Web/PWA, or Android chats through built-in MCP capabilities; see
[Manage MCP services in a chat](#manage-mcp-services-in-a-chat). Skill management
still uses the local editor or CLI. Ordinary members can view non-sensitive
summaries and choose chat resources. Android server settings remain connection
settings, not a server administration page.

### MCP configuration

Use the form; no JSON knowledge is required:

- **Service address (HTTP)**: enter the MCP URL and, if required, a **Bearer Token**.
  Enter the token itself; Spool adds the `Bearer` prefix. Add custom request headers
  for services that use another authentication scheme.
- **Legacy service (SSE)**: uses the same URL/header fields but preserves the SSE
  transport. New Desktop snapshots explicitly advertise SSE storage support and
  allow creation. With an older or unknown snapshot, only existing SSE entries are
  editable. Agent SSE support is checked separately when selecting resources.
  Prefer Streamable HTTP for new services.
- **Local command (stdio)**: enter a command name or choose a local executable.
  Add arguments one at a time; spaces and empty arguments are preserved without
  shell splitting. Add environment variables when the process needs a token.

Token, header, and environment values use password inputs. Saved values are never
returned to the editor: only key names and a “Saved; leave blank to keep” hint are
shown. Updating one key preserves all other saved values. Use **Clear saved Token**
or remove a row to delete a key; **Empty value** explicitly sets an empty string.
Clearing an input is not a request to delete a saved value. Use the group-clear
button only when you intend to remove all values in that group. Edit either the
Bearer Token or the custom `Authorization` header, not both in the same save.

Switching transport clears the previous transport's incompatible connection
settings and credentials when saved. Switching back before saving restores the
draft for that transport.

**Advanced configuration → Import MCP JSON (advanced)** remains available as a
collapsed import tool. It accepts one MCP configuration, not an entire native
config file. Apply it to the form before saving; replacement of unsaved changes
or saved credential groups requires confirmation. Invalid or unapplied JSON does
not partially save. The editor does not export form tokens as plaintext JSON.
For a local process, use `stdio`:

```json
{
  "transport": "stdio",
  "command": "/absolute/path/to/mcp-server",
  "args": ["--read-only"]
}
```

For an HTTP MCP server, use `http` and a URL:

```json
{
  "transport": "http",
  "url": "https://mcp.example.com/mcp"
}
```

In JSON, `env` and `headers` are optional string-to-string maps. Omit either field
to preserve its saved values; provide `{}` to clear that map, or provide a new map
to replace the whole group. Periodic settings snapshots contain summaries only:
they do not include MCP commands, credentials, or Skill resources.

Credentials are stored in the local Spool SQLite database, without additional
encryption or keychain integration. Password inputs prevent visual disclosure;
they are not encryption. Newly entered values remain in the draft until saved;
avoid screenshots, logs, or sharing JSON that contains tokens. This supports
static tokens, not OAuth sign-in or automatic token refresh.

### Skills

Choose a local directory containing `SKILL.md` using the existing native folder
picker. Set a name and description, then use **Import Skill**. Import copies and
validates files without executing scripts. It does not fetch packages, run an
installer, or follow a marketplace download flow.

Alternatively, leave the import directory blank and edit **SKILL.md content**.
Include the Skill's normal frontmatter (including its name and description).
The Library display name and description are independent of this native metadata;
for example, a display name may differ from the native command name in `SKILL.md`.
Saving replaces `SKILL.md` while retaining other imported files and executable
markers. Importing a directory again replaces the Skill from that directory.

## Manage MCP services in a chat

Active local administrators can manage MCP resources on **the current chat's server**
through `admin.settings.library.mcp.*`. Ordinary members, federated identities, and
delegated child agents do not receive these capabilities; plan mode is read-only.
Every write requires the originating administrator's in-chat confirmation, without
stopping the server.

Discover capabilities and schemas with `search`, then use `api.call` in `execute`:

- `list`: safe MCP summaries and resource revisions. Supports `offset` and `limit`
  (default 50, maximum 100), with `next_offset` when more items remain. Pages also
  obey an encoded-byte budget, so they may contain fewer than `limit` items.
- `read`: pass `id` for the revision, transport, configuration flags, argument count,
  and credential key names. Use `env_offset` / `header_offset` to follow the returned
  `mcp.next_env_offset` / `mcp.next_header_offset`; `limit` defaults to 100 and is at
  most 100. Counts include all keys; an individually oversized key is explicitly
  counted in `env_keys_omitted` / `header_keys_omitted` rather than silently truncated.
  Full URLs, commands, arguments, and credential values are never returned.
- `create`: pass a unique `request_id` and `item` with a name and MCP configuration.
  Entries default to enabled and receive a server-generated ID. No host or catalog
  revision is required.
- `update`: pass `request_id`, `id`, the latest resource `revision`, and a nonempty
  `patch`. Only explicitly supplied fields change.
- `delete`: pass `request_id`, `id`, and the resource `revision`. References from any
  project, including archived projects, block deletion.

A minimal HTTP configuration:

```javascript
return await api.call("admin.settings.library.mcp.create", {
  request_id: "add-project-tools",
  item: {
    name: "Project tools",
    mcp: {transport: "http", url: "https://mcp.example.com/mcp"},
  },
});
```

For a token, add `private_credentials: {bearer_token: true}` to `item` or `patch`.
Enter the token itself in the private approval field; Spool adds `Bearer`. Custom
headers and environment variables use key-name arrays in
`private_credentials.headers` / `.env`. Do not send secrets in ordinary chat.
A credential key cannot appear in both a normal patch and private input; Bearer
Token input cannot conflict with `Authorization` header input. HTTP/stdio field
and credential restrictions match the local editor. Private environment inputs
preserve line breaks and are hidden by default on Desktop, Web/PWA, and Android.
An explicitly submitted empty environment/header value is valid; Bearer Token must
not be blank. Each credential is at most 32768 UTF-8 bytes, and the private answer's
JSON encoding is at most 1 MiB in total. Invalid answers leave the same approval
form open for correction; only that pending private request has a matching bounded
HTTP decoding limit.

Credentials explicitly supplied by the user can also use per-key patches in
`credentials.headers` / `.env`: omission preserves a key, `null` removes it, and
`""` explicitly sets an empty value. These are not whole-map replacements. Transport
changes clear incompatible fields and credentials from the old transport. Omitted
metadata stays unchanged; `enabled: false`, an empty description, or an empty
argument array explicitly changes that state.

Only the originating administrator sees the approval preview. It shows safe
configuration flags, changed fields, and the HTTP service origin, without URL
paths/queries or environment/header credential values. For stdio it also shows the
complete command and argument array, including the previous configuration on an
update, so executable replacements are reviewable. Commands or arguments may themselves
contain secrets; they stay in this private preview, not shared audit or Agent results.
A configuration too large to preview completely is rejected rather than truncated.

The resource change and redacted success record commit in one transaction. A
successful call synchronously returns a `status: "succeeded"` operation; failures
raise an error and roll back, without an unfinished `accepted` result. Success
records are compact and checked against the transport budget before commit; use
`read` for the full description and further key pages. Recover successful results
with `admin.settings.operations.get/list` after disconnecting. Lock waits are
cancellable, and the original administrator login must remain valid through commit. The same administrator's
same `request_id` and arguments return the original result without adding twice;
different arguments cannot reuse the ID. If the resource changes during approval,
read its revision and confirm again. Do not use the host revision from
`admin.settings.get`.

Saving does not connect the service, execute its command, bind projects, or select
it in a chat. Select it from **/ → MCP** or bind it in project Library settings after
saving. Running configurations still change at the next safe turn. See
[Administrator MCP](admin-mcp.zh-CN.md) for authorization and private approvals.

## Storage and backups

Skill files use the standard directory layout
`<Store.root>/skills/<SKILL.md frontmatter name>/SKILL.md`, where `Store.root` is the
selected Spool data directory. Supporting files such as `scripts/` and
`references/` remain inside the same Skill directory. The directory name comes
from `SKILL.md` frontmatter's `name`, not the resource ID or Library display name.
Saves reject conflicting native Skill names.

The Skills directory defaults to `~/.spool/skills`, or `~/.spool-dev/skills` for
development, and follows `SPOOL_HOME` / `--data-dir` when the data directory is
overridden. For Skills, SQLite stores only metadata, the file manifest with sizes
and `Executable` flags, `user-invocable` status, and project references—not file
bodies. `revision` remains a database content-version/cache field, not a directory
level. MCP configuration and credential storage remain unchanged in SQLite.

Import is a one-time copy, not a watched source directory. Spool manages the
Skill directories; do not edit them by hand. Agents continue to use temporary
private copies instead of running directly from these directories. There is no
migration of historical Skill storage and no background garbage collection.

Stop the Desktop or server using the data directory before backing up the entire
Spool data directory. The backup must include the SQLite database, the `skills/`
tree, and any temporary transaction files present for recovery. Backing up only
SQLite or copying just the database and `skills/` can omit Skill files or recovery
material. Protect backups because the database contains MCP credentials.

## Reference entries from projects

In **Settings → Projects**, open a project and choose its **MCPs** and **Skills**
under **Library**. The default is no references. Clearing an existing selection
explicitly removes those references. Disabled entries remain visible as selected
references but are not injected into a new turn. An unavailable reference can be
removed from the project editor.

Desktop, Web/PWA, and Android project rows show MCP and Skill counts only when
there are references. Skill command suggestions retain `kind=skill` and display
**Library** as their source. The server resolves the native Skill command path;
clients do not send filesystem paths or rewrite native commands themselves.

## Choose resources in a chat

On Desktop, Web/PWA, and Android, open **/ → MCPs** to select MCPs from the
chat server's Library. Project MCPs start checked and are marked **Project default**.
The first manual change saves a complete selection for this chat only: you can
cancel a project default without changing the project or another chat. An empty
manual selection means no Library MCPs; **Restore project defaults** returns to
inheritance. New-chat choices stay in the draft until the chat is created.

The selected-MCP status also lets you remove entries while a turn is running.
Changes persist immediately but take effect at the **next safe turn**; they do not
interrupt a turn or change its steering configuration. Disabled or deleted entries
are unavailable, remain removable, and do not run. Chat selection does not prevent
an unreferenced Library entry from being deleted.

**Skills** lists enabled, user-invocable Library Skills alongside native Skills,
including Skills not bound to the project. Choosing one prepares a command draft;
it runs only when you send it, and is loaded for that invocation, not enabled as a
persistent toggle. Native CLI availability and invocation restrictions still apply.

Members with the relevant chat control/create permission may use the server's
whole enabled Library, but cannot read credentials or manage entries through this
menu. Clients send resource IDs, not configurations or filesystem paths. Remote
calls resolve resources on the target server without copying source credentials
or source chat selections. Older servers without this directory extension retain
the existing menu and hide the new MCP selection controls.

### Antigravity MCPs and Skills

Antigravity chats use the same project defaults, per-chat override, empty selection,
and reset controls. Clients independently require `library_stdio`, `library_mcp`,
or `library_sse` for an explicit `stdio`, `http`, or `sse` summary. The older `mcp`
flag alone does not enable third-party resources. Missing capabilities disable new
ACP paths; unsupported selections can still be removed. SSE here is the deprecated
MCP transport, not the chat event stream. Native Codex/Claude retain existing
stdio/HTTP behavior; Codex rejects SSE, while Claude requires explicit SSE support.

`library_skills` enables **Spool MCP-backed Skills**, not native agy discovery.
The prompt contains a bounded metadata catalog, not the complete `SKILL.md`.
`library.skills` and `library.skill` load authorized current-revision instructions
and files on demand, including references, executable scripts and binary chunks.
The complete tree is materialized in an owned temporary directory without changing
project or provider Skill directories; it is removed after confirmed process
cleanup. Each read rechecks the live turn grant, resource selection and revision.
The loader does not execute scripts or grant extra file/network/admin permissions.
An invalid explicit `/library:<id>` selection fails instead of becoming a plain
prompt. This path requires Spool HTTP MCP.

Saving or browsing the directory does not connect to a server. An explicit Prepare
clears MCPs with `session/load` and an empty list; the next message restores the
same session with the complete current MCP/Skill configuration. Resource or credential
changes stop and wait for the old connection before restoring it. Third-party
services receive their own credentials, never Spool's bearer, and are **not governed
by Spool Code Mode approvals or its per-turn token revocation**. Agent modes named
plan/review do not prove these services are read-only.

## Local Server CLI

Use `spool-server library list/show/add/update/import/delete` for local management.
First stop the Desktop or server that owns the same data directory; data-directory
selection and the administration lease follow the
[Server CLI guide](server-cli.md#help-and-data-directories).

```sh
spool-server help library
spool-server library list
spool-server library add --name "Project tools" --mcp /path/to/mcp.json
spool-server library import --directory /path/to/skill --name "Project checks"
spool-server project update --project PROJECT_ID --mcps MCP_ID --skills SKILL_ID
```

`--mcps` / `--skills` accept comma-separated entry IDs. Omitted options preserve
bindings; an explicit `''` clears them. `library show` returns redacted summaries.
Provide credentials through the MCP JSON file or `--env` / `--headers` JSON object
files, not command-line values. Protect those files; `{}` clears the corresponding
credential map.

## Runtime and safety boundaries

- Changes are applied at the **next safe turn**, not by rewriting a running turn.
  A native CLI may need an updated process/session to accept the new configuration.
- Each runtime is limited to 64 MiB of stored resource JSON and 64 MiB of
  unencoded resource content. Oversized selections fail before the native agent
  starts; disabled resources do not load their bodies.
- Before inference, every selected Library MCP must be confirmed connected by
  the native CLI. Startup failures, policy restrictions, and unsupported status
  reporting return an explicit error instead of continuing without the tools.
- Unbinding a Skill does not erase context already loaded into a conversation.
  Start a new conversation when a clean context boundary is needed.
- Spool does not write Library configuration into native Codex/Claude user config,
  project config, or provider homes. Existing native resources remain independent.
- If a CLI version lacks the required native MCP or Skill support, update that CLI.
  Spool does not silently emulate unsupported native commands or downgrade them
  into prompt text.
- MCP servers and Skill scripts are **not an operating-system sandbox**. A local
  executable runs with the host's permissions; an HTTP server receives the data
  sent to it. Review commands, environment variables, credentials, and imported
  scripts before enabling or referencing an entry. Agent approvals are not a
  replacement for OS isolation.
