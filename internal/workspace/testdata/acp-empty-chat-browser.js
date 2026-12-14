const report = { errors: [] };
window.addEventListener("error", event => report.errors.push(String(event.error || event.message)));
window.addEventListener("unhandledrejection", event => report.errors.push(String(event.reason)));
async function waitFor(check, label) {
  const deadline = Date.now() + 12000;
  while (Date.now() < deadline) {
    if (check()) return;
    await new Promise(resolve => setTimeout(resolve, 25));
  }
  throw new Error("Timed out: " + label);
}
async function request(path, body, csrf) {
  const response = await fetch("/api" + path, {
    ...(body !== undefined && { method: "POST", body: JSON.stringify(body) }),
    headers: { "X-Spool-Client-Capabilities": "agent-profiles-v1", "Content-Type": "application/json", ...(csrf && { "X-CSRF-Token": csrf }) },
  });
  if (!response.ok) throw new Error(path + ": " + response.status + " " + await response.text());
  return response.json();
}
async function run() {
  try {
    const params = new URLSearchParams(location.search);
    const id = params.get("chat");
    if (!id) {
      const me = await request("/me");
      const created = await request("/chats", { project_id: window.smokeSource.project, backend: "acp:antigravity" }, me.csrf);
      await request("/chats/" + created.id + "/agent", {}, me.csrf);
      // 下一次加载通过真正的导航／HTTP／SSE 打开这个准备后的空会话。
      location.assign("/?chat=" + encodeURIComponent(created.id));
      return;
    }
    const chat = await request("/chats/" + id + "?tool_details=lazy");
    if (!Array.isArray(chat.turns) || chat.turns.length || !Array.isArray(chat.transcript?.parts) || chat.transcript.parts.length || chat.native_history?.status !== "complete")
      throw new Error("Invalid prepared empty native history");
    const navigation = await request("/navigation");
    if (navigation.chats.length !== 1 || navigation.chats[0].id !== id || navigation.chats[0].local_session)
      throw new Error("Duplicate or missing prepared navigation entry");
    await waitFor(() => document.querySelector("#chat-message") && !document.querySelector("#chat-message").disabled, "empty composer ready");
    // Project 与 Recent 可各展示同一聊天；只检查项目内唯一入口，不能把两个分组当成两份会话。
    const projectChats = () => document.getElementById("project-chats-" + window.smokeSource.project);
    await waitFor(() => projectChats()?.querySelectorAll(".nav-chat").length === 1, "one project navigation entry");
    // 已选中入口与欢迎状态同时出现，证明 React 已接受该聊天快照，而不是初始草稿先渲染。
    await waitFor(() => projectChats()?.querySelector('.nav-chat-open[aria-current="page"]') &&
      document.querySelector(".chat-title-trigger strong")?.textContent === chat.title &&
      document.querySelector(".welcome"), "prepared chat snapshot rendered");
    if (document.querySelectorAll(".turn").length || document.body.textContent.includes("Try again to restore the workspace.") || document.querySelector(".application-error") || report.errors.length)
      throw new Error("Workspace failed to render prepared empty chat");
    report.complete = true;
  } catch (error) {
    report.error = String(error?.stack || error);
    report.alerts = [...document.querySelectorAll('[role="alert"]')].map(element => element.textContent);
    report.view = { width: innerWidth, navigation: document.querySelectorAll(".nav-chat").length,
      current: document.querySelectorAll('.nav-chat-open[aria-current="page"]').length,
      title: document.querySelector(".chat-title-trigger strong")?.textContent,
      welcome: !!document.querySelector(".welcome"),
      loading: [...document.querySelectorAll(".history-error")].map(element => element.textContent) };
  }
  await fetch("/smoke/report", { method: "POST", body: JSON.stringify(report) });
}
run();
