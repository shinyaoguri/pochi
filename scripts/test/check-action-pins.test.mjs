// scripts/check-action-pins.mjs (Action の参照の固定の検査) のテスト。
// このリポジトリのワークフローが固定されていることもここで確かめる (CI の renderer ジョブで落ちる。docs/decisions/0054)
import { test } from "node:test";
import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { mkdtempSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { fileURLToPath } from "node:url";
import { check, checkEntry, checkRemote, parseUses, tagCommit, workflowFiles } from "../check-action-pins.mjs";

const script = fileURLToPath(new URL("../check-action-pins.mjs", import.meta.url));
const root = fileURLToPath(new URL("../..", import.meta.url));
const SHA_A = "3d3c42e5aac5ba805825da76410c181273ba90b1";
const SHA_B = "d8cbb8045d7f43706b9177cceb36c1f91a6644d5";

function workflow(steps) {
  return `name: x\non: push\njobs:\n  a:\n    runs-on: ubuntu-latest\n    steps:\n${steps}\n`;
}

function tempFile(text) {
  const dir = mkdtempSync(join(tmpdir(), "pins-"));
  const file = join(dir, "w.yml");
  writeFileSync(file, text);
  return file;
}

test("このリポジトリのワークフローの Action はコミット SHA と版のコメントで固定されている", () => {
  const files = workflowFiles(root);
  assert.ok(files.length > 0);
  const { problems, pinned } = check(files);
  assert.deepEqual(
    problems.map((p) => `${p.file}:${p.line}: ${p.message}`),
    [],
  );
  // 署名・公開に関わる release.yml が対象に入っていること
  assert.ok(pinned.some((e) => e.file.endsWith("release.yml")));
});

test("共通の核の検査だけは @main を許し、似た参照は許さない", () => {
  const ok = "shinyaoguri/claude-plugins/.github/workflows/repo-core.yml@main";
  assert.equal(checkEntry({ ref: ok, comment: "" }), null);
  for (const ref of [
    "shinyaoguri/claude-plugins/.github/workflows/repo-core.yml@dev",
    "shinyaoguri/claude-plugins/.github/workflows/other.yml@main",
    "someone/claude-plugins/.github/workflows/repo-core.yml@main",
    "actions/checkout@main",
  ]) {
    assert.match(checkEntry({ ref, comment: "" }), /固定されていない/);
  }
});

test("parseUses はステップの先頭と途中の uses: と、引用符とコメントを読む", () => {
  const text = workflow(
    [
      `      - uses: actions/checkout@${SHA_A} # v7.0.1`,
      `      - name: n`,
      `        uses: "actions/setup-go@${SHA_B}"   #   v7.1.0  `,
      `      - uses: ./local`,
      `      - run: echo "uses: not-a-step"`,
    ].join("\n"),
  );
  const got = parseUses(text).map(({ line, ref, comment }) => ({ line, ref, comment }));
  assert.deepEqual(got, [
    { line: 7, ref: `actions/checkout@${SHA_A}`, comment: "v7.0.1" },
    { line: 9, ref: `actions/setup-go@${SHA_B}`, comment: "v7.1.0" },
    { line: 10, ref: "./local", comment: "" },
  ]);
});

test("checkEntry は固定の形だけを通し、ローカルと docker:// は対象にしない", () => {
  const ok = [
    { ref: `actions/checkout@${SHA_A}`, comment: "v7.0.1" },
    { ref: `github/codeql-action/init@${SHA_A}`, comment: "v3.28.0" },
    { ref: "./.github/actions/x", comment: "" },
    { ref: "docker://alpine:3", comment: "" },
  ];
  for (const e of ok) assert.equal(checkEntry(e), null, e.ref);

  const ng = [
    [{ ref: "actions/checkout@v7", comment: "" }, /40 桁/],
    [{ ref: "actions/checkout@main", comment: "" }, /40 桁/],
    [{ ref: `actions/checkout@${SHA_A.slice(0, 7)}`, comment: "v7.0.1" }, /40 桁/],
    [{ ref: `actions/checkout@${SHA_A.toUpperCase()}`, comment: "v7.0.1" }, /40 桁/],
    [{ ref: `actions/checkout@${SHA_A}`, comment: "" }, /版のコメント/],
    [{ ref: `actions/checkout@${SHA_A}`, comment: "v7" }, /版のコメント/],
    [{ ref: `actions/checkout@${SHA_A}`, comment: "pinned" }, /版のコメント/],
  ];
  for (const [e, want] of ng) assert.match(checkEntry(e) ?? "", want, `${e.ref} # ${e.comment}`);
});

test("check は同じ Action を別の SHA や版で参照していると誤りにする", () => {
  const a = tempFile(workflow(`      - uses: actions/checkout@${SHA_A} # v7.0.1`));
  const b = tempFile(workflow(`      - uses: actions/checkout@${SHA_B} # v7.0.1`));
  const c = tempFile(workflow(`      - uses: actions/checkout@${SHA_A} # v7.0.2`));
  assert.deepEqual(check([a, a]).problems, []);
  assert.match(check([a, b]).problems[0].message, /食い違う/);
  assert.match(check([a, c]).problems[0].message, /食い違う/);
});

test("tagCommit は注釈付きのタグを剥がしたコミットを選ぶ", () => {
  const light = `${SHA_A}\trefs/tags/v7.0.1\n`;
  const annotated = `${SHA_B}\trefs/tags/v7.0.1\n${SHA_A}\trefs/tags/v7.0.1^{}\n`;
  assert.equal(tagCommit(light, "v7.0.1"), SHA_A);
  assert.equal(tagCommit(annotated, "v7.0.1"), SHA_A);
  assert.equal(tagCommit(`${SHA_A}\trefs/tags/v7.0.10\n`, "v7.0.1"), null);
  assert.equal(tagCommit("", "v7.0.1"), null);
});

test("checkRemote はタグが固定した SHA を指すことを確かめ、同じ組は 1 回だけ引く", () => {
  const entries = [
    { file: "a.yml", line: 1, repo: "actions/checkout", sha: SHA_A, version: "v7.0.1" },
    { file: "b.yml", line: 2, repo: "actions/checkout", sha: SHA_A, version: "v7.0.1" },
  ];
  const calls = [];
  const resolveTo = (sha) => (repo, tag) => {
    calls.push(`${repo} ${tag}`);
    return sha ? `${sha}\trefs/tags/${tag}\n` : "";
  };
  assert.deepEqual(checkRemote(entries, resolveTo(SHA_A)), []);
  assert.deepEqual(calls, ["actions/checkout v7.0.1"]);
  assert.match(checkRemote(entries, resolveTo(SHA_B))[0].message, /固定した .* と違う/);
  assert.match(checkRemote(entries, resolveTo(null))[0].message, /タグ v7\.0\.1 が github\.com\/actions\/checkout に無い/);
});

test("コマンドは固定されていない参照で 1、固定されていれば 0 で終わる", () => {
  const run = (...args) => spawnSync(process.execPath, [script, ...args], { encoding: "utf8", env: { ...process.env, GITHUB_ACTIONS: "" } });
  const good = tempFile(workflow(`      - uses: actions/checkout@${SHA_A} # v7.0.1`));
  const bad = tempFile(workflow("      - uses: actions/checkout@v7"));

  const ok = run(good);
  assert.equal(ok.status, 0, ok.stderr);
  assert.match(ok.stdout, /^OK: 1 ファイル・1 箇所/);

  const ng = run(good, bad);
  assert.equal(ng.status, 1);
  assert.match(ng.stderr, /w\.yml:7: actions\/checkout@v7: 完全なコミット SHA/);

  assert.equal(run("--nope").status, 2);
});
