// ビルドしたサイト (dist/) を検査する (docs/decisions/0043)。npm run build のあとに npm run check で動かす。
//
// - 内部リンク: サブパス (base) の下で、画像・デモ・ガイドが開けること
// - 版: 案内する配布物が、GitHub の公開中の最新版のリリースにあること。main や「最新」を指すリンクが無いこと
// - デモ: モックだけで動き、閲覧者のエージェントや GitHub API へ通信できないこと
//
// 公開中の最新版は GitHub API で調べる (GITHUB_TOKEN があれば使う)。網の無い手元では CHECK_OFFLINE=1 で版の照合を飛ばせる (CI では飛ばさない)。

import { readdirSync, readFileSync } from "node:fs";
import { join, relative, sep } from "node:path";
import { fileURLToPath } from "node:url";
import { checkDemo, checkLinks, checkNavigation, checkRelease } from "./lib/check.mjs";
import { REPO } from "./lib/guide.mjs";

const BASE = "/pochi/"; // astro.config.mjs の base
const dist = fileURLToPath(new URL("../dist/", import.meta.url));
const release = JSON.parse(readFileSync(new URL("../src/generated/release.json", import.meta.url), "utf8"));

const files = new Set();
const pages = new Map();
const walk = (dir) => {
  for (const e of readdirSync(dir, { withFileTypes: true })) {
    const p = join(dir, e.name);
    if (e.isDirectory()) walk(p);
    else {
      const rel = relative(dist, p).split(sep).join("/");
      files.add(rel);
      if (rel.endsWith(".html")) pages.set(rel, readFileSync(p, "utf8"));
    }
  }
};
walk(dist);

const errors = [...checkLinks({ pages, files, base: BASE }), ...checkNavigation(pages, BASE, release), ...checkDemo(pages.get("renderer/index.html"))];

if (process.env.CHECK_OFFLINE === "1") {
  console.warn("CHECK_OFFLINE=1: 公開中の最新版との照合を飛ばします");
} else {
  const headers = { accept: "application/vnd.github+json", "user-agent": "pochi-website-check" };
  if (process.env.GITHUB_TOKEN) headers.authorization = `Bearer ${process.env.GITHUB_TOKEN}`;
  const res = await fetch(`https://api.github.com/repos/${REPO}/releases/latest`, { headers });
  if (!res.ok) {
    console.error(`公開中の最新版を調べられませんでした: HTTP ${res.status}`);
    process.exit(1);
  }
  const latest = await res.json();
  errors.push(...checkRelease({ pages, tag: release.tag, latest: latest.tag_name, assets: latest.assets.map((a) => a.name) }));
}

if (errors.length > 0) {
  console.error(`サイトの検査に ${errors.length} 件引っかかりました:`);
  for (const e of errors) console.error(`  - ${e}`);
  process.exit(1);
}
console.log(`サイトの検査を通りました (${pages.size} ページ・${files.size} ファイル・版 ${release.tag})`);
