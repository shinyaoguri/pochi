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

const GiB = 2 ** 30;
const withParts = (swap, work) => ({ ...sample, ...(swap && { swap }), ...(work && { work }) });
const row = (panel, metric) => panel.children.find((n) => n.className === "usage-row " + metric);
const small = (panel) => row(panel, "mem").children[0].children.find((n) => n.tagName === "small");

test("メモリの行に、使っている間のスワップと、書き出している間の速さを添える。swap が無ければ添えない", async (t) => {
  const { show, text, panel } = await mount(t);
  show(0, withParts({ usedBytes: 1.5 * GiB, inBytesPerSec: 0, outBytesPerSec: 4 * 2 ** 20 }));
  assert.match(text(), /メモリ.*10.0 \/ 16 GiB.*スワップ 1.5 GiB · 書き出し 4.0 MiB\/s/);
  assert.equal(small(panel).hidden, false);
  show(1000, withParts({ usedBytes: 1.5 * GiB, inBytesPerSec: 8192, outBytesPerSec: 0 }));
  assert.match(text(), /スワップ 1.5 GiB/);
  assert.doesNotMatch(text(), /書き出し/);
  show(2000, withParts({ usedBytes: 0, inBytesPerSec: 0, outBytesPerSec: 0 }));
  assert.doesNotMatch(text(), /スワップ|書き出し/);
  assert.equal(small(panel).hidden, true);
  show(3000, withParts({ usedBytes: 0, inBytesPerSec: 0, outBytesPerSec: 8192 }));
  assert.match(text(), /書き出し 8 KiB\/s/);
  show(4000, sample);
  assert.equal(small(panel).hidden, true);
});

test("作業先の空きを、残している点のうち最も古いものからの増減と一緒に出す。work が無ければ行を隠す", async (t) => {
  const { show, text, panel } = await mount(t);
  const work = (gib) => ({ availBytes: gib * GiB, totalBytes: 460 * GiB });
  show(0, sample);
  assert.equal(row(panel, "work").hidden, true);
  show(1000, withParts(null, work(100)));
  assert.equal(row(panel, "work").hidden, false);
  assert.match(text(), /作業先の空き.*100.0 GiB/);
  assert.doesNotMatch(text(), /秒で/);
  show(31000, withParts(null, work(98.5)));
  assert.match(text(), /作業先の空き.*98.5 GiB.*30 秒で −1.5 GiB/);
  show(61000, withParts(null, work(98.5)));
  assert.match(text(), /60 秒で −1.5 GiB/);
  // 60 秒より古い点は捨てるので、比べる相手も進む
  show(62000, withParts(null, work(99)));
  assert.match(text(), /31 秒で \+512.0 MiB/);
  show(63000, withParts(null, work(99)));
  show(123000, withParts(null, work(99)));
  assert.match(text(), /60 秒で ±0/);
  show(124000, sample);
  assert.equal(row(panel, "work").hidden, true);
});

test("モックの筋書きでも、スワップと作業先の空きの行が出る", () => {
  const { host } = scenarioSnapshot({}, 0);
  assert.ok(host.swap.usedBytes > 0);
  assert.ok(host.work.availBytes > 0 && host.work.totalBytes >= host.work.availBytes);
  assert.equal(scenarioSnapshot({ host: null }, 0).host, null);
});
