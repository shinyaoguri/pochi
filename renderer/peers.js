// 一覧のページの入口。複数台なら仕事部屋、?layout=classic なら格子・帯 (ADR-0069)。
import { connectPeerEvents, under } from "./runtime/peers-page.js";
import { createPeersDisplay } from "./runtime/peers-display.js";
import { createStatsReader } from "./runtime/source-stats.js";

const params = new URLSearchParams(location.search);
const agent = params.get("agent") ?? "/";
const focus = params.get("focus") === "self";
const base = new URL(agent, location.href);
const sameOrigin = base.origin === location.origin;
const local = !sameOrigin && ["127.0.0.1", "localhost", "[::1]"].includes(base.hostname);
const page = createPeersDisplay({
  root: document.getElementById("peers"), document, origin: location.origin, agent, focus,
  version: document.getElementById("version"),
  classic: params.get("layout") === "classic",
  readStats: focus && local ? createStatsReader(base) : null,
});
window.addEventListener("message", page.onMessage);
const resize = () => page.layout(window.innerWidth, window.innerHeight);
window.addEventListener("resize", resize);
resize();

connectPeerEvents({
  agent,
  onMachines: page.setMachines,
  onState: page.setState,
  onDisconnected: page.disconnectAll,
  // トークンが作り直されたら、入れ直す画面へ移る
  onDenied: sameOrigin ? () => location.replace(new URL(under(agent, "login"), location.href)) : null,
});
