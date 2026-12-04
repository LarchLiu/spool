# ADB bridge

The ADB bridge attaches an Android phone that is with you to the `adb` server
on the Spool host, so agents there can install and debug apps on it. The phone
appears on the host as `127.0.0.1:<port>`; use it with `adb -s 127.0.0.1:<port>`.
Spool tries to reuse the same serial for the same share while the server is
running. Check the current serial after reconnecting or restarting the server.

The host uses its shared ADB server. Quitting Spool disconnects its shared
phones and leaves that server available to other Android tools. On macOS,
Spool launches ADB with independent process attribution, so an ADB server it
starts does not keep Spool in the Dock or trigger a background-running alert
after quitting.

An ADB server started by an older Spool version keeps its original attribution
until it exits. To clear that existing association, finish any active Android
debugging and run these commands in the macOS **Terminal app** (outside Spool
and its agents). This restarts the shared ADB server and interrupts its current
device connections:

```sh
adb kill-server
adb start-server
```

## Trust model

- A shared phone is visible to **every process of the host's OS user**,
  including every agent of every Spool user, exactly as if it were plugged in.
- Sharing needs two local decisions on the host: the host-level switch (off by
  default) and a grant for the user. Project access implies neither.
- The bridge relays bytes and holds no key. The phone authorizes the host's
  own adb key (the USB debugging prompt, or wireless pairing).
- Traffic follows the route the client uses to reach Spool, inside its HTTPS
  session. USB traffic is plain ADB inside that session.
- Turning the switch off, revoking the grant or signing out detaches the phone.

## Enable on the host

Install Android SDK Platform-Tools so `adb` is on `PATH` (or set `ANDROID_HOME`).
In the desktop app, use **Settings → Service → ADB bridge** and grant access
under **People**. With the CLI, the host switch takes effect the next time
`spool-server serve` starts:

```sh
spool-server user update --user alice --adb-bridge=true
spool-server config set --adb-bridge=true
```

## Share a phone from a computer (USB)

1. Enable USB debugging on the phone and plug it into the computer running the
   browser.
2. Open Spool in Chrome or Edge over HTTPS (or `localhost`), open the
   appearance and settings dialog, and choose **Share a phone over USB**.
3. Pick the phone and allow USB debugging on it.

Only one program can hold the phone's USB interface. If the browser cannot open
it, release the device in any local debugging tools first. Sharing ends when the
page closes; the sidebar indicates when a phone is shared. If the browser
cannot identify the same phone after a disconnect, choose the phone again.

## Share the phone running the Spool app (wireless debugging)

Requires Android 11 or later and Wi-Fi, which wireless debugging needs.

1. In Developer options, turn on **Wireless debugging**.
2. In the Spool app, open the server's Settings and choose **Share this phone**.
   Allow Spool to show ADB bridge notifications; the app does not start a share
   without them.
3. The first time, pair the phone with the host's adb: in Wireless debugging
   choose **Pair device with pairing code** and keep that dialog open. Pull down
   the notification shade, expand that server's Spool notification, and tap
   **Enter pairing code** to type and send the code inside the notification.
   This uses Android's inline reply; it must not open Spool, because leaving
   Wireless debugging closes its dialog and invalidates the code. The pairing
   notification itself does not open the app. If the phone's notification UI
   does not offer inline reply, keep Wireless debugging and Spool visible in
   split screen and enter the code in Spool's ADB bridge dialog.
   If automatic discovery fails, enter the port shown in Android's Wireless
   debugging settings, or the pairing port shown in its pairing dialog.

Pairing uses its own **ADB bridge · Pairing code** notification channel so the
input action is visible above quiet service notifications. Allow that channel
as well as **ADB bridge**. Once paired, the share returns to its quiet ongoing
notification.

You can share with several servers at once. Start sharing and pair separately
on each server; switching server tabs keeps existing shares connected. Each
server has its own ongoing notification, labeled with its name, with pairing
and stop controls for that server. These controls also work while another app
is in the foreground.

Sharing stops for a server when you stop its share, dismiss its notification
where Android allows it, disconnect or delete that server, change its configured
addresses, or sign out or change its account. All shares end if Android stops
Spool or you disable Spool's notifications or the ADB bridge notification channel.
If Android kills the app, any leftover sharing notifications are cleared when
you reopen Spool or use their controls.
Stopping a share does not remove the pairing; to forget the host, remove it
under Wireless debugging → Paired devices.
