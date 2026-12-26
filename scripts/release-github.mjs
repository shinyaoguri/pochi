// リリースの GitHub の側: 出してよいコミットかの確認と、下書きの Release の作成・確認・公開・片付け (docs/decisions/0031)。
// .github/workflows/release.yml の plan と publish が呼ぶ。版の計算とノートは scripts/release.mjs。
//
//   node scripts/release-github.mjs check-commit [--level error|warning]   GITHUB_SHA が main の先端で、その push の CI が通っていること
//   node scripts/release-github.mjs check-free   <tag>                     そのタグの Release (下書きを含む) がまだ無いこと
//   node scripts/release-github.mjs create-draft [--prerelease] <tag> <ノート> <記録> <配布物...>   下書きを作り、その id を記録に書いてから配布物を載せる。--prerelease は先行版 (docs/decisions/0333)
//   node scripts/release-github.mjs verify-draft <記録> <配布物...>        記録の下書きから配布物を取り直して、手元と比べる
//   node scripts/release-github.mjs publish      <記録>                    出してよいコミットかを確かめ直してから、記録の下書きを公開する
//   node scripts/release-github.mjs check-immutable <記録>                 公開した Release を、もう変えられないこと (Immutable releases。docs/decisions/0058)
//   node scripts/release-github.mjs cleanup      <記録>                    記録の下書きが、まだ下書きのときだけ消す
//
// 下書きは id で指す。下書きはタグがまだ無いので、同じ名前の下書きがいくつもありうる (名前で指すと、ほかの下書きを公開したり消したりしうる)。
// 記録 (`$RUNNER_TEMP` のファイル) はこの実行が作った下書きの証で、記録の無いものは、だれが作ったか分からないので消さない。
// 照会の失敗 (網の不調・権限) は「無い」と見なさない。gh api は HTTP のエラーで 0 以外を返し、標準エラーに `(HTTP 404)` を出すので、それで見分ける。
// 読む環境変数は GITHUB_REPOSITORY・GITHUB_SHA・GITHUB_REF (Actions が渡す)。gh と git と待ち (sleep) は deps で差し替えられる (テストは偽の GitHub を渡す)。
import { spawnSync } from "node:child_process";
import { existsSync, readFileSync, statSync, writeFileSync } from "node:fs";
import { basename } from "node:path";
import { pathToFileURL } from "node:url";

export const MAIN = "refs/heads/main";
const MAX_BUFFER = 256 * 1024 * 1024; // 配布物を標準出力で受け取る (いまは 10 MB に届かない)
// 公開してから immutable が true になるまでの遅れは、公式の文書に書かれていない。長くても 25 秒待つ
const IMMUTABLE_ATTEMPTS = 6;
const IMMUTABLE_INTERVAL_MS = 5000;

// 止まる理由。message の行ごとに、ワークフローの注釈 (::error::) として出す
export class ReleaseError extends Error {}

export function defaultDeps(env = process.env) {
  const run = (command) => (args, { input, binary } = {}) =>
    spawnSync(command, args, { input, encoding: binary ? "buffer" : "utf8", maxBuffer: MAX_BUFFER, env });
  const sleep = (ms) => Atomics.wait(new Int32Array(new SharedArrayBuffer(4)), 0, 0, ms);
  return { env, gh: run("gh"), git: run("git"), log: (line) => console.log(line), sleep };
}

const firstLine = (text) => String(text ?? "").trim().split("\n")[0];

// gh api を呼ぶ。結果は ok (本文あり)・notFound (HTTP 404)・それ以外の失敗 (照会できない) のどれか
export function api(deps, args, options = {}) {
  const res = deps.gh(["api", ...args], options);
  if (res.error) return { ok: false, notFound: false, message: res.error.message };
  if (res.status === 0) return { ok: true, body: res.stdout };
  const stderr = String(res.stderr ?? "");
  return { ok: false, notFound: /\(HTTP 404\)/.test(stderr), message: firstLine(stderr) || `終了コード ${res.status}` };
}

function json(res, what) {
  try {
    return JSON.parse(String(res.body));
  } catch {
    throw new ReleaseError(`${what}の応答が JSON として読めない`);
  }
}

function must(res, what) {
  if (!res.ok) throw new ReleaseError(`${what}に失敗した: ${res.message}`);
  return json(res, what);
}

function context(deps) {
  const { GITHUB_REPOSITORY: repo, GITHUB_SHA: sha, GITHUB_REF: ref } = deps.env;
  if (!repo || !sha) throw new ReleaseError("GITHUB_REPOSITORY と GITHUB_SHA が要る");
  return { repo, sha, ref };
}

// 出してよいコミットか: main の上で、main の先端で、そのコミットへの main の push で CI が通っている。
// 問題を文の配列で返す (空なら出してよい)。照会できないときも問題にする (通っているとは見なさない)
export function checkCommit(deps) {
  const { repo, sha, ref } = context(deps);
  const problems = [];
  if (ref !== MAIN) problems.push(`main ではない: ${ref ?? "(GITHUB_REF が無い)"}`);

  const remote = deps.git(["ls-remote", "origin", MAIN]);
  const tip = remote.status === 0 ? String(remote.stdout).split("\t")[0].trim() : null;
  if (remote.error || remote.status !== 0) {
    problems.push(`main の先端を照会できない: ${remote.error?.message ?? firstLine(remote.stderr)}`);
  } else if (!tip) {
    problems.push("main の先端を照会できない: origin に main が無い");
  } else if (tip !== sha) {
    problems.push(`main の先端ではない: ${sha} (先端は ${tip})`);
  }

  const runs = deps.gh([
    "run", "list", "--repo", repo, "--workflow", "ci.yml", "--branch", "main", "--event", "push",
    "--commit", sha, "--limit", "1", "--json", "status,conclusion",
  ]);
  let latest;
  try {
    if (runs.error || runs.status !== 0) throw new Error(runs.error?.message ?? firstLine(runs.stderr));
    const list = JSON.parse(String(runs.stdout));
    if (!Array.isArray(list)) throw new Error("一覧でない応答");
    latest = list[0];
  } catch (err) {
    problems.push(`このコミットの CI を照会できない: ${err.message}`);
    return problems;
  }
  if (!latest) {
    problems.push("このコミットへの main の push で、CI が走っていない");
  } else if (latest.status !== "completed" || latest.conclusion !== "success") {
    problems.push(`このコミットの CI が通っていない (終わってから起こし直す): ${latest.status}/${latest.conclusion ?? ""}`);
  }
  return problems;
}

// そのタグの Release を、下書きも含めて集める。タグで引く API は下書きを返さないので、一覧から探す
export function releasesWithTag(deps, tag) {
  const { repo } = context(deps);
  const res = api(deps, [`repos/${repo}/releases`, "--paginate", "--jq", ".[] | {id, tag_name, draft} | tojson"]);
  if (!res.ok) throw new ReleaseError(`Release の一覧を照会できない (無いとは見なさない): ${res.message}`);
  const lines = String(res.body).split("\n").filter((line) => line.trim() !== "");
  try {
    return lines.map((line) => JSON.parse(line)).filter((r) => r.tag_name === tag);
  } catch {
    throw new ReleaseError("Release の一覧が JSON として読めない");
  }
}

export function checkFree(deps, tag) {
  const found = releasesWithTag(deps, tag);
  if (found.length > 0) {
    const what = found.map((r) => `${r.draft ? "下書き" : "公開済み"} id=${r.id}`).join("、");
    throw new ReleaseError(`${tag} の Release が既にある (${what})。要らない下書きなら消してから起こし直す`);
  }
}

export function readRecord(path) {
  if (!existsSync(path)) return null;
  let record;
  try {
    record = JSON.parse(readFileSync(path, "utf8"));
  } catch {
    throw new ReleaseError(`下書きの記録が読めない: ${path}`);
  }
  if (!Number.isSafeInteger(record?.id) || typeof record.tag !== "string" || typeof record.sha !== "string") {
    throw new ReleaseError(`下書きの記録の形が違う: ${path}`);
  }
  return record;
}

function requireRecord(path) {
  const record = readRecord(path);
  if (!record) throw new ReleaseError(`下書きの記録が無い: ${path}`);
  return record;
}

// 記録の下書きを取り、まだこの実行の下書きのままであることを確かめる
function ownDraft(deps, record) {
  const { repo, sha } = context(deps);
  const release = must(api(deps, [`repos/${repo}/releases/${record.id}`]), `下書き (id=${record.id}) の照会`);
  if (release.draft !== true) throw new ReleaseError(`id=${record.id} は下書きではない (公開済み)`);
  if (release.tag_name !== record.tag) throw new ReleaseError(`id=${record.id} のタグが ${release.tag_name} で、記録の ${record.tag} と違う`);
  if (record.sha !== sha || release.target_commitish !== sha) {
    throw new ReleaseError(`id=${record.id} の対象が ${release.target_commitish} で、このコミット ${sha} と違う`);
  }
  // 先行版のつもりの下書きを正式版として公開すると、latest に追従するすべての Mac に届く。逆も止める
  if (Boolean(release.prerelease) !== Boolean(record.prerelease)) {
    throw new ReleaseError(`id=${record.id} の prerelease が ${release.prerelease} で、記録と違う`);
  }
  return release;
}

export function createDraft(deps, tag, notesPath, recordPath, files, prerelease = false) {
  const { repo, sha } = context(deps);
  if (files.length === 0) throw new ReleaseError("載せる配布物が無い");
  for (const file of files) if (!statSync(file).isFile()) throw new ReleaseError(`通常のファイルではない: ${file}`);
  const body = JSON.stringify({ tag_name: tag, target_commitish: sha, name: tag, body: readFileSync(notesPath, "utf8"), draft: true, prerelease });
  const res = api(deps, ["-X", "POST", `repos/${repo}/releases`, "--input", "-"], { input: body });
  if (!res.ok) {
    // 応答が届かなかっただけで、作れていることもある。それは id が分からないので消さない
    throw new ReleaseError(`下書きを作れなかった: ${res.message}。作れていても id が分からないので片付けない (同じタグの下書きがあれば、確かめて手で消す)`);
  }
  const release = json(res, "下書きの作成");
  if (!Number.isSafeInteger(release.id) || release.draft !== true || typeof release.upload_url !== "string") {
    throw new ReleaseError("下書きの作成の応答に id か upload_url が無い。片付けられないので、同じタグの下書きがあれば確かめて手で消す");
  }
  // 配布物を載せる前に書く。載せる途中で止まっても、片付けの段がこの id だけを消せるように
  writeFileSync(recordPath, JSON.stringify({ id: release.id, tag, sha, ...(prerelease && { prerelease }) }) + "\n");
  deps.log(`${prerelease ? "先行版の" : ""}下書きを作った: id=${release.id} (${tag}、${sha})`);

  const uploadBase = release.upload_url.replace(/\{[^}]*\}$/, "");
  for (const file of files) {
    const name = basename(file);
    const url = `${uploadBase}?name=${encodeURIComponent(name)}`;
    const asset = must(
      api(deps, ["-X", "POST", url, "-H", "Content-Type: application/octet-stream", "--input", file]),
      `${name} の載せ`,
    );
    if (asset.name !== name || asset.state !== "uploaded") throw new ReleaseError(`${name} を載せきれていない (${asset.name}、${asset.state})`);
    deps.log(`載せた: ${name}`);
  }
}

export function verifyDraft(deps, recordPath, files) {
  const { repo } = context(deps);
  const record = requireRecord(recordPath);
  const release = ownDraft(deps, record);
  const assets = new Map((release.assets ?? []).map((a) => [a.name, a]));
  const want = new Map(files.map((file) => [basename(file), file]));
  const problems = [];
  for (const name of want.keys()) if (!assets.has(name)) problems.push(`載っていない: ${name}`);
  for (const name of assets.keys()) if (!want.has(name)) problems.push(`余計に載っている: ${name}`);
  for (const [name, file] of want) {
    const asset = assets.get(name);
    if (!asset) continue;
    if (asset.state !== "uploaded") {
      problems.push(`載せきれていない: ${name} (${asset.state})`);
      continue;
    }
    const got = api(deps, ["-H", "Accept: application/octet-stream", `repos/${repo}/releases/assets/${asset.id}`], { binary: true });
    if (!got.ok) throw new ReleaseError(`${name} を取り直せない: ${got.message}`);
    if (!Buffer.from(got.body).equals(readFileSync(file))) problems.push(`中身が違う: ${name}`);
  }
  if (problems.length > 0) throw new ReleaseError(problems.join("\n"));
  deps.log(`下書き id=${record.id} の配布物 ${want.size} 個が手元と一致した`);
}

export function publish(deps, recordPath) {
  const { repo } = context(deps);
  const record = requireRecord(recordPath);
  // ビルドの間に main が進んだ・publish だけをやり直した、のどちらでも、古いコミットを出さないよう、公開の直前に確かめ直す
  const problems = checkCommit(deps);
  if (problems.length > 0) throw new ReleaseError([...problems, `公開しない (下書き id=${record.id} は片付ける)`].join("\n"));
  ownDraft(deps, record);
  const others = releasesWithTag(deps, record.tag).filter((r) => r.id !== record.id && r.draft !== true);
  if (others.length > 0) throw new ReleaseError(`${record.tag} は既に公開されている (id=${others.map((r) => r.id).join(",")})。公開しない`);

  const released = must(
    api(deps, ["-X", "PATCH", `repos/${repo}/releases/${record.id}`, "--input", "-"], { input: JSON.stringify({ draft: false, ...(record.prerelease && { prerelease: true, make_latest: "false" }) }) }),
    `下書き (id=${record.id}) の公開`,
  );
  if (released.draft !== false) throw new ReleaseError(`id=${record.id} が下書きのまま`);
  if (Boolean(released.prerelease) !== Boolean(record.prerelease)) {
    throw new ReleaseError(`id=${record.id} (${record.tag}) を公開したが、prerelease が ${released.prerelease} になっている。すぐに Release の画面で直す`);
  }
  deps.log(`${record.prerelease ? "先行版として" : ""}公開した: ${released.html_url ?? record.tag} (id=${record.id})`);
}

// 公開した Release が immutable (配布物とタグを変えられない) になったことを確かめる。リポジトリの設定が外れていると false のままになる。
// 設定そのものは admin の権限が無いと読めず、GITHUB_TOKEN には渡せないので、公開したあとの Release で見る
export function checkImmutable(deps, recordPath) {
  const { repo } = context(deps);
  const record = requireRecord(recordPath);
  const advice = `公開は済んでいる (消さない)。リポジトリの設定の Immutable releases を確かめる (CONTRIBUTING.md の「公開した版は変えられない」)`;
  let problem;
  for (let attempt = 1; attempt <= IMMUTABLE_ATTEMPTS; attempt++) {
    if (attempt > 1) deps.sleep(IMMUTABLE_INTERVAL_MS);
    const res = api(deps, [`repos/${repo}/releases/${record.id}`]);
    if (!res.ok) {
      problem = `id=${record.id} (${record.tag}) が immutable になったかを照会できない: ${res.message}`;
      continue;
    }
    const release = json(res, `Release (id=${record.id}) の照会`);
    if (release.draft !== false) throw new ReleaseError(`id=${record.id} (${record.tag}) はまだ公開されていない`);
    if (release.immutable === true) {
      deps.log(`id=${record.id} (${record.tag}) は immutable になった (配布物とタグはもう変えられない)`);
      return;
    }
    problem = `id=${record.id} (${record.tag}) が immutable になっていない (immutable: ${release.immutable})`;
  }
  throw new ReleaseError(`${problem}。${advice}`);
}

// 失敗・取り消しのあとの片付け。消すのは、この実行が作ったと記録にある下書きが、まだ同じタグの下書きのときだけ。
// それ以外 (記録が無い・公開済み・照会できない) は残して、理由を出す
export function cleanup(deps, recordPath) {
  const { repo } = context(deps);
  let record;
  try {
    record = readRecord(recordPath);
  } catch (err) {
    deps.log(`::warning::${err.message}。どの下書きを作ったか分からないので、何も消さない`);
    return;
  }
  if (!record) {
    deps.log("この実行が作った下書きの記録が無いので、何も消さない (作る前に止まったか、作れたか分からない。同じタグの下書きがあれば、確かめて手で消す)");
    return;
  }
  const res = api(deps, [`repos/${repo}/releases/${record.id}`]);
  if (res.notFound) {
    deps.log(`下書き id=${record.id} は既に無い`);
    return;
  }
  if (!res.ok) throw new ReleaseError(`下書き id=${record.id} を照会できないので残す (手で確かめて消す): ${res.message}`);
  const release = json(res, `下書き (id=${record.id}) の照会`);
  if (release.draft !== true) {
    deps.log(`::warning::id=${record.id} (${release.tag_name}) は公開済みなので消さない。公開のあとの確かめで止まったので、手で確かめる`);
    return;
  }
  if (release.tag_name !== record.tag) {
    deps.log(`::warning::id=${record.id} のタグが ${release.tag_name} で、記録の ${record.tag} と違うので消さない`);
    return;
  }
  const deleted = api(deps, ["-X", "DELETE", `repos/${repo}/releases/${record.id}`]);
  if (deleted.notFound) {
    deps.log(`下書き id=${record.id} は既に無い`);
    return;
  }
  if (!deleted.ok) throw new ReleaseError(`下書き id=${record.id} を消せなかった (手で消す): ${deleted.message}`);
  deps.log(`公開できなかった下書きを消した: id=${record.id} (${record.tag})`);
}

const USAGE = "使い方: node scripts/release-github.mjs <check-commit [--level error|warning]|check-free <tag>|create-draft [--prerelease] <tag> <ノート> <記録> <配布物...>|verify-draft <記録> <配布物...>|publish <記録>|check-immutable <記録>|cleanup <記録>>";

// 終了コードを返す
export function main(argv, deps = defaultDeps()) {
  const [command, ...args] = argv;
  let level = "error";
  try {
    switch (command) {
      case "check-commit": {
        if (args.length === 2 && args[0] === "--level" && ["error", "warning"].includes(args[1])) level = args[1];
        else if (args.length !== 0) throw new ReleaseError(USAGE);
        const problems = checkCommit(deps);
        for (const problem of problems) deps.log(`::${level}::${problem}`);
        return problems.length > 0 ? 1 : 0;
      }
      case "check-free":
        if (args.length !== 1) throw new ReleaseError(USAGE);
        checkFree(deps, args[0]);
        return 0;
      case "create-draft": {
        const prerelease = args[0] === "--prerelease";
        if (prerelease) args.shift();
        if (args.length < 4 || args[0].startsWith("-")) throw new ReleaseError(USAGE);
        createDraft(deps, args[0], args[1], args[2], args.slice(3), prerelease);
        return 0;
      }
      case "verify-draft":
        if (args.length < 2) throw new ReleaseError(USAGE);
        verifyDraft(deps, args[0], args.slice(1));
        return 0;
      case "publish":
        if (args.length !== 1) throw new ReleaseError(USAGE);
        publish(deps, args[0]);
        return 0;
      case "check-immutable":
        if (args.length !== 1) throw new ReleaseError(USAGE);
        checkImmutable(deps, args[0]);
        return 0;
      case "cleanup":
        if (args.length !== 1) throw new ReleaseError(USAGE);
        cleanup(deps, args[0]);
        return 0;
      default:
        throw new ReleaseError(USAGE);
    }
  } catch (err) {
    for (const line of err.message.split("\n")) deps.log(`::${level}::${line}`);
    return 1;
  }
}

if (process.argv[1] && import.meta.url === pathToFileURL(process.argv[1]).href) {
  process.exitCode = main(process.argv.slice(2));
}
