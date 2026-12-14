// lottie プラグインの試し書き用のキャラクター (characters/blob/) を作る。依存なし。
//   node renderer/dev/displays/lottie/make-blob.mjs
// blob.json (Lottie。マーカー idle・blink・work・jump・droop) と、Lottie を読めない renderer で描く 1 枚絵 still.png を書く。

import { writeFileSync } from "node:fs";
import { deflateSync } from "node:zlib";

const out = new URL("characters/blob/", import.meta.url);
const OP = 228;

// 区間 (フレーム) とマーカーの名前
const MARKERS = [
  ["idle", 0, 60],
  ["blink", 60, 84],
  ["work", 84, 114],
  ["jump", 114, 159],
  ["droop", 159, OP],
];

// prop は値 1 つ、または [フレーム, 値] の列からプロパティを作る (緩急は ease-in-out)。
function prop(v) {
  if (!Array.isArray(v[0])) return { a: 0, k: v };
  const dims = v[0][1].length;
  const ease = (x, y) => ({ x: Array(dims).fill(x), y: Array(dims).fill(y) });
  const k = v.map(([t, s], i) => (i === v.length - 1 ? { t, s } : { t, s, o: ease(0.42, 0), i: ease(0.58, 1) }));
  return { a: 1, k };
}

const tr = { ty: "tr", p: prop([0, 0]), a: prop([0, 0]), s: prop([100, 100]), r: { a: 0, k: 0 }, o: { a: 0, k: 100 }, sk: { a: 0, k: 0 }, sa: { a: 0, k: 0 } };

// group は、楕円 (中心と大きさ) を同じ色で塗るグループ。
function group(nm, ellipses, [r, g, b], opacity = 100) {
  return {
    ty: "gr",
    nm,
    it: [
      ...ellipses.map(([x, y, w, h]) => ({ ty: "el", d: 1, p: prop([x, y]), s: prop([w, h]) })),
      { ty: "fl", c: { a: 0, k: [r, g, b, 1] }, o: { a: 0, k: opacity }, r: 1 },
      tr,
    ],
  };
}

function layer(ind, nm, ks, shapes, parent) {
  return {
    ddd: 0, ind, ty: 4, nm, sr: 1, ao: 0, ip: 0, op: OP, st: 0, bm: 0,
    ...(parent ? { parent } : {}),
    ks: { o: prop(100), r: prop(ks.r ?? 0), p: prop(ks.p), a: prop(ks.a), s: prop(ks.s) },
    shapes,
  };
}

const xy = (x, y, z) => [x, y, z];

// 体: 原点 (anchor) が足元。座標は合成 128 × 128 の中
const body = layer(2, "body", {
  a: [0, 0, 0],
  p: [
    [0, xy(64, 118, 0)], [84, xy(64, 118, 0)], [91, xy(64, 106, 0)], [99, xy(64, 118, 0)], [106, xy(64, 106, 0)],
    [114, xy(64, 118, 0)], [120, xy(64, 118, 0)], [132, xy(64, 78, 0)], [144, xy(64, 118, 0)], [OP, xy(64, 118, 0)],
  ],
  s: [
    [0, xy(100, 100, 100)], [30, xy(104, 96, 100)], [60, xy(100, 100, 100)], [84, xy(100, 100, 100)],
    [91, xy(95, 106, 100)], [99, xy(110, 90, 100)], [106, xy(95, 106, 100)], [114, xy(100, 100, 100)],
    [120, xy(114, 86, 100)], [126, xy(93, 110, 100)], [132, xy(100, 100, 100)], [144, xy(116, 84, 100)],
    [151, xy(96, 104, 100)], [159, xy(100, 100, 100)], [180, xy(110, 84, 100)], [OP, xy(110, 84, 100)],
  ],
  r: [[0, [0]], [185, [0]], [195, [-6]], [205, [6]], [215, [-3]], [OP, [0]]],
}, [
  group("highlight", [[-13, -48, 16, 9]], [1, 1, 1], 55),
  group("cheeks", [[-23, -28, 11, 6], [23, -28, 11, 6]], [0.98, 0.52, 0.56], 75),
  group("body", [[0, -34, 76, 68]], [0.96, 0.66, 0.35]),
]);

// 目: 体を親にする (体の座標で書く)。まばたきは縦に潰す
const eyes = layer(1, "eyes", {
  a: [0, -40, 0],
  p: [[0, xy(0, -40, 0)], [159, xy(0, -40, 0)], [180, xy(0, -33, 0)], [OP, xy(0, -33, 0)]],
  s: [
    [0, xy(100, 100, 100)], [60, xy(100, 100, 100)], [65, xy(100, 10, 100)], [70, xy(100, 100, 100)],
    [74, xy(100, 100, 100)], [78, xy(100, 10, 100)], [84, xy(100, 100, 100)], [126, xy(100, 100, 100)],
    [132, xy(110, 55, 100)], [144, xy(100, 100, 100)], [159, xy(100, 100, 100)], [180, xy(100, 45, 100)], [OP, xy(100, 45, 100)],
  ],
}, [group("eyes", [[-14, -40, 9, 13], [14, -40, 9, 13]], [0.17, 0.17, 0.23])], 2);

// 影: 跳ぶと小さくなる
const shadow = layer(3, "shadow", {
  a: [0, 0, 0],
  p: [64, 120, 0],
  s: [
    [0, xy(100, 100, 100)], [84, xy(100, 100, 100)], [91, xy(85, 85, 100)], [99, xy(100, 100, 100)], [106, xy(85, 85, 100)],
    [114, xy(100, 100, 100)], [120, xy(110, 100, 100)], [132, xy(55, 55, 100)], [144, xy(112, 100, 100)], [159, xy(100, 100, 100)],
    [OP, xy(100, 100, 100)],
  ],
}, [group("shadow", [[0, 0, 64, 10]], [0, 0, 0], 25)]);

const lottie = {
  v: "5.7.4", nm: "blob", fr: 30, ip: 0, op: OP, w: 128, h: 128, ddd: 0, assets: [],
  layers: [eyes, body, shadow],
  markers: MARKERS.map(([cm, from, to]) => ({ tm: from, cm, dr: to - from })),
};
writeFileSync(new URL("blob.json", out), JSON.stringify(lottie) + "\n");

// still.png: 32 × 32 の 1 枚絵 (丸い体と目)。sprite で描くとき・Lottie を読めない renderer の代わり
const W = 32;
const px = Buffer.alloc((W * 4 + 1) * W);
for (let y = 0; y < W; y++) {
  px[y * (W * 4 + 1)] = 0; // 行のフィルタ: なし
  for (let x = 0; x < W; x++) {
    const inside = ((x - 15.5) / 14) ** 2 + ((y - 17.5) / 13) ** 2 <= 1;
    const eye = (Math.abs(x - 11.5) < 1.5 || Math.abs(x - 19.5) < 1.5) && y >= 12 && y <= 15;
    const c = eye ? [43, 43, 58, 255] : inside ? [245, 168, 89, 255] : [0, 0, 0, 0];
    c.forEach((v, i) => (px[y * (W * 4 + 1) + 1 + x * 4 + i] = v));
  }
}
writeFileSync(new URL("still.png", out), png(W, W, px));

function png(w, h, raw) {
  const chunk = (type, data) => {
    const body = Buffer.concat([Buffer.from(type), data]);
    const len = Buffer.alloc(4);
    len.writeUInt32BE(data.length);
    const crc = Buffer.alloc(4);
    crc.writeUInt32BE(crc32(body));
    return Buffer.concat([len, body, crc]);
  };
  const ihdr = Buffer.alloc(13);
  ihdr.writeUInt32BE(w, 0);
  ihdr.writeUInt32BE(h, 4);
  ihdr.set([8, 6, 0, 0, 0], 8); // 8 bit・RGBA
  const sig = Buffer.from([137, 80, 78, 71, 13, 10, 26, 10]);
  return Buffer.concat([sig, chunk("IHDR", ihdr), chunk("IDAT", deflateSync(raw)), chunk("IEND", Buffer.alloc(0))]);
}

function crc32(buf) {
  let c = ~0;
  for (const b of buf) {
    c ^= b;
    for (let k = 0; k < 8; k++) c = (c >>> 1) ^ (0xedb88320 & -(c & 1));
  }
  return ~c >>> 0;
}
