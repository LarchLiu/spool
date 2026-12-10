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

Only the exact local Desktop settings WebView can manage this Library. There is
no HTTP administration fallback or remote Library manager. Web/PWA and Android
show non-sensitive summaries and offer chat resource selection, not Library management. Android server
settings remain connection settings, not a server administration page. Regular
settings MCP capabilities do not expose or modify Library entries.

### MCP configuration

Use the form; no JSON knowledge is required:

- **Service address (HTTP)**: enter the MCP URL and, if required, a **Bearer Token**.
  Enter the token itself; Spool adds the `Bearer` prefix. Add custom request headers
  for services that use another authentication scheme.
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
