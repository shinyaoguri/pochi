// scripts/release-github.mjs のテスト。gh と git の代わりに偽の GitHub を渡すので、GitHub には触れない (実際の公開は起きない)。
// 偽の GitHub は、Release (下書きを含む)・配布物・main の先端・CI の run を持ち、照会ごとに失敗させられる。
import { after, test } from "node:test";
import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { chmodSync, existsSync, mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { fileURLToPath } from "node:url";
import { checkCommit, checkImmutable, cleanup, createDraft, main, publish, verifyDraft } from "../release-github.mjs";

const script = fileURLToPath(new URL("../release-github.mjs", import.meta.url));
const REPO = "o/r";
const SHA = "a".repeat(40);
const NEWER = "b".repeat(40);
const TAG = "v0.2.0";

const work = mkdtempSync(join(tmpdir(), "pochi-release-github-"));
after(() => rmSync(work, { recursive: true, force: true }));

let n = 0;
// 配布物とノートと、記録の置き場 (= $RUNNER_TEMP) を作る
function workspace() {
  const dir = join(work, `ws-${n++}`);
  mkdirSync(join(dir, "dist"), { recursive: true });
  writeFileSync(join(dir, "dist", "pochi-macos-arm64.tar.gz"), Buffer.from([0x1f, 0x8b, 0, 1, 2, 255]));
  writeFileSync(join(dir, "dist", "SHA256SUMS"), "abc  pochi-macos-arm64.tar.gz\n");
  writeFileSync(join(dir, "notes.md"), "## 新しい機能\n\n- a\n");
  return {
    dir,
    notes: join(dir, "notes.md"),
    record: join(dir, "release-draft.json"),
    files: [join(dir, "dist", "pochi-macos-arm64.tar.gz"), join(dir, "dist", "SHA256SUMS")],
  };
}

const ok = (stdout) => ({ status: 0, stdout, stderr: "" });
const httpError = (code, text) => ({ status: 1, stdout: "{}", stderr: `gh: ${text} (HTTP ${code})\n` });
const netError = () => ({ status: 1, stdout: "", stderr: "error connecting to api.github.com\n" });

// 偽の GitHub。fail には「この照会を失敗させる」述語を入れる ({ kind, method, path } を受け取り、返す応答か undefined)
class FakeGitHub {
  constructor() {
    this.tip = SHA;
    this.runs = { [SHA]: [{ status: "completed", conclusion: "success" }] };
    this.releases = [];
    this.nextId = 100;
    this.calls = [];
    this.fail = () => undefined;
    this.uploadCorrupt = false;
    this.immutableReleases = true; // リポジトリの設定。有効なら、公開した Release が immutable になる
    this.immutableAfter = 0; // 公開のあと、何回目の照会まで immutable が false に見えるか
    this.slept = [];
  }

  addRelease(fields) {
    const release = { id: this.nextId++, tag_name: TAG, target_commitish: SHA, draft: true, immutable: false, assets: [], ...fields };
    this.releases.push(release);
    return release;
  }

  find(id) {
    return this.releases.find((r) => r.id === Number(id));
  }

  // 消した・公開した Release の id
  writes(method) {
    return this.calls.filter((c) => c.kind === "api" && c.method === method).map((c) => c.path);
  }

  deps(env = {}) {
    return {
      env: { GITHUB_REPOSITORY: REPO, GITHUB_SHA: SHA, GITHUB_REF: "refs/heads/main", ...env },
      log: (line) => this.log.push(line),
      sleep: (ms) => this.slept.push(ms),
      git: (args) => {
        const call = { kind: "git", args };
        this.calls.push(call);
        const injected = this.fail(call);
        if (injected) return injected;
        assert.deepEqual(args, ["ls-remote", "origin", "refs/heads/main"]);
        return ok(this.tip ? `${this.tip}\trefs/heads/main\n` : "");
      },
      gh: (args, options = {}) => this.gh(args, options),
    };
  }

  gh(args, { input, binary } = {}) {
    if (args[0] === "run") {
      const call = { kind: "run", args };
      this.calls.push(call);
      const injected = this.fail(call);
      if (injected) return injected;
      const commit = args[args.indexOf("--commit") + 1];
      assert.equal(args[args.indexOf("--repo") + 1], REPO);
      return ok(JSON.stringify((this.runs[commit] ?? []).slice(0, 1)));
    }
    assert.equal(args[0], "api");
    let method = "GET";
    let inputFile;
    const headers = [];
    let jq = false;
    let path;
    for (let i = 1; i < args.length; i++) {
      const a = args[i];
      if (a === "-X") method = args[++i];
      else if (a === "-H") headers.push(args[++i]);
      else if (a === "--input") inputFile = args[++i];
      else if (a === "--jq") jq = args[++i] && true;
      else if (a === "--paginate") continue;
      else path = a;
    }
    const call = { kind: "api", method, path };
    this.calls.push(call);
    const injected = this.fail(call);
    if (injected) return injected;
    const body = inputFile === "-" ? JSON.parse(input) : undefined;

    let m;
    if (method === "GET" && path === `repos/${REPO}/releases`) {
      assert.ok(jq);
      return ok(this.releases.map((r) => JSON.stringify({ id: r.id, tag_name: r.tag_name, draft: r.draft }) + "\n").join(""));
    }
    if (method === "POST" && path === `repos/${REPO}/releases`) {
      const release = this.addRelease({ ...body, assets: [] });
      return ok(JSON.stringify({ ...release, upload_url: `https://uploads.github.com/repos/${REPO}/releases/${release.id}/assets{?name,label}` }));
    }
    if ((m = /^https:\/\/uploads\.github\.com\/repos\/o\/r\/releases\/(\d+)\/assets\?name=(.+)$/.exec(path)) && method === "POST") {
      assert.ok(headers.includes("Content-Type: application/octet-stream"));
      const release = this.find(m[1]);
      if (!release) return httpError(404, "Not Found");
      let data = readFileSync(inputFile);
      if (this.uploadCorrupt) data = Buffer.concat([data, Buffer.from("x")]);
      const asset = { id: this.nextId++, name: decodeURIComponent(m[2]), state: "uploaded", data };
      release.assets.push(asset);
      return ok(JSON.stringify({ id: asset.id, name: asset.name, state: asset.state }));
    }
    if ((m = /^repos\/o\/r\/releases\/assets\/(\d+)$/.exec(path)) && method === "GET") {
      assert.ok(binary);
      assert.ok(headers.includes("Accept: application/octet-stream"));
      const asset = this.releases.flatMap((r) => r.assets).find((a) => a.id === Number(m[1]));
      return asset ? { status: 0, stdout: asset.data, stderr: Buffer.alloc(0) } : httpError(404, "Not Found");
    }
    if ((m = /^repos\/o\/r\/releases\/(\d+)$/.exec(path))) {
      const release = this.find(m[1]);
      if (!release) return httpError(404, "Not Found");
      const view = () => ok(JSON.stringify({ ...release, assets: release.assets.map(({ data, ...a }) => a) }));
      if (method === "GET") {
        if (!release.draft && this.immutableReleases && this.immutableAfter-- <= 0) release.immutable = true;
        return view();
      }
      if (method === "PATCH") {
        Object.assign(release, body);
        return view();
      }
      if (method === "DELETE") {
        this.releases = this.releases.filter((r) => r !== release);
        return { status: 0, stdout: "", stderr: "" };
      }
    }
    throw new Error(`偽の GitHub が知らない呼び出し: ${method} ${path}`);
  }
}

function fake() {
  const gh = new FakeGitHub();
  gh.log = [];
  return gh;
}

// publish ジョブの段を順に通す (release.yml と同じ順)。失敗した段の名前を返す (通れば null)。失敗したら片付けの段を回す
function runPublishJob(gh, ws, deps = gh.deps(), flags = []) {
  const steps = [
    ["check-free", () => main(["check-free", TAG], deps)],
    ["create-draft", () => main(["create-draft", ...flags, TAG, ws.notes, ws.record, ...ws.files], deps)],
    ["verify-draft", () => main(["verify-draft", ws.record, ...ws.files], deps)],
    ["publish", () => main(["publish", ws.record], deps)],
    ["check-immutable", () => main(["check-immutable", ws.record], deps)],
  ];
  for (const [name, step] of steps) {
    if (step() !== 0) {
      main(["cleanup", ws.record], deps);
      return name;
    }
  }
  return null;
}

test("正常なら、予定のコミットを指す下書きに配布物を載せ、その下書きを公開する", () => {
  const gh = fake();
  const ws = workspace();
  assert.equal(runPublishJob(gh, ws), null, gh.log.join("\n"));
  assert.equal(gh.releases.length, 1);
  const [release] = gh.releases;
  assert.equal(release.draft, false);
  assert.equal(release.immutable, true);
  assert.deepEqual(gh.slept, []);
  assert.equal(release.tag_name, TAG);
  assert.equal(release.target_commitish, SHA);
  assert.equal(release.body, "## 新しい機能\n\n- a\n");
  assert.deepEqual(release.assets.map((a) => a.name), ["pochi-macos-arm64.tar.gz", "SHA256SUMS"]);
  assert.deepEqual(JSON.parse(readFileSync(ws.record, "utf8")), { id: release.id, tag: TAG, sha: SHA });
  assert.deepEqual(gh.writes("PATCH"), [`repos/${REPO}/releases/${release.id}`]);
  assert.deepEqual(gh.writes("DELETE"), []);
});

test("先行版は prerelease のまま公開し、latest にしない。指定しなければ正式版になる", () => {
  for (const flags of [["--prerelease"], []]) {
    const gh = fake();
    const ws = workspace();
    assert.equal(runPublishJob(gh, ws, gh.deps(), flags), null, gh.log.join("\n"));
    const [release] = gh.releases;
    assert.deepEqual([release.draft, release.prerelease, release.make_latest], flags.length ? [false, true, "false"] : [false, false, undefined]);
  }
  assert.equal(main(["create-draft", "--prerelase", TAG, "a", "b", "c"], fake().deps()), 1);
});

test("下書きの prerelease が記録と違えば公開しない。公開の応答が違えば失敗にする", () => {
  for (const flags of [["--prerelease"], []]) {
    const gh = fake();
    const ws = workspace();
    const deps = gh.deps();
    assert.equal(main(["create-draft", ...flags, TAG, ws.notes, ws.record, ...ws.files], deps), 0);
    const [release] = gh.releases;
    release.prerelease = !release.prerelease;
    assert.throws(() => publish(deps, ws.record), /prerelease が .*記録と違う/);
    assert.deepEqual(gh.writes("PATCH"), []);
    release.prerelease = !release.prerelease;
    gh.fail = (c) => (c.method === "PATCH" ? ok(JSON.stringify({ ...release, draft: false, prerelease: !release.prerelease })) : undefined);
    assert.throws(() => publish(deps, ws.record), /すぐに Release の画面で直す/);
  }
});

test("release.yml は、選んだときだけ先行版として下書きを作る", () => {
  const workflow = readFileSync(new URL("../../.github/workflows/release.yml", import.meta.url), "utf8");
  assert.match(workflow, /^      prerelease:\n        description: .*\n        type: boolean\n        default: false$/m);
  const step = /PRERELEASE: \$\{\{ inputs\.prerelease \}\}\n        run: \|\n((?: {10}.*\n)+)/.exec(workflow)[1];
  for (const [value, want] of [["true", "create-draft --prerelease v1.2.3"], ["false", "create-draft v1.2.3"]]) {
    const r = spawnSync("bash", ["-eo", "pipefail", "-c", `node() { echo "$*"; }\n${step}`], {
      encoding: "utf8", env: { PATH: process.env.PATH, PRERELEASE: value, TAG: "v1.2.3", RUNNER_TEMP: "/tmp" },
    });
    assert.ok(r.stdout.includes(`${want} notes.md`), r.stdout + r.stderr);
  }
});

test("ビルドの間に main が進んだら公開せず、この実行の下書きだけを消す", () => {
  const gh = fake();
  const ws = workspace();
  const deps = gh.deps();
  assert.equal(main(["create-draft", TAG, ws.notes, ws.record, ...ws.files], deps), 0);
  assert.equal(main(["verify-draft", ws.record, ...ws.files], deps), 0);
  gh.tip = NEWER; // 下書きを作ったあとで main が進む
  assert.equal(main(["publish", ws.record], deps), 1);
  assert.match(gh.log.join("\n"), /::error::main の先端ではない: a{40} \(先端は b{40}\)/);
  assert.deepEqual(gh.writes("PATCH"), []);
  main(["cleanup", ws.record], deps);
  assert.deepEqual(gh.releases, []);
});

for (const [name, setup, pattern] of [
  ["CI が走っていない", (gh) => (gh.runs = {}), /CI が走っていない/],
  ["CI が終わっていない", (gh) => (gh.runs[SHA] = [{ status: "in_progress", conclusion: "" }]), /CI が通っていない.*in_progress/],
  ["CI が失敗した", (gh) => (gh.runs[SHA] = [{ status: "completed", conclusion: "failure" }]), /CI が通っていない.*completed\/failure/],
  ["CI を照会できない", (gh) => (gh.fail = (c) => (c.kind === "run" ? netError() : undefined)), /CI を照会できない: error connecting/],
  ["CI の応答が読めない", (gh) => (gh.fail = (c) => (c.kind === "run" ? ok("<html>") : undefined)), /CI を照会できない/],
  ["main の先端を照会できない", (gh) => (gh.fail = (c) => (c.kind === "git" ? { status: 128, stdout: "", stderr: "fatal: unable to access\n" } : undefined)), /main の先端を照会できない: fatal/],
  ["origin に main が無い", (gh) => (gh.tip = null), /origin に main が無い/],
]) {
  test(`公開の直前に${name}と分かったら公開しない`, () => {
    const gh = fake();
    const ws = workspace();
    const deps = gh.deps();
    assert.equal(main(["create-draft", TAG, ws.notes, ws.record, ...ws.files], deps), 0);
    setup(gh);
    assert.equal(main(["publish", ws.record], deps), 1);
    assert.match(gh.log.join("\n"), pattern);
    assert.deepEqual(gh.writes("PATCH"), []);
    assert.equal(gh.releases[0].draft, true);
  });
}

test("check-commit は、plan と同じ判断を注釈で出す (dry_run は warning)", () => {
  const gh = fake();
  assert.equal(main(["check-commit"], gh.deps()), 0);
  assert.deepEqual(gh.log, []);
  assert.deepEqual(checkCommit(gh.deps({ GITHUB_REF: "refs/heads/topic" })), ["main ではない: refs/heads/topic"]);

  gh.tip = NEWER;
  assert.equal(main(["check-commit", "--level", "warning"], gh.deps({ GITHUB_REF: "refs/heads/topic" })), 1);
  assert.deepEqual(gh.log, ["::warning::main ではない: refs/heads/topic", `::warning::main の先端ではない: ${SHA} (先端は ${NEWER})`]);
});

test("publish だけをやり直しても (記録の無い新しいランナー)、同じ判断で公開しない", () => {
  const gh = fake();
  // 1 回目: 公開の直前に CI が失敗と分かり、下書きを消して止まる
  gh.runs[SHA] = [{ status: "completed", conclusion: "failure" }];
  assert.equal(runPublishJob(gh, workspace()), "publish");
  assert.deepEqual(gh.releases, []);
  // やり直し: 判断は GitHub の今の状態だけから決まり、前の実行の結果を当てにしない
  assert.equal(runPublishJob(gh, workspace()), "publish");
  assert.deepEqual(gh.releases, []);
  // main が進んだあとのやり直しも同じ
  gh.runs[SHA] = [{ status: "completed", conclusion: "success" }];
  gh.tip = NEWER;
  assert.equal(runPublishJob(gh, workspace()), "publish");
  assert.deepEqual(gh.releases, []);
  assert.deepEqual(gh.writes("PATCH"), []);
});

test("同じタグの下書きが先にあれば作らず、それを消さない", () => {
  const gh = fake();
  const theirs = gh.addRelease({});
  const ws = workspace();
  assert.equal(runPublishJob(gh, ws), "check-free");
  assert.match(gh.log.join("\n"), new RegExp(`::error::${TAG} の Release が既にある \\(下書き id=${theirs.id}\\)`));
  assert.match(gh.log.join("\n"), /記録が無いので、何も消さない/);
  assert.deepEqual(gh.releases, [theirs]);
  assert.deepEqual(gh.writes("DELETE"), []);
  assert.deepEqual(gh.writes("POST"), []);
});

test("同じタグの Release が既に公開されていれば作らず、消さない", () => {
  const gh = fake();
  const theirs = gh.addRelease({ draft: false });
  assert.equal(runPublishJob(gh, workspace()), "check-free");
  assert.match(gh.log.join("\n"), /公開済み id=/);
  assert.deepEqual(gh.releases, [theirs]);
  assert.deepEqual(gh.writes("DELETE"), []);
});

test("Release の一覧を照会できなければ、無いとは見なさずに止まる", () => {
  const gh = fake();
  gh.fail = (c) => (c.kind === "api" && c.method === "GET" && c.path === `repos/${REPO}/releases` ? netError() : undefined);
  assert.equal(runPublishJob(gh, workspace()), "check-free");
  assert.match(gh.log.join("\n"), /Release の一覧を照会できない \(無いとは見なさない\)/);
  assert.deepEqual(gh.writes("POST"), []);
});

test("下書きを作れなかったら、同じタグのほかの下書きを消さない", () => {
  const gh = fake();
  const ws = workspace();
  const deps = gh.deps();
  assert.equal(main(["check-free", TAG], deps), 0);
  // check-free のあとで、だれかが同じタグの下書きを作り、こちらの作成は失敗する
  const theirs = gh.addRelease({});
  gh.fail = (c) => (c.kind === "api" && c.method === "POST" && c.path === `repos/${REPO}/releases` ? httpError(422, "Validation Failed") : undefined);
  assert.equal(main(["create-draft", TAG, ws.notes, ws.record, ...ws.files], deps), 1);
  assert.equal(existsSync(ws.record), false);
  main(["cleanup", ws.record], deps);
  assert.match(gh.log.join("\n"), /下書きを作れなかった: gh: Validation Failed \(HTTP 422\)/);
  assert.match(gh.log.join("\n"), /記録が無いので、何も消さない/);
  assert.deepEqual(gh.releases, [theirs]);
  assert.deepEqual(gh.writes("DELETE"), []);
});

test("配布物を載せる途中で失敗したら、作った下書きだけを消す", () => {
  const gh = fake();
  const theirs = gh.addRelease({ tag_name: "v0.1.9" });
  const ws = workspace();
  gh.fail = (c) => (c.kind === "api" && c.path.includes("name=SHA256SUMS") ? netError() : undefined);
  assert.equal(runPublishJob(gh, ws), "create-draft");
  assert.deepEqual(gh.releases, [theirs]);
  assert.equal(gh.writes("DELETE").length, 1);
});

test("取り直した配布物が手元と違えば、その下書きだけを消す (同じタグの別の下書きは残す)", () => {
  const gh = fake();
  const ws = workspace();
  const deps = gh.deps();
  assert.equal(main(["check-free", TAG], deps), 0);
  const theirs = gh.addRelease({}); // check-free のあとで、だれかが作った同じタグの下書き
  gh.uploadCorrupt = true;
  assert.equal(main(["create-draft", TAG, ws.notes, ws.record, ...ws.files], deps), 0);
  assert.equal(main(["verify-draft", ws.record, ...ws.files], deps), 1);
  assert.match(gh.log.join("\n"), /::error::中身が違う: pochi-macos-arm64\.tar\.gz/);
  main(["cleanup", ws.record], deps);
  assert.deepEqual(gh.releases, [theirs]);
  assert.deepEqual(gh.writes("PATCH"), []);
});

test("verify-draft は、載っていない・余計なものを見つける", () => {
  const gh = fake();
  const ws = workspace();
  const deps = gh.deps();
  assert.equal(main(["create-draft", TAG, ws.notes, ws.record, ws.files[0]], deps), 0);
  assert.throws(() => verifyDraft(deps, ws.record, ws.files), /載っていない: SHA256SUMS/);
  assert.throws(() => verifyDraft(deps, ws.record, []), /余計に載っている: pochi-macos-arm64\.tar\.gz/);
});

test("片付けは、公開済みになったものを消さない", () => {
  const gh = fake();
  const ws = workspace();
  const deps = gh.deps();
  assert.equal(runPublishJob(gh, ws), null);
  // 公開のあとの段 (タグの確かめ) で止まったとき
  main(["cleanup", ws.record], deps);
  assert.match(gh.log.join("\n"), /::warning::id=\d+ \(v0\.2\.0\) は公開済みなので消さない/);
  assert.equal(gh.releases.length, 1);
  assert.deepEqual(gh.writes("DELETE"), []);
});

test("片付けは、照会できなければ残して失敗し、無くなっていれば何もしない", () => {
  const gh = fake();
  const ws = workspace();
  const deps = gh.deps();
  assert.equal(main(["create-draft", TAG, ws.notes, ws.record, ...ws.files], deps), 0);
  const id = gh.releases[0].id;
  gh.fail = (c) => (c.kind === "api" && c.path === `repos/${REPO}/releases/${id}` ? httpError(502, "Bad Gateway") : undefined);
  assert.equal(main(["cleanup", ws.record], deps), 1);
  assert.match(gh.log.join("\n"), /::error::下書き id=\d+ を照会できないので残す/);
  assert.equal(gh.releases.length, 1);

  gh.fail = () => undefined;
  gh.releases = [];
  assert.equal(main(["cleanup", ws.record], deps), 0);
  assert.match(gh.log.join("\n"), /は既に無い/);
  assert.deepEqual(gh.writes("DELETE"), []);
});

test("片付けは、記録のタグと違うもの・読めない記録では消さない", () => {
  const gh = fake();
  const ws = workspace();
  const deps = gh.deps();
  const other = gh.addRelease({ tag_name: "v0.1.9" });
  writeFileSync(ws.record, JSON.stringify({ id: other.id, tag: TAG, sha: SHA }));
  assert.equal(main(["cleanup", ws.record], deps), 0);
  assert.match(gh.log.join("\n"), /タグが v0\.1\.9 で、記録の v0\.2\.0 と違うので消さない/);
  writeFileSync(ws.record, "{");
  assert.equal(main(["cleanup", ws.record], deps), 0);
  assert.match(gh.log.join("\n"), /記録が読めない/);
  assert.deepEqual(gh.releases, [other]);
  assert.deepEqual(gh.writes("DELETE"), []);
});

test("publish は、記録の下書きが公開済み・別のコミット向けになっていれば公開しない", () => {
  const gh = fake();
  const ws = workspace();
  const deps = gh.deps();
  assert.equal(main(["create-draft", TAG, ws.notes, ws.record, ...ws.files], deps), 0);
  gh.releases[0].target_commitish = NEWER;
  assert.throws(() => publish(deps, ws.record), /対象が b{40} で、このコミット a{40} と違う/);
  gh.releases[0].target_commitish = SHA;
  gh.addRelease({ draft: false }); // その間に、同じタグがほかで公開された
  assert.throws(() => publish(deps, ws.record), /既に公開されている/);
  gh.releases[0].draft = false;
  assert.throws(() => publish(deps, ws.record), /下書きではない/);
  assert.deepEqual(gh.writes("PATCH"), []);
});

test("公開した版が遅れて immutable になるのを、間を置いて待つ", () => {
  const gh = fake();
  const ws = workspace();
  gh.immutableAfter = 5; // 6 回目の照会で true になる (待つ上限)
  assert.equal(runPublishJob(gh, ws), null, gh.log.join("\n"));
  assert.deepEqual(gh.slept, Array(5).fill(5000));
});

test("リポジトリの設定が外れていて immutable にならなければ失敗にし、公開した版は消さない", () => {
  const gh = fake();
  const ws = workspace();
  gh.immutableReleases = false;
  assert.equal(runPublishJob(gh, ws), "check-immutable");
  assert.match(gh.log.join("\n"), /::error::id=\d+ \(v0\.2\.0\) が immutable になっていない \(immutable: false\)。公開は済んでいる/);
  assert.equal(gh.slept.length, 5);
  assert.equal(gh.releases.length, 1);
  assert.equal(gh.releases[0].draft, false);
  assert.deepEqual(gh.writes("DELETE"), []);
});

test("immutable かどうかを照会できないときは、やり直しても読めなければ失敗にする (通ったとは見なさない)", () => {
  const gh = fake();
  const ws = workspace();
  const deps = gh.deps();
  const release = gh.addRelease({ draft: false });
  writeFileSync(ws.record, JSON.stringify({ id: release.id, tag: TAG, sha: SHA }));
  let failures = 1;
  gh.fail = () => (failures-- > 0 ? httpError(502, "Bad Gateway") : undefined);
  assert.equal(main(["check-immutable", ws.record], deps), 0, gh.log.join("\n"));
  assert.equal(gh.slept.length, 1);

  gh.fail = () => netError();
  assert.equal(main(["check-immutable", ws.record], deps), 1);
  assert.match(gh.log.join("\n"), /::error::.*照会できない: error connecting.*公開は済んでいる/);
});

test("check-immutable は、応答に immutable が無ければ通さず、まだ下書きなら待たずに止まる", () => {
  const gh = fake();
  const ws = workspace();
  const release = gh.addRelease({ draft: false, immutable: undefined });
  gh.immutableReleases = false;
  writeFileSync(ws.record, JSON.stringify({ id: release.id, tag: TAG, sha: SHA }));
  assert.throws(() => checkImmutable(gh.deps(), ws.record), /immutable: undefined/);
  release.draft = true;
  gh.slept = [];
  assert.throws(() => checkImmutable(gh.deps(), ws.record), /まだ公開されていない/);
  assert.deepEqual(gh.slept, []);
});

test("release.yml は、公開したあと・片付けの前に check-immutable を呼ぶ", () => {
  const workflow = readFileSync(new URL("../../.github/workflows/release.yml", import.meta.url), "utf8");
  const at = (command) => workflow.indexOf(`release-github.mjs ${command} "$RUNNER_TEMP/release-draft.json"`);
  assert.ok(at("publish") > 0);
  assert.ok(at("publish") < at("check-immutable"));
  assert.ok(at("check-immutable") < at("cleanup"));
});

test("記録が無ければ publish も verify-draft も check-immutable も何もしない", () => {
  const gh = fake();
  const ws = workspace();
  assert.throws(() => publish(gh.deps(), ws.record), /下書きの記録が無い/);
  assert.throws(() => verifyDraft(gh.deps(), ws.record, ws.files), /下書きの記録が無い/);
  assert.throws(() => checkImmutable(gh.deps(), ws.record), /下書きの記録が無い/);
  assert.throws(() => createDraft(gh.deps({ GITHUB_SHA: "" }), TAG, ws.notes, ws.record, ws.files), /GITHUB_SHA が要る/);
  assert.deepEqual(gh.calls, []);
  cleanup(gh.deps(), ws.record);
});

// 実行ファイルとしての入口。偽の gh と git を PATH の先頭に置いて、配線と終了コードを確かめる
test("コマンドとして動かすと、注釈を標準出力に出し、問題があれば 1 で終わる", () => {
  const bin = join(work, "bin");
  mkdirSync(bin, { recursive: true });
  writeFileSync(join(bin, "git"), `#!/bin/sh\nprintf '%s\\trefs/heads/main\\n' "$FAKE_TIP"\n`);
  writeFileSync(join(bin, "gh"), `#!/bin/sh\nprintf '%s\\n' "$FAKE_RUNS"\n`);
  chmodSync(join(bin, "git"), 0o755);
  chmodSync(join(bin, "gh"), 0o755);
  const run = (env, ...args) =>
    spawnSync(process.execPath, [script, ...args], {
      encoding: "utf8",
      env: { ...process.env, PATH: `${bin}:${process.env.PATH}`, GITHUB_REPOSITORY: REPO, GITHUB_SHA: SHA, GITHUB_REF: "refs/heads/main", ...env },
    });
  const good = run({ FAKE_TIP: SHA, FAKE_RUNS: '[{"status":"completed","conclusion":"success"}]' }, "check-commit");
  assert.equal(good.status, 0, good.stdout + good.stderr);
  assert.equal(good.stdout, "");
  const moved = run({ FAKE_TIP: NEWER, FAKE_RUNS: '[{"status":"completed","conclusion":"success"}]' }, "check-commit");
  assert.equal(moved.status, 1);
  assert.match(moved.stdout, /^::error::main の先端ではない/m);
  for (const args of [[], ["nope"], ["check-commit", "--level", "notice"], ["check-free"], ["publish"], ["check-immutable"], ["cleanup", "a", "b"]]) {
    const res = run({}, ...args);
    assert.equal(res.status, 1, args.join(" "));
    assert.match(res.stdout, /^::error::使い方:/);
  }
});
