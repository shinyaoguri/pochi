import { test } from "node:test";
import assert from "node:assert/strict";
import { execFile, spawnSync } from "node:child_process";
import { mkdtempSync, readdirSync, rmSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { DatabaseSync } from "node:sqlite";
import { fileURLToPath } from "node:url";
import { promisify } from "node:util";
import { ledger } from "../../templates/update-probe/ledger.mjs";
import { evaluate, planRollout } from "../../templates/update-probe/rollout.mjs";

const dir = fileURLToPath(new URL("../../templates/update-probe/", import.meta.url));
const bad = (version, hour = 1) => ({ code: "hooks", baseline: "0.4.0", version, hour });

function trial(t) {
  const path = mkdtempSync(join(tmpdir(), "probe-rollout-"));
  t.after(() => rmSync(path, { recursive: true, force: true }));
  const run = (...args) => ledger(path, args, null, 100);
  return {
    path, run,
    canary: event => ledger(path, ["record", "--canary"], event, 100),
    // 同時の実行は別プロセスで起こす。
    race: (...args) => Promise.all(Array.from({ length: 6 }, () =>
      promisify(execFile)(process.execPath, ["ledger.mjs", ...args], { cwd: dir, env: { POCHI_PROBE_LEDGER: path } })
        .then(({ stdout }) => JSON.parse(stdout), error => error.stderr))),
  };
}
function started(t) {
  const db = trial(t);
  db.run("list");
  return db;
}

test("配信は 1 つずつ始める。閉じるまでは、同じ版でも別の版でも次を始めない", t => {
  const db = started(t);
  assert.deepEqual(db.run("rollouts"), []);
  assert.deepEqual(db.run("open", "0.5.0"), { rollout: 1 });
  for (const version of ["0.5.0", "0.6.0"]) assert.throws(() => db.run("open", version), /rollout running/);
  assert.equal(db.run("close", "1"), "closed");
  assert.deepEqual(db.run("open", "0.6.0"), { rollout: 2 });
  // 閉じた応答を失って送り直しても、次の配信は閉じない。
  assert.equal(db.run("close", "1"), "duplicate");
  assert.deepEqual(db.run("rollouts"), [
    { rollout: 1, version: "0.5.0", step: 0, opened: 100, closed: 100 },
    { rollout: 2, version: "0.6.0", step: 0, opened: 100, closed: null },
  ]);
});

test("同時に始めても、同じ組の適用を同時に求めても、許すのは 1 件だけ", async t => {
  const db = started(t);
  const opened = await db.race("open", "0.5.0");
  assert.deepEqual(opened.filter(r => r.rollout), [{ rollout: 1 }]);
  assert.equal(opened.filter(r => r === "probe ledger rollout running\n").length, 5);
  const permitted = await db.race("permit", "1", "1");
  assert.deepEqual(permitted.filter(r => r.step), [{ step: 1 }]);
  assert.equal(permitted.filter(r => r === "probe ledger rollout step\n").length, 5);
});

test("適用の許可は組の順に 1 回だけ。閉じた配信や無い配信には出さない", t => {
  const db = started(t);
  assert.throws(() => db.run("permit", "1", "1"), /no rollout/);
  db.run("open", "0.5.0");
  assert.throws(() => db.run("permit", "1", "2"), /rollout step/);
  assert.deepEqual(db.run("permit", "1", "1"), { step: 1 });
  // 適用の履歴を失って最初の組から出し直しても許さない。
  assert.throws(() => db.run("permit", "1", "1"), /rollout step/);
  assert.deepEqual(db.run("permit", "1", "2"), { step: 2 });
  assert.equal(db.run("rollouts")[0].step, 2);
  db.run("close", "1");
  assert.throws(() => db.run("permit", "1", "3"), /rollout closed/);
  assert.throws(() => db.run("close", "2"), /no rollout/);
});

test("一覧を読んだ後で不良版になったら、適用の直前に止める。閉じて修正版の配信は始められる", t => {
  const db = started(t);
  const plan = planRollout(
    { version: "0.5.0", commit: "a".repeat(40), digest: "b".repeat(64), verified: true, recovery: "proven" },
    [{ id: "m0", runner: "r0", baseline: "0.4.0", ready: true }], db.run("blocked"));
  const { rollout } = db.run("open", plan.version);
  const next = evaluate(plan, [], db.run("blocked"));
  assert.deepEqual(next, { status: "next", step: 1, ids: ["m0"] });
  db.canary(bad("0.5.0"));
  assert.throws(() => db.run("permit", String(rollout), String(next.step)), /rollout blocked/);
  assert.equal(db.run("rollouts")[0].step, 0);
  assert.throws(() => db.run("open", "0.5.1"), /rollout running/);
  db.run("close", "1");
  assert.throws(() => db.run("open", "0.5.0"), /rollout blocked/);
  assert.deepEqual(db.run("open", "0.5.1"), { rollout: 2 });
  // 別の版の異常では止めない。
  assert.deepEqual(db.run("permit", "2", "1"), { step: 1 });
});

test("台帳が無い・観測が上限に達したときは始めも許しもしない。閉じることはできる", t => {
  const db = trial(t);
  for (const args of [["open", "0.5.0"], ["permit", "1", "1"], ["close", "1"], ["rollouts"]]) {
    assert.throws(() => db.run(...args), /missing/);
  }
  assert.deepEqual(readdirSync(db.path), []);
  const cli = spawnSync(process.execPath, ["ledger.mjs", "open", "0.5.0"], {
    cwd: dir, encoding: "utf8", env: { POCHI_PROBE_LEDGER: db.path },
  });
  assert.deepEqual([cli.status, cli.stdout, cli.stderr], [2, "", "probe ledger missing\n"]);

  db.run("list");
  db.run("open", "0.5.0");
  const file = new DatabaseSync(join(db.path, "trial.sqlite"));
  file.exec(`WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < 1000)
    INSERT INTO observations SELECT 'verified', '0.4.0', '0.5.0', i FROM n`);
  file.close();
  assert.throws(() => db.run("permit", "1", "1"), /full/);
  assert.equal(db.run("close", "1"), "closed");
  assert.throws(() => db.run("open", "0.6.0"), /full/);
});

test("配信の記録にも上限を設け、超えたら始めない", t => {
  const db = started(t);
  const file = new DatabaseSync(join(db.path, "trial.sqlite"));
  file.exec(`WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < 1000)
    INSERT INTO rollouts SELECT i, '0.5.0', 0, 1, 1 FROM n`);
  file.close();
  assert.throws(() => db.run("open", "0.5.0"), /full/);
  assert.equal(db.run("rollouts").length, 1000);
});

test("不正な引数は拒み、記録を変えない", t => {
  const db = started(t);
  for (const args of [["open"], ["open", "v0.6.0"], ["open", "0.6.0", "x"], ["open", "$(id)"]]) {
    assert.throws(() => db.run(...args));
  }
  assert.deepEqual(db.run("rollouts"), []);
  db.run("open", "0.5.0");
  for (const args of [
    ["permit", "1"], ["permit", "1", "0"], ["permit", "01", "1"], ["permit", "1", "1.0"], ["permit", "1", "1", "1"],
    ["close"], ["close", "1 OR 1"], ["close", "1", "1"], ["rollouts", "1"],
  ]) assert.throws(() => db.run(...args));
  assert.deepEqual(db.run("rollouts"), [{ rollout: 1, version: "0.5.0", step: 0, opened: 100, closed: null }]);
});
