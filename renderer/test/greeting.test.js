import { test } from "node:test";
import assert from "node:assert/strict";
import { createGreetings } from "../runtime/greeting.js";

const idle = { id: "a", connected: true, state: "idle", jobs: 0 };

test("休んでいる子だけが応え、休みでなくなったら後から続きを出さない", () => {
  for (const view of [{ jobs: 1 }, { state: "success" }, { connected: false }]) {
    const greetings = createGreetings();
    greetings.greet("a", -1);
    assert.equal(greetings.step(idle, 0.1), -1);
    assert.equal(greetings.step({ ...idle, id: "b" }, 0.1), undefined);
    assert.equal(greetings.step({ ...idle, ...view }, 0.1), undefined, JSON.stringify(view));
    assert.equal(greetings.step(idle, 0.1), undefined);
  }
});
