// 管理側で照合済みの観測を読む。生の状態・ジョブの出力を受け取らない。
import { readFileSync } from "node:fs";
import { pathToFileURL } from "node:url";

const unknown = reason => ({ status: "unknown", reason });
const failed = reason => ({ status: "failed", reason });
const ok = { status: "ok", reason: "verified" };
const validTime = n => Number.isSafeInteger(n) && n > 0;
const identifier = s => typeof s === "string" && /^[A-Za-z0-9_-]{1,64}$/.test(s);
const version = s => typeof s === "string" && /^\d+\.\d+\.\d+$/.test(s) && s !== "0.0.0";

// 1 組だけを判定する。前後を比べるのは judge。
export function checkPair(pair, target, seen, expectedMark = "marked") {
  const { openedAt, deadline, observedAt, machine, expected, ready, sync, mark, check } = pair;
  if (![openedAt, deadline, observedAt].every(validTime) || deadline <= openedAt || observedAt < openedAt) {
    return unknown("window");
  }
  if (observedAt > deadline || ((!mark || !check) && observedAt === deadline)) return unknown("timeout");
  if (ready !== true) return unknown("unavailable");
  if (!mark || !check) return unknown("evidence");
  if (machine !== target.machine || !version(expected)) return unknown("target");

  for (const run of [mark, check]) {
    if (run.runner !== target.runner || run.version !== expected) return unknown("target");
    if (run.attempt !== 1 || typeof run.id !== "string" || !/^[1-9]\d*$/.test(run.id) || seen.has(run.id)) {
      return unknown("run");
    }
    seen.add(run.id);
  }
  if (![mark.startedAt, mark.finishedAt, check.startedAt, check.finishedAt].every(validTime) ||
      mark.startedAt < openedAt || mark.finishedAt < mark.startedAt ||
      check.startedAt < mark.finishedAt || check.finishedAt < check.startedAt ||
      observedAt < check.finishedAt) return unknown("window");
  if (check.markId !== mark.id) return unknown("run");
  if (sync?.status !== "ok" || !validTime(sync.checkedAt) ||
      sync.checkedAt < openedAt || sync.checkedAt > observedAt) return unknown("sync");

  // 観測が欠けたときと、記録を読めて片方の hook だけが無いときを分ける。
  const hooks = [mark.hooks, check.hooks];
  if (!hooks.every(h => ["both", "start-only", "end-only"].includes(h)) ||
      mark.result !== expectedMark || !["clean", "residue"].includes(check.result)) return unknown("evidence");
  if (hooks.some(h => h !== "both")) return failed("hooks");
  if (check.result === "residue") return failed("residue");
  return ok;
}

export function judgeJob(input) {
  if (!identifier(input?.machine) || !identifier(input?.runner)) return unknown("target");
  if (!input.job) return unknown("evidence");
  return checkPair(input.job, input, new Set(), "tested");
}

export function judge(input) {
  if (!identifier(input?.machine) || !identifier(input?.runner)) return unknown("target");
  const { before, after } = input;
  if (!before || !after) return unknown("evidence");
  const seen = new Set();
  const baseline = checkPair(before, input, seen);
  if (baseline.status !== "ok") return unknown("baseline");
  if (after.openedAt <= before.observedAt) return unknown("window");
  if (before.expected === after.expected) return unknown("target");
  return checkPair(after, input, seen);
}

if (process.argv[1] && import.meta.url === pathToFileURL(process.argv[1]).href) {
  let result;
  try {
    const args = process.argv.slice(2);
    const input = JSON.parse(readFileSync(0, "utf8"));
    if (args.length === 0) result = judge(input);
    else if (args.length === 1 && args[0] === "--job") result = judgeJob(input);
    else result = unknown("input");
  } catch {
    result = unknown("input");
  }
  console.log(JSON.stringify(result));
  process.exitCode = { ok: 0, failed: 1, unknown: 2 }[result.status];
}
