// 1 台なら従来のページ、仲間がいれば共通の仕事部屋。SSE は切り替えの前後で同じものを使う。
import { createPeersPage } from "./peers-page.js";
import { createWorkroom } from "./workroom.js";
import { versionLabel } from "./view.js";

export function createPeersDisplay(options) {
  const { root, classic, focus, version } = options;
  let shared = false;
  let page = createPeersPage(options);
  let frameId;
  function frame(t) {
    page.update(t);
    frameId = requestAnimationFrame(frame);
  }
  let size = [0, 0];
  const states = new Map();
  let selfId;

  function showVersion() {
    // ローカル表示の単独表示と従来の帯では、自分の枠が直接エージェントを読む。
    const self = states.get(selfId);
    version.textContent = (shared || !focus) && self?.connected ? versionLabel(self.snapshot) : "";
  }

  function setMachines(machines) {
    const next = !classic && machines.length > 1;
    const changed = shared !== next;
    if (changed) {
      if (frameId !== undefined) cancelAnimationFrame(frameId);
      frameId = undefined;
      page.destroy?.();
      root.replaceChildren();
      delete root.dataset.focus;
      shared = next;
      page = shared ? createWorkroom(options) : createPeersPage(options);
      page.layout(...size);
      if (shared && globalThis.requestAnimationFrame) frameId = requestAnimationFrame(frame);
    }
    page.setMachines(machines);
    selfId = machines.find(m => m.self)?.id;
    // 名簿が変わっても、差分の無い peer イベントは再送されない。
    const ids = new Set(machines.map(m => m.id));
    for (const [id, state] of states) {
      if (!ids.has(id)) states.delete(id);
      else if (changed) page.setState(state);
    }
    showVersion();
  }

  return {
    setMachines,
    setState(state) {
      states.set(state.id, state);
      if (state.id === selfId) showVersion();
      page.setState(state);
    },
    disconnectAll() {
      states.clear();
      showVersion();
      // ローカル表示は仲間の SSE が読めない間も /v1/events で自分を表示する。
      if (shared && focus) setMachines([]);
      else page.disconnectAll();
    },
    onMessage(ev) { page.onMessage?.(ev); },
    layout(width, height) {
      size = [width, height];
      page.layout(width, height);
    },
    update(t) { page.update?.(t); },
  };
}
