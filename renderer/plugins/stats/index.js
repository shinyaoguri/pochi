// 結果の行と横棒を同じ順・色で並べる。色だけに頼らず件数も出す。
const RESULTS = [
  ["success", "成功"], ["failure", "失敗"], ["cancelled", "取消"],
  ["other", "その他"], ["unknown", "結果不明"],
];

function node(parent, tag, cls, text) {
  const el = parent.appendChild(document.createElement(tag));
  el.className = cls;
  if (text !== undefined) el.textContent = text;
  return el;
}

function duration(seconds) {
  if (seconds == null) return "—";
  const s = Math.round(seconds);
  return s < 60 ? s + "秒" : Math.floor(s / 60) + "分" + String(s % 60).padStart(2, "0") + "秒";
}

function draw(panel, { today, week }) {
  panel.replaceChildren();
  const periods = [today, week];
  const table = node(panel, "table", "");
  const row = (label, cls = "") => {
    const tr = node(table, "tr", cls);
    node(tr, "th", "", label);
    return tr;
  };
  const heading = row("ジョブ", "period");
  node(heading, "th", "", "今日");
  node(heading, "th", "", "今週");
  const totals = row("完了", "totals");
  for (const { jobs, notes } of periods) {
    const cell = node(totals, "td", "");
    if (notes.includes("no_records") || (notes.includes("no_measurement") && !jobs.completed)) {
      node(cell, "small", "", notes.includes("no_records") ? "記録なし" : "未計測");
      continue;
    }
    if (notes.some((n) => ["partial_measurement", "before_records", "no_measurement"].includes(n))) {
      node(cell, "small", "", "一部未計測");
    }
    node(cell, "strong", "", jobs.completed + " 件");
    const bar = node(cell, "div", "results");
    for (const [key] of RESULTS) {
      const count = jobs[key];
      if (count) node(bar, "span", key).style.flexGrow = String(count);
    }
  }
  for (const [key, label] of RESULTS) {
    if ((key === "other" || key === "unknown") && !periods.some((s) => s.jobs[key])) continue;
    const tr = row(label, "result " + key);
    for (const { jobs } of periods) node(tr, "td", "", jobs.completed ? String(jobs[key]) : "—");
  }
  const median = row("中央値", "median");
  const utilization = row("稼働率");
  for (const { duration: dist, runners } of periods) {
    node(median, "td", "", duration(dist.median));
    const ratio = runners.utilization;
    node(utilization, "td", "", ratio == null ? "—" : (ratio * 100).toFixed(1) + "%");
  }
}

export default {
  id: "stats",
  mount(el) {
    const panel = node(el, "section", "stats");
    panel.hidden = true;
    let last = null;
    return {
      update({ stats }) {
        if (last === stats) return;
        last = stats;
        panel.hidden = !stats;
        if (stats) draw(panel, stats);
      },
      destroy() {
        panel.remove();
      },
    };
  },
};
