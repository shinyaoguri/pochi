// LAN の待ち受けもループバックで試せる。ホスト名やポートだけでなく、
// ローカル専用の静的配信パス (ADR-0382) でログインと集計の扱いを分ける。
export function browserSource(page, fallback = "http://127.0.0.1:27624/") {
  const local = page.pathname.startsWith("/local/");
  const agent = new URL(page.searchParams.get("agent") ?? (local ? "/" : fallback), page);
  const login = !local && agent.origin === page.origin;
  const loopback = ["127.0.0.1", "localhost", "[::1]"].includes(agent.hostname);
  const stats = !login && loopback && agent.pathname === "/";
  // おやつは、閲覧のトークンで入ったページだけがあげられる。仲間の中継 (/peers/<ID>/) を読む枠にはボタンを出さない
  const treat = login && agent.pathname === "/";
  return { agent, stats, login, treat, focus: local || page.searchParams.get("focus") === "self" };
}

// おやつをあげる口を呼ぶ関数。あげられないページでは null。間隔が空いていない (429) のは誤りにしない
export function treatGiver({ treat, agent }) {
  if (!treat) return null;
  return async () => {
    const res = await fetch(new URL("v1/room/treat", agent), { method: "POST" });
    if (!res.ok && res.status !== 429) throw new Error("HTTP " + res.status);
  };
}
