// scripts/app-affected.mjs (メニューバーの検査を走らせるかと、必須のゲートの判定) のテスト。
import { test } from "node:test";
import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";
import { APP_INPUTS, changes, decideAffected, gate, isAppInput, parseNameStatus } from "../app-affected.mjs";

const root = fileURLToPath(new URL("../../", import.meta.url));
const script = fileURLToPath(new URL("../app-affected.mjs", import.meta.url));
const read = (path) => readFileSync(root + path, "utf8");

test("対象のパス", () => {
  for (const path of [
    "app/Package.swift",
    "scripts/build-release.sh",
    "scripts/build-menubar.sh",
    "cmd/pochi/menubar.go",
    "app/Sources/PochiDisplay/main.swift",
    ".github/workflows/ci.yml",
    "scripts/app-affected.mjs",
  ]) {
    assert.ok(isAppInput(path), path);
  }
});

test("対象でないパス", () => {
  for (const path of [
    "README.md",
    "appendix/app.md",
    "renderer.go",
    "renderer/index.html",
    "cmd/pochi/agent.go",
    "website/src/pages/index.astro",
    "cmd/pochi/agent_wiring.go",
    "cmd/pochi/agent.go.orig",
    "internal/server/server.go",
    "scripts/test/app-affected.test.mjs",
    ".github/workflows/release.yml",
    "docs/guide/display-app.md",
  ]) {
    assert.ok(!isAppInput(path), path);
  }
});

test("git diff --name-status -z を読む (rename と copy は移動元も返す)", () => {
  const text = ["M", "app/a.swift", "A", "docs/new.md", "D", "renderer/old.js", "R100", "app/x.swift", "docs/x.swift", "C075", "README.md", "renderer/copy.md", "T", "link", ""].join("\0");
  assert.deepEqual(parseNameStatus(text), [
    "app/a.swift",
    "docs/new.md",
    "renderer/old.js",
    "app/x.swift",
    "docs/x.swift",
    "README.md",
    "renderer/copy.md",
    "link",
  ]);
  assert.deepEqual(parseNameStatus(""), []);
  // 空白や改行を含む名前も -z ならそのまま読める
  assert.deepEqual(parseNameStatus("M\0app/with space\nand newline.swift\0"), ["app/with space\nand newline.swift"]);
});

test("読めない git diff の出力は例外にする", () => {
  assert.throws(() => parseNameStatus("app/a.swift\0"), /状態を読めない/);
  assert.throws(() => parseNameStatus("M\tapp/a.swift\n"), /状態を読めない/);
  assert.throws(() => parseNameStatus("R100\0app/a.swift\0"), /パスが無い/);
  assert.throws(() => parseNameStatus("M\0"), /パスが無い/);
});

test("変更の一覧から判定する", () => {
  assert.equal(decideAffected([]).affected, false);
  assert.equal(decideAffected(["README.md", "internal/state/state.go"]).affected, false);
  const hit = decideAffected(["README.md", "app/Package.swift"]);
  assert.equal(hit.affected, true);
  assert.match(hit.reason, /app\/Package\.swift/);
  assert.match(decideAffected(["app/1", "app/2", "app/3", "app/4", "app/5"]).reason, /ほか 2 件/);
});

// 差し替えの git: 引数の先頭 (rev-parse・diff) ごとに返す値か投げる例外を決める
function fakeGit({ parent2 = "headsha", diff = "", fail = {} } = {}) {
  const calls = [];
  const git = (args) => {
    calls.push(args);
    if (fail[args[0]]) throw new Error(fail[args[0]]);
    if (args[0] === "rev-parse") return `${parent2}\n`;
    if (args[0] === "diff") return diff;
    throw new Error(`想定外の git ${args.join(" ")}`);
  };
  return { git, calls };
}

test("PR 以外 (main への push) はいつも検査し、git を呼ばない", () => {
  const { git, calls } = fakeGit();
  for (const event of ["push", "workflow_dispatch", ""]) {
    assert.equal(changes({ event, git }).affected, true, event);
  }
  assert.equal(calls.length, 0);
});

test("PR は merge commit と 1 つ目の親の差分で判定する", () => {
  const { git, calls } = fakeGit({ diff: "M\0README.md\0" });
  assert.deepEqual(changes({ event: "pull_request", headSha: "headsha", git }).affected, false);
  assert.deepEqual(calls.at(-1), ["diff", "--name-status", "--no-renames", "-z", "HEAD^1", "HEAD"]);
  assert.equal(changes({ event: "pull_request", headSha: "headsha", git: fakeGit({ diff: "D\0app/Package.swift\0" }).git }).affected, true);
});

test("差分を取れない・確かめられないときは検査する", () => {
  const cases = {
    "merge commit でない": fakeGit({ fail: { "rev-parse": "fatal: Needed a single revision" } }),
    "2 つ目の親が PR の head と違う": fakeGit({ parent2: "othersha", diff: "M\0README.md\0" }),
    "diff が失敗する": fakeGit({ fail: { diff: "fatal: bad revision 'HEAD^1'" } }),
    "diff の出力を読めない": fakeGit({ diff: "README.md\n" }),
  };
  for (const [name, { git }] of Object.entries(cases)) {
    const r = changes({ event: "pull_request", headSha: "headsha", git });
    assert.equal(r.affected, true, name);
    assert.match(r.reason, /検査する/, name);
  }
});

// ゲートの真理値表。対象のときは app の成功だけ、対象でないときは app が飛ばされた・成功したときだけ通す
test("ゲートの真理値表", () => {
  const results = ["success", "failure", "cancelled", "skipped", ""];
  for (const changesResult of results) {
    for (const affected of ["true", "false", ""]) {
      for (const app of results) {
        const expected =
          changesResult === "success" &&
          ((affected === "true" && app === "success") || (affected === "false" && (app === "skipped" || app === "success")));
        const r = gate({ changes: changesResult, affected, app });
        assert.equal(r.ok, expected, `changes=${changesResult} affected=${affected} app=${app}: ${r.reason}`);
        assert.ok(r.reason.length > 0);
      }
    }
  }
});

test("gate は通すとき 0、止めるとき 1 で終わる", () => {
  const run = (...args) => {
    try {
      return { code: 0, out: execFileSync(process.execPath, [script, "gate", ...args], { encoding: "utf8", stdio: ["ignore", "pipe", "pipe"] }) };
    } catch (err) {
      return { code: err.status, out: err.stdout };
    }
  };
  assert.equal(run("--changes", "success", "--affected", "false", "--app", "skipped").code, 0);
  assert.equal(run("--changes", "success", "--affected", "true", "--app", "success").code, 0);
  const stopped = run("--changes", "success", "--affected", "true", "--app", "skipped");
  assert.equal(stopped.code, 1);
  assert.match(stopped.out, /app が skipped/);
  // ジョブの結果が空 (式が何も返さない) でも止まる
  assert.equal(run("--changes", "", "--affected", "", "--app", "").code, 1);
  assert.equal(run("--changes").code, 2);
});

// 本物の git で、PR の CI と同じ形 (base の先端に PR の head を取り込んだ merge commit) を作って判定する
test("本物の git の merge commit で判定する", (t) => {
  const repo = mkdtempSync(join(tmpdir(), "app-affected-"));
  t.after(() => rmSync(repo, { recursive: true, force: true }));
  const git = (...args) =>
    execFileSync("git", ["-c", "user.name=test", "-c", "user.email=test@example.com", "-c", "commit.gpgsign=false", ...args], {
      cwd: repo,
      encoding: "utf8",
      stdio: ["ignore", "pipe", "pipe"],
    });
  const put = (path, text) => {
    mkdirSync(dirname(join(repo, path)), { recursive: true });
    writeFileSync(join(repo, path), text);
  };
  git("init", "-q", "-b", "main");
  put("app/Sources/a.swift", "a\n");
  put("renderer/index.html", "<p>\n");
  put("docs/a.md", "a\n");
  git("add", "-A");
  git("commit", "-q", "-m", "base");
  // base 側も PR と関係なく進んでいる (その変更は PR の差分に入らない)
  git("checkout", "-q", "-b", "base-moves");
  put("app/Package.swift", "b\n");
  git("add", "-A");
  git("commit", "-q", "-m", "base moves");

  const cli = (headSha) =>
    execFileSync(process.execPath, [script, "changes", "--event", "pull_request", "--head-sha", headSha], { cwd: repo, encoding: "utf8" });
  const pr = (name, edit) => {
    git("checkout", "-q", "-b", name, "main");
    edit();
    git("add", "-A");
    git("commit", "-q", "-m", name);
    const head = git("rev-parse", "HEAD").trim();
    git("checkout", "-q", "--detach", "base-moves");
    git("merge", "-q", "--no-ff", "-m", `merge ${name}`, name);
    return cli(head);
  };

  assert.match(pr("docs-only", () => put("docs/b.md", "b\n")), /^affected=false\n/);
  // app/ の外へ移すだけ (移動元が app/ の下)
  assert.match(
    pr("move-out", () => git("mv", "app/Sources/a.swift", "docs/a.swift")),
    /^affected=true\nreason=.*app\/Sources\/a\.swift/,
  );
  // renderer の変更だけでは Swift をビルドしない
  assert.match(pr("delete-renderer", () => git("rm", "-q", "renderer/index.html")), /^affected=false\n/);
  // head の sha が merge commit の 2 つ目の親と違う
  assert.match(cli("0000000000000000000000000000000000000000"), /^affected=true\nreason=.*違う/);
  // merge commit でない
  git("checkout", "-q", "main");
  assert.match(cli(""), /^affected=true\nreason=差分を取れない/);
  // push はいつも
  assert.equal(execFileSync(process.execPath, [script, "changes", "--event", "push"], { cwd: repo, encoding: "utf8" }).split("\n")[0], "affected=true");
});

// --- 対象の一覧とリポジトリの突き合わせ ---

// ci.yml の jobs の下から、ジョブ 1 つの本文 (次のジョブの手前まで) を取り出す
function job(ci, name) {
  const m = new RegExp(`^  ${name.replace(/[-]/g, "\\-")}:\\n((?:(?:    .*)?\\n)*)`, "m").exec(ci);
  assert.ok(m, `ci.yml に ${name} ジョブが無い`);
  return m[1];
}

test("ci.yml の app のジョブは判定とゲートでつながっている", () => {
  const ci = read(".github/workflows/ci.yml");
  const changesJob = job(ci, "app-changes");
  assert.match(changesJob, /node scripts\/app-affected\.mjs changes /);
  assert.match(changesJob, /fetch-depth: 2/);
  assert.match(changesJob, /affected: \$\{\{ steps\.\w+\.outputs\.affected \}\}/);

  const app = job(ci, "app");
  assert.match(app, /needs: app-changes/);
  assert.match(app, /if: needs\.app-changes\.outputs\.affected == 'true'/);
  // app が回すものは対象の一覧に入っている
  assert.match(app, /swift test --package-path app\n/);
  for (const action of ["build-release", "sign-release", "verify-release"]) {
    assert.ok(app.includes("./scripts/" + action + ".sh"));
    assert.ok(APP_INPUTS.includes("scripts/" + action + ".sh"));
  }
  assert.ok(APP_INPUTS.includes("app/") && APP_INPUTS.includes("scripts/build-menubar.sh"));

  const required = job(ci, "app-required");
  // ジョブにも、すべての段にも always() (キャンセルで段が飛ばされ、何も確かめずに成功するのを防ぐ)
  assert.match(required, /^    if: always\(\)$/m);
  const steps = required.split(/^      - /m).slice(1);
  assert.ok(steps.length > 0);
  for (const step of steps) assert.match(step, /^        if: always\(\)$/m, `app-required の段に always() が無い: ${step.split("\n")[0]}`);
  assert.match(required, /needs: \[app-changes, app\]/);
  assert.match(required, /node scripts\/app-affected\.mjs gate /);
  for (const expr of ["needs.app-changes.result", "needs.app-changes.outputs.affected", "needs.app.result"]) {
    assert.ok(required.includes(`\${{ ${expr} }}`), `app-required が ${expr} を渡していない`);
  }
});
