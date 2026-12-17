// 集計は snapshot とは別に読み、同じ画面のレイヤーで共有する。1 回ごとにエージェントが記録を読み直すため、
// 接続中かつレイヤーがある間だけ、5 分ごとに取り直す。
const INTERVAL = 5 * 60 * 1000;

function validSummary(data) {
  const jobs = data?.jobs;
  const keys = ["success", "failure", "cancelled", "other", "unknown"];
  const median = data?.duration?.median;
  const ratio = data?.runners?.utilization;
  return Array.isArray(data?.notes) && jobs &&
    keys.every((k) => Number.isSafeInteger(jobs[k]) && jobs[k] >= 0) &&
    keys.reduce((sum, k) => sum + jobs[k], 0) === jobs.completed &&
    (median === null || (Number.isFinite(median) && median >= 0)) &&
    (ratio === null || (Number.isFinite(ratio) && ratio >= 0 && ratio <= 1));
}

export function createStatsReader(agent, request = fetch) {
  let pair = null;
  let last = null;
  let midnight = 0;
  let pending = null;

  async function load(now, controller) {
    const { signal } = controller;
    const timer = setTimeout(() => controller.abort(), 30000);
    try {
      // 夏時間をまたいでも現地の 0 時になるよう、日数は暦で引く。
      const date = new Date(now);
      const today = date.setHours(0, 0, 0, 0);
      const monday = date.setDate(date.getDate() - (date.getDay() + 6) % 7);
      const get = async (from) => {
        const url = new URL("v1/agent/stats", agent);
        url.searchParams.set("from", new Date(from).toISOString());
        // 0 時ちょうどでも from < to。集計はエージェントの現在時刻で打ち切られる。
        url.searchParams.set("to", new Date(Math.max(now, today + 1)).toISOString());
        const res = await request(url, { signal });
        if (!res.ok) throw new Error("HTTP " + res.status);
        const data = await res.json();
        if (!validSummary(data)) throw new Error("集計の形式が違います");
        return data;
      };
      const day = await get(today);
      if (signal.aborted) return;
      const week = today === monday ? day : await get(monday);
      if (!signal.aborted) pair = { today: day, week };
    } catch {
      // 旧版の 404 や通信失敗では古い数字を残さない。次の周期に再試行する。
      if (pending === controller) pair = null;
    } finally {
      clearTimeout(timer);
      if (pending === controller) pending = null;
    }
  }

  // 毎フレーム呼ばれる。日付の変更と切断をまたいだ応答は捨てる。
  return (now, enabled) => {
    if (last !== null && (!enabled || now < last || now >= midnight)) {
      pending?.abort();
      pair = null;
      last = null;
    }
    if (enabled && (last === null || now - last >= INTERVAL)) {
      last = now;
      midnight = new Date(now).setHours(24, 0, 0, 0);
      pending = new AbortController();
      load(now, pending);
    }
    return pair;
  };
}
