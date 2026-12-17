import { test } from "node:test";
import assert from "node:assert/strict";
import { mkdtempSync, readFileSync, rmSync, symlinkSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { spawnSync } from "node:child_process";
import { judge } from "../../templates/update-probe/judge.mjs";

const dir = new URL("../../templates/update-probe/", import.meta.url);
const example = () => JSON.parse(readFileSync(new URL("example.json", dir), "utf8"));

test("前後とも同じ対象で印が消え、期限ちょうどまでに観測できれば正常", () => {
  const input = example();
  assert.deepEqual(judge(input), { status: "ok", reason: "verified" });
  input.after.observedAt = input.after.deadline;
  assert.equal(judge(input).status, "ok");
});

test("同期が一度失敗しても、期限内に新しい成功を観測したら判定し直せる", () => {
  const input = example();
  input.after.sync.status = "error";
  assert.equal(judge(input).status, "unknown");
  input.after.observedAt += 30;
  input.after.sync = { status: "ok", checkedAt: input.after.observedAt };
  assert.equal(judge(input).status, "ok");
});

for (const [name, change, status, reason] of [
  ["終了が欠ける", p => p.after.mark.hooks = "start-only", "failed", "hooks"],
  ["開始が欠ける", p => p.after.check.hooks = "end-only", "failed", "hooks"],
  ["前から異常", p => p.before.check.result = "residue", "unknown", "baseline"],
  ["印が残った", p => p.after.check.result = "residue", "failed", "residue"],
  ["記録を読めない", p => delete p.after.check.hooks, "unknown", "evidence"],
  ["別ランナー", p => p.after.check.runner = "other", "unknown", "target"],
  ["別の Mac", p => p.after.machine = "other", "unknown", "target"],
  ["更新前の版", p => p.after.mark.version = p.before.expected, "unknown", "target"],
  ["古い観測", p => p.after.sync.checkedAt = p.before.observedAt, "unknown", "sync"],
  ["同期が未回復", p => p.after.sync.status = "error", "unknown", "sync"],
  ["同じ版の再利用", p => p.after.expected = p.before.expected, "unknown", "target"],
  ["保守中", p => p.after.ready = false, "unknown", "unavailable"],
  ["前の run の結果", p => p.after.check.id = p.before.check.id, "unknown", "run"],
  ["再実行", p => p.after.mark.attempt = 2, "unknown", "run"],
  ["印の取り違え", p => p.after.check.markId = p.before.mark.id, "unknown", "run"],
  ["以前の検査を再利用", p => p.after.mark.startedAt = p.before.mark.startedAt, "unknown", "window"],
  ["並行して走った", p => p.after.check.startedAt = p.after.mark.startedAt, "unknown", "window"],
  ["前後の逆転", p => p.after.openedAt = p.before.openedAt, "unknown", "window"],
  ["時刻の型違い", p => p.after.observedAt = null, "unknown", "window"],
  ["期限超過", p => p.after.observedAt = p.after.deadline + 1, "unknown", "timeout"],
  ["開始前に期限切れ", p => { delete p.after.mark; p.after.observedAt = p.after.deadline; }, "unknown", "timeout"],
  ["応答なし", p => delete p.after.check, "unknown", "evidence"],
  ["対象を指定していない", p => delete p.runner, "unknown", "target"],
]) {
  test(name, () => {
    const input = example();
    change(input);
    assert.deepEqual(judge(input), { status, reason });
  });
}

test("正常だけ終了コード 0。入力やパースエラーの断片を出力しない", () => {
  const input = example();
  const failed = example();
  failed.after.check.result = "residue";
  for (const [data, code] of [[JSON.stringify(input), 0], ["private-dummy", 2],
    [JSON.stringify({ ...input, runner: "private-dummy" }), 2],
    [JSON.stringify(failed), 1]]) {
    const r = spawnSync(process.execPath, ["judge.mjs"], { cwd: dir, input: data, encoding: "utf8" });
    assert.equal(r.status, code);
    assert.equal(r.stderr, "");
    assert.doesNotMatch(r.stdout, /private-dummy/);
    assert.deepEqual(Object.keys(JSON.parse(r.stdout)), ["status", "reason"]);
  }
});

test("雛形の 2 回の run を一時 HOME で試す。印の残存とリンクは成功にしない", t => {
  const yaml = readFileSync(new URL("probe.yml", dir), "utf8");
  assert.match(yaml, /permissions: \{\}/);
  assert.match(yaml, /github\.event\.repository\.private/);
  assert.doesNotMatch(yaml, /uses:|sudo|pull_request/);
  const script = yaml.split("run: |\n")[1].replace(/^          /gm, "");
  const home = mkdtempSync(join(tmpdir(), "pochi-probe-"));
  t.after(() => rmSync(home, { recursive: true, force: true }));
  function run(mark, runner = "chosen") {
    const env = { HOME: home, PATH: "/usr/bin:/bin", EXPECT_RUNNER: "chosen", RUNNER_NAME: runner,
      GITHUB_RUN_ID: mark ? "12" : "11", GITHUB_RUN_ATTEMPT: "1", MARK_RUN: mark };
    return spawnSync("/bin/bash", ["-eu", "-c", script], { env, encoding: "utf8" });
  }
  assert.notEqual(run("", "other").status, 0);
  assert.notEqual(run("../other").status, 0);
  const first = run("");
  assert.equal(first.status, 0);
  assert.equal(first.stdout.trim(), "marked");
  assert.equal(run("").status, 2);
  const residue = run("11");
  assert.equal(residue.status, 1);
  assert.equal(residue.stdout.trim(), "residue");
  const mark = join(home, ".pochi-probe-11");
  rmSync(mark, { recursive: true });
  const second = run("11");
  assert.equal(second.status, 0);
  assert.equal(second.stdout.trim(), "clean");
  symlinkSync("missing", mark);
  assert.equal(run("11").stdout.trim(), "residue");
});
