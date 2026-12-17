import { test } from "node:test";
import assert from "node:assert/strict";
import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import {
  attachmentDownloadURL,
  attachmentURL,
  validateAttachments,
} from "../.test-build/attachment-selection.js";
import { optimisticChat, adoptCreatedChat } from "../.test-build/chat-state.js";
import { AttachmentCards, ImagePreview } from "../.test-build/components/web/src/attachments.js";
import { exchangeFiles } from "../.test-build/components/web/src/turn-exchanges.js";
import { LocalFileContext } from "../.test-build/components/web/src/local-file-context.js";

test("attachment limits match the server before reading file contents", () => {
  assert.equal(validateAttachments([{ size: 4 * 1024 * 1024 }]), null);
  assert.ok(validateAttachments([{ size: 0 }]));
  assert.ok(validateAttachments([{ size: 4 * 1024 * 1024 + 1 }]));
  assert.ok(
    validateAttachments(Array.from({ length: 7 }, () => ({ size: 1 }))),
  );
  assert.ok(
    validateAttachments(
      Array.from({ length: 5 }, () => ({ size: 4 * 1024 * 1024 })),
    ),
  );
});

test("draft images use local previews; history uses authenticated chat-scoped URLs", () => {
  assert.equal(
    attachmentURL("chat-id", { id: "file-id", preview_url: "blob:test" }),
    "blob:test",
  );
  assert.equal(
    attachmentURL("chat/id", { id: "file?id" }),
    "/api/chats/chat%2Fid/attachments?id=file%3Fid",
  );
});

test("transcript attachment metadata takes priority without mutating parts and renders chat-scoped cards", () => {
  const chatID = "chat/id", id = "stable part?id";
  const url = `/api/chats/${encodeURIComponent(chatID)}/attachments?id=${encodeURIComponent(id)}`;
  for (const [kind, name, media_type] of [["image", "screen.png", "image/png"], ["file", "notes.txt", "application/octet-stream"], ["context", "legacy.txt", "text/plain"]]) {
    const attachment = Object.freeze({ id, name, media_type, size: 42, preview_url: url, download_url: url });
    const part = Object.freeze({ role: "user", kind, text: name, attachment, name: "legacy.png", image_url: "data:image/png;base64,AA==", file_path: "/tmp/legacy.png" });
    const [file] = exchangeFiles([part, { ...part, role: "assistant" }, { ...part, role: "tool" }], "turn", chatID, 5);
    assert.deepEqual(file, attachment);
    assert.notEqual(file, attachment);
    assert.equal(file.file_path, undefined);
    assert.equal(attachmentURL(chatID, file), url);
    assert.equal(attachmentURL(chatID, { ...file, preview_url: undefined }), url);
    const html = renderToStaticMarkup(createElement(AttachmentCards, {
      files: [file], chatID, t: key => key, onPreview: () => {},
    }));
    assert.match(html, /class="attachment-card/);
    assert.ok(html.includes(name));
    assert.ok(html.includes(url));
    assert.doesNotMatch(html, /legacy\.png|\/file\?path=/);
    if (kind === "image") assert.match(html, /image-card/);
    else assert.ok(html.includes(`download="${name}"`));
    file.name = "local copy";
    assert.equal(part.attachment.name, name);
  }
  const [file] = exchangeFiles([{ role: "user", kind: "context", text: "notes.txt", attachment: { id, name: "notes.txt", media_type: "text/plain", size: 42 } }], "other-turn", chatID, 9);
  assert.equal(file.id, id);
  assert.equal(attachmentURL(chatID, file), url);
});

test("attachment cards and image previews use only this chat's preview and download URLs", () => {
  const chatID = "chat/id";
  const preview = "/api/chats/chat%2Fid/attachments?id=dsh%3Afile";
  const download = preview + "&download=1";
  const file = { id: "dsh:file", name: "notes.txt", media_type: "text/plain", size: 42, preview_url: preview, download_url: download };
  const renderCard = file => renderToStaticMarkup(createElement(AttachmentCards, { files: [file], chatID, t: key => key, onPreview() {} }));
  assert.equal(attachmentDownloadURL(chatID, file), download);
  assert.match(renderCard(file), /href="\/api\/chats\/chat%2Fid\/attachments\?id=dsh%3Afile&amp;download=1"/);
  const image = { ...file, name: "screen.png", media_type: "image/png" };
  const renderPreview = file => renderToStaticMarkup(createElement(ImagePreview, { file, url: preview, chatID, t: key => key, onClose() {} }));
  assert.match(renderPreview(image), /href="\/api\/chats\/chat%2Fid\/attachments\?id=dsh%3Afile&amp;download=1"/);
  for (const forbidden of [
    "https://example.com/attachment", "//example.com/attachment",
    "/api/chats/other/attachments?id=private", "/api/projects/project/attachments?id=private",
    preview + "&download=0", preview + "&id=another", preview + "&redirect=1", preview + "#fragment",
    "/api/chats/chat%2Fid/file?path=private&download=1",
  ]) {
    const untrusted = { ...file, preview_url: forbidden, download_url: forbidden };
    assert.equal(attachmentURL(chatID, untrusted), preview);
    assert.equal(attachmentDownloadURL(chatID, untrusted), preview);
    assert.doesNotMatch(renderCard(untrusted), /example\.com|other\/attachments|projects\/project|redirect=|private|download=0|fragment|another/);
    assert.match(renderCard(untrusted), /href="\/api\/chats\/chat%2Fid\/attachments\?id=dsh%3Afile"/);
  }
  for (const download_url of ["/api/chats/other/attachments?id=private", "/api/chats/chat%2Fid/file?path=private&download=1"]) {
    assert.doesNotMatch(renderPreview({ ...image, download_url }), /other\/attachments|private/);
  }
});

test("attachment URLs keep public relay scope without trusting unrelated chat or file endpoints", () => {
  const previous = globalThis.location;
  const base = "/web/" + "a".repeat(52) + "/";
  try {
    globalThis.location = { pathname: base };
    const file = { id: "native", preview_url: base + "api/chats/chat/attachments?id=native", download_url: base + "api/chats/chat/attachments?id=native&download=1" };
    assert.equal(attachmentURL("chat", file), file.preview_url);
    assert.equal(attachmentDownloadURL("chat", file), file.download_url);
    assert.equal(attachmentURL("chat", { ...file, preview_url: base + "api/chats/other/attachments?id=native" }), file.preview_url);
  } finally {
    if (previous === undefined) delete globalThis.location; else globalThis.location = previous;
  }
});

test("empty transcript attachment identities do not create invalid cards and retain legacy input fallbacks", () => {
  for (const id of [undefined, "", " \t"]) {
    const part = { role: "user", kind: "file", attachment: { id, name: "invalid.txt", media_type: "text/plain" } };
    assert.deepEqual(exchangeFiles([part], "turn", "chat", 0), []);
    assert.equal(exchangeFiles([{ ...part, kind: "image", image_url: "data:image/png;base64,AA==" }], "turn", "chat", 0)[0].preview_url, "data:image/png;base64,AA==");
  }
});

test("native Word file attachments open the file preview while standalone cards retain downloads", () => {
  const name = "合同_标红稿.docx";
  const path = "/work/shared documents/" + name;
  const files = exchangeFiles(
    [{ role: "user", kind: "context", name, text: name, file_path: path }],
    "turn",
    "chat/id",
    0,
  );
  const html = renderToStaticMarkup(
    createElement(AttachmentCards, {
      files,
      chatID: "chat/id",
      t: (key) => key,
      onPreview: () => {},
    }),
  );
  assert.equal(files.length, 1);
  assert.equal(files[0].file_path, path);
  assert.match(html, /class="attachment-card"/);
  assert.ok(html.includes(`download="${name}"`));
  assert.ok(html.includes(`<span>${name}</span>`));
  assert.ok(
    html.includes(
      `href="/api/chats/chat%2Fid/file?path=${encodeURIComponent(path)}&amp;download=1"`,
    ),
  );
  const preview = renderToStaticMarkup(
    createElement(
      LocalFileContext.Provider,
      { value: { openFile: () => {} } },
      createElement(AttachmentCards, {
        files,
        chatID: "chat/id",
        t: (key, values) => key.replace("{name}", values?.name || ""),
        onPreview: () => {},
      }),
    ),
  );
  assert.ok(preview.includes(`aria-label="Preview ${name}"`));
  assert.match(preview, /<button type="button" class="attachment-open"/);
  assert.doesNotMatch(preview, /download=/);
});

test("native image file paths render image cards with authenticated inline previews", () => {
  for (const kind of ["context", "image"]) {
    for (const [extension, type] of [["png", "png"], ["JPG", "jpeg"], ["jpeg", "jpeg"], ["gif", "gif"], ["webp", "webp"]]) {
      const name = `剪贴板 screen.${extension}`;
      const path = "/tmp/attachments/" + name;
      const [file] = exchangeFiles([{ role: "user", kind, name, file_path: path, text: name }], "turn", "chat/id", 0);
      assert.equal(file.media_type, `image/${type}`);
      assert.equal(file.file_path, path);
      assert.equal(file.preview_url, `/api/chats/chat%2Fid/file?path=${encodeURIComponent(path)}&image=1`);
      const html = renderToStaticMarkup(createElement(AttachmentCards, {
        files: [file], chatID: "chat/id", t: key => key, onPreview: () => {},
      }));
      assert.match(html, /class="attachment-card image-card"/);
      assert.ok(html.includes(`alt="${name}"`));
      assert.doesNotMatch(html, /file-placeholder|download=/);
    }
  }
  const image = "data:image/png;base64,AA==";
  const [file] = exchangeFiles([{ role: "user", kind: "image", name: "screen.png", image_url: image, file_path: "/tmp/screen.png" }], "turn", "chat", 0);
  assert.equal(file.preview_url, image, "embedded history images do not depend on a temporary file surviving");
});

test("first-send adoption keeps attachments and the chosen permission mode on screen", () => {
  const turn = {
    id: "pending-1",
    prompt: "",
    backend: "claude",
    permission_mode: "manual",
    attachments: [
      {
        id: "file-id",
        name: "image.png",
        media_type: "image/png",
        size: 10,
        preview_url: "blob:test",
      },
    ],
    status: "running",
    started_at: 1,
  };
  const optimistic = optimisticChat(null, "project", turn);
  const chat = adoptCreatedChat(optimistic, {
    id: "real-chat",
    project_id: "project",
    title: "New chat",
    backend: "claude",
    status: "ready",
    transcript: { parts: [] },
    turns: [],
    updated_at: 1,
  });
  assert.equal(chat.permission_mode, "manual");
  assert.equal(chat.turns[0].attachments[0].preview_url, "blob:test");
  assert.equal(chat.turns[0].prompt, "");
});
