"use strict";

const test = require("node:test");
const assert = require("node:assert/strict");
const { readResets } = require("./resets.js");

const now = Date.parse("2026-10-13T12:00:00Z");
const grant = { resets_left: 2, starts_at: "2026-10-01T00:00:00Z", ends_at: "2026-11-01T00:00:00Z", paused: false };
function fixture(data) {
  const calls = [];
  const getJSON = async url => {
    const parsed = new URL(url);
    assert.equal(parsed.origin, "https://claude.ai");
    const path = parsed.pathname + parsed.search;
    calls.push(path);
    const body = data[path];
    if (typeof body === "number") return { status: body, body: null };
    if (body === undefined) return { status: 404, body: null };
    return { status: 200, body };
  };
  return { calls, getJSON };
}

test("posts each organization's grants with its ID and observation time", async () => {
  const { calls, getJSON } = fixture({
    "/api/organizations": [{ uuid: "org-max" }, { uuid: "org-api" }, { uuid: "org-max" }],
    "/api/organizations/org-max/usage?at_wall=1&skip_spend=1": { cedar_ember: { eligible: true, grants: [grant, { resets_left: 0 }] } },
    "/api/organizations/org-api/usage?at_wall=1&skip_spend=1": 403,
  });
  const posts = [];
  const result = await readResets(getJSON, () => now, async payload => posts.push(payload));
  assert.equal(result.status, "ok");
  assert.deepEqual(calls, ["/api/organizations", "/api/organizations/org-max/usage?at_wall=1&skip_spend=1",
    "/api/quirky-lollipop/link-state?organization_uuid=org-max", "/api/organizations/org-api/usage?at_wall=1&skip_spend=1"]);
  assert.deepEqual(posts, [{
    observed_at: "2026-10-13T12:00:00.000Z", organization: "org-max",
    grants: [grant, { resets_left: 0, starts_at: undefined, ends_at: undefined, paused: undefined }],
  }]);
});

test("an ineligible organization sends no grants", async () => {
  const { getJSON } = fixture({
    "/api/organizations": { organizations: [{ id: "org-max" }] },
    "/api/organizations/org-max/usage?at_wall=1&skip_spend=1": { cedar_ember: { eligible: false, grants: [grant] } },
  });
  const posts = [];
  await readResets(getJSON, now, async payload => posts.push(payload));
  assert.deepEqual(posts.map(payload => payload.grants), [[]]);
});

test("an organization without reset data is skipped", async () => {
  const { getJSON } = fixture({
    "/api/organizations": [{ uuid: "org-max" }],
    "/api/organizations/org-max/usage?at_wall=1&skip_spend=1": { five_hour: {} },
  });
  const posts = [];
  await readResets(getJSON, now, async payload => posts.push(payload));
  assert.deepEqual(posts, []);
});

test("signed out sends nothing", async () => {
  const { getJSON } = fixture({ "/api/organizations": 401 });
  const posts = [];
  assert.deepEqual(await readResets(getJSON, now, async payload => posts.push(payload)), { status: "signed_out", payloads: [] });
  assert.deepEqual(posts, []);
});

test("changed grant data sends nothing for that organization", async () => {
  for (const bad of [{ ...grant, paused: "no" }, { ...grant, ends_at: "soon" }, { ...grant, ends_at: grant.starts_at }, { ...grant, resets_left: -1 }, { ...grant, resets_left: 1.5 }]) {
    const { getJSON } = fixture({
      "/api/organizations": [{ uuid: "org-max" }],
      "/api/organizations/org-max/usage?at_wall=1&skip_spend=1": { cedar_ember: { grants: [bad] } },
    });
    const posts = [];
    await assert.rejects(readResets(getJSON, now, async payload => posts.push(payload)), /changed format/);
    assert.deepEqual(posts, []);
  }
});

test("a server error stops the poll", async () => {
  const { getJSON } = fixture({ "/api/organizations": [{ uuid: "org-max" }], "/api/organizations/org-max/usage?at_wall=1&skip_spend=1": 500 });
  await assert.rejects(readResets(getJSON, now), /request failed/);
});

test("each organization is dated by its own read", async () => {
  const { getJSON } = fixture({
    "/api/organizations": [{ uuid: "org-a" }, { uuid: "org-b" }],
    "/api/organizations/org-a/usage?at_wall=1&skip_spend=1": { cedar_ember: { grants: [] } },
    "/api/organizations/org-b/usage?at_wall=1&skip_spend=1": { cedar_ember: { grants: [] } },
  });
  let clock = now;
  const slow = async url => { if (!url.includes("link-state")) clock += 60000; return getJSON(url); };
  const posts = [];
  await readResets(slow, () => clock, async payload => posts.push(payload));
  assert.deepEqual(posts.map(payload => payload.observed_at), ["2026-10-13T12:02:00.000Z", "2026-10-13T12:03:00.000Z"]);
});

test("names each organization and what Clawmeter did with its reading", async () => {
  const { getJSON } = fixture({
    "/api/organizations": [{ uuid: "org-max", name: "Tim's Max" }, { uuid: "org-other", name: "Other" }],
    "/api/organizations/org-max/usage?at_wall=1&skip_spend=1": { cedar_ember: { eligible: true, grants: [grant] } },
    "/api/organizations/org-other/usage?at_wall=1&skip_spend=1": { cedar_ember: { eligible: true, grants: [] } },
  });
  const result = await readResets(getJSON, now, async payload => payload.organization === "org-max" ? "saved" : "ignored");
  assert.deepEqual(result.accounts, [
    { name: "Tim's Max", resets: 2, fableResets: 0, delivery: "saved" },
    { name: "Other", resets: 0, fableResets: 0, delivery: "ignored" },
  ]);
});

test("the popup count holds only resets usable now, and one failing organization hides no other", async () => {
  const paused = { ...grant, paused: true };
  const expired = { ...grant, ends_at: "2026-10-12T00:00:00Z" };
  const future = { ...grant, starts_at: "2026-10-20T00:00:00Z" };
  const { getJSON } = fixture({
    "/api/organizations": [{ uuid: "org-bad", name: "Bad" }, { uuid: "org-max", name: "Max" }],
    "/api/organizations/org-bad/usage?at_wall=1&skip_spend=1": 500,
    "/api/organizations/org-max/usage?at_wall=1&skip_spend=1": { cedar_ember: { eligible: true, grants: [grant, paused, expired, future] } },
  });
  const posts = [];
  const result = await readResets(getJSON, now, async payload => { posts.push(payload); return "saved"; });
  assert.deepEqual(posts.map(payload => payload.grants.length), [4]);
  assert.deepEqual(result.accounts, [
    { organization: "org-bad", name: "Bad", error: "Claude request failed", status: 500 },
    { name: "Max", resets: 2, fableResets: 0, delivery: "saved" },
  ]);
});

// The Usage page lists weekly and Fable resets together; a Fable reset
// refills only the Fable allowance, so the two are counted apart.
test("weekly and Fable resets are forwarded with their kind and counted apart", async () => {
  const weekly = { ...grant, type: "weekly", label: "Weekly reset" };
  const fable = { ...grant, resets_left: 3, type: "full", gives_back_weekly: true, clears: ["seven_day_overage_included"] };
  const { getJSON } = fixture({
    "/api/organizations": [{ uuid: "org-max", name: "Max" }],
    "/api/organizations/org-max/usage?at_wall=1&skip_spend=1": { cedar_ember: { eligible: true, grants: [weekly, fable] } },
  });
  const posts = [];
  const result = await readResets(getJSON, now, async payload => { posts.push(payload); return "saved"; });
  assert.deepEqual(posts[0].grants.map(g => [g.type, g.resets_left, Object.keys(g).length]), [["weekly", 2, 5], ["full", 3, 5]]);
  assert.deepEqual(result.accounts, [{ name: "Max", resets: 2, fableResets: 3, delivery: "saved" }]);
});

test("a grant kind that is not text is a format change", async () => {
  const { getJSON } = fixture({
    "/api/organizations": [{ uuid: "org-max" }],
    "/api/organizations/org-max/usage?at_wall=1&skip_spend=1": { cedar_ember: { grants: [{ ...grant, type: 7 }] } },
  });
  await assert.rejects(readResets(getJSON, now), /changed format/);
});

test("an organization one session cannot read is read by the next", async () => {
  const broken = fixture({ "/api/organizations": [{ uuid: "org-max", name: "Max" }],
    "/api/organizations/org-max/usage?at_wall=1&skip_spend=1": 500 });
  const healthy = fixture({ "/api/organizations": [{ uuid: "org-max", name: "Max" }],
    "/api/organizations/org-max/usage?at_wall=1&skip_spend=1": { cedar_ember: { eligible: true, grants: [grant] } } });
  const read = new Set(), posts = [];
  await assert.rejects(readResets(broken.getJSON, now, async payload => posts.push(payload), read));
  await readResets(healthy.getJSON, now, async payload => posts.push(payload), read);
  await readResets(healthy.getJSON, now, async payload => posts.push(payload), read);
  assert.equal(posts.length, 1);
});

const linkedState = { status: "linked", link: { console_org: { id: "console-org", name: "Example" }, linked_at: "2026-01-01T00:00:00Z" },
  monthly_credit_usd: "200.00", next_grant_at: "2026-10-24T05:50:06Z", granted_total_usd: "200.00", grant_count: 1 };
const usagePath = "/api/organizations/org-max/usage?at_wall=1&skip_spend=1";
const linkPath = "/api/quirky-lollipop/link-state?organization_uuid=org-max";

test("a linked organization's posted payload carries its next credit date", async () => {
  const { calls, getJSON } = fixture({
    "/api/organizations": [{ uuid: "org-max" }],
    [usagePath]: { cedar_ember: { eligible: true, grants: [grant] } },
    [linkPath]: linkedState,
  });
  const posts = [];
  await readResets(getJSON, now, async payload => posts.push(payload));
  assert.equal(calls.includes(linkPath), true);
  assert.equal(posts[0].next_credit_at, "2026-10-24T05:50:06.000Z");
});

test("unlinked, missing or garbage link state adds no field and fails no read", async () => {
  const cases = [
    { [linkPath]: { ...linkedState, status: "unlinked" } },
    { [linkPath]: 404 },
    { [linkPath]: 403 },
    { [linkPath]: 500 },
    { [linkPath]: { ...linkedState, next_grant_at: "soon" } },
    { [linkPath]: { ...linkedState, next_grant_at: undefined } },
    { [linkPath]: "garbage" },
  ];
  for (const links of cases) {
    const { getJSON } = fixture({
      "/api/organizations": [{ uuid: "org-max" }],
      [usagePath]: { cedar_ember: { eligible: true, grants: [grant] } },
      ...links,
    });
    const posts = [];
    const result = await readResets(getJSON, now, async payload => posts.push(payload));
    assert.equal(result.status, "ok");
    assert.equal(posts.length, 1);
    assert.equal("next_credit_at" in posts[0], false);
    assert.equal(posts[0].grants.length, 1);
  }
  const broken = async url => {
    if (url.includes("link-state")) throw new Error("network down");
    return fixture({ "/api/organizations": [{ uuid: "org-max" }], [usagePath]: { cedar_ember: { grants: [grant] } } }).getJSON(url);
  };
  const posts = [];
  await readResets(broken, now, async payload => posts.push(payload));
  assert.equal(posts.length, 1);
  assert.equal("next_credit_at" in posts[0], false);
});

test("the link state is read at most once an hour per organization", async () => {
  const { calls, getJSON } = fixture({
    "/api/organizations": [{ uuid: "org-max" }],
    [usagePath]: { cedar_ember: { eligible: true, grants: [grant] } },
    [linkPath]: linkedState,
  });
  const links = new Map();
  const posts = [];
  const post = async payload => posts.push(payload);
  await readResets(getJSON, now, post, new Set(), links);
  await readResets(getJSON, now + 59 * 60 * 1000, post, new Set(), links);
  assert.equal(calls.filter(path => path === linkPath).length, 1);
  await readResets(getJSON, now + 61 * 60 * 1000, post, new Set(), links);
  assert.equal(calls.filter(path => path === linkPath).length, 2);
  assert.equal(posts.length, 3);
  assert.equal(posts[1].next_credit_at, "2026-10-24T05:50:06.000Z");
});

// The Duet bonus object as claude.ai returned it on 2026-12-07.
const duet = {
  utilization: 0, resets_at: "2026-12-11T02:00:00+00:00", limit_dollars: 500, used_dollars: 0, remaining_dollars: 500,
  locked_reason: null, state: "available", ends_at: "2027-01-09T07:59:59+00:00", started: false,
  daily_limit_dollars: null, daily_remaining_dollars: null, daily_resets_at: null, listed_only: true, terms_url: null,
};

test("each organization's Duet bonus is posted with only the fields Clawmeter reads, even without reset grants", async () => {
  const { getJSON } = fixture({
    "/api/organizations": [{ uuid: "org-max" }, { uuid: "org-other" }, { uuid: "org-api" }],
    "/api/organizations/org-max/usage?at_wall=1&skip_spend=1": { maple_sundial: duet, cedar_ember: null },
    "/api/organizations/org-other/usage?at_wall=1&skip_spend=1": { maple_sundial: null, cedar_ember: { eligible: true, grants: [grant] } },
    "/api/organizations/org-api/usage?at_wall=1&skip_spend=1": 403,
  });
  const posts = [];
  const duets = [];
  await readResets(getJSON, () => now, async payload => posts.push(payload), new Set(), new Map(), async payload => duets.push(payload));
  assert.deepEqual(duets, [{
    observed_at: "2026-10-13T12:00:00.000Z", organization: "org-max",
    bonus: { limit_dollars: 500, remaining_dollars: 500, resets_at: "2026-12-11T02:00:00+00:00", ends_at: "2027-01-09T07:59:59+00:00",
      state: "available", locked_reason: null, daily_remaining_dollars: null },
  }, {
    // A usage read with no bonus says so, which revokes any earlier one.
    observed_at: "2026-10-13T12:00:00.000Z", organization: "org-other", bonus: null,
  }]);
  // Reset grants are unchanged by the Duet read.
  assert.deepEqual(posts.map(payload => payload.organization), ["org-other"]);
});

test("a Duet bonus is read again on every poll, with no copy kept", async () => {
  const { calls, getJSON } = fixture({
    "/api/organizations": [{ uuid: "org-max" }],
    "/api/organizations/org-max/usage?at_wall=1&skip_spend=1": { maple_sundial: duet },
  });
  const duets = [];
  let clock = now;
  for (let i = 0; i < 2; i++) {
    await readResets(getJSON, () => clock, async () => {}, new Set(), new Map(), async payload => duets.push(payload));
    clock += 60 * 1000;
  }
  assert.deepEqual(duets.map(payload => payload.observed_at), ["2026-10-13T12:00:00.000Z", "2026-10-13T12:01:00.000Z"]);
  assert.equal(calls.filter(path => path.includes("/usage")).length, 2);
});

test("a missing or malformed Duet bonus posts a null bonus, which revokes the last one", async () => {
  for (const bad of [undefined, "500", [duet], 0]) {
    const { getJSON } = fixture({
      "/api/organizations": [{ uuid: "org-max" }],
      "/api/organizations/org-max/usage?at_wall=1&skip_spend=1": bad === undefined ? {} : { maple_sundial: bad },
    });
    const duets = [];
    await readResets(getJSON, now, async () => {}, new Set(), new Map(), async payload => duets.push(payload));
    assert.deepEqual(duets, [{ observed_at: new Date(now).toISOString(), organization: "org-max", bonus: null }]);
  }
});

test("a Duet bonus is dated from before its request, so a slow read never looks newer", async () => {
  const { getJSON } = fixture({
    "/api/organizations": [{ uuid: "org-max" }],
    "/api/organizations/org-max/usage?at_wall=1&skip_spend=1": { maple_sundial: duet },
  });
  let clock = now;
  const slow = async url => { const reply = await getJSON(url); if (url.includes("/usage")) clock += 15000; return reply; };
  const duets = [];
  await readResets(slow, () => clock, async () => {}, new Set(), new Map(), async payload => duets.push(payload));
  assert.equal(duets[0].observed_at, new Date(now).toISOString());
});

test("a failed renewal request retries in five minutes and keeps the known date", async () => {
  const data = {
    "/api/organizations": [{ uuid: "org-max" }],
    [usagePath]: { cedar_ember: { eligible: true, grants: [grant] } },
    [linkPath]: linkedState,
  };
  const { calls, getJSON } = fixture(data);
  const links = new Map(), posts = [], post = async payload => posts.push(payload);
  const linkCalls = () => calls.filter(path => path === linkPath).length;
  await readResets(getJSON, now, post, new Set(), links);
  assert.equal(posts.at(-1).next_credit_at, "2026-10-24T05:50:06.000Z");
  // An hour later the request fails: the known date stays, and the next try
  // is five minutes later, not an hour.
  data[linkPath] = 500;
  await readResets(getJSON, now + 61 * 60000, post, new Set(), links);
  assert.equal(linkCalls(), 2);
  assert.equal(posts.at(-1).next_credit_at, "2026-10-24T05:50:06.000Z");
  // The saved entry keeps the { at, next } shape an older version reads: it
  // shows the same date and retries at the same time.
  assert.deepEqual(Object.keys(links.get("org-max")).sort(), ["at", "next"]);
  await readResets(getJSON, now + 65 * 60000, post, new Set(), links);
  assert.equal(linkCalls(), 2);
  assert.equal(posts.at(-1).next_credit_at, "2026-10-24T05:50:06.000Z");
  data[linkPath] = { ...linkedState, next_grant_at: "2026-11-24T05:50:06Z" };
  await readResets(getJSON, now + 67 * 60000, post, new Set(), links);
  assert.equal(linkCalls(), 3);
  assert.equal(posts.at(-1).next_credit_at, "2026-11-24T05:50:06.000Z");
  // A good answer that says not linked still counts for an hour.
  data[linkPath] = { ...linkedState, status: "unlinked" };
  await readResets(getJSON, now + 128 * 60000, post, new Set(), links);
  assert.equal(linkCalls(), 4);
  assert.equal("next_credit_at" in posts.at(-1), false);
  await readResets(getJSON, now + 183 * 60000, post, new Set(), links);
  assert.equal(linkCalls(), 4);
  // A failure with no date known yet also retries in five minutes.
  const fresh = fixture({ "/api/organizations": [{ uuid: "org-max" }],
    [usagePath]: { cedar_ember: { eligible: true, grants: [grant] } }, [linkPath]: 500 });
  const freshLinks = new Map();
  await readResets(fresh.getJSON, now, post, new Set(), freshLinks);
  await readResets(fresh.getJSON, now + 6 * 60000, post, new Set(), freshLinks);
  assert.equal(fresh.calls.filter(path => path === linkPath).length, 2);
});
