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
