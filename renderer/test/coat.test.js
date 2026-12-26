import { test } from "node:test";
import assert from "node:assert/strict";
import { coats, dye, dyer } from "../runtime/lab/coat.js";

const ids = n => Array.from({ length: n }, (_, i) => "mac-" + i);

test("名簿の全員が違う見た目になり、毛色は全種に行き渡るまで重ならない", () => {
  for (let n = 1; n <= 33; n++) {
    const all = [...coats(ids(n)).values()];
    assert.equal(all.length, n);
    assert.equal(new Set(all.map(c => c.fur + ":" + c.scarf)).size, n, n + " 台");
    if (n <= 6) assert.equal(new Set(all.map(c => c.fur)).size, n, n + " 台の毛色");
  }
  assert.equal(coats(ids(60)).size, 60, "組が足りなくなっても止まらない");
});

test("名簿の順と重複によらず同じ見た目になり、Mac によって違う", () => {
  assert.deepEqual([...coats(ids(16).reverse().concat("mac-3"))].sort(), [...coats(ids(16))].sort());
  const alone = new Set(ids(40).map(id => coats([id]).get(id).fur));
  assert.equal(alone.size, 6);
});

test("塗り替えは毛とバンダナだけで、輪郭・頬・透明な所は残し、濃淡も保つ", () => {
  const outline = [59, 31, 16, 255], cheek = [252, 151, 142, 255], clear = [76, 105, 113, 0];
  const light = [250, 174, 84, 255], dark = [214, 140, 60, 255], chest = [250, 227, 200, 255], scarf = [62, 128, 132, 255];
  const all = [outline, cheek, clear, light, dark, chest, scarf];
  const paint = coat => { const d = Uint8ClampedArray.from(all.flat()); dye(d, coat); return all.map((_, i) => [...d.slice(i * 4, i * 4 + 4)]); };
  assert.deepEqual(paint({ fur: 0, scarf: 0 }), all, "もとの色の組は変えない");
  const p = paint({ fur: 1, scarf: 1 });
  assert.deepEqual(p.slice(0, 3), [outline, cheek, clear]);
  assert.deepEqual(p[3], [92, 80, 92, 255]);
  assert.ok(p[4][0] < p[3][0], "陰は暗いまま");
  assert.deepEqual(p[5], [246, 214, 178, 255]);
  assert.ok(p[6][0] > p[6][2], "赤いバンダナ");
});

test("塗り替えた絵は使い回し、いなくなった組の分は手放す", () => {
  let made = 0;
  const g = { drawImage() {}, getImageData: () => ({ data: [] }), putImageData() {} };
  const image = { width: 1, height: 1 };
  const d = dyer(image, { createElement: () => (made++, { getContext: () => g }) });
  const a = { fur: 1, scarf: 1 }, b = { fur: 2, scarf: 1 };
  assert.equal(d.sheet({ fur: 0, scarf: 0 }), image);
  const sheet = d.sheet(a);
  assert.equal(d.sheet({ ...a }), sheet);
  d.sheet(b);
  d.keep([a]);
  assert.equal(d.sheet(a), sheet);
  assert.equal(made, 2);
  d.sheet(b);
  assert.equal(made, 3);
});
