import { test } from "node:test";
import assert from "node:assert/strict";
import { guideNames, latestTag, pinURLs, resolveLink, rewriteLinks, splitTitle, toSitePage } from "../lib/guide.mjs";

const GH = "https://github.com/shinyaoguri/pochi";
const imported = new Set(["install", "lan-view", "doctor"]);

test("最も新しい vX.Y.Z のタグを選ぶ (文字列の順ではなく版の順)", () => {
  assert.equal(latestTag(["v0.2.1", "v0.10.0", "v0.9.9", ""]), "v0.10.0");
  assert.equal(latestTag(["v1.0.0-rc.1", "v0.3.0", "nightly", "0.4.0"]), "v0.3.0", "SemVer の正式版の形だけ");
  assert.equal(latestTag([]), null);
});

test("「最新」と main を指す URL を版に固定する (コードブロックの中も)", () => {
  const md = [
    `curl -fLO ${GH}/releases/latest/download/pochi-macos-arm64.tar.gz`,
    `[最新のリリース](${GH}/releases/latest) と [Releases](${GH}/releases)`,
    `[手順](${GH}/blob/main/docs/guide/install.md)`,
    `https://raw.githubusercontent.com/shinyaoguri/pochi/main/scripts/setup.sh`,
  ].join("\n");
  assert.equal(pinURLs(md, "v0.2.1"), [
    `curl -fLO ${GH}/releases/download/v0.2.1/pochi-macos-arm64.tar.gz`,
    `[最新のリリース](${GH}/releases/tag/v0.2.1) と [Releases](${GH}/releases)`,
    `[手順](${GH}/blob/v0.2.1/docs/guide/install.md)`,
    `https://raw.githubusercontent.com/shinyaoguri/pochi/v0.2.1/scripts/setup.sh`,
  ].join("\n"));
  assert.equal(pinURLs("`latest/download` を `download/v0.1.0` に替えます", "v0.2.1"), "`latest/download` を `download/v0.1.0` に替えます", "URL でない文は変えない");
});

test("取り込んだガイドへのリンクはサイトの中、それ以外はその版のタグの GitHub へ", () => {
  const opts = { tag: "v0.2.1", imported };
  assert.equal(resolveLink("lan-view.md", opts), "../lan-view/");
  assert.equal(resolveLink("install.md#更新する", opts), "../install/#更新する");
  assert.equal(resolveLink("./doctor.md", opts), "../doctor/");
  assert.equal(resolveLink("real-machine-check.md", opts), `${GH}/blob/v0.2.1/docs/guide/real-machine-check.md`, "取り込まないページ");
  assert.equal(resolveLink("../decisions/0033-lan-view.md", opts), `${GH}/blob/v0.2.1/docs/decisions/0033-lan-view.md`);
  assert.equal(resolveLink("../design/character-pack.md#レイヤー", opts), `${GH}/blob/v0.2.1/docs/design/character-pack.md#レイヤー`);
  assert.equal(resolveLink("../../README.md", opts), `${GH}/blob/v0.2.1/README.md`);
  assert.equal(resolveLink("img/app.png", { ...opts, image: true }), "https://raw.githubusercontent.com/shinyaoguri/pochi/v0.2.1/docs/guide/img/app.png");
  for (const keep of ["#前提", "https://example.com/a.md", "mailto:a@example.com", "/abs"]) assert.equal(resolveLink(keep, opts), keep);
  assert.equal(resolveLink("../../../outside.md", opts), "../../../outside.md", "リポジトリの外は触らない");
});

test("リンクの書き換えはコードの中に効かせない", () => {
  const md = [
    "[閲覧](lan-view.md) と ![画面](shot.png) と `[x](lan-view.md)`",
    "```markdown",
    "[x](lan-view.md)",
    "```",
    "[ref]: doctor.md",
  ].join("\n");
  assert.equal(rewriteLinks(md, { tag: "v1.0.0", imported }), [
    "[閲覧](../lan-view/) と ![画面](https://raw.githubusercontent.com/shinyaoguri/pochi/v1.0.0/docs/guide/shot.png) と `[x](lan-view.md)`",
    "```markdown",
    "[x](lan-view.md)",
    "```",
    "[ref]: ../doctor/",
  ].join("\n"));
});

test("先頭の H1 を title にして本文から外す", () => {
  assert.deepEqual(splitTitle("# 導入\n\n本文\n## 前提", "x"), { title: "導入", body: "本文\n## 前提" });
  assert.deepEqual(splitTitle("本文だけ\n# 途中の見出し", "x"), { title: "x", body: "本文だけ\n# 途中の見出し" }, "先頭でない H1 は title にしない");
});

test("ページに版の注記と frontmatter を付け、版に固定する", () => {
  const page = toSitePage(`# 導入\n\n[閲覧](lan-view.md)\n\n    curl ${GH}/releases/latest/download/SHA256SUMS\n`, { name: "install", tag: "v0.3.0", imported });
  assert.match(page, /^---\ntitle: "導入"\nsidebar:\n  order: 1\n---\n/);
  assert.match(page, /:::note\[pochi v0\.3\.0 の手順\]/);
  assert.match(page, /\[閲覧\]\(\.\.\/lan-view\/\)/);
  assert.match(page, /releases\/download\/v0\.3\.0\/SHA256SUMS/);
  assert.doesNotMatch(page, /releases\/latest/);
  assert.doesNotMatch(page, /^# 導入/m);
});

test("取り込むページは docs/guide/ 直下の Markdown から、開発者向けを除いたもの", () => {
  assert.deepEqual(guideNames(["docs/guide/install.md", "docs/guide/real-machine-check.md", "docs/guide/img/a.png", "docs/guide/README", ""]), ["install"]);
});
