// Go の文カバレッジの比較 (#174)。`go test -coverprofile` の profile と `go tool cover -func` の出力を、
// この変更 (head) と比較元 (base) の 2 組受け取り、全体・パッケージ別・関数別の増減を Markdown で出す。
// 数値で合否は決めない (終了コードは、引数や入力が読めないときだけ 0 以外)。依存は持たない。
//
//   node scripts/coverage-diff.mjs --head cover.out --head-func cover-func.txt [--module <モジュールのパス>] \
//     [--base base.out --base-func base-func.txt --base-label "<比較元>"] [--no-base "<比較元が無い理由>"] [--env "<計測の条件>"]
//
// --module を渡すと、パッケージとファイルをモジュールからの相対で出す (モジュールの根のパッケージは「(根)」)。
import { readFileSync } from "node:fs";
import { pathToFileURL } from "node:url";

// 関数の表に出す上限 (多すぎると Summary が読めない)
export const MAX_ROWS = 30;

// parseProfile は profile を読み、パッケージ (ファイルのディレクトリ) ごとの文の数と実行された文の数を返す。
// 同じブロックが複数回出たら (テストのバイナリが別でも同じ場所)、1 つとして数え、どれかで実行されていれば実行済みとする。
export function parseProfile(text) {
  const blocks = new Map();
  for (const [i, raw] of text.split("\n").entries()) {
    const line = raw.trim();
    if (line === "" || (i === 0 && line.startsWith("mode:"))) continue;
    const m = /^(.+):(\d+\.\d+,\d+\.\d+) (\d+) (\d+)$/.exec(line);
    if (!m) throw new Error(`profile の ${i + 1} 行目を読めない: ${line}`);
    const [, file, range, stmts, count] = m;
    const key = `${file}:${range}`;
    const prev = blocks.get(key);
    blocks.set(key, { file, stmts: Number(stmts), hit: (prev?.hit ?? false) || Number(count) > 0 });
  }
  const packages = new Map();
  for (const { file, stmts, hit } of blocks.values()) {
    const pkg = file.slice(0, file.lastIndexOf("/"));
    const p = packages.get(pkg) ?? { stmts: 0, covered: 0 };
    p.stmts += stmts;
    if (hit) p.covered += stmts;
    packages.set(pkg, p);
  }
  return packages;
}

// parseFunc は `go tool cover -func` の出力を読み、「ファイル 関数名」→ 割合 (%) を返す。行番号は変わりやすいので鍵に入れない。
// 同じファイルに同じ名前の関数 (別の型のメソッド) があれば、出てきた順に #2・#3 を付けて分ける。
export function parseFunc(text) {
  const funcs = new Map();
  for (const raw of text.split("\n")) {
    const line = raw.trim();
    if (line === "" || line.startsWith("total:")) continue;
    const m = /^(.+?):\d+:\s+(\S+)\s+([\d.]+)%$/.exec(line);
    if (!m) throw new Error(`go tool cover -func の行を読めない: ${line}`);
    const [, file, name, pct] = m;
    let key = `${file} ${name}`;
    for (let n = 2; funcs.has(key); n++) key = `${file} ${name} #${n}`;
    funcs.set(key, Number(pct));
  }
  return funcs;
}

function sum(packages) {
  let stmts = 0;
  let covered = 0;
  for (const p of packages.values()) {
    stmts += p.stmts;
    covered += p.covered;
  }
  return { stmts, covered };
}

const percent = (p) => (p && p.stmts > 0 ? (100 * p.covered) / p.stmts : null);
const fmt = (v) => (v === null || v === undefined ? "—" : `${v.toFixed(1)}%`);

// delta は増減の表示。0.05 ポイント未満は変わらないものとして扱う
function delta(base, head) {
  if (base === null || base === undefined || head === null || head === undefined) return "—";
  const d = head - base;
  if (Math.abs(d) < 0.05) return "±0";
  return `${d > 0 ? "+" : "−"}${Math.abs(d).toFixed(1)}`;
}

// relative は、モジュールのパスを外した形にする。モジュールの根そのものは「(根)」
function relative(path, module) {
  if (!module) return path;
  if (path === module) return "(根)";
  return path.startsWith(module + "/") ? path.slice(module.length + 1) : path;
}

// 関数の鍵 (「ファイル 関数名」) を、表に出す形にする
function funcLabel(key, module) {
  const [file, ...rest] = key.split(" ");
  return `\`${relative(file, module)}\` ${rest.join(" ")}`;
}

function table(header, rows, limit = MAX_ROWS) {
  const lines = [`| ${header.join(" | ")} |`, `|${header.map((_, i) => (i === 0 ? " --- " : " ---: ")).join("|")}|`];
  for (const row of rows.slice(0, limit)) lines.push(`| ${row.join(" | ")} |`);
  if (rows.length > limit) lines.push("", `ほか ${rows.length - limit} 件 (cover.html の artifact で確かめる)`);
  return lines.join("\n");
}

// report は Markdown を組み立てる。base が無ければ、比較元が無いことと理由を出し、この変更の値だけを並べる。
export function report({ head, base, env, baseLabel, noBase, module }) {
  const out = ["## Go のカバレッジ", ""];
  if (env) out.push(`- 計測の条件: ${env}`);
  out.push(base ? `- 比較元: ${baseLabel ?? "(名前なし)"}` : `- 比較元なし: ${noBase || "比較元を測っていない"}`);
  out.push("- 数値はテストの合否に使わない。未実行の行は artifact の cover.html で確かめる", "");

  const headTotal = percent(sum(head.packages));
  const baseTotal = base ? percent(sum(base.packages)) : null;
  out.push(table(["", "比較元", "この変更", "増減"], [["全体", fmt(baseTotal), fmt(headTotal), delta(baseTotal, headTotal)]]), "");

  const pkgs = [...new Set([...head.packages.keys(), ...(base ? base.packages.keys() : [])])].sort();
  const pkgRows = pkgs.map((pkg) => {
    const b = base ? percent(base.packages.get(pkg)) : null;
    const h = percent(head.packages.get(pkg));
    return [`\`${relative(pkg, module)}\``, fmt(b), fmt(h), delta(b, h)];
  });
  const pkgHeader = ["パッケージ", "比較元", "この変更", "増減"];
  if (base) {
    // 変わったパッケージを先に出し、すべてのパッケージは畳んでおく
    const changed = pkgRows.filter((row) => row[3] !== "±0");
    out.push("### 増減のあったパッケージ", "", changed.length > 0 ? table(pkgHeader, changed, Infinity) : "無い", "");
  }
  out.push("<details><summary>すべてのパッケージ</summary>", "", table(pkgHeader, pkgRows, Infinity), "", "</details>", "");

  // 関数: 下がったもの (比較元にもあった関数) と、この変更で 1 度も実行されていない関数 (新しく足したものと、0 % に落ちたもの)
  const lowered = [];
  const unrun = [];
  for (const [key, h] of head.funcs) {
    const b = base?.funcs.get(key);
    if (b !== undefined && h < b - 0.05) lowered.push([funcLabel(key, module), fmt(b), fmt(h), delta(b, h)]);
    if (h === 0 && (base ? b === undefined || b > 0 : true)) unrun.push([funcLabel(key, module), b === undefined ? "(無い)" : fmt(b), fmt(h)]);
  }
  lowered.sort((x, y) => parseFloat(x[3].replace("−", "-")) - parseFloat(y[3].replace("−", "-")));
  if (base) {
    out.push("### カバレッジが下がった関数", "");
    out.push(lowered.length > 0 ? table(["関数", "比較元", "この変更", "増減"], lowered) : "無い", "");
    out.push("### この変更で実行されない関数 (新しく足したもの・0 % に落ちたもの)", "");
    out.push(unrun.length > 0 ? table(["関数", "比較元", "この変更"], unrun) : "無い", "");
  } else {
    out.push("### 実行されない関数 (0 %)", "");
    out.push(unrun.length > 0 ? table(["関数", "比較元", "この変更"], unrun) : "無い", "");
  }
  return out.join("\n");
}

function parseArgs(argv) {
  const args = {};
  for (let i = 0; i < argv.length; i += 2) {
    const name = argv[i];
    if (!name.startsWith("--") || i + 1 >= argv.length) throw new Error(`引数を読めない: ${argv.slice(i).join(" ")}`);
    args[name.slice(2)] = argv[i + 1];
  }
  for (const required of ["head", "head-func"]) {
    if (!args[required]) throw new Error(`--${required} が要る`);
  }
  if (Boolean(args.base) !== Boolean(args["base-func"])) throw new Error("--base と --base-func は一緒に渡す");
  return args;
}

function load(profile, func) {
  return { packages: parseProfile(readFileSync(profile, "utf8")), funcs: parseFunc(readFileSync(func, "utf8")) };
}

if (import.meta.url === pathToFileURL(process.argv[1]).href) {
  try {
    const args = parseArgs(process.argv.slice(2));
    const head = load(args.head, args["head-func"]);
    const base = args.base ? load(args.base, args["base-func"]) : null;
    process.stdout.write(report({ head, base, env: args.env, baseLabel: args["base-label"], noBase: args["no-base"], module: args.module }) + "\n");
  } catch (err) {
    process.stderr.write(`coverage-diff: ${err.message}\n`);
    process.exit(2);
  }
}
