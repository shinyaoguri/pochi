// 仲間全員が働く 1 つの舞台。名簿・状態・描画の時計を共有し、素材とプラグインの失敗は席ごとに扱う。
import { chooseColumns, under, BAND_FPS } from "./peers-page.js";
import { loadConfig, httpFetchJSON } from "./display.js";
import { createDisplayLoader } from "./display-loader.js";
import { Host } from "./host.js";
import { createPacer } from "./pacer.js";
import { buildView } from "./view.js";
import { STATES } from "./vocab.js";
import { registry as plugins } from "../plugins/registry.js";

// LAN では job を含む snapshot が届く。共通の舞台と ctx.peers には使う項目だけを写す。
export function seatView({ id, snapshot, connected }) {
  const online = connected === true && !!snapshot;
  const runners = online && Array.isArray(snapshot.runners) ? snapshot.runners : [];
  const host = online && snapshot.host;
  const name = snapshot?.machine?.displayName;
  return Object.freeze({
    id, name: typeof name === "string" && name ? name : id, connected: online,
    state: !online ? "offline" : STATES.includes(snapshot.state) ? snapshot.state : "idle",
    jobs: runners.filter(r => r?.status === "busy").length,
    host: host ? Object.freeze({ cpu: host.cpu, mem: host.mem, thermal: host.thermal }) : null,
  });
}

export function seatLayout(count, width, height) {
  const cols = chooseColumns(count, width, height, 1.35);
  const rows = Math.max(1, Math.ceil(count / cols));
  const w = Math.floor(width / cols);
  const h = Math.floor(height / rows);
  return Array.from({ length: count }, (_, i) => {
    const row = Math.floor(i / cols);
    const n = Math.min(cols, count - row * cols);
    return { x: Math.floor((width - w * n) / 2) + i % cols * w, y: row * h, w, h };
  });
}

const builtinBase = new URL("../builtin/", import.meta.url).href;
function loadMachine(agent, machine) {
  const prefix = machine && !machine.self ? "peers/" + encodeURIComponent(machine.id) + "/" : "";
  const displayBase = machine ? under(agent, prefix + "v1/display/") : null;
  return loadConfig({ fetchJSON: httpFetchJSON, displayBase, builtinBase });
}

// v1 の部屋の家具や座標は持ち込まない。各席に常に 1 匹置くため、最初の無条件の
// キャラクター層を使う。なければ既定のキャラクターを sprite で描く。
function actorConfig(config) {
  const layer = config.display.layers.find(l => ["sprite", "lottie"].includes(l.use) && !l.with.when)
    ?? { use: "sprite", with: {} };
  const actor = { ...layer, with: { ...layer.with, scene: "seat" } };
  const seat = { json: { stage: { width: 72, height: 68 }, character: { x: 36, y: 63 } } };
  return {
    display: { ...config.display, scene: "seat", layers: [actor] },
    scenes: new Map([["seat", seat]]), characters: config.characters,
  };
}

export function createWorkroom({
  root, document: doc, focus = false, agent = "/", readStats, registry = plugins,
  log = console, load = m => loadMachine(agent, m),
}) {
  function add(parent, cls, tag = "div") {
    const el = doc.createElement(tag);
    el.className = cls;
    return parent.appendChild(el);
  }

  const room = add(root, "workroom");
  const wall = add(room, "wall");
  const summary = add(wall, "summary");
  const floor = add(room, "floor");
  const panel = focus ? add(room, "details") : null;
  const seats = new Map();
  let order = [];
  let views = [];
  let builtin;
  const fallback = () => builtin ??= load(null);
  const pace = createPacer({ minIntervalMs: 1000 / BAND_FPS });
  const makeHost = el => new Host({ root: el, doc, registry, log, peers: () => views });

  function createSeat(machine) {
    const local = focus && machine.self;
    const el = add(floor, "seat");
    el.dataset.local = String(local);
    const desk = add(el, "desk");
    add(desk, "screen");
    const actor = add(desk, "actor");
    const tag = add(el, "tag");
    const name = add(tag, "who", "span");
    const count = add(tag, "jobs", "span");
    const details = local ? makeHost(panel) : null;
    let view = seatView(machine);
    let snapshot = null;
    let current = null;
    let stopped = false;
    let generation = 0;

    // 読み終わるまで今の 1 匹を残す。離脱・設定変更の後から届いた素材は捨てる。
    async function mount(config, standard, rev) {
      const gen = ++generation;
      const holder = doc.createElement("div");
      const host = makeHost(holder);
      host.resize(72, 68);
      await host.apply(actorConfig(config));
      if (stopped || gen !== generation || rev !== loader.wanted) {
        host.teardown();
        return;
      }
      if (host.layers[0].failed) {
        host.teardown();
        throw new Error("キャラクターを初期化できません");
      }
      current?.host.teardown();
      current = { host, standard };
      actor.replaceChildren(holder);
    }

    async function useDefault(rev) {
      try {
        const config = await fallback();
        if (stopped || rev !== loader.wanted) return;
        if (details && !details.layers.length) await showDetails(config);
        if (!current?.standard) await mount(config, true, rev);
      } catch (error) {
        log.error("[pochi] 標準素材を表示できません", error);
      }
    }

    async function showDetails(config) {
      const layers = config.display.layers.filter(l => ["cards", "usage", "stats", "doctor"].includes(l.use));
      await details.apply({ ...config, display: { ...config.display, layers } });
      details.resize(panel.clientWidth, panel.clientHeight);
    }

    const loader = createDisplayLoader({
      load: () => load(machine),
      async apply(config, rev) {
        if (details) await showDetails(config);
        if (!stopped) await mount(config, false, rev);
      },
      onError(error, rev) {
        log.warn("[pochi] この席は標準素材で描きます", error);
        return useDefault(rev);
      },
    });

    function show(state) {
      const next = seatView(state);
      view = !next.connected && !state.snapshot ? Object.freeze({ ...next, name: view.name }) : next;
      snapshot = local ? state.snapshot : null;
      el.dataset.connected = String(view.connected);
      el.dataset.busy = String(view.jobs > 0);
      name.textContent = (local ? "★ " : "") + view.name;
      count.textContent = view.connected ? view.jobs + " 件" : "つながりません";
      if (view.connected) loader.want(state.snapshot.sync?.revision ?? null);
      else if (!current && loader.wanted === undefined) useDefault(undefined);
    }

    return {
      el, show, get view() { return view; },
      resize({ x, y, w, h }) {
        Object.assign(el.style, { left: x + "px", top: y + "px", width: w + "px", height: h + "px" });
        const font = Math.max(9, Math.min(w / 11, h / 9, 30));
        el.style.fontSize = font + "px";
        const scale = Math.max(0, Math.min(w / 128, (h - 2.2 * font) / 76));
        // 横幅で大きさが決まる場合も、机と札を席の中央にまとめる。
        const gap = Math.floor((h - 2.2 * font - 76 * scale) / 2);
        el.style.transform = "translateY(" + -Math.max(0, gap) + "px)";
        desk.style.transform = "translateX(-50%) scale(" + scale + ")";
        details?.resize(panel.clientWidth, panel.clientHeight);
      },
      update(now, dt) {
        if (current) {
          current.host.update({ ...view, now }, dt);
          if (current.host.layers[0].failed && !current.standard) {
            current.host.teardown();
            current = null;
            useDefault(loader.wanted);
          }
        }
        if (!details) return;
        const full = buildView(snapshot, { connected: view.connected, now });
        const stats = details.layers.some(l => l.spec.use === "stats" && !l.failed);
        full.stats = readStats?.(now, full.connected && stats) ?? null;
        details.update(full, dt);
      },
      destroy() {
        stopped = true;
        loader.stop();
        current?.host.teardown();
        details?.teardown();
        el.remove();
      },
    };
  }

  function summarize() {
    views = Object.freeze(order.map(s => s.view));
    summary.textContent = views.filter(v => v.jobs > 0).length + " 匹が作業中";
  }

  function layout() {
    const boxes = seatLayout(order.length, floor.clientWidth, floor.clientHeight);
    order.forEach((seat, i) => seat.resize(boxes[i]));
  }

  function setMachines(machines) {
    const ids = new Set(machines.map(m => m.id));
    for (const [id, seat] of seats) {
      if (!ids.has(id)) {
        seat.destroy();
        seats.delete(id);
      }
    }
    order = machines.map(m => {
      if (!seats.has(m.id)) seats.set(m.id, createSeat(m));
      return seats.get(m.id);
    });
    summarize();
    layout();
  }

  return {
    setMachines, layout, summary,
    setState(state) {
      const seat = seats.get(state.id);
      if (!seat) return;
      seat.show(state);
      summarize();
    },
    disconnectAll() {
      for (const seat of order) seat.show({ id: seat.view.id, connected: false });
      summarize();
    },
    update(t) {
      const dt = pace(t);
      if (dt === null) return;
      const now = Date.now();
      const hour = new Date(now).getHours();
      const light = hour >= 6 && hour < 18 ? "day" : "night";
      if (wall.dataset.light !== light) wall.dataset.light = light;
      for (const seat of order) seat.update(now, dt);
    },
    destroy() {
      for (const seat of order) seat.destroy();
      readStats?.(Date.now(), false);
      room.remove();
    },
  };
}
