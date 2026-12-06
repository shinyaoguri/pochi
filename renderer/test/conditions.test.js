import { test } from "node:test";
import assert from "node:assert/strict";
import { evaluate, validateWhen } from "../runtime/conditions.js";

const view = (o = {}) => ({ state: "working", jobs: 2, host: { cpu: 0.9, mem: 0.3, thermal: "fair" }, now: 0, ...o });
const at = (h, m) => new Date(2026, 0, 1, h, m);

test("when が無ければ常に満たす", () => {
  assert.equal(evaluate(undefined, view()), true);
});

test("state・metric・thermal を判定する", () => {
  assert.equal(evaluate({ state: ["working", "picking_up"] }, view()), true);
  assert.equal(evaluate({ state: ["idle"] }, view()), false);
  assert.equal(evaluate({ metric: "cpu", above: 0.8 }, view()), true);
  assert.equal(evaluate({ metric: "cpu", above: 0.9 }, view()), false, "above は境界を含まない");
  assert.equal(evaluate({ metric: "mem", below: 0.5 }, view()), true);
  assert.equal(evaluate({ metric: "jobs", above: 1 }, view()), true);
  assert.equal(evaluate({ thermal: ["serious", "critical"] }, view()), false);
});

test("1 つのオブジェクトは AND、配列は OR", () => {
  assert.equal(evaluate({ state: ["working"], metric: "cpu", above: 0.95 }, view()), false);
  assert.equal(evaluate([{ state: ["idle"] }, { metric: "cpu", above: 0.5 }], view()), true);
});

test("負荷の値が無いときは metric・thermal を満たさない (0 として扱わない)", () => {
  assert.equal(evaluate({ metric: "cpu", below: 0.5 }, view({ host: null })), false);
  assert.equal(evaluate({ thermal: ["nominal"] }, view({ host: null })), false);
  assert.equal(evaluate({ metric: "jobs", below: 5 }, view({ host: null })), true);
});

test("time は日をまたぐ範囲も判定する", () => {
  const night = { time: "18:00-06:00" };
  assert.equal(evaluate(night, view(), at(23, 0)), true);
  assert.equal(evaluate(night, view(), at(5, 59)), true);
  assert.equal(evaluate(night, view(), at(6, 0)), false);
  assert.equal(evaluate({ time: "09:00-17:00" }, view(), at(12, 0)), true);
  assert.equal(evaluate({ time: "09:00-17:00" }, view(), at(17, 0)), false);
});

test("知らない条件・誤った書き方は満たさない側に倒す", () => {
  assert.equal(evaluate({ script: "x" }, view()), false);
  assert.equal(evaluate({ above: 0.1 }, view()), false);
  assert.equal(evaluate({ time: "夜" }, view()), false);
});

test("validateWhen は書き方の誤りを列挙する", () => {
  assert.deepEqual(validateWhen({ state: ["idle"], metric: "cpu", above: 0.5 }), []);
  assert.deepEqual(validateWhen([{ time: "18:00-06:00" }, { thermal: ["critical"] }]), []);
  assert.equal(validateWhen({ metric: "gpu", above: 1 }).length, 1);
  assert.equal(validateWhen({ metric: "cpu" }).length, 1);
  assert.equal(validateWhen({ below: 1 }).length, 1);
  assert.equal(validateWhen({ time: "25:00-01:00" }).length, 1);
  assert.equal(validateWhen({ eval: "1" }).length, 1);
  assert.equal(validateWhen([]).length, 1);
  assert.equal(validateWhen("working").length, 1);
});
