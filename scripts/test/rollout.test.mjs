import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { planRollout, evaluate } from "../../templates/update-probe/rollout.mjs";

const candidate = {
  version: "0.5.0", commit: "a".repeat(40), digest: "b".repeat(64),
  verified: true, recovery: "proven",
};
function fleet(n) {
  return Array.from({ length: n }, (_, i) => ({
    id: "m" + i, runner: "r" + i, baseline: "0.4.0", group: i % 2 ? "x" : "y",
    allowed: i === 1 || i === 2, ready: true, load: 1 / (i + 1),
  }));
}
function applied(plan, count) {
  return plan.waves.flat().slice(0, count).map((id, i) => {
    const probe = JSON.parse(readFileSync(new URL("../../templates/update-probe/example.json", import.meta.url)));
    probe.machine = id;
    probe.runner = plan.targets.get(id).runner;
    for (const pair of [probe.before, probe.after]) {
      pair.machine = id;
      for (const run of [pair.mark, pair.check]) {
        run.runner = probe.runner;
        run.id = String(Number(run.id) + 10 * i);
      }
      pair.check.markId = pair.mark.id;
    }
    return { id, commit: candidate.commit, digest: candidate.digest, probe, rollback: "ready" };
  });
}

test("1 台は候補指定なしでも検査し、成功して初めて完了する", () => {
  const plan = planRollout(candidate, fleet(1));
  assert.deepEqual(evaluate(plan, []), { status: "next", ids: ["m0"] });
  assert.equal(evaluate(plan, applied(plan, 1)).status, "complete");
});

test("先行機は許可した中で低負荷の 1 台。選択後に負荷が変わっても順番は固定", () => {
  const machines = fleet(16);
  const plan = planRollout(candidate, machines);
  machines[1].load = 0;
  assert.deepEqual(plan.waves.map(w => w.length), [1, 2, 4, 8, 1]);
  assert.deepEqual(plan.waves[0], ["m2"]);
  for (const [i, n] of [0, 1, 3, 7, 15].entries()) {
    assert.deepEqual(evaluate(plan, applied(plan, n)), { status: "next", ids: plan.waves[i] });
  }
  assert.equal(evaluate(plan, applied(plan, 16)).status, "complete");
});

test("複数台で 1 台だけ応答しても候補外へ出さない。負荷不明と保守中も除く", () => {
  const machines = fleet(3);
  machines[1].ready = false;
  machines[2].load = null;
  assert.equal(planRollout(candidate, machines).status, "hold");
  assert.equal(planRollout(candidate, [{ ...machines[0], ready: false }]).status, "hold");
  assert.equal(planRollout(candidate, []).status, "hold");
  assert.equal(planRollout(candidate, [machines[1], machines[1]]).status, "hold");
});

test("復旧の実証があれば破壊的変更も候補。不可逆なら承認が必要で、未確認や署名未検証は保留", () => {
  for (const [extra, status] of [
    [{ breaking: true }, "planned"], [{ recovery: "irreversible" }, "approval"],
    [{ recovery: "irreversible", approved: true }, "planned"],
    [{ recovery: "unknown", approved: true }, "hold"],
    [{ verified: false, approved: true }, "hold"], [{ digest: "" }, "hold"],
  ]) assert.equal(planRollout({ ...candidate, ...extra }, fleet(1)).status, status);
});

test("途中の組、別の組の先行適用、重複した実行や対象は保留", () => {
  const p = planRollout(candidate, fleet(7));
  const [a, b, c, d] = applied(p, 4);
  for (const rows of [[a, b], [a, b, d], [a, b, b], [a, b, c, d], [null], null]) {
    assert.equal(evaluate(p, rows).status, "hold");
  }
  b.probe.before.mark.id = a.probe.before.mark.id;
  b.probe.before.check.markId = a.probe.before.mark.id;
  assert.equal(evaluate(p, [a, b, c]).status, "hold");
});

for (const [name, change] of [
  ["別コミット", r => r.commit = "c".repeat(40)],
  ["別配布物", r => r.digest = "c".repeat(64)],
  ["別の版", r => r.probe.after.expected = "0.6.0"],
  ["別の正常版", r => r.probe.before.expected = "0.1.0"],
  ["別の対象", r => r.probe.machine = "m9"],
  ["別ランナー", r => r.probe.runner = "other"],
  ["期限超過", r => r.probe.after.observedAt = 2301],
  ["検査待ち", r => delete r.probe],
  ["同期失敗", r => r.probe.after.sync.status = "error"],
]) test(name + "は最終段階でも完了にも復旧にも進めない", () => {
  const p = planRollout(candidate, fleet(3));
  const rows = applied(p, 3);
  change(rows[2]);
  assert.equal(evaluate(p, rows).status, "hold");
});

test("異常と未確認が混在しても、原因不明なら前段を含む更新済み全台を戻す", () => {
  const p = planRollout(candidate, fleet(16));
  const rows = applied(p, 7);
  delete rows[4].probe;
  rows[5].probe.after.check.result = "residue";
  assert.deepEqual(evaluate(p, rows), {
    status: "stop", investigate: [rows[5].id], rollback: rows.map(r => r.id), manual: [],
  });
});

test("原因の範囲は照合済みのものだけ使い、複数の異常は対象を合わせる", () => {
  const p = planRollout(candidate, fleet(7));
  const rows = applied(p, 7);
  rows[1].probe.after.mark.hooks = "start-only"; // m0
  rows[1].cause = "machine";
  assert.deepEqual(evaluate(p, rows).rollback, ["m0"]);
  rows[2].probe.after.check.result = "residue"; // m1
  rows[2].cause = "group";
  assert.deepEqual(evaluate(p, rows).rollback, ["m0", "m1", "m3", "m5"]);
  rows[2].cause = "version";
  assert.equal(evaluate(p, rows).rollback.length, 7);
});

test("戻す条件が不明・失敗済みの Mac は手動へ。復旧済みには再試行しない", () => {
  const p = planRollout(candidate, fleet(3));
  const rows = applied(p, 3);
  rows[0].rollback = "restored";
  rows[1].rollback = "failed";
  delete rows[2].rollback;
  rows[2].probe.after.check.result = "residue";
  assert.deepEqual(evaluate(p, rows), {
    status: "stop", investigate: ["m1"], rollback: [], manual: ["m0", "m1"],
  });
});

test("承認した不可逆な変更も自動で戻せるとは扱わない", () => {
  const p = planRollout({ ...candidate, recovery: "irreversible", approved: true }, fleet(1));
  const rows = applied(p, 1);
  rows[0].probe.after.check.result = "residue";
  assert.deepEqual(evaluate(p, rows).manual, ["m0"]);
});

test("別の配布物が混じったら自動復旧は指示せず、その Mac の確認を求める", () => {
  const p = planRollout(candidate, fleet(3));
  const rows = applied(p, 3);
  rows[0].digest = "c".repeat(64);
  rows[2].probe.after.mark.hooks = "start-only";
  assert.deepEqual(evaluate(p, rows), {
    status: "stop", investigate: ["m1"], rollback: ["m0", "m1"], manual: ["m2"],
  });
});

test("共有した run の異常を確認済みの障害に数えない。入力の順序に依存しない", () => {
  const p = planRollout(candidate, fleet(3));
  const rows = applied(p, 3);
  rows[1].probe.after.check.id = rows[0].probe.after.check.id;
  rows[1].probe.after.check.result = "residue";
  assert.equal(evaluate(p, rows).status, "hold");
  assert.equal(evaluate(p, rows.reverse()).status, "hold");
});

test("原因のグループが特定できなければ範囲を絞らない", () => {
  const machines = fleet(3);
  delete machines[0].group;
  const p = planRollout(candidate, machines);
  const rows = applied(p, 3);
  rows[2].cause = "group";
  rows[2].probe.after.check.result = "residue";
  assert.equal(evaluate(p, rows).rollback.length, 3);
});
