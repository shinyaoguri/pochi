// 仲間全員が働く 1 つの舞台。名簿・状態・描画の時計を共有し、素材とプラグインの失敗は席ごとに扱う。
import { chooseColumns, under, BAND_FPS } from "./peers-page.js";
import { loadConfig, httpFetchJSON } from "./display.js";
import { createDisplayLoader } from "./display-loader.js";
import { Host } from "./host.js";
import { createPacer } from "./pacer.js";
import { buildView } from "./view.js";
import { STATES } from "./vocab.js";
import { activities } from "./activities.js";
import { advance, roaming, roundAt } from "./roaming.js";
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

// キャラクターの舞台の大きさと足元 (絵のドット)
const ACTOR = { width: 72, height: 68, x: 36, y: 63 };
const MARKS = { nap: "Zz", chat: "…", run: "♪", chase: "!" };

// 席ごとの枠と、その中での文字・机の拡大率・席に着いたキャラクターの足元 (床の座標)。
// lift は、横幅で大きさが決まる場合も机と札を席の中央にまとめるために、席を持ち上げる分。
export function seatLayout(count, width, height) {
  const cols = chooseColumns(count, width, height, 1.35);
  const rows = Math.max(1, Math.ceil(count / cols));
  const w = Math.floor(width / cols);
  const h = Math.floor(height / rows);
  const font = Math.max(9, Math.min(w / 11, h / 9, 30));
  const scale = Math.max(0, Math.min(w / 128, (h - 2.2 * font) / 76));
  const lift = Math.max(0, Math.floor((h - 2.2 * font - 76 * scale) / 2));
  return Array.from({ length: count }, (_, i) => {
    const row = Math.floor(i / cols);
    const n = Math.min(cols, count - row * cols);
    const x = Math.floor((width - w * n) / 2) + i % cols * w, y = row * h;
    // 幅 120・高さ 68 の机を、札 (2em) の上の中央に置く
    const foot = { x: x + w / 2 + (ACTOR.x - 60) * scale, y: Math.max(0, y + h - lift - 2 * font - 5 * scale) };
    return { x, y, w, h, font, scale, lift, foot };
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
  const seat = { json: {
    stage: { width: ACTOR.width, height: ACTOR.height }, character: { x: ACTOR.x, y: ACTOR.y },
  } };
  return {
    display: { ...config.display, scene: "seat", layers: [actor] },
    scenes: new Map([["seat", seat]]), characters: config.characters,
  };
}

export function createWorkroom({
  root, document: doc, focus = false, agent = "/", readStats, registry = plugins,
  log = console, load = m => loadMachine(agent, m), clock = Date.now,
}) {
  function add(parent, cls, tag = "div") {
    const el = doc.createElement(tag);
    el.className = cls;
    return parent.appendChild(el);
  }

  // 変わっていない値を書いて、描き直しを起こさない
  function write(el, key, value) {
    if (el.style[key] !== value) el.style[key] = value;
  }

  const room = add(root, "workroom");
  const wall = add(room, "wall");
  const summary = add(wall, "summary");
  const floor = add(room, "floor");
  const panel = focus ? add(room, "details") : null;
  const seats = new Map();
  let order = [];
  let views = [];
  let boxes = [];
  let plan = { views: null, round: null, actions: new Map() };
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
    // 席を離れて歩くので、机の中には入れない。body は向きと姿勢、mark は頭の上の印
    const actor = add(el, "actor");
    const body = add(actor, "body");
    const mark = add(actor, "mark");
    const tag = add(el, "tag");
    const name = add(tag, "who", "span");
    const count = add(tag, "jobs", "span");
    const details = local ? makeHost(panel) : null;
    let view = seatView(machine);
    let snapshot = null;
    let current = null;
    let stopped = false;
    let generation = 0;
    let box = null;
    let at = null;       // 床の上のどこにいるか (roaming.js の advance の結果)
    let replace = false; // 前の床の座標は使えないので、次の描画で行き先に置き直す

    // 読み終わるまで今の 1 匹を残す。離脱・設定変更の後から届いた素材は捨てる。
    async function mount(config, standard, rev) {
      const gen = ++generation;
      const holder = doc.createElement("div");
      const host = makeHost(holder);
      host.resize(ACTOR.width, ACTOR.height);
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
      body.replaceChildren(holder);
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
      resize(next, changed) {
        details?.resize(panel.clientWidth, panel.clientHeight);
        if (!changed && box === next) return;
        box = next;
        replace = at !== null;
        const { x, y, w, h, font, scale, lift, foot } = box;
        Object.assign(el.style, { left: x + "px", top: y - lift + "px", width: w + "px", height: h + "px" });
        el.style.fontSize = font + "px";
        desk.style.transform = "translateX(-50%) scale(" + scale + ")";
        desk.style.zIndex = String(2 * Math.round(foot.y));
      },
      // 行き先へ 1 回分だけ動かす。手前にいる子と机ほど前に重ね、同じ奥行きなら子を机の前に出す
      move(goal, dt, t) {
        // 最初は席から歩き出す。切断した子の行き先は席なので、置き直すと席に戻る
        const from = replace ? goal : at ?? box.foot;
        replace = false;
        at = advance({ face: 1, low: false, ...from }, goal, dt, t);
        const { scale } = box;
        const x = Math.round(at.x - box.x - ACTOR.x * scale);
        const y = Math.round(at.y - box.y + box.lift - ACTOR.y * scale);
        const height = at.low ? (Math.floor(t / 1.5) % 2 ? 0.76 : 0.8) : 1;
        write(actor, "transform", `translate(${x}px, ${y}px) scale(${scale})`);
        write(actor, "zIndex", String(2 * Math.round(at.y) + 1));
        write(body, "transform", `translateY(${-at.hop}px) scale(${at.face}, ${height})`);
        const text = MARKS[at.mark] ?? "";
        if (mark.textContent !== text) mark.textContent = text;
      },
      update(now, dt) {
        if (current) {
          // 席へ戻る間は「仕事を受け取った」様子にする。件数とモニターは待たせない
          const state = view.state === "working" && !at?.arrived ? "picking_up" : view.state;
          current.host.update({ ...view, state, now }, dt);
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
    const next = seatLayout(order.length, floor.clientWidth, floor.clientHeight);
    const changed = JSON.stringify(next) !== JSON.stringify(boxes);
    if (changed) boxes = next;
    order.forEach((seat, i) => seat.resize(boxes[i], changed));
  }

  // 行動は、区間か誰かの状態が変わったときだけ選び直す
  function move(now, dt) {
    const { round, elapsed } = roundAt(now);
    if (plan.views !== views || plan.round !== round) plan = { views, round, actions: activities(views, round) };
    const goals = roaming(views.map(v => v.id), boxes, plan.actions, round, elapsed);
    for (const seat of order) seat.move(goals.get(seat.view.id), dt, elapsed);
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
      const now = clock();
      const hour = new Date(now).getHours();
      const light = hour >= 6 && hour < 18 ? "day" : "night";
      if (wall.dataset.light !== light) wall.dataset.light = light;
      move(now, dt);
      for (const seat of order) seat.update(now, dt);
    },
    destroy() {
      for (const seat of order) seat.destroy();
      readStats?.(clock(), false);
      room.remove();
    },
  };
}
