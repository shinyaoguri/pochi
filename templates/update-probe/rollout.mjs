// 管理側で照合した模擬入力だけを扱う。署名の検証・配信・復旧の実行は行わない。
import { artifact, identifier, version } from "./fields.mjs";
import { examine } from "./evidence.mjs";

const hold = Object.freeze({ status: "hold" });
const matches = (plan, row) => row.commit === plan.commit && row.digest === plan.digest;
// 台帳から読んだ不良版の一覧。渡し忘れや読み取りの失敗を「不良版なし」と区別する。
const readable = blocked => Array.isArray(blocked) && blocked.every(version);

// 候補と配信順を最初に固定する。台数の倍増は模擬試験での仮定。
export function planRollout(candidate, machines, blocked) {
  if (candidate?.verified !== true || !artifact(candidate) || !readable(blocked) ||
      !Array.isArray(machines) || !machines.length) return hold;
  if (blocked.includes(candidate.version)) return { status: "blocked" };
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
  // 不良版には自動で戻せない。修正版を届ける道は、不可逆な変更と同じ承認で残す。
  if (candidate.approved !== true && machines.some(m => blocked.includes(m.baseline))) return { status: "approval" };
  const rest = [...targets.keys()].filter(id => id !== first.id);
  const waves = [[first.id]];
  for (let size = 2; rest.length; size *= 2) waves.push(rest.splice(0, size));
  const { commit, digest, recovery } = candidate;
  return { status: "planned", commit, digest, recovery, version: candidate.version, targets, waves };
}

// 原因の範囲が確定していなければ、先行機を含め更新済みの全台を対象にする。
function stop(plan, applied, failures, blocked) {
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
    const safe = readable(blocked) && !blocked.includes(plan.targets.get(row.id).baseline);
    if (safe && matches(plan, row) && row.rollback === "ready" && plan.recovery === "proven") rollback.push(row.id);
    else manual.push(row.id);
  }
  return { status: "stop", investigate: failures.map(row => row.id), rollback, manual };
}

// applied は管理側の適用履歴。検査結果がまだ届かない Mac も必ず含める。
// next は次に検査する組を示すだけ。適用の直前に、呼び出し側が台帳の permit に step を渡して許可を取り、稼働状況も確かめる。
export function evaluate(plan, applied, blocked) {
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
    const { runner, baseline } = plan.targets.get(row.id);
    const { version, commit, digest } = plan;
    const result = examine({ version, commit, digest, baseline, runner, machine: row.id, window: row.window }, row);
    if (reused.has(row.id) || result.status === "unknown") {
      incomplete = true;
      continue;
    }
    if (result.status === "failed") failures.push(row);
    else if (!["ready", "manual"].includes(row.rollback)) incomplete = true;
  }
  if (failures.length) return stop(plan, applied, failures, blocked);
  if (!readable(blocked)) return hold;
  // 戻して適用履歴が空になっても配り直さない。行から異常が分からないので、戻す範囲は決めない。
  if (blocked.includes(plan.version)) return { status: "blocked" };
  if (incomplete) return hold;

  // 一部だけ更新した組や、順番を飛ばした適用を成功として扱わない。
  for (const [i, wave] of plan.waves.entries()) {
    if (!seen.size) return { status: "next", step: i + 1, ids: [...wave] };
    for (const id of wave) if (!seen.delete(id)) return hold;
  }
  return { status: "complete" };
}
