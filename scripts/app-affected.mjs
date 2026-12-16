// 表示アプリの検査 (CI の `app` ジョブ) を走らせるかの判定と、必須に登録するゲート (`app-required`) の判定 (#268・docs/decisions/0053)。
// 依存は持たない。
//
//   node scripts/app-affected.mjs changes --event <イベント名> [--head-sha <PR の head>]
//       この変更が表示アプリに関わるかを、`affected=true|false` と `reason=<理由>` の 2 行で標準出力に出す ($GITHUB_OUTPUT へ足す形)。
//       PR では、チェックアウトした merge commit (HEAD) と 1 つ目の親 (base ブランチの先端) の差分を git で取る。
//       PR 以外 (main への push) はいつも true。差分を取れない・確かめられないときも true にする (走らせて確かめる)
//   node scripts/app-affected.mjs gate --changes <app-changes の結果> --affected <affected> --app <app の結果>
//       必須に登録するゲートの判定。通すときは 0、止めるときは 1 で終わり、理由を 1 行出す
//
// 対象の一覧 (APP_INPUTS) は、scripts/build-app.sh が .app に入れるものと、Swift のテストが読むリポジトリのファイルを含む。
// ずれはテスト (scripts/test/app-affected.test.mjs) が、build-app.sh と app/Tests の中身と突き合わせて確かめる。
import { execFileSync } from "node:child_process";
import { pathToFileURL } from "node:url";

// 表示アプリの検査に関わるパス。末尾が / のものはその下すべて、それ以外はそのファイルだけ
export const APP_INPUTS = [
  // 表示アプリの殻 (Swift Package・Info.plist)
  "app/",
  // .app に同梱する renderer。Swift のテスト (RendererBundleTests) は renderer/ の下をすべて読むので、test/ も含める
  "renderer/",
  // .app の組み立て
  "scripts/build-app.sh",
  // Swift のテストが、renderer のオリジン (displayAppOrigin) を突き合わせる
  "cmd/pochi/agent.go",
  // 判定そのもの: CI の定義と、この判定のスクリプト
  ".github/workflows/ci.yml",
  "scripts/app-affected.mjs",
];

export function isAppInput(path) {
  return APP_INPUTS.some((input) => (input.endsWith("/") ? path.startsWith(input) : path === input));
}

// parseNameStatus は `git diff --name-status -z` の出力を読み、出てくるパスをすべて返す。
// rename (R)・copy (C) は移動元と移動先の両方を返す (--no-renames でなくても、移動元を落とさない)
export function parseNameStatus(text) {
  const fields = text.split("\0");
  if (fields.at(-1) === "") fields.pop();
  const paths = [];
  for (let i = 0; i < fields.length; ) {
    const status = fields[i++];
    if (!/^[ACDMRTUX][0-9]*$/.test(status)) throw new Error(`git diff の状態を読めない: ${JSON.stringify(status)}`);
    const count = status[0] === "R" || status[0] === "C" ? 2 : 1;
    for (let n = 0; n < count; n++) {
      if (i >= fields.length || fields[i] === "") throw new Error(`git diff の ${status} にパスが無い`);
      paths.push(fields[i++]);
    }
  }
  return paths;
}

// decideAffected は変更されたパスの一覧から判定する。理由には対象に当たったパスを 3 つまで出す
export function decideAffected(paths) {
  const hits = paths.filter(isAppInput);
  if (hits.length === 0) return { affected: false, reason: `表示アプリに関わる変更が無い (変更 ${paths.length} 件)` };
  const shown = hits.slice(0, 3).join("・") + (hits.length > 3 ? ` ほか ${hits.length - 3} 件` : "");
  return { affected: true, reason: `表示アプリに関わる変更がある: ${shown}` };
}

// changes は CI の app-changes ジョブの判定。git は差し替えられる (テスト用)。
// 例外は外へ出さず、確かめられないときは affected を true にする
export function changes({ event, headSha = "", git = runGit }) {
  if (event !== "pull_request") return { affected: true, reason: `${event || "(イベント不明)"} ではいつも検査する` };
  try {
    // PR の CI がチェックアウトするのは、PR の head を base ブランチの先端に取り込んだ merge commit。
    // 2 つ目の親が PR の head でなければ、想定と違うものをチェックアウトしている
    const parent2 = git(["rev-parse", "--verify", "--quiet", "HEAD^2"]).trim();
    if (headSha !== "" && parent2 !== headSha) {
      return { affected: true, reason: `HEAD の 2 つ目の親 (${parent2.slice(0, 12)}) が PR の head (${headSha.slice(0, 12)}) と違うので、検査する` };
    }
    const paths = parseNameStatus(git(["diff", "--name-status", "--no-renames", "-z", "HEAD^1", "HEAD"]));
    return decideAffected(paths);
  } catch (err) {
    const first = String(err?.message ?? err).split("\n")[0];
    return { affected: true, reason: `差分を取れないので、検査する (${first})` };
  }
}

function runGit(args) {
  return execFileSync("git", args, { encoding: "utf8", stdio: ["ignore", "pipe", "pipe"], maxBuffer: 64 * 1024 * 1024 });
}

// gate は必須に登録するゲートの判定。results はジョブの結果 (success・failure・cancelled・skipped)。
// 対象のときは app の成功だけを通す。対象でないときは、app が飛ばされた (か、成功した) ときだけ通す。
// 判定が分からない (app-changes が成功していない・affected が true でも false でもない) ときは止める
export function gate({ changes: changesResult, affected, app }) {
  if (changesResult !== "success") return { ok: false, reason: `app-changes が ${changesResult || "(結果なし)"} で、表示アプリに関わるかが分からない` };
  if (affected === "true") {
    if (app === "success") return { ok: true, reason: "表示アプリに関わる変更で、app が通った" };
    return { ok: false, reason: `表示アプリに関わる変更なのに、app が ${app || "(結果なし)"}` };
  }
  if (affected === "false") {
    if (app === "skipped" || app === "success") return { ok: true, reason: `表示アプリに関わる変更が無い (app は ${app})` };
    return { ok: false, reason: `表示アプリに関わる変更は無いが、app が ${app || "(結果なし)"}` };
  }
  return { ok: false, reason: `affected が想定外の値: ${JSON.stringify(affected)}` };
}

function parseArgs(argv) {
  const opts = {};
  for (let i = 0; i < argv.length; i += 2) {
    const m = /^--([a-z-]+)$/.exec(argv[i]);
    if (!m || i + 1 >= argv.length) throw new Error(`引数を読めない: ${argv[i]}`);
    opts[m[1]] = argv[i + 1];
  }
  return opts;
}

function oneLine(text) {
  return text.replace(/[\r\n]+/g, " ");
}

if (process.argv[1] && import.meta.url === pathToFileURL(process.argv[1]).href) {
  const [command, ...rest] = process.argv.slice(2);
  try {
    const opts = parseArgs(rest);
    if (command === "changes") {
      const r = changes({ event: opts.event ?? "", headSha: opts["head-sha"] ?? "" });
      process.stdout.write(`affected=${r.affected}\nreason=${oneLine(r.reason)}\n`);
    } else if (command === "gate") {
      const r = gate({ changes: opts.changes ?? "", affected: opts.affected ?? "", app: opts.app ?? "" });
      console.log(r.reason);
      process.exitCode = r.ok ? 0 : 1;
    } else {
      throw new Error("使い方: app-affected.mjs changes --event <イベント名> [--head-sha <sha>] | gate --changes <結果> --affected <true|false> --app <結果>");
    }
  } catch (err) {
    console.error(`app-affected: ${err.message}`);
    process.exitCode = 2;
  }
}
