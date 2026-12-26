// 管理側。観測の原文は受け取らず、修正の指定は管理者の引数からだけ読む。
import { existsSync, lstatSync } from "node:fs";
import { isAbsolute, join } from "node:path";
import { DatabaseSync } from "node:sqlite";
import { pathToFileURL } from "node:url";
import { currentHour, readInput, failure, fields, version } from "./fields.mjs";

const limit = 1000;
const serial = value => /^[1-9]\d{0,3}$/.test(value);
// 再現できずに終わった調査がこの回数に達したら、管理者へ引き継ぐ。試行用の仮の値。
const attempts = 3;

// 管理者に理由を見せてよい拒否。文面は固定語だけで組み立て、入力の値を含めない。
class Refusal extends Error {}

function capped(db, table) {
  if (db.prepare(`SELECT count(*) AS n FROM ${table}`).get().n > limit) throw new Refusal("full");
}

// 到着順によらず観測の時間順で集計する。同じ時間帯では失敗を優先し、最後に修正を紐付ける。
// 同じ時間帯の代表には先行検査を選ぶ。前の版へ戻した先行機の正常版で、修正版を確かめられるようにする。
function summarize(db) {
  const events = db.prepare(`
    SELECT code, baseline, version, hour, NULL AS pr, NULL AS fixed,
      (code, baseline, version, hour) IN canaries AS canary FROM observations
    UNION ALL SELECT code, baseline, version, hour, pr, fixed, 0 FROM fixes
    ORDER BY hour, pr, code, version, canary DESC, baseline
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
        item = { code: e.code, version: e.version, first: e.hour, count: 0, state: "watching", canary: false, fixes: [] };
        items.set(key, item);
      }
      if (item.last === e.hour) continue;
      if (e.canary) item.canary = true;
      if (e.canary || item.state === "recovered" || (item.count > 0 && e.hour - item.last <= 24)) item.state = "candidate";
      item.count++;
      item.last = e.hour;
      item.baseline = e.baseline;
    }
  }
  const investigations = db.prepare(`
    SELECT attempt, started, finished, result FROM investigations WHERE code = ? AND version = ? ORDER BY attempt
  `);
  for (const item of items.values()) {
    item.investigations = investigations.all(item.code, item.version).map(i => ({ ...i }));
    item.investigation = investigation(item);
  }
  return [...items.values()];
}

// 次の調査を始めてよいのは ready だけ。回数は直近の回復より後に始めた調査で数える。
function investigation({ state, fixes, investigations }) {
  if (investigations.some(i => i.finished === null)) return "running";
  if (state !== "candidate") return null;
  const fix = fixes.at(-1);
  if (fix && !fix.recovered) return "linked";
  const current = investigations.filter(i => i.started > (fix?.recovered ?? -1));
  if (current.some(i => i.result === "reproduced")) return "reproduced";
  return current.length < attempts ? "ready" : "handoff";
}

function record(db, input, now, canary) {
  const { code, baseline, version, hour } = fields(input, now);
  let { changes } = db.prepare("INSERT OR IGNORE INTO observations VALUES (?, ?, ?, ?)").run(code, baseline, version, hour);
  capped(db, "observations");
  // 観測と 1 対 1 なので、観測の上限がそのまま効く。
  if (canary && failure(code)) {
    changes += db.prepare("INSERT OR IGNORE INTO canaries VALUES (?, ?, ?, ?)").run(code, baseline, version, hour).changes;
  }
  return changes ? "recorded" : "duplicate";
}

// 異常を確認した版。公開した配布物は差し替えないので、修正版で回復しても元の版は外さない。
// 上限に達した台帳は次の異常を残せない。一覧の漏れに気づけないので、ここで止める。
function blocked(db) {
  if (db.prepare("SELECT count(*) AS n FROM observations").get().n >= limit) throw new Refusal("full");
  return [...new Set(summarize(db).filter(i => i.state !== "watching").map(i => i.version))].sort();
}

const find = (db, code, target) => summarize(db).find(i => i.code === code && i.version === target);

function start(db, [code, target], now) {
  if (!failure(code) || !version(target)) throw new Error("invalid investigation");
  const item = find(db, code, target);
  if (!item || now < item.last || !item.investigation) throw new Error("no candidate");
  if (item.investigation !== "ready") throw new Refusal("investigation " + item.investigation);
  const attempt = item.investigations.length + 1;
  db.prepare("INSERT INTO investigations VALUES (?, ?, ?, ?, NULL, NULL)").run(code, target, attempt, now);
  capped(db, "investigations");
  return { attempt };
}

// 番号を指定させ、応答を失った終了の再送が次の調査を閉じないようにする。
function finish(db, [code, target, number, result], now) {
  if (!failure(code) || !version(target) || !serial(number) ||
      (result !== "reproduced" && result !== "unreproduced")) throw new Error("invalid investigation");
  const item = find(db, code, target)?.investigations[number - 1];
  if (item?.result === result) return "duplicate";
  if (!item || item.result || now < item.started) throw new Error("no investigation");
  db.prepare("UPDATE investigations SET finished = ?, result = ? WHERE code = ? AND version = ? AND attempt = ?")
    .run(now, result, code, target, item.attempt);
  return "finished";
}

function link(db, [code, target, number, fixed], now) {
  if (!failure(code) || !version(target) || !version(fixed) || target === fixed ||
      typeof number !== "string" || !/^[1-9]\d{0,8}$/.test(number)) throw new Error("invalid fix");
  const item = find(db, code, target);
  if (item?.fixes.some(f => f.pr === Number(number) && f.version === fixed)) return "duplicate";
  if (item?.state !== "candidate" || fixed === item.baseline || now < item.last) throw new Error("no candidate");
  db.prepare("INSERT INTO fixes VALUES (?, ?, ?, ?, ?, ?)").run(code, target, now, Number(number), fixed, item.baseline);
  capped(db, "fixes");
  return "linked";
}

const rollouts = db => db.prepare(`
  SELECT id AS rollout, version, step, opened, closed FROM rollouts ORDER BY id
`).all().map(r => ({ ...r }));

// 配信は台帳ごとに 1 つだけ。閉じ忘れを時間で閉じると、動いている配信と重なるので、管理者が閉じるまで待つ。
function open(db, [target], now) {
  if (!version(target)) throw new Error("invalid rollout");
  const all = rollouts(db);
  if (all.some(r => r.closed === null)) throw new Refusal("rollout running");
  if (blocked(db).includes(target)) throw new Refusal("rollout blocked");
  const id = all.length + 1;
  db.prepare("INSERT INTO rollouts VALUES (?, ?, 0, ?, NULL)").run(id, target, now);
  capped(db, "rollouts");
  return { rollout: id };
}

function rollout(db, number) {
  if (!serial(number)) throw new Error("invalid rollout");
  const item = rollouts(db)[number - 1];
  if (!item) throw new Error("no rollout");
  return item;
}

// 適用の直前に呼ぶ。異常の記録と同じトランザクションの列に並べ、先に記録された異常を見落とさない。
// 同じ組は二度許さない。応答を失ったときに出し直すと、二重に適用しうる。
function permit(db, [number, step]) {
  const item = rollout(db, number);
  if (!serial(step)) throw new Error("invalid step");
  if (item.closed !== null) throw new Refusal("rollout closed");
  if (blocked(db).includes(item.version)) throw new Refusal("rollout blocked");
  if (Number(step) !== item.step + 1) throw new Refusal("rollout step");
  db.prepare("UPDATE rollouts SET step = ? WHERE id = ?").run(Number(step), item.rollout);
  return { step: Number(step) };
}

function close(db, [number], now) {
  const item = rollout(db, number);
  if (item.closed !== null) return "duplicate";
  db.prepare("UPDATE rollouts SET closed = ? WHERE id = ?").run(now, item.rollout);
  return "closed";
}

export function ledger(dir, args, input, now = currentHour()) {
  if (!dir || !isAbsolute(dir)) throw new Error("disabled");
  const stat = lstatSync(dir);
  if (!stat.isDirectory() || stat.uid !== process.getuid() || (stat.mode & 0o077)) throw new Error("private directory required");
  const [command, ...params] = args;
  // 先行検査かどうかは管理者の引数からだけ決める。検査側の出力に項目を足しても fields が拒む。
  const canary = params.length === 1 && params[0] === "--canary";
  const recording = command === "record" && (canary || !params.length);
  if (recording && input === null) return "skipped";
  const file = join(dir, "trial.sqlite");
  // 場所を取り違えた空の台帳で「不良版なし」「配信中でない」と答えない。
  if (["blocked", "open", "permit", "close", "rollouts"].includes(command) && !existsSync(file)) throw new Refusal("missing");
  const db = new DatabaseSync(file, { timeout: 5000 });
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
      CREATE TABLE IF NOT EXISTS canaries (
        code TEXT, baseline TEXT, version TEXT, hour INTEGER,
        PRIMARY KEY (code, baseline, version, hour)
      ) STRICT;
      CREATE TABLE IF NOT EXISTS investigations (
        code TEXT, version TEXT, attempt INTEGER, started INTEGER, finished INTEGER, result TEXT,
        PRIMARY KEY (code, version, attempt)
      ) STRICT;
      CREATE TABLE IF NOT EXISTS rollouts (
        id INTEGER PRIMARY KEY, version TEXT, step INTEGER, opened INTEGER, closed INTEGER
      ) STRICT;
    `);
    let result;
    if (recording) result = record(db, input, now, canary);
    else if (command === "start" && params.length === 2) result = start(db, params, now);
    else if (command === "finish" && params.length === 4) result = finish(db, params, now);
    else if (command === "link" && params.length === 4) result = link(db, params, now);
    else if (command === "list" && !params.length) result = summarize(db);
    else if (command === "blocked" && !params.length) result = blocked(db);
    else if (command === "open" && params.length === 1) result = open(db, params, now);
    else if (command === "permit" && params.length === 2) result = permit(db, params);
    else if (command === "close" && params.length === 1) result = close(db, params, now);
    else if (command === "rollouts" && !params.length) result = rollouts(db);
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
    console.error(error instanceof Refusal ? "probe ledger " + error.message : "probe ledger error");
    process.exitCode = 2;
  }
}
