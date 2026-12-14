import { test } from "node:test";
import assert from "node:assert/strict";
import { registry } from "../plugins/registry.js";
import { defaultLayers } from "../runtime/packs.js";
import { scenarioSnapshot } from "../runtime/source-mock.js";
import { FakeElement } from "./fake-dom.js";

const sample = { cpu: 0.25, mem: 0.625, memTotalBytes: 16 * 2 ** 30 };

async function mount(t) {
  const before = globalThis.document;
  globalThis.document = {
    createElement: (tag) => new FakeElement(tag),
    createElementNS: (_, tag) => Object.assign(new FakeElement(tag), {
      setAttribute(name, value) { this[name] = String(value); },
    }),
  };
  t.after(() => { globalThis.document = before; });
  const el = new FakeElement("div");
  const { default: usage } = await registry.usage();
  const plugin = usage.mount(el);
  const panel = el.children[0];
  const all = (node) => [node, ...node.children.flatMap(all)];
  return {
    panel, plugin,
    show: (now, host = sample) => plugin.update({ now, host }),
    text: () => all(panel).map((n) => n.textContent).filter(Boolean).join(" "),
    paths: () => all(panel).filter((n) => n.tagName === "path").map((n) => n.d),
  };
}

test("既定の表示で Mac 全体の負荷を描く。総量のない旧版では割合を使う", async (t) => {
  assert.ok(defaultLayers().some((layer) => layer.use === "usage"));
  assert.ok(scenarioSnapshot({}, 0).host.memTotalBytes > 0);
  const { show, text, panel, plugin } = await mount(t);
  show(0, null);
  assert.equal(panel.hidden, true);
  show(100, sample);
  assert.equal(panel.hidden, false);
  assert.match(text(), /Mac 全体.*CPU.*25%.*メモリ.*10.0 \/ 16 GiB/);
  show(200, { cpu: 0, mem: 1 });
  assert.match(text(), /CPU.*0%.*メモリ.*100%/);
  assert.doesNotMatch(text(), /GiB/);
  plugin.destroy();
  assert.equal(panel.parent, null);
});

test("同じ秒の更新をまとめ、60 秒前を左端に置き、それより古い点を捨てる", async (t) => {
  const { show, paths } = await mount(t);
  show(0);
  show(500, { ...sample, cpu: 1, mem: 0 });
  for (let i = 1; i <= 60; i++) show(i * 1000);
  const [cpu, mem] = paths();
  assert.match(cpu, /^M0,0L/);
  assert.match(mem, /^M0,50L/);
  assert.equal(cpu.match(/L/g).length, 60);
  show(61000);
  assert.equal(paths()[0].match(/L/g).length, 60);
  assert.doesNotMatch(paths()[0], /^M0,0L/);
});

test("切断・未計測や描画の停止をまたいで線を結ばない。時計が戻ったらやり直す", async (t) => {
  const { show, paths, panel } = await mount(t);
  show(0);
  show(1000);
  show(1100, null);
  assert.equal(panel.hidden, true);
  show(2000);
  show(2200, { ...sample, cpu: 0.4 });
  show(3000);
  show(12000);
  assert.equal(panel.hidden, false);
  for (const d of paths()) assert.equal(d.match(/M/g).length, 3);
  show(100);
  for (const d of paths()) assert.match(d, /^M[\d.,]+$/);
});
