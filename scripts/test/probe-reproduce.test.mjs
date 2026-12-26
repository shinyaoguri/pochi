// 再現の道具 (templates/update-probe/reproduce.sh) を、小さな偽のリポジトリと偽の go で動かす。hook.sh は本物を使う。
// 本物の版をビルドする経路は、使い捨ての Linux の root でだけ動く (docs/decisions/0067)。
import { after, test } from "node:test";
import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { chmodSync, copyFileSync, existsSync, mkdirSync, mkdtempSync, readFileSync, readdirSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { fileURLToPath } from "node:url";

const root = fileURLToPath(new URL("../../", import.meta.url));
const work = mkdtempSync(join(tmpdir(), "probe-reproduce-"));
after(() => rmSync(work, { recursive: true, force: true }));
const repo = join(work, "repo");
const tmp = join(work, "tmp");
const script = join(repo, "templates/update-probe/reproduce.sh");
const git = (...args) => {
  const r = spawnSync("git", ["-c", "user.name=t", "-c", "user.email=t@example.invalid", "-c", "commit.gpgsign=false", ...args], { cwd: repo, encoding: "utf8" });
  assert.equal(r.status, 0, r.stderr);
  return r.stdout.trim();
};

// 片付ける pochi の代わり。cleaner は版ごとの中身
const good = 'rm -rf "$HOME" "$TMPDIR" "$GITHUB_WORKSPACE"; mkdir -p "$HOME" "$TMPDIR"\n';
const hook = readFileSync(join(root, "internal/jobhook/hook.sh"), "utf8");
function release(version, { cleaner = good, script: body = hook } = {}) {
  writeFileSync(join(repo, "cmd/pochi/pochi.sh"), "#!/bin/sh\n" + cleaner);
  writeFileSync(join(repo, "internal/jobhook/hook.sh"), body);
  git("add", "-A");
  git("commit", "-q", "--allow-empty", "-m", version);
  git("tag", "v" + version);
}
for (const dir of ["cmd/pochi", "internal/jobhook", "templates/update-probe"]) mkdirSync(join(repo, dir), { recursive: true });
mkdirSync(tmp);
copyFileSync(join(root, "templates/update-probe/reproduce.sh"), script);
git("init", "-q");
release("0.1.0");
release("0.2.0");
release("0.3.0", { cleaner: "exit 0\n" });
release("0.4.0", { script: hook.replace("\nmain\n", '\n[ "$POCHI_JOBHOOK_KIND" = completed ] || main\n') });
release("0.5.0", { cleaner: "exit 1\n" });

mkdirSync(join(work, "bin"));
writeFileSync(join(work, "bin/go"), '#!/bin/sh\n[ "$1 $2" = "build -o" ] || exit 1\ncp cmd/pochi/pochi.sh "$3" && chmod 755 "$3"\n');
chmodSync(join(work, "bin/go"), 0o755);

let n = 0;
const reproduce = (args, env = { POCHI_REPRODUCE_TEST_ROOT: join(work, `root-${n++}`) }) =>
  spawnSync("bash", [script, ...args], { encoding: "utf8", env: { PATH: `${join(work, "bin")}:${process.env.PATH}`, TMPDIR: tmp, ...env } });
const result = (r) => [r.status, r.stdout && JSON.parse(r.stdout)];

test("正常版で通り対象版で起きた異常だけを、再現したと答える", () => {
  assert.deepEqual(result(reproduce(["residue", "0.1.0", "0.3.0"])),
    [0, { code: "residue", result: "reproduced", baseline: "ok", updated: "residue", installed: "residue" }]);
  // hook が壊れた版。自動更新では hook が置き換わらないので、setup のあとでだけ起きる
  assert.deepEqual(result(reproduce(["hooks", "0.1.0", "0.4.0"])),
    [0, { code: "hooks", result: "reproduced", baseline: "ok", updated: "ok", installed: "hooks" }]);
  const same = { result: "unreproduced", baseline: "ok", updated: "ok", installed: "ok" };
  assert.deepEqual(result(reproduce(["hooks", "0.1.0", "0.2.0"])), [1, { code: "hooks", ...same }]);
  // 修正のコミットを対象にして、直ったことも確かめられる
  assert.deepEqual(result(reproduce(["residue", "0.1.0", git("rev-parse", "v0.2.0")])), [1, { code: "residue", ...same }]);
});

test("別の異常を、調べている異常の再現に数えない", () => {
  const [status, out] = result(reproduce(["hooks", "0.1.0", "0.3.0"]));
  assert.deepEqual([status, out.result, out.updated], [1, "unreproduced", "residue"]);
});

test("正常版で通らない・開始の hook が止まるときは、判定できないと答える", () => {
  assert.deepEqual(result(reproduce(["residue", "0.3.0", "0.2.0"])).slice(0, 1), [2]);
  const [status, out] = result(reproduce(["residue", "0.1.0", "0.5.0"]));
  assert.deepEqual([status, out.result, out.updated], [2, "unknown", "error"]);
});

test("版と異常コードのほかは受け付けず、命令として動かさない。無い版とビルドの失敗は判定しない", () => {
  const flag = join(work, "executed");
  for (const args of [
    [], ["hooks", "0.1.0"], ["hooks", "0.1.0", "0.1.0"], ["verified", "0.1.0", "0.2.0"], ["hooks", "0.1.0", "v0.2.0"],
    ["hooks", "0.1.0", "main"], ["hooks", "0.1.0", `$(touch ${flag})`], ["hooks", "0.1.0", "--output=x"], ["hooks", "0.1.0", "0.2.0", "x"],
  ]) {
    const r = reproduce(args);
    assert.deepEqual([r.status, r.stdout, r.stderr], [2, "", "probe reproduce arguments\n"], args.join(" "));
  }
  assert.equal(existsSync(flag), false);
  assert.deepEqual([reproduce(["hooks", "0.1.0", "9.9.9"]).stderr], ["probe reproduce version\n"]);
});

test("使い捨てと明示した環境でなければ、何も作らずに断る", () => {
  const r = reproduce(["hooks", "0.1.0", "0.2.0"], {});
  assert.deepEqual([r.status, r.stdout, r.stderr], [2, "", "probe reproduce environment\n"]);
});

test("一時ファイルを残さない", () => {
  assert.deepEqual(readdirSync(tmp), []);
});
