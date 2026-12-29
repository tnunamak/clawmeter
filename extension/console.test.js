"use strict";

const test = require("node:test");
const assert = require("node:assert/strict");
const { readFileSync } = require("node:fs");
const { createHash } = require("node:crypto");
const { readConsole } = require("./console.js");

const now = Date.parse("2026-10-08T12:00:00Z");
const today = "2026-10-08";
const poolHash = id => createHash("sha256").update("clawmeter-api-pool\u0000" + id).digest("hex");
function fixture() {
  const calls = [];
  const data = {
    "/api/organizations": [{ uuid: "org-api", name: "Example", capabilities: ["api"] }],
    "/api/organizations/org-api/prepaid/credits": {
      amount: 19989, amount_without_scoped_credits: 100, currency: "usd",
      balance: { credits: { exponent: 2 } }, tranches: [],
      promo_tranches: [{ name: "API credit", granted_amount_minor_units: 20000,
        remaining_amount_minor_units: 19888, granted_at: "2026-10-01T00:00:00Z",
        expires_at: "2026-10-25T00:00:00Z" }],
    },
    "/api/organizations/org-api/current_spend": { amount: 11, resets_at: "2026-11-01T00:00:00Z" },
    "/api/console/organizations/org-api/workspaces": [{ id: "other" }],
    "/api/organizations/org-api/workspaces/default/usage_cost": {
      costs: { [today]: [{ total: 5 }] }, web_search_costs: { [today]: [{ total: 2 }] },
      code_execution_costs: { [today]: [{ total: 1 }] }, session_usage_costs: { [today]: [{ total: 1 }] },
      claude_code_savings: { [today]: [{ total: 9999 }] },
    },
    "/api/organizations/org-api/workspaces/other/usage_cost": { costs: { [today]: [{ total: 2.29645 }] } },
    "/api/quirky-lollipop/organizations/org-api/link-state": {
      status: "linked", link: { organization: { id: "org-plan" } }, plan: "max_20x", monthly_credit_usd_cents: 20000,
    },
  };
  const statuses = {};
  const getJSON = async url => {
    const parsed = new URL(url, "https://platform.claude.com");
    assert.equal(parsed.origin, "https://platform.claude.com");
    calls.push(parsed.pathname + parsed.search);
    if (!(parsed.pathname in data) && !(parsed.pathname in statuses)) throw new Error("Unexpected fixture request");
    return { status: statuses[parsed.pathname] || 200, body: structuredClone(data[parsed.pathname]) };
  };
  return { data, calls, statuses, getJSON };
}

test("healthy balance, all cost kinds, grants and plan link", async () => {
  const f = fixture(), cache = {};
  const { payloads } = await readConsole(f.getJSON, now, cache);
  assert.deepEqual(payloads, [{
    pool: poolHash("org-api"), observed_at: new Date(now).toISOString(), name: "Example", currency: "USD", balance: 19988,
    grants: [{ name: "API credit", granted: 20000, remaining: 19888,
      granted_at: "2026-10-01T00:00:00Z", expires_at: "2026-10-25T00:00:00Z" }],
    month_spend: 11, month_resets_at: "2026-11-01T00:00:00Z",
    daily: { [today]: 11.29645 },
    link: { organization: "org-plan", plan: "max_20x", monthly_credit: 20000 },
  }]);
  assert.equal(JSON.stringify(cache).includes("org-"), false);
  assert.ok(f.calls.filter(url => url.includes("usage_cost")).every(url =>
    url.includes("starting_on=2026-10-01&ending_before=2026-10-09")));
});

// The Console state of 2026-10-13: credits used up and $4.50 spent past them.
test("unpaid negative balance is sent, not rejected as a format change", async () => {
  const f = fixture(), cache = {};
  f.data["/api/organizations/org-api/prepaid/credits"] = { amount: -450, amount_without_scoped_credits: -450, currency: "USD",
    balance: { money: null, credits: { amount_minor: 0, exponent: 2 } }, balance_credits: 0, tranches: [], promo_tranches: [] };
  f.data["/api/organizations/org-api/current_spend"] = { amount: 20450, resets_at: "2026-11-01T00:00:00Z" };
  f.data["/api/organizations/org-api/workspaces/default/usage_cost"] = { costs: { [today]: [{ total: 20450 }] } };
  f.data["/api/organizations/org-api/workspaces/other/usage_cost"] = { costs: {} };
  const { payloads } = await readConsole(f.getJSON, now, cache);
  assert.equal(payloads.length, 1);
  assert.equal(payloads[0].balance, -450);
  assert.deepEqual(payloads[0].grants, []);
});

test("billing-forbidden org is skipped and another org is returned", async () => {
  for (const endpoint of ["prepaid/credits", "current_spend"]) {
    const f = fixture();
    f.data["/api/organizations"].unshift({ uuid: "forbidden", capabilities: ["api"] });
    f.statuses["/api/organizations/forbidden/" + endpoint] = 403;
    f.statuses["/api/organizations/forbidden/" + (endpoint === "current_spend" ? "prepaid/credits" : "current_spend")] = 200;
    const result = await readConsole(f.getJSON, now, {});
    assert.equal(result.payloads.length, 1);
    assert.equal(result.payloads[0].pool, poolHash("org-api"));
    assert.deepEqual(result.failures, []);
  }
});

test("organization authorization failures signal signed out", async () => {
  for (const status of [401, 403]) {
    const f = fixture();
    f.statuses["/api/organizations"] = status;
    assert.deepEqual(await readConsole(f.getJSON, now, {}), { status: "signed_out", payloads: [] });
  }
});

test("costs that never matched spend skip the pool; shape changes are rejected", async () => {
  const f = fixture();
  f.data["/api/organizations/org-api/current_spend"].amount = 100;
  // The pool is still listed: this session holds it even though its costs
  // do not match yet.
  await assert.rejects(readConsole(f.getJSON, now, {}), error => {
    assert.match(error.message, /daily costs do not match the spend yet/);
    assert.equal(error.listed.length, 1);
    return true;
  });
  for (const mutate of [
    f => { f.data["/api/organizations"] = {}; },
    f => { f.data["/api/organizations/org-api/workspaces/default/usage_cost"] = {}; },
    f => { f.data["/api/organizations/org-api/prepaid/credits"].promo_tranches = {}; },
    f => { f.data["/api/organizations/org-api/workspaces/default/usage_cost"].costs[today][0].total = "5"; },
  ]) {
    const f = fixture();
    mutate(f);
    await assert.rejects(readConsole(f.getJSON, now, {}), /changed format/);
  }
});

test("cache throttles costs but credits, spend and link are polled again", async () => {
  const f = fixture(), cache = {};
  await readConsole(f.getJSON, now, cache);
  const costCount = () => f.calls.filter(url => url.includes("usage_cost")).length;
  await readConsole(f.getJSON, now + 29 * 60000, cache);
  assert.equal(costCount(), 2);
  assert.equal(f.calls.filter(url => url.endsWith("link-state")).length, 2);
  assert.equal(f.calls.filter(url => url.endsWith("prepaid/credits")).length, 2);
  await readConsole(f.getJSON, now + 30 * 60000, cache);
  assert.equal(costCount(), 4);
  // Spend moves ahead of the cost report: the balance and spend stay
  // current, the last matching costs are kept, and costs are refetched once
  // per usageRetry until they match again.
  f.data["/api/organizations/org-api/current_spend"].amount = 1000;
  f.data["/api/organizations/org-api/prepaid/credits"].promo_tranches[0].remaining_amount_minor_units = 18900;
  f.data["/api/organizations/org-api/prepaid/credits"].amount = 19000;
  let { payloads } = await readConsole(f.getJSON, now + 31 * 60000, cache);
  assert.equal(payloads[0].month_spend, 1000);
  assert.equal(payloads[0].balance, 19000);
  assert.deepEqual(payloads[0].daily, { [today]: 11.29645 });
  assert.equal(costCount(), 4);
  await readConsole(f.getJSON, now + 34 * 60000, cache);
  assert.equal(costCount(), 4);
  await readConsole(f.getJSON, now + 35 * 60000, cache);
  assert.equal(costCount(), 6);
  f.data["/api/organizations/org-api/workspaces/other/usage_cost"].costs[today][0].total = 991;
  ({ payloads } = await readConsole(f.getJSON, now + 40 * 60000, cache));
  assert.equal(costCount(), 8);
  assert.deepEqual(payloads[0].daily, { [today]: 1000 });
});

test("recent restored entries with malformed costs never throttle or populate the next payload", async () => {
  const pool = poolHash("org-api");
  for (const daily of [undefined, [], { [today]: "11" }]) {
    const f = fixture(), cache = { [pool]: { at: now, reconciledAt: now, daily } };
    const { payloads } = await readConsole(f.getJSON, now + 1000, cache);
    assert.equal(f.calls.filter(url => url.includes("usage_cost")).length, 2);
    assert.deepEqual(payloads[0].daily, { [today]: 11.29645 });
    assert.equal(cache[pool].reconciledAt, now + 1000);
  }

  const f = fixture(), cache = { [pool]: { at: now, reconciledAt: now } };
  f.data["/api/organizations/org-api/current_spend"].amount = 1000;
  const posted = [];
  await assert.rejects(readConsole(f.getJSON, now + 1000, cache, value => posted.push(value)),
    /daily costs do not match the spend yet/);
  assert.deepEqual(posted, []);
  assert.equal(cache[pool], undefined);
});

test("month start includes the last seven days and month end includes every month day", async () => {
  for (const [date, start] of [["2026-10-01T12:00:00Z", "2026-09-25"], ["2026-10-31T12:00:00Z", "2026-10-01"]]) {
    const f = fixture();
    await readConsole(f.getJSON, Date.parse(date), {});
    assert.ok(f.calls.filter(url => url.includes("usage_cost")).every(url => url.includes("starting_on=" + start)));
  }
});

test("manifest key fixes the expected unpacked identity and minimal permissions", () => {
  const manifest = JSON.parse(readFileSync(require.resolve("./manifest.json"), "utf8"));
  const digest = createHash("sha256").update(Buffer.from(manifest.key, "base64")).digest("hex").slice(0, 32);
  assert.equal([...digest].map(c => String.fromCharCode(97 + parseInt(c, 16))).join(""), "hfpaojbfhfofabcaappnobhbfddeckjm");
  assert.deepEqual(manifest.permissions, ["alarms", "scripting", "storage"]);
  assert.deepEqual(manifest.host_permissions, ["https://claude.ai/*", "https://platform.claude.com/*", "http://127.0.0.1/*"]);
});

test("multiple billing orgs have separate cached reports", async () => {
  const f = fixture(), cache = {};
  f.data["/api/organizations"].push({ uuid: "second", name: "Second", capabilities: ["api"] });
  for (const [path, body] of Object.entries(f.data)) {
    if (path.includes("org-api")) f.data[path.replace("org-api", "second")] = structuredClone(body);
  }
  const first = await readConsole(f.getJSON, now, cache);
  assert.equal(first.payloads.length, 2);
  assert.deepEqual(Object.keys(cache).sort(), [poolHash("org-api"), poolHash("second")].sort());
  await readConsole(f.getJSON, now + 60000, cache);
  assert.equal(f.calls.filter(url => url.includes("usage_cost")).length, 4);
});

test("retained costs expire without moving reconciliation time", async () => {
  const f = fixture(), cache = {}, pool = poolHash("org-api");
  await readConsole(f.getJSON, now, cache);
  assert.equal(cache[pool].reconciledAt, now);
  f.data["/api/organizations/org-api/current_spend"].amount = 1000;
  assert.equal((await readConsole(f.getJSON, now + 59 * 60000, cache)).payloads.length, 1);
  assert.equal(cache[pool].at, now + 59 * 60000);
  assert.equal(cache[pool].reconciledAt, now);
  // Also enforce the bound on a throttled poll, without another report.
  await assert.rejects(readConsole(f.getJSON, now + 61 * 60000, cache), /daily costs do not match the spend yet/);
  await assert.rejects(readConsole(f.getJSON, now + 65 * 60000, cache), /daily costs do not match the spend yet/);
  assert.equal(cache[pool].reconciledAt, now);
  delete cache[pool].reconciledAt;
  await assert.rejects(readConsole(f.getJSON, now + 66 * 60000, cache), /daily costs do not match the spend yet/);
});

test("each org is timestamped at its requests and posted before the next org", async () => {
  const f = fixture(), posts = [];
  f.data["/api/organizations"].push({ uuid: "second", name: "Second", capabilities: ["api"] });
  for (const [path, body] of Object.entries(f.data)) {
    if (path.includes("org-api")) f.data[path.replace("org-api", "second")] = structuredClone(body);
  }
  let clock = now;
  const get = async url => {
    if (url.includes("/second/prepaid/credits")) {
      assert.equal(posts.length, 1);
      assert.equal(posts[0].observed_at, new Date(now).toISOString());
      clock += 60000; // The response latency must not become observation time.
    }
    return f.getJSON(url);
  };
  const result = await readConsole(get, () => clock, {}, async payload => {
    posts.push(payload);
    clock += 120000;
  });
  assert.equal(posts.length, 2);
  assert.equal(result.payloads[1].observed_at, new Date(now + 120000).toISOString());
});

test("a failing organization is reported and does not hide the others", async () => {
  const f = fixture();
  f.data["/api/organizations"].unshift({ uuid: "org-broken", name: "Broken", capabilities: ["api"] });
  f.statuses["/api/organizations/org-broken/prepaid/credits"] = 500;
  f.data["/api/organizations/org-broken/current_spend"] = { amount: 0, resets_at: "2026-11-01T00:00:00Z" };
  const posted = [];
  const result = await readConsole(f.getJSON, now, {}, async payload => posted.push(payload));
  assert.deepEqual(posted.map(payload => payload.name), ["Example"]);
  assert.deepEqual(result.failures, [{ pool: poolHash("org-broken"), name: "Broken", at: new Date(now).toISOString(), error: "Claude Console request failed", status: 500, part: "balance",
    amounts: undefined, currency: undefined }]);
});

test("a cost report that fails to load keeps the fresh balance on retained costs", async () => {
  const f = fixture(), cache = {};
  await readConsole(f.getJSON, now, cache);
  f.statuses["/api/organizations/org-api/workspaces/default/usage_cost"] = 500;
  f.data["/api/organizations/org-api/prepaid/credits"].amount = 19000;
  f.data["/api/organizations/org-api/prepaid/credits"].promo_tranches[0].remaining_amount_minor_units = 18900;
  const { payloads } = await readConsole(f.getJSON, now + 30 * 60000, cache);
  assert.equal(payloads[0].balance, 19000);
  assert.deepEqual(payloads[0].daily, { [today]: 11.29645 });
  // Past the retained age, there are no costs to show.
  await assert.rejects(readConsole(f.getJSON, now + 61 * 60000, {}), /request failed/);
  // It says what went wrong, also in the minutes until the next try.
  for (const minutes of [61, 62]) {
    await assert.rejects(readConsole(f.getJSON, now + minutes * 60000, cache), error => {
      assert.match(error.message, /request failed/);
      assert.deepEqual([error.status, error.part], [500, "daily costs"]);
      return true;
    });
  }
});

test("a caller reading several sessions shares the pools seen and keeps other sessions' cache", async () => {
  const f = fixture();
  const cache = { [poolHash("other-session")]: { at: now, reconciledAt: now, daily: {} } };
  const pools = { seen: new Set(), read: new Set() };
  await readConsole(f.getJSON, now, cache, async () => {}, pools);
  assert.deepEqual([...pools.read], [poolHash("org-api")]);
  assert.ok(cache[poolHash("other-session")]);
  // A pool already read in another session is skipped.
  const again = await readConsole(f.getJSON, now, cache, async () => {}, pools);
  assert.deepEqual(again.payloads, []);
});

test("a pool one session cannot read is read by the next", async () => {
  const forbidden = fixture(), healthy = fixture();
  forbidden.statuses["/api/organizations/org-api/prepaid/credits"] = 403;
  const pools = { seen: new Set(), read: new Set() }, cache = {}, posted = [];
  await readConsole(forbidden.getJSON, now, cache, async payload => posted.push(payload), pools);
  await readConsole(healthy.getJSON, now, cache, async payload => posted.push(payload), pools);
  assert.equal(posted.length, 1);
  assert.deepEqual([...pools.seen], [poolHash("org-api")]);
});

test("a session whose every organization fails still says which pools it lists", async () => {
  const f = fixture();
  f.statuses["/api/organizations/org-api/prepaid/credits"] = 500;
  await assert.rejects(readConsole(f.getJSON, now, {}), error => {
    assert.equal(error.listed.length, 1);
    return true;
  });
});

test("an organization whose costs do not match is named, not reported as missing", async () => {
  // Alone, it fails the read with a plain sentence instead of returning an
  // empty ok that the popup shows as "No API organizations."; nothing is
  // posted for it.
  const alone = fixture(), posted = [];
  alone.data["/api/organizations/org-api/current_spend"].amount = 1000;
  await assert.rejects(readConsole(alone.getJSON, now, {}, async payload => posted.push(payload)),
    /Example: the daily costs do not match the spend yet\. It will be tried again by itself\./);
  assert.deepEqual(posted, []);
  // Beside one that reads, it is a named failure and the other still posts.
  const f = fixture();
  f.data["/api/organizations"].unshift({ uuid: "org-lagging", name: "Lagging", capabilities: ["api"] });
  for (const [path, body] of Object.entries(f.data)) {
    if (path.includes("org-api")) f.data[path.replace("org-api", "org-lagging")] = structuredClone(body);
  }
  f.data["/api/organizations/org-lagging/current_spend"].amount = 1000;
  const result = await readConsole(f.getJSON, now, {}, async payload => posted.push(payload));
  assert.deepEqual(posted.map(payload => payload.name), ["Example"]);
  assert.deepEqual(result.failures, [{ pool: poolHash("org-lagging"), name: "Lagging", at: new Date(now).toISOString(), status: undefined, part: undefined,
    amounts: [11.29645, 1000], currency: "usd",
    error: "Lagging: the daily costs do not match the spend yet. It will be tried again by itself." }]);
});

test("an odd entry in the list of organizations does not hide the others", async () => {
  for (const [odd, name] of [[{ uuid: "org-odd", name: "Odd" }, "Odd"], [{ name: "Odd", capabilities: ["api"] }, "Odd"], [null, "Claude API"], ["text", "Claude API"]]) {
    const f = fixture(), posted = [];
    f.data["/api/organizations"].unshift(odd);
    const result = await readConsole(f.getJSON, now, {}, async payload => posted.push(payload.name));
    assert.deepEqual(posted, ["Example"]);
    assert.deepEqual(result.failures.map(({ name, error, part }) => [name, error, part]),
      [[name, "Claude Console credit data changed format", "organizations"]]);
  }
  // One that has no API access is passed over, whatever else it lacks.
  const f = fixture();
  f.data["/api/organizations"].unshift({ name: "Chat", capabilities: ["chat"] });
  assert.deepEqual((await readConsole(f.getJSON, now, {})).failures, []);
});

test("each reading of an organization is named when it fails", async () => {
  for (const [path, part] of [["organizations/org-api/prepaid/credits", "balance"], ["organizations/org-api/current_spend", "spend"],
    ["console/organizations/org-api/workspaces", "workspaces"], ["organizations/org-api/workspaces/other/usage_cost", "daily costs"]]) {
    const f = fixture();
    f.statuses["/api/" + path] = 404;
    await assert.rejects(readConsole(f.getJSON, now, {}), error => {
      assert.deepEqual([error.failures[0].status, error.failures[0].part], [404, part]);
      return true;
    });
  }
});

test("a balance whose parts do not add up gives both amounts", async () => {
  const f = fixture();
  f.data["/api/organizations/org-api/prepaid/credits"].amount = 30000;
  await assert.rejects(readConsole(f.getJSON, now, {}), error => {
    assert.match(error.message, /do not add up/);
    assert.deepEqual(error.failures[0].amounts, [19988, 30000]);
    return true;
  });
});

test("a malformed field is named without including its value", async () => {
  const path = "/api/organizations/org-api/prepaid/credits";
  const cases = [
    [c => { delete c.currency; }, "currency", "missing"],
    [c => { c.amount = "UNIQUE_FIELD_SECRET"; }, "amount", "text instead of a number"],
    [c => { c.amount_without_scoped_credits = 32.5; }, "amount_without_scoped_credits", "not a whole number"],
    [c => { c.currency = 123456789; }, "currency", "a number instead of text"],
    [c => { c.tranches = {}; }, "tranches", "a list expected"],
    [c => { delete c.promo_tranches[0].granted_at; }, "promo_tranches: granted_at", "missing"],
    [c => { c.promo_tranches[0].remaining_amount_minor_units = -987654321; }, "promo_tranches: remaining_amount_minor_units", "negative"],
    [c => { c.promo_tranches[0].remaining_amount_minor_units = 987654321; }, "promo_tranches: remaining_amount_minor_units", "larger than granted"],
    [c => { c.promo_tranches[0].expires_at = "UNIQUE_FIELD_SECRET"; }, "promo_tranches: expires_at", "not a date"],
    [c => { c.promo_tranches = Array(51).fill(c.promo_tranches[0]); }, "promo_tranches", "too many"],
    [c => { c.balance.credits.exponent = 3; }, "balance.credits: exponent", "unknown form"],
    [c => { c.balance.credits.exponent = "SECRET"; }, "balance.credits: exponent", "text instead of a number"],
  ];
  for (const [mutate, field, problem] of cases) {
    const f = fixture();
    mutate(f.data[path]);
    await assert.rejects(readConsole(f.getJSON, now, {}), error => {
      assert.equal(error.part, "balance"); assert.equal(error.field, field); assert.equal(error.problem, problem);
      assert.equal(error.failures[0].field, field); assert.equal(error.failures[0].problem, problem);
      assert.doesNotMatch(JSON.stringify({field:error.field, problem:error.problem}), /UNIQUE_FIELD_SECRET|123456789|987654321/);
      return true;
    });
  }
});

test("never-bought pools are named without a fabricated currency or reading", async () => {
  const path = "/api/organizations/org-api/prepaid/credits";
  for (const credits of [{amount:null, amount_without_scoped_credits:null, balance:{credits:null}}, {}, {amount:0, amount_without_scoped_credits:0, balance:{credits:{exponent:2,amount_minor:0}}, tranches:[], promo_tranches:[]}]) {
    const f = fixture(), writes = [];
    f.data[path] = credits;
    f.data["/api/organizations/org-api/current_spend"] = {amount:null, resets_at:null};
    const r = await readConsole(f.getJSON, now, {}, p => writes.push(p));
    assert.deepEqual(r.noCredits, [{pool:poolHash("org-api"), name:"Example"}]);
    assert.deepEqual(r.payloads, []); assert.deepEqual(r.failures, []); assert.deepEqual(writes, []);
  }
  const f = fixture();
  f.data[path].amount = null;
  f.data[path].amount_without_scoped_credits = null;
  await assert.rejects(readConsole(f.getJSON, now, {}), /changed format/);
});

test("spend, organizations, workspaces and cost refusals retain their fixed field", async () => {
  for (const [path, mutate, part, field, detail] of [
    ["/api/organizations", f => f.data["/api/organizations"] = {}, "organizations", "organizations", "missing"],
    ["/api/organizations/org-api/current_spend", f => f.amount = "SECRET", "spend", "amount", "text instead of a number"],
    ["/api/organizations/org-api/current_spend", f => f.resets_at = "SECRET", "spend", "resets_at", "not a date"],
    ["/api/console/organizations/org-api/workspaces", f => {f.data["/api/console/organizations/org-api/workspaces"] = {};}, "workspaces", "workspaces", "a list expected"],
    ["/api/organizations/org-api/workspaces/default/usage_cost", f => f.costs[today][0].total = 123456789 * -1, "daily costs", "costs: total", "negative"],
  ]) {
    const f = fixture();
    mutate(path === "/api/organizations" || path.endsWith("/workspaces") ? f : f.data[path]);
    await assert.rejects(readConsole(f.getJSON, now, {}), e => {
      assert.equal(e.part,part); assert.equal(e.field,field); assert.equal(e.problem,detail); return true;
    });
  }
});

test("one correctly read organization still posts beside a named format refusal", async () => {
  const f = fixture(), posted=[];
  f.data["/api/organizations"].push({uuid:"another",name:"Unreadable",capabilities:["api"]});
  f.data["/api/organizations/another/prepaid/credits"] = {amount:5,amount_without_scoped_credits:5};
  f.data["/api/organizations/another/current_spend"] = {amount:0,resets_at:"2026-11-01T00:00:00Z"};
  const result=await readConsole(f.getJSON,now,{},p=>posted.push(p));
  assert.equal(posted.length,1); assert.equal(posted[0].pool,poolHash("org-api"));
  assert.equal(result.failures.length,1); assert.equal(result.failures[0].field,"currency"); assert.equal(result.failures[0].problem,"missing");
});

test("used-up credits are still sent as a balance of 0, so that the old balance does not stay", async () => {
  const f = fixture(), writes = [];
  f.data["/api/organizations/org-api/prepaid/credits"] = {amount:0, amount_without_scoped_credits:0, currency:"USD", tranches:[], promo_tranches:[]};
  const r = await readConsole(f.getJSON, now, {}, p => writes.push(p));
  assert.equal(r.noCredits, undefined);
  assert.equal(r.payloads.length, 1);
  assert.equal(writes[0].balance, 0);
});

const creditsPath = "/api/organizations/org-api/prepaid/credits";
const spendPath = "/api/organizations/org-api/current_spend";
const noBalance = { amount: null, amount_without_scoped_credits: null, currency: null, balance: { credits: null } };

test("an organization without credits is reported as its pool and time only", async () => {
  const f = fixture(), reports = [];
  f.data[creditsPath] = noBalance;
  f.data[spendPath] = { amount: null, resets_at: null };
  await readConsole(f.getJSON, now, {}, undefined, null, report => reports.push(report));
  assert.deepEqual(reports, [{ pool: poolHash("org-api"), observed_at: new Date(now).toISOString() }]);
});

test("spend without a balance is refused and named, never dropped as no credits", async () => {
  const f = fixture(), reports = [];
  f.data[creditsPath] = noBalance;
  f.data[spendPath] = { amount: 500, resets_at: "2026-11-01T00:00:00Z" };
  await assert.rejects(readConsole(f.getJSON, now, {}, undefined, null, report => reports.push(report)), error => {
    assert.deepEqual([error.part, error.field, error.problem], ["spend", "amount", "unknown form"]);
    return true;
  });
  assert.deepEqual(reports, []);
});

test("a currency without amounts is refused, not taken as no credits", async () => {
  const f = fixture(), reports = [];
  f.data[creditsPath] = { ...noBalance, currency: "USD" };
  f.data[spendPath] = { amount: null, resets_at: null };
  await assert.rejects(readConsole(f.getJSON, now, {}, undefined, null, report => reports.push(report)), error => {
    assert.deepEqual([error.part, error.field, error.problem], ["balance", "amount", "null"]);
    return true;
  });
  assert.deepEqual(reports, []);
});

test("the named field is the wrong one: balance before spend, each grant list by its name", async () => {
  for (const [mutate, expected] of [
    [f => { f.data[creditsPath].amount = "x"; f.data[spendPath].amount = "x"; }, ["balance", "amount"]],
    [f => { f.data[creditsPath].promo_tranches = Array(51).fill(f.data[creditsPath].promo_tranches[0]); }, ["balance", "promo_tranches"]],
  ]) {
    const f = fixture();
    mutate(f);
    await assert.rejects(readConsole(f.getJSON, now, {}), error => {
      assert.deepEqual([error.part, error.field], expected);
      return true;
    });
  }
});

test("a refusal keeps the time its organization was read", async () => {
  const f = fixture();
  f.data["/api/organizations"].push({ uuid: "another", name: "Unreadable", capabilities: ["api"] });
  f.data["/api/organizations/another/prepaid/credits"] = { amount: 5, amount_without_scoped_credits: 5 };
  f.data["/api/organizations/another/current_spend"] = { amount: 0, resets_at: "2026-11-01T00:00:00Z" };
  let time = new Date(now).getTime();
  const result = await readConsole(f.getJSON, () => time += 1000, {});
  assert.equal(result.failures[0].at, new Date(new Date(now).getTime() + 3000).toISOString());
});

test("a populated malformed balance field is named even when currency is absent", async () => {
  for (const [patch, field] of [
    [{amount:"bad"}, "amount"],
    [{balance:{credits:{exponent:4,amount_minor:0}}}, "balance.credits: exponent"],
  ]) {
    const f = fixture();
    f.data[creditsPath] = {...noBalance, ...patch};
    f.data[spendPath] = {amount:null,resets_at:null};
    await assert.rejects(readConsole(f.getJSON, now, {}), error => {
      assert.equal(error.field, field);
      return true;
    });
  }
});
