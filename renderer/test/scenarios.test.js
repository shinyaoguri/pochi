import { test } from "node:test";
import assert from "node:assert/strict";
import { readdirSync, readFileSync } from "node:fs";
import { scenarioSnapshot } from "../runtime/source-mock.js";
import { buildView } from "../runtime/view.js";
import { CONCLUSIONS, STATES } from "../runtime/vocab.js";

const dir = new URL("../dev/scenarios/", import.meta.url);
const read = (name) => JSON.parse(readFileSync(new URL(`${name}.json`, dir)));

// 公式サイトのデモ (website/src/components/Demo.astro) が名前で指す筋書きと、そこで見せたい状態
const SITE_DEMO = {
  idle: "idle",
  working: "working",
  busy: "working",
  success: "success",
  failure: "failure",
};

test("どの筋書きも、語彙の中の状態と結果だけを使う", () => {
  const names = readdirSync(dir).filter((f) => f.endsWith(".json")).map((f) => f.slice(0, -5));
  assert.ok(names.length > 0);
  for (const name of names) {
    assert.match(name, /^[a-z0-9-]+$/, `${name}: main.js が読める名前`);
    for (const step of read(name).steps) {
      if (step.state !== undefined) assert.ok(STATES.includes(step.state), `${name}: 状態 ${step.state}`);
      for (const r of step.recent ?? []) assert.ok(CONCLUSIONS.includes(r.conclusion), `${name}: 結果 ${r.conclusion}`);
    }
  }
});

test("公式サイトのデモが指す筋書きは、繰り返し、見せたい状態を含む", () => {
  const now = Date.parse("2026-12-14T00:00:00Z");
  for (const [name, state] of Object.entries(SITE_DEMO)) {
    const scenario = read(name);
    assert.equal(scenario.loop, true, `${name}: 開いたままでも止まらない`);
    const views = scenario.steps.map((s) => buildView(scenarioSnapshot(s, now), { connected: s.connected !== false, now }));
    assert.ok(views.some((v) => v.state === state), `${name}: ${state} を見せる`);
  }
});

test("高負荷の筋書きは CPU とメモリが高く、熱状態も上がる", () => {
  const now = Date.parse("2026-12-14T00:00:00Z");
  const views = read("busy").steps.map((s) => buildView(scenarioSnapshot(s, now), { connected: true, now }));
  assert.ok(views.every((v) => v.host.cpu >= 0.9 && v.host.mem >= 0.9 && v.host.thermal !== "nominal"));
});

test("成功・失敗の筋書きは、その結果のカードを出す", () => {
  for (const conclusion of ["success", "failure"]) {
    const step = read(conclusion).steps.find((s) => s.state === conclusion);
    const now = Date.parse("2026-12-14T00:00:00Z");
    const view = buildView(scenarioSnapshot(step, now), { connected: true, now });
    assert.deepEqual(view.cards.map((c) => c.conclusion), [conclusion]);
  }
});

test("partial の筋書きは、一部のランナーが使えないことの注記を一通り見せる (#251)", async () => {
  const { runnerNotes } = await import("../plugins/cards/index.js");
  const now = Date.parse("2026-12-14T00:00:00Z");
  const notes = read("partial").steps.flatMap((s) => runnerNotes(buildView(scenarioSnapshot(s, now), { connected: true, now })));
  assert.deepEqual(notes, [
    "ランナーの接続を確かめています",
    "2 枠中 1 枠が未接続",
    "2 枠中 1 枠が未接続",
    "2 枠中 1 枠の接続を確かめています",
    "GitHub を 12 分確認できていません",
  ]);
  // runnerList を書かない筋書きは、キーの無い古いエージェントの snapshot になる
  assert.equal("runnerList" in scenarioSnapshot({ state: "idle" }, now), false);
});
