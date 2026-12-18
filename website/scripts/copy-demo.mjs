// 標準 renderer を、デモとして public/renderer/ へ写す (docs/decisions/0043)。生成物で、コミットしない。
// renderer は単独で動くので中身は変えず、入口の index.html に CSP を足すだけにする:
// デモはモック (?mock=…) で同梱の素材だけを読み、閲覧者の Mac のエージェントや GitHub API へはつながない。
// CSP はそれを、筋書きの名前を間違えたり ?mock を外したりしたときにも保つ。

import { cpSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { fileURLToPath } from "node:url";
import { injectCSP } from "./lib/demo.mjs";

const from = fileURLToPath(new URL("../../renderer/", import.meta.url));
const to = fileURLToPath(new URL("../public/renderer/", import.meta.url));

rmSync(to, { recursive: true, force: true });
// テストと package.json は配らない。エージェントが配る一覧のページ (仲間を並べる。docs/decisions/0064) も、
// デモでは読む先が無いので配らない (中の renderer が使う runtime/source-parent.js は main.js が読むので残す)
cpSync(from, to, {
  recursive: true,
  filter: (src) =>
    !/[\\/]renderer[\\/](test|package\.json|peers\.(html|js|css)|runtime[\\/](peers-page|peers-display|workroom)\.js)$/.test(src) && !src.endsWith(".DS_Store"),
});
writeFileSync(`${to}index.html`, injectCSP(readFileSync(`${from}index.html`, "utf8")));
console.log("renderer をデモとして写しました");
