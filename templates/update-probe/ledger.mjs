// 管理側。観測の原文は受け取らず、修正の指定は管理者の引数からだけ読む。
import { lstatSync } from "node:fs";
import { isAbsolute, join } from "node:path";
import { DatabaseSync } from "node:sqlite";
import { pathToFileURL } from "node:url";
import { currentHour, readInput, failure, fields, version } from "./fields.mjs";

const limit = 1000;
const full = new Error("full");

// 到着順によらず観測の時間順で集計する。同じ時間帯では失敗を優先し、最後に修正を紐付ける。
function summarize(db) {
  const events = db.prepare(`
    SELECT code, baseline, version, hour, NULL AS pr, NULL AS fixed FROM observations
    UNION ALL SELECT code, baseline, version, hour, pr, fixed FROM fixes
    ORDER BY hour, pr, code, version, baseline
  `).all();
  const items = new Map();
  const failed = new Set(events.filter(e => !e.pr && failure(e.code)).map(e => e.version + "/" + e.hour));
  for (const e of events) {
    const key = e.code + "/" + e.version;
    if (e.pr) {
      const item = items.get(key);
      item.fixes.push({ pr: e.pr, baseline: e.baseline, version: e.fixed, linked: e.hour });
    } else if (e.code === "verified") {
      if (failed.has(e.version + "/" + e.hour)) continue;
      for (const item of items.values()) {
        const fix = item.fixes.at(-1);
        if (!fix || fix.recovered || e.version !== fix.version || e.baseline !== fix.baseline ||
            e.hour <= fix.linked || e.hour <= item.last) continue;
        fix.recovered = e.hour;
        item.state = "recovered";
      }
    } else {
      let item = items.get(key);
      if (!item) {
        item = { code: e.code, version: e.version, first: e.hour, count: 0, state: "watching", fixes: [] };
        items.set(key, item);
      }
      if (item.last === e.hour) continue;
      if (item.state === "recovered" || (item.count > 0 && e.hour - item.last <= 24)) item.state = "candidate";
      item.count++;
      item.last = e.hour;
      item.baseline = e.baseline;
    }
  }
  return [...items.values()];
}

function record(db, input, now) {
  const { code, baseline, version, hour } = fields(input, now);
  const result = db.prepare("INSERT OR IGNORE INTO observations VALUES (?, ?, ?, ?)").run(code, baseline, version, hour);
  if (db.prepare("SELECT count(*) AS n FROM observations").get().n > limit) throw full;
  return result.changes ? "recorded" : "duplicate";
}

function link(db, [code, target, number, fixed], now) {
  if (!failure(code) || !version(target) || !version(fixed) || target === fixed ||
      typeof number !== "string" || !/^[1-9]\d{0,8}$/.test(number)) throw new Error("invalid fix");
  const item = summarize(db).find(i => i.code === code && i.version === target);
  if (item?.fixes.some(f => f.pr === Number(number) && f.version === fixed)) return "duplicate";
  if (item?.state !== "candidate" || fixed === item.baseline || now < item.last) throw new Error("no candidate");
  db.prepare("INSERT INTO fixes VALUES (?, ?, ?, ?, ?, ?)").run(code, target, now, Number(number), fixed, item.baseline);
  if (db.prepare("SELECT count(*) AS n FROM fixes").get().n > limit) throw full;
  return "linked";
}

export function ledger(dir, args, input, now = currentHour()) {
  if (!dir || !isAbsolute(dir)) throw new Error("disabled");
  const stat = lstatSync(dir);
  if (!stat.isDirectory() || stat.uid !== process.getuid() || (stat.mode & 0o077)) throw new Error("private directory required");
  const [command, ...params] = args;
  if (command === "record" && input === null && !params.length) return "skipped";
  const db = new DatabaseSync(join(dir, "trial.sqlite"), { timeout: 5000 });
  try {
    db.exec(`
      BEGIN IMMEDIATE;
      CREATE TABLE IF NOT EXISTS observations (
        code TEXT, baseline TEXT, version TEXT, hour INTEGER,
        PRIMARY KEY (code, baseline, version, hour)
      ) STRICT;
      CREATE TABLE IF NOT EXISTS fixes (
        code TEXT, version TEXT, hour INTEGER, pr INTEGER, fixed TEXT, baseline TEXT,
        PRIMARY KEY (code, version, hour)
      ) STRICT;
    `);
    let result;
    if (command === "record" && !params.length) result = record(db, input, now);
    else if (command === "link" && params.length === 4) result = link(db, params, now);
    else if (command === "list" && !params.length) result = summarize(db);
    else throw new Error("invalid command");
    db.exec("COMMIT");
    return result;
  } finally {
    // 途中で失敗したトランザクションは close で取り消す。
    db.close();
  }
}

if (process.argv[1] && import.meta.url === pathToFileURL(process.argv[1]).href) {
  try {
    const args = process.argv.slice(2);
    const input = args[0] === "record" ? await readInput(512) : null;
    console.log(JSON.stringify(ledger(process.env.POCHI_PROBE_LEDGER, args, input)));
  } catch (error) {
    console.error(error === full ? "probe ledger full" : "probe ledger error");
    process.exitCode = 2;
  }
}
