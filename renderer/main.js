// 標準 renderer の入口。状態の入口 (エージェント / モック)・display/ の読み込み・ホストをつなぐ (docs/design/renderer.md)。

import { browserSource, treatGiver } from "./runtime/browser.js";
import { loadLab, mountLab } from "./runtime/lab/index.js";
import { Host } from "./runtime/host.js";
import { buildView, versionLabel } from "./runtime/view.js";
import { loadConfig, httpFetchJSON, describeFallbacks } from "./runtime/display.js";
import { createDisplayLoader } from "./runtime/display-loader.js";
import { connectSSE } from "./runtime/source-sse.js";
import { connectParent } from "./runtime/source-parent.js";
import { createStatsReader } from "./runtime/source-stats.js";
import { playScenario } from "./runtime/source-mock.js";
import { createPacer, frameInterval } from "./runtime/pacer.js";
import { registry } from "./plugins/registry.js";

const params = new URLSearchParams(location.search);
const mock = params.get("mock");
// ?source=parent なら、状態を同じオリジンの親 (一覧のページ peers.html) から受け取る (docs/decisions/0064)
const fromParent = !mock && params.get("source") === "parent";
// 親から状態を受け取る枠では、親が画面全体に 1 つだけ版を出す。
const version = fromParent ? null : document.getElementById("version");
const source = browserSource(new URL(location.href));
const { agent, login, stats } = source;
const builtinBase = new URL("builtin/", import.meta.url).href;
// モックのときはエージェントの display/ を読まず、同梱の素材だけで描く。
// ?display=<名前> を添えると、dev/displays/<名前>/ を display/ として読む (プラグインと display/ の試し書き用)
const devDisplay = mock ? params.get("display") : null;
if (devDisplay !== null && !/^[a-z0-9-]+$/.test(devDisplay)) throw new Error("display の名前が正しくありません");
const displayBase = mock
  ? devDisplay && new URL(`dev/displays/${devDisplay}/`, import.meta.url).href
  : new URL("v1/display/", agent).href;
const debug = params.has("debug") ? document.getElementById("debug") : null;
if (debug) debug.hidden = false;

const host = new Host({ root: document.getElementById("stage"), registry });
let lab;
let personality; // display.json の指定。無ければ undefined (マシン ID で決める)
async function show(config) {
  personality = config.display.personality;
  if (config.standardLab && params.get("layout") !== "classic") {
    if (lab) return;
    try {
      const images = await loadLab();
      host.teardown();
      lab = mountLab(document.getElementById("stage"), images, { giveTreat: mock ? null : treatGiver(source) });
      return;
    } catch (err) {
      console.warn("[pochi] 研究室の読み込みに失敗しました", err);
    }
  }
  lab?.destroy();
  lab = null;
  await host.apply(config);
}
const resize = () => host.resize(window.innerWidth, window.innerHeight);
window.addEventListener("resize", resize);
resize();
let snapshot = null;
let connected = false;
let shown = false; // 何かしらの設定を host に渡したか
let fallbackNote = ""; // 名前のパックが無く、標準で代えたもの (?debug にも出す)

// 読めなかったら直前の表示を保ち、一時的な失敗なら同じリビジョンを待ってから読み直す (runtime/display-loader.js)
const loader = createDisplayLoader({
  load: () => loadConfig({ fetchJSON: httpFetchJSON, displayBase, builtinBase }),
  async apply(config) {
    fallbackNote = describeFallbacks(config.fallbacks);
    if (fallbackNote) console.warn(`[pochi] 名前のパックが display/ にも同梱にも無いので、標準のもので代えます: ${fallbackNote}`);
    await show(config);
    shown = true;
  },
  async onError(err) {
    console.error("[pochi] display/ を読めませんでした。直前のものを使い続けます:", err);
    if (shown) return;
    // 1 度も読めていなければ、同梱の素材で描く
    try {
      await show(await loadConfig({ fetchJSON: httpFetchJSON, displayBase: null, builtinBase }));
      shown = true;
    } catch (e) {
      console.error("[pochi] 同梱の素材も読めませんでした:", e);
    }
  },
});

function onSnapshot(s) {
  snapshot = s;
  if (version) version.textContent = versionLabel(s);
  loader.want(s.sync?.revision ?? null);
}

function onConnected(c) {
  connected = c;
  if (!connected && version) version.textContent = "";
}

let readStats = null;
if (mock) {
  if (!/^[a-z0-9-]+$/.test(mock)) throw new Error("mock の名前が正しくありません");
  const scenario = await httpFetchJSON(new URL(`dev/scenarios/${mock}.json`, import.meta.url).href);
  if (!scenario) throw new Error(`筋書き ${mock} がありません`);
  readStats = (_, enabled) => enabled ? scenario.stats ?? null : null;
  playScenario(scenario, { onSnapshot, onConnected });
} else if (fromParent) {
  // 一覧のページの中。SSE は親が 1 本だけ読む。display/ は ?agent= の下 (仲間なら中継) から読む。集計は読まない
  connectParent({ onSnapshot, onConnected });
} else {
  const onDenied = login ? () => location.replace(new URL("login", agent)) : null;
  if (stats) readStats = createStatsReader(agent);
  connectSSE(agent, { onSnapshot, onConnected, onDenied });
}
if (loader.wanted === undefined) await loader.want(null);


// ?fps= があれば描く回数を落とす。ローカル表示の一覧のページが、仲間の帯の枠に付ける (docs/decisions/0065)。
// 無ければ毎フレーム描く (自分の枠・1 台分の表示・別の端末向けの一覧のページ・モック)
const pace = createPacer({ minIntervalMs: frameInterval(params.get("fps")), start: performance.now() });
function frame(t) {
  const dt = pace(t);
  if (dt === null) {
    requestAnimationFrame(frame);
    return;
  }
  const view = buildView(snapshot, { connected, now: Date.now() });
  view.stats = readStats?.(view.now, view.connected && host.layers.some((l) => l.spec.use === "stats" && !l.failed)) ?? null;
  if (lab) lab.update(view, dt, [], new Map([[view.machine?.id, personality]]));
  else host.update(view, dt);
  if (debug) debug.textContent = `${view.state}  jobs=${view.jobs}  cpu=${view.host?.cpu ?? "-"}  rev=${loader.loaded}${fallbackNote ? `  fallback: ${fallbackNote}` : ""}`;
  requestAnimationFrame(frame);
}
requestAnimationFrame(frame);
