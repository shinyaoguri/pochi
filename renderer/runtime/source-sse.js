// エージェントの /v1/events を読む (docs/design/state-protocol.md)。EventSource が切断時に自動で再接続する。

// onDenied を渡すと、EventSource が再接続をあきらめたとき (200 以外が返ったとき) に理由を確かめる。
// 401 (閲覧のトークンが無効になった) なら onDenied を呼び、それ以外なら少し待ってつなぎ直す。別の端末から見るときに使う。
export function connectSSE(agentBase, { onSnapshot, onConnected, onDenied = null, retryMs = 5000 }) {
  let es = null;
  let timer = null;
  let stopped = false;

  function connect() {
    es = new EventSource(new URL("v1/events", agentBase));
    es.addEventListener("snapshot", (ev) => {
      let snap;
      try {
        snap = JSON.parse(ev.data);
      } catch {
        return;
      }
      onConnected(true);
      onSnapshot(snap);
    });
    es.addEventListener("error", () => {
      onConnected(false);
      if (es.readyState !== EventSource.CLOSED || stopped) return;
      if (onDenied) givenUp();
      else timer = setTimeout(connect, retryMs);
    });
  }

  async function givenUp() {
    const res = await fetch(new URL("v1/state", agentBase), { method: "HEAD" }).catch(() => null);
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
