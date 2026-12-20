// ci.yml の Go のビルドキャッシュの扱い (docs/decisions/0057) のテスト。
// 壊れても CI は緑のまま (遅くなる・古い結果を使うだけ) なので、ここで確かめる
import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";

const read = (path) => readFileSync(new URL(`../../${path}`, import.meta.url), "utf8");

// ジョブの本文を、名前から引けるようにして返す
function jobs(workflow) {
  const body = workflow.slice(workflow.search(/^jobs:$/m));
  const parts = body.split(/^  ([\w-]+):\n/m);
  const out = new Map();
  for (let i = 1; i < parts.length; i += 2) out.set(parts[i], parts[i + 1]);
  return out;
}

// 段ごとに分ける。コメントだけの行は見ない
function steps(job) {
  return job
    .replace(/^\s*#.*\n/gm, "")
    .split(/^      - /m)
    .slice(1);
}

const setupGo = [...jobs(read(".github/workflows/ci.yml"))].filter(([, body]) => body.includes("actions/setup-go@"));
const goJobs = setupGo.filter(([name]) => name !== "app");

test("メニューの配布物の検査は release.yml と同じく Go キャッシュを共有しない", () => {
  const [, body] = setupGo.find(([name]) => name === "app");
  assert.match(body, /^          cache: false$/m);
  assert.doesNotMatch(body, /actions\/cache/);
  assert.match(body, /\.\/scripts\/build-release\.sh/);
});

test("ci.yml の Go のジョブが揃っている", () => {
  assert.deepEqual(goJobs.map(([name]) => name).sort(), ["go-coverage", "go-linux", "go-macos", "go-race"]);
});

for (const [name, body] of goJobs) {
  const list = steps(body);
  const find = (text) => list.findIndex((s) => s.includes(text));

  test(`${name}: setup-go のキャッシュを使わず、ジョブごと・日ごとのキーで復元する`, () => {
    assert.match(list[find("actions/setup-go@")], /^          cache: false$/m);
    const key = list[find("id: gocache")];
    assert.ok(key, "キーを作る段が無い");
    for (const part of ["$GITHUB_JOB", "$RUNNER_OS", "$RUNNER_ARCH", "$(go env GOVERSION)"]) {
      assert.ok(/prefix=(.*)"/.exec(key)[1].includes(part), `キーに ${part} が無い`);
    }
    assert.match(key, /day=\$\(date -u \+%Y%m%d\)/);
    const restore = list[find("actions/cache/restore@")];
    assert.match(restore, /^          key: \$\{\{ steps\.gocache\.outputs\.prefix \}\}\$\{\{ steps\.gocache\.outputs\.day \}\}$/m);
    assert.match(restore, /^          restore-keys: \$\{\{ steps\.gocache\.outputs\.prefix \}\}$/m);
    assert.ok(find("actions/cache/restore@") < list.findIndex((s) => /\bgo (vet|build|test)\b/.test(s)), "復元が検査より後にある");
  });

  test(`${name}: 保存は main への push で、すべての検査が通った最後の段だけ`, () => {
    assert.equal(find("actions/cache/save@"), list.length - 1);
    // 状態の関数 (always() など) を書かないので、前の段が落ちれば飛ぶ
    assert.match(list.at(-1), /^        if: github\.event_name == 'push' && steps\.restore\.outputs\.cache-hit != 'true'$/m);
    assert.ok(!/uses: actions\/cache@/.test(body), "終わりに必ず保存する actions/cache は使わない");
  });

  test(`${name}: テストは毎回実行する (-count=1)`, () => {
    // コマンドとしての go test だけ (レポートの見出しの文字列は見ない)
    const runs = list.join("").match(/^\s*(?:run: |if ! )?go test\b.*/gm) ?? [];
    assert.ok(runs.length > 0);
    for (const run of runs) assert.match(run, / -count=1 /, `-count=1 が無い: ${run}`);
  });
}

test("ci.yml の push は main だけ (保存の条件が main を指すことの前提)", () => {
  assert.match(read(".github/workflows/ci.yml"), /^  push:\n    branches: \[main\]\n/m);
});

test("release.yml はキャッシュを使わない", () => {
  const release = read(".github/workflows/release.yml");
  assert.doesNotMatch(release, /actions\/cache/);
  for (const [name, body] of jobs(release)) {
    if (body.includes("actions/setup-go@")) assert.match(body, /^          cache: false(?: #.*)?$/m, `${name} が setup-go のキャッシュを使う`);
  }
});
