import { test } from "node:test";
import assert from "node:assert/strict";
import { seatView } from "../runtime/workroom.js";
import { activities, personality } from "../runtime/activities.js";

const idle = id => Object.freeze({ id, state: "idle", jobs: 0, connected: true });
const pair = [idle("a"), idle("b")];
const playful = new Map([["a", "playful"], ["b", "playful"]]);
const rounds = Array.from({ length: 100 }, (_, i) => i);

test("同じ ID に同じ性格を割り当て、指定を外すと元に戻る", () => {
  const ids = Array.from({ length: 16 }, (_, i) => "mac-" + i);
  const original = ids.map(id => personality(id));
  assert.ok(new Set(original).size > 1);
  assert.equal(personality("a", "quiet"), "quiet");
  assert.equal(personality("a", "playful"), "playful");
  assert.equal(personality("a", "unknown"), personality("a"));
  assert.deepEqual(ids.map(id => personality(id)), original);
});

test("1 匹でも散歩や昼寝をし、性格によって選びやすい行動が違う", () => {
  function walks(trait) {
    const actions = rounds.map(n => activities([idle("a")], n, new Map([["a", trait]])).get("a").action);
    assert.deepEqual(new Set(actions), new Set(["walk", "nap"]));
    return actions.filter(a => a === "walk").length;
  }
  assert.ok(walks("playful") > walks("quiet"));
});

test("1〜16 台で名簿順やどの端末から見たかに依存せず、遊び相手は互いに 1 匹だけ", () => {
  for (let count = 1; count <= 16; count++) {
    const seats = Array.from({ length: count }, (_, i) => idle("mac-" + i));
    let shared = 0;
    for (const n of rounds) {
      const plan = activities(seats, n);
      const other = seats.toReversed().map(s => ({ ...s, name: "別の表示名", self: s === seats[0] }));
      assert.deepEqual(activities(other, n), plan);
      assert.equal(plan.size, count);
      for (const [id, a] of plan) {
        if (!a.partner) continue;
        shared++;
        assert.notEqual(id, a.partner);
        assert.deepEqual(plan.get(a.partner), { action: a.action, partner: id });
      }
    }
    assert.equal(shared > 0, count > 1);
  }
});

test("仕事部屋の入力で、仕事が入った子はすぐ帰席し、遊び相手も解散する", () => {
  const n = rounds.find(i => activities(pair, i, playful).get("a").partner === "b");
  assert.ok(Number.isInteger(n));
  for (const state of ["picking_up", "working", "success", "failure", "cancelled", "idle"]) {
    const seat = seatView({ id: "a", connected: true, snapshot: {
      state, runners: [{ status: "idle" }, { status: "busy", job: null }],
    } });
    const plan = activities([seat, idle("b")], n, playful);
    assert.deepEqual(plan.get("a"), { action: "desk" });
    assert.equal(plan.get("b").partner, undefined);
  }
  assert.equal(activities(pair, n, playful).get("a").partner, "b");
});

test("切断や離脱後に残った子は単独で過ごし、再参加するとまた遊べる", () => {
  const n = rounds.find(i => activities(pair, i, playful).get("a").partner === "b");
  const solo = activities([idle("a")], n, playful);
  for (const change of [{ connected: false }, { state: "offline" }]) {
    const plan = activities([idle("a"), { ...idle("b"), ...change }], n, playful);
    assert.deepEqual(plan.get("b"), { action: "away" });
    assert.deepEqual(plan.get("a"), solo.get("a"));
  }
  assert.deepEqual(activities(pair, n, playful).get("b").partner, "a");
});

test("仕事開始・結果・設定エラーの表示を優先し、欠測を暇と扱わない", () => {
  for (const state of ["picking_up", "working", "success", "failure", "cancelled", "syncing", "error"]) {
    assert.equal(activities([{ ...idle("a"), state }], 0).get("a").action, "desk");
  }
  assert.equal(activities([{ ...idle("a"), jobs: null }], 0).get("a").action, "desk");
});
