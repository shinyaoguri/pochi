// scripts/release.mjs のテスト。git を使うものは一時ディレクトリにリポジトリを作るので、
// このリポジトリのタグや、クローンの深さには依らない。
import { after, test } from "node:test";
import assert from "node:assert/strict";
import { execFileSync, spawnSync } from "node:child_process";
import { mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";
import { buildNotes, escapeMarkdown, latestTag, nextTag, planRelease, SECTIONS } from "../release.mjs";
import { adviseRelease, formatAdvice } from "../release-advice.mjs";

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

// 版を決める前の読み取り専用の試算。手動リリースと同じ一時リポジトリで比べる。
function trial(name) {
  const r = repository(name);
  r.commit("初回");
  let n = 0;
  return {
    ...r,
    change(subject, ...paths) {
      for (const path of paths) {
        const file = join(r.cwd, path);
        mkdirSync(dirname(file), { recursive: true });
        writeFileSync(file, String(++n));
      }
      r.git("add", ".");
      r.commit(subject);
    },
    advice: () => adviseRelease(r.cwd),
  };
}

test("サイトの feat とテストだけなら配布不要。本体の修正だけが patch 候補", () => {
  const r = trial("advice");
  r.git("tag", "v0.9.9");
  r.git("tag", "v0.10.0");
  r.change("feat(website): 足す", "website/src/index.astro", "cmd/pochi/main_test.go", "renderer/test/ui.js", "app/Tests/X.swift", "renderer_test.go");
  assert.equal(r.advice().status, "skip");
  r.change("fix: 直す", "internal/jobinfo/github.go", "docs/guide/install.md");
  const advice = r.advice();
  assert.equal(advice.status, "candidate");
  assert.equal(advice.next, "v0.10.1");
  assert.equal(advice.head, r.git("rev-parse", "HEAD").trim());
  assert.equal(advice.previous, "v0.10.0");
  assert.equal(advice.changes.length, 2);
  assert.match(formatAdvice(advice), /v0\.10\.1/);
  r.change("feat: 加える", "renderer/dev/scenarios/example.json");
  assert.equal(r.advice().next, "v0.11.0");
  assert.equal(r.advice().status, "review");
  assert.equal(r.git("tag", "--list"), "v0.10.0\nv0.9.9\n");
  assert.equal(r.git("status", "--porcelain"), "");
});

test("修正の件名でも、手動移行・入れ直し・署名・更新・互換性の確認箇所をすべて残す", () => {
  const r = trial("sensitive");
  r.git("tag", "v0.1.0");
  r.change("fix: 機密ダミー", "cmd/pochi/init.go", "internal/jobhook/hook.sh", "internal/dist/allowed_signers",
    "cmd/pochi/agent_update.go", "internal/protocol/state.go");
  r.change("fix: 修正", "internal/jobinfo/github.go");
  const advice = r.advice();
  assert.equal(advice.status, "review");
  const summary = formatAdvice(advice);
  for (const reason of ["手動移行", "入れ直し", "署名", "更新経路", "互換性"]) assert.ok(summary.includes(reason), reason);
  assert.doesNotMatch(summary, /機密ダミー/);
});

test("分類できないパス・件名や test に混じった本体の変更は保留。! は minor", () => {
  for (const [name, subject, path] of [
    ["unknown", "fix: x", "other/\n# ダミー"],
    ["subject", "無題", "cmd/pochi/main.go"],
    ["mixed", "test: x", "internal/discord/ownership.go"],
  ]) {
    const r = trial(name);
    r.git("tag", "v0.1.0");
    r.change(subject, path);
    const advice = r.advice();
    assert.equal(advice.status, "review");
    assert.equal(advice.next, null);
    assert.doesNotMatch(formatAdvice(advice), /ダミー/);
  }
  const r = trial("breaking");
  r.git("tag", "v0.1.0");
  r.change("fix(cli)!: 変える", "cmd/pochi/main.go");
  assert.equal(r.advice().status, "review");
  assert.equal(r.advice().next, "v0.2.0");
});

test("配布物から文書への移動で削除を見落とさず、元に戻った差分は数えない", () => {
  const r = trial("rename");
  r.change("fix: 作る", "cmd/pochi/update.go");
  r.git("tag", "v0.1.0");
  r.git("mv", "cmd/pochi/update.go", "README.md");
  r.commit("docs: 移す");
  assert.match(formatAdvice(r.advice()), /更新経路/);
  r.git("mv", "README.md", "cmd/pochi/update.go");
  r.commit("fix: 戻す");
  assert.equal(r.advice().status, "skip");
});

test("タグなし・浅い履歴・別系統の最新タグでは推奨しない。同一タグなら配布不要", () => {
  const r = trial("history");
  assert.equal(r.advice().status, "review");
  assert.equal(r.advice().next, null);
  r.git("tag", "v0.1.0");
  assert.equal(r.advice().status, "skip");
  r.git("checkout", "-qb", "other");
  r.commit("fix: 別系統");
  r.git("tag", "v0.2.0");
  r.git("checkout", "-q", "main");
  assert.equal(r.advice().status, "review");
  r.change("fix: x", "cmd/pochi/main.go");
  r.git("tag", "-d", "v0.2.0");
  r.git("merge", "--no-ff", "other", "-m", "fix: 合流");
  assert.equal(r.advice().status, "review");
  assert.equal(r.advice().next, null);
  r.git("tag", "v0.3.0"); // 浅い履歴でもタグ自体は見える
  const cwd = join(base, "advice-shallow");
  execFileSync("git", ["clone", "--quiet", "--depth=1", `file://${r.cwd}`, cwd], { env, stdio: "pipe" });
  const shallow = adviseRelease(cwd);
  assert.equal(shallow.previous, "v0.3.0");
  assert.equal(shallow.status, "review");
  assert.match(formatAdvice(shallow), /浅い履歴/);
});

test("試算は同じリポジトリの main push の CI 成功時、その SHA だけを読み取る", () => {
  const workflow = readFileSync(new URL("../../.github/workflows/release-advice.yml", import.meta.url), "utf8");
  assert.match(workflow, /workflow_run:\s+workflows: \[CI\]\s+types: \[completed\]\s+branches: \[main\]/);
  for (const condition of ["event == 'push'", "conclusion == 'success'", "head_repository.full_name == github.repository"]) {
    assert.ok(workflow.includes("github.event.workflow_run." + condition), condition);
  }
  assert.match(workflow, /ref: \$\{\{ github.event.workflow_run.head_sha \}\}/);
  assert.match(workflow, /fetch-depth: 0/);
  assert.match(workflow, /persist-credentials: false/);
  assert.match(workflow, /permissions:\s+contents: read/);
  assert.doesNotMatch(workflow, /write|secrets\.|environment:|workflow_dispatch|release\.yml/);
  assert.match(workflow, /node scripts\/release-advice\.mjs >> "\$GITHUB_STEP_SUMMARY"/);
});
