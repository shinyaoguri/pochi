// 検査側。台帳の場所も書き込み権限も要らない。
import { pathToFileURL } from "node:url";
import { judge } from "./judge.mjs";
import { currentHour, readInput, fields } from "./fields.mjs";

export function report(input) {
  const result = judge(input);
  if (result.status === "unknown") return null;
  // 再判定した時刻で別の検査に見せない。更新後の組の開始時刻を使う。
  return fields({
    code: result.reason,
    baseline: input.before.expected,
    version: input.after.expected,
    hour: Math.floor(input.after.openedAt / 3600),
  }, currentHour());
}

if (process.argv[1] && import.meta.url === pathToFileURL(process.argv[1]).href) {
  try {
    console.log(JSON.stringify(report(await readInput(65536))));
  } catch {
    console.error("invalid probe");
    process.exitCode = 2;
  }
}
