// 標準 renderer の入口。状態の入口 (エージェント / モック)・display/ の読み込み・ホストをつなぐ (docs/design/renderer.md)。

import { Host } from "./runtime/host.js";
import { buildView } from "./runtime/view.js";
import { loadConfig, httpFetchJSON, describeFallbacks } from "./runtime/display.js";
import { connectSSE } from "./runtime/source-sse.js";
import { playScenario } from "./runtime/source-mock.js";
import { registry } from "./plugins/registry.js";

const params = new URLSearchParams(location.search);
const mock = params.get("mock");
const agent = new URL(params.get("agent") ?? "http://127.0.0.1:27624/", location.href);
const builtinBase = new URL("builtin/", import.meta.url).href;
// モックのときはエージェントの display/ を読まず、同梱の素材だけで描く
const displayBase = mock ? null : new URL("v1/display/", agent).href;
const debug = params.has("debug") ? document.getElementById("debug") : null;
if (debug) debug.hidden = false;

const host = new Host({ root: document.getElementById("stage"), registry });
const resize = () => host.resize(window.innerWidth, window.innerHeight);
window.addEventListener("resize", resize);
resize();
let snapshot = null;
let connected = false;
let revision; // 読み込んだ display/ のリビジョン (undefined はまだ読んでいない)
let loading = false;
let loaded = false;
let fallbackNote = ""; // 名前のパックが無く、標準で代えたもの (?debug にも出す)

async function reload(rev) {
  if (loading) return;
  loading = true;
  try {
    const config = await loadConfig({ fetchJSON: httpFetchJSON, displayBase, builtinBase });
    revision = rev;
    fallbackNote = describeFallbacks(config.fallbacks);
    if (fallbackNote) console.warn(`[pochi] 名前のパックが display/ にも同梱にも無いので、標準のもので代えます: ${fallbackNote}`);
    await host.apply(config);
    loaded = true;
  } catch (err) {
    console.error("[pochi] display/ を読めませんでした。直前のものを使い続けます:", err);
    revision = rev; // 同じリビジョンで読み直し続けない
    if (!loaded) {
      // 1 度も読めていなければ、同梱の素材で描く
      await host.apply(await loadConfig({ fetchJSON: httpFetchJSON, displayBase: null, builtinBase }));
      loaded = true;
    }
  } finally {
    loading = false;
  }
}

function onSnapshot(s) {
  snapshot = s;
  const rev = s.sync?.revision ?? null;
  if (rev !== revision) reload(rev);
}

if (mock) {
  if (!/^[a-z0-9-]+$/.test(mock)) throw new Error("mock の名前が正しくありません");
  const scenario = await httpFetchJSON(new URL(`dev/scenarios/${mock}.json`, import.meta.url).href);
  if (!scenario) throw new Error(`筋書き ${mock} がありません`);
  playScenario(scenario, { onSnapshot, onConnected: (c) => (connected = c) });
} else {
  // エージェントが配ったページ (別の端末から見ているとき) なら、トークンが無効になったら入れ直す画面へ移る。
  // 表示アプリと開発サーバーはオリジンが違うので、ここは通らない (docs/decisions/0033)
  const onDenied = agent.origin === location.origin ? () => location.replace(new URL("login", agent)) : null;
  connectSSE(agent, { onSnapshot, onConnected: (c) => (connected = c), onDenied });
}
if (revision === undefined) await reload(null);


let lastFrame = performance.now();
function frame(t) {
  const dt = Math.min(0.25, (t - lastFrame) / 1000);
  lastFrame = t;
  const view = buildView(snapshot, { connected, now: Date.now() });
  host.update(view, dt);
  if (debug) debug.textContent = `${view.state}  jobs=${view.jobs}  cpu=${view.host?.cpu ?? "-"}  rev=${revision}${fallbackNote ? `  fallback: ${fallbackNote}` : ""}`;
  requestAnimationFrame(frame);
}
requestAnimationFrame(frame);
