"use strict";

const consoleOrigin = "https://platform.claude.com";
const usageInterval = 30 * 60 * 1000;
// Spend moved since the cached costs were read: refetch them, but not more
// often than this.
const usageRetry = 5 * 60 * 1000;
const retainedCostAge = 60 * 60 * 1000;

// readConsole reads every API organization in one session. A caller that
// reads several sessions passes shared = { seen, read }: pools found and pools
// posted. A pool posted by one session is not read again; one that failed can
// still be read by the next. That caller drops stale cache entries itself.
async function readConsole(getJSON, now, cache, post = async () => {}, shared = null) {
  const clock = typeof now === "function" ? now : () => now;
  const time = new Date(clock()).getTime();
  if (!Number.isFinite(time) || !cache || typeof cache !== "object") throw new Error("Invalid poll state");
  // part says in the popup's words which answer it was.
  const changed = part => { throw Object.assign(new Error("Claude Console credit data changed format"), { part }); };
  const object = value => value !== null && typeof value === "object" && !Array.isArray(value);
  const amount = value => Number.isSafeInteger(value) && value >= 0;
  // Spend past the credits leaves an unpaid, negative balance.
  const signedAmount = value => Number.isSafeInteger(value);
  const timestamp = value => typeof value === "string" && Number.isFinite(Date.parse(value));
  const request = async (path, part) => {
    let result;
    try { result = await getJSON(consoleOrigin + path); }
    catch (error) { throw Object.assign(error && typeof error.message === "string" ? error : new Error("Unknown error"), { part }); }
    if (result.status < 200 || result.status >= 300) {
      throw Object.assign(new Error("Claude Console request failed"), { status: result.status, part });
    }
    return result.body;
  };
  let data;
  try {
    data = await request("/api/organizations", "organizations");
  } catch (error) {
    if (error.status === 401 || error.status === 403) return { status: "signed_out", payloads: [] };
    throw error;
  }
  const organizations = Array.isArray(data) ? data : data?.organizations;
  if (!Array.isArray(organizations)) changed("organizations");
  const hash = async value => {
    const crypto = globalThis.crypto || require("node:crypto").webcrypto;
    return Array.from(new Uint8Array(await crypto.subtle.digest("SHA-256", new TextEncoder().encode(value))),
      byte => byte.toString(16).padStart(2, "0")).join("");
  };
  const day = value => new Date(value).toISOString().slice(0, 10);
  const month = day(time).slice(0, 8);
  const monthStart = Date.parse(month + "01T00:00:00Z");
  const startingOn = day(Math.min(monthStart, time - 6 * 86400000));
  const endingBefore = day(time + 86400000);
  const payloads = [];
  const failures = [];
  let first = null;
  const seen = shared?.seen || new Set();
  const read = shared?.read || new Set();
  const attempted = new Set();
  // listed is every API organization this session can see, including ones
  // another session already read, so the caller knows which sessions hold
  // which pools.
  const listed = new Set();
  for (const organization of organizations) {
    const id = String(organization?.uuid || organization?.id || "");
    const known = Array.isArray(organization?.capabilities);
    if (known && !organization.capabilities.includes("api")) continue;
    const pool = id ? await hash("clawmeter-api-pool\u0000" + id) : undefined;
    if (pool) listed.add(pool);
    if (pool && (attempted.has(pool) || read.has(pool))) continue;
    if (pool) {
      attempted.add(pool);
      seen.add(pool);
    }
    const name = String(organization?.name || "Claude API").trim().slice(0, 120);
    // One organization's failure must not hide the others, and neither must
    // an entry of the list that is not in the known form.
    try {
      if (!id || !known) changed("organizations");
      const base = "/api/organizations/" + encodeURIComponent(id);
      let credits, spend;
      const observedAt = new Date(clock()).toISOString();
      const observedTime = Date.parse(observedAt);
      try {
        [credits, spend] = await Promise.all([request(base + "/prepaid/credits", "balance"), request(base + "/current_spend", "spend")]);
    } catch (error) {
      // A member who may not see the billing can do nothing about it, so
      // the organization is passed over without a warning.
      if (error.status === 403) continue;
      throw error;
    }
    if (!object(credits) || (credits.tranches != null && !Array.isArray(credits.tranches)) ||
        (credits.promo_tranches != null && !Array.isArray(credits.promo_tranches))) changed("balance");
    const tranches = [...(credits.tranches || []), ...(credits.promo_tranches || [])];
    const promotional = (credits.promo_tranches || []).reduce((sum, tranche) => sum + tranche.remaining_amount_minor_units, 0);
    const balance = credits.amount_without_scoped_credits + promotional;
    if (!signedAmount(credits.amount) || !signedAmount(credits.amount_without_scoped_credits) || !signedAmount(balance) ||
        (typeof credits.currency !== "string" || !/^[A-Za-z]{3}$/.test(credits.currency)) || (credits.balance?.credits && credits.balance.credits.exponent !== 2) ||
        tranches.length > 50) changed("balance");
    if (Math.abs(balance - credits.amount) > Math.max(5, Math.abs(credits.amount) * 0.01)) {
      throw Object.assign(new Error("The parts of the balance do not add up"), { amounts: [balance, credits.amount], currency: credits.currency });
    }
    if (!amount(spend?.amount) || !timestamp(spend.resets_at)) changed("spend");
    const grants = tranches.map(tranche => {
      if (!amount(tranche.granted_amount_minor_units) || !amount(tranche.remaining_amount_minor_units) ||
          tranche.remaining_amount_minor_units > tranche.granted_amount_minor_units || !timestamp(tranche.granted_at) ||
          (tranche.expires_at != null && !timestamp(tranche.expires_at))) changed("balance");
      return { name: String(tranche.name || "API credit").trim().slice(0, 120),
        granted: tranche.granted_amount_minor_units, remaining: tranche.remaining_amount_minor_units,
        granted_at: tranche.granted_at, expires_at: tranche.expires_at ?? null };
    });
    let link = null;
    try {
      const state = await request("/api/quirky-lollipop/organizations/" + encodeURIComponent(id) + "/link-state");
      const planOrganization = String(state?.link?.organization?.id || "");
      if (state?.status === "linked" && planOrganization && /^[a-z0-9_]{1,40}$/.test(String(state.plan || "")) &&
          amount(state.monthly_credit_usd_cents)) {
        link = { organization: planOrganization, plan: state.plan, monthly_credit: state.monthly_credit_usd_cents };
      }
    } catch {}
    const readCosts = async () => {
      const workspaces = await request("/api/console/organizations/" + encodeURIComponent(id) + "/workspaces", "workspaces");
      if (!Array.isArray(workspaces)) changed("workspaces");
      const spaces = new Set(["default", ...workspaces.map(workspace => String(workspace.id || "")).filter(Boolean)]);
      const daily = {};
      for (const space of spaces) {
        const costs = await request(base + "/workspaces/" + encodeURIComponent(space) +
          "/usage_cost?starting_on=" + startingOn + "&ending_before=" + endingBefore + "&group_by=api_key_id", "daily costs");
        if (!object(costs?.costs)) changed("daily costs");
        for (const kind of ["costs", "web_search_costs", "code_execution_costs", "session_usage_costs"]) {
          if (costs[kind] != null && !object(costs[kind])) changed("daily costs");
          for (const [date, rows] of Object.entries(costs[kind] || {})) {
            if (!/^\d{4}-\d{2}-\d{2}$/.test(date) || !Array.isArray(rows)) changed("daily costs");
            for (const row of rows) {
              if (typeof row.total !== "number" || !Number.isFinite(row.total) || row.total < 0) changed("daily costs");
              daily[date] = (daily[date] || 0) + row.total;
            }
          }
        }
      }
      return daily;
    };
    const validDaily = daily => object(daily) && Object.entries(daily).every(([date, value]) =>
      /^\d{4}-\d{2}-\d{2}$/.test(date) && typeof value === "number" && Number.isFinite(value) && value >= 0);
    // Costs reconcile when this month's daily total matches current spend.
    const monthCosts = daily => Object.entries(daily).filter(([date]) => date.startsWith(month))
      .reduce((sum, [, value]) => sum + value, 0);
    const reconciles = daily => validDaily(daily) &&
      Math.abs(monthCosts(daily) - spend.amount) <= Math.max(5, spend.amount * 0.1);
    const lags = costs => Object.assign(new Error(name + ": the daily costs do not match the spend yet. It will be tried again by itself."),
      { amounts: [costs, spend.amount], currency: credits.currency });
    let entry = cache[pool];
    // Validate restored costs before letting their age throttle a refresh.
    if (entry !== undefined && (!object(entry) || !validDaily(entry.daily))) {
      delete cache[pool];
      entry = undefined;
    }
    const age = entry && Number.isFinite(entry.at) && entry.at <= observedTime ? observedTime - entry.at : Infinity;
    if (age >= usageInterval || ((!Number.isFinite(entry.reconciledAt) || !reconciles(entry.daily)) && age >= usageRetry)) {
      let daily = null;
      let problem;
      try {
        daily = await readCosts();
      } catch (error) {
        // A cost report that fails to load is treated like one that lags: a
        // retained reconciled entry still carries the fresh balance. A
        // format change is not transient, so it still fails the pool.
        if (!entry || /changed format/.test(error?.message)) throw error;
        problem = { message: String(error?.message || error), status: error?.status, part: error?.part };
      }
      if (reconciles(daily)) {
        entry = { at: observedTime, reconciledAt: observedTime, daily };
      } else if (entry) {
        // Cost reports can lag spend by minutes. Keep the last costs that
        // matched, so only the pace lags; the balance and spend stay current.
        // What went wrong is kept, to say so once those costs are too old.
        entry = { ...entry, at: observedTime, problem: problem || { costs: monthCosts(daily) } };
      } else {
        // No costs have matched yet. Say so for this organization instead
        // of passing over it, so it is not reported as missing.
        throw lags(monthCosts(daily));
      }
      // Only hashed pool IDs and aggregate costs survive worker restarts.
      cache[pool] = entry;
    }
    if (!Number.isFinite(entry.reconciledAt) || entry.reconciledAt > observedTime ||
        observedTime - entry.reconciledAt > retainedCostAge) {
      // The last costs that matched are too old to show. Say so for this
      // organization instead of passing over it, so it is not reported as
      // missing.
      const { message, status, part, costs } = entry.problem || {};
      throw message ? Object.assign(new Error(message), { status, part }) : lags(costs);
    }
    const payload = { pool, observed_at: observedAt, name,
      currency: credits.currency.toUpperCase(), balance, grants, month_spend: spend.amount,
      month_resets_at: spend.resets_at, daily: entry.daily, link };
    await post(payload);
    payloads.push(payload);
    read.add(pool);
    } catch (error) {
      failures.push({ pool, name, error: String(error?.message || error), status: error?.status, part: error?.part,
        amounts: error?.amounts, currency: error?.currency });
      first ??= error && typeof error.message === "string" ? error : new Error("Unknown error");
    }
  }
  // With no organization read, the whole poll failed. The error still says
  // which pools this session lists, and which of them failed.
  if (first && !payloads.length) throw Object.assign(first, { listed: [...listed], failures });
  if (!shared) {
    for (const pool of Object.keys(cache)) {
      if (!seen.has(pool)) delete cache[pool];
    }
  }
  return { status: "ok", payloads, listed: [...listed], failures };
}

globalThis.readConsole = readConsole;
if (typeof module !== "undefined") module.exports = { readConsole };
