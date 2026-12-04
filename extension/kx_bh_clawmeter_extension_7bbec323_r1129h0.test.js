"use strict";

const test = require("node:test");
const assert = require("node:assert/strict");
const { normalizeOpenAIBenefit } = require("./openai.js");

test("OpenAI benefit observation rejects years the desktop app cannot store", () => {
  assert.throws(() => normalizeOpenAIBenefit({ eligible: false }, 253402300800000), TypeError);
  assert.deepEqual(normalizeOpenAIBenefit({ eligible: false }, 1700000000000),
    { eligible: false, observed_at: "2023-11-14T22:13:20.000Z" });
});
