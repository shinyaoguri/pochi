// scripts/coverage-diff.mjs (Go のカバレッジの比較) のテスト。
import { test } from "node:test";
import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { mkdtempSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { fileURLToPath } from "node:url";
import { MAX_ROWS, parseFunc, parseProfile, report } from "../coverage-diff.mjs";

const script = fileURLToPath(new URL("../coverage-diff.mjs", import.meta.url));
const mod = "github.com/example/m";

// 比較元: a は 4 文中 4 文、b は 2 文中 1 文を実行
const baseProfile = `mode: set
${mod}/a/a.go:3.10,5.2 2 1
${mod}/a/a.go:7.10,9.2 2 1
${mod}/b/b.go:3.10,5.2 1 1
${mod}/b/b.go:7.10,9.2 1 0
`;
const baseFunc = `${mod}/a/a.go:3:\tOne\t\t100.0%
${mod}/a/a.go:7:\tTwo\t\t100.0%
${mod}/b/b.go:3:\tThree\t\t100.0%
${mod}/b/b.go:7:\tFour\t\t0.0%
total:\t\t\t(statements)\t83.3%
`;
// この変更: a の Two のテストを外し (0 % に落ちる)、b に新しい関数 Five (未実行) を足した。行がずれても関数で突き合わせる
const headProfile = `mode: set
${mod}/a/a.go:3.10,5.2 2 1
${mod}/a/a.go:8.10,10.2 2 0
${mod}/b/b.go:3.10,5.2 1 1
${mod}/b/b.go:7.10,9.2 1 0
${mod}/b/b.go:11.10,13.2 2 0
`;
const headFunc = `${mod}/a/a.go:3:\tOne\t\t100.0%
${mod}/a/a.go:8:\tTwo\t\t0.0%
${mod}/b/b.go:3:\tThree\t\t100.0%
${mod}/b/b.go:7:\tFour\t\t0.0%
${mod}/b/b.go:11:\tFive\t\t0.0%
total:\t\t\t(statements)\t37.5%
`;
const base = { packages: parseProfile(baseProfile), funcs: parseFunc(baseFunc) };
const head = { packages: parseProfile(headProfile), funcs: parseFunc(headFunc) };

test("profile をパッケージごとの文の数に畳む", () => {
  assert.deepEqual(Object.fromEntries(base.packages), {
    [`${mod}/a`]: { stmts: 4, covered: 4 },
    [`${mod}/b`]: { stmts: 2, covered: 1 },
  });
});

test("同じブロックが複数回出たら 1 つと数え、どれかで実行されていれば実行済み", () => {
  const p = parseProfile(`mode: atomic\n${mod}/a/a.go:3.10,5.2 2 3\n${mod}/a/a.go:3.10,5.2 2 0\n${mod}/a/a.go:7.10,9.2 1 0\n`);
  assert.deepEqual(p.get(`${mod}/a`), { stmts: 3, covered: 2 });
});

test("読めない行は誤りにする (黙って数え落とさない)", () => {
  assert.throws(() => parseProfile("mode: set\nこわれた行\n"), /2 行目/);
  assert.throws(() => parseFunc("こわれた行\n"), /読めない/);
});

test("同じファイルの同じ名前の関数を分ける", () => {
  const f = parseFunc(`${mod}/a/a.go:3:\tString\t\t100.0%\n${mod}/a/a.go:9:\tString\t\t50.0%\n`);
  assert.deepEqual([...f.keys()], [`${mod}/a/a.go String`, `${mod}/a/a.go String #2`]);
});

test("テストを外すと、全体・パッケージ・関数の低下が出る", () => {
  const md = report({ head, base, env: "linux/amd64・go1.27.4・CGO_ENABLED=1", baseLabel: "abc1234 (PR の base)", module: mod });
  assert.match(md, /計測の条件: linux\/amd64・go1\.27\.4・CGO_ENABLED=1/);
  assert.match(md, /比較元: abc1234 \(PR の base\)/);
  assert.match(md, /\| 全体 \| 83\.3% \| 37\.5% \| −45\.8 \|/);
  assert.match(md, /\| `a` \| 100\.0% \| 50\.0% \| −50\.0 \|/);
  assert.match(md, /\| `b` \| 50\.0% \| 25\.0% \| −25\.0 \|/);
  // 下がった関数は Two だけ。Four はもとから 0 % なので「実行されない関数」にも出さない
  const lowered = md.split("### カバレッジが下がった関数")[1].split("###")[0];
  assert.match(lowered, /`a\/a\.go` Two \| 100\.0% \| 0\.0% \| −100\.0/);
  assert.doesNotMatch(lowered, /Four|Five|One/);
  const unrun = md.split("### この変更で実行されない関数")[1];
  assert.match(unrun, /`a\/a\.go` Two \| 100\.0% \| 0\.0%/);
  assert.match(unrun, /`b\/b\.go` Five \| \(無い\) \| 0\.0%/);
  assert.doesNotMatch(unrun, /Four/);
});

test("同じなら ±0 で、増減のあったパッケージも下がった関数も無い", () => {
  const md = report({ head: base, base, baseLabel: "x" });
  assert.match(md, /\| 全体 \| 83\.3% \| 83\.3% \| ±0 \|/);
  assert.match(md, /### 増減のあったパッケージ\n\n無い/);
  assert.match(md, /### カバレッジが下がった関数\n\n無い/);
});

test("--module を渡すと、パッケージと関数をモジュールからの相対で出す。すべてのパッケージは畳む", () => {
  const md = report({ head, base, baseLabel: "x", module: mod });
  const changed = md.split("### 増減のあったパッケージ")[1].split("<details>")[0];
  assert.match(changed, /\| `a` \| 100\.0% \| 50\.0% \| −50\.0 \|/);
  assert.match(md, /<details><summary>すべてのパッケージ<\/summary>[\s\S]*\| `b` \| 50\.0% \| 25\.0% \| −25\.0 \|[\s\S]*<\/details>/);
  assert.match(md, /`a\/a\.go` Two \| 100\.0% \| 0\.0% \| −100\.0/);
  assert.doesNotMatch(md, new RegExp(mod));
  const root = report({ head: { packages: parseProfile(`mode: set\n${mod}/r.go:1.1,2.2 1 1\n`), funcs: new Map() }, base: null, module: mod });
  assert.match(root, /\| `\(根\)` \| — \| 100\.0% \| — \|/);
});

test("比較元が無ければ、その旨と理由を出し、この変更の値だけを並べる", () => {
  const md = report({ head, base: null, noBase: "main への最初の push" });
  assert.match(md, /比較元なし: main への最初の push/);
  assert.match(md, /\| 全体 \| — \| 37\.5% \| — \|/);
  assert.match(md, /### 実行されない関数 \(0 %\)/);
  assert.doesNotMatch(md, /下がった関数/);
});

test("関数の表は上限で切り、残りの件数を出す", () => {
  const funcs = Array.from({ length: MAX_ROWS + 5 }, (_, i) => `${mod}/a/a.go:${i + 1}:\tF${i}\t\t0.0%`).join("\n");
  const md = report({ head: { packages: head.packages, funcs: parseFunc(funcs) }, base: null });
  assert.match(md, /ほか 5 件/);
});

test("コマンドとして、ファイルから読んで Markdown を出す", () => {
  const dir = mkdtempSync(join(tmpdir(), "coverage-diff-"));
  const files = { "head.out": headProfile, "head.txt": headFunc, "base.out": baseProfile, "base.txt": baseFunc };
  for (const [name, text] of Object.entries(files)) writeFileSync(join(dir, name), text);
  const run = (...args) => execFileSync(process.execPath, [script, ...args], { encoding: "utf8", stdio: ["ignore", "pipe", "pipe"] });
  const md = run("--head", join(dir, "head.out"), "--head-func", join(dir, "head.txt"),
    "--base", join(dir, "base.out"), "--base-func", join(dir, "base.txt"), "--base-label", "abc1234");
  assert.match(md, /−45\.8/);
  assert.throws(() => run("--head", join(dir, "head.out")), (err) => err.status === 2 && /--head-func が要る/.test(err.stderr));
  assert.throws(() => run("--head", join(dir, "head.out"), "--head-func", join(dir, "head.txt"), "--base", join(dir, "base.out")),
    (err) => err.status === 2 && /一緒に渡す/.test(err.stderr));
});
