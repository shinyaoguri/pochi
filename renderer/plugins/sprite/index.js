// キャラクター (キャラクターパック)。状態ごとのアニメーションを、重みで選び直しながら再生する。

import { DomSprite, loadAnimation } from "../lib/dom-sprite.js";
import { pickWeighted } from "../../runtime/anim.js";
import { metricValue } from "../../runtime/conditions.js";

export default {
  id: "sprite",
  async mount(el, ctx) {
    const pack = ctx.character;
    if (!pack) throw new Error("キャラクターパックがありません");
    const json = pack.json;
    const box = ctx.stageBox();
    const pos = ctx.scene?.json.character ?? { x: ctx.stage.width / 2, y: ctx.stage.height - 20 };
    const anchor = json.anchor ?? { x: 0.5, y: 1 };

    // 状態ごとの候補を先に全部読んでおく (切り替えの瞬間に待たない)
    const byState = {};
    for (const [state, v] of Object.entries(json.animations)) {
      byState[state] = [];
      for (const spec of Array.isArray(v) ? v : [v]) {
        byState[state].push({ spec, anim: await loadAnimation(pack, spec) });
      }
    }
    const states = Object.keys(byState);
    const body = new DomSprite(box, json.rendering);
    body.place(pos.x, pos.y, anchor);

    const overlays = [];
    for (const spec of json.overlays ?? []) {
      const sprite = new DomSprite(box, json.rendering);
      sprite.play(await loadAnimation(pack, spec));
      const off = spec.offset ?? { x: 0, y: 0 };
      sprite.place(pos.x + off.x, pos.y + off.y, { x: 0.5, y: 0.5 });
      overlays.push({ spec, sprite });
    }

    let current = null; // { state, choice }
    const choose = (state) => {
      const list = byState[state];
      const choice = pickWeighted(list);
      current = { state, choice };
      body.play(choice.anim);
    };

    return {
      update(view, dt) {
        const state = ctx.pickState(states, view);
        if (!current || current.state !== state) {
          choose(state);
        } else {
          const p = body.player;
          const finishedCycle = p.done || p.cycles > 0;
          if (finishedCycle && byState[state].length > 1) choose(state);
        }
        body.step(dt, speedOf(current.choice.spec.speedBy, view));
        for (const { spec, sprite } of overlays) {
          const visible = ctx.when(spec.when, view);
          sprite.show(visible);
          if (visible) sprite.step(dt);
        }
      },
      destroy() {
        body.remove();
        for (const { sprite } of overlays) sprite.remove();
      },
    };
  },
};

// speedOf は speedBy から再生速度の倍率を決める。負荷の値が無ければ 1 倍。jobs は 4 件で 1 とみなす。
export function speedOf(speedBy, view) {
  if (!speedBy) return 1;
  let v = metricValue(speedBy.metric, view);
  if (v === null) return 1;
  if (speedBy.metric === "jobs") v = v / 4;
  v = Math.min(1, Math.max(0, v));
  const [lo, hi] = speedBy.range;
  return lo + (hi - lo) * v;
}
