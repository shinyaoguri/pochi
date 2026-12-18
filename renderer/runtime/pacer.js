// 描く回数の上限 (docs/decisions/0065)。requestAnimationFrame の呼び出しごとに、描くなら経過秒を、描かないなら null を返す。
// 描かなかった呼び出しの経過時間はためておき、次に描くときの dt にまとめて渡す (アニメーションの速さは変わらない)。
//
//   minIntervalMs: 描く間隔の下限。0 なら毎回描く
//   start: 最初の dt の起点 (performance.now() の値)
//   maxDt: 1 回に渡す dt の上限 (秒)。タブが裏にあった後などに一気に進めない
//
// rAF の時刻は画面の更新に合わせて刻まれ、少し前後する。100ms 間隔で 60Hz なら 6 回目 (100.02ms) が
// 99.9ms になると 7 回目まで延びるので、半フレームに届かない分 (SLACK_MS) は間隔を満たしたとみなす。
export const SLACK_MS = 4;

export function createPacer({ minIntervalMs = 0, start = 0, maxDt = 0.25 } = {}) {
  let last = start;
  return (t) => {
    const elapsed = t - last;
    if (minIntervalMs > 0 && elapsed + SLACK_MS < minIntervalMs) return null;
    last = t;
    return Math.min(maxDt, Math.max(0, elapsed) / 1000);
  };
}

// frameInterval は、?fps= の値から描く間隔の下限 (ms) を返す。1〜59 の整数のときだけ間引き、
// 無い・読めない・60 以上なら 0 (毎フレーム描く)。
export function frameInterval(fps) {
  if (typeof fps !== "string" || !/^[1-9][0-9]?$/.test(fps)) return 0;
  const n = Number(fps);
  return n < 60 ? 1000 / n : 0;
}
