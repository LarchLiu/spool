# Chat voice messages

[简体中文](chat-voice.zh-CN.md)

Desktop chat on macOS, Windows and Linux uses the shared Web Audio recorder in
the system WebView. Web/PWA uses the same recorder; Android uses its existing
native recorder. The client encodes mono 16 kHz PCM WAV for the existing voice
message API. Recording, preview, cancellation and sending keep the same behavior.

Linux Desktop enables WebKitGTK's `enable-media-stream` setting when creating a
chat WebView. MyGo 0.10 does not enable it or expose this setting, so Spool locates
the newly created widget through public GTK APIs and configures it before loading
the page. This uses dynamically loaded libraries and does not require CGO.
The native bridge remains untrusted; microphone permission requires the configured
chat origin and its committed document to match. External native web panels have
no microphone permission handler.

Embedded previews explicitly deny microphone through their iframe `allow`
policy. Workspace and Desktop asset responses also set `Permissions-Policy` and
legacy `Feature-Policy` headers. WebKitGTK reports the top-level URL in its native
permission callback and does not consistently enforce these response headers;
keep the iframe restrictions as well as their existing sandboxes. Do not delegate
microphone to embedded pages.

If Linux recording fails, check the desktop session's default microphone and
mute state, then the distribution's WebKitGTK/GStreamer audio components. A mock
microphone test does not establish physical-device availability. In Web/PWA,
browser recording requires a secure context (HTTPS or loopback). Desktop remote
connections use local chat assets and do not record on the remote server.

Project meetings use a separate native background recorder so recording can
outlive the meeting window. The macOS meeting backend calls Objective-C system
APIs through CGO; this is why macOS development/package commands and build/release
workflows enable CGO. Linux chat recording does not need that backend.

## Validate on Linux with Box

With an authenticated Box CLI and an x86_64 Linux Box containing GTK 3,
WebKitGTK 4.1 or 4.0, Xorg with the dummy driver, xauth and D-Bus:

```sh
sh tools/run.sh chat-voice-linux-box bun tools/chat-voice-linux-box.mjs main
```

The runner cross-compiles the current native test and bundles the production
TypeScript recorder locally. On Box it creates a private display and ephemeral
WebView profile, uses WebKit's synthetic microphone, and checks non-silent WAV
data, released microphone tracks and denied iframe recording. It does not open a
physical microphone, change the existing desktop display or transfer application
data. Its temporary processes and files are cleaned up; the latest diagnostic
report is saved under `build/artifacts/chat-voice-linux-box/`.
