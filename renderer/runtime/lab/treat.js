// おやつ。閲覧できる人があげると、休んでいる子が集まって食べる (ADR-0071)。
// あげた時刻 (snapshot の room.treatAt) だけを共有し、誰がどこで食べるかは各画面が同じ計算で決める。
import { draw } from "../activities.js";

export const EATING_MS = 20_000;
export const COOLDOWN_MS = 60_000; // エージェントの treatCooldown (cmd/pochi/agent_room.go) と同じ値

// 器の場所と、その左右に並ぶ居場所 (behavior.js の place)。近い順。残りの子は上の通路で待つ
export const BOWL = { x: 123, y: 168 };
const seats = [10, 11, 9, 12, 8, 13, 14, 15, 0, 1, 2, 3, 4, 5, 6, 7];

export function eating(treatAt, now) {
  return treatAt !== null && treatAt <= now && now - treatAt < EATING_MS;
}

// 次をあげられるまでの秒数。画面とエージェントの時計がずれていても、間隔より長くは待たせない
export function waitSeconds(treatAt, now) {
  if (treatAt === null) return 0;
  return Math.ceil(Math.max(0, Math.min(COOLDOWN_MS, treatAt + COOLDOWN_MS - now)) / 1000);
}

// 仕事の無い子の行き先。近い席は、あげるたびに変わる順で決める
export function gather(views, treatAt, now) {
  const ids = views
    .filter((v) => v.connected && !v.jobs && v.state === "idle")
    .map((v) => ({ id: v.id, order: draw(v.id + ":treat:" + treatAt) }))
    .sort((a, b) => a.order - b.order || (a.id < b.id ? -1 : 1));
  return new Map(ids.map(({ id }, i) => {
    const seat = seats[i % seats.length];
    const near = i < 8;
    return [id, {
      dest: "place" + seat,
      face: near ? (seat <= 10 ? 1 : -1) : 1,
      run: true,
      clip: near ? ((Math.floor(now / 2000) + i) % 2 ? "hop" : "wag") : "tilt",
    }];
  }));
}

// 器とおやつ。食べ進むと骨が減る
export function bowl(g, treatAt, now) {
  const left = Math.ceil(3 * (1 - (now - treatAt) / EATING_MS));
  const { x, y } = BOWL;
  const box = (dx, dy, w, h, color) => {
    g.fillStyle = color;
    g.fillRect(x + dx, y + dy, w, h);
  };
  for (let i = 0; i < left; i++) {
    const dx = -7 + i * 5, dy = -9 - (i % 2) * 2;
    box(dx - 1, dy - 1, 6, 7, "#3a2b3c");
    box(dx, dy, 4, 6, "#fff8ed");
    box(dx + 1, dy + 1, 2, 5, "#f0dcc0");
  }
  box(-10, -5, 20, 9, "#3a2b3c");
  box(-9, -4, 18, 7, "#5f86c9");
  box(-9, -4, 18, 2, "#94b4ea");
  box(-3, -1, 6, 2, "#fff4d2");
}

// 押すとおやつをあげるボタン。give は Promise を返す
export function treatButton(doc, give) {
  const el = doc.createElement("button");
  el.type = "button";
  el.className = "treat";
  let sending = false;
  el.addEventListener("click", async () => {
    if (sending || el.disabled) return;
    sending = true;
    try {
      await give();
    } catch (err) {
      console.warn("[pochi] おやつをあげられません", err);
    } finally {
      sending = false;
    }
  });
  return {
    el,
    update(connected, treatAt, now) {
      const wait = waitSeconds(treatAt, now);
      const text = wait ? `つぎのおやつまで ${wait} 秒` : "おやつをあげる";
      if (el.textContent !== text) el.textContent = text;
      const disabled = !connected || wait > 0;
      if (el.disabled !== disabled) el.disabled = disabled;
    },
  };
}
