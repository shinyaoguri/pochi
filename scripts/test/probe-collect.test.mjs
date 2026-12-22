// 更新前後の検査の観測を集める部分 (templates/update-probe/observe.sh・collect.mjs) のテスト。
// GitHub と時計は偽物。実機の置き場は一時ディレクトリで代え、observe.sh は実際に動かす。
import { test } from "node:test";
import assert from "node:assert/strict";
import { createHash } from "node:crypto";
import { spawnSync } from "node:child_process";
import { chmodSync, existsSync, mkdirSync, mkdtempSync, readFileSync, realpathSync, rmSync, statSync, symlinkSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { fileURLToPath } from "node:url";
import { collector, fetchArtifact, workDir } from "../../templates/update-probe/collect.mjs";
import { canary } from "../../templates/update-probe/evidence.mjs";
import { ledger } from "../../templates/update-probe/ledger.mjs";

const dir = fileURLToPath(new URL("../../templates/update-probe/", import.meta.url));
const REPO = "example/probe";
const RUNNER = "mac-mini-1-2";
const COMMIT = "a".repeat(64); // pochi のリポジトリは SHA-256 形式
const DIGEST = "b".repeat(64);
const BINARY = "c".repeat(64);
const SECRET = "private-dummy";
const iso = t => new Date(t * 1000).toISOString().replace(".000Z", "Z");
const sha = text => createHash("sha256").update(text).digest("hex");

function scratch(t) {
  const path = realpathSync(mkdtempSync(join(tmpdir(), "probe-collect-")));
  t.after(() => rmSync(path, { recursive: true, force: true }));
  return path;
}

// ---- 実機側: observe.sh

// run ID 11・12 の照合用ハッシュ。internal/jobstats の TestJobHashFixed と同じ値 (式が変わればどちらかが落ちる)。
const HASH = { 11: "82033f9a9ad4", 12: "45b9af44a8ac" };
const hook = (k, run, extra = {}) => JSON.stringify({ v: 1, k, t: iso(1000), r: RUNNER, j: HASH[run], at: iso(1000), a: 1, ...extra });
const both = [hook("start", 11), hook("end", 11), hook("start", 12), hook("end", 12)];

function machine(t, { stats = both, previous, state = {}, runners, binary = "pochi-binary" } = {}) {
  const root = scratch(t);
  mkdirSync(join(root, "var/pochi/home/stats"), { recursive: true });
  mkdirSync(join(root, "usr/local/bin"), { recursive: true });
  writeFileSync(join(root, "usr/local/bin/pochi"), binary);
  const file = join(root, "var/pochi/home/stats/stats.jsonl");
  if (stats) writeFileSync(file, stats.map(l => l + "\n").join(""));
  if (previous) writeFileSync(file + ".1", previous.map(l => l + "\n").join(""));
  writeFileSync(join(root, "state.json"), JSON.stringify({
    type: "snapshot", v: 1, machine: { id: "mac-mini-1", displayName: SECRET },
    runners: runners ?? [{ name: "mac-mini-1-1", status: "busy", job: { repo: SECRET } }, { name: RUNNER, status: "idle", job: null }],
    recent: [{ repo: SECRET, actor: SECRET }],
    sync: { status: "ok", revision: SECRET, checkedAt: iso(1100) },
    agent: { version: "0.8.0", startedAt: iso(500) }, ...state,
  }));
  return { root, file };
}

function observe({ root }, args = [RUNNER, REPO, "11", "12"], wait = "0") {
  const r = spawnSync("/bin/sh", [join(dir, "observe.sh"), ...args], {
    encoding: "utf8",
    env: { PATH: process.env.PATH, POCHI_PROBE_ROOT: root, POCHI_PROBE_STATE: "file://" + join(root, "state.json"), POCHI_PROBE_WAIT: wait },
  });
  return { ...r, value: r.status === 0 ? JSON.parse(r.stdout) : undefined };
}

test("実機の観測は決めた項目だけを 1 行で出す", t => {
  const before = Math.floor(Date.now() / 1000);
  const r = observe(machine(t));
  assert.equal(r.status, 0, r.stderr);
  assert.equal(r.stdout.trim().split("\n").length, 1);
  const { observedAt, ...rest } = r.value;
  assert.ok(observedAt >= before && observedAt <= Date.now() / 1000);
  assert.deepEqual(rest, {
    v: 1, machine: "mac-mini-1", version: "0.8.0", agentStartedAt: 500, sync: { status: "ok", checkedAt: 1100 },
    ready: true, binary: sha("pochi-binary"), hooks: ["both", "both"],
  });
  for (const word of [SECRET, REPO, HASH[11], HASH[12], RUNNER]) assert.ok(!r.stdout.includes(word) && !r.stderr.includes(word), word);
});

for (const [name, options, hooks] of [
  ["終了だけ無い", { stats: both.slice(0, 3) }, ["both", "start-only"]],
  ["開始だけ無い", { stats: both.slice(1) }, ["end-only", "both"]],
  ["両方とも無い", { stats: both.slice(0, 2) }, ["both", null]],
  ["世代が切り替わった", { previous: both.slice(0, 3), stats: both.slice(3) }, ["both", "both"]],
  ["同じ hook が 2 つある", { stats: [...both, hook("end", 12, { at: iso(1001) })] }, ["both", null]],
  ["別のランナーの記録", { stats: [...both.slice(0, 3), hook("end", 12, { r: "mac-mini-1-1" })] }, ["both", "start-only"]],
  ["再実行の記録", { stats: [...both.slice(0, 3), hook("end", 12, { a: 2 })] }, ["both", "start-only"]],
  ["API の結果は終了に数えない", { stats: [...both.slice(0, 3), hook("api", 12)] }, ["both", "start-only"]],
  // 欠けて見える hook が、読めない行に入っていたかもしれない。揃っている組の判定には影響しない
  ["読めない行がある", { stats: [...both.slice(0, 3), '{"v":1,"k":"en'] }, ["both", null]],
  ["記録が無い", { stats: null }, [null, null]],
]) test("hook の対応: " + name, t => {
  const r = observe(machine(t, options));
  assert.equal(r.status, 0, r.stderr);
  assert.deepEqual(r.value.hooks, hooks);
});

test("片方の hook が遅れて届いたら、待って両方を数える", t => {
  const m = machine(t, { stats: both.slice(0, 3) });
  const late = spawnSync("/bin/sh", ["-c", `(sleep 1; printf '%s\\n' "$LATE" >> "$FILE") & exec /bin/sh "$0" "$@"`,
    join(dir, "observe.sh"), RUNNER, REPO, "11", "12"], {
    encoding: "utf8",
    env: { PATH: process.env.PATH, LATE: both[3], FILE: m.file, POCHI_PROBE_ROOT: m.root,
      POCHI_PROBE_STATE: "file://" + join(m.root, "state.json"), POCHI_PROBE_WAIT: "20" },
  });
  assert.equal(late.status, 0, late.stderr);
  assert.deepEqual(JSON.parse(late.stdout).hooks, ["both", "both"]);
});

for (const [name, change] of [
  ["保守の休止中", m => writeFileSync(join(m.root, "var/pochi/maintenance.json"), "{}")],
  ["入れ直しの途中", m => writeFileSync(join(m.root, "var/pochi/reload.json"), "{}")],
  ["壊れたリンクの記録", m => symlinkSync("missing", join(m.root, "var/pochi/maintenance.json"))],
]) test(name + "は受付できる状態と数えない", t => {
  const m = machine(t);
  change(m);
  assert.equal(observe(m).value.ready, false);
});

for (const [name, runners] of [
  ["対象のランナーが無い", []],
  ["対象のランナーが offline", [{ name: RUNNER, status: "offline", job: null }]],
]) test(name + "なら受付できる状態と数えない", t => assert.equal(observe(machine(t, { runners })).value.ready, false));

test("状態の値が知っている形でなければ、写さず省く", t => {
  const r = observe(machine(t, { state: {
    machine: { id: SECRET + " $(id)" }, agent: { version: SECRET, startedAt: SECRET }, sync: { status: SECRET, checkedAt: SECRET },
  } }));
  assert.equal(r.status, 0, r.stderr);
  assert.deepEqual([r.value.machine, r.value.version, r.value.agentStartedAt, r.value.sync], [null, null, null, { status: null, checkedAt: null }]);
  assert.ok(!r.stdout.includes(SECRET));
});

test("引数の誤りと応答の途絶では、何も出さずに 2 で終わる", t => {
  const m = machine(t);
  for (const args of [[], [RUNNER, REPO, "11"], [RUNNER, REPO, "11", "11"], [RUNNER, REPO, "11", "x"], [RUNNER, SECRET, "11", "12"], [SECRET + ";id", REPO, "11", "12"]]) {
    const r = observe(m, args);
    assert.equal(r.status, 2, args.join(" "));
    assert.equal(r.stdout, "");
    assert.ok(!r.stderr.includes(SECRET));
  }
  rmSync(join(m.root, "state.json"));
  const r = observe(m);
  assert.equal(r.status, 2);
  assert.equal(r.stdout, "");
});

// ---- 管理側: collect.mjs

// 偽の GitHub。起こした run は、作られた時刻から 10 秒後に始まり 10 秒で終わる。
function world(t, options = {}) {
  const w = { clock: 1000, next: 11, runs: new Map(), cancelled: [], dispatched: [], repo: { private: true, full_name: REPO, default_branch: "main" },
    variable: RUNNER, runner: RUNNER, attempt: 1, result: () => undefined, stuck: () => false, noUrl: false, ...options };
  w.gh = async args => {
    const line = args.join(" ");
    if (args[0] === "workflow") {
      const id = String(w.next++);
      const mark = args.find(a => a.startsWith("mark_run="))?.slice(9) ?? "";
      w.dispatched.push({ id, mark });
      w.runs.set(id, { id, mark, at: w.clock });
      return w.noUrl ? "" : `https://github.com/${REPO}/actions/runs/${id}\n`;
    }
    if (args[0] === "run" && args[1] === "cancel") { w.cancelled.push(args[2]); return ""; }
    if (line === `api repos/${REPO}`) return JSON.stringify(w.repo);
    if (line === `api repos/${REPO}/actions/variables/POCHI_PROBE_RUNNER`) return JSON.stringify({ value: w.variable });
    let m = line.match(/\/actions\/runs\/(\d+)$/);
    if (m) {
      const run = w.runs.get(m[1]);
      const done = !w.stuck(run) && w.clock >= run.at + 20;
      return JSON.stringify({ id: Number(run.id), status: done ? "completed" : "queued", run_attempt: w.attempt, event: "workflow_dispatch", head_branch: "main" });
    }
    m = line.match(/\/actions\/runs\/(\d+)\/attempts\/1\/jobs$/);
    if (m) {
      const run = w.runs.get(m[1]);
      const word = w.result(run) ?? (run.mark ? "clean" : "marked");
      return JSON.stringify({ total_count: 1, jobs: [{ id: Number(run.id) * 10, runner_name: w.runner, started_at: iso(run.at + 10), completed_at: iso(run.at + 20),
        conclusion: ["marked", "clean"].includes(word) ? "success" : "failure" }] });
    }
    m = line.match(/\/actions\/jobs\/(\d+)\/logs( --allow-escape-sequences)?$/);
    if (m) {
      // 実物の gh は、制御文字を含む応答を、この指定が無ければ出さない。ジョブのログには色付けの制御文字が入る
      if (!m[2]) throw new Error("the response contains terminal escape sequences");
      const run = w.runs.get(String(m[1] / 10));
      const word = w.result(run) ?? (run.mark ? "clean" : "marked");
      // 実物と同じく、実行した文そのものもログに載る
      return [`2026-12-22T00:00:00.0000000Z ##[group]Run set -eu`, `2026-12-22T00:00:00.0000000Z \u001b[36;1m  echo marked\u001b[0m`,
        `2026-12-22T00:00:00.0000000Z   echo residue`, `2026-12-22T00:00:01.0000000Z ${word}`, `2026-12-22T00:00:01.0000000Z ${SECRET}`].join("\n");
    }
    throw new Error("unexpected gh " + line + " " + SECRET);
  };
  w.dir = scratch(t);
  chmodSync(w.dir, 0o700);
  w.artifact = async () => ({ commit: COMMIT, digest: DIGEST, binary: BINARY });
  w.c = collector({ dir: w.dir, gh: args => w.gh(args), now: () => w.clock, sleep: async s => { w.clock += s; }, artifact: v => w.artifact(v) });
  return w;
}

const observation = (w, version, change = () => {}) => {
  w.clock += 30;
  const o = { v: 1, machine: "mac-mini-1", version, agentStartedAt: 500, sync: { status: "ok", checkedAt: w.clock - 5 }, ready: true,
    binary: BINARY, hooks: ["both", "both"], observedAt: w.clock };
  change(o);
  return o;
};

const init = w => w.c.init({ repo: REPO, machine: "mac-mini-1", runner: RUNNER, baseline: "0.8.0", version: "0.8.1" });

async function whole(w, { before, after, middle } = {}) {
  init(w);
  await w.c.run("before");
  w.c.add("before", observation(w, "0.8.0", before));
  w.clock += 1000;
  middle?.();
  await w.c.run("after");
  const last = w.c.add("after", observation(w, "0.8.1", o => { o.agentStartedAt = 2000 > w.clock ? 500 : 1500; after?.(o); }));
  w.clock += 1;
  const expected = JSON.parse(readFileSync(join(w.dir, "expected.json"), "utf8"));
  return { last, expected, evidence: w.c.evidence(), result: canary(expected, w.c.evidence(), w.clock) };
}

test("正常な前後 1 組が、照合と台帳の記録まで通る", async t => {
  const w = world(t);
  const { result, evidence, last } = await whole(w);
  assert.deepEqual(result, { event: { code: "verified", baseline: "0.8.0", version: "0.8.1", hour: 0 }, reason: "verified" });
  assert.deepEqual(w.dispatched, [{ id: "11", mark: "" }, { id: "12", mark: "11" }, { id: "13", mark: "" }, { id: "14", mark: "13" }]);
  assert.equal(last.status, "ok");
  assert.equal(last.busy, 20);
  assert.equal(last.seconds, evidence.probe.after.observedAt - evidence.probe.after.openedAt);
  // 実際の run ID・Mac・ランナー・リポジトリは、照合へ渡す形に残さない
  const text = JSON.stringify(evidence);
  for (const word of [REPO, RUNNER, "mac-mini-1", SECRET, '"11"', '"14"']) assert.ok(!text.includes(word), word);
  const db = scratch(t);
  assert.ok(ledger);
  const r = spawnSync(process.execPath, [join(dir, "ledger.mjs"), "record", "--canary"],
    { input: JSON.stringify(result.event), env: { ...process.env, POCHI_PROBE_LEDGER: db }, encoding: "utf8" });
  assert.equal(r.status, 0, r.stderr);
});

for (const [name, options, reason] of [
  ["更新後だけ終了の hook が欠ける", { after: o => o.hooks[0] = "start-only" }, "hooks"],
  ["同期が失敗している", { after: o => o.sync.status = "error" }, "sync"],
  ["同期の確認が検査より古い", { after: o => o.sync.checkedAt = 900 }, "sync"],
  ["別の Mac で観測した", { after: o => o.machine = "mac-mini-9" }, "target"],
  ["版が上がっていない", { after: o => o.version = "0.8.0" }, "target"],
  ["版を読めない", { after: o => o.version = null }, "target"],
  ["配布物と違うバイナリ", { after: o => o.binary = "d".repeat(64) }, "artifact"],
  ["検査中にエージェントが起動し直した", { after: o => o.agentStartedAt = o.observedAt - 1 }, "unavailable"],
  ["保守中", { after: o => o.ready = false }, "unavailable"],
  ["hook の記録を読めない", { after: o => o.hooks = [null, "both"] }, "evidence"],
  ["期限の後に観測した", { after: o => { o.observedAt += 3600; o.sync.checkedAt = o.observedAt; } }, "timeout"],
]) test(name + ": 理由が " + reason, async t => {
  const w = world(t);
  if (reason === "timeout") {
    const add = w.c.add;
    w.c.add = (phase, o) => { if (phase === "after") w.clock += 3600; return add(phase, o); };
  }
  const { result } = await whole(w, options);
  assert.equal(result.reason, reason);
  assert.equal(result.event?.code ?? null, reason === "hooks" ? "hooks" : null);
});

test("更新後だけ印が残れば異常。別の失敗は残存と数えない", async t => {
  const w = world(t, { result: run => run.id === "14" ? "residue" : undefined });
  assert.equal((await whole(w)).result.event.code, "residue");
  const other = world(t, { result: run => run.id === "14" ? "exit" : undefined });
  const { result } = await whole(other);
  assert.deepEqual([result.event, result.reason], [null, "evidence"]);
});

test("ログに結果の語が 2 つあれば、どちらとも決めない", async t => {
  const w = world(t, { result: run => run.id === "14" ? "residue\n2026-12-22T00:00:01.0000000Z clean" : undefined });
  const { result } = await whole(w);
  assert.deepEqual([result.event, result.reason], [null, "evidence"]);
});

test("GitHub の応答が一時的に失敗しても、期限までは読み直す", async t => {
  const w = world(t);
  init(w);
  const gh = w.gh;
  let failures = 3;
  w.gh = async args => {
    if (args[0] === "api" && args[1].includes("/actions/runs/") && failures-- > 0) throw new Error(SECRET);
    return gh(args);
  };
  await w.c.run("before");
  assert.equal(w.c.add("before", observation(w, "0.8.0")).status, "ok");
  // 失敗が続けば、応答の中身を出さずに期限で止まる
  const down = world(t);
  init(down);
  const ok = down.gh;
  down.gh = async args => {
    if (args[0] === "api" && args[1].includes("/actions/runs/")) throw new Error(SECRET);
    return ok(args);
  };
  await assert.rejects(down.c.run("before"), { message: "timeout" });
});

test("終わった run を読めないままなら、期限を待たず、取り消しもせずに止まる", async t => {
  const w = world(t);
  init(w);
  const gh = w.gh;
  w.gh = async args => {
    if (args[1]?.endsWith("/logs")) throw new Error(SECRET);
    return gh(args);
  };
  await assert.rejects(w.c.run("before", 60), { message: "read" });
  assert.ok(w.clock < 1000 + 180, String(w.clock));
  assert.deepEqual(w.cancelled, []);
  assert.equal(w.dispatched.length, 1);
});

test("同期が一度失敗しても、期限内に観測し直せる", async t => {
  const w = world(t);
  init(w);
  await w.c.run("before");
  assert.deepEqual(w.c.add("before", observation(w, "0.8.0", o => o.sync.status = "error")).reason, "sync");
  assert.deepEqual(w.c.add("before", observation(w, "0.8.0")).status, "ok");
});

test("別のランナーで走った run は対象違いにし、続けて起こさない", async t => {
  const w = world(t, { runner: "mac-mini-1-1" });
  init(w);
  await assert.rejects(w.c.run("before"), { message: "mark" });
  assert.equal(w.dispatched.length, 1);
});

test("期限が来たら自分が起こした run だけを取り消し、次を起こさない", async t => {
  const w = world(t, { stuck: () => true });
  init(w);
  await assert.rejects(w.c.run("before"), { message: "timeout" });
  assert.deepEqual(w.cancelled, ["11"]);
  assert.equal(w.dispatched.length, 1);
});

test("2 回目が始まらなければ、2 回目だけを取り消す", async t => {
  const w = world(t, { stuck: run => run.mark !== "" });
  init(w);
  await assert.rejects(w.c.run("before"), { message: "timeout" });
  assert.deepEqual(w.cancelled, ["12"]);
});

test("起こした run を特定できなければ、推測せずに止まる", async t => {
  const w = world(t, { noUrl: true });
  init(w);
  await assert.rejects(w.c.run("before"), { message: "dispatch" });
  assert.deepEqual(w.cancelled, []);
});

test("期限は検査の前に書き、同じ組をやり直して書き換えられない", async t => {
  const w = world(t);
  init(w);
  let seen;
  const gh = w.gh;
  w.gh = async args => {
    if (args[0] === "workflow") seen ??= JSON.parse(readFileSync(join(w.dir, "expected.json"), "utf8")).window.before;
    return gh(args);
  };
  await w.c.run("before");
  assert.deepEqual(seen, { openedAt: 1000, deadline: 1900 });
  await assert.rejects(w.c.run("before"), { message: "started" });
  assert.throws(() => init(w), { message: "exists" });
});

test("更新前を確かめるまで更新後へ進まない。配布物は更新後の検査の前に確かめる", async t => {
  const w = world(t);
  init(w);
  await assert.rejects(w.c.run("after"), { message: "baseline" });
  await w.c.run("before");
  w.c.add("before", observation(w, "0.8.0", o => o.hooks = ["both", "start-only"]));
  await assert.rejects(w.c.run("after"), { message: "baseline" });
  w.c.add("before", observation(w, "0.8.0"));
  w.artifact = async () => { throw new Error(SECRET); };
  await assert.rejects(w.c.run("after"), { message: "artifact" });
  assert.equal(w.dispatched.length, 2);
  // 配布物を確かめられなかっただけなら、検査は始まっていないのでやり直せる
  w.artifact = async () => ({ commit: COMMIT, digest: DIGEST, binary: BINARY });
  await w.c.run("after");
  assert.equal(w.dispatched.length, 4);
});

for (const [name, change] of [
  ["公開リポジトリ", w => w.repo.private = false],
  ["改名されたリポジトリ", w => w.repo.full_name = "example/other"],
  ["別のランナーを指す変数", w => w.variable = "mac-mini-1-1"],
]) test(name + "では検査を起こさない", async t => {
  const w = world(t);
  init(w);
  change(w);
  await assert.rejects(w.c.run("before"), { message: "repository" });
  assert.equal(w.dispatched.length, 0);
  assert.ok(!existsSync(join(w.dir, "before.started")));
});

test("観測の形が違えば受け取らず、入力の値を理由に出さない", async t => {
  const w = world(t);
  init(w);
  assert.throws(() => w.c.add("before", observation(w, "0.8.0")), { message: "order" });
  await w.c.run("before");
  for (const change of [o => o.extra = SECRET, o => o.version = SECRET, o => o.hooks = [SECRET, "both"], o => o.sync = null,
    o => delete o.binary, o => o.observedAt = "1", o => o.observedAt = w.clock + 60, o => o.v = 2, o => o.machine = SECRET + " $(id)"]) {
    assert.throws(() => w.c.add("before", observation(w, "0.8.0", change)), { message: "observation" });
  }
  assert.throws(() => w.c.evidence(), { message: "order" });
});

test("版・ランナー・リポジトリの指定が違えば始めない", t => {
  const w = world(t);
  const good = { repo: REPO, machine: "mac-mini-1", runner: RUNNER, baseline: "0.8.0", version: "0.8.1" };
  for (const bad of [{ repo: "x" }, { repo: "a/b;id" }, { machine: "A B" }, { runner: "a b" }, { baseline: "v0.8.0" }, { version: "0.8.0" }, { version: undefined }]) {
    assert.throws(() => w.c.init({ ...good, ...bad }), { message: "arguments" });
  }
  assert.ok(!existsSync(join(w.dir, "session.json")));
  w.c.init(good);
  assert.equal(statSync(join(w.dir, "session.json")).mode & 0o077, 0);
});

test("作業の置き場は、リポジトリの外の、本人だけが読めるディレクトリに限る", t => {
  const path = scratch(t);
  chmodSync(path, 0o700);
  assert.equal(workDir(path), path);
  chmodSync(path, 0o750);
  assert.throws(() => workDir(path), { message: "directory" });
  chmodSync(path, 0o700);
  symlinkSync(path, join(path, "link"));
  for (const bad of [undefined, "", "relative", join(path, "link"), join(path, "missing"), dir]) assert.throws(() => workDir(bad), { message: "directory" });
});

test("配布物は、署名と SHA-256 を確かめてから中のバイナリを量る", async t => {
  const release = scratch(t);
  const run = (cmd, args, input) => {
    const r = spawnSync(cmd, args, { cwd: release, input, encoding: "utf8" });
    assert.equal(r.status, 0, r.stderr);
    return r.stdout;
  };
  writeFileSync(join(release, "pochi"), "new-binary");
  run("tar", ["-czf", "pochi-macos-arm64.tar.gz", "pochi"]);
  const digest = sha(readFileSync(join(release, "pochi-macos-arm64.tar.gz")));
  run("ssh-keygen", ["-q", "-t", "ed25519", "-N", "", "-f", "key"]);
  writeFileSync(join(release, "signers"), `pochi-release namespaces="pochi-release" ${readFileSync(join(release, "key.pub"), "utf8")}`);
  const sign = text => {
    writeFileSync(join(release, "SHA256SUMS"), text);
    rmSync(join(release, "SHA256SUMS.sig"), { force: true });
    run("ssh-keygen", ["-q", "-Y", "sign", "-f", "key", "-n", "pochi-release", "SHA256SUMS"]);
  };
  const gh = async args => {
    if (args[0] === "api") return JSON.stringify({ sha: COMMIT });
    const to = args[args.indexOf("--dir") + 1];
    for (const name of ["SHA256SUMS", "SHA256SUMS.sig", "pochi-macos-arm64.tar.gz"]) writeFileSync(join(to, name), readFileSync(join(release, name)));
    return "";
  };
  const get = () => fetchArtifact("0.8.1", { gh, dir: scratch(t), signers: join(release, "signers") });
  sign(`${digest}  pochi-macos-arm64.tar.gz\n${"e".repeat(64)}  setup.sh\n`);
  assert.deepEqual(await get(), { commit: COMMIT, digest, binary: sha("new-binary") });
  sign(`${"e".repeat(64)}  pochi-macos-arm64.tar.gz\n`);
  await assert.rejects(get(), { message: "artifact" });
  sign(`${digest}  pochi-macos-arm64.tar.gz\n`);
  writeFileSync(join(release, "SHA256SUMS"), `${digest}  pochi-macos-arm64.tar.gz\n${digest}  other\n`); // 署名の後の書き換え
  await assert.rejects(get(), { message: "artifact" });
});

test("コマンドとして起こしたときも、失敗を固定語で伝える", t => {
  const path = scratch(t);
  chmodSync(path, 0o700);
  const cli = (args, env = { POCHI_PROBE_DIR: path }, input = "") =>
    spawnSync(process.execPath, [join(dir, "collect.mjs"), ...args], { env: { PATH: process.env.PATH, ...env }, input, encoding: "utf8" });
  let r = cli(["init", REPO, "mac-mini-1", RUNNER, "0.8.0", "0.8.1"], {});
  assert.deepEqual([r.status, r.stderr.trim()], [2, "probe collect directory"]);
  assert.equal(cli(["init", REPO, "mac-mini-1", RUNNER, "0.8.0", "0.8.1"]).status, 0);
  r = cli(["add", "before"], undefined, "{" + SECRET);
  assert.deepEqual([r.status, r.stdout, r.stderr.trim()], [2, "", "probe collect observation"]);
  r = cli([SECRET]);
  assert.deepEqual([r.status, r.stderr.trim()], [2, "probe collect arguments"]);
});
