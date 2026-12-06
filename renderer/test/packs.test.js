import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync, existsSync } from "node:fs";
import { defaultLayers, isSafePath, normalizeDisplay, validateCharacter, validateScene } from "../runtime/packs.js";
import { asepriteFrames } from "../runtime/anim.js";

const builtin = (p) => new URL(`../builtin/${p}`, import.meta.url);
const readJSON = (p) => JSON.parse(readFileSync(builtin(p)));

test("display.json は scene・character・layers の既定を埋める", () => {
  const { errors, display } = normalizeDisplay({ version: 1 });
  assert.deepEqual(errors, []);
  assert.equal(display.scene, "room");
  assert.equal(display.character, "shiba");
  assert.deepEqual(display.layers, defaultLayers());
});

test("display.json の誤りを列挙する", () => {
  assert.ok(normalizeDisplay({ version: 2 }).errors.length > 0);
  assert.ok(normalizeDisplay({ version: 1, character: "../etc" }).errors.length > 0);
  assert.ok(normalizeDisplay({ version: 1, layers: [{ with: {} }] }).errors.length > 0);
  assert.ok(normalizeDisplay({ version: 1, layers: [{ use: "x", with: { when: { eval: 1 } } }] }).errors.length > 0);
  assert.ok(normalizeDisplay({ version: 1, layers: [{ use: "x", with: { scene: "A B" } }] }).errors.length > 0);
});

test("パックの中のファイル名は、外を指せない", () => {
  assert.equal(isSafePath("idle.png"), true);
  assert.equal(isSafePath("sheets/idle.png"), true);
  for (const bad of ["../x.png", "a/../../x.png", "/etc/passwd", "https://example.com/x.png", "//example.com/x.png", "a//b.png", ""]) {
    assert.equal(isSafePath(bad), false, bad);
  }
});

test("キャラクターパックの誤りを列挙する", () => {
  assert.ok(validateCharacter({ version: 1, animations: {} }).length > 0);
  assert.ok(validateCharacter({ version: 1, animations: { dancing: { image: "a.png" } } }).length > 0);
  assert.ok(validateCharacter({ version: 1, animations: { idle: { image: "a.png", atlas: "a.json" } } }).length > 0);
  assert.ok(validateCharacter({ version: 1, animations: { idle: { image: "https://example.com/a.png" } } }).length > 0);
  assert.ok(validateCharacter({ version: 1, animations: { idle: [] } }).length > 0);
  assert.ok(validateCharacter({ version: 1, animations: { idle: { image: "a.png" } }, lines: { idle: 1 } }).length > 0);
  assert.deepEqual(validateCharacter({ version: 1, animations: { idle: [{ image: "a.png", frames: 4, weight: 2 }] } }), []);
});

test("シーンパックの誤りを列挙する", () => {
  assert.ok(validateScene({ version: 1 }).length > 0);
  assert.ok(validateScene({ version: 1, stage: { width: 320, height: 180 }, items: [{ image: "a.png" }] }).length > 0, "x・y が無い");
  assert.ok(validateScene({ version: 1, stage: { width: 320, height: 180, background: "red;x" } }).length > 0);
  assert.deepEqual(validateScene({ version: 1, stage: { width: 320, height: 180 }, items: [{ image: "a.png", x: 0, y: 0, front: true }] }), []);
});

test("同梱の標準素材は検査を通り、参照するファイルとタグがある", () => {
  const scene = readJSON("scenes/room/scene.json");
  assert.deepEqual(validateScene(scene), []);
  for (const it of scene.items) assert.ok(existsSync(builtin(`scenes/room/${it.image}`)), it.image);

  const ch = readJSON("characters/shiba/character.json");
  assert.deepEqual(validateCharacter(ch), []);
  const specs = [...Object.values(ch.animations).flat(), ...(ch.overlays ?? [])];
  for (const s of specs) {
    if (s.image) assert.ok(existsSync(builtin(`characters/shiba/${s.image}`)), s.image);
    if (s.atlas) {
      const atlas = readJSON(`characters/shiba/${s.atlas}`);
      assert.ok(existsSync(builtin(`characters/shiba/${atlas.meta.image}`)));
      assert.ok(asepriteFrames(atlas, s.tag)?.length > 0, `tag ${s.tag}`);
    }
  }
});
