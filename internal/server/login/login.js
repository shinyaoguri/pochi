// 閲覧のトークンを Cookie に替えて、表示へ進む (docs/decisions/0033)。
// トークンはリンクの `#` のあとに付いてくる。アドレス欄からはすぐに消し、どこにも保存しない。

const form = document.getElementById("form");
const input = document.getElementById("token");
const message = document.getElementById("message");

function ask(text) {
  message.textContent = text;
  form.hidden = false;
  input.focus();
}

async function login(token) {
  message.textContent = "つないでいます…";
  let res;
  try {
    res = await fetch("/login", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ token: token.trim().toUpperCase() }),
    });
  } catch {
    ask("pochi につながりません。Mac と同じネットワークにいるか確かめて、もう一度開いてください。");
    return;
  }
  if (res.ok) {
    location.replace("/");
    return;
  }
  ask(res.status === 401 ? "トークンが違います。作り直されていないか確かめてください。" : `開けませんでした (HTTP ${res.status})。`);
}

async function start() {
  const token = location.hash.slice(1);
  if (token) {
    history.replaceState(null, "", "/login");
    await login(token);
    return;
  }
  // ほかのサイトのリンクから開くと、最初のリクエストには Cookie が付かない (SameSite=Strict)。
  // このページからなら付くので、すでに開ける端末はそのまま進める
  const res = await fetch("/v1/state", { method: "HEAD" }).catch(() => null);
  if (res?.ok) {
    location.replace("/");
    return;
  }
  ask("見るには閲覧のトークンが要ります。トークンが作り直されたときは、新しいものを入れてください。");
}

form.addEventListener("submit", (ev) => {
  ev.preventDefault();
  login(input.value);
});
// このページを開いたまま、別のリンクを貼ったとき
window.addEventListener("hashchange", () => {
  if (location.hash.length > 1) start();
});
start();
