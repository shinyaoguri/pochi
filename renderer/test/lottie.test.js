// lottie プラグイン (renderer/plugins/lottie/) の、DOM に触らない部分と、同梱したライブラリの確かめ。
// 描画そのもの (lottie-web) はブラウザでだけ動くので、ここでは mount が描く前に止める誤りまでを見る。

import { test } from "node:test";
import assert from "node:assert/strict";
import { createHash } from "node:crypto";
import { readFileSync } from "node:fs";
import { registry } from "../plugins/registry.js";
import {
  inspectLottie, markerName, readParams, resolveAnimations, segmentOf, SegmentPlayer,
} from "../plugins/lottie/params.js";
import { normalizeDisplay, validateCharacter } from "../runtime/packs.js";

const read = (path) => readFileSync(new URL(path, import.meta.url));
const readJSON = (path) => JSON.parse(read(path));

// 小さな Lottie (形は問わない)。区間は 0〜60、マーカーは idle (0〜30)・wave (30〜60)
function lottie(extra = {}) {
  return {
    v: "5.7.4", fr: 30, ip: 0, op: 60, w: 100, h: 80, layers: [],
    markers: [{ tm: 0, cm: "idle", dr: 30 }, { tm: 30, cm: '{"name":"wave"}', dr: 30 }],
    ...extra,
  };
}

test("readParams は既定を埋め、状態ごとに配列にそろえ、読むファイルを重ねずに返す", () => {
  const p = readParams({
    animations: {
      idle: [{ file: "a.json", marker: "idle", weight: 3 }, { file: "a.json", marker: "wave", loop: false }],
      working: { file: "dir/b.json", speedBy: { metric: "cpu", range: [0.5, 2] } },
    },
    character: "blob",
    when: { state: ["idle"] },
  });
  assert.equal(p.animations.idle.length, 2);
  assert.equal(p.animations.working.length, 1);
  assert.deepEqual(p.files, ["a.json", "dir/b.json"]);
  assert.equal(p.scale, 1);
  assert.deepEqual(p.anchor, { x: 0.5, y: 1 });
});

test("readParams は読めない with を、場所を添えて例外にする", () => {
  const cases = [
    [{}, "with.animations: 状態ごとのアニメーションを 1 つ以上書きます"],
    [{ animations: {} }, "with.animations: 状態ごとのアニメーションを 1 つ以上書きます"],
    [{ animations: { sleeping: { file: "a.json" } } }, "with.animations.sleeping: 状態の語彙にありません"],
    [{ animations: { idle: [] } }, "with.animations.idle: 空の配列は書けません"],
    [{ animations: { idle: "a.json" } }, 'with.animations.idle: { "file": ... } のオブジェクトで書きます'],
    [{ animations: { idle: { file: "../a.json" } } }, "with.animations.idle.file: キャラクターパックの中の .json のファイル名を書きます"],
    [{ animations: { idle: { file: "https://example.com/a.json" } } }, "with.animations.idle.file: キャラクターパックの中の .json のファイル名を書きます"],
    [{ animations: { idle: { file: "a.png" } } }, "with.animations.idle.file: キャラクターパックの中の .json のファイル名を書きます"],
    [{ animations: { idle: [{ file: "a.json", marker: "" }] } }, "with.animations.idle[0].marker: マーカーの名前を文字列で書きます"],
    [{ animations: { idle: { file: "a.json", weight: 0 } } }, "with.animations.idle.weight: 正の数です"],
    [{ animations: { idle: { file: "a.json", loop: "no" } } }, "with.animations.idle.loop: true か false です"],
    [{ animations: { idle: { file: "a.json", speedBy: { metric: "gpu", range: [0, 1] } } } }, "with.animations.idle.speedBy.metric: cpu / mem / jobs のどれかです"],
    [{ animations: { idle: { file: "a.json", speedBy: { metric: "cpu", range: [1] } } } }, "with.animations.idle.speedBy.range: 0 以上の数を 2 つ並べます"],
    [{ animations: { idle: { file: "a.json", lopp: false } } }, "with.animations.idle.lopp: 知らないキーです"],
    [{ animations: { idle: { file: "a.json" } }, size: 2 }, "with.size: 知らないキーです"],
    [{ animations: { idle: { file: "a.json" } }, scale: 0 }, "with.scale: 正の数で書きます"],
    [{ animations: { idle: { file: "a.json" } }, anchor: { x: 0.5 } }, 'with.anchor: { "x": 数, "y": 数 } で書きます'],
  ];
  for (const [p, want] of cases) {
    assert.throws(() => readParams(p), (err) => err.message.split("\n").includes(want), JSON.stringify(p));
  }
});

test("inspectLottie は描ける形の JSON を通す", () => {
  assert.deepEqual(inspectLottie(lottie(), "a.json"), []);
  // 分割した位置の x 成分はオブジェクトなので、式ではない
  const split = lottie({ layers: [{ ks: { p: { s: true, x: { a: 0, k: 10 }, y: { a: 0, k: 20 } } } }] });
  assert.deepEqual(inspectLottie(split, "a.json"), []);
  const embedded = lottie({ assets: [{ id: "img", w: 1, h: 1, e: 1, u: "", p: "data:image/png;base64,iVBORw0KGgo=" }, { id: "comp", layers: [] }] });
  assert.deepEqual(inspectLottie(embedded, "a.json"), []);
  assert.deepEqual(inspectLottie(lottie({ fonts: { list: [{ fFamily: "Hiragino", fPath: "" }] } }), "a.json"), []);
});

test("inspectLottie は構造の誤り・式・外へ取りにいく素材とフォントを誤りにする", () => {
  const cases = [
    [[], "a.json: Lottie の JSON (オブジェクト) ではありません"],
    [lottie({ fr: 0 }), "a.json: fr: 正の数 (1 秒あたりのフレーム数) が要ります"],
    [lottie({ op: 0 }), "a.json: ip・op: ip < op の数が要ります"],
    [lottie({ w: -1 }), "a.json: w: 正の数 (合成の大きさ) が要ります"],
    [lottie({ layers: undefined }), "a.json: layers: 配列が要ります"],
    [lottie({ layers: [{ ks: { r: { a: 0, k: 0, x: "time * 360" } } }] }), "a.json: layers[0].ks.r.x: 式 (expressions) は使えません"],
    [lottie({ assets: [{ id: "img", u: "images/", p: "img_0.png", e: 0 }] }), "a.json: assets[0]: 素材は PNG・JPEG・WebP の画像をファイルに埋め込みます (外のファイルや URL は読みません)"],
    [lottie({ assets: [{ id: "img", u: "", p: "https://example.com/a.png", e: 1 }] }), "a.json: assets[0]: 素材は PNG・JPEG・WebP の画像をファイルに埋め込みます (外のファイルや URL は読みません)"],
    [lottie({ assets: [{ id: "snd", p: "data:audio/mp3;base64,AAAA", e: 1 }] }), "a.json: assets[0]: 素材は PNG・JPEG・WebP の画像をファイルに埋め込みます (外のファイルや URL は読みません)"],
    [lottie({ fonts: { list: [{ fFamily: "X", fOrigin: "g", fPath: "https://fonts.example.com/x.css" }] } }), "a.json: fonts.list[0].fPath: フォントのファイルは読みません (fPath を空にし、文字はグリフ (chars) で書き出します)"],
  ];
  for (const [json, want] of cases) {
    assert.ok(inspectLottie(json, "a.json").includes(want), `${want}\n${inspectLottie(json, "a.json").join("\n")}`);
  }
});

test("inspectLottie は式を何百か所書いても、並べるのは 20 件まで", () => {
  const layers = Array.from({ length: 300 }, () => ({ ks: { o: { a: 0, k: 100, x: "value" } } }));
  assert.equal(inspectLottie(lottie({ layers }), "a.json").length, 20);
});

test("markerName と segmentOf は、lottie-web と同じくマーカーの名前を読み、区間を返す", () => {
  assert.equal(markerName("idle"), "idle");
  assert.equal(markerName('{"name":"wave"}'), "wave");
  assert.equal(markerName("[1]"), "[1]");
  const json = lottie();
  assert.deepEqual(segmentOf(json, undefined), { start: 0, end: 60 });
  assert.deepEqual(segmentOf(json, "idle"), { start: 0, end: 30 });
  assert.deepEqual(segmentOf(json, "wave"), { start: 30, end: 60 });
  assert.equal(segmentOf(json, "jump"), null);
  // 合成からはみ出す区間は描けない
  assert.equal(segmentOf(lottie({ markers: [{ tm: 50, cm: "late", dr: 30 }] }), "late"), null);
});

test("resolveAnimations は区間と速さを添え、無いマーカーを例外にする", () => {
  const docs = new Map([["a.json", lottie()]]);
  const p = readParams({ animations: { idle: [{ file: "a.json", marker: "wave", loop: false }], working: { file: "a.json" } } });
  const by = resolveAnimations(p.animations, docs);
  assert.deepEqual(by.idle[0].seg, { start: 30, end: 60 });
  assert.equal(by.idle[0].loop, false);
  assert.equal(by.working[0].loop, true);
  assert.equal(by.working[0].fr, 30);
  const bad = readParams({ animations: { idle: { file: "a.json", marker: "jump" } } });
  assert.throws(() => resolveAnimations(bad.animations, docs), /a\.json: マーカー jump が無いか/);
});

test("SegmentPlayer は区間の中を fr と速さで進め、繰り返すか最後で止まる", () => {
  const loop = new SegmentPlayer({ start: 30, end: 60 }, 30);
  assert.equal(loop.frame, 30);
  loop.step(0.5);
  assert.equal(loop.frame, 45);
  loop.step(0.5, 2); // 30 フレーム進んで 1 周
  assert.equal(loop.frame, 45);
  assert.equal(loop.cycles, 1);
  loop.step(1, 0); // 速さ 0 は止まる
  assert.equal(loop.frame, 45);

  const once = new SegmentPlayer({ start: 0, end: 30 }, 30, { loop: false });
  once.step(0.9);
  assert.equal(once.frame, 27);
  assert.equal(once.done, false);
  once.step(5);
  assert.equal(once.done, true);
  assert.equal(once.cycles, 1);
  assert.equal(once.frame, 29);
});

test("mount は、with・ファイル・JSON の誤りを、描く前に例外にする", async (t) => {
  const files = {
    "/blob/ok.json": lottie(),
    "/blob/expr.json": lottie({ layers: [{ ks: { r: { a: 0, k: 0, x: "wiggle(1, 2)" } } }] }),
  };
  const before = globalThis.fetch;
  globalThis.fetch = async (url) => {
    const json = files[url];
    return { ok: json !== undefined, status: json ? 200 : 404, json: async () => json };
  };
  t.after(() => { globalThis.fetch = before; });
  const { default: plugin } = await registry.lottie();
  const ctx = (params) => ({ params, character: { name: "blob", url: (p) => `/blob/${p}` } });
  await assert.rejects(plugin.mount(null, ctx({ animations: { idle: { file: "ok.json", lopp: 1 } } })), /with\.animations\.idle\.lopp: 知らないキーです/);
  await assert.rejects(plugin.mount(null, ctx({ animations: { idle: { file: "missing.json" } } })), /missing\.json: キャラクターパック blob にありません/);
  await assert.rejects(plugin.mount(null, ctx({ animations: { idle: { file: "expr.json" } } })), /expr\.json: layers\[0\]\.ks\.r\.x: 式 \(expressions\) は使えません/);
  await assert.rejects(plugin.mount(null, ctx({ animations: { idle: { file: "ok.json", marker: "jump" } } })), /ok\.json: マーカー jump が無いか/);
  await assert.rejects(plugin.mount(null, { params: { animations: { idle: { file: "ok.json" } } }, character: null }), /キャラクターパックがありません/);
});

test("試し書き用の display/ (dev/displays/lottie) は、ホストの検査とプラグインの検査を通る", () => {
  const base = "../dev/displays/lottie/";
  const { errors, display } = normalizeDisplay(readJSON(`${base}display.json`));
  assert.deepEqual(errors, []);
  assert.deepEqual(validateCharacter(readJSON(`${base}characters/blob/character.json`)), []);
  const layer = display.layers.find((l) => l.use === "lottie");
  const p = readParams(layer.with);
  const docs = new Map(p.files.map((f) => [f, readJSON(`${base}characters/blob/${f}`)]));
  for (const [f, json] of docs) assert.deepEqual(inspectLottie(json, f), []);
  resolveAnimations(p.animations, docs);
});

// 同梱した lottie-web は手で直さない。取り直すときは VENDOR.md の手順で、ここの値も一緒に変える
test("同梱した lottie-web は記録どおりで、式を評価するコード (eval・new Function) を含まない", () => {
  const src = read("../plugins/lottie/vendor/lottie_light.js");
  const vendor = read("../plugins/lottie/vendor/VENDOR.md").toString();
  const sha = createHash("sha256").update(src).digest("hex");
  assert.ok(vendor.includes(sha), `VENDOR.md に sha256 ${sha} がありません`);
  const text = src.toString();
  assert.doesNotMatch(text, /\beval\s*\(/);
  assert.doesNotMatch(text, /new\s+Function\s*\(/);
  assert.doesNotMatch(text, /\bimport\s*\(/); // ほかのコードを読み込まない
});
