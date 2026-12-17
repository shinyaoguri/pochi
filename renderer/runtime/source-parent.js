// 一覧のページ (peers.html) の中に並べた renderer が、状態を親から受け取る入口 (?source=parent。docs/decisions/0064)。
// 親は同じオリジンの一覧のページで、SSE を 1 本だけ読み、1 台ずつの状態を postMessage で渡す。
// 同じオリジンの親から届いたものだけを受け取り、読み込んだら親へ READY を送る (親は、それを受けて最新の状態を送る)。

export const READY = "pochi:ready";
export const STATE = "pochi:state";

export function connectParent({ onSnapshot, onConnected, win = globalThis.window }) {
  const parent = win.parent;
  const origin = win.location.origin;
  if (!parent || parent === win) {
    // 単独で開かれた。状態は届かないので、つながっていない表示のままにする
    onConnected(false);
    return () => {};
  }
  const listener = (ev) => {
    if (ev.source !== parent || ev.origin !== origin) return;
    const data = ev.data;
    if (data === null || typeof data !== "object" || data.type !== STATE) return;
    onConnected(data.connected === true);
    const snap = data.snapshot;
    if (snap !== null && typeof snap === "object" && !Array.isArray(snap)) onSnapshot(snap);
  };
  win.addEventListener("message", listener);
  parent.postMessage({ type: READY }, origin);
  return () => win.removeEventListener("message", listener);
}
