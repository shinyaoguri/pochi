import { test } from "node:test";
import assert from "node:assert/strict";
import { execFile, spawnSync } from "node:child_process";
import { chmodSync, existsSync, mkdtempSync, readFileSync, readdirSync, rmSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { DatabaseSync } from "node:sqlite";
import { fileURLToPath } from "node:url";
import { promisify } from "node:util";
import { ledger } from "../../templates/update-probe/ledger.mjs";

const dir = fileURLToPath(new URL("../../templates/update-probe/", import.meta.url));
const sample = (hour, code = "hooks", version = "0.5.0", baseline = "0.4.0") => ({ code, baseline, version, hour });

function trial(t) {
  const path = mkdtempSync(join(tmpdir(), "probe-canary-"));
  t.after(() => rmSync(path, { recursive: true, force: true }));
  const run = (args, hour, input = null) => ledger(path, args, input, hour);
  return {
    path, run,
    add: event => run(["record"], 100, event),
    canary: event => run(["record", "--canary"], 100, event),
    list: () => run(["list"], 100),
    blocked: () => run(["blocked"], 100),
    start: (hour, version = "0.5.0", code = "hooks") => run(["start", code, version], hour),
    finish: (attempt, result, hour) => run(["finish", "hooks", "0.5.0", String(attempt), result], hour),
    link: (hour, pr = "123", fixed = "0.5.1") => run(["link", "hooks", "0.5.0", pr, fixed], hour),
  };
}

test("先行検査は初回の異常で候補になる。再送で数は増えず、通常の記録の条件は変わらない", t => {
  const db = trial(t);
  assert.equal(db.canary(null), "skipped");
  assert.deepEqual(readdirSync(db.path), []);
  assert.equal(db.canary(sample(0, "verified")), "recorded");
  assert.equal(db.add(sample(0, "verified")), "duplicate");
  assert.equal(db.canary(sample(0, "verified")), "duplicate");
  db.add(sample(1, "verified", "0.6.0"));
  assert.equal(db.canary(sample(1, "verified", "0.6.0")), "duplicate");
  assert.deepEqual(db.list(), []);
  assert.equal(db.canary(sample(1)), "recorded");
  assert.equal(db.canary(sample(1)), "duplicate");
  assert.equal(db.add(sample(1)), "duplicate");
  db.add(sample(1, "residue"));
  db.add(sample(1, "hooks", "0.6.0"));
  assert.deepEqual(db.list().map(i => [i.code, i.version, i.state, i.count, i.canary, i.investigation]), [
    ["hooks", "0.5.0", "candidate", 1, true, "ready"],
    ["hooks", "0.6.0", "watching", 1, false, null],
    ["residue", "0.5.0", "watching", 1, false, null],
  ]);
});

test("通常の記録を後から先行検査と指定できる。同じ時間帯では先行検査の正常版で回復を確かめる", t => {
  const db = trial(t);
  db.add(sample(1, "hooks", "0.5.0", "0.3.0"));
  db.add(sample(1));
  assert.equal(db.list()[0].state, "watching");
  assert.equal(db.canary(sample(1)), "recorded");
  const [item] = db.list();
  assert.deepEqual([item.state, item.count, item.baseline], ["candidate", 1, "0.4.0"]);
  db.link(2);
  db.add(sample(3, "verified", "0.5.1"));
  assert.equal(db.list()[0].state, "recovered");
});

test("調査は候補だけで始められ、進行中は二重に始められない。終了の再送は次の調査を閉じない", t => {
  const db = trial(t);
  assert.throws(() => db.start(1));
  db.add(sample(1));
  assert.throws(() => db.start(1));
  db.canary(sample(2));
  assert.throws(() => db.start(1), /no candidate/);
  assert.deepEqual(db.start(3), { attempt: 1 });
  assert.throws(() => db.start(3), /running/);
  assert.equal(db.list()[0].investigation, "running");
  // 別の異常コードと対象版は妨げない。
  db.canary(sample(2, "residue"));
  db.canary(sample(2, "hooks", "0.6.0"));
  assert.deepEqual(db.start(3, "0.5.0", "residue"), { attempt: 1 });
  assert.deepEqual(db.start(3, "0.6.0"), { attempt: 1 });

  assert.throws(() => db.finish(2, "unreproduced", 4));
  assert.throws(() => db.finish(1, "unreproduced", 2));
  assert.equal(db.finish(1, "unreproduced", 4), "finished");
  assert.deepEqual(db.start(5), { attempt: 2 });
  assert.equal(db.finish(1, "unreproduced", 6), "duplicate");
  assert.throws(() => db.finish(1, "reproduced", 6));
  assert.equal(db.list()[0].investigation, "running");
  assert.deepEqual(db.list()[0].investigations, [
    { attempt: 1, started: 3, finished: 4, result: "unreproduced" },
    { attempt: 2, started: 5, finished: null, result: null },
  ]);
});

test("同時に始めても 1 件だけが始まる", async t => {
  const db = trial(t);
  db.canary(sample(1));
  const results = await Promise.allSettled(Array.from({ length: 6 }, () =>
    promisify(execFile)(process.execPath, ["ledger.mjs", "start", "hooks", "0.5.0"],
      { cwd: dir, env: { POCHI_PROBE_LEDGER: db.path } })));
  const started = results.filter(r => r.status === "fulfilled");
  assert.equal(started.length, 1);
  assert.deepEqual(JSON.parse(started[0].value.stdout), { attempt: 1 });
  for (const r of results.filter(r => r.status === "rejected")) {
    assert.equal(r.reason.code, 2);
    assert.equal(r.reason.stdout, "");
    assert.equal(r.reason.stderr, "probe ledger investigation running\n");
  }
  assert.equal(db.list()[0].investigations.length, 1);
});

test("再現できない終了が 3 回で引き継ぎになる。異常が続いても始めず、修正の登録と回復は働く", t => {
  const db = trial(t);
  db.canary(sample(1));
  for (let i = 1; i <= 3; i++) {
    assert.equal(db.list()[0].investigation, "ready");
    db.start(i);
    db.finish(i, "unreproduced", i);
    db.finish(i, "unreproduced", i);
  }
  assert.equal(db.list()[0].investigation, "handoff");
  assert.throws(() => db.start(4), /handoff/);
  db.canary(sample(5));
  assert.throws(() => db.start(5), /handoff/);
  assert.equal(db.list()[0].investigations.length, 3);
  assert.equal(db.link(6), "linked");
  assert.equal(db.list()[0].investigation, "linked");
  db.canary(sample(7, "verified", "0.5.1"));
  assert.deepEqual([db.list()[0].state, db.list()[0].investigation], ["recovered", null]);
});

test("再現後と修正の登録後は始めない。回復後の再発では回数を数え直し、過去の記録を残す", t => {
  const db = trial(t);
  db.canary(sample(1));
  db.start(1);
  db.finish(1, "unreproduced", 1);
  db.start(2);
  db.finish(2, "reproduced", 2);
  assert.equal(db.list()[0].investigation, "reproduced");
  assert.throws(() => db.start(3), /reproduced/);
  db.link(3);
  assert.throws(() => db.start(4), /linked/);
  db.add(sample(4, "verified", "0.5.2"));
  db.add(sample(4, "verified", "0.5.1", "0.3.0"));
  assert.equal(db.list()[0].state, "candidate");
  db.canary(sample(5, "verified", "0.5.1"));
  assert.equal(db.list()[0].state, "recovered");
  assert.throws(() => db.start(6), /no candidate/);
  assert.equal(db.finish(2, "reproduced", 6), "duplicate");

  db.canary(sample(7));
  let [item] = db.list();
  assert.deepEqual([item.state, item.investigation, item.count], ["candidate", "ready", 2]);
  for (let i = 3; i <= 5; i++) {
    assert.deepEqual(db.start(7), { attempt: i });
    db.finish(i, "unreproduced", 7);
  }
  [item] = db.list();
  assert.equal(item.investigation, "handoff");
  assert.deepEqual(item.investigations.map(i => i.attempt), [1, 2, 3, 4, 5]);
  assert.deepEqual(item.fixes, [{ pr: 123, baseline: "0.4.0", version: "0.5.1", linked: 3, recovered: 5 }]);
});

test("閉じていない調査は、回復と再発をまたいでも二重に始めさせない", t => {
  const db = trial(t);
  db.canary(sample(1));
  db.start(1);
  db.link(2);
  db.add(sample(3, "verified", "0.5.1"));
  assert.deepEqual([db.list()[0].state, db.list()[0].investigation], ["recovered", "running"]);
  db.add(sample(4));
  assert.throws(() => db.start(4), /running/);
  db.finish(1, "unreproduced", 4);
  assert.deepEqual(db.start(4), { attempt: 2 });
});

test("通常運用の繰り返しから始まった候補も同じ手順で調べられる", t => {
  const db = trial(t);
  db.add(sample(1));
  db.add(sample(2));
  assert.equal(db.list()[0].canary, false);
  assert.deepEqual(db.start(2), { attempt: 1 });
  assert.equal(db.finish(1, "reproduced", 3), "finished");
});

test("以前の形の台帳ファイルを読み、続きを記録できる", t => {
  const db = trial(t);
  const old = new DatabaseSync(join(db.path, "trial.sqlite"));
  old.exec(`
    CREATE TABLE observations (
      code TEXT, baseline TEXT, version TEXT, hour INTEGER,
      PRIMARY KEY (code, baseline, version, hour)
    ) STRICT;
    CREATE TABLE fixes (
      code TEXT, version TEXT, hour INTEGER, pr INTEGER, fixed TEXT, baseline TEXT,
      PRIMARY KEY (code, version, hour)
    ) STRICT;
    INSERT INTO observations VALUES ('hooks', '0.4.0', '0.5.0', 1), ('hooks', '0.4.0', '0.5.0', 2),
      ('verified', '0.4.0', '0.5.1', 4), ('residue', '0.4.0', '0.5.0', 2);
    INSERT INTO fixes VALUES ('hooks', '0.5.0', 3, 123, '0.5.1', '0.4.0');
  `);
  old.close();
  assert.deepEqual(db.list(), [
    { code: "hooks", version: "0.5.0", first: 1, count: 2, state: "recovered", canary: false,
      fixes: [{ pr: 123, baseline: "0.4.0", version: "0.5.1", linked: 3, recovered: 4 }],
      last: 2, baseline: "0.4.0", investigation: null, investigations: [] },
    { code: "residue", version: "0.5.0", first: 2, count: 1, state: "watching", canary: false,
      fixes: [], last: 2, baseline: "0.4.0", investigation: null, investigations: [] },
  ]);
  assert.deepEqual(db.blocked(), ["0.5.0"]);
  assert.equal(db.canary(sample(2, "residue")), "recorded");
  assert.deepEqual(db.start(5, "0.5.0", "residue"), { attempt: 1 });
  db.canary(sample(6));
  assert.deepEqual(db.start(6), { attempt: 1 });
});

test("先行検査の指定は引数だけから受け取り、秘密や命令文を出力にも台帳にも残さない", t => {
  const db = trial(t);
  const flag = join(db.path, "executed");
  const secret = "ghp_DUMMY_DO_NOT_RECORD";
  const command = "$(touch '" + flag + "')";
  db.canary(sample(1));
  db.start(1);
  const cli = (args, input = "") => spawnSync(process.execPath, ["ledger.mjs", ...args], {
    cwd: dir, input, encoding: "utf8", env: { POCHI_PROBE_LEDGER: db.path },
  });
  const event = JSON.stringify(sample(2, "residue"));
  for (const [args, input] of [
    [["record"], JSON.stringify({ ...sample(2, "residue"), canary: true })],
    [["record", "--canary"], JSON.stringify({ ...sample(2, "residue"), canary: secret })],
    [["record", "--canary"], JSON.stringify(sample(2, command))],
    [["record", "--canary", "--canary"], event],
    [["record", "--canary", secret], event],
    [["record", "canary"], event],
    [["record", command], event],
    [["start"]], [["start", "hooks"]], [["start", "hooks", "0.5.0", secret]],
    [["start", "verified", "0.5.0"]], [["start", command, "0.5.0"]], [["start", "hooks", secret]],
    [["finish", "hooks", "0.5.0", "1"]],
    [["finish", "hooks", "0.5.0", "1", secret]],
    [["finish", "hooks", "0.5.0", "1", command]],
    [["finish", "hooks", "0.5.0", "01", "reproduced"]],
    [["finish", "hooks", "0.5.0", "0", "reproduced"]],
    [["finish", "hooks", "0.5.0", "1.0", "reproduced"]],
    [["finish", "hooks", "0.5.0", command, "reproduced"]],
    [["finish", "hooks", "0.5.0", "1", "reproduced", secret]],
  ]) {
    const result = cli(args, input);
    assert.equal(result.status, 2, args.join(" "));
    assert.equal(result.stdout, "");
    assert.equal(result.stderr, "probe ledger error\n");
  }
  const items = db.list();
  assert.equal(items.length, 1);
  assert.deepEqual(items[0].investigations, [{ attempt: 1, started: 1, finished: null, result: null }]);
  assert.equal(existsSync(flag), false);
  for (const file of readdirSync(db.path)) {
    assert.doesNotMatch(readFileSync(join(db.path, file), "utf8"), /ghp_|touch/);
  }
});

test("共有ディレクトリでは始めない。観測の上限でも、既存の指定と調査は続けられる", t => {
  const db = trial(t);
  chmodSync(db.path, 0o755);
  assert.throws(() => db.canary(sample(1)));
  assert.throws(() => db.start(1));
  assert.deepEqual(readdirSync(db.path), []);
  chmodSync(db.path, 0o700);
  const record = (hour, ...flag) => db.run(["record", ...flag], 100000, sample(hour));
  for (let i = 0; i < 1000; i++) record(i * 30);
  assert.equal(db.run(["list"], 100000)[0].state, "watching");
  assert.throws(() => record(30000, "--canary"), /full/);
  assert.equal(db.run(["list"], 100000)[0].state, "watching");
  assert.equal(record(29970, "--canary"), "recorded");
  assert.deepEqual(db.start(100000), { attempt: 1 });
  assert.equal(db.finish(1, "reproduced", 100000), "finished");
});

test("異常を確認した版を不良版として返す。単発の異常と正常は含めず、回復しても外さない", t => {
  const db = trial(t);
  db.canary(sample(1, "verified", "0.6.0"));
  db.add(sample(1, "hooks", "0.7.0"));
  assert.deepEqual(db.blocked(), []);
  // 先行検査は初回から、通常運用は候補になってから。同じ版の別の異常は 1 つにまとめる。
  db.canary(sample(1, "residue"));
  db.canary(sample(1));
  assert.deepEqual(db.blocked(), ["0.5.0"]);
  db.add(sample(2, "hooks", "0.7.0"));
  assert.deepEqual(db.blocked(), ["0.5.0", "0.7.0"]);
  db.link(3);
  db.canary(sample(4, "verified", "0.5.1"));
  assert.equal(db.list().find(i => i.code === "hooks" && i.version === "0.5.0").state, "recovered");
  db.canary(sample(5, "verified", "0.5.0"));
  assert.deepEqual(db.blocked(), ["0.5.0", "0.7.0"]);
  // 修正版で別の異常が出れば、修正版も不良版になる。
  db.canary(sample(6, "residue", "0.5.1"));
  assert.deepEqual(db.blocked(), ["0.5.0", "0.5.1", "0.7.0"]);
});

test("台帳が無い・上限に達したときは、不良版なしと答えずに拒む", t => {
  const db = trial(t);
  assert.throws(() => db.blocked(), /missing/);
  assert.deepEqual(readdirSync(db.path), []);
  const cli = () => spawnSync(process.execPath, ["ledger.mjs", "blocked"], {
    cwd: dir, encoding: "utf8", env: { POCHI_PROBE_LEDGER: db.path },
  });
  const missing = cli();
  assert.deepEqual([missing.status, missing.stdout, missing.stderr], [2, "", "probe ledger missing\n"]);
  db.list();
  assert.deepEqual(db.blocked(), []);
  assert.equal(cli().stdout, "[]\n");
  assert.throws(() => db.run(["blocked", "0.5.0"], 100));

  const record = hour => db.run(["record"], 100000, sample(hour, "verified"));
  for (let i = 0; i < 999; i++) record(i);
  assert.deepEqual(db.blocked(), []);
  record(999);
  // 次の異常を残せない。新しい不良版が一覧に載らないまま進ませない。
  assert.throws(() => db.run(["record", "--canary"], 100000, sample(1000)), /full/);
  assert.throws(() => db.blocked(), /full/);
});
