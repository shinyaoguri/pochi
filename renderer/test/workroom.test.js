import { test } from "node:test";
import assert from "node:assert/strict";
import { fakeDoc, FakeElement, silentLog } from "./fake-dom.js";
import { createWorkroom, seatView, seatLayout } from "../runtime/workroom.js";
import { createPeersDisplay } from "../runtime/peers-display.js";

const self = { id: "a", self: true };
const peer = { id: "b", self: false };
const state = (machine, n, revision = "v1") => ({
  ...machine, connected: true, snapshot: {
    machine: { displayName: "名前 " + machine.id }, state: n ? "working" : "idle",
    sync: { revision }, host: { cpu: 0.75, mem: 0.5, thermal: "fair", extra: "private" },
    runners: Array.from({ length: n }, () => ({ status: "busy", job: { repo: "private" } })),
    doctor: { warnings: ["private"] }, recent: [{ actor: "private" }],
  },
});

test("LAN の詳しい状態からも、席には名前・状態・件数・負荷だけを渡す", () => {
  const s = state(peer, 3);
  assert.deepEqual(seatView(s), {
    id: "b", name: "名前 b", state: "working", connected: true, jobs: 3,
    host: { cpu: 0.75, mem: 0.5, thermal: "fair" },
  });
  s.snapshot.runners[0].job = null;
  s.snapshot.runners.push({ status: "idle" });
  s.snapshot.host = null;
  assert.equal(seatView(s).jobs, 3);
  assert.equal(seatView(s).host, null);
  assert.equal(seatView({ ...s, connected: false }).jobs, 0);
  assert.equal(seatView({ ...s, snapshot: null }).connected, false);
});

test("縦長・横長とも 2〜16 台の席は重ならず、端数の行は中央に寄せる", () => {
  for (const [w, h] of [[1440, 800], [390, 700], [2560, 880]]) {
    for (let count = 2; count <= 16; count++) {
      const boxes = seatLayout(count, w, h);
      assert.equal(boxes.length, count);
      for (const [i, b] of boxes.entries()) {
        assert.ok(b.x >= 0 && b.y >= 0 && b.x + b.w <= w && b.y + b.h <= h);
        assert.ok(b.w >= 92 && b.h >= 80);
        for (const a of boxes.slice(0, i)) assert.ok(a.y + a.h <= b.y || a.x + a.w <= b.x);
      }
      const last = boxes.at(-1);
      assert.ok(Math.abs(boxes.find(b => b.y === last.y).x - (w - last.x - last.w)) <= 1);
    }
  }
});

function config(name) {
  return {
    display: { character: name, layers: [
      { use: "backdrop", with: {} }, { use: name === "b" ? "lottie" : "sprite", with: {} },
      { use: "cards", with: {} },
    ] },
    characters: new Map([[name, { name, json: {} }]]), scenes: new Map(),
  };
}
function setup(options = {}) {
  const root = new FakeElement("main");
  const seen = [];
  const removed = [];
  const plugin = (use) => async () => ({ default: {
    mount(el, ctx) {
      const name = ctx.character.name;
      if (name === "bad") throw Error("素材が壊れている");
      return {
        update(view) {
          if (name === "crash") throw Error("描画失敗");
          seen.push({ use, name, view, peers: ctx.peers });
        },
        destroy() { removed.push(name); },
      };
    },
  } });
  const opts = {
    root, version: new FakeElement("small"), document: fakeDoc, origin: "pochi://app", focus: true, log: silentLog,
    registry: { sprite: plugin("sprite"), lottie: plugin("lottie"), cards: plugin("cards") },
    load: async (m) => config(m?.id ?? "shiba"), ...options,
  };
  return { root, seen, removed, opts };
}
const settle = () => new Promise(resolve => setImmediate(resolve));

test("仕事部屋の右上は自分の版だけを引き継ぎ、単独表示に戻ると枠に任せる", () => {
  const { opts } = setup();
  const page = createPeersDisplay(opts);
  const mine = state(self, 0);
  mine.snapshot.agent = { version: "1.2.3" };
  page.setMachines([self]);
  page.setState(mine);
  assert.equal(opts.version.textContent, "");
  page.setMachines([self, peer]);
  assert.equal(opts.version.textContent, "pochi v1.2.3");
  const other = state(peer, 1);
  other.snapshot.agent = { version: "9.9.9" };
  page.setState(other);
  assert.equal(opts.version.textContent, "pochi v1.2.3");
  page.setState(state(self, 0));
  assert.equal(opts.version.textContent, "");
  page.setState(mine);
  page.setMachines([self]);
  assert.equal(opts.version.textContent, "");
});

test("LAN 一覧は接続先の版を 1 回だけ出し、切断したら消す", () => {
  const { opts } = setup({ focus: false });
  const page = createPeersDisplay(opts);
  page.setMachines([self]);
  const mine = state(self, 0);
  mine.snapshot.agent = { version: "1.2.3" };
  page.setState(mine);
  assert.equal(opts.version.textContent, "pochi v1.2.3");
  page.setMachines([self, peer]);
  mine.snapshot.agent.version = "1.2.4";
  page.setState(mine);
  assert.equal(opts.version.textContent, "pochi v1.2.4");
  page.disconnectAll();
  assert.equal(opts.version.textContent, "");
});

test("1 つの舞台で 2 匹・4 件。切断した席は残し、復帰と離脱に追従する", async () => {
  const { opts, seen, removed } = setup();
  const room = createWorkroom(opts);
  room.layout(1920, 1080);
  room.setMachines([self, peer]);
  room.setState(state(self, 3));
  room.setState(state(peer, 1));
  await settle();
  room.update(1000);
  assert.equal(room.summary.textContent, "2 匹が作業中");
  assert.deepEqual(seen.map(s => s.use).sort(), ["cards", "lottie", "sprite"]);
  const other = seen.find(s => s.use === "lottie");
  assert.equal(other.view.jobs, 1);
  assert.deepEqual(other.peers.map(p => p.jobs), [3, 1]);
  assert.ok(!JSON.stringify(other).includes("private"));
  assert.equal(seen.find(s => s.use === "cards").view.cards.length, 3);
  room.setState({ ...state(peer, 1), connected: false });
  assert.equal(room.summary.textContent, "1 匹が作業中");
  room.setState(state(peer, 2));
  assert.equal(room.summary.textContent, "2 匹が作業中");
  room.setMachines([self, { id: "c" }]);
  assert.deepEqual(removed, ["b"]);
  room.disconnectAll();
  assert.equal(room.summary.textContent, "0 匹が作業中");
  room.destroy();
});

// 仕事部屋の動きを、時計と床の大きさを決めて確かめる
function roam({ machines = [self, peer], width = 1200, height = 600 } = {}) {
  let now = 1_800_000_000_000;
  let t = 0;
  const { opts, root, seen } = setup({ focus: false, clock: () => now });
  const room = createWorkroom(opts);
  const floor = root.children[0].children.find(el => el.className === "floor");
  const resize = (w, h) => { Object.assign(floor, { clientWidth: w, clientHeight: h }); room.layout(); };
  resize(width, height);
  room.setMachines(machines);
  for (const m of machines) room.setState(state(m, 0));
  const find = (el, cls) => el.className === cls ? el : el.children.map(c => find(c, cls)).find(Boolean);
  return {
    room, seen, resize,
    part: (i, cls) => find(floor.children[i], cls),
    at: i => find(floor.children[i], "actor").style.transform,
    // 動き出した所で止めたいテストのために、1 回 (0.1 秒) ずつ進める
    run(seconds, until = () => false) {
      for (let i = 0; i < seconds * 10 && !until(); i++) { now += 100; t += 100; room.update(t); }
    },
  };
}

test("暇な子は席を離れ、仕事が入ると件数とモニターはすぐ変わり、次の描画から帰席する", async () => {
  const r = roam();
  await settle();
  r.room.setState(state(self, 1));
  r.run(0.1);
  const home = r.at(0);
  r.room.setState(state(self, 0));
  r.run(3600, () => r.at(0) !== home);
  r.run(2);
  const away = r.at(0);
  assert.notEqual(away, home);
  r.room.setState(state(self, 3));
  assert.equal(r.part(0, "jobs").textContent, "3 件");
  assert.equal(r.part(0, "seat").dataset.busy, "true");
  assert.equal(r.at(0), away, "状態が届いただけでは位置を書かない");
  r.seen.length = 0;
  r.run(0.1);
  assert.notEqual(r.at(0), away);
  assert.equal(r.seen.find(s => s.name === "a").view.state, "picking_up", "戻る間は仕事を受け取った様子");
  r.run(5);
  assert.equal(r.at(0), home);
  assert.equal(r.seen.findLast(s => s.name === "a").view.state, "working");
  assert.equal(r.seen.findLast(s => s.name === "a").view.jobs, 3);
  r.room.destroy();
});

test("切断した子はその場に残り、つながり直すとまた動く", async () => {
  const r = roam();
  await settle();
  r.room.setState(state(peer, 1));
  r.run(0.1);
  const home = r.at(1);
  r.room.setState(state(peer, 0));
  r.run(3600, () => r.at(1) !== home);
  r.room.setState({ ...state(peer, 0), connected: false });
  const stopped = r.at(1);
  assert.notEqual(stopped, home);
  r.run(130);
  assert.equal(r.at(1), stopped);
  assert.equal(r.part(1, "mark").textContent, "");
  r.room.setState(state(peer, 1));
  r.run(6);
  assert.equal(r.at(1), home);
  r.room.destroy();
});

test("窓の大きさや台数が変わったら、古い床の座標を残さない", async () => {
  const r = roam();
  await settle();
  r.run(40);
  for (const [w, h] of [[390, 500], [1600, 400], [0, 0], [800, 600]]) {
    r.resize(w, h);
    r.run(0.1);
    for (const i of [0, 1]) {
      const { left, top } = r.part(i, "seat").style;
      const [x, y] = r.at(i).match(/-?[\d.]+/g).map(Number);
      assert.ok(x + parseFloat(left) >= -1 && x + parseFloat(left) <= w + 1, r.at(i));
      assert.ok(y + parseFloat(top) >= -1 && y + parseFloat(top) <= h + 1, r.at(i));
    }
  }
  const before = r.at(0);
  r.room.layout();
  assert.equal(r.at(0), before, "大きさが同じなら置き直さない");
  r.room.destroy();
});

test("読み込み・初期化・描画の失敗はその席だけ標準素材に戻す", async () => {
  const { opts, seen } = setup({ focus: false, load: async m => {
    if (m?.id === "broken") throw Error("読めない");
    return config(m?.id ?? "shiba");
  } });
  const room = createWorkroom(opts);
  const all = [peer, { id: "bad" }, { id: "crash" }, { id: "broken" }];
  room.setMachines(all);
  for (const m of all) room.setState(state(m, 1));
  await settle();
  room.update(1000);
  await settle();
  seen.length = 0;
  room.update(1200);
  assert.deepEqual(seen.map(s => s.name).sort(), ["b", "shiba", "shiba", "shiba"]);
  room.destroy();
});

test("離脱前の遅い読み込みを同じ ID で入り直した席に反映しない", async () => {
  const old = Promise.withResolvers();
  let first = true;
  const { opts, seen } = setup({ focus: false, load: async m => {
    if (m?.id === "b" && first) { first = false; return old.promise; }
    return config(m?.id ?? "shiba");
  } });
  const room = createWorkroom(opts);
  room.setMachines([self, peer]);
  room.setState(state(peer, 1));
  room.setMachines([self]);
  room.setMachines([self, peer]);
  room.setState(state(peer, 2));
  old.resolve(config("stale"));
  await settle();
  room.update(1000);
  assert.ok(seen.some(s => s.name === "b" && s.view.jobs === 2));
  assert.ok(!seen.some(s => s.name === "stale"));
  room.destroy();
});

test("名簿変更で再送されない自分の状態を引き継ぎ、一覧の切断時は自分の表示に戻す", async () => {
  const { opts, root, seen } = setup();
  const page = createPeersDisplay(opts);
  const frames = () => root.children.filter(el => el.className.includes("tile"));
  assert.equal(frames().length, 1);
  page.layout(1200, 800);
  page.setMachines([self]);
  page.setState(state(self, 2));
  page.setMachines([self, peer]);
  assert.equal(frames().length, 0);
  await settle();
  page.update(1000);
  assert.ok(seen.some(s => s.name === "a" && s.view.jobs === 2));
  page.disconnectAll();
  assert.equal(frames().length, 1);
  const classic = setup({ classic: true, focus: false });
  createPeersDisplay(classic.opts).setMachines([self, peer]);
  assert.equal(classic.root.children.filter(el => el.className === "tile").length, 2);
});

test("LAN 一覧で 1 台だけになれば iframe に最新の状態を渡す", async () => {
  const { opts, root } = setup({ focus: false });
  const page = createPeersDisplay(opts);
  page.setMachines([self, peer]);
  page.setState(state(self, 1));
  page.setState(state(peer, 2));
  await settle();
  page.setMachines([self]);
  const frame = root.children[0].children[0];
  assert.equal(frame.tagName, "iframe");
  const messages = [];
  frame.contentWindow = { postMessage: data => messages.push(data) };
  page.onMessage({ origin: opts.origin, source: frame.contentWindow, data: { type: "pochi:ready" } });
  assert.equal(messages[0].snapshot.runners.length, 1);
});

test("Aseprite の JSON が正しくても、PNG が壊れていれば初期化の失敗として扱う", async t => {
  const { loadAnimation } = await import("../plugins/lib/dom-sprite.js");
  t.mock.method(globalThis, "fetch", async () => ({
    ok: true, json: async () => ({ meta: { image: "atlas.png" }, frames: [{ frame: { x: 0, y: 0, w: 16, h: 16 } }] }),
  }));
  globalThis.Image = class {
    async decode() { throw Error("PNG が不正"); }
  };
  t.after(() => { delete globalThis.Image; });
  await assert.rejects(loadAnimation({ url: path => path }, { atlas: "atlas.json" }), /PNG が不正/);
});
