// display.json・キャラクターパック・シーンパックの検査 (docs/design/character-pack.md)。
// 誤りは「ファイル名: 項目: 何が悪いか」の形で列挙して返し、呼ぶ側が「直前のものを使い続ける」かを決める。
//
// 書式の正本は schema/display/v1/ の JSON Schema。Go の検査 (internal/displaypack。pochi validate が使う) と
// 同じ例 (schema/display/v1/cases/) でテストし、判定をそろえる。違うのは、知らないキーを読み飛ばすことだけ
// (新しい書式のパックも、分かる範囲で描く。docs/decisions/0030)。

import { PERSONALITIES } from "./activities.js";
import { METRICS, validateWhen } from "./conditions.js";
import { LINE_FIELDS } from "./view.js";
import { STATES } from "./vocab.js";

export const DEFAULT_SCENE = "room";
export const DEFAULT_CHARACTER = "shiba";

export function defaultLayers() {
  return [
    { use: "backdrop", with: { part: "back" } },
    { use: "sprite", with: {} },
    { use: "backdrop", with: { part: "front" } },
    { use: "particles", with: { kind: "steam", when: { state: ["working"], metric: "cpu", above: 0.8 } } },
    { use: "cards", with: {} },
    { use: "usage", with: {} },
    { use: "stats", with: {} },
    { use: "doctor", with: {} },
  ];
}

const NAME_RE = /^[a-z0-9][a-z0-9_-]{0,63}$/;
// パックの中のファイル名。外の URL・絶対パス・..・. で始まる名前を書かせない (パックの外のものを読ませない)
const PATH_RE = /^[A-Za-z0-9_-]+(\.[A-Za-z0-9_-]+)*(\/[A-Za-z0-9_-]+(\.[A-Za-z0-9_-]+)*)*$/;
const MAX_PATH = 256;
const LINE_RE = new RegExp(`^([^{}]|\\{(${LINE_FIELDS.join("|")})\\})*$`);
const COLOR_RE = /^#([0-9a-fA-F]{3}|[0-9a-fA-F]{4}|[0-9a-fA-F]{6}|[0-9a-fA-F]{8})$/;
const MAX_STAGE = 4096;

export function isSafePath(p) {
  return typeof p === "string" && p.length <= MAX_PATH && PATH_RE.test(p);
}

// isImagePath は、パックの中の PNG のファイル名かを返す。
export function isImagePath(p) {
  return isSafePath(p) && p.endsWith(".png");
}

// normalizeDisplay は display.json を検査し、既定を埋めた形にする。
export function normalizeDisplay(json) {
  const f = "display.json";
  if (!isObject(json)) return { errors: [`${f}: オブジェクトで書きます`] };
  const errs = validateVersion(json, f);
  for (const k of ["scene", "character"]) {
    if (k in json) errs.push(...validateName(json[k], `${f}: ${k}`));
  }
  if ("personality" in json && !PERSONALITIES.includes(json.personality)) {
    errs.push(`${f}: personality: ${PERSONALITIES.join(" / ")} のどれかです`);
  }
  let layers = defaultLayers();
  if ("layers" in json) {
    if (!Array.isArray(json.layers)) {
      errs.push(`${f}: layers: 配列で書きます`);
    } else {
      json.layers.forEach((l, i) => errs.push(...validateLayer(l, `${f}: layers[${i}]`)));
      layers = json.layers.map((l) => ({ use: l?.use, with: l?.with ?? {} }));
    }
  }
  if (errs.length > 0) return { errors: errs };
  return { errors: [], display: {
    scene: json.scene ?? DEFAULT_SCENE, character: json.character ?? DEFAULT_CHARACTER,
    personality: json.personality, // 無ければ undefined (マシン ID で決める)
    layers,
  } };
}

// validateLayer はレイヤー 1 枚を検査する。use の id は renderer ごとに違うので、知らない id は誤りにしない (ホストが飛ばす)。
function validateLayer(l, where) {
  if (!isObject(l)) return [`${where}: オブジェクトで書きます`];
  const errs = [];
  if (typeof l.use !== "string" || l.use === "") errs.push(`${where}.use: プラグインの id が要ります`);
  if (!("with" in l)) return errs;
  if (!isObject(l.with)) return [...errs, `${where}.with: オブジェクトで書きます`];
  for (const k of ["scene", "character"]) {
    if (k in l.with) errs.push(...validateName(l.with[k], `${where}.with.${k}`));
  }
  if ("when" in l.with) errs.push(...validateWhen(l.with.when, `${where}.with.when`));
  return errs;
}

// validateAnimation はアニメーションの書き方 (横一列のシート / Aseprite) のうち、どこに書いても同じ部分を検査する。
export function validateAnimation(a, where) {
  if (!isObject(a)) return [`${where}: オブジェクトで書きます`];
  const errs = [];
  if (("image" in a) === ("atlas" in a)) errs.push(`${where}: image か atlas のどちらか一方を書きます`);
  if ("image" in a && !isImagePath(a.image)) errs.push(`${where}.image: パックの中の PNG のファイル名を書きます`);
  if ("atlas" in a && !isSafePath(a.atlas)) errs.push(`${where}.atlas: パックの中のファイル名を書きます`);
  if ("frames" in a && !isInt(a.frames, 1, 512)) errs.push(`${where}.frames: 1〜512 の整数です`);
  if ("fps" in a && !(isNumber(a.fps) && a.fps > 0 && a.fps <= 60)) errs.push(`${where}.fps: 0 より大きく 60 以下です`);
  if ("tag" in a && typeof a.tag !== "string") errs.push(`${where}.tag: 文字列で書きます`);
  if ("loop" in a && typeof a.loop !== "boolean") errs.push(`${where}.loop: true か false です`);
  return errs;
}

// validateStateAnimation は、animations に書くアニメーションを検査する。
function validateStateAnimation(a, where) {
  const errs = validateAnimation(a, where);
  if (!isObject(a)) return errs;
  if ("weight" in a && !(isNumber(a.weight) && a.weight > 0)) errs.push(`${where}.weight: 正の数です`);
  if ("speedBy" in a) {
    const s = a.speedBy;
    if (!isObject(s)) return [...errs, `${where}.speedBy: { "metric": ..., "range": [下限, 上限] } で書きます`];
    if (!METRICS.includes(s.metric)) errs.push(`${where}.speedBy.metric: ${METRICS.join(" / ")} のどれかです`);
    if (!Array.isArray(s.range) || s.range.length !== 2 || !s.range.every((x) => isNumber(x) && x >= 0)) {
      errs.push(`${where}.speedBy.range: 0 以上の数を 2 つ並べます`);
    }
  }
  return errs;
}

export function validateCharacter(json) {
  const f = "character.json";
  if (!isObject(json)) return [`${f}: オブジェクトで書きます`];
  const errs = [...validateVersion(json, f), ...validateTexts(json, ["name", "displayName"], f)];
  if ("rendering" in json) errs.push(...validateRendering(json.rendering, `${f}: rendering`));
  if ("anchor" in json) errs.push(...validatePoint(json.anchor, `${f}: anchor`));
  if (!isObject(json.animations) || Object.keys(json.animations).length === 0) {
    errs.push(`${f}: animations: 1 つ以上の状態のアニメーションが要ります`);
  } else {
    for (const [state, v] of Object.entries(json.animations)) {
      const where = `${f}: animations.${state}`;
      if (!STATES.includes(state)) errs.push(`${where}: 状態の語彙にありません`);
      else if (!Array.isArray(v)) errs.push(...validateStateAnimation(v, where));
      else if (v.length === 0) errs.push(`${where}: 空の配列は書けません`);
      else v.forEach((a, i) => errs.push(...validateStateAnimation(a, `${where}[${i}]`)));
    }
  }
  if ("overlays" in json) {
    if (!Array.isArray(json.overlays)) errs.push(`${f}: overlays: 配列で書きます`);
    else json.overlays.forEach((o, i) => {
      const where = `${f}: overlays[${i}]`;
      errs.push(...validateAnimation(o, where));
      if (!isObject(o)) return;
      if ("offset" in o) errs.push(...validatePoint(o.offset, `${where}.offset`));
      if ("when" in o) errs.push(...validateWhen(o.when, `${where}.when`));
    });
  }
  if ("lines" in json) {
    if (!isObject(json.lines)) errs.push(`${f}: lines: オブジェクトで書きます`);
    else for (const [state, t] of Object.entries(json.lines)) {
      const where = `${f}: lines.${state}`;
      if (!STATES.includes(state)) errs.push(`${where}: 状態の語彙にありません`);
      else if (typeof t !== "string") errs.push(`${where}: 文字列で書きます`);
      else if (!LINE_RE.test(t)) errs.push(`${where}: 使える差し込みは ${LINE_FIELDS.map((x) => `{${x}}`).join("・")} だけです`);
    }
  }
  return errs;
}

export function validateScene(json) {
  const f = "scene.json";
  if (!isObject(json)) return [`${f}: オブジェクトで書きます`];
  const errs = [...validateVersion(json, f), ...validateTexts(json, ["name"], f)];
  const st = json.stage;
  if (!isObject(st)) {
    errs.push(`${f}: stage: width と height の入ったオブジェクトが要ります`);
  } else {
    for (const k of ["width", "height"]) {
      if (!isInt(st[k], 1, MAX_STAGE)) errs.push(`${f}: stage.${k}: 1〜${MAX_STAGE} の整数です`);
    }
    if ("rendering" in st) errs.push(...validateRendering(st.rendering, `${f}: stage.rendering`));
    if ("background" in st && !(typeof st.background === "string" && COLOR_RE.test(st.background))) {
      errs.push(`${f}: stage.background: #rrggbb の形で書きます`);
    }
  }
  if ("character" in json) errs.push(...validatePoint(json.character, `${f}: character`));
  if ("items" in json) {
    if (!Array.isArray(json.items)) errs.push(`${f}: items: 配列で書きます`);
    else json.items.forEach((it, i) => {
      const where = `${f}: items[${i}]`;
      errs.push(...validateAnimation(it, where));
      if (!isObject(it)) return;
      errs.push(...validatePoint(it, where));
      if ("front" in it && typeof it.front !== "boolean") errs.push(`${where}.front: true か false です`);
      if ("when" in it) errs.push(...validateWhen(it.when, `${where}.when`));
    });
  }
  return errs;
}

function validateVersion(json, f) {
  return json.version === 1 ? [] : [`${f}: version: 1 と書きます`];
}

function validateTexts(json, keys, f) {
  return keys.filter((k) => k in json && typeof json[k] !== "string").map((k) => `${f}: ${k}: 文字列で書きます`);
}

function validateName(v, where) {
  return typeof v === "string" && NAME_RE.test(v) ? [] : [`${where}: パックの名前 (英小文字・数字・_・- で 64 文字まで) を書きます`];
}

function validateRendering(v, where) {
  return ["pixelated", "smooth"].includes(v) ? [] : [`${where}: pixelated か smooth です`];
}

function validatePoint(v, where) {
  if (!isObject(v)) return [`${where}: { "x": ..., "y": ... } で書きます`];
  return ["x", "y"].filter((k) => !isNumber(v[k])).map((k) => `${where}.${k}: 数が要ります`);
}

function isObject(v) {
  return v !== null && typeof v === "object" && !Array.isArray(v);
}

function isNumber(v) {
  return typeof v === "number" && Number.isFinite(v);
}

function isInt(v, min, max) {
  return Number.isInteger(v) && v >= min && v <= max;
}
