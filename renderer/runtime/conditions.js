// 表示条件 when (docs/design/character-pack.md の「表示条件」)。式は持たず、決まった形の構造だけを判定する。

import { STATES } from "./vocab.js";

export const METRICS = ["cpu", "mem", "jobs"];
const THERMALS = ["nominal", "fair", "serious", "critical"];
const TIME_RE = /^([01]\d|2[0-3]):([0-5]\d)-([01]\d|2[0-3]):([0-5]\d)$/;
const KEYS = new Set(["state", "metric", "above", "below", "thermal", "time"]);

// validateWhen は when の書き方の誤りを列挙する (空なら正しい)。where は誤りの場所の名前。
// 配列は 1 段だけ (OR の中に OR を書いても意味が増えない)。知らない条件は、読み飛ばすと意味が変わるので誤りにする。
export function validateWhen(cond, where = "when") {
  if (!Array.isArray(cond)) return validateCondition(cond, where);
  if (cond.length === 0) return [`${where}: 空の配列は書けません`];
  return cond.flatMap((c, i) => validateCondition(c, `${where}[${i}]`));
}

function validateCondition(cond, where) {
  if (cond === null || typeof cond !== "object" || Array.isArray(cond)) return [`${where}: 条件をオブジェクトで書きます`];
  const errs = [];
  const keys = Object.keys(cond);
  if (keys.length === 0) errs.push(`${where}: 条件がありません`);
  for (const k of keys) {
    if (!KEYS.has(k)) errs.push(`${where}.${k}: 知らない条件です`);
  }
  if ("state" in cond && !isListOf(cond.state, STATES)) errs.push(`${where}.state: 状態の語彙から 1 つ以上を配列で書きます`);
  if ("thermal" in cond && !isListOf(cond.thermal, THERMALS)) errs.push(`${where}.thermal: ${THERMALS.join(" / ")} から 1 つ以上を配列で書きます`);
  const hasBound = "above" in cond || "below" in cond;
  if ("metric" in cond) {
    if (!METRICS.includes(cond.metric)) errs.push(`${where}.metric: ${METRICS.join(" / ")} のどれかです`);
    if (!hasBound) errs.push(`${where}: metric には above か below が要ります`);
  } else if (hasBound) {
    errs.push(`${where}: above・below には metric が要ります`);
  }
  for (const b of ["above", "below"]) {
    if (b in cond && !Number.isFinite(cond[b])) errs.push(`${where}.${b}: 数で書きます`);
  }
  if ("time" in cond && !(typeof cond.time === "string" && TIME_RE.test(cond.time))) {
    errs.push(`${where}.time: "HH:MM-HH:MM" の形で書きます`);
  }
  return errs;
}

// evaluate は、view (docs/design/renderer.md の view model) と時刻 date で when を判定する。
// when が無ければ常に満たす。書き方の誤った条件は満たさない側に倒す。
export function evaluate(cond, view, date = new Date(view?.now ?? Date.now())) {
  if (cond === undefined || cond === null) return true;
  if (Array.isArray(cond)) return cond.some((c) => evaluate(c, view, date));
  if (typeof cond !== "object") return false;
  for (const k of Object.keys(cond)) {
    if (!KEYS.has(k)) return false;
  }
  if ("state" in cond && !(Array.isArray(cond.state) && cond.state.includes(view.state))) return false;
  if ("thermal" in cond) {
    if (!view.host || !Array.isArray(cond.thermal) || !cond.thermal.includes(view.host.thermal)) return false;
  }
  if ("metric" in cond) {
    const v = metricValue(cond.metric, view);
    if (v === null) return false;
    if ("above" in cond && !(v > cond.above)) return false;
    if ("below" in cond && !(v < cond.below)) return false;
  } else if ("above" in cond || "below" in cond) {
    return false;
  }
  if ("time" in cond && !inTimeRange(cond.time, date)) return false;
  return true;
}

// metricValue は負荷の値を返す。値が無いときは null。
export function metricValue(metric, view) {
  if (metric === "jobs") return view.jobs ?? 0;
  if (metric === "cpu" || metric === "mem") return view.host ? view.host[metric] : null;
  return null;
}

function inTimeRange(range, date) {
  const m = typeof range === "string" ? TIME_RE.exec(range) : null;
  if (!m) return false;
  const from = Number(m[1]) * 60 + Number(m[2]);
  const to = Number(m[3]) * 60 + Number(m[4]);
  const now = date.getHours() * 60 + date.getMinutes();
  if (from === to) return true;
  return from < to ? now >= from && now < to : now >= from || now < to;
}

// isListOf は、v が vocab の語だけの、空でない配列かを返す。
function isListOf(v, vocab) {
  return Array.isArray(v) && v.length > 0 && v.every((x) => vocab.includes(x));
}
