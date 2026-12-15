// Mac 全体の負荷。SSE は変化したときだけ届くので、表示中の値を 1 秒ごとに残す。
const SECONDS = 60;
const WIDTH = 180;
const HEIGHT = 50;

export default {
  id: "usage",
  mount(el) {
    const panel = el.appendChild(document.createElement("section"));
    panel.className = "usage";
    panel.hidden = true;
    const header = panel.appendChild(document.createElement("header"));
    header.textContent = "Mac 全体";
    header.appendChild(document.createElement("span")).textContent = "60 秒前 → 現在";
    const cpu = createRow(panel, "cpu", "CPU");
    const mem = createRow(panel, "mem", "メモリ");
    const work = createTextRow(panel, "work", "作業先の空き");
    const points = [];
    let gap = true;

    return {
      update({ now, host }) {
        if (!host) {
          if (!gap) panel.hidden = true;
          gap = true;
          return;
        }
        const sec = Math.floor(now / 1000);
        const last = points.at(-1);
        if (!gap && last?.sec === sec && last.host === host) return;
        if (last && sec < last.sec) points.length = 0;
        while (points.length && points[0].sec < sec - SECONDS) points.shift();
        // 同じ秒に新しい値が届いたら、最後の点だけを差し替える。
        if (last?.sec === sec) {
          last.host = host;
          last.start ||= gap;
        } else {
          points.push({ sec, host, start: gap || last?.sec !== sec - 1 });
        }
        gap = false;
        panel.hidden = false;
        cpu.draw(points, sec, percent(host.cpu));
        mem.draw(points, sec, memoryText(host), swapText(host.swap));
        work.show(workText(points, sec, host.work));
      },
      destroy() {
        panel.remove();
      },
    };
  },
};

function percent(ratio) {
  return Math.round(ratio * 100) + "%";
}

function memoryText({ mem, memTotalBytes }) {
  if (!Number.isSafeInteger(memTotalBytes) || memTotalBytes <= 0) return percent(mem);
  const total = memTotalBytes / 2 ** 30;
  return `${(mem * total).toFixed(1)} / ${Number(total.toFixed(1))} GiB`;
}

// スワップは使っている間だけ、書き出しは速さが 0 より大きい間だけ出す。swap が無い (未確認・古いエージェント) なら何も出さない。
function swapText(swap) {
  if (!swap) return "";
  const parts = [];
  if (swap.usedBytes > 0) parts.push("スワップ " + bytesText(swap.usedBytes));
  if (swap.outBytesPerSec > 0) parts.push("書き出し " + bytesText(swap.outBytesPerSec) + "/s");
  return parts.join(" · ");
}

// 作業先の空きと、残している点のうち最も古いもの (最大 60 秒前) からの増減。work が無い (未確認・古いエージェント) なら null。
function workText(points, sec, work) {
  if (!work) return null;
  const base = points.find((point) => point.host.work);
  let change = "";
  if (base && base.sec < sec) {
    const diff = work.availBytes - base.host.work.availBytes;
    const sign = diff > 0 ? "+" : "−";
    change = `${sec - base.sec} 秒で ` + (diff === 0 ? "±0" : sign + bytesText(Math.abs(diff)));
  }
  return { value: bytesText(work.availBytes), change };
}

function bytesText(n) {
  if (n >= 2 ** 30) return (n / 2 ** 30).toFixed(1) + " GiB";
  if (n >= 2 ** 20) return (n / 2 ** 20).toFixed(1) + " MiB";
  return Math.max(1, Math.round(n / 2 ** 10)) + " KiB";
}

// 折れ線を持たない行。text が null なら行ごと隠す。
function createTextRow(panel, metric, label) {
  const row = panel.appendChild(document.createElement("div"));
  row.className = "usage-row " + metric;
  row.hidden = true;
  const caption = row.appendChild(document.createElement("div"));
  caption.textContent = label;
  const value = caption.appendChild(document.createElement("strong"));
  const change = row.appendChild(document.createElement("span"));
  return {
    show(text) {
      row.hidden = !text;
      value.textContent = text?.value ?? "";
      change.textContent = text?.change ?? "";
    },
  };
}

function createRow(panel, metric, label) {
  const row = panel.appendChild(document.createElement("div"));
  row.className = "usage-row " + metric;
  const caption = row.appendChild(document.createElement("div"));
  caption.textContent = label;
  const value = caption.appendChild(document.createElement("strong"));
  const note = caption.appendChild(document.createElement("small"));
  const svg = (tag) => document.createElementNS("http://www.w3.org/2000/svg", tag);
  const chart = row.appendChild(svg("svg"));
  chart.setAttribute("viewBox", `0 0 ${WIDTH} ${HEIGHT}`);
  chart.setAttribute("aria-hidden", "true");
  const line = chart.appendChild(svg("path"));
  const dot = chart.appendChild(svg("circle"));
  dot.setAttribute("cx", WIDTH);
  dot.setAttribute("r", 3.5);

  return {
    draw(points, sec, text, extra = "") {
      value.textContent = text;
      note.textContent = extra;
      note.hidden = !extra;
      let d = "";
      let y;
      for (const [i, point] of points.entries()) {
        const x = WIDTH * (SECONDS + point.sec - sec) / SECONDS;
        y = HEIGHT * (1 - point.host[metric]);
        d += (i === 0 || point.start ? "M" : "L") + x + "," + y;
      }
      line.setAttribute("d", d);
      dot.setAttribute("cy", y);
    },
  };
}
