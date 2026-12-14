// 同梱の素材 (shiba と room) を、実際のホスト・登録表・既定のレイヤーで描く結合テスト (#175)。
// ホストは初期化に失敗したレイヤーを止めてほかを描き続けるので、ホスト単体のテストではキャラクターが消えても気付けない。
// ここでは document・fetch・Image だけを偽物 (fake-browser.js) にし、素材はディスクの実ファイルを読む。
// 時刻 (view.now と dt) と状態はテストが決め、重みの抽選 (Math.random) も固定する。
// 単独で回すときは: node --test renderer/test/builtin.test.js

import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { Host } from "../runtime/host.js";
import { loadConfig } from "../runtime/display.js";
import { buildView } from "../runtime/view.js";
import { scenarioSnapshot } from "../runtime/source-mock.js";
import { asepriteFrames } from "../runtime/anim.js";
import { registry } from "../plugins/registry.js";
import { installFakeBrowser } from "./fake-browser.js";
import { silentLog } from "./fake-dom.js";

const builtinBase = new URL("../builtin/", import.meta.url).href;
const readJSON = (path) => JSON.parse(readFileSync(new URL(path, builtinBase)));
const character = readJSON("characters/shiba/character.json");
const scene = readJSON("scenes/room/scene.json");
const atlas = readJSON("characters/shiba/shiba.json");
const shibaPNG = new URL("characters/shiba/shiba.png", builtinBase).href;

// 現地の正午に固定する (部屋の窓は時刻で昼と夜を出し分ける)
const NOW = new Date(2026, 11, 14, 12, 0, 0).getTime();
const viewOf = (step) => buildView(scenarioSnapshot(step, NOW), { connected: true, now: NOW });
const IDLE = viewOf({ state: "idle" });
const WORKING = viewOf({
  state: "working",
  host: { cpu: 0.5, mem: 0.4, thermal: "nominal" },
  jobs: [{ repo: "mylab/paper", workflow: "build", actor: "alice", startedAgo: 10 }],
});

// mountBuiltin は、エージェントの display/ を読まず同梱の素材だけで描く (main.js のモックと同じ読み方)。
async function mountBuiltin(t) {
  const browser = installFakeBrowser(t);
  t.mock.method(Math, "random", () => 0); // 重みの抽選は先頭 (idle は "idle" のタグ) を選ぶ
  const errors = [];
  const log = { ...silentLog, error: (...args) => errors.push(args.map(String).join(" ")) };
  const config = await loadConfig({ fetchJSON: browser.fetchJSON, displayBase: null, builtinBase });
  const root = browser.doc.createElement("div");
  const host = new Host({ root, registry, doc: browser.doc, log });
  host.resize(1280, 720);
  await host.apply(config);
  return { ...browser, root, host, errors };
}

const layerEls = (root, use) => root.children.filter((el) => el.dataset.use === use);
const spritesIn = (layerEl) => layerEl.children.flatMap((box) => box.children.filter((c) => c.className === "sprite"));
const px = (s) => Number(/^(-?[\d.]+)px$/.exec(s)?.[1]);

// geometry は DomSprite が書いた style から、画像・切り出す矩形・stage 上の位置を読み戻す。
function geometry(el) {
  const s = el.style;
  const image = /^url\("(.+)"\)$/.exec(s.backgroundImage)?.[1];
  const [bx, by] = s.backgroundPosition.split(" ").map(px);
  const t = /^translate\((-?[\d.]+)px, (-?[\d.]+)px\)$/.exec(s.transform);
  return { image, x: -bx, y: -by, w: px(s.width), h: px(s.height), left: Number(t[1]), top: Number(t[2]), shown: s.display !== "none" };
}

// frameOf は切り出している矩形が atlas のどのフレームかを返す (無ければ -1)。
const allFrames = asepriteFrames(atlas);
const frameOf = (g) => allFrames.findIndex((f) => f.x === g.x && f.y === g.y && f.w === g.w && f.h === g.h);
const tagFrames = (tag) => {
  const t = atlas.meta.frameTags.find((x) => x.name === tag);
  return Array.from({ length: t.to - t.from + 1 }, (_, i) => t.from + i);
};
const tagOf = (index) => atlas.meta.frameTags.find((x) => index >= x.from && index <= x.to)?.name ?? null;

function characterOf(root) {
  const [layer] = layerEls(root, "sprite");
  assert.ok(layer, "sprite のレイヤーがある");
  // 先頭が本体。2 つ目以降は重ね絵 (汗)
  const [body] = spritesIn(layer);
  assert.ok(body, "キャラクターの要素がある (sprite.mount が失敗するとここが空になる)");
  return geometry(body);
}

test("同梱の部屋とキャラクターを、どのレイヤーも失敗せずに描く", async (t) => {
  const { host, root, images, imageSize, errors } = await mountBuiltin(t);
  host.update(IDLE, 0.016);

  assert.deepEqual(host.layers.map((l) => [l.spec.use, l.failed]), [
    ["backdrop", false], ["sprite", false], ["backdrop", false], ["particles", false], ["cards", false], ["doctor", false],
  ]);
  assert.deepEqual(errors, [], "コンソールに失敗が出ていない");

  // 横一列のシートは Image で読み込まれている (部屋のアイテムとキャラクターの汗)
  for (const item of scene.items) assert.ok(images.has(new URL(`scenes/room/${item.image}`, builtinBase).href), item.image);
  for (const o of character.overlays) assert.ok(images.has(new URL(`characters/shiba/${o.image}`, builtinBase).href), o.image);

  // どのスプライトも、実在する PNG の内側を切り出している
  const sprites = root.children.flatMap(spritesIn).map(geometry);
  assert.equal(sprites.length, scene.items.length + 1 + character.overlays.length);
  for (const g of sprites) {
    const size = imageSize(g.image);
    assert.ok(size, `${g.image} は PNG`);
    assert.ok(g.w > 0 && g.h > 0 && g.x >= 0 && g.y >= 0 && g.x + g.w <= size.width && g.y + g.h <= size.height, `${g.image} の切り出し`);
  }

  // キャラクターは shiba.png の idle のフレームで、足元をシーンの位置に置き、stage の内側にいる
  const body = characterOf(root);
  assert.equal(body.image, shibaPNG);
  assert.equal(body.shown, true);
  const index = frameOf(body);
  assert.equal(tagOf(index), "idle");
  const f = allFrames[index];
  const anchor = character.anchor;
  assert.equal(body.left - f.ox + f.sw * anchor.x, scene.character.x);
  assert.equal(body.top - f.oy + f.sh * anchor.y, scene.character.y);
  const { width, height } = scene.stage;
  assert.ok(body.left >= 0 && body.top >= 0 && body.left + body.w <= width && body.top + body.h <= height, "stage の内側");

  // stage は画面へ整数倍で拡大している (1280×720 に 320×180 なら 4 倍)
  const box = layerEls(root, "sprite")[0].children[0];
  assert.equal(box.style.transform, "translate(0px, 0px) scale(4)");
});

test("idle から working に切り替えると、キャラクターのアニメーションとフレームが変わる", async (t) => {
  const { host, root, errors } = await mountBuiltin(t);
  const monitor = (name) => root.children.flatMap(spritesIn).map(geometry).find((g) => g.image.endsWith(`/${name}`));

  host.update(IDLE, 0.016);
  const idle = frameOf(characterOf(root));
  assert.ok(tagFrames("idle").includes(idle), `idle のフレーム (${idle})`);
  assert.equal(monitor("monitor-off.png").shown, true);
  assert.equal(monitor("monitor-on.png").shown, false);

  host.update(WORKING, 0.016);
  const first = frameOf(characterOf(root));
  assert.equal(first, tagFrames("work")[0], "切り替えた次の描画で work の先頭のフレームになる");
  assert.notEqual(first, idle);
  assert.equal(monitor("monitor-off.png").shown, false, "部屋のモニターも状態に追随する");
  assert.equal(monitor("monitor-on.png").shown, true);

  // 時間を刻んで進めると、work のタグの中でフレームが進む (速さは CPU で変わるので、1 枚の長さより細かく刻む)
  const seen = new Set([first]);
  for (let i = 0; i < 100; i++) {
    host.update(WORKING, 0.05);
    const index = frameOf(characterOf(root));
    assert.equal(tagOf(index), "work", `${i} 回目の描画`);
    seen.add(index);
  }
  assert.deepEqual([...seen].sort((a, b) => a - b), tagFrames("work"), "work のフレームを一巡する");

  host.update(IDLE, 0.016);
  assert.equal(frameOf(characterOf(root)), tagFrames("idle")[0], "idle に戻る");
  assert.deepEqual(host.layers.filter((l) => l.failed).map((l) => l.spec.use), [], "どのレイヤーも失敗していない");
  assert.deepEqual(errors, []);
});
