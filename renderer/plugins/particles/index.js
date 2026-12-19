// 湯気・汗などの粒を Canvas 2D で描く。DOM で描くほかの標準プラグインと重ねて使える実例でもある。
// with: { kind: "steam" | "sweat", when: 表示条件, offset: { x, y } (キャラクターの足元からのずれ), rate: 1 秒あたりの粒の数 }
// when はホストに任せず自分で判定する (handlesWhen)。条件が外れても、出した粒は消え切るまで描く。
// with の書き方の正本は with.schema.json (pochi validate も同じ例で確かめる。renderer/test/plugin-cases/)。

import { createPacer } from "../../runtime/pacer.js";

// DRAWS_PER_SECOND は、粒を描く回数の上限 (毎秒)。Canvas は 1 回触るごとに、その面積の合成が走る。
// 粒は整数の位置に描き、湯気は速くても毎秒 16px なので、これより細かく描いても見た目はほとんど変わらない (docs/decisions/0065)
export const DRAWS_PER_SECOND = 20;

const KINDS = {
  steam: { color: [220, 228, 240], rate: 6, life: 2.2, vx: [-4, 4], vy: [-16, -10], size: [1, 3], gravity: 0, offset: { x: 0, y: -44 } },
  sweat: { color: [120, 190, 255], rate: 4, life: 0.9, vx: [-18, 18], vy: [-20, -8], size: [1, 2], gravity: 60, offset: { x: 0, y: -40 } },
};

// SPREAD は、粒が出る位置の横の幅 (出どころから左右に何 px まで)
const SPREAD = 6;

// reach は、粒が寿命のうちに届く範囲 (出どころからの相対)。Canvas をこの大きさにして、合成し直す面積を減らす。
// 粒は dt ごとに進めるので、重力のある粒は式より少し先まで届く。MARGIN はその分と、位置の丸めの分
const MARGIN = 8;
function reach({ vx, vy, gravity, life, size }) {
  const y = (v, t) => v * t + (gravity * t * t) / 2;
  const peak = gravity > 0 ? Math.min(life, Math.max(0, -vy[0] / gravity)) : life;
  return {
    left: -SPREAD + Math.min(0, vx[0] * life) - MARGIN,
    right: SPREAD + Math.max(0, vx[1] * life) + size[1] + MARGIN,
    top: Math.min(0, y(vy[0], peak)) - MARGIN,
    bottom: Math.max(0, y(vy[1], life)) + size[1] + MARGIN,
  };
}

export default {
  id: "particles",
  handlesWhen: true,
  async mount(el, ctx) {
    const { kind, offset: off, rate } = readParams(ctx.params);
    const box = ctx.stageBox();
    const foot = ctx.scene?.json.character ?? { x: ctx.stage.width / 2, y: ctx.stage.height - 20 };
    const origin = { x: foot.x + off.x, y: foot.y + off.y };
    const area = reach(kind);
    const left = Math.floor(origin.x + area.left);
    const top = Math.floor(origin.y + area.top);
    const canvas = document.createElement("canvas");
    canvas.width = Math.ceil(area.right - area.left) + 1;
    canvas.height = Math.ceil(area.bottom - area.top) + 1;
    Object.assign(canvas.style, { position: "absolute", left: `${left}px`, top: `${top}px`, width: `${canvas.width}px`, height: `${canvas.height}px` });
    box.appendChild(canvas);
    const g = canvas.getContext("2d");
    let parts = [];
    let carry = 0;
    let clock = 0; // update に渡された時間の合計 (ms)
    const pace = createPacer({ minIntervalMs: 1000 / DRAWS_PER_SECOND });
    const rnd = ([a, b]) => a + Math.random() * (b - a);

    return {
      update(view, elapsed) {
        clock += elapsed * 1000;
        const dt = pace(clock);
        if (dt === null) return;
        if (ctx.when(ctx.params.when, view)) {
          carry += rate * dt;
          while (carry >= 1) {
            carry -= 1;
            parts.push({ x: origin.x + rnd([-SPREAD, SPREAD]), y: origin.y, vx: rnd(kind.vx), vy: rnd(kind.vy), age: 0, size: Math.round(rnd(kind.size)) });
          }
        } else {
          carry = 0;
        }
        // 粒が無ければ Canvas に触らない。最後の粒が消える回はここを通り、下で消してから空になる
        if (parts.length === 0) return;
        g.clearRect(0, 0, canvas.width, canvas.height);
        parts = parts.filter((p) => (p.age += dt) < kind.life);
        for (const p of parts) {
          p.vy += kind.gravity * dt;
          p.x += p.vx * dt;
          p.y += p.vy * dt;
          const a = 1 - p.age / kind.life;
          g.fillStyle = `rgba(${kind.color.join(",")},${a.toFixed(2)})`;
          g.fillRect(Math.round(p.x) - left, Math.round(p.y) - top, p.size, p.size);
        }
      },
      destroy() {
        canvas.remove();
      },
    };
  },
};

// readParams は with を読み、読めなければ例外にする (ホストがレイヤーを止めてコンソールに出す)。
export function readParams(p) {
  if (p === null || typeof p !== "object" || Array.isArray(p)) throw new Error("with はオブジェクトで書きます");
  // 文字列だけを見る (Object.hasOwn は ["steam"] も "steam" として引いてしまう)
  const kind = typeof p.kind === "string" && Object.hasOwn(KINDS, p.kind) ? KINDS[p.kind] : null;
  if (!kind) throw new Error(`with.kind は ${Object.keys(KINDS).join(" / ")} のどれかです (${JSON.stringify(p.kind)})`);
  const offset = "offset" in p ? p.offset : kind.offset;
  if (!isPoint(offset)) throw new Error(`with.offset は { "x": 数, "y": 数 } で書きます (${JSON.stringify(p.offset)})`);
  const rate = "rate" in p ? p.rate : kind.rate;
  if (!(Number.isFinite(rate) && rate >= 0)) throw new Error(`with.rate は 0 以上の数で書きます (${JSON.stringify(p.rate)})`);
  return { kind, offset, rate };
}

function isPoint(v) {
  return v !== null && typeof v === "object" && Number.isFinite(v.x) && Number.isFinite(v.y);
}
