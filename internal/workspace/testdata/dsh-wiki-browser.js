const report = { errors: [] };
window.addEventListener("error", event => report.errors.push(String(event.error || event.message)));
window.addEventListener("unhandledrejection", event => report.errors.push(String(event.reason)));
const button = label => document.querySelector(`dialog[open] button[aria-label="${label}"]`);
const editor = () => document.querySelector('dialog[open] textarea[aria-label="Ask a question"]');
async function waitFor(check, label) {
  const deadline = Date.now() + 12000;
  while (Date.now() < deadline) {
    if (check()) return;
    await new Promise(resolve => setTimeout(resolve, 25));
  }
  throw new Error("Timed out: " + label);
}
function fill(text) {
  Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, "value").set.call(editor(), text);
  editor().dispatchEvent(new Event("input", { bubbles: true }));
}
async function chat() {
  const query = new URLSearchParams(location.search);
  const response = await fetch(`/api/project-plugins/${query.get("project")}/wiki/conversations/${query.get("conversation")}?account=${query.get("account")}`, {
    headers: { "X-Spool-Client-Capabilities": "agent-profiles-v1, dsh-native-v1" },
  });
  if (!response.ok) throw new Error("Wiki chat: " + response.status + " " + await response.text());
  return response.json();
}
async function waitForChat(check, label) {
  const deadline = Date.now() + 12000;
  while (Date.now() < deadline) {
    const value = await chat();
    if (check(value)) return value;
    await new Promise(resolve => setTimeout(resolve, 25));
  }
  throw new Error("Timed out: " + label);
}
async function action(name) {
  const response = await fetch("/smoke/" + name, { method: "POST" });
  if (!response.ok) throw new Error("Fixture action: " + response.status);
}
async function run() {
  try {
    await waitFor(() => editor() && !editor().disabled, "Wiki question editor");
    // 真实 HTTP Wiki 快照与严格 CSP 下先验证一个本地交互块，问答流程不接触它的临时值。
    const localAction = label => [...document.querySelectorAll('.wiki-article .iui-root button')].find(item => item.textContent === label);
    await waitFor(() => localAction("Wiki local 0"), "Wiki HTTP interactive block");
    localAction("Wiki local 0").click();
    await waitFor(() => localAction("Wiki local 1"), "Wiki local state commit");
    document.querySelector('.wiki-mode button[aria-label="Source"]').click();
    await waitFor(() => document.querySelector('.wiki-raw-source')?.textContent.includes('useValue("wiki-http-count", 0)'), "Wiki original source");
    if (document.querySelector('.wiki-article .iui-root')) throw new Error("Source mode executed a Wiki block");
    document.querySelector('.wiki-mode button[aria-label="Read"]').click();
    await waitFor(() => localAction("Wiki local 1"), "Wiki Read preserves local state");
    report.wikiInteractive = true;
    fill("Original Wiki question");
    await waitFor(() => button("Send message") && !button("Send message").disabled, "first send");
    button("Send message").click();
    await waitFor(() => button("Supplement current Wiki answer") && button("Stop response"), "active Wiki turn");
    // accepted 快照不代表原生会话已绑定；活动回合补充必须等待真实 runner 就绪。
    const original = await waitForChat(value => value.turns.at(-1)?.native_turn_id === "wiki-browser-turn-1" && value.agent_state?.connected === true, "first native turn started");
    fill("Supplement before recovery");
    await waitFor(() => !button("Supplement current Wiki answer").disabled, "supplement draft ready");
    button("Supplement current Wiki answer").click();
    await waitFor(() => editor().value === "" && document.body.textContent.includes("Supplement before recovery"), "supplement accepted");
    fill("Keep this draft");
    await action("recover");
    await waitFor(() => button("Supplement current Wiki answer")?.disabled && button("Queue next Wiki question")?.disabled, "recovering disables new delivery");
    if (button("Stop response").disabled || editor().value !== "Keep this draft") throw new Error("Recovering lost Stop or draft");
    const recovering = await chat();
    if (recovering.id !== original.id || recovering.turns.at(-1).id !== original.turns.at(-1).id || recovering.agent_state?.status !== "recovering") throw new Error("Recovery replaced the original chat or turn");
    await action("resume");
    await waitFor(() => document.body.textContent.includes("Recovered Wiki approval"), "new approval");
    const approve = [...document.querySelectorAll('dialog[open] button')].find(item => item.textContent.trim() === "Continue");
    if (!approve || approve.disabled) throw new Error("Missing actionable recovered approval");
    approve.click();
    await waitFor(() => document.body.textContent.includes("Wiki answer after recovery.") && button("Send message"), "final answer");
    if (editor().value !== "Keep this draft") throw new Error("Answer cleared an unsent draft");
    const answerAction = label => [...document.querySelectorAll('.wiki-question-message .iui-root button')].find(item => item.textContent === label);
    await waitFor(() => answerAction("Wiki answer local 0"), "Wiki answer interactive block");
    answerAction("Wiki answer local 0").click();
    await waitFor(() => answerAction("Wiki answer local 1"), "Wiki answer local commit");
    if (!localAction("Wiki local 1")) throw new Error("Wiki answer shared state with document scope");
    report.wikiAnswerInteractive = true;
    fill("Second Wiki question");
    await waitFor(() => button("Send message") && !button("Send message").disabled, "second send");
    button("Send message").click();
    await waitFor(() => button("Stop response") && !button("Stop response").disabled, "second active turn");
    // accepted 快照可先于 runner 启动；本流程验证活动原生回合的 Stop，不能把启动前取消当成第二次 Run。
    await waitForChat(value => value.turns.at(-1)?.native_turn_id === "wiki-browser-turn-2", "second native turn started");
    fill("Retained after Stop");
    button("Stop response").click();
    await waitFor(() => button("Send message"), "independent Stop");
    if (editor().value !== "Retained after Stop" || report.errors.length) throw new Error("Stop lost draft or browser failed");
    report.complete = true;
  } catch (error) {
    report.error = String(error?.stack || error);
    report.alerts = [...document.querySelectorAll('[role="alert"]')].map(element => element.textContent);
    try { report.chat = await chat(); } catch (snapshotError) { report.snapshotError = String(snapshotError); }
    report.text = document.body.textContent.slice(-12000);
    report.buttons = [...document.querySelectorAll('dialog[open] button')].map(item => ({ label: item.getAttribute("aria-label"), text: item.textContent, disabled: item.disabled }));
  }
  await fetch("/smoke/report", { method: "POST", body: JSON.stringify(report) });
}
run();
