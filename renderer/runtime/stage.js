// 画面の座標 (シーンの stage) を実際の画面へ合わせる拡大を決める (docs/design/character-pack.md の「座標と拡大」)。

export function computeStage(stage, viewportWidth, viewportHeight) {
  const width = stage?.width ?? 320;
  const height = stage?.height ?? 180;
  const rendering = stage?.rendering === "smooth" ? "smooth" : "pixelated";
  const fit = Math.min(viewportWidth / width, viewportHeight / height);
  // ドット絵は整数倍にしてぼかさない。画面が stage より小さいときだけは縮める
  const scale = rendering === "pixelated" && fit >= 1 ? Math.floor(fit) : fit;
  return {
    width, height, rendering, scale,
    offsetX: Math.round((viewportWidth - width * scale) / 2),
    offsetY: Math.round((viewportHeight - height * scale) / 2),
  };
}
