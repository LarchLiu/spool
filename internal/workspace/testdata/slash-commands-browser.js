(async () => {
  const report = {};
  const requests = [];
  const submitted = [];
  const errors = [];
  if (!window.smokeLibrary) {
    let released = false;
    const pending = [];
    window.WebSocket = class extends WebSocket {
      set onmessage(handler) {
        super.onmessage = event => {
          if (!released && JSON.parse(event.data).type === "agents")
            pending.push(() => handler.call(this, event));
          else handler.call(this, event);
        };
      }
    };
    window.smokeReleaseAgents = () => {
      released = true;
      for (const deliver of pending.splice(0)) deliver();
    };
  }
  window.addEventListener("error", event => errors.push(event.error?.stack || event.message));
  window.addEventListener("unhandledrejection", event => errors.push(String(event.reason)));
  const nativeFetch = window.fetch;
  window.fetch = async (...args) => {
    const chatPost = /\/api\/chats(?:\?|\/|$)/.test(String(args[0])) && args[1]?.method === "POST";
    // Count submission attempts before awaiting their responses: a slow initial
    // message response must not look like a later slash-command submission.
    if (chatPost) submitted.push(String(args[0]));
    const response = await nativeFetch(...args);
    if (chatPost) {
      const value = await response.clone().json().catch(() => ({}));
      requests.push({ url: String(args[0]), status: response.status, id: value.id, turns: value.turns?.length, error: value.error });
    }
    return response;
  };
  const pause = ms => new Promise(resolve => setTimeout(resolve, ms));
  const wait = async (check, label) => {
    for (let i = 0; i < 200; i++) { if (check()) return; await pause(30); }
    throw new Error("Timed out: " + label);
  };
  const input = () => document.querySelector("#chat-message");
  const options = () => [...document.querySelectorAll(".slash-command-menu [role=option]")];
  const type = async text => {
    input().focus();
    Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, "value").set.call(input(), text);
    input().dispatchEvent(new Event("input", { bubbles: true }));
    await pause(80);
  };
  const key = value => input().dispatchEvent(new KeyboardEvent("keydown", { key: value, bubbles: true }));
  const has = text => options().some(item => {
    const title = item.querySelector("strong").textContent.trim();
    return text.startsWith("/") ? item.dataset.command === text.slice(1) : title.startsWith(text);
  });
  const checkPresentation = reviewName => {
    const review = options().find(item => item.dataset.command === reviewName);
    const goal = options().find(item => item.dataset.command === "goal");
    return review?.querySelector("strong")?.textContent === "Code review" &&
      review?.textContent.includes("Review uncommitted changes or compare against a branch") &&
      !review?.querySelector(".lucide-chevron-right") &&
      goal?.querySelector("strong")?.textContent === "Goal" &&
      goal?.textContent.includes("Set a goal to keep pursuing");
  };
  const switchAgent = async name => {
    await wait(() => document.querySelector(".picker-summary:not(:disabled)"), "model picker ready");
    document.querySelector(".picker-summary").click();
    await wait(() => document.querySelector(`.model-popover [role=group][aria-label="${name}"] button`), name);
    document.querySelector(`.model-popover [role=group][aria-label="${name}"] button`).click();
    document.body.dispatchEvent(new PointerEvent("pointerdown", { bubbles: true }));
    await wait(() => !document.querySelector(".model-popover"), "picker dismissed");
  };
  const checkSubagents = async backend => {
    await type("subagent-live wait-progress");
    await wait(() => document.querySelector(".send:not(:disabled)"), "subagent submission");
    key("Enter");
    await wait(() => document.querySelectorAll(".tool-task-running").length === 2 && document.querySelector(".turn:last-child")?.textContent.includes("Main report"), backend + " parallel tasks after main reply");
    await wait(() => [...document.querySelectorAll(".tool-task-running")].every(task => task.textContent.includes("Checking child files")), backend + " task summaries");
    const chatID = requests.filter(request => request.id && request.url.includes("/messages")).at(-1)?.id;
    const snapshot = await (await fetch("/api/chats/" + chatID)).json();
    const tasks = snapshot.transcript.parts.filter(part => part.tool?.kind === "task");
    if (snapshot.status !== "running" || tasks.length !== 2 || tasks.some(part => part.tool.status !== "running" || !part.tool.task?.id)) throw Error("Refresh snapshot lost child tasks");
    if (document.documentElement.scrollWidth > innerWidth + 1) throw Error("Child tasks overflow the viewport");
    if (!(await fetch("/smoke/capture?agent=" + backend + "-subagents")).ok) throw Error("Subagent screenshot failed");
    await wait(() => document.querySelector(".picker-summary:not(:disabled)"), backend + " tasks finished");
    report[backend + "Subagents"] = true;
  };
  const checkLibrary = async () => {
    const fixture = window.smokeLibrary;
    const stageKey = "spool.slash-library-browser." + fixture.chatID;
    const saved = JSON.parse(sessionStorage.getItem(stageKey) || "null");
    const require = (value, label) => { if (!value) throw Error(label); };
    const menu = () => document.querySelector('[role="listbox"][aria-label="MCPs"]');
    const group = () => document.querySelector('[role="group"][aria-label="MCPs"]');
    const item = id => options().find(option => option.dataset.command === "library-mcp:" + id);
    const selected = id => item(id)?.getAttribute("aria-selected") === "true";
    const chip = name => group()?.querySelector('[aria-label="Remove ' + name + '"]');
    const snapshot = async id => {
      const response = await fetch("/api/chats/" + (id || fixture.chatID));
      require(response.ok, "Library chat snapshot failed");
      return response.json();
    };
    const noTurns = async () => require(!(await snapshot()).turns.length && !document.querySelector(".turn"), "MCP selection created a turn");
    const open = async () => {
      await wait(() => group()?.querySelector('button[aria-label="Select MCPs for this chat"]:not(:disabled)'), "MCP status entry ready");
      group().querySelector('[aria-label="Select MCPs for this chat"]').click();
      await wait(() => menu() && item(fixture.defaultID) && item(fixture.extraID), "MCP submenu");
    };
    const toggle = async (id, value) => {
      await wait(() => item(id) && !item(id).disabled, "MCP choice ready");
      item(id).click();
      await wait(() => menu() && selected(id) === value && !item(id).disabled, "MCP choice saved");
    };
    const done = async () => {
      [...menu().querySelectorAll("button")].find(button => button.textContent === "Done").click();
      await wait(() => !menu(), "MCP submenu closed");
    };
    const restore = async () => {
      [...menu().querySelectorAll("button")].find(button => button.textContent === "Restore project defaults").click();
      await wait(() => menu() && selected(fixture.defaultID) && !selected(fixture.extraID) && !item(fixture.defaultID).disabled, "project defaults restored");
      require((await snapshot()).library_mcp_selection === null, "Restore did not return to inheritance");
    };
    const switchChat = async (name, expectedChip) => {
      document.querySelector('[aria-label="Open sidebar"]')?.click();
      await wait(() => [...document.querySelectorAll(".nav-chat-open")].some(button => button.textContent.includes(name)), "Library chat in sidebar");
      [...document.querySelectorAll(".nav-chat-open")].find(button => button.textContent.includes(name)).click();
      await wait(() => input() && !input().disabled && chip(expectedChip) && !menu(), "independent Library chat loaded");
    };
    if (!saved) {
      await wait(() => chip("Project tools") && !chip("Library tools"), "inherited project MCP chip");
      require((await snapshot()).library_mcp_selection === null, "Initial chat did not inherit project defaults");
      await type("/");
      await wait(() => has("/mcps") && has("/library:" + fixture.skillID), "Library slash entries");
      const nativeSkill = options().find(option => option.dataset.command.startsWith("skill:mcps:"));
      require(nativeSkill?.querySelector("strong").textContent === "mcps", "Native mcps Skill was hidden by the local MCP command");
      const nativeToken = nativeSkill.dataset.command;
      nativeSkill.click();
      await pause(50);
      report.libraryNativeMCPSkill = input().value === "/" + nativeToken + " " && !menu() && !submitted.length;
      await type("/");
      await wait(() => has("/mcps") && has("/library:" + fixture.skillID), "Library commands after native Skill selection");
      const skill = options().find(option => option.dataset.command === "library:" + fixture.skillID);
      report.librarySkillPresentation = skill.querySelector("strong").textContent === fixture.skillName &&
        skill.querySelector(".slash-command-source")?.textContent.trim() === "Library" &&
        !skill.textContent.includes(fixture.skillID) && document.querySelector(".slash-command-group")?.textContent === "Skills";
      options().find(option => option.dataset.command === "mcps").click();
      await wait(() => menu() && selected(fixture.defaultID) && !selected(fixture.extraID), "project default checked in slash MCP submenu");
      report.libraryDefaults = menu().getAttribute("aria-multiselectable") === "true";
      if (!options().some(option => option.dataset.active === "true" && option.getAttribute("aria-selected") === "false")) {
        key("ArrowDown"); await pause(40);
      }
      require(options().some(option => option.dataset.active === "true" && option.getAttribute("aria-selected") === "false") && selected(fixture.defaultID), "Active highlight changed persistent checked state");
      menu().querySelector('[aria-label="Back"]').click();
      await wait(() => !menu() && has("/mcps"), "MCP Back restored root commands");
      await type("Keep this normal draft");
      await open();
      await toggle(fixture.defaultID, false);
      require(input().value === "Keep this normal draft", "MCP deselection changed normal draft");
      let state = await snapshot();
      report.libraryEmpty = Array.isArray(state.library_mcp_selection?.ids) && state.library_mcp_selection.ids.length === 0 && !chip("Project tools");
      await toggle(fixture.extraID, true);
      report.libraryMultiSelect = !selected(fixture.defaultID) && selected(fixture.extraID) && !!menu();
      await done();
      await wait(() => chip("Library tools") && !chip("Library tools").disabled, "new Library MCP chip");
      chip("Library tools").click();
      await wait(() => !chip("Library tools") && !group().querySelector("button:disabled"), "chip removal saved");
      state = await snapshot();
      require(Array.isArray(state.library_mcp_selection?.ids) && !state.library_mcp_selection.ids.length, "Removing last MCP lost explicit empty selection");
      await open(); await restore();
      report.libraryRestore = true;
      await toggle(fixture.defaultID, false); await toggle(fixture.extraID, true); await done();
      report.libraryDraftPreserved = input().value === "Keep this normal draft";
      await noTurns();
      await switchChat("Library other chat", "Project tools");
      require(!chip("Library tools") && (await snapshot(fixture.otherChatID)).library_mcp_selection === null, "Selection leaked into another chat");
      await switchChat("Library primary chat", "Library tools");
      require(!chip("Project tools"), "Returning to chat lost its override");
      report.libraryChatIsolation = true;
      require(submitted.length === 0 && !errors.length, "MCP-only changes submitted a message or caused browser errors");
      sessionStorage.setItem(stageKey, JSON.stringify({ report }));
      location.reload();
      return false;
    }
    Object.assign(report, saved.report);
    sessionStorage.removeItem(stageKey);
    await wait(() => chip("Library tools") && !chip("Project tools"), "MCP override after real reload");
    const persisted = await snapshot();
    report.libraryRefresh = persisted.library_mcp_selection?.ids.join(",") === fixture.extraID;
    await noTurns();
    await open(); await restore();
    const rect = menu().getBoundingClientRect();
    report.libraryBounds = rect.left >= 0 && rect.right <= innerWidth && rect.top >= 0 && rect.bottom <= innerHeight && document.documentElement.scrollWidth <= innerWidth + 1;
    require((await fetch("/smoke/capture?agent=library-mcps")).ok, "Library MCP screenshot failed");
    await done();
    await type("/" + fixture.skillName);
    await wait(() => options().some(option => option.dataset.command === "library:" + fixture.skillID), "Library Skill display-name search");
    options().find(option => option.dataset.command === "library:" + fixture.skillID).click();
    await pause(50);
    report.librarySkillSelection = input().value === "/library:" + fixture.skillID + " " && !document.querySelector(".slash-command-menu") && !document.querySelector(".turn") && submitted.length === 0;
    await type(input().value + "Library browser execution");
    await wait(() => document.querySelector(".send:not(:disabled)"), "Library Skill submission ready");
    key("Enter");
    await wait(() => document.querySelector(".turn") && document.querySelector(".picker-summary:disabled"), "Library Skill turn running");
    await type("/");
    await wait(() => has("/mcps") && !has("/plan") && !has("/library:" + fixture.skillID), "running chat only exposes MCP client command");
    await type("/plan ");
    const before = submitted.length;
    key("Enter"); await pause(100);
    const running = await snapshot();
    report.libraryNoQueuedSlash = before === 1 && submitted.length === before && running.turns.length === 1 && !running.queued_messages?.length;
    await type("Keep this running draft");
    await open(); await toggle(fixture.extraID, true);
    const changed = await snapshot();
    report.libraryRunningSelection = changed.status === "running" && changed.turns.length === 1 && selected(fixture.defaultID) && selected(fixture.extraID) && input().value === "Keep this running draft";
    await done();
    require((await fetch("/smoke/release")).ok, "mock native turn release failed");
    await wait(() => document.querySelector(".turn")?.textContent.includes("Hello world") && document.querySelector(".picker-summary:not(:disabled)"), "Library Skill native mock response");
    report.librarySkillExecution = true;
    const final = await snapshot();
    report.libraryNoExtraTurns = final.turns.length === 1 && submitted.length === 1 && submitted[0].includes("/messages") && !final.queued_messages?.length;

    // 只阻塞创建请求，不新增模型回合；创建期间草稿 MCP 选择必须冻结。
    const newChat = document.querySelector('button[aria-label^="New chat in "]');
    require(newChat, "New chat entry missing");
    newChat.click();
    await wait(() => chip("Project tools") && !document.querySelector(".turn") && !input().disabled, "new Library draft ready");
    await open(); await toggle(fixture.extraID, true); await done();
    await type("Creation in flight");
    await wait(() => document.querySelector(".send:not(:disabled)"), "new chat submission ready");
    let releaseCreation, pendingCreation;
    const originalFetch = window.fetch;
    window.fetch = async (...args) => {
      if (/\/api\/chats(?:\?|$)/.test(String(args[0])) && args[1]?.method === "POST") {
        pendingCreation = JSON.parse(args[1].body);
        await new Promise(resolve => { releaseCreation = resolve; });
        return new Response(JSON.stringify({ error: "Fixture canceled draft creation" }), { status: 409, headers: { "Content-Type": "application/json" } });
      }
      return originalFetch(...args);
    };
    try {
      key("Enter");
      await wait(() => pendingCreation && group()?.querySelector('[aria-label="Select MCPs for this chat"]').disabled, "creation request pending");
      require(pendingCreation.library_mcp_ids.includes(fixture.extraID), "creation request lost draft selection");
      require(chip("Library tools")?.disabled && chip("Project tools")?.disabled, "MCP removal remained enabled during draft creation");
      chip("Library tools").click();
      await pause(50);
      report.libraryDraftCreationFrozen = !!chip("Library tools") && chip("Library tools").disabled;
    } finally {
      releaseCreation?.();
      window.fetch = originalFetch;
    }
    await wait(() => document.querySelector(".send:not(:disabled)"), "canceled creation recovered");
    return true;
  };
  try {
    if (!(await fetch("/smoke/viewport")).ok) throw Error("viewport setup failed");
    await wait(() => innerWidth === window.smokeWidth, "viewport width");
    if (!window.smokeLibrary) {
      await wait(() => input()?.placeholder === "Message Claude" && document.querySelector(".heading-copy.has-agent"), "deep-linked Claude chat before agent discovery");
      if (!(await fetch("/smoke/agents")).ok) throw Error("agent catalog release failed");
      window.smokeReleaseAgents();
    }
    await wait(() => input() && !input().disabled && document.querySelector(".permission-summary:not(:disabled)"), "composer");
    if (window.smokeLibrary) {
      if (!await checkLibrary()) return;
      report.noBrowserErrors = errors.length === 0;
      report.complete = true;
      await fetch("/smoke/report", { method: "POST", body: JSON.stringify(report) });
      return;
    }
    await type("/");
    await wait(() => has("/code-review") && has("/project:check"), "Claude catalog");
    report.cachedCatalog = !has("/context") && !has("/model") && !has("/compact") && !has("/simplify");
    report.claudeList = options().map(item => item.dataset.command).filter(name => name !== "wiki").join(",") === "code-review,deep-research,goal,loop,plan,project:check" && document.querySelector(".slash-command-group")?.textContent === "Skills" && options().find(item => item.dataset.command === "project:check")?.textContent.includes("Project");
    report.claudePresentation = checkPresentation("code-review");
    if (!(await fetch("/smoke/capture?agent=claude")).ok) throw Error("Claude screenshot failed");
    options().find(item => item.dataset.command === "code-review").click(); await pause(40);
    report.claudeReviewSelection = input().value === "/code-review ";
    await type("/");
    key("ArrowDown"); await pause(50);
    const active = document.querySelector(".slash-command-menu [aria-selected=true]");
    const name = "/" + active.dataset.command;
    key("Tab"); await pause(50);
    report.keyboard = input().value === name + " " && !document.querySelector(".slash-command-menu");
    await type("/");
    key("Escape"); await pause(40);
    if (document.querySelector(".slash-command-menu")) throw Error("Escape did not dismiss commands");
    await switchAgent("Codex");
    await type("/");
    await wait(() => has("/review") && !has("/context"), "Codex catalog switched");
    report.agentSwitch = true;
    report.codexPresentation = checkPresentation("review");
    await wait(() => has("Inspect project") && has("Documentation"), "native skills loaded");
    const names = options().map(item => item.dataset.command).filter(name => name !== "wiki");
    report.skillList = names.slice(0, 3).join(",") === "review,goal,plan" && names.length === 10 && document.querySelector(".slash-command-group")?.textContent === "Skills" && options().some(item => item.textContent.includes("Project")) && options().some(item => item.textContent.includes("Personal"));
    const rect = document.querySelector(".slash-command-menu").getBoundingClientRect();
    report.bounds = rect.left >= 0 && rect.right <= innerWidth && rect.top >= 0 && rect.bottom <= innerHeight && rect.height <= innerHeight * .5 + 1;
    if (!(await fetch("/smoke/capture")).ok) throw Error("screenshot failed");
    options().find(item => item.dataset.command === "review").click(); await pause(40);
    report.codexReviewSelection = input().value === "/review ";
    await type("/Inspect");
    await wait(() => options()[0]?.dataset.command === "inspect" && has("Inspect project"), "skill display name search");
    options()[0].click(); await pause(60);
    report.skillSelection = input().value === "/inspect " && !document.querySelector(".slash-command-menu");
    await switchAgent("Claude");
    await type("/");
    await wait(() => has("/code-review") && !has("/review") && !has("Inspect project"), "Claude catalog restored");
    await type("/plan ");
    await wait(() => document.querySelector(".send:not(:disabled)"), "permissions ready");
    key("Enter");
    await wait(() => document.querySelector(".goal-command-notice")?.textContent.includes("Plan mode enabled."), "native plan executed");
    report.nativeExecution = input().value === "";
    await wait(() => document.querySelector(".permission-summary")?.getAttribute("aria-label")?.includes("Plan") && input().value === "", "plan permissions synced");
    report.settingsSynced = true;
    report.noTurns = !document.querySelector(".turn");
    // A command can create the provider session for a previously local draft.
    const sidebarButton = document.querySelector('[aria-label="Open sidebar"]');
    sidebarButton?.click();
    await wait(() => document.querySelector(".project-new"), "new chat button");
    document.querySelector(".project-new").click();
    await wait(() => input() && !input().disabled && !document.querySelector(".goal-command-notice"), "new draft");
    await type("/plan ");
    await wait(() => document.querySelector(".send:not(:disabled)"), "new draft permissions");
    key("Enter");
    await wait(() => document.querySelector(".goal-command-notice")?.textContent.includes("Plan mode enabled.") && input().value === "", "command from new draft");
    report.draftExecution = true;
    await type("/project:check");
    await wait(() => options()[0]?.dataset.command === "project:check", "Claude skill search");
    options()[0].click(); await pause(40);
    report.claudeSkillSelection = input().value === "/project:check ";
    await type(input().value + "Check Claude browser selection");
    await wait(() => document.querySelector(".send:not(:disabled)"), "Claude skill submission ready");
    key("Enter");
    await wait(() => document.querySelector(".turn")?.textContent.includes("Hello world"), "native Claude skill response");
    await wait(() => document.querySelector(".picker-summary:not(:disabled)"), "Claude skill turn completed");
    report.claudeSkillExecution = input().value === "";
    await type("/code-review wait-progress");
    await wait(() => document.querySelector(".send:not(:disabled)"), "Claude review ready");
    key("Enter");
    const reviewTurn = () => [...document.querySelectorAll(".turn")].find(turn => turn.textContent.includes("/code-review wait-progress"));
    const runningReview = () => [...reviewTurn()?.querySelectorAll(".tool-task-running") || []]
      .find(card => card.querySelector(".tool-activity-item-summary")?.title === "/code-review");
    await wait(() => runningReview(), "foreground review running progress");
    runningReview().querySelector(".tool-activity-item-summary").click();
    await wait(() => runningReview()?.querySelector(".tool-task-steps")?.textContent.includes("grammar.go") &&
      !reviewTurn()?.textContent.includes("Hello world"), "native review tool step while the task is running");
    report.claudeReviewProgress = true;
    if (!(await fetch("/smoke/capture?agent=claude-review-progress")).ok) throw Error("review progress screenshot failed");
    await wait(() => document.querySelector(".picker-summary:not(:disabled)"), "Claude review finished");
    const completedReview = reviewTurn();
    report.claudeReviewReport = completedReview?.textContent.includes("Hello world") && !completedReview.textContent.includes("PRIVATE") && (completedReview.textContent.match(/Hello world/g) || []).length === 1;
    await checkSubagents("claude");
    document.querySelector('[aria-label="Open sidebar"]')?.click();
    await wait(() => document.querySelector(".project-new"), "Codex new chat button");
    document.querySelector(".project-new").click();
    await wait(() => input() && !input().disabled && !document.querySelector(".goal-command-notice") && !document.querySelector(".turn"), "Codex new draft");
    await switchAgent("Codex");
    await type("/plan ");
    await wait(() => document.querySelector(".send:not(:disabled)"), "Codex plan ready");
    key("Enter");
    await wait(() => document.querySelector(".goal-command-notice")?.textContent.includes("Plan mode enabled.") && input().value === "", "native plan from new draft");
    await type("/Inspect");
    await wait(() => options()[0]?.dataset.command === "inspect" && has("Inspect project"), "Codex draft skill");
    key("Tab"); await pause(40);
    if (input().value !== "/inspect ") throw Error("keyboard skill selection failed");
    await type(input().value + "Check browser selection");
    await wait(() => document.querySelector(".send:not(:disabled)"), "skill submission ready");
    report.skillSubmit = { value: input().value, send: document.querySelector(".send").getAttribute("aria-label"), placeholder: input().placeholder };
    key("Enter");
    await wait(() => [...document.querySelectorAll(".turn")].some(turn => turn.textContent.includes("Check browser selection") && turn.textContent.includes("Hello world")), "native skill response");
    report.skillExecution = input().value === "";
    await wait(() => document.querySelector(".picker-summary:not(:disabled)"), "Codex skill finished");
    await checkSubagents("codex");
    document.querySelector('[aria-label="Open sidebar"]')?.click();
    await wait(() => [...document.querySelectorAll(".nav-chat-open")].some(button => button.textContent.includes("Origin check question")), "converted history chat");
    [...document.querySelectorAll(".nav-chat-open")].find(button => button.textContent.includes("Origin check question")).click();
    await wait(() => [...document.querySelectorAll(".turn")].some(turn => turn.textContent.includes("Follow up in Claude")), "converted history loaded");
    const convertedTurns = [...document.querySelectorAll(".turn")];
    const original = convertedTurns.find(turn => turn.textContent.includes("Origin check question"));
    const followup = convertedTurns.find(turn => turn.textContent.includes("Follow up in Claude"));
    const userOnly = convertedTurns.find(turn => turn.textContent.includes("Earlier Codex input without reply"));
    report.convertedOrigins = original?.querySelector(".work-metadata")?.textContent.includes("Codex · original-codex") && followup?.querySelector(".work-metadata")?.textContent.includes("Claude · original-claude") && userOnly?.querySelector(".work-metadata")?.textContent.trim() === "· Codex";
    if (!(await fetch("/smoke/capture?agent=converted-origin")).ok) throw Error("converted origin screenshot failed");
    report.noBrowserErrors = errors.length === 0;
    report.complete = true;
  } catch (error) { report.error = String(error); report.body = document.body.innerText.slice(-2500); report.requests = requests; report.browserErrors = errors; }
  await fetch("/smoke/report", { method: "POST", body: JSON.stringify(report) });
})();
