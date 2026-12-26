import test from "node:test";
import assert from "node:assert/strict";
import { browserSource } from "../runtime/browser.js";

test("ローカルは任意のポートで自分の集計を読み、LAN はループバックで試しても認証する", () => {
  for (const host of ["127.0.0.1", "localhost", "[::1]"]) {
    const page = new URL(`http://${host}:4567/local/peers.html`);
    const local = browserSource(page);
    assert.equal(local.agent.href, page.origin + "/");
    assert.equal(local.stats, true);
    assert.equal(local.login, false);
    assert.equal(local.focus, true);
    const lan = browserSource(new URL("/index.html?agent=/", page));
    assert.equal(lan.stats, false);
    assert.equal(lan.login, true);
    assert.equal(lan.treat, true);
    assert.equal(local.treat, false, "この Mac の画面からはあげられない");
    assert.equal(browserSource(new URL("/index.html?agent=/peers/x/", page)).treat, false);
    assert.equal(lan.focus, false);
  }
});

test("開発用の明示的な読み先を尊重し、別マシンや仲間の集計は読まない", () => {
  const source = agent => browserSource(new URL("http://localhost:5173/index.html?agent=" + encodeURIComponent(agent)));
  assert.equal(source("http://127.0.0.1:27624/").stats, true);
  assert.equal(source("http://example.org/").stats, false);
  assert.equal(source("http://127.0.0.1:27624/peers/x/").stats, false);
  assert.equal(source("http://example.org/").login, false);
});
