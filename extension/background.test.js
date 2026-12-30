"use strict";

const test = require("node:test");
const assert = require("node:assert/strict");
const { readFileSync } = require("node:fs");
const vm = require("node:vm");

const tick = () => new Promise(resolve => setImmediate(resolve));
function worker(readConsole, fetch = async () => ({ ok: true, status: 204, headers: new Headers() }), readResets = async () => ({ status: "ok", payloads: [], accounts: [] }),
  { tabs = [], executeScript = async () => [] } = {}) {
  const listeners = {}, created = [], stored = [], sessions = [], queries = [], injections = [], badges = [], icons = [], opened = [], removed = [];
  const timers = new Map();
  let timerID = 0;
  const context = vm.createContext({
    importScripts: (...names) => assert.deepEqual(names, ["console.js", "resets.js"]),
    readConsole, readResets, fetch, AbortController, Date, Headers, URL,
    setTimeout: (callback, delay) => { assert.equal(delay, 20000); timers.set(++timerID, callback); return timerID; },
    clearTimeout: id => timers.delete(id),
    chrome: {
      alarms: { get: async () => undefined, create: async (...args) => created.push(args),
        onAlarm: { addListener: fn => { listeners.alarm = fn; } } },
      runtime: {
        id: "self",
        getURL: path => "chrome-extension://self/" + path,
        onMessage: { addListener: fn => { listeners.message = fn; } },
        onInstalled: { addListener: fn => { listeners.install = fn; } },
        onStartup: { addListener: fn => { listeners.startup = fn; } },
      },
      // A tab without a url is a claude.ai tab.
      action: { setBadgeBackgroundColor: async () => {}, setBadgeText: async ({ text }) => badges.push(text),
        setTitle: async ({ title }) => badges.push(title), setIcon: async ({ path }) => icons.push(path[16]) },
      tabs: { create: async tab => { opened.push(tab); return { id: 7 }; },
        get: async id => ({ id, status: "loading" }),
        onUpdated: { addListener: fn => { listeners.updated = fn; }, removeListener: () => { listeners.updated = null; } },
        query: async filter => {
        queries.push(filter);
        return tabs.filter(tab => (tab.url || "https://claude.ai/").startsWith(filter.url.slice(0, -1)))
          .map(tab => ({ discarded: false, status: "complete", ...tab }));
      } },
      scripting: { executeScript: async injection => { injections.push(injection); return executeScript(injection); } },
      storage: { local: { get: async () => ({ cache: {} }), set: async value => stored.push(JSON.parse(JSON.stringify(value))),
        remove: async key => removed.push(key) },
        session: { get: async () => sessions.at(-1) || {}, set: async value => sessions.push(JSON.parse(JSON.stringify(value))) } },
    },
  });
  vm.runInContext(readFileSync(require.resolve("./background.js"), "utf8"), context);
  return { context, listeners, created, stored, sessions, timers, queries, injections, badges, icons, opened, removed };
}

test("OpenAI observers register only after optional permission and never request it in the worker", async () => {
  const w=worker(async()=>({status:"ok",payloads:[]})); const registered=[];
  let allowed=false;
  w.context.chrome.permissions={contains:async()=>allowed,request:()=>assert.fail("worker requested permission without a user gesture")};
  w.context.chrome.scripting.getRegisteredContentScripts=async()=>[];
  w.context.chrome.scripting.registerContentScripts=async scripts=>registered.push(...scripts);
  await vm.runInContext("installOpenAICollectors()",w.context);assert.equal(registered.length,0);
  allowed=true;
  await vm.runInContext("installOpenAICollectors()",w.context);
  assert.equal(registered.length,2);
  assert.equal(registered[0].runAt,"document_start");
  assert.equal(registered[1].world,"MAIN");
  assert.deepEqual(Array.from(registered[1].js),["openai.js","openai-observer.js"]);
});

test("OpenAI receipt delivery requires granted host access and a Platform sender", async () => {
  const posted=[];const w=worker(async()=>({status:"ok",payloads:[]}),async(url,options)=>{
    if(url.endsWith("pairing.json"))return{json:async()=>({token:"synthetic-pair"})};
    posted.push({url,options});return{ok:true,status:204,headers:new Headers()};
  });
  let allowed=false;w.context.chrome.permissions={contains:async()=>allowed};
  const r={pool:"a".repeat(64),name:"Synthetic"};
  assert.equal(await w.context.receiveOpenAI(r,{url:"https://platform.openai.com/settings/organization/billing/overview"}),false);
  allowed=true;
  assert.equal(await w.context.receiveOpenAI(r,{url:"https://untrusted.example/"}),false);
  assert.equal(posted.length,0);
  assert.equal(await w.context.receiveOpenAI(r,{url:"https://platform.openai.com/settings/organization/billing/overview"}),true);
  assert.equal(posted[0].url,"http://127.0.0.1:17344/v1/openai-api-credits");
  assert.equal(posted[0].options.credentials,"omit");
  assert.equal(posted[0].options.headers["Clawmeter-Token"],"synthetic-pair");
});

test("a saved OpenAI billing reading leaves the common updated time as it was", async () => {
  const w = worker(async () => ({ status: "ok", payloads: [] }), async url =>
    url.endsWith("pairing.json") ? { json: async () => ({ token: "synthetic-pair" }) }
      : { ok: true, status: 204, headers: new Headers() });
  w.context.chrome.permissions = { contains: async () => true };
  const at = "2026-01-01T00:00:00.000Z";
  w.sessions.push({ status: { at, delivery: ["saved"] } });
  const sender = { url: "https://platform.openai.com/settings/organization/billing/overview" };
  assert.equal(await w.context.receiveOpenAI({ name: "Synthetic" }, sender), true);
  const status = w.sessions.at(-1).status;
  assert.equal(status.at, at, "the billing reading made the whole status look new");
  assert.notEqual(status.openai.at, at, "the OpenAI row keeps its own time");
  // With no earlier status there is no common time to keep, so the popup
  // shows no "Updated" line; the OpenAI row still shows its own result.
  const fresh = worker(async () => ({ status: "ok", payloads: [] }), async url =>
    url.endsWith("pairing.json") ? { json: async () => ({ token: "synthetic-pair" }) }
      : { ok: true, status: 204, headers: new Headers() });
  fresh.context.chrome.permissions = { contains: async () => true };
  assert.equal(await fresh.context.receiveOpenAI({ name: "Synthetic" }, sender), true);
  assert.equal(fresh.sessions.at(-1).status.at, undefined);
  assert.equal(fresh.sessions.at(-1).status.openai.delivery, "saved");
});

test("a saved OpenAI billing reading does not set back the poll refusal count", async () => {
  const w = worker(async () => ({ status: "ok", payloads: [] }), async url =>
    url.endsWith("pairing.json") ? { json: async () => ({ token: "synthetic-pair" }) }
      : { ok: true, status: 204, headers: new Headers() });
  w.context.chrome.permissions = { contains: async () => true };
  w.sessions.push({ status: { at: "2026-01-01T00:00:00.000Z", delivery: ["rejected"], refused: "rejected", refusals: 2 } });
  const sender = { url: "https://platform.openai.com/settings/organization/billing/overview" };
  assert.equal(await w.context.receiveOpenAI({ name: "Synthetic" }, sender), true);
  const status = w.sessions.at(-1).status;
  assert.deepEqual(status.delivery, ["rejected"], "the billing reading replaced the poll result");
  assert.equal(status.refused, "rejected");
  assert.equal(status.refusals, 2, "the billing reading set back the refusal count");
  assert.equal(status.openai.delivery, "saved", "the OpenAI row keeps its own result");
});

test("an OpenAI billing reading that reached the app ends the message that it isn't running", async () => {
  const sender = { url: "https://platform.openai.com/settings/organization/billing/overview" };
  for (const [http, off] of [[204, ""], [500, ""], [401, "unreachable"]]) {
    const w = worker(async () => ({ status: "ok", payloads: [] }), async url =>
      url.endsWith("pairing.json") ? { json: async () => ({ token: "synthetic-pair" }) }
        : { ok: http === 204, status: http, headers: new Headers() });
    await tick();
    w.context.chrome.permissions = { contains: async () => true };
    w.sessions.push({ status: { at: "2026-01-01T00:00:00.000Z", delivery: ["unreachable"], off: "unreachable", refusals: 0 } });
    await w.context.receiveOpenAI({ name: "Synthetic" }, sender);
    assert.equal(w.sessions.at(-1).status.off, off, `answer ${http}`);
    assert.equal(w.badges.at(-1), off ? "The Clawmeter app isn't running" : "Clawmeter", `title after ${http}`);
  }
});

test("a poll forgets the OpenAI billing status once the permission is removed", async () => {
  const w = worker(async () => ({ status: "ok", payloads: [] }));
  await tick();
  let allowed = true;
  w.context.chrome.permissions = { contains: async () => allowed };
  const openai = { delivery: "saved", at: "2026-01-01T00:00:00.000Z" };
  w.sessions.push({ status: { openai } });
  await vm.runInContext("poll()", w.context);
  assert.deepEqual(w.sessions.at(-1).status.openai, openai);
  allowed = false;
  await vm.runInContext("poll()", w.context);
  assert.equal(w.sessions.at(-1).status.openai, undefined);
  w.sessions.push({ status: { openai } });
  w.context.chrome.permissions = { contains: async () => { throw new Error("no answer"); } };
  const shown = w.badges.length;
  await vm.runInContext("poll()", w.context);
  assert.equal(w.sessions.at(-1).status.openai, undefined);
  assert.ok(w.badges.length > shown, "a failed permission query must not stop the badge");
});

test("alarm lifecycle and one poll at a time", async () => {
  let count = 0, release;
  const w = worker(async () => {
    count++;
    await new Promise(resolve => { release = resolve; });
    return { status: "ok", payloads: [] };
  });
  await tick();
  assert.deepEqual(JSON.parse(JSON.stringify(w.created)), [["poll", { periodInMinutes: 1 }]]);
  // Install and startup each poll at once; the second is skipped while the first runs.
  w.listeners.install(); w.listeners.startup();
  await tick();
  assert.equal(w.created.length, 3);
  assert.equal(count, 1);
  release(); await tick();
  w.listeners.alarm({ name: "other" });
  assert.equal(count, 1);
  w.listeners.alarm({ name: "poll" }); w.listeners.alarm({ name: "poll" });
  await tick();
  assert.equal(count, 2);
  release(); await tick();
  w.listeners.alarm({ name: "poll" }); await tick();
  assert.equal(count, 3);
  release(); await tick();
  assert.equal(w.stored.length, 3);
});

test("an open-existing-alarm check does not replace the browser's poll schedule", async () => {
  const w = worker(async () => ({ status: "ok", payloads: [] }));
  await tick();
  const queried = [];
  w.context.chrome.alarms.get = async name => {
    queried.push(name);
    return { name, periodInMinutes: 1 };
  };
  const before = w.created.length;
  await w.context.ensureAlarm();
  assert.deepEqual(queried, ["poll"]);
  assert.equal(w.created.length, before);
});

test("a click that wakes the worker still opens OpenAI billing", async () => {
  const w = worker(async () => ({ status: "ok", payloads: [] }));
  const registered = new Set();
  w.context.chrome.permissions = { contains: async () => true };
  w.context.chrome.scripting.getRegisteredContentScripts = async () => [...registered].map(id => ({ id }));
  w.context.chrome.scripting.unregisterContentScripts = async ({ ids }) => {
    for (const id of ids) if (!registered.delete(id)) throw new Error("Nonexistent script ID '" + id + "'");
  };
  w.context.chrome.scripting.registerContentScripts = async scripts => {
    for (const { id } of scripts) if (registered.has(id)) throw new Error("Duplicate script ID '" + id + "'");
    for (const { id } of scripts) registered.add(id);
  };
  const atStart = vm.runInContext("installOpenAICollectors()", w.context);
  const opened = await new Promise(resolve => w.listeners.message("open-openai", { id: "self" }, resolve));
  await atStart;
  assert.equal(opened, true);
  assert.deepEqual(w.opened.map(tab => tab.url), ["https://platform.openai.com/settings/organization/billing/overview"]);
  assert.deepEqual([...registered], ["openai-relay", "openai-observer"]);
});

test("open-openai reports false without opening a tab when optional permission is absent", async () => {
  const w = worker(async () => ({ status: "ok", payloads: [] }));
  await tick();
  let checked = 0;
  w.context.chrome.permissions = {
    contains: async () => { checked++; return false; },
    request: () => assert.fail("the worker must not request a browser permission"),
  };
  const result = await new Promise((resolve, reject) => {
    const handled = w.listeners.message("open-openai", { id: "self" }, resolve);
    if (handled !== true) reject(new Error("worker did not keep the response channel open"));
  });
  assert.equal(result, false);
  assert.ok(checked > 0);
  assert.deepEqual(w.opened, []);
});

test("open-openai opens the billing overview and reports true when optional permission is granted", async () => {
  const w = worker(async () => ({ status: "ok", payloads: [] }));
  await tick();
  const granted = ["https://platform.openai.com/*"];
  const checkedOrigins = [], registered = [];
  w.context.chrome.permissions = {
    contains: async ({ origins }) => {
      const requested = Array.from(origins);
      checkedOrigins.push(requested);
      return requested.length === granted.length && requested[0] === granted[0];
    },
    request: () => assert.fail("the worker must not request a browser permission"),
  };
  w.context.chrome.scripting.getRegisteredContentScripts = async () => [];
  w.context.chrome.scripting.registerContentScripts = async scripts => registered.push(...scripts);

  const result = await new Promise((resolve, reject) => {
    const handled = w.listeners.message("open-openai", { id: "self" }, resolve);
    if (handled !== true) reject(new Error("worker did not keep the response channel open"));
  });
  assert.ok(checkedOrigins.length > 0, "the worker checked the optional host permission");
  for (const origins of checkedOrigins) assert.deepEqual(origins, granted);
  assert.equal(result, true);
  assert.ok(registered.some(script => script.id === "openai-observer" && script.js.includes("openai-observer.js")),
    "the worker registered the billing usage collector");
  // Chrome opens a foreground tab by default; an explicit background flag must not slip through.
  assert.deepEqual(JSON.parse(JSON.stringify(w.opened)),
    [{ url: "https://platform.openai.com/settings/organization/billing/overview" }]);
});

test("authenticated GET and local JSON POST with failures quiet", async () => {
  const requests = [];
  const w = worker(async (getJSON, now, cache, post) => {
    assert.equal(typeof now, "function");
    assert.deepEqual(JSON.parse(JSON.stringify(await getJSON("https://platform.claude.com/api/organizations"))),
      { status: 200, body: [] });
    cache.hashed = { at: now(), daily: {} };
    await post({ pool: "hashed", balance: 10 });
    return { status: "ok", payloads: [{ pool: "hashed", balance: 10 }] };
  }, async (url, options) => {
    if (url === "chrome-extension://self/pairing.json") return { json: async () => ({ token: "paired" }) };
    requests.push({ url, options });
    if (url.startsWith("http://127.0.0.1")) throw new Error("Not running");
    return { ok: true, status: 200, json: async () => [] };
  });
  await vm.runInContext("poll()", w.context);
  assert.equal(requests.length, 2);
  assert.equal(requests[0].options.credentials, "include");
  assert.equal(requests[0].options.headers.Accept, "application/json");
  assert.equal(requests[0].options.redirect, "manual");
  assert.equal(requests[1].options.redirect, "error");
  assert.equal(requests[1].url, "http://127.0.0.1:17344/v1/api-credits");
  assert.equal(requests[1].options.method, "POST");
  assert.equal(requests[1].options.credentials, "omit");
  assert.equal(requests[1].options.headers["Clawmeter-Token"], "paired");
  assert.equal(w.stored.length, 1);
  assert.equal(w.timers.size, 0);
});

test("signed out posts status and removes saved cost cache", async () => {
  const posts = [];
  const w = worker(async () => ({ status: "signed_out", payloads: [] }),
    async (url, options) => { posts.push([url, JSON.parse(options.body)]); return {}; });
  await vm.runInContext("poll()", w.context);
  assert.deepEqual(posts, [["http://127.0.0.1:17344/v1/status", { status: "signed_out" }]]);
  assert.deepEqual(w.stored, [{ cache: {}, sessions: {} }]);
});

test("timeout covers response JSON and a failed poll can run again", async () => {
  let calls = 0;
  const w = worker(async getJSON => {
    calls++;
    await getJSON("https://platform.claude.com/api/organizations");
    return { status: "ok", payloads: [] };
  }, async (_url, options) => ({
    ok: true, status: 200,
    json: () => new Promise((_resolve, reject) => options.signal.addEventListener("abort", () => reject(new Error("Timeout")))),
  }));
  const pending = vm.runInContext("poll()", w.context);
  await tick();
  assert.equal(w.timers.size, 1);
  [...w.timers.values()][0]();
  await pending;
  assert.equal(w.timers.size, 0);
  const again = vm.runInContext("poll()", w.context);
  await tick();
  [...w.timers.values()][0]();
  await again;
  assert.equal(calls, 2);
});

test("an org is posted even if a later org fails", async () => {
  const posts = [];
  const w = worker(async (_get, _now, _cache, post) => {
    await post({ pool: "first", observed_at: "2026-10-08T12:00:00Z" });
    throw new Error("second org failed");
  }, async (_url, options) => { posts.push(JSON.parse(options.body)); return {}; });
  await vm.runInContext("poll()", w.context);
  assert.equal(posts.length, 1);
  assert.equal(posts[0].pool, "first");
});

test("resets post to their own route and a resets failure never blocks credits", async () => {
  const posts = [];
  let credits = 0;
  const w = worker(async () => { credits++; return { status: "ok", payloads: [] }; },
    async (url, options) => { posts.push([url, JSON.parse(options.body)]); return {}; },
    async (getJSON, now, post) => {
      assert.equal(typeof getJSON, "function");
      assert.equal(typeof now, "function");
      await post({ organization: "org-plan", grants: [] });
      throw new Error("claude.ai changed format");
    });
  await vm.runInContext("poll()", w.context);
  assert.deepEqual(posts, [["http://127.0.0.1:17344/v1/resets", { organization: "org-plan", grants: [] }]]);
  assert.equal(credits, 1);
});

test("claude.ai is read inside an open claude.ai tab, falling back without one", async () => {
  const url = "https://claude.ai/api/organizations";
  const fetched = [];
  const fetch = async (requested, options) => {
    fetched.push([requested, options]);
    return { ok: false, status: 403, json: async () => null };
  };
  const readThrough = (tabs, executeScript) => {
    let answer;
    const w = worker(async () => ({ status: "ok", payloads: [] }), fetch,
      async getJSON => { answer = await getJSON(url); return { status: "ok", payloads: [] }; }, { tabs, executeScript });
    return vm.runInContext("poll()", w.context).then(() => ({ w, answer: JSON.parse(JSON.stringify(answer)) }));
  };

  // A tab that cannot run the script is skipped.
  let { w, answer } = await readThrough([{ id: 3 }, { id: 7 }], async ({ target }) => {
    if (target.tabId === 3) throw new Error("Cannot access contents of the page");
    return [{ result: { status: 200, body: [{ uuid: "org" }] } }];
  });
  assert.deepEqual(answer, { status: 200, body: [{ uuid: "org" }] });
  assert.deepEqual(JSON.parse(JSON.stringify(w.queries)), [{ url: "https://claude.ai/*" }, { url: "https://platform.claude.com/*" }]);
  assert.deepEqual(w.injections.map(i => i.target.tabId), [3, 7]);
  assert.equal(w.injections[1].func.name, "readInPage");
  assert.deepEqual(JSON.parse(JSON.stringify(w.injections[1].args)), [url]);
  assert.equal(w.injections[1].world, undefined, "the script runs in the isolated world, not the page's");
  assert.equal(fetched.filter(([requested]) => requested === url).length, 0);

  // No tab, or a tab whose script returns nothing usable, falls back to the worker.
  for (const [tabs, executeScript] of [[[], undefined], [[{ id: 3 }], async () => [{ result: undefined }]]]) {
    fetched.length = 0;
    ({ answer } = await readThrough(tabs, executeScript));
    assert.deepEqual(answer, { status: 403, body: null });
    assert.equal(fetched[0][0], url);
    assert.equal(fetched[0][1].credentials, "include");
  }
});

test("the in-tab read is self-contained and asks for JSON with the page's session", async () => {
  const w = worker(async () => ({ status: "ok", payloads: [] }));
  const source = vm.runInContext("readInPage.toString()", w.context);
  const calls = [];
  // executeScript serializes the function, so it must run with no worker globals.
  const page = vm.createContext({
    AbortSignal: { timeout: ms => ({ timeout: ms }) },
    fetch: async (url, options) => { calls.push([url, options]); return { ok: true, status: 200, json: async () => ({ grants: [] }) }; },
  });
  const result = await vm.runInContext(`(${source})("https://claude.ai/api/organizations")`, page);
  assert.deepEqual(JSON.parse(JSON.stringify(result)), { status: 200, body: { grants: [] } });
  assert.deepEqual(JSON.parse(JSON.stringify(calls)), [["https://claude.ai/api/organizations",
    { credentials: "include", cache: "no-store", redirect: "manual", headers: { Accept: "application/json" }, signal: { timeout: 20000 } }]]);
});

test("a claude.ai tab that never answers is abandoned for the next one", async () => {
  const url = "https://claude.ai/api/organizations";
  let answer;
  const w = worker(async () => ({ status: "ok", payloads: [] }), undefined,
    async getJSON => { answer = await getJSON(url); return { status: "ok", payloads: [] }; },
    { tabs: [{ id: 3 }, { id: 7 }], executeScript: ({ target }) => target.tabId === 3
      ? new Promise(() => {}) : Promise.resolve([{ result: { status: 200, body: [] } }]) });
  const pending = vm.runInContext("poll()", w.context);
  await tick();
  assert.equal(w.injections.length, 1);
  assert.equal(w.timers.size, 1);
  [...w.timers.values()][0]();
  await pending;
  assert.deepEqual(JSON.parse(JSON.stringify(answer)), { status: 200, body: [] });
  assert.deepEqual(w.injections.map(i => i.target.tabId), [3, 7]);
  assert.equal(w.timers.size, 0);
});

test("each poll leaves a status for the popup, and the popup can ask for a poll", async () => {
  const resetsSignedOut = async () => ({ status: "signed_out", payloads: [] });
  const consoleRead = async (getJSON, now, cache, post) => {
    await post({ pool: "hashed" });
    return { status: "ok", payloads: [{ name: "Team", balance: 1250, currency: "USD" }],
      failures: [{ name: "Broken", error: "Claude Console request failed" }] };
  };
  const w = worker(consoleRead, async () => { throw new Error("connection refused"); }, resetsSignedOut);
  let replied;
  assert.equal(w.listeners.message("poll", { id: "self" }, value => { replied = value; }), true);
  await tick(); await tick();
  assert.equal(replied, true);
  const { status } = w.sessions.at(-1);
  // No claude.ai tab: the worker's 403 means "open a tab", not "signed out".
  assert.deepEqual(status.claude, { state: "no_tab" });
  assert.deepEqual(status.console, { state: "ok", unchecked: 0, pools: [{ name: "Team", balance: 1250, currency: "USD" }],
    failures: [{ name: "Broken", error: "Claude Console request failed" }] });
  assert.deepEqual(status.delivery, ["unreachable"]);
  assert.equal(w.listeners.message("poll", { id: "other" }, () => {}), undefined);
});

test("a popup refresh during a running check waits for that check", async () => {
  let release;
  const w = worker(async () => {
    await new Promise(resolve => { release = resolve; });
    return { status: "ok", payloads: [], failures: [] };
  });
  w.listeners.alarm({ name: "poll" });
  await tick();
  let replied = false;
  w.listeners.message("poll", { id: "self" }, () => { replied = true; });
  await tick();
  assert.equal(replied, false);
  release(); await tick(); await tick();
  assert.equal(replied, true);
  assert.equal(w.sessions.length, 1);
});

test("each claude.ai tab is read as its own session, and an organization is read once", async () => {
  const { readResets } = require("./resets.js");
  const grant = { resets_left: 1, starts_at: "2026-01-01T00:00:00Z", ends_at: "2099-01-01T00:00:00Z", paused: false };
  // Tabs 1 and 2 are signed in to different accounts; both see the team.
  const sessions = {
    1: [{ uuid: "org-a", name: "A" }, { uuid: "org-team", name: "Team" }],
    2: [{ uuid: "org-b", name: "B" }, { uuid: "org-team", name: "Team" }],
  };
  const reads = [];
  const executeScript = async ({ target, args: [url] }) => {
    const path = new URL(url).pathname;
    reads.push(target.tabId + " " + path);
    if (path === "/api/organizations") return [{ result: { status: 200, body: sessions[target.tabId] } }];
    return [{ result: { status: 200, body: { cedar_ember: { eligible: true, grants: [grant] } } } }];
  };
  const w = worker(async () => ({ status: "ok", payloads: [], failures: [] }), undefined, readResets,
    { tabs: [{ id: 1 }, { id: 2 }], executeScript });
  await vm.runInContext("poll()", w.context);
  assert.deepEqual(w.sessions.at(-1).status.claude.accounts.map(account => account.name), ["A", "Team", "B"]);
  assert.equal(reads.filter(read => read.includes("org-team")).length, 1);
});

test("a Console tab that does not answer keeps its cache and blocks a global sign-out", async () => {
  const cached = { at: Date.now(), reconciledAt: Date.now(), daily: {} };
  const consoleRead = async () => ({ status: "signed_out", payloads: [] });
  const w = worker(consoleRead, undefined, undefined, {
    tabs: [{ id: 1, url: "https://platform.claude.com/" }, { id: 2, url: "https://platform.claude.com/" }],
    executeScript: async () => { throw new Error("frozen"); },
  });
  w.context.chrome.storage.local.get = async () => ({ cache: { kept: cached } });
  // Tab 1 never answers; the reader in tab 2 reports a sign-out.
  w.context.readConsole = async (read, now, cache) => {
    await read("https://platform.claude.com/api/organizations");
    return { status: "signed_out", payloads: [] };
  };
  await vm.runInContext("poll()", w.context);
  assert.deepEqual(w.stored.at(-1).cache, { kept: cached });
  assert.equal(w.sessions.at(-1).status.console.state, "error");
});

test("a discarded or loading Console tab, or a failed tab query, keeps saved costs and blocks a global sign-out", async () => {
  const cached = { at: Date.now(), reconciledAt: Date.now(), daily: {} };
  for (const [tabs, failQuery] of [
    [[{ id: 1, url: "https://platform.claude.com/" }, { id: 2, url: "https://platform.claude.com/", discarded: true }], false],
    [[{ id: 1, url: "https://platform.claude.com/" }, { id: 2, url: "https://platform.claude.com/", status: "loading" }], false],
    [[], true],
  ]) {
    for (const outcome of ["ok", "signed_out"]) {
      const w = worker(async () => ({ status: outcome, payloads: [], failures: [] }), undefined, undefined,
        { tabs, executeScript: async () => [{ result: { status: 200, body: [] } }] });
      w.context.chrome.storage.local.get = async () => ({ cache: { other: cached } });
      if (failQuery) w.context.chrome.tabs.query = async () => { throw new Error("no tabs API"); };
      await vm.runInContext("poll()", w.context);
      assert.deepEqual(w.stored.at(-1).cache, { other: cached }, `${outcome} with ${JSON.stringify(tabs)}`);
      assert.notEqual(w.sessions.at(-1).status.console.state, "signed_out");
    }
  }
});

// A reader that reports what its session says: a 401 means signed out.
const sessionReader = async (read, now, cache, post, pools) => {
  const answer = await read("https://platform.claude.com/api/organizations");
  if (answer.status === 401) return { status: "signed_out", payloads: [] };
  pools.seen.add("main");
  pools.read.add("main");
  return { status: "ok", payloads: [{ name: "Main", balance: 100, currency: "USD" }], listed: ["main"], failures: [] };
};
const signedIn = async (url, options) => url.startsWith("http://127.0.0.1")
  ? { ok: true, status: 204, headers: new Headers() } : { ok: true, status: 200, json: async () => [] };

test("a signed-out container tab cannot hide the signed-in main session", async () => {
  const posts = [];
  const fetch = async (url, options) => { if (url.startsWith("http://127.0.0.1")) posts.push(url); return signedIn(url, options); };
  const w = worker(sessionReader, fetch, undefined, {
    tabs: [{ id: 1, url: "https://platform.claude.com/" }],
    executeScript: async () => [{ result: { status: 401, body: null } }],
  });
  const recent = { at: Date.now(), reconciledAt: Date.now(), daily: {} };
  w.context.chrome.storage.local.get = async () => ({ cache: { main: { ...recent }, container: recent } });
  await vm.runInContext("poll()", w.context);
  assert.equal(w.sessions.at(-1).status.console.state, "ok");
  assert.ok(!posts.some(url => url.endsWith("/v1/status")), "no global sign-out");
  assert.deepEqual(Object.keys(w.stored.at(-1).cache).sort(), ["container", "main"]);
  assert.equal(w.injections.length, 1);
});

test("a pool whose session is not open is kept for a week, then dropped", async () => {
  const day = 24 * 60 * 60 * 1000;
  const w = worker(sessionReader, signedIn);
  const entry = at => ({ at, reconciledAt: at, daily: {} });
  w.context.chrome.storage.local.get = async () => ({
    cache: { main: entry(Date.now()), closedTab: entry(Date.now() - 8 * day), gone: entry(Date.now() - 8 * day) },
    sessions: { closedTab: { seenAt: Date.now() - day, elsewhereAt: Date.now() - day } },
  });
  await vm.runInContext("poll()", w.context);
  const cache = w.stored.at(-1).cache;
  assert.deepEqual(Object.keys(cache).sort(), ["closedTab", "main"]);
  assert.ok(Date.now() - w.stored.at(-1).sessions.main.seenAt < day);
});

test("a tab that does not answer beside one that signs out is reported, not hidden", async () => {
  const posts = [];
  const fetch = async (url, options) => { if (url.startsWith("http://127.0.0.1")) posts.push(url); return signedIn(url, options); };
  const w = worker(sessionReader, fetch, undefined, {
    tabs: [{ id: 1, url: "https://platform.claude.com/" }, { id: 2, url: "https://platform.claude.com/" }],
    executeScript: async ({ target }) => {
      if (target.tabId === 1) throw new Error("frozen");
      return [{ result: { status: 401, body: null } }];
    },
  });
  await vm.runInContext("poll()", w.context);
  const { console: credits } = w.sessions.at(-1).status;
  assert.equal(credits.state, "ok");
  assert.equal(credits.unchecked, 1);
  assert.ok(!posts.some(url => url.endsWith("/v1/status")), "no global sign-out");
  assert.deepEqual(w.injections.map(injection => injection.target.tabId), [1, 2]);
});

test("a signed-out main session does not sign out a container whose tab is closed", async () => {
  const posts = [];
  const signedOut = async (url, options) => {
    if (url.startsWith("http://127.0.0.1")) { posts.push(url); return { ok: true, status: 204, headers: new Headers() }; }
    return { ok: false, status: 401 };
  };
  const recent = { at: Date.now(), reconciledAt: Date.now(), daily: {} };
  const minuteAgo = Date.now() - 60000;
  // A container listed its pool a minute ago; the main session's pool is its own.
  let w = worker(sessionReader, signedOut);
  w.context.chrome.storage.local.get = async () => ({ cache: { container: { ...recent }, main: { ...recent } },
    sessions: { container: { seenAt: minuteAgo, elsewhereAt: minuteAgo }, main: { seenAt: minuteAgo } } });
  await vm.runInContext("poll()", w.context);
  assert.equal(w.sessions.at(-1).status.console.state, "signed_out");
  assert.ok(!posts.some(url => url.endsWith("/v1/status")), "no global sign-out while a container is unknown");
  assert.deepEqual(Object.keys(w.stored.at(-1).cache), ["container"]);

  // With only main-session pools, the sign-out is verified and sent.
  posts.length = 0;
  w = worker(sessionReader, signedOut);
  w.context.chrome.storage.local.get = async () => ({ cache: { main: { ...recent } }, sessions: { main: { seenAt: minuteAgo } } });
  await vm.runInContext("poll()", w.context);
  assert.ok(posts.some(url => url.endsWith("/v1/status")));
  assert.deepEqual(w.stored.at(-1).cache, {});
});

// teamReader models two accounts that share a team: the main session lists
// the team and a personal pool; the container lists the team and its own.
const teamReader = async (read, now, cache, post, pools) => {
  const answer = await read("https://platform.claude.com/api/organizations");
  if (answer.status === 401) return { status: "signed_out", payloads: [] };
  const listed = answer.body?.container ? ["team", "container"] : ["team", "personal"];
  for (const pool of listed) {
    if (pools.read.has(pool)) continue;
    pools.seen.add(pool);
    pools.read.add(pool);
  }
  return { status: "ok", payloads: [], listed, failures: [] };
};

test("a team pool shared with a container survives the container closing and the main session signing out", async () => {
  const posts = [];
  let mainSignedIn = true;
  const fetch = async url => {
    if (url.startsWith("http://127.0.0.1")) { posts.push(url); return { ok: true, status: 204, headers: new Headers() }; }
    return mainSignedIn ? { ok: true, status: 200, json: async () => ({}) } : { ok: false, status: 401 };
  };
  const recent = { at: Date.now(), reconciledAt: Date.now(), daily: {} };
  let cache = { team: { ...recent }, personal: { ...recent }, container: { ...recent } };
  let sessions = {};
  // Poll 1: main session and an open container tab, both reading the team.
  let w = worker(teamReader, fetch, undefined, {
    tabs: [{ id: 1, url: "https://platform.claude.com/" }],
    executeScript: async () => [{ result: { status: 200, body: { container: true } } }],
  });
  w.context.chrome.storage.local.get = async () => ({ cache, sessions });
  await vm.runInContext("poll()", w.context);
  ({ cache, sessions } = w.stored.at(-1));
  assert.ok(Number.isFinite(sessions.team.elsewhereAt), "the container's listing of the team is recorded");
  assert.ok(!Number.isFinite(sessions.personal.elsewhereAt));

  // Poll 2: the container tab is closed and the main session signs out.
  mainSignedIn = false;
  w = worker(teamReader, fetch);
  w.context.chrome.storage.local.get = async () => ({ cache, sessions });
  await vm.runInContext("poll()", w.context);
  assert.deepEqual(Object.keys(w.stored.at(-1).cache).sort(), ["container", "team"]);
  assert.ok(!posts.some(url => url.endsWith("/v1/status")), "no global sign-out");
});

test("a failed read with a Console tab open does not hide a later sign-out", async () => {
  const posts = [];
  let state = "failing";
  const fetch = async (url, options) => {
    if (url.startsWith("http://127.0.0.1")) { posts.push([url, options.body]); return { ok: true, status: 204, headers: new Headers() }; }
    return { ok: true, status: 200, json: async () => ({}) };
  };
  const reader = async (_request, _now, cache) => {
    if (state === "failing") throw Object.assign(new Error("Synthetic: the daily costs do not match the spend yet."), { listed: ["only"] });
    if (state === "signed_out") return { status: "signed_out" };
    cache.only = { at: Date.now(), reconciledAt: Date.now(), daily: {} };
    return { status: "ok", payloads: [], failures: [], listed: ["only"] };
  };
  let cache = {}, sessions = {};
  for (state of ["failing", "ok", "signed_out"]) {
    const w = worker(reader, fetch, undefined, {
      tabs: [{ id: 1, url: "https://platform.claude.com/" }],
      executeScript: async () => [{ result: { status: 200, body: {} } }],
    });
    w.context.chrome.storage.local.get = async () => ({ cache, sessions });
    await vm.runInContext("poll()", w.context);
    ({ cache, sessions } = w.stored.at(-1));
  }
  assert.deepEqual(Object.keys(cache), []);
  assert.ok(posts.some(([url, body]) => url.endsWith("/v1/status") && /signed_out/.test(body)), "Clawmeter was not told of the sign-out");
});

test("a cost refresh and a failed container read still record the container's pools", async () => {
  const posts = [];
  let mainSignedIn = true;
  const fetch = async url => {
    if (url.startsWith("http://127.0.0.1")) { posts.push(url); return { ok: true, status: 204, headers: new Headers() }; }
    return mainSignedIn ? { ok: true, status: 200, json: async () => ({}) } : { ok: false, status: 401 };
  };
  // The main session lists the team and refreshes its costs, which rewrites
  // the cache entry. The container lists the team and a pool whose read
  // fails, so its reader throws.
  const reader = async (read, now, cache, post, pools) => {
    const answer = await read("https://platform.claude.com/api/organizations");
    if (answer.status === 401) return { status: "signed_out", payloads: [] };
    if (answer.body?.container) {
      const error = new Error("Claude Console request failed");
      error.listed = ["team", "broken"];
      throw error;
    }
    cache.team = { at: Date.now(), reconciledAt: Date.now(), daily: {} };
    pools.seen.add("team");
    pools.read.add("team");
    return { status: "ok", payloads: [{ name: "Team", balance: 1, currency: "USD" }], listed: ["team", "personal"], failures: [] };
  };
  let w = worker(reader, fetch, undefined, {
    tabs: [{ id: 1, url: "https://platform.claude.com/" }],
    executeScript: async () => [{ result: { status: 200, body: { container: true } } }],
  });
  await vm.runInContext("poll()", w.context);
  let { cache, sessions } = w.stored.at(-1);
  assert.ok(Number.isFinite(sessions.team.elsewhereAt));
  // A second poll refreshes the team's costs with the container closed.
  w = worker(reader, fetch);
  w.context.chrome.storage.local.get = async () => ({ cache, sessions });
  await vm.runInContext("poll()", w.context);
  ({ cache, sessions } = w.stored.at(-1));
  assert.ok(Number.isFinite(sessions.team.elsewhereAt), "a cost refresh keeps the container's record");
  // Then the main session signs out: the team stays, and no sign-out is sent.
  mainSignedIn = false;
  w = worker(reader, fetch);
  w.context.chrome.storage.local.get = async () => ({ cache, sessions });
  await vm.runInContext("poll()", w.context);
  assert.ok("team" in w.stored.at(-1).cache);
  assert.ok(!posts.some(url => url.endsWith("/v1/status")), "no global sign-out");
});

test("a pool a container lists but cannot read yet is remembered for a week", async () => {
  const posts = [];
  const fetch = async url => {
    if (url.startsWith("http://127.0.0.1")) { posts.push(url); return { ok: true, status: 204, headers: new Headers() }; }
    return { ok: false, status: 401 };
  };
  // The main session is signed out; the container lists a pool whose read fails.
  const reader = async read => {
    const answer = await read("https://platform.claude.com/api/organizations");
    if (answer.status === 401) return { status: "signed_out", payloads: [] };
    const error = new Error("Claude Console request failed");
    error.listed = ["fresh"];
    throw error;
  };
  let w = worker(reader, fetch, undefined, {
    tabs: [{ id: 1, url: "https://platform.claude.com/" }],
    executeScript: async () => [{ result: { status: 200, body: [] } }],
  });
  await vm.runInContext("poll()", w.context);
  let { cache, sessions } = w.stored.at(-1);
  assert.ok(Number.isFinite(sessions.fresh?.elsewhereAt), "the listing is recorded without a cost entry");
  // The container closes: no global sign-out while its pool is remembered.
  w = worker(reader, fetch);
  w.context.chrome.storage.local.get = async () => ({ cache, sessions });
  await vm.runInContext("poll()", w.context);
  assert.ok(!posts.some(url => url.endsWith("/v1/status")));
  // A week later the record expires and the sign-out is sent.
  const week = 8 * 24 * 60 * 60 * 1000;
  sessions = { fresh: { seenAt: Date.now() - week, elsewhereAt: Date.now() - week } };
  w = worker(reader, fetch);
  w.context.chrome.storage.local.get = async () => ({ cache: {}, sessions });
  await vm.runInContext("poll()", w.context);
  assert.deepEqual(w.stored.at(-1).sessions, {});
  assert.ok(posts.some(url => url.endsWith("/v1/status")));
});

test("an empty or malformed injected tab result is not treated as a signed-out session", async () => {
  for (const result of [[], [{ result: null }], [{ result: { status: "401", body: null } }]]) {
    const w = worker(async () => ({ status: "ok", payloads: [] }), undefined, undefined,
      { executeScript: async () => result });
    await assert.rejects(w.context.readInTab({ id: 1 }, "https://claude.ai/api/organizations"),
      /Tab did not answer/);
  }
});

test("a tab with an HTTP response retains its actual status for the polling decision", async () => {
  const replies = [{ result: { status: 503, body: null } }];
  let calls = 0;
  const w = worker(async () => ({ status: "ok", payloads: [] }), undefined, undefined,
    { executeScript: async () => { calls++; return replies; } });
  const result = await w.context.readInTab({ id: 1 }, "https://claude.ai/api/organizations");
  assert.equal(result.status, 503);
  assert.equal(result.body, null);
  assert.equal(calls, 1);
});

test("post says what Clawmeter did with a reading", async () => {
  const reply = (status, ignored) => async () => ({ ok: status < 300, status, headers: new Headers(ignored ? { "Clawmeter-Reading": "ignored" } : {}) });
  for (const [fetch, want] of [[reply(204), "saved"], [reply(204, true), "ignored"], [reply(400), "rejected"],
    [reply(403), "rejected"], [reply(401), "foreign"], [reply(500), "failed"], [async () => { throw new TypeError("Failed to fetch"); }, "unreachable"]]) {
    const { context } = worker(async () => ({ status: "ok", payloads: [] }), fetch);
    assert.equal(await context.post("/v1/resets", {}), want);
  }
});

test("the icon greys while Clawmeter is down and badges only refusals that persist", () => {
  const { context } = worker(async () => ({ status: "ok", payloads: [] }));
  const quiet = { off: false, problem: "" };
  const signal = (delivery, previous, claude = { state: "ok", accounts: [] }) =>
    JSON.parse(JSON.stringify(context.signal({ delivery, claude }, previous)));
  assert.deepEqual(signal(["saved"]), quiet);
  // A closed claude.ai tab or a sign-out is for the popup, not the toolbar.
  assert.deepEqual(signal(["saved"], undefined, { state: "no_tab" }), quiet);
  assert.deepEqual(signal([], undefined, { state: "signed_out" }), quiet);
  assert.deepEqual(signal(["saved", "unreachable"]), { off: true, problem: "The Clawmeter app isn't running" });
  // Another OS user's Clawmeter holds the port; this user can't fix that here.
  assert.deepEqual(signal(["foreign"]), { off: true, problem: "Another user's Clawmeter is answering on this computer" });
  // One refusal, such as a reading that waited out a laptop's sleep, is not shown.
  assert.deepEqual(signal(["rejected"]), quiet);
  assert.deepEqual(signal(["rejected"], { refusals: 1 }), quiet);
  assert.deepEqual(signal(["saved", "rejected"], { refusals: 2 }),
    { off: false, problem: "Update the Clawmeter app; it can't read this browser's readings" });
  assert.deepEqual(signal(["failed"], { refusals: 2 }), { off: false, problem: "The Clawmeter app couldn't save readings" });
  // A reading Clawmeter can't read outranks one it couldn't save, in either order.
  const update = { off: false, problem: "Update the Clawmeter app; it can't read this browser's readings" };
  assert.deepEqual(signal(["failed", "rejected"], { refusals: 2 }), update);
  assert.deepEqual(signal(["rejected", "failed"], { refusals: 2 }), update);
  // A check that sent nothing keeps what the last one found; one Clawmeter
  // accepted clears it.
  const status = { delivery: [], claude: { state: "no_tab" } };
  assert.deepEqual(JSON.parse(JSON.stringify(context.signal(status, { refusals: 3, refused: "failed" }))),
    { off: false, problem: "The Clawmeter app couldn't save readings" });
  assert.equal(status.refusals, 3);
  assert.deepEqual(JSON.parse(JSON.stringify(context.signal({ delivery: [] }, { off: true }))),
    { off: true, problem: "The Clawmeter app isn't running" });
  status.delivery = ["ignored"];
  assert.deepEqual(JSON.parse(JSON.stringify(context.signal(status, { off: "unreachable", refusals: 3, refused: "failed" }))), quiet);
  assert.equal(status.off, "");
  assert.equal(status.refused, undefined);
  assert.equal(status.refusals, 0);
});

test("toolbar offline projection takes precedence over a simultaneous three-strike refusal", () => {
  const { context } = worker(async () => { throw new Error("unexpected read"); });
  const status = { delivery: ["failed", "unreachable", "foreign"] };
  const result = context.signal(status, { refusals: 2 });
  assert.equal(status.refusals, 3);
  assert.equal(result.off, true);
  assert.equal(result.problem, "Another user's Clawmeter is answering on this computer");
});

test("toolbar sets matching 16 and 32 pixel assets for offline and normal states", async () => {
  const { context } = worker(async () => { throw new Error("unexpected read"); });
  const paths = [];
  context.chrome.action.setIcon = async ({ path }) => paths.push({ 16: path[16], 32: path[32] });
  await context.showSignal({ off: true, problem: "fixture offline" });
  await context.showSignal({ off: false, problem: "" });
  assert.deepEqual(paths, [
    { 16: "icons/icon-16-off.png", 32: "icons/icon-32-off.png" },
    { 16: "icons/icon-16.png", 32: "icons/icon-32.png" },
  ]);
});

test("checks keep the icon and badge across checks that send nothing", async () => {
  let code = 500, send = true;
  const w = worker(async () => ({ status: "ok", payloads: [] }), async () => ({ ok: code < 300, status: code, headers: new Headers() }),
    async (read, now, post) => { if (send) await post({}); return { status: "ok", payloads: [], accounts: [] }; });
  await tick();
  const shown = () => ({ badge: w.badges.at(-2), title: w.badges.at(-1), icon: w.icons.at(-1) });
  for (let i = 0; i < 3; i++) await w.context.poll();
  assert.equal(w.sessions.at(-1).status.refusals, 3);
  const refused = { badge: "!", title: "The Clawmeter app couldn't save readings", icon: "icons/icon-16.png" };
  assert.deepEqual(shown(), refused);
  // The source closes: nothing is sent, and the cause is not reinvented.
  send = false;
  await w.context.poll();
  assert.deepEqual(shown(), refused);
  send = true;
  code = 204;
  await w.context.poll();
  assert.deepEqual(shown(), { badge: "", title: "Clawmeter", icon: "icons/icon-16.png" });
  w.context.fetch = async () => { throw new TypeError("Failed to fetch"); };
  await w.context.poll();
  const down = { badge: "", title: "The Clawmeter app isn't running", icon: "icons/icon-16-off.png" };
  assert.deepEqual(shown(), down);
  // Sending nothing is not proof the app came back.
  send = false;
  await w.context.poll();
  assert.deepEqual(shown(), down);
  assert.equal(w.sessions.at(-1).status.off, "unreachable");
});

test("poll still refreshes the toolbar when session storage refuses a write", async () => {
  const w = worker(async () => ({ status: "ok", payloads: [] }));
  await tick();
  const save = w.context.chrome.storage.session.set;
  w.context.chrome.storage.session.set = async () => { throw new Error("Synthetic session quota"); };
  await w.context.poll();
  assert.equal(w.sessions.length, 0);
  assert.equal(w.icons.at(-1), "icons/icon-16.png");
  assert.equal(w.badges.at(-1), "Clawmeter");
  w.context.chrome.storage.session.set = save;
  await w.context.poll();
  assert.ok(w.sessions.at(-1)?.status);
});

test("poll saves status even when the toolbar API refuses to update", async () => {
  const w = worker(async () => ({ status: "ok", payloads: [] }));
  await tick();
  const show = w.context.chrome.action.setIcon;
  w.context.chrome.action.setIcon = async () => { throw new Error("Synthetic toolbar failure"); };
  await w.context.poll();
  assert.ok(w.sessions.at(-1)?.status);
  assert.equal(w.icons.length, 0);
  w.context.chrome.action.setIcon = show;
  await w.context.poll();
  assert.equal(w.icons.at(-1), "icons/icon-16.png");
  assert.equal(w.sessions.length, 2);
});

test("install forgets the claude.ai flag earlier versions kept", async () => {
  const w = worker(async () => ({ status: "ok", payloads: [] }));
  await tick();
  w.listeners.install();
  await tick();
  assert.deepEqual(w.removed, ["claudeRead"]);
});

test("open-claude opens a pinned background tab and reads it once it has loaded", async () => {
  let reads = 0;
  const w = worker(async () => { reads++; return { status: "ok", payloads: [] }; });
  await tick();
  const replies = [];
  assert.equal(w.listeners.message("open-claude", { id: "self" }, value => replies.push(value)), true);
  await tick();
  assert.deepEqual(JSON.parse(JSON.stringify(w.opened)), [{ url: "https://claude.ai/", pinned: true, active: false }]);
  const before = reads;
  w.listeners.updated(8, { status: "complete" });
  w.listeners.updated(7, { status: "loading" });
  await tick();
  assert.equal(reads, before);
  w.listeners.updated(7, { status: "complete" });
  for (let i = 0; i < 10 && !replies.length; i++) await tick();
  assert.equal(reads, before + 1);
  assert.deepEqual(replies, [true]);
  assert.equal(w.listeners.updated, null);
});

test("open-claude does not wait when the new tab finished loading before the listener", async () => {
  const w = worker(async () => ({ status: "ok", payloads: [] }));
  await tick();
  // The tab is already complete when its state is looked at, and no
  // completion event ever arrives for it.
  w.context.chrome.tabs.get = async id => ({ id, status: "complete", url: "https://claude.ai/new" });
  const replies = [];
  assert.equal(w.listeners.message("open-claude", { id: "self" }, value => replies.push(value)), true);
  for (let i = 0; i < 20 && !replies.length; i++) await tick();
  assert.deepEqual(replies, [true], "open-claude waited for a completion event that already happened");
  assert.equal(w.listeners.updated, null, "the completion listener was left in place");
});

test("open-claude does not take a tab that is still blank for a loaded one", async () => {
  const w = worker(async () => ({ status: "ok", payloads: [] }));
  await tick();
  w.context.chrome.tabs.get = async id => ({ id, status: "complete", url: "" });
  const replies = [];
  w.listeners.message("open-claude", { id: "self" }, value => replies.push(value));
  for (let i = 0; i < 20; i++) await tick();
  assert.deepEqual(replies, [], "a blank tab was read before claude.ai had loaded");
  w.listeners.updated(7, { status: "complete" });
  for (let i = 0; i < 20 && !replies.length; i++) await tick();
  assert.deepEqual(replies, [true]);
});

test("open-claude reads the new tab even when a check was already running", async () => {
  let reads = 0, release;
  const w = worker(async () => {
    reads++;
    if (reads === 1) await new Promise(resolve => { release = resolve; });
    return { status: "ok", payloads: [] };
  });
  await tick();
  void w.context.poll();
  await tick();
  assert.equal(reads, 1);
  const replies = [];
  w.listeners.message("open-claude", { id: "self" }, value => replies.push(value));
  await tick();
  w.listeners.updated(7, { status: "complete" });
  await tick();
  assert.equal(reads, 1);
  release();
  for (let i = 0; i < 20 && !replies.length; i++) await tick();
  assert.equal(reads, 2);
  assert.deepEqual(replies, [true]);
});

test("open-claude finishes when the new tab never sends a completion event", async () => {
  let reads = 0;
  const w = worker(async () => { reads++; return { status: "ok", payloads: [] }; });
  await tick();
  const response = new Promise(resolve => {
    assert.equal(w.listeners.message("open-claude", { id: "self" }, resolve), true);
  });
  await tick();
  assert.equal(reads, 0);
  assert.equal(typeof w.listeners.updated, "function");
  assert.equal(w.timers.size, 1);
  const [id, expire] = w.timers.entries().next().value;
  w.timers.delete(id);
  expire();
  assert.equal(await response, true);
  assert.equal(reads, 1);
  assert.equal(w.listeners.updated, null);
});

test("open-claude reports tab creation failure without starting a read", async () => {
  let reads = 0;
  const w = worker(async () => { reads++; return { status: "ok", payloads: [] }; });
  await tick();
  w.context.chrome.tabs.create = async () => { throw new Error("Synthetic tab creation failure"); };
  const response = new Promise(resolve => {
    assert.equal(w.listeners.message("open-claude", { id: "self" }, resolve), true);
  });
  assert.equal(await response, false);
  assert.equal(reads, 0);
  assert.equal(w.listeners.updated, undefined);
  assert.equal(w.timers.size, 0);
});

test("a copy without a pairing file sends no token", async () => {
  const headers = [];
  const w = worker(async (getJSON, now, cache, post) => { await post({}); return { status: "ok", payloads: [] }; },
    async (url, options) => {
      if (url.startsWith("chrome-extension://")) throw new TypeError("Failed to fetch");
      if (url.startsWith("http://127.0.0.1")) headers.push(options.headers);
      return { ok: true, status: 204, headers: new Headers(), json: async () => [] };
    });
  await w.context.poll();
  assert.ok(headers.length);
  assert.ok(headers.every(sent => !("Clawmeter-Token" in sent)));
});

test("reset counts include starts but exclude ends and paused grants at the poll time", async () => {
  const { readResets } = require("./resets.js");
  const at = Date.parse("2026-11-01T12:00:00Z");
  const before = "2026-11-01T11:00:00Z", after = "2026-11-01T13:00:00Z";
  const now = new Date(at).toISOString();
  const grants = [
    { resets_left: 2, starts_at: now, ends_at: after, paused: false },
    { resets_left: 3, starts_at: before, ends_at: now, paused: false },
    { resets_left: 4, starts_at: before, ends_at: after, paused: true },
  ];
  const get = async url => ({ status: 200, body: url.endsWith("/api/organizations")
    ? [{ id: "fixture-team", name: "Fixture team" }]
    : url.includes("/usage?") ? { cedar_ember: { eligible: true, grants } } : {} });
  const posted = [];
  const result = await readResets(get, at, async reading => { posted.push(reading); return "saved"; });
  assert.equal(result.accounts[0].resets, 2);
  assert.deepEqual(posted.map(reading => reading.grants), [grants]);
});

test("explicitly ineligible reset offers publish a known zero", async () => {
  const { readResets } = require("./resets.js");
  const get = async url => ({ status: 200, body: url.endsWith("/api/organizations")
    ? [{ id: "fixture-team", name: "Fixture team" }]
    : url.includes("/usage?") ? { cedar_ember: { eligible: false } } : {} });
  const posted = [];
  const result = await readResets(get, Date.parse("2026-11-01T12:00:00Z"),
    async reading => { posted.push(reading); return "saved"; });
  assert.deepEqual(posted.map(reading => reading.grants), [[]]);
  assert.deepEqual(result.accounts, [{ name: "Fixture team", resets: 0, fableResets: 0, delivery: "saved" }]);
});

test("a restarted worker keeps the hourly renewal lookup", async () => {
  const { readResets } = require("./resets.js");
  const reads = [];
  const executeScript = async ({ args: [url] }) => {
    const path = new URL(url).pathname;
    reads.push(path);
    if (path === "/api/organizations") return [{ result: { status: 200, body: [{ uuid: "org-a", name: "A" }] } }];
    if (path.startsWith("/api/quirky-lollipop/")) {
      return [{ result: { status: 200, body: { status: "linked", next_grant_at: "2099-01-01T00:00:00Z" } } }];
    }
    return [{ result: { status: 200, body: { cedar_ember: { eligible: true, grants: [] } } } }];
  };
  const first = worker(async () => ({ status: "ok", payloads: [], failures: [] }), undefined, readResets, { tabs: [{ id: 1 }], executeScript });
  await vm.runInContext("poll()", first.context);
  // The browser stops the worker between checks; session storage outlives it.
  const second = worker(async () => ({ status: "ok", payloads: [], failures: [] }), undefined, readResets, { tabs: [{ id: 1 }], executeScript });
  second.sessions.push(...first.sessions);
  await vm.runInContext("poll()", second.context);
  assert.equal(reads.filter(path => path.startsWith("/api/quirky-lollipop/")).length, 1);
});

test("a failed cost-cache write still saves the status and renewal lookups", async () => {
  const { readResets } = require("./resets.js");
  const executeScript = async ({ args: [url] }) => {
    const path = new URL(url).pathname;
    if (path === "/api/organizations") return [{ result: { status: 200, body: [{ uuid: "org-a", name: "A" }] } }];
    if (path.startsWith("/api/quirky-lollipop/")) {
      return [{ result: { status: 200, body: { status: "linked", next_grant_at: "2099-01-01T00:00:00Z" } } }];
    }
    return [{ result: { status: 200, body: { cedar_ember: { eligible: true, grants: [] } } } }];
  };
  const w = worker(async () => ({ status: "ok", payloads: [], failures: [] }), undefined, readResets, { tabs: [{ id: 1 }], executeScript });
  w.context.chrome.storage.local.set = async () => { throw new Error("quota"); };
  await vm.runInContext("poll()", w.context);
  const saved = w.sessions.at(-1);
  assert.ok(saved.status);
  assert.deepEqual(saved.resetLinks.map(([id]) => id), ["org-a"]);
});

test("another user's app takes precedence over a concurrent local outage", () => {
  const { context } = worker(async () => ({ status: "ok", payloads: [] }));
  for (const delivery of [["unreachable", "foreign"], ["foreign", "unreachable"]]) {
    const result = JSON.parse(JSON.stringify(context.signal({ delivery })));
    assert.deepEqual(result, {
      off: true, problem: "Another user's Clawmeter is answering on this computer",
    });
  }
});

test("a successful local delivery clears both a prior outage and a refusal streak", () => {
  const { context } = worker(async () => ({ status: "ok", payloads: [] }));
  const status = { delivery: ["saved"] };
  const previous = { off: "unreachable", refused: "failed", refusals: 5 };
  const result = JSON.parse(JSON.stringify(context.signal(status, previous)));
  assert.deepEqual(result, { off: false, problem: "" });
  assert.equal(status.off, "");
  assert.equal(status.refused, undefined);
  assert.equal(status.refusals, 0);
});

test("the worker loads newer files once, and goes on checking when that did not help", async () => {
  let installed = "source", reloads = 0, polls = 0, local = {};
  const w = worker(async () => { polls++; return { status: "ok", payloads: [], failures: [] }; }, async url => {
    if (url.endsWith("/background.js")) {
      if (installed === null) throw new Error("the folder is being replaced");
      return { text: async () => `"use strict";\nconst build = "${installed}";\n` };
    }
    return { ok: true, status: 204, headers: new Headers(), json: async () => ({}) };
  });
  w.context.chrome.runtime.reload = () => { reloads++; };
  w.context.chrome.storage.local.get = async () => ({ ...local });
  w.context.chrome.storage.local.set = async value => { local = { ...local, ...value }; };
  const minute = async () => {
    w.listeners.alarm({ name: "poll" });
    for (let i = 0; i < 40; i++) await tick();
    return [reloads, polls];
  };
  assert.deepEqual(await minute(), [0, 1], "the same files");
  installed = null;
  assert.deepEqual(await minute(), [0, 2], "files that cannot be read");
  installed = "aa11";
  assert.deepEqual(await minute(), [1, 2], "newer files: reload instead of a check");
  assert.deepEqual(await minute(), [1, 3], "the reload did not help: no second one");
  installed = "bb22";
  assert.deepEqual(await minute(), [2, 3], "the next version gets its own reload");
});

test("the worker says which build it runs", () => {
  const w = worker(async () => ({ status: "ok", payloads: [] }));
  let said;
  w.listeners.message("build", { id: "self" }, value => { said = value; });
  assert.equal(said, "source");
});

test("an organization no session can read is listed once with its reason, however many tabs try it", async () => {
  const { readConsole } = require("./console.js");
  const { readResets } = require("./resets.js");
  const console = { "/api/organizations": [{ uuid: "good", name: "Good", capabilities: ["api"] }, { uuid: "bad", name: "Bad", capabilities: ["api"] }],
    "/api/organizations/good/prepaid/credits": { amount: 100, amount_without_scoped_credits: 100, currency: "usd" },
    "/api/organizations/good/current_spend": { amount: 0, resets_at: "2099-01-01T00:00:00Z" },
    "/api/console/organizations/good/workspaces": [], "/api/organizations/good/workspaces/default/usage_cost": { costs: {} } };
  const claude = { "/api/organizations": [{ uuid: "good", name: "Good" }, { uuid: "bad", name: "Bad" }],
    "/api/organizations/good/usage": { cedar_ember: { grants: [] } } };
  const answer = address => {
    const { origin, pathname } = new URL(address);
    const body = (origin === "https://claude.ai" ? claude : console)[pathname];
    return body ? { status: 200, body } : { status: 500, body: null };
  };
  const fetch = async address => {
    if (address.startsWith("http://127.0.0.1")) return { ok: true, status: 204, headers: new Headers() };
    const { status, body } = answer(address);
    return { ok: status === 200, status, json: async () => body };
  };
  const w = worker(readConsole, fetch, readResets, {
    tabs: [{ id: 1 }, { id: 2 }, { id: 3, url: "https://platform.claude.com/a" }, { id: 4, url: "https://platform.claude.com/b" }],
    executeScript: async ({ args: [address] }) => [{ result: answer(address) }] });
  await vm.runInContext("poll()", w.context);
  const { status } = w.sessions.at(-1);
  assert.deepEqual(status.console.pools.map(pool => pool.name), ["Good"]);
  assert.deepEqual(status.console.failures, [{ name: "Bad", error: "Claude Console request failed", status: 500, part: "balance" }]);
  assert.deepEqual(status.claude.accounts.map(({ name, error, status }) => [name, error, status]),
    [["Good", undefined, undefined], ["Bad", "Claude request failed", 500]]);
});

test("an organization one tab could not read and the next could is not a failure", async () => {
  let reads = 0;
  const w = worker(async (getJSON, now, cache, post, pools) => {
    if (reads++ === 0) throw Object.assign(new Error("Claude Console request failed"), { listed: ["p"], failures: [{ pool: "p", name: "Team", error: "Claude Console request failed", status: 500 }] });
    pools.read.add("p");
    return { status: "ok", payloads: [{ name: "Team", balance: 1, currency: "USD" }], listed: ["p"], failures: [] };
  }, undefined, undefined, { tabs: [{ id: 3, url: "https://platform.claude.com/" }] });
  await vm.runInContext("poll()", w.context);
  const { status } = w.sessions.at(-1);
  assert.deepEqual(status.console.failures, []);
  assert.deepEqual(status.console.pools.map(pool => pool.name), ["Team"]);
});

test("a page instead of data leaves nothing of itself in the status", async () => {
  const { readConsole } = require("./console.js");
  const w = worker(readConsole, async () => ({ ok: true, status: 200, headers: new Headers(), json: async () => JSON.parse("<secret-fixture>") }));
  await vm.runInContext("poll()", w.context);
  assert.deepEqual(w.sessions.at(-1).status.console, { state: "error", error: "Unreadable answer", part: "organizations" });
});

test("an account without resets that one tab could read is not listed as failed", async () => {
  const { readResets } = require("./resets.js");
  const w = worker(async () => ({ status: "ok", payloads: [], failures: [] }), undefined, readResets, {
    tabs: [{ id: 1 }, { id: 2 }], executeScript: async ({ target, args: [url] }) => [{ result: url.endsWith("/api/organizations")
      ? { status: 200, body: [{ uuid: "team", name: "Team" }] } : target.tabId === 1 ? { status: 500, body: null } : { status: 200, body: {} } }] });
  await vm.runInContext("poll()", w.context);
  assert.deepEqual(w.sessions.at(-1).status.claude, { state: "ok", unchecked: 0, accounts: [] });
});

test("a second member's resets and Duet bonus are read when the first member has none", async () => {
  const { readResets } = require("./resets.js");
  const sent = [];
  const grant = { resets_left: 2, starts_at: "2026-01-01T00:00:00Z", ends_at: "2099-01-01T00:00:00Z", paused: false };
  const w = worker(async () => ({ status: "ok", payloads: [], failures: [] }), async (url, options) => {
    if (options?.body) sent.push([new URL(url).pathname, JSON.parse(options.body)]);
    return { ok: true, status: 204, headers: new Headers() };
  }, readResets, { tabs: [{ id: 1 }, { id: 2 }], executeScript: async ({ target, args: [url] }) => [{ result: url.endsWith("/api/organizations")
    ? { status: 200, body: [{ uuid: "team", name: "Team" }] } : url.includes("link-state") ? { status: 404, body: null }
      : { status: 200, body: target.tabId === 1 ? {} : { cedar_ember: { grants: [grant] }, maple_sundial: { state: "live" } } } }] });
  await vm.runInContext("poll()", w.context);
  assert.deepEqual(w.sessions.at(-1).status.claude.accounts.map(account => [account.name, account.resets]), [["Team", 2]]);
  assert.equal(sent.filter(([path]) => path === "/v1/resets").length, 1);
  assert.deepEqual(sent.filter(([path]) => path === "/v1/duet-bonus").map(([, body]) => body.bonus), [null, { state: "live" }]);
});

test('tab provider transport returns fixed reason for a redirect or non-JSON without raw data',async()=>{
  const w=worker(async()=>({status:'ok',payloads:[]}));const source=vm.runInContext('readInPage.toString()',w.context);
  for(const [response,reason] of [[{type:'opaqueredirect',status:0,ok:false},'Redirected'],[{status:200,ok:true,json:async()=>{throw new SyntaxError('secret-fixture')}},'Unreadable answer']]){
    const page=vm.createContext({AbortSignal:{timeout:ms=>({ms})},fetch:async(_url,options)=>{assert.equal(options.redirect,'manual');return response;}});
    assert.deepEqual(JSON.parse(JSON.stringify(await vm.runInContext(`(${source})("https://claude.ai/api/organizations")`,page))),{reason});
  }
});

test('worker redirect and unknown error never leak the answer or raw error into popup status',async()=>{
  const {readConsole}=require('./console.js');
  const w=worker(readConsole,async()=>({type:'opaqueredirect',status:0,ok:false}));await vm.runInContext('poll()',w.context);
  assert.equal(w.sessions.at(-1).status.console.error,'Redirected');
  assert.deepEqual(JSON.parse(JSON.stringify(vm.runInContext(`problem({message:"private-fixture",part:"private-fixture",currency:"private-fixture"})`,w.context))),{error:'Unknown error'});
});

test("a version seen before loads by itself again once other files have run in between", async () => {
  let installed = "aa11", reloads = 0;
  const local = {};
  const w = worker(async () => ({ status: "ok", payloads: [], failures: [] }), async () => ({ text: async () => `const build = "${installed}";\n` }));
  w.context.chrome.runtime.reload = () => { reloads++; };
  w.context.chrome.storage.local = { get: async () => ({ ...local }), set: async value => { Object.assign(local, value); }, remove: async key => { delete local[key]; } };
  // A reload that did not help is not tried again and again.
  for (let i = 0; i < 3; i++) await w.context.reloadIfReplaced();
  assert.equal(reloads, 1);
  // An older version that the person reloaded by hand runs now.
  installed = "source";
  await w.context.reloadIfReplaced();
  installed = "aa11";
  await w.context.reloadIfReplaced();
  assert.equal(reloads, 2);
});

test("billing pages that stayed open get a new relay when the extension reloads", async () => {
  for (const allowed of [true, false]) {
    const w = worker(async () => ({ status: "ok", payloads: [], failures: [] }), undefined, undefined,
      { tabs: [{ id: 5, url: "https://platform.openai.com/settings" }, { id: 6, url: "https://platform.openai.com/x", discarded: true }] });
    w.context.chrome.permissions = { contains: async () => allowed };
    w.context.chrome.scripting.getRegisteredContentScripts = async () => [];
    w.context.chrome.scripting.registerContentScripts = async () => {};
    w.listeners.install();
    await tick(); await tick();
    assert.deepEqual(JSON.parse(JSON.stringify(w.injections)), allowed ? [{ target: { tabId: 5 }, files: ["openai-relay.js"] }] : []);
  }
});

test('four-tab popup matrix: each known account has one value or fixed reason, or recovers in another session', async () => {
  const {readConsole}=require('./console.js'),{readResets}=require('./resets.js');
  const ids=['good','bad']; const consolePaths=['prepaid/credits','current_spend','workspaces','daily costs'];
  const reasons=['Redirected','Unreadable answer','Timeout','Not reached','Tab did not answer',401,429,500];
  const node=()=>({children:[],textContent:'',className:'',append(...n){this.children.push(...n)},after(){},setAttribute(){},replaceChildren(...n){this.children=n},addEventListener(){}});
  function rendered(status){
    const elements={},ctx=vm.createContext({document:{createElement:node,getElementById:id=>(elements[id]??=node())},chrome:{storage:{session:{get:async()=>({status}),onChanged:{addListener(){}}}},runtime:{sendMessage:async()=>true}},Intl,Date});
    vm.runInContext(readFileSync(require.resolve('./popup.js'),'utf8'),ctx);
    const flatten=n=>[n.textContent,...n.children.map(flatten)].filter(Boolean).join(' | ');
    return [...ctx.claude(status.claude),...ctx.credits(status.console)].map(flatten);
  }
  let cases=0;
  for(const site of ['claude','console'])for(const part of site==='claude'?['usage']:consolePaths)for(const reason of (site==='console'?[...reasons,403,404]:reasons))for(const recover of [false,true]){
    const answer=(address,tab)=>{
      const {origin,pathname}=new URL(address),claude=origin==='https://claude.ai';
      if(pathname==='/api/organizations')return {status:200,body:ids.map(id=>({uuid:id,name:(claude?'Chat ':'API ')+id,...(claude?{}:{capabilities:['api']})}))};
      const match=pathname.match(/organizations\/([^/]+)/); const id=match?.[1];
      const endpoint=pathname.endsWith('/usage')?'usage':pathname.endsWith('/prepaid/credits')?'prepaid/credits':pathname.endsWith('/current_spend')?'current_spend':pathname.endsWith('/usage_cost')?'daily costs':pathname.endsWith('/workspaces')?'workspaces':'optional';
      if(id==='bad'&&endpoint===part&&site===(claude?'claude':'console')&&(!recover||tab!==(claude?2:4))){
        return typeof reason==='number'?{status:reason,body:null}:reason==='Tab did not answer'?{unavailable:true}:{reason};
      }
      if(endpoint==='usage')return {status:200,body:{cedar_ember:{grants:[]}}};
      if(endpoint==='prepaid/credits')return {status:200,body:{amount:100,amount_without_scoped_credits:100,currency:'usd'}};
      if(endpoint==='current_spend')return {status:200,body:{amount:0,resets_at:'2099-01-01T00:00:00Z'}};
      if(endpoint==='workspaces')return {status:200,body:[]};if(endpoint==='daily costs')return {status:200,body:{costs:{}}};
      return {status:404,body:null};
    };
    const fetch=async address=>{
      if(address.startsWith('http://127.0.0.1'))return {ok:true,status:204,headers:new Headers()};
      if(address.includes('pairing.json'))return {json:async()=>({})};
      const r=answer(address,0);
      if(r.reason==='Redirected')return {type:'opaqueredirect',status:0,ok:false};
      if(r.reason==='Unreadable answer')return {ok:true,status:200,json:async()=>{throw new SyntaxError('private-fixture')}};
      if(r.reason==='Timeout')throw Object.assign(new Error('private-fixture'),{name:'AbortError'});
      if(r.reason==='Not reached'||r.unavailable)throw new Error('private-fixture');
      return {ok:r.status===200,status:r.status,json:async()=>r.body};
    };
    const w=worker(readConsole,fetch,readResets,{tabs:[{id:1},{id:2},{id:3,url:'https://platform.claude.com/a'},{id:4,url:'https://platform.claude.com/b'}],
      executeScript:async({target,args:[address]})=>{const r=answer(address,target.tabId);return r.unavailable?[]:[{result:r}];}});
    await vm.runInContext('poll()',w.context);const {status}=w.sessions.at(-1);
    const label=JSON.stringify({site,part,reason,recover});
    const accountRows=[...status.claude.accounts,...status.console.pools,...status.console.failures];
    // Billing that this person may not see leaves no row and no warning.
    const hidden=!recover&&reason===403&&['prepaid/credits','current_spend'].includes(part)?['API bad']:[];
    for(const name of ['Chat good','Chat bad','API good','API bad']) assert.equal(accountRows.filter(a=>a.name===name).length,hidden.includes(name)?0:1,label+' '+name);
    if(hidden.length){cases++;continue;}
    const failed=accountRows.find(a=>a.name===(site==='claude'?'Chat bad':'API bad'));
    assert.equal(Boolean(failed.error),!recover,label);
    if(!recover&&typeof reason==='number') assert.equal(failed.status,reason,label);
    if(!recover&&typeof reason==='string'&&reason!=='Tab did not answer') assert.equal(failed.error,reason,label);
    const rows=rendered(status);for(const name of ['Chat good','Chat bad','API good','API bad'])assert.equal(rows.filter(row=>row.includes(name)).length,1,label+' rendered '+name);
    assert.equal(JSON.stringify(status).includes('private-fixture'),false,label);cases++;
  }
  assert.equal(cases,96);
});

test('failed optional renewal/link requests do not invent missing accounts; failed lists cannot invent identities',async()=>{
  const {readConsole}=require('./console.js'),{readResets}=require('./resets.js');
  for(const listFails of [false,true]){
    const answer=(address)=>{
      const {origin,pathname}=new URL(address),claude=origin==='https://claude.ai';
      if(pathname==='/api/organizations')return listFails?{reason:'Redirected'}:{status:200,body:[{uuid:'known',name:claude?'Chat known':'API known',capabilities:['api']}]};
      if(pathname.includes('link-state'))return {reason:'Unreadable answer'};
      if(pathname.endsWith('/usage'))return {status:200,body:{cedar_ember:{grants:[]}}};
      if(pathname.endsWith('/prepaid/credits'))return {status:200,body:{amount:100,amount_without_scoped_credits:100,currency:'usd'}};
      if(pathname.endsWith('/current_spend'))return {status:200,body:{amount:0,resets_at:'2099-01-01T00:00:00Z'}};
      if(pathname.endsWith('/workspaces'))return {status:200,body:[]};if(pathname.endsWith('/usage_cost'))return {status:200,body:{costs:{}}};return {status:404,body:null};
    };
    const fetch=async address=>{if(address.startsWith('http://127.0.0.1'))return{ok:true,status:204,headers:new Headers()};if(address.includes('pairing.json'))return{json:async()=>({})}; const r=answer(address);if(r.reason==='Redirected')return{type:'opaqueredirect',status:0,ok:false};if(r.reason==='Unreadable answer')return{status:200,ok:true,json:async()=>{throw new SyntaxError('private-fixture')}};return{status:r.status,ok:r.status===200,json:async()=>r.body};};
    const w=worker(readConsole,fetch,readResets,{tabs:[{id:1},{id:2},{id:3,url:'https://platform.claude.com/a'},{id:4,url:'https://platform.claude.com/b'}],executeScript:async({args:[address]})=>[{result:answer(address)}]});await vm.runInContext('poll()',w.context);
    const {status}=w.sessions.at(-1);
    if(listFails){assert.equal(status.claude.state,'error');assert.equal(status.console.state,'error');assert.equal(status.claude.error,'Redirected');assert.equal(status.console.error,'Redirected');}
    else{assert.equal(status.claude.accounts.length,1);assert.equal(status.claude.accounts[0].name,'Chat known');assert.equal(status.claude.accounts[0].error,undefined);assert.equal(status.console.pools.length,1);assert.equal(status.console.failures.length,0);}
    assert.ok(!JSON.stringify(status).includes('private-fixture'));
  }
});

test("unread diagnostic status names only fixed words and a hashed pool, never provider values", async () => {
  const bad = "a".repeat(64), good = "b".repeat(64), posts = [];
  const w=worker(async (_get, _now, _cache, post, pools) => {
    pools.read.add(good);
    await post({pool:good,name:"Good",balance:5,currency:"USD"});
    return {status:"ok",payloads:[{pool:good,name:"Good",balance:5,currency:"USD"}],listed:[bad,good],
      failures:[{pool:bad,at:"2026-10-24T12:00:00.000Z",name:"SECRET_NAME",error:"Claude Console credit data changed format",part:"balance",field:"currency",problem:"missing",
        amounts:[987654321,987654322],currency:"ZZZ",raw:"SECRET_RAW"},
        {pool:"c".repeat(64),name:"Other",error:"Claude Console credit data changed format",part:"balance",field:"SECRET_FIELD",problem:"SECRET_PROBLEM"}]};
  },async (url,options) => {
    if(url.startsWith("http://127.0.0.1")) posts.push([url,JSON.parse(options.body)]);
    return {ok:true,status:204,headers:new Headers()};
  });
  await vm.runInContext("poll()",w.context);
  const message=posts.find(([url,body])=>url.endsWith("/v1/status") && body.status==="unread")?.[1];
  assert.ok(message);
  assert.equal(message.failures.length,1);
  assert.deepEqual({...message.failures[0],at:undefined},{pool:bad,part:"balance",field:"currency",problem:"missing",at:undefined});
  assert.equal(message.failures[0].at,"2026-10-24T12:00:00.000Z");
  assert.doesNotMatch(JSON.stringify(message),/SECRET_|987654321|987654322|ZZZ/);
  assert.deepEqual(w.sessions.at(-1).status.console.pools.map(p=>p.name),["Good"]);
});

test("no credits reaches Clawmeter as pool and time only, and an older Clawmeter's refusal is no problem", async () => {
  const pool = "d".repeat(64), posts = [];
  const w = worker(async (_get, _now, _cache, _post, pools, none) => {
    pools.read.add(pool);
    await none({ pool, observed_at: "2026-10-24T12:00:00.000Z" });
    return { status: "ok", payloads: [], listed: [pool], failures: [], noCredits: [{ pool, name: "Bea" }] };
  }, async (url, options) => {
    posts.push([url, JSON.parse(options.body)]);
    return { ok: false, status: 400, headers: new Headers() };
  });
  for (let i = 0; i < 3; i++) await vm.runInContext("poll()", w.context);
  assert.deepEqual(posts.find(([, body]) => body.status === "no_credits"),
    ["http://127.0.0.1:17344/v1/status", { status: "no_credits", pool, observed_at: "2026-10-24T12:00:00.000Z" }]);
  assert.ok(!w.badges.includes("!"), "no badge");
  assert.equal(w.sessions.at(-1).status.console.state, "ok");
  assert.deepEqual(w.sessions.at(-1).status.console.noCredits, [{ name: "Bea" }]);
});

test("a check that can read every organization sends Clawmeter no list of unread fields", async () => {
  const good = "e".repeat(64), posts = [];
  let failing = true;
  const w = worker(async () => failing
    ? { status: "ok", payloads: [], listed: [good], noCredits: [], failures: [{ pool: good, at: "2026-10-24T12:00:00.000Z", name: "A",
      error: "Claude Console credit data changed format", part: "balance", field: "currency", problem: "missing" }] }
    : { status: "ok", payloads: [{ pool: good, name: "A", balance: 5, currency: "USD" }], listed: [good], failures: [] },
  async (url, options) => {
    posts.push(JSON.parse(options.body));
    return { ok: true, status: 204, headers: new Headers() };
  });
  await vm.runInContext("poll()", w.context);
  failing = false;
  await vm.runInContext("poll()", w.context);
  assert.equal(posts.filter(body => body.status === "unread").length, 1);
});

test("a new Clawmeter that cannot save no credits reports delivery failure", async () => {
  for (const [status, headers, off] of [
    [500, new Headers(), false],
    [400, new Headers({"Clawmeter-Reading": "failed"}), false],
    [401, new Headers(), true],
  ]) {
    const pool = "d".repeat(64);
    const w = worker(async (_get, _now, _cache, _post, pools, none) => {
      pools.read.add(pool);
      await none({pool, observed_at:"2026-10-24T12:00:00.000Z"});
      return {status:"ok", payloads:[], listed:[pool], failures:[], noCredits:[{pool,name:"Invented"}]};
    }, async () => ({ok:false, status, headers}));
    for (let i = 0; i < 3; i++) await vm.runInContext("poll()", w.context);
    if (off) assert.equal(w.sessions.at(-1).status.off, "foreign");
    else assert.ok(w.badges.includes("!"), "save failure should give the delivery badge");
  }
});

test("newest unread field wins across sessions and in the local diagnostic", async () => {
  const pool = "d".repeat(64), posts = [];
  let reads = 0;
  const w = worker(async () => ({
    status:"ok", payloads:[], listed:[pool], failures:[{
      pool, at:reads++ === 0 ? "2026-10-24T12:00:00Z" : "2026-10-24T12:01:00Z", name:"Invented",
      error:"Claude Console credit data changed format", part:"balance", field:reads === 1 ? "currency" : "amount", problem:"missing"
    }]
  }), async (url, options) => {
    if (url.startsWith("http://127.0.0.1")) posts.push(JSON.parse(options.body));
    return {ok:true,status:204,headers:new Headers()};
  }, undefined, {tabs:[{id:1,url:"https://platform.claude.com/"}]});
  await vm.runInContext("poll()", w.context);
  assert.equal(w.sessions.at(-1).status.console.failures[0].field,"amount");
  assert.equal(posts.find(p=>p.status==="unread").failures[0].field,"amount");
});

test("a clock-skew refusal is not an old receiver or save failure", async () => {
  const w = worker(async () => ({status:"ok", payloads:[], listed:[], failures:[]}),
    async () => ({ok:false, status:400, headers:new Headers({"Clawmeter-Reading":"clock"})}));
  assert.equal(await vm.runInContext('post("/v1/api-credits", {}, true)', w.context), "clock");
  assert.match(vm.runInContext('signal({delivery:["clock"]}, {refusals:2}).problem', w.context), /check your computer clock/i);
});

test("a clock refusal takes priority over a generic rejection", async () => {
  const w = worker(async () => ({}), async () => ({ok: false, status: 400, headers: new Headers({"Clawmeter-Reading": "rejected"})}));
  assert.equal(await vm.runInContext('post("/v1/status", {}, true)', w.context), "rejected");
  assert.match(vm.runInContext('signal({delivery:["rejected", "clock"]}, {refusals:2}).problem', w.context), /check your computer clock/i);
});

test("account freshness is read with the pairing token, and the popup gets site access without it", async () => {
  const requests = [];
  const w = worker(async () => ({ status: "signed_out", payloads: [] }), async (url, options) => {
    if (url === "chrome-extension://self/pairing.json") return { json: async () => ({ token: "paired" }) };
    requests.push({ url, options });
    return { ok: true, status: 200, json: async () => ({ accounts: [{ source: "openai", name: "Org", age_seconds: null, live: false }] }) };
  });
  w.context.chrome.permissions = { contains: async ({ origins: [origin] }) => origin !== "https://platform.openai.com/*" };
  let replied;
  assert.equal(w.listeners.message("account-freshness", { id: "self" }, value => { replied = value; }), true);
  await tick(); await tick();
  assert.equal(requests.length, 1);
  assert.equal(requests[0].url, "http://127.0.0.1:17344/v1/account-freshness");
  assert.equal(requests[0].options.method, "POST");
  assert.equal(requests[0].options.headers["Clawmeter-Token"], "paired");
  assert.deepEqual(JSON.parse(JSON.stringify(replied)), {
    answer: { accounts: [{ source: "openai", name: "Org", age_seconds: null, live: false }] },
    siteAccess: { api_credits: "granted", resets: "granted", openai: "denied" },
    origins: { api_credits: "https://platform.claude.com/*", resets: "https://claude.ai/*", openai: "https://platform.openai.com/*" },
  });
  assert.equal(w.listeners.message("account-freshness", { id: "other" }, () => {}), undefined);
});

test("account freshness is unavailable when the app is not running, and unknown site access is not denied", async () => {
  const w = worker(async () => ({ status: "signed_out", payloads: [] }), async url => {
    if (url === "chrome-extension://self/pairing.json") return { json: async () => ({ token: "paired" }) };
    throw new Error("Not running");
  });
  w.context.chrome.permissions = { contains: async () => { throw new Error("unavailable"); } };
  let replied;
  assert.equal(w.listeners.message("account-freshness", { id: "self" }, value => { replied = value; }), true);
  await tick(); await tick();
  const sent = JSON.parse(JSON.stringify(replied));
  assert.equal(sent.answer, null);
  assert.deepEqual(sent.siteAccess, { api_credits: "unknown", resets: "unknown", openai: "unknown" });
});
