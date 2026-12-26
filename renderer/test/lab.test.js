import { test } from "node:test";
import assert from "node:assert/strict";
import { createPup, caption, stepFrame, sheets } from "../runtime/lab/behavior.js";
import { buildView } from "../runtime/view.js";
import { scenarioSnapshot } from "../runtime/source-mock.js";

const idle = { id: "mini", state: "idle", connected: true, jobs: 0 };
test("1匹でも机を回り、窓とソファで休む。仕事が割り込んだら現在地から戻る", () => {
  const pup = createPup("mini");
  const actions = new Set();
  let prev = null;
  for (let i = 0; i < 3000; i++) {
    const p = pup(idle, 0.1);
    assert.ok(p.x >= 20 && p.x <= 300 && p.y >= 45 && p.y <= 169);
    assert.ok(!(p.x > 60 && p.x < 260 && p.y > 65 && p.y < 140));
    if (prev) assert.ok(Math.hypot(p.x - prev.x, p.y - prev.y) <= 12);
    prev = p;
    actions.add(p.clip);
    if (p.y <= 60) actions.add("window");
  }
  for (const a of ["window", "walk", "sleep", "stretch", "yawn"]) assert.ok(actions.has(a), a);
  const work = { ...idle, jobs: 2, state: "picking_up" };
  assert.equal(pup(work, 0.1).clip, "picking_up");
  for (let i = 0; i < 50; i++) prev = pup(work, 0.1);
  assert.equal(prev.clip, "parallel");
  assert.equal(pup({ ...work, state: "success" }, 0.1).clip, "yay");
  for (let i = 0; i < 30; i++) prev = pup({ ...work, state: "success" }, 0.1);
  assert.equal(prev.clip, "parallel");
  assert.equal(pup({ ...idle, state: "cancelled" }, 0.1).clip, "cancelled");
  assert.equal(pup({ ...idle, connected: false }, 0.1).clip, "down");
});
test("実行中がカードの上限を超えても完了した人を別に伝える", () => {
  const now = 100000;
  const s = scenarioSnapshot(
    {
      state: "success",
      jobs: ["a", "b", "c", "d"].map((actor) => ({ actor })),
      recent: [{ actor: "e", conclusion: "success", concludedAgo: 0, finishedAgo: 2 }],
    },
    now,
  );
  const view = buildView(s, { connected: true, now });
  assert.match(caption(view), /eさん/);
  assert.deepEqual(sheets(view), ["a", "b", "c", "d"]);
  assert.doesNotMatch(caption(buildView(s, { connected: true, now: now + 6000 })), /eさん/);
  assert.deepEqual(sheets(buildView(null, { connected: false, now })), []);
});
test("全アニメのコマはアトラス内", () => {
  for (const id of Object.keys(clips))
    for (let t = 0; t < 4000; t += 25) {
      const { slot } = stepFrame(id, t);
      assert.ok(Number.isInteger(slot) && slot >= 0 && slot < 63);
    }
});

import { roomLayout } from "../runtime/roaming.js";
test("切り替え中に高さだけ0でも居場所を無限に作らない", () => {
  assert.deepEqual(roomLayout(3, 1280, 0).places, []);
});

import { notesFor, visits } from "../runtime/lab/index.js";
import { history, laptop } from "../runtime/lab/art.js";
import { clips } from "../runtime/lab/clips.js";
test("液晶の下辺、ヒンジ、キーボードの奥端は左右の端が一致する", () => {
  for (const blink of [false, true]) {
    const rows = new Map();
    laptop({
      fillRect(x, y, w, h) {
        for (const line of [96, 97, 98, 99]) {
          if (line < y || line >= y + h) continue;
          const [left, right] = rows.get(line) ?? [Infinity, -Infinity];
          rows.set(line, [Math.min(left, x), Math.max(right, x + w)]);
        }
      },
    }, blink);
    assert.equal(rows.size, 4);
    for (const edge of rows.values()) assert.deepEqual(edge, rows.get(97));
  }
});
test("片方の付箋を残し、残りの人だけ入れ替える", () => {
  assert.deepEqual(notesFor(["sora", "mugi"], ["mugi"], 0), [null, "mugi"]);
  assert.deepEqual(notesFor([null, "mugi"], ["mugi", "hina"], 0), ["hina", "mugi"]);
  assert.deepEqual(notesFor([null, null], ["sora", "sora"], 0), ["sora", "sora"]);
  assert.deepEqual(notesFor([null, null], ["a", "b", "c", "d"], 3000), ["c", "d"]);
});
test("壁の値は同じ秒では更新し、切断した期間は埋めない", () => {
  const sample = history();
  const h = { cpu: 0.2, mem: 0.3 };
  sample(0, h);
  assert.deepEqual(sample(500, { ...h, cpu: 1 }), [{ sec: 0, cpu: 1, mem: 0.3 }]);
  assert.equal(sample(61000, h).length, 1);
  assert.deepEqual(sample(61500, null), []);
  assert.equal(sample(64000, h).length, 1);
});
test("来訪者の会話は組ごとに分かれ、15匹でも場所が重ならない", () => {
  const peers = Array.from({ length: 15 }, (_, i) => ({ ...idle, id: "mac" + i }));
  const actions = new Map(
    peers.map(({ id }, i) => [id, i < 14 ? { action: "chat", partner: peers[i ^ 1].id } : { action: "nap" }]),
  );
  const layout = visits(peers, actions, 0);
  assert.equal(new Set([...layout.values()].map((v) => v.dest)).size, 15);
});

test("終了順が逆でも直近で結果が判明した人を選び、依頼者のない実行を別人にしない", () => {
  const now = 90000;
  const snap = scenarioSnapshot(
    {
      state: "success",
      recent: [
        { actor: "sora", conclusion: "success", finishedAgo: 2, concludedAgo: 1 },
        { actor: "hina", conclusion: "success", finishedAgo: 10, concludedAgo: 0 },
      ],
    },
    now,
  );
  assert.match(caption(buildView(snap, { connected: true, now })), /hina/);
  snap.runners = [{ status: "busy", job: null }];
  assert.deepEqual(sheets(buildView(snap, { connected: true, now })), ["…"]);
});

import { mountLab } from "../runtime/lab/index.js";
import { activities } from "../runtime/activities.js";
test("性格が変わっても、いる場所から続けて歩く", () => {
  const pup = createPup("mac-2");
  const seen = { quiet: 0, curious: 0 };
  let prev = pup(idle, 0.1, null, "quiet");
  for (let i = 1; i < 3000; i++) {
    const trait = Math.floor(i / 7) % 2 ? "curious" : "quiet";
    const p = pup(idle, 0.1, null, trait);
    const step = Math.hypot(p.x - prev.x, p.y - prev.y);
    // 1 秒に進む距離は、のんびりが 36、好奇心旺盛が 46
    assert.ok(step <= (trait === "quiet" ? 3.6 : 4.6) + 1e-6, `${trait}: ${step}`);
    if (p.clip === "walk") seen[trait] = Math.max(seen[trait], step);
    prev = p;
  }
  assert.ok(Math.abs(seen.quiet - 3.6) < 0.01 && Math.abs(seen.curious - 4.6) < 0.01, JSON.stringify(seen));
});

function stage() {
  const drawn = [];
  const g = new Proxy({}, {
    get: (own, key) => own[key] ?? ((...args) => { if (key === "fillText") drawn.push(args); return { width: 0 }; }),
    set: (own, key, value) => { own[key] = value; return true; },
  });
  // 画面上では 2 倍の大きさで、左上が (100, 50) にあることにする
  const canvas = {
    dataset: {}, getContext: () => g, setAttribute() {}, remove() {},
    addEventListener(type, fn) { canvas[type] = fn; },
    getBoundingClientRect: () => ({ left: 100, top: 50, width: 640, height: 360 }),
  };
  // 塗り替えの 1 枚ごとの canvas は別に作られる
  let made = 0;
  const sheet = () => ({ getContext: () => ({ drawImage() {}, getImageData: () => ({ data: [] }), putImageData() {} }) });
  const lab = mountLab({ ownerDocument: { createElement: () => made++ ? sheet() : canvas }, appendChild() {} }, [{}, {}]);
  const click = (x, y) => canvas.click({ clientX: 100 + x * 2, clientY: 50 + y * 2 });
  return { lab, canvas, click, where: name => drawn.findLast(([text]) => text === name)?.slice(1, 3) };
}
const mine = now => ({ ...buildView(null, { connected: true, now }), state: "idle", jobs: 0, connected: true, machine: { id: "mac-2" } });

test("研究室のこの Mac の子は、指定した性格で過ごす", () => {
  const spend = trait => {
    const { lab, canvas } = stage();
    return Array.from({ length: 1500 }, (_, i) => {
      lab.update(mine(i * 100), 0.1, [], new Map([["mac-2", trait]]));
      return canvas.dataset.action;
    });
  };
  const alone = trait => {
    const pup = createPup("mac-2");
    return Array.from({ length: 1500 }, () => pup(idle, 0.1, null, trait).clip);
  };
  assert.deepEqual(spend("quiet"), alone("quiet"));
  assert.deepEqual(spend(undefined), alone("playful"));
  assert.notDeepEqual(spend("quiet"), spend(undefined));
});

test("研究室に来た仲間も、指定した性格で過ごす", () => {
  const friend = { ...idle, id: "mac-5", name: "友" };
  const seats = [{ ...idle, id: "mac-2" }, friend];
  const of = (n, trait) => activities(seats, n, new Map([["mac-5", trait]])).get("mac-5").action;
  const round = Array.from({ length: 1000 }, (_, n) => n).find(n => of(n) === "walk" && of(n, "quiet") === "nap");
  assert.ok(round !== undefined, "性格で過ごし方の変わる区間が無い");
  const places = trait => {
    const { lab, where } = stage();
    const seen = new Set();
    for (let i = 0; i < 590; i++) {
      lab.update(mine(round * 60000 + i * 100), 0.1, [friend], new Map([["mac-5", trait]]));
      if (i > 300) seen.add(String(where("友")));
    }
    return seen.size;
  };
  assert.equal(places("quiet"), 1, "昼寝の場所から動かない");
  assert.ok(places(undefined) > 1, "散歩で歩き回る");
});

test("触れた子は足を止めて向き直り、終わると続きから歩く。仕事が入ればすぐ切り上げる", () => {
  const touched = createPup("mac-2"), alone = createPup("mac-2");
  const step = (pup, look, view = idle) => pup(view, 0.1, null, undefined, look);
  let p, q;
  for (let i = 0; i < 20 || p.clip !== "walk"; i++) { p = step(touched); q = step(alone); }
  for (const face of [-1, 1]) {
    for (let i = 0; i < 10; i++) {
      const g = step(touched, face);
      assert.deepEqual([g.x, g.y, g.face, g.clip, g.greeting], [p.x, p.y, face, "wag", true]);
    }
  }
  for (let i = 0; i < 1500; i++) assert.deepEqual(step(touched), step(alone), "触れなかったときと同じ続き");
  const g = step(touched, 1, { ...idle, jobs: 1, state: "working" });
  assert.ok(!g.greeting && g.clip !== "wag");
});

test("研究室では、押した所にいるいちばん手前の子だけが応え、少したつと元に戻る", () => {
  const friend = { ...idle, id: "mac-5", name: "友" };
  const { lab, canvas, click, where } = stage();
  // 2 匹が走り続ける追いかけっこの区間で、止まったことを見分ける
  const chase = Array.from({ length: 1000 }, (_, n) => n).find(n => activities([{ ...idle, id: "mac-2" }, friend], n).get("mac-5").action === "chase");
  let now = chase * 60000;
  const run = (seconds) => {
    for (let i = 0; i < seconds * 10; i++) { now += 100; lab.update(mine(now), 0.1, [friend]); }
  };
  run(20);
  const [x, foot] = where("友");
  click(160, 20); // 壁
  run(1);
  assert.notDeepEqual(where("友"), [x, foot], "誰もいない所を押しても歩き続ける");
  const at = where("友");
  click(at[0], at[1] - 10);
  run(2);
  assert.deepEqual(where("友"), at, "足を止める");
  assert.equal(canvas.dataset.greeting, "mac-5", "この Mac の子は応えない");
  run(2);
  assert.notDeepEqual(where("友"), at);
  assert.equal(canvas.dataset.greeting, "");
});

import { furniture } from "../runtime/lab/furniture.js";
test("集まった台数が増えるほど家具が増え、減らない", () => {
  assert.deepEqual(furniture(1), []);
  for (let n = 2; n <= 16; n++) {
    const now = furniture(n).map(f => f.id);
    for (const { id } of furniture(n - 1)) assert.ok(now.includes(id), `${n} 台で ${id} が消えた`);
  }
  assert.equal(furniture(2).length, 1);
  assert.equal(furniture(16).length, 6);
});

test("育った部屋は、1 匹になっても、エージェントと切れても残る", () => {
  const { lab, canvas } = stage();
  const snapshot = { runners: [], machine: { id: "mac-2" }, state: "idle", room: { machines: 8 } };
  const items = (snap, connected, now) => {
    lab.update({ ...buildView(snap, { connected, now }) }, 0.1);
    return canvas.dataset.furniture.split(" ").filter(Boolean).sort();
  };
  assert.deepEqual(items(snapshot, true, 0), ["bed1", "bed2", "plant", "rug"]);
  assert.deepEqual(items(null, false, 2000), ["bed1", "bed2", "plant", "rug"]);
  const old = stage();
  old.lab.update(buildView({ ...snapshot, room: undefined }, { connected: true, now: 0 }), 0.1);
  assert.equal(old.canvas.dataset.furniture, "", "台数を配らない古いエージェント");
});

test("昼寝の仲間は、ベッドがあればベッドで、足りなければ床で眠る", () => {
  const seats = ["a", "b", "c"].map(id => ({ ...idle, id }));
  const actions = new Map(seats.map(({ id }) => [id, { action: "nap" }]));
  const dests = beds => [...visits(seats, actions, 0, beds).values()].map(v => v.dest);
  assert.deepEqual(dests(["bed1", "bed2"]), ["bed1", "bed2", "place0"]);
  assert.deepEqual(dests([]), ["place0", "place1", "place2"]);
});

test("ひとりの子も、ベッドがあるときだけベッドで休む", () => {
  const visited = beds => {
    const pup = createPup("mini");
    const nodes = new Set();
    let prev;
    for (let i = 0; i < 6000; i++) {
      const p = pup(idle, 0.1, null, undefined, undefined, beds);
      if (prev) assert.ok(Math.hypot(p.x - prev.x, p.y - prev.y) <= 12);
      if (p.clip === "sleep") nodes.add(p.node);
      prev = p;
    }
    return nodes;
  };
  assert.ok(visited(["bed1", "bed2"]).has("bed1"));
  assert.deepEqual([...visited([])], ["sofa"]);
});

import { gather, waitSeconds, treatButton, COOLDOWN_MS, EATING_MS } from "../runtime/lab/treat.js";
test("おやつには休んでいる子だけが、どの画面でも同じ席に集まる", () => {
  const seats = Array.from({ length: 16 }, (_, i) => ({ ...idle, id: "mac" + i }));
  const goals = gather(seats, 5000, 6000);
  assert.equal(new Set([...goals.values()].map(v => v.dest)).size, 16, "場所が重ならない");
  const reversed = gather([...seats].reverse(), 5000, 6000);
  for (const [id, goal] of goals) assert.deepEqual(reversed.get(id), goal);
  assert.notDeepEqual([...gather(seats, 9000, 9500).keys()], [...goals.keys()], "近い席はあげるたびに変わる");
  const some = gather([{ ...idle, id: "a", jobs: 1 }, { ...idle, id: "b", connected: false }, { ...idle, id: "c", state: "offline" }, { ...idle, id: "d" }], 5000, 6000);
  assert.deepEqual([...some.keys()], ["d"]);
});

test("研究室は、おやつの間だけ集まり、仕事が入った子はすぐ帰る", () => {
  const friend = { ...idle, id: "mac-5", name: "友" };
  const { lab, canvas, where } = stage();
  const start = 60000 * 1000;
  let now = start;
  const run = (seconds, seat = friend) => {
    for (let i = 0; i < seconds * 10; i++) { now += 100; lab.update({ ...mine(now), treatAt: start }, 0.1, [seat]); }
  };
  run(12);
  assert.equal(canvas.dataset.treat, "true");
  const [x, name] = where("友");
  assert.ok([109, 137].includes(x) && name === 163, `器のそばにいる: ${x}, ${name}`);
  run(2, { ...friend, jobs: 1, state: "working" });
  assert.notEqual(where("友")[0], x);
  run(EATING_MS / 1000);
  assert.equal(canvas.dataset.treat, "false");
});

test("ひとりのときも、おやつを食べに来る", () => {
  const { lab, canvas } = stage();
  const seen = new Set();
  for (let i = 0; i < 150; i++) {
    lab.update({ ...mine(1e6 + i * 100), treatAt: 1e6 }, 0.1);
    seen.add(canvas.dataset.action);
  }
  assert.ok(seen.has("run") && seen.has("hop"));
});

test("おやつのボタンは、間隔が空くまで押せない。時計がずれていても待たせすぎない", async () => {
  assert.equal(waitSeconds(null, 0), 0);
  assert.equal(waitSeconds(1000, 1000), COOLDOWN_MS / 1000);
  assert.equal(waitSeconds(1000, 1000 + COOLDOWN_MS), 0);
  assert.equal(waitSeconds(9e9, 1000), COOLDOWN_MS / 1000);
  let click, given = 0, done;
  const el = { addEventListener: (_, fn) => { click = fn; } };
  const button = treatButton({ createElement: () => el }, () => { given++; return new Promise(r => { done = r; }); });
  button.update(true, null, 0);
  assert.equal(el.disabled, false);
  const first = click();
  click();
  assert.equal(given, 1, "送っている間は重ねて送らない");
  done();
  await first;
  button.update(true, 0.5, 30_000);
  assert.deepEqual([el.disabled, el.textContent], [true, "つぎのおやつまで 31 秒"]);
  await click();
  assert.equal(given, 1);
  button.update(false, null, 0);
  assert.equal(el.disabled, true, "切断中は押せない");
});
