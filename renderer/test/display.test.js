import { test } from "node:test";
import assert from "node:assert/strict";
import { ConfigError, describeFallbacks, loadConfig } from "../runtime/display.js";

const CH = { version: 1, animations: { idle: { image: "idle.png" } } };
const SC = { version: 1, stage: { width: 320, height: 180 } };

function fetcher(files) {
  const seen = [];
  const fn = async (url) => {
    seen.push(url);
    return Object.hasOwn(files, url) ? structuredClone(files[url]) : null;
  };
  fn.seen = seen;
  return fn;
}

const builtinFiles = {
  "B/scenes/room/scene.json": SC,
  "B/characters/shiba/character.json": CH,
};

test("display/ に display.json が無ければ、同梱の素材だけで描く", async () => {
  const fetchJSON = fetcher(builtinFiles);
  const c = await loadConfig({ fetchJSON, displayBase: "D/", builtinBase: "B/" });
  assert.equal(c.fromDisplay, false);
  assert.equal(c.characters.get("shiba").base, "B/characters/shiba/");
  assert.equal(c.characters.get("shiba").url("idle.png"), "B/characters/shiba/idle.png");
});

test("display/ のパックを優先し、無いパックは同梱の同じ名前 → 標準のものを使う", async () => {
  const fetchJSON = fetcher({
    ...builtinFiles,
    "D/display.json": { version: 1, character: "neko", scene: "room" },
    "D/characters/neko/character.json": CH,
  });
  const c = await loadConfig({ fetchJSON, displayBase: "D/", builtinBase: "B/" });
  assert.equal(c.characters.get("neko").base, "D/characters/neko/");
  assert.equal(c.scenes.get("room").base, "B/scenes/room/");

  const c2 = await loadConfig({ fetchJSON: fetcher({ ...builtinFiles, "D/display.json": { version: 1, character: "inu" } }), displayBase: "D/", builtinBase: "B/" });
  assert.equal(c2.characters.get("inu").name, "shiba");
});

test("レイヤーの with で別のパックを指すと、それも読む", async () => {
  const fetchJSON = fetcher({
    ...builtinFiles,
    "D/display.json": { version: 1, layers: [{ use: "sprite", with: { character: "neko" } }] },
    "D/characters/neko/character.json": CH,
  });
  const c = await loadConfig({ fetchJSON, displayBase: "D/", builtinBase: "B/" });
  assert.deepEqual([...c.characters.keys()].sort(), ["neko", "shiba"]);
});

test("検査に落ちた display.json・パックは ConfigError にする (呼ぶ側が直前のものを使い続ける)", async () => {
  await assert.rejects(
    loadConfig({ fetchJSON: fetcher({ ...builtinFiles, "D/display.json": { version: 9 } }), displayBase: "D/", builtinBase: "B/" }),
    ConfigError);
  await assert.rejects(
    loadConfig({ fetchJSON: fetcher({ ...builtinFiles, "D/display.json": { version: 1 }, "D/characters/shiba/character.json": { version: 1 } }), displayBase: "D/", builtinBase: "B/" }),
    ConfigError);
});

test("displayBase が null なら display/ を読みに行かない", async () => {
  const fetchJSON = fetcher(builtinFiles);
  await loadConfig({ fetchJSON, displayBase: null, builtinBase: "B/" });
  assert.ok(fetchJSON.seen.every((u) => u.startsWith("B/")));
});

test("名前のパックがどこにも無く標準で代えたものを fallbacks に出す", async () => {
  const fetchJSON = fetcher({
    ...builtinFiles,
    "D/display.json": { version: 1, character: "inu", layers: [{ use: "backdrop", with: { scene: "heya" } }] },
    "D/characters/neko/character.json": CH,
  });
  const c = await loadConfig({ fetchJSON, displayBase: "D/", builtinBase: "B/" });
  assert.deepEqual(c.fallbacks, [
    { dir: "scenes", name: "heya", used: "room" },
    { dir: "characters", name: "inu", used: "shiba" },
  ]);
  assert.equal(describeFallbacks(c.fallbacks), "scenes/heya→room characters/inu→shiba");

  const ok = await loadConfig({ fetchJSON: fetcher({ ...builtinFiles, "D/display.json": { version: 1 } }), displayBase: "D/", builtinBase: "B/" });
  assert.deepEqual(ok.fallbacks, [], "名前どおりに見つかれば何も出さない");
  assert.equal(describeFallbacks(ok.fallbacks), "");
});

test("性格の指定を渡し、性格だけを書いた display.json でも標準の研究室のまま描く", async () => {
  const read = json => loadConfig({ fetchJSON: fetcher({ ...builtinFiles, "D/display.json": json }), displayBase: "D/", builtinBase: "B/" });
  const quiet = await read({ version: 1, personality: "quiet" });
  assert.equal(quiet.display.personality, "quiet");
  assert.equal(quiet.standardLab, true);
  assert.equal((await read({ version: 1 })).display.personality, undefined);
  await assert.rejects(read({ version: 1, personality: "lazy" }), ConfigError);
});
