import { test } from "node:test";
import assert from "node:assert/strict";
import { fakeDoc, FakeElement, silentLog } from "./fake-dom.js";
import { createWorkroom, seatView, wallLayout, boardLayout, clockText } from "../runtime/workroom.js";
import { roomLayout } from "../runtime/roaming.js";
import { activities } from "../runtime/activities.js";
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

test("壁に置くものは画面に収まり、互いに重ならず、机のモニターにかからない", () => {
  const apart = (a, b) => a.x + a.w <= b.x + 1e-6 || b.x + b.w <= a.x + 1e-6 || a.y + a.h <= b.y + 1e-6 || b.y + b.h <= a.y + 1e-6;
  for (const [w, h] of [[1440, 900], [1920, 1080], [390, 844], [2560, 1080], [768, 1024], [1024, 768], [640, 360]]) {
    for (let count = 2; count <= 16; count++) {
      const room = roomLayout(count, w, h), what = `${w}×${h} ${count} 台`;
      const { window, clock, door, shelf, say, board } = wallLayout(room);
      for (const [name, b] of Object.entries({ window, clock, door, shelf, say, board })) {
        if (b) assert.ok(b.x >= 0 && b.y >= 0 && b.x + b.w <= w && b.y + b.h <= room.wall + 1e-6, `${what}: ${name}`);
      }
      const solid = [window, clock, shelf, board, say].filter(Boolean);
      solid.forEach((a, i) => solid.slice(0, i).forEach(b => assert.ok(apart(a, b), `${what}: ${JSON.stringify([a, b])}`)));
      const screen = { x: room.home.x + 54 * room.scale, y: room.home.y - 70 * room.scale, w: 30 * room.scale, h: 26 * room.scale };
      for (const b of [say, board]) assert.ok(apart(b, screen), `${what}: モニターにかかる`);
      // 全員が留守でも、ふつうの大きさの画面なら板の文字を 11px 以上に保つ
      const { font } = boardLayout(count - 1, board.w, board.h);
      assert.ok(font >= (Math.min(w, h) < 700 ? 5 : 11), `${what}: 板の文字 ${font}`);
    }
  }
});

test("時計は端末の時刻を 24 時間で、分を 2 桁で出す", () => {
  assert.deepEqual(clockText(new Date(2026, 11, 20, 9, 5).getTime()), { time: "9:05", date: "12 月 20 日 (日)" });
  assert.equal(clockText(new Date(2026, 11, 19, 21, 40).getTime()).time, "21:40");
});

function config(name) {
  return {
    display: { character: name, layers: [
      { use: "backdrop", with: {} }, { use: name === "b" ? "lottie" : "sprite", with: {} },
      { use: "cards", with: {} }, { use: "usage", with: {} }, { use: "stats", with: {} }, { use: "doctor", with: {} },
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
    root, version: new FakeElement("small"), document: fakeDoc, origin: "http://127.0.0.1:27624", focus: true, log: silentLog,
    registry: { sprite: plugin("sprite"), lottie: plugin("lottie"), cards: plugin("cards"), doctor: plugin("doctor"),
      usage: plugin("usage"), stats: plugin("stats") },
    load: async (m) => config(m?.id ?? "shiba"), ...options,
  };
  return { root, seen, removed, opts };
}
const settle = () => new Promise(resolve => setImmediate(resolve));

test("研究室の表示中に独自素材の仲間が増えたら、部屋を測り直して机を戻す", async () => {
  const { root, opts } = setup({
    load: async m => ({ ...config(m.id), standardLab: m.self }),
    labRenderer: { loadLab: async () => ({}), mountLab: () => ({ update() {}, destroy() {} }) },
  });
  const room = createWorkroom(opts);
  const el = root.children[0];
  Object.defineProperties(el, {
    clientWidth: { get: () => el.style.display === "none" ? 0 : 1280 },
    clientHeight: { get: () => el.style.display === "none" ? 0 : 720 },
  });
  room.setMachines([self]);
  room.setState(state(self, 0));
  await settle();
  room.update(1000);
  assert.equal(el.style.display, "none");
  room.setMachines([self, peer]);
  room.setState(state(peer, 0));
  await settle();
  room.update(2000);
  assert.equal(el.style.display, "");
  const desk = el.children.find(c => c.className === "desk");
  assert.ok(desk.style.transform.endsWith(`scale(${roomLayout(2, 1280, 720).scale})`), desk.style.transform);
  room.destroy();
});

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

// 部屋の動きを、時計と部屋の大きさを決めて確かめる
function enter({ machines = [self, peer], width = 1200, height = 800, jobs = 0,
  start = new Date(2026, 11, 20, 10, 0).getTime(), ...options } = {}) {
  let now = start;
  let t = 0;
  const { opts, root, seen, removed } = setup({ clock: () => now, ...options });
  const room = createWorkroom(opts);
  const el = root.children[0];
  const resize = (w, h) => { Object.assign(el, { clientWidth: w, clientHeight: h }); room.layout(); };
  const find = (e, cls) => e.className === cls ? e : e.children.map(c => find(c, cls)).find(Boolean);
  resize(width, height);
  room.setMachines(machines);
  for (const m of machines) room.setState(state(m, jobs));
  const pals = () => el.children.filter(c => c.className === "pal");
  return {
    room, seen, removed, resize, el, pals,
    size: () => roomLayout(machines.length, el.clientWidth, el.clientHeight),
    part: (i, cls) => find(pals()[i], cls),
    find: cls => find(el, cls),
    at: i => find(pals()[i], "actor").style.transform,
    shown: i => pals()[i].style.display !== "none",
    // 動き出した所で止めたいテストのために、1 回 (0.1 秒) ずつ進める
    run(seconds, until = () => false) {
      for (let i = 0; i < seconds * 10 && !until(); i++) { now += 100; t += 100; room.update(t); }
    },
    board: () => {
      const b = find(el, "board");
      return b.style.display === "none" ? null
        : b.children.filter(c => c.className === "row").map(r => r.children.map(c => c.textContent).join(" "));
    },
  };
}

test("机は持ち主の 1 つだけ。仕事中と切断中の仲間は部屋におらず、壁の板に出る", async () => {
  const r = enter({ machines: [self, peer, { id: "c" }, { id: "d" }] });
  await settle();
  r.run(1);
  assert.equal(r.el.children.filter(c => c.className === "desk").length, 1);
  assert.deepEqual([0, 1, 2, 3].map(r.shown), [true, true, true, true]);
  assert.equal(r.board(), null, "誰も留守でなければ板を出さない");
  r.room.setState(state(peer, 2));
  r.room.setState({ ...state({ id: "c" }, 0), connected: false });
  assert.deepEqual(r.board(), ["名前 b 2 件", "名前 c 切断中"], "帰るのを待たずに板へ出す");
  assert.equal(r.shown(1), true, "すぐには消えず、戸口まで走る");
  r.run(8);
  assert.deepEqual([0, 1, 2, 3].map(r.shown), [true, false, false, true]);
  r.room.setState(state(peer, 0));
  assert.deepEqual(r.board(), ["名前 c 切断中"]);
  r.run(0.1);
  assert.equal(r.shown(1), true, "仕事が終わると戸口から入ってくる");
  const { door, guest } = r.size();
  const [x] = r.at(1).match(/-?[\d.]+/g).map(Number);
  assert.ok(Math.abs(x + 36 * guest - door.x) < 12 * guest);
  r.room.destroy();
});

test("GitHub につながらない仲間も留守として理由を出し、終わった直後の仲間は部屋で喜ぶ", async () => {
  const r = enter({ machines: [self, peer, { id: "c" }] });
  const b = state(peer, 0), c = state({ id: "c" }, 0);
  b.snapshot.state = "offline";
  c.snapshot.state = "success";
  r.room.setState(b);
  r.room.setState(c);
  await settle();
  r.run(1);
  assert.deepEqual(r.board(), ["名前 b GitHub 切断"]);
  assert.deepEqual([r.shown(1), r.shown(2)], [false, true]);
  assert.equal(r.seen.findLast(s => s.name === "c").view.state, "success");
  r.room.destroy();
});

test("開いたときに来ていた仲間は最初から部屋にいて、あとから来た仲間は戸口から入る", async () => {
  const r = enter();
  await settle();
  r.run(0.1);
  const near = i => {
    const { door, guest } = r.size();
    const [x, y] = r.at(i).match(/-?[\d.]+/g).map(Number);
    return Math.hypot(x + 36 * guest - door.x, y + 63 * guest - door.y) < 12 * guest;
  };
  assert.equal(near(1), false);
  r.run(5);
  r.room.setMachines([self, peer, { id: "c" }]);
  r.room.setState(state({ id: "c" }, 0));
  r.run(0.1);
  assert.equal(near(2), true);
  r.room.destroy();
});

test("ローカル表示の吹き出しには自分のジョブと警告だけを渡し、負荷と集計の欄は作らない", async () => {
  const r = enter({ jobs: 3 });
  await settle();
  r.run(1);
  assert.deepEqual([...new Set(r.seen.map(s => s.use))].sort(), ["cards", "doctor", "sprite"]);
  const card = r.seen.findLast(s => s.use === "cards");
  assert.equal(card.name, "a");
  assert.equal(card.view.cards.length, 3);
  const pal = r.seen.findLast(s => s.use === "sprite");
  assert.deepEqual(pal.peers.map(p => p.jobs), [3, 3]);
  assert.ok(!JSON.stringify([pal.view, pal.peers]).includes("private"));
  r.room.destroy();

  const lan = enter({ jobs: 3, focus: false });
  await settle();
  lan.run(1);
  assert.deepEqual([...new Set(lan.seen.map(s => s.use))], ["sprite"], "LAN の一覧には件数だけを出す");
  assert.equal(lan.part(0, "jobs").textContent, "3 件");
  lan.room.destroy();
});

test("暇な持ち主は机を離れ、仕事が入ると件数とモニターはすぐ変わり、次の描画から机へ戻る", async () => {
  const r = enter({ focus: false });
  await settle();
  r.room.setState(state(self, 1));
  r.run(6);
  const home = r.at(0);
  r.room.setState(state(self, 0));
  r.run(3600, () => r.at(0) !== home);
  r.run(2);
  const away = r.at(0);
  assert.notEqual(away, home);
  r.room.setState(state(self, 3));
  assert.equal(r.part(0, "jobs").textContent, "3 件");
  assert.equal(r.find("desk").dataset.busy, "true");
  assert.equal(r.at(0), away, "状態が届いただけでは位置を書かない");
  r.seen.length = 0;
  r.run(0.1);
  assert.notEqual(r.at(0), away);
  assert.equal(r.seen.find(s => s.name === "a").view.state, "picking_up", "戻る間は仕事を受け取った様子");
  r.run(6);
  assert.equal(r.at(0), home);
  assert.equal(r.seen.findLast(s => s.name === "a").view.state, "working");
  assert.equal(r.seen.findLast(s => s.name === "a").view.jobs, 3);
  r.room.destroy();
});

test("持ち主が切断したらその場に残し、一覧ごと切れたら仲間は全員留守にする", async () => {
  const r = enter({ focus: false });
  await settle();
  r.run(5);
  r.room.disconnectAll();
  const stopped = r.at(0);
  assert.equal(r.part(0, "jobs").textContent, "切断中");
  assert.deepEqual(r.board(), ["名前 b 切断中"]);
  r.run(130);
  assert.equal(r.at(0), stopped);
  assert.equal(r.part(0, "mark").textContent, "");
  assert.deepEqual([r.shown(0), r.shown(1)], [true, false]);
  r.room.setMachines([self, { id: "c" }]);
  assert.deepEqual(r.removed, ["b"]);
  r.room.destroy();
});

test("窓の大きさが変わったら、古い部屋の座標を残さない", async () => {
  const r = enter({ machines: [self, peer, { id: "c" }], focus: false });
  await settle();
  r.run(40);
  r.room.setState(state({ id: "c" }, 1));
  r.run(0.1);
  for (const [w, h] of [[390, 700], [1600, 700], [0, 0], [800, 600]]) {
    r.resize(w, h);
    r.run(0.1);
    for (const i of [0, 1]) {
      const [x, y] = r.at(i).match(/-?[\d.]+/g).map(Number);
      assert.ok(x >= -1 && x <= w + 1 && y >= -1 && y <= h + 1, `${w}×${h} ${r.at(i)}`);
    }
    assert.equal(r.shown(2), false, "帰る途中だった仲間は、帰ったことにする");
  }
  const before = r.at(0);
  r.room.layout();
  assert.equal(r.at(0), before, "大きさが同じなら置き直さない");
  r.room.destroy();
});

test("読み込み・初期化・描画の失敗はその 1 匹だけ標準素材に戻す", async () => {
  const { opts, seen } = setup({ focus: false, load: async m => {
    if (m?.id === "broken") throw Error("読めない");
    return config(m?.id ?? "shiba");
  } });
  const room = createWorkroom(opts);
  const all = [peer, { id: "bad" }, { id: "crash" }, { id: "broken" }];
  room.setMachines(all);
  for (const m of all) room.setState(state(m, 0));
  await settle();
  room.update(1000);
  await settle();
  seen.length = 0;
  room.update(1200);
  assert.deepEqual(seen.map(s => s.name).sort(), ["b", "shiba", "shiba", "shiba"]);
  room.destroy();
});

test("離脱前の遅い読み込みを同じ ID で入り直した仲間に反映しない", async () => {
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
  room.setState(state(peer, 0));
  old.resolve(config("stale"));
  await settle();
  room.update(1000);
  assert.ok(seen.some(s => s.name === "b"));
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

// 性格の指定。活発な子が散歩し、のんびりなら昼寝をする (どちらもひとりで過ごす) 区間を選び、頭の上の印で見分ける
const lively = { id: "mac-2", self: false };
function wanderRound() {
  const seats = [self, lively].map(m => seatView(state(m, 0)));
  const of = (n, ...given) => activities(seats, n, new Map(given)).get(lively.id).action;
  for (let n = 29000000; n < 29001000; n++) if (of(n) === "walk" && of(n, [lively.id, "quiet"]) === "nap") return n;
  throw Error("性格で過ごし方の変わる区間が無い");
}

test("性格の指定・変更・解除は同じ区間の途中で効き、読めない間は直前の指定を保つ", async (t) => {
  let given, broken = false, rev = 0;
  const r = enter({
    machines: [self, lively], start: wanderRound() * 60000 + 2000,
    load: async m => {
      if (broken && m?.id === lively.id) throw Error("読めない");
      const c = config(m?.id ?? "shiba");
      return m?.id === lively.id ? { ...c, display: { ...c.display, personality: given } } : c;
    },
  });
  t.after(() => r.room.destroy()); // 途中で落ちても、読み直しのタイマーを残さない
  const sync = async () => {
    r.room.setState(state(lively, 0, "r" + ++rev));
    r.run(0.1); // 読み終わる前にも描く (前の性格で選んだ行動が残っている)
    await settle();
    r.run(10);
    return r.part(1, "mark").textContent;
  };
  assert.equal(await sync(), "", "指定が無ければ散歩");
  given = "quiet";
  assert.equal(await sync(), "Zz", "のんびりにすると昼寝");
  broken = true;
  assert.equal(await sync(), "Zz", "読めなくても直前の性格のまま");
  broken = false;
  given = undefined;
  assert.equal(await sync(), "", "指定を外すと元の性格に戻る");
});

test("いなくなった仲間の性格の指定は、戻ってきたときに残っていない", async (t) => {
  let broken = false;
  const r = enter({
    machines: [self, lively], start: wanderRound() * 60000 + 2000,
    load: async m => {
      if (broken && m) throw Error("読めない");
      const c = config(m?.id ?? "shiba");
      return m?.id === lively.id ? { ...c, display: { ...c.display, personality: "quiet" } } : c;
    },
  });
  t.after(() => r.room.destroy()); // 途中で落ちても、読み直しのタイマーを残さない
  await settle();
  r.run(10);
  assert.equal(r.part(1, "mark").textContent, "Zz");
  broken = true;
  r.room.setMachines([self]);
  r.room.setMachines([self, lively]);
  r.room.setState(state(lively, 0));
  await settle();
  r.run(20);
  assert.equal(r.shown(1), true);
  assert.equal(r.part(1, "mark").textContent, "");
});

test("研究室には、この Mac と仲間の性格の指定を ID ごとに渡す", async () => {
  const given = { a: "curious", b: "quiet" };
  const calls = [];
  const { opts } = setup({
    load: async m => ({ ...config(m.id), standardLab: true, display: { ...config(m.id).display, personality: given[m.id] } }),
    labRenderer: { loadLab: async () => ({}), mountLab: () => ({ update: (...args) => calls.push(args), destroy() {} }) },
  });
  const room = createWorkroom(opts);
  const c = { id: "c", self: false };
  room.setMachines([self, peer, c]);
  for (const m of [self, peer, c]) room.setState(state(m, 0));
  await settle();
  room.update(1000);
  const traits = calls.at(-1)[3];
  assert.deepEqual([self, peer, c].map(m => traits.get(m.id)), ["curious", "quiet", undefined]);
  room.destroy();
});

test("触れた子だけが足を止めて押した側を向き、終わるとまた動き出す", async () => {
  const r = enter({ machines: [self, lively], start: wanderRound() * 60000 + 2000 });
  await settle();
  r.run(1);
  const touch = (i, clientX) => {
    r.part(i, "actor").getBoundingClientRect = () => ({ left: 100, top: 0, width: 50, height: 50 });
    r.pals()[i].listeners.click({ clientX });
  };
  const turned = i => r.part(i, "body").style.transform;
  r.run(20, () => { const before = r.at(1); r.run(0.1); return r.at(1) !== before; });
  const at = r.at(1);
  touch(1, 110);
  r.run(1);
  assert.equal(r.at(1), at);
  assert.equal(r.part(1, "mark").textContent, "♥");
  assert.match(turned(1), /scale\(-1, 1\)/);
  assert.notEqual(r.part(0, "mark").textContent, "♥");
  touch(1, 140);
  r.run(2);
  assert.match(turned(1), /scale\(1, 1\)/, "押し直すと、その側を向いて延びる");
  assert.equal(r.part(1, "mark").textContent, "♥");
  r.run(10, () => r.at(1) !== at);
  assert.notEqual(r.at(1), at);
  assert.equal(r.part(1, "mark").textContent, "");
  r.room.destroy();
});

test("触れている途中で仕事が入ったら切り上げ、仕事中の子は応えない", async () => {
  const r = enter();
  await settle();
  r.run(1);
  const touch = i => r.pals()[i].listeners.click({ clientX: 0 });
  touch(0);
  touch(1);
  r.run(0.5);
  assert.deepEqual([0, 1].map(i => r.part(i, "mark").textContent), ["♥", "♥"]);
  r.room.setState(state(self, 1));
  r.room.setState(state(peer, 1));
  r.run(0.1);
  assert.deepEqual([0, 1].map(i => r.part(i, "mark").textContent), ["", ""]);
  r.run(6);
  assert.equal(r.shown(1), false);
  touch(0);
  r.run(0.1);
  assert.notEqual(r.part(0, "mark").textContent, "♥");
  r.room.setState(state(self, 0));
  r.run(0.1);
  assert.notEqual(r.part(0, "mark").textContent, "♥", "仕事の前や途中に触れた分が、あとから出ない");
  r.room.destroy();
});

test("仕事部屋では標準の柴犬だけ毛色を変え、独自のキャラクターの色は変えない", async () => {
  const machines = [self, peer, { id: "c" }, { id: "d" }];
  const r = enter({ machines, load: async m => ({ ...config(m?.id ?? "shiba"), standardLab: m?.id !== "b" }),
    labRenderer: { loadLab: async () => ({}), mountLab() { throw Error("独自の子がいるので使わない"); } } });
  await settle();
  r.run(1);
  const colors = [0, 1, 2, 3].map(i => r.part(i, "body").style.filter ?? "");
  assert.equal(colors[1], "");
  assert.equal(new Set([colors[0], colors[2], colors[3]]).size, 3);
  r.room.destroy();
});
