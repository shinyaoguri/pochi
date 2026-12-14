// 湯気・汗などの粒を Canvas 2D で描く。DOM で描くほかの標準プラグインと重ねて使える実例でもある。
// with: { kind: "steam" | "sweat", when: 表示条件, offset: { x, y } (キャラクターの足元からのずれ), rate: 1 秒あたりの粒の数 }
// when はホストに任せず自分で判定する (handlesWhen)。条件が外れても、出した粒は消え切るまで描く。
// with の書き方の正本は with.schema.json (pochi validate も同じ例で確かめる。renderer/test/plugin-cases/)。

const KINDS = {
  steam: { color: [220, 228, 240], rate: 6, life: 2.2, vx: [-4, 4], vy: [-16, -10], size: [1, 3], gravity: 0, offset: { x: 0, y: -44 } },
  sweat: { color: [120, 190, 255], rate: 4, life: 0.9, vx: [-18, 18], vy: [-20, -8], size: [1, 2], gravity: 60, offset: { x: 0, y: -40 } },
};

export default {
  id: "particles",
  handlesWhen: true,
  async mount(el, ctx) {
    const { kind, offset: off, rate } = readParams(ctx.params);
    const box = ctx.stageBox();
    const canvas = document.createElement("canvas");
    canvas.width = ctx.stage.width;
    canvas.height = ctx.stage.height;
    canvas.style.width = "100%";
    canvas.style.height = "100%";
    box.appendChild(canvas);
    const g = canvas.getContext("2d");

    const foot = ctx.scene?.json.character ?? { x: ctx.stage.width / 2, y: ctx.stage.height - 20 };
    const origin = { x: foot.x + off.x, y: foot.y + off.y };
    let parts = [];
    let carry = 0;
    const rnd = ([a, b]) => a + Math.random() * (b - a);

    return {
      update(view, dt) {
        if (ctx.when(ctx.params.when, view)) {
          carry += rate * dt;
          while (carry >= 1) {
            carry -= 1;
            parts.push({ x: origin.x + rnd([-6, 6]), y: origin.y, vx: rnd(kind.vx), vy: rnd(kind.vy), age: 0, size: Math.round(rnd(kind.size)) });
          }
        } else {
          carry = 0;
        }
        g.clearRect(0, 0, canvas.width, canvas.height);
        parts = parts.filter((p) => (p.age += dt) < kind.life);
        for (const p of parts) {
          p.vy += kind.gravity * dt;
          p.x += p.vx * dt;
          p.y += p.vy * dt;
          const a = 1 - p.age / kind.life;
          g.fillStyle = `rgba(${kind.color.join(",")},${a.toFixed(2)})`;
          g.fillRect(Math.round(p.x), Math.round(p.y), p.size, p.size);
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
