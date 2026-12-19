// 管理側で照合した模擬入力だけを扱う。署名の検証・配信・復旧の実行は行わない。
import { version } from "./fields.mjs";
import { judge } from "./judge.mjs";

const hold = Object.freeze({ status: "hold" });
const matches = (plan, row) => row.commit === plan.commit && row.digest === plan.digest;
const identifier = s => typeof s === "string" && /^[A-Za-z0-9_-]{1,64}$/.test(s);

// 候補と配信順を最初に固定する。台数の倍増は模擬試験での仮定。
export function planRollout(candidate, machines) {
  if (candidate?.verified !== true || !version(candidate.version) ||
      typeof candidate.commit !== "string" || !/^[a-f0-9]{40}$/.test(candidate.commit) ||
      typeof candidate.digest !== "string" || !/^[a-f0-9]{64}$/.test(candidate.digest) ||
      !Array.isArray(machines) || !machines.length) return hold;
  if (candidate.recovery === "irreversible") {
    if (candidate.approved !== true) return { status: "approval" };
  } else if (candidate.recovery !== "proven") return hold;

  const targets = new Map();
  let first;
  for (const m of machines) {
    if (!identifier(m?.id) || targets.has(m.id) || !identifier(m.runner) ||
        !version(m.baseline) || m.baseline === candidate.version) return hold;
    targets.set(m.id, { runner: m.runner, baseline: m.baseline, group: m.group });
    if (m.ready !== true) continue;
    if (machines.length === 1 || (m.allowed === true && Number.isFinite(m.load) &&
        m.load >= 0 && m.load <= 1 && (!first || m.load < first.load))) first = m;
  }
  if (!first) return hold;
  const rest = [...targets.keys()].filter(id => id !== first.id);
  const waves = [[first.id]];
  for (let size = 2; rest.length; size *= 2) waves.push(rest.splice(0, size));
  const { commit, digest, recovery } = candidate;
  return { status: "planned", commit, digest, recovery, version: candidate.version, targets, waves };
}

// 原因の範囲が確定していなければ、先行機を含め更新済みの全台を対象にする。
function stop(plan, applied, failures) {
  const groups = new Set();
  const machines = new Set();
  let all = false;
  for (const row of failures) {
    if (row.cause === "machine") machines.add(row.id);
    else if (row.cause === "group") groups.add(plan.targets.get(row.id).group);
    else all = true;
  }
  if (groups.size && applied.some(row => !identifier(plan.targets.get(row.id).group))) all = true;

  const rollback = [], manual = [];
  for (const row of applied) {
    if (!all && !machines.has(row.id) && !groups.has(plan.targets.get(row.id).group)) continue;
    if (row.rollback === "restored") continue;
    if (matches(plan, row) && row.rollback === "ready" && plan.recovery === "proven") rollback.push(row.id);
    else manual.push(row.id);
  }
  return { status: "stop", investigate: failures.map(row => row.id), rollback, manual };
}

// applied は管理側の適用履歴。検査結果がまだ届かない Mac も必ず含める。
// next は次に検査する組を示すだけで、適用直前の稼働状況の確認は呼び出し側が行う。
export function evaluate(plan, applied) {
  if (plan?.status !== "planned" || !Array.isArray(applied)) return hold;
  const seen = new Set(), runs = new Map(), reused = new Set(), failures = [];
  // 同じ run を使った両方の観測を除く。異常が先に届いても結果を変えない。
  for (const row of applied) {
    if (!plan.targets.has(row?.id) || seen.has(row.id)) return hold;
    seen.add(row.id);
    for (const pair of [row.probe?.before, row.probe?.after]) {
      for (const run of [pair?.mark, pair?.check]) {
        if (typeof run?.id !== "string") continue;
        if (runs.has(run.id)) {
          reused.add(runs.get(run.id));
          reused.add(row.id);
        }
        runs.set(run.id, row.id);
      }
    }
  }

  let incomplete = false;
  for (const row of applied) {
    const target = plan.targets.get(row.id);
    const p = row.probe;
    if (reused.has(row.id) || !matches(plan, row) ||
        p?.machine !== row.id || p.runner !== target.runner ||
        p.before?.expected !== target.baseline || p.after?.expected !== plan.version) {
      incomplete = true;
      continue;
    }
    const result = judge(p);
    if (result.status === "unknown") {
      incomplete = true;
      continue;
    }
    if (result.status === "failed") failures.push(row);
    else if (!["ready", "manual"].includes(row.rollback)) incomplete = true;
  }
  if (failures.length) return stop(plan, applied, failures);
  if (incomplete) return hold;

  // 一部だけ更新した組や、順番を飛ばした適用を成功として扱わない。
  for (const wave of plan.waves) {
    if (!seen.size) return { status: "next", ids: [...wave] };
    for (const id of wave) if (!seen.delete(id)) return hold;
  }
  return { status: "complete" };
}
