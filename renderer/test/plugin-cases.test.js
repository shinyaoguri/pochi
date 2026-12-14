// 標準プラグインの with の例 (plugin-cases/<id>.json) と、Lottie の JSON の例 (plugin-cases/lottie-files.json) を、
// プラグインの readParams と inspectLottie に通す。同じ例を internal/displaypack のテスト (pochi validate の検査と、
// プラグインの横の with.schema.json) も読むので、判定がずれればどちらかが落ちる (docs/decisions/0030)。

import { test } from "node:test";
import assert from "node:assert/strict";
import { existsSync, readdirSync, readFileSync } from "node:fs";
import { registry } from "../plugins/registry.js";
import { readParams as backdropParams } from "../plugins/backdrop/index.js";
import { readParams as particlesParams } from "../plugins/particles/index.js";
import { inspectLottie, readParams as lottieParams, segmentOf } from "../plugins/lottie/params.js";

const casesDir = new URL("./plugin-cases/", import.meta.url);
const readJSON = (url) => JSON.parse(readFileSync(url));

// with を読み取る部分を持つプラグイン。ほかのプラグインは共通のキーのほかを読まない (例は pochi validate の側だけで確かめる)
const readers = { backdrop: backdropParams, particles: particlesParams, lottie: lottieParams };

test("例のファイルと with.schema.json は、登録表のプラグインごとに 1 つずつある", () => {
  const ids = Object.keys(registry).sort();
  const cases = readdirSync(casesDir).filter((f) => f.endsWith(".json") && f !== "lottie-files.json").map((f) => f.slice(0, -5)).sort();
  assert.deepEqual(cases, ids);
  for (const id of ids) {
    assert.ok(existsSync(new URL(`../plugins/${id}/with.schema.json`, import.meta.url)), `${id}/with.schema.json`);
  }
});

for (const [id, readParams] of Object.entries(readers)) {
  for (const c of readJSON(new URL(`${id}.json`, casesDir))) {
    test(`${id}: ${c.name}`, () => {
      // 知らないキーは読み飛ばす (lottie は with と再生の宣言では誤りにするので、unknown_key の例はそれより深い所にだけある)
      if (c.result === "valid" || c.result === "unknown_key") {
        readParams(c.with);
        return;
      }
      assert.equal(c.result, "invalid");
      // readParams の検査で落ちる (読み取りの途中の TypeError などで落ちたのでない) ことを、文に場所の先頭 2 つ (with.kind など) があることで確かめる
      const head = c.at.split(".").slice(0, 2).join(".");
      assert.throws(() => readParams(c.with), (err) => {
        assert.ok(!(err instanceof TypeError), `TypeError で落ちた: ${err.message}`);
        assert.ok(err.message.includes(head), `${err.message} に ${head} が無い`);
        return true;
      });
    });
  }
}

// 誤りの場所を、例に書く形 (ファイル名のあとの「場所: 」の場所。根なら空文字列) にする
function place(err, file) {
  const rest = err.slice(`${file}: `.length);
  const i = rest.indexOf(": ");
  return i < 0 ? "" : rest.slice(0, i);
}

for (const c of readJSON(new URL("lottie-files.json", casesDir))) {
  test(`lottie の JSON: ${c.name}`, () => {
    const errs = inspectLottie(c.json, "a.json");
    assert.deepEqual(errs.map((e) => place(e, "a.json")), c.problems, errs.join("\n"));
    for (const [marker, want] of Object.entries(c.markers ?? {})) {
      assert.equal(segmentOf(c.json, marker) !== null, want, `マーカー ${marker}`);
    }
  });
}
