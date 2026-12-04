# Sidebar preferences

Desktop, Web/PWA, and Android use the same sidebar API. A Spool account sees only
its own pins, even when several accounts can read and control the same chat.
Pinning a controllable Codex chat still uses the native Pinned section without
resuming the chat or sending a prompt. Unpinning clears the current account's
choice. If another Spool account still has a native pin for that thread, the
Codex pin stays. Otherwise, an account that can control the chat also removes
its native pin from Codex, regardless of where it was originally created.

Read-only accounts, Claude chats, and unsent drafts use personal pins that do
not change provider state. Codex auto-archive skips native pins, not personal
pins.

The collapsed state of Pinned, Projects, and Recents stays on each device, as do
individual project expansion, pagination, and
scroll position. Pinned chats also remain in Recents.

SQLite stores per-account native pin records separately from the personal pins
and cached projection under `sidebar:user:<user ID>`. The API returns ordered
`pinned` chat IDs and a monotonically increasing `revision`. The sidebar shows
only recorded native pins present in the Codex Pinned section, in native order,
followed by personal pins. Only authorized main-navigation chats appear; plugin
chats do not. New pins go first in their respective groups, and pinning expands
Pinned on the device performing the action.

Discovery reads the entire Codex Pinned section independently of the recent and
archived lists. Pinned local chats appear in addition to the latest 20 local chats
per shared project. A failed pin lookup is not an empty list. A confirmed native
unpin hides the entry from Pinned, but does not remove the recorded account
choice. For chats still in navigation, `inactive_native_pins` lets clients offer
Unpin in the chat menu without listing the chat in Pinned. Pinning again in
Codex restores the entry only for accounts that kept their choice.

Existing personal Codex pins migrate independently per account when the account
can control the chat. A pinned draft becomes eligible when it acquires a native
thread. Failed migrations retain the personal pin and retry, but a completed
migration does not re-pin a thread unpinned outside Spool. Pins from the previous
shared projection have no reliable account attribution: they remain in Codex
and only appear in Spool after an account explicitly pins the chat. Servers need
a Codex version supporting native thread sections for native edits. The 1,000-pin
limit applies to adding personal pins, not native pins; removing a pin is allowed
even when the saved list exceeds that limit.

`GET /api/navigation` and the WebSocket `navigation` event include a `sidebar`
snapshot. Updates use the authenticated, CSRF-protected
`POST /api/sidebar-preferences` endpoint with one operation:

```json
{"chat_id":"chat-id","pinned":true}
```

After native success, the server updates the sidebar revision if its contents
changed and invalidates navigation. Repeating a pin leaves its position intact.
If Codex confirms an update but SQLite cannot save the sidebar, the response
reports partial success. For a native pin, Spool saves the account's intent
before sending the request. Navigation or background discovery can reconcile
it without repeating the move, including after a restart or a lost response.
If a complete listing does not contain the thread, an unconfirmed explicit pin
must be requested again. For a last-account unpin, a Codex error leaves the
account's choice in place so the user can retry. Connected devices receive
their authorized snapshot through the existing workspace stream. When the stream is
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
older server reports revision zero). The server merges accessible legacy pins
without replacing existing account records or replaying synchronized threads. Once
an account imports pins or explicitly edits its sidebar, another device's old
cache cannot overwrite it. Clients retain genuine legacy candidates separately
from observed native pins. LocalStorage belonging to an inaccessible Desktop
origin cannot be migrated automatically. Device caches do not constitute a
durable offline operation queue.
