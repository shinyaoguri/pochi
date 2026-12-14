// scripts/runner-image-tools.mjs のテスト。公式の Readme の書き方を縮めた例で確かめる。
import { test } from "node:test";
import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { mkdtempSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { fileURLToPath } from "node:url";
import { extractTools, toolName } from "../runner-image-tools.mjs";

const script = fileURLToPath(new URL("../runner-image-tools.mjs", import.meta.url));

const README = `| Announcements |
|-|
| [[macOS] Xcode 27 is now generally available](https://example.invalid) |
***
# macOS 26
- OS Version: macOS 26.7.2 (25G332)
- Image Version: 20261130.0538.1

## Installed Software

### Language and Runtime
- Bash 3.2.57(1)-release
- Clang/LLVM (Homebrew) 20.1.8 - available on \`$(brew --prefix llvm@20)/bin/clang\`
- GCC 13 (Homebrew GCC 13.4.0) - available by \`gcc-13\` alias
- GCC 14 (Homebrew GCC 14.4.0) - available by \`gcc-14\` alias
- .NET Core SDK: 8.0.101, 9.0.102

### Utilities
- 7-Zip 17.05
- Vcpkg 2026 (build from commit ba33ef1a2f)
- GNU Tar 1.35 - available by 'gtar' alias

### Cached Tools

#### Go
- 1.25.14
- 1.26.11

### PowerShell Tools
- PowerShell 7.6.10

#### PowerShell Modules
- Az: 15.6.1

### Java
| Version                       | Environment Variable |
| ----------------------------- | -------------------- |
| 21.0.13+100000002.0 (default) | JAVA_HOME_21_arm64   |

## Something Else
- Not A Tool 1.0
`;

test("toolName は版の手前で切り、末尾のコロンを落とす", () => {
  assert.equal(toolName("Bash 3.2.57(1)-release"), "Bash");
  assert.equal(toolName("Clang/LLVM (Homebrew) 20.1.8 - available"), "Clang/LLVM (Homebrew)");
  assert.equal(toolName(".NET Core SDK: 8.0.101, 9.0.102"), ".NET Core SDK");
  assert.equal(toolName("Vcpkg 2026 (build from commit x)"), "Vcpkg");
  assert.equal(toolName("7-Zip 17.05"), "7-Zip");
  assert.equal(toolName("Az: 15.6.1"), "Az");
  assert.equal(toolName("1.25.14"), "");
});

test("extractTools は Installed Software の下だけを、節つきの名前で、重ねずに並べる", () => {
  assert.deepEqual(extractTools(README), [
    "Cached Tools",
    "Cached Tools / Go",
    "Java",
    "Language and Runtime",
    "Language and Runtime / .NET Core SDK",
    "Language and Runtime / Bash",
    "Language and Runtime / Clang/LLVM (Homebrew)",
    "Language and Runtime / GCC",
    "PowerShell Tools",
    "PowerShell Tools / PowerShell",
    "PowerShell Tools / PowerShell Modules / Az",
    "Utilities",
    "Utilities / 7-Zip",
    "Utilities / GNU Tar",
    "Utilities / Vcpkg",
  ]);
});

test("extractTools は版だけが変わっても同じ結果を返す", () => {
  const bumped = README.replace("Bash 3.2.57(1)-release", "Bash 3.2.58(1)-release").replace("7-Zip 17.05", "7-Zip 17.06");
  assert.deepEqual(extractTools(bumped), extractTools(README));
});

test("extractTools は Installed Software が無ければ何も返さない", () => {
  assert.deepEqual(extractTools("# macOS 26\n- Image Version: 1\n### Utilities\n- jq 1.8\n"), []);
});

test("CLI は 1 行に 1 つ出し、何も取れない Readme では終了コード 2 で止まる", () => {
  const dir = mkdtempSync(join(tmpdir(), "runner-image-tools-"));
  try {
    const good = join(dir, "good.md");
    writeFileSync(good, README);
    const ok = spawnSync(process.execPath, [script, good], { encoding: "utf8" });
    assert.equal(ok.status, 0, ok.stderr);
    assert.equal(ok.stdout, extractTools(README).join("\n") + "\n");

    const empty = join(dir, "empty.md");
    writeFileSync(empty, "# changed format\n");
    const ng = spawnSync(process.execPath, [script, empty], { encoding: "utf8" });
    assert.equal(ng.status, 2);
    assert.match(ng.stderr, /取り出せなかった/);
  } finally {
    rmSync(dir, { recursive: true, force: true });
  }
});
