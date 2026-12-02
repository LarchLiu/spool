# Sidebar preferences

Desktop, Web/PWA, and Android use the same sidebar API. If an account can control
an existing Codex chat, pin/unpin updates the native app-server Pinned section
without resuming the chat or sending a prompt. Clients using that Codex home
share the native pins. Spool shows them only to accounts that can read the chat.
Read-only accounts can pin or hide a pin in their own sidebar without affecting
Codex or other accounts. Claude chats and unsent drafts also keep personal pins.
Codex auto-archive skips native pins, not personal pins.

The collapsed state of Pinned, Projects, and Recents stays on each device, as do
individual project expansion, pagination, and
scroll position. Pinned chats also remain in Recents.

The server stores personal pins and the sidebar projection separately in SQLite
under `sidebar:user:<user ID>`. The API returns ordered `pinned` chat IDs and a
monotonically increasing `revision`. Native pins appear in Codex section order,
followed by personal pins. A new native pin goes first in Codex; personal pins go
first among personal pins. Pinning expands Pinned on the device performing the
action. Only authorized main-navigation chats appear; plugin chats do not.

Discovery reads the entire Codex Pinned section independently of the recent and
archived lists. Pinned local chats appear in addition to the latest 20 local chats
per shared project. A failed pin lookup is not an empty list; a successful empty
list can remove an old pin whose thread no longer appears in recents.

Existing personal Codex pins migrate in the background, independently per thread,
only when that account can control the chat. A pinned draft becomes eligible when
it acquires a native thread. Failed migrations retain the personal pin and retry;
a migration marker prevents a later native unpin from being undone. Servers need
a Codex version supporting native thread sections for native edits. The 1,000-pin
limit applies to adding personal pins, not to the native projection; removing a
pin is allowed even when the saved list exceeds that limit.

`GET /api/navigation` and the WebSocket `navigation` event include a `sidebar`
snapshot. Updates use the authenticated, CSRF-protected
`POST /api/sidebar-preferences` endpoint with one operation:

```json
{"chat_id":"chat-id","pinned":true}
```

After native success, the server updates the sidebar revision if its contents
changed and invalidates navigation. Repeating a pin leaves its position intact.
If Codex confirms the update but SQLite cannot save the sidebar, the response
reports the partial success; navigation recovers the confirmed native state
without repeating the move. Connected devices receive their authorized snapshot
through the existing workspace stream. When the stream is
unavailable, the existing navigation refresh restores synchronization. Clients
serialize their own writes, show changes optimistically, rebase pending operations
over incoming snapshots, and reject older revisions. Failed writes roll back
their operation and display the existing error UI.

Web and Desktop retain a localStorage cache at
`<app base path>spool.sidebar.v1:<encoded user ID>`; Android uses the private
`sidebar` SharedPreferences file with the JSON key `[server profile ID,user ID]`.
These caches contain pins for initial rendering and each device's collapsed
section booleans. Server data restores pins even after clearing client storage
or changing the Desktop loopback port. Section state remains tied to that browser
origin or Android server/account cache; it does not synchronize.

Projects appear in ascending project-name order. Chats within each project and
in Recents appear newest first by `updated_at`. On initial workspace opening,
clients select the first chat in Recents and its project, unless a notification
or link specifies a chat. With no chats, the first project opens a new-chat view.
Navigation refreshes preserve the selected chat or an explicit new-chat view.

For existing installations, the first device with legacy local pins can send
`{"initial":{"pinned":[...]}}` while `legacy_import_pending` is true (or when an
older server reports revision zero). Native discovery may advance the revision
without closing imports. The server merges accessible legacy pins without
replacing the native projection or replaying already synchronized threads. Once
an account imports pins or explicitly edits its sidebar, another device's old
cache cannot overwrite it. Clients retain genuine legacy candidates separately
from observed native pins. LocalStorage belonging to an inaccessible Desktop
origin cannot be migrated automatically. Device caches do not constitute a
durable offline operation queue.
