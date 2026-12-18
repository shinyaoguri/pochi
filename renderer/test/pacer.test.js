import { test } from "node:test";
import assert from "node:assert/strict";
import { createPacer, frameInterval } from "../runtime/pacer.js";

// 60Hz の rAF の時刻 (ms)
const frames = (count, step = 1000 / 60) => Array.from({ length: count }, (_, i) => (i + 1) * step);

test("間隔の下限が 0 なら毎回描き、経過秒をそのまま渡す", () => {
  const pace = createPacer({ start: 0 });
  const got = frames(3).map(pace);
  assert.equal(got.length, 3);
  for (const dt of got) assert.ok(Math.abs(dt - 1 / 60) < 1e-9);
});

test("100ms の下限では 60Hz の 6 回に 1 回だけ描き、描かなかった分の時間をまとめて渡す", () => {
  const pace = createPacer({ minIntervalMs: 100, start: 0 });
  const got = frames(60).map(pace);
  const drawn = got.filter((dt) => dt !== null);
  assert.equal(drawn.length, 10, "1 秒で 10 回");
  assert.ok(got.slice(0, 5).every((dt) => dt === null), "間隔に満たないうちは描かない");
  const total = drawn.reduce((a, b) => a + b, 0);
  assert.ok(Math.abs(total - 1) < 1e-9, `渡した dt の合計が経過時間と一致する (${total})`);
});

test("rAF の時刻が少し早まっても、1 回分遅らせない", () => {
  const pace = createPacer({ minIntervalMs: 100, start: 0 });
  assert.equal(pace(50), null);
  assert.ok(Math.abs(pace(99) - 0.099) < 1e-9);
  assert.equal(pace(150), null, "描いた時刻から数え直す");
});

test("1 回に渡す dt は上限で切る", () => {
  const pace = createPacer({ minIntervalMs: 100, start: 0 });
  assert.equal(pace(5000), 0.25);
  assert.equal(pace(5050), null);
});

test("?fps= は 1〜59 の整数のときだけ間引き、それ以外は毎フレーム描く", () => {
  assert.equal(frameInterval("10"), 100);
  assert.equal(frameInterval("1"), 1000);
  assert.equal(frameInterval("59"), 1000 / 59);
  for (const v of [null, "", "0", "60", "99", "100", "-5", "10.5", "1e1", " 10", "010", "abc"]) {
    assert.equal(frameInterval(v), 0, `${JSON.stringify(v)}`);
  }
});
