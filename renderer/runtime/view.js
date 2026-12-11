// snapshot から view model を作る (docs/design/renderer.md の「view model」)。DOM にも時計にも触らない純粋な関数。

import { CONCLUSIONS, STATES } from "./vocab.js";

export const MAX_CARDS = 3;
export const DONE_LINGER_MS = 5000;

// buildView は snapshot (無ければ null) と、つながっているか・現在時刻 (ms) から view model を作る。
export function buildView(snapshot, { connected, now }) {
  if (!connected || !snapshot) {
    return {
      connected: false, state: "offline", machine: null, host: null,
      jobs: 0, cards: [], more: 0, sync: null, doctor: null, now,
    };
  }
  const runners = Array.isArray(snapshot.runners) ? snapshot.runners : [];
  const busy = runners.filter((r) => r && r.status === "busy");

  const running = busy
    .filter((r) => r.job)
    .map((r) => ({ runner: r.name, job: r.job, started: Date.parse(r.job.startedAt) }))
    .sort((a, b) => (a.started || 0) - (b.started || 0))
    .map(({ runner, job, started }) => ({
      key: `run:${runner}:${job.startedAt}`,
      phase: "running",
      ...jobFields(job),
      elapsed: Number.isFinite(started) ? Math.max(0, Math.floor((now - started) / 1000)) : null,
      conclusion: null,
    }));

  const recent = Array.isArray(snapshot.recent) ? snapshot.recent : [];
  const done = recent
    .filter((j) => {
      const t = Date.parse(j?.finishedAt);
      return Number.isFinite(t) && now - t >= 0 && now - t <= DONE_LINGER_MS;
    })
    .map((j) => ({
      key: `done:${j.repo}:${j.workflow}:${j.finishedAt}`,
      phase: "done",
      ...jobFields(j),
      elapsed: null,
      conclusion: CONCLUSIONS.includes(j.conclusion) ? j.conclusion : null,
    }));

  const all = [...running, ...done];
  return {
    connected: true,
    state: STATES.includes(snapshot.state) ? snapshot.state : "idle",
    machine: snapshot.machine ?? null,
    host: snapshot.host ?? null,
    jobs: busy.length,
    cards: all.slice(0, MAX_CARDS),
    more: Math.max(0, all.length - MAX_CARDS),
    sync: snapshot.sync ? { status: snapshot.sync.status, revision: snapshot.sync.revision ?? null } : null,
    doctor: doctorOf(snapshot.doctor),
    now,
  };
}

// doctorOf は設定の抜けの検査の結果。まだ調べていない (null)・キーの無い古いエージェント・知らない形は、どれも null にする。
function doctorOf(d) {
  return Array.isArray(d?.warnings) ? { warnings: d.warnings.filter((id) => typeof id === "string") } : null;
}

function jobFields(j) {
  return {
    repo: str(j.repo), workflow: str(j.workflow), job: j.job ?? null,
    actor: str(j.actor), event: str(j.event), ref: str(j.ref),
  };
}

function str(v) {
  return typeof v === "string" ? v : "";
}

// formatElapsed は経過秒を "m:ss" (1 時間を超えたら "h:mm:ss") にする。
export function formatElapsed(sec) {
  if (sec === null || sec === undefined) return "";
  const h = Math.floor(sec / 3600);
  const m = Math.floor((sec % 3600) / 60);
  const s = String(sec % 60).padStart(2, "0");
  return h > 0 ? `${h}:${String(m).padStart(2, "0")}:${s}` : `${m}:${s}`;
}

// fillLine は口調のテンプレート (lines) に差し込む。使える差し込みは決まったものだけで、知らないものはそのまま残す。
export const LINE_FIELDS = ["actor", "repo", "workflow", "count"];
export function fillLine(template, values) {
  return template.replace(/\{(\w+)\}/g, (all, name) =>
    LINE_FIELDS.includes(name) && values[name] !== undefined ? String(values[name]) : all);
}
