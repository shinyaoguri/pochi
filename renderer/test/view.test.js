import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { buildView, fillLine, formatElapsed, versionLabel } from "../runtime/view.js";

const NOW = Date.parse("2026-12-02T12:35:38Z");
const example = JSON.parse(readFileSync(new URL("../../schema/v1/examples/working.json", import.meta.url)));

const job = (repo, startedAt) => ({ repo, workflow: "ci", job: null, actor: "a", event: "push", ref: "main", startedAt, url: null });
const busy = (name, j) => ({ name, scope: "org:x", status: "busy", job: j });

test("稼働中の版を表示し、版が届かないときは何も出さない", () => {
  assert.equal(versionLabel({ agent: { version: "1.2.3", update: { target: "1.2.4" } } }), "pochi v1.2.3");
  for (const snapshot of [null, {}, { agent: null }, { agent: { version: "" } }, { agent: { version: 3 } }]) {
    assert.equal(versionLabel(snapshot), "");
  }
});

test("つながっていないときは offline で、ジョブも負荷も出さない", () => {
  const v = buildView(example, { connected: false, now: NOW });
  assert.equal(v.state, "offline");
  assert.equal(v.connected, false);
  assert.deepEqual(v.cards, []);
  assert.equal(v.host, null);
});

test("スキーマの例から、実行中のジョブのカードと経過時間を作る", () => {
  const v = buildView(example, { connected: true, now: NOW });
  assert.equal(v.state, "working");
  assert.equal(v.jobs, 1);
  assert.equal(v.cards.length, 1);
  assert.equal(v.cards[0].phase, "running");
  assert.equal(v.cards[0].repo, "mylab/paper");
  assert.equal(v.cards[0].elapsed, 42);
  assert.equal(v.more, 0);
});

test("カードは開始の古い順に 3 枚まで、残りは more に数える", () => {
  const snap = {
    state: "working",
    runners: [
      busy("r1", job("d", "2026-12-02T12:35:00Z")),
      busy("r2", job("a", "2026-12-02T12:30:00Z")),
      busy("r3", job("c", "2026-12-02T12:34:00Z")),
      busy("r4", job("b", "2026-12-02T12:32:00Z")),
    ],
    recent: [], host: null, sync: null,
  };
  const v = buildView(snap, { connected: true, now: NOW });
  assert.deepEqual(v.cards.map((c) => c.repo), ["a", "b", "c"]);
  assert.equal(v.more, 1);
  assert.equal(v.jobs, 4);
});

test("終わったジョブは 5 秒だけ残し、知らない結果は null にそろえる", () => {
  const recent = (sec, conclusion) => ({ repo: `r${sec}`, workflow: "ci", actor: "a", event: "push", ref: "main", conclusion,
    finishedAt: new Date(NOW - sec * 1000).toISOString() });
  const snap = { state: "success", runners: [], recent: [recent(1, "success"), recent(5, "mystery"), recent(6, "failure")], host: null, sync: null };
  const v = buildView(snap, { connected: true, now: NOW });
  assert.deepEqual(v.cards.map((c) => [c.repo, c.phase, c.conclusion]), [["r1", "done", "success"], ["r5", "done", null]]);
});

// 終了から結果の判明まで間が空いたとき (#249)。終了の時刻を F とし、判明の時刻と見る時刻を F からの秒で渡す。
const F = Date.parse("2026-12-02T12:35:00Z");
const iso = (sec) => new Date(F + sec * 1000).toISOString();
const ended = (fields) => ({ repo: "mylab/site", workflow: "deploy", actor: "a", event: "push", ref: "main",
  conclusion: null, finishedAt: iso(0), concludedAt: null, ...fields });
const doneCards = (recent, sec) =>
  buildView({ state: "idle", runners: [], recent, host: null, sync: null }, { connected: true, now: F + sec * 1000 })
    .cards.map((c) => [c.repo, c.conclusion]);

test("結果待ちのカードは終了から 5 秒で消える", () => {
  assert.deepEqual(doneCards([ended({})], 5), [["mylab/site", null]]);
  assert.deepEqual(doneCards([ended({})], 5.001), []);
  assert.deepEqual(doneCards([ended({})], 20), []);
});

test("終了から 30 秒以内に分かった結果は、分かってから 5 秒カードに出す", () => {
  for (const at of [2, 8, 15, 30]) {
    const j = ended({ conclusion: "failure", concludedAt: iso(at) });
    assert.deepEqual(doneCards([j], at), [["mylab/site", "failure"]], `${at} 秒後に分かった直後`);
    assert.deepEqual(doneCards([j], at + 5), [["mylab/site", "failure"]], `${at} 秒後に分かって 5 秒`);
    assert.deepEqual(doneCards([j], at + 5.001), [], `${at} 秒後に分かって 5 秒を過ぎた`);
    assert.deepEqual(doneCards([j], at - 0.5), [], `${at} 秒後に分かる前の snapshot には結果が無いはずだが、来ても先取りしない`);
  }
});

test("終了から 30 秒を過ぎて分かった結果はカードにしない", () => {
  const j = ended({ conclusion: "success", concludedAt: iso(31) });
  assert.deepEqual(doneCards([j], 31), []);
  assert.deepEqual(doneCards([j], 33), []);
});

test("つなぎ直して受け取った過去の結果は出し直さない", () => {
  // 8 秒後に分かった結果を、つなぎ直した 18 秒後に初めて受け取る
  assert.deepEqual(doneCards([ended({ conclusion: "failure", concludedAt: iso(8) })], 18), []);
});

test("同時に終わったジョブは、それぞれの判明の時刻で出し、key もぶつけない", () => {
  const a = ended({ conclusion: "failure", concludedAt: iso(9) });
  const b = ended({});
  // 9 秒後: a は分かったばかり、b は結果待ちのまま 5 秒を過ぎた
  assert.deepEqual(doneCards([a, b], 9), [["mylab/site", "failure"]]);
  // 3 秒後: a はまだ結果待ち (この時点の snapshot では null)。2 枚とも結果待ちで、key は別
  const v = buildView({ state: "idle", runners: [], recent: [ended({}), ended({})], host: null, sync: null }, { connected: true, now: F + 3000 });
  assert.equal(v.cards.length, 2);
  assert.notEqual(v.cards[0].key, v.cards[1].key);
});

test("concludedAt を配らない古いエージェントの snapshot は、終了から 5 秒だけ出す", () => {
  const old = ended({ conclusion: "success" });
  delete old.concludedAt;
  assert.deepEqual(doneCards([old], 4), [["mylab/site", "success"]]);
  assert.deepEqual(doneCards([old], 8), []);
  // 結果はあるのに concludedAt が null・壊れた時刻のときも同じ
  assert.deepEqual(doneCards([ended({ conclusion: "success", concludedAt: null })], 8), []);
  assert.deepEqual(doneCards([ended({ conclusion: "success", concludedAt: "きのう" })], 4), [["mylab/site", "success"]]);
});

test("スキーマの例を結果待ちから失敗へ進めると、遅れて分かった失敗がカードに載る", () => {
  const snap = structuredClone(example);
  for (const r of snap.runners) Object.assign(r, { status: "idle", job: null });
  Object.assign(snap.recent[0], { finishedAt: iso(0), conclusion: null, concludedAt: null });
  assert.equal(buildView(snap, { connected: true, now: F + 8000 }).cards.length, 0);
  Object.assign(snap.recent[0], { conclusion: "failure", concludedAt: iso(8) });
  snap.state = "failure";
  for (const sec of [8, 13]) {
    const v = buildView(snap, { connected: true, now: F + sec * 1000 });
    assert.deepEqual(v.cards.map((c) => [c.phase, c.conclusion]), [["done", "failure"]], `${sec} 秒後`);
  }
});

test("終わったジョブのカードが増えても、実行中のカードが先で 3 枚までにまとめる", () => {
  const snap = {
    state: "working",
    runners: [busy("r1", job("run1", iso(-60))), busy("r2", job("run2", iso(-30)))],
    recent: [ended({ repo: "d1", conclusion: "failure", concludedAt: iso(12) }), ended({ repo: "d2", conclusion: "success", concludedAt: iso(10) })],
    host: null, sync: null,
  };
  const v = buildView(snap, { connected: true, now: F + 13000 });
  assert.deepEqual(v.cards.map((c) => [c.phase, c.repo]), [["running", "run1"], ["running", "run2"], ["done", "d1"]]);
  assert.equal(v.more, 1);
});

test("job が null の busy (API で分かっただけ) はカードにせず、数にだけ入れる", () => {
  const snap = { state: "working", runners: [{ name: "r1", status: "busy", job: null }], recent: [], host: null, sync: null };
  const v = buildView(snap, { connected: true, now: NOW });
  assert.equal(v.jobs, 1);
  assert.deepEqual(v.cards, []);
});

test("知らない state は idle にそろえる", () => {
  const v = buildView({ state: "dancing", runners: [], recent: [] }, { connected: true, now: NOW });
  assert.equal(v.state, "idle");
});

test("formatElapsed と fillLine", () => {
  assert.equal(formatElapsed(42), "0:42");
  assert.equal(formatElapsed(3725), "1:02:05");
  assert.equal(formatElapsed(null), "");
  assert.equal(fillLine("{actor} さんの {repo} ({count})", { actor: "alice", repo: "x/y", count: 2 }), "alice さんの x/y (2)");
  assert.equal(fillLine("{constructor}{toString}", {}), "{constructor}{toString}", "決まった差し込み以外は残す");
});

// 一部のランナーの未接続と、接続を確かめていない枠を数える (#251)
const spare = (name, status) => ({ name, scope: "org:x", status, job: null });

test("runners は枠の数と offline・unknown の数、一覧を最後に読めた時刻を持つ", () => {
  const snap = {
    state: "working",
    runners: [busy("r1", job("a", "2026-12-02T12:35:00Z")), spare("r2", "offline"), spare("r3", "unknown"), spare("r4", "idle"), spare("r5", "foo")],
    recent: [], host: null, sync: null,
    runnerList: { checkedAt: "2026-12-02T12:30:00Z" },
  };
  const v = buildView(snap, { connected: true, now: NOW });
  assert.deepEqual(v.runners, { total: 5, offline: 1, unknown: 1, checkedAt: Date.parse("2026-12-02T12:30:00Z") });
});

test("runnerList の無い古いエージェント・まだ読めていない・読めない時刻では checkedAt が null", () => {
  for (const runnerList of [undefined, null, { checkedAt: null }, { checkedAt: "zzz" }]) {
    const v = buildView({ state: "idle", runners: [spare("r1", "idle")], recent: [], host: null, sync: null, runnerList }, { connected: true, now: NOW });
    assert.deepEqual(v.runners, { total: 1, offline: 0, unknown: 0, checkedAt: null }, JSON.stringify(runnerList));
  }
  assert.equal(buildView(null, { connected: false, now: NOW }).runners, null);
});
