// 公開タグからガイドのファイル名と導入の 1 行だけを読む。本文は GitHub に置く。
// 版は GitHub の公開中の最新版 (releases/latest)。先行版 (docs/decisions/0333) もタグは付くので、最も新しいタグからは決めない。
// 網の無い手元では CHECK_OFFLINE=1 で、最も新しい vX.Y.Z のタグを使う。POCHI_SITE_VERSION=v0.5.0 の形で上書きできる (CI の検査で落ちることを確かめるときなど)。
// タグはローカルの git から読む。CI では actions/checkout に fetch-tags を付ける。

import { execFileSync } from "node:child_process";
import { mkdirSync, writeFileSync } from "node:fs";
import { fileURLToPath } from "node:url";
import { guideNames, latestTag, publishedTag, REPO, setupCommand } from "./lib/guide.mjs";

// パスはリポジトリの根から数える (ls-tree は作業ディレクトリからの相対で読むため)
const root = fileURLToPath(new URL("../..", import.meta.url));
const git = (...args) => execFileSync("git", args, { cwd: root, encoding: "utf8", maxBuffer: 64 << 20 });

const tag =
  process.env.POCHI_SITE_VERSION ||
  (process.env.CHECK_OFFLINE === "1" ? latestTag(git("tag", "--list", "v*").split("\n")) : await publishedTag());
if (!tag || latestTag([tag]) !== tag) {
  console.error("vX.Y.Z の形のタグがありません。git fetch --tags でタグを取ってください");
  process.exit(1);
}
try {
  git("rev-parse", "--verify", "--quiet", `refs/tags/${tag}`);
} catch {
  console.error(`タグ ${tag} がありません`);
  process.exit(1);
}

const guides = guideNames(git("ls-tree", "--name-only", tag, "docs/guide/").split("\n"));
const command = setupCommand(git("show", `${tag}:docs/guide/install.md`), tag);

const genDir = fileURLToPath(new URL("../src/generated/", import.meta.url));
mkdirSync(genDir, { recursive: true });
writeFileSync(`${genDir}release.json`, `${JSON.stringify({ repo: REPO, tag, guides, command }, null, 2)}\n`);
