import { test } from "node:test";
import assert from "node:assert/strict";
import {
  goalSuggestion,
  parseGoalCommand,
  commandSuggestions,
  canSteerMessage,
  completeSlashCommand,
  slashCommandDraft,
  findSlashCommand,
  parseSlashCommand,
  wikiCommand,
  wikiActions,
  wikiSubmenu,
  wikiCommandError,
} from "../.test-build/slash-commands.js";

const commands = [
  { name: "goal", description: "Set a goal", builtin: true, kind: "prompt" },
  {
    name: "code-review",
    description: "Review changes",
    argumentHint: "[target]",
    aliases: ["review"],
    builtin: true,
    kind: "prompt",
  },
  {
    name: "project:check",
    description: "Run project checks",
    builtin: false,
    kind: "prompt",
  },
];

test("Wiki stays above Skills and exposes six ordered submenu actions", () => {
  const skill = { name: "docs", displayName: "Documentation", kind: "skill", description: "Write guides" };
  const catalog = [skill, wikiCommand, ...commands];
  const root = commandSuggestions("/", catalog);
  assert.ok(root.indexOf(wikiCommand) < root.indexOf(skill));
  assert.notEqual(wikiCommand.kind, "skill");
  assert.deepEqual(commandSuggestions("/wiki ", catalog).map(item => item.name), [
    "wiki create", "wiki update", "wiki revise", "wiki regenerate", "wiki ask", "wiki assess",
  ]);
  assert.deepEqual(commandSuggestions("/Wiki up", catalog), [wikiActions[1]]);
  assert.equal(findSlashCommand(catalog, "Wiki"), wikiCommand);
  assert.deepEqual(commandSuggestions("/wiki unknown", catalog), []);
  assert.equal(commandSuggestions("/wiki ", commands), null);
  for (const input of ["/wiki", "/wiki ask ", "/wiki ask question", "text /wiki ", "/wiki/file"])
    assert.equal(wikiSubmenu(input), false, input);
  for (const input of ["/wiki ", "/wiki\t", "/Wiki\u3000up"])
    assert.equal(wikiSubmenu(input), true, input);
});

test("DSH native catalog still exposes the Spool-owned Wiki submenu", () => {
  const catalog = [wikiCommand, { name: "native", kind: "skill" }];
  assert.deepEqual(commandSuggestions("/wiki ", catalog, true), wikiActions);
  assert.equal(commandSuggestions("/wiki ", [{ name: "wiki", kind: "skill" }], true), null);
});

test("Wiki validates explicit operations and requires question or change details", () => {
  for (const input of ["/wiki", "/wiki missing"]) assert.equal(wikiCommandError(input), "Choose a Wiki action");
  assert.equal(wikiCommandError("/wiki ask\n\t"), "Enter a question for Wiki");
  assert.equal(wikiCommandError("/wiki assess\u3000"), "Describe the change to assess");
  assert.equal(wikiCommandError("/wiki revise\n\t"), "Describe how to revise the Wiki");
  assert.deepEqual(commandSuggestions("/wiki revi", [wikiCommand]), [wikiActions[2]]);
  for (const input of ["/wiki create", "/wiki update", "/wiki revise 调整术语\n保留 Android 差异", "/wiki regenerate", "/Wiki ask\u3000如何创建项目？", "/wiki assess 增加审批\n覆盖 Android", "ordinary text", "/wiki/file"])
    assert.equal(wikiCommandError(input), null, input);
});

test("commands filter by name, alias and description without matching ordinary text or paths", () => {
  assert.equal(commandSuggestions("/", commands).length, 3);
  assert.deepEqual(
    commandSuggestions("/rev", commands).map((item) => item.name),
    ["code-review"],
  );
  assert.deepEqual(
    commandSuggestions("/checks", commands).map((item) => item.name),
    ["project:check"],
  );
  assert.deepEqual(commandSuggestions("/unknown", commands), []);
  for (const text of [" /goal", "/goal task", "/tmp/file", "explain /goal"])
    assert.equal(commandSuggestions(text, commands), null);
  assert.equal(findSlashCommand(commands, "review").name, "code-review");
  assert.equal(findSlashCommand(commands, "unknown"), undefined);
});

test("slash-space before a draft opens the root menu without searching the preserved suffix", () => {
  const catalog = [wikiCommand, ...commands, { name: "mcps", description: "Select MCPs", kind: "client" }];
  const root = commandSuggestions("/", catalog);
  for (const draft of ["", "普通草稿", "keep /tmp/file and /goal", "first\nsecond", " leading and trailing  ", "😀 草稿\n/other/path"]) {
    assert.deepEqual(commandSuggestions(`/ ${draft}`, catalog), root, draft);
    assert.equal(slashCommandDraft(`/ ${draft}`), draft);
    assert.equal(parseSlashCommand(`/ ${draft}`), null);
  }
  for (const text of ["普通草稿", "text / draft", " / draft", "/tmp/file", "/\tdraft", "/\ndraft", "/goal task"])
    assert.equal(commandSuggestions(text, catalog), null, text);
  assert.equal(slashCommandDraft("/goal task"), undefined);
  assert.equal(slashCommandDraft("/mcps"), undefined);
});

test("completing commands and Skills only replaces the temporary slash-space prefix", () => {
  for (const name of ["goal", "project:check", "library:skill-id", "skill:mcps:docs"]) {
    for (const draft of ["", "原始草稿", "first\nsecond", " leading /path trailing  "])
      assert.equal(completeSlashCommand(`/ ${draft}`, name), `/${name} ${draft}`);
    assert.equal(completeSlashCommand("/partial", name), `/${name} `);
  }
});

test("suggestions come only from the selected agent's catalog", () => {
  const codex = ["goal", "plan", "review"].map((name) => ({
    name,
    description: name,
    builtin: true,
    kind: "prompt",
  }));
  assert.deepEqual(
    commandSuggestions("/", codex).map((command) => command.name),
    ["goal", "plan", "review"],
  );
  assert.deepEqual(
    commandSuggestions("/", commands).map((command) => command.name),
    ["code-review", "goal", "project:check"],
  );
});

test("root menus keep the full agent catalog including commands, Skills and local MCP selection", () => {
  const skill = { name: "library:docs", displayName: "Docs", description: "Write guides", kind: "skill", aliases: ["documentation"] };
  const nativeSkill = { name: "skill:mcps:plugin", displayName: "mcps", description: "Native Skill", kind: "skill" };
  const sameNameSkill = { name: "mcps", description: "Native MCP Skill", kind: "skill" };
  const mcp = { name: "mcps", description: "Select MCPs", kind: "client" };
  const catalog = [...commands, wikiCommand, { name: "plan", description: "Plan", kind: "control" }, skill, nativeSkill, sameNameSkill, mcp];
  for (const available of [catalog, catalog.filter(item => item !== mcp)])
    assert.deepEqual(commandSuggestions("/ 保留草稿🙂\n/path trailing  ", available), commandSuggestions("/", available));
  const idle = commandSuggestions("/ 保留草稿", catalog);
  assert.equal(idle.length, catalog.length);
  assert.ok(idle.includes(mcp));
  assert.ok(idle.includes(nativeSkill));
  assert.deepEqual(commandSuggestions("/documentation", catalog), [skill]);
  assert.deepEqual(commandSuggestions("/wiki ", catalog), wikiActions);
});

test("only ordinary messages, paths and Thread references can steer, not slash or reserved Library commands", () => {
  for (const message of ["/goal next", "/plan task", "/review", "/wiki ask question", "/library:docs inspect", " /skill:mcps:plugin inspect", "/library:invalid/path"])
    assert.equal(canSteerMessage(message), false, message);
  for (const message of ["ordinary text", "#12 Thread context", "Discuss #2", "/tmp/file", "text /review", "", " "])
    assert.equal(canSteerMessage(message), true, message);
});

test("skills search display names and stay after ordinary commands in keyboard order", () => {
  const skills = [
    {
      name: "z:inspect",
      displayName: "Analyze project",
      description: "Check project health",
      scope: "repo",
      kind: "skill",
    },
    {
      name: "docs",
      displayName: "Documentation",
      description: "Write guides",
      scope: "user",
      kind: "skill",
    },
  ];
  const catalog = [...skills, ...commands];
  assert.deepEqual(
    commandSuggestions("/", catalog).map((command) => command.name),
    ["code-review", "goal", "project:check", "z:inspect", "docs"],
  );
  assert.deepEqual(commandSuggestions("/analyze", catalog), [skills[0]]);
  assert.deepEqual(commandSuggestions("/guides", catalog), [skills[1]]);
  assert.equal(findSlashCommand(catalog, "z:inspect"), skills[0]);
});

test("Code review uses the shared display name while preserving each agent's invocation token", () => {
  for (const name of ["review", "code-review"]) {
    const review = { name, displayName: "Code review", description: "Review changes", builtin: true, kind: "prompt" };
    const catalog = [review, { name: "goal", description: "Set a goal", builtin: true, kind: "prompt" }];
    assert.deepEqual(commandSuggestions("/code", catalog), [review]);
    assert.equal(findSlashCommand(catalog, review.name), review);
    assert.deepEqual(parseSlashCommand(`/${review.name} main`), { name, arguments: "main" });
  }
});

test("slash parsing retains multiline arguments and plugin skill names", () => {
  assert.deepEqual(parseSlashCommand(" /project:check first\nsecond "), {
    name: "project:check",
    arguments: "first\nsecond",
  });
  for (const text of ["", "/", "/tmp/file", "explain /goal", "`/goal`"])
    assert.equal(parseSlashCommand(text), null);
});

test("slash suggestions match a leading command, not paths or ordinary text", () => {
  for (const input of ["/", "/g", "/go", "/goa", "/goal"])
    assert.equal(goalSuggestion(input), true, input);
  for (const input of [
    "",
    "/goals",
    "/goal/path",
    "explain /goal",
    "/goal ",
    "/goal fix",
    " /goal",
    "/unknown",
  ])
    assert.equal(goalSuggestion(input), false, input);
});

test("goal commands distinguish native controls from work", () => {
  assert.deepEqual(parseGoalCommand(" \n/goal\t"), { action: "get" });
  for (const alias of ["clear", "stop", "off", "reset", "none", "cancel"])
    assert.deepEqual(parseGoalCommand(`/goal ${alias}`), { action: "clear" });
  assert.deepEqual(parseGoalCommand("/goal\u3000修好测试\nand verify"), {
    action: "set",
    objective: "修好测试\nand verify",
  });
  assert.deepEqual(parseGoalCommand("/goal clear the tests"), {
    action: "set",
    objective: "clear the tests",
  });
  for (const input of [
    "",
    "/",
    "/goals",
    "/goal/file",
    "/Goal",
    "`/goal`",
    "explain /goal",
  ])
    assert.equal(parseGoalCommand(input), null, input);
});
