# Spool Server CLI

`spool-server` runs the same workspace backend as Desktop, with embedded Web/PWA
assets. The server itself needs no GUI, GTK or WebKit. On a host with a desktop
session it also supports optional voxl remote desktop, configured through the
CLI and authorized per user. Install and authenticate Codex and/or Claude Code
on the service machine, as the OS user running Spool. Git and an authenticated
GitHub CLI are also needed for Issue automation.

## Installation and releases

Releases include `spool-server-VERSION-OS-ARCH.tar.gz` for Linux, macOS and Windows,
with amd64 and arm64 variants. Windows uses `spool-server.exe`. These are separate
from the Desktop archives and do not use the Desktop `install.sh`. Each server
archive has a detached `.sig`; `SHA256SUMS` covers all published assets. The
signature is Ed25519 over the archive's binary SHA-256 digest, using the same
trusted release public key as Desktop. Verify with a public key obtained through
a trusted channel before installing. For example, with OpenSSL 3:

```sh
openssl dgst -sha256 -binary spool-server-VERSION-linux-amd64.tar.gz > archive.sha256
openssl pkeyutl -verify -pubin -inkey trusted-release-public-key.pem -rawin \
  -in archive.sha256 -sigfile spool-server-VERSION-linux-amd64.tar.gz.sig
tar -xzf spool-server-VERSION-linux-amd64.tar.gz
mkdir -p ~/.local/bin
install -m 755 spool-server ~/.local/bin/spool-server
# Optional: required only for dialogue drafts longer than 60 minutes.
install -m 755 spool-asr-helper ~/.local/bin/spool-asr-helper
```

No Go, Bun or separate frontend directory is needed at runtime. To build from
source, follow the repository's cache/scratch environment instructions and run
`make server`. It builds production Web assets and `build/spool-server`.
`RELEASE_TAG=vVERSION bun tools/package-server.mjs linux-amd64` creates a static
headless release archive after the frontend has been built and `mygo.json` has
the matching version. The packaging script manages its own build scratch space.

## Help and data directories

```sh
spool-server --help
spool-server help project
spool-server project member set --help
spool-server help issues set
spool-server version
```

Every command and command group has `-h`/`--help`; `help` accepts a nested command
path. Help, version and syntax-error handling do not open the database. Running
without arguments prints help. Options belong after their command; the global
`--data-dir PATH` works before or after the command. Boolean values use
`--option=true` or `--option=false`. Text values can be cleared with `--option=''`.
Commands do not accept positional resource names: use the documented selectors.

Production data defaults to `~/.spool`, development builds to `~/.spool-dev`.
`SPOOL_HOME` overrides the default and `--data-dir` overrides both. The database
is `<data-dir>/db/spool.sqlite`. Only one Desktop/server/administration command
may own a data directory at a time. **Stop the service before administration,
then restart it.** After an unclean crash the lease can take 30 seconds to expire.
One-shot management commands do not start background agent discovery. If a
command such as `config show` is the first to open the data directory after an
upgrade, it also performs the [one-time retired data cleanup](deployment.md#running-the-service).

Saved proxy settings apply to Spool's shared HTTP clients and the proxy
environment passed to external tools, including Git's HTTP(S) remote operations
(fetch, push, clone, pull, ls-remote, remote update and submodule downloads),
`gh`, agent CLIs and install tools. Git remotes using SSH follow SSH's own proxy
configuration, such as `ProxyCommand` or `ProxyJump`. If that policy cannot be
loaded, local administration and the local Web service remain available for
inspection and repair. External HTTP requests and new network-capable tool
launches fail until a valid policy is applied; loopback HTTP remains available.
New proxy URLs are validated before saving. See the
[系统代理与启动顺序说明](network-proxy.zh-CN.md) for platform support and change notifications.
Saving an unavailable system-proxy mode keeps it selected and blocks outbound
requests instead of falling back to direct access.

Subprocesses receive an environment snapshot without changing the parent
process or system proxy settings. Idle agent processes are replaced before
their next turn when that snapshot changes; active turns are not interrupted.
Tools must support standard proxy environment variables. System-specific
hostname globs and simple-host exclusions have no portable `NO_PROXY`
equivalent, so a tool's bypass matching can differ from Spool's HTTP clients.
Future plugin hosts should use `netproxy.Environment` at their launch boundary
and adapt runtime network APIs that do not honor these variables.

Commands return JSON except help, version and foreground service output.
Errors go to stderr. Exit codes are 0 for success/help, 2 for invalid command
syntax/missing required options, and 1 for operational errors. Configuration
output can contain a credential-bearing proxy URL; keep it private.

## Initial setup and serving

```sh
SPOOL_NEW_PASSWORD='replace-with-a-long-unique-password' \
  spool-server user add --username alice --nickname Alice
spool-server project add --name Example --directory /srv/example --members alice
spool-server serve --host 127.0.0.1 --port 59001
```

The service stays in the foreground; SIGINT/SIGTERM saves active turns and shuts
it down. Visit `http://127.0.0.1:59001` locally, or use an SSH tunnel. Remote
browser/PWA access should use an HTTPS reverse proxy with a matching
`--public-url https://chat.example.com`, embedded Tailscale, or the trusted Relay
Web gateway. The proxy must support WebSocket and streaming responses. Spool
login and project permissions apply to all network entries.

Direct remote HTTP requests are rejected before login or session use. With a
public HTTPS URL, the shared backend detects the connecting reverse proxy once
after each Web entry startup. For example:

```sh
spool-server serve --public-url https://chat.example.com
```

Start the tunnel/proxy first and point it at Spool's Web port. Detection checks
TLS and a one-time callback before saving and applying one exact proxy IP. A
successful recheck replaces the previous automatically detected address. Failure
is logged and leaves the previous policy intact; local serving continues. There
is no periodic detection. If the tunnel starts later, restart the service after
it is ready. Offline `config set --public-url ...` only saves the address; the
next `serve` performs detection. Saving a new address through a running Service
also triggers detection, using the same backend path as Desktop.

For HTTPS header requirements and additional manual `--web-trusted-proxies`
entries (loopback by default), see [Web/PWA and HTTPS](deployment.md#webpwa-and-https).
Only configure actual proxy IP CIDRs. An empty value clears manual entries;
automatically verified trust is managed separately and bound to its public URL.

`serve` accepts the same network, runtime and remote desktop options as
`config set`. Explicit options persist; omitted options keep their saved values.

## Meeting audio storage and backups

On macOS and Linux hosts running Desktop or `spool-server`, WAV chunks are
stored as-is at `<data-dir>/meeting-audio/<meeting-id>/<seq>.wav`; no compression
is added. SQLite still holds the chunk index, timeline, transcripts and meeting
summaries. Windows hosts keep new audio and existing BLOBs in SQLite because
Spool cannot verify that newly created directory entries survive power loss
there. Desktop, Web/PWA and Android use the same meeting API and access checks;
the audio directory is excluded from project file access.

On macOS and Linux, the running service migrates existing SQLite audio BLOBs one
chunk at a time in the background, whether ASR is enabled or not. It deletes a
legacy BLOB only after verifying the WAV and syncing it and its directories.
A failed migration leaves the BLOB in SQLite and retries later. Maintenance logs
include failure categories and counts, not paths or audio. Allow space for both
copies during migration. Removing migrated BLOBs frees SQLite pages for reuse
but does not automatically shrink `spool.sqlite`.

Stop any Desktop or `spool-server` process using the data directory before
backing up or restoring. Prefer copying the entire data directory and preserve
its private permissions (including Windows ACLs). Always back up and restore the
SQLite database (`<data-dir>/db/`, including any SQLite sidecar files) and
`<data-dir>/meeting-audio/` together from the same point in time, not from
separate snapshots. The first file-only chunk commits database format version 3,
which older Spool versions refuse to open. To roll back, restore a complete
pre-upgrade backup into a separate data directory and point the older version at
that copy. It will not contain changes made after the backup. Keep the newer
snapshot for use with a compatible version; do not edit the format marker.

## Meeting speaker diarization

Install ASR on the Spool host (`spool-server asr install --enable`, or **Voice input** in
Desktop settings). This installs SenseVoice and Silero VAD for voice input and
meeting transcription. An older installation can still transcribe voice messages
without the Silero VAD model or its companion executable. If either is missing
or unusable, `asr status` reports `meeting_transcription_installed: false`.
In Desktop, select **Repair meeting transcription resources** under **Voice input** to reinstall
speech recognition without uninstalling first. The repair reinstalls the full
local ASR runtime and the SenseVoiceSmall and Silero VAD models. Existing voice
input stays available during the download. Separate dialogue resources are not
reinstalled. A repair requested from chat discloses the same scope and waits
for approval in the native Desktop window. The separate Server CLI is only needed for offline imports. In that
case, quit Desktop and point the CLI at the same `--data-dir`.

To enable dialogue drafts, run `spool-server asr install-dialogue`
or select **Install dialogue resources** in Desktop settings. Retry the same
command or select **Retry dialogue resource installation** if the optional install
fails. Voice input and meeting transcription can continue during the dialogue
resource download. `asr status` reports `dialogue_installed`, `dialogue_installing`,
and, when applicable, `dialogue_install_step` or `dialogue_error`.
`dialogue_long_installed` indicates that Spool's optional ASR helper can load the
installed sherpa-onnx C API and resolve the symbols used to match speakers across
windows. Keep `spool-asr-helper` (`spool-asr-helper.exe` on Windows) beside the
Spool executable when copying a standalone distribution manually. For macOS
Desktop, keep the whole app bundle intact. The helper is not part of the
sherpa-onnx package imported via `--binary-dir`.

If the library is missing or cannot load and `dialogue_online_install_available`
is true, run `spool-server asr install-dialogue` or select **Update dialogue
resources** in Desktop settings. This uses the same segmentation and embedding
models. Hosts without a default download (for example, Windows ARM64) require an
offline install; Desktop shows the offline command instead of an update button.

The optional host installation uses a separate copy of the speaker separation
command and its libraries from [sherpa-onnx v2.0.3](https://github.com/k2-fsa/sherpa-onnx/releases/tag/v2.0.3),
plus Pyannote 3.0 segmentation and 3D-Speaker ERes2Net embeddings. Desktop, Web/PWA,
and Android use the resources on the connected Spool host.

For an offline install, pass local `--binary-dir` and `--model-dir` to each
install command. To require a working meeting transcription installation, run:

```sh
spool-server --data-dir /absolute/data-dir asr install --require-meeting-transcription \
  --binary-dir /absolute/runtime-dir --model-dir /absolute/model-dir
```

Include `sherpa-onnx-vad-with-offline-asr` (`.exe` on Windows) in the runtime
package and `silero_vad.onnx` in the SenseVoice model directory. With the flag,
missing or unusable resources are rejected before replacing the current release.
Without it, offline imports can omit the VAD resources for voice input only.
For `asr install-dialogue`,
supply the matching command-line package with
`sherpa-onnx-offline-speaker-diarization` (`.exe` on Windows) and the following
model files.

| Path relative to `--model-dir` | Source |
| --- | --- |
| `diarization/segmentation.onnx` | `model.onnx` from [Pyannote 3.0 segmentation](https://github.com/k2-fsa/sherpa-onnx/releases/tag/speaker-segmentation-models), renamed |
| `diarization/embedding.onnx` | `3dspeaker_speech_eres2net_base_sv_zh-cn_3dspeaker_16k.onnx` from the [speaker embedding releases](https://github.com/k2-fsa/sherpa-onnx/releases/tag/speaker-recongition-models), renamed |

In the **Dialogue** tab, the recording owner selects the speaker count and an
Agent using the same model picker as meeting notes. Names are optional and mapped
to each speaker number in order of first appearance. The owner can change the
names later without rerunning generation. Spool processes complete recordings
up to 3 hours when the sherpa-onnx C API is usable. Recordings over 60 minutes
use acoustic windows of up to 10 minutes with overlapping context and share
speaker numbers across the recording. The 60-minute limit applies to new drafts
when the C API is unavailable. After an interruption, Spool reuses acoustic
windows only if the acoustic resources and algorithm still match. Once grouping
is complete, transcription can resume with SenseVoice alone. The selected Agent
receives timestamped dialogue text
and anonymous speaker labels, not audio, embeddings, or the names entered in the
form. It may correct dialogue speaker assignments, but not the source transcript,
dialogue text, or timestamps. If review fails, the locally generated dialogue
stays available for playback and inspection. When the owner generates notes and
suggested tasks, Spool uses the finished dialogue draft if available, including
any reviewed speaker assignments, and otherwise uses the original transcript.
Long inputs are sent in chronological batches to the selected Agent and combined
into one set of notes and tasks. The limit is 32 batches of up to 128 KiB each.
If the dialogue exceeds this limit, Spool can use the complete original transcript
if it fits. A failed batch ends the attempt. A manual retry starts with the first
batch. Generating notes waits for an in-progress draft or review to finish.
Existing notes and suggestions are not automatically regenerated.

Speaker separation runs only when an owner requests a dialogue draft. Previously
saved speaker labels remain visible in the transcript, but clients no longer
label speakers there. Spool does not identify speakers by name or match them
across recordings.

## Local administration

| Command | Purpose |
| --- | --- |
| `config show`, `config set` | HTTP, public origin, idle timeout, history cache, proxy, Tailscale, Relay and remote desktop settings |
| `voxl status/install` | Local remote desktop helper installation, upgrades and saved enablement |
| `user list/add/update/enable/disable` | Login accounts, administrator roles (`--admin=true/false`), password resets and device grants |
| `project list/show/add/update/archive/unarchive` | Local directories, sharing and file access |
| `project member set/remove` | Individual membership, shared/personal chat permissions and file upload grants |
| `agent list/set/refresh` | Codex/Claude enablement, executable paths and discovery |
| `github show/set/check` | GitHub CLI override and authentication check |
| `issues show/set` | Per-project Issue automation and last-run diagnostics |
| `relay status/register/unregister/devices/revoke/pair` | Relay credentials and Android pairing |
| `tailscale login/enroll` | Browser enrollment or Auth Key enrollment |

Use command help for every available option and its defaults. For optional local
speaker labels on finished meetings, see [Meeting speaker diarization](#meeting-speaker-diarization).
The first local account defaults to administrator; upgrades initialize the earliest
remaining local account by creation time once. Later role changes survive startup.
See [member and administrator configuration](members.zh-CN.md) for migration and access boundaries.
Project selectors
accept an ID or an unambiguous name. User selectors accept a username or ID.
`project list` includes local paths, member IDs and the `member_access`,
`member_own_access` and `member_upload` permission maps.
Account edits revoke existing login sessions; disabling retains history.
Archiving a project retains its files and chats.

```sh
spool-server user update --user alice --nickname 'Alice Smith'
SPOOL_NEW_PASSWORD='another-long-unique-password' \
  spool-server user update --user alice --password
spool-server user disable --user alice
spool-server user enable --user alice

spool-server project member set --project Example --user bob \
  --access read-only --own-access read-only
spool-server project member set --project Example --user bob --upload=true
spool-server project member set --project Example --user bob --upload=false
spool-server project update --project Example --shared-chats=true
spool-server project member remove --project Example --user bob

spool-server config set --idle-minutes 30 --history-cache-mib 128
spool-server agent set --backend codex --path /usr/local/bin/codex --enabled=true
spool-server agent refresh --timeout 1m
spool-server github set --path /usr/local/bin/gh
spool-server github check
spool-server issues set --project Example --owner alice --enabled=true \
  --interval 60 --labels 'bug,enhancement' --backend codex
spool-server issues set --project Example --enabled=false
```

Updates preserve omitted fields. `project update --members` replaces the member
list; individual member commands preserve existing permissions unless explicitly
changed. File uploads default off for new members and are independent of chat
permissions; use `project member set --upload=true` to grant them or
`--upload=false` to revoke them. Issue repositories are detected from Git origin.
Enabling automation requires a working authenticated `gh`; owner/assignees must
be project members.
`issues show` prints persisted next/last run times, errors and the latest task.
For labels containing commas, use repeated `--label 'UI, v2' --label 'backend'`
instead of `--labels`; both forms replace the saved filter.
`agent refresh` prints discovery failures in its per-agent JSON; `github check`
exits nonzero if GitHub CLI is not ready.

## Tailscale and Relay

```sh
spool-server config set --tsnet=true --tsnet-hostname build-host
spool-server tailscale login
# Or use an Auth Key, enroll once and exit:
SPOOL_TSNET_AUTH_KEY='tskey-auth-...' spool-server tailscale enroll --timeout 1m
spool-server serve
```

`tailscale login` prints a URL and stays running so browser authorization can
finish. `tailscale enroll` saves the node identity, then exits; the Auth Key is
not persisted. Enable MagicDNS and HTTPS certificates in Tailscale first.

```sh
spool-server config set --relay-url https://relay.example.com
# Token optional if the relay permits automatic registration:
SPOOL_RELAY_REGISTRATION_TOKEN='...' spool-server relay register --name build-host
spool-server config set --relay=true --relay-web=true
spool-server relay pair
spool-server relay devices
spool-server relay revoke --device FULL_FINGERPRINT
```

To let the registered Relay use this host's network to reach Google OAuth and
FCM, explicitly opt in with `spool-server config set --relay-egress=true`, then
start the service normally (or pass the same flag to `serve`). The default is
off; `--relay-egress=false` revokes it on the next serve. Consent applies only
to the configured Relay origin and must be given again if that origin changes.
Select the online, consenting host in Relay management under **公网连接 → FCM 出站**.
This is a restricted TLS byte channel; Firebase credentials stay on Relay and no
Firebase SDK is needed on this host. See [Android push](android-push.zh-CN.md)
for proxy requirements, subscription probes, failure behavior, and downgrades.

`relay pair` temporarily owns the running service, prints an invitation, and
requires local fingerprint confirmation. After pairing it stays serving until
interrupted. Stop it before other management commands. Relay credentials stay
in private files, outside JSON settings/status. See [relay deployment](../relay/README.md)
for the independent VPS component.

## ADB bridge

Install adb on the host, grant users access and enable the bridge. Shared
devices are usable by every agent on the host; see [ADB bridge](adb-bridge.md).

```sh
spool-server user update --user alice --adb-bridge=true
spool-server config set --adb-bridge=true
```

## Remote desktop on a desktop host

Using the CLI does not require a headless host. Stop any instance using the data
directory, then install voxl, grant users access and enable the channel:

```sh
# Import a local binary, or omit --binary to discover/build voxl locally:
spool-server voxl install --binary /absolute/path/to/voxl
spool-server voxl status
spool-server user update --user alice --remote-desktop=true
spool-server config set --remote-desktop=true
spool-server serve
# Alternatively, enable and serve together: spool-server serve --remote-desktop=true
```

`user add --remote-desktop=true` grants access when creating an account. Grants
default to false and are independent of project membership. Use
`user update --user alice --remote-desktop=false` to revoke a grant, or
`config set --remote-desktop=false` to disable the channel for everyone. Account
updates preserve grants unless explicitly changed. Config/serve options preserve
saved enablement when omitted; explicit enablement requires an installed helper.

`voxl status` reports the installation directory, helper app path on macOS, and
saved `enabled` state as JSON. It is an offline check: the service must be stopped,
so `running` is false. Installation and enablement do not start screen capture.
`voxl install` also upgrades an older macOS helper. Installation format 1 requires
an upgrade before connecting to apply the startup cleanup fix. For format 2 and
later, upgrading is optional and the installed helper remains available. Unless
`--binary` is supplied, that upgrade checks crates.io and builds a newer stable engine if available,
otherwise reuses the bundled engine. A current helper is reused without an
upstream check; failures preserve the old installation for retry, with format 1
remaining unavailable until the helper upgrade succeeds.
During `serve`, authorized users can connect through the existing Web/PWA or
Android desktop channel using the same HTTPS, Tailscale or Relay entry. voxl
starts on demand, stops after the last connection closes, and stops on service
shutdown. Its own listener stays on loopback.

Run Spool as a user with access to the desktop session. macOS requires a logged-in
desktop session and Screen Recording/Accessibility access for **Voxl Helper**;
Linux requires X11/Xvfb and the correct `DISPLAY`/`XAUTHORITY` environment; Windows
requires an interactive desktop session. A service manager must provide the same
session access and environment. See [voxl prerequisites and platform setup](deployment.md#remote-desktop-voxl).

## Linux systemd user service and updates

The Linux archive includes `spool-server.service`, also available in
[`deploy/`](../deploy/spool-server.service). Install the executable first and
finish initial configuration, then:

```sh
mkdir -p ~/.config/systemd/user
install -m 644 spool-server.service ~/.config/systemd/user/spool-server.service
systemctl --user daemon-reload
systemctl --user enable --now spool-server
journalctl --user -u spool-server -f
```

The unit runs as your development user, uses `~/.spool`, and optionally reads
`~/.config/spool/server.env` for environment variables. Save explicit agent paths
if your Node/agent installation is outside its PATH. For operation after logout,
an administrator can run `sudo loginctl enable-linger USERNAME`.

For administration or a manual binary update, `systemctl --user stop spool-server`,
run the relevant CLI commands or verify/install the new matching archive, then
`systemctl --user start spool-server`. Server has no built-in self-updater.

## Compatibility

Existing flat flags (for example `spool-server -host 127.0.0.1 -port 59001`) still
work. `spool-server legacy --help` lists them. Bare `spool-server` now prints
help; use `spool-server serve` in service units. The structured CLI supports voxl
installation, remote desktop enablement and user grants. Desktop window/tray
controls and the Desktop self-updater remain specific to the Desktop application.
