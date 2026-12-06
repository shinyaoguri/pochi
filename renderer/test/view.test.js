import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { buildView, fillLine, formatElapsed } from "../runtime/view.js";

const NOW = Date.parse("2026-12-02T12:35:38Z");
const example = JSON.parse(readFileSync(new URL("../../schema/v1/examples/working.json", import.meta.url)));

const job = (repo, startedAt) => ({ repo, workflow: "ci", job: null, actor: "a", event: "push", ref: "main", startedAt, url: null });
const busy = (name, j) => ({ name, scope: "org:x", status: "busy", job: j });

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
