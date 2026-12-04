import { test } from "node:test";
import assert from "node:assert/strict";
import { readFile } from "node:fs/promises";
import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { WebPanel } from "../.test-build/components/web/src/web-panel.js";
import {
  webPanelURL,
  webLinkURL,
} from "../.test-build/components/web/src/web-panel-url.js";
import {
  nativeWebPanelSupported,
  webPanelBounds,
} from "../.test-build/components/web/src/native-web-panel.js";

test("embedded web pages deny microphone even when the workspace can record", () => {
  const html = renderToStaticMarkup(createElement(WebPanel, {
    active: true,
    navigation: { url: "https://example.com/", revision: 1 },
    t: text => text,
    onProject() {},
    onClose() {},
  }));
  assert.match(html, /<iframe\b/);
  assert.match(html, /allow="microphone &#x27;none&#x27;"/);
});

test("native panel requires the native host capability", () => {
  assert.equal(nativeWebPanelSupported({ spoolDesktop: true }), false);
  assert.equal(nativeWebPanelSupported({ spoolNativeWebPanel: true }), false);
  assert.equal(
    nativeWebPanelSupported({ spoolDesktop: true, spoolNativeWebPanel: true }),
    true,
  );
});

test("native panel viewport geometry stays inside the chat", () => {
  assert.deepEqual(
    webPanelBounds(
      { left: 700, top: 100, right: 1000, bottom: 800 },
      1000,
      800,
    ),
    [0.7, 0.125, 0.3, 0.875],
  );
  assert.deepEqual(
    webPanelBounds({ left: -10, top: 50, right: 1020, bottom: 900 }, 1000, 800),
    [0, 0.0625, 1, 0.9375],
  );
  assert.deepEqual(
    webPanelBounds({ left: 0, top: 0, right: 0, bottom: 0 }, 1000, 800),
    [0, 0, 0, 0],
  );
});

test("Web addresses share normalization and invalid scheme handling with Android", async () => {
  const cases = JSON.parse(
    await readFile(
      new URL(
        "../../android/app/src/test/resources/web-panel-urls.json",
        import.meta.url,
      ),
      "utf8",
    ),
  );
  for (const { input, url } of cases)
    assert.equal(webPanelURL(input), url, input);
});

test("Web address limit is checked after serialization", () => {
  const root = "https://example.com/";
  const max = root + "a".repeat(8192 - root.length);
  assert.equal(webPanelURL(max), max);
  assert.equal(webPanelURL(max + "a"), null);
  assert.equal(webPanelURL(root + "中".repeat(910)), null);
  assert.equal(webPanelURL(root + "?q=%invalid"), null);
});

test("message navigation accepts web links without turning files or other handlers into sites", () => {
  for (const href of [
    "README.md",
    "/repo/file.md:10",
    "file:///repo/file.md",
    "example.com",
    "#section",
    "mailto:team@example.com",
    "javascript:alert(1)",
    "https://user:password@example.com/",
  ])
    assert.equal(webLinkURL(href), null, href);
  assert.equal(
    webLinkURL("https://example.com/a%2Fb?q=a%26b#details"),
    "https://example.com/a%2Fb?q=a%26b#details",
  );
  assert.equal(
    webLinkURL("http://localhost:5173/preview"),
    "http://localhost:5173/preview",
  );
  assert.equal(webLinkURL("//example.com/path"), "https://example.com/path");
});
