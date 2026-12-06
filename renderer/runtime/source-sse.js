// エージェントの /v1/events を読む (docs/design/state-protocol.md)。EventSource が切断時に自動で再接続する。

export function connectSSE(agentBase, { onSnapshot, onConnected }) {
  const es = new EventSource(new URL("v1/events", agentBase));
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
  es.addEventListener("error", () => onConnected(false));
  return () => es.close();
}
