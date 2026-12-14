// GitHub 公式の macOS ランナーのイメージの一覧 (actions/runner-images の images/macos/*-Readme.md) から、
// 入っている道具の名前だけを取り出す (docs/decisions/0041)。
// 版の数字は落とす。版は毎週のように上がるので、道具が増えた・減ったときだけ差分が出るようにする。
//
//   node scripts/runner-image-tools.mjs <Readme.md>   名前を 1 行に 1 つ、並べて出す
//
// 出力は docs/design/runner-environment/official-tools.txt と比べる (週次の freshness)。
// 取り出す範囲は「## Installed Software」の下だけ。行は「<### の節> / <#### の節> / <名前>」の形にする。
// 表 (Xcode・Java・Android などの版の一覧) の中身は追わず、その節があることだけを 1 行にする。
import { readFileSync } from "node:fs";
import { pathToFileURL } from "node:url";

// 版の始まりに見える語 (`3.2.57(1)-release`・`v1.2`・`2026`)。名前はこの手前で切る。`7-Zip` は名前
const VERSION = /^v?\d+([.(,]|$)/;

// 箇条書きの 1 行から名前を取る。版から始まる行 (Cached Tools の `- 3.2.11`) は空を返す
export function toolName(text) {
  const words = [];
  for (const word of text.trim().split(/\s+/)) {
    if (VERSION.test(word)) break;
    words.push(word);
  }
  return words.join(" ").replace(/:$/, "");
}

export function extractTools(readme) {
  const tools = new Set();
  let inside = false;
  let h3 = "";
  let h4 = "";
  for (const line of readme.split(/\r?\n/)) {
    const heading = /^(#{1,4}) (.+?)\s*$/.exec(line);
    if (heading) {
      const [, marks, title] = heading;
      if (marks.length <= 2) {
        inside = marks.length === 2 && title === "Installed Software";
        h3 = h4 = "";
      } else if (inside && marks.length === 3) {
        h3 = title;
        h4 = "";
        tools.add(h3);
      } else if (inside) {
        h4 = title;
      }
      continue;
    }
    if (!inside || !h3) continue;
    const bullet = /^- (.+)$/.exec(line);
    if (!bullet) continue;
    const section = h4 ? `${h3} / ${h4}` : h3;
    const name = toolName(bullet[1]);
    tools.add(name ? `${section} / ${name}` : section);
  }
  return [...tools].sort((a, b) => (a < b ? -1 : a > b ? 1 : 0));
}

export function main(args) {
  if (args.length !== 1) {
    throw new Error("使い方: runner-image-tools.mjs <Readme.md>");
  }
  const tools = extractTools(readFileSync(args[0], "utf8"));
  if (tools.length === 0) {
    // 書式が変わって何も取れないときに、「全部消えた」差分で起票するより先に止める
    throw new Error(`${args[0]} の「## Installed Software」から道具を取り出せなかった`);
  }
  return tools.join("\n") + "\n";
}

if (process.argv[1] && import.meta.url === pathToFileURL(process.argv[1]).href) {
  try {
    process.stdout.write(main(process.argv.slice(2)));
  } catch (err) {
    process.stderr.write(`NG: ${err.message}\n`);
    process.exit(2);
  }
}
