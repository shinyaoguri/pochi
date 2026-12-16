// scripts/freshness-report.sh のテスト。一時ディレクトリに各検査の報告を置き、環境変数で渡す。
import { after, test } from "node:test";
import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { mkdtempSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { fileURLToPath } from "node:url";

const script = fileURLToPath(new URL("../freshness-report.sh", import.meta.url));
const work = mkdtempSync(join(tmpdir(), "pochi-freshness-report-"));
after(() => rmSync(work, { recursive: true, force: true }));

const lycheeReport = join(work, "lychee-report.md");
const templateDiff = join(work, "template-drift.txt");
const imageDiff = join(work, "runner-image-diff.txt");
writeFileSync(lycheeReport, "| Errors | 1 |\n- [404] https://example.com/gone\n");
writeFileSync(templateDiff, "--- templates/config/pochi.yaml\n+++ template-repo/pochi.yaml\n");
writeFileSync(imageDiff, "+Tools / new-tool\n");

const base = {
  LYCHEE_EXIT: "0",
  LYCHEE_REPORT: lycheeReport,
  TEMPLATE_EXIT: "0",
  TEMPLATE_DIFF: templateDiff,
  IMAGE_EXIT: "0",
  IMAGE_DIFF: imageDiff,
  RUN_URL: "https://github.com/o/r/actions/runs/1",
  DOC_URL: "https://github.com/o/r/blob/main/docs/design/runner-environment.md#x",
};

// PATH 以外の環境は持ち込まない (手元の LYCHEE_EXIT などが混ざらないように)
function run(overrides = {}) {
  const env = { PATH: process.env.PATH, ...base, ...overrides };
  for (const [k, v] of Object.entries(env)) if (v === undefined) delete env[k];
  return spawnSync("bash", [script], { encoding: "utf8", env });
}

test("どの検査も 0 なら、何も出さずに 0 で終わる", () => {
  const r = run();
  assert.equal(r.status, 0, r.stderr);
  assert.equal(r.stdout, "");
});

test("リンク切れだけなら、その節と run の URL だけを書く", () => {
  const r = run({ LYCHEE_EXIT: "2" });
  assert.equal(r.status, 1, r.stderr);
  assert.match(r.stdout, /## リンクチェック \(lychee\)/);
  assert.match(r.stdout, /example\.com\/gone/);
  assert.doesNotMatch(r.stdout, /## 雛形/);
  assert.doesNotMatch(r.stdout, /## 公式/);
  assert.match(r.stdout, /workflow run: https:\/\/github\.com\/o\/r\/actions\/runs\/1\n$/);
});

test("雛形のずれは終了コードと差分を書く", () => {
  const r = run({ TEMPLATE_EXIT: "1" });
  assert.equal(r.status, 1, r.stderr);
  assert.match(r.stdout, /## 雛形と template リポジトリ/);
  assert.match(r.stdout, /終了コード 1。/);
  assert.match(r.stdout, /```diff\n--- templates\/config\/pochi\.yaml\n/);
  assert.doesNotMatch(r.stdout, /## リンクチェック/);
});

test("公式イメージの増減は手順の URL と差分を書く", () => {
  const r = run({ IMAGE_EXIT: "2" });
  assert.equal(r.status, 1, r.stderr);
  assert.match(r.stdout, /## 公式の macOS ランナーのイメージ/);
  assert.match(r.stdout, /終了コード 2。/);
  assert.ok(r.stdout.includes(`(${base.DOC_URL})`));
  assert.match(r.stdout, /\+Tools \/ new-tool/);
});

test("すべて検知したら、3 つの節を順に書く", () => {
  const r = run({ LYCHEE_EXIT: "2", TEMPLATE_EXIT: "1", IMAGE_EXIT: "1" });
  assert.equal(r.status, 1, r.stderr);
  const a = r.stdout.indexOf("## リンクチェック");
  const b = r.stdout.indexOf("## 雛形");
  const c = r.stdout.indexOf("## 公式");
  assert.ok(a >= 0 && a < b && b < c, r.stdout);
});

test("報告の中身は評価せず、そのまま写す", () => {
  const evil = join(work, "evil.txt");
  writeFileSync(evil, "$(touch pwned) `id` ${HOME}\n");
  const r = run({ TEMPLATE_EXIT: "1", TEMPLATE_DIFF: evil });
  assert.equal(r.status, 1, r.stderr);
  assert.ok(r.stdout.includes("$(touch pwned) `id` ${HOME}\n"));
});

for (const name of ["LYCHEE_EXIT", "TEMPLATE_EXIT", "IMAGE_EXIT"]) {
  test(`${name} が無い・空・数字でないときは、「何も検知しなかった」にせず 2 で止まる`, () => {
    for (const value of [undefined, "", "x", "-1"]) {
      const r = run({ [name]: value });
      assert.equal(r.status, 2, `${name}=${value}: ${r.stdout}`);
      assert.equal(r.stdout, "");
      assert.match(r.stderr, new RegExp(name));
    }
  });
}

test("run の URL と手順の URL が無ければ 2 で止まる", () => {
  for (const name of ["RUN_URL", "DOC_URL"]) {
    const r = run({ [name]: undefined });
    assert.equal(r.status, 2, name);
    assert.match(r.stderr, new RegExp(name));
  }
});

test("検知した検査の報告のファイルが無ければ、欠けた本文を出さずに 2 で止まる", () => {
  const cases = [
    { LYCHEE_EXIT: "2", LYCHEE_REPORT: join(work, "missing.md") },
    { TEMPLATE_EXIT: "1", TEMPLATE_DIFF: undefined },
    { IMAGE_EXIT: "1", IMAGE_DIFF: work },
  ];
  for (const c of cases) {
    const r = run(c);
    assert.equal(r.status, 2, JSON.stringify(c));
    assert.equal(r.stdout, "");
    assert.match(r.stderr, /のファイルが無い/);
  }
});

test("検知していない検査の報告のファイルは要らない", () => {
  const r = run({ TEMPLATE_EXIT: "1", LYCHEE_REPORT: undefined, IMAGE_DIFF: join(work, "missing") });
  assert.equal(r.status, 1, r.stderr);
});

test("報告が空でも (比べられなかったとき) 本文は書く", () => {
  const empty = join(work, "empty.txt");
  writeFileSync(empty, "");
  const r = run({ TEMPLATE_EXIT: "2", TEMPLATE_DIFF: empty });
  assert.equal(r.status, 1, r.stderr);
  assert.match(r.stdout, /```diff\n```\n/);
});
