import { test } from "node:test";
import assert from "node:assert/strict";
import { execFile, spawnSync } from "node:child_process";
import { chmodSync, existsSync, mkdtempSync, readFileSync, readdirSync, rmSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { fileURLToPath } from "node:url";
import { promisify } from "node:util";
import { report } from "../../templates/update-probe/report.mjs";
import { ledger } from "../../templates/update-probe/ledger.mjs";

const dir = fileURLToPath(new URL("../../templates/update-probe/", import.meta.url));
const example = () => JSON.parse(readFileSync(join(dir, "example.json"), "utf8"));
const sample = (hour, code = "hooks", version = "0.5.0") =>
  ({ code, baseline: "0.4.0", version, hour });
const link = ["link", "hooks", "0.5.0", "123", "0.5.1"];

function trial(t) {
  const path = mkdtempSync(join(tmpdir(), "probe-trial-"));
  t.after(() => rmSync(path, { recursive: true, force: true }));
  return {
    path,
    add: event => ledger(path, ["record"], event, 100),
    list: () => ledger(path, ["list"], null, 100),
    fix: (args = link, hour = 10) => ledger(path, args, null, hour),
  };
}

test("同期の一時失敗・利用者コードの失敗・保守・単発では候補を作らない", t => {
  const db = trial(t);
  const input = example();
  input.after.sync.status = "error";
  assert.equal(report(input), null);
  input.after.sync.status = "ok";
  db.add(report(input));
  assert.equal(report({ conclusion: "failure" }), null);
  input.after.ready = false;
  assert.equal(report(input), null);
  assert.deepEqual(db.list(), []);
  input.after.ready = true;
  input.after.check.result = "residue";
  db.add(report(input));
  assert.equal(db.list()[0].state, "watching");
});

test("遅れて届いた観測も時刻順でまとめ、24 時間の境界と異常の種類・版を区別する", t => {
  const db = trial(t);
  for (const e of [sample(26), sample(1), sample(25, "residue"), sample(25, "hooks", "0.6.0")]) db.add(e);
  assert.deepEqual(db.list().map(c => c.state), ["watching", "watching", "watching"]);
  db.add(sample(50));
  assert.equal(db.list().filter(c => c.state === "candidate").length, 1);
  db.add(sample(2));
  const [item] = db.list().filter(c => c.state === "candidate");
  assert.equal(item.count, 4);
  assert.equal(item.first, 1);
  assert.equal(item.last, 50);
  assert.equal(item.code, "hooks");
  assert.equal(item.version, "0.5.0");
});

test("模擬障害を再現し、修正 PR と対応する版の新しい検査だけで回復する。再発も同じ記録に残る", t => {
  const db = trial(t);
  // 一時領域だけで本物の hook を動かす。故障版では終了側の受け口を取り違える。
  function runHooks(broken) {
    const inbox = mkdtempSync(join(tmpdir(), "probe-inbox-"));
    t.after(() => rmSync(inbox, { recursive: true, force: true }));
    for (const kind of ["started", "completed"]) {
      const result = spawnSync("/bin/sh", ["../../internal/jobhook/hook.sh"], {
        cwd: dir, env: {
          RUNNER_NAME: "r1", POCHI_JOBHOOK_KIND: kind,
          POCHI_JOBHOOK_INBOX: broken && kind === "completed" ? join(inbox, "missing") : inbox,
        },
      });
      assert.equal(result.status, 0);
    }
    return readFileSync(join(inbox, "r1.jsonl"), "utf8").trim().split("\n").map(line => JSON.parse(line).kind);
  }
  const faulty = runHooks(true);
  const corrected = runHooks(false);
  assert.deepEqual(faulty, ["started"]);
  assert.deepEqual(corrected, ["started", "completed"]);
  function probe(hour, version, broken) {
    const input = example();
    const p = input.after;
    p.expected = p.mark.version = p.check.version = version;
    for (const obj of [p, p.sync, p.mark, p.check]) {
      for (const k of Object.keys(obj)) if (k.endsWith("At") || k === "deadline") obj[k] += hour * 3600;
    }
    p.mark.hooks = (broken ? faulty : corrected).includes("completed") ? "both" : "start-only";
    return report(input);
  }
  const regression = probe(1, "0.5.0", true);
  assert.deepEqual(regression, sample(1));
  db.add(regression);
  assert.throws(() => db.fix());
  db.add(probe(2, "0.5.0", true));
  db.add(probe(9, "0.5.1", false));
  db.fix();
  db.fix();
  db.add(probe(10, "0.5.1", false));
  db.add(probe(11, "0.5.2", false));
  db.add({ ...probe(12, "0.5.1", false), baseline: "0.3.0" });
  assert.equal(db.list()[0].state, "candidate");
  const fixed = probe(13, "0.5.1", false);
  assert.deepEqual(fixed, sample(13, "verified", "0.5.1"));
  db.add(fixed);
  assert.equal(db.list()[0].state, "recovered");
  db.add(regression);
  assert.equal(db.list()[0].state, "recovered");
  db.add(probe(14, "0.5.0", true));
  db.add(probe(15, "0.5.1", false));
  const items = db.list();
  assert.equal(items.length, 1);
  assert.equal(items[0].state, "candidate");
  assert.equal(items[0].count, 3);
  assert.deepEqual(items[0].fixes, [{ pr: 123, baseline: "0.4.0", version: "0.5.1", linked: 10, recovered: 13 }]);
});

test("同じ時間帯の別の Mac、並行書き込み、作成応答を捨てた再送も 1 回", async t => {
  const db = trial(t);
  const env = { POCHI_PROBE_LEDGER: db.path };
  const input = example();
  input.after.mark.hooks = "end-only";
  const writes = Array.from({ length: 6 }, (_, i) => {
    input.machine = input.before.machine = input.after.machine = "machine" + i;
    const child = promisify(execFile)(process.execPath, ["ledger.mjs", "record"], { cwd: dir, env });
    child.child.stdin.end(JSON.stringify(report(input)));
    return child;
  });
  await Promise.all(writes);
  db.add(sample(0));
  db.add({ ...sample(0), baseline: "0.3.0" });
  assert.equal(db.list().length, 1);
  assert.equal(db.list()[0].count, 1);
  assert.equal(db.list()[0].state, "watching");
});

test("検査側は読み取りだけで実行でき、命令・ログ・識別子を台帳や出力に渡さない", t => {
  const db = trial(t);
  const flag = join(db.path, "executed");
  const secret = "ghp_DUMMY_DO_NOT_RECORD";
  const command = "$(touch '" + flag + "')";
  const input = example();
  input.machine = input.before.machine = input.after.machine = secret;
  input.after.mark.hooks = "start-only";
  Object.assign(input.after.mark, { log: command, repo: "private/example", actor: secret, url: "https://example.invalid" });
  const check = data => spawnSync(process.execPath, [
    "--permission", "--allow-fs-read=" + dir, "report.mjs",
  ], { cwd: dir, input: data, encoding: "utf8", env: {} });
  const write = data => spawnSync(process.execPath, ["ledger.mjs", "record"], {
    cwd: dir, input: data, encoding: "utf8", env: { POCHI_PROBE_LEDGER: db.path },
  });
  const event = check(JSON.stringify(input));
  assert.equal(event.status, 0);
  assert.deepEqual(JSON.parse(event.stdout), sample(0));
  assert.equal(write(event.stdout).status, 0);
  for (const value of [command, JSON.stringify(input), JSON.stringify({ ...sample(0), extra: secret }),
    JSON.stringify({ ...sample(0), code: command }), JSON.stringify({ ...sample(0), pr: 999 })]) {
    const result = write(value);
    assert.equal(result.status, 2);
    assert.equal(result.stdout, "");
    assert.doesNotMatch(result.stderr, /ghp_|touch|private|invalid/);
  }
  assert.equal(check(JSON.stringify({ ...input, log: "x".repeat(65536) })).status, 2);
  assert.equal(write(" ".repeat(512) + event.stdout).status, 2);
  const malformed = check(secret);
  assert.equal(malformed.status, 2);
  assert.doesNotMatch(event.stderr + malformed.stderr + malformed.stdout, /ghp_|touch|private/);
  assert.equal(existsSync(flag), false);
  for (const file of readdirSync(db.path)) {
    assert.doesNotMatch(readFileSync(join(db.path, file), "utf8"), /ghp_|touch|private|example\.invalid/);
  }
});

test("保存側でも型・範囲と管理者の引数を検査する", t => {
  const db = trial(t);
  for (const change of [
    { code: "unknown" }, { code: ["hooks"] }, { baseline: "0.5.0" }, { baseline: "0.0.0" },
    { version: "01.2.3" }, { version: "1.2.3456789" }, { version: ["1.2.3"] },
    { hour: "1" }, { hour: -1 }, { hour: 101 }, { hour: 1.1 },
  ]) assert.throws(() => db.add({ ...sample(1), ...change }));
  db.add(sample(1));
  db.add(sample(2));
  for (const arg of ["0", "-1", "9999999999", "1; exit", "1.5"]) {
    assert.throws(() => db.fix(["link", "hooks", "0.5.0", arg, "0.5.1"]));
  }
  assert.throws(() => db.fix(["link", "hooks", "0.5.0", "123", "0.4.0"]));
  assert.deepEqual(db.list()[0].fixes, []);
});

test("明示しない場合・共有ディレクトリには書かない。上限でも既存の再送は安全", t => {
  const db = trial(t);
  assert.throws(() => ledger(undefined, ["record"], sample(0)));
  assert.throws(() => ledger(".", ["record"], sample(0)));
  chmodSync(db.path, 0o755);
  assert.throws(() => db.add(sample(0)));
  assert.deepEqual(readdirSync(db.path), []);
  chmodSync(db.path, 0o700);
  assert.equal(db.add(null), "skipped");
  assert.deepEqual(readdirSync(db.path), []);
  for (let i = 0; i < 1000; i++) ledger(db.path, ["record"], sample(i), 1000);
  assert.throws(() => ledger(db.path, ["record"], sample(1000), 1000), /full/);
  assert.equal(db.add(sample(0)), "duplicate");
  assert.equal(db.list()[0].count, 1000);
});

test("修正登録時の正常版を固定する。修正版で同じ時間帯に失敗も観測した場合は回復としない", t => {
  const db = trial(t);
  db.add(sample(1));
  db.add(sample(2));
  db.fix();
  db.add({ ...sample(11), baseline: "0.3.0" });
  db.add({ ...sample(12, "verified", "0.5.1"), baseline: "0.3.0" });
  assert.equal(db.list()[0].state, "candidate");
  db.add(sample(13, "verified", "0.5.1"));
  db.add(sample(13, "residue", "0.5.1"));
  assert.equal(db.list()[0].state, "candidate");
  db.add(sample(14, "verified", "0.5.1"));
  assert.equal(db.list()[0].state, "recovered");
});
