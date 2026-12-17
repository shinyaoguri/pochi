// 一覧のページの入口 (docs/decisions/0064)。別の端末向けの待ち受けの / から来る。
// この Mac と仲間を 1 台ずつ iframe の renderer に並べ、状態は 1 本の SSE で読んで渡す (runtime/peers-page.js)。
//
// クエリ (docs/design/renderer.md):
//   ?agent=<URL>  読み先のエージェント。既定は同じオリジン。表示アプリは、この Mac の中の待ち受けを渡す
//   ?focus=self   この Mac を大きく、仲間を帯に小さく並べる (表示アプリ。docs/decisions/0065)

import { createPeersPage, connectPeerEvents, under } from "./runtime/peers-page.js";

const params = new URLSearchParams(location.search);
const agent = params.get("agent") ?? "/";
const focus = params.get("focus") === "self";
const page = createPeersPage({ root: document.getElementById("peers"), document, origin: location.origin, agent, focus });
window.addEventListener("message", page.onMessage);
const resize = () => page.layout(window.innerWidth, window.innerHeight);
window.addEventListener("resize", resize);
resize();

// 入れ直す画面があるのは、エージェントが配ったページ (同じオリジン) のときだけ (表示アプリには無い)
const sameOrigin = new URL(agent, location.href).origin === location.origin;
connectPeerEvents({
  agent,
  onMachines: page.setMachines,
  onState: page.setState,
  onDisconnected: page.disconnectAll,
  // トークンが作り直されたら、入れ直す画面へ移る
  onDenied: sameOrigin ? () => location.replace(new URL(under(agent, "login"), location.href)) : null,
});
