import assert from "node:assert/strict";
import test from "node:test";
import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { newProject } from "../.test-build/settings-client.js";

// Bun's navigator does not include the languages used by the browser API client.
const navigatorDescriptor = Object.getOwnPropertyDescriptor(
  globalThis,
  "navigator",
);
Object.defineProperty(globalThis, "navigator", {
  configurable: true,
  value: { languages: ["en"] },
});
test.after(() => {
  if (navigatorDescriptor)
    Object.defineProperty(globalThis, "navigator", navigatorDescriptor);
  else delete globalThis.navigator;
});
const { ProjectTaskSettings } =
  await import("../.test-build/components/web/src/settings-task-config.js");

const users = [
  { id: "member", username: "active-member", nickname: "", disabled: false },
  { id: "other", username: "non-member", nickname: "", disabled: false },
  { id: "disabled", username: "disabled-member", nickname: "", disabled: true },
];

function render(members, task_config) {
  return renderToStaticMarkup(
    createElement(ProjectTaskSettings, {
      project: { ...newProject(), id: "project", members, task_config },
      data: { users, bots: [] },
      run: async () => {
        throw new Error("Rendering must not save settings");
      },
      t: (value) => value,
    }),
  );
}

for (const members of [null, undefined, []]) {
  test(`projects with ${JSON.stringify(members)} members render task settings without granting access`, () => {
    const html = render(members);
    assert.match(html, /Task settings/);
    assert.match(html, /Task administrators/);
    assert.match(
      html,
      /<button[^>]*disabled=""[^>]*>Save task settings<\/button>/,
    );
    for (const user of users) assert.ok(!html.includes(user.username));
  });
}

test("only enabled project members are offered as task administrators", () => {
  const html = render(["member", "disabled"]);
  assert.ok(html.includes("active-member"));
  assert.ok(!html.includes("non-member"));
  assert.ok(!html.includes("disabled-member"));
});

for (const branches of [null, undefined, []]) {
  test(`projects with remaining members and ${JSON.stringify(branches)} grant branches still open after a member is revoked`, () => {
    const html = render(["member"], {
      project_id: "project",
      version: 1,
      owner_id: "member",
      admin_ids: ["member", "disabled"],
      remote: "",
      upstream: "",
      target: "",
      work_bot: "",
      review_bot: "",
      merge_bot: "",
      review_policy: "human",
      max_review_cycles: 3,
      checks: null,
      grants: [
        { user_id: "member", edit: true, review: false, branches },
        { user_id: "disabled", edit: true, review: false, branches },
      ],
    });
    assert.match(html, /Task settings/);
    assert.ok(html.includes("active-member"));
    assert.ok(!html.includes("disabled-member"));
    assert.match(html, /Unavailable/);
    assert.equal(
      html.match(/No branches selected means no merge permission\./g)?.length,
      2,
    );
  });
}
