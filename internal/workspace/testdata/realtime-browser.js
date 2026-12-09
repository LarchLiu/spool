const NativeWebSocket = window.WebSocket;
window.WebSocket = class extends NativeWebSocket {
  constructor(...args) {
    super(...args);
    if (new URL(args[0], location.href).pathname === "/api/events") {
      window.workspaceSocket = this;
      this.addEventListener("message", event => {
        if (JSON.parse(event.data).type === "ready") this.authenticated = true;
      });
    }
  }
};

const report = window.smokeReport = {};
async function waitFor(check, label) {
  report.stage = label;
  const deadline = Date.now() + 8000;
  while (Date.now() < deadline) {
    if (check()) return;
    await new Promise(resolve => setTimeout(resolve, 25));
  }
  throw new Error("Timed out: " + label);
}
async function action(step) {
  report.stage = step;
  const response = await fetch("/smoke/action?step=" + step);
  if (!response.ok) throw new Error(await response.text());
}
const row = title => [...document.querySelectorAll(".nav-chat")].find(
  element => element.querySelector(".nav-chat-title")?.textContent === title,
);
const message = text => [...document.querySelectorAll(".direct-message p")].some(
  element => element.textContent === text,
);

async function run() {
  try {
    // Chrome's native headless window has a minimum width; override the actual
    // viewport so this same interaction also exercises the mobile controls.
    const viewport = await fetch("/smoke/browser", {method: "POST", body: JSON.stringify([
      {method: "Emulation.setDeviceMetricsOverride", params: {
        width: window.smokeWidth, height: 900, deviceScaleFactor: 1, mobile: false,
      }},
    ])});
    if (!viewport.ok) throw new Error(await viewport.text());
    await waitFor(() => innerWidth === window.smokeWidth, "viewport ready");
    report.viewportWidth = innerWidth;
    await waitFor(() => row("Shared chat") && window.workspaceSocket?.authenticated, "authenticated workspace connected");
    report.connected = true;

    await action("message");
    await waitFor(() => document.querySelector(".direct-inbox-button .direct-unread")?.textContent === "1", "incoming message notification");
    if (innerWidth < 900) document.querySelector(".sidebar.open .sidebar-collapse")?.click();
    const online = document.querySelector(".online");
    if (!online.open) online.querySelector("summary").click();
    await waitFor(() => document.querySelector('.online-chat-person[title="Chat with bob"]'), "online sender available");
    document.querySelector('.online-chat-person[title="Chat with bob"]').click();
    await waitFor(() => message("Hello from Bob <script>not executable</script>"), "incoming message rendered");
    if (document.querySelector(".direct-message-panel script"))
      throw new Error("Message was rendered as executable HTML");
    report.received = true;

    const panel = document.querySelector(".direct-message-panel");
    const input = panel.querySelector("textarea");
    Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, "value").set.call(input, "Browser reply");
    input.dispatchEvent(new Event("input", {bubbles: true}));
    await waitFor(() => !panel.querySelector('button[type="submit"]').disabled, "reply ready");
    panel.querySelector('button[type="submit"]').click();
    await waitFor(() => message("Browser reply") && input.value === "", "reply acknowledged");
    await action("received");
    report.sent = true;

    const previous = window.workspaceSocket;
    previous.close();
    await action("rename");
    await waitFor(() => window.workspaceSocket !== previous && window.workspaceSocket.authenticated && row("Renamed after reconnect"), "reconnected workspace refreshed");
    report.reconnected = true;
    await action("after-reconnect");
    await waitFor(() => message("After reconnect"), "message received after reconnect");
    report.receivedAfterReconnect = true;

    await action("revoke");
    await waitFor(() => !row("Renamed after reconnect") && !row("Shared chat"), "revoked project removed");
    const response = await fetch("/api/chats/" + window.smokeChat);
    if (response.status !== 404) throw new Error("Revoked chat remained accessible: " + response.status);
    report.revoked = true;
    report.stage = "complete";
  } catch (error) {
    report.error = String(error);
  }
  await fetch("/smoke/report", {method: "POST", body: JSON.stringify(report)});
}
void run();
