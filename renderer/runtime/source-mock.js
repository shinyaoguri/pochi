// 開発用のモック。dev/scenarios/<名前>.json の筋書きを、時間どおりに snapshot にして流す。
//
// 筋書きの書式:
//   { "loop": true, "steps": [ { "after": 秒, "state": "...", "connected": true,
//       "host": {...} | null, "jobs": [ { "repo", "workflow", "actor", "event", "ref", "job", "startedAgo": 秒 } ],
//       "recent": [ { ..., "conclusion", "finishedAgo": 秒, "concludedAgo": 秒 } ], "sync": {...},
//       "doctor": { "warnings": [ 項目の id ] } | null } ] }
// after は前の手順からの秒数。startedAgo・finishedAgo・concludedAgo はその手順を流した時刻からの秒数で、時刻に直して載せる。
// concludedAgo (結果が分かった時刻) を省くと concludedAt は null。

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
  runners.push({ name: `dev-mac-${jobs.length + 1}`, scope: "org:dev", status: "idle", job: null });
  return {
    type: "snapshot", v: 1, machine,
    state: step.state ?? (jobs.length > 0 ? "working" : "idle"),
    runners,
    recent: (step.recent ?? []).map((r) => ({
      repo: r.repo ?? "", workflow: r.workflow ?? "", actor: r.actor ?? "", event: r.event ?? "", ref: r.ref ?? "",
      conclusion: r.conclusion ?? null, finishedAt: iso(r.finishedAgo),
      concludedAt: r.concludedAgo === undefined ? null : iso(r.concludedAgo),
    })),
    host: host && { memTotalBytes: 16 * 2 ** 30, ...host },
    sync: step.sync ?? { status: "ok", revision: "dev", checkedAt: new Date(now).toISOString() },
    doctor: step.doctor === undefined ? { warnings: [] } : step.doctor,
  };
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
