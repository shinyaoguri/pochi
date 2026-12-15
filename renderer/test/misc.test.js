import { test } from "node:test";
import assert from "node:assert/strict";
import { computeStage } from "../runtime/stage.js";
import { playScenario, scenarioSnapshot } from "../runtime/source-mock.js";
import { buildView } from "../runtime/view.js";
import { cardModel, DEFAULT_LINES, DISCONNECTED_LINE, LIST_LATE_MS, runnerNotes } from "../plugins/cards/index.js";
import { speedOf } from "../plugins/sprite/index.js";
import { readParams } from "../plugins/particles/index.js";

test("ドット絵は整数倍、イラストは画面に合わせて拡大する", () => {
  assert.deepEqual(computeStage({ width: 320, height: 180 }, 1000, 600), { width: 320, height: 180, rendering: "pixelated", scale: 3, offsetX: 20, offsetY: 30 });
  assert.equal(computeStage({ width: 320, height: 180, rendering: "smooth" }, 1000, 600).scale, 3.125);
  assert.equal(computeStage({ width: 320, height: 180 }, 160, 90).scale, 0.5, "画面が小さいときは縮める");
});

test("筋書きの手順を snapshot にし、時刻を相対で埋める", () => {
  const now = Date.parse("2026-12-02T12:00:00Z");
  const s = scenarioSnapshot({ jobs: [{ repo: "a/b", workflow: "ci", startedAgo: 30 }] }, now);
  assert.equal(s.state, "working");
  assert.equal(s.runners[0].job.startedAt, "2026-12-02T11:59:30.000Z");
  assert.equal(s.runners.at(-1).status, "idle");
  assert.equal(buildView(s, { connected: true, now }).cards[0].elapsed, 30);
});

test("筋書きは after の秒数ごとに流し、connected: false で切断を流す", () => {
  const timers = [];
  const got = [];
  playScenario({ loop: false, steps: [{ state: "idle" }, { after: 2, connected: false }] }, {
    onSnapshot: (s) => got.push(s.state),
    onConnected: (c) => got.push(c),
    setTimer: (fn, ms) => timers.push([fn, ms]),
    clearTimer: () => {},
  });
  assert.deepEqual(got, [true, "idle"]);
  assert.equal(timers[0][1], 2000);
  timers[0][0]();
  assert.deepEqual(got, [true, "idle", false]);
  assert.equal(timers.length, 1, "最後まで流したら止まる");
});

test("吹き出しは口調のテンプレートに差し込み、差し込めない文言は出さない", () => {
  const now = Date.parse("2026-12-02T12:00:00Z");
  const working = buildView(scenarioSnapshot({ state: "picking_up", jobs: [{ repo: "a/b", actor: "alice", startedAgo: 61 }] }, now), { connected: true, now });
  const m = cardModel(working, { working: "{actor} さんの {repo}" });
  assert.equal(m.line, "alice さんの a/b", "picking_up は working の文言を使う");
  assert.equal(m.badge, 1);
  assert.equal(m.cards[0].right, "1:01");

  const apiOnly = { ...working, cards: [] };
  assert.equal(cardModel(apiOnly, DEFAULT_LINES).line, null);

  const ghOffline = buildView({ state: "offline", runners: [], recent: [] }, { connected: true, now });
  assert.equal(cardModel(ghOffline, DEFAULT_LINES).line, DEFAULT_LINES.offline);

  const disconnected = buildView(null, { connected: false, now });
  assert.equal(cardModel(disconnected, { offline: "zzz" }).line, DISCONNECTED_LINE, "エージェントとの切断はパックの文言を使わない");
  assert.equal(cardModel(disconnected, DEFAULT_LINES).badge, null);
});

test("speedBy は負荷で再生速度を変え、値が無ければ 1 倍", () => {
  const sb = { metric: "cpu", range: [0.5, 2] };
  assert.equal(speedOf(sb, { host: { cpu: 0 } }), 0.5);
  assert.equal(speedOf(sb, { host: { cpu: 1 } }), 2);
  assert.equal(speedOf(sb, { host: null }), 1);
  assert.equal(speedOf({ metric: "jobs", range: [1, 3] }, { jobs: 2 }), 2);
  assert.equal(speedOf(undefined, {}), 1);
});

test("particles は読めない with を例外にする (ホストがレイヤーを止めてコンソールに出す)", () => {
  assert.deepEqual(readParams({ kind: "steam" }).offset, { x: 0, y: -44 });
  assert.deepEqual(readParams({ kind: "sweat", offset: { x: 3, y: -2 }, rate: 0 }).offset, { x: 3, y: -2 });
  for (const bad of [
    { kind: "fire" },
    { kind: "toString" },
    { kind: "steam", offset: { x: 10 } },
    { kind: "steam", offset: { x: "1", y: 2 } },
    { kind: "steam", offset: null },
    { kind: "steam", offset: [0, 0] },
    { kind: "steam", rate: "6" },
    { kind: "steam", rate: -1 },
    { kind: "steam", rate: null },
  ]) {
    assert.throws(() => readParams(bad), Error, JSON.stringify(bad));
  }
});

test("一部のランナーが使えないことを、状態の文言とは別の注記で出す (#251)", () => {
  const now = Date.parse("2026-12-02T12:00:00Z");
  const r = (status) => ({ name: status, scope: "org:x", status, job: null });
  const view = (state, statuses, checkedAgo) => buildView({
    state, runners: statuses.map(r), recent: [], host: null, sync: null,
    runnerList: checkedAgo === undefined ? undefined : { checkedAt: checkedAgo === null ? null : new Date(now - checkedAgo).toISOString() },
  }, { connected: true, now });

  assert.deepEqual(runnerNotes(view("idle", ["idle", "offline"], 0)), ["2 枠中 1 枠が未接続"]);
  // 全台が未接続なら、状態の文言が同じことを言うので出さない
  assert.deepEqual(runnerNotes(view("offline", ["offline", "offline"], 0)), []);
  // 全台が未接続でも、設定の反映の失敗が state に出ているときは注記で知らせる
  assert.deepEqual(runnerNotes(view("error", ["offline", "offline"], 0)), ["2 枠中 2 枠が未接続"]);
  assert.deepEqual(runnerNotes(view("idle", [], 0)), [], "0 枠");
  assert.deepEqual(runnerNotes(view("idle", ["idle", "idle"], 0)), []);

  // 初回の取得前
  assert.deepEqual(runnerNotes(view("idle", ["unknown", "unknown"], null)), ["ランナーの接続を確かめています"]);
  // 読めているが一覧に載っていない (登録した直後)。1 回読み損ねた程度では「確認できていない」と言わない
  assert.deepEqual(runnerNotes(view("idle", ["idle", "unknown"], LIST_LATE_MS - 1)), ["2 枠中 1 枠の接続を確かめています"]);
  // 一覧を読めないまま古くなった
  assert.deepEqual(runnerNotes(view("idle", ["unknown", "unknown"], LIST_LATE_MS)), ["GitHub を 2 分確認できていません"]);
  assert.deepEqual(runnerNotes(view("idle", ["unknown", "unknown"], 12 * 60000 + 59000)), ["GitHub を 12 分確認できていません"]);

  // 実行中のジョブと併存する: 状態の文言・バッジ・カードはそのままで、注記が足される
  const working = buildView({
    state: "working",
    runners: [{ name: "r1", scope: "org:x", status: "busy", job: { repo: "a/b", workflow: "ci", job: null, actor: "alice", event: "push", ref: "main", startedAt: "2026-12-02T11:59:00Z", url: null } }, r("offline")],
    recent: [], host: null, sync: null, runnerList: { checkedAt: "2026-12-02T11:59:30Z" },
  }, { connected: true, now });
  const m = cardModel(working, DEFAULT_LINES);
  assert.equal(m.line, "alice さんの a/b を実行中");
  assert.equal(m.badge, 1);
  assert.equal(m.cards.length, 1);
  assert.deepEqual(m.notes, ["2 枠中 1 枠が未接続"]);

  // 古いエージェント (runnerList が無く、unknown も来ない) は、今までどおりの表示に offline の注記だけが足される
  assert.deepEqual(runnerNotes(view("idle", ["idle", "offline"], undefined)), ["2 枠中 1 枠が未接続"]);
  assert.deepEqual(runnerNotes(view("idle", ["idle", "idle"], undefined)), []);
  // つながっていないときは出さない
  assert.deepEqual(cardModel(buildView(null, { connected: false, now }), DEFAULT_LINES).notes, []);
});
