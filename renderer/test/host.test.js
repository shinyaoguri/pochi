import { test } from "node:test";
import assert from "node:assert/strict";
import { Host } from "../runtime/host.js";
import { makePack } from "../runtime/display.js";
import { FakeElement, fakeDoc, silentLog } from "./fake-dom.js";

const scene = makePack("room", { version: 1, stage: { width: 320, height: 180, rendering: "pixelated" } }, "B/scenes/room/");
const character = makePack("shiba", { version: 1, animations: { idle: { image: "a.png" } } }, "B/characters/shiba/");

function config(layers) {
  return {
    display: { scene: "room", character: "shiba", layers },
    scenes: new Map([["room", scene]]),
    characters: new Map([["shiba", character]]),
  };
}

function counter(calls, id) {
  return async () => ({
    default: {
      id,
      async mount(el, ctx) {
        calls.push(["mount", id, ctx.params]);
        ctx.stageBox();
        return {
          update() { calls.push(["update", id]); },
          destroy() { calls.push(["destroy", id]); },
        };
      },
    },
  });
}

const view = { state: "idle", jobs: 0, host: null, cards: [], more: 0, now: 0 };

test("layers の順に下から重ね、プラグインに with と共通の ctx を渡す", async () => {
  const calls = [];
  const root = new FakeElement("div");
  const host = new Host({ root, registry: { a: counter(calls, "a"), b: counter(calls, "b") }, doc: fakeDoc, log: silentLog });
  host.resize(1280, 720);
  await host.apply(config([{ use: "a", with: { x: 1 } }, { use: "b", with: {} }]));
  assert.deepEqual(root.children.map((c) => [c.dataset.use, c.style.zIndex]), [["a", "0"], ["b", "1"]]);
  assert.deepEqual(calls[0], ["mount", "a", { x: 1 }]);
  const box = root.children[0].children[0];
  assert.equal(box.style.transform, "translate(0px, 0px) scale(4)");
  assert.equal(box.dataset.rendering, "pixelated");
});

test("登録表に無いプラグインのレイヤーは飛ばし、ほかは描く", async () => {
  const calls = [];
  const root = new FakeElement("div");
  const host = new Host({ root, registry: { a: counter(calls, "a") }, doc: fakeDoc, log: silentLog });
  await host.apply(config([{ use: "evil", with: {} }, { use: "a", with: {} }, { use: "constructor", with: {} }]));
  host.update(view, 0.016);
  assert.deepEqual(calls.filter((c) => c[0] === "update"), [["update", "a"]]);
});

test("例外を出したレイヤーだけを止め、ほかのレイヤーは描き続ける", async () => {
  const calls = [];
  let n = 0;
  const broken = async () => ({
    default: {
      async mount(el) {
        el.appendChild(fakeDoc.createElement("canvas"));
        return {
          update() { n++; throw new Error("boom"); },
          destroy() { calls.push(["destroy", "broken"]); },
        };
      },
    },
  });
  const failingMount = async () => ({ default: { async mount() { throw new Error("mount に失敗"); } } });
  const root = new FakeElement("div");
  const host = new Host({ root, registry: { a: counter(calls, "a"), broken, failingMount }, doc: fakeDoc, log: silentLog });
  await host.apply(config([{ use: "broken", with: {} }, { use: "failingMount", with: {} }, { use: "a", with: {} }]));
  host.update(view, 0.016);
  host.update(view, 0.016);
  assert.equal(n, 1, "壊れたレイヤーの update は 1 回で止まる");
  assert.deepEqual(calls.filter((c) => c[0] === "update").length, 2);
  assert.ok(calls.some((c) => c[0] === "destroy" && c[1] === "broken"));
  assert.equal(root.children[0].children.length, 0, "止めたレイヤーの中身は片付ける");
});

test("apply し直すと、前のレイヤーを destroy して組み直す", async () => {
  const calls = [];
  const root = new FakeElement("div");
  const host = new Host({ root, registry: { a: counter(calls, "a") }, doc: fakeDoc, log: silentLog });
  await host.apply(config([{ use: "a", with: {} }]));
  await host.apply(config([{ use: "a", with: {} }, { use: "a", with: {} }]));
  assert.equal(calls.filter((c) => c[0] === "destroy").length, 1);
  assert.equal(root.children.length, 2);
});

test("resize で stage の拡大を合わせ直す", async () => {
  const root = new FakeElement("div");
  const host = new Host({ root, registry: { a: counter([], "a") }, doc: fakeDoc, log: silentLog });
  await host.apply(config([{ use: "a", with: {} }]));
  host.resize(700, 400);
  const box = root.children[0].children[0];
  assert.equal(box.style.transform, "translate(30px, 20px) scale(2)");
});

function plain(id, { handlesWhen } = {}) {
  return async () => ({ default: { id, handlesWhen, async mount() { return { update() {} }; } } });
}

test("with.when はホストが判定し、外れている間はレイヤーを隠す", async () => {
  const root = new FakeElement("div");
  const host = new Host({ root, registry: { a: plain("a") }, doc: fakeDoc, log: silentLog });
  await host.apply(config([{ use: "a", with: { when: { state: ["working"] } } }, { use: "a", with: {} }]));
  const [gated, always] = root.children;
  host.update(view, 0.016);
  assert.equal(gated.style.display, "none");
  assert.notEqual(always.style.display, "none", "when の無いレイヤーは出したまま");
  host.update({ ...view, state: "working" }, 0.016);
  assert.equal(gated.style.display, "");
  host.update(view, 0.016);
  assert.equal(gated.style.display, "none");
});

test("隠れている間も update は呼び続ける", async () => {
  const calls = [];
  const root = new FakeElement("div");
  const host = new Host({ root, registry: { a: counter(calls, "a") }, doc: fakeDoc, log: silentLog });
  await host.apply(config([{ use: "a", with: { when: { state: ["working"] } } }]));
  host.update(view, 0.016);
  assert.equal(root.children[0].style.display, "none");
  assert.equal(calls.filter((c) => c[0] === "update").length, 1);
});

test("handlesWhen を宣言したプラグインのレイヤーは、ホストが隠さない", async () => {
  const root = new FakeElement("div");
  const host = new Host({ root, registry: { p: plain("p", { handlesWhen: true }) }, doc: fakeDoc, log: silentLog });
  await host.apply(config([{ use: "p", with: { when: { state: ["working"] } } }]));
  host.update(view, 0.016);
  assert.notEqual(root.children[0].style.display, "none");
});

test("標準のプラグインのどれに with.when を書いても効く", async () => {
  const { registry } = await import("../plugins/registry.js");
  for (const [id, loader] of Object.entries(registry)) {
    const plugin = (await loader()).default;
    // particles だけは自分で判定し、条件が外れても出した粒を消え切るまで描く
    assert.equal(plugin.handlesWhen === true, id === "particles", id);
  }
});
