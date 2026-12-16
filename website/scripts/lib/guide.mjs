// 公開版のタグにある docs/guide/ を、サイトのページに変える純粋な関数 (docs/decisions/0043)。
// 変えるのは、リンクと版を固定する機械的な部分と frontmatter だけで、本文は書き換えない。

export const REPO = "shinyaoguri/pochi";
const GH = `https://github.com/${REPO}`;

// 取り込まないページ (開発者の実機確認で、使う人向けではない)
export const EXCLUDED = new Set(["real-machine-check"]);

// サイドバーの並び。載っていないページは後ろに名前順で並ぶ
export const ORDER = ["install", "update", "using-runners", "display-app", "lan-view", "doctor", "maintenance"];

const SEMVER = /^v(\d+)\.(\d+)\.(\d+)$/;

// latestTag は、vX.Y.Z の形のタグのうち最も新しいものを返す (無ければ null)。
// 版の正本はタグで、公開と同時に作られ打ち直さない (docs/decisions/0031) ので、最も新しいタグ = 公開中の最新版。
export function latestTag(tags) {
  let best = null;
  let bestKey = null;
  for (const t of tags) {
    const m = SEMVER.exec(t.trim());
    if (!m) continue;
    const key = m.slice(1).map(Number);
    if (!bestKey || compare(key, bestKey) > 0) {
      best = t.trim();
      bestKey = key;
    }
  }
  return best;
}

function compare(a, b) {
  for (let i = 0; i < 3; i++) if (a[i] !== b[i]) return a[i] - b[i];
  return 0;
}

// pinURLs は、この版を指すように、リポジトリの「最新」や main を指す URL を版に固定する。コードブロックの中にも効かせる。
export function pinURLs(text, tag) {
  return text
    .replaceAll(`${GH}/releases/latest/download/`, `${GH}/releases/download/${tag}/`)
    .replace(new RegExp(`${escape(GH)}/releases/latest(?![\\w/-])`, "g"), `${GH}/releases/tag/${tag}`)
    .replace(new RegExp(`${escape(GH)}/(blob|tree)/main/`, "g"), `${GH}/$1/${tag}/`)
    .replaceAll(`https://raw.githubusercontent.com/${REPO}/main/`, `https://raw.githubusercontent.com/${REPO}/${tag}/`);
}

function escape(s) {
  return s.replace(/[.*+?^${}()|[\]\\]/g, "\\$&");
}

// resolveLink は、docs/guide/<from>.md に書かれた相対リンクの行き先を返す。
// 取り込んだガイドならサイトの中の相対パス、それ以外はその版のタグの GitHub のページ (画像は raw)。
export function resolveLink(target, { tag, imported, image = false }) {
  if (/^[a-z][a-z0-9+.-]*:/i.test(target) || target.startsWith("#") || target.startsWith("/")) return target;
  const hashAt = target.indexOf("#");
  const path = hashAt >= 0 ? target.slice(0, hashAt) : target;
  const hash = hashAt >= 0 ? target.slice(hashAt) : "";
  const resolved = normalize(`docs/guide/${path}`);
  if (resolved === null) return target;
  const m = /^docs\/guide\/([a-z0-9-]+)\.md$/.exec(resolved);
  if (m && imported.has(m[1]) && !image) return `../${m[1]}/${hash}`;
  if (image) return `https://raw.githubusercontent.com/${REPO}/${tag}/${resolved}`;
  return `${GH}/blob/${tag}/${resolved}${hash}`;
}

// normalize は a/b/../c を a/c にする。リポジトリの外へ出るものは null。
function normalize(p) {
  const out = [];
  for (const seg of p.split("/")) {
    if (seg === "" || seg === ".") continue;
    if (seg === "..") {
      if (out.length === 0) return null;
      out.pop();
    } else out.push(seg);
  }
  return out.join("/");
}

// rewriteLinks は、コードブロックの外にある Markdown のリンク ([文](先)・![文](先)・[名前]: 先) の行き先を変える。
export function rewriteLinks(md, opts) {
  return mapOutsideCode(md, (text) =>
    text
      .replace(/(!?)\[((?:[^\]\\]|\\.)*)\]\(([^)\s]+)(\s+"[^"]*")?\)/g, (all, bang, label, target, title) =>
        `${bang}[${label}](${resolveLink(target, { ...opts, image: bang === "!" })}${title ?? ""})`)
      .replace(/^(\s{0,3}\[[^\]]+\]:\s*)(\S+)/gm, (all, head, target) => head + resolveLink(target, opts)),
  );
}

// mapOutsideCode は、フェンスのコードブロックとインラインコードを除いた部分にだけ fn を当てる。
function mapOutsideCode(md, fn) {
  const lines = md.split("\n");
  const out = [];
  let fence = null;
  let buf = [];
  const flush = () => {
    if (buf.length) out.push(fn(buf.join("\n").replace(/`[^`\n]*`/g, (c) => `\u0000${encodeURIComponent(c)}\u0000`)).replace(/\u0000([^\u0000]*)\u0000/g, (_, c) => decodeURIComponent(c)));
    buf = [];
  };
  for (const line of lines) {
    const m = /^\s*(`{3,}|~{3,})/.exec(line);
    if (fence) {
      out.push(line);
      if (m && m[1][0] === fence[0] && m[1].length >= fence.length) fence = null;
    } else if (m) {
      flush();
      fence = m[1];
      out.push(line);
    } else buf.push(line);
  }
  flush();
  return out.join("\n");
}

// splitTitle は、先頭の H1 を title として取り出し、本文から外す。
export function splitTitle(md, fallback) {
  const m = /^\s*#\s+(.+?)\s*#*\s*$/m.exec(md);
  if (!m || md.slice(0, m.index).trim() !== "") return { title: fallback, body: md };
  return { title: m[1], body: md.slice(m.index + m[0].length).replace(/^\n+/, "") };
}

// toSitePage は、ガイド 1 ページ分の Markdown を、サイトの Markdown (frontmatter・版の注記つき) にする。
export function toSitePage(md, { name, tag, imported }) {
  const { title, body } = splitTitle(md, name);
  const order = ORDER.indexOf(name);
  const source = `${GH}/blob/${tag}/docs/guide/${name}.md`;
  const front = [
    "---",
    `title: ${JSON.stringify(title)}`,
    `sidebar:`,
    `  order: ${order >= 0 ? order + 1 : ORDER.length + 1}`,
    "---",
    "",
    `:::note[pochi ${tag} の手順]`,
    `このページは、公開中の最新版 ${tag} のタグにある [docs/guide/${name}.md](${source}) をそのまま載せたものです。`,
    `配布物の URL は ${tag} に固定してあります。`,
    ":::",
    "",
    "",
  ].join("\n");
  return front + pinURLs(rewriteLinks(body, { tag, imported }), tag);
}

// guideNames は、タグの docs/guide/ のファイル一覧から、取り込むページの名前を返す。
export function guideNames(files) {
  return files
    .map((f) => /^docs\/guide\/([a-z0-9-]+)\.md$/.exec(f)?.[1])
    .filter((n) => n && !EXCLUDED.has(n));
}
