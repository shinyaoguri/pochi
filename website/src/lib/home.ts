// GitHub Free (organization) の月額枠と標準 macOS の分単価。計算は 1/1000 米ドル単位。
// 2026-12-17 に Pricing.astro からリンクする GitHub の料金表と照合。
export const includedUSD = 12;
export const minutesPerJob = 10;
const rate = 62;
export const rateUSD = rate / 1000;
export const maxRuns = Math.floor((includedUSD * 1000) / (minutesPerJob * rate));

export function estimate(jobs: number) {
  if (!Number.isSafeInteger(jobs) || jobs < 0) throw new RangeError("実行回数が不正です");
  const minutes = jobs * minutesPerJob;
  const cost = minutes * rate;
  return {
    minutes,
    total: (cost / 1000).toFixed(2),
    extra: (Math.max(0, cost - includedUSD * 1000) / 1000).toFixed(2),
  };
}

// test と build が同じ Mac を指定し、test が先に 1 枠を使っている例。
export function runnerExample(slots: number) {
  if (slots === 1) return { status: "順番待ち", runner: "—" };
  if (slots === 2) return { status: "実行中", runner: "mac-mini-2" };
  throw new RangeError("例で選べる枠数は 1 または 2 です");
}
