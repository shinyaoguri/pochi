// display.json・キャラクターパック・シーンパックの検査 (docs/design/character-pack.md)。
// 誤りは列挙して返し、呼ぶ側が「直前のものを使い続ける」かを決める。

import { validateWhen } from "./conditions.js";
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
  ];
}

const NAME_RE = /^[a-z0-9][a-z0-9_-]{0,63}$/;
// パックの中のファイル名。外の URL・絶対パス・.. を書かせない (パックの外のものを読ませない)
const PATH_RE = /^(?!.*\.\.)[A-Za-z0-9_-][A-Za-z0-9_./-]{0,255}$/;

export function isSafePath(p) {
  return typeof p === "string" && PATH_RE.test(p) && !p.includes("//");
}

// normalizeDisplay は display.json を検査し、既定を埋めた形にする。
export function normalizeDisplay(json) {
  const errs = [];
  if (!isObject(json)) return { errors: ["display.json: オブジェクトで書きます"] };
  if (json.version !== 1) errs.push("display.json: version は 1 です");
  const scene = json.scene ?? DEFAULT_SCENE;
  const character = json.character ?? DEFAULT_CHARACTER;
  if (!NAME_RE.test(scene)) errs.push("display.json: scene の名前が正しくありません");
  if (!NAME_RE.test(character)) errs.push("display.json: character の名前が正しくありません");
  let layers = defaultLayers();
  if (json.layers !== undefined) {
    if (!Array.isArray(json.layers)) {
      errs.push("display.json: layers は配列で書きます");
    } else {
      layers = json.layers.map((l, i) => {
        if (!isObject(l) || typeof l.use !== "string") {
          errs.push(`display.json: layers[${i}] には use が要ります`);
          return null;
        }
        const w = l.with ?? {};
        if (!isObject(w)) errs.push(`display.json: layers[${i}].with はオブジェクトで書きます`);
        for (const k of ["scene", "character"]) {
          if (k in w && !NAME_RE.test(w[k])) errs.push(`display.json: layers[${i}].with.${k} の名前が正しくありません`);
        }
        if ("when" in w) errs.push(...validateWhen(w.when, `display.json: layers[${i}].with.when`));
        return { use: l.use, with: isObject(w) ? w : {} };
      }).filter(Boolean);
    }
  }
  if (errs.length > 0) return { errors: errs };
  return { errors: [], display: { scene, character, layers } };
}

// validateAnimation はアニメーションの書き方 (横一列のシート / Aseprite) を検査する。
export function validateAnimation(a, where) {
  const errs = [];
  if (!isObject(a)) return [`${where}: オブジェクトで書きます`];
  const hasImage = "image" in a;
  const hasAtlas = "atlas" in a;
  if (hasImage === hasAtlas) errs.push(`${where}: image か atlas のどちらか一方を書きます`);
  if (hasImage && !isSafePath(a.image)) errs.push(`${where}.image: パックの中のファイル名を書きます`);
  if (hasAtlas && !isSafePath(a.atlas)) errs.push(`${where}.atlas: パックの中のファイル名を書きます`);
  if ("frames" in a && !(Number.isInteger(a.frames) && a.frames >= 1 && a.frames <= 512)) errs.push(`${where}.frames: 1〜512 の整数です`);
  if ("fps" in a && !(typeof a.fps === "number" && a.fps > 0 && a.fps <= 60)) errs.push(`${where}.fps: 0 より大きく 60 以下です`);
  if ("loop" in a && typeof a.loop !== "boolean") errs.push(`${where}.loop: true か false です`);
  if ("tag" in a && typeof a.tag !== "string") errs.push(`${where}.tag: 文字列です`);
  if ("weight" in a && !(typeof a.weight === "number" && a.weight > 0)) errs.push(`${where}.weight: 正の数です`);
  if ("speedBy" in a) {
    const s = a.speedBy;
    if (!isObject(s) || !["cpu", "mem", "jobs"].includes(s.metric) || !Array.isArray(s.range) ||
        s.range.length !== 2 || !s.range.every((x) => typeof x === "number" && x >= 0)) {
      errs.push(`${where}.speedBy: { "metric": "cpu" | "mem" | "jobs", "range": [下限, 上限] } で書きます`);
    }
  }
  if ("when" in a) errs.push(...validateWhen(a.when, `${where}.when`));
  return errs;
}

export function validateCharacter(json) {
  const errs = [];
  if (!isObject(json)) return ["character.json: オブジェクトで書きます"];
  if (json.version !== 1) errs.push("character.json: version は 1 です");
  if ("rendering" in json && !["pixelated", "smooth"].includes(json.rendering)) errs.push("character.json: rendering は pixelated か smooth です");
  if ("anchor" in json && !isPoint(json.anchor)) errs.push("character.json: anchor は { x, y } で書きます");
  if (!isObject(json.animations) || Object.keys(json.animations).length === 0) {
    errs.push("character.json: animations に 1 つ以上のアニメーションが要ります");
  } else {
    for (const [state, v] of Object.entries(json.animations)) {
      if (!STATES.includes(state)) errs.push(`character.json: animations.${state} は状態の語彙にありません`);
      const list = Array.isArray(v) ? v : [v];
      if (list.length === 0) errs.push(`character.json: animations.${state} が空です`);
      list.forEach((a, i) => errs.push(...validateAnimation(a, `character.json: animations.${state}${Array.isArray(v) ? `[${i}]` : ""}`)));
    }
  }
  if ("overlays" in json) {
    if (!Array.isArray(json.overlays)) errs.push("character.json: overlays は配列で書きます");
    else json.overlays.forEach((o, i) => {
      errs.push(...validateAnimation(o, `character.json: overlays[${i}]`));
      if ("offset" in o && !isPoint(o.offset)) errs.push(`character.json: overlays[${i}].offset は { x, y } で書きます`);
    });
  }
  if ("lines" in json) {
    if (!isObject(json.lines)) errs.push("character.json: lines はオブジェクトで書きます");
    else for (const [state, t] of Object.entries(json.lines)) {
      if (!STATES.includes(state)) errs.push(`character.json: lines.${state} は状態の語彙にありません`);
      if (typeof t !== "string") errs.push(`character.json: lines.${state} は文字列です`);
    }
  }
  return errs;
}

export function validateScene(json) {
  const errs = [];
  if (!isObject(json)) return ["scene.json: オブジェクトで書きます"];
  if (json.version !== 1) errs.push("scene.json: version は 1 です");
  const st = json.stage;
  if (!isObject(st) || !(st.width > 0 && st.width <= 4096) || !(st.height > 0 && st.height <= 4096)) {
    errs.push("scene.json: stage に width・height (1〜4096) が要ります");
  } else {
    if ("rendering" in st && !["pixelated", "smooth"].includes(st.rendering)) errs.push("scene.json: stage.rendering は pixelated か smooth です");
    if ("background" in st && !(typeof st.background === "string" && /^#[0-9a-fA-F]{3,8}$/.test(st.background))) {
      errs.push("scene.json: stage.background は #rrggbb の形です");
    }
  }
  if ("character" in json && !isPoint(json.character)) errs.push("scene.json: character は { x, y } で書きます");
  if ("items" in json) {
    if (!Array.isArray(json.items)) errs.push("scene.json: items は配列で書きます");
    else json.items.forEach((it, i) => {
      errs.push(...validateAnimation(it, `scene.json: items[${i}]`));
      if (!isPoint(it)) errs.push(`scene.json: items[${i}] に x・y が要ります`);
      if ("front" in it && typeof it.front !== "boolean") errs.push(`scene.json: items[${i}].front は true か false です`);
    });
  }
  return errs;
}

function isObject(v) {
  return v !== null && typeof v === "object" && !Array.isArray(v);
}

function isPoint(v) {
  return isObject(v) && typeof v.x === "number" && typeof v.y === "number";
}
