import { test } from "node:test";
import assert from "node:assert/strict";
import { seatLayout } from "../runtime/workroom.js";
import { activities } from "../runtime/activities.js";
import { ROUND_SECONDS, roundAt, roaming, advance } from "../runtime/roaming.js";

const FLOORS = [[1440, 800], [390, 700], [2560, 880], [640, 300]];
const ids = count => Array.from({ length: count }, (_, i) => "mac-" + i);
const idle = id => ({ id, state: "idle", jobs: 0, connected: true });
const busy = id => ({ id, state: "working", jobs: 1, connected: true });
const gone = id => ({ id, state: "offline", jobs: 0, connected: false });
const all = (names, action) => new Map(names.map(id => [id, { action }]));
const STEP = 0.1;

// 72×68 の舞台ごと床に収まること。足元は舞台の (36, 63)。跳ねる分も含める
function assertInside({ x, y, hop = 0 }, s, w, h, what) {
  const e = 1e-6;
  assert.ok(x - 36 * s >= -e && x + 36 * s <= w + e, `${what}: 横に出た x=${x} s=${s} w=${w}`);
  assert.ok(y - (63 + hop) * s >= -e && y + 5 * s <= h + e, `${what}: 縦に出た y=${y} s=${s} h=${h}`);
}

test("区間番号と経過秒は時刻だけで決まる", () => {
  const t = 1_800_000_000_000;
  assert.deepEqual(roundAt(t), { round: t / 1000 / ROUND_SECONDS, elapsed: 0 });
  assert.deepEqual(roundAt(t + 59_900), { round: roundAt(t).round, elapsed: 59.9 });
  assert.equal(roundAt(t + ROUND_SECONDS * 1000).round, roundAt(t).round + 1);
});

test("同じ入力からは、いつ計算しても同じ行き先・向き・印になる", () => {
  const names = ids(9), boxes = seatLayout(9, 1440, 800);
  const plan = activities(names.map(idle), 7);
  const first = roaming(names, boxes, plan, 7, 23.4);
  roaming(names, boxes, plan, 8, 50);
  const reversed = new Map([...plan].reverse());
  assert.deepEqual(roaming(names, boxes, reversed, 7, 23.4), first);
});

test("1〜16 席・仕事の増減・切断を通して、誰も床の外へ出ない", () => {
  for (const [w, h] of FLOORS) {
    for (let count = 1; count <= 16; count++) {
      const names = ids(count), boxes = seatLayout(count, w, h);
      const at = new Map(names.map((id, i) => [id, { ...boxes[i].foot, face: 1 }]));
      for (let t = 0; t < ROUND_SECONDS * 6; t += STEP) {
        const round = Math.floor(t / ROUND_SECONDS), part = Math.floor(t / 17);
        const seats = names.map((id, i) =>
          (i * 7 + part) % 11 === 3 ? busy(id) : (i * 5 + part) % 13 === 4 ? gone(id) : idle(id));
        const goals = roaming(names, boxes, activities(seats, round), round, t % ROUND_SECONDS);
        assert.equal(goals.size, count);
        for (const [id, goal] of goals) {
          const s = boxes[0].scale;
          assertInside(goal, s, w, h, `${count} 席の行き先`);
          at.set(id, advance(at.get(id), goal, STEP, t));
          assertInside(at.get(id), s, w, h, `${count} 席の移動中`);
        }
      }
    }
  }
});

test("仕事が入ると次の 1 回から席へ近づき、部屋の端からでも 5 秒以内に座る", () => {
  for (const [w, h] of FLOORS) {
    for (let count = 2; count <= 16; count++) {
      const names = ids(count), boxes = seatLayout(count, w, h), s = boxes[0].scale;
      const home = boxes.at(-1).foot;
      const goal = roaming(names, boxes, all(names, "desk"), 0, 0).get(names.at(-1));
      const distance = p => Math.hypot(p.x - home.x, p.y - home.y);
      let at = { x: 36 * s, y: 63 * s, face: -1 };
      const before = distance(at);
      at = advance(at, goal, STEP, 0);
      assert.ok(distance(at) < before - s, "最初の 1 回で動き出す");
      assert.equal(at.arrived, false);
      for (let t = STEP; t < 5 && !at.arrived; t += STEP) at = advance(at, goal, STEP, t);
      assert.equal(at.arrived, true);
      at = advance(at, goal, STEP, 5);
      assert.deepEqual([at.x, at.y, at.face, at.arrived, at.hop], [home.x, home.y, 1, true, 0]);
    }
  }
});

test("切断した子は、その場で止まったまま動かない", () => {
  const names = ids(3), boxes = seatLayout(3, 1440, 800);
  const goal = roaming(names, boxes, all(names, "away"), 0, 12).get("mac-1");
  const from = { x: 500, y: 400, face: -1 };
  for (let t = 0; t < 30; t++) {
    const { x, y, face, hop } = advance(from, goal, 1, t);
    assert.deepEqual({ x, y, face, hop }, { ...from, hop: 0 });
  }
});

test("散歩は止まる場所を変えながら歩き、1 匹だけの部屋でも動く", () => {
  for (const count of [1, 2, 5, 16]) {
    const names = ids(count), boxes = seatLayout(count, 1440, 800);
    const places = new Set();
    for (let t = 0; t < ROUND_SECONDS; t++) {
      const goal = roaming(names, boxes, all(names, "walk"), 3, t).get("mac-0");
      places.add(Math.round(goal.x) + "," + Math.round(goal.y));
    }
    assert.ok(places.size > 1, `${count} 席で立ち止まったまま`);
  }
});

test("止まる場所は重ならず、仕事中の席のモニターを隠さない", () => {
  for (const [w, h] of FLOORS) {
    for (let count = 2; count <= 16; count++) {
      const names = ids(count), boxes = seatLayout(count, w, h), s = boxes[0].scale;
      for (let round = 0; round < 40; round++) {
        const seats = names.map((id, i) => (i + round) % 4 === 0 ? busy(id) : idle(id));
        const plan = activities(seats, round);
        for (const t of [0, 15, 35, 59]) {
          const rest = [...roaming(names, boxes, plan, round, t)].filter(([id]) => plan.get(id).action !== "chase");
          for (const [i, [id, a]] of rest.entries()) {
            for (const [other, b] of rest.slice(0, i)) {
              assert.ok(Math.hypot(a.x - b.x, a.y - b.y) > 30 * s, `${count} 席: ${id} と ${other} が重なる`);
            }
            for (const [n, seat] of seats.entries()) {
              if (!seat.jobs || seat.id === id) continue;
              // モニターは机 (幅 120) の 68〜98。キャラクターの体は足元から左右 18 とみなす
              const left = boxes[n].foot.x + 32 * s, right = left + 30 * s;
              const near = Math.abs(a.y - boxes[n].foot.y) < 60 * s;
              assert.ok(!near || a.x + 18 * s <= left || a.x - 18 * s >= right, `${id} が ${seat.id} の画面を隠す`);
            }
          }
        }
      }
    }
  }
});

test("昼寝は低い姿勢と印、おしゃべりは向き合って交互の吹き出しで見分ける", () => {
  const names = ids(6), boxes = seatLayout(6, 1440, 800), s = boxes[0].scale;
  const plan = all(names, "desk");
  plan.set("mac-0", { action: "nap" });
  plan.set("mac-1", { action: "chat", partner: "mac-5" });
  plan.set("mac-5", { action: "chat", partner: "mac-1" });
  const speakers = new Set();
  for (let t = 0; t < 12; t++) {
    const goals = roaming(names, boxes, plan, 4, t);
    assert.equal(goals.get("mac-0").mark, "nap");
    assert.equal(goals.get("mac-0").low, true);
    assert.equal(goals.get("mac-2").mark, null);
    const a = goals.get("mac-1"), b = goals.get("mac-5");
    assert.equal(a.y, b.y);
    assert.ok(Math.abs(a.x - b.x) <= 60 * s);
    assert.equal(a.face, Math.sign(b.x - a.x));
    assert.equal(b.face, -a.face);
    assert.deepEqual([a.mark, b.mark].sort(), ["chat", null]);
    speakers.add(a.mark);
  }
  assert.equal(speakers.size, 2);
});

test("追いかけっこは 2 匹とも走り続け、重ならずに後を追う", () => {
  for (const [w, h] of FLOORS) {
    for (let count = 2; count <= 16; count++) {
      const names = ids(count), boxes = seatLayout(count, w, h), s = boxes[0].scale;
      const plan = all(names, "desk");
      plan.set("mac-0", { action: "chase", partner: "mac-1" });
      plan.set("mac-1", { action: "chase", partner: "mac-0" });
      for (let round = 0; round < 2; round++) {
        let before = null, gaps = 0, samples = 0;
        const marks = new Set();
        for (let t = 0; t < ROUND_SECONDS; t += 0.5) {
          const goals = roaming(names, boxes, plan, round, t);
          const a = goals.get("mac-0"), b = goals.get("mac-1");
          if (before) assert.ok(Math.hypot(a.x - before.x, a.y - before.y) > s, "止まっている");
          before = a;
          samples++;
          if (Math.hypot(a.x - b.x, a.y - b.y) > 25 * s) gaps++;
          marks.add(a.mark).add(b.mark);
        }
        assert.ok(gaps / samples > 0.5, `${count} 席: 重なってばかりいる`);
        assert.deepEqual(marks, new Set(["run", "chase"]));
      }
    }
  }
});

test("窓の大きさを変えると、行き先も新しい床に収まる", () => {
  const names = ids(16), plan = activities(names.map(idle), 2);
  for (const [w, h] of [[2560, 880], [390, 700], [120, 90], [0, 0]]) {
    const boxes = seatLayout(16, w, h);
    for (const goal of roaming(names, boxes, plan, 2, 31).values()) {
      assert.ok(Number.isFinite(goal.x) && Number.isFinite(goal.y));
      assertInside(goal, boxes[0].scale, w, h, `${w}×${h}`);
    }
  }
});
