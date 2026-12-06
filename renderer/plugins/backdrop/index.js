// 背景とアイテム (シーンパック)。part: "back" はキャラクターより奥、"front" は手前のアイテムを描く。

import { DomSprite, loadAnimation } from "../lib/dom-sprite.js";

export default {
  id: "backdrop",
  async mount(el, ctx) {
    const scene = ctx.scene;
    if (!scene) throw new Error("シーンパックがありません");
    const front = ctx.params.part === "front";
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
