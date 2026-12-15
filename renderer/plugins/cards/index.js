// 吹き出し (docs/design/character-pack.md の「ジョブの見せ方」)。実行中のジョブを 3 枚まで、超えた分は「ほか n 件」。
// 文字列はすべて textContent で描き、HTML として解釈しない。

import { fillLine, formatElapsed, LINE_FIELDS } from "../../runtime/view.js";
import { fallbackChain } from "../../runtime/vocab.js";

// lines が無いパックで使う既定の文言
export const DEFAULT_LINES = {
  working: "{actor} さんの {repo} を実行中",
  offline: "GitHub につながっていません",
  syncing: "設定を反映しています",
  error: "設定の反映に失敗しました (直前の設定で動いています)",
};

// 一覧を最後に読めてからこれだけ過ぎたら、「GitHub を n 分確認できていません」と出す。一覧は 60 秒ごとに読むので
// (docs/decisions/0022)、1 回読み損ねた程度では出さない
export const LIST_LATE_MS = 2 * 60 * 1000;

// エージェントにつながらないときの文言。状態の offline (ランナーが GitHub につながらない) とは別なので、パックの lines は使わない
export const DISCONNECTED_LINE = "pochi のエージェントにつながっていません";

const EVENT_LABELS = {
  push: "push", pull_request: "PR", workflow_dispatch: "手動", schedule: "定期", merge_group: "merge queue",
};

const RESULT = {
  success: ["✓ 成功", "ok"],
  failure: ["✗ 失敗", "ng"],
  cancelled: ["– 取り消し", "muted"],
  timed_out: ["✗ 時間切れ", "ng"],
  skipped: ["– スキップ", "muted"],
};

export default {
  id: "cards",
  async mount(el, ctx) {
    const lines = ctx.character?.json.lines ?? DEFAULT_LINES;
    const wrap = document.createElement("div");
    wrap.className = "cards";
    el.appendChild(wrap);
    let last = "";

    return {
      update(view) {
        const model = cardModel(view, lines);
        const sig = JSON.stringify(model);
        if (sig === last) return;
        last = sig;
        render(wrap, model);
      },
      destroy() {
        wrap.remove();
      },
    };
  },
};

// cardModel は描く内容だけを決める (DOM に触らない)。
export function cardModel(view, lines) {
  const first = view.cards.find((c) => c.phase === "running");
  const values = { count: view.jobs };
  if (first) Object.assign(values, { actor: first.actor, repo: first.repo, workflow: first.workflow });
  let line = null;
  // 文言はいまの状態から近い状態を辿って選ぶ (picking_up なら working の文言)
  const key = fallbackChain(view.state).find((s) => Object.hasOwn(lines, s));
  if (!view.connected) {
    line = DISCONNECTED_LINE;
  } else if (key) {
    const text = fillLine(lines[key], values);
    // 差し込めなかった欄が残る文言は出さない (ジョブの情報が無いときなど)
    const unresolved = LINE_FIELDS.some((f) => text.includes(`{${f}}`));
    if (!unresolved) line = text;
  }
  return {
    line,
    badge: view.jobs > 0 ? view.jobs : null,
    cards: view.cards.map((c) => ({
      key: c.key,
      title: c.workflow ? `${c.repo} / ${c.workflow}` : c.repo,
      job: c.job ?? "",
      who: [c.actor, EVENT_LABELS[c.event] ?? c.event, c.ref].filter(Boolean).join(" · "),
      right: c.phase === "running" ? formatElapsed(c.elapsed) : (RESULT[c.conclusion]?.[0] ?? "結果を確かめています"),
      tone: c.phase === "running" ? "run" : (RESULT[c.conclusion]?.[1] ?? "muted"),
    })),
    more: view.more,
    notes: runnerNotes(view),
  };
}

// runnerNotes は、一部のランナーが使えないことの注記 (#251)。キャラクターは 1 体のままなので、状態の文言とは別の行にする。
// 文言は固定で、パックの lines は使わない。どれも表示のためのもので、保守で止めてよいかの根拠にはしない。
export function runnerNotes(view) {
  const r = view.runners;
  if (!view.connected || !r || r.total === 0) return [];
  const notes = [];
  // 全台が未接続なら state が offline になり、状態の文言 (「GitHub につながっていません」) が同じことを言う
  if (r.offline > 0 && view.state !== "offline") notes.push(`${r.total} 枠中 ${r.offline} 枠が未接続`);
  if (r.unknown > 0) {
    const late = r.checkedAt === null ? null : view.now - r.checkedAt;
    if (late === null) {
      notes.push("ランナーの接続を確かめています");
    } else if (late >= LIST_LATE_MS) {
      notes.push(`GitHub を ${Math.floor(late / 60000)} 分確認できていません`);
    } else {
      // 一覧は読めているが載っていない (登録した直後)
      notes.push(`${r.total} 枠中 ${r.unknown} 枠の接続を確かめています`);
    }
  }
  return notes;
}

function render(wrap, model) {
  const children = [];
  if (model.line) children.push(node("div", "line", model.line));
  if (model.badge !== null) children.push(node("div", "badge", `${model.badge} 件実行中`));
  for (const text of model.notes) children.push(node("div", "note", text));
  for (const c of model.cards) {
    const card = node("div", `card ${c.tone}`);
    const head = node("div", "head");
    head.append(node("span", "title", c.title), node("span", "right", c.right));
    card.append(head);
    if (c.job) card.append(node("div", "job", c.job));
    if (c.who) card.append(node("div", "who", c.who));
    children.push(card);
  }
  if (model.more > 0) children.push(node("div", "more", `ほか ${model.more} 件`));
  wrap.replaceChildren(...children);
}

function node(tag, cls, text) {
  const e = document.createElement(tag);
  e.className = cls;
  if (text !== undefined) e.textContent = text;
  return e;
}
