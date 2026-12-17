// 読み込んでよいプラグインの登録表 (docs/design/renderer.md の「プラグインを足す」)。
// ホストはここにある id だけを読み込む。display.json からコードや URL は読み込まない (docs/decisions/0027)。

export const registry = {
  backdrop: () => import("./backdrop/index.js"),
  sprite: () => import("./sprite/index.js"),
  particles: () => import("./particles/index.js"),
  cards: () => import("./cards/index.js"),
  usage: () => import("./usage/index.js"),
  stats: () => import("./stats/index.js"),
  doctor: () => import("./doctor/index.js"),
  lottie: () => import("./lottie/index.js"),
};
