// リリースの版の計算と、リリースノートの組み立て (docs/decisions/0031)。
// 版の正本は git のタグ `vX.Y.Z`。リポジトリのファイルは読みも書きもしない。
//
//   node scripts/release.mjs plan  <minor|patch>   次の版を `名前=値` の行で出す ($GITHUB_OUTPUT にそのまま足せる)
//   node scripts/release.mjs notes <minor|patch>   リリースノート (Markdown) を出す
import { execFileSync } from "node:child_process";
import { pathToFileURL } from "node:url";

const FIRST_TAG = "v0.1.0";
const TAG = /^v(0|[1-9]\d*)\.(0|[1-9]\d*)\.(0|[1-9]\d*)$/;

// type の並びは、使う人に効くものから。種類は scripts/check-pr-title.sh と同じ (テストが突き合わせる)
export const SECTIONS = [
  ["feat", "新しい機能"],
  ["fix", "不具合の修正"],
  ["perf", "性能"],
  ["docs", "文書"],
  ["refactor", "作り直し"],
  ["test", "テスト"],
  ["build", "ビルドとリリース"],
  ["ci", "CI"],
  ["chore", "雑務"],
];

const compare = (a, b) => a[0] - b[0] || a[1] - b[1] || a[2] - b[2];
const parse = (tag) => TAG.exec(tag)?.slice(1).map(Number);

// いちばん新しい版のタグ。vX.Y.Z の形でないタグ (試し打ちや -rc) は数えない。無ければ null
export function latestTag(tags) {
  const versions = tags.map(parse).filter(Boolean).sort(compare);
  return versions.length ? `v${versions.at(-1).join(".")}` : null;
}

// 次のタグ。まだタグが無ければ、bump によらず v0.1.0
export function nextTag(previous, bump) {
  if (bump !== "minor" && bump !== "patch") throw new Error(`bump は minor か patch: ${JSON.stringify(bump)}`);
  if (previous === null) return FIRST_TAG;
  const version = parse(previous);
  if (!version) throw new Error(`版として読めないタグ: ${previous}`);
  const [major, minor, patch] = version;
  return bump === "minor" ? `v${major}.${minor + 1}.0` : `v${major}.${minor}.${patch + 1}`;
}

// 件名は PR を書いた人の自由な文なので、`<org>` がタグとして消えたり、`@名前` が通知になったりしないようにする。
// コードの範囲 (`...`) の中は GitHub も解釈しないので、そのまま残す
export function escapeMarkdown(text) {
  return text
    .split(/(`[^`]+`)/)
    .map((part, i) => (i % 2 ? part : part.replace(/[\\`*_[\]<>]/g, "\\$&").replace(/@/g, "@\u200b")))
    .join("");
}

// コミットの件名 (= PR タイトル) を type ごとに並べる。形式に合わないものは「その他」、`!` の付いたものは先頭にまとめる
export function buildNotes({ tag, previous, subjects, repository }) {
  const breaking = [];
  const other = [];
  const byType = new Map(SECTIONS.map(([type]) => [type, []]));
  for (const subject of subjects) {
    const m = /^([a-z]+)(?:\(([^)]*)\))?(!)?: (.+)$/.exec(subject);
    const items = m && (m[3] ? byType.has(m[1]) && breaking : byType.get(m[1]));
    if (!items) {
      other.push(`- ${escapeMarkdown(subject)}`);
      continue;
    }
    items.push(`- ${m[2] ? `**${escapeMarkdown(m[2])}**: ` : ""}${escapeMarkdown(m[4])}`);
  }

  const url = `https://github.com/${repository}`;
  const sections = [
    ["互換性の無い変更", breaking],
    ...SECTIONS.map(([type, title]) => [title, byType.get(type)]),
    ["その他", other],
  ];
  return [
    `この版の入れ方と、チェックサムの確かめ方は [導入の手順](${url}/blob/${tag}/docs/guide/install.md) にあります。` +
      `キャラクターを画面に出す表示アプリは [表示アプリの手順](${url}/blob/${tag}/docs/guide/display-app.md) から入れます。`,
    ...sections.filter(([, items]) => items.length).map(([title, items]) => `## ${title}\n\n${items.join("\n")}`),
    previous ? `[${previous} からの差分](${url}/compare/${previous}...${tag})` : "最初のリリースです。",
  ].join("\n\n") + "\n";
}

// git から、前のタグ・次のタグ・その間のコミットの件名を集める
export function planRelease(bump, cwd = process.cwd()) {
  const git = (...args) => execFileSync("git", args, { cwd, encoding: "utf8", stdio: ["ignore", "pipe", "pipe"] }).trim();
  const lines = (text) => (text === "" ? [] : text.split("\n"));

  // 浅いクローンではタグや古いコミットが欠け、既にある版を数え直したり、ノートが途中で切れたりする
  if (git("rev-parse", "--is-shallow-repository") === "true") {
    throw new Error("浅いクローンでは版を計算できない (fetch-depth: 0 で取り直す)");
  }
  const previous = latestTag(lines(git("tag", "--list")));
  const tag = nextTag(previous, bump);
  if (previous !== null) {
    try {
      git("merge-base", "--is-ancestor", `refs/tags/${previous}`, "HEAD");
    } catch {
      throw new Error(`前の版 ${previous} が、いまのコミットの履歴に無い`);
    }
  }
  const range = previous === null ? "HEAD" : `refs/tags/${previous}..HEAD`;
  const subjects = lines(git("log", "--first-parent", "--format=%s", range));
  if (subjects.length === 0) throw new Error(`${previous} から変更が無い`);
  return { tag, previous, subjects };
}

function main([command, bump, ...rest]) {
  if (!["plan", "notes"].includes(command) || rest.length > 0) {
    throw new Error("使い方: node scripts/release.mjs <plan|notes> <minor|patch>");
  }
  const plan = planRelease(bump);
  if (command === "plan") {
    return `tag=${plan.tag}\nversion=${plan.tag.slice(1)}\nprevious=${plan.previous ?? ""}\n`;
  }
  return buildNotes({ ...plan, repository: process.env.GITHUB_REPOSITORY || "shinyaoguri/pochi" });
}

if (process.argv[1] && import.meta.url === pathToFileURL(process.argv[1]).href) {
  try {
    process.stdout.write(main(process.argv.slice(2)));
  } catch (err) {
    console.error(`release: ${err.message}`);
    process.exitCode = 1;
  }
}
