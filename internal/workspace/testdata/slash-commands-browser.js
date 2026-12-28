(async () => {
  const report = {};
  const requests = [];
  const submitted = [];
  const queueSteers = [];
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
    const chatPost = /\/api\/chats(?:\?|$|\/[^/?]+\/messages(?:\?|$))/.test(String(args[0])) && args[1]?.method === "POST";
    // Count submission attempts before awaiting their responses: a slow initial
    // message response must not look like a later slash-command submission.
    if (chatPost) submitted.push(String(args[0]));
    if (/\/api\/chats\/[^/?]+\/queue(?:\?|$)/.test(String(args[0])) && args[1]?.method === "POST") {
      const payload = typeof args[1].body === "string" ? JSON.parse(args[1].body) : {};
      if (payload.action === "steer") queueSteers.push(payload.id);
    }
    const response = await nativeFetch(...args);
    if (chatPost) {
      const value = await response.clone().json().catch(() => ({}));
      const payload = typeof args[1]?.body === "string" ? JSON.parse(args[1].body) : {};
      requests.push({ url: String(args[0]), status: response.status, id: value.id, turns: value.turns?.length, error: value.error, message: payload.message, delivery: payload.delivery });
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
  const type = async (text, caret) => {
    input().focus();
    Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, "value").set.call(input(), text);
    if (caret !== undefined) input().setSelectionRange(caret, caret);
    input().dispatchEvent(new Event("input", { bubbles: true }));
    if (caret !== undefined) input().dispatchEvent(new Event("select", { bubbles: true }));
    await pause(80);
  };
  const key = (value, modifiers = {}) => input().dispatchEvent(new KeyboardEvent("keydown", { key: value, bubbles: true, ...modifiers }));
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
    await wait(() => document.querySelector(`.model-popover [role=tab][aria-label="${name}"]`), name + " tab");
    document.querySelector(`.model-popover [role=tab][aria-label="${name}"]`).click();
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
    const before = submitted.length;
    const skillToken = backend === "claude" ? "project:check" : "inspect";
    await type("/ 保留运行中草稿");
    await wait(() => has("/" + skillToken) && has("/goal") && has("/plan") && has("/wiki"), "没有 MCP 目录时运行中仍显示完整命令和 Skills 菜单");
    if (has("/mcps")) throw Error("没有 MCP 目录时不能虚构选择入口");
    options().find(option => option.dataset.command === skillToken).click();
    await wait(() => input().value === "/" + skillToken + " 保留运行中草稿" && !document.querySelector(".slash-command-menu"), "运行中选择 Skill 保留草稿");
    if (submitted.length !== before || !document.querySelector(".tool-task-running")) throw Error("选择不能自动发送或结束现有任务");
    report[backend + "RunningCommands"] = true;
    await type(""); input().blur();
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
      if (group()) {
        await wait(() => group()?.querySelector('button[aria-label="Select MCPs for this chat"]:not(:disabled)'), "MCP status entry ready");
        group().querySelector('[aria-label="Select MCPs for this chat"]').click();
      } else {
        const draft = input().value, start = input().selectionStart, end = input().selectionEnd;
        // 按真实输入顺序：在首字前添加空格，再在空格前输入 /。
        await type(" " + draft);
        await type("/" + input().value);
        input().setSelectionRange(start + 2, end + 2);
        await wait(() => has("/mcps"), "slash-space draft menu ready");
        options().find(option => option.dataset.command === "mcps").click();
      }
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
      require(chip("Project tools") && !chip("Library tools"), "恢复项目默认配置后应显示默认 MCP 胶囊");
    };
    const switchChat = async (name, expectedChip) => {
      document.querySelector('[aria-label="Open sidebar"]')?.click();
      await wait(() => [...document.querySelectorAll(".nav-chat-open")].some(button => button.textContent.includes(name)), "Library chat in sidebar");
      [...document.querySelectorAll(".nav-chat-open")].find(button => button.textContent.includes(name)).click();
      await wait(() => document.querySelector('.nav-chat-open[aria-current="page"]')?.textContent.includes(name) && input() && !input().disabled && (expectedChip ? chip(expectedChip) : !group()) && !menu(), "independent Library chat loaded");
    };
    if (!saved) {
      await wait(() => input() && !input().disabled && chip("Project tools"), "继承项目配置的 MCP 胶囊显示");
      require(!chip("Library tools"), "未选择的资源库 MCP 不应显示");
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
      await open();
      require(chip("Project tools"), "打开选择菜单不应隐藏已生效的项目默认配置");
      await toggle(fixture.extraID, true); await toggle(fixture.extraID, false); await done();
      await wait(() => chip("Project tools"), "explicit selection of the default MCP shown");
      const box = input().closest("form").getBoundingClientRect();
      const chips = group().getBoundingClientRect();
      require(group().querySelector("button").getBoundingClientRect().top - box.top >= 12 && chips.bottom <= input().getBoundingClientRect().top && chips.right <= box.right, "MCP chips have incorrect composer placement or spacing");
      await type("Keep this normal draft");
      await open();
      await toggle(fixture.defaultID, false);
      require(input().value === "Keep this normal draft", "MCP deselection changed normal draft");
      let state = await snapshot();
      report.libraryEmpty = Array.isArray(state.library_mcp_selection?.ids) && state.library_mcp_selection.ids.length === 0 && !group();
      await toggle(fixture.extraID, true);
      report.libraryMultiSelect = !selected(fixture.defaultID) && selected(fixture.extraID) && !!menu();
      await done();
      await wait(() => chip("Library tools") && !chip("Library tools").disabled, "new Library MCP chip");
      chip("Library tools").click();
      await wait(() => !group(), "last chip removal hides the status row");
      state = await snapshot();
      require(Array.isArray(state.library_mcp_selection?.ids) && !state.library_mcp_selection.ids.length, "Removing last MCP lost explicit empty selection");
      require(!document.querySelector('.composer-tools [aria-label="Select MCPs for this chat"]'), "空选择不应增加工具栏 MCP 按钮");
      for (const close of ["done", "back", "escape", "blur"]) {
        const original = "😀 原草稿\nkeep /tmp/file and trailing  ";
        await type(original); input().setSelectionRange(5, 11);
        await open();
        await wait(() => input().value === original && input().selectionStart === 5 && input().selectionEnd === 11, "前缀入口保留原草稿和光标选区");
        const bounds = menu().getBoundingClientRect();
        require(bounds.left >= 0 && bounds.right <= innerWidth && document.documentElement.scrollWidth <= innerWidth + 1, "前缀入口菜单不应溢出视口");
        if (close === "done") await done();
        else if (close === "back") menu().querySelector('[aria-label="Back"]').click();
        else if (close === "escape") key("Escape");
        else input().blur();
        await wait(() => !menu(), "关闭前缀 MCP 菜单：" + close);
        require(input().value === original && input().selectionStart === 5 && input().selectionEnd === 11, "关闭前缀菜单不应丢失草稿和光标选区：" + close);
      }
      await type("/ 原草稿");
      await wait(() => has("/mcps"), "前缀根菜单就绪");
      key("Escape"); await wait(() => !document.querySelector(".slash-command-menu"), "取消前缀根菜单");
      require(input().value === "/ 原草稿", "取消根菜单不应修改输入内容");
      const skillDraft = "原草稿\n/path with trailing  ";
      await type("/ " + skillDraft); input().setSelectionRange(3, 8);
      await wait(() => has("/library:" + fixture.skillID), "原稿前缀也显示 Skill");
      options().find(option => option.dataset.command === "library:" + fixture.skillID).click();
      await wait(() => input().value === "/library:" + fixture.skillID + " " + skillDraft, "Skill 仅替换临时前缀");
      const skillPrefixLength = ("/library:" + fixture.skillID + " ").length;
      await wait(() => input().selectionStart === skillPrefixLength + 1 && input().selectionEnd === skillPrefixLength + 6, "Skill 补全平移原稿选区");
      await type("/ update");
      await wait(() => has("/wiki"), "草稿前缀 Wiki 入口");
      options().find(option => option.dataset.command === "wiki").click();
      await wait(() => input().value === "/wiki update" && !document.querySelector(".slash-command-menu"), "Wiki 补全保留草稿，不将其当作子菜单查询");
      report.librarySlashDraftEntry = true;
      const threadMenu = () => document.querySelector("#kanban-thread-menu");
      const threadOption = () => [...(threadMenu()?.querySelectorAll('[role="option"]') || [])].find(option => option.querySelector("strong")?.textContent === "Prefix thread");
      await type("#"); await wait(() => threadOption(), "空 # 打开 thread 根菜单");
      key("Escape"); await wait(() => !threadMenu(), "取消 thread 根菜单");
      require(input().value === "#", "取消 thread 菜单不应修改输入");
      const threadDraft = "😀 原草稿\nkeep /path and trailing  ";
      await type(" " + threadDraft);
      require(!threadMenu(), "没有 # 前缀时不应打开 thread 菜单");
      await type("#" + threadDraft, 1);
      await wait(() => threadOption(), "光标处输入 # 打开 thread 菜单，不改周围草稿");
      threadOption().click();
      await wait(() => input().value === "#" + fixture.threadNumber + " " + threadDraft && document.querySelector(".kanban-reference-chip"), "选择 thread 保留完整草稿并添加引用");
      require(!(await snapshot()).kanban_item_ids?.length, "选择 thread 不应提前关联当前会话");
      for (const name of ["secondThread", "longThread"]) {
        await type("# " + input().value, 1);
        await wait(() => [...(threadMenu()?.querySelectorAll('[role="option"]') || [])].some(option => option.querySelector("strong")?.textContent === fixture[name + "Title"]), "追加 thread 根菜单选项");
        [...threadMenu().querySelectorAll('[role="option"]')].find(option => option.querySelector("strong")?.textContent === fixture[name + "Title"]).click();
        await wait(() => document.querySelectorAll(".kanban-reference-chip").length === (name === "secondThread" ? 2 : 3), "显式选择的 thread 胶囊保留");
      }
      await open(); await toggle(fixture.extraID, true); await done();
      const threadGroup = document.querySelector('[role="group"][aria-label="Threads"]');
      const threadChips = [...threadGroup.querySelectorAll(".kanban-reference-chip")];
      const threadRects = threadChips.map(chip => chip.getBoundingClientRect());
      const threadBounds = threadGroup.getBoundingClientRect();
      const flowStyle = getComputedStyle(threadGroup);
      const availableWidth = threadBounds.width - parseFloat(flowStyle.paddingLeft) - parseFloat(flowStyle.paddingRight);
      const columnGap = parseFloat(flowStyle.columnGap);
      report.threadChipGeometry = { availableWidth, columnGap, chips: threadRects.map(({ width, top }) => ({ width, top })) };
      // System fonts differ across platforms; use the rendered widths to decide
      // whether these titles fit together, rather than assuming that short means fit.
      const shortRowWidth = threadRects[0].width + threadRects[1].width + columnGap;
      require(shortRowWidth > availableWidth + 1 || Math.abs(threadRects[0].top - threadRects[1].top) <= 1, "短 thread 标签在空间足够时应保持同行");
      require(shortRowWidth <= availableWidth + 1 || threadRects[1].top >= threadRects[0].bottom, "空间不足时短 thread 标签应换行");
      require(window.smokeWidth !== 390 || threadRects[2].top > threadRects[0].bottom, "窄屏长 thread 标签应换行而非横向滚动");
      const singleRowWidth = threadRects.reduce((sum, rect) => sum + rect.width, 0) + 2 * columnGap;
      require(singleRowWidth > availableWidth + 1 || Math.abs(threadRects[2].top - threadRects[0].top) <= 1, "空间足够时标签不应强制纵向排列");
      require(threadRects.every(rect => rect.left >= threadBounds.left && rect.right <= threadBounds.right && rect.bottom <= threadBounds.bottom) && threadBounds.bottom <= group().getBoundingClientRect().top, "thread 胶囊不应溢出，且仍位于 MCP 上方");
      const threadStyle = getComputedStyle(threadChips[0]), mcpStyle = getComputedStyle(group().querySelector(".composer-library-mcp"));
      require(["borderRadius", "borderColor", "borderWidth", "backgroundColor", "padding"].every(property => threadStyle[property] === mcpStyle[property]), "thread 与 MCP 应呈现相同描边胶囊样式");
      const longChip = threadChips[2], longLabel = longChip.querySelector("span"), removeThread = longChip.querySelector("button");
      const removeBounds = removeThread.getBoundingClientRect();
      require(removeBounds.width > 0 && removeBounds.right <= threadRects[2].right && removeBounds.bottom <= threadRects[2].bottom, "长 thread 标题不能挤出移除按钮");
      require(window.smokeWidth !== 390 || longLabel.scrollWidth > longLabel.clientWidth, "窄屏长 thread 标题应单行省略");
      input().blur(); await pause(80);
      require((await fetch("/smoke/capture?agent=thread-mcp-chips")).ok, "thread/MCP 胶囊截图失败");
      const referencedDraft = input().value;
      removeThread.click();
      await wait(() => document.querySelectorAll(".kanban-reference-chip").length === 2, "长标题 thread 胶囊仍可移除");
      require(input().value === referencedDraft, "移除 thread 胶囊不应修改草稿正文");
      report.threadChipsLayout = true;
      await open(); await toggle(fixture.extraID, false); await done();
      await noTurns();
      await type(threadDraft); await wait(() => !document.querySelector(".kanban-reference-chip"), "移除引用文本清除草稿 thread 选择");
      report.threadDraftCompletion = true;
      const hashDraft = "# 原草稿\nkeep /path and trailing  ";
      for (const original of [hashDraft, "Discuss " + hashDraft]) {
        await type("/ " + original, 3 + original.indexOf("#"));
        await wait(() => has("/goal") && has("/mcps"), "# 光标处的 slash 前缀根菜单");
        require(!threadMenu() && input().getAttribute("aria-controls") === "slash-command-menu" && input().getAttribute("aria-activedescendant")?.startsWith("slash-command-"), "临时 slash 前缀与 Thread 根菜单必须互斥");
        const goalIndex = options().findIndex(option => option.dataset.command === "goal");
        for (let index = 0; index < goalIndex; index++) {
          key("ArrowDown");
          await wait(() => input().getAttribute("aria-activedescendant") === options()[index + 1]?.id, "方向键仅移动 slash 命令选项");
        }
        key("Enter");
        await wait(() => input().value === "/goal " + original && !document.querySelector("#slash-command-menu") && !threadMenu(), "Enter 选择 slash 命令，不插入 Thread 引用");
        require(!document.querySelector(".kanban-reference-chip") && !submitted.length, "slash 命令补全不应选择 Thread 或自动发送");
      }
      report.librarySlashThreadExclusive = true;
      await type("/ " + hashDraft, 3);
      await wait(() => has("/mcps"), "# 开头原稿的 slash 前缀菜单");
      options().find(option => option.dataset.command === "mcps").click();
      await wait(() => menu() && input().value === hashDraft, "# 开头原稿进入 MCP 选择器");
      require(!threadMenu() && input().getAttribute("aria-controls") === "slash-command-menu", "MCP 选择器与 thread 菜单必须互斥");
      await done();
      await type("Keep this normal draft");
      await open(); await restore();
      report.libraryRestore = !!chip("Project tools") && !chip("Library tools");
      await done();
      await type("Keep this normal draft");
      await open();
      await toggle(fixture.defaultID, false); await toggle(fixture.extraID, true); await done();
      await type("Keep this normal draft"); await open(); await done();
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
    await done();
    await type("");
    input().blur();
    await pause(80);
    require((await fetch("/smoke/capture?agent=library-mcps")).ok, "Library MCP screenshot failed");
    await type("/" + fixture.skillName);
    await wait(() => options().some(option => option.dataset.command === "library:" + fixture.skillID), "Library Skill display-name search");
    options().find(option => option.dataset.command === "library:" + fixture.skillID).click();
    await pause(50);
    report.librarySkillSelection = input().value === "/library:" + fixture.skillID + " " && !document.querySelector(".slash-command-menu") && !document.querySelector(".turn") && submitted.length === 0;
    await type(input().value + "Library browser execution");
    await wait(() => document.querySelector(".send:not(:disabled)"), "Library Skill submission ready");
    key("Enter");
    await wait(() => document.querySelector(".turn") && document.querySelector(".picker-summary:disabled"), "Library Skill turn running");
    const before = submitted.length;
    const runningDraft = "保留运行中草稿🙂\n/path with trailing  ";
    await type("/ " + runningDraft);
    await wait(() => has("/mcps") && has("/library:" + fixture.skillID) && has("/plan") && has("/goal") && has("/wiki"), "运行中显示完整 slash 菜单");
    const nativeSkillToken = options().find(option => option.dataset.command.startsWith("skill:mcps:")).dataset.command;
    require(input().value === "/ " + runningDraft && submitted.length === before, "打开菜单保持草稿且不自动发送");
    for (const token of ["unknown", "library:invalid/path"]) {
      await type("/" + token + " " + runningDraft);
      key("Enter"); await pause(60);
      key("Enter", { ctrlKey: true, metaKey: true }); await pause(60);
      require(input().value === "/" + token + " " + runningDraft && submitted.length === before, "未知或伪造命令不能排队或 steer");
      require(document.body.textContent.includes("No matching agent commands"), "未知命令应显示明确错误");
    }
    await type("/wiki"); key("Escape");
    key("Enter", { ctrlKey: true, metaKey: true });
    await wait(() => input().value === "/wiki " && has("/wiki ask"), "运行中 bare Wiki 也先选择操作，不排队无效命令");
    require(submitted.length === before, "Wiki 子菜单选择不能自动发送");
    const running = await snapshot();
    report.libraryNoQueuedSlash = before === 1 && submitted.length === before && running.turns.length === 1 && !running.queued_messages?.length;
    let queuedCommands = 0;
    for (const token of ["library:" + fixture.skillID, nativeSkillToken, "plan", "goal"]) {
      await type("/ " + runningDraft);
      await wait(() => has("/" + token), "运行中可选择命令");
      options().find(option => option.dataset.command === token).click();
      await wait(() => input().value === "/" + token + " " + runningDraft && !document.querySelector("#slash-command-menu"), "选择命令保留原草稿");
      require(submitted.length === before + queuedCommands, "选择命令不能自动发送");
      key("Enter", queuedCommands ? { ctrlKey: true, metaKey: true } : {});
      await wait(() => input().value === "" && document.querySelector('[data-queue-id] [aria-label="Delete queued message"]:not(:disabled)'), "非 steer 命令成功进入队列");
      const queued = await snapshot();
      require(queued.status === "running" && queued.turns.length === 1 && queued.queued_messages.length === 1 && queued.queued_messages[0].message === "/" + token + " " + runningDraft, "排队保留原生 token，不开启第二个 turn");
      await wait(() => requests.at(-1)?.message === "/" + token + " " + runningDraft, "命令排队响应已确认");
      require(requests.at(-1).delivery === "queue", "steer 快捷键也必须使用 queue 发送");
      require(!document.querySelector("[data-queue-id] .queued-message-steer"), "非 steer 命令不能显示 steer 按钮");
      const steers = queueSteers.length;
      key("Enter", { ctrlKey: true, metaKey: true }); await pause(60);
      require(queueSteers.length === steers, "空草稿 steer 快捷键不能绕过隐藏按钮");
      document.querySelector('[data-queue-id] [aria-label="Delete queued message"]').click();
      await wait(() => !document.querySelector("[data-queue-id]"), "删除测试命令，不增加原生推理回合");
      queuedCommands++;
    }
    report.libraryRunningCommands = true;
    report.libraryCommandsQueued = queuedCommands === 4;
    await type("/goal");
    await wait(() => has("/goal") && input().getAttribute("aria-controls") === "slash-command-menu", "Ctrl+Enter 排队前命令补全菜单保持打开");
    key("Enter", { ctrlKey: true });
    await wait(() => input().value === "" && document.querySelector('[data-queue-id] [aria-label="Delete queued message"]:not(:disabled)'), "Ctrl+Enter 不补全命令，直接发送到队列");
    const ctrlQueued = await snapshot();
    require(ctrlQueued.status === "running" && ctrlQueued.turns.length === 1 && ctrlQueued.queued_messages.length === 1 && ctrlQueued.queued_messages[0].message === "/goal", "Ctrl+Enter 应保留裸命令并排队，不增加推理回合");
    await wait(() => requests.at(-1)?.message === "/goal", "Ctrl+Enter 排队响应已确认");
    require(requests.at(-1).delivery === "queue" && submitted.length === before + queuedCommands + 1, "Ctrl+Enter 必须走 queue 请求而非补全或 steer");
    document.querySelector('[data-queue-id] [aria-label="Delete queued message"]').click();
    await wait(() => !document.querySelector("[data-queue-id]"), "删除 Ctrl+Enter 测试命令，不增加原生回合");
    queuedCommands++;
    report.libraryCtrlEnterQueuesCommand = true;
    await type("#", 1);
    await wait(() => document.querySelector("#kanban-thread-menu"), "运行中 Thread 引用菜单仍可使用");
    report.libraryRunningThreadMenu = !document.querySelector("#slash-command-menu") && submitted.length === before + queuedCommands;
    key("Escape");
    await type("/ " + runningDraft);
    await wait(() => has("/mcps"), "运行中仍可从 slash 选择 MCP");
    options().find(option => option.dataset.command === "mcps").click();
    await wait(() => menu() && input().value === runningDraft, "MCP 子菜单保留原草稿");
    await toggle(fixture.extraID, true);
    const changed = await snapshot();
    report.libraryRunningSelection = changed.status === "running" && changed.turns.length === 1 && selected(fixture.defaultID) && selected(fixture.extraID) && input().value === runningDraft;
    require(!group().querySelector("small") && !menu().querySelector(".slash-command-mcp-footer small"), "MCP status and picker must not show a next-turn notice");
    await done();
    require((await fetch("/smoke/release")).ok, "mock native turn release failed");
    await wait(() => document.querySelector(".turn")?.textContent.includes("Hello world") && document.querySelector(".picker-summary:not(:disabled)"), "Library Skill native mock response");
    report.librarySkillExecution = true;
    const final = await snapshot();
    report.libraryNoExtraTurns = final.turns.length === 1 && submitted.length === before + queuedCommands && submitted.every(url => url.includes("/messages")) && !final.queued_messages?.length;
    await type("/ Keep this idle draft");
    await wait(() => has("/mcps") && has("/library:" + fixture.skillID) && has("/wiki"), "回合结束后恢复完整 slash 菜单");
    report.libraryIdleMenuRestored = input().value === "/ Keep this idle draft" && submitted.length === before + queuedCommands;
    await type("");

    // 只阻塞创建请求，不新增模型回合；创建期间草稿 MCP 选择必须冻结。
    const newChat = document.querySelector('button[aria-label^="New chat in "]');
    require(newChat, "New chat entry missing");
    newChat.click();
    await wait(() => chip("Project tools") && !document.querySelector(".turn") && !input().disabled, "新会话继承项目默认配置后显示胶囊");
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
