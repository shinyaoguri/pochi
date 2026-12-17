// ビルドしたサイト (dist/) の検査 (docs/decisions/0043)。DOM も網も触らない純粋な関数で、入出力は check-site.mjs が持つ。

import { REPO } from "./guide.mjs";
import { demoCSP } from "./demo.mjs";

const ORIGIN = "https://site.invalid";
const GH = `https://github.com/${REPO}`;

// collectRefs は、HTML の href・src の値を返す (実体参照は戻す)。
export function collectRefs(html) {
  const refs = [];
  for (const m of html.matchAll(/\s(href|src)\s*=\s*("([^"]*)"|'([^']*)')/gi)) {
    refs.push(unescapeHTML(m[3] ?? m[4]));
  }
  return refs;
}

// collectIds は、HTML の id の集合を返す。
export function collectIds(html) {
  return new Set([...html.matchAll(/\sid\s*=\s*"([^"]*)"/gi)].map((m) => unescapeHTML(m[1])));
}

function unescapeHTML(s) {
  return s.replace(/&amp;/g, "&").replace(/&quot;/g, '"').replace(/&#39;/g, "'").replace(/&lt;/g, "<").replace(/&gt;/g, ">");
}

// pageURL は、dist の中のファイルのパス (guide/install/index.html) を、配る URL のパス (/pochi/guide/install/) にする。
export function pageURL(file, base) {
  return base + file.replace(/(^|\/)index\.html$/, "$1");
}

// checkLinks は、内部リンク (同じオリジンへの href・src) がすべて base の下にあり、dist のファイルに解決し、
// ページ内の位置 (#…) とデモの筋書き (?mock=…) もあることを確かめる。pages は dist の中のパス → HTML、files は全ファイルの集合。
export function checkLinks({ pages, files, base }) {
  const errors = [];
  const idsCache = new Map();
  const ids = (file) => {
    if (!idsCache.has(file)) idsCache.set(file, collectIds(pages.get(file) ?? ""));
    return idsCache.get(file);
  };
  for (const [file, html] of pages) {
    const from = new URL(pageURL(file, base), ORIGIN);
    for (const ref of collectRefs(html)) {
      if (ref === "" || /^(mailto|tel|data|javascript):/i.test(ref)) continue;
      let url;
      try {
        url = new URL(ref, from);
      } catch {
        errors.push(`${file}: 読めない URL ${ref}`);
        continue;
      }
      if (url.origin !== ORIGIN) continue;
      const path = decodeURIComponent(url.pathname);
      if (!path.startsWith(base)) {
        errors.push(`${file}: base (${base}) の外を指している ${ref}`);
        continue;
      }
      let target = path.slice(base.length);
      if (target === "" || target.endsWith("/")) target += "index.html";
      if (!files.has(target)) {
        errors.push(`${file}: 行き先が無い ${ref}`);
        continue;
      }
      const hash = decodeURIComponent(url.hash.slice(1));
      if (hash && target.endsWith(".html") && !ids(target).has(hash)) {
        errors.push(`${file}: ${target} にページ内の位置 #${hash} が無い (${ref})`);
      }
      const mock = url.searchParams.get("mock");
      if (mock !== null && target === "renderer/index.html" && !files.has(`renderer/dev/scenarios/${mock}.json`)) {
        errors.push(`${file}: デモの筋書き ${mock} が無い (${ref})`);
      }
    }
  }
  return errors;
}

// 公開中の版でない手順を指してしまう URL。どれもサイトに出てはいけない
const FORBIDDEN = [
  [`${GH}/releases/latest`, "版を固定していない配布物・リリースへのリンク"],
  [`${GH}/blob/main/docs/guide`, "main の (未リリースかもしれない) ガイドへのリンク"],
  [`${GH}/tree/main/docs/guide`, "main の (未リリースかもしれない) ガイドへのリンク"],
  [`https://raw.githubusercontent.com/${REPO}/main/`, "main のファイルの直リンク"],
];

// checkRelease は、サイトが案内する配布物が公開中の最新版のものであることを確かめる。
// tag はサイトが取り込んだ版、latest は GitHub の最新のリリースの版、assets はそのリリースの配布物の名前。
export function checkRelease({ pages, tag, latest, assets }) {
  const errors = [];
  if (tag !== latest) errors.push(`サイトの版 ${tag} が、公開中の最新版 ${latest} と違う`);
  const names = new Set(assets);
  const download = new RegExp(`${GH.replace(/[.]/g, "\\.")}/releases/download/([^/"'\\s<>]+)/([^"'\\s<>)?#]+)`, "g");
  let found = 0;
  for (const [file, html] of pages) {
    for (const [pattern, why] of FORBIDDEN) {
      if (html.includes(pattern)) errors.push(`${file}: ${why} (${pattern})`);
    }
    for (const m of html.matchAll(download)) {
      found++;
      if (m[1] !== latest) errors.push(`${file}: ${m[1]} の配布物を案内している (公開中は ${latest}): ${m[2]}`);
      else if (!names.has(m[2])) errors.push(`${file}: ${latest} のリリースに無い配布物を案内している: ${m[2]}`);
    }
  }
  if (found === 0) errors.push("配布物の URL が 1 つも無い (導入手順を確認してください)");
  return errors;
}

// checkDemo は、デモの入口が、同じオリジンにしか通信できない CSP を持つことを確かめる。
export function checkDemo(html) {
  if (html === undefined) return ["デモ (renderer/index.html) が無い"];
  const csp = demoCSP(html);
  if (!csp) return ["デモに CSP が無い"];
  const directives = new Map(csp.split(";").map((d) => d.trim().split(/\s+/)).map(([k, ...v]) => [k, v]));
  const connect = directives.get("connect-src") ?? directives.get("default-src");
  if (!connect || connect.length !== 1 || connect[0] !== "'self'") {
    return [`デモの CSP の connect-src が 'self' だけでない: ${csp}`];
  }
  return [];
}

// 旧 URL は転送専用。トップから直接、公開タグに実在するガイドだけを案内する。
export function checkNavigation(pages, base, { tag, guides }) {
  const errors = [];
  const home = pages.get("index.html") ?? "";
  const links = new Set(collectRefs(home));
  const directory = `${GH}/tree/${tag}/docs/guide`;
  const guide = (name) => `${GH}/blob/${tag}/docs/guide/${name}.md`;
  const allowed = new Set([directory, ...guides.map(guide)]);
  for (const dest of ["#demo", "#install", directory, guide("install")]) {
    if (!links.has(dest)) errors.push(`index.html: ${dest} への入口が無い`);
  }
  for (const ref of links) {
    if (!URL.canParse(ref, ORIGIN + base)) continue; // 不正な URL は checkLinks が報告する
    const url = new URL(ref, ORIGIN + base);
    if (url.origin === ORIGIN && ["start", "demo", "guide"].includes(url.pathname.slice(base.length).split("/")[0])) {
      errors.push(`index.html: 旧 URL を指している ${ref}`);
    }
    if (ref.startsWith(GH + "/") && ref.includes("/docs/guide") && !allowed.has(ref)) {
      errors.push(`index.html: 公開版のガイドに無い ${ref}`);
    }
  }
  if (![...home.matchAll(/<iframe\b[^>]*>/gi)].some(([frame]) =>
    collectRefs(frame).some((url) => url.startsWith(base + "renderer/index.html?mock=")))) {
    errors.push("index.html: デモの iframe が無い");
  }
  const redirects = new Map([["start", base + "#install"], ["demo", base + "#demo"]]);
  for (const name of guides) redirects.set("guide/" + name, guide(name));
  for (const [path, target] of redirects) {
    const file = path + "/index.html";
    const html = pages.get(file) ?? "";
    if (!html.includes(`content="0;url=${target}"`) || !collectRefs(html).includes(target)) {
      errors.push(`${file}: ${target} への転送が無い`);
    }
  }
  return errors;
}
