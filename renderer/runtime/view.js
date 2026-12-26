// snapshot から view model を作る (docs/design/renderer.md の「view model」)。DOM にも時計にも触らない純粋な関数。

import { CONCLUSIONS, STATES } from "./vocab.js";

export const MAX_CARDS = 3;
// DONE_LINGER_MS は、終わったジョブのカードを見せる長さ。結果待ちは終了から、結果は分かった時刻 (concludedAt) から数える。
export const DONE_LINGER_MS = 5000;
// RESULT_WAIT_MS は、終わってから結果を待つ長さ。これより遅れて分かった結果はカードにしない
// (エージェントの internal/state の DefaultConclusionWait と同じ数。docs/design/state-protocol.md の「結果が分かるまで」)。
export const RESULT_WAIT_MS = 30000;

// buildView は snapshot (無ければ null) と、つながっているか・現在時刻 (ms) から view model を作る。
export function buildView(snapshot, { connected, now }) {
  if (!connected || !snapshot) {
    return {
      connected: false, state: "offline", machine: null, host: null,
      jobs: 0, runners: null, cards: [], more: 0, sync: null, doctor: null, now,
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
  const seen = new Map();
  const done = recent
    .filter((j) => j && doneVisible(j, now))
    .map((j) => {
      // recent にはジョブ名が無いので、同じワークフローが同じ秒に終わると key がぶつかる。2 件目から連番を付ける
      const base = `done:${j.repo}:${j.workflow}:${j.finishedAt}`;
      const n = seen.get(base) ?? 0;
      seen.set(base, n + 1);
      return {
        key: n === 0 ? base : `${base}:${n}`,
        phase: "done",
        ...jobFields(j),
        elapsed: null,
        conclusion: CONCLUSIONS.includes(j.conclusion) ? j.conclusion : null,
      };
    });

  const all = [...running, ...done];
  return {
    connected: true,
    state: STATES.includes(snapshot.state) ? snapshot.state : "idle",
    machine: snapshot.machine ?? null,
    host: snapshot.host ?? null,
    jobs: busy.length,
    // 依頼箱と付箋はカードの表示上限とは別。仕事名が分からない busy も1枚と数える。
    queue: Array.isArray(snapshot.queue) ? snapshot.queue : null,
    // 研究室にいちばん多く集まった台数。値の無い古いエージェントでは 1 台とみなす
    room: Number.isInteger(snapshot.room?.machines) ? snapshot.room.machines : 1,
    // 部屋の誰かが最後におやつをあげた時刻 (ms)。まだ無ければ null
    treatAt: Date.parse(snapshot.room?.treatAt) || null,
    running: busy.map(r => ({ actor: str(r.job?.actor), started: Date.parse(r.job?.startedAt) || 0 }))
      .sort((a, b) => a.started - b.started),
    finished: recent.filter(j => j && doneVisible(j, now))
      .map(j => ({ actor: str(j.actor), conclusion: j.conclusion, at: Date.parse(j.concludedAt ?? j.finishedAt) }))
      .sort((a, b) => b.at - a.at),
    runners: runnersOf(runners, snapshot.runnerList),
    cards: all.slice(0, MAX_CARDS),
    more: Math.max(0, all.length - MAX_CARDS),
    sync: snapshot.sync ? { status: snapshot.sync.status, revision: snapshot.sync.revision ?? null } : null,
    doctor: doctorOf(snapshot.doctor),
    now,
  };
}

// doneVisible は、終わったジョブ 1 件をいまカードに出すかを決める。
//   - 結果が分かった時刻 (concludedAt) があれば、終了から RESULT_WAIT_MS 以内に分かったものだけを、分かってから DONE_LINGER_MS 出す。
//     再接続で受け取り直した過去の結果は、もう出さない
//   - 無ければ (結果待ち・concludedAt を配らない古いエージェント)、終了から DONE_LINGER_MS 出す
function doneVisible(j, now) {
  const finished = Date.parse(j.finishedAt);
  if (!Number.isFinite(finished)) return false;
  const concluded = j.conclusion != null && typeof j.concludedAt === "string" ? Date.parse(j.concludedAt) : NaN;
  if (Number.isFinite(concluded)) {
    return concluded - finished <= RESULT_WAIT_MS && within(now - concluded);
  }
  return within(now - finished);
}

function within(ms) {
  return ms >= 0 && ms <= DONE_LINGER_MS;
}

// runnersOf は枠の数と、そのうち GitHub につながっていない枠 (offline)・つながっているかを確かめていない枠 (unknown) の数。
// checkedAt はランナーの一覧を最後に読めた時刻 (ms)。まだ読めていない・API で見ない動かし方・キーの無い古いエージェントでは null。
// 知らない status はどれにも数えない (total にだけ入る)。
function runnersOf(runners, runnerList) {
  const count = (status) => runners.filter((r) => r && r.status === status).length;
  const checked = typeof runnerList?.checkedAt === "string" ? Date.parse(runnerList.checkedAt) : NaN;
  return {
    total: runners.length,
    offline: count("offline"),
    unknown: count("unknown"),
    checkedAt: Number.isFinite(checked) ? checked : null,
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

export function versionLabel(snapshot) {
  const version = str(snapshot?.agent?.version).trim();
  return version ? `pochi v${version}` : "";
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
