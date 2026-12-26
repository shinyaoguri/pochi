// 開発用のモック。dev/scenarios/<名前>.json の筋書きを、時間どおりに snapshot にして流す。
//
// 筋書きの書式:
//   { "loop": true, "steps": [ { "after": 秒, "state": "...", "connected": true,
//       "host": {...} | null, "jobs": [ { "repo", "workflow", "actor", "event", "ref", "job", "startedAgo": 秒 } ],
//       "recent": [ { ..., "conclusion", "finishedAgo": 秒, "concludedAgo": 秒 } ], "sync": {...},
//       "doctor": { "warnings": [ 項目の id ] } | null,
//       "machines": 研究室にいちばん多く集まった台数,
//       "treat": true なら、この手順でおやつをあげる (machines も書く), "spare": [ "idle" | "offline" | "unknown" ], "runnerList": { "checkedAgo": 秒 | null } | null } ] }
// after は前の手順からの秒数。startedAgo・finishedAgo・concludedAgo・checkedAgo はその手順を流した時刻からの秒数で、時刻に直して載せる。
// spare は実行中でない枠の status (省くと idle の 1 枠)。runnerList を省くと、キーの無い古いエージェントの snapshot になる。
// concludedAgo (結果が分かった時刻) を省くと concludedAt は null。

// host を書いた手順でも、swap・work を書かなければこの値を使う (書けば置き換わる)。
const MOCK_SWAP = { usedBytes: 1.5 * 2 ** 30, inBytesPerSec: 0, outBytesPerSec: 0 };
const MOCK_WORK = { availBytes: 120 * 2 ** 30, totalBytes: 460 * 2 ** 30 };

export function scenarioSnapshot(step, now) {
  const host = step.host === undefined ? { cpu: 0.2, mem: 0.4, thermal: "nominal" } : step.host;
  const machine = { id: "dev-mac", displayName: "開発用の Mac" };
  const iso = (agoSec) => new Date(now - (agoSec ?? 0) * 1000).toISOString();
  const jobs = step.jobs ?? [];
  const runners = jobs.map((j, i) => ({
    name: `dev-mac-${i + 1}`, scope: "org:dev", status: "busy",
    job: {
      repo: j.repo ?? "", workflow: j.workflow ?? "", job: j.job ?? null,
      actor: j.actor ?? "", event: j.event ?? "", ref: j.ref ?? "",
      startedAt: iso(j.startedAgo), url: null,
    },
  }));
  (step.spare ?? ["idle"]).forEach((status, i) => {
    runners.push({ name: `dev-mac-${jobs.length + i + 1}`, scope: "org:dev", status, job: null });
  });
  const snapshot = {
    type: "snapshot", v: 1, machine,
    state: step.state ?? (jobs.length > 0 ? "working" : "idle"),
    runners,
    ...(Array.isArray(step.queue) ? { queue: step.queue } : {}),
    ...(step.machines ? { room: { machines: step.machines, ...(step.treat ? { treatAt: iso(0) } : {}) } } : {}),
    recent: (step.recent ?? []).map((r) => ({
      repo: r.repo ?? "", workflow: r.workflow ?? "", actor: r.actor ?? "", event: r.event ?? "", ref: r.ref ?? "",
      conclusion: r.conclusion ?? null, finishedAt: iso(r.finishedAgo),
      concludedAt: r.concludedAgo === undefined ? null : iso(r.concludedAgo),
    })),
    host: host && { memTotalBytes: 16 * 2 ** 30, swap: MOCK_SWAP, work: MOCK_WORK, ...host },
    sync: step.sync ?? { status: "ok", revision: "dev", checkedAt: new Date(now).toISOString() },
    doctor: step.doctor === undefined ? { warnings: [] } : step.doctor,
  };
  if (step.runnerList !== undefined) {
    const ago = step.runnerList?.checkedAgo;
    snapshot.runnerList = step.runnerList && { checkedAt: ago === null || ago === undefined ? null : iso(ago) };
  }
  return snapshot;
}

export function playScenario(scenario, { onSnapshot, onConnected, now = () => Date.now(), setTimer = setTimeout, clearTimer = clearTimeout }) {
  const steps = scenario.steps ?? [];
  let i = 0;
  let timer = null;
  const run = () => {
    if (i >= steps.length) {
      if (!scenario.loop || steps.length === 0) return;
      i = 0;
    }
    const step = steps[i++];
    const connected = step.connected !== false;
    onConnected(connected);
    if (connected) onSnapshot(scenarioSnapshot(step, now()));
    const next = steps[i] ?? (scenario.loop ? steps[0] : null);
    if (next) timer = setTimer(run, (next.after ?? 1) * 1000);
  };
  run();
  return () => clearTimer(timer);
}
