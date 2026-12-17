// 一覧のページの入口 (docs/decisions/0064)。別の端末向けの待ち受けの / から来る。
// この Mac と仲間を 1 台ずつ iframe の renderer に並べ、状態は 1 本の SSE で読んで渡す (runtime/peers-page.js)。

import { createPeersPage, connectPeerEvents } from "./runtime/peers-page.js";

const page = createPeersPage({ root: document.getElementById("peers"), document, origin: location.origin });
window.addEventListener("message", page.onMessage);
const resize = () => page.layout(window.innerWidth, window.innerHeight);
window.addEventListener("resize", resize);
resize();

connectPeerEvents({
  onMachines: page.setMachines,
  onState: page.setState,
  onDisconnected: page.disconnectAll,
  // トークンが作り直されたら、入れ直す画面へ移る
  onDenied: () => location.replace("/login"),
});
