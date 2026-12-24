// 仕事部屋の行動を選ぶ。位置と動きは roaming.js、描画は workroom.js が扱う。
// 同じ名簿・性格・区間番号からは、途中参加しても同じ組が得られるようにする。
const traits = {
  playful: { social: 75, walk: 80 },
  quiet:   { social: 25, walk: 20 },
  curious: { social: 50, walk: 65 },
};
// display.json の personality に書ける性格。足すときは schema/display/v1/ と internal/displaypack も直す。
export const PERSONALITIES = Object.keys(traits);
// 指定の無いときに ID で割り当てる性格。種類を足しても既にある Mac の性格が変わらないよう、この 3 つと並びは変えない (ADR-0071)。
const defaults = ["playful", "quiet", "curious"];

// 端末ごとの乱数や表示名を使わず、ID と用途ごとに安定した値を取る。
export function draw(key) {
  let value = 2166136261;
  for (let i = 0; i < key.length; i++) {
    value = Math.imul(value ^ key.charCodeAt(i), 16777619);
  }
  return value >>> 0;
}

export function personality(id, override) {
  if (PERSONALITIES.includes(override)) return override;
  return defaults[draw(id) % defaults.length];
}

// seats は seatView の列。round は全員で共通の区間番号。
// 区間の途中でもジョブや接続状態が変われば同じ round で再計算する。
export function activities(seats, round, overrides = new Map()) {
  const plan = new Map();
  const social = [];
  for (const { id, connected, state, jobs } of seats) {
    if (!connected || state === "offline") {
      plan.set(id, { action: "away" });
      continue;
    }
    // 別のジョブの成功が表示されている間も、残りの仕事を優先する。
    if (jobs !== 0 || state !== "idle") {
      plan.set(id, { action: "desk" });
      continue;
    }
    const trait = traits[personality(id, overrides.get(id))];
    const key = id + ":" + round;
    const walk = draw(key + ":walk") % 100 < trait.walk;
    plan.set(id, { action: walk ? "walk" : "nap" });
    if (draw(key + ":social") % 100 < trait.social) {
      social.push({ id, order: draw(key + ":order") });
    }
  }

  // 希望者を区間ごとに並べて 2 匹ずつ組む。余った 1 匹は元の行動を続ける。
  social.sort((a, b) => a.order - b.order || (a.id < b.id ? -1 : a.id > b.id ? 1 : 0));
  for (let i = 1; i < social.length; i += 2) {
    const a = social[i - 1].id, b = social[i].id;
    const action = draw(a + ":" + b + ":" + round) % 2 ? "chase" : "chat";
    plan.set(a, { action, partner: b });
    plan.set(b, { action, partner: a });
  }
  return plan;
}
