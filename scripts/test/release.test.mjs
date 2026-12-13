// scripts/release.mjs のテスト。git を使うものは一時ディレクトリにリポジトリを作るので、
// このリポジトリのタグや、クローンの深さには依らない。
import { after, test } from "node:test";
import assert from "node:assert/strict";
import { execFileSync, spawnSync } from "node:child_process";
import { mkdtempSync, readFileSync, rmSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { fileURLToPath } from "node:url";
import { buildNotes, escapeMarkdown, latestTag, nextTag, planRelease, SECTIONS } from "../release.mjs";

const script = fileURLToPath(new URL("../release.mjs", import.meta.url));

test("latestTag は数として比べ、版の形でないタグを数えない", () => {
  assert.equal(latestTag(["v0.9.0", "v0.10.0", "v0.2.11"]), "v0.10.0");
  assert.equal(latestTag(["v0.1.9", "v0.1.10"]), "v0.1.10");
  assert.equal(latestTag(["v0.1.0", "v0.2.0-rc.1", "0.3.0", "v0.4", "v01.0.0", "test"]), "v0.1.0");
  assert.equal(latestTag(["v0.2.0-rc.1"]), null);
  assert.equal(latestTag([]), null);
});

test("nextTag は、最初は bump によらず v0.1.0、そのあとは bump に従う", () => {
  assert.equal(nextTag(null, "minor"), "v0.1.0");
  assert.equal(nextTag(null, "patch"), "v0.1.0");
  assert.equal(nextTag("v0.1.9", "patch"), "v0.1.10");
  assert.equal(nextTag("v0.9.3", "minor"), "v0.10.0");
});

test("nextTag は、minor と patch のほかと、版でないタグを断る", () => {
  for (const bump of ["major", "", undefined, "minor; rm -rf /"]) {
    assert.throws(() => nextTag(null, bump), /minor か patch/);
  }
  assert.throws(() => nextTag("v0.1", "patch"), /読めないタグ/);
});

test("ノートの type は、PR タイトルの検査と同じ", () => {
  const lint = readFileSync(new URL("../check-pr-title.sh", import.meta.url), "utf8");
  const types = /re='\^\(([a-z|]+)\)/.exec(lint)[1].split("|");
  assert.deepEqual(SECTIONS.map(([type]) => type).sort(), types.sort());
});

test("buildNotes は type ごとに並べ、空の見出しを出さない", () => {
  const notes = buildNotes({
    tag: "v0.2.0",
    previous: "v0.1.0",
    repository: "o/r",
    subjects: ["fix(agent): 直す (#3)", "feat(cli): 足す (#2)", "feat: 範囲なし (#1)", "refactor(a,b)!: 変える (#4)", "Initial commit", "wip: 知らない type", "wip!: これも"],
  });
  assert.equal(
    notes,
    `この版の入れ方と、チェックサムの確かめ方は [導入の手順](https://github.com/o/r/blob/v0.2.0/docs/guide/install.md) にあります。キャラクターを画面に出す表示アプリは [表示アプリの手順](https://github.com/o/r/blob/v0.2.0/docs/guide/display-app.md) から入れます。

## 互換性の無い変更

- **a,b**: 変える (#4)

## 新しい機能

- **cli**: 足す (#2)
- 範囲なし (#1)

## 不具合の修正

- **agent**: 直す (#3)

## その他

- Initial commit
- wip: 知らない type
- wip!: これも

[v0.1.0 からの差分](https://github.com/o/r/compare/v0.1.0...v0.2.0)
`,
  );
});

test("buildNotes は、最初のリリースに差分のリンクを出さない", () => {
  const notes = buildNotes({ tag: "v0.1.0", previous: null, repository: "o/r", subjects: ["feat: a"] });
  assert.match(notes, /最初のリリースです。\n$/);
  assert.doesNotMatch(notes, /compare|null/);
});

test("escapeMarkdown は、HTML・強調・メンションを無効にし、コードの中は変えない", () => {
  assert.equal(escapeMarkdown("--org <org> と _pochi"), "--org \\<org\\> と \\_pochi");
  assert.equal(escapeMarkdown("@latest と `@latest <x>`"), "@\u200blatest と `@latest <x>`");
  assert.equal(escapeMarkdown("閉じない ` と [x](y) (#1)"), "閉じない \\` と \\[x\\](y) (#1)");
});

// 使う人の git の設定 (署名・フック・既定のブランチ名) に左右されないようにする
const env = {
  ...process.env,
  GIT_CONFIG_GLOBAL: "/dev/null",
  GIT_CONFIG_SYSTEM: "/dev/null",
  GIT_AUTHOR_NAME: "t",
  GIT_AUTHOR_EMAIL: "t@example.com",
  GIT_COMMITTER_NAME: "t",
  GIT_COMMITTER_EMAIL: "t@example.com",
  GITHUB_REPOSITORY: "o/r",
};
const base = mkdtempSync(join(tmpdir(), "pochi-release-"));
after(() => rmSync(base, { recursive: true, force: true }));

function repository(name) {
  const cwd = join(base, name);
  const git = (...args) => execFileSync("git", args, { cwd, env, stdio: "pipe", encoding: "utf8" });
  execFileSync("git", ["init", "--quiet", "--initial-branch=main", cwd], { env, stdio: "pipe" });
  return { cwd, git, commit: (subject) => git("commit", "--quiet", "--allow-empty", "-m", subject, "-m", "本文の行") };
}

const cli = (cwd, ...args) => spawnSync(process.execPath, [script, ...args], { cwd, env, encoding: "utf8" });

test("タグが無いときは v0.1.0 で、最初のコミットからすべてを範囲にする", () => {
  const r = repository("first");
  r.commit("Initial commit");
  r.commit("feat: a (#1)");
  assert.deepEqual(planRelease("patch", r.cwd), { tag: "v0.1.0", previous: null, subjects: ["feat: a (#1)", "Initial commit"] });
  assert.equal(cli(r.cwd, "plan", "patch").stdout, "tag=v0.1.0\nversion=0.1.0\nprevious=\n");
});

test("タグがあるときは、そのタグのあとのコミットだけを範囲にする", () => {
  const r = repository("second");
  r.commit("feat: a (#1)");
  r.git("tag", "v0.1.0");
  r.commit("fix: b (#2)");
  r.commit("docs: c (#3)");
  assert.equal(cli(r.cwd, "plan", "minor").stdout, "tag=v0.2.0\nversion=0.2.0\nprevious=v0.1.0\n");
  const notes = cli(r.cwd, "notes", "patch");
  assert.equal(notes.status, 0);
  assert.match(notes.stdout, /- b \(#2\)/);
  assert.match(notes.stdout, /compare\/v0\.1\.0\.\.\.v0\.1\.1/);
  assert.doesNotMatch(notes.stdout, /- a \(#1\)|本文の行/);
});

test("前の版から変更が無いとき・前の版が履歴に無いときは断る", () => {
  const r = repository("refuse");
  r.commit("feat: a");
  r.git("tag", "v0.1.0");
  const same = cli(r.cwd, "plan", "minor");
  assert.equal(same.status, 1);
  assert.equal(same.stdout, "");
  assert.match(same.stderr, /v0\.1\.0 から変更が無い/);

  r.git("checkout", "--quiet", "-b", "side");
  r.commit("feat: 別の枝");
  r.git("tag", "v0.2.0");
  r.git("checkout", "--quiet", "main");
  r.commit("fix: b");
  assert.throws(() => planRelease("patch", r.cwd), /v0\.2\.0 が、いまのコミットの履歴に無い/);
});

test("浅いクローンでは計算しない", () => {
  const r = repository("deep");
  r.commit("feat: a");
  r.commit("feat: b");
  const cwd = join(base, "shallow");
  execFileSync("git", ["clone", "--quiet", "--depth=1", `file://${r.cwd}`, cwd], { env, stdio: "pipe" });
  assert.throws(() => planRelease("minor", cwd), /浅いクローン/);
});

test("使い方の誤りは、stdout に何も出さずに失敗する", () => {
  const r = repository("usage");
  r.commit("feat: a");
  for (const args of [[], ["plan"], ["plan", "major"], ["nope", "minor"], ["plan", "minor", "extra"]]) {
    const res = cli(r.cwd, ...args);
    assert.equal(res.status, 1, args.join(" "));
    assert.equal(res.stdout, "");
    assert.match(res.stderr, /^release: /);
  }
});
