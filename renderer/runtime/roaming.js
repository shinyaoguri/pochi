// 仕事部屋の行動 (activities.js) を、床の上の位置・向き・印にする。DOM も時計も持たない (ADR-0071)。
// roaming が「いま、どこで何をしているはずか」を決め、advance がいまの位置からそこへ 1 回分だけ進める。
// 行動が途中で変わっても位置は飛ばず、その場から歩き出す。
//
// 使う場所は席の配置から決まる 3 種類だけ: 自分の席・机の前・席と席の間。どれも床の中にあり、互いに重ならず、
// ほかの席のモニターの前にならない。2 点の間をまっすぐ進むので、途中でも床の外へは出ない。
import { draw } from "./activities.js";

export const ROUND_SECONDS = 60;

// 速さ (毎秒) と距離の単位は、席の絵の 1 ドット (seatLayout の scale 倍で画面の px になる)
const STROLL = 36;
const TROT = 60;
const RUN = 90;      // 追いかけっこの目標 (毎秒 TROT) に追いつける速さ
const RETURN = 190;
const FRONT = 44;    // 自分の席の足元から、机の前まで
const HALF = 36;     // キャラクターの舞台の幅の半分
const BEHIND = 5;    // 机の裏を通るときに奥へ下がる分。1 行目でも舞台が床に収まる深さ
const LEG_SECONDS = 8;
const TALK_SECONDS = 3;

// 区間番号は時刻だけで決める。時計のずれた端末では、区間の境目だけが食い違う。
export function roundAt(now) {
  const ms = ROUND_SECONDS * 1000;
  return { round: Math.floor(now / ms), elapsed: (now % ms) / 1000 };
}

const inRow = (boxes, i, j) => boxes[j] !== undefined && boxes[j].y === boxes[i].y;

// 散歩で立ち寄る場所。席と席の間・端数の行の両脇と、散歩している子の席 (本人は留守)。隣り合う順に並べる。
function stops(boxes, walkers) {
  const list = [];
  let margin = 0; // その行の左の余白。行は中央に寄せてあるので、右も同じ
  for (const [i, { x, w, foot, scale }] of boxes.entries()) {
    const add = at => list.push({ x: at, y: foot.y });
    const first = !inRow(boxes, i, i - 1), last = !inRow(boxes, i, i + 1);
    if (first) margin = x;
    const aside = margin >= 2 * HALF * scale;
    if (!first) add(x);
    else if (aside) add(margin / 2);
    if (walkers.has(i)) {
      add(foot.x);
      add(foot.x + FRONT * scale);
    }
    if (last && aside) add(x + w + margin / 2);
  }
  return list;
}

// 追いかけっこの道: 机の手前を右へ、裏を左へ回る。2 匹の席が隣なら両方のまわりを使う。
function track(boxes, host, guest) {
  const near = inRow(boxes, host, guest) && Math.abs(host - guest) === 1;
  const from = near ? Math.min(host, guest) : host;
  const to = near ? Math.max(host, guest) : host;
  const { foot, scale } = boxes[host];
  const left = boxes[from].x + (inRow(boxes, from, from - 1) ? 0 : HALF * scale);
  const right = boxes[to].x + boxes[to].w - (inRow(boxes, to, to + 1) ? 0 : HALF * scale);
  const length = right - left;
  return {
    length,
    at(distance) {
      const d = length > 0 ? ((distance % (2 * length)) + 2 * length) % (2 * length) : 0;
      return d < length ? { x: left + d, y: foot.y } : { x: right - (d - length), y: foot.y - BEHIND * scale };
    },
  };
}

// order は席の順のマシン ID、boxes は seatLayout の結果、plan は activities の結果、elapsed は区間に入ってからの秒。
// 返すのは ID ごとの行き先 {x, y (床の中の足元), face (1 は右), speed, hop, mark, low, hold}。
export function roaming(order, boxes, plan, round, elapsed) {
  const index = new Map(order.map((id, i) => [id, i]));
  const walkers = order.filter(id => plan.get(id)?.action === "walk").sort();
  const places = stops(boxes, new Set(walkers.map(id => index.get(id))));
  const stride = places.length > 3 ? 3 : 1;
  const leg = draw("stroll:" + round) + Math.floor(elapsed / LEG_SECONDS) * stride;

  return new Map(order.map((id, i) => {
    const { action, partner } = plan.get(id) ?? { action: "away" };
    const { foot, scale } = boxes[i];
    const goal = (at, speed, extra) =>
      [id, { x: at.x, y: at.y, face: 1, speed: speed * scale, hop: 2, mark: null, low: false, hold: false, ...extra }];

    if (action === "walk") {
      // 全員が同じ数だけずれるので、立ち寄る場所は重ならない
      const n = walkers.indexOf(id);
      const at = places[(Math.floor(n * places.length / walkers.length) + leg) % places.length];
      return goal(at, STROLL, { face: Math.floor(elapsed / TALK_SECONDS + n) % 2 ? -1 : 1 });
    }
    if (action === "nap") return goal(foot, TROT, { mark: "nap", low: true });
    if (partner !== undefined && index.has(partner)) {
      // 区間ごとに、どちらの席で遊ぶかを入れ替える
      const host = [id, partner].sort()[round % 2];
      const mine = host === id;
      const home = boxes[index.get(host)];
      if (action === "chat") {
        const at = mine ? home.foot : { x: home.foot.x + FRONT * scale, y: home.foot.y };
        const talking = (Math.floor(elapsed / TALK_SECONDS) % 2 === 0) === mine;
        return goal(at, TROT, { face: mine ? 1 : -1, mark: talking ? "chat" : null });
      }
      const path = track(boxes, index.get(host), index.get(mine ? partner : id));
      const gap = mine ? 0 : Math.min(45 * scale, path.length * 0.7);
      return goal(path.at(elapsed * TROT * scale - gap), RUN, { hop: 3, mark: mine ? "run" : "chase" });
    }
    // 席にいる子と、切断した子。切断した子はいまいる場所から動かさない
    return goal(foot, RETURN, { hop: 3, hold: action === "away" });
  }));
}

// at は前回の advance の結果 (最初は席の足元 {x, y, face})。dt は前回からの秒、t は足踏みをそろえるための秒。
// 印と低い姿勢は着いてから出す。hop は足踏みで跳ねている高さ (絵のドット)。
export function advance(at, goal, dt, t) {
  if (goal.hold) return { x: at.x, y: at.y, face: at.face, low: at.low, hop: 0, mark: null, arrived: false };
  const dx = goal.x - at.x, dy = goal.y - at.y;
  const distance = Math.hypot(dx, dy);
  const reach = goal.speed * dt;
  const arrived = distance <= reach;
  const moved = arrived ? 1 : reach / distance;
  return {
    x: arrived ? goal.x : at.x + dx * moved,
    y: arrived ? goal.y : at.y + dy * moved,
    face: Math.abs(dx) > 0.5 ? Math.sign(dx) : arrived ? goal.face : at.face,
    hop: distance > 0.5 && Math.floor(t * 5) % 2 ? goal.hop : 0,
    mark: arrived ? goal.mark : null,
    low: arrived && goal.low,
    arrived,
  };
}
