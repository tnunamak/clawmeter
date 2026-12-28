"use strict";

const test = require("node:test");
const assert = require("node:assert/strict");
const { readResets } = require("./resets.js");

const now = Date.parse("2026-01-01T00:00:00Z");

test("malformed reset replies follow the failed-request path", async (t) => {
  const replies = [
    ["string reply", "broken"],
    ["array reply", []],
    ["array with status property", Object.assign([], { status: 200, body: [] })],
    ["missing status", { body: [] }],
    ["string status", { status: "200", body: [] }],
    ["NaN status", { status: NaN, body: [] }],
    ["infinite status", { status: Infinity, body: [] }],
  ];
  for (const [name, reply] of replies) {
    await t.test(name, async () => {
      await assert.rejects(readResets(async () => reply, now), /Claude request failed/);
    });
  }
});

test("a genuine empty success and a genuine sign-in error retain their meaning", async () => {
  assert.deepEqual(await readResets(async () => ({ status: 200, body: [] }), now),
    { status: "ok", payloads: [], accounts: [], without: [] });
  assert.deepEqual(await readResets(async () => ({ status: 401 }), now),
    { status: "signed_out", payloads: [] });
});

test("a future cache timestamp uses the same renewal value as age zero", async () => {
  const next = new Date(now + 86400000).toISOString();
  for (const at of [now, now + 3600000]) {
    const cache = new Map([["synthetic-org", { at, next }]]);
    const requests = [];
    const got = await readResets(async url => {
      requests.push(url);
      if (url.endsWith("/api/organizations")) return { status: 200, body: [{ uuid: "synthetic-org", name: "Synthetic" }] };
      if (url.includes("/link-state")) assert.fail("fresh cached renewal must not be fetched again");
      return { status: 200, body: { cedar_ember: { eligible: false } } };
    }, now, async () => {}, new Set(), cache);
    assert.equal(got.status, "ok");
    assert.equal(got.payloads[0].next_credit_at, next);
    assert.equal(requests.length, 2);
  }
});
