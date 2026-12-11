// パックの書式の例 (schema/display/v1/cases/) を、renderer の検査に通す。
// 同じ例を internal/displaypack のテスト (Go の検査と JSON Schema) も読むので、判定がずれればどちらかが落ちる (docs/decisions/0030)。

import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { normalizeDisplay, validateCharacter, validateScene } from "../runtime/packs.js";

const readCases = (name) => JSON.parse(readFileSync(new URL(`../../schema/display/v1/cases/${name}`, import.meta.url)));

const checks = {
  "display.json": (doc) => normalizeDisplay(doc).errors,
  "character.json": validateCharacter,
  "scene.json": validateScene,
};

for (const [file, check] of Object.entries(checks)) {
  for (const c of readCases(file)) {
    test(`${file}: ${c.name}`, () => {
      const errors = check(c.doc);
      // 知らないキーは読み飛ばす (指摘するのは pochi validate)
      if (c.result === "valid" || c.result === "unknown_key") {
        assert.deepEqual(errors, []);
        return;
      }
      assert.equal(c.result, "invalid");
      assert.equal(errors.length, 1, errors.join("\n"));
      const where = c.at === "" ? `${file}: ` : `${file}: ${c.at}: `;
      assert.ok(errors[0].startsWith(where), `${errors[0]} は ${where} で始まるはず`);
    });
  }
}

test("files.json の例は、構造の検査では落ちない (参照するファイルの検査は pochi validate だけがする)", () => {
  let checked = 0;
  for (const c of readCases("files.json")) {
    for (const [path, f] of Object.entries(c.files)) {
      const check = checks[path.split("/").at(-1)];
      if (!check || f.json === undefined) continue;
      assert.deepEqual(check(f.json), [], `${c.name}: ${path}`);
      checked++;
    }
  }
  assert.ok(checked > 0);
});
