// 同梱の素材を実際のプラグインで描く結合テスト用の、最小限の偽のブラウザ。
// プラグインが触る document・fetch・Image だけを、ディスクの実ファイルで差し替える (ビルドも npm の依存も持たない)。
// 画面に出るか (CSS が当たるか) は確かめられない。それは表示アプリと公式サイトのデモで見る。

import { readFileSync } from "node:fs";
import { fileURLToPath } from "node:url";
import { FakeElement } from "./fake-dom.js";

// readFile は file: の URL の中身を返す。無ければ null。
function readFile(url) {
  const u = new URL(url);
  if (u.protocol !== "file:") throw new Error(`file: 以外の URL は読みません: ${url}`);
  try {
    return readFileSync(fileURLToPath(u));
  } catch (err) {
    if (err.code === "ENOENT") return null;
    throw err;
  }
}

// pngSize は PNG の署名と IHDR から幅と高さを返す。PNG でなければ null。
export function pngSize(buf) {
  const sig = [0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a];
  if (!buf || buf.length < 24 || !sig.every((b, i) => buf[i] === b)) return null;
  if (buf.toString("latin1", 12, 16) !== "IHDR") return null;
  return { width: buf.readUInt32BE(16), height: buf.readUInt32BE(20) };
}

// BrowserElement は、標準のプラグインが使う DOM の操作 (append) を FakeElement に足したもの。
class BrowserElement extends FakeElement {
  append(...cs) {
    for (const c of cs) this.appendChild(c);
  }
}

// installFakeBrowser は globalThis に偽の document・fetch・Image を差し込み、テストの終わりに戻す。
// 返す images は、decode できた画像の URL と大きさ (Map)。fetchJSON は loadConfig に渡す。
export function installFakeBrowser(t) {
  const images = new Map();
  const doc = {
    createElement(tag) {
      const el = new BrowserElement(tag);
      if (tag === "canvas") el.getContext = () => ({ clearRect() {}, fillRect() {} });
      return el;
    },
  };

  class FakeImage {
    constructor() {
      this.src = "";
      this.naturalWidth = 0;
      this.naturalHeight = 0;
    }
    async decode() {
      const size = pngSize(readFile(this.src));
      if (!size) throw new Error(`画像を読めません: ${this.src}`);
      this.naturalWidth = size.width;
      this.naturalHeight = size.height;
      images.set(this.src, size);
    }
  }

  async function fakeFetch(url) {
    const body = readFile(url);
    return {
      ok: body !== null,
      status: body === null ? 404 : 200,
      async json() {
        return JSON.parse(body.toString("utf8"));
      },
    };
  }

  const saved = { document: globalThis.document, fetch: globalThis.fetch, Image: globalThis.Image };
  globalThis.document = doc;
  globalThis.fetch = fakeFetch;
  globalThis.Image = FakeImage;
  t.after(() => Object.assign(globalThis, saved));

  const fetchJSON = async (url) => {
    const body = readFile(url);
    return body === null ? null : JSON.parse(body.toString("utf8"));
  };
  return { doc, images, fetchJSON, imageSize: (url) => pngSize(readFile(url)) };
}
