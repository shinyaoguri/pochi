// 管理側。検査用の run を起こし、GitHub の記録と実機の観測 (observe.sh) から、照合 (evidence.mjs) へ渡す入力を組み立てる。
// 版の変更・配信・復旧・起票はしない。理由は固定語で伝え、入力や GitHub の応答を写さない (docs/decisions/0330)。
import { execFile } from "node:child_process";
import { createHash } from "node:crypto";
import { closeSync, existsSync, lstatSync, mkdtempSync, openSync, readFileSync, realpathSync, renameSync, rmSync, writeFileSync } from "node:fs";
import { isAbsolute, join, relative } from "node:path";
import { fileURLToPath, pathToFileURL } from "node:url";
import { promisify } from "node:util";
import { artifact as validArtifact, identifier, readInput, version as validVersion } from "./fields.mjs";
import { checkPair } from "./judge.mjs";

const root = fileURLToPath(new URL("../../", import.meta.url));
const POCHI = "shinyaoguri/pochi";
const ARCHIVE = "pochi-macos-arm64.tar.gz";
const phases = ["before", "after"];
// 照合と台帳に残す仮名。実際の値はこの作業ディレクトリの session.json にだけ置く。
const MACHINE = "m1", RUNNER_ALIAS = "r1", OTHER = "other";
const POLL = 5;
// 終わった run の記録を読み直す長さ。GitHub への反映の遅れを待つためのもので、これを過ぎたら読めないものとして止まる。
const SETTLE = 60;

export class Refusal extends Error {}
const refuse = reason => { throw new Refusal(reason); };
const attempt = async (reason, work) => {
  try {
    return await work();
  } catch {
    refuse(reason); // 元の誤りは、応答やリポジトリ名を含みうる
  }
};
const time = n => Number.isSafeInteger(n) && n > 0;
const seconds = s => Math.floor(Date.parse(s) / 1000);
const sha256 = path => createHash("sha256").update(readFileSync(path)).digest("hex");
const keys = (value, names) => value !== null && typeof value === "object" && !Array.isArray(value) &&
  Object.keys(value).sort().join() === [...names].sort().join();
const nullable = (value, check) => value === null || check(value);

// 実データを置くので、リポジトリの外の、本人だけが読めるディレクトリに限る。
export function workDir(path) {
  try {
    if (!isAbsolute(path)) refuse("directory");
    const info = lstatSync(path);
    const inside = relative(realpathSync(root), realpathSync(path));
    if (!info.isDirectory() || (info.mode & 0o077) !== 0 || info.uid !== process.getuid() ||
        !(inside.startsWith("..") || isAbsolute(inside))) refuse("directory");
    return path;
  } catch {
    return refuse("directory");
  }
}

// リリースの署名と SHA-256 を確かめ、配布物の中の pochi を量る。取り出した pochi は動かさない。
export async function fetchArtifact(version, { gh, dir, signers = join(root, "internal/dist/allowed_signers") }) {
  const work = mkdtempSync(join(dir, "release-"));
  try {
    return await attempt("artifact", async () => {
      await gh(["release", "download", "v" + version, "--repo", POCHI, "--dir", work,
        "--pattern", "SHA256SUMS", "--pattern", "SHA256SUMS.sig", "--pattern", ARCHIVE]);
      const sums = readFileSync(join(work, "SHA256SUMS"));
      await command("/usr/bin/ssh-keygen", ["-Y", "verify", "-f", signers, "-I", "pochi-release", "-n", "pochi-release",
        "-s", join(work, "SHA256SUMS.sig")], sums);
      const listed = sums.toString("utf8").split("\n").filter(l => l.endsWith("  " + ARCHIVE)).map(l => l.slice(0, 64));
      const digest = sha256(join(work, ARCHIVE));
      if (listed.length !== 1 || listed[0] !== digest) refuse("artifact");
      await command("/usr/bin/tar", ["-xzf", join(work, ARCHIVE), "-C", work, "pochi"]);
      if (!lstatSync(join(work, "pochi")).isFile()) refuse("artifact");
      const { sha: commit } = JSON.parse(await gh(["api", `repos/${POCHI}/commits/v${version}`]));
      if (!validArtifact({ version, commit, digest })) refuse("artifact");
      return { commit, digest, binary: sha256(join(work, "pochi")) };
    });
  } finally {
    rmSync(work, { recursive: true, force: true });
  }
}

function command(file, args, input) {
  const running = promisify(execFile)(file, args, { maxBuffer: 16 << 20 });
  running.child.stdin.on("error", () => {}); // 読まずに終わった相手への書き込み。失敗は終了コードで分かる
  running.child.stdin.end(input);
  return running.then(r => r.stdout);
}

function validObservation(o, now) {
  const word = v => ["both", "start-only", "end-only"].includes(v);
  return keys(o, ["v", "observedAt", "machine", "version", "agentStartedAt", "sync", "ready", "binary", "hooks"]) &&
    o.v === 1 && time(o.observedAt) && o.observedAt <= now && nullable(o.machine, identifier) &&
    nullable(o.version, validVersion) && nullable(o.agentStartedAt, time) && typeof o.ready === "boolean" &&
    keys(o.sync, ["status", "checkedAt"]) && nullable(o.sync.status, s => ["ok", "syncing", "error"].includes(s)) &&
    nullable(o.sync.checkedAt, time) && nullable(o.binary, b => typeof b === "string" && /^[a-f0-9]{64}$/.test(b)) &&
    Array.isArray(o.hooks) && o.hooks.length === 2 && o.hooks.every(h => nullable(h, word));
}

export function collector({ dir, gh, now, sleep, artifact }) {
  const path = name => join(dir, name);
  const has = name => existsSync(path(name));
  const read = name => JSON.parse(readFileSync(path(name), "utf8"));
  const write = (name, value) => {
    writeFileSync(path(name + ".tmp"), JSON.stringify(value) + "\n", { mode: 0o600 });
    renameSync(path(name + ".tmp"), path(name));
  };
  const session = () => has("session.json") ? read("session.json") : refuse("order");
  const known = phase => phases.includes(phase) || refuse("arguments");
  const api = async route => JSON.parse(await gh(["api", route]));

  function init(input) {
    const { repo, machine, runner, baseline, version } = input;
    if (typeof repo !== "string" || !/^[A-Za-z0-9-]+\/[A-Za-z0-9._-]+$/.test(repo) || !identifier(machine) ||
        !identifier(runner) || !validVersion(baseline) || !validVersion(version) || baseline === version) refuse("arguments");
    if (has("session.json")) refuse("exists");
    write("session.json", { repo, machine, runner, baseline, version });
    write("expected.json", { version, baseline, machine: MACHINE, runner: RUNNER_ALIAS, window: {} });
  }

  async function run(phase, minutes = 15) {
    known(phase);
    if (!Number.isSafeInteger(minutes) || minutes < 1 || minutes > 60) refuse("arguments");
    const s = session();
    if (has(phase + ".started")) refuse("started");
    if (phase === "after" && !(has("before.json") && judged(s, "before").status === "ok")) refuse("baseline");

    // 検査を起こす前に、リポジトリが非公開で、ジョブが指定のランナーだけを受け入れる設定かを確かめる
    const branch = await attempt("repository", async () => {
      const r = await api(`repos/${s.repo}`);
      const { value } = await api(`repos/${s.repo}/actions/variables/POCHI_PROBE_RUNNER`);
      // 照合用のハッシュは大文字と小文字を区別するので、GitHub の表記と同じであること
      if (r.private !== true || r.full_name !== s.repo || !r.default_branch || value !== s.runner) refuse("repository");
      return r.default_branch;
    });
    const release = phase === "after" ? await attempt("artifact", () => artifact(s.version)) : undefined;

    // ここから後は 1 組につき 1 度だけ。期限を先に残し、結果を見てから延ばせないようにする
    try {
      closeSync(openSync(path(phase + ".started"), "wx", 0o600));
    } catch {
      refuse("started");
    }
    const openedAt = now();
    const window = { openedAt, deadline: openedAt + minutes * 60 };
    const expected = read("expected.json");
    expected.window[phase] = window;
    if (release) {
      Object.assign(expected, { commit: release.commit, digest: release.digest });
      write("release.json", release);
    }
    write("expected.json", expected);

    const mark = await one(s, branch, window, phase === "before" ? "1" : "3");
    if (mark.result !== "marked" || mark.runner !== RUNNER_ALIAS || mark.attempt !== 1) refuse("mark");
    const check = await one(s, branch, window, phase === "before" ? "2" : "4", mark);
    write(phase + ".runs.json", { mark, check });
    return ["/bin/sh", "observe.sh", s.runner, s.repo, mark.real, check.real].join(" ");
  }

  // run を 1 つ起こし、期限まで待って、記録を読む
  async function one(s, branch, { deadline }, id, mark) {
    const url = await attempt("dispatch", () => gh(["workflow", "run", "probe.yml", "--repo", s.repo, "--ref", branch,
      ...(mark ? ["--raw-field", "mark_run=" + mark.real] : [])]));
    // 起こした run を特定できないときに、時刻の近い run で代えない
    const real = /\/actions\/runs\/([1-9]\d*)\s*$/.exec(url)?.[1] ?? refuse("dispatch");
    const base = `repos/${s.repo}/actions`;
    let completed;
    for (;;) {
      try {
        const r = await api(`${base}/runs/${real}`);
        if (r.status === "completed") {
          completed ??= now();
          const { jobs } = await api(`${base}/runs/${real}/attempts/1/jobs`);
          if (jobs.length !== 1) refuse("run");
          const [job] = jobs;
          const result = outcome(await gh(["api", `${base}/jobs/${job.id}/logs`, "--allow-escape-sequences"]), job.conclusion);
          return { real, id, attempt: r.run_attempt, runner: job.runner_name === s.runner ? RUNNER_ALIAS : OTHER,
            startedAt: seconds(job.started_at), finishedAt: seconds(job.completed_at),
            ...(mark && { markId: mark.id }), ...(result && { result }) };
        }
      } catch (e) {
        if (e instanceof Refusal) throw e; // それ以外は一時的な失敗とみて、期限まで読み直す
      }
      if (completed !== undefined && now() + POLL > Math.min(deadline, completed + SETTLE)) refuse("read");
      if (now() + POLL > deadline) {
        await gh(["run", "cancel", real, "--repo", s.repo]).catch(() => {});
        refuse("timeout");
      }
      await sleep(POLL);
    }
  }

  function pair(s, phase) {
    const { mark, check } = read(phase + ".runs.json");
    const o = read(phase + ".json");
    const window = read("expected.json").window[phase];
    const one = ({ real, ...run }, hooks) => ({ ...run, version: o.version, ...(hooks && { hooks }) });
    return {
      ...window, observedAt: o.observedAt, expected: phase === "before" ? s.baseline : s.version,
      machine: o.machine === s.machine ? MACHINE : OTHER,
      // 検査の途中でエージェントが起動し直していたら、2 つの run を同じ状態で比べたことにならない
      ready: o.ready && o.agentStartedAt !== null && o.agentStartedAt < window.openedAt,
      sync: o.sync, mark: one(mark, o.hooks[0]), check: one(check, o.hooks[1]),
    };
  }

  const judged = (s, phase) => checkPair(pair(s, phase), { machine: MACHINE, runner: RUNNER_ALIAS }, new Set());

  // 期限までは観測し直せる。遅れて回復した同期を待てるように、前の観測は置き換える
  function add(phase, observation) {
    known(phase);
    const s = session();
    if (!has(phase + ".runs.json")) refuse("order");
    if (!validObservation(observation, now())) refuse("observation");
    write(phase + ".json", observation);
    const { openedAt, observedAt, mark, check } = pair(s, phase);
    return { ...judged(s, phase), seconds: observedAt - openedAt,
      busy: mark.finishedAt - mark.startedAt + check.finishedAt - check.startedAt };
  }

  function evidence() {
    const s = session();
    if (!phases.every(p => has(p + ".json"))) refuse("order");
    const { commit, digest, binary } = read("release.json");
    // その Mac で動いている pochi が、署名を確かめた配布物の中身と同じときだけ、同じ配布物と言える
    const same = read("after.json").binary === binary;
    return { ...(same && { commit, digest }),
      probe: { machine: MACHINE, runner: RUNNER_ALIAS, before: pair(s, "before"), after: pair(s, "after") } };
  }

  return { init, run, add, evidence };
}

// ジョブが出した 1 語だけの行を読む。ログには実行した文も載るので、行の全体が語と一致するものだけを数える。
function outcome(log, conclusion) {
  const words = log.split(/\r?\n/).map(l => l.replace(/^\uFEFF?\S+Z /, "")).filter(l => ["marked", "clean", "residue"].includes(l));
  if (words.length !== 1) return undefined;
  return conclusion === (words[0] === "residue" ? "failure" : "success") ? words[0] : undefined;
}

if (process.argv[1] && import.meta.url === pathToFileURL(realpathSync(process.argv[1])).href) {
  try {
    const dir = workDir(process.env.POCHI_PROBE_DIR);
    const gh = args => command("gh", args);
    const c = collector({ dir, gh, now: () => Math.floor(Date.now() / 1000),
      sleep: s => new Promise(done => setTimeout(done, s * 1000)), artifact: v => fetchArtifact(v, { gh, dir }) });
    const [action, ...args] = process.argv.slice(2);
    if (action === "init" && args.length === 5) {
      const [repo, machine, runner, baseline, version] = args;
      c.init({ repo, machine, runner, baseline, version });
    } else if (action === "run" && (args.length === 1 || args.length === 2)) {
      console.log("sudo -u _pochi " + await c.run(args[0], args[1] === undefined ? undefined : Number(args[1])));
    } else if (action === "add" && args.length === 1) {
      const input = await attempt("observation", () => readInput(4096));
      console.log(JSON.stringify(c.add(args[0], input)));
    } else if (action === "evidence" && args.length === 0) {
      console.log(JSON.stringify(c.evidence()));
    } else {
      refuse("arguments");
    }
  } catch (e) {
    console.error("probe collect " + (e instanceof Refusal ? e.message : "failed"));
    process.exitCode = 2;
  }
}
