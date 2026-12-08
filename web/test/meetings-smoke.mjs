// Run with: sh tools/run.sh meetings-browser bun web/test/meetings-smoke.mjs
// For UI PNGs only, pass --ui-screenshots and set SPOOL_MEETINGS_ARTIFACTS.
import assert from "node:assert/strict";
import { mkdir } from "node:fs/promises";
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
const screenshotOutput = process.env.SPOOL_MEETINGS_ARTIFACTS;
const uiScreenshots = process.argv.includes("--ui-screenshots");
if (uiScreenshots) assert.ok(screenshotOutput, "Set SPOOL_MEETINGS_ARTIFACTS for UI screenshots");
if (screenshotOutput) await mkdir(screenshotOutput, { recursive: true });
const cleanup = [];
const notesStreams = new Map();
const screenshotNotesStream = {
  name: "meetings-screenshot-notes-stream",
  configureServer(server) {
    server.middlewares.use((req, res, next) => {
      const chat = notesStreams.get(req.url?.split("?", 1)[0]);
      if (!chat) return next();
      res.writeHead(200, { "Content-Type": "text/event-stream", "Cache-Control": "no-store" });
      // Leave the connection open until the browser context closes, as in production.
      res.write(`event: snapshot\ndata: ${JSON.stringify(chat)}\n\n`);
    });
  },
};
const server = await createTestViteServer(
  { after: (fn) => cleanup.push(fn) },
  {
    configFile: false,
    root: fileURLToPath(new URL("../", import.meta.url)),
    plugins: [react(), mockDesktopNavigation(), ...(uiScreenshots ? [screenshotNotesStream] : [])],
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
const codexModel = "fixture-codex";
const claudeModel = "fixture-claude";
const recordingWaveform = [3, 10, 23, 48, 70, 43, 56, 31, 16, 9, 3, 3, 13, 36, 54, 29, 75, 57, 22, 14,
  8, 4, 6, 19, 34, 62, 80, 52, 26, 39, 20, 12, 4, 8, 28, 49, 71, 53, 32, 18];
const notesSelection = (backend, cliDefault = false) => ({
  backend,
  model: cliDefault ? "" : backend === "codex" ? codexModel : claudeModel,
  reasoning_effort: cliDefault ? "" : "high",
});
const notesCatalog = (backend) => {
  const model = backend === "codex" ? codexModel : claudeModel;
  return {
    defaultModel: model,
    defaultEffort: "",
    models: [{
      model,
      displayName: backend === "codex" ? "Codex fixture model" : "Claude fixture model",
      defaultReasoningEffort: "medium",
      supportedReasoningEfforts: ["medium", "high"].map((reasoningEffort) => ({ reasoningEffort })),
    }],
  };
};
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
  if (screenshotOutput) await view.screenshot({
    path: join(screenshotOutput, name + ".png"),
    animations: "disabled",
  });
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

async function assertArchiveAligned(page) {
  const archive = page.getByRole("complementary", { name: "Meeting archive" });
  const heading = archive.getByRole("heading", { name: "Meeting archive" });
  await heading.waitFor();
  const headingStart = await heading.evaluate((element) => {
    const text = document.createRange();
    text.selectNodeContents(element);
    return text.getBoundingClientRect().left;
  });
  for (const title of ["Design review", "New meeting"]) {
    const button = archive.getByRole("button", { name: new RegExp(title) });
    const icon = button.locator('svg[aria-hidden="true"]');
    assert.ok(await icon.isVisible());
    const [iconBounds, titleBounds, dateBounds, statusBounds] = await Promise.all([
      icon.boundingBox(), button.locator("strong").boundingBox(),
      button.locator(":scope > span").boundingBox(), button.locator("small").boundingBox(),
    ]);
    assert.ok(Math.abs(iconBounds.x - headingStart) < 1);
    assert.ok(iconBounds.x + iconBounds.width < titleBounds.x);
    assert.ok(Math.abs(dateBounds.x - titleBounds.x) < 1 && Math.abs(statusBounds.x - titleBounds.x) < 1);
    assert.equal(await icon.evaluate((element) => getComputedStyle(element).color),
      await button.locator("strong").evaluate((element) => getComputedStyle(element).color));
  }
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

async function assertUnavailableAudio(page, audioPath) {
  const player = page.getByRole("region", { name: "Recording playback" });
  const play = player.getByRole("button", { name: "Play recording" });
  const pause = player.getByRole("button", { name: "Pause playback" });
  const warning = player.getByRole("status").filter({ hasText: "Part of the recording is missing or damaged" });
  const error = player.getByRole("alert").filter({ hasText: "Could not play this audio." });
  const audio = player.locator("audio");
  await page.getByRole("button", { name: "Transcript", exact: true }).click();
  if (await pause.isVisible()) await pause.click();
  await player.getByRole("slider", { name: "Seek recording" }).press("End");
  const requests = [];
  const largeWav = Buffer.alloc(44 + 32_000 * 60);
  wav.copy(largeWav, 0, 0, 44);
  largeWav.writeUInt32LE(largeWav.length - 8, 4);
  largeWav.writeUInt32LE(largeWav.length - 44, 40);
  let failures = new Map();
  let holdProbe;
  const matcher = (target) => target.pathname.startsWith(audioPath);
  const respond = async (route) => {
    const request = route.request(), target = new URL(request.url());
    assert.equal(target.searchParams.get("account"), account);
    assert.match((await request.allHeaders()).cookie ?? "", /playback_session=fixture/);
    const seq = Number(target.pathname.slice(audioPath.length));
    requests.push([request.method(), seq]);
    const status = failures.get(seq);
    if (status === 0) return route.abort();
    if (request.method() === "HEAD" && holdProbe) await holdProbe.promise;
    if (status) return route.fulfill({ status }).catch((error) => {
      // The held probe may have been canceled by a seek.
      if (!holdProbe) throw error;
    });
    assert.equal(request.method(), "GET");
    const [, first, last] = /^bytes=(\d+)-(\d*)$/.exec(request.headers().range) ?? [];
    assert.ok(first, "The browser should request the WAV as media with a byte range");
    const start = Number(first), end = last ? Number(last) : largeWav.length - 1;
    return route.fulfill({
      status: 206,
      contentType: "audio/wav",
      headers: { "Content-Range": `bytes ${start}-${end}/${largeWav.length}`, "Accept-Ranges": "bytes" },
      body: largeWav.subarray(start, end + 1),
    });
  };
  await page.context().addCookies([{ name: "playback_session", value: "fixture", url: new URL(page.url()).origin }]);
  await page.route(matcher, respond);
  try {
    // Generic not found, no access, a transient storage error, and a transport
    // failure must all leave the playhead on the failed chunk and allow retries.
    for (const status of [404, 401, 403, 503, 0]) {
      failures = new Map([[1, status]]);
      requests.length = 0;
      await play.click();
      await error.waitFor();
      assert.deepEqual(requests, [["GET", 1], ["HEAD", 1]]);
      assert.equal(await warning.count(), 0);
    }
    // A delayed 410 for the old source must not affect the newly sought chunk.
    failures = new Map([[1, 410]]);
    holdProbe = Promise.withResolvers();
    const probing = page.waitForRequest((req) => req.method() === "HEAD" && new URL(req.url()).pathname === audioPath + "1");
    await play.click();
    await probing;
    await page.getByRole("button", { name: "00:03", exact: true }).click();
    await audio.evaluate((node) => {
      if (!node.src.includes("/audio/4?")) throw new Error("Seek did not change the audio source");
    });
    holdProbe.resolve();
    await pause.click();
    assert.equal(await warning.count(), 0);
    assert.equal(await error.count(), 0);

    // Paused seek stays paused; a later Play skips consecutive 410s and the gap.
    await page.getByRole("button", { name: "00:00", exact: true }).click();
    await warning.waitFor();
    assert.ok(await play.isVisible());
    assert.ok((await audio.getAttribute("src")).includes("/audio/1?"));
    holdProbe = undefined;
    failures.set(2, 410);
    requests.length = 0;
    const following = page.waitForRequest((req) => new URL(req.url()).pathname === audioPath + "4");
    await play.click();
    await following;
    await page.waitForFunction(() => {
      const node = document.querySelector(".meeting-player audio");
      return node.currentSrc.includes("/audio/4?") && !node.paused && node.currentTime > 0;
    });
    assert.deepEqual(requests, [["GET", 1], ["HEAD", 1], ["GET", 2], ["HEAD", 2], ["GET", 4]]);
    assert.equal(await error.count(), 0);
    assert.ok(await warning.isVisible());
    await pause.click();
    await player.getByRole("slider", { name: "Seek recording" }).press("End");
  } finally {
    holdProbe?.resolve();
    await page.unroute(matcher, respond);
  }
}

let browser;
try {
  await server.listen();
  const url = `http://127.0.0.1:${server.httpServer.address().port}`;
  browser = await chromium.launch({ channel: "chrome", headless: true });
  const surfaces = uiScreenshots
    ? [
        { desktop: false, width: 390, name: "pwa" },
        { desktop: false, width: 1250, name: "web" },
        { desktop: true, width: 1250, name: "desktop" },
      ]
    : [{ desktop: false, width: 390 }, { desktop: true, width: 1250 }];
  for (const { desktop, width, name } of surfaces) {
    const context = await browser.newContext({
      viewport: { width, height: 850 },
      serviceWorkers: "block",
      locale: "en-US",
      ...(uiScreenshots && { timezoneId: "UTC" }),
    });
    try {
      if (uiScreenshots) await context.route("**/*", (route) =>
        new URL(route.request().url()).origin === url ? route.fallback() : route.abort(),
      );
      await context.addInitScript(
        ({ account, meeting, project, desktop, uiScreenshots, origin }) => {
          if (location.origin !== origin) return;
          localStorage.setItem(
            "spool.ui-preferences.v1",
            JSON.stringify({ language: "en", theme: "light" }),
          );
          if (uiScreenshots) localStorage.setItem(
            "spool.panel-layout.v1",
            JSON.stringify({ leftOpen: true, rightOpen: true }),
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
          window.spoolMeetingStatus = !uiScreenshots || location.pathname === "/meetings.html"
            ? "recording" : undefined;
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
        { account, meeting, project, desktop, uiScreenshots, origin: url },
      );
      const page = await context.newPage();
      const capture = async (nameSuffix) => {
        await page.mouse.move(0, 0);
        await captureMeeting(page, `${name}-${nameSuffix}`);
      };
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
        notesMetadata,
        legacyNotesAgents = false,
        cliDefaultOnly = false,
        notesID = notes,
        detailNotesID = notes,
        notesStatus = desktop ? "running" : "completed",
        availableAgents = desktop ? ["codex"] : [],
        agentsError = desktop ? 0 : 503,
        rejectNotes = !desktop,
        canEditPlanning = uiScreenshots,
        failOnce = !desktop && !uiScreenshots,
        projectRevoked = false,
        meetingsUnsupported = false,
        explicitCapability,
        archiveMissingOnce = false,
        archiveMissing = false,
        projectProbe,
        notesRevoked = false;
      const savedDrafts = new Map();
      const dialogueWrites = [];
      const dialogueCursors = [];
      const dialogueReviewCalls = [];
      let dialogueEligible = false, dialogueStatus = "idle", reviewStatus = "idle", dialogueRevision = 0;
      let duration = summary.duration_ms, dialogueMaxDuration = 60 * 60_000;
      let detectedSpeakerCount;
      let dialogueNames = [], canEditDialogueNames = true;
      const dialogueLine = (id, start_ms, speaker, text) => ({
        id, start_ms, end_ms: start_ms + 500, speaker, original_speaker: speaker, text,
      });
      const dialogueLines = [
        dialogueLine(1, 0, 0, "Dialogue without a known speaker"),
        dialogueLine(2, 1000, -1, "Overlapping talk in the dialogue"),
        dialogueLine(3, 3000, 1, "Dialogue line on the second page"),
      ];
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
      const notesText = "Keep the transcript unchanged.";
      const readOnlyNotes = () => ({
        ...chats[0], id: notesID, title: "Meeting notes · Design review",
        project_plugin: "meetings", backend: notesMetadata?.backend,
        model: notesMetadata?.model, reasoning_effort: notesMetadata?.reasoning_effort,
        can_control: false, can_edit: false, can_stop: false, status: "completed",
        turns: [{ id: "notes-turn", status: "completed", part_start: 0, input_end: 0, part_end: 1 }],
        transcript: { parts: [{ role: "assistant", kind: "text", text: notesText }] },
      });
      const notesWorkspaceRequests = [];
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
        if (notesStreams.has(endpoint.pathname)) return route.continue();
        const chat = uiScreenshots &&
            (endpoint.pathname === `/api/chats/${notesID}` || endpoint.pathname.startsWith(`/api/chats/${notesID}/`))
          ? readOnlyNotes()
          : chats.find((chat) => endpoint.pathname.startsWith(`/api/chats/${chat.id}`));
        if (chat?.project_plugin === "meetings" && /\/(workspace|files|file|git|upload)(\/|$)/.test(endpoint.pathname)) {
          notesWorkspaceRequests.push(endpoint.pathname);
          return json({ error: "Meeting notes are read-only" }, 409);
        }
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
          duration_ms: duration,
          segments: segments.slice(0, 1),
          next_segment_cursor: "0.1000.segment-a",
          chunks: [{ seq: 1, offset_ms: 0, duration_ms: 1000 }],
          next_chunk_seq: 1,
          speakers: { "speaker-a": "Ada", "speaker-b": "Sam" },
          ...(notesMetadata ? { notes_chat_id: detailNotesID } : {}),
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
          savedDrafts.set(notesID, { 0: "kanban-thread-123" });
          return json({ id: "kanban-thread-123" });
        }
        if (endpoint.pathname === `${base}/${meeting}/dialogue`) {
          if (request.method() !== "GET") {
            assert.equal(request.headers()["x-csrf-token"], "fixture");
            const input = request.postDataJSON();
            dialogueWrites.push([request.method(), input]);
            if (request.method() === "PATCH") {
              assert.equal(dialogueStatus, "complete");
              dialogueNames = input.speaker_names;
              return json({ speaker_names: dialogueNames });
            }
            assert.equal(request.method(), "POST");
            assert.equal(dialogueEligible, true);
            dialogueStatus = "pending";
            dialogueNames = input.speaker_names;
            return json({ status: dialogueStatus }, 202);
          }
          const after = endpoint.searchParams.get("after");
          if (dialogueStatus === "complete") dialogueCursors.push([dialogueRevision, after]);
          const rows = dialogueStatus !== "complete" ? [] : after === null
            ? dialogueLines.slice(0, 2) : dialogueLines.slice(2).map((line) => ({
                ...line, speaker: detectedSpeakerCount ?? (dialogueRevision === 2 ? 3 : line.speaker),
              }));
          return json({
            status: dialogueStatus,
            can_generate: dialogueEligible && duration <= dialogueMaxDuration && dialogueStatus === "idle",
            max_speakers: 4,
            speaker_count: dialogueStatus === "complete" ? detectedSpeakerCount ?? 3 : dialogueStatus === "idle" ? undefined : 3,
            requested_speaker_count: detectedSpeakerCount === undefined ? undefined : 3,
            detected_speaker_count: detectedSpeakerCount, max_duration_ms: dialogueMaxDuration,
            can_edit_speaker_names: dialogueStatus === "complete" && canEditDialogueNames,
            speaker_names: dialogueNames, revision: dialogueRevision, segments: rows,
            ...(dialogueStatus === "complete" && after === null && { next: 2 }),
          });
        }
        if (endpoint.pathname === `${base}/${meeting}/dialogue-review`) {
          assert.equal(request.method(), "GET");
          assert.equal(dialogueStatus, "complete");
          dialogueReviewCalls.push(reviewStatus);
          return json({ status: reviewStatus, ...(reviewStatus === "complete" && { updated_count: 1 }) });
        }
        if (endpoint.pathname === `${base}/${meeting}/notes/agents`) {
          assert.equal(request.method(), "GET");
          if (agentsError)
            return json(
              { error: "Could not load available Agents." },
              agentsError,
            );
          return json({
            agents: availableAgents.map((backend) => ({
              backend,
              ...(!legacyNotesAgents && {
                enabled: true,
                installed: true,
                catalog: cliDefaultOnly ? { models: null, defaultModel: "", defaultEffort: "high" } : notesCatalog(backend),
              }),
            })),
          });
        }
        if (endpoint.pathname === `${base}/${meeting}/notes`) {
          if (request.method() === "POST") {
            assert.equal(request.headers()["x-csrf-token"], "fixture");
            const input = request.postDataJSON();
            assert.deepEqual(
              input,
              input.retry_chat_id
                ? { ...notesSelection("claude"), retry_chat_id: notes }
                : notesSelection(desktop && !uiScreenshots ? "codex" : "claude", cliDefaultOnly),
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
            const { backend, model, reasoning_effort } = input;
            notesMetadata = { backend, model, reasoning_effort, input_source: "transcript_fallback" };
            return json({ notes_chat_id: notesID, ...notesMetadata }, 202);
          }
          assert.ok(notesMetadata);
          if (notesRevoked)
            return json({ error: "Meeting notes are unavailable" }, 404);
          return json({
            notes_chat_id: notesID,
            ...notesMetadata,
            status: notesStatus,
            can_edit: canEditPlanning,
            ...(notesStatus === "completed" && {
              notes: notesText,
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
          ...(desktop && !uiScreenshots ? {} : { meeting }),
        });
      if (uiScreenshots) {
        await page.goto(entry);
        await page.getByRole("heading", { name: title, exact: true }).waitFor();
        if (desktop) {
          await page.evaluate((waveform) => {
            window.spoolMeetingElapsed = 4000;
            window.spoolWaveform = waveform;
          }, recordingWaveform);
          await page.locator(".meeting-capture-clock").getByText("00:04").waitFor();
          const { toggle } = await assertInspector(page, true);
          await capture("recording-waveform");
          await toggle.click();
          await page.setViewportSize({ width: 480, height: 850 });
          const pause = page.getByRole("button", { name: "Pause recording" });
          await pause.waitFor();
          assert.ok(await page.getByRole("figure", { name: "Microphone level" }).isVisible());
          await capture("recording-waveform-compact");
          await page.setViewportSize({ width, height: 850 });
          await page.getByRole("button", { name: "Stop recording" }).click();
          await page.evaluate(() => {
            window.spoolMeetingStatus = undefined;
            window.dispatchEvent(new Event("focus"));
          });
          await page.getByRole("button", { name: "Record", exact: true }).waitFor();
        } else if (width > 940) {
          const { toggle } = await assertInspector(page, true);
          await toggle.click();
        }

        const archiveButton = page.getByRole("button", { name: "Meeting archive" });
        if (width < 720) await archiveButton.click();
        await assertArchiveAligned(page);
        await capture("archive-left-aligned");
        if (width < 720) await page.getByRole("button", { name: /Design review/ }).click();
        await page.getByRole("button", { name: "Notes", exact: true }).click();
        const chooseAndCapture = async (action, suffix) => {
          await page.getByRole("button", { name: action, exact: true }).click();
          const dialog = page.getByRole("dialog", { name: action });
          const model = dialog.getByRole("button", { name: "Claude fixture model" });
          const submit = dialog.getByRole("button", { name: action, exact: true });
          await model.waitFor();
          assert.equal(await submit.isEnabled(), false);
          await model.click();
          const reasoning = dialog.getByRole("slider", { name: "Reasoning level" });
          await reasoning.press("End");
          assert.equal(await reasoning.getAttribute("aria-valuetext"), "High");
          assert.equal(await submit.isEnabled(), true);
          await capture(suffix);
          await submit.click();
        };
        availableAgents = ["codex", "claude"];
        agentsError = 0;
        rejectNotes = false;
        notesStatus = "failed";
        await chooseAndCapture(generateLabel, "choose-model-reasoning");
        await page.getByText("Could not generate meeting notes and tasks.", { exact: true }).waitFor();
        await chooseAndCapture("Retry notes and tasks", "retry-model-reasoning");
        await page.getByRole("link", { name: "Open notes chat" }).and(
          page.locator(`a[href="/?chat=${retriedNotes}"]`),
        ).waitFor();
        notesStatus = "completed";
        detailNotesID = retriedNotes;
        await page.evaluate(() => window.dispatchEvent(new Event("focus")));
        const attribution = page.getByText(`Generated by Claude Code · ${claudeModel} · High`, { exact: true });
        await attribution.waitFor();
        await page.getByText(notesText, { exact: true }).waitFor();
        await capture("generated-notes");
        await page.getByRole("button", { name: "Suggested tasks" }).click();
        await page.getByText("Review uploads", { exact: true }).waitFor();
        await page.getByRole("button", { name: "Review Kanban draft" }).waitFor();
        await attribution.waitFor();
        await capture("generated-tasks");

        notesStreams.set(`/api/chats/${notesID}/events`, readOnlyNotes());
        const openNotes = page.getByRole("link", { name: "Open notes chat" });
        const [chatPage] = await Promise.all([context.waitForEvent("page"), openNotes.click()]);
        chatPage.on("pageerror", (error) => errors.push(String(error)));
        await chatPage.getByText(notesText, { exact: true }).waitFor();
        assert.equal(await chatPage.getByText("Connection lost. Reconnecting; submitted tasks keep running.").count(), 0);
        const input = chatPage.getByRole("textbox", { name: "Message", exact: true });
        assert.equal(await input.getAttribute("placeholder"), "Read-only");
        assert.ok(await input.isDisabled());
        assert.equal(await chatPage.getByRole("complementary", { name: "Project files" }).count(), 0);
        assert.equal(await chatPage.getByRole("button", { name: "Open file sidebar" }).count(), 0);
        assert.equal(await chatPage.getByRole("tab", { name: "Git panel" }).count(), 0);
        assert.deepEqual(notesWorkspaceRequests, []);
        await captureMeeting(chatPage, `${name}-opened-read-only-notes`);
        assert.deepEqual(errors, []);
        console.log(`Captured ${name} UI in Chromium ${browser.version()} (${width} × 850).`);
        continue;
      }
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
      const codex = confirm.getByRole("button", { name: "Codex fixture model" });
      const claude = confirm.getByRole("button", { name: "Claude fixture model" });
      const chooseHigh = async (dialog, model) => {
        await model.click();
        const reasoning = dialog.getByRole("slider", { name: "Reasoning level" });
        await reasoning.press("End");
        assert.equal(await reasoning.getAttribute("aria-valuetext"), "High");
      };
      const transcriptTab = page.getByRole("button", { name: "Transcript", exact: true });
      const dialogueTab = page.getByRole("button", { name: "Dialogue draft", exact: true });
      const dialoguePane = page.getByRole("region", { name: "Dialogue draft", exact: true });
      const focus = () => page.evaluate(() => window.dispatchEvent(new Event("focus")));
      const checkDialogue = async () => {
        assert.deepEqual(await page.getByRole("navigation", { name: "Meeting details" }).getByRole("button").allTextContents(),
          ["Transcript", "Dialogue draft", "Notes", "Suggested tasks"]);
        const action = "Generate dialogue draft";
        const generateDialogue = dialoguePane.getByRole("button", { name: action, exact: true });
        await dialogueTab.click();
        await dialoguePane.getByText("Dialogue draft generation is not available for this recording.").waitFor();
        assert.equal(await generateDialogue.count(), 0);
        duration = 90 * 60_000;
        await focus();
        const durationLimit = dialoguePane.getByText("Dialogue drafts are available for recordings up to 60 minutes long.");
        await durationLimit.waitFor();
        assert.equal(await generateDialogue.count(), 0);
        dialogueMaxDuration = 180 * 60_000;
        dialogueEligible = true;
        await focus();
        await generateDialogue.waitFor();
        assert.equal(await durationLimit.count(), 0);
        duration = summary.duration_ms;
        const originalAgents = availableAgents;
        const originalAgentsError = agentsError;
        availableAgents = [];
        agentsError = 0;
        await focus();
        await generateDialogue.click();
        const dialog = page.getByRole("dialog", { name: action });
        await dialog.getByText("No agents available.", { exact: true }).waitFor();
        availableAgents = ["codex"];
        await dialog.getByRole("button", { name: "Retry" }).click();
        const count = dialog.getByRole("spinbutton", { name: "Number of speakers" });
        const submitDialogue = dialog.getByRole("button", { name: action, exact: true });
        assert.equal(await count.inputValue(), "2");
        assert.equal(await count.getAttribute("max"), "4");
        assert.equal(await submitDialogue.isEnabled(), false);
        await chooseHigh(dialog, dialog.getByRole("button", { name: "Codex fixture model" }));
        await dialog.getByText(/dialogue text, segment IDs, timestamps.*sent to Codex and its model provider.*identifying details.*No recording/).waitFor();
        await count.fill("5");
        await submitDialogue.click();
        assert.deepEqual(dialogueWrites, []);
        await count.fill("4");
        const toggleNames = dialog.getByText(/Speaker names.*optional/i).first();
        await toggleNames.click();
        const firstName = dialog.getByRole("textbox", { name: "Speaker 1", exact: true });
        const secondName = dialog.getByRole("textbox", { name: "Speaker 2", exact: true });
        const thirdName = dialog.getByRole("textbox", { name: "Speaker 3", exact: true });
        const fourthName = dialog.getByRole("textbox", { name: "Speaker 4", exact: true });
        await firstName.fill("\u0085Riley ");
        await thirdName.fill("\tJordan　");
        await fourthName.fill("𠮷".repeat(81));
        assert.equal(await fourthName.getAttribute("aria-invalid"), "true");
        assert.equal(await thirdName.getAttribute("aria-invalid"), null);
        await dialog.getByRole("alert").filter({ hasText: /80/ }).waitFor();
        await count.fill("3");
        assert.equal(await fourthName.count(), 0);
        await count.fill("");
        assert.equal(await firstName.count(), 0);
        await count.fill("4");
        assert.equal(await fourthName.inputValue(), "𠮷".repeat(81));
        assert.equal(await thirdName.inputValue(), "\tJordan　");
        assert.equal(await firstName.inputValue(), "\u0085Riley ");
        await count.fill("3");
        await context.grantPermissions(["clipboard-read", "clipboard-write"], { origin: url });
        await page.evaluate(() => navigator.clipboard.writeText("Jo\trdan"));
        await secondName.press("ControlOrMeta+V");
        assert.equal(await secondName.inputValue(), "Jo\trdan");
        assert.equal(await secondName.getAttribute("aria-invalid"), "true");
        const nameError = dialog.getByRole("alert").filter({ hasText: /control characters/ });
        assert.equal(await secondName.getAttribute("aria-describedby"), await nameError.getAttribute("id"));
        await toggleNames.click();
        await submitDialogue.click();
        assert.equal(await secondName.evaluate((field) => field === document.activeElement), true);
        assert.deepEqual(dialogueWrites, []);
        await secondName.fill("\u0085 ");
        assert.equal(await secondName.getAttribute("aria-invalid"), null);
        await submitDialogue.click();
        await dialoguePane.getByText("Dialogue draft generation is queued.").waitFor();
        assert.deepEqual(dialogueWrites, [["POST", { speaker_count: 3, speaker_names: ["Riley", "", "Jordan"], ...notesSelection("codex") }]]);
        assert.deepEqual(dialogueReviewCalls, []);
        dialogueStatus = "running";
        await focus();
        await dialoguePane.getByText("Generating the dialogue draft…").waitFor();
        dialogueStatus = "complete";
        dialogueRevision = 1;
        reviewStatus = "running";
        await focus();
        await dialoguePane.getByText("Reviewing speaker assignments…").waitFor();
        await dialoguePane.getByText("Unassigned speaker").waitFor();
        await dialoguePane.getByText("Overlapping speech").waitFor();
        const more = dialoguePane.getByRole("button", { name: "Load more dialogue segments" });
        await more.click();
        const later = dialoguePane.getByRole("listitem").filter({ hasText: "Dialogue line on the second page" });
        await later.getByText("Riley", { exact: true }).waitFor();
        await later.getByRole("button", { name: "00:03" }).click();
        await page.waitForFunction(() => document.querySelector('input[aria-label="Seek recording"]').value === "3000");
        assert.equal(await later.getAttribute("aria-current"), "true");
        reviewStatus = "failed";
        await focus();
        await dialoguePane.getByText("Speaker review failed. The generated dialogue draft is still available.").waitFor();
        assert.ok(await later.isVisible());
        reviewStatus = "complete";
        dialogueRevision = 2;
        await focus();
        await dialoguePane.getByText(/Speaker review complete.*1/).waitFor();
        await later.getByText("Jordan", { exact: true }).waitFor();
        assert.ok(dialogueCursors.some(([revision, after]) => revision === 2 && after === "2"));
        assert.equal(await later.getByRole("button", { name: "00:03" }).count(), 1);
        const editNames = dialoguePane.getByRole("button", { name: /Edit dialogue speaker names/i });
        await editNames.click();
        const edit = page.getByRole("dialog", { name: /Edit dialogue speaker names/i });
        const editFirst = edit.getByRole("textbox", { name: "Speaker 1", exact: true });
        const editThird = edit.getByRole("textbox", { name: "Speaker 3", exact: true });
        const saveNames = edit.getByRole("button", { name: "Save", exact: true });
        await editFirst.fill("\u0085Jordan　");
        await editThird.fill("Ri\nley");
        await saveNames.click();
        assert.equal(await editThird.getAttribute("aria-invalid"), "true");
        assert.equal(await editThird.evaluate((field) => field === document.activeElement), true);
        assert.equal(dialogueWrites.length, 1);
        await editThird.fill(" Riley\u0085");
        await saveNames.click();
        await later.getByText("Riley", { exact: true }).waitFor();
        assert.deepEqual(dialogueWrites.at(-1), ["PATCH", { speaker_names: ["Jordan", "", "Riley"] }]);
        dialogueNames = ["Jordan", "", "Kelly"];
        canEditDialogueNames = false;
        await focus();
        await later.getByText("Kelly", { exact: true }).waitFor();
        assert.equal(await editNames.count(), 0);
        const shortfall = dialoguePane.getByRole("status").filter({ hasText: /detected speaker count/ });
        assert.equal(await shortfall.count(), 0); // Older completed drafts omit the new count fields.
        detectedSpeakerCount = 2;
        dialogueRevision++;
        dialogueNames = ["Jordan", "Casey"];
        canEditDialogueNames = true;
        await focus();
        await shortfall.waitFor();
        assert.equal(await shortfall.innerText(), "The dialogue draft uses the detected speaker count (2), which is lower than requested (3).");
        await later.getByText("Casey", { exact: true }).waitFor();
        await dialoguePane.getByText(/Speaker review complete.*1/).waitFor();
        await editNames.click();
        assert.equal(await edit.getByRole("textbox").count(), 2);
        await edit.getByRole("textbox", { name: "Speaker 2", exact: true }).fill("Taylor");
        await edit.getByRole("button", { name: "Save", exact: true }).click();
        await later.getByText("Taylor", { exact: true }).waitFor();
        assert.deepEqual(dialogueWrites.at(-1), ["PATCH", { speaker_names: ["Jordan", "Taylor"] }]);
        assert.ok(await shortfall.isVisible());
        await transcriptTab.click();
        await page.getByText("The meeting is ready", { exact: true }).waitFor();
        assert.equal(await later.count(), 0);
        assert.equal(await page.getByText("Taylor", { exact: true }).count(), 0);
        availableAgents = originalAgents;
        agentsError = originalAgentsError;
      };
      const tasksTab = page.getByRole("button", { name: "Suggested tasks" });
      const notesTab = page.getByRole("button", { name: "Notes", exact: true });
      const noteRequests = () => writes.filter(([kind]) => kind === "notes");
      if (!desktop) {
        const { toggle } = await assertInspector(page, false);
        await toggle.click();
        const { inspector } = await assertInspector(page, true);
        await captureMeeting(page, "web-inspector-390");
        assert.ok(await inspector.getByText("Ada", { exact: true }).isVisible());
        assert.equal(await inspector.getByRole("button", { name: "Rename Ada" }).count(), 0);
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
        await page.evaluate((waveform) => {
          window.spoolMeetingElapsed = 4000;
          window.spoolWaveform = waveform;
        }, recordingWaveform);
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
        await page.evaluate(() => { window.spoolMeetingStatus = undefined; });
        await focus();
        await page.getByRole("button", { name: "Record", exact: true }).waitFor();
        await checkDialogue();
        await notesTab.click();
        await generate.click();
        await codex.waitFor();
        assert.equal(await claude.count(), 0);
        assert.equal(await codex.getAttribute("aria-pressed"), "false");
        assert.equal(await submit.isEnabled(), false);
        await chooseHigh(confirm, codex);
        await confirm.getByText(/sent to Codex and its model provider.*original transcript.*manually assigned speaker names/).waitFor();
        assert.equal(await confirm.getByText(/Context is preserved/).count(), 0);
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
        assert.deepEqual(noteRequests(), [["notes", notesSelection("codex")]]);
        const retryNotes = "Retry notes and tasks";
        availableAgents = ["claude"];
        await page.getByRole("button", { name: retryNotes }).click();
        const retryDialog = page.getByRole("dialog", { name: retryNotes });
        const retryModel = retryDialog.getByRole("button", { name: "Claude fixture model" });
        assert.equal(await retryModel.getAttribute("aria-pressed"), "false");
        await chooseHigh(retryDialog, retryModel);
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
          { ...notesSelection("claude"), retry_chat_id: notes },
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
        await assertArchiveAligned(page);
        await assertUnavailableAudio(page, `${base}/${meeting}/audio/`);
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
        await assertArchiveAligned(page);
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
        await assertUnavailableAudio(page, `${base}/${meeting}/audio/`);
        await page.getByRole("button", { name: "Edit title" }).click();
        await page
          .getByRole("textbox", { name: "Edit title" })
          .fill("Renamed meeting");
        await page.getByRole("button", { name: "Save", exact: true }).click();
        await page
          .getByRole("heading", { name: "Renamed meeting", exact: true })
          .waitFor();
        const transcript = page.getByRole("region", { name: "Transcript", exact: true });
        await transcript.getByText("Ada", { exact: true }).last().waitFor();
        assert.equal(await transcript.getByRole("combobox", { name: "Change speaker at 00:00" }).count(), 0);
        rejectPatch = true;
        await page.getByRole("button", { name: "Edit title" }).click();
        const titleDialog = page.getByRole("dialog", { name: "Edit title" });
        await titleDialog.getByRole("textbox").fill("Invalid title");
        await titleDialog.getByRole("button", { name: "Save", exact: true }).click();
        await titleDialog.getByRole("alert").filter({ hasText: "Invalid meeting edit" }).waitFor();
        await titleDialog.getByRole("button", { name: "Cancel" }).click();
        assert.equal(await page.getByText("Invalid meeting edit").count(), 0);
        rejectPatch = false;
        await checkDialogue();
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
        legacyNotesAgents = true;
        await Promise.all([
          page.waitForResponse((response) => new URL(response.url()).pathname.endsWith("/notes/agents")),
          confirm.getByRole("button", { name: "Retry" }).click(),
        ]);
        await confirm.getByText("No Agents are available to generate notes and suggested tasks.").waitFor();
        assert.equal(await submit.isEnabled(), false, "Backend-only entries cannot be selected");
        legacyNotesAgents = false;
        await confirm.getByRole("button", { name: "Retry" }).click();
        await claude.waitFor();
        assert.equal(await codex.getAttribute("aria-pressed"), "false");
        assert.equal(await claude.getAttribute("aria-pressed"), "false");
        assert.equal(await submit.isEnabled(), false);
        await chooseHigh(confirm, claude);
        await confirm
          .getByText(
            /sent to Claude Code and its model provider.*No recording or dialogue display names/,
          )
          .waitFor();
        const bounds = await confirm.boundingBox();
        assert.ok(bounds.x >= 0 && bounds.x + bounds.width <= 390);
        await confirm.getByRole("button", { name: "Cancel" }).click();
        await confirm.waitFor({ state: "hidden" });
        assert.deepEqual(noteRequests(), []);

        await tasksTab.click();
        cliDefaultOnly = true;
        await generate.click();
        const cliDefault = confirm.getByRole("group", { name: "Claude", exact: true })
          .getByRole("button", { name: "CLI default" });
        assert.equal(await cliDefault.getAttribute("aria-pressed"), "false");
        assert.equal(await submit.isEnabled(), false);
        await cliDefault.click();
        assert.equal(await confirm.getByRole("slider", { name: "Reasoning level" }).count(), 0);
        assert.deepEqual(noteRequests(), []);
        await submit.click();
        await confirm
          .getByRole("alert")
          .filter({ hasText: "Selected Agent is unavailable" })
          .waitFor();
        const reloadedDefault = confirm.getByRole("group", { name: "Codex", exact: true })
          .getByRole("button", { name: "CLI default" });
        await reloadedDefault.waitFor();
        assert.equal(await cliDefault.count(), 0);
        assert.equal(await reloadedDefault.getAttribute("aria-pressed"), "false");
        assert.equal(await submit.isEnabled(), false);
        assert.deepEqual(noteRequests(), [["notes", notesSelection("claude", true)]]);
        await page.keyboard.press("Escape");
        await confirm.waitFor({ state: "hidden" });

        rejectNotes = false;
        cliDefaultOnly = false;
        availableAgents = ["codex", "claude"];
        await generate.click();
        await chooseHigh(confirm, claude);
        await submit.click();
        await page.getByText("Review uploads", { exact: true }).waitFor();
        const fallbackInput = page.getByText("Input: Original transcript (the dialogue draft exceeded the processing limit)", { exact: true });
        await fallbackInput.waitFor();
        await page
          .getByText(`Generated by Claude Code · ${claudeModel} · High`, { exact: true })
          .waitFor();
        await notesTab.click();
        await page.getByText("Keep the transcript unchanged.").waitFor();
        await fallbackInput.waitFor();
        await page
          .getByText(`Generated by Claude Code · ${claudeModel} · High`, { exact: true })
          .waitFor();
        assert.equal(
          await page
            .getByRole("link", { name: "Open notes chat" })
            .getAttribute("href"),
          `/?chat=${notes}`,
        );
        assert.deepEqual(noteRequests(), [
          ["notes", notesSelection("claude", true)],
          ["notes", notesSelection("claude")],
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
      notesStreams.clear();
    }
  }
  if (!uiScreenshots) console.log(
    "Meetings browser: playback, reconnect, dialogue generation/review/names, Agent selection and consent, notes and drafts, account invalidation, and Desktop recording scope passed.",
  );
} finally {
  await browser?.close();
  for (const close of cleanup.reverse()) await close();
}
