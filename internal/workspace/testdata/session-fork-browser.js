const report = window.smokeReport = {};
const source = window.smokeSource;
async function waitFor(check, label) {
  report.stage = label;
  const deadline = Date.now() + 8000;
  while (Date.now() < deadline) {
    if (check()) return;
    await new Promise(resolve => setTimeout(resolve, 25));
  }
  throw new Error("Timed out: " + label);
}
const row = title => [...document.querySelectorAll(".nav-chat")].filter(element => element.querySelector(".nav-chat-title")?.textContent === title).at(-1);
const input = () => document.querySelector("#chat-message");
const setDraft = text => {
  Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, "value").set.call(input(), text);
  input().dispatchEvent(new Event("input", { bubbles: true }));
};
let forkID = "", forkRequests = 0;
async function browser(commands) {
  const result = await fetch("/smoke/browser", { method: "POST", body: JSON.stringify(commands) });
  if (!result.ok) throw new Error(await result.text());
}
async function run() {
  try {
    await browser([{ method: "Emulation.setDeviceMetricsOverride", params: { width: source.width, height: 900, deviceScaleFactor: 1, mobile: false } }]);
    await waitFor(() => row(source.title), "source available");
    row(source.title).querySelector(".nav-chat-open").click();
    await waitFor(() => document.querySelectorAll(".message-fork").length === 2 && input(), "reply forks ready");
    setDraft("Keep source draft");
    const button = document.querySelector(".message-fork");
    const copy = button.previousElementSibling;
    const bounds = button.getBoundingClientRect(), copyBounds = copy.getBoundingClientRect();
    if (!copy.classList.contains("message-copy") || bounds.x < copyBounds.right || bounds.width !== copyBounds.width || bounds.right > innerWidth)
      throw new Error("Fork is not aligned beside Copy");
    if (button.getAttribute("aria-label") !== "Fork from here") throw new Error("Missing fork label");
    button.scrollIntoView({ block: "center" });
    await browser([{ method: "Page.captureScreenshot", params: { format: "png" } }]);
    button.click(); button.click();
    await waitFor(() => document.querySelectorAll(".turn").length === 1 && document.querySelector(".assistant-text")?.textContent.includes("First prompt"), "fork opened through first reply");
    const created = await (await fetch("/smoke/fork")).json();
    forkID = created.id; forkRequests = created.requests;
    if (forkID === source.id || forkRequests !== 1 || input().value !== "") throw new Error("Fork reused source, repeated request or moved draft");
    const response = await fetch("/api/chats/" + forkID);
    const fork = await response.json();
    if (fork.turns.length !== 1 || fork.backend !== "claude" || fork.transcript.parts.some(part => part.text.includes("Later prompt"))) throw new Error("Later context reached fork");
    if (innerWidth < 900) document.querySelector('[aria-label="Open sidebar"]')?.click();
    await waitFor(() => row(source.title), "source navigation retained");
    row(source.title).querySelector(".nav-chat-open").click();
    await waitFor(() => document.querySelectorAll(".turn").length === 2 && input()?.value === "Keep source draft", "source history and draft preserved");
    report.complete = true;
  } catch (error) {
    report.error = String(error?.stack || error);
    report.forkRequests = forkRequests;
    report.forkID = forkID;
    report.turns = document.querySelectorAll(".turn").length;
    report.response = document.querySelector(".assistant-text")?.textContent;
    report.alert = [...document.querySelectorAll('[role="alert"]')].map(element => element.textContent);
  }
  await fetch("/smoke/report", { method: "POST", body: JSON.stringify(report) });
}
run();
