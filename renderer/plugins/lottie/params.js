// lottie プラグインの、DOM に触らない部分 (with の読み取り・Lottie の JSON の検査・再生の時計)。
// node --test で確かめる (renderer/test/lottie.test.js)。考え方は docs/decisions/0049-lottie-plugin.md。
//
// with と再生の宣言の知らないキーは、読み飛ばさずに誤りにする (renderer.md の「with を読めないときは mount で例外にする」)。
// pochi validate (internal/displaypack) も、with (正本は with.schema.json) と、参照する Lottie の JSON を同じ判定で見る。
// 同じ例 (renderer/test/plugin-cases/) を両方のテストが読むので、ここを変えるときは Go の検査・スキーマ・例を一緒に直す。

import { METRICS } from "../../runtime/conditions.js";
import { isSafePath } from "../../runtime/packs.js";
import { STATES } from "../../runtime/vocab.js";

// with に書けるキー。scene・character・when は全プラグインで共通の意味を持つ (ホストが読む)
const WITH_KEYS = ["animations", "scale", "anchor", "scene", "character", "when"];
const SPEC_KEYS = ["file", "marker", "weight", "loop", "speedBy"];
const DEFAULT_ANCHOR = Object.freeze({ x: 0.5, y: 1 });

// 素材として受け付ける埋め込みの形。外のファイルや URL は読まない
const EMBEDDED_IMAGE_RE = /^data:image\/(png|jpeg|webp);base64,/;
// 誤りを並べる上限 (式が何百か所もあるファイルで、コンソールを埋めない)
const MAX_PROBLEMS = 20;

// readParams は with を読み、読めなければ例外にする (ホストがそのレイヤーを止めてコンソールに出す)。
// 返す animations は、状態ごとに 1 つ以上の宣言の配列。files は読むファイルの名前 (重ならない)。
export function readParams(p) {
  if (!isObject(p)) throw new Error("with: オブジェクトで書きます");
  const errs = [];
  for (const k of Object.keys(p)) {
    if (!WITH_KEYS.includes(k)) errs.push(`with.${k}: 知らないキーです`);
  }
  const animations = {};
  if (!isObject(p.animations) || Object.keys(p.animations).length === 0) {
    errs.push("with.animations: 状態ごとのアニメーションを 1 つ以上書きます");
  } else {
    for (const [state, v] of Object.entries(p.animations)) {
      const where = `with.animations.${state}`;
      if (!STATES.includes(state)) {
        errs.push(`${where}: 状態の語彙にありません`);
        continue;
      }
      const list = Array.isArray(v) ? v : [v];
      if (list.length === 0) errs.push(`${where}: 空の配列は書けません`);
      list.forEach((spec, i) => errs.push(...validateSpec(spec, Array.isArray(v) ? `${where}[${i}]` : where)));
      animations[state] = list;
    }
  }
  const scale = "scale" in p ? p.scale : 1;
  if (!(isNumber(scale) && scale > 0)) errs.push("with.scale: 正の数で書きます");
  const anchor = "anchor" in p ? p.anchor : DEFAULT_ANCHOR;
  if (!(isObject(anchor) && isNumber(anchor.x) && isNumber(anchor.y))) errs.push('with.anchor: { "x": 数, "y": 数 } で書きます');
  if (errs.length > 0) throw new Error(errs.join("\n"));
  const files = [...new Set(Object.values(animations).flat().map((s) => s.file))];
  return { animations, scale, anchor, files };
}

function validateSpec(s, where) {
  if (!isObject(s)) return [`${where}: { "file": ... } のオブジェクトで書きます`];
  const errs = Object.keys(s).filter((k) => !SPEC_KEYS.includes(k)).map((k) => `${where}.${k}: 知らないキーです`);
  if (!(isSafePath(s.file) && s.file.endsWith(".json"))) errs.push(`${where}.file: キャラクターパックの中の .json のファイル名を書きます`);
  if ("marker" in s && !(typeof s.marker === "string" && s.marker !== "")) errs.push(`${where}.marker: マーカーの名前を文字列で書きます`);
  if ("weight" in s && !(isNumber(s.weight) && s.weight > 0)) errs.push(`${where}.weight: 正の数です`);
  if ("loop" in s && typeof s.loop !== "boolean") errs.push(`${where}.loop: true か false です`);
  if ("speedBy" in s) {
    const b = s.speedBy;
    if (!isObject(b)) {
      errs.push(`${where}.speedBy: { "metric": ..., "range": [下限, 上限] } で書きます`);
    } else {
      if (!METRICS.includes(b.metric)) errs.push(`${where}.speedBy.metric: ${METRICS.join(" / ")} のどれかです`);
      if (!Array.isArray(b.range) || b.range.length !== 2 || !b.range.every((x) => isNumber(x) && x >= 0)) {
        errs.push(`${where}.speedBy.range: 0 以上の数を 2 つ並べます`);
      }
    }
  }
  return errs;
}

// inspectLottie は Lottie の JSON を検査し、誤りを「ファイル名: 場所: 何が悪いか」で返す。
// 描けるだけの構造に加えて、宣言のままでなくなるもの (式) と、外へ取りにいくもの (埋め込みでない素材・フォントのファイル) を誤りにする。
export function inspectLottie(json, file) {
  if (!isObject(json)) return [`${file}: Lottie の JSON (オブジェクト) ではありません`];
  const errs = [];
  if (!(isNumber(json.fr) && json.fr > 0)) errs.push(`${file}: fr: 正の数 (1 秒あたりのフレーム数) が要ります`);
  if (!(isNumber(json.ip) && isNumber(json.op) && json.op > json.ip)) errs.push(`${file}: ip・op: ip < op の数が要ります`);
  for (const k of ["w", "h"]) {
    if (!(isNumber(json[k]) && json[k] > 0)) errs.push(`${file}: ${k}: 正の数 (合成の大きさ) が要ります`);
  }
  if (!Array.isArray(json.layers)) errs.push(`${file}: layers: 配列が要ります`);
  if ("assets" in json) {
    if (!Array.isArray(json.assets)) errs.push(`${file}: assets: 配列で書きます`);
    else json.assets.forEach((a, i) => {
      // p を持つのは画像・音などのファイルの素材。e が 1 なら p はそのまま読まれ、そうでなければ u + p の URL を取りにいく
      if (isObject(a) && "p" in a && !((a.e === 1 || a.e === true) && typeof a.p === "string" && EMBEDDED_IMAGE_RE.test(a.p))) {
        errs.push(`${file}: assets[${i}]: 素材は PNG・JPEG・WebP の画像をファイルに埋め込みます (外のファイルや URL は読みません)`);
      }
    });
  }
  const fonts = json.fonts?.list;
  if (Array.isArray(fonts)) {
    fonts.forEach((f, i) => {
      if (isObject(f) && typeof f.fPath === "string" && f.fPath !== "") {
        errs.push(`${file}: fonts.list[${i}].fPath: フォントのファイルは読みません (fPath を空にし、文字はグリフ (chars) で書き出します)`);
      }
    });
  }
  errs.push(...findExpressions(json, file, MAX_PROBLEMS - errs.length));
  return errs.slice(0, MAX_PROBLEMS);
}

// findExpressions は式 (プロパティの x に書いた文字列) の場所を返す。同梱の lottie_light は式を評価しないので、
// 黙って別の動きになる。データの x (分割した位置の x 成分など) はオブジェクトなので、文字列だけを見る。
// 並びは深さ優先でキーの書かれた順 (Object.entries の順なので、整数に見えるキーだけは先に来る)。
// pochi validate (internal/displaypack/lottie.go) も同じ順に並べるが、整数に見えるキーを先にはしない。
function findExpressions(root, file, limit) {
  const found = [];
  const stack = [[root, ""]];
  while (stack.length > 0 && found.length < limit) {
    const [v, at] = stack.pop();
    if (Array.isArray(v)) {
      for (let i = v.length - 1; i >= 0; i--) stack.push([v[i], `${at}[${i}]`]);
    } else if (isObject(v)) {
      if (typeof v.x === "string") found.push(`${file}: ${at ? at.replace(/^\./, "") + "." : ""}x: 式 (expressions) は使えません`);
      for (const [k, c] of Object.entries(v).reverse()) {
        if (c !== null && typeof c === "object") stack.push([c, `${at}.${k}`]);
      }
    }
  }
  return found;
}

// markerName は、マーカーの cm から名前を取り出す。lottie-web と同じく、JSON の { "name": ... } でもよい。
export function markerName(cm) {
  if (typeof cm !== "string") return null;
  try {
    const v = JSON.parse(cm);
    if (isObject(v) && typeof v.name === "string") return v.name;
  } catch {
    // ただの文字列
  }
  return cm;
}

// segmentOf は、再生する区間 (フレームの番号で [start, end)) を返す。marker を省くと合成全体。
// マーカーが無い・区間が合成 (ip〜op) からはみ出すときは null。
export function segmentOf(json, marker) {
  if (marker === undefined) return { start: json.ip, end: json.op };
  const m = (Array.isArray(json.markers) ? json.markers : []).find((x) => isObject(x) && markerName(x.cm) === marker);
  if (!m || !isNumber(m.tm) || !(isNumber(m.dr) && m.dr > 0)) return null;
  const seg = { start: m.tm, end: m.tm + m.dr };
  return seg.start >= json.ip && seg.end <= json.op ? seg : null;
}

// resolveAnimations は、読んだ JSON (ファイル名 → JSON) と突き合わせて、状態ごとの再生の宣言にする。
// マーカーが見つからなければ例外。
export function resolveAnimations(animations, docs) {
  const errs = [];
  const byState = {};
  for (const [state, list] of Object.entries(animations)) {
    byState[state] = list.map((spec) => {
      const json = docs.get(spec.file);
      const seg = segmentOf(json, spec.marker);
      if (!seg) errs.push(`${spec.file}: マーカー ${spec.marker} が無いか、合成の ip〜op からはみ出しています (with.animations.${state})`);
      return { ...spec, seg, fr: json.fr, loop: spec.loop ?? true };
    });
  }
  if (errs.length > 0) throw new Error(errs.join("\n"));
  return byState;
}

// SegmentPlayer は、区間の中のフレームを時間で進める (runtime/anim.js の Player と同じ cycles・done を持つ)。
export class SegmentPlayer {
  constructor(seg, fr, { loop = true } = {}) {
    this.seg = seg;
    this.fr = fr;
    this.loop = loop;
    this.pos = 0; // 区間の先頭からのフレーム数
    this.cycles = 0; // 最後まで再生した回数
    this.done = false;
  }

  // frame は、いま描く整数のフレームの番号 (合成の中の番号)。
  get frame() {
    const { start, end } = this.seg;
    if (this.done) return Math.max(start, Math.ceil(end) - 1);
    return Math.min(Math.ceil(end) - 1, Math.floor(start + this.pos));
  }

  // step は dt 秒進める。speed は再生速度の倍率。
  step(dt, speed = 1) {
    if (this.done) return;
    const len = this.seg.end - this.seg.start;
    this.pos += dt * this.fr * Math.max(0, speed);
    if (this.pos < len) return;
    if (this.loop) {
      const n = Math.floor(this.pos / len);
      this.cycles += n;
      this.pos -= n * len;
    } else {
      this.cycles += 1;
      this.pos = len;
      this.done = true;
    }
  }
}

function isObject(v) {
  return v !== null && typeof v === "object" && !Array.isArray(v);
}

function isNumber(v) {
  return typeof v === "number" && Number.isFinite(v);
}
