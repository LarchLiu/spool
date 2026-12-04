// Run with: sh tools/run.sh meetings-browser bun web/test/meetings-smoke.mjs
import assert from "node:assert/strict";
import { join } from "node:path";
import { fileURLToPath } from "node:url";
import { chromium } from "playwright";
import react from "@vitejs/plugin-react";
import { requireRunTemp } from "../../tools/test-scratch.mjs";
import {
  createTestViteServer,
  mockDesktopNavigation,
} from "./vite-fixture.mjs";

requireRunTemp();
const cleanup = [];
const server = await createTestViteServer(
  { after: (fn) => cleanup.push(fn) },
  {
    configFile: false,
    root: fileURLToPath(new URL("../", import.meta.url)),
    plugins: [react(), mockDesktopNavigation()],
    server: { host: "127.0.0.1", port: 0 },
  },
);

const account = "account-123",
  project = "project-123",
  meeting = "meeting-123",
  newMeeting = "meeting-987",
  notes = "notes-chat-123",
  retriedNotes = "notes-chat-987";
const base = `/api/project-plugins/${project}/meetings`;
const generateLabel = "Generate notes and tasks";
const summary = {
  id: meeting,
  title: "Design review",
  device: "Desktop",
  status: "complete",
  created_at: 1735689600000,
  duration_ms: 4000,
  uploaded_ms: 3000,
  can_manage: true,
};
const wav = Buffer.alloc(44 + 32000);
wav.write("RIFF");
wav.writeUInt32LE(wav.length - 8, 4);
wav.write("WAVEfmt ", 8);
wav.writeUInt32LE(16, 16);
wav.writeUInt16LE(1, 20);
wav.writeUInt16LE(1, 22);
wav.writeUInt32LE(16000, 24);
wav.writeUInt32LE(32000, 28);
wav.writeUInt16LE(2, 32);
wav.writeUInt16LE(16, 34);
wav.write("data", 36);
wav.writeUInt32LE(32000, 40);

async function captureMeeting(view, name) {
  const output = process.env.SPOOL_MEETINGS_ARTIFACTS;
  if (output) await view.screenshot({ path: join(output, name + ".png") });
}

async function assertInspector(page, open) {
  const toolbar = page.locator(".meeting-toolbar");
  const toggle = toolbar.getByRole("button", { name: "Meeting details" });
  assert.equal(await toggle.locator("svg").isVisible(), true);
  assert.equal(await toggle.getAttribute("aria-expanded"), String(open));
  const inspector = page.getByRole("complementary", { name: "Meeting details" });
  assert.equal(await inspector.isVisible(), open);
  if (open) {
    await inspector.getByText("Ada", { exact: true }).waitFor();
    await inspector.getByText("Recording and transcription").waitFor();
    await inspector.getByText("Desktop", { exact: true }).waitFor();
    const [header, panel] = await Promise.all([toolbar.boundingBox(), inspector.boundingBox()]);
    assert.ok(panel.y >= header.y + header.height);
    if (page.viewportSize().width > 940) {
      const material = await page.locator(".meeting-material").boundingBox();
      assert.ok(panel.x >= material.x + material.width);
    } else {
      assert.equal(panel.x + panel.width, page.viewportSize().width);
      assert.equal(await inspector.getByRole("button", { name: "Close sidebar" }).isVisible(), true);
    }
  }
  return { toggle, inspector };
}

async function assertCompactToolbar(page, desktop = false) {
  const toolbar = page.locator(".meeting-toolbar");
  const archive = toolbar.getByRole("button", { name: "Meeting archive" });
  const title = toolbar.getByText("Spool", { exact: true });
  const record = toolbar.getByRole("button", { name: "Record", exact: true });
  assert.equal(await toolbar.getByText("Meetings", { exact: true }).isVisible(), false);
  const bounds = await toolbar.boundingBox();
  const center = bounds.y + bounds.height / 2;
  let left = desktop ? 98 : 0;
  const inspector = toolbar.getByRole("button", { name: "Meeting details" });
  const controls = desktop ? [archive, title, record] : [archive, title];
  if (await inspector.isVisible()) controls.push(inspector);
  for (const control of controls) {
    const box = await control.boundingBox();
    assert.ok(box.x >= left, "Controls follow the title bar inset and reading order");
    assert.ok(Math.abs(box.y + box.height / 2 - center) <= 1, "Controls share one row");
    left = box.x + box.width;
  }
  assert.ok(left <= page.viewportSize().width, "Controls stay within the viewport");
  if (desktop) {
    assert.equal(await record.innerText(), "Record");
    assert.equal(await record.getByText("Record", { exact: true }).isVisible(), true);
    assert.equal(await record.locator("svg").isVisible(), true);
  }
}

let browser;
try {
  await server.listen();
  const url = `http://127.0.0.1:${server.httpServer.address().port}`;
  browser = await chromium.launch({ channel: "chrome", headless: true });
  for (const desktop of [false, true]) {
    const context = await browser.newContext({
      viewport: { width: desktop ? 1250 : 390, height: 850 },
      serviceWorkers: "block",
      locale: "en-US",
    });
    try {
      await context.addInitScript(
        ({ account, meeting, project, desktop }) => {
          localStorage.setItem(
            "spool.ui-preferences.v1",
            JSON.stringify({ language: "en", theme: "light" }),
          );
          window.WebSocket = class extends EventTarget {
            readyState = 0;
            constructor() {
              super();
              setTimeout(() => {
                if (this.readyState !== 0) return;
                this.readyState = 1;
                this.onopen?.();
                this.onmessage?.({ data: '{"type":"ready"}' });
              });
            }
            send() {}
            close() {
              this.readyState = 3;
            }
          };
          if (!desktop) return;
          window.spoolDesktop = true;
          window.spoolMeetingStatus = "recording";
          window.spoolMeetingID = meeting;
          window.spoolMeetingElapsed = 3000;
          window.spoolWaveform = [0, 25, 70, 10];
          window.spoolMeetingCalls = [];
          window.mygo = { platform: "darwin" };
          document.addEventListener("DOMContentLoaded", () => {
            document.documentElement.dataset.desktopPlatform = "darwin";
            document.documentElement.style.setProperty("--desktop-controls-left", "82px");
          }, { once: true });
          window.spoolReplyToMeeting = (target) => {
            const q = new URL(target).searchParams;
            const action = q.get("action");
            if (
              q.get("account") !== account ||
              q.get("project") !== (location.pathname === "/" ? "" : project)
            )
              throw new Error("Wrong meeting scope");
            if (action === "status" && window.spoolHoldStatus) {
              window.spoolPendingStatus = target;
              return;
            }
            if (action === "resume" && window.spoolHoldResume) {
              window.spoolPendingResume = target;
              return;
            }
            if (action !== "status") {
              window.spoolMeetingCalls.push(action);
              window.spoolMeetingStatus = {
                start: "recording",
                pause: "paused",
                resume: "recording",
                stop: "stopping",
                retry: "stopping",
              }[action];
              if (action === "start") window.spoolMeetingID = undefined;
              if (action === "discard" && q.get("local_id") !== "local-job-123")
                throw new Error("Wrong local recording");
            }
            window.dispatchEvent(
              new CustomEvent("spool:meeting-reply", {
                detail: {
                  id: q.get("id"),
                  snapshot: {
                    supported: true,
                    state: window.spoolMeetingStatus && {
                      id: window.spoolMeetingID,
                      project,
                      status: window.spoolMeetingStatus,
                      elapsed_ms: window.spoolMeetingElapsed,
                      uploaded_ms: 2000,
                      pending_ms: window.spoolMeetingElapsed - 2000,
                      waveform: window.spoolWaveform,
                      can_retry: !!window.spoolMeetingRejected,
                      ...(window.spoolMeetingRejected &&
                        action !== "discard" && {
                          error: "The server rejected this meeting recording",
                          can_discard: true,
                          local_id: "local-job-123",
                        }),
                    },
                  },
                },
              }),
            );
          };
        },
        { account, meeting, project, desktop },
      );
      const page = await context.newPage();
      if (desktop) {
        await context.route("**/__desktop/project-plugin?*", (route) =>
          route.fulfill({ status: 204 }),
        );
        await context.route("**/__desktop/remote-desktop-close", (route) =>
          route.fulfill({ status: 204 }),
        );
        await context.route("**/__desktop/meeting?*", async (route) => {
          const request = route.request();
          await route.fulfill({ status: 204 });
          await request.frame().evaluate((target) => {
            window.spoolReplyToMeeting(target);
          }, request.url());
        });
      }
      const errors = [],
        writes = [];
      page.on("pageerror", (error) => errors.push(String(error)));
      page.on("console", (msg) => {
        if (msg.text().startsWith("Spool rendering failed"))
          console.error(msg.text());
      });
      page.setDefaultTimeout(9000);
      let signedInAs = account,
        title = summary.title,
        readOnly = false,
        rejectPatch = false,
        notesBackend,
        notesID = notes,
        detailNotesID = notes,
        notesStatus = desktop ? "running" : "completed",
        availableAgents = desktop ? ["codex"] : [],
        agentsError = desktop ? 0 : 503,
        rejectNotes = !desktop,
        canEditPlanning = false,
        failOnce = !desktop,
        projectRevoked = false,
        meetingsUnsupported = false,
        explicitCapability,
        archiveMissingOnce = false,
        archiveMissing = false,
        projectProbe,
        notesRevoked = false;
      const savedDrafts = new Map();
      let segments = [
        {
          id: "segment-a",
          start_ms: 0,
          end_ms: 1000,
          text: "The meeting is ready",
          speaker: "speaker-a",
        },
        {
          id: "segment-b",
          start_ms: 3000,
          end_ms: 4000,
          text: "Review the upload",
          speaker: "speaker-b",
        },
      ];
      const projects = [
        { id: project, name: "Spool", can_create: true },
        { id: "project-987", name: "Another project", can_create: true },
      ];
      const chats = [
        {
          id: "chat-project-123",
          title: "Spool chat",
          project_id: project,
          status: "idle",
        },
        {
          id: "chat-project-987",
          title: "Another chat",
          project_id: projects[1].id,
          status: "idle",
        },
      ].map((chat, index) => ({
        ...chat,
        user_id: account,
        backend: "codex",
        turns: [],
        updated_at: 100 - index,
        transcript: { parts: [] },
      }));
      await context.route("**/api/**", async (route) => {
        const request = route.request(),
          endpoint = new URL(request.url());
        const json = (value, status = 200) =>
          route.fulfill({ json: value, status });
        if (endpoint.pathname === "/api/me")
          return json({
            user: { id: signedInAs, nickname: "Reviewer" },
            csrf: "fixture",
            meetings_api: explicitCapability,
          });
        const visibleProjects = projectRevoked ? projects.slice(1) : projects;
        if (endpoint.pathname === "/api/projects") {
          if (projectProbe) await projectProbe;
          return json(visibleProjects);
        }
        if (endpoint.pathname === "/api/navigation")
          return json({
            projects: visibleProjects,
            chats: projectRevoked ? chats.slice(1) : chats,
            sidebar: { revision: 1, pinned: [] },
          });
        if (endpoint.pathname === "/api/message-events") return route.abort();
        if (endpoint.pathname === "/api/profiles")
          return json({ revision: 1, people: [] });
        if (endpoint.pathname === "/api/version")
          return json({ version: "fixture" });
        if (
          ["/api/agents", "/api/federation/agents"].includes(endpoint.pathname)
        )
          return json([]);
        const chat = chats.find((chat) =>
          endpoint.pathname.startsWith(`/api/chats/${chat.id}`),
        );
        if (chat && endpoint.pathname.endsWith("/events"))
          return route.fulfill({
            contentType: "text/event-stream",
            body: `event: snapshot\ndata: ${JSON.stringify(chat)}\n\n`,
          });
        if (chat && endpoint.pathname.endsWith("/workspace"))
          return json({ path: "/work", kind: "main", available: true });
        if (chat && endpoint.pathname === `/api/chats/${chat.id}`)
          return json(chat);
        if (!endpoint.pathname.startsWith(base)) return json({});
        assert.equal(endpoint.searchParams.get("account"), account);
        if (signedInAs !== account)
          return json({ error: "This window belongs to another account" }, 403);
        if (projectRevoked || meetingsUnsupported)
          return json({ error: "Project plugin is unavailable" }, 404);
        if (endpoint.pathname === base && (archiveMissing || archiveMissingOnce)) {
          archiveMissingOnce = false;
          return json({ error: "Project plugin is unavailable" }, 404);
        }
        if (endpoint.pathname === base)
          return json({
            meetings: [
              { ...summary, title },
              { ...summary, id: newMeeting, title: "New meeting" },
            ],
            can_record: !readOnly,
            can_manage_recordings: !readOnly,
          });
        if (endpoint.pathname === `${base}/${newMeeting}`)
          return json({
            ...summary,
            id: newMeeting,
            title: "New meeting",
            segments: [],
            chunks: [],
            speakers: {},
          });
        const detail = {
          ...summary,
          title,
          segments: segments.slice(0, 1),
          next_segment_cursor: "0.1000.segment-a",
          chunks: [{ seq: 1, offset_ms: 0, duration_ms: 1000 }],
          next_chunk_seq: 1,
          speakers: { "speaker-a": "Ada", "speaker-b": "Sam" },
          ...(notesBackend ? { notes_chat_id: detailNotesID } : {}),
        };
        if (endpoint.pathname === `${base}/${meeting}`) {
          if (request.method() === "PATCH") {
            const values = request.postDataJSON();
            assert.equal(request.headers()["x-csrf-token"], "fixture");
            if (rejectPatch)
              return json({ error: "Invalid meeting edit" }, 400);
            writes.push(["patch", values]);
            if (values.title) title = values.title;
            if (values.segment_id)
              segments = segments.map((item) =>
                item.id === values.segment_id
                  ? { ...item, speaker: values.segment_speaker }
                  : item,
              );
            return json({ ...detail, title, segments });
          }
          if (failOnce) {
            failOnce = false;
            return json({ error: "Temporary error" }, 503);
          }
          return json(detail);
        }
        if (endpoint.pathname === `${base}/${meeting}/chunks`) {
          assert.equal(endpoint.searchParams.get("after"), "1");
          return json({
            chunks: [
              { seq: 2, offset_ms: 999, duration_ms: 1000 },
              { seq: 4, offset_ms: 3000, duration_ms: 1000 },
            ],
          });
        }
        if (endpoint.pathname === `${base}/${meeting}/segments`) {
          assert.equal(endpoint.searchParams.get("after"), "0.1000.segment-a");
          return json({ segments: segments.slice(1) });
        }
        if (endpoint.pathname.includes("/audio/"))
          return route.fulfill({ body: wav, contentType: "audio/wav" });
        if (endpoint.pathname === `${base}/${meeting}/notes/drafts`) {
          assert.equal(request.method(), "POST");
          assert.equal(request.headers()["x-csrf-token"], "fixture");
          const input = request.postDataJSON();
          assert.equal(input.notes_chat_id, notesID);
          assert.equal(input.suggestion_index, 0);
          writes.push(["draft", input]);
          savedDrafts.set(notesID, { 0: "kanban-item-123" });
          return json({ id: "kanban-item-123" });
        }
        if (endpoint.pathname === `${base}/${meeting}/notes/agents`) {
          assert.equal(request.method(), "GET");
          if (agentsError)
            return json(
              { error: "Could not load available Agents." },
              agentsError,
            );
          return json({
            agents: availableAgents.map((backend) => ({ backend })),
          });
        }
        if (endpoint.pathname === `${base}/${meeting}/notes`) {
          if (request.method() === "POST") {
            assert.equal(request.headers()["x-csrf-token"], "fixture");
            const input = request.postDataJSON();
            assert.deepEqual(
              input,
              input.retry_chat_id
                ? { backend: "claude", retry_chat_id: notes }
                : { backend: desktop ? "codex" : "claude" },
            );
            writes.push(["notes", input]);
            if (rejectNotes) {
              availableAgents = ["codex"];
              return json({ error: "Selected Agent is unavailable" }, 409);
            }
            if (input.retry_chat_id) {
              notesID = retriedNotes;
              notesStatus = "running";
            }
            notesBackend = input.backend;
            return json({ notes_chat_id: notesID }, 202);
          }
          assert.ok(notesBackend);
          if (notesRevoked)
            return json({ error: "Meeting notes are unavailable" }, 404);
          return json({
            notes_chat_id: notesID,
            backend: notesBackend,
            status: notesStatus,
            can_edit: canEditPlanning,
            ...(notesStatus === "completed" && {
              notes: "Keep the transcript unchanged.",
              saved_drafts: savedDrafts.get(notesID),
              task_suggestions: [
                {
                  title: "Review uploads",
                  description: "Check the draft before saving.",
                },
              ],
            }),
          });
        }
        return json({ error: "Unknown meeting route" }, 404);
      });
      const entry =
        url +
        "/meetings.html?" +
        new URLSearchParams({
          project,
          account,
          ...(desktop ? {} : { meeting }),
        });
      meetingsUnsupported = true;
      await page.goto(entry);
      const serverUnavailable = page.getByRole("alert").filter({
        hasText: "Meetings are unavailable on this server. Make sure the server is running Spool 0.1.41 or later, then try again.",
      });
      await serverUnavailable.waitFor();
      assert.equal(await page.getByText("Project is unavailable", { exact: true }).count(), 0);
      meetingsUnsupported = false;
      await page.getByRole("button", { name: "Retry", exact: true }).click();
      const meetingHeading = page.getByRole("heading", { name: title, exact: true });
      await meetingHeading.waitFor();
      // A transient 404 on a server without the capability field must recover.
      const probe = Promise.withResolvers();
      projectProbe = probe.promise;
      archiveMissingOnce = true;
      const checking = page.waitForRequest((request) => new URL(request.url()).pathname === "/api/projects");
      await page.evaluate(() => window.dispatchEvent(new Event("focus")));
      try {
        await checking;
        await meetingHeading.waitFor({ state: "detached" });
        assert.equal(await page.getByRole("button", { name: "Edit title" }).count(), 0);
      } finally {
        projectProbe = undefined;
        probe.resolve();
      }
      await meetingHeading.waitFor();
      assert.equal(await serverUnavailable.count(), 0);

      // A server that advertises meetings must never be presented as out of date.
      explicitCapability = true;
      archiveMissing = true;
      await page.evaluate(() => window.dispatchEvent(new Event("focus")));
      const archiveAlert = page.locator(".meeting-detail").getByRole("alert");
      await archiveAlert.waitFor();
      assert.equal(await serverUnavailable.count(), 0);
      assert.equal(await meetingHeading.count(), 0);
      if (desktop) {
        await page.getByRole("button", { name: "Stop recording" }).click();
        assert.equal((await page.evaluate(() => window.spoolMeetingCalls)).at(-1), "stop");
        await page.evaluate(() => {
          window.spoolMeetingStatus = "recording";
          window.spoolMeetingCalls.length = 0;
        });
      }
      archiveMissing = false;
      if (desktop) await page.evaluate(() => window.dispatchEvent(new Event("focus")));
      else await archiveAlert.getByRole("button", { name: "Retry" }).click();
      await meetingHeading.waitFor();
      const generate = page.getByRole("button", {
        name: generateLabel,
        exact: true,
      });
      const confirm = page.getByRole("dialog", { name: generateLabel });
      const submit = confirm.getByRole("button", {
        name: generateLabel,
        exact: true,
      });
      const codex = confirm.getByRole("radio", { name: "Codex" });
      const claude = confirm.getByRole("radio", { name: "Claude Code" });
      const tasksTab = page.getByRole("button", { name: "Suggested tasks" });
      const notesTab = page.getByRole("button", { name: "Notes", exact: true });
      const noteRequests = () => writes.filter(([kind]) => kind === "notes");
      if (!desktop) {
        const { toggle } = await assertInspector(page, false);
        await toggle.click();
        const { inspector } = await assertInspector(page, true);
        await captureMeeting(page, "web-inspector-390");
        await inspector.getByRole("button", { name: "Rename Ada" }).click();
        const rename = page.getByRole("dialog");
        assert.equal(await rename.getByRole("textbox").inputValue(), "Ada");
        await rename.getByRole("button", { name: "Cancel" }).click();
        await inspector.getByRole("button", { name: "Close sidebar" }).press("Escape");
        await assertInspector(page, false);
        assert.equal(await toggle.evaluate((button) => button === document.activeElement), true);
      }
      if (desktop) {
        const mic = page.getByRole("figure", { name: "Microphone level" });
        const player = page.getByRole("region", { name: "Recording playback" });
        const clock = page.locator(".meeting-capture-clock");
        await mic.waitFor();
        const bars = mic.locator(".meeting-microphone-bars");
        const heights = await bars.locator("i").evaluateAll((items) =>
          items.map((bar) => Math.round(bar.getBoundingClientRect().height)),
        );
        assert.deepEqual(heights, [2, 11, 31, 4]);
        const [track, newest] = await Promise.all([
          bars.boundingBox(),
          bars.locator("i").last().boundingBox(),
        ]);
        assert.ok(Math.abs(newest.x + newest.width / 2 - (track.x + track.width * (39.5 / 40))) < 1);
        assert.match(await clock.innerText(), /Recorded time\s+00:03/);
        assert.equal(await player.count(), 0);
        assert.equal(
          await page
            .getByRole("button", { name: "00:03", exact: true })
            .count(),
          0,
        );
        await page.evaluate(() => {
          window.spoolMeetingElapsed = 4000;
          window.spoolWaveform = [3, 10, 23, 48, 70, 43, 56, 31, 16, 9, 3, 3, 13, 36, 54, 29, 75, 57, 22, 14,
            8, 4, 6, 19, 34, 62, 80, 52, 26, 39, 20, 12, 4, 8, 28, 49, 71, 53, 32, 18];
        });
        await clock.getByText("00:04").waitFor();
        const { toggle } = await assertInspector(page, true);
        await page.mouse.move(0, 0);
        await captureMeeting(page, "desktop-recording-1250");
        await toggle.click();
        await assertInspector(page, false);
        await page.setViewportSize({ width: 480, height: 850 });
        await assertInspector(page, false);
        const pause = page.getByRole("button", { name: "Pause recording" });
        await pause.waitFor();
        const controls = await pause.boundingBox();
        assert.ok(controls.y + controls.height <= page.viewportSize().height);
        await captureMeeting(page, "desktop-recording-480");
        await toggle.click();
        const narrowInspector = (await assertInspector(page, true)).inspector;
        await captureMeeting(page, "desktop-inspector-480");
        await narrowInspector.getByRole("button", { name: "Close sidebar" }).click();
        await assertInspector(page, false);
        await mic.waitFor();
        await clock.getByText("00:04").waitFor();
        await pause.waitFor();
        assert.deepEqual(await page.evaluate(() => window.spoolMeetingCalls), []);
        await page.setViewportSize({ width: 1250, height: 850 });
        await page.evaluate(() => {
          window.spoolHoldStatus = true;
        });
        await page.waitForFunction(() => !!window.spoolPendingStatus);
        await page.getByRole("button", { name: "Pause recording" }).click();
        assert.deepEqual(
          await page.evaluate(() => window.spoolMeetingCalls),
          [],
        );
        await page.evaluate(() => {
          window.spoolHoldStatus = false;
          window.spoolReplyToMeeting(window.spoolPendingStatus);
          window.dispatchEvent(new Event("focus"));
          document.dispatchEvent(new Event("visibilitychange"));
        });
        await page.getByRole("button", { name: "Resume recording" }).waitFor();
        assert.match(await clock.innerText(), /Recorded time\s+00:04/);
        assert.equal(await mic.isVisible(), true);
        assert.equal(await player.count(), 0);
        await page.evaluate(() => {
          window.spoolHoldResume = true;
        });
        await page.getByRole("button", { name: "Resume recording" }).click();
        const waitingForMic = page.getByRole("status").filter({
          hasText: "Allow microphone access if macOS asks.",
        });
        await waitingForMic.waitFor();
        assert.equal(
          await page
            .getByRole("button", { name: "Resume recording" })
            .isEnabled(),
          false,
        );
        await page.waitForFunction(() => !!window.spoolPendingResume);
        await page.evaluate(() => {
          window.spoolHoldResume = false;
          window.spoolReplyToMeeting(window.spoolPendingResume);
        });
        await waitingForMic.waitFor({ state: "hidden" });
        await page.getByRole("button", { name: "Pause recording" }).waitFor();
        await page.getByRole("button", { name: "Stop recording" }).click();
        await page
          .getByRole("region", { name: "Stopping", exact: true })
          .waitFor();
        await player.waitFor();
        assert.equal(await mic.count(), 0);
        await page
          .getByRole("button", { name: "00:03", exact: true })
          .waitFor();
        assert.deepEqual(await page.evaluate(() => window.spoolMeetingCalls), [
          "pause",
          "resume",
          "stop",
        ]);
        await notesTab.click();
        await generate.click();
        await codex.waitFor();
        assert.equal(await claude.count(), 0);
        assert.equal(await codex.isChecked(), false);
        assert.equal(await submit.isEnabled(), false);
        await codex.check();
        assert.deepEqual(noteRequests(), []);
        await submit.click();
        await page
          .getByText("Generating notes and tasks…", { exact: true })
          .waitFor();
        await tasksTab.click();
        await page
          .getByText("Generating notes and tasks…", { exact: true })
          .waitFor();
        notesStatus = "failed";
        await page.evaluate(() => window.dispatchEvent(new Event("focus")));
        await page
          .getByText("Could not generate meeting notes and tasks.", {
            exact: true,
          })
          .waitFor();
        assert.equal(await generate.count(), 0);
        assert.equal(
          await page.getByRole("link", { name: "Open notes chat" }).isVisible(),
          true,
        );
        assert.deepEqual(noteRequests(), [["notes", { backend: "codex" }]]);
        const retryNotes = "Retry notes and tasks";
        availableAgents = ["claude"];
        await page.getByRole("button", { name: retryNotes }).click();
        const retryDialog = page.getByRole("dialog", { name: retryNotes });
        await retryDialog.getByRole("radio", { name: "Claude Code" }).check();
        await retryDialog.getByRole("button", { name: retryNotes }).click();
        await page
          .getByText("Generating notes and tasks…", { exact: true })
          .waitFor();
        assert.equal(
          await page
            .getByRole("link", { name: "Open notes chat" })
            .getAttribute("href"),
          `/?chat=${retriedNotes}`,
        );
        assert.deepEqual(noteRequests().at(-1), [
          "notes",
          { backend: "claude", retry_chat_id: notes },
        ]);
        detailNotesID = retriedNotes;

        await page.evaluate(() => {
          window.spoolMeetingStatus = undefined;
        });
        readOnly = true;
        await page.evaluate(() => window.dispatchEvent(new Event("focus")));
        const record = page.getByRole("button", {
          name: "Record",
          exact: true,
        });
        await page.getByText("Read-only", { exact: true }).waitFor();
        assert.equal(await record.isEnabled(), false);
        readOnly = false;
        await page.evaluate(() => window.dispatchEvent(new Event("focus")));
        await page.getByText("Read-only", { exact: true }).waitFor({ state: "hidden" });
        const toolbar = page.locator(".meeting-toolbar");
        const titleBox = await toolbar.getByText("Meetings", { exact: true }).boundingBox();
        const projectBox = await toolbar.getByText("Spool", { exact: true }).boundingBox();
        assert.ok(titleBox.x + titleBox.width <= projectBox.x, "Project name follows Meetings on wide screens");
        assert.equal(await record.innerText(), "Record");
        await captureMeeting(toolbar, "desktop-wide");
        await page.setViewportSize({ width: 480, height: 850 });
        await assertCompactToolbar(page, true);
        await captureMeeting(toolbar, "desktop-narrow");
        const archived = page.getByRole("button", { name: /Design review/ });
        const archive = toolbar.getByRole("button", { name: "Meeting archive" });
        await archive.click();
        assert.equal(await archive.getAttribute("aria-expanded"), "true");
        await archived.click();
        assert.equal(await archive.getAttribute("aria-expanded"), "false");
        await record.click();
        await page.setViewportSize({ width: 1250, height: 850 });
        await mic.waitFor();
        await page.getByRole("button", { name: "Pause recording" }).waitFor();
        assert.equal(
          await page.getByRole("heading", { name: "Design review" }).count(),
          0,
        );
        assert.equal(await archived.getAttribute("aria-current"), null);
        await page.evaluate((id) => {
          window.spoolMeetingID = id;
        }, newMeeting);
        await page
          .getByRole("heading", { name: "New meeting", exact: true })
          .waitFor();
        assert.equal(
          await page
            .getByRole("button", { name: "Pause recording" })
            .isVisible(),
          true,
        );

        await page.evaluate(() => {
          window.spoolMeetingStatus = "stopping";
          window.spoolMeetingRejected = true;
          window.dispatchEvent(new Event("focus"));
        });
        const discardLabel = "Discard local recording";
        const discard = page.getByRole("button", { name: discardLabel });
        await discard.click();
        const discardDialog = page.getByRole("dialog", { name: discardLabel });
        await discardDialog
          .getByText(/Audio already uploaded to the server will be kept/)
          .waitFor();
        await discardDialog.getByRole("button", { name: "Cancel" }).click();
        assert.ok(
          !(await page.evaluate(() => window.spoolMeetingCalls)).includes(
            "discard",
          ),
        );
        await discard.click();
        await discardDialog.getByRole("button", { name: discardLabel }).click();
        await record.waitFor();
        assert.equal(
          (await page.evaluate(() => window.spoolMeetingCalls)).at(-1),
          "discard",
        );
        await page.goto(url + "/");
        await page
          .locator(".recents .nav-chat-open")
          .filter({ hasText: "Spool chat" })
          .click();
        const headingIndicator = page
          .locator(".heading-project")
          .getByRole("button", { name: "Recording · Return to meeting" });
        const sidebarIndicator = page
          .locator(".project-row-name")
          .getByRole("button", { name: "Recording · Return to meeting" });
        for (const [indicator, clickOptions] of [
          [headingIndicator, { modifiers: ["ControlOrMeta"] }],
          [sidebarIndicator, { button: "middle" }],
        ]) {
          const opened = page.waitForRequest(
            (request) =>
              new URL(request.url()).pathname === "/__desktop/project-plugin",
          );
          await indicator.click(clickOptions);
          const query = new URL((await opened).url()).searchParams;
          assert.equal(query.get("plugin"), "meetings");
          assert.equal(query.get("conversation"), meeting);
          assert.equal(context.pages().length, 1);
        }
        await page
          .getByRole("button", { name: "Another chat" })
          .first()
          .click();
        await page
          .locator(".heading-project-name", { hasText: "Another project" })
          .waitFor();
        await headingIndicator.waitFor({ state: "detached" });
        await sidebarIndicator.waitFor();

        await page.goto(entry);
        await page.getByRole("heading", { name: title, exact: true }).waitFor();
        projectRevoked = true;
        await page.evaluate(() => window.dispatchEvent(new Event("focus")));
        await page
          .getByRole("alert")
          .filter({ hasText: /^Project is unavailable$/ })
          .waitFor();
        assert.equal(await page.getByRole("heading", { name: title, exact: true }).count(), 0);
        await page.goto(entry);
        await page.getByRole("alert").filter({ hasText: /^Project is unavailable$/ }).waitFor();
        assert.equal(await page.getByRole("button", { name: "Record", exact: true }).count(), 0);
        await page.goto(url + "/");
        await page.evaluate(() => {
          window.spoolMeetingStatus = "stopping";
          window.spoolMeetingRejected = true;
          window.dispatchEvent(new Event("focus"));
        });
        const queue = page.getByRole("button", { name: "Local recordings" });
        await queue.click();
        await page
          .getByRole("dialog", { name: "Local recordings" })
          .getByRole("button", { name: discardLabel })
          .click();
        await queue.waitFor({ state: "detached" });
        assert.equal(
          (await page.evaluate(() => window.spoolMeetingCalls)).at(-1),
          "discard",
        );
      } else {
        await page.setViewportSize({ width: 320, height: 850 });
        await assertCompactToolbar(page);
        await page.setViewportSize({ width: 390, height: 850 });
        assert.equal(
          await page
            .getByText("Some parts of the recording are missing.")
            .isVisible(),
          true,
        );
        assert.equal(
          await page.getByRole("figure", { name: "Microphone level" }).count(),
          0,
        );
        assert.equal(
          await page
            .getByRole("button", { name: "Record", exact: true })
            .count(),
          0,
        );
        await page.getByRole("button", { name: "Meeting archive" }).click();
        await page.getByRole("button", { name: /Design review/ }).click();
        const overlappingAudio = page.waitForRequest((request) =>
          new URL(request.url()).pathname.endsWith("/audio/2"),
        );
        await page.getByRole("button", { name: "Play recording" }).click();
        await overlappingAudio;
        await page.getByRole("button", { name: "Pause playback" }).waitFor();
        await page.locator("audio").evaluate((audio) => audio.pause());
        // 外部暂停后第一次点击必须直接恢复，而不是再发一个暂停。
        const play = page.getByRole("button", { name: "Play recording" });
        await play.click();
        await page.getByRole("button", { name: "Pause playback" }).click();
        await page
          .getByRole("searchbox", { name: "Search transcript" })
          .fill("upload");
        assert.equal(await page.getByText("The meeting is ready").count(), 0);
        const audio = page.waitForRequest((request) =>
          new URL(request.url()).pathname.endsWith("/audio/4"),
        );
        await page.getByRole("button", { name: "00:03", exact: true }).click();
        assert.equal(
          new URL((await audio).url()).searchParams.get("account"),
          account,
        );
        await page
          .getByRole("slider", { name: "Seek recording" })
          .evaluate((element) => {
            if (element.value !== "3000")
              throw new Error(`Unexpected seek position ${element.value}`);
          });
        await page.getByRole("button", { name: "Play recording" }).click();
        await page.getByRole("button", { name: "Pause playback" }).waitFor();
        await page.locator("audio").evaluate((node) => {
          window.spoolPreviousAudio = node;
        });
        await page.getByRole("button", { name: "Meeting archive" }).click();
        await page.getByRole("button", { name: /New meeting/ }).click();
        await page
          .getByRole("heading", { name: "New meeting", exact: true })
          .waitFor();
        assert.deepEqual(
          await page.evaluate(() => {
            const old = window.spoolPreviousAudio;
            return [old.isConnected, old.paused, old.hasAttribute("src")];
          }),
          [false, true, false],
        );
        await page.getByRole("button", { name: "Meeting archive" }).click();
        await page.getByRole("button", { name: /Design review/ }).click();
        await page.getByRole("button", { name: "Edit title" }).click();
        await page
          .getByRole("textbox", { name: "Edit title" })
          .fill("Renamed meeting");
        await page.getByRole("button", { name: "Save", exact: true }).click();
        await page
          .getByRole("heading", { name: "Renamed meeting", exact: true })
          .waitFor();
        await page
          .getByRole("combobox", { name: "Change speaker at 00:00" })
          .selectOption(":new");
        const speakerDialog = page.getByRole("dialog", { name: "Speakers" });
        const speakerName = speakerDialog.getByRole("textbox");
        const speakerSave = speakerDialog.getByRole("button", {
          name: "Save",
          exact: true,
        });
        await speakerName.fill("会".repeat(43));
        await speakerDialog
          .getByRole("alert")
          .filter({ hasText: "Enter up to 128 UTF-8 bytes." })
          .waitFor();
        assert.equal(await speakerSave.isEnabled(), false);
        rejectPatch = true;
        await speakerName.fill("会".repeat(42) + "ab");
        await speakerSave.click();
        await speakerDialog
          .getByRole("alert")
          .filter({ hasText: "Invalid meeting edit" })
          .waitFor();
        await speakerDialog.getByRole("button", { name: "Cancel" }).click();
        assert.equal(await page.getByText("Invalid meeting edit").count(), 0);
        await page.getByRole("button", { name: "Edit title" }).click();
        const titleDialog = page.getByRole("dialog", { name: "Edit title" });
        assert.equal(await titleDialog.getByRole("alert").count(), 0);
        await titleDialog.getByRole("button", { name: "Cancel" }).click();
        rejectPatch = false;
        await notesTab.click();
        await generate.click();
        await confirm
          .getByRole("alert")
          .filter({ hasText: "Could not load available Agents." })
          .waitFor();
        assert.equal(await submit.isEnabled(), false);
        for (const status of [403, 404]) {
          agentsError = status;
          const listing = page.waitForResponse(
            (response) =>
              new URL(response.url()).pathname.endsWith("/notes/agents") &&
              response.status() === status,
          );
          await confirm.getByRole("button", { name: "Retry" }).click();
          await listing;
          await confirm
            .getByRole("alert")
            .filter({ hasText: "Could not load available Agents." })
            .waitFor();
          assert.equal(await submit.isEnabled(), false);
        }
        agentsError = 0;
        await confirm.getByRole("button", { name: "Retry" }).click();
        await confirm
          .getByText(
            "No Agents are available to generate notes and suggested tasks.",
          )
          .waitFor();
        assert.equal(await submit.isEnabled(), false);
        assert.deepEqual(noteRequests(), []);

        availableAgents = ["codex", "claude"];
        await confirm.getByRole("button", { name: "Retry" }).click();
        await claude.waitFor();
        assert.equal(await codex.isChecked(), false);
        assert.equal(await claude.isChecked(), false);
        assert.equal(await submit.isEnabled(), false);
        await claude.check();
        await confirm
          .getByText(
            /sent to Claude Code and its model provider.*No (?:original )?audio/,
          )
          .waitFor();
        const bounds = await confirm.boundingBox();
        assert.ok(bounds.x >= 0 && bounds.x + bounds.width <= 390);
        await confirm.getByRole("button", { name: "Cancel" }).click();
        await confirm.waitFor({ state: "hidden" });
        assert.deepEqual(noteRequests(), []);

        await tasksTab.click();
        await generate.click();
        await claude.waitFor();
        assert.equal(await claude.isChecked(), false);
        assert.equal(await submit.isEnabled(), false);
        await claude.check();
        assert.deepEqual(noteRequests(), []);
        await submit.click();
        await confirm
          .getByRole("alert")
          .filter({ hasText: "Selected Agent is unavailable" })
          .waitFor();
        await codex.waitFor();
        assert.equal(await claude.count(), 0);
        assert.equal(await codex.isChecked(), false);
        assert.equal(await submit.isEnabled(), false);
        assert.deepEqual(noteRequests(), [["notes", { backend: "claude" }]]);
        await page.keyboard.press("Escape");
        await confirm.waitFor({ state: "hidden" });

        rejectNotes = false;
        availableAgents = ["codex", "claude"];
        await generate.click();
        await claude.check();
        await submit.click();
        await page.getByText("Review uploads", { exact: true }).waitFor();
        await page
          .getByText("Generated by Claude Code", { exact: true })
          .waitFor();
        await notesTab.click();
        await page.getByText("Keep the transcript unchanged.").waitFor();
        await page
          .getByText("Generated by Claude Code", { exact: true })
          .waitFor();
        assert.equal(
          await page
            .getByRole("link", { name: "Open notes chat" })
            .getAttribute("href"),
          `/?chat=${notes}`,
        );
        assert.deepEqual(noteRequests(), [
          ["notes", { backend: "claude" }],
          ["notes", { backend: "claude" }],
        ]);
        await tasksTab.click();
        assert.equal(
          await page
            .getByRole("button", { name: "Review Kanban draft" })
            .count(),
          0,
        );
        canEditPlanning = true;
        await page.evaluate(() => window.dispatchEvent(new Event("focus")));
        await page.getByRole("button", { name: "Review Kanban draft" }).click();
        const draft = page.getByRole("dialog", { name: "Review Kanban draft" });
        await draft
          .getByRole("textbox", { name: "Title" })
          .fill("Review recording upload");
        assert.deepEqual(
          writes.map(([kind]) => kind),
          ["patch", "notes", "notes"],
        );
        await draft.getByRole("button", { name: "Save Kanban draft" }).click();
        await page.getByRole("status").filter({ hasText: "Saved" }).waitFor();
        assert.deepEqual(writes.at(-1), [
          "draft",
          {
            title: "Review recording upload",
            description: "Check the draft before saving.",
            notes_chat_id: notes,
            suggestion_index: 0,
          },
        ]);
        await page.reload();
        await tasksTab.click();
        await page.getByRole("status").filter({ hasText: "Saved" }).waitFor();
        assert.equal(writes.filter(([kind]) => kind === "draft").length, 1);
        notesRevoked = true;
        await page.evaluate(() => window.dispatchEvent(new Event("focus")));
        await page
          .getByText("Meeting notes are unavailable", { exact: true })
          .waitFor();
        await page
          .getByRole("link", { name: "Open notes chat" })
          .waitFor({ state: "detached" });
        assert.equal(
          await page.getByText("Review uploads", { exact: true }).count(),
          0,
        );
        signedInAs = "different-account";
        await page.evaluate(() => window.dispatchEvent(new Event("focus")));
        await page
          .getByText("This window belongs to another account")
          .waitFor();
        assert.equal(await page.getByText("Renamed meeting").count(), 0);
      }
      assert.deepEqual(errors, []);
    } catch (error) {
      console.error(
        "Browser diagnostics",
        await context
          .pages()[0]
          ?.locator("body")
          .innerText()
          .then((text) => text.slice(0, 3000))
          .catch(() => "unavailable"),
      );
      throw error;
    } finally {
      await context.close();
    }
  }
  console.log(
    "Meetings browser: playback, reconnect, edits, Agent selection and consent, notes and drafts, account invalidation, and Desktop recording scope passed.",
  );
} finally {
  await browser?.close();
  for (const close of cleanup.reverse()) await close();
}
