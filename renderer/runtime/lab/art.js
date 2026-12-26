// 座標は研究室の320×180ドット。壁面だけ実測した過去60秒を残す。
import { stepFrame } from "./behavior.js";

export function history() {
  const points = [];
  return (now, host) => {
    const sec = Math.floor(now / 1000);
    const last = points.at(-1);
    if (!host || sec < last?.sec) points.length = 0;
    if (host) {
      if (last?.sec === sec) points.pop();
      points.push({ sec, cpu: host.cpu, mem: host.mem });
      while (points[0].sec < sec - 60) points.shift();
    }
    return points;
  };
}

export function monitor(g, points) {
  g.fillStyle = "#21253c";
  g.fillRect(14, 7, 50, 23);
  const last = points.at(-1);
  for (const [key, y, color] of [
    ["cpu", 7.4, "#8ef4dc"],
    ["mem", 18.7, "#ffd192"],
  ]) {
    g.font = "bold 4.2px monospace";
    g.textAlign = "left";
    g.fillStyle = color;
    g.fillText(key.toUpperCase(), 15.5, y + 6.8);
    g.fillStyle = "#39405a";
    g.fillRect(25, y + 5, 24, 0.3);
    for (let i = 0; i < 5; i++) g.fillRect(25 + i * 6, y + 1, 0.2, 8);
    g.beginPath();
    let prev;
    for (const p of points) {
      const x = 49 - (last.sec - p.sec) * 0.4;
      const py = y + 9 - p[key] * 8;
      if (p.sec === prev + 1) g.lineTo(x, py);
      else g.moveTo(x, py);
      prev = p.sec;
    }
    g.strokeStyle = color;
    g.lineWidth = 0.65;
    g.stroke();
    g.fillStyle = color;
    if (last) g.fillRect(48.3, y + 8.3 - last[key] * 8, 1.4, 1.4);
    g.font = "bold 5.25px monospace";
    g.textAlign = "right";
    g.fillStyle = "#fff9eb";
    g.fillText(last ? Math.round(last[key] * 100) + "%" : "—", 63, y + 7.2, 13);
  }
}

// 液晶と底板を同じヒンジの両端から描く。座標はヒンジ左端からの相対位置。
export function laptop(g, blink) {
  const hingeX = 224, hingeY = 98, width = 28;
  const rim = "#20213a", metal = "#bcc5de";
  function rect(x, y, w, h, color) {
    g.fillStyle = color;
    g.fillRect(hingeX + x, hingeY + y, w, h);
  }

  // 上の角を1ドット丸めた液晶とベゼル。
  rect(2, -17, width - 2, 1, rim);
  rect(1, -16, width, 14, rim);
  rect(0, -2, width, 2, rim);
  rect(2, -15, width - 2, 13, "#34445e");
  rect(14, -16, 1, 1, metal);
  rect(2, -15, width - 2, 1, "#577893");
  rect(4, -13, 7, 1, "#99ead7");
  rect(5, -11, 14, 1, "#d6c3fb");
  rect(5, -9, 10, 1, "#ffcb86");
  rect(4, -7, 6, 1, "#99ead7");
  if (blink) rect(11, -7, 1, 1, "#fff8ed");

  // 底板の左右とキーを同じ角度で手前に向ける。
  // 背景にある閉じたPCの右下と影を、机の色で隠す。
  rect(18, 6, 5, 6, "#ffd082");
  const edge = y => 1 - y;
  rect(edge(9), 11, width, 1, "#eca457");
  for (let y = 1; y <= 9; y++) {
    const x = edge(y);
    rect(x, y, width, 1, rim);
    rect(x + 1, y, width - 2, 1, y === 9 ? "#eef1fc" : metal);
  }
  for (let row = 0; row < 3; row++) {
    const y = 2 + row * 2;
    for (let col = 0; col < 8; col++) {
      rect(edge(y) + 1.5 + col * 3, y, col === 7 ? 4 : 2.25, 1.5, "#484965");
    }
  }
  rect(edge(8) + 10, 8, 7, 1, "#818aaa");
  rect(edge(9), 10, width, 1, rim);
  rect(edge(9) + 11, 10, 5, 0.5, "#777e9e");

  // 貫通する軸と両端の金具。
  rect(0, 0, width, 1, rim);
  rect(2, 0, width - 4, 0.5, "#535b7a");
  for (const x of [2, width - 6]) {
    rect(x, -1, 4, 2, "#747fa0");
    rect(x, -1, 4, 1, metal);
  }
}

export function pup(g, image, pose, size) {
  const { x, y, face, clip, time } = pose;
  const { slot, lift } = stepFrame(clip, time);
  g.save();
  g.translate(x, y);
  g.scale(face, 1);
  g.fillStyle = "#31243a27";
  g.beginPath();
  g.ellipse(0, 0, size * (0.365 - lift * 0.25), size * 0.049, 0, 0, Math.PI * 2);
  g.fill();
  g.imageSmoothingEnabled = true;
  const unit = size / 108;
  g.drawImage(
    image,
    (slot % 8) * 128,
    Math.floor(slot / 8) * 128,
    128,
    128,
    -64 * unit,
    -124 * unit - lift * size,
    128 * unit,
    128 * unit,
  );
  g.restore();
}

// 触れた子の頭の上に出す印。x は中心、y は下の先端
export function heart(g, x, y) {
  const rows = [".## ##.", "#######", "#######", ".#####.", "..###..", "...#..."];
  for (const [color, grow] of [["#543735", 0.7], ["#f0626e", 0]]) {
    g.fillStyle = color;
    rows.forEach((row, i) => {
      for (const { 0: dots, index } of row.matchAll(/#+/g)) {
        g.fillRect(x - 3.5 + index - grow, y - 6 + i - grow, dots.length + 2 * grow, 1 + 2 * grow);
      }
    });
  }
}

export function inbox(g, queue, t) {
  const box = (x, y, w, h, c) => {
    g.fillStyle = c;
    g.fillRect(x, y, w, h);
  };
  g.save();
  g.translate(94, 106);
  const dark = "#543735";
  box(-21, -12, 45, 16, "#5e39384a");
  box(-21, -16, 42, 18, dark);
  box(-20, -15, 40, 15, "#855744");
  box(-18, -13, 36, 9, "#452f36");
  const total = queue?.length || 0;
  const page = Math.floor(t / 3000) % Math.max(1, Math.ceil(total / 3));
  const batch = queue?.slice(page * 3, page * 3 + 3) || [];
  batch.forEach((name, i) => {
    const y = -6.8 - 6.4 * (batch.length - i);
    g.save();
    g.translate(0, y);
    g.rotate([-0.029, 0.026, -0.017][i]);
    box(-17, 0, 34, 11, dark);
    box(-16.4, 0.6, 32.8, 10, ["#fff4d2", "#fffcf1", "#f6e9d8"][i]);
    box(-14, 1.7, 5, 3.6, "#985d4b");
    box(-13.6, 2.1, 4.2, 2.8, "#f8bd87");
    g.beginPath();
    g.moveTo(-14, 2);
    g.lineTo(-11.5, 3.7);
    g.lineTo(-9, 2);
    g.strokeStyle = "#9a6556";
    g.lineWidth = 0.46;
    g.stroke();
    g.fillStyle = "#53362c";
    g.font = 'bold 4.9px "Hiragino Maru Gothic ProN",sans-serif';
    g.textAlign = "left";
    g.fillText(name || "…", -6.3, 5.25, 21);
    g.restore();
  });
  box(-21, -6, 42, 9, dark);
  box(-20, -5, 40, 7, "#aa6445");
  box(-20, -5, 40, 1, "#eba16a");
  box(-14, -5, 28, 7, "#553635");
  box(-13.4, -4.4, 26.8, 5.8, "#ffe6a8");
  g.textAlign = "center";
  g.font = 'bold 4.45px "Hiragino Sans", sans-serif';
  g.fillStyle = "#55352f";
  g.fillText(queue === null ? "確認中" : total ? "待ち " + total + "件" : "待ちなし", 0, 0.15, 24);
  g.restore();
}
export function note(g, i, name) {
  if (!name) return;
  const j = i,
    x = j ? 190 : 128;
  g.save();
  g.translate(x, 118);
  g.rotate(j ? 0.053 : -0.05);
  g.fillStyle = "#37203555";
  g.fillRect(-14.4, -5.3, 30, 14);
  g.fillStyle = "#543633";
  g.fillRect(-15, -6, 30, 14);
  g.fillStyle = j ? "#bdebdc" : "#ffedab";
  g.fillRect(-14.45, -5.5, 28.9, 12.9);
  g.fillStyle = j ? "#8dccbb" : "#f4cc7d";
  g.fillRect(-14.45, -5.5, 28.9, 2.8);
  g.fillStyle = "#fff6d1ba";
  g.fillRect(-6, -7.8, 12, 4);
  g.fillStyle = "#493431";
  g.textAlign = "center";
  g.font = 'bold 5.4px "Hiragino Maru Gothic ProN", sans-serif';
  g.fillText(name, 0, 4.2, 26);
  g.restore();
}
export function talk(g, x, y, text) {
  g.font = 'bold 5.4px "Hiragino Maru Gothic ProN","Hiragino Sans",sans-serif';
  const w = g.measureText(text).width + 15;
  const l = Math.max(4, Math.min(x - w / 2, 316 - w)),
    r = l + w;
  g.save();
  g.translate(0, y);
  g.beginPath();
  g.moveTo(l + 3, -18);
  g.lineTo(r - 3, -18);
  g.quadraticCurveTo(r, -18, r, -15);
  g.lineTo(r, -5);
  g.quadraticCurveTo(r, -2, r - 3, -2);
  g.lineTo(x + 3, -2);
  g.lineTo(x, 2);
  g.lineTo(x - 2, -2);
  g.lineTo(l + 3, -2);
  g.quadraticCurveTo(l, -2, l, -5);
  g.lineTo(l, -15);
  g.quadraticCurveTo(l, -18, l + 3, -18);
  g.closePath();
  g.fillStyle = "#fff9e7";
  g.strokeStyle = "#553935";
  g.lineWidth = 0.9;
  g.fill();
  g.stroke();
  g.fillStyle = "#48332e";
  g.textAlign = "center";
  g.fillText(text, l + w / 2, -8);
  g.restore();
}
