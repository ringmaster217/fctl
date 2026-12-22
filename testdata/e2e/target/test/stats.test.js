import { test } from "node:test";
import assert from "node:assert/strict";

import { mean, sum } from "../src/stats.js";

test("sum adds every number", () => {
  assert.equal(sum([1, 2, 3, 4]), 10);
  assert.equal(sum([]), 0);
});

test("mean averages the numbers", () => {
  assert.equal(mean([2, 4, 6]), 4);
  assert.equal(mean([5]), 5);
});
