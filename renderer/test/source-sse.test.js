import { test, beforeEach, afterEach } from "node:test";
import assert from "node:assert/strict";
import { connectSSE } from "../runtime/source-sse.js";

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
let asked;
let status;
beforeEach(() => {
  FakeEventSource.opened = [];
  asked = [];
  globalThis.EventSource = FakeEventSource;
  globalThis.fetch = async (url, init) => {
    asked.push([String(url), init.method]);
    if (status === null) throw new TypeError("つながらない");
    return { status };
  };
});
afterEach(() => Object.assign(globalThis, original));

const settle = () => new Promise((resolve) => setTimeout(resolve, 20));

function open(extra = {}) {
  const got = [];
  const stop = connectSSE("http://127.0.0.1:27624/", {
    onSnapshot: (s) => got.push(s.state),
    onConnected: (c) => got.push(c),
    ...extra,
  });
  return { got, stop, es: FakeEventSource.opened[0] };
}

test("snapshot を受け取り、切れている間は未接続にする", () => {
  const { got, es, stop } = open();
  assert.equal(es.url, "http://127.0.0.1:27624/v1/events");
  es.emit("snapshot", '{"state":"idle"}');
  es.emit("snapshot", "壊れた JSON");
  es.fail(0);
  assert.deepEqual(got, [true, "idle", false]);
  stop();
  assert.equal(es.readyState, FakeEventSource.CLOSED);
});

test("onDenied が無ければ、断られても問い合わせもつなぎ直しもしない (表示アプリと localhost)", async () => {
  status = 401;
  const { got, es } = open({ retryMs: 0 });
  es.fail(FakeEventSource.CLOSED);
  await settle();
  assert.deepEqual([got, asked, FakeEventSource.opened.length], [[false], [], 1]);
});

test("トークンが無効になったら onDenied を呼ぶ", async () => {
  status = 401;
  let denied = 0;
  const { es } = open({ retryMs: 0, onDenied: () => denied++ });
  es.fail(0);
  await settle();
  assert.deepEqual([denied, asked], [0, []], "EventSource が自分でつなぎ直す間は、何もしない");
  es.fail(FakeEventSource.CLOSED);
  await settle();
  assert.equal(denied, 1);
  assert.deepEqual(asked, [["http://127.0.0.1:27624/v1/state", "HEAD"]]);
  assert.equal(FakeEventSource.opened.length, 1);
});

test("ほかの理由で断られたら、待ってつなぎ直す", async () => {
  for (status of [200, 503, null]) {
    FakeEventSource.opened = [];
    let denied = 0;
    const { es, got, stop } = open({ retryMs: 0, onDenied: () => denied++ });
    es.fail(FakeEventSource.CLOSED);
    await settle();
    assert.deepEqual([denied, FakeEventSource.opened.length], [0, 2], `HTTP ${status}`);
    FakeEventSource.opened[1].emit("snapshot", '{"state":"working"}');
    assert.deepEqual(got, [false, true, "working"]);
    stop();
  }
});

test("止めたあとは、つなぎ直さない", async () => {
  status = 503;
  const { es, stop } = open({ retryMs: 0, onDenied: () => assert.fail("呼ばれない") });
  es.fail(FakeEventSource.CLOSED);
  stop();
  await settle();
  assert.equal(FakeEventSource.opened.length, 1);
});
