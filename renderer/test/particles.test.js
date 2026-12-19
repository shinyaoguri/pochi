// particles が Canvas に触る回数 (docs/decisions/0065 の「自分の枠の負荷」)。
// Canvas は 1 回触るごとに合成を起こすので、描くものが無いときに触らないことと、縮めた Canvas から粒がはみ出さないことを確かめる。
import { test } from "node:test";
import assert from "node:assert/strict";
import particles, { DRAWS_PER_SECOND } from "../plugins/particles/index.js";
import { FakeElement } from "./fake-dom.js";

async function mount(t, params = {}) {
  const calls = { clear: 0, fill: 0 };
  const rects = [];
  const canvases = [];
  const g = {
    clearRect() { calls.clear++; },
    fillRect(x, y, w, h) { calls.fill++; rects.push({ x, y, w, h }); },
  };
  const before = globalThis.document;
  globalThis.document = {
    createElement(tag) {
      const el = new FakeElement(tag);
      if (tag === "canvas") {
        el.getContext = () => g;
        canvases.push(el);
      }
      return el;
    },
  };
  t.after(() => { globalThis.document = before; });
  const ctx = {
    params: { kind: "steam", when: {}, ...params },
    stage: { width: 320, height: 180 },
    scene: null,
    stageBox: () => new FakeElement("div"),
    when: (_, view) => view.on,
  };
  const inst = await particles.mount(new FakeElement("div"), ctx);
  // run は seconds 秒ぶんを 60Hz で進め、その間に Canvas に触った回数を返す
  const run = (on, seconds, hz = 60) => {
    calls.clear = calls.fill = 0;
    for (let i = 0; i < Math.round(seconds * hz); i++) inst.update({ on }, 1 / hz);
    return { ...calls };
  };
  return { run, rects, canvas: canvases[0] };
}

test("粒が 1 つも無い間は Canvas に触らない", async (t) => {
  const { run } = await mount(t);
  assert.deepEqual(run(false, 5), { clear: 0, fill: 0 });
});

test("条件が外れたら、出した粒が消えるまで描き、最後に消してから触らなくなる", async (t) => {
  const { run } = await mount(t);
  assert.ok(run(true, 2).fill > 0, "条件が当たっている間は粒を描く");
  const fading = run(false, 1);
  assert.ok(fading.fill > 0, "条件が外れても、残った粒は描き続ける");
  // steam の寿命は 2.2 秒。残りを消し切る
  const last = run(false, 2);
  assert.ok(last.clear > 0);
  assert.deepEqual(run(false, 5), { clear: 0, fill: 0 });
});

test("最後の粒が消えた回は、Canvas を消す (粒の跡を残さない)", async (t) => {
  const { run } = await mount(t, { rate: 1 });
  run(true, 1.1); // 1 粒だけ出す
  let shown = false;
  let cleared = false;
  for (let i = 0; i < 60 * 4; i++) {
    const { clear, fill } = run(false, 1 / 60);
    if (fill > 0) shown = true;
    if (shown && clear > 0 && fill === 0) cleared = true;
  }
  assert.ok(shown, "粒を描いた");
  assert.ok(cleared, "粒の無い状態で消した");
});

test("粒を描くのは毎秒 DRAWS_PER_SECOND 回まで。出す粒の数は描く回数で変わらない", async (t) => {
  assert.equal(DRAWS_PER_SECOND, 20);
  for (const hz of [60, 120]) {
    const { run } = await mount(t, { rate: 100 });
    const { clear } = run(true, 2, hz);
    assert.ok(clear >= 2 * DRAWS_PER_SECOND - 2 && clear <= 2 * DRAWS_PER_SECOND, `${hz}Hz: 2 秒で ${clear} 回`);
  }
  // 寿命に届かないうちの粒の数 = rate × 秒。60Hz でも、間引かれた枠 (10Hz) でも同じ
  for (const hz of [60, 10]) {
    const { run } = await mount(t, { rate: 10 });
    run(true, 1.9, hz);
    const { clear, fill } = run(false, 0.1, hz);
    const alive = fill / clear;
    assert.ok(alive >= 17 && alive <= 19, `${hz}Hz: ${alive} 粒`);
  }
});

test("粒は Canvas の中に収まる (縮めた Canvas の縁で切れない)", async (t) => {
  const random = Math.random;
  t.after(() => { Math.random = random; });
  for (const kind of ["steam", "sweat"]) {
    // 60Hz と、1 回に進む時間の上限 (0.25 秒)。乱数は両端を必ず踏ませる
    for (const hz of [60, 4]) {
      const { run, rects, canvas } = await mount(t, { kind, rate: 200 });
      let n = 0;
      Math.random = () => [0, 0.999999, random(), random(), random()][n++ % 5];
      run(true, 6, hz);
      Math.random = random;
      assert.ok(rects.length > 100);
      const out = rects.find((r) => r.x < 0 || r.y < 0 || r.x + r.w > canvas.width || r.y + r.h > canvas.height);
      assert.equal(out, undefined, `${kind} ${hz}Hz: ${JSON.stringify(out)} が ${canvas.width}×${canvas.height} の外`);
      assert.ok(canvas.width * canvas.height < (320 * 180) / 8, `${kind}: 舞台全面より十分小さい (${canvas.width}×${canvas.height})`);
    }
  }
});
