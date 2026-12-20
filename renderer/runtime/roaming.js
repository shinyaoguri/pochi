// 仕事部屋の間取りと、そこでの行動 (activities.js) の位置・向き・印を決める。DOM も時計も持たない (ADR-0071)。
// 机は部屋の持ち主の 1 つだけで、仲間は戸口から遊びに来る。
// roaming が「いま、どこで何をしているはずか」を決め、advance がいまの位置からそこへ 1 回分だけ進める。
// 行動が途中で変わっても位置は飛ばず、その場から歩き出す。
import { draw } from "./activities.js";

export const ROUND_SECONDS = 60;

// キャラクターの舞台の大きさと足元。長さの単位は絵の 1 ドットで、scale 倍すると画面の px になる
export const ACTOR = { width: 72, height: 68, x: 36, y: 63 };
// 机の絵。足元から見た左端と幅
export const DESK = { left: 26, width: 96 };

const GUEST = 0.78;  // 仲間の大きさ (持ち主を 1 として)
const CELL = 58;     // 居場所 1 つの幅
const BODY = 48;     // 並んで話す 2 匹の間隔
const BEHIND = 5;    // 追いかけっこの帰り道が奥へ下がる分
const STROLL = 36;   // 速さ (毎秒)
const TROT = 60;
const RUN = 90;      // 追いかけっこの目標 (毎秒 TROT) に追いつける速さ
const RETURN = 190;
const LEG_SECONDS = 8;
const TALK_SECONDS = 3;

const clamp = (v, low, high) => Math.max(low, Math.min(high, v));

// 区間番号は時刻だけで決める。時計のずれた端末では、区間の境目だけが食い違う。
export function roundAt(now) {
  const ms = ROUND_SECONDS * 1000;
  return { round: Math.floor(now / ms), elapsed: (now % ms) / 1000 };
}

// 部屋の間取り。座標は部屋全体の px で、y は足元。places は立ち止まってよい場所、pairs はそのうち 2 匹で使う隣同士。
// 全員が同時に居られる数の場所が取れるまで、絵を縮める。
export function roomLayout(count, width, height) {
  const font = clamp(Math.min(width, height) / 55, 10, 20);
  let scale = Math.min(width / 175, height / 195);
  let room = plan(scale, font, width, height);
  while (scale > 0.2 && (room.places.length <= count || room.pairs.length < count >> 1)) {
    scale *= 0.97;
    room = plan(scale, font, width, height);
  }
  return room;
}

function plan(scale, font, width, height) {
  const guest = scale * GUEST;
  const wall = Math.round(height * 0.45);
  const label = 1.8 * font;
  const home = { x: width - (DESK.left + DESK.width + 6) * scale, y: wall + 24 * scale };
  const desk = { left: home.x + DESK.left * scale, foot: home.y };
  const door = { x: home.x, y: wall + 2 * scale };
  const top = wall + (BEHIND + 3) * guest;
  const bottom = height - 5 * guest - label;
  const rows = Math.max(1, 1 + Math.floor((bottom - top) / (62 * guest + label)));
  const places = [], pairs = [];
  for (let row = 0; row < rows; row++) {
    const y = rows > 1 ? top + (bottom - top) * row / (rows - 1) : top;
    // 机と持ち主の名札に頭がかかる行では、机の左だけを使う
    const w = y - ACTOR.y * guest >= home.y + label ? width : home.x - 30 * scale;
    const n = guest > 0 ? Math.max(0, Math.floor(w / (CELL * guest))) : 0;
    const slack = n ? w / n - CELL * guest : 0;
    for (let i = 0; i < n; i++) {
      // 格子に見えないよう、余った幅の中でずらす
      const shift = (draw(row + ":" + i + ":shift") % 100 / 100 - 0.5) * slack * 0.8;
      places.push({ x: (i + 0.5) * w / n + shift, y, row });
      if (i % 2) pairs.push([places.length - 2, places.length - 1]);
    }
  }
  return { width, height, wall, font, scale, guest, home, desk, door, places, pairs };
}

// 立ち止まる場所の割り当て。区間ごとに変わり、1 匹抜けてもほかの子はなるべく動かない。
function assign(ids, owner, room, actions, round) {
  const { places, pairs } = room;
  const free = new Set(places.keys());
  const spots = new Map(), tracks = new Map();
  const best = (key, list) => list.reduce((a, b) => a && draw(a + key) <= draw(b + key) ? a : b, undefined);
  const action = id => actions.get(id)?.action;

  const leaders = ids.filter(id => {
    const { partner } = actions.get(id) ?? {};
    return partner !== undefined && ids.includes(partner) && id < partner;
  });
  for (const id of leaders) {
    const slot = best(":" + id + ":" + round, pairs.filter(([a, b]) => free.has(a) && free.has(b)));
    if (!slot) continue;
    slot.forEach(i => free.delete(i));
    spots.set(id, slot);
  }
  for (const id of ids) {
    if (id === owner || !["nap", "desk"].includes(action(id))) continue;
    const i = best(":" + id + ":" + round, [...free].map(String));
    free.delete(Number(i));
    spots.set(id, places[i]);
  }
  // 追いかけっこは、散歩の場所を残したうえで、空いている隣まで広げて走る
  let spare = free.size - ids.filter(id => action(id) === "walk").length - 1;
  for (const id of leaders) {
    if (action(id) !== "chase" || !spots.has(id)) continue;
    let [from, to] = spots.get(id);
    const open = i => spare > 0 && free.has(i) && places[i].row === places[from].row;
    const take = i => { free.delete(i); spare--; return i; };
    while (open(to + 1)) to = take(to + 1);
    while (open(from - 1)) from = take(from - 1);
    tracks.set(id, [places[from], places[to]]);
  }
  return { spots, tracks, rest: [...free].sort((a, b) => a - b).map(i => places[i]) };
}

// 追いかけっこの道: 手前を右へ、少し奥を左へ戻る
function along([from, to], guest, distance) {
  const length = to.x - from.x;
  const d = length > 0 ? ((distance % (2 * length)) + 2 * length) % (2 * length) : 0;
  return d < length ? { x: from.x + d, y: from.y } : { x: to.x - (d - length), y: from.y - BEHIND * guest };
}

// views は seatView の列、owner は部屋の持ち主の ID、actions は activities の結果、elapsed は区間に入ってからの秒。
// 返すのは ID ごとの行き先 {x, y (足元), face (1 は右), speed, hop, mark, low, out (戸口から帰る), hold (動かない)}。
export function roaming(views, owner, room, actions, round, elapsed) {
  // 遊びに来ている仲間。仕事が無ければ、終わった直後の喜びや設定の失敗も部屋の中で見せる
  const here = new Set(views.filter(v => v.id === owner || v.connected && v.state !== "offline" && v.jobs === 0).map(v => v.id));
  const ids = [...here].sort();
  const { spots, tracks, rest } = assign(ids, owner, room, actions, round);
  const walkers = ids.filter(id => actions.get(id)?.action === "walk");
  const stride = rest.length > 3 ? 3 : 1;
  const leg = draw("stroll:" + round) + Math.floor(elapsed / LEG_SECONDS) * stride;

  return new Map(views.map(({ id }) => {
    const scale = id === owner ? room.scale : room.guest;
    const goal = (at, speed, extra) => [id, {
      x: at.x, y: at.y, face: 1, speed: speed * scale, hop: 2, mark: null, low: false, out: false, hold: false, ...extra,
    }];
    // 舞台ごと画面に収める
    const inside = at => ({ x: clamp(at.x, ACTOR.x * scale, Math.max(ACTOR.x * scale, room.width - ACTOR.x * scale)), y: at.y });
    if (!here.has(id)) return goal(room.door, RETURN, { hop: 3, out: true });

    const { action, partner } = actions.get(id) ?? { action: "away" };
    if (action === "walk") {
      // 全員が同じ数だけずれるので、立ち寄る場所は重ならない
      const n = walkers.indexOf(id);
      const at = rest[(Math.floor(n * rest.length / walkers.length) + leg) % rest.length] ?? room.home;
      return goal(inside(at), STROLL, { face: Math.floor(elapsed / TALK_SECONDS + n) % 2 ? -1 : 1 });
    }
    const leader = partner !== undefined && partner < id ? partner : id;
    const first = leader === id;
    if (action === "chat" && spots.has(leader)) {
      const [a, b] = spots.get(leader).map(i => room.places[i]);
      const larger = [id, partner].includes(owner) ? room.scale : room.guest;
      const half = BODY / 4 * (larger + room.guest);
      const edge = half + ACTOR.x * larger;
      const x = clamp((a.x + b.x) / 2, edge, Math.max(edge, room.width - edge));
      const talking = (Math.floor(elapsed / TALK_SECONDS) % 2 === 0) === first;
      return goal({ x: first ? x - half : x + half, y: a.y }, TROT, { face: first ? 1 : -1, mark: talking ? "chat" : null });
    }
    if (action === "chase" && tracks.has(leader)) {
      const track = tracks.get(leader);
      // 追う側と逃げる側は、区間ごとに入れ替える
      const runs = first === (round % 2 === 0);
      const gap = runs ? 0 : Math.min(BODY * room.guest, (track[1].x - track[0].x) * 0.7);
      const at = along(track, room.guest, elapsed * TROT * room.guest - gap);
      return goal(inside(at), RUN, { hop: 3, mark: runs ? "run" : "chase" });
    }
    const nap = action === "nap" ? { mark: "nap", low: true } : {};
    if (id !== owner) return goal(inside(spots.get(id) ?? room.door), TROT, nap);
    return action === "nap" ? goal(room.home, TROT, nap) : goal(room.home, RETURN, { hop: 3, hold: action === "away" });
  }));
}

// 机の裏を突き抜けずに、手前の角を回る
function around(at, goal, desk) {
  const { left, foot } = desk;
  if ((at.x - left) * (goal.x - left) >= 0) return goal;
  const y = at.y + (goal.y - at.y) * (left - at.x) / (goal.x - at.x);
  return y < foot ? { x: left, y: foot + 1 } : goal;
}

// at は前回の advance の結果 (最初は {x, y, face})。dt は前回からの秒、t は足踏みをそろえるための秒。
// 印と低い姿勢は着いてから出す。hop は足踏みで跳ねている高さ (絵のドット)。
export function advance(at, goal, dt, t, desk) {
  if (goal.hold) return { x: at.x, y: at.y, face: at.face, low: at.low, hop: 0, mark: null, arrived: false };
  const next = around(at, goal, desk);
  const dx = next.x - at.x, dy = next.y - at.y;
  const distance = Math.hypot(dx, dy);
  const reach = goal.speed * dt;
  const close = distance <= reach;
  const arrived = close && next === goal;
  const moved = close ? 1 : reach / distance;
  return {
    x: close ? next.x : at.x + dx * moved,
    y: close ? next.y : at.y + dy * moved,
    face: Math.abs(dx) > 0.5 ? Math.sign(dx) : arrived ? goal.face : at.face,
    hop: distance > 0.5 && Math.floor(t * 5) % 2 ? goal.hop : 0,
    mark: arrived ? goal.mark : null,
    low: arrived && goal.low,
    arrived,
  };
}
