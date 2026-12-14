// 最初の一手 (README・導入ガイド・ADR-0039 の 1 行) のテスト (#176)。
// 1 行がどの文書でも同じで、取得に失敗したとき・途中で切れたときに何も起動せず非 0 で終わり、setup 自身の終了コードを返すことを、
// 利用者の初期設定を読まないシェルで確かめる。取得元は、node で立てたローカルの HTTP サーバーに差し替える。
import { test } from "node:test";
import assert from "node:assert/strict";
import { spawn, spawnSync } from "node:child_process";
import { createServer } from "node:http";
import { existsSync, mkdtempSync, readFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { fileURLToPath } from "node:url";

const root = fileURLToPath(new URL("../../", import.meta.url));
const URL_LATEST = "https://github.com/shinyaoguri/pochi/releases/latest/download/setup.sh";

// 文書のうち、取得用スクリプトの URL を含む行 (コードブロックの中の 1 行と、setup.sh の冒頭のコメント)
function oneLiners(file) {
  const text = readFileSync(join(root, file), "utf8");
  return text
    .split("\n")
    .filter((line) => line.includes(URL_LATEST) && line.trimStart().startsWith(file.endsWith(".sh") ? "#   curl" : "curl"))
    .map((line) => line.replace(/^#?\s*/, "").trim());
}

const SOURCES = ["README.md", "docs/guide/install.md", "docs/decisions/0039-setup-as-single-entry.md", "scripts/setup.sh"];

function entry() {
  const lines = SOURCES.flatMap((file) => oneLiners(file).map((line) => ({ file, line })));
  for (const file of SOURCES) assert.ok(lines.some((l) => l.file === file), `${file} に最初の一手の 1 行が無い`);
  return lines[0].line;
}

test("最初の一手の 1 行は、README・導入ガイド・ADR・setup.sh の冒頭で同じ", () => {
  const lines = SOURCES.flatMap((file) => oneLiners(file).map((line) => ({ file, line })));
  const first = entry();
  for (const { file, line } of lines) assert.equal(line, first, `${file} の 1 行が違う`);
});

test("1 行はパイプで sh に渡さない (sh の終了コードだけが残り、取得の失敗が 0 になる)", () => {
  const line = entry();
  assert.doesNotMatch(line, /\|\s*(sh|bash|zsh)\b/);
  assert.match(line, /^curl -fsSL -o (\S+) \S+ && sh \1 /);
});

// 偽の setup.sh: 受け取った引数を書き出し、FAKE_EXIT で終わる
const fakeSetup = 'echo "ran $*" >> "$RECORD"\nexit "${FAKE_EXIT:-0}"\n';

function startServer() {
  const server = createServer((req, res) => {
    if (req.url === "/ok/setup.sh") {
      res.writeHead(200, { "Content-Length": Buffer.byteLength(fakeSetup) });
      res.end(fakeSetup);
    } else if (req.url === "/cut/setup.sh") {
      // 途中で切れた転送: 宣言した長さより短く送って接続を切る。届いた部分だけでも動けば記録が残る
      res.writeHead(200, { "Content-Length": 10_000 });
      res.write(fakeSetup);
      setTimeout(() => res.socket.destroy(), 50);
    } else {
      res.writeHead(404);
      res.end("Not Found");
    }
  });
  return new Promise((resolve) => server.listen(0, "127.0.0.1", () => resolve(server)));
}

// 利用者の初期設定 (pipefail など) を読まないシェル。CI の Linux に無いものは飛ばす
const SHELLS = [
  ["sh", ["-c"]],
  ["bash", ["--noprofile", "--norc", "-c"]],
  ["zsh", ["-f", "-c"]],
].filter(([cmd]) => spawnSync(cmd, ["-c", "exit 0"]).status === 0);

function runLine(shell, line, env) {
  const [cmd, args] = shell;
  const cwd = mkdtempSync(join(tmpdir(), "setup-oneliner-"));
  const record = join(cwd, "record");
  return new Promise((resolve) => {
    const child = spawn(cmd, [...args, line], { cwd, env: { PATH: process.env.PATH, HOME: cwd, RECORD: record, ...env } });
    let stderr = "";
    child.stderr.on("data", (d) => (stderr += d));
    child.on("close", (status) => {
      const ran = existsSync(record) ? readFileSync(record, "utf8").trim().split("\n") : [];
      resolve({ status, stderr, ran });
    });
  });
}

test("取得の成功・失敗・途中切断・setup の失敗で、1 行の終了コードが正しい", async () => {
  const server = await startServer();
  const base = `http://127.0.0.1:${server.address().port}`;
  const line = (path) => entry().replace(URL_LATEST, `${base}/${path}/setup.sh`).replace("<org>", "example");
  try {
    assert.ok(SHELLS.length >= 2, "sh と bash は要る");
    for (const shell of SHELLS) {
      const name = shell[0];

      const ok = await runLine(shell, line("ok"), {});
      assert.equal(ok.status, 0, `${name}: ${ok.stderr}`);
      assert.deepEqual(ok.ran, ["ran --org example"], name);

      const missing = await runLine(shell, line("missing"), {});
      assert.notEqual(missing.status, 0, `${name}: 取れなかったのに 0 で終わった`);
      assert.deepEqual(missing.ran, [], `${name}: 取れなかったのに setup を起動した`);

      const cut = await runLine(shell, line("cut"), {});
      assert.notEqual(cut.status, 0, `${name}: 途中で切れたのに 0 で終わった`);
      assert.deepEqual(cut.ran, [], `${name}: 途中で切れたのに setup を起動した`);

      const failed = await runLine(shell, line("ok"), { FAKE_EXIT: "3" });
      assert.equal(failed.status, 3, `${name}: setup の終了コードを返していない`);
    }
  } finally {
    server.close();
  }
});
