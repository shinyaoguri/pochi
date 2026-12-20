import { test } from "node:test";
import assert from "node:assert/strict";
import { activities } from "../runtime/activities.js";
import { ROUND_SECONDS, ACTOR, roomLayout, roundAt, roaming, advance } from "../runtime/roaming.js";

const ROOMS = [[1440, 900], [390, 844], [2560, 1080], [768, 1024], [640, 360]];
const ids = count => Array.from({ length: count }, (_, i) => "mac-" + i);
const OWNER = "mac-0";
const idle = id => ({ id, state: "idle", jobs: 0, connected: true });
const busy = id => ({ id, state: "working", jobs: 1, connected: true });
const gone = id => ({ id, state: "offline", jobs: 0, connected: false });
const all = (names, action) => new Map(names.map(id => [id, { action }]));
const scaleOf = (room, id) => id === OWNER ? room.scale : room.guest;
const STEP = 0.1;

// 72×68 の舞台ごと部屋に収まり、足元は壁に乗らないこと。跳ねる分も含める
function assertInside({ x, y, hop = 0 }, s, room, what) {
  const e = 1e-6;
  assert.ok(x - ACTOR.x * s >= -e && x + ACTOR.x * s <= room.width + e, `${what}: 横に出た x=${x} s=${s}`);
  assert.ok(y - (ACTOR.y + hop) * s >= -e && y + 5 * s <= room.height + e, `${what}: 縦に出た y=${y} s=${s}`);
  assert.ok(y >= room.wall - e, `${what}: 壁の上に乗った y=${y}`);
}

// 仕事の増減と切断を混ぜた、ある時点の全員の状態
const mixed = (names, part) => names.map((id, i) =>
  (i * 7 + part) % 11 === 3 ? busy(id) : (i * 5 + part) % 13 === 4 ? gone(id) : idle(id));

test("区間番号と経過秒は時刻だけで決まる", () => {
  const t = 1_800_000_000_000;
  assert.deepEqual(roundAt(t), { round: t / 1000 / ROUND_SECONDS, elapsed: 0 });
  assert.deepEqual(roundAt(t + 59_900), { round: roundAt(t).round, elapsed: 59.9 });
  assert.equal(roundAt(t + ROUND_SECONDS * 1000).round, roundAt(t).round + 1);
});

test("どの大きさの部屋でも、2〜16 台が同時に居られる場所と、机の分の広さがある", () => {
  for (const [w, h] of ROOMS) {
    for (let count = 2; count <= 16; count++) {
      const room = roomLayout(count, w, h), what = `${w}×${h} ${count} 台`;
      assert.ok(room.places.length > count, what);
      assert.ok(room.pairs.length >= Math.floor(count / 2), what);
      assert.ok(room.scale > room.guest, "持ち主をいちばん大きく描く");
      assert.ok(room.guest * 48 >= 24, `${what}: 小さすぎる ${room.guest}`);
      assert.ok(room.desk.left + 96 * room.scale <= w && room.home.y - 70 * room.scale >= 0, `${what}: 机が収まらない`);
      assertInside(room.home, room.scale, room, what);
      assertInside(room.door, room.guest, room, what);
      const used = room.pairs.flat();
      assert.equal(new Set(used).size, used.length);
      for (const [a, b] of room.pairs) assert.equal(room.places[a].row, room.places[b].row);
    }
  }
});

test("同じ入力からは、いつ計算しても同じ行き先・向き・印になる", () => {
  const views = ids(9).map(idle), room = roomLayout(9, 1440, 900);
  const plan = activities(views, 7);
  const first = roaming(views, OWNER, room, plan, 7, 23.4);
  roaming(views, OWNER, room, plan, 8, 50);
  const again = roaming(views.toReversed(), OWNER, room, new Map([...plan].reverse()), 7, 23.4);
  for (const [id, goal] of first) assert.deepEqual(again.get(id), goal);
});

test("2〜16 台・仕事の増減・切断を通して、誰も部屋の外へ出ず、机を突き抜けない", () => {
  for (const [w, h] of ROOMS) {
    for (let count = 2; count <= 16; count++) {
      const names = ids(count), room = roomLayout(count, w, h);
      const at = new Map(names.map(id => [id, { ...(id === OWNER ? room.home : room.door), face: 1 }]));
      for (let t = 0; t < ROUND_SECONDS * 6; t += STEP) {
        const round = Math.floor(t / ROUND_SECONDS), views = mixed(names, Math.floor(t / 17));
        const goals = roaming(views, OWNER, room, activities(views, round), round, t % ROUND_SECONDS);
        assert.equal(goals.size, count);
        for (const [id, goal] of goals) {
          const what = `${w}×${h} ${count} 台 ${id}`;
          assertInside(goal, scaleOf(room, id), room, what + " の行き先");
          const p = advance(at.get(id), goal, STEP, t, room.desk);
          at.set(id, p);
          assertInside(p, scaleOf(room, id), room, what + " の移動中");
          assert.ok(p.x <= room.desk.left + 1e-6 || p.y >= room.desk.foot - 1e-6, what + " が机を突き抜けた");
        }
      }
    }
  }
});

test("仕事が入ると、持ち主は机へ、仲間は戸口へ、次の 1 回から向かって 6 秒以内に着く", () => {
  for (const [w, h] of ROOMS) {
    for (let count = 2; count <= 16; count++) {
      const names = ids(count), room = roomLayout(count, w, h), views = names.map(busy);
      const goals = roaming(views, OWNER, room, activities(views, 0), 0, 0);
      for (const [id, home, out] of [[OWNER, room.home, false], ["mac-1", room.door, true]]) {
        const goal = goals.get(id), s = scaleOf(room, id);
        assert.deepEqual([goal.x, goal.y, goal.out], [home.x, home.y, out]);
        const start = { x: w - 36 * s, y: h - 5 * s, face: -1 };
        let at = advance(start, goal, STEP, 0, room.desk);
        assert.ok(Math.hypot(at.x - start.x, at.y - start.y) > s, "最初の 1 回で動き出す");
        for (let t = STEP; t < 6 && !at.arrived; t += STEP) at = advance(at, goal, STEP, t, room.desk);
        assert.equal(at.arrived, true, `${w}×${h} ${count} 台 ${id}`);
        at = advance(at, goal, STEP, 6, room.desk);
        assert.deepEqual([at.x, at.y, at.face, at.hop], [home.x, home.y, 1, 0]);
      }
    }
  }
});

test("部屋にいる仲間は仕事の無い子だけ。終わった直後と設定の失敗は部屋で見せる", () => {
  const views = [busy(OWNER), busy("mac-1"), gone("mac-2"), idle("mac-3"),
    { ...idle("mac-4"), state: "success" }, { ...idle("mac-5"), state: "error" },
    { ...idle("mac-6"), state: "offline" }, { ...busy("mac-7"), state: "success" }];
  const room = roomLayout(views.length, 1440, 900);
  const goals = roaming(views, OWNER, room, activities(views, 1), 1, 5);
  assert.deepEqual([...goals].filter(([, g]) => g.out).map(([id]) => id), ["mac-1", "mac-2", "mac-6", "mac-7"]);
});

test("切断した持ち主は、その場で止まったまま動かない", () => {
  const views = [gone(OWNER), idle("mac-1")], room = roomLayout(2, 1440, 900);
  const goal = roaming(views, OWNER, room, activities(views, 0), 0, 12).get(OWNER);
  const from = { x: 500, y: 600, face: -1 };
  for (let t = 0; t < 30; t++) {
    const { x, y, face, hop } = advance(from, goal, 1, t, room.desk);
    assert.deepEqual({ x, y, face, hop }, { ...from, hop: 0 });
  }
});

test("散歩は止まる場所を変えながら歩く", () => {
  for (const count of [2, 5, 16]) {
    const views = ids(count).map(idle), room = roomLayout(count, 1440, 900);
    for (const id of [OWNER, "mac-1"]) {
      const places = new Set();
      for (let t = 0; t < ROUND_SECONDS; t++) {
        const goal = roaming(views, OWNER, room, all(ids(count), "walk"), 3, t).get(id);
        places.add(Math.round(goal.x) + "," + Math.round(goal.y));
      }
      assert.ok(places.size > 1, `${count} 台: ${id} が立ち止まったまま`);
    }
  }
});

test("止まる場所は重ならず、机・モニター・机に着いた持ち主を隠さない", () => {
  for (const [w, h] of ROOMS) {
    for (let count = 2; count <= 16; count++) {
      const names = ids(count), room = roomLayout(count, w, h);
      for (let round = 0; round < 40; round++) {
        const views = names.map((id, i) => (i + round) % 4 === 0 ? busy(id) : idle(id));
        const plan = activities(views, round);
        for (const t of [0, 15, 35, 59]) {
          const rest = [...roaming(views, OWNER, room, plan, round, t)]
            .filter(([id, g]) => !g.out && plan.get(id).action !== "chase");
          for (const [i, [id, a]] of rest.entries()) {
            const what = `${w}×${h} ${count} 台 ${round} 区間: ${id}`;
            for (const [other, b] of rest.slice(0, i)) {
              // 持ち主は大きいので、部屋の端では隣へ少し寄る
              const near = [id, other].includes(OWNER) ? 36 : 44;
              assert.ok(Math.hypot(a.x - b.x, a.y - b.y) > near * room.guest, `${what} と ${other} が重なる`);
            }
            if (id === OWNER) continue;
            // 体は足元から左右 24・上 56。机と持ち主は、足元より上の、持ち主の左端 (24) から右
            const clear = a.x + 24 * room.guest <= room.home.x - 24 * room.scale
              || a.y - 56 * room.guest >= room.home.y;
            assert.ok(clear, `${what} が机の前に立つ`);
          }
        }
      }
    }
  }
});

test("1 匹に仕事が入っても、組と関係ない子の居場所はほとんど変わらない", () => {
  const names = ids(8), room = roomLayout(8, 1440, 900);
  let moved = 0, total = 0;
  for (let round = 0; round < 60; round++) {
    const plan = all(names, "nap");
    const before = roaming(names.map(idle), OWNER, room, plan, round, 5);
    const after = roaming(names.map((id, i) => i === 3 ? busy(id) : idle(id)), OWNER, room, plan, round, 5);
    for (const id of names.filter(id => id !== "mac-3")) {
      total++;
      if (before.get(id).x !== after.get(id).x || before.get(id).y !== after.get(id).y) moved++;
    }
  }
  assert.ok(moved / total < 0.2, `${moved}/${total} が動いた`);
});

test("昼寝は低い姿勢と印、おしゃべりは向き合って交互の吹き出しで見分ける", () => {
  const names = ids(6), room = roomLayout(6, 1440, 900);
  const views = names.map(idle);
  const plan = all(names, "nap");
  plan.set(OWNER, { action: "chat", partner: "mac-5" });
  plan.set("mac-5", { action: "chat", partner: OWNER });
  const speakers = new Set();
  for (let t = 0; t < 12; t++) {
    const goals = roaming(views, OWNER, room, plan, 4, t);
    assert.equal(goals.get("mac-1").mark, "nap");
    assert.equal(goals.get("mac-1").low, true);
    const a = goals.get(OWNER), b = goals.get("mac-5");
    assert.equal(a.y, b.y);
    assert.ok(Math.abs(a.x - b.x) <= 60 * room.scale);
    assert.equal(a.face, Math.sign(b.x - a.x));
    assert.equal(b.face, -a.face);
    assert.deepEqual([a.mark, b.mark].sort(), ["chat", null]);
    speakers.add(a.mark);
  }
  assert.equal(speakers.size, 2);
});

test("追いかけっこは 2 匹とも走り続け、重ならずに後を追い、空いていれば広く使う", () => {
  for (const [w, h] of ROOMS) {
    for (let count = 2; count <= 16; count++) {
      const names = ids(count), room = roomLayout(count, w, h), s = room.guest;
      const views = names.map((id, i) => i === 1 || i === 2 || count === 2 ? idle(id) : busy(id));
      const [p, q] = count === 2 ? names : ["mac-1", "mac-2"];
      const plan = all(names, "desk");
      plan.set(p, { action: "chase", partner: q });
      plan.set(q, { action: "chase", partner: p });
      for (let round = 0; round < 2; round++) {
        let before = null, gaps = 0, samples = 0;
        const marks = new Set(), xs = [];
        for (let t = 0; t < ROUND_SECONDS; t += 0.5) {
          const goals = roaming(views, OWNER, room, plan, round, t);
          const a = goals.get(p), b = goals.get(q);
          if (before) assert.ok(Math.hypot(a.x - before.x, a.y - before.y) > s, "止まっている");
          before = a;
          samples++;
          if (Math.hypot(a.x - b.x, a.y - b.y) > 25 * s) gaps++;
          marks.add(a.mark).add(b.mark);
          xs.push(a.x);
        }
        assert.ok(gaps / samples > 0.5, `${count} 台: 重なってばかりいる`);
        assert.deepEqual(marks, new Set(["run", "chase"]));
        if (room.places.filter(at => at.row === 0).length > 2 && w === 1440) {
          assert.ok(Math.max(...xs) - Math.min(...xs) > 1.5 * 58 * s, "空いている隣まで走らない");
        }
      }
    }
  }
});

test("大きさが 0 や極端に小さい部屋でも、数でない座標を返さない", () => {
  const views = ids(16).map(idle), plan = activities(views, 2);
  for (const [w, h] of [[120, 90], [40, 900], [900, 40], [0, 0]]) {
    const room = roomLayout(16, w, h);
    for (const goal of roaming(views, OWNER, room, plan, 2, 31).values()) {
      assert.ok(Number.isFinite(goal.x) && Number.isFinite(goal.y), `${w}×${h}`);
    }
  }
});
