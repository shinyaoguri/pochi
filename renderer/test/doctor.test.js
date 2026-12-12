import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { Host } from "../runtime/host.js";
import { defaultLayers, normalizeDisplay } from "../runtime/packs.js";
import { scenarioSnapshot } from "../runtime/source-mock.js";
import { buildView } from "../runtime/view.js";
import { registry } from "../plugins/registry.js";
import { dotSize, markText } from "../plugins/doctor/index.js";
import { FakeElement, silentLog } from "./fake-dom.js";

const read = (path) => JSON.parse(readFileSync(new URL(path, import.meta.url)));
const example = (name) => read(`../../schema/v1/examples/${name}.json`);
const viewOf = (snapshot, connected = true) => buildView(snapshot, { connected, now: 0 });
const withDoctor = (doctor) => viewOf({ ...example("working"), doctor });

test("スキーマの例から、警告になった項目を取り出す", () => {
  assert.deepEqual(viewOf(example("picking-up")).doctor, { warnings: ["filevault", "firewall"] });
  assert.deepEqual(viewOf(example("working")).doctor, { warnings: [] });
  assert.equal(viewOf(example("starting")).doctor, null);
});

test("doctor の無い古いエージェントと、知らない形では null にし、ほかは描き続ける", () => {
  const old = example("working");
  delete old.doctor;
  const v = viewOf(old);
  assert.equal(v.doctor, null);
  assert.equal(v.state, "working");
  for (const odd of [undefined, null, 2, "x", [], {}, { warnings: null }, { warnings: 2 }, { warnings: "filevault" }]) {
    assert.equal(withDoctor(odd).doctor, null, JSON.stringify(odd));
  }
  assert.deepEqual(withDoctor({ warnings: ["知らない項目", 1, null] }).doctor, { warnings: ["知らない項目"] });
});

test("つながっていないときは、前の結果を出さない", () => {
  assert.equal(viewOf(example("picking-up"), false).doctor, null);
});

test("印の文言は、警告があるときだけ出す", () => {
  assert.equal(markText(withDoctor({ warnings: ["filevault"] })), "設定の確認 1 件");
  assert.equal(markText(withDoctor({ warnings: ["filevault", "知らない項目"] })), "設定の確認 2 件");
  assert.equal(markText(withDoctor({ warnings: [] })), null);
  assert.equal(markText(withDoctor(null)), null);
  assert.equal(markText({ state: "idle" }), null, "doctor の無い view");
});

test("ドットの大きさは整数で、小さい画面でも 1 を切らない", () => {
  assert.equal(dotSize(1920, 1080), 6);
  assert.equal(dotSize(1000, 600), 3);
  assert.equal(dotSize(160, 90), 1);
  assert.equal(dotSize(0, 0), 1);
});

// mountMark は、実際の登録表のプラグインを偽の document に載せる。
async function mountMark(t, withData = {}) {
  const doc = {
    createElement(tag) {
      const el = new FakeElement(tag);
      if (tag === "canvas") el.getContext = () => ({ fillRect() {} });
      return el;
    },
  };
  const before = globalThis.document;
  globalThis.document = doc;
  t.after(() => { globalThis.document = before; });
  const root = new FakeElement("div");
  const host = new Host({ root, registry, doc, log: silentLog });
  await host.apply({
    display: { scene: "room", character: "shiba", layers: [{ use: "doctor", with: withData }] },
    scenes: new Map(), characters: new Map(),
  });
  const texts = () => root.children[0].children.flatMap((m) => m.children.map((c) => c.textContent)).filter(Boolean);
  return { host, root, texts };
}

test("警告が出ている間だけ印を描き、無くなれば消す", async (t) => {
  const { host, root, texts } = await mountMark(t);
  host.update(withDoctor(null), 0.016);
  assert.deepEqual(texts(), []);

  host.update(withDoctor({ warnings: ["filevault", "firewall"] }), 0.016);
  assert.deepEqual(texts(), ["設定の確認 2 件", "pochi doctor"]);
  const mark = root.children[0].children[0];
  host.update(withDoctor({ warnings: ["filevault", "sudoers"] }), 0.016);
  assert.equal(root.children[0].children[0], mark, "文言が同じなら作り直さない");
  host.resize(1920, 1080);
  assert.equal(mark.children[0].style.width, "42px");

  host.update(withDoctor({ warnings: [] }), 0.016);
  assert.equal(root.children[0].children.length, 0);
  host.resize(1280, 720); // 印が無いときに大きさが変わっても落ちない

  host.update(withDoctor({ warnings: ["filevault"] }), 0.016);
  assert.equal(root.children[0].children[0].children[0].style.width, "28px", "消えている間の大きさの変化も覚えている");
  host.update(viewOf(null, false), 0.016);
  assert.deepEqual(texts(), [], "切れたら消す");
  assert.equal(host.layers[0].failed, false);
});

test("with.when で、出す場面を絞れる (ホストがレイヤーを隠す)", async (t) => {
  const { host, root, texts } = await mountMark(t, { when: { state: ["idle"] } });
  const snapshot = { ...example("working"), doctor: { warnings: ["filevault"] } };
  host.update(viewOf(snapshot), 0.016);
  assert.equal(root.children[0].style.display, "none");
  host.update(viewOf({ ...snapshot, state: "idle" }), 0.016);
  assert.equal(root.children[0].style.display, "");
  assert.equal(texts().length, 2);
});

test("印は既定のレイヤーにあり、layers を自分で書いた display.json には足さない", () => {
  assert.equal(defaultLayers().at(-1).use, "doctor");
  for (const l of defaultLayers()) assert.ok(Object.hasOwn(registry, l.use), l.use);
  const { display } = normalizeDisplay({ version: 1, layers: [{ use: "cards" }] });
  assert.deepEqual(display.layers, [{ use: "cards", with: {} }]);
});

test("筋書き doctor は、印の出る場面と出ない場面を流す", () => {
  const { steps } = read("../dev/scenarios/doctor.json");
  const marks = steps.map((s) => markText(viewOf(scenarioSnapshot(s, 0), s.connected !== false)));
  assert.deepEqual(marks, ["設定の確認 2 件", "設定の確認 2 件", null, null, null]);
  assert.deepEqual(scenarioSnapshot({}, 0).doctor, { warnings: [] }, "書かない筋書きでは警告なし");
});
