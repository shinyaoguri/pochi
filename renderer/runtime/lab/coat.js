// 標準の柴犬の毛色とバンダナ。Mac ごとに違う組をマシン ID から決める (docs/decisions/0409)。
import { draw } from "../activities.js";

// 1 匹目の色は絵のまま。body は背中側、chest は顔まわりと腹の色。
// filter は、従来の素材で描く仕事部屋で背中側の色に寄せる CSS。
const FURS = [
  { name: "赤", filter: "" },
  { name: "黒", body: [92, 80, 92], chest: [246, 214, 178], filter: "grayscale(0.75) brightness(0.6)" },
  { name: "白", body: [255, 243, 222], chest: [255, 252, 246], filter: "saturate(0.3) brightness(1.45)" },
  { name: "灰", body: [158, 168, 190], chest: [238, 241, 248], filter: "grayscale(0.9) brightness(1.15)" },
  { name: "茶", body: [168, 104, 72], chest: [246, 220, 192], filter: "saturate(0.8) brightness(0.72)" },
  { name: "桃", body: [246, 166, 172], chest: [255, 236, 234], filter: "hue-rotate(-35deg) saturate(0.8) brightness(1.25)" },
];
const SCARVES = [null, [206, 62, 66], [240, 190, 50], [122, 88, 190], [58, 110, 206], [88, 160, 74], [236, 120, 48], [70, 70, 84]];
const BODY = [250, 174, 84], CHEST = [250, 227, 200], SCARF = [62, 128, 132]; // 元の絵の、それぞれの面の色

// ids は名簿の全員。毛色は、全員に行き渡るまで重ならず、同じ毛色の中ではバンダナが重ならない。
// ID の順に決めるので、同じ名簿ならどの画面でも同じ組になる。
export function coats(ids) {
  const chosen = new Map();
  const furs = FURS.map(() => 0);
  const used = new Set();
  for (const id of [...new Set(ids)].sort()) {
    const least = Math.min(...furs);
    let fur = draw(id + ":fur") % FURS.length;
    while (furs[fur] > least) fur = (fur + 1) % FURS.length;
    let scarf = draw(id + ":scarf") % SCARVES.length;
    for (let i = 1; i < SCARVES.length && used.has(fur + ":" + scarf); i++) scarf = (scarf + 1) % SCARVES.length;
    furs[fur]++;
    used.add(fur + ":" + scarf);
    chosen.set(id, { fur, scarf });
  }
  return chosen;
}

export const coatFilter = ({ fur }) => FURS[fur].filter;

// RGBA の並びを塗り替える。輪郭・目・頬・舌には触らず、面の中の濃淡は明るさの比で残す。
export function dye(data, { fur, scarf }) {
  const { body, chest } = FURS[fur];
  const tie = SCARVES[scarf];
  for (let i = 0; i < data.length; i += 4) {
    if (!data[i + 3]) continue;
    const r = data[i], g = data[i + 1], b = data[i + 2];
    let from, to;
    if (b >= r) [from, to] = [SCARF, tie];
    else if (r < 120 || r - g < 12 || g - b < 12) continue; // 輪郭・目と、赤みの頬・舌
    else [from, to] = r - b > 100 ? [BODY, body] : [CHEST, chest];
    if (!to) continue;
    const shade = (r + g + b) / (from[0] + from[1] + from[2]);
    for (let c = 0; c < 3; c++) data[i + c] = Math.min(255, Math.round(to[c] * shade));
  }
}

// 絵を塗り替えて持っておく。名簿からいなくなった組の絵は残さない。
export function dyer(image, doc) {
  const sheets = new Map();
  const key = ({ fur, scarf }) => fur + ":" + scarf;
  return {
    keep(all) {
      const needed = new Set([...all].map(key));
      for (const k of sheets.keys()) if (!needed.has(k)) sheets.delete(k);
    },
    sheet(coat) {
      const k = key(coat);
      if (k === "0:0") return image;
      if (!sheets.has(k)) {
        const canvas = doc.createElement("canvas");
        canvas.width = image.width;
        canvas.height = image.height;
        const g = canvas.getContext("2d");
        g.drawImage(image, 0, 0);
        const pixels = g.getImageData(0, 0, canvas.width, canvas.height);
        dye(pixels.data, coat);
        g.putImageData(pixels, 0, 0);
        sheets.set(k, canvas);
      }
      return sheets.get(k);
    },
  };
}
