// display/ の読み込み (docs/design/renderer.md の「ホストがすること」の 3)。
// 検査に落ちたら例外 (ConfigError) にし、呼ぶ側 (display-loader.js) が直前のものを使い続ける。

import { normalizeDisplay, validateCharacter, validateScene, DEFAULT_CHARACTER, DEFAULT_SCENE } from "./packs.js";

// loadConfig は display.json とそこから参照されるパックを読む。
//   fetchJSON(url): JSON を返す。無ければ (404) null、ほかの失敗は例外
//   displayBase: display/ の URL (末尾 /)。null ならエージェントの display/ を読まず、同梱の素材だけを使う
//   builtinBase: 同梱の素材の URL (末尾 /)
// 結果の fallbacks は、名前のパックがどこにも無く、標準のパックで代えたもの ({ dir, name, used })。呼ぶ側が知らせる。
export async function loadConfig({ fetchJSON, displayBase, builtinBase }) {
  let raw = displayBase ? await fetchJSON(displayBase + "display.json") : null;
  const fromDisplay = raw !== null;
  if (raw === null) raw = { version: 1 };
  const { errors, display } = normalizeDisplay(raw);
  if (errors.length > 0) throw new ConfigError(errors);

  const sceneNames = new Set([display.scene]);
  const characterNames = new Set([display.character]);
  for (const l of display.layers) {
    if (typeof l.with.scene === "string") sceneNames.add(l.with.scene);
    if (typeof l.with.character === "string") characterNames.add(l.with.character);
  }
  const bases = fromDisplay ? [displayBase, builtinBase] : [builtinBase];
  const scenes = new Map();
  const characters = new Map();
  const fallbacks = [];
  const load = async (map, names, opts) => {
    for (const name of names) {
      const pack = await loadPack({ fetchJSON, bases, builtinBase, name, ...opts });
      if (pack.name !== name) fallbacks.push({ dir: opts.dir, name, used: pack.name });
      map.set(name, pack);
    }
  };
  await load(scenes, sceneNames, { dir: "scenes", file: "scene.json", fallback: DEFAULT_SCENE, validate: validateScene });
  await load(characters, characterNames, { dir: "characters", file: "character.json", fallback: DEFAULT_CHARACTER, validate: validateCharacter });
  const standardLab = !("layers" in raw) && display.character === DEFAULT_CHARACTER && display.scene === DEFAULT_SCENE
    && scenes.get(display.scene).base.startsWith(builtinBase) && characters.get(display.character).base.startsWith(builtinBase);
  return { display, scenes, characters, fromDisplay, fallbacks, standardLab };
}

async function loadPack({ fetchJSON, bases, builtinBase, dir, file, name, fallback, validate }) {
  const tries = bases.map((b) => [b, name]);
  if (name !== fallback) tries.push([builtinBase, fallback]);
  for (const [base, n] of tries) {
    const packBase = `${base}${dir}/${n}/`;
    const json = await fetchJSON(packBase + file);
    if (json === null) continue;
    const errors = validate(json);
    if (errors.length > 0) throw new ConfigError(errors.map((e) => `${dir}/${n}/${e}`));
    return makePack(n, json, packBase);
  }
  throw new ConfigError([`${dir}/${name}: パックが見つかりません`]);
}

// パックの中のファイル名は検査 (isSafePath) で、パックの外を指せないようにしてある
export function makePack(name, json, base) {
  return { name, json, base, url: (path) => base + path };
}

export class ConfigError extends Error {
  constructor(errors) {
    super(errors.join("\n"));
    this.errors = errors;
  }
}

// describeFallbacks は fallbacks を 1 行の説明にする。無ければ空文字。
export function describeFallbacks(fallbacks) {
  return fallbacks.map((f) => `${f.dir}/${f.name}→${f.used}`).join(" ");
}

// httpFetchJSON は fetch で JSON を読む fetchJSON。404 は null、ほかの失敗は例外。
export async function httpFetchJSON(url) {
  const res = await fetch(url, { cache: "no-cache" });
  if (res.status === 404) return null;
  if (!res.ok) throw new Error(`${url}: HTTP ${res.status}`);
  return res.json();
}
