// 公開中の最新版のタグから docs/guide/ を取り出し、サイトのページ (src/content/docs/guide/) と版の情報
// (src/generated/release.json) を作る (docs/decisions/0043)。どちらも生成物で、コミットしない。
//
// 版は最も新しい vX.Y.Z のタグ。POCHI_SITE_VERSION=v0.2.0 の形で上書きできる (CI の検査で落ちることを確かめるときなど)。
// タグはローカルの git から読む。CI では actions/checkout に fetch-tags を付ける。

import { execFileSync } from "node:child_process";
import { mkdirSync, rmSync, writeFileSync } from "node:fs";
import { fileURLToPath } from "node:url";
import { guideNames, latestTag, REPO, splitTitle, toSitePage } from "./lib/guide.mjs";

// パスはリポジトリの根から数える (ls-tree は作業ディレクトリからの相対で読むため)
const root = fileURLToPath(new URL("../..", import.meta.url));
const git = (...args) => execFileSync("git", args, { cwd: root, encoding: "utf8", maxBuffer: 64 << 20 });

const tag = process.env.POCHI_SITE_VERSION || latestTag(git("tag", "--list", "v*").split("\n"));
if (!tag) {
  console.error("vX.Y.Z の形のタグがありません。git fetch --tags でタグを取ってください");
  process.exit(1);
}
try {
  git("rev-parse", "--verify", "--quiet", `refs/tags/${tag}`);
} catch {
  console.error(`タグ ${tag} がありません`);
  process.exit(1);
}

const names = guideNames(git("ls-tree", "--name-only", tag, "docs/guide/").split("\n"));
const imported = new Set(names);
const outDir = fileURLToPath(new URL("../src/content/docs/guide/", import.meta.url));
rmSync(outDir, { recursive: true, force: true });
mkdirSync(outDir, { recursive: true });

const pages = [];
for (const name of names) {
  const md = git("show", `${tag}:docs/guide/${name}.md`);
  writeFileSync(`${outDir}${name}.md`, toSitePage(md, { name, tag, imported }));
  pages.push({ name, title: splitTitle(md, name).title });
}

const genDir = fileURLToPath(new URL("../src/generated/", import.meta.url));
mkdirSync(genDir, { recursive: true });
writeFileSync(`${genDir}release.json`, `${JSON.stringify({ repo: REPO, tag, pages }, null, 2)}\n`);
console.log(`docs/guide/ を ${tag} から取り込みました: ${names.join(", ")}`);
