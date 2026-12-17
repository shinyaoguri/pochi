// scripts/check-template-drift.sh のテスト。一時ディレクトリに雛形とクローンを作って比べる。
import { after, test } from "node:test";
import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { cpSync, mkdtempSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { fileURLToPath } from "node:url";

const script = fileURLToPath(new URL("../check-template-drift.sh", import.meta.url));
const templates = fileURLToPath(new URL("../../templates/config", import.meta.url));
const work = mkdtempSync(join(tmpdir(), "pochi-template-drift-"));
after(() => rmSync(work, { recursive: true, force: true }));

let n = 0;
// 雛形を写した Git のクローンを、ハッシュの形式を指定して作る。
function cloneOfTemplates(format = "sha1") {
  const dir = join(work, `clone-${n++}`);
  cpSync(templates, dir, { recursive: true });
  const r = spawnSync("git", ["init", "-q", `--object-format=${format}`, dir], { encoding: "utf8" });
  assert.equal(r.status, 0, r.stderr);
  return dir;
}

function run(...args) {
  return spawnSync("bash", [script, ...args], { encoding: "utf8" });
}

test("写したままなら一致する (.git は比べない)", () => {
  const r = run(cloneOfTemplates(), templates);
  assert.equal(r.status, 0, r.stderr);
  assert.match(r.stdout, /OK/);
});

test("中身が変わったファイルをずれとして示す", () => {
  const dir = cloneOfTemplates();
  writeFileSync(join(dir, "pochi.yaml"), "version: 0\n");
  const r = run(dir, templates);
  assert.equal(r.status, 1);
  assert.match(r.stdout, /pochi\.yaml/);
});

test("片方にしか無いファイルをずれとして示す", () => {
  const extra = cloneOfTemplates();
  writeFileSync(join(extra, "stray.txt"), "x\n");
  const r1 = run(extra, templates);
  assert.equal(r1.status, 1);
  assert.match(r1.stdout, /stray\.txt/);

  const missing = cloneOfTemplates();
  rmSync(join(missing, ".github"), { recursive: true });
  const r2 = run(missing, templates);
  assert.equal(r2.status, 1);
  assert.match(r2.stdout, /\.github/);
});

test("ディレクトリが無ければ、ずれとは別の終了コードで止まる", () => {
  const r = run(join(work, "no-such-dir"), templates);
  assert.equal(r.status, 2);
  assert.match(r.stderr, /ディレクトリが無い/);
});

test("SHA-256 形式のクローンは、中身が同じでもずれとして示す (GitHub が template から複製できない。#295)", () => {
  const r = run(cloneOfTemplates("sha256"), templates);
  assert.equal(r.status, 1);
  assert.match(r.stdout, /sha256/);
  assert.doesNotMatch(r.stdout, /OK/);
});

test("ハッシュの形式を読めなければ、ずれとは別の終了コードで止まる", () => {
  const dir = cloneOfTemplates();
  rmSync(join(dir, ".git", "HEAD"));
  const r = run(dir, templates);
  assert.equal(r.status, 2);
  assert.match(r.stderr, /形式を読めない/);
});
