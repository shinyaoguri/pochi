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
        mem.draw(points, sec, memoryText(host));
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

function createRow(panel, metric, label) {
  const row = panel.appendChild(document.createElement("div"));
  row.className = "usage-row " + metric;
  const caption = row.appendChild(document.createElement("div"));
  caption.textContent = label;
  const value = caption.appendChild(document.createElement("strong"));
  const svg = (tag) => document.createElementNS("http://www.w3.org/2000/svg", tag);
  const chart = row.appendChild(svg("svg"));
  chart.setAttribute("viewBox", `0 0 ${WIDTH} ${HEIGHT}`);
  chart.setAttribute("aria-hidden", "true");
  const line = chart.appendChild(svg("path"));
  const dot = chart.appendChild(svg("circle"));
  dot.setAttribute("cx", WIDTH);
  dot.setAttribute("r", 3.5);

  return {
    draw(points, sec, text) {
      value.textContent = text;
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
