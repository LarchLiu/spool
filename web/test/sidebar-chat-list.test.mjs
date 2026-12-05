import assert from "node:assert/strict";
import test from "node:test";
import { Children, createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import {
  INITIAL_CHAT_LIMIT,
  SidebarChatList,
  SidebarChatTime,
} from "../.test-build/components/web/src/sidebar-chat-list.js";
import {
  sortedSidebarChats,
  revealSidebarProject,
  revealSidebarChat,
  parseSidebarPreferences,
  pinnedSidebarChats,
  sidebarChatAge,
} from "../.test-build/components/web/src/sidebar-state.js";

test("conversation ages use now, minutes, hours, days, months and years at each boundary", () => {
  const now = Date.UTC(2026, 10, 26, 12);
  const minute = 60_000;
  for (const [elapsed, label] of [
    [-minute, "now"],
    [0, "now"],
    [minute - 1, "now"],
    [minute, "1m"],
    [60 * minute - 1, "59m"],
    [60 * minute, "1h"],
    [1_440 * minute - 1, "23h"],
    [1_440 * minute, "1d"],
    [43_200 * minute - 1, "29d"],
    [43_200 * minute, "1mo"],
    [525_600 * minute - 1, "12mo"],
    [525_600 * minute, "1y"],
    [2 * 525_600 * minute, "2y"],
  ]) {
    assert.equal(sidebarChatAge(now - elapsed, now), label);
  }
});

test("conversation age labels keep the full localized timestamp accessible and omit invalid times", (context) => {
  const now = Date.UTC(2026, 10, 26, 12);
  context.mock.timers.enable({ apis: ["Date"], now });
  const timestamp = now - 2 * 60_000;
  const render = (timestamp, locale = "en") =>
    renderToStaticMarkup(createElement(SidebarChatTime, { timestamp, locale }));
  for (const locale of ["en", "zh-CN", "ja"]) {
    const html = render(timestamp, locale);
    const title = new Date(timestamp).toLocaleString(locale, { hour12: false });
    assert.match(html, /<time[^>]*>2m<\/time>/);
    assert.ok(html.includes(`dateTime="${new Date(timestamp).toISOString()}"`));
    assert.ok(html.includes(`title="${title}"`));
    assert.ok(html.includes(`aria-label="${title}"`));
  }
  for (const timestamp of [undefined, 0, -1, NaN, Infinity, 1e20])
    assert.equal(render(timestamp), "");
  assert.equal(sidebarChatAge(timestamp, NaN), null);
});

test("sidebar preferences validate stored pins and restore each section independently", () => {
  const defaults = { pinned: [], collapsed: { pinned: false, projects: false, recents: false } };
  for (const raw of [null, "broken", "null", "[]", '{"pinned":false,"collapsed":true}']) {
    assert.deepEqual(parseSidebarPreferences(raw), defaults);
  }
  assert.deepEqual(parseSidebarPreferences(JSON.stringify({
    pinned: ["second", 1, null, "first", "second", ""],
    inactive_native_pins: ["inactive", null, "inactive", false, ""],
    collapsed: { pinned: true, projects: "true", recents: true },
  })), { pinned: ["second", "first"], inactive_native_pins: ["inactive"], collapsed: { pinned: true, projects: false, recents: true } });
});

test("pins retain the chosen order across activity updates and only show authorized navigation records", () => {
  const chats = [{ id: "first", updated_at: 10 }, { id: "second", updated_at: 20 }];
  const pins = ["first", "inaccessible", "second"];
  assert.deepEqual(pinnedSidebarChats(chats, pins), chats);
  chats[1].updated_at = 30;
  assert.deepEqual(pinnedSidebarChats(chats, pins).map(chat => chat.id), ["first", "second"]);
  assert.deepEqual(pinnedSidebarChats(chats.slice(1), pins).map(chat => chat.id), ["second"]);
  assert.deepEqual(pins, ["first", "inaccessible", "second"]);
});

test("sidebar sort is newest-first, stable for equal timestamps and leaves navigation data untouched", () => {
  const chats = [
    { id: "old", updated_at: 1 },
    { id: "first", updated_at: 3 },
    { id: "second", updated_at: 3 },
  ];
  const sorted = sortedSidebarChats(chats);
  assert.deepEqual(
    sorted.map((chat) => chat.id),
    ["first", "second", "old"],
  );
  assert.deepEqual(
    chats.map((chat) => chat.id),
    ["old", "first", "second"],
  );
  assert.equal(sorted[0], chats[1]);
});

test("Wiki questions stay out of recents, project lists and persisted pins", () => {
  const regular = { id: "main", updated_at: 1 };
  const question = { id: "question", updated_at: 100, project_plugin: "wiki" };
  const chats = [question, regular];
  assert.deepEqual(sortedSidebarChats(chats), [regular]);
  assert.deepEqual(pinnedSidebarChats(chats, ["question", "main"]), [regular]);
  assert.deepEqual(chats, [question, regular]);
});

test("selection reveals an off-page project and chat without collapsing an expanded list", () => {
  const projects = Array.from({ length: 9 }, (_, i) => ({ id: `p-${i}` }));
  const chats = Array.from({ length: 20 }, (_, i) => ({ id: `c-${i}` }));
  assert.equal(revealSidebarProject(projects, "p-7", 5), 8);
  assert.equal(revealSidebarProject(projects, "missing", 10), 10);
  assert.equal(revealSidebarChat(chats, "c-12", 5), 13);
  assert.equal(revealSidebarChat(chats, "c-2", 15), 15);
});

function fixture(count, options = {}) {
  const chats = Array.from({ length: count }, (_, index) => ({
    id: `chat-${index}`,
    title: `Chat ${index}`,
    updated_at: count - index,
  }));
  let limit = INITIAL_CHAT_LIMIT;
  return {
    chats,
    get limit() {
      return limit;
    },
    view() {
      const tree = SidebarChatList({
        chats,
        limit,
        t: (key) => key,
        renderChat: (chat) =>
          createElement(
            "div",
            { key: chat.id, "data-chat-id": chat.id },
            chat.title,
          ),
        onLimit: (next) => {
          limit = next;
        },
        ...options,
      });
      const button = Children.toArray(tree.props.children).find(
        (child) => child.type === "button",
      );
      const html = renderToStaticMarkup(tree);
      return {
        button,
        html,
        ids: [...html.matchAll(/data-chat-id="([^"]+)"/g)].map(
          (match) => match[1],
        ),
      };
    },
  };
}

test("chat lists initially show the first five records without reordering", () => {
  const list = fixture(30);
  assert.deepEqual(
    list.view().ids,
    list.chats.slice(0, 5).map((chat) => chat.id),
  );
  assert.equal(list.view().button.props.children, "Show more");
});

test("empty and short lists never show a pagination or collapse button", () => {
  for (const count of [0, 1, 4, 5]) {
    const view = fixture(count).view();
    assert.equal(view.ids.length, count);
    assert.equal(view.button, undefined);
    assert.equal(view.html.includes("No conversations yet."), count === 0);
  }
});

test("each click appends at most ten records, then collapse restores five", () => {
  for (const total of [6, 14, 15, 16, 25, 26, 38]) {
    const list = fixture(total);
    let visible = 5;
    while (visible < total) {
      const view = list.view();
      assert.equal(view.button.props.children, "Show more");
      assert.equal(view.button.props.type, "button");
      view.button.props.onClick();
      visible = Math.min(visible + 10, total);
      assert.equal(list.limit, visible);
      assert.deepEqual(
        list.view().ids,
        list.chats.slice(0, visible).map((chat) => chat.id),
      );
    }
    assert.equal(list.view().button.props.children, "Show less");
    list.view().button.props.onClick();
    assert.equal(list.limit, 5);
    assert.equal(list.view().ids.length, 5);
    assert.equal(list.view().button.props.children, "Show more");
    list.view().button.props.onClick();
    assert.equal(list.view().ids.length, Math.min(15, total));
  }
});

test("recent and project chat lists expand and collapse independently", () => {
  const recent = fixture(26);
  const project = fixture(26, { nested: true });
  project.view().button.props.onClick();
  assert.equal(project.view().ids.length, 15);
  assert.equal(recent.view().ids.length, 5);
  recent.view().button.props.onClick();
  recent.view().button.props.onClick();
  recent.view().button.props.onClick();
  recent.view().button.props.onClick();
  assert.equal(recent.view().ids.length, 5);
  assert.equal(project.view().ids.length, 15);
  assert.equal(project.view().button.props.className, "show-more nested");
});

test("the toggle follows refreshed list lengths and still collapses to five", () => {
  const list = fixture(16);
  list.view().button.props.onClick();
  list.view().button.props.onClick();
  list.chats.push({ id: "older-chat", title: "Older chat", updated_at: 0 });
  assert.equal(list.view().ids.length, 16);
  assert.equal(list.view().button.props.children, "Show more");
  list.view().button.props.onClick();
  assert.equal(list.view().ids.length, 17);
  assert.equal(list.view().button.props.children, "Show less");
  list.chats.splice(8);
  assert.equal(list.view().button.props.children, "Show less");
  list.view().button.props.onClick();
  assert.equal(list.view().ids.length, 5);
  list.chats.splice(5);
  assert.equal(list.view().button, undefined);
});

test("chat-list controls and empty states use the existing translations", () => {
  const t = (key) => `translated:${key}`;
  const list = fixture(6, { t });
  assert.match(list.view().html, /translated:Show more/);
  list.view().button.props.onClick();
  assert.match(list.view().html, /translated:Show less/);
  assert.match(
    fixture(0, { t, nested: true }).view().html,
    /class="nav-empty nested">translated:No conversations yet\./,
  );
});
