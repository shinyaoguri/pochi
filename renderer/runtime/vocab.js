// 状態の語彙と、割り当てが無いときのフォールバック (docs/design/state-protocol.md の「状態の語彙」)。

export const STATES = [
  "idle", "picking_up", "working", "success", "failure",
  "cancelled", "offline", "syncing", "error",
];

const FALLBACK = {
  picking_up: "working",
  working: "idle",
  success: "idle",
  failure: "idle",
  cancelled: "failure",
  offline: "idle",
  syncing: "idle",
  error: "offline",
};

// fallbackChain は、state から近い状態を順に辿った列を返す (先頭は state 自身、最後は idle)。
// 知らない状態は idle として扱う。
export function fallbackChain(state) {
  const chain = [];
  let s = STATES.includes(state) ? state : "idle";
  while (s && !chain.includes(s)) {
    chain.push(s);
    s = FALLBACK[s];
  }
  return chain;
}

// pickState は、割り当てのある状態 (available) の中から state にいちばん近いものを返す。
// どれも当たらなければ、available の先頭 (無ければ null)。
export function pickState(available, state) {
  const set = new Set(available);
  for (const s of fallbackChain(state)) {
    if (set.has(s)) return s;
  }
  return available.length > 0 ? available[0] : null;
}

export const CONCLUSIONS = [
  "success", "failure", "cancelled", "skipped", "timed_out", "neutral", "action_required",
];
