// 判定側と台帳側で独立に検査する。入力オブジェクト自体は返さない。
export const currentHour = () => Math.floor(Date.now() / 3600000);
export const failure = code => code === "hooks" || code === "residue";
export const version = value => typeof value === "string" &&
  /^(0|[1-9]\d{0,5})(\.(0|[1-9]\d{0,5})){2}$/.test(value) && value !== "0.0.0";

export function fields(input, now) {
  const { code, baseline, version: target, hour } = input;
  if (Object.keys(input).length !== 4 || !(failure(code) || code === "verified") ||
      !version(baseline) || !version(target) || baseline === target ||
      !Number.isSafeInteger(hour) || hour < 0 || hour > now) throw new Error("invalid report");
  return { code, baseline, version: target, hour };
}

// JSON を解釈する前に制限する。パースエラーは元の入力を含みうるので呼び出し側で伏せる。
export async function readInput(limit) {
  const chunks = [];
  for await (const chunk of process.stdin) {
    limit -= chunk.length;
    if (limit < 0) throw new Error("too large");
    chunks.push(chunk);
  }
  return JSON.parse(Buffer.concat(chunks).toString("utf8"));
}
