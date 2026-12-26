// この Mac の部屋。机は持ち主の 1 つだけで、仕事の無い仲間が遊びに来る (ADR-0069 の追記)。
// 名簿・状態・描画の時計を共有し、素材とプラグインの失敗は 1 匹ごとに扱う。
import { loadLab, mountLab } from "./lab/index.js";
import { under, BAND_FPS } from "./peers-page.js";
import { loadConfig, httpFetchJSON } from "./display.js";
import { createDisplayLoader } from "./display-loader.js";
import { Host } from "./host.js";
import { createPacer } from "./pacer.js";
import { buildView } from "./view.js";
import { STATES } from "./vocab.js";
import { activities } from "./activities.js";
import { coats, coatFilter } from "./lab/coat.js";
import { createGreetings } from "./greeting.js";
import { ACTOR, advance, roaming, roomLayout, roundAt } from "./roaming.js";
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

const ARRIVING_MS = 3000; // 開いた直後に届いた仲間は、戸口からではなく最初から部屋にいたことにする
const MARKS = { nap: "Zz", chat: "…", run: "♪", chase: "!", greet: "♥" };

// 壁に置くものと、持ち主の吹き出しの枠 (px)。吹き出しは持ち主の頭の上から上へ伸びる。
// 時計・板・吹き出しは互いに重ならず、板と吹き出しは机のモニターにもかからない。
// talks は吹き出しを使うか (使わない LAN の一覧では、狭い部屋の窓をその分だけ広く取る)。
// 横長なら左から窓・時計・吹き出しと戸口・留守の板。狭ければ時計を左上、板を右上にし、窓は空きがあれば時計の下に置く。
export function wallLayout(room, talks = true) {
  const { width, wall, home, scale, guest, font } = room;
  const pad = wall * 0.06, unit = wall / 95;
  const door = { x: home.x - 20 * guest, y: wall - 70 * guest, w: 40 * guest, h: 70 * guest };
  const top = Math.max(0, home.y - 60 * scale); // 持ち主の頭の上
  const screen = Math.max(0, home.y - 74 * scale); // モニターの上

  const side = door.x + door.w + pad;
  const say = { w: Math.min(21 * font, side - 2 * pad) };
  Object.assign(say, { x: side - pad - say.w, y: pad, h: Math.max(0, top - pad) });
  let window = { x: 1.5 * pad, y: wall * 0.2, w: 64 * unit, h: 44 * unit };
  let shelf = null;
  const size = Math.min(wall * 0.2, (say.x - window.x - window.w - 2 * pad) / 3.1);
  if (size >= wall * 0.13) {
    const clock = { w: 3.1 * size, h: 1.6 * size, y: wall * 0.18, font: size };
    if (say.x - window.x - window.w - clock.w >= 46 * unit + 3 * pad) {
      shelf = { x: pad, y: wall - 70 * unit, w: 44 * unit, h: 70 * unit };
      window.x = shelf.x + shelf.w + 1.5 * pad;
    }
    clock.x = (window.x + window.w + say.x - clock.w) / 2;
    return { window, clock, door, shelf, say, board: { x: side, y: pad, w: Math.max(0, width - pad - side), h: Math.max(0, screen - 2 * pad) } };
  }
  // 狭い部屋。時計と板を上に並べ、吹き出しは時計とぶつかればその下を使う
  const clockFont = Math.min(wall * 0.2, width * 0.42 / 3.1);
  const clock = { x: pad, y: pad, w: 3.1 * clockFont, h: 1.6 * clockFont, font: clockFont };
  const under = clock.y + clock.h + pad / 2;
  const small = Math.min(((talks ? Math.min(say.x, door.x) : door.x) - 2 * pad) / 64, (wall * 0.9 - under) / 44);
  window = small >= 1.5 ? { x: pad, y: under, w: 64 * small, h: 44 * small } : null;
  if (say.x < clock.x + clock.w + pad) Object.assign(say, { y: under, h: Math.max(0, top - under) });
  const left = Math.max(clock.x + clock.w, say.x + say.w) + pad;
  return { window, clock, door, shelf, say, board: { x: left, y: pad, w: Math.max(0, width - pad - left), h: Math.max(0, screen - 2 * pad) } };
}

// 板の列数と文字の大きさ。n 匹の名前と件数が収まる中で、最も大きい文字にする。
export function boardLayout(n, width, height) {
  let best = { cols: 1, font: 0 };
  for (let cols = 1; cols <= 4; cols++) {
    const font = Math.min(height / (Math.ceil(n / cols) * 1.5 + 2.6), width / (cols * 10 + 1.6), 22);
    if (font > best.font) best = { cols, font };
  }
  return best;
}

const DAYS = "日月火水木金土";
export function clockText(now) {
  const d = new Date(now);
  return {
    time: d.getHours() + ":" + String(d.getMinutes()).padStart(2, "0"),
    date: `${d.getMonth() + 1} 月 ${d.getDate()} 日 (${DAYS[d.getDay()]})`,
  };
}

const builtinBase = new URL("../builtin/", import.meta.url).href;
function loadMachine(agent, machine) {
  const prefix = machine && !machine.self ? "peers/" + encodeURIComponent(machine.id) + "/" : "";
  const displayBase = machine ? under(agent, prefix + "v1/display/") : null;
  return loadConfig({ fetchJSON: httpFetchJSON, displayBase, builtinBase });
}

// v1 の部屋の家具や座標は持ち込まない。1 台に 1 匹を描くため、最初の無条件の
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

// 留守の理由。部屋にいる子と、この部屋の持ち主は null
function absence(view) {
  if (!view.connected) return "切断中";
  if (view.jobs > 0) return view.jobs + " 件";
  return view.state === "offline" ? "GitHub 切断" : null;
}

export function createWorkroom({
  root, document: doc, focus = false, agent = "/", registry = plugins,
  log = console, load = m => loadMachine(agent, m), clock = Date.now,
  labRenderer = { loadLab, mountLab }, giveTreat = null,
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
  function print(el, text) {
    if (el.textContent !== text) el.textContent = text;
  }
  function place(el, box) {
    write(el, "display", box ? "" : "none");
    if (box) for (const [key, v] of [["left", box.x], ["top", box.y], ["width", box.w], ["height", box.h]]) write(el, key, v + "px");
  }

  const roomEl = add(root, "workroom");
  const wall = add(roomEl, "wall");
  const items = { window: add(wall, "window"), shelf: add(wall, "shelf"), door: add(wall, "door"), clock: add(wall, "clock") };
  const time = add(items.clock, "time");
  const date = add(items.clock, "date");
  const board = add(wall, "board");
  const deskEl = add(roomEl, "desk");
  add(deskEl, "screen");
  add(roomEl, "dusk");
  const say = focus ? add(roomEl, "say") : null;
  const seats = new Map();
  let order = [];
  let views = [];
  let owner, lab, images;
  let room = roomLayout(0, 0, 0);
  let walls = wallLayout(room, focus);
  let opened = null;
  let plan = { views: null, round: null, actions: new Map() };
  const greetings = createGreetings();
  let looks = new Map(); // マシン ID → 毛色とバンダナ
  const personalities = new Map(); // マシン ID → display.json の personality。指定の無い子は入れない
  let builtin;
  const fallback = () => builtin ??= load(null);
  const pace = createPacer({ minIntervalMs: 1000 / BAND_FPS });
  const makeHost = el => new Host({ root: el, doc, registry, log, peers: () => views });

  function createSeat(machine) {
    const own = machine.self === true;
    const el = add(roomEl, "pal");
    el.dataset.own = String(own);
    // body は向きと姿勢、mark は頭の上の印。名札は絵の大きさに合わせて縮めない
    const actor = add(el, "actor");
    const body = add(actor, "body");
    const mark = add(actor, "mark");
    const tag = add(el, "tag");
    const name = add(tag, "who", "span");
    const count = add(tag, "jobs", "span");
    const details = own && say ? makeHost(say) : null;
    let view = seatView(machine);
    let snapshot = null;
    let current = null;
    let stopped = false;
    let generation = 0;
    let at = null;       // 部屋のどこにいるか (roaming.js の advance の結果)。留守なら null
    let replace = false; // 前の部屋の座標は使えないので、次の描画で行き先に置き直す
    write(el, "display", "none");
    el.addEventListener("click", ev => {
      const box = actor.getBoundingClientRect();
      greetings.greet(machine.id, ev.clientX < box.left + box.width / 2 ? -1 : 1);
    });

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
      current = { host, standard, lab: config.standardLab };
      if (config.standardLab && !images) labRenderer.loadLab().then(value => { images = value; }, err => log.warn("[pochi] 研究室を読み込めません", err));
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

    // 吹き出しと、設定の抜けの印だけを出す。負荷と集計は 1 台の表示と pochi stats で見る
    async function showDetails(config) {
      const layers = config.display.layers.filter(l => ["cards", "doctor"].includes(l.use));
      await details.apply({ ...config, display: { ...config.display, layers } });
      details.resize(room.width, room.height);
    }

    const loader = createDisplayLoader({
      load: () => load(machine),
      async apply(config, rev) {
        choose(machine.id, config.display.personality);
        if (details) await showDetails(config);
        if (!stopped) await mount(config, false, rev);
      },
      onError(error, rev) {
        log.warn("[pochi] このキャラクターは標準素材で描きます", error);
        return useDefault(rev);
      },
    });

    function show(state) {
      const next = seatView(state);
      view = !next.connected && !state.snapshot ? Object.freeze({ ...next, name: view.name }) : next;
      snapshot = own ? state.snapshot : null;
      el.dataset.connected = String(view.connected);
      print(name, view.name);
      print(count, own ? absence(view) ?? "" : "");
      if (own) deskEl.dataset.busy = String(view.jobs > 0);
      if (view.connected) loader.want(state.snapshot.sync?.revision ?? null);
      else if (!current && loader.wanted === undefined) useDefault(undefined);
    }

    return {
      el, show, get view() { return view; },
      get standardLab() { return current?.lab; },
      localView(now) { return { ...buildView(snapshot, { connected: view.connected, now }), machine: { id: view.id } }; },
      // 標準の柴犬だけ毛色を変える。独自のキャラクターはパックの色のまま
      dress(coat) { write(body, "filter", current?.standard || current?.lab ? coatFilter(coat) : ""); },
      resize() {
        details?.resize(room.width, room.height);
        replace = true;
      },
      // 行き先へ 1 回分だけ動かす。look は触れた人のいる側で、応える間は足を止めて向き直る。手前にいる子と机ほど前に重ね、同じ奥行きなら子を机の前に出す
      move(goal, dt, t, early, look) {
        if (goal.out && (!at || replace)) at = null; // 留守のまま。部屋の大きさが変わったら、帰る途中でも帰ったことにする
        else {
          const from = replace || !at && (own || early) ? goal : at ?? room.door;
          at = advance({ face: 1, low: false, ...from }, look ? { ...goal, hold: true } : goal, dt, t, room.desk);
          if (look) Object.assign(at, { face: look, low: false, mark: "greet" });
          if (goal.out && at.arrived) at = null;
        }
        replace = false;
        write(el, "display", at ? "" : "none");
        if (!at) return;
        const scale = own ? room.scale : room.guest;
        const x = Math.round(at.x), y = Math.round(at.y);
        const height = at.low ? (Math.floor(t / 1.5) % 2 ? 0.76 : 0.8) : 1;
        write(actor, "transform", `translate(${Math.round(x - ACTOR.x * scale)}px, ${Math.round(y - ACTOR.y * scale)}px) scale(${scale})`);
        write(actor, "zIndex", String(2 * y + 1));
        write(body, "transform", `translateY(${-at.hop}px) scale(${at.face}, ${height})`);
        write(tag, "transform", `translate(${x}px, ${Math.round(y + 3 * scale)}px) translateX(-50%)`);
        print(mark, MARKS[at.mark] ?? "");
      },
      update(now, dt) {
        if (current && at) {
          // 机へ戻る間・帰る間は「仕事を受け取った」様子にする。件数とモニターは待たせない
          const state = view.state === "working" && !at.arrived ? "picking_up" : view.state;
          current.host.update({ ...view, state, now }, dt);
          if (current.host.layers[0].failed && !current.standard) {
            current.host.teardown();
            current = null;
            useDefault(loader.wanted);
          }
        }
        details?.update(buildView(snapshot, { connected: view.connected, now }), dt);
      },
      destroy() {
        stopped = true;
        loader.stop();
        choose(machine.id, undefined);
        current?.host.teardown();
        details?.teardown();
        el.remove();
      },
    };
  }

  // 性格の指定を覚える。変わったら、区間の途中でも次の描画で行動を選び直す
  function choose(id, personality) {
    if (personalities.get(id) === personality) return;
    if (personality === undefined) personalities.delete(id);
    else personalities.set(id, personality);
    plan.views = null;
  }

  // 留守の仲間を壁の板に出す。誰も留守でなければ板ごと隠す
  function summarize() {
    views = Object.freeze(order.map(s => s.view));
    const away = views.filter(v => v.id !== owner && absence(v));
    const { cols, font } = boardLayout(away.length, walls.board.w, walls.board.h);
    write(board, "display", away.length ? "" : "none");
    write(board, "left", walls.board.x + "px");
    write(board, "top", walls.board.y + "px");
    write(board, "fontSize", font + "px");
    write(board, "gridTemplateColumns", `repeat(${cols}, minmax(0, 9.4em))`);
    const text = JSON.stringify(away.map(v => [v.name, absence(v)]));
    if (board.dataset.text === text) return;
    board.dataset.text = text;
    board.replaceChildren();
    print(add(board, "title"), "いま留守の子");
    for (const v of away) {
      const row = add(board, "row");
      row.dataset.busy = String(v.jobs > 0);
      print(add(row, "who", "span"), v.name);
      print(add(row, "jobs", "span"), absence(v));
    }
  }

  function layout() {
    const next = roomLayout(order.length, roomEl.clientWidth, roomEl.clientHeight);
    if (JSON.stringify(next) === JSON.stringify(room)) return;
    const resized = next.width !== room.width || next.height !== room.height || next.scale !== room.scale;
    room = next;
    walls = wallLayout(room, focus);
    write(roomEl, "fontSize", room.font + "px");
    roomEl.style.setProperty?.("--tag", 46 * room.guest + "px"); // 並んで話す 2 匹の名札が重ならない幅
    write(wall, "height", room.wall + "px");
    for (const key of ["window", "shelf", "door", "clock"]) place(items[key], walls[key]);
    write(items.clock, "fontSize", walls.clock.font + "px");
    write(deskEl, "transform", `translate(${Math.round(room.home.x)}px, ${Math.round(room.home.y)}px) scale(${room.scale})`);
    write(deskEl, "zIndex", String(2 * Math.round(room.home.y)));
    if (say) place(say, walls.say);
    if (resized) for (const seat of order) seat.resize();
  }

  // 行動は、区間・誰かの状態・性格の指定が変わったときだけ選び直す
  function move(now, dt) {
    const { round, elapsed } = roundAt(now);
    opened ??= now;
    if (plan.views !== views || plan.round !== round) plan = { views, round, actions: activities(views, round, personalities) };
    const goals = roaming(views, owner, room, plan.actions, round, elapsed);
    for (const seat of order) seat.move(goals.get(seat.view.id), dt, elapsed, now - opened < ARRIVING_MS, greetings.step(seat.view, dt));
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
    looks = coats(machines.map(m => m.id));
    owner = machines.find(m => m.self)?.id;
    layout();
    summarize();
  }

  return {
    setMachines,
    layout() {
      layout();
      summarize();
    },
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
      if (images && seats.has(owner) && order.every(s => s.standardLab)) {
        if (!lab) {
          roomEl.style.display = "none";
          lab = labRenderer.mountLab(root, images, { giveTreat });
        }
        lab.update(seats.get(owner).localView(now), dt, views, personalities);
        return;
      }
      if (lab) {
        lab.destroy();
        lab = null;
        roomEl.style.display = "";
        // 非表示中の名簿変更やリサイズでは部屋の寸法が 0 になる。
        layout();
        summarize();
      }
      const hour = new Date(now).getHours();
      const light = hour >= 6 && hour < 18 ? "day" : "night";
      if (roomEl.dataset.light !== light) roomEl.dataset.light = light;
      const text = clockText(now);
      print(time, text.time);
      print(date, text.date);
      move(now, dt);
      for (const seat of order) {
        seat.dress(looks.get(seat.view.id));
        seat.update(now, dt);
      }
    },
    destroy() {
      for (const seat of order) seat.destroy();
      lab?.destroy();
      roomEl.remove();
    },
  };
}
