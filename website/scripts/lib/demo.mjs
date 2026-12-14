// デモ (public/renderer/ に写した renderer) の入口に足す CSP。
// 通信 (fetch・SSE) は同じオリジンだけに絞り、127.0.0.1 のエージェントにも GitHub API にも届かないようにする。

export const DEMO_CSP = [
  "default-src 'self'",
  "script-src 'self'",
  "style-src 'self' 'unsafe-inline'",
  "img-src 'self' data: blob:",
  "connect-src 'self'",
  "base-uri 'none'",
  "form-action 'none'",
].join("; ");

const META = `<meta http-equiv="Content-Security-Policy" content="${DEMO_CSP}">`;

// injectCSP は、index.html の <head> の先頭 (charset の直後) に CSP の meta を足す。既にあれば置き換える。
export function injectCSP(html) {
  const without = html.replace(/\s*<meta http-equiv="Content-Security-Policy"[^>]*>/i, "");
  const charset = /<meta charset="[^"]*">/i.exec(without);
  if (charset) {
    const at = charset.index + charset[0].length;
    return `${without.slice(0, at)}\n  ${META}${without.slice(at)}`;
  }
  const head = /<head[^>]*>/i.exec(without);
  if (!head) throw new Error("index.html に <head> がありません");
  const at = head.index + head[0].length;
  return `${without.slice(0, at)}\n  ${META}${without.slice(at)}`;
}

// demoCSP は、HTML に入っている CSP を返す (無ければ null)。
export function demoCSP(html) {
  return /<meta http-equiv="Content-Security-Policy" content="([^"]*)">/i.exec(html)?.[1] ?? null;
}
