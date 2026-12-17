// 一覧のページ (peers.html) の中身: この Mac と仲間を、1 台ずつ iframe の renderer に並べる (docs/decisions/0064)。
// エージェントの /v1/peers/events を 1 本だけ読み、1 台ずつの状態を、その iframe へ postMessage で渡す
// (iframe の中は ?source=parent の renderer。runtime/source-parent.js)。DOM は外から渡す (テストが偽物を渡す)。

import { READY, STATE } from "./source-parent.js";

// 1 台分の枠の縦横比の目安。標準の舞台は横長なので 16:9 に収まる大きさで比べる
const RATIO = 16 / 9;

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

// frameURL は、1 台分の renderer の URL。この Mac は自分の /v1/display/ を、仲間は中継 (/peers/<ID>/v1/display/) を読む。
export function frameURL(machine) {
  const agent = machine.self ? "/" : `/peers/${encodeURIComponent(machine.id)}/`;
  return `/?${new URLSearchParams({ source: "parent", agent })}`;
}

// label は、名前の札の文字。
export function label(state) {
  const name = state.snapshot?.machine?.displayName || state.id;
  return state.connected ? name : `${name} (つながりません)`;
}

// createPeersPage は、root の中に 1 台ずつ枠を並べる。
export function createPeersPage({ root, document, origin }) {
  const tiles = new Map(); // マシン ID → { el, frame, name, state, ready }
  let size = null;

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
  function setMachines(machines) {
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
        frame.src = frameURL(m);
        const name = document.createElement("div");
        name.className = "name";
        name.textContent = m.id;
        el.appendChild(frame);
        el.appendChild(name);
        root.appendChild(el);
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
    const cols = chooseColumns(tiles.size, width, height);
    const rows = Math.max(1, Math.ceil(tiles.size / cols));
    root.style.gridTemplateColumns = `repeat(${cols}, minmax(0, 1fr))`;
    root.style.gridTemplateRows = `repeat(${rows}, minmax(0, 1fr))`;
  }

  return { setMachines, setState, disconnectAll, onMessage, layout, tiles };
}

// connectPeerEvents は /v1/peers/events を読む。EventSource が再接続をあきらめたら理由を確かめ、
// 401 (閲覧のトークンが無効になった) なら onDenied を呼び、それ以外なら少し待ってつなぎ直す (runtime/source-sse.js と同じ)。
export function connectPeerEvents({ onMachines, onState, onDisconnected, onDenied, retryMs = 5000 }) {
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
    es = new EventSource("/v1/peers/events");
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
    const res = await fetch("/v1/state", { method: "HEAD" }).catch(() => null);
    if (stopped) return;
    if (res?.status === 401) {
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
