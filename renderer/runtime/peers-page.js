// 一覧のページ (peers.html) の中身: この Mac と仲間を、1 台ずつ iframe の renderer に並べる (docs/decisions/0064)。
// エージェントの /v1/peers/events を 1 本だけ読み、1 台ずつの状態を、その iframe へ postMessage で渡す
// (iframe の中は ?source=parent の renderer。runtime/source-parent.js)。DOM は外から渡す (テストが偽物を渡す)。
//
// 並べ方は 2 つ。既定は全員を同じ大きさの格子に (別の端末向けの待ち受けの入口)。focus なら、この Mac を大きく、仲間を帯に小さく並べる
// (ローカル表示の入口。docs/decisions/0065)。読み先 (agent) は既定で同じオリジン ("/")。ローカル表示は、この Mac の中の待ち受けを渡す。

import { READY, STATE } from "./source-parent.js";

// 1 台分の枠の縦横比の目安。標準の舞台は横長なので 16:9 に収まる大きさで比べる
const RATIO = 16 / 9;
// BAND は、focus のときに仲間の帯に充てる画面の割合 (下なら高さの、右なら幅の)。
export const BAND = 1 / 4;

// chooseColumns は、count 台を width × height に並べるとき、1 台分の枠に収まる (縦横比 ratio の) 大きさが
// 最も大きくなる列数を返す。同じ大きさなら、枠が正方形に近いほう (横長の画面に 2 台なら左右に並べる)。
export function chooseColumns(count, width, height, ratio = RATIO) {
  if (!(count > 1) || !(width > 0) || !(height > 0)) return 1;
  let best = 1;
  let bestSize = -1;
  let bestSkew = Infinity;
  for (let cols = 1; cols <= count; cols++) {
    const rows = Math.ceil(count / cols);
    const w = width / cols;
    const h = height / rows;
    const size = Math.min(w, h * ratio);
    const skew = Math.abs(Math.log(w / h));
    if (size > bestSize * (1 + 1e-9) || (size >= bestSize * (1 - 1e-9) && skew < bestSkew)) {
      best = cols;
      bestSize = size;
      bestSkew = skew;
    }
  }
  return best;
}

// focusLayout は、focus のときの並べ方を決める。peers 台の仲間を width × height に並べるとき、この Mac の枠 (self) と
// 仲間の帯 (band。列と行も) を返す。帯は下か右で、この Mac の枠の縦横比が ratio に近くなるほう (同じなら下)。仲間がいなければ帯は null。
export function focusLayout(peers, width, height, ratio = RATIO) {
  const full = { x: 0, y: 0, w: width, h: height };
  if (!(peers > 0) || !(width > 0) || !(height > 0)) return { self: full, band: null };
  const skew = (w, h) => Math.abs(Math.log(w / h / ratio));
  const bh = Math.round(height * BAND);
  const bw = Math.round(width * BAND);
  const bottom = skew(width, height - bh) <= skew(width - bw, height) + 1e-9;
  const self = bottom ? { x: 0, y: 0, w: width, h: height - bh } : { x: 0, y: 0, w: width - bw, h: height };
  const band = bottom ? { x: 0, y: height - bh, w: width, h: bh } : { x: width - bw, y: 0, w: bw, h: height };
  const cols = chooseColumns(peers, band.w, band.h, ratio);
  return { self, band: { ...band, cols, rows: Math.ceil(peers / cols) } };
}

// under は、読み先 agent の下の path。agent が同じオリジンのパス ("/") なら、パスのまま返す。
export function under(agent, path) {
  return /^[a-z][a-z0-9+.-]*:/i.test(agent) ? new URL(path, agent).href : agent.replace(/\/?$/, "/") + path;
}

// frameURL は、1 台分の renderer の URL (一覧のページからの相対)。この Mac は自分の /v1/display/ を、
// 仲間は中継 (<agent>peers/<ID>/v1/display/) を読む。状態は親から受け取る (?source=parent)。
// direct なら、この Mac の renderer は今までの 1 台分と同じく、自分でエージェントを読む (集計も出る。focus のとき)。
// fps を渡すと、その枠の描く回数を毎秒 fps 回までに落とす (?fps=。focus のときの仲間の帯)。
export function frameURL(machine, agent = "/", { direct = false, fps = 0 } = {}) {
  const base = machine.self ? under(agent, "") : under(agent, `peers/${encodeURIComponent(machine.id)}/`);
  const query = direct ? { agent: base } : { source: "parent", agent: base };
  if (fps > 0) query.fps = String(fps);
  return `index.html?${new URLSearchParams(query)}`;
}

// BAND_FPS は、focus のときの仲間の帯の枠が描く回数 (毎秒)。帯の枠は小さく、台数分の renderer が
// ランナーの Mac で常時動くので落とす。標準のスプライトの既定 (8fps) より細かい (docs/decisions/0065)
export const BAND_FPS = 10;

// label は、名前の札の文字。
export function label(state) {
  const name = state.snapshot?.machine?.displayName || state.id;
  return state.connected ? name : `${name} (つながりません)`;
}

// createPeersPage は、root の中に 1 台ずつ枠を並べる。focus なら、この Mac の枠を最初から作り
// (仲間の SSE が読めなくても出る)、仲間は帯 (band) に並べる。この Mac の枠には札を付けない。
export function createPeersPage({ root, document, origin, agent = "/", focus = false }) {
  const tiles = new Map(); // マシン ID → { el, frame, name, state, ready }。focus のときは仲間だけ
  let size = null;
  let self = null; // focus のときの、この Mac の枠 { el, frame }
  let band = null; // focus のときの、仲間の帯
  if (focus) {
    root.dataset.focus = "self";
    const el = document.createElement("div");
    el.className = "tile self";
    const frame = document.createElement("iframe");
    frame.title = "この Mac";
    frame.src = frameURL({ id: "", self: true }, agent, { direct: true });
    el.appendChild(frame);
    root.appendChild(el);
    band = document.createElement("div");
    band.className = "band";
    root.appendChild(band);
    self = { el, frame };
  }
  const container = band ?? root;

  function post(tile) {
    if (!tile.ready || !tile.state) return;
    tile.frame.contentWindow?.postMessage({ type: STATE, snapshot: tile.state.snapshot ?? null, connected: tile.state.connected === true }, origin);
  }

  function show(tile, state) {
    tile.state = state;
    tile.name.textContent = label(state);
    tile.el.dataset.connected = String(state.connected === true);
    post(tile);
  }

  // setMachines は、並べるマシンを入れ替える。残るマシンの iframe は作り直さない (DOM の中で動かすと読み込み直すので、並びは order で変える)
  function setMachines(all) {
    // focus のときのこの Mac は、最初に作った枠のまま
    const machines = focus ? all.filter((m) => !m.self) : all;
    const ids = new Set(machines.map((m) => m.id));
    for (const [id, tile] of tiles) {
      if (!ids.has(id)) {
        tile.el.remove();
        tiles.delete(id);
      }
    }
    machines.forEach((m, i) => {
      let tile = tiles.get(m.id);
      if (!tile) {
        const el = document.createElement("div");
        el.className = "tile";
        const frame = document.createElement("iframe");
        frame.title = m.id;
        frame.src = frameURL(m, agent, { fps: focus ? BAND_FPS : 0 });
        const name = document.createElement("div");
        name.className = "name";
        name.textContent = m.id;
        el.appendChild(frame);
        el.appendChild(name);
        container.appendChild(el);
        tile = { el, frame, name, state: null, ready: false };
        tiles.set(m.id, tile);
      }
      tile.el.style.order = String(i);
    });
    root.dataset.count = String(tiles.size);
    if (size) layout(...size);
  }

  // setState は 1 台の状態を受け取り、名前の札を直して、その iframe へ渡す。
  function setState(state) {
    const tile = tiles.get(state.id);
    if (tile) show(tile, state);
  }

  // disconnectAll は、一覧のページの SSE が切れたとき、全員をつながっていない表示にする。
  function disconnectAll() {
    for (const tile of tiles.values()) {
      if (tile.state?.connected) show(tile, { ...tile.state, connected: false });
    }
  }

  // onMessage は window の message を受ける。読み込んだ iframe からの READY に、最新の状態を返す。
  function onMessage(ev) {
    if (ev.origin !== origin || ev.data?.type !== READY) return;
    for (const tile of tiles.values()) {
      if (ev.source && tile.frame.contentWindow === ev.source) {
        tile.ready = true;
        post(tile);
      }
    }
  }

  function layout(width, height) {
    size = [width, height];
    if (focus) {
      layoutFocus(width, height);
      return;
    }
    const cols = chooseColumns(tiles.size, width, height);
    const rows = Math.max(1, Math.ceil(tiles.size / cols));
    root.style.gridTemplateColumns = `repeat(${cols}, minmax(0, 1fr))`;
    root.style.gridTemplateRows = `repeat(${rows}, minmax(0, 1fr))`;
  }

  function layoutFocus(width, height) {
    const f = focusLayout(tiles.size, width, height);
    place(self.el.style, f.self);
    band.style.display = f.band ? "grid" : "none";
    if (!f.band) return;
    place(band.style, f.band);
    band.style.gridTemplateColumns = `repeat(${f.band.cols}, minmax(0, 1fr))`;
    band.style.gridTemplateRows = `repeat(${f.band.rows}, minmax(0, 1fr))`;
  }

  return { setMachines, setState, disconnectAll, onMessage, layout, tiles, self, band };
}

function place(style, box) {
  style.left = `${box.x}px`;
  style.top = `${box.y}px`;
  style.width = `${box.w}px`;
  style.height = `${box.h}px`;
}

// connectPeerEvents は、読み先 agent の /v1/peers/events を読む。EventSource が再接続をあきらめたら理由を確かめ、
// 401 (閲覧のトークンが無効になった) で onDenied があればそれを呼び、それ以外なら少し待ってつなぎ直す (runtime/source-sse.js と同じ)。
// 仲間の口を持たない古いエージェント (404) にも、つなぎ直し続ける (focus のときは、この Mac の枠は出ている)。
export function connectPeerEvents({ agent = "/", onMachines, onState, onDisconnected, onDenied = null, retryMs = 5000 }) {
  let es = null;
  let timer = null;
  let stopped = false;
  const parse = (data) => {
    try {
      return JSON.parse(data);
    } catch {
      return null;
    }
  };

  function connect() {
    es = new EventSource(under(agent, "v1/peers/events"));
    es.addEventListener("peers", (ev) => {
      const list = parse(ev.data)?.machines;
      if (Array.isArray(list) && list.every((m) => typeof m?.id === "string")) onMachines(list);
    });
    es.addEventListener("peer", (ev) => {
      const state = parse(ev.data);
      if (typeof state?.id === "string") onState(state);
    });
    es.addEventListener("error", () => {
      onDisconnected();
      if (es.readyState === EventSource.CLOSED) givenUp();
    });
  }

  async function givenUp() {
    const res = await fetch(under(agent, "v1/state"), { method: "HEAD" }).catch(() => null);
    if (stopped) return;
    if (res?.status === 401 && onDenied) {
      onDenied();
      return;
    }
    timer = setTimeout(connect, retryMs);
  }

  connect();
  return () => {
    stopped = true;
    clearTimeout(timer);
    es.close();
  };
}
