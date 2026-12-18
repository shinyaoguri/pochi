import { test } from "node:test";
import assert from "node:assert/strict";
import { createDisplayLoader } from "../runtime/display-loader.js";
import { ConfigError, loadConfig } from "../runtime/display.js";

const CH = { version: 1, animations: { idle: { image: "idle.png" } } };
const SC = { version: 1, stage: { width: 320, height: 180 } };
const FILES = {
  "B/scenes/room/scene.json": SC,
  "B/characters/shiba/character.json": CH,
};

// 手で進める時計。setTimeout / clearTimeout の代わりに差し込む
function fakeClock() {
  let now = 0;
  let seq = 0;
  const timers = new Map();
  return {
    setTimer(fn, ms) {
      const id = ++seq;
      timers.set(id, { at: now + ms, ms, fn });
      return id;
    },
    clearTimer(id) {
      timers.delete(id);
    },
    // 待っているタイマーの待ち時間 (ms) の一覧
    pending() {
      return [...timers.values()].map((t) => t.ms);
    },
    advance(ms) {
      now += ms;
      for (const [id, t] of [...timers]) {
        if (t.at <= now) {
          timers.delete(id);
          t.fn();
        }
      }
    },
  };
}

// display.json の取得だけを手で操る fetchJSON。パックは同梱のものを返す。
// display.json への応答は respond() に積んだ順に使い、積んでいなければ呼んだ側が resolve するまで待たせる
function fakeFetch() {
  const queued = [];
  const waiting = [];
  const calls = [];
  const fn = async (url) => {
    if (url !== "D/display.json") return Object.hasOwn(FILES, url) ? structuredClone(FILES[url]) : null;
    calls.push(url);
    const next = queued.shift();
    if (next) return next();
    return new Promise((resolve, reject) => waiting.push({ resolve, reject }));
  };
  fn.calls = calls;
  fn.respond = (r) => queued.push(r);
  fn.waiting = waiting;
  return fn;
}

const ok = (display) => () => display;
const http503 = () => () => {
  throw new Error("D/display.json: HTTP 503");
};

// 読み込み器と、適用・失敗の記録をつくる。load は取得したリビジョンも記録する
function setup() {
  const clock = fakeClock();
  const fetchJSON = fakeFetch();
  const applied = [];
  const errors = [];
  const loader = createDisplayLoader({
    load: () => loadConfig({ fetchJSON, displayBase: "D/", builtinBase: "B/" }),
    apply: async (config, rev) => applied.push({ rev, character: config.display.character }),
    onError: async (err, rev) => errors.push({ rev, err }),
    setTimer: clock.setTimer,
    clearTimer: clock.clearTimer,
  });
  return { clock, fetchJSON, applied, errors, loader };
}

// 取得・検査・適用の await を流し切る
const settle = () => new Promise((r) => setImmediate(r));

test("一時的な失敗のあと、同じリビジョンの snapshot が続いても取得を重ねず、待ってから同じリビジョンを読み直す", async () => {
  const { clock, fetchJSON, applied, errors, loader } = setup();
  fetchJSON.respond(http503());
  loader.want("A");
  await settle();
  assert.equal(fetchJSON.calls.length, 1);
  assert.equal(errors.length, 1);
  assert.deepEqual(applied, []);

  for (let i = 0; i < 100; i++) loader.want("A");
  await settle();
  assert.equal(fetchJSON.calls.length, 1, "snapshot が届くだけでは読み直さない");
  assert.deepEqual(clock.pending(), [5000], "再試行のタイマーは 1 本");

  fetchJSON.respond(ok({ version: 1 }));
  clock.advance(5000);
  await settle();
  assert.equal(fetchJSON.calls.length, 2);
  assert.deepEqual(applied, [{ rev: "A", character: "shiba" }]);
  assert.equal(loader.loaded, "A");
  assert.deepEqual(clock.pending(), []);
});

test("再試行を待っている間に新しいリビジョンが届いたら、古いタイマーを捨ててすぐ新しいほうを読む", async () => {
  const { clock, fetchJSON, applied, loader } = setup();
  fetchJSON.respond(http503());
  loader.want("A");
  await settle();
  assert.deepEqual(clock.pending(), [5000]);

  fetchJSON.respond(ok({ version: 1 }));
  loader.want("B");
  await settle();
  assert.deepEqual(clock.pending(), [], "A のタイマーは消える");
  assert.equal(fetchJSON.calls.length, 2);
  assert.deepEqual(applied, [{ rev: "B", character: "shiba" }]);

  clock.advance(60000);
  await settle();
  assert.equal(fetchJSON.calls.length, 2, "A を読みにいかない");
});

test("読み込み中に新しいリビジョンが届いたら、古いほうの結果は適用せず、新しいほうを読む", async () => {
  const { fetchJSON, applied, loader } = setup();
  loader.want("A");
  await settle();
  assert.equal(fetchJSON.waiting.length, 1, "A を取得中");

  loader.want("B");
  await settle();
  assert.equal(fetchJSON.calls.length, 1, "取得中は重ねて取りにいかない");

  fetchJSON.respond(ok({ version: 1, character: "shiba" }));
  fetchJSON.waiting.shift().resolve({ version: 1, character: "old-a" });
  await settle();
  assert.equal(fetchJSON.calls.length, 2, "取りこぼさず B を取りにいく");
  assert.deepEqual(applied, [{ rev: "B", character: "shiba" }], "A の結果は適用しない");
  assert.equal(loader.loaded, "B");
});

test("読み込み中に届いたリビジョンは、古いほうが失敗しても取りこぼさない", async () => {
  const { clock, fetchJSON, applied, errors, loader } = setup();
  loader.want("A");
  await settle();
  loader.want("B");
  fetchJSON.respond(ok({ version: 1 }));
  fetchJSON.waiting.shift().reject(new Error("D/display.json: HTTP 503"));
  await settle();
  assert.deepEqual(errors, [], "古いリビジョンの失敗は知らせない");
  assert.deepEqual(applied, [{ rev: "B", character: "shiba" }]);
  assert.deepEqual(clock.pending(), []);
});

test("検査で不正と分かったリビジョンは読み直さない", async () => {
  const { clock, fetchJSON, applied, errors, loader } = setup();
  fetchJSON.respond(ok({ version: 99 }));
  loader.want("A");
  await settle();
  assert.equal(errors.length, 1);
  assert.ok(errors[0].err instanceof ConfigError);
  assert.deepEqual(clock.pending(), [], "再試行のタイマーを掛けない");

  for (let i = 0; i < 10; i++) loader.want("A");
  clock.advance(120000);
  await settle();
  assert.equal(fetchJSON.calls.length, 1);
  assert.deepEqual(applied, []);

  // 次のリビジョンは読む
  fetchJSON.respond(ok({ version: 1 }));
  loader.want("B");
  await settle();
  assert.deepEqual(applied, [{ rev: "B", character: "shiba" }]);
});

test("失敗が続くと待ち時間は 5 秒から倍々に延び、60 秒で頭打ちになる。新しいリビジョンで 5 秒に戻る", async () => {
  const { clock, fetchJSON, loader } = setup();
  const waits = [];
  fetchJSON.respond(http503());
  loader.want("A");
  await settle();
  for (let i = 0; i < 6; i++) {
    const [ms] = clock.pending();
    waits.push(ms);
    fetchJSON.respond(http503());
    clock.advance(ms);
    await settle();
  }
  assert.deepEqual(waits, [5000, 10000, 20000, 40000, 60000, 60000]);
  assert.equal(fetchJSON.calls.length, 7);

  fetchJSON.respond(http503());
  loader.want("B");
  await settle();
  assert.deepEqual(clock.pending(), [5000]);
});

test("読めたあとは、同じリビジョンの snapshot で読み直さない", async () => {
  const { fetchJSON, applied, loader } = setup();
  fetchJSON.respond(ok({ version: 1 }));
  await loader.want(null);
  assert.deepEqual(applied, [{ rev: null, character: "shiba" }]);
  loader.want(null);
  await settle();
  assert.equal(fetchJSON.calls.length, 1);
});

test("席を外したら、再試行を取り消し、取得中だった結果も使わない", async () => {
  const waiting = setup();
  waiting.fetchJSON.respond(http503());
  await waiting.loader.want("A");
  assert.deepEqual(waiting.clock.pending(), [5000]);
  waiting.loader.stop();
  assert.deepEqual(waiting.clock.pending(), []);

  const reading = setup();
  const done = reading.loader.want("B");
  reading.loader.stop();
  reading.fetchJSON.waiting[0].resolve({ version: 1 });
  await done;
  assert.deepEqual(reading.applied, []);
});
