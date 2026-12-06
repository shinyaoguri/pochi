import { test } from "node:test";
import assert from "node:assert/strict";
import { asepriteFrames, pickWeighted, Player, stripFrames } from "../runtime/anim.js";

test("stripFrames は横一列のシートを等分する", () => {
  const f = stripFrames(64, 16, 4, 10);
  assert.equal(f.length, 4);
  assert.deepEqual([f[2].x, f[2].w, f[2].h, f[2].ms], [32, 16, 16, 100]);
});

const frame = (x, d) => ({ frame: { x, y: 0, w: 8, h: 8 }, spriteSourceSize: { x: 0, y: 0, w: 8, h: 8 }, sourceSize: { w: 8, h: 8 }, duration: d });
const tags = [
  { name: "a", from: 0, to: 1, direction: "forward" },
  { name: "b", from: 1, to: 3, direction: "pingpong" },
  { name: "c", from: 0, to: 2, direction: "reverse" },
];

test("asepriteFrames は Array 形式と Hash 形式の両方を読み、tag で絞る", () => {
  const arr = { frames: [frame(0, 100), frame(8, 200), frame(16, 300), frame(24, 400)], meta: { frameTags: tags } };
  const hash = { frames: Object.fromEntries(arr.frames.map((f, i) => [`f${i}`, f])), meta: { frameTags: tags } };
  for (const atlas of [arr, hash]) {
    assert.deepEqual(asepriteFrames(atlas, "a").map((f) => [f.x, f.ms]), [[0, 100], [8, 200]]);
    assert.equal(asepriteFrames(atlas).length, 4);
    assert.deepEqual(asepriteFrames(atlas, "b").map((f) => f.x), [8, 16, 24, 16]);
    assert.deepEqual(asepriteFrames(atlas, "c").map((f) => f.x), [16, 8, 0]);
    assert.equal(asepriteFrames(atlas, "nope"), null);
  }
});

test("Player は繰り返すときは先頭へ戻り、1 周した回数を数える", () => {
  const p = new Player([{ ms: 100 }, { ms: 100 }]);
  assert.equal(p.step(0.15), true);
  assert.equal(p.index, 1);
  p.step(0.1);
  assert.equal(p.index, 0);
  assert.equal(p.cycles, 1);
  assert.equal(p.done, false);
});

test("Player は loop: false なら最後のフレームで止まる", () => {
  const p = new Player([{ ms: 100 }, { ms: 100 }], { loop: false });
  p.step(1);
  assert.equal(p.index, 1);
  assert.equal(p.done, true);
  assert.equal(p.step(1), false);
});

test("Player の speed は再生を速める", () => {
  const p = new Player([{ ms: 100 }, { ms: 100 }, { ms: 100 }]);
  p.step(0.1, 2);
  assert.equal(p.index, 2);
});

test("pickWeighted は重みで選ぶ (weight の既定は 1)", () => {
  const items = [{ id: "a", weight: 3 }, { id: "b" }];
  assert.equal(pickWeighted(items, () => 0.0).id, "a");
  assert.equal(pickWeighted(items, () => 0.74).id, "a");
  assert.equal(pickWeighted(items, () => 0.76).id, "b");
});
