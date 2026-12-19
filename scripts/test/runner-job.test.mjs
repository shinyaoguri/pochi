import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { createHash } from "node:crypto";
import { existsSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { test } from "node:test";
import { report } from "../../templates/update-probe/report.mjs";

const dir = new URL("../../templates/update-probe/", import.meta.url);
const read = name => readFileSync(new URL(name, dir), "utf8");
const example = () => JSON.parse(read("job-example.json"));

function judge(input, code, reason, args = ["--job"]) {
  const r = spawnSync(process.execPath, ["judge.mjs", ...args], {
    cwd: dir, input: JSON.stringify(input), encoding: "utf8",
  });
  assert.equal(r.status, code, r.stderr || r.stdout);
  assert.equal(r.stderr, "");
  assert.deepEqual(JSON.parse(r.stdout), { status: ["ok", "failed", "unknown"][code], reason });
}

test("実ジョブは試験を通った 1 組だけで判定し、更新前後の検査や台帳と混ぜない", () => {
  const input = example();
  judge(input, 0, "verified");
  judge(input, 2, "evidence", []);
  assert.equal(report(input), null);
  judge(JSON.parse(read("example.json")), 2, "evidence");
  judge(input, 2, "input", ["--jobs"]);
});

test("両 run の対象・受付・同期・期限・hook と、試験後の印の消失が必要", () => {
  for (const [change, code, reason] of [
    [j => j.mark.result = "marked", 2, "evidence"],
    [j => j.mark.result = "private-dummy", 2, "evidence"],
    [j => j.mark.runner = "other", 2, "target"],
    [j => j.check.version = "9.0.0", 2, "target"],
    [j => j.check.markId = "99", 2, "run"],
    [j => j.mark.attempt = 2, 2, "run"],
    [j => j.sync.checkedAt = j.openedAt - 1, 2, "sync"],
    [j => j.observedAt = j.deadline + 1, 2, "timeout"],
    [j => delete j.check, 2, "evidence"],
    [j => delete j.mark.hooks, 2, "evidence"],
    [j => j.check.hooks = "start-only", 1, "hooks"],
    [j => j.mark.hooks = "end-only", 1, "hooks"],
    [j => j.check.result = "residue", 1, "residue"],
  ]) {
    const input = example();
    change(input.job);
    judge(input, code, reason);
  }
});

function scripts(yaml) {
  return [...yaml.matchAll(/^        run: \|\n((?:          .*\n|\n)+)/gm)]
    .map(m => m[1].replace(/^          /gm, ""));
}

test("管理者用の手動検査は checkout 前に対象を絞り、認証を残さない", () => {
  const yaml = read("job.yml");
  assert.match(yaml, /^on: workflow_dispatch$/m);
  assert.match(yaml, /permissions:\n  contents: read\nconcurrency:/);
  assert.match(yaml, /github\.event\.repository\.private/);
  assert.match(yaml, /github\.ref == format\('refs\/heads\/\{0\}', github\.event\.repository\.default_branch\)/);
  assert.match(yaml, /runs-on: .*self-hosted, macOS, ARM64, .*vars\.POCHI_PROBE_LABEL/);
  assert.match(yaml, /RUNNER_NAME[\s\S]*uses: actions\/checkout@[a-f0-9]{40} # v\d+\.\d+\.\d+\n +with:\n +persist-credentials: false/);
  assert.doesNotMatch(yaml, /sudo|secrets\.|pull_request|continue-on-error/);
  assert.equal(yaml.match(/uses:/g).length, 1);
});

// 外部通信は行わず、固定したヘッダーの代役を実際に照合・コンパイルする。
const header = `
typedef int jsmn_parser;
typedef int jsmntok_t;
#define JSMN_ERROR_PART -3
#define jsmn_init(p) ((void)0)
#define jsmn_parse(p,s,n,t,k) ((s)[(n)-1] == ']' ? 3 : -3)
`;

test("実ジョブのシェルを実行し、すべて通ったときだけ既存の検査で見える印を作る", t => {
  const home = mkdtempSync(join(tmpdir(), "pochi job-"));
  t.after(() => rmSync(home, { recursive: true, force: true }));
  const tool = (name, code) => writeFileSync(join(home, name), "#!/bin/sh\n" + code, { mode: 0o700 });
  tool("git", 'echo revision');
  tool("curl", 'cp "$HOME/header" jsmn.h');
  const [guard, build] = scripts(read("job.yml"));
  const [check] = scripts(read("probe.yml"));
  const env = {
    PATH: home + ":/usr/bin:/bin", HOME: home, TMPDIR: home, GITHUB_SHA: "revision",
    RUNNER_NAME: "chosen", EXPECT_RUNNER: "chosen", GITHUB_RUN_ID: "11", GITHUB_RUN_ATTEMPT: "1",
  };
  const run = (script, extra = {}) => spawnSync("/bin/bash", ["-eo", "pipefail", "-c", script], {
    env: { ...env, ...extra }, cwd: home, encoding: "utf8",
  });
  assert.equal(run(guard).status, 0);
  assert.equal(run(guard, { RUNNER_NAME: "other" }).status, 2);
  assert.equal(run(guard, { GITHUB_RUN_ATTEMPT: "2" }).status, 2);
  assert.equal(run(guard, { GITHUB_RUN_ID: "../other" }).status, 2);

  const mark = join(home, ".pochi-probe-11");
  function trial(data, expected = data, extra) {
    writeFileSync(join(home, "header"), data);
    const digest = createHash("sha256").update(expected).digest("hex");
    const r = run(build.replace(/[0-9a-f]{64}  jsmn.h/, digest + "  jsmn.h"), extra);
    assert.equal(existsSync(mark), r.status === 0, r.stderr);
    return r;
  }
  for (const [r, stage] of [
    [trial(header, header, { GITHUB_SHA: "other" }), "checkout"],
    [trial(header, "wrong digest"), "dependency"],
    [trial("invalid C"), "build"],
    [trial(header.replace("? 3", "? 2")), "test"],
    [trial(header.replace(": -3", ": 0")), "test"],
  ]) {
    assert.notEqual(r.status, 0);
    assert.equal(r.stdout.split("\n").filter(s => /^(checkout|dependency|build|test|tested)$/.test(s)).at(-1), stage);
  }
  const success = trial(header);
  assert.equal(success.status, 0, success.stderr);
  assert.match(success.stdout, /\ntested\n$/);
  const verify = () => run(check, { GITHUB_RUN_ID: "12", MARK_RUN: "11" });
  assert.equal(verify().stdout.trim(), "residue");
  rmSync(mark, { recursive: true });
  assert.equal(verify().stdout.trim(), "clean");
});
