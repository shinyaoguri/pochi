// レイヤーの組み立てと、壊れたレイヤーの隔離 (docs/design/renderer.md)。
// プラグインは registry にあるものだけを読み込む。1 枚が例外を出しても、ほかのレイヤーは描き続ける。
// レイヤーの with.when はホストが判定し、外れている間はレイヤーを隠す (書き方の検査は packs.js の normalizeDisplay が済ませている)。
// 隠れ方を自分で決めたいプラグインは handlesWhen: true を宣言し、ctx.when で判定する。

import { evaluate } from "./conditions.js";
import { pickState } from "./vocab.js";
import { computeStage } from "./stage.js";

export class Host {
  // root: レイヤーを並べる要素。registry: { id: () => import(...) }。doc: document (テストでは偽物)
  constructor({ root, registry, doc = globalThis.document, log = console, peers = () => [] }) {
    this.root = root;
    this.registry = registry;
    this.doc = doc;
    this.log = log;
    this.peers = peers;
    this.layers = [];
    this.generation = 0;
    this.viewport = { width: 0, height: 0 };
    this.stage = computeStage(null, 0, 0);
    this.stageSpec = null;
  }

  // apply は設定 (display.js の loadConfig の結果) どおりにレイヤーを組み直す。
  async apply(config) {
    const gen = ++this.generation;
    this.teardown();
    const display = config.display;
    const defaultScene = config.scenes.get(display.scene);
    this.stageSpec = defaultScene?.json.stage ?? null;
    this.stage = computeStage(this.stageSpec, this.viewport.width, this.viewport.height);

    const layers = display.layers.map((spec, i) => ({
      index: i, spec, el: null, inst: null, failed: false, boxes: [], hostWhen: false, shown: true,
    }));
    this.layers = layers;
    for (const layer of layers) {
      if (gen !== this.generation) return;
      await this.mountLayer(layer, config);
    }
  }

  async mountLayer(layer, config) {
    const { spec, index } = layer;
    const el = this.doc.createElement("div");
    el.className = "layer";
    el.dataset.use = spec.use;
    el.style.zIndex = String(index);
    this.root.appendChild(el);
    layer.el = el;
    const loader = Object.hasOwn(this.registry, spec.use) ? this.registry[spec.use] : null;
    if (!loader) {
      this.log.warn(`[pochi] レイヤー ${index}: プラグイン ${spec.use} は入っていないので飛ばします`);
      layer.failed = true;
      return;
    }
    const scene = config.scenes.get(spec.with.scene ?? config.display.scene) ?? null;
    const character = config.characters.get(spec.with.character ?? config.display.character) ?? null;
    const peers = this.peers;
    const ctx = {
      get peers() { return peers(); },
      params: spec.with,
      scene,
      character,
      stage: this.stage,
      stageBox: () => this.makeStageBox(layer),
      when: (cond, view) => evaluate(cond, view),
      pickState: (available, view) => pickState(available, view.state),
      log: (...args) => this.log.info(`[pochi:${spec.use}#${index}]`, ...args),
    };
    try {
      const mod = await loader();
      const plugin = mod.default;
      layer.hostWhen = spec.with.when !== undefined && plugin.handlesWhen !== true;
      layer.inst = (await plugin.mount(el, ctx)) ?? {};
    } catch (err) {
      this.fail(layer, "mount", err);
    }
  }

  // show はレイヤーを出す・隠す。隠れている間も update は呼び続ける (アニメーションの時計を飛ばさない)。
  show(layer, visible) {
    if (layer.shown === visible) return;
    layer.shown = visible;
    layer.el.style.display = visible ? "" : "none";
  }

  // makeStageBox は、stage の座標で描ける要素を作る (画面への拡大と位置はホストが合わせ続ける)。
  makeStageBox(layer) {
    const box = this.doc.createElement("div");
    box.className = "stage-box";
    layer.el.appendChild(box);
    layer.boxes.push(box);
    this.placeBox(box);
    return box;
  }

  placeBox(box) {
    const s = this.stage;
    box.style.width = `${s.width}px`;
    box.style.height = `${s.height}px`;
    box.style.transform = `translate(${s.offsetX}px, ${s.offsetY}px) scale(${s.scale})`;
    box.dataset.rendering = s.rendering;
  }

  update(view, dt) {
    for (const layer of this.layers) {
      if (layer.failed) continue;
      if (layer.hostWhen) this.show(layer, evaluate(layer.spec.with.when, view));
      if (!layer.inst?.update) continue;
      try {
        layer.inst.update(view, dt);
      } catch (err) {
        this.fail(layer, "update", err);
      }
    }
  }

  resize(width, height) {
    this.viewport = { width, height };
    const s = computeStage(this.stageSpec, width, height);
    Object.assign(this.stage, s); // ctx.stage は同じオブジェクトを指したまま、値だけ変える
    for (const layer of this.layers) {
      if (layer.failed) continue;
      for (const box of layer.boxes) this.placeBox(box);
      if (!layer.inst?.resize) continue;
      try {
        layer.inst.resize(width, height);
      } catch (err) {
        this.fail(layer, "resize", err);
      }
    }
  }

  fail(layer, phase, err) {
    layer.failed = true;
    this.log.error(`[pochi] レイヤー ${layer.index} (${layer.spec.use}) が ${phase} で失敗したので止めます:`, err);
    this.destroyLayer(layer);
  }

  destroyLayer(layer) {
    try {
      layer.inst?.destroy?.();
    } catch (err) {
      this.log.error(`[pochi] レイヤー ${layer.index} (${layer.spec.use}) の destroy が失敗しました:`, err);
    }
    layer.inst = null;
    layer.boxes = [];
    layer.el?.replaceChildren();
  }

  teardown() {
    for (const layer of this.layers) {
      this.destroyLayer(layer);
      layer.el?.remove();
    }
    this.layers = [];
  }
}
