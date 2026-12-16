import { test } from "node:test";
import assert from "node:assert/strict";
import {
  ImageViewport,
  setupImageViewport,
} from "../.test-build/components/web/src/image-viewport.js";

function close(actual, expected) {
  assert.ok(Math.abs(actual - expected) < 1e-8, `${actual} != ${expected}`);
}

function viewportFixture(t) {
  const original = globalThis.ResizeObserver;
  let resize;
  globalThis.ResizeObserver = class {
    constructor(callback) {
      resize = callback;
    }
    observe() {}
    disconnect() {}
  };
  t.after(() => {
    globalThis.ResizeObserver = original;
  });
  const host = new EventTarget();
  const captures = new Set();
  Object.assign(host, {
    clientWidth: 832,
    clientHeight: 628,
    getBoundingClientRect: () => ({ left: 0, top: 0 }),
    focus() {},
    setPointerCapture: (id) => captures.add(id),
    hasPointerCapture: (id) => captures.has(id),
    releasePointerCapture: (id) => captures.delete(id),
  });
  const picture = {
    style: { width: "", height: "", transform: "" },
    dataset: {},
  };
  const viewer = setupImageViewport(host, picture, 100, 100, 1);
  t.after(() => viewer.dispose());
  return {
    host,
    picture,
    viewer,
    resize: () => resize(),
    send(type, values) {
      const event = new Event(type, { cancelable: true });
      Object.assign(event, { pointerType: "touch", button: 0, ...values });
      host.dispatchEvent(event);
      return event;
    },
    geometry() {
      const values = picture.style.transform.match(
        /translate\(([^p]+)px, ([^p]+)px\) scale\(([^)]+)\)/,
      );
      assert.ok(values);
      return {
        x: Number(values[1]),
        y: Number(values[2]),
        scale: Number(values[3]),
      };
    },
  };
}

for (const limit of ["in", "out"]) {
  for (const first of [1, 2]) {
    test(`pinch translation at ${limit} limit preserves scale when pointer ${first} moves first`, (t) => {
      const fixture = viewportFixture(t);
      for (let i = 0; i < 100; i++) fixture.viewer.zoom(limit);
      const initial = fixture.geometry();
      fixture.send("pointerdown", { pointerId: 1, clientX: 100, clientY: 200 });
      fixture.send("pointerdown", { pointerId: 2, clientX: 200, clientY: 200 });
      for (let step = 1; step <= 3; step++) {
        for (const id of [first, 3 - first])
          fixture.send("pointermove", {
            pointerId: id,
            clientX: id * 100 - step * 10,
            clientY: 200 + step * 15,
          });
        const moved = fixture.geometry();
        close(moved.scale, initial.scale);
        close(moved.x, initial.x - step * 10);
        close(moved.y, initial.y + step * 15);
      }
      fixture.send("pointerup", { pointerId: 1 });
      fixture.send("pointermove", { pointerId: 2, clientX: 180, clientY: 250 });
      const single = fixture.geometry();
      close(single.scale, initial.scale);
      close(single.x, initial.x - 20);
      close(single.y, initial.y + 50);
      fixture.send("pointercancel", { pointerId: 2 });
      fixture.send("pointermove", { pointerId: 2, clientX: 500, clientY: 500 });
      assert.deepEqual(fixture.geometry(), single);
      fixture.viewer.zoom("fit");
      const fit = fixture.geometry();
      fixture.send("pointerdown", { pointerId: 1, clientX: 100, clientY: 200 });
      fixture.send("pointerdown", { pointerId: 2, clientX: 200, clientY: 200 });
      fixture.send("pointermove", { pointerId: 2, clientX: 300, clientY: 200 });
      close(fixture.geometry().scale, 2);
      fixture.resize();
      fixture.send("pointermove", { pointerId: 2, clientX: 500, clientY: 200 });
      close(fixture.geometry().scale, 2);
      close(fixture.geometry().y, 200 - (200 - fit.y) * 2);
    });
  }
}

test("viewport keyboard pans without scaling and dispose restores the picture", (t) => {
  const fixture = viewportFixture(t);
  fixture.viewer.zoom("in");
  const initial = fixture.geometry();
  assert.equal(
    fixture.send("keydown", { key: "ArrowRight" }).defaultPrevented,
    true,
  );
  assert.equal(
    fixture.send("keydown", { key: "ArrowDown" }).defaultPrevented,
    true,
  );
  const moved = fixture.geometry();
  close(moved.scale, initial.scale);
  close(moved.x, initial.x - 83.2);
  close(moved.y, initial.y - 62.8);
  assert.equal(
    fixture.send("keydown", { key: "Escape" }).defaultPrevented,
    false,
  );
  assert.equal(
    fixture.send("keydown", { key: "ArrowRight", ctrlKey: true })
      .defaultPrevented,
    false,
  );
  assert.deepEqual(fixture.geometry(), moved);
  fixture.viewer.dispose();
  assert.equal(fixture.picture.style.transform, "");
  assert.equal(fixture.picture.style.width, "");
  assert.equal(fixture.picture.dataset.imageViewportReady, undefined);
  assert.equal(
    fixture.send("keydown", { key: "ArrowRight" }).defaultPrevented,
    false,
  );
});

test("fit centers large images and does not upscale small raster images", () => {
  const large = new ImageViewport(1600, 1200, 1);
  large.fit(832, 628);
  assert.equal(large.scale, 0.5);
  assert.equal(large.x, 16);
  assert.equal(large.y, 14);
  const small = new ImageViewport(8, 6, 1);
  small.fit(832, 628);
  assert.equal(small.scale, 1);
  assert.equal(small.x, 412);
  assert.equal(small.y, 311);
  const vector = new ImageViewport(400, 300);
  vector.fit(832, 628);
  assert.equal(vector.scale, 2, "vector diagrams retain their full-window fit");
});

test("zoom buttons preserve the image point at the viewport center and enforce fit-relative limits", () => {
  const image = new ImageViewport(1600, 1200, 1);
  image.fit(832, 628);
  const point = [(416 - image.x) / image.scale, (314 - image.y) / image.scale];
  image.zoom("in");
  close(image.scale, 0.625);
  close(image.x + point[0] * image.scale, 416);
  close(image.y + point[1] * image.scale, 314);
  image.zoom("out");
  close(image.scale, image.fitScale);
  for (let i = 0; i < 100; i++) image.zoom("in");
  close(image.scale, image.fitScale * 16);
  for (let i = 0; i < 100; i++) image.zoom("out");
  close(image.scale, image.fitScale * 0.2);
});

test("pinch follows both its changing distance and moving midpoint without changing the focal image point", () => {
  const image = new ImageViewport(1600, 1200, 1);
  image.fit(832, 628);
  const point = [(200 - image.x) / image.scale, (250 - image.y) / image.scale];
  image.zoomAt(image.scale * 2, 200, 250, 230, 290);
  close(image.x + point[0] * image.scale, 230);
  close(image.y + point[1] * image.scale, 290);
  image.zoomAt(image.scale, 230, 290, 260, 320);
  close(image.x + point[0] * image.scale, 260);
  close(image.y + point[1] * image.scale, 320);
});

test("panning, fit and viewport resize reset the scale and center", () => {
  const image = new ImageViewport(1600, 1200, 1);
  image.fit(832, 628);
  image.zoom("in");
  const [x, y] = [image.x, image.y];
  image.pan(70, -40);
  close(image.x, x + 70);
  close(image.y, y - 40);
  image.zoom("fit");
  assert.equal(image.scale, 0.5);
  assert.equal(image.x, 16);
  assert.equal(image.y, 14);
  image.zoom("in");
  image.fit(432, 328);
  assert.equal(image.scale, 0.25);
  assert.equal(image.x, 16);
  assert.equal(image.y, 14);
});
