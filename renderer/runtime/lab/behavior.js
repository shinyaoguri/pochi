import { draw, personality } from "../activities.js";
import { clips } from "./clips.js";

const durations = new Map(
  Object.entries(clips).map(([key, frames]) => [key, frames.reduce((sum, [, ms]) => sum + ms, 0)]),
);

export function stepFrame(clip, time) {
  let t = time % durations.get(clip);
  for (const [slot, ms, height = 0] of clips[clip]) {
    if (t < ms) {
      const u = t / ms;
      return { slot, lift: (height * 4 * u * (1 - u)) / 270 };
    }
    t -= ms;
  }
  return { slot: clips[clip][0][0], lift: 0 };
}

// 足元が通れる道。机と椅子の外周に、ソファと自分の席への枝を足す。
const points = {
  exit: [22, 126],
  friend: [151, 157],
  door: [38, 155],
  tv: [38, 56],
  window: [145, 56],
  corner: [269, 56],
  side: [269, 100],
  sofa: [298, 101],
  right: [264, 157],
  chair: [192, 157],
  center: [114, 157],
  seat: [192, 106],
  desk: [211, 106],
  bed1: [22, 103],
  bed2: [22, 80],
};
const paths = [
  "door tv window corner side right chair friend center door",
  "door exit",
  "side sofa",
  "chair seat desk",
  "door bed1 tv bed2",
];
// 来訪者用の小さな居場所を、上と下の通路から8か所ずつ取る。
for (let i = 0; i < 16; i++) {
  const x = 53 + (i % 8) * 28;
  points["place" + i] = [x, i < 8 ? 56 : 158];
  const anchors = i < 8 ? ["tv", "window", "corner"] : ["door", "center", "chair", "right"];
  const base = anchors.reduce((a, b) => (Math.abs(points[a][0] - x) < Math.abs(points[b][0] - x) ? a : b));
  paths.push(base + " place" + i);
}
const roads = Object.fromEntries(Object.keys(points).map((key) => [key, []]));
for (const path of paths) {
  const keys = path.split(" ");
  keys.slice(1).forEach((b, i) => {
    roads[keys[i]].push(b);
    roads[b].push(keys[i]);
  });
}

function route(from, to) {
  const paths = [[from]];
  const seen = new Set([from]);
  for (const path of paths) {
    const last = path.at(-1);
    if (last === to) return path.slice(1);
    for (const next of roads[last]) {
      if (!seen.has(next)) paths.push([...path, next]);
      seen.add(next);
    }
  }
}

const results = { success: "yay", failure: "oops", cancelled: "cancelled" };
const rests = {
  tv: ["tilt", "wag"],
  window: ["tilt", "stretch"],
  center: ["hop", "wag"],
  door: ["wag", "down"],
  right: ["stretch", "tilt"],
  sofa: ["yawn", "sleep", "stretch"],
};
// 部屋が育つと増える居場所 (furniture.js の id)
const grown = { bed1: ["yawn", "sleep"], bed2: ["yawn", "sleep"] };

export function createPup(id, initial = "door") {
  let trait, spots;
  let node = initial,
    [x, y] = points[node],
    face = 1;
  let path = [],
    idleFor = 0,
    stay = 0,
    turn = 0,
    visit = "",
    lastState;
  let greeted = 0;
  let elapsed = 0,
    clip = "",
    time = 0,
    program = [];
  function pose(next, dt, speed = 1) {
    if (clip !== next) {
      clip = next;
      time = 0;
    }
    time += dt * 1000 * speed;
    return { x, y, face, clip, time, node, atDesk: node === "desk" && !path.length };
  }
  function go(dest) {
    // 途中で目的地が変わったら、現在の辺のどちらかの端を経由する。
    const next = route(node, dest);
    if (path.length && next[0] !== path[0]) next.unshift(node);
    path = next;
  }
  function stroll() {
    const options = [...Object.keys(rests), ...spots].filter((key) => key !== visit && key !== node);
    if (trait === "curious") options.push("window");
    if (trait === "playful") options.push("center");
    const pool = options.filter((key) => key !== visit && key !== node && (key !== "sofa" || idleFor > 15));
    const seed = draw(id + ":" + turn++);
    visit = idleFor > (trait === "quiet" ? 25 : 47) && visit !== "sofa" ? "sofa" : pool[seed % pool.length];
    if (turn % 5 === 1 && node !== "window" && visit !== "sofa") visit = "window";
    program = [...(rests[visit] ?? grown[visit])];
    go(visit);
  }
  // override は性格の指定。途中で変わっても、いる場所と向かう先はそのまま続ける。
  // beds は休みに行ける犬用ベッド。
  // look は触れた人のいる側 (1 は右)。応える間は時間を止め、終わったら続きから過ごす
  return (view, dt, social = null, override, look, beds = []) => {
    spots = beds;
    trait = personality(id, override);
    const state = view.connected ? view.state : "offline";
    const busy = view.jobs > 0 || state === "working" || state === "picking_up";
    if (state !== lastState) {
      elapsed = 0;
      lastState = state;
    }
    elapsed += dt;
    if (state !== "idle" || busy) {
      idleFor = 0;
      stay = 0;
      program = [];
    }
    if (state === "offline") return pose("down", dt);
    if (state === "syncing" && !busy) return pose("tilt", dt);
    if (state === "error" && !busy) return pose("oops", dt);
    if (results[state] && (!busy || elapsed < 2.35)) return pose(results[state], dt);
    if (state === "picking_up" && elapsed < 0.67) return pose("picking_up", dt);
    if (look && !busy) {
      greeted += dt * 1000;
      return { x, y, face: look, clip: "wag", time: greeted, node, atDesk: node === "desk" && !path.length, greeting: true };
    }
    greeted = 0;
    if (busy) {
      if ((path.at(-1) ?? node) !== "desk") go("desk");
    } else if (social) {
      if ((path.at(-1) ?? node) !== social.dest) go(social.dest);
      program = [];
      stay = 0;
    } else {
      idleFor += dt;
      stay -= dt;
      if (!path.length && stay <= 0 && !program.length) stroll();
    }
    if (path.length) {
      const [tx, ty] = points[path[0]];
      const dx = tx - x,
        dy = ty - y,
        distance = Math.hypot(dx, dy);
      const fast = busy || social?.run || (trait === "playful" && turn % 3 === 0);
      const speed = busy ? 165 : fast ? 92 : trait === "quiet" ? 36 : 46;
      const step = Math.min(1, (speed * dt) / (distance || 1));
      x += dx * step;
      y += dy * step;
      if (dx) face = Math.sign(dx);
      if (step === 1 || !distance) node = path.shift();
      if (path.length) return pose(fast ? "run" : "walk", dt);
    }
    if (busy) {
      face = 1;
      return pose(
        view.jobs > 1 ? "parallel" : "type",
        dt,
        Math.min(1.6, 1 + 0.18 * Math.max(0, view.jobs - 2)),
      );
    }
    if (social) {
      face = social.face;
      return pose(social.clip, dt);
    }
    if (stay <= 0 && program.length) {
      const next = program.shift();
      if (next === "sleep") idleFor = 0;
      stay = (durations.get(next) / 1000) * (next === "sleep" ? 3 : 1);
      return pose(next, dt);
    }
    return pose(clip || "wag", dt);
  };
}

export function sheets(view) {
  return view.running?.map((job) => job.actor || "…") ?? [];
}

export function caption(view) {
  if (!view.connected) return "つながらないよ…";
  const lines = { syncing: "準備中だよ", offline: "ランナーがお休み中だよ", error: "設定を確認してね" };
  if (lines[view.state]) return lines[view.state];
  const matches = view.finished?.filter(
    (j) => (j.conclusion === "timed_out" ? "failure" : j.conclusion) === view.state,
  );
  const actor = view.state === "picking_up" ? view.running?.at(-1)?.actor : matches?.[0]?.actor;
  const who = actor ? actor.slice(0, 24) + "さん" : "";
  const replies = {
    picking_up: "まかせて！",
    success: "できたよ！",
    failure: "失敗しちゃった…",
    cancelled: "中止だね",
  };
  if (replies[view.state]) return (who ? who + "、" : "") + replies[view.state];
  if (!view.jobs && view.runners?.unknown) return "ランナーを確認中…";
  return "";
}
