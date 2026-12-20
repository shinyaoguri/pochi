// LAN の待ち受けもループバックで試せる。ホスト名やポートだけでなく、
// ローカル専用の静的配信パス (ADR-0382) でログインと集計の扱いを分ける。
export function browserSource(page, fallback = "http://127.0.0.1:27624/") {
  const local = page.pathname.startsWith("/local/");
  const agent = new URL(page.searchParams.get("agent") ?? (local ? "/" : fallback), page);
  const login = !local && agent.origin === page.origin;
  const loopback = ["127.0.0.1", "localhost", "[::1]"].includes(agent.hostname);
  const stats = !login && loopback && agent.pathname === "/";
  return { agent, stats, login, focus: local || page.searchParams.get("focus") === "self" };
}
