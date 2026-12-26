// 仲間が増えるにつれて研究室に増える家具と遊び場 (ADR-0071)。座標は 320×180 ドット。
// machines は、いちばん多く集まった台数がこの数に届いたら置くことを表す。並びは描く順 (奥から)。
const line = "#3a2b3c";

const items = [
  { id: "flags", machines: 12, draw: flags },
  { id: "plant", machines: 5, draw: (g) => plant(g, 17, 59) },
  { id: "bed2", machines: 8, draw: (g) => bed(g, 22, 80, "#7fb4a6", "#a9d6c5") },
  { id: "bed1", machines: 3, draw: (g) => bed(g, 22, 103, "#c97b6b", "#f0b49a") },
  { id: "rug", machines: 2, draw: (g) => rug(g, 114, 158) },
  { id: "toys", machines: 12, draw: (g) => toys(g, 19, 167) },
];

export function furniture(machines) {
  return items.filter((item) => machines >= item.machines);
}

function box(g, x, y, w, h, color) {
  g.fillStyle = color;
  g.fillRect(x, y, w, h);
}

// 1 ドットずつの行で描く楕円。背景の絵と同じ粗さにする
function oval(g, x, y, rx, ry, color) {
  for (let row = -ry; row < ry; row++) {
    const half = Math.round(rx * Math.sqrt(1 - ((row + 0.5) / ry) ** 2));
    box(g, x - half, y + row, 2 * half, 1, color);
  }
}

function ball(g, x, y) {
  oval(g, x, y, 4, 4, line);
  oval(g, x, y, 3, 3, "#ef6f6c");
  box(g, x - 3, y - 1, 6, 1, "#fff4d2");
  box(g, x - 1, y - 3, 1, 1, "#ffc2b3");
}

function rug(g, x, y) {
  oval(g, x, y, 34, 12, "#6b5a8c");
  oval(g, x, y, 33, 11, "#f3dfb5");
  oval(g, x, y, 28, 9, "#8fa9d8");
  oval(g, x, y, 21, 7, "#f3dfb5");
  oval(g, x, y, 14, 4, "#e79a86");
  ball(g, x + 25, y + 5);
}

function bed(g, x, y, side, cushion) {
  oval(g, x, y + 1, 16, 7, "#31243a40");
  oval(g, x, y - 1, 15, 7, line);
  oval(g, x, y - 1, 14, 6, side);
  oval(g, x, y - 2, 11, 4, cushion);
  box(g, x - 4, y + 2, 8, 1, "#fff4d2");
}

function plant(g, x, y) {
  oval(g, x, y, 8, 3, "#31243a40");
  for (const [dx, dy, r] of [[-5, -13, 5], [5, -14, 5], [0, -19, 6], [0, -11, 5]]) {
    oval(g, x + dx, y + dy, r, r, line);
    oval(g, x + dx, y + dy, r - 1, r - 1, "#4f9a64");
    box(g, x + dx - 2, y + dy - 2, 2, 1, "#8fd08a");
  }
  box(g, x - 6, y - 9, 12, 10, line);
  box(g, x - 5, y - 8, 10, 8, "#c9764f");
  box(g, x - 5, y - 8, 10, 2, "#eba16a");
}

function toys(g, x, y) {
  ball(g, x - 5, y - 9);
  // 骨のおもちゃ
  box(g, x + 1, y - 11, 8, 4, line);
  box(g, x + 2, y - 10, 6, 2, "#fff8ed");
  box(g, x - 12, y - 7, 24, 12, line);
  box(g, x - 11, y - 6, 22, 10, "#d8935a");
  box(g, x - 11, y - 6, 22, 2, "#f2bf80");
  box(g, x - 11, y, 22, 1, "#a8653f");
  oval(g, x, y, 3, 2, "#fff4d2");
}

function flags(g) {
  const colors = ["#ef6f6c", "#ffcb86", "#8dccbb", "#8fa9d8"];
  for (let i = 0; i < 20; i++) {
    const x = 72 + i * 12;
    // 5 枚ごとに、ひもをたるませる
    const y = 5 + [0, 2, 3, 2, 0][i % 5];
    box(g, x, y, 12, 1, line);
    for (let row = 0; row < 5; row++) box(g, x + 2 + row, y + 1 + row, 9 - 2 * row, 1, colors[i % 4]);
  }
}
