# Web panel

Use the globe icon in the right sidebar header to switch from Project/Git to
Web. Enter an HTTP or HTTPS address and press Enter or the arrow button. Bare
hostnames default to HTTPS; loopback addresses such as `localhost:5173` default
to HTTP. The folder icon returns to Project/Git with its existing selection.
Opening a file link in chat returns to the Project preview automatically.

On Desktop, Web/PWA and Android, a normal click on an HTTP(S) link in a chat message
opens the right sidebar, switches to Web and loads that address. This includes
user messages, assistant replies, Markdown links and automatic URL links.
HTTP(S) links in Markdown file previews use the same Web panel.
Clicking the same link again navigates again. Ctrl/Cmd-click, middle-click and
the address bar's **Open in Browser** action retain explicit external browsing.
Local file links keep opening Project previews; other schemes such as `mailto:`
keep their existing handlers.

Switching panels or collapsing the sidebar keeps the page mounted. Desktop
and Android can refresh the current page. Addresses and pages stay in the
current app session and are not synchronized or saved to the server.
Addresses refer to the client computer, so `localhost` is not a remote Spool host.
Use the **Close web page** (×) button beside the address to release the current
page and clear the address. The Web panel stays open for another address;
switching to Project or collapsing the sidebar continues to preserve the page.

Desktop uses an independent system WebView inside the sidebar. Websites load as
top-level pages, so sites that refuse iframe embedding can still display. Each
server tab's Web panel has an ephemeral browsing session, separate from Spool's
login cookies and other server tabs. Websites can use their own cookies and
storage, but cannot call Spool's native APIs. Camera/microphone permissions and
downloads are denied. Only user-triggered popups from the visible panel open the
system browser. The address bar and external link follow committed navigation,
including changes within the same page. Refresh retries the failed address if
the most recent load failed. The website hides while a modal, a menu backdrop,
or an overlapping menu is open, and when switching to Project or settings. Native
changes require restarting `spool dev` or rebuilding the desktop app.

Web/PWA uses an opaque iframe sandbox with scripts and forms, without access to
Spool's page. Some websites reject framing, require storage or cookies unavailable
in this sandbox, or use HTTP that an HTTPS browser blocks. Use **Open in Browser**
at the right end of the address bar for those sites. The address bar shows the
submitted address, which is also what the external link opens. Because Spool
cannot read or refresh the sandboxed iframe's current page, there is no refresh
button on Web/PWA. Press Enter or the arrow button to reopen the address shown
in the panel. Spool does not proxy sites or remove their security headers.

The workspace's Content Security Policy explicitly allows HTTP(S) frames. Its
script, API and form policies remain restricted to Spool. Reverse proxies adding
another Content Security Policy must also allow those frame sources; multiple
policies are enforced together. A backend restart is required after changing
the server policy, followed by reloading the client page.

Android uses the system WebView inside its native full-screen sidebar. Submitting
an address or clicking a chat or file-preview web link loads the website in Spool; the address
bar's rightmost icon opens the current page in the system browser. The address
bar follows page navigation and redirects. Android Back navigates website
history first, then closes the sidebar. Switching Project/Web or closing and
reopening the sidebar retains the same page. Backgrounding pauses the WebView;
replacing the file session, clearing the workspace or destroying the Activity
releases it.

Android websites use the device's network directly, without the authenticated Go
API transport, workspace cookies, request headers or JavaScript interfaces.
JavaScript and DOM storage are enabled; website cookies/storage use the app's
WebView store, separate from Spool's Go login. File/content access, file uploads,
camera/microphone and location permissions are denied. TLS errors are rejected.
The app permits HTTP for user-selected websites; the Go workspace origin policy
still requires HTTPS. The browser engine is supplied by Android and is not
included in the APK. Project files, chat and the remaining interface stay native.
