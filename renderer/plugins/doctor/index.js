// 設定の抜け (pochi doctor の警告) を知らせる、隅の小さな印 (docs/decisions/0032)。
// 出すのは件数と「pochi doctor を打てば分かる」ことだけ。警告が無い・まだ調べていない・つながらないときは何も出さない。
// with: { when: 表示条件 }

// 「!」の札のドット絵。# は縁、o は印、. は地、空白は透明
const ICON = [
  " ##### ",
  "#..o..#",
  "#..o..#",
  "#..o..#",
  "#.....#",
  "#..o..#",
  " ##### ",
];
const COLORS = { "#": "#8a6d3b", ".": "#f2dfb4", o: "#8a4b2a" };

// 標準のシーン (320 × 180) のドットと同じ大きさに見えるよう、画面の大きさから 1 ドットの大きさを決める
const BASE = { width: 320, height: 180 };

export default {
  id: "doctor",
  async mount(el, ctx) {
    let shown = null;
    let icon = null;
    let size = { width: el.clientWidth || 0, height: el.clientHeight || 0 };

    const fit = () => {
      if (!icon) return;
      const px = dotSize(size.width, size.height) * ICON.length;
      icon.style.width = `${px}px`;
      icon.style.height = `${px}px`;
    };
    return {
      update(view) {
        const text = ctx.when(ctx.params.when, view) ? markText(view) : null;
        if (text === shown) return;
        shown = text;
        icon = null;
        if (text === null) {
          el.replaceChildren();
          return;
        }
        const mark = node("div", "doctor-mark");
        icon = drawIcon();
        mark.appendChild(icon);
        mark.appendChild(node("span", "text", text));
        mark.appendChild(node("span", "command", "pochi doctor"));
        el.replaceChildren(mark);
        fit();
      },
      resize(width, height) {
        size = { width, height };
        fit();
      },
      destroy() {
        el.replaceChildren();
      },
    };
  },
};

// markText は印の文言を返す。出すものが無ければ null。
export function markText(view) {
  const count = view.doctor?.warnings.length ?? 0;
  return count > 0 ? `設定の確認 ${count} 件` : null;
}

// dotSize はドット絵の 1 ドットを画面の何 px で描くかを返す。整数にしてぼかさない。
export function dotSize(width, height) {
  return Math.max(1, Math.floor(Math.min(width / BASE.width, height / BASE.height)));
}

function drawIcon() {
  const canvas = node("canvas", "icon");
  canvas.width = canvas.height = ICON.length;
  const g = canvas.getContext("2d");
  ICON.forEach((row, y) => [...row].forEach((c, x) => {
    if (!COLORS[c]) return;
    g.fillStyle = COLORS[c];
    g.fillRect(x, y, 1, 1);
  }));
  return canvas;
}

function node(tag, cls, text) {
  const e = document.createElement(tag);
  e.className = cls;
  if (text !== undefined) e.textContent = text;
  return e;
}
