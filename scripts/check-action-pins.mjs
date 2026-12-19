// ワークフローの Action の参照が、完全なコミット SHA で固定され、版をコメントに書いた形
// (`uses: owner/repo@<40 桁の SHA> # vX.Y.Z`) であることを確かめる (docs/decisions/0054)。依存は持たない。
//
//   node scripts/check-action-pins.mjs [--remote] [ワークフローのファイル...]
//
// ファイルを渡さなければ .github/workflows/*.yml と *.yaml を見る。同じ Action を別の SHA・別の版で参照していても誤りにする。
// --remote を付けると、コメントの版のタグを Action の公式のリポジトリ (github.com/<owner>/<repo>) から `git ls-remote` で引き、
// 固定した SHA がそのタグの指すコミットと一致することも確かめる (fork にだけあるコミットや、コメントと食い違う SHA に気付くため)。
// ローカルの Action (`./`) と `docker://` は対象にしない。終了コードは 0 問題なし / 1 問題あり / 2 調べられない。
import { execFileSync } from "node:child_process";
import { readdirSync, readFileSync } from "node:fs";
import { join, relative } from "node:path";
import { pathToFileURL } from "node:url";

// `uses:` の行。ステップの先頭 (`- uses:`) とステップの途中 (`uses:`) の両方。値は引用符で囲まれていてもよい
const USES_LINE = /^\s*(?:-\s+)?uses:\s*(["']?)([^"'\s#]+)\1\s*(?:#\s*(.*?))?\s*$/;
// 固定の形。リポジトリの中のパス (`owner/repo/path`) も許す
const PINNED = /^([A-Za-z0-9-]+\/[A-Za-z0-9._-]+)(?:\/[^@]+)?@([0-9a-f]{40})$/;
// 固定しないのはこの 1 つだけ。開発規約の共通の核の検査で、固定すると検査を直すたびに全リポの PR が要る。
// main が保護された同じ持ち主のリポで、渡すトークンも読み取りだけ (docs/decisions/0054 の改訂)。完全一致で比べる
const UNPINNED = "shinyaoguri/claude-plugins/.github/workflows/repo-core.yml@main";
// コメントは完全な版のタグだけ (Dependabot が SHA と一緒に書き換える形)
const VERSION = /^v?\d+\.\d+\.\d+$/;

// parseUses はワークフローの本文から `uses:` を取り出す。行番号は 1 から
export function parseUses(text) {
  const entries = [];
  for (const [i, line] of text.split("\n").entries()) {
    const m = USES_LINE.exec(line);
    if (m) entries.push({ line: i + 1, ref: m[2], comment: m[3] ?? "" });
  }
  return entries;
}

// checkEntry は 1 つの参照を調べ、問題があればその説明を、対象外か問題なしなら null を返す。
// 固定の形なら repo・sha・version を entry に足す
export function checkEntry(entry) {
  const { ref, comment } = entry;
  if (ref.startsWith("./") || ref.startsWith("docker://") || ref === UNPINNED) return null;
  const m = PINNED.exec(ref);
  if (!m) return `${ref}: 完全なコミット SHA (40 桁) で固定されていない`;
  if (!VERSION.test(comment)) {
    return `${ref}: SHA の後ろに版のコメント (\`# vX.Y.Z\`) が無い (コメント: ${JSON.stringify(comment)})`;
  }
  entry.repo = m[1];
  entry.sha = m[2];
  entry.version = comment;
  return null;
}

// checkConsistency は、同じリポジトリの Action をどこでも同じ SHA と版で参照していることを確かめる。
// entries は checkEntry を通ったもの (file を持つ)
export function checkConsistency(entries) {
  const problems = [];
  const first = new Map();
  for (const e of entries) {
    const seen = first.get(e.repo);
    if (!seen) {
      first.set(e.repo, e);
      continue;
    }
    if (seen.sha !== e.sha || seen.version !== e.version) {
      problems.push({
        ...e,
        message: `${e.repo}: ${seen.file}:${seen.line} (${seen.sha} # ${seen.version}) と食い違う (${e.sha} # ${e.version})`,
      });
    }
  }
  return problems;
}

// tagCommit は `git ls-remote` の出力から、タグが指すコミットを返す。注釈付きのタグは剥がした側 (`^{}`) を使う。無ければ null
export function tagCommit(output, tag) {
  let direct = null;
  for (const line of output.split("\n")) {
    const [sha, name] = line.trim().split(/\s+/);
    if (name === `refs/tags/${tag}^{}`) return sha;
    if (name === `refs/tags/${tag}`) direct = sha;
  }
  return direct;
}

function lsRemote(repo, tag) {
  const args = ["ls-remote", "--tags", `https://github.com/${repo}`, `refs/tags/${tag}`, `refs/tags/${tag}^{}`];
  let last;
  for (let attempt = 1; attempt <= 3; attempt++) {
    try {
      return execFileSync("git", args, {
        encoding: "utf8",
        timeout: 60_000,
        stdio: ["ignore", "pipe", "pipe"],
        env: { ...process.env, GIT_TERMINAL_PROMPT: "0" },
      });
    } catch (err) {
      last = err;
    }
  }
  throw new Error(`git ls-remote https://github.com/${repo} が失敗した: ${last.stderr?.toString().trim() || last.message}`);
}

// checkRemote は、版のタグが公式のリポジトリで固定した SHA を指すことを確かめる。resolve は (repo, tag) → ls-remote の出力
export function checkRemote(entries, resolve = lsRemote) {
  const problems = [];
  const done = new Set();
  for (const e of entries) {
    const key = `${e.repo}@${e.sha}#${e.version}`;
    if (done.has(key)) continue;
    done.add(key);
    const commit = tagCommit(resolve(e.repo, e.version), e.version);
    if (commit === null) {
      problems.push({ ...e, message: `${e.repo}: タグ ${e.version} が github.com/${e.repo} に無い` });
    } else if (commit !== e.sha) {
      problems.push({ ...e, message: `${e.repo}: タグ ${e.version} は ${commit} を指していて、固定した ${e.sha} と違う` });
    }
  }
  return problems;
}

// check はファイルの一覧を調べ、問題の一覧と、固定を確かめた参照の一覧を返す
export function check(files, { remote = false, resolve } = {}) {
  const problems = [];
  const pinned = [];
  for (const file of files) {
    for (const e of parseUses(readFileSync(file, "utf8"))) {
      e.file = file;
      const message = checkEntry(e);
      if (message) problems.push({ ...e, message });
      else if (e.sha) pinned.push(e);
    }
  }
  problems.push(...checkConsistency(pinned));
  if (remote && problems.length === 0) problems.push(...checkRemote(pinned, resolve));
  return { problems, pinned };
}

export function workflowFiles(root) {
  const dir = join(root, ".github", "workflows");
  return readdirSync(dir)
    .filter((name) => name.endsWith(".yml") || name.endsWith(".yaml"))
    .sort()
    .map((name) => join(dir, name));
}

function main(argv) {
  const remote = argv.includes("--remote");
  const args = argv.filter((a) => a !== "--remote");
  const unknown = args.find((a) => a.startsWith("-"));
  if (unknown) {
    console.error(`知らない引数: ${unknown}`);
    return 2;
  }
  const files = args.length > 0 ? args : workflowFiles(process.cwd());
  let result;
  try {
    result = check(files, { remote });
  } catch (err) {
    console.error(`NG: 調べられない: ${err.message}`);
    return 2;
  }
  const { problems, pinned } = result;
  const actions = process.env.GITHUB_ACTIONS === "true";
  for (const p of problems) {
    const file = relative(process.cwd(), p.file);
    console.error(actions ? `::error file=${file},line=${p.line}::${p.message}` : `${file}:${p.line}: ${p.message}`);
  }
  if (problems.length > 0) {
    console.error(`NG: ${problems.length} 件。直し方は docs/decisions/0054 を見る`);
    return 1;
  }
  const repos = new Set(pinned.map((e) => e.repo));
  console.log(`OK: ${files.length} ファイル・${pinned.length} 箇所 (${repos.size} 種類) の Action がコミット SHA で固定されている${remote ? "。版のタグとも一致する" : ""}`);
  return 0;
}

if (import.meta.url === pathToFileURL(process.argv[1]).href) {
  process.exitCode = main(process.argv.slice(2));
}
