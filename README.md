<p align="center">
  <img src="./assets/logo.png" alt="Logo" width="60">
</p>
<h1 align="center">Spool</h1>

[简体中文](README.zh-CN.md)

Spool is a local AI coding workspace for individuals and teams. Use Codex and
Claude Code through Desktop, Web/PWA, or Android, with shared projects, chats,
and permissions across devices.

Tasks run on the machine hosting Spool. Project files and native CLI sessions
stay on that machine; install and sign in to Codex or Claude Code there before use.

![Spool Desktop workspace](docs/images/desktop-workspace.png)

## Features

- **Desktop, Web/PWA, and Android** — Continue the same projects and chats across devices; Desktop and Android support multiple servers.
- **Codex and Claude Code** — Independent native sessions, model and reasoning selection, [agent slash commands](docs/agent-commands.md), streaming output, stop, and resume.
- **ACP / Antigravity** — Optional agy connector with dynamic configuration, approvals, native history, Library MCPs/Skills, and capability-gated conversation operations. [Setup and limitations (Chinese)](docs/acp-antigravity.zh-CN.md).
- **Rich chat and files** — Markdown, code, diffs, tool activity, images, [screenshots](docs/screenshots.md), attachments, project files, Git worktrees, and [Word/Excel previews](docs/office-preview.md).
- **Library** — Manage local MCPs and Skills on Desktop and reference them from projects. [Library guide](docs/library.md).
- **Collaboration** — Project members, shared sessions, private messages, group chats, and online presence.
- **Project meetings** — Background recording on Android and Desktop (macOS, Windows, Linux), with shared transcripts, playback, and reviewed task drafts. [Meeting guide (Chinese)](docs/meetings-design.zh-CN.md).
- **Permissions and approvals** — Per-user and project permissions, session access, command/file approvals, and interactive questions.
- **Automation** — Scheduled GitHub Issue processing in isolated worktrees, with pull requests for review.
- **Remote access** — Headless server, HTTPS, embedded Tailscale, relay pairing, and optional relay Web/PWA access.
- **Remote desktop** — Optional [voxl](https://github.com/tembo/voxl) integration, started on demand and authorized per user.
- **ADB bridge** — Share an Android phone over browser USB or the Android app with the host's adb, enabled per host and per user.
- **Notifications and preferences** — Desktop notifications, Web Push, themes, and English, Simplified Chinese, and Japanese.

![Spool Web workspace](docs/images/web-workspace-dark.png)

## Development

Requires Go **1.27.3+** and Bun **1.4.4**. Run from the repository root:

```sh
make web      # Install frontend dependencies and build assets
make dev      # Start desktop development with hot reload
make desktop  # Build the desktop binary
make server   # Build the headless server
make apk      # Build the Android APK (requires the Android toolchain)
make package  # Build desktop installers
make test     # Run tooling, frontend, Go tests, and vet
```

Build output is written to `build/`.

## Documentation

- [Development checks and local CI verification](docs/testing.md)
- [Deployment, Web/PWA, Tailscale, and remote desktop](docs/deployment.md)
- [Server CLI](docs/server-cli.md)
- [Project Kanban (Chinese)](docs/kanban-guide.zh-CN.md)
- [ADB bridge](docs/adb-bridge.md)
- [Android development](android/README.md)
- [Desktop server connections](docs/desktop-servers.md)
- [Relay deployment and pairing](relay/README.md)
