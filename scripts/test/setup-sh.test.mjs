// 取得用スクリプト scripts/setup.sh のテスト (docs/decisions/0039・#138)。
// 雛形の版を build-release.sh と同じように置き換え、取得元を file:// の偽のリリースに、uname・sysctl・sw_vers・id・sudo を偽物に差し替えて動かす。
// sudo は呼ばれた引数を書き出し、渡された pochi を動かすだけ。どの失敗でも sudo を呼ばず、一時ディレクトリを残さないことを確かめる。
import { test } from "node:test";
import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { createHash } from "node:crypto";
import { chmodSync, existsSync, mkdirSync, mkdtempSync, readdirSync, readFileSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { fileURLToPath } from "node:url";

const root = fileURLToPath(new URL("../../", import.meta.url));
const template = readFileSync(join(root, "scripts/setup.sh"), "utf8");
const placeholder = "'@POCHI_VERSION@'";
const VERSION = "1.2.3";

const sha256 = (path) => createHash("sha256").update(readFileSync(path)).digest("hex");

function writeExecutable(path, text) {
  writeFileSync(path, text);
  chmodSync(path, 0o755);
}

// sudo の偽物の、認証だけを済ませる sudo -v の部分。呼ばれたら sudo-v に書き、FAKE_SUDO_V で終わる (0 以外なら sudo らしいエラーを出す)
const SUDO_V = 'if [ "$1" = -v ]; then\n  echo "sudo -v" >> "$RECORD.v"\n  [ "${FAKE_SUDO_V:-0}" = 0 ] || echo "Sorry, try again. (fake sudo)" >&2\n  exit "${FAKE_SUDO_V:-0}"\nfi\n';

// 偽のリリース (pochi-macos-arm64.tar.gz と SHA256SUMS) と、差し替えるコマンドを用意する
function fixture({ version = VERSION, sums = "ok", archive = true } = {}) {
  const dir = mkdtempSync(join(tmpdir(), "setup-sh-test-"));
  const release = join(dir, "release");
  const build = join(dir, "build");
  const shim = join(dir, "shim");
  const tmp = join(dir, "tmp");
  for (const d of [release, build, shim, tmp]) mkdirSync(d);

  // 展開した pochi は、受け取った引数を書き出すだけ
  writeExecutable(join(build, "pochi"), '#!/bin/sh\necho "pochi $*" >> "$RECORD"\n');
  const tarball = join(release, "pochi-macos-arm64.tar.gz");
  const tar = spawnSync("tar", ["-czf", tarball, "-C", build, "pochi"]);
  assert.equal(tar.status, 0, String(tar.stderr));
  const digest = sha256(tarball);
  if (sums === "ok") writeFileSync(join(release, "SHA256SUMS"), `${"0".repeat(64)}  pochi-app-macos-arm64.zip\n${digest}  pochi-macos-arm64.tar.gz\n`);
  if (sums === "mismatch") writeFileSync(join(release, "SHA256SUMS"), `${"0".repeat(64)}  pochi-macos-arm64.tar.gz\n`);
  if (sums === "missing-line") writeFileSync(join(release, "SHA256SUMS"), `${digest}  pochi-app-macos-arm64.zip\n`);
  if (!archive) spawnSync("rm", [tarball]);

  writeExecutable(join(shim, "uname"), '#!/bin/sh\ncase $1 in -s) echo "$FAKE_OS" ;; -m) echo "$FAKE_ARCH" ;; esac\n');
  writeExecutable(join(shim, "sysctl"), '#!/bin/sh\necho "$FAKE_ARM64"\n');
  // FAKE_MACOS が missing なら、sw_vers が動かない Mac を真似る
  writeExecutable(join(shim, "sw_vers"), '#!/bin/sh\n[ "$1" = -productVersion ] || exit 2\n[ "$FAKE_MACOS" = missing ] && exit 1\necho "$FAKE_MACOS"\n');
  writeExecutable(join(shim, "sudo"), `#!/bin/sh\n${SUDO_V}echo "sudo" >> "$RECORD"\nexec "$@"\n`);
  writeExecutable(join(shim, "id"), '#!/bin/sh\ncase $1 in -un) echo "$FAKE_USER" ;; -Gn) echo "$FAKE_GROUPS" ;; *) exit 2 ;; esac\n');
  writeFileSync(join(dir, "tty"), "");

  const script = join(dir, "setup.sh");
  writeFileSync(script, version === null ? template : template.replace(placeholder, `'${version}'`));
  return { dir, release, shim, tmp, script, record: join(dir, "record") };
}

function run(fx, args = ["--org", "acme"], { os = "Darwin", arch = "arm64", arm64 = "1", macos = "15.0", sudoV = "0", groups = "staff admin", tty = join(fx.dir, "tty") } = {}) {
  const result = spawnSync("sh", [fx.script, ...args], {
    input: "",
    encoding: "utf8",
    env: {
      PATH: `${fx.shim}:${process.env.PATH}`,
      HOME: fx.dir,
      TMPDIR: fx.tmp,
      RECORD: fx.record,
      POCHI_SETUP_BASE_URL: `file://${fx.release}`,
      FAKE_OS: os,
      FAKE_ARCH: arch,
      FAKE_ARM64: arm64,
      FAKE_MACOS: macos,
      FAKE_SUDO_V: sudoV,
      FAKE_USER: "alice",
      FAKE_GROUPS: groups,
      // sudo のパスワードを聞く端末 (テストでは、ふつうのファイルか、無い場所)
      POCHI_SETUP_TTY: tty,
    },
  });
  const read = (p) => (existsSync(p) ? readFileSync(p, "utf8").trim().split("\n") : []);
  return { ...result, record: read(fx.record), validated: read(`${fx.record}.v`).length > 0, leftovers: readdirSync(fx.tmp) };
}

// 止まったときは、sudo を呼ばず、一時ディレクトリも残さない
function assertStopped(r, message) {
  assert.equal(r.status, 1, r.stderr);
  assert.match(r.stderr, message);
  assert.match(r.stderr, /何も置いていません|雛形/);
  assert.deepEqual(r.record, [], "sudo を呼んではいけない");
  assert.deepEqual(r.leftovers, [], "一時ディレクトリを残してはいけない");
}

test("雛形に版の置き場がちょうど 1 つある (build-release.sh が置き換える)", () => {
  assert.equal(template.split(placeholder).length - 1, 1);
  assert.match(readFileSync(join(root, "scripts/build-release.sh"), "utf8"), /sed "s\/'@POCHI_VERSION@'\/'\$version'\/" scripts\/setup\.sh > "\$dist\/setup\.sh"/);
});

test("配布物を照合して展開し、sudo pochi setup にこの版を --version として足して渡す", () => {
  const fx = fixture();
  const r = run(fx);
  assert.equal(r.status, 0, r.stderr);
  assert.deepEqual(r.record, ["sudo", "pochi setup --org acme --version v1.2.3"]);
  assert.match(r.stdout, /pochi-macos-arm64\.tar\.gz: OK/);
  assert.deepEqual(r.leftovers, []);
});

test("--version を渡したら足さずにそのまま渡す", () => {
  for (const flag of [["--version", "v1.0.0"], ["--version=v1.0.0"], ["-version", "v1.0.0"]]) {
    const fx = fixture();
    const r = run(fx, ["--org", "acme", ...flag, "--allow-downgrade"]);
    assert.equal(r.status, 0, r.stderr);
    assert.deepEqual(r.record, ["sudo", `pochi setup --org acme ${flag.join(" ")} --allow-downgrade`]);
  }
});

test("pochi setup の終了コードを返し、一時ディレクトリは消す (sudo の案内は足さない)", () => {
  const fx = fixture();
  writeExecutable(join(fx.shim, "sudo"), `#!/bin/sh\n${SUDO_V}echo "sudo" >> "$RECORD"\nexit 3\n`);
  const r = run(fx);
  assert.equal(r.status, 3);
  assert.ok(r.validated, "先に sudo -v で認証していない");
  assert.doesNotMatch(r.stderr, /管理者権限を得られなかった/);
  assert.deepEqual(r.leftovers, []);
});

test("sudo の前に、自分のアカウントのパスワードであることと、使えなければ管理者に頼むことを示す (#178)", () => {
  const r = run(fixture());
  assert.equal(r.status, 0, r.stderr);
  assert.match(r.stdout, /いまログインしているあなたのアカウントのパスワード/);
  assert.match(r.stdout, /sudo を使えないアカウントなら、この Mac の管理者に pochi の導入を依頼してください/);
  assert.doesNotMatch(r.stdout, /管理者のパスワード/);
});

test("sudo で認証できなければ pochi を動かさず、sudo の終了コードとエラーを保って、次にすることを示す (#178)", () => {
  const cases = [
    { name: "管理者で、認証に失敗", opts: {}, hint: /パスワードを打ち間違えたときは、同じ 1 行を実行し直してください。sudo を許されていないアカウントなら、この Mac の管理者に pochi の導入を依頼してください/ },
    { name: "管理者グループに入っていない", opts: { groups: "staff everyone" }, hint: /このアカウント \(alice\) は、この Mac の管理者グループ \(admin\) に入っていません。.*この Mac の管理者に pochi の導入を依頼してください/ },
    { name: "パスワードを聞く端末が無い", opts: { tty: "/nonexistent/tty" }, hint: /sudo がパスワードを聞く端末がありません。ターミナルのアプリを開き、そこで同じ 1 行を実行し直してください/ },
  ];
  for (const { name, opts, hint } of cases) {
    for (const sudoV of ["1", "5"]) {
      const fx = fixture();
      const r = run(fx, undefined, { sudoV, ...opts });
      assert.equal(r.status, Number(sudoV), `${name}: sudo の終了コードを保っていない (${r.stderr})`);
      assert.ok(r.validated, name);
      assert.deepEqual(r.record, [], `${name}: pochi setup を動かした`);
      assert.deepEqual(r.leftovers, [], `${name}: 一時ディレクトリを残した`);
      assert.match(r.stderr, /Sorry, try again\. \(fake sudo\)/, `${name}: sudo のエラーを隠した`);
      assert.match(r.stderr, new RegExp(`sudo で管理者権限を得られなかったので、pochi setup を行っていません。何も置いていません \\(sudo の終了コード ${sudoV}\\)`), name);
      assert.match(r.stderr, hint, name);
    }
  }
});

test("配布物を取れなければ止まる", () => {
  assertStopped(run(fixture({ archive: false })), /pochi-macos-arm64\.tar\.gz を取れませんでした/);
});

test("SHA256SUMS を取れなければ止まる", () => {
  assertStopped(run(fixture({ sums: "none" })), /SHA256SUMS を取れませんでした/);
});

test("チェックサムが合わなければ止まる", () => {
  assertStopped(run(fixture({ sums: "mismatch" })), /SHA-256 が [0-9a-f]+ で、SHA256SUMS の 0+ と合いません/);
});

test("SHA256SUMS に配布物の行が無ければ止まる", () => {
  assertStopped(run(fixture({ sums: "missing-line" })), /SHA256SUMS に pochi-macos-arm64\.tar\.gz の SHA-256 がありません/);
});

test("Intel の Mac では何も取らずに止まる", () => {
  assertStopped(run(fixture(), undefined, { arch: "x86_64", arm64: "0" }), /Intel の Mac は対象にしていません/);
  // hw.optional.arm64 が無い (古い Intel の Mac) ときも
  assertStopped(run(fixture(), undefined, { arch: "x86_64", arm64: "" }), /Intel の Mac は対象にしていません/);
});

test("Rosetta の端末 (uname -m が x86_64 でも Apple シリコン) では進む", () => {
  const fx = fixture();
  const r = run(fx, undefined, { arch: "x86_64", arm64: "1" });
  assert.equal(r.status, 0, r.stderr);
  assert.deepEqual(r.record, ["sudo", "pochi setup --org acme --version v1.2.3"]);
});

test("macOS 以外では何も取らずに止まる", () => {
  assertStopped(run(fixture(), undefined, { os: "Linux" }), /macOS でだけ使えます \(この OS は Linux\)/);
});

test("版を置き換えていない雛形のままでは止まる", () => {
  assertStopped(run(fixture({ version: null })), /リリースから取った setup\.sh で実行してください/);
});

// setup.sh の下限 (min_macos)。ビルドの下限・リリースの検査・導入ガイドと一致していなければならない (#183)
const minMacos = template.match(/^min_macos=([0-9]+\.[0-9]+)$/m)?.[1];

test("macOS の下限は、ビルド・リリースの検査・導入ガイドと同じ", () => {
  assert.ok(minMacos, "setup.sh に min_macos=X.Y が無い");
  const read = (p) => readFileSync(join(root, p), "utf8");
  assert.equal(read("scripts/build-release.sh").match(/-mmacosx-version-min=([0-9.]+)/)?.[1], minMacos, "build-release.sh の下限が違う");
  assert.equal(read("scripts/verify-release.sh").match(/expect "pochi の最低の macOS" "([0-9.]+)"/)?.[1], minMacos, "verify-release.sh の下限が違う");
  const major = minMacos.replace(/\.0$/, "");
  assert.match(read("docs/guide/install.md"), new RegExp(`^- macOS ${major.replace(".", "\\.")} 以上の Apple シリコン`, "m"), "install.md の前提の下限が違う");
});

test("macOS が下限より古ければ、何も取らずに版と次にすることを示して止まる", () => {
  for (const macos of ["12.6", "12.7.6", "11.0", "10.15.7"]) {
    const r = run(fixture(), undefined, { macos });
    assertStopped(r, new RegExp(`macOS ${macos.replaceAll(".", "\\.")} では使えません`));
    assert.match(r.stderr, new RegExp(`macOS ${minMacos.replace(/\.0$/, "")} 以上が要ります`));
    assert.match(r.stderr, /macOS を更新するか/);
  }
});

test("macOS が下限ちょうど・それより新しければ進む", () => {
  for (const macos of [minMacos, "13", "13.0.1", "14.7", "15.0", "26.1"]) {
    const fx = fixture();
    const r = run(fx, undefined, { macos });
    assert.equal(r.status, 0, `${macos}: ${r.stderr}`);
    assert.deepEqual(r.record, ["sudo", "pochi setup --org acme --version v1.2.3"], macos);
  }
});

test("macOS の版を読めなければ、何も取らずに確かめ方を示して止まる", () => {
  for (const macos of ["missing", "", "abc", "13.x", ".13"]) {
    const r = run(fixture(), undefined, { macos });
    assertStopped(r, /macOS の版を確かめられませんでした/);
    assert.match(r.stderr, /このMacについて/);
  }
});

test("Rosetta の端末でも、macOS の版を見る", () => {
  assertStopped(run(fixture(), undefined, { arch: "x86_64", arm64: "1", macos: "12.6" }), /macOS 12\.6 では使えません/);
});

test("下限を満たしても、配布物を取れなければ止まる", () => {
  assertStopped(run(fixture({ archive: false }), undefined, { macos: "26.1" }), /pochi-macos-arm64\.tar\.gz を取れませんでした/);
});

test("途中までしか届かなかったスクリプトは、どこで切れても何も動かさずに非 0 で終わる (#176)", () => {
  const fx = fixture();
  const full = readFileSync(fx.script, "utf8");
  const lines = full.split("\n");
  // 切れたら構文エラーになるよう、2 行目で全体を { } で開いている (1 行目は shebang だけ)
  assert.match(lines[1], /^\{ /);
  assert.equal(full.trimEnd().split("\n").at(-1), "}");
  const cuts = [];
  let offset = lines[0].length + 1;
  for (const line of lines.slice(1, -1)) {
    offset += line.length + 1;
    cuts.push(offset); // 行の切れ目
    cuts.push(offset - Math.ceil(line.length / 2) - 1); // 行の途中
  }
  const bytes = Buffer.from(full);
  for (const cut of cuts.filter((c) => c > 0 && c < bytes.length - 2)) {
    writeFileSync(fx.script, bytes.subarray(0, cut));
    const r = run(fx);
    assert.notEqual(r.status, 0, `${cut} バイトで切れたのに 0 で終わった`);
    assert.deepEqual(r.record, [], `${cut} バイトで切れたのに sudo を呼んだ`);
    assert.deepEqual(r.leftovers, [], `${cut} バイトで切れたのに一時ディレクトリを残した`);
  }
});
