(async () => {
  const report = {}, errors = [], messages = [];
  window.addEventListener("error", e => errors.push(e.error?.stack || e.message));
  window.addEventListener("unhandledrejection", e => errors.push(String(e.reason)));
  const nativeFetch = window.fetch;
  window.fetch = async (...args) => {
    if (/\/api\/chats\/[^/]+\/messages(?:\?|$)/.test(String(args[0])) && args[1]?.method === "POST")
      messages.push(JSON.parse(args[1].body).message);
    return nativeFetch(...args);
  };
  const pause = ms => new Promise(resolve => setTimeout(resolve, ms));
  const wait = async (check, label) => {
    for (let i = 0; i < 150; i++) { if (check()) return; await pause(30); }
    throw Error("Timed out: " + label);
  };
  const assert = (value, label) => { if (!value) throw Error(label); };
  const input = () => document.querySelector("#chat-message");
  const options = () => [...document.querySelectorAll(".slash-command-menu [role=option]")];
  const type = async text => {
    input().focus();
    Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, "value").set.call(input(), text);
    input().dispatchEvent(new Event("input", {bubbles: true}));
    await pause(80);
  };
  const key = key => input().dispatchEvent(new KeyboardEvent("keydown", {key, bubbles: true}));
  try {
    assert((await fetch("/smoke/viewport")).ok, "viewport setup");
    await wait(() => innerWidth === window.smokeWidth && input() && !input().disabled && document.querySelector(".permission-summary:not(:disabled)"), "composer ready");
    await type("/");
    await wait(() => options().some(row => row.dataset.command === "wiki"), "Wiki root");
    const root = options().find(row => row.dataset.command === "wiki");
    const skill = document.querySelector(".slash-command-group");
    assert(!skill || !!(root.compareDocumentPosition(skill) & Node.DOCUMENT_POSITION_FOLLOWING), "Wiki above Skills");
    assert(root.querySelector(".lucide-book-open") && root.querySelector(".lucide-chevron-right"), "Wiki icon and submenu indicator");
    assert((await fetch("/smoke/capture?scene=root")).ok, "root screenshot");
    root.click(); await pause(80);
    const expected = ["wiki create", "wiki update", "wiki revise", "wiki regenerate", "wiki ask", "wiki assess"];
    assert(options().map(row => row.dataset.command).join() === expected.join(), "six ordered Wiki actions");
    const labels = window.smokeLocale === "zh-CN" ? ["创建 Wiki", "更新 Wiki", "修订 Wiki", "重新生成", "询问 Wiki", "评估变更"] : ["Create Wiki", "Update Wiki", "Revise Wiki", "Regenerate Wiki", "Ask Wiki", "Assess changes"];
    assert(options().map(row => row.querySelector("strong").textContent).join() === labels.join(), "translated actions");
    const notice = options().find(row => row.dataset.command === "wiki revise").querySelector("small");
    assert(notice.textContent === (window.smokeLocale === "zh-CN" ? "修订结果和摘要对项目成员可见" : "Revision results and summaries are visible to project members"), "revision states who can read the published results");
    assert(notice.scrollWidth <= notice.clientWidth + 1, "revision publication notice is not clipped");
    assert(!document.querySelector(".slash-command-group"), "Wiki submenu outside Skills");
    const bounds = document.querySelector(".slash-command-menu").getBoundingClientRect();
    assert(bounds.left >= 0 && bounds.right <= innerWidth + 1 && bounds.top >= 0 && bounds.bottom <= innerHeight && document.documentElement.scrollWidth <= innerWidth + 1, "menu fits viewport");
    assert((await fetch("/smoke/capture")).ok, "submenu screenshot");
    key("ArrowDown"); await pause(30); key("Tab"); await pause(50);
    assert(input().value === "/wiki update " && !document.querySelector(".slash-command-menu") && !messages.length, "selection fills draft without sending");
    await type("/wi"); key("ArrowRight"); await pause(50);
    assert(input().value === "/wiki " && options().length === 6, "right arrow opens Wiki");
    key("ArrowLeft"); await pause(50);
    assert(input().value === "/" && options().some(row => row.dataset.command === "wiki"), "left arrow returns");
    await type("/wiki ");
    document.querySelector('.slash-command-menu button:not([role="option"])').click(); await pause(50);
    assert(input().value === "/", "back button returns");
    await type("/wiki revi"); key("Tab"); await pause(50);
    assert(input().value === "/wiki revise " && !messages.length, "revision selection fills draft without sending");
    key("Enter"); await pause(80);
    assert(!messages.length && document.body.innerText.includes(window.smokeLocale === "zh-CN" ? "请输入 Wiki 的修订要求" : "Describe how to revise the Wiki"), "revision requirements required before sending");
    await type("/wiki ask "); key("Enter"); await pause(80);
    assert(!messages.length && document.body.innerText.includes(window.smokeLocale === "zh-CN" ? "请输入要询问 Wiki 的问题" : "Enter a question for Wiki"), "question required before sending");
    const question = "/Wiki ask How do project permissions work?";
    await type(question); key("Enter");
    await wait(() => document.querySelector(".turn")?.textContent.includes("Hello world"), "Wiki response");
    assert(messages.length === 1 && messages[0] === question, "original command sent through message endpoint");
    assert(!document.querySelector(".turn").textContent.includes("Business Wiki Generator"), "injected instructions hidden from conversation display");
    assert(!errors.length, "no browser errors: " + errors.join("\n"));
    report.complete = true;
  } catch (error) { report.error = String(error); report.body = document.body.innerText.slice(-2500); report.errors = errors; }
  await fetch("/smoke/report", {method: "POST", body: JSON.stringify(report)});
})();
