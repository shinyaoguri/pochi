import { activities } from "../activities.js";
import { coats, dyer } from "./coat.js";
import { createPup, sheets, caption, stepFrame } from "./behavior.js";
import { bowl, eating, gather, treatButton } from "./treat.js";
import { furniture } from "./furniture.js";
import { createGreetings } from "../greeting.js";
import { history, monitor, laptop, pup, heart, inbox, note, talk } from "./art.js";

function image(name) {
  const img = new Image();
  img.src = new URL("../../builtin/lab/" + name + ".png", import.meta.url).href;
  return img.decode().then(() => img);
}

let assets;
export function loadLab() {
  return (assets ??= Promise.all([image("room"), image("pochi")]).catch((error) => {
    assets = null;
    throw error;
  }));
}

// 依頼者が残っている間は付箋を同じ位置に残す。3件以上は2枚ずつめくる。
export function notesFor(previous, names, now) {
  const offset = names.length > 2 ? (Math.floor(now / 3000) % Math.ceil(names.length / 2)) * 2 : 0;
  const left = names.slice(offset, offset + 2);
  const slots = previous.map((name) => {
    const index = left.indexOf(name);
    if (index < 0) return null;
    return left.splice(index, 1)[0];
  });
  return slots.map((name) => name ?? left.shift() ?? null);
}

// おしゃべりは隣同士、追いかけっこは時間差で同じ通路を走る。
// 昼寝の子は、beds (犬用ベッドの居場所) が空いていればそこで眠る。
export function visits(views, actions, now, beds = []) {
  const goals = new Map();
  const ids = views
    .filter((v) => v.connected && !v.jobs && v.state !== "offline")
    .map((v) => v.id)
    .sort();
  let cursor = 0;
  const slot = (n) => "place" + ((n + 2 * Math.floor(now / 60000)) % 16);
  for (const id of ids) {
    const { action, partner } = actions.get(id) ?? {};
    if (!partner || goals.has(id)) continue;
    for (const [i, who] of [id, partner].entries()) {
      const right = (now + i * 500) % 5600 < 2800;
      goals.set(
        who,
        action === "chase"
          ? { dest: right ? "right" : "door", face: right ? 1 : -1, run: true, clip: "hop" }
          : {
              dest: slot(cursor + i),
              face: i ? -1 : 1,
              clip: now % 4000 < 2000 === (i === 0) ? "wag" : "tilt",
            },
      );
    }
    cursor += 2;
  }
  const solo = ids.filter((id) => !goals.has(id));
  const free = [...beds];
  const walking = solo.filter((id) => actions.get(id)?.action !== "nap");
  for (const id of solo) {
    if (walking.includes(id)) continue;
    goals.set(id, { dest: free.shift() ?? slot(cursor++), face: 1, clip: "sleep" });
  }
  walking.forEach((id, i) =>
    goals.set(id, {
      dest: slot(cursor + ((i + Math.floor(now / 8000)) % (16 - cursor))),
      face: 1,
      clip: "tilt",
    }),
  );
  return goals;
}

// 同じ舞台を単独表示と共有の部屋で使う。仲間から受けるのは seatView の要約だけ。
// personalities はマシン ID ごとの性格の指定 (display.json の personality)。
// giveTreat を渡すと、おやつをあげるボタンを出す。
export function mountLab(root, [room, atlas], { giveTreat = null } = {}) {
  const canvas = root.ownerDocument.createElement("canvas");
  canvas.className = "lab";
  canvas.width = 1280;
  canvas.height = 720;
  const g = canvas.getContext("2d");
  g.scale(4, 4);
  root.appendChild(canvas);
  const button = giveTreat && treatButton(root.ownerDocument, giveTreat);
  if (button) root.appendChild(button.el);
  const record = history();
  const actors = new Map();
  const greetings = createGreetings();
  const dyed = dyer(atlas, root.ownerDocument);
  let roster, looks;
  let figures = []; // 最後に描いた子。奥から順
  canvas.addEventListener("click", (ev) => {
    const box = canvas.getBoundingClientRect();
    const x = ((ev.clientX - box.left) / box.width) * 320;
    const y = ((ev.clientY - box.top) / box.height) * 180;
    const hit = figures.findLast(({ pose: p, size }) => Math.abs(x - p.x) <= size / 2 && y <= p.y + 2 && y >= p.y - size);
    if (hit) greetings.greet(hit.id, x < hit.pose.x ? -1 : 1);
  });
  let owner = "";
  let machines = 1; // 切断している間も、育った部屋のまま
  let notes = [null, null],
    previous,
    accumulated = 0;
  return {
    destroy() {
      canvas.remove();
      button?.el.remove();
    },
    update(view, dt, views = [], personalities = new Map()) {
      accumulated += dt;
      if (previous && accumulated < 0.032) return;
      dt = accumulated;
      accumulated = 0;
      const { now, host } = view;
      owner = view.machine?.id ?? owner;
      machines = view.room ?? machines;
      const treatAt = view.treatAt ?? null;
      const treat = eating(treatAt, now);
      button?.update(view.connected, treatAt, now);
      const items = furniture(machines);
      const beds = items.map((item) => item.id).filter((id) => id.startsWith("bed")).sort();
      const self = { id: owner, state: view.state, jobs: view.jobs, connected: view.connected };
      const peers = views.filter((v) => v.id !== owner);
      const round = Math.floor(now / 60000);
      const actions = peers.length ? activities([self, ...peers], round, personalities) : new Map();
      const goals = treat ? gather([self, ...peers], treatAt, now) : peers.length ? visits([self, ...peers], actions, now, beds) : new Map();
      const ids = [owner, ...peers.map((p) => p.id)];
      if (roster !== ids.join("\n")) {
        roster = ids.join("\n");
        looks = coats(ids);
        dyed.keep(looks.values());
        previous = undefined;
      }
      figures = [];
      const away = [];
      for (const id of actors.keys()) {
        if (id !== owner && !peers.some((p) => p.id === id)) actors.delete(id);
      }
      for (const v of [self, ...peers]) {
        const own = v === self;
        const out = !own && (!v.connected || v.jobs || v.state === "offline");
        if (out) {
          away.push(v);
          if (!actors.has(v.id)) continue;
        }
        if (!actors.has(v.id)) actors.set(v.id, createPup(v.id, own ? (v.jobs ? "desk" : "door") : "exit"));
        const action = actions.get(v.id);
        const social = out
          ? { dest: "exit", run: true, face: -1, clip: "wag" }
          : own && !treat && !action?.partner
            ? null
            : goals.get(v.id);
        const pose = actors.get(v.id)(out ? { connected: true, jobs: 0, state: "idle" } : v, dt, social, personalities.get(v.id), greetings.step(v, dt),
          peers.length ? [] : beds); // 仲間が来ている間、ベッドは仲間に譲る
        if (out && pose.node === "exit") {
          actors.delete(v.id);
          continue;
        }
        const size = !own
          ? Math.min(22, 47 / Math.sqrt(peers.length))
          : pose.node === "sofa" || beds.includes(pose.node)
            ? 24
            : pose.atDesk
              ? 27
              : 30;
        figures.push({ id: v.id, pose, size, name: own ? "" : v.name, own });
      }
      const points = record(now, host);
      notes = notesFor(notes, sheets(view), now);
      const queue = view.queue ?? null;
      const text = caption(view);
      const body = figures[0].pose;
      const working =
        body.atDesk &&
        (!!view.jobs || ["working", "picking_up", "success", "failure", "cancelled"].includes(view.state));
      const blink = now % 1000 < 500;
      // 静止中はキャンバスを書き直さない。時間だけの変化はグラフと点滅に合わせる。
      const key = JSON.stringify([
        Math.floor(now / 1000),
        machines,
        treat && Math.floor((now - treatAt) / 1000),
        host?.cpu,
        host?.mem,
        working && blink,
        notes,
        queue,
        text,
        view.doctor?.warnings?.length,
        away.map((p) => [p.name, p.jobs]),
        figures.map(({ pose: p, name, size }) => [name, size, p.x, p.y, p.face, p.greeting, stepFrame(p.clip, p.time)]),
      ]);
      if (key === previous) return;
      previous = key;
      g.imageSmoothingEnabled = false;
      g.drawImage(room, 0, 0);
      for (const item of items) item.draw(g);
      monitor(g, points);
      inbox(g, queue, now);
      if (working) laptop(g, blink);
      notes.forEach((name, i) => note(g, i, name));
      for (const { id, pose, size, name } of figures.sort((a, b) => a.pose.y - b.pose.y)) {
        pup(g, dyed.sheet(looks.get(id)), pose, size);
        if (pose.greeting) heart(g, pose.x, pose.y - size * 1.15);
        if (name) {
          g.font = "bold 4px sans-serif";
          g.textAlign = "center";
          g.fillStyle = "#28243e";
          g.fillText(name, pose.x, pose.y + 5, 34);
        }
      }
      if (treat) bowl(g, treatAt, now);
      if (away.length) {
        const guest = away[Math.floor(now / 4000) % away.length];
        g.font = "bold 4.2px sans-serif";
        g.textAlign = "center";
        g.fillStyle = "#fff4cf";
        g.fillText(guest.name, 298, 143, 25);
        g.fillText(guest.jobs ? guest.jobs + "件" : "留守", 298, 157, 24);
      }
      if (view.doctor?.warnings?.length) {
        g.fillStyle = "#9f411d";
        g.font = "bold 6px sans-serif";
        g.textAlign = "left";
        g.fillText("! " + view.doctor.warnings.length, 14, 39);
      }
      if (text) {
        // 手前の通路では依頼箱を隠さないよう、台詞を少し下げる。
        const tail = body.y > 140 ? body.y - 25 : body.y - 39;
        talk(g, body.x, Math.max(24, tail), text);
      }
      canvas.dataset.action = body.clip;
      canvas.dataset.treat = String(treat);
      canvas.dataset.furniture = items.map((item) => item.id).join(" ");
      canvas.dataset.greeting = figures.filter((f) => f.pose.greeting).map((f) => f.id).join(" ");
      canvas.setAttribute(
        "aria-label",
        [text, ...notes.filter(Boolean), queue ? "待ち" + queue.length + "件" : "確認中"].join(" "),
      );
    },
  };
}
