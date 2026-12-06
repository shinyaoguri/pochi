import { test } from "node:test";
import assert from "node:assert/strict";
import { fallbackChain, pickState } from "../runtime/vocab.js";

test("fallbackChain は語彙の表どおりに近い状態を辿り、idle で終わる", () => {
  assert.deepEqual(fallbackChain("cancelled"), ["cancelled", "failure", "idle"]);
  assert.deepEqual(fallbackChain("error"), ["error", "offline", "idle"]);
  assert.deepEqual(fallbackChain("picking_up"), ["picking_up", "working", "idle"]);
  assert.deepEqual(fallbackChain("idle"), ["idle"]);
});

test("fallbackChain は知らない状態を idle として扱う", () => {
  assert.deepEqual(fallbackChain("dancing"), ["idle"]);
});

test("pickState は割り当てのある状態の中から近いものを選ぶ", () => {
  assert.equal(pickState(["idle", "failure"], "cancelled"), "failure");
  assert.equal(pickState(["idle", "working"], "picking_up"), "working");
  assert.equal(pickState(["idle"], "error"), "idle");
});

test("pickState は辿っても無ければ先頭、空なら null", () => {
  assert.equal(pickState(["working"], "idle"), "working");
  assert.equal(pickState([], "idle"), null);
});
