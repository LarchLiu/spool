import { test } from "node:test";
import assert from "node:assert/strict";
import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import {
  turnOperator,
  reconcile,
  reconcileMetadata,
  prependHistory,
} from "../.test-build/chat-state.js";
import {
  ChatOperatorAvatars,
  ChatOperatorList,
  TurnOperatorAvatar,
  TurnActions,
} from "../.test-build/components/web/src/turn-identity.js";
import { MessageFooter } from "../.test-build/components/web/src/message-footer.js";
import { TurnResponse } from "../.test-build/components/web/src/tool-activity.js";
import { profileLookup } from "../.test-build/user-profiles.js";
import { avatarDataURI } from "../.test-build/avatar.js";

const alice = {
  id: "alice",
  nickname: "Alice",
  avatar: { style: "clay", seed: "alice-picked" },
};
const bob = {
  id: "bob",
  nickname: "Bob",
  avatar: { style: "thumbs", seed: "bob-picked" },
};
const bot = { id: "spool-bot", nickname: "Spool Bot", bot: true };
const resolve = profileLookup({
  revision: 1,
  people: [alice, bob, { id: "four", nickname: "Fourth" }],
});
const turn = {
  id: "turn",
  user_id: bob.id,
  status: "completed",
  started_at: 10,
  part_start: 0,
  input_end: 1,
  part_end: 2,
};
const chat = {
  id: "chat",
  project_id: "project",
  user_id: alice.id,
  participants: [alice, bob, bot],
  updated_at: 20,
  status: "completed",
  turns: [turn],
  transcript: {
    parts: [
      { role: "user", kind: "text", text: "hello" },
      { role: "assistant", kind: "text", text: "done" },
    ],
  },
};
const t = (key, values = {}) =>
  key.replace(/\{(\w+)\}/g, (_, key) => values[key]);
const render = (Component, props) =>
  renderToStaticMarkup(createElement(Component, { resolve, ...props }));

test("external operators show their source in participants, turn authors and actions", () => {
  const visitor = { ...bob, source_server_id: "source-id", source_server_name: "Office" };
  const lookup = profileLookup({ revision: 1, people: [alice, visitor] });
  assert.match(render(ChatOperatorAvatars, { chat, resolve: lookup }), /aria-label="Alice, Bob · Office, Spool Bot"/);
  assert.match(render(ChatOperatorList, { people: [visitor] }), /<span>Bob · Office<\/span>/);
  assert.match(render(TurnOperatorAvatar, { person: visitor }), /title="Bob · Office"/);
  const html = render(TurnActions, {
    chat,
    turn: { ...turn, actions: [{ id: "approve", user_id: bob.id, kind: "approve", created_at: 1000 }] },
    locale: "en", t, resolve: lookup,
  });
  assert.match(html, /Approved by Bob · Office/);
});

test("turn identity uses actual sender and falls back to the creator for legacy turns", () => {
  assert.deepEqual(turnOperator(chat, turn, null, resolve), bob);
  assert.deepEqual(
    turnOperator(chat, { ...turn, user_id: undefined }, null, resolve),
    alice,
  );
  assert.deepEqual(turnOperator({ ...chat, participants: [] }, turn, bob), bob);
  assert.deepEqual(
    turnOperator({ ...chat, participants: [] }, { ...turn, user_id: bot.id }),
    bot,
  );
});

test("each steering input uses its own sender for local and external turn starters", () => {
  for (const starter of [alice, { ...alice, source_server_id: "server-a", source_server_name: "Server A" }]) {
    const lookup = profileLookup({ revision: 1, people: [starter, bob] });
    const started = { ...turn, user_id: alice.id };
    const input = [{ role: "user", kind: "text", text: "Change course", user_id: bob.id }];
    const operator = turnOperator(chat, started, starter, lookup, input);
    assert.deepEqual(operator, bob);
    assert.match(render(TurnOperatorAvatar, { person: operator }), /title="Bob"/);
    assert.deepEqual(turnOperator(chat, started, bob, lookup), starter);
    assert.deepEqual(turnOperator(chat, started, bob, lookup, [{ ...input[0], user_id: undefined }]), starter);
  }
});

test("Spool Bot and human operators render their configured local avatars", () => {
  const robot = render(TurnOperatorAvatar, { person: bot });
  assert.match(robot, /aria-label="Spool Bot"/);
  assert.ok(robot.includes(`src="${avatarDataURI(bot).replaceAll("&", "&amp;")}"`));
  const human = render(TurnOperatorAvatar, { person: bob });
  assert.match(human, /aria-label="Bob"/);
  assert.ok(
    human.includes(`src="${avatarDataURI(bob).replaceAll("&", "&amp;")}"`),
  );
  assert.equal(render(TurnOperatorAvatar, {}), "");
});

test("chat-list operator stacks are independent of presence or authorized collaborators", () => {
  const html = render(ChatOperatorAvatars, {
    chat: { ...chat, collaborator_ids: ["not-an-operator"] },
  });
  assert.match(html, /aria-label="Alice, Bob, Spool Bot"/);
  assert.match(html, /<button[^>]*type="button"[^>]*class="chat-operators"/);
  assert.match(html, /aria-expanded="false"/);
  assert.doesNotMatch(html, /title=|chat-operator-popover/);
  assert.equal((html.match(/<img /g) || []).length, 3);
  assert.ok(html.includes(`src="${avatarDataURI(bot).replaceAll("&", "&amp;")}"`));
  assert.doesNotMatch(html, /not-an-operator/);
  const many = render(ChatOperatorAvatars, {
    chat: {
      ...chat,
      participants: [...chat.participants, { id: "four", nickname: "Fourth" }],
    },
  });
  assert.match(many, /avatar-stack-more">\+1/);
  assert.match(many, /aria-label="Alice, Bob, Spool Bot, Fourth"/);
  assert.equal(
    render(ChatOperatorAvatars, { chat: { ...chat, participants: undefined } }),
    "",
  );
  assert.equal(
    render(ChatOperatorAvatars, { chat: { ...chat, participants: [] } }),
    "",
  );
});

test("the member popover lists every operator with their avatar and escaped full name", () => {
  const people = [
    alice,
    bob,
    bot,
    { id: "four", nickname: '<img src=x onerror="bad()"> Fourth' },
  ];
  const html = render(ChatOperatorList, { people });
  assert.equal((html.match(/<li>/g) || []).length, 4);
  assert.equal((html.match(/<img /g) || []).length, 4);
  assert.ok(html.includes(`src="${avatarDataURI(bot).replaceAll("&", "&amp;")}"`));
  assert.match(html, /<span>Alice<\/span>/);
  assert.match(html, /<span>Bob<\/span>/);
  assert.match(html, /<span>Spool Bot<\/span>/);
  assert.match(html, /&lt;img src=x onerror=&quot;bad\(\)&quot;&gt; Fourth/);
  assert.doesNotMatch(html, /<img src=x|avatar-stack-more/);
});

test("audit controls display the operator rather than the turn's sender", () => {
  const html = render(TurnActions, {
    chat,
    turn: {
      ...turn,
      actions: [
        { id: "stop", user_id: alice.id, kind: "stop", created_at: 1000 },
        { id: "approve", user_id: bob.id, kind: "approve", created_at: 1001 },
        { id: "deny", user_id: alice.id, kind: "deny", created_at: 1002 },
      ],
    },
    locale: "en",
    t,
  });
  assert.match(html, /Stopped by Alice/);
  assert.match(html, /Approved by Bob/);
  assert.match(html, /Denied by Alice/);
  assert.equal((html.match(/<time /g) || []).length, 3);
  assert.equal(render(TurnActions, { chat, turn, locale: "en", t }), "");
  assert.match(
    render(MessageFooter, { role: "user", text: "hello", author: "Bob", t }),
    /class="message-author">Bob/,
  );
});

test("操作记录默认最多显示最新五条，仅在超出时提供展开入口", () => {
  for (const count of [0, 1, 5, 6, 18]) {
    const actions = Array.from({ length: count }, (_, index) => ({
      id: `action-${index}`,
      user_id: bob.id,
      kind: "approve",
      summary: `审批命令 ${index} 结束`,
      created_at: 1000 + index,
    }));
    const html = render(TurnActions, {
      chat,
      turn: { ...turn, actions },
      locale: "en",
      t,
    });
    assert.equal((html.match(/<li>/g) || []).length, Math.min(count, 5));
    if (!count) {
      assert.equal(html, "");
      continue;
    }
    const shown = [...html.matchAll(/审批命令 (\d+) 结束/g)].map(match => Number(match[1]));
    assert.deepEqual(shown, actions.slice(-5).map(action => Number(action.id.split("-")[1])));
    if (count > 5) {
      assert.match(html, /aria-expanded="false"/);
      assert.ok(html.includes(`Show more (${count - 5})`));
      const listId = html.match(/aria-controls="([^"]+)"/)[1];
      assert.ok(html.includes(`<ul id="${listId}"`));
    } else {
      assert.doesNotMatch(html, /turn-actions-toggle/);
    }
  }
});

test("turn actions appear after the reply and before its copy icon and time", () => {
  for (const kind of ["approve", "deny", "stop"]) {
    const actions = createElement(TurnActions, {
      chat,
      turn: {
        ...turn,
        actions: [{ id: kind, user_id: alice.id, kind, created_at: 1000 }],
      },
      locale: "en",
      t,
      resolve,
    });
    const html = render(TurnResponse, {
      parts: chat.transcript.parts,
      running: false,
      timestamp: 2000,
      summary: "Worked",
      locale: "en",
      actions,
      t,
    });
    assert.match(html, /class="assistant-text"/);
    assert.match(html, /class="turn-actions"/);
    assert.match(html, /message-footer-assistant/);
    assert.ok(html.indexOf("assistant-text") < html.indexOf("turn-actions"));
    assert.ok(
      html.indexOf("turn-actions") < html.indexOf("message-footer-assistant"),
    );
    assert.equal((html.match(/class="turn-actions"/g) || []).length, 1);
    for (const running of [true, false]) {
      const noAnswer = render(TurnResponse, {
        parts: [],
        running,
        summary: "Working",
        actions,
        t,
      });
      assert.match(noAnswer, /class="turn-actions"/);
      assert.doesNotMatch(noAnswer, /message-footer|Copy message/);
    }
  }
});

test("approval and denial actions retain an escaped request summary with their actor and time", () => {
  for (const kind of ["approve", "deny"]) {
    const html = render(TurnActions, {
      chat,
      turn: {
        ...turn,
        actions: [
          {
            id: kind,
            user_id: alice.id,
            kind,
            summary: 'Computer Use · Magpie <app> & "window"',
            created_at: 1000,
          },
        ],
      },
      locale: "en",
      t,
    });
    assert.match(html, /(?:Approved|Denied) by Alice/);
    assert.match(
      html,
      /Computer Use · Magpie &lt;app&gt; &amp; &quot;window&quot;/,
    );
    assert.match(html, /class="turn-action-description"/);
    assert.match(html, /&quot;window&quot;<time[^>]*>[^<]+<\/time><\/span>/);
    assert.match(html, /<time/);
  }
});

test("policy audit records describe settings automation instead of a manual user decision", () => {
  const html = render(TurnActions, {
    chat,
    turn: { ...turn, actions: [{ id: "policy", source: "policy", user_id: bob.id, kind: "approve", summary: "Delegation confirmation", created_at: 1000 }] },
    locale: "en", t,
  });
  assert.match(html, /Automatically confirmed by settings \(authorized account: Bob\)/);
  assert.match(html, /Delegation confirmation/);
  assert.match(html, /lucide-settings2/);
  assert.doesNotMatch(html, /Approved by Bob|<img/);
  assert.equal((html.match(/<time /g) || []).length, 1);
});

test("work authorization is not an account preference or a new human click", () => {
  const html = render(TurnActions, {
    chat, turn: { ...turn, actions: [{ id: "reuse", source: "work_turn", user_id: bob.id, kind: "approve", created_at: 1000 }] }, locale: "en", t,
  });
  assert.match(html, /Automatically confirmed by work authorization \(authorized account: Bob\)/);
  assert.match(html, /lucide-settings2/);
  assert.doesNotMatch(html, /Approved by Bob|confirmed by settings|<img/);
});

test("parent review audit records use the reviewer backend icon and retain the authorized account", () => {
  for (const [backend, name] of [["codex", "Codex"], ["claude", "Claude"], ["deepseek-harness", "DeepSeek Harness"], ["acp:antigravity", "Antigravity"]]) {
    for (const [kind, label] of [["approve", "Approved"], ["deny", "Denied"], ["review_handoff", "Handed off to human review"]]) {
      const html = render(TurnActions, {
        chat,
        turn: { ...turn, backend: "child-agent", actions: [{ id: "review", source: "agent", agent: backend, user_id: bob.id, kind, summary: "Native operation <review>", created_at: 1000 }] },
        locale: "en", t,
      });
      assert.ok(html.includes(`${label} by parent agent ${name} (authorized account: Bob)`));
      assert.match(html, /class="agent-icon"/);
      assert.match(html, /Native operation &lt;review&gt;/);
      assert.doesNotMatch(html, /Approved by Bob|Denied by Bob|child-agent|<img/);
      assert.equal((html.match(/<time /g) || []).length, 1);
    }
  }
});

test("missing reviewer identity stays generic and legacy audit records remain manually attributed", () => {
  const html = render(TurnActions, {
    chat,
    turn: { ...turn, backend: "claude", actions: [
      { id: "review", source: "agent", user_id: "missing-account", kind: "review_handoff", created_at: 1000 },
      { id: "legacy", agent: "codex", user_id: bob.id, kind: "approve", created_at: 1001 },
    ] },
    locale: "en", t,
  });
  assert.match(html, /Handed off to human review by parent agent Agent \(authorized account: missing-account\)/);
  assert.match(html, /Approved by Bob/);
  assert.doesNotMatch(html, /parent agent Claude|parent agent Codex/);
  assert.equal((html.match(/<img /g) || []).length, 1);
});

test("SSE metadata, native IDs and backward pagination retain actor identities", () => {
  const withMetadata = reconcileMetadata(chat, {
    id: chat.id,
    updated_at: 21,
    participants: [bot, bob],
  });
  assert.deepEqual(withMetadata.participants, [bot, bob]);
  const live = { ...chat, turns: [{ ...turn, native_turn_id: "native" }] };
  const native = {
    ...chat,
    updated_at: 22,
    turns: [{ ...turn, id: "history-native", native_turn_id: "native" }],
  };
  const merged = reconcile(live, native);
  assert.equal(merged.turns.length, 1);
  assert.equal(merged.turns[0].user_id, bob.id);
  const older = {
    ...chat,
    turns: [{ ...turn, id: "older", user_id: alice.id }],
  };
  const history = prependHistory(merged, older);
  assert.deepEqual(
    history.turns.map((item) => item.user_id),
    [alice.id, bob.id],
  );
});
