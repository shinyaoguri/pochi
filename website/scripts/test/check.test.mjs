import { test } from "node:test";
import assert from "node:assert/strict";
import { checkDemo, checkLinks, checkNavigation, checkRelease, collectRefs, pageURL } from "../lib/check.mjs";
import { DEMO_CSP, injectCSP } from "../lib/demo.mjs";

const GH = "https://github.com/shinyaoguri/pochi";
const base = "/pochi/";

function site(pages, extra = []) {
  const map = new Map(Object.entries(pages));
  return { pages: map, files: new Set([...map.keys(), ...extra]), base };
}

test("ページのパスを配る URL にする", () => {
  assert.equal(pageURL("index.html", base), "/pochi/");
  assert.equal(pageURL("guide/install/index.html", base), "/pochi/guide/install/");
  assert.equal(pageURL("404.html", base), "/pochi/404.html");
});

test("href と src を集め、実体参照を戻す", () => {
  assert.deepEqual(collectRefs(`<a href="/a?x=1&amp;y=2">a</a><img src='b.png'><link rel="icon" href="/c.svg">`), ["/a?x=1&y=2", "b.png", "/c.svg"]);
});

test("サブパスの下で解決する内部リンクは通す", () => {
  const s = site({
    "index.html": `<a href="/pochi/start/">はじめる</a><a href="start/#前提">相対</a><img src="/pochi/_astro/a.png"><a href="https://github.com/x">外</a><a href="#_top">上</a><span id="_top"></span>`,
    "start/index.html": `<h2 id="前提">前提</h2><a href="../guide/install/#%E5%89%8D%E6%8F%90">導入</a><iframe src="/pochi/renderer/index.html?mock=idle"></iframe>`,
    "guide/install/index.html": `<h2 id="前提">前提</h2>`,
  }, ["_astro/a.png", "renderer/index.html", "renderer/dev/scenarios/idle.json"]);
  assert.deepEqual(checkLinks(s), []);
});

test("base の外・行き先の無いファイル・無い位置・無い筋書きを見つける", () => {
  const s = site({
    "index.html": `<a href="/start/">base 無し</a><img src="/pochi/missing.png"><a href="/pochi/guide/#無い"></a><iframe src="/pochi/renderer/index.html?mock=nope"></iframe>`,
    "guide/index.html": `<h2 id="ある"></h2>`,
  }, ["renderer/index.html"]);
  const errors = checkLinks(s);
  assert.equal(errors.length, 4, errors.join("\n"));
  assert.match(errors[0], /base \(\/pochi\/\) の外/);
  assert.match(errors[1], /行き先が無い \/pochi\/missing\.png/);
  assert.match(errors[2], /#無い/);
  assert.match(errors[3], /筋書き nope/);
});

const latest = { tag: "v0.2.1", latest: "v0.2.1", assets: ["pochi-macos-universal.tar.gz", "SHA256SUMS"] };

test("公開中の最新版の配布物だけを案内していれば通す", () => {
  const pages = new Map([["guide/install/index.html", `curl -fLO ${GH}/releases/download/v0.2.1/pochi-macos-universal.tar.gz ${GH}/releases/download/v0.2.1/SHA256SUMS <a href="${GH}/releases/tag/v0.2.1">`]]);
  assert.deepEqual(checkRelease({ pages, ...latest }), []);
});

test("版の食い違い・リリースに無い配布物・「最新」や main を指すリンクを見つける", () => {
  const pages = new Map([["guide/install/index.html", [
    `${GH}/releases/download/v0.2.0/pochi-macos-universal.tar.gz`,
    `${GH}/releases/download/v0.2.1/pochi-macos-arm64.tar.gz`,
    `${GH}/releases/latest/download/setup.sh`,
    `${GH}/blob/main/docs/guide/install.md`,
  ].join(" ")]]);
  const errors = checkRelease({ pages, ...latest, tag: "v0.2.0" });
  assert.equal(errors.length, 5, errors.join("\n"));
  assert.match(errors[0], /v0\.2\.0 が、公開中の最新版 v0\.2\.1 と違う/);
  assert.match(errors.join("\n"), /版を固定していない/);
  assert.match(errors.join("\n"), /main の/);
  assert.match(errors.join("\n"), /v0\.2\.0 の配布物を案内している/);
  assert.match(errors.join("\n"), /リリースに無い配布物を案内している: pochi-macos-arm64\.tar\.gz/);
});

test("配布物の URL が 1 つも無ければ落とす", () => {
  assert.match(checkRelease({ pages: new Map([["index.html", "<p></p>"]]), ...latest })[0], /1 つも無い/);
});

test("デモの入口に、同じオリジンにしか通信させない CSP を足す", () => {
  const html = `<!doctype html>\n<html>\n<head>\n  <meta charset="utf-8">\n  <title>pochi</title>\n</head></html>`;
  const out = injectCSP(html);
  assert.ok(out.includes(`<meta charset="utf-8">\n  <meta http-equiv="Content-Security-Policy" content="${DEMO_CSP}">`));
  assert.equal(injectCSP(out), out, "2 回足しても 1 つ");
  assert.deepEqual(checkDemo(out), []);
});

test("CSP が無い・外へ通信できるデモを落とす", () => {
  assert.match(checkDemo("<head></head>")[0], /CSP が無い/);
  assert.match(checkDemo(undefined)[0], /デモ/);
  const loose = `<meta http-equiv="Content-Security-Policy" content="default-src 'self'; connect-src 'self' http://127.0.0.1:27624">`;
  assert.match(checkDemo(loose)[0], /connect-src/);
  const none = `<meta http-equiv="Content-Security-Policy" content="img-src 'self'">`;
  assert.match(checkDemo(none)[0], /connect-src/, "connect-src も default-src も無ければどこへでも通信できる");
});

test("トップのデモ・導入・公開版ガイドと旧 URL の転送先を確かめる", () => {
  const release = { tag: "v1.0.0", guides: ["install"] };
  const docs = GH + "/tree/v1.0.0/docs/guide";
  const install = GH + "/blob/v1.0.0/docs/guide/install.md";
  const home = `<a href="#demo"></a><a href="#install"></a><a href="${docs}"></a><a href="${install}"></a>
    <iframe src="/pochi/renderer/index.html?mock=working"></iframe>`;
  const redirect = (to) => `<meta http-equiv="refresh" content="0;url=${to}"><a href="${to}">移動</a>`;
  const pages = new Map([
    ["index.html", home],
    ["demo/index.html", redirect(base + "#demo")],
    ["start/index.html", redirect(base + "#install")],
    ["guide/install/index.html", redirect(install)],
  ]);
  assert.deepEqual(checkNavigation(pages, base, release), []);
  pages.delete("demo/index.html");
  pages.set("start/index.html", redirect(base + "#demo"));
  pages.set("index.html", home.replace("iframe", "img") + `<a href="${install.replace("install.md", "absent.md")}"></a>
    <a href="${install.replace("v1.0.0", "main")}"></a><a href="/pochi/start/"></a>`);
  const errors = checkNavigation(pages, base, release).join("\n");
  for (const term of ["demo/index", "start/index", "iframe", "absent.md", "main", "/pochi/start/"]) assert.ok(errors.includes(term), term);
});
