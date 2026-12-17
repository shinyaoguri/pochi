import { test, beforeEach, afterEach } from "node:test";
import assert from "node:assert/strict";
import { chooseColumns, frameURL, label, createPeersPage, connectPeerEvents } from "../runtime/peers-page.js";
import { READY, STATE } from "../runtime/source-parent.js";
import { fakeDoc, FakeElement } from "./fake-dom.js";

const ORIGIN = "http://192.0.2.11:27625";

test("1 台分の枠が最も大きくなる列数を選ぶ", () => {
  assert.equal(chooseColumns(0, 1920, 1080), 1);
  assert.equal(chooseColumns(1, 1920, 1080), 1);
  assert.equal(chooseColumns(2, 1920, 1080), 2);
  assert.equal(chooseColumns(2, 1080, 1920), 1); // 縦長の画面は縦に並べる
  assert.equal(chooseColumns(3, 1920, 1080), 2);
  assert.equal(chooseColumns(4, 1920, 1080), 2);
  assert.equal(chooseColumns(5, 1920, 1080), 3);
  assert.equal(chooseColumns(16, 1920, 1080), 4);
  assert.equal(chooseColumns(4, 3840, 540), 4); // 横に長い画面は横一列
  assert.equal(chooseColumns(3, 0, 0), 1); // 大きさが分からない間
});

test("この Mac は自分の display/ を、仲間は中継を読む renderer を開く", () => {
  assert.equal(frameURL({ id: "mac-mini-1", self: true }), "/?source=parent&agent=%2F");
  assert.equal(frameURL({ id: "mac-mini-2", self: false }), "/?source=parent&agent=%2Fpeers%2Fmac-mini-2%2F");
});

test("名前の札は表示名か ID で、つながらなければそう書く", () => {
  assert.equal(label({ id: "mac-mini-2", connected: true, snapshot: { machine: { id: "mac-mini-2", displayName: "ぽち 2 号" } } }), "ぽち 2 号");
  assert.equal(label({ id: "mac-mini-2", connected: true, snapshot: { machine: { id: "mac-mini-2", displayName: "" } } }), "mac-mini-2");
  assert.equal(label({ id: "mac-mini-3", connected: false, snapshot: null }), "mac-mini-3 (つながりません)");
});

// iframe の中の window の偽物
function frameWindow() {
  return { posted: [], postMessage(data, origin) { this.posted.push([data, origin]); } };
}

function page() {
  const root = new FakeElement("main");
  const p = createPeersPage({ root, document: fakeDoc, origin: ORIGIN });
  return { root, p };
}

test("並べるマシンごとに枠を作り、残るものは作り直さずに並べ替える", () => {
  const { root, p } = page();
  p.layout(1920, 1080);
  p.setMachines([{ id: "mac-mini-1", self: true }]);
  assert.equal(root.dataset.count, "1");
  assert.equal(root.style.gridTemplateColumns, "repeat(1, minmax(0, 1fr))");
  const first = p.tiles.get("mac-mini-1");
  assert.equal(first.frame.src, "/?source=parent&agent=%2F");

  p.setMachines([{ id: "mac-mini-0", self: false }, { id: "mac-mini-1", self: true }, { id: "mac-mini-2", self: false }]);
  assert.equal(root.dataset.count, "3");
  assert.equal(p.tiles.get("mac-mini-1"), first);
  assert.equal(root.children.length, 3);
  assert.deepEqual([...p.tiles].map(([id, t]) => [id, t.el.style.order]), [["mac-mini-1", "1"], ["mac-mini-0", "0"], ["mac-mini-2", "2"]]);
  assert.equal(root.style.gridTemplateColumns, "repeat(2, minmax(0, 1fr))");
  assert.equal(root.style.gridTemplateRows, "repeat(2, minmax(0, 1fr))");

  p.setMachines([{ id: "mac-mini-1", self: true }, { id: "mac-mini-2", self: false }]);
  assert.equal(root.children.length, 2);
  assert.equal(p.tiles.has("mac-mini-0"), false);
  assert.equal(p.tiles.get("mac-mini-1"), first);
  assert.equal(root.style.gridTemplateColumns, "repeat(2, minmax(0, 1fr))");
  assert.equal(root.style.gridTemplateRows, "repeat(1, minmax(0, 1fr))");
});

test("読み込んだ iframe に、最新の状態を渡し、以降は届くたびに渡す", () => {
  const { p } = page();
  p.setMachines([{ id: "mac-mini-1", self: true }, { id: "mac-mini-2", self: false }]);
  const self = p.tiles.get("mac-mini-1");
  const peer = p.tiles.get("mac-mini-2");
  self.frame.contentWindow = frameWindow();
  peer.frame.contentWindow = frameWindow();

  // READY の前は渡さない (受け取る用意ができていない)
  const snap = { machine: { id: "mac-mini-2", displayName: "ぽち 2 号" } };
  p.setState({ id: "mac-mini-2", self: false, connected: true, snapshot: snap });
  assert.deepEqual(peer.frame.contentWindow.posted, []);
  assert.equal(peer.name.textContent, "ぽち 2 号");
  assert.equal(peer.el.dataset.connected, "true");

  // よそのオリジン・ほかの iframe からの READY では渡さない
  p.onMessage({ origin: "http://192.0.2.99:27625", source: peer.frame.contentWindow, data: { type: READY } });
  p.onMessage({ origin: ORIGIN, source: self.frame.contentWindow, data: { type: READY } });
  p.onMessage({ origin: ORIGIN, source: peer.frame.contentWindow, data: { type: "other" } });
  assert.deepEqual(peer.frame.contentWindow.posted, []);
  assert.deepEqual(self.frame.contentWindow.posted, []); // この Mac の状態はまだ届いていない

  p.onMessage({ origin: ORIGIN, source: peer.frame.contentWindow, data: { type: READY } });
  assert.deepEqual(peer.frame.contentWindow.posted, [[{ type: STATE, snapshot: snap, connected: true }, ORIGIN]]);

  p.setState({ id: "mac-mini-2", self: false, connected: false, snapshot: snap });
  assert.deepEqual(peer.frame.contentWindow.posted.at(-1), [{ type: STATE, snapshot: snap, connected: false }, ORIGIN]);
  assert.equal(peer.name.textContent, "ぽち 2 号 (つながりません)");
  assert.equal(peer.el.dataset.connected, "false");

  // 並んでいないマシンの状態は捨てる
  p.setState({ id: "mac-mini-9", self: false, connected: true, snapshot: {} });
  assert.equal(p.tiles.has("mac-mini-9"), false);
});

test("一覧のページの SSE が切れたら、全員をつながっていない表示にする", () => {
  const { p } = page();
  p.setMachines([{ id: "mac-mini-1", self: true }, { id: "mac-mini-2", self: false }]);
  for (const tile of p.tiles.values()) tile.frame.contentWindow = frameWindow();
  for (const [id, tile] of p.tiles) {
    p.onMessage({ origin: ORIGIN, source: tile.frame.contentWindow, data: { type: READY } });
    p.setState({ id, self: id === "mac-mini-1", connected: true, snapshot: { machine: { id } } });
  }
  p.disconnectAll();
  for (const [id, tile] of p.tiles) {
    assert.deepEqual(tile.frame.contentWindow.posted.at(-1), [{ type: STATE, snapshot: { machine: { id } }, connected: false }, ORIGIN]);
  }
});

// 手で出来事を起こせる EventSource の偽物
class FakeEventSource {
  static CLOSED = 2;
  static opened = [];
  constructor(url) {
    this.url = String(url);
    this.readyState = 0;
    this.listeners = {};
    FakeEventSource.opened.push(this);
  }
  addEventListener(type, fn) {
    this.listeners[type] = fn;
  }
  emit(type, data) {
    this.listeners[type]({ data });
  }
  fail(readyState) {
    this.readyState = readyState;
    this.listeners.error({});
  }
  close() {
    this.readyState = FakeEventSource.CLOSED;
  }
}

const original = { EventSource: globalThis.EventSource, fetch: globalThis.fetch };
let status;
beforeEach(() => {
  FakeEventSource.opened = [];
  status = 200;
  globalThis.EventSource = FakeEventSource;
  globalThis.fetch = async () => {
    if (status === null) throw new TypeError("つながらない");
    return { status };
  };
});
afterEach(() => {
  globalThis.EventSource = original.EventSource;
  globalThis.fetch = original.fetch;
});

function listen(retryMs = 1) {
  const got = { machines: [], states: [], disconnected: 0, denied: 0 };
  const stop = connectPeerEvents({
    onMachines: (m) => got.machines.push(m),
    onState: (s) => got.states.push(s),
    onDisconnected: () => got.disconnected++,
    onDenied: () => got.denied++,
    retryMs,
  });
  return { got, stop };
}

const tick = (ms = 10) => new Promise((resolve) => setTimeout(resolve, ms));

test("一覧と 1 台ずつの状態を読む。形の違うものは捨てる", () => {
  const { got, stop } = listen();
  const es = FakeEventSource.opened[0];
  assert.equal(es.url, "/v1/peers/events");
  es.emit("peers", JSON.stringify({ machines: [{ id: "mac-mini-1", self: true }] }));
  es.emit("peers", "{");
  es.emit("peers", JSON.stringify({ machines: [{ self: true }] }));
  es.emit("peer", JSON.stringify({ id: "mac-mini-1", self: true, connected: true, snapshot: {} }));
  es.emit("peer", JSON.stringify({ self: true }));
  es.emit("peer", "null");
  assert.deepEqual(got.machines, [[{ id: "mac-mini-1", self: true }]]);
  assert.deepEqual(got.states, [{ id: "mac-mini-1", self: true, connected: true, snapshot: {} }]);
  stop();
});

test("トークンが無効になったら onDenied、ほかの理由ならつなぎ直す", async () => {
  const { got, stop } = listen();
  FakeEventSource.opened[0].fail(0); // EventSource が自分でつなぎ直す間
  assert.equal(got.disconnected, 1);
  await tick();
  assert.equal(FakeEventSource.opened.length, 1);

  status = 503;
  FakeEventSource.opened[0].fail(FakeEventSource.CLOSED);
  await tick();
  assert.equal(FakeEventSource.opened.length, 2);
  assert.equal(got.denied, 0);

  status = 401;
  FakeEventSource.opened[1].fail(FakeEventSource.CLOSED);
  await tick();
  assert.equal(got.denied, 1);
  assert.equal(FakeEventSource.opened.length, 2);
  stop();
});
