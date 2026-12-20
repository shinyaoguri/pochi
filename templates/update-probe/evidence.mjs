// 管理側。検査の前に決めた期待値と観測を照合する。入力の作り手の認証や署名の検証は行わない。
import { readFileSync } from "node:fs";
import { pathToFileURL } from "node:url";
import { artifact, identifier, readInput, version } from "./fields.mjs";
import { judge } from "./judge.mjs";
import { report } from "./report.mjs";

const unknown = reason => ({ status: "unknown", reason });
const phases = ["before", "after"];
const time = n => Number.isSafeInteger(n) && n > 0;

// 期待値が欠けていると、欠けた観測と「一致」してしまう。比べる前に全項目の形を確かめる。
const complete = e => artifact(e) && version(e.baseline) && e.baseline !== e.version &&
  identifier(e.machine) && identifier(e.runner) &&
  phases.every(k => time(e.window?.[k]?.openedAt) && time(e.window[k].deadline));

export function examine(expected, evidence) {
  if (!complete(expected)) return unknown("expected");
  const probe = evidence?.probe;
  if (!probe) return unknown("evidence");
  if (evidence.commit !== expected.commit || evidence.digest !== expected.digest) return unknown("artifact");
  if (probe.machine !== expected.machine || probe.runner !== expected.runner) return unknown("target");
  if (probe.before?.expected !== expected.baseline || probe.after?.expected !== expected.version) return unknown("version");
  // judge は観測に書かれた期限で判定する。先に決めた期限と揃えないと、期限を延ばした観測が通る。
  if (phases.some(k => probe[k].openedAt !== expected.window[k].openedAt ||
      probe[k].deadline !== expected.window[k].deadline)) return unknown("window");
  return judge(probe);
}

// 照合できた観測だけを、検査側と同じ 4 項目にする。それ以外は正常にも異常にも数えない。
export function canary(expected, evidence, now = Math.floor(Date.now() / 1000)) {
  let { status, reason } = examine(expected, evidence);
  if (status !== "unknown" && evidence.probe.after.observedAt > now) ({ status, reason } = unknown("future"));
  return { event: status === "unknown" ? null : report(evidence.probe), reason };
}

if (process.argv[1] && import.meta.url === pathToFileURL(process.argv[1]).href) {
  try {
    const args = process.argv.slice(2);
    if (args.length !== 1) throw new Error("invalid arguments");
    const { event, reason } = canary(JSON.parse(readFileSync(args[0], "utf8")), await readInput(65536));
    if (!event) console.error("probe evidence unknown: " + reason);
    console.log(JSON.stringify(event));
  } catch {
    console.error("invalid evidence");
    process.exitCode = 2;
  }
}
