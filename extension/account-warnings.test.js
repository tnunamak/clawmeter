"use strict";

const test = require("node:test");
const assert = require("node:assert/strict");
const fs = require("node:fs");
const vm = require("node:vm");
const { ACCOUNT_FRESH_SECONDS, accountWarnings } = require("./account-warnings.js");

const account = (source, name, age_seconds, live = true) => ({ source, name, age_seconds, live });
const dto = (...accounts) => ({ accounts });

test("fresh numbers do not show a warning, whether the source is live or not", () => {
  for (const source of ["api_credits", "resets", "openai"]) {
    const rows = accountWarnings(dto(
      account(source, "Organization A", 0),
      account(source, "Organization B", ACCOUNT_FRESH_SECONDS, false)
    )).rows;
    assert.deepEqual(rows, []);
  }
});

test("only accounts with old or missing numbers are named", () => {
  const result = accountWarnings(dto(
    account("resets", "Organization A", 301, false),
    account("api_credits", "Organization B", null),
    account("openai", "Organization C", 299)
  ));
  assert.deepEqual(result, { state: "ok", rows: [
    { kind: "old", source: "resets", name: "Organization A", text: "Organization A: numbers are old.", requiresAction: false },
    { kind: "missing", source: "api_credits", name: "Organization B", text: "Organization B: numbers are missing.", requiresAction: false },
  ] });
});

test("five minutes is fresh, and anything older is old", () => {
  for (const [age, old] of [[299.999, false], [300, false], [300.001, true]]) {
    const { rows } = accountWarnings(dto(account("openai", "Organization A", age)));
    assert.equal(rows.length > 0, old);
  }
});

test("old OpenAI numbers say when they were last seen, not that they are old", () => {
  const now = new Date(2026, 11, 31, 8, 1).getTime();
  const { rows } = accountWarnings(dto(account("openai", "Organization A", 37 * 60)), {}, now);
  assert.deepEqual(rows, [
    { kind: "old", source: "openai", name: "Organization A", text: "Organization A: last seen 7:24 AM. Open or reload OpenAI billing to refresh.", requiresAction: false },
  ]);
});

test("OpenAI last-seen time names the day when it is not today", () => {
  const now = new Date(2026, 11, 31, 8, 1).getTime();
  const { rows } = accountWarnings(dto(account("openai", "Organization A", 49 * 3600)), {}, now);
  assert.equal(rows[0].text, "Organization A: last seen Dec 29, 7:01 AM. Open or reload OpenAI billing to refresh.");
  const afternoon = new Date(2026, 11, 31, 14, 5).getTime();
  const morning = accountWarnings(dto(account("openai", "Organization A", 3 * 3600)), {}, afternoon);
  assert.equal(morning.rows[0].text, "Organization A: last seen 11:05 AM. Open or reload OpenAI billing to refresh.");
});

test("OpenAI last-seen time reads noon and midnight as 12, not 0", () => {
  const atNoon = accountWarnings(dto(account("openai", "Organization A", 2 * 3600 + 5 * 60)), {}, new Date(2026, 11, 31, 14, 5).getTime());
  assert.equal(atNoon.rows[0].text, "Organization A: last seen 12:00 PM. Open or reload OpenAI billing to refresh.");
  const atMidnight = accountWarnings(dto(account("openai", "Organization A", 2 * 3600)), {}, new Date(2026, 11, 31, 2, 0).getTime());
  assert.equal(atMidnight.rows[0].text, "Organization A: last seen 12:00 AM. Open or reload OpenAI billing to refresh.");
});

test("an OpenAI age too large to date keeps the plain wording", () => {
  const now = new Date(2026, 11, 31, 8, 1).getTime();
  const { rows } = accountWarnings(dto(account("openai", "Organization A", 1e300)), {}, now);
  assert.deepEqual(rows.map(row => row.text), ["Organization A: numbers are old."]);
});

test("old Claude and Console numbers keep the plain wording", () => {
  const now = new Date(2026, 11, 31, 8, 1).getTime();
  const { rows } = accountWarnings(dto(account("resets", "Organization A", 3600), account("api_credits", "Organization B", 3600)), {}, now);
  assert.deepEqual(rows.map(row => row.text), ["Organization A: numbers are old.", "Organization B: numbers are old."]);
});

test("successful empty account list is quiet, unavailable list is not", () => {
  assert.deepEqual(accountWarnings(dto()), { state: "ok", rows: [] });
  assert.equal(accountWarnings({ accounts: Array(1) }).state, "unavailable");
  for (const unavailable of [undefined, null, {}, { accounts: null }]) {
    assert.deepEqual(accountWarnings(unavailable), {
      state: "unavailable", message: "Couldn't check account numbers.", rows: [],
    });
  }
});

test("malformed rows do not falsely claim named accounts are missing", () => {
  for (const bad of [
    account("unknown", "Organization B", null),
    account("resets", " ", null),
    account("resets", "Organization B", -1),
    account("resets", "Organization B", NaN),
    account("resets", "Organization B", "301"),
    account("resets", "Organization B", null, "unknown"),
    { source: "openai", name: "Organization B", age_seconds: null },
    null,
  ]) {
    // A bad row invalidates the asserted inventory, not only that row.
    assert.equal(accountWarnings(dto(account("openai", "Organization A", null), bad)).state, "unavailable");
  }
});

test("known denied site access has a separate row only for an established source", () => {
  const result = accountWarnings(dto(
    account("api_credits", "Organization A", 0),
    account("api_credits", "Organization B", 300, false),
    account("resets", "Organization C", 400)
  ), { api_credits: "denied", resets: "unknown", openai: "denied" });
  assert.deepEqual(result.rows, [
    { kind: "old", source: "resets", name: "Organization C", text: "Organization C: numbers are old.", requiresAction: false },
    { kind: "site_access", source: "api_credits", text: "Claude Console: site access is unavailable.", requiresAction: true },
  ]);
  assert.deepEqual(accountWarnings(dto(), { resets: "denied" }).rows, []);
  assert.deepEqual(accountWarnings(undefined, { resets: "denied" }).rows, []);
});

test("non-explicit or inherited denial is not treated as a known access fact", () => {
  const known = dto(account("openai", "Organization A", 10, false));
  for (const access of [undefined, null, {}, { openai: false }, Object.create({ openai: "denied" })]) {
    assert.deepEqual(accountWarnings(known, access).rows, []);
  }
});

test("account warnings loads in a browser without CommonJS", () => {
  const context = vm.createContext({});
  const script = fs.readFileSync(require.resolve("./account-warnings.js"), "utf8");
  vm.runInContext(script, context);
  assert.equal(typeof context.accountWarnings, "function");
  assert.equal(context.accountWarnings({ accounts: [] }).state, "ok");
});
