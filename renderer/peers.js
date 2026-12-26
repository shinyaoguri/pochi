// 一覧のページの入口。複数台なら仕事部屋、?layout=classic なら格子・帯 (ADR-0069)。
import { browserSource, treatGiver } from "./runtime/browser.js";
import { connectPeerEvents, under } from "./runtime/peers-page.js";
import { createPeersDisplay } from "./runtime/peers-display.js";

const params = new URLSearchParams(location.search);
const agent = params.get("agent") ?? "/";
const source = browserSource(new URL(location.href), "/");
const { focus, login } = source;
const page = createPeersDisplay({
  root: document.getElementById("peers"), document, origin: location.origin, agent, focus,
  version: document.getElementById("version"),
  giveTreat: treatGiver(source),
  classic: params.get("layout") === "classic",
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
  onDenied: login ? () => location.replace(new URL(under(agent, "login"), location.href)) : null,
});
