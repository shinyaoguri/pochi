// アニメーションの読み取り (横一列のシート・Aseprite の書き出し) と再生。DOM に触らない。

// stripFrames は、横一列に count 枚並んだ画像 (幅 width・高さ height) のフレームを返す。
export function stripFrames(width, height, count = 1, fps = 8) {
  const n = Math.max(1, count | 0);
  const w = Math.floor(width / n);
  const ms = 1000 / (fps > 0 ? fps : 8);
  return Array.from({ length: n }, (_, i) => ({ x: i * w, y: 0, w, h: height, ox: 0, oy: 0, sw: w, sh: height, ms }));
}

// asepriteFrames は、Aseprite が書き出した JSON (frames は Array / Hash のどちらでもよい) から tag のフレームを返す。
// tag を省くと全フレーム。知らない tag なら null。
export function asepriteFrames(atlas, tag) {
  const list = Array.isArray(atlas?.frames) ? atlas.frames : Object.values(atlas?.frames ?? {});
  const all = list.map((f) => ({
    x: f.frame.x, y: f.frame.y, w: f.frame.w, h: f.frame.h,
    ox: f.spriteSourceSize?.x ?? 0, oy: f.spriteSourceSize?.y ?? 0,
    sw: f.sourceSize?.w ?? f.frame.w, sh: f.sourceSize?.h ?? f.frame.h,
    ms: typeof f.duration === "number" && f.duration > 0 ? f.duration : 100,
  }));
  if (tag === undefined) return all;
  const t = (atlas?.meta?.frameTags ?? []).find((x) => x.name === tag);
  if (!t) return null;
  let frames = all.slice(t.from, t.to + 1);
  if (t.direction === "reverse") frames = frames.reverse();
  if (t.direction === "pingpong" && frames.length > 2) frames = frames.concat(frames.slice(1, -1).reverse());
  return frames;
}

// Player はフレームの列を時間で進める。speed は再生速度の倍率。
export class Player {
  constructor(frames, { loop = true } = {}) {
    this.frames = frames;
    this.loop = loop;
    this.index = 0;
    this.t = 0;
    this.cycles = 0; // 最後まで再生した回数
    this.done = false;
  }

  get frame() {
    return this.frames[this.index];
  }

  // step は dt 秒進め、フレームが変わったら true を返す。
  step(dt, speed = 1) {
    if (this.done || this.frames.length === 0) return false;
    const before = this.index;
    this.t += dt * 1000 * Math.max(0, speed);
    for (let guard = 0; this.t >= this.frame.ms && guard < 1000; guard++) {
      this.t -= this.frame.ms;
      if (this.index + 1 < this.frames.length) {
        this.index++;
      } else {
        this.cycles++;
        if (this.loop) {
          this.index = 0;
        } else {
          this.done = true;
          this.t = 0;
          break;
        }
      }
    }
    return this.index !== before;
  }
}

// pickWeighted は weight (既定 1) の重みで 1 つ選ぶ。rand は 0 以上 1 未満を返す関数。
export function pickWeighted(items, rand = Math.random) {
  const ws = items.map((x) => (typeof x.weight === "number" && x.weight > 0 ? x.weight : 1));
  const total = ws.reduce((a, b) => a + b, 0);
  let r = rand() * total;
  for (let i = 0; i < items.length; i++) {
    r -= ws[i];
    if (r < 0) return items[i];
  }
  return items[items.length - 1];
}
