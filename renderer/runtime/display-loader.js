// display/ の読み込み器 (docs/design/renderer.md の「ホストがすること」の 3)。
// 「読みたいリビジョン」(snapshot の sync.revision) と「読めたリビジョン」を分けて持ち、
// 一時的な失敗 (HTTP 503・通信断など) からは同じリビジョンのまま読み直す。

import { ConfigError } from "./display.js";

// createDisplayLoader は読み込み器を作る。
//   load(rev): 設定 (display.js の loadConfig の結果) を返す。失敗は例外
//   apply(config, rev): 読めた設定を使う
//   onError(err, rev): 読めなかったことを知らせる。呼ぶ側はそれまでの表示を保つ。例外は出さない
//     (apply の例外は読めなかったものとして扱い、検査の誤り (ConfigError) でなければ読み直す)
//   setTimer / clearTimer: setTimeout / clearTimeout の代わり (テストが差し込む)
//   baseDelayMs / maxDelayMs: 再試行の待ち時間。失敗のたびに倍にし、上限で止める
// 読み込み・適用・知らせは 1 本ずつ順に行い、重ねない。
// want(rev) は、その呼び出しで始めた読み込みが落ち着くまでを待つ Promise を返す (始めなければ undefined)。
export function createDisplayLoader({
  load,
  apply,
  onError,
  setTimer = (fn, ms) => setTimeout(fn, ms),
  clearTimer = (id) => clearTimeout(id),
  baseDelayMs = 5000,
  maxDelayMs = 60000,
}) {
  let wanted; // 読みたいリビジョン (undefined はまだ何も頼まれていない)
  let loaded; // 読めて適用したリビジョン
  let rejected; // 検査で不正と分かり、読み直さないリビジョン
  let stopped = false;
  let running = false;
  let timer = null;
  let delay = baseDelayMs;

  function cancelRetry() {
    if (timer !== null) clearTimer(timer);
    timer = null;
  }

  // 済んでいるか (読めた、または不正と確定した)
  const settled = (rev) => rev === loaded || rev === rejected;

  async function run() {
    running = true;
    try {
      while (!stopped && !settled(wanted)) {
        const rev = wanted;
        let config;
        let error = null;
        try {
          config = await load(rev);
        } catch (err) {
          error = err;
        }
        // 読み込み中に新しいリビジョンが届いていたら、この結果は捨てて読み直す
        if (stopped || rev !== wanted) continue;
        if (error === null) {
          try {
            await apply(config, rev);
            loaded = rev;
            delay = baseDelayMs;
            continue;
          } catch (err) {
            error = err;
          }
        }
        if (stopped) return;
        if (error instanceof ConfigError) rejected = rev;
        await onError(error, rev);
        if (stopped || rev !== wanted) continue;
        if (!(error instanceof ConfigError)) {
          timer = setTimer(retry, delay);
          delay = Math.min(delay * 2, maxDelayMs);
        }
        return;
      }
    } finally {
      running = false;
    }
  }

  function retry() {
    timer = null;
    if (!running) run();
  }

  return {
    get wanted() {
      return wanted;
    },
    get loaded() {
      return loaded;
    },
    stop() {
      stopped = true;
      cancelRetry();
    },
    want(rev) {
      if (stopped) return;
      // 同じリビジョンは、読み込み中・再試行の待ち・済みのどれでも何もしない (snapshot ごとに取りにいかない)
      if (rev === wanted) return undefined;
      wanted = rev;
      cancelRetry();
      delay = baseDelayMs;
      // 読み込み中なら、終わったところで新しいリビジョンを読む
      if (running) return undefined;
      return run();
    },
  };
}
