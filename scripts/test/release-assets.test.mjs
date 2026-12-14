// 手順に書いた配布物の名前が、scripts/build-release.sh の作るものと一致するかのテスト。
// 配布物を改名したら、README と docs/guide/ の手順も同じ PR で直す (公開版を入れる人は、リリースノートからその版のタグの手順を読む)。
import { test } from "node:test";
import assert from "node:assert/strict";
import { readdirSync, readFileSync } from "node:fs";
import { fileURLToPath } from "node:url";

const root = fileURLToPath(new URL("../../", import.meta.url));
const read = (path) => readFileSync(root + path, "utf8");

// build-release.sh が "$dist/<名前>" に書き出すものと、cd "$dist" のあとに作る SHA256SUMS
function releaseAssets() {
  const script = read("scripts/build-release.sh");
  const names = new Set([...script.matchAll(/"\$dist\/([^"]+)"/g)].map((m) => m[1]));
  if (/>\s*SHA256SUMS\b/.test(script)) names.add("SHA256SUMS");
  return names;
}

// 手順の中で配布物を指す箇所: ダウンロードの URL の末尾と、pochi で始まる .tar.gz・.zip のファイル名
function mentionedAssets(text) {
  const urls = [...text.matchAll(/\/releases\/(?:latest\/)?download\/(?:[^/\s]+\/)?([^\s/)`"']+)/g)].map((m) => m[1]);
  const files = [...text.matchAll(/\bpochi[\w.-]*?\.(?:tar\.gz|zip)\b/g)].map((m) => m[0]);
  return [...urls, ...files];
}

const docs = ["README.md", ...readdirSync(root + "docs/guide").filter((f) => f.endsWith(".md")).map((f) => `docs/guide/${f}`)];

test("build-release.sh から配布物の名前を読める", () => {
  assert.deepEqual([...releaseAssets()].sort(), ["SHA256SUMS", "pochi-app-macos-arm64.zip", "pochi-macos-arm64.tar.gz", "setup.sh"]);
});

test("手順に書いた配布物の名前は、build-release.sh の作るものだけ", () => {
  const assets = releaseAssets();
  const seen = new Set();
  for (const path of docs) {
    for (const name of mentionedAssets(read(path))) {
      assert.ok(assets.has(name), `${path} の ${name} は、build-release.sh が作らない (作るのは ${[...assets].join("・")})`);
      seen.add(name);
    }
  }
  // 何も拾えずに通らないように、本体と表示アプリの手順が見つかることも確かめる
  for (const name of assets) assert.ok(seen.has(name), `${name} を取る手順が README と docs/guide/ のどこにも無い`);
});

// pochi setup が取りに行く名前 (internal/dist の ArchiveName・SumsName)。改名し忘れると、更新が「配布物が無い」で止まる
test("internal/dist が取る配布物は、build-release.sh の作るもの", () => {
  const source = read("internal/dist/dist.go");
  const constant = (name) => source.match(new RegExp(`\\b${name}\\s*=\\s*"([^"]+)"`))?.[1];
  const assets = releaseAssets();
  for (const name of ["ArchiveName", "SumsName"]) {
    const value = constant(name);
    assert.ok(value, `internal/dist/dist.go に ${name} の定数が無い`);
    assert.ok(assets.has(value), `internal/dist の ${name} = ${value} は、build-release.sh が作らない`);
  }
});

// 署名 (docs/decisions/0045): pochi が取りに行く SigName は、sign-release.sh が書き、verify-release.sh と release.yml が確かめるもの。
// 手で取る手順には出てこない (pochi setup と自動更新が取る) ので、上の「手順に書いた」の対象には入れない
test("internal/dist が取る署名は、sign-release.sh の作るもの", () => {
  const sig = read("internal/dist/dist.go").match(/\bSigName\s*=\s*"([^"]+)"/)?.[1];
  assert.equal(sig, "SHA256SUMS.sig");
  assert.match(read("scripts/sign-release.sh"), /ssh-keygen -q -Y sign -n "\$namespace" -f "\$key" "\$dist\/SHA256SUMS"/);
  for (const path of ["scripts/sign-release.sh", "scripts/verify-release.sh", ".github/workflows/release.yml"]) {
    assert.ok(read(path).includes("SHA256SUMS.sig"), `${path} が ${sig} を扱わない`);
  }
  // 名前空間と principal は internal/dist の SignatureNamespace と同じ (違うと ssh-keygen と pochi の片方だけが通る)
  const ns = read("internal/dist/sshsig.go").match(/\bSignatureNamespace\s*=\s*"([^"]+)"/)?.[1];
  assert.equal(ns, "pochi-release");
  assert.match(read("scripts/sign-release.sh"), new RegExp(`^namespace=${ns}$`, "m"));
  assert.ok(read("scripts/verify-release.sh").includes(`-n ${ns}`));
  assert.ok(read(".github/workflows/release.yml").includes(`-n ${ns}`));
});

test("mentionedAssets は URL とファイル名の両方を拾う", () => {
  assert.deepEqual(
    mentionedAssets("curl -fLO https://github.com/o/r/releases/download/v0.1.0/SHA256SUMS\n`tar -xzf pochi-macos-x.tar.gz`、pochi.app は拾わない"),
    ["SHA256SUMS", "pochi-macos-x.tar.gz"],
  );
});
