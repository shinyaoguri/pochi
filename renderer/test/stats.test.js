import { test } from "node:test";
import assert from "node:assert/strict";
import { setImmediate } from "node:timers/promises";
import { readFileSync } from "node:fs";
import { registry } from "../plugins/registry.js";
import { defaultLayers } from "../runtime/packs.js";
import { fakeDoc } from "./fake-dom.js";
import { createStatsReader } from "../runtime/source-stats.js";

const agent = new URL("http://127.0.0.1:27624/");
const now = +new Date(2026, 11, 20, 23, 59); // 日曜
const monday = +new Date(2026, 11, 21);
const { stats } = JSON.parse(readFileSync(new URL("../dev/scenarios/stats.json", import.meta.url)));
const ok = (data) => ({ ok: true, json: async () => data });

test("日曜は現地の 0 時と直前の月曜から。月曜に切り替われば 1 回だけ読み、5 分ごとに更新する", async () => {
  const calls = [];
  const read = createStatsReader(agent, async (url) => {
    assert.equal(url.href.split("?")[0], agent + "v1/agent/stats");
    calls.push(["from", "to"].map((name) => Date.parse(url.searchParams.get(name))));
    return ok(stats.today);
  });
  assert.equal(read(now, true), null);
  await setImmediate();
  assert.deepEqual(calls, [[+new Date(2026, 11, 20), now], [+new Date(2026, 11, 14), now]]);
  assert.deepEqual(read(now + 1, true).week, stats.today);
  assert.equal(read(monday, true), null);
  await setImmediate();
  const pair = read(monday + 1, true);
  assert.equal(pair.week, pair.today);
  assert.equal(calls.length, 3);
  assert.equal(calls[2][0], monday);
  assert.ok(calls[2][1] > monday);
  read(monday + 300000, true);
  await setImmediate();
  assert.equal(calls.length, 4);
});

test("切断時は取得を止め、古い応答が戻っても再接続後の値を使う", async () => {
  let release, signal;
  const read = createStatsReader(agent, async (_, opts) => {
    if (release) return ok(stats.week);
    signal = opts.signal;
    return new Promise((resolve) => { release = resolve; });
  });
  read(monday, true);
  assert.equal(read(monday + 1, false), null);
  assert.equal(signal.aborted, true);
  read(monday + 2, true);
  await setImmediate();
  release(ok(stats.today));
  await setImmediate();
  assert.deepEqual(read(monday + 3, true).today, stats.week);
});

test("404、通信失敗、壊れた集計は隠し、次の更新で復帰する", async () => {
  for (const bad of [() => ({ ok: false, status: 404 }), () => { throw Error(); }, () => ok({})]) {
    let fail = true;
    const read = createStatsReader(agent, () => fail ? bad() : ok(stats.today));
    read(monday, true);
    await setImmediate();
    assert.equal(read(monday + 1, true), null);
    fail = false;
    read(monday + 300000, true);
    await setImmediate();
    assert.deepEqual(read(monday + 300001, true).today, stats.today);
  }
});

test("標準レイヤーに両期間の内訳・割合・中央値・稼働率を出し、記録なしと 0 を区別する", async (t) => {
  assert.ok(defaultLayers().some(({ use }) => use === "stats"));
  const before = globalThis.document;
  globalThis.document = fakeDoc;
  t.after(() => { globalThis.document = before; });
  const root = fakeDoc.createElement("div");
  const layer = (await registry.stats()).default.mount(root);
  const panel = root.children[0];
  const nodes = (n) => [n, ...n.children.flatMap(nodes)];
  const text = () => nodes(panel).map((n) => n.textContent).filter(Boolean).join(" ");
  layer.update({ stats });
  assert.match(text(), /今日.*今週.*42 件.*238 件.*成功 38 220.*失敗 3 12.*取消 1 6/);
  assert.match(text(), /中央値 3分04秒 2分48秒.*稼働率 30.2% 42.6%/);
  assert.deepEqual(nodes(panel).filter((n) => n.style.flexGrow).map((n) => n.style.flexGrow), ["38", "3", "1", "220", "12", "6"]);
  const empty = {
    jobs: { completed: 0, success: 0, failure: 0, cancelled: 0, other: 0, unknown: 0 },
    duration: { median: null }, runners: { utilization: 0 }, notes: [],
  };
  layer.update({ stats: { today: empty, week: { ...empty, notes: ["no_records"], runners: { utilization: null } } } });
  assert.match(text(), /0 件.*記録なし.*中央値 — —.*稼働率 0.0% —/);
  layer.update({ stats: { today: { ...stats.today, notes: ["before_records"] }, week: stats.week } });
  assert.match(text(), /一部未計測/);
  layer.update({ stats: null });
  assert.equal(panel.hidden, true);
  layer.destroy();
  assert.equal(root.children.length, 0);
});

test("週だけ取得に失敗しても、今回の今日と前回の今週を混ぜない", async () => {
  let calls = 0;
  const read = createStatsReader(agent, async () => {
    calls++;
    return ok(calls === 4 ? { ...stats.week, jobs: { completed: 99 } } : stats.today);
  });
  read(now - 300000, true);
  await setImmediate();
  assert.ok(read(now - 1, true));
  read(now, true);
  await setImmediate();
  assert.equal(read(now + 1, true), null);
});
