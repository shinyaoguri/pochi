// 背景とアイテム (シーンパック)。part: "back" はキャラクターより奥、"front" は手前のアイテムを描く。
// with の書き方の正本は with.schema.json (pochi validate も同じ例で確かめる。renderer/test/plugin-cases/)。

import { DomSprite, loadAnimation } from "../lib/dom-sprite.js";

const PARTS = ["back", "front"];

export default {
  id: "backdrop",
  async mount(el, ctx) {
    const scene = ctx.scene;
    if (!scene) throw new Error("シーンパックがありません");
    const front = readParams(ctx.params).part === "front";
    const box = ctx.stageBox();
    if (!front && scene.json.stage.background) box.style.background = scene.json.stage.background;

    const items = [];
    for (const spec of scene.json.items ?? []) {
      if ((spec.front === true) !== front) continue;
      const anim = await loadAnimation(scene, spec);
      const sprite = new DomSprite(box);
      sprite.play(anim);
      sprite.place(spec.x, spec.y);
      items.push({ spec, sprite });
    }
    return {
      update(view, dt) {
        for (const { spec, sprite } of items) {
          const visible = ctx.when(spec.when, view);
          sprite.show(visible);
          if (visible) sprite.step(dt);
        }
      },
      destroy() {
        for (const { sprite } of items) sprite.remove();
      },
    };
  },
};

// readParams は with を読み、読めなければ例外にする (ホストがレイヤーを止めてコンソールに出す)。
// part の綴りを間違えて黙って奥に描くと、手前に出したいアイテムが二重に描かれる・消えるので、誤りにする。
export function readParams(p) {
  if (p === null || typeof p !== "object" || Array.isArray(p)) throw new Error("with はオブジェクトで書きます");
  const part = "part" in p ? p.part : "back";
  if (!PARTS.includes(part)) throw new Error(`with.part は ${PARTS.join(" / ")} のどれかです (${JSON.stringify(p.part)})`);
  return { part };
}
