import { test } from "node:test";
import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { existsSync, mkdtempSync, readFileSync, readdirSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { fileURLToPath } from "node:url";
import { examine, canary } from "../../templates/update-probe/evidence.mjs";
import { ledger } from "../../templates/update-probe/ledger.mjs";
import { planRollout, evaluate } from "../../templates/update-probe/rollout.mjs";

const dir = fileURLToPath(new URL("../../templates/update-probe/", import.meta.url));
const read = name => JSON.parse(readFileSync(join(dir, name), "utf8"));
const expected = () => read("expected-example.json");
const evidence = () => read("evidence-example.json");
const now = 3000;
const event = code => ({ code, baseline: "0.4.0", version: "0.5.0", hour: 0 });
const unknown = reason => ({ status: "unknown", reason });

function scratch(t) {
  const path = mkdtempSync(join(tmpdir(), "probe-evidence-"));
  t.after(() => rmSync(path, { recursive: true, force: true }));
  return path;
}

test("全部合った観測だけを、正常でも異常でも 4 項目にして渡す", () => {
  assert.deepEqual(canary(expected(), evidence(), now), { event: event("verified"), reason: "verified" });
  const e = evidence();
  e.probe.after.check.result = "residue";
  assert.deepEqual(canary(expected(), e, now), { event: event("residue"), reason: "residue" });
  e.probe.after.mark.hooks = "start-only";
  assert.deepEqual(canary(expected(), e, now), { event: event("hooks"), reason: "hooks" });
});

test("対象コミットは SHA-256 形式の 64 桁でも照合できる", () => {
  for (const [length, reason] of [[64, "verified"], [40, "verified"], [41, "expected"], [63, "expected"]]) {
    const [e, seen] = [expected(), evidence()];
    e.commit = seen.commit = "a".repeat(length);
    assert.equal(canary(e, seen, now).reason, reason, String(length));
  }
});

// どの食い違いも、異常の観測を異常に数えず、正常の観測を正常に数えない。
for (const [name, change, reason] of [
  ["別コミット", e => e.commit = "c".repeat(40), "artifact"],
  ["コミットの欠落", e => delete e.commit, "artifact"],
  ["別の配布物", e => e.digest = "c".repeat(64), "artifact"],
  ["配布物のハッシュの欠落", e => delete e.digest, "artifact"],
  ["別の Mac", e => e.probe.machine = e.probe.before.machine = e.probe.after.machine = "m9", "target"],
  ["別のランナー", e => {
    e.probe.runner = "r9";
    for (const p of [e.probe.before, e.probe.after]) p.mark.runner = p.check.runner = "r9";
  }, "target"],
  ["別の版", e => e.probe.after.expected = e.probe.after.mark.version = e.probe.after.check.version = "0.6.0", "version"],
  ["別の更新前の版", e => e.probe.before.expected = e.probe.before.mark.version = e.probe.before.check.version = "0.3.0", "version"],
  ["更新前の開始を早めた", e => e.probe.before.openedAt--, "window"],
  ["更新前の期限を延ばした", e => e.probe.before.deadline++, "window"],
  ["更新後の開始を早めた", e => e.probe.after.openedAt--, "window"],
  ["更新後の期限を延ばした", e => { e.probe.after.deadline = 2500; e.probe.after.observedAt = 2400; }, "window"],
  ["期限の欠落", e => delete e.probe.after.deadline, "window"],
  ["期限切れ", e => e.probe.after.observedAt = 2301, "timeout"],
  ["まだ来ていない観測時刻", e => e.probe.after.observedAt = 2200, "future"],
  ["更新後の観測の欠落", e => delete e.probe.after, "version"],
  ["検査の欠落", e => delete e.probe, "evidence"],
  ["更新前からの異常", e => e.probe.before.check.result = "residue", "baseline"],
  ["同期の失敗", e => e.probe.after.sync.status = "error", "sync"],
]) test(name + "は正常にも異常にも数えない", () => {
  for (const result of ["clean", "residue"]) {
    const e = evidence();
    e.probe.after.check.result = result;
    const at = reason === "future" ? 2199 : now;
    change(e);
    assert.deepEqual(canary(expected(), e, at), { event: null, reason });
  }
});

test("観測時刻ちょうどの照合は受け取る", () => {
  assert.equal(canary(expected(), evidence(), evidence().probe.after.observedAt).reason, "verified");
});

// 欠けた期待値と欠けた観測が「一致」すると、何も確かめずに通ってしまう。
test("期待値の欠けや形の誤りは、観測と揃っていても未確認にする", () => {
  for (const [set, same] of [
    [(x, v) => x.version = v, (e, v) => e.probe.after.expected = v],
    [(x, v) => x.baseline = v, (e, v) => e.probe.before.expected = v],
    [(x, v) => x.commit = v, (e, v) => e.commit = v],
    [(x, v) => x.digest = v, (e, v) => e.digest = v],
    [(x, v) => x.machine = v, (e, v) => e.probe.machine = v],
    [(x, v) => x.runner = v, (e, v) => e.probe.runner = v],
    [(x, v) => x.window.before.openedAt = v, (e, v) => e.probe.before.openedAt = v],
    [(x, v) => x.window.before.deadline = v, (e, v) => e.probe.before.deadline = v],
    [(x, v) => x.window.after.openedAt = v, (e, v) => e.probe.after.openedAt = v],
    [(x, v) => x.window.after.deadline = v, (e, v) => e.probe.after.deadline = v],
  ]) for (const value of [undefined, null, "", "bad value", -1]) {
    const x = expected(), e = evidence();
    set(x, value);
    same(e, value);
    assert.deepEqual(examine(x, e), unknown("expected"));
  }
  for (const x of [null, undefined, "x", { ...expected(), window: undefined },
    { ...expected(), window: { before: expected().window.before } },
    { ...expected(), baseline: "0.5.0" }]) {
    assert.deepEqual(examine(x, evidence()), unknown("expected"));
  }
  for (const e of [null, undefined, "x", {}, { ...evidence(), probe: "x" }]) {
    assert.equal(examine(expected(), e).status, "unknown");
  }
});

test("照合してから台帳に残し、異常の版を次の配信で選ばせない", t => {
  const path = scratch(t);
  const x = expected(), e = evidence();
  e.probe.after.check.result = "residue";
  const save = observed => ledger(path, ["record", "--canary"], canary(x, observed, now).event, 100);
  assert.equal(save({ ...e, digest: "c".repeat(64) }), "skipped");
  assert.deepEqual(readdirSync(path), []);
  assert.equal(save(evidence()), "recorded");
  const candidate = { version: x.version, commit: x.commit, digest: x.digest, verified: true, recovery: "proven" };
  const machines = [{ id: x.machine, runner: x.runner, baseline: x.baseline, ready: true }];
  const plan = planRollout(candidate, machines, ledger(path, ["blocked"], null, 100));
  assert.deepEqual(evaluate(plan, [], ledger(path, ["blocked"], null, 100)), { status: "next", step: 1, ids: ["m1"] });
  assert.equal(save(e), "recorded");
  const blocked = ledger(path, ["blocked"], null, 100);
  assert.deepEqual(blocked, ["0.5.0"]);
  // 同じ観測から、配信の判定も同じ結論を出す。
  const row = { ...e, id: x.machine, window: x.window, rollback: "ready" };
  assert.deepEqual(evaluate(plan, [row], blocked), { status: "stop", investigate: ["m1"], rollback: ["m1"], manual: [] });
  // 前の版へ戻して適用の履歴が空になっても、同じ版を配り直さない。
  assert.deepEqual(evaluate(plan, [], blocked), { status: "blocked" });
  assert.deepEqual(planRollout(candidate, machines, blocked), { status: "blocked" });
});

test("読み取りだけで実行でき、期待値は別ファイルからだけ読む。値や命令文を出力しない", t => {
  const path = scratch(t);
  const file = join(path, "expected.json");
  const flag = join(path, "executed");
  const secret = "ghp_DUMMY_DO_NOT_RECORD";
  const command = "$(touch '" + flag + "')";
  const run = (args, input, x = expected()) => {
    writeFileSync(file, typeof x === "string" ? x : JSON.stringify(x));
    return spawnSync(process.execPath, [
      "--permission", "--allow-fs-read=" + dir, "--allow-fs-read=" + file, "evidence.mjs", ...args,
    ], { cwd: dir, input: typeof input === "string" ? input : JSON.stringify(input), encoding: "utf8", env: {} });
  };
  const good = run([file], evidence());
  assert.deepEqual([good.status, good.stdout, good.stderr], [0, JSON.stringify(event("verified")) + "\n", ""]);

  const e = evidence();
  Object.assign(e, { log: command, commit: secret, expected: { ...expected(), commit: secret } });
  const bad = run([file], e);
  assert.deepEqual([bad.status, bad.stdout, bad.stderr], [0, "null\n", "probe evidence unknown: artifact\n"]);
  const wrong = run([file], evidence(), { ...expected(), machine: command });
  assert.deepEqual([wrong.status, wrong.stdout, wrong.stderr], [0, "null\n", "probe evidence unknown: expected\n"]);

  for (const result of [run([], evidence()), run([file, secret], evidence()), run([join(path, secret)], evidence()),
    run([file], secret), run([file], evidence(), secret), run([file], { ...evidence(), log: "x".repeat(65536) })]) {
    assert.deepEqual([result.status, result.stdout, result.stderr], [2, "", "invalid evidence\n"]);
  }
  assert.equal(existsSync(flag), false);
});
