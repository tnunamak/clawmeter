"use strict";

importScripts("console.js", "resets.js");

// Clawmeter writes its own value here when it installs the extension. The
// browser keeps running the worker it loaded, also after a browser restart,
// while the popup already comes from the new files.
const build = "source";

// reloadIfReplaced loads the files that a newer Clawmeter wrote, once for
// each version: if that did not help, the popup says so. Once this worker is
// the one in the folder, a version seen before may be loaded again.
async function reloadIfReplaced() {
  try {
    const response = await fetch(chrome.runtime.getURL("background.js"), { cache: "no-store" });
    const installed = /^const build = "(\w+)";$/m.exec(await response.text())?.[1];
    if (!installed) return false;
    const { reloadedFor } = await chrome.storage.local.get("reloadedFor");
    if (installed === build) {
      if (reloadedFor) await chrome.storage.local.remove("reloadedFor");
      return false;
    }
    if (reloadedFor === installed) return false;
    await chrome.storage.local.set({ reloadedFor: installed });
    chrome.runtime.reload();
    return true;
  } catch {
    return false; // the folder is being replaced; look again in a minute
  }
}

let running = null;

const openAIMatches = ["https://platform.openai.com/*"];
async function openAIEnabled() {
  return !!chrome.permissions && await chrome.permissions.contains({ origins: openAIMatches });
}

// The worker installs when it starts and again on a click, and that click may be what started it.
// One after the other: two at once would register the same scripts twice, which the browser refuses.
let openAIInstall = Promise.resolve();
function installOpenAICollectors() {
  openAIInstall = openAIInstall.catch(() => {}).then(registerOpenAICollectors);
  return openAIInstall;
}
async function registerOpenAICollectors() {
  if (!await openAIEnabled()) return;
  const existing = await chrome.scripting.getRegisteredContentScripts({ ids: ["openai-observer", "openai-relay"] });
  if (existing.length) await chrome.scripting.unregisterContentScripts({ ids: existing.map(script => script.id) });
  await chrome.scripting.registerContentScripts([
    { id: "openai-relay", matches: openAIMatches, js: ["openai-relay.js"], runAt: "document_start", world: "ISOLATED", persistAcrossSessions: false },
    { id: "openai-observer", matches: openAIMatches, js: ["openai.js", "openai-observer.js"], runAt: "document_start", world: "MAIN", persistAcrossSessions: false },
  ]);
}

// reconnectOpenAI gives billing pages that stayed open while the extension
// reloaded a new relay: the old one can no longer reach the extension. The
// page's observer is still there and hands its readings to the new relay.
async function reconnectOpenAI() {
  if (!await openAIEnabled()) return;
  const tabs = await chrome.tabs.query({ url: openAIMatches[0] });
  await Promise.allSettled(tabs.filter(tab => !tab.discarded)
    .map(tab => chrome.scripting.executeScript({ target: { tabId: tab.id }, files: ["openai-relay.js"] })));
}

async function receiveOpenAI(receipt, sender) {
  if (sender.url && new URL(sender.url).origin === "https://platform.openai.com" && await openAIEnabled()) {
    const delivery = await post("/v1/openai-api-credits", receipt);
    const { status = {} } = await chrome.storage.session.get("status");
    const at = new Date().toISOString();
    // Only the OpenAI row is this message's to change. The common time and
    // the poll's delivery result stay as the last poll left them, so the
    // popup's "Updated" line and the refusal count keep describing the
    // poll; signal therefore sees an empty delivery and keeps what the
    // poll found. This message's own result is kept in openai. One thing it
    // does prove: when the app answered, it is running.
    const answered = delivery !== "unreachable" && delivery !== "foreign";
    const poll = answered ? { ...status, off: "" } : status;
    const next = { ...poll, delivery: status.delivery || [], openai: { delivery, at } };
    const shown = signal({ ...next, delivery: [] }, poll);
    await chrome.storage.session.set({ status: next });
    await showSignal(shown);
    return delivery === "saved";
  }
  return false;
}

async function ensureAlarm() {
  if (!(await chrome.alarms.get("poll"))) {
    await chrome.alarms.create("poll", { periodInMinutes: 1 });
  }
}

async function request(url, options, read) {
  const controller = new AbortController();
  const timeout = setTimeout(() => controller.abort(), 20000);
  try {
    const response = await fetch(url, { redirect: "error", ...options, signal: controller.signal });
    return read ? await read(response) : response;
  } finally {
    clearTimeout(timeout);
  }
}

// pairingToken is the token the Clawmeter app wrote beside the extension,
// which tells it this browser belongs to the same OS user, or "" when there
// is none, as in a copy loaded from the source tree.
async function pairingToken() {
  try {
    const response = await fetch(chrome.runtime.getURL("pairing.json"), { cache: "no-store" });
    const { token } = await response.json();
    return typeof token === "string" ? token : "";
  } catch {
    return "";
  }
}

// post sends a reading to Clawmeter and returns what happened to it:
// "saved", "ignored" (Clawmeter does not track that account), "rejected"
// (Clawmeter can't read it), "failed" (Clawmeter couldn't save it),
// "foreign" (another OS user's Clawmeter answered), or "unreachable"
// (Clawmeter is not running).
async function post(path, body, allowUnsupported = false) {
  const token = await pairingToken();
  let response;
  try {
    response = await request("http://127.0.0.1:17344" + path, {
      method: "POST", credentials: "omit",
      headers: { "Content-Type": "application/json", ...(token ? { "Clawmeter-Token": token } : {}) },
      body: JSON.stringify(body),
    });
  } catch {
    return "unreachable";
  }
  if (response.ok) return response.headers.get("Clawmeter-Reading") === "ignored" ? "ignored" : "saved";
  if (response.status === 401) return "foreign";
  if (response.headers.get("Clawmeter-Reading") === "clock") return "clock";
  if (response.headers.get("Clawmeter-Reading") === "failed") return "failed";
  if (response.headers.get("Clawmeter-Reading") === "rejected") return "rejected";
  if (allowUnsupported && response.status === 400) return "unsupported";
  return response.status >= 500 ? "failed" : "rejected";
}

// claude.ai answers a background worker's request with 403, so read it from
// inside an open claude.ai tab, where the request carries the page's origin.
// The script runs in an isolated world, so the page cannot change it.
async function readInPage(url) {
  try {
    const response = await fetch(url, {
      credentials: "include", cache: "no-store", redirect: "manual",
      headers: { Accept: "application/json" }, signal: AbortSignal.timeout(20000),
    });
    if (response.type === "opaqueredirect" || (response.status >= 300 && response.status < 400)) return { reason: "Redirected" };
    if (!response.ok) return { status: response.status, body: null };
    try { return { status: response.status, body: await response.json() }; }
    catch (error) { return { reason: error?.name === "AbortError" || error?.name === "TimeoutError" ? "Timeout" : error?.name === "SyntaxError" ? "Unreadable answer" : "Not reached" }; }
  } catch (error) {
    return { reason: error?.name === "AbortError" || error?.name === "TimeoutError" ? "Timeout" : "Not reached" };
  }
}

class TabUnavailable extends Error {}

async function readInTab(tab, url) {
  let result;
  try {
    // A frozen tab never runs the page-side timeout, so the worker bounds
    // the wait itself; otherwise one tab could stall every later poll.
    let timer;
    const deadline = new Promise((_, reject) => { timer = setTimeout(() => reject(new Error("Timeout")), 20000); });
    const [injection] = await Promise.race([
      chrome.scripting.executeScript({ target: { tabId: tab.id }, func: readInPage, args: [url] }),
      deadline,
    ]).finally(() => clearTimeout(timer));
    result = injection?.result;
  } catch {}
  if (result && Number.isInteger(result.status)) return result;
  if (["Redirected", "Unreadable answer", "Timeout", "Not reached"].includes(result?.reason)) throw new Error(result.reason);
  throw new TabUnavailable("Tab did not answer");
}

// readEverySession runs read once in each open tab of a site, because tabs
// in different browser containers can be signed in to different accounts.
// Ordinary tabs share one session; readers skip organizations already read.
// read also runs once in the worker, which has the browser's main session:
// first when mainSession is true, otherwise only when no tab answered (the
// worker cannot read claude.ai). Each result is read's result or { error };
// unavailable counts tabs that did not answer, whose sessions are unknown.
async function readEverySession(pattern, fallback, read, mainSession = false) {
  let tabs = [];
  let unavailable = 0;
  try {
    tabs = await chrome.tabs.query({ url: pattern });
  } catch {
    unavailable++;
  }
  // A discarded or loading tab is not woken; its session counts as unknown.
  const ready = tabs.filter(tab => !tab.discarded && tab.status === "complete");
  unavailable += tabs.length - ready.length;
  const results = [];
  const readMain = async () => {
    try {
      results.push(await read(fallback));
    } catch (error) {
      results.push({ error });
    }
  };
  if (mainSession) await readMain();
  for (const tab of ready) {
    try {
      results.push(await read(url => readInTab(tab, url)));
    } catch (error) {
      if (error instanceof TabUnavailable) {
        unavailable++;
        if (error.failures?.length) results.push({ error });
      } else results.push({ error });
    }
  }
  if (!results.length) await readMain();
  return { tabs: tabs.length, unavailable, results };
}

// problem is what the popup needs to say why a read failed. The popup turns
// it into its own words and never shows an error's text.
const knownErrors = new Set(["Redirected", "Unreadable answer", "Timeout", "Not reached", "Tab did not answer",
  "Claude request failed", "Claude Console request failed", "Claude reset data changed format",
  "Claude Console credit data changed format", "The parts of the balance do not add up"]);
// Only these literal parser diagnostics may leave the parser; no provider text.
const diagnosticFields = {
  organizations: ["organizations", "id", "capabilities"],
  balance: ["balance", "amount", "amount_without_scoped_credits", "currency", "balance.credits: exponent", "balance.credits: amount_minor", "computed balance",
    ...["tranches", "promo_tranches"].flatMap(list => [list, ...["granted_amount_minor_units", "remaining_amount_minor_units", "granted_at", "expires_at"].map(field => list + ": " + field)])],
  spend: ["amount", "resets_at"],
  workspaces: ["workspaces"],
  "daily costs": ["costs", ...["costs", "web_search_costs", "code_execution_costs", "session_usage_costs"].flatMap(kind => [kind, kind + ": date", kind + ": total"])],
};
const diagnosticProblems = ["missing", "null", "text instead of a number", "a number instead of text", "not a whole number", "negative",
  "a list expected", "too many", "not a date", "larger than granted", "unknown form"];
function diagnosticOf({part, field, problem} = {}) {
  return Object.hasOwn(diagnosticFields, part) && diagnosticFields[part].includes(field) && diagnosticProblems.includes(problem)
    ? {field, problem} : {};
}

function problem({ message, error = message, status, part, amounts, currency, field, problem: detail } = {}) {
  const fixed = knownErrors.has(error) ? error : typeof error === "string" && error.endsWith(": the daily costs do not match the spend yet. It will be tried again by itself.")
    ? "The daily costs do not match the spend yet" : "Unknown error";
  return { error: fixed,
    ...(fixed === "Claude Console credit data changed format" ? diagnosticOf({part, field, problem:detail}) : {}),
    status: Number.isInteger(status) && status >= 100 && status <= 599 ? status : undefined,
    part: ["organizations", "balance", "spend", "workspaces", "daily costs"].includes(part) ? part : undefined,
    amounts: fixed !== "Claude Console credit data changed format" && Array.isArray(amounts) && amounts.length === 2 && amounts.every(Number.isFinite) ? amounts : undefined,
    currency: fixed !== "Claude Console credit data changed format" && typeof currency === "string" && /^[A-Za-z]{3}$/.test(currency) ? currency : undefined };
}

// failed lists each organization that no session could read, once, although
// every tab tries it again. key is the field that tells organizations apart.
function failed(failures, key, read) {
  const seen = new Set(read);
  return failures.filter(failure => {
    const id = failure[key] ?? "name " + failure.name;
    if (seen.has(id)) return false;
    return seen.add(id);
  }).map(failure => ({ name: failure.name, ...problem(failure) }));
}

// signal sets the toolbar icon from a check's status and the one before it.
// The icon turns grey while this user's Clawmeter app can't be reached,
// because it isn't running or another OS user's copy holds its port. The
// "!" badge appears only when Clawmeter has refused this browser's readings
// in three checks in a row, which the user must fix and nothing else reports. A
// closed claude.ai tab or a signed-out site is not flagged: reset grants
// change rarely, the tray shows how old each reading is, and the popup
// offers the fix. A check that sent nothing learned nothing about the app,
// so it keeps what the one before it found. signal records its findings in
// status for the next check and the popup.
function signal(status, previous) {
  if (status.delivery.length) {
    status.off = ["foreign", "unreachable"].find(kind => status.delivery.includes(kind)) || "";
    status.refused = ["clock", "rejected", "failed"].find(kind => status.delivery.includes(kind));
    status.refusals = status.refused ? (previous?.refusals || 0) + 1 : 0;
  } else {
    status.off = previous?.off || "";
    status.refused = previous?.refused;
    status.refusals = previous?.refusals || 0;
  }
  if (status.off) return { off: true, problem: offProblem(status.off) };
  if (status.refusals < 3) return { off: false, problem: "" };
  return { off: false, problem: status.refused === "clock" ? "Check your computer clock; Clawmeter couldn't use a reading time"
    : status.refused === "failed" ? "The Clawmeter app couldn't save readings"
    : "Update the Clawmeter app; it can't read this browser's readings" };
}

const offProblem = off => off === "foreign" ? "Another user's Clawmeter is answering on this computer"
  : "The Clawmeter app isn't running";

const icon = off => Object.fromEntries([16, 32].map(size => [size, `icons/icon-${size}${off ? "-off" : ""}.png`]));

async function showSignal({ off, problem }) {
  await chrome.action.setIcon({ path: icon(off) });
  await chrome.action.setBadgeBackgroundColor({ color: "#d97706" });
  await chrome.action.setBadgeText({ text: problem && !off ? "!" : "" });
  await chrome.action.setTitle({ title: problem || "Clawmeter" });
}

// openClaude opens claude.ai in a pinned background tab and reads it as soon
// as it has loaded.
async function openClaude() {
  const tab = await chrome.tabs.create({ url: "https://claude.ai/", pinned: true, active: false });
  await new Promise(resolve => {
    const done = (id, change) => {
      if (id !== tab.id || change.status !== "complete") return;
      chrome.tabs.onUpdated.removeListener(done);
      resolve();
    };
    chrome.tabs.onUpdated.addListener(done);
    setTimeout(() => { chrome.tabs.onUpdated.removeListener(done); resolve(); }, 20000);
    // The tab may have finished loading before the listener was added, in
    // which case no completion event is coming; look at its state now. A new
    // tab can also be complete while still blank, so its address counts too.
    chrome.tabs.get(tab.id).then(now => {
      if (now?.status === "complete" && now.url?.startsWith("https://claude.ai/")) done(tab.id, { status: "complete" });
    }, () => {});
  });
  // A check already running may have looked for tabs before this one
  // existed, so wait it out and start one that sees the tab.
  if (running) await running.catch(() => {});
  await poll();
}

const unseenPoolAge = 7 * 24 * 60 * 60 * 1000;

// poll runs one check at a time; a caller that arrives during a check waits
// for that check.
function poll() {
  running ??= check().finally(() => { running = null; });
  return running;
}

async function check() {
  let cache;
  let sessions;
  const getJSON = async url => {
    let result;
    try {
      result = await request(url, {
        method: "GET", credentials: "include", cache: "no-store", redirect: "manual",
        headers: { Accept: "application/json" },
      }, async response => {
        if (response.type === "opaqueredirect" || (response.status >= 300 && response.status < 400)) return { reason: "Redirected" };
        if (!response.ok) return { status: response.status, body: null };
        try { return { status: response.status, body: await response.json() }; }
        catch (error) { return { reason: error?.name === "AbortError" || error?.name === "TimeoutError" ? "Timeout" : error?.name === "SyntaxError" ? "Unreadable answer" : "Not reached" }; }
      });
    } catch (error) {
      throw new Error(error?.name === "AbortError" || error?.name === "TimeoutError" ? "Timeout" : "Not reached");
    }
    if (result.reason) throw new Error(result.reason);
    return result;
  };
  // The popup shows this. It lives in session storage, so organization names
  // never reach the disk.
  const status = { at: new Date().toISOString(), delivery: [], claude: null, console: null };
  const send = async (path, payload) => {
    const delivery = await post(path, payload);
    status.delivery.push(delivery);
    return delivery;
  };
  // An organization seen in one session is not read again in another.
  const resetOrganizations = new Set();
  // Renewal lookups are read hourly, not every minute. The worker stops
  // between checks, so they are kept in session storage, which is in memory,
  // and saved with the status when the check ends.
  let resetLinks;
  try {
    const { resetLinks: stored } = await chrome.storage.session.get("resetLinks");
    resetLinks = new Map(Array.isArray(stored) ? stored : []);
  } catch {
    resetLinks = new Map();
  }
  const resets = await readEverySession("https://claude.ai/*", getJSON,
    read => readResets(read, Date.now, payload => send("/v1/resets", payload), resetOrganizations, resetLinks,
      payload => send("/v1/duet-bonus", payload)));
  const resetsRead = resets.results.filter(result => result.status === "ok");
  // Resets and credits are independent; a failure in one never blocks the other.
  const failures = resets.results.flatMap(result => result.error?.failures || []);
  if (resetsRead.length || failures.length) {
    const accounts = resetsRead.flatMap(result => result.accounts || []);
    status.claude = { state: "ok", unchecked: resets.unavailable, accounts: [...accounts.filter(account => !account.error),
      ...failed([...accounts.filter(account => account.error), ...failures], "organization",
        [...resetOrganizations, ...resetsRead.flatMap(result => result.without || [])]),
      ...resets.results.filter(result => result.error && !result.error.failures).map(result => ({ name: "A claude.ai tab", ...problem(result.error) }))] };
  } else if (!resets.tabs) {
    status.claude = { state: "no_tab" };
  } else if (resets.results.some(result => result.status === "signed_out")) {
    status.claude = { state: "signed_out" };
    // Clawmeter stops Duet work on a stale reading anyway; this says why.
    await send("/v1/duet-bonus", { observed_at: new Date().toISOString(), signed_out: true });
  } else {
    status.claude = { state: "error", ...problem(resets.results[0]?.error) };
  }
  try {
    const stored = await chrome.storage.local.get(["cache", "sessions"]);
    const object = value => value && typeof value === "object" && !Array.isArray(value);
    cache = object(stored.cache) ? stored.cache : {};
    // sessions records, per pool, when any session last listed it and when
    // a session other than the main one did. It is kept apart from the cost
    // cache, which readConsole rewrites.
    sessions = object(stored.sessions) ? stored.sessions : {};
    const pools = { seen: new Set(), read: new Set() };
    // The main session is always read, first, so a signed-out container tab
    // cannot hide it.
    let main = null;
    const elsewhere = new Set();
    const credits = await readEverySession("https://platform.claude.com/*", getJSON, async read => {
      // Older Clawmeter versions reject no_credits with a bare 400. Count
      // every other delivery result, including a newer receiver's clock failure.
      const result = await readConsole(read, Date.now, cache, payload => send("/v1/api-credits", payload), pools,
        async none => {
          const delivery = await post("/v1/status", { status: "no_credits", ...none }, true);
          if (delivery !== "unsupported") status.delivery.push(delivery);
          return delivery;
        })
        .catch(error => ({ error, listed: error?.listed }));
      const listed = new Set(result.listed || []);
      if (read === getJSON && !main) {
        main = { result, listed };
      } else if (!main || listed.size !== main.listed.size || [...listed].some(pool => !main.listed.has(pool))) {
        // A tab that lists other organizations than the main session is
        // another session, such as a container signed in to another account.
        // The lists count also when the read behind them failed.
        for (const pool of listed) elsewhere.add(pool);
      }
      if (result.error) throw result.error;
      return result;
    }, true);
    const complete = !credits.unavailable && credits.results.every(result => !result.error);
    const read = credits.results.filter(result => result.status === "ok");
    // A pool held by another session is unknown while that session's tab is
    // closed, so it is kept for a week after another session last listed
    // it. A pool only the main session holds is dropped as soon as the main
    // session answers without it.
    const mainAnswered = main && (main.result.status === "ok" || main.result.status === "signed_out");
    const now = Date.now();
    const recent = at => Number.isFinite(at) && now - at <= unseenPoolAge;
    const listed = [...(main?.listed || []), ...elsewhere];
    for (const pool of new Set([...Object.keys(cache), ...Object.keys(sessions), ...listed])) {
      const record = object(sessions[pool]) ? sessions[pool] : {};
      if (main?.listed.has(pool) || elsewhere.has(pool)) {
        sessions[pool] = { seenAt: now, elsewhereAt: elsewhere.has(pool) ? now : record.elsewhereAt };
        continue;
      }
      const lastSeen = Number.isFinite(record.seenAt) ? record.seenAt : cache[pool]?.at;
      const onlyMain = Number.isFinite(record.seenAt) && !recent(record.elsewhereAt);
      if ((mainAnswered && onlyMain) || !recent(lastSeen)) {
        delete cache[pool];
        delete sessions[pool];
      }
    }
    // The browser's own session is read first, then each tab.
    // A later session may reach a different failure. Select the newest
    // actual observation; missing times sort last, ties keep input order.
    const observation = failure => {
      const at = Date.parse(failure.at);
      return Number.isFinite(at) ? at : -Infinity;
    };
    const rawFailures = credits.results.flatMap(result => result.failures || result.error?.failures || [])
      .sort((a, b) => observation(b) - observation(a));
    const failures = [...failed(rawFailures, "pool", pools.read),
      ...credits.results.map((result, i) => ({ name: i ? "A Claude Console tab" : "The Claude Console", ...result }))
        .filter(result => result.error && !result.error.failures).map(({ name, error }) => ({ name, ...problem(error) }))];
    // One best-effort local status per check, about the organizations it could
    // not read; Clawmeter clears one when a later answer for it arrives. Never
    // copy account names, values, arbitrary errors or list indexes. A failed
    // diagnostic must not change the delivery status of genuine readings.
    const noted = new Set(pools.read), diagnostics = [];
    for (const failure of rawFailures) {
      const detail = diagnosticOf(failure);
      if (failure.error !== "Claude Console credit data changed format" || !detail.field ||
          typeof failure.pool !== "string" || !/^[0-9a-f]{64}$/.test(failure.pool) || noted.has(failure.pool)) continue;
      noted.add(failure.pool);
      diagnostics.push({pool:failure.pool, part:failure.part, ...detail, at:failure.at});
      if (diagnostics.length === 20) break;
    }
    // post never throws.
    if (diagnostics.length) await post("/v1/status", {status:"unread", failures:diagnostics});
    const noCredits = read.flatMap(result => result.noCredits || []).map(({name}) => ({name}));
    if (read.length || credits.results.some(result => result.error?.failures)) {
      status.console = { state: "ok", unchecked: credits.unavailable, failures, ...(noCredits.length ? {noCredits} : {}),
        pools: read.flatMap(result => result.payloads)
          .map(payload => ({ name: payload.name, balance: payload.balance, currency: payload.currency })) };
    } else if (complete && credits.results.every(result => result.status === "signed_out")) {
      // A pool still cached belongs to a container whose tab is closed; its
      // session may still be signed in, so Clawmeter is not told otherwise.
      if (!Object.keys(cache).length && !Object.keys(sessions).length) await send("/v1/status", { status: "signed_out" });
      status.console = { state: "signed_out" };
    } else {
      throw credits.results.find(result => result.error)?.error || new Error("A Claude Console tab did not answer");
    }
  } catch (error) {
    // Failed polls never refresh the receiver's observation time.
    status.console = { state: "error", ...problem(error) };
  } finally {
    let shown = null;
    try {
      const { status: previous } = await chrome.storage.session.get("status");
      // Without the permission nothing is read any more, so an old "saved" would mislead.
      if (previous?.openai && await openAIEnabled().catch(() => false)) status.openai = previous.openai;
      shown = signal(status, previous);
    } catch {}
    // A failed cost-cache write must not lose the status or renewal lookups.
    try {
      if (cache) await chrome.storage.local.set({ cache, sessions });
    } catch {}
    try {
      await chrome.storage.session.set({ status, resetLinks: [...resetLinks] });
    } catch {}
    try {
      if (shown) await showSignal(shown);
    } catch {}
  }
}

// The popup reads account freshness through this worker, which holds the
// pairing token. The popup gets only the app's answer, what Chrome says about
// each account source's site, and the origin to ask Chrome for.
const accountOrigins = Object.freeze({
  api_credits: "https://platform.claude.com/*",
  resets: "https://claude.ai/*",
  openai: "https://platform.openai.com/*",
});

async function accountFreshness() {
  const token = await pairingToken();
  let answer = null;
  try {
    // POST, not GET: the app admits only requests whose Origin is the extension's,
    // and Brave (Chromium) sends no Origin on a GET from an extension.
    const response = await request("http://127.0.0.1:17344/v1/account-freshness", {
      method: "POST", credentials: "omit",
      headers: { "Content-Type": "application/json", ...(token ? { "Clawmeter-Token": token } : {}) },
      body: "{}",
    });
    if (response.ok) answer = await response.json();
  } catch {
    answer = null;
  }
  const siteAccess = {};
  for (const [source, origin] of Object.entries(accountOrigins)) {
    try {
      siteAccess[source] = (await chrome.permissions.contains({ origins: [origin] })) ? "granted" : "denied";
    } catch {
      siteAccess[source] = "unknown";
    }
  }
  return { answer, siteAccess, origins: accountOrigins };
}

chrome.runtime.onMessage.addListener((message, sender, reply) => {
  if (sender.id === chrome.runtime.id && message === "build") {
    reply(build);
    return;
  }
  if (sender.id === chrome.runtime.id && message?.type === "openai-receipt") {
    receiveOpenAI(message.receipt, sender).then(reply, () => reply(false));
    return true;
  }
  if (sender.id === chrome.runtime.id && message === "open-openai") {
    installOpenAICollectors().then(async () => {
      if (!await openAIEnabled()) return false;
      await chrome.tabs.create({ url: "https://platform.openai.com/settings/organization/billing/overview" });
      return true;
    }).then(reply, () => reply(false));
    return true;
  }
  if (sender.id === chrome.runtime.id && message === "account-freshness") {
    accountFreshness().then(reply, () => reply(null));
    return true;
  }
  if (sender.id !== chrome.runtime.id || (message !== "poll" && message !== "open-claude")) return;
  (message === "poll" ? poll() : openClaude()).then(() => reply(true), () => reply(false));
  return true;
});

chrome.alarms.onAlarm.addListener(alarm => {
  if (alarm.name !== "poll") return;
  // A check that is still running is not cut off.
  if (running) return;
  void reloadIfReplaced().then(reloading => { if (!reloading) void poll(); });
});
// Poll at once on install and browser start, not a minute later.
chrome.runtime.onInstalled.addListener(() => {
  // Earlier versions stored whether claude.ai had ever been read.
  void chrome.storage.local.remove("claudeRead").catch(() => {});
  void ensureAlarm().catch(() => {});
  void reconnectOpenAI().catch(() => {});
  void poll();
});
chrome.runtime.onStartup.addListener(() => { void ensureAlarm().catch(() => {}); void poll(); });
void ensureAlarm().catch(() => {});
void installOpenAICollectors().catch(() => {});
