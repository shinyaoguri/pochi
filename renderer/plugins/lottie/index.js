// Lottie のアニメーションでキャラクターを描く (docs/decisions/0049-lottie-plugin.md)。
// with: { animations: { 状態: { file, marker, weight, loop, speedBy } | [...] }, scale, anchor }
// ファイルはこのレイヤーのキャラクターパック (with.character で選べる) から読む。
// 描くのは同梱の lottie-web の light 版 (SVG・式を評価しない)。時計はホストの dt で進め、ライブラリには再生させない。

import { pickWeighted } from "../../runtime/anim.js";
import { httpFetchJSON } from "../../runtime/display.js";
import { speedOf } from "../sprite/index.js";
import { inspectLottie, readParams, resolveAnimations, SegmentPlayer } from "./params.js";

// 読み込みを待つ上限。lottie-web は設定の誤りを例外にせずイベントで知らせ、DOMLoaded が来ないことがある
const LOAD_TIMEOUT_MS = 10000;

export default {
  id: "lottie",
  async mount(el, ctx) {
    const params = readParams(ctx.params);
    const pack = ctx.character;
    if (!pack) throw new Error("キャラクターパックがありません");

    const docs = new Map();
    for (const file of params.files) {
      const json = await httpFetchJSON(pack.url(file));
      if (json === null) throw new Error(`${file}: キャラクターパック ${pack.name} にありません`);
      const errs = inspectLottie(json, file);
      if (errs.length > 0) throw new Error(errs.join("\n"));
      docs.set(file, json);
    }
    const byState = resolveAnimations(params.animations, docs);
    const states = Object.keys(byState);

    // ライブラリは使うときに読む (node --test が params.js だけを読めるように、ここでは import しない)
    const { default: lottie } = await import("./vendor/lottie_light.js");
    const box = ctx.stageBox();
    const pos = ctx.scene?.json.character ?? { x: ctx.stage.width / 2, y: ctx.stage.height - 20 };
    const items = new Map(); // ファイル名 → { el, anim, frame }
    const destroyAll = () => {
      for (const it of items.values()) {
        it.anim.destroy();
        it.el.remove();
      }
      items.clear();
    };
    try {
      for (const [file, json] of docs) {
        const w = json.w * params.scale;
        const h = json.h * params.scale;
        const holder = document.createElement("div");
        holder.className = "lottie";
        Object.assign(holder.style, {
          position: "absolute",
          left: `${pos.x - params.anchor.x * w}px`,
          top: `${pos.y - params.anchor.y * h}px`,
          width: `${w}px`,
          height: `${h}px`,
          display: "none",
        });
        box.appendChild(holder);
        const anim = lottie.loadAnimation({
          container: holder,
          renderer: "svg",
          loop: false,
          autoplay: false,
          animationData: json,
          rendererSettings: { preserveAspectRatio: "xMidYMid meet" },
        });
        items.set(file, { el: holder, anim, frame: null });
        await loaded(anim, file);
      }
    } catch (err) {
      destroyAll();
      throw err;
    }

    let current = null; // { state, choice, item, player }
    const choose = (state) => {
      const choice = pickWeighted(byState[state]);
      const item = items.get(choice.file);
      if (current && current.item !== item) current.item.el.style.display = "none";
      item.el.style.display = "";
      item.frame = null;
      current = { state, choice, item, player: new SegmentPlayer(choice.seg, choice.fr, { loop: choice.loop }) };
    };

    return {
      update(view, dt) {
        const state = ctx.pickState(states, view);
        if (!current || current.state !== state) {
          choose(state);
        } else {
          const p = current.player;
          if ((p.done || p.cycles > 0) && byState[state].length > 1) choose(state);
        }
        current.player.step(dt, speedOf(current.choice.speedBy, view));
        const { item, player } = current;
        // 描き直すのは整数のフレームが変わったときだけ (SVG の更新は軽くない)
        if (player.frame !== item.frame) {
          item.frame = player.frame;
          item.anim.goToAndStop(player.frame - item.anim.firstFrame, true);
        }
      },
      destroy: destroyAll,
    };
  },
};

// loaded は、アニメーションが描ける状態になるのを待つ。失敗と時間切れは例外。
function loaded(anim, file) {
  if (anim.isLoaded) return Promise.resolve();
  return new Promise((resolve, reject) => {
    const fail = (why) => () => reject(new Error(`${file}: Lottie を読み込めません (${why})`));
    const timer = setTimeout(fail("時間切れ"), LOAD_TIMEOUT_MS);
    anim.addEventListener("DOMLoaded", () => {
      clearTimeout(timer);
      resolve();
    });
    anim.addEventListener("data_failed", fail("データの読み込みに失敗"));
    anim.addEventListener("error", (e) => {
      clearTimeout(timer);
      fail(e?.nativeError?.message ?? "設定の誤り")();
    });
  });
}
