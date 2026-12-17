// トップ専用の背景。高さ 154 ドットのまま、スマホでは中央にぽちの居場所を空ける。
// 点景は同じ種から描き、リサイズやテーマ変更でしか描き直さない。
export function paintLandscape(canvas: HTMLCanvasElement, phone: boolean, night: boolean) {
  const w = phone ? Math.round((154 * canvas.clientWidth) / Math.max(1, canvas.clientHeight)) : 336;
  if (!w) return;
  canvas.width = w;
  const bg = canvas.getContext("2d")!;
  const center = phone ? Math.floor(w / 2) : 250;
  const palette = (a: string, b: string) => (night ? b : a);
  let seed = 97;
  const rand = (limit: number) => {
    seed = (seed * 16807) % 2147483647;
    return Math.floor((seed / 2147483647) * limit);
  };
  function block(x: number, y: number, width: number, h: number, col: string | CanvasGradient) {
    bg.fillStyle = col;
    bg.fillRect(Math.floor(x), Math.floor(y), width, h);
  }
  function disc(x: number, y: number, r: number, col: string) {
    for (let i = -r; i <= r; i++) {
      const dx = Math.round(Math.sqrt(r * r - i * i));
      block(x - dx, y + i, dx * 2 + 1, 1, col);
    }
  }
  const sky = bg.createLinearGradient(0, 0, 0, 116);
  sky.addColorStop(0, palette("#a5d9e9", "#2c3454"));
  sky.addColorStop(0.61, palette("#ffefd1", "#485379"));
  sky.addColorStop(1, palette("#ffdaaa", "#ce8378"));
  block(0, 0, w, 154, sky);
  if (night) for (let i = 0; i < 80; i++) block(rand(w), rand(80), 1, 1, "#fff6dc");
  disc(center + 59, 38, 12, palette("#ffce67", "#ffefb9"));
  if (night) disc(center + 54, 33, 10, "#373f60");
  function cloud(x: number, y: number, n: number) {
    const c = palette("#fffdf1", "#626d94"),
      d = palette("#ffe8cd", "#64698d");
    block(x, y, 24 * n, 2 * n, c);
    block(x + 3 * n, y - 2 * n, 16 * n, 2 * n, c);
    block(x + 6 * n, y - 4 * n, 8 * n, 2 * n, c);
    block(x + 8 * n, y - 5 * n, 4 * n, n, c);
    block(x + 2 * n, y + 2 * n, 17 * n, n, d);
    block(x - 6 * n, y + 1 * n, 4 * n, n, c);
  }
  cloud(center - 85, 36, 2);
  cloud(center + 40, 50, 2);
  cloud(center - 72, 61, 1);
  cloud(center + 66, 17, 1);
  for (let i = 0; i < 3; i++) {
    let x = center + 29 + 8 * i,
      y = 37 - 4 * i;
    block(x, y, 2, 1, "#5e616b");
    block(x + 2, y + 1, 1, 1, "#5e616b");
    block(x + 3, y, 2, 1, "#5e616b");
  }
  for (let layer = 0; layer < 3; layer++) {
    for (let x = 0; x < w; x += 2) {
      const u = x - center,
        y =
          77 +
          layer * 14 +
          Math.round(
            (8 - layer * 2) * Math.cos(u / (10 + 4 * layer) + layer * 0.8) +
              3 * Math.cos(u / 5 + layer) +
              0.07 * u,
          );
      block(
        x,
        y,
        2,
        154 - y,
        [palette("#a0c8c1", "#566181"), palette("#80b4a2", "#405676"), palette("#72aa79", "#384d61")][layer],
      );
    }
  }
  function tree(x: number, y: number, h: number) {
    block(x - 1, y - h, 3, h, palette("#866749", "#443749"));
    const leaf = palette("#458467", "#263d4c"),
      light = palette("#76ac63", "#33525c");
    for (let i = 0; i < 3; i++) {
      const r = 5 - i,
        cy = y - h - i * 5;
      disc(x, cy, r + 1, leaf);
      disc(x - 1, cy - 1, r, light);
    }
  }
  for (const [x, y, h] of [
    [-81, 114, 14],
    [-72, 113, 9],
    [60, 112, 8],
    [76, 115, 19],
    [86, 112, 11],
  ])
    tree(center + x, y, h);
  for (let x = 0; x < w; x += 2) {
    const y = 112 + Math.round(3 * Math.cos(x / 18)) + rand(3);
    block(x, y, 2, 154 - y, palette("#93bb62", "#436450"));
    block(x, y, 2, 2, palette("#d2dc75", "#779464"));
    block(x, 139 + Math.floor(3 * Math.sin(x / 19)) + rand(4), 2, 19, palette("#78a757", "#345248"));
  }
  for (let i = 0; i < 270; i++) {
    const x = rand(w),
      y = 116 + rand(37);
    block(x, y, rand(3) + 1, 1, rand(2) ? palette("#bfd86d", "#628257") : palette("#68a45a", "#315544"));
  }
  for (let i = 0; i < 35; i++) {
    const x = rand(w),
      y = 123 + rand(29);
    if (Math.abs(x - center) < 48 && y < 144) continue;
    block(x, y - 4, 1, 5, palette("#417745", "#1e403c"));
    block(x + 1, y - 2, 2, 1, palette("#417745", "#1e403c"));
    const col = ["#fffbea", "#f59b71", "#ffe9a3"][rand(3)];
    block(x - 1, y - 6, 3, 1, col);
    block(x, y - 7, 1, 3, col);
    block(x, y - 6, 1, 1, "#f7b33f");
  }
  bg.globalCompositeOperation = "destination-in";
  if (phone) {
    const fade = bg.createLinearGradient(0, 0, 0, 54);
    fade.addColorStop(0, "transparent");
    fade.addColorStop(1, "#fff");
    block(0, 0, w, 154, fade);
  } else {
    const fade = bg.createLinearGradient(134, 0, 217, 0);
    fade.addColorStop(0, "transparent");
    fade.addColorStop(0.45, "#0002");
    fade.addColorStop(1, "#fff");
    block(0, 0, w, 154, fade);
  }
  bg.globalCompositeOperation = "source-over";
  if (!phone) {
    for (let x = 0; x <= 224; x += 2) {
      bg.globalAlpha = Math.min(1, (224 - x) / 16);
      const y = 146 - Math.round(3 * Math.cos(x / 20)) - Math.round(27 * Math.pow(x / 224, 5)) + rand(2);
      block(x, y, 2, 154 - y, palette("#94bb62", "#436450"));
      block(x, y, 2, 2, palette("#d2dc75", "#779464"));
      if (x % 8 === 0) block(x, y + 4, 2, 1, palette("#6da159", "#315544"));
    }
  }
}
