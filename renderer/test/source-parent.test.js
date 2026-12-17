import { test } from "node:test";
import assert from "node:assert/strict";
import { connectParent, READY, STATE } from "../runtime/source-parent.js";

const ORIGIN = "http://192.0.2.11:27625";

// iframe の中の window の偽物。親は postMessage を記録する
function fakeWindow({ parent = { posted: [], postMessage(data, origin) { this.posted.push([data, origin]); } } } = {}) {
  const win = {
    parent,
    location: { origin: ORIGIN },
    listeners: new Set(),
    addEventListener(type, fn) {
      assert.equal(type, "message");
      this.listeners.add(fn);
    },
    removeEventListener(type, fn) {
      this.listeners.delete(fn);
    },
    deliver(ev) {
      for (const fn of this.listeners) fn(ev);
    },
  };
  if (parent === null) win.parent = win;
  return win;
}

function collect() {
  const got = { snapshots: [], connected: [] };
  return { got, onSnapshot: (s) => got.snapshots.push(s), onConnected: (c) => got.connected.push(c) };
}

test("読み込んだら、同じオリジンの親へ READY を送る", () => {
  const win = fakeWindow();
  const { onSnapshot, onConnected } = collect();
  connectParent({ onSnapshot, onConnected, win });
  assert.deepEqual(win.parent.posted, [[{ type: READY }, ORIGIN]]);
});

test("同じオリジンの親から届いた状態だけを受け取る", () => {
  const win = fakeWindow();
  const { got, onSnapshot, onConnected } = collect();
  connectParent({ onSnapshot, onConnected, win });
  const snap = { machine: { id: "mac-mini-2" } };
  const message = { type: STATE, snapshot: snap, connected: true };

  win.deliver({ source: win.parent, origin: ORIGIN, data: message });
  assert.deepEqual(got, { snapshots: [snap], connected: [true] });

  // よそのオリジン・親でない送り主・形の違うものは捨てる
  win.deliver({ source: win.parent, origin: "http://192.0.2.99:27625", data: message });
  win.deliver({ source: {}, origin: ORIGIN, data: message });
  win.deliver({ source: win.parent, origin: ORIGIN, data: { type: "other", snapshot: snap, connected: true } });
  win.deliver({ source: win.parent, origin: ORIGIN, data: null });
  win.deliver({ source: win.parent, origin: ORIGIN, data: "pochi:state" });
  assert.deepEqual(got, { snapshots: [snap], connected: [true] });

  // 読めていない仲間 (snapshot が null) は、つながらない表示だけにする
  win.deliver({ source: win.parent, origin: ORIGIN, data: { type: STATE, snapshot: null, connected: false } });
  win.deliver({ source: win.parent, origin: ORIGIN, data: { type: STATE, snapshot: [1], connected: "yes" } });
  assert.deepEqual(got, { snapshots: [snap], connected: [true, false, false] });
});

test("止めたら受け取らない", () => {
  const win = fakeWindow();
  const { got, onSnapshot, onConnected } = collect();
  const stop = connectParent({ onSnapshot, onConnected, win });
  stop();
  win.deliver({ source: win.parent, origin: ORIGIN, data: { type: STATE, snapshot: {}, connected: true } });
  assert.deepEqual(got, { snapshots: [], connected: [] });
});

test("単独で開かれたら、つながっていない表示のまま何も待たない", () => {
  const win = fakeWindow({ parent: null });
  const { got, onSnapshot, onConnected } = collect();
  connectParent({ onSnapshot, onConnected, win });
  assert.equal(win.listeners.size, 0);
  assert.deepEqual(got, { snapshots: [], connected: [false] });
});
