// 標準プラグインが共用する、DOM (背景画像の位置をずらす) によるスプライト。

import { asepriteFrames, stripFrames, Player } from "../../runtime/anim.js";
import { isImagePath } from "../../runtime/packs.js";

// loadAnimation はアニメーションの宣言 (横一列のシート / Aseprite) を読み、{ image, frames, loop } にする。
export async function loadAnimation(pack, spec) {
  let url;
  let frames;
  if (spec.atlas) {
    const res = await fetch(pack.url(spec.atlas), { cache: "no-cache" });
    if (!res.ok) throw new Error(`${spec.atlas}: HTTP ${res.status}`);
    const atlas = await res.json();
    const dir = spec.atlas.includes("/") ? spec.atlas.slice(0, spec.atlas.lastIndexOf("/") + 1) : "";
    const imagePath = dir + (atlas?.meta?.image ?? "");
    if (!isImagePath(imagePath)) throw new Error(`${spec.atlas}: meta.image がパックの中の PNG のファイル名ではありません`);
    frames = asepriteFrames(atlas, spec.tag);
    if (!frames || frames.length === 0) throw new Error(`${spec.atlas}: タグ ${spec.tag} がありません`);
    url = pack.url(imagePath);
  } else {
    url = pack.url(spec.image);
  }
  // JSON だけ読めても PNG が壊れていると席が空になる。背景に設定する前に確かめる。
  const img = new Image();
  img.src = url;
  await img.decode();
  frames ??= stripFrames(img.naturalWidth, img.naturalHeight, spec.frames ?? 1, spec.fps);
  return { image: url, frames, loop: spec.loop ?? true };
}

export class DomSprite {
  constructor(parent, rendering) {
    this.el = document.createElement("div");
    this.el.className = "sprite";
    if (rendering) this.el.dataset.rendering = rendering;
    parent.appendChild(this.el);
    this.player = null;
    this.anim = null;
    this.x = 0;
    this.y = 0;
    this.anchor = { x: 0, y: 0 };
  }

  play(anim) {
    this.anim = anim;
    this.player = new Player(anim.frames, { loop: anim.loop });
    this.el.style.backgroundImage = `url("${anim.image}")`;
    this.draw();
  }

  // place は位置を決める。anchor は 1 フレームの大きさに対する割合 (0,0 なら x,y が左上)。
  place(x, y, anchor = { x: 0, y: 0 }) {
    this.x = x;
    this.y = y;
    this.anchor = anchor;
    this.draw();
  }

  step(dt, speed = 1) {
    if (this.player && this.player.step(dt, speed)) this.draw();
  }

  show(visible) {
    this.el.style.display = visible ? "" : "none";
  }

  draw() {
    const f = this.player?.frame;
    if (!f) return;
    const left = this.x - f.sw * this.anchor.x + f.ox;
    const top = this.y - f.sh * this.anchor.y + f.oy;
    const s = this.el.style;
    s.width = `${f.w}px`;
    s.height = `${f.h}px`;
    s.backgroundPosition = `${-f.x}px ${-f.y}px`;
    s.transform = `translate(${left}px, ${top}px)`;
  }

  remove() {
    this.el.remove();
  }
}
