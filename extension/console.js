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
// none is told of each organization without credits, so that a balance read
// before does not stay.
async function readConsole(getJSON, now, cache, post = async () => {}, shared = null, none = async () => {}) {
  const clock = typeof now === "function" ? now : () => now;
  const time = new Date(clock()).getTime();
  if (!Number.isFinite(time) || !cache || typeof cache !== "object") throw new Error("Invalid poll state");
  // part says in the popup's words which answer it was.
  const changed = (part, field, problem = "unknown form") => {
    throw Object.assign(new Error("Claude Console credit data changed format"), { part, field, problem });
  };
  const absent = value => value === undefined ? "missing" : value === null ? "null" : null;
  const numberProblem = (value, signed = false, whole = true) => absent(value) ||
    (typeof value === "string" ? "text instead of a number" : typeof value !== "number" || !Number.isFinite(value) ? "unknown form" :
      whole && !Number.isSafeInteger(value) ? "not a whole number" : !signed && value < 0 ? "negative" : null);
  const textProblem = value => absent(value) || (typeof value === "number" ? "a number instead of text" : "unknown form");
  const dateProblem = value => absent(value) || (typeof value === "number" ? "a number instead of text" : "not a date");
  const requireAmount = (part, field, value, signed = false) => {
    const problem = numberProblem(value, signed);
    if (problem) changed(part, field, problem);
  };
  const object = value => value !== null && typeof value === "object" && !Array.isArray(value);
  const amount = value => Number.isSafeInteger(value) && value >= 0;
  // Spend past the credits leaves an unpaid, negative balance.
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
  if (!Array.isArray(organizations)) changed("organizations", "organizations", absent(organizations) || "a list expected");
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
  const noCredits = [];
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
    const observedAt = new Date(clock()).toISOString();
    const observedTime = Date.parse(observedAt);
    try {
      if (!id) changed("organizations", "id", "missing");
      if (!known) changed("organizations", "capabilities", absent(organization?.capabilities) || "a list expected");
      const base = "/api/organizations/" + encodeURIComponent(id);
      let credits, spend;
      try {
        [credits, spend] = await Promise.all([request(base + "/prepaid/credits", "balance"), request(base + "/current_spend", "spend")]);
    } catch (error) {
      // A member who may not see the billing can do nothing about it, so
      // the organization is passed over without a warning.
      if (error.status === 403) continue;
      throw error;
    }
    if (!object(credits)) changed("balance", "balance", absent(credits) || "unknown form");
    for (const field of ["tranches", "promo_tranches"]) {
      if (credits[field] != null && !Array.isArray(credits[field])) changed("balance", field, "a list expected");
    }
    const tranches = [...(credits.tranches || []), ...(credits.promo_tranches || [])];
    if (tranches.length > 50) {
      changed("balance", (credits.promo_tranches?.length || 0) > (credits.tranches?.length || 0) ? "promo_tranches" : "tranches", "too many");
    }
    const nested = credits.balance?.credits;
    const emptyMoney = value => value == null || value === 0;
    const emptyNested = emptyMoney(nested) || (object(nested) && nested.exponent === 2 && emptyMoney(nested.amount_minor));
    // Used-up credits (0 in a known currency) are a reading like any other, so
    // that the saved balance falls to 0. Only what has no currency, no amount
    // and no spend is an organization that never bought credits.
    const usedUp = credits.amount === 0 && credits.amount_without_scoped_credits === 0 && credits.currency != null;
    const empty = !usedUp && !tranches.length && emptyMoney(credits.amount) && emptyMoney(credits.amount_without_scoped_credits) &&
      credits.currency == null && (credits.balance == null || object(credits.balance)) && emptyNested;
    const requireResetTime = () => {
      if (!timestamp(spend?.resets_at)) changed("spend", "resets_at", dateProblem(spend?.resets_at));
    };
    if (empty) {
      // Spend without a balance is a form this reader does not know.
      if (!emptyMoney(spend?.amount)) changed("spend", "amount", numberProblem(spend.amount) || "unknown form");
      if (spend?.resets_at != null) requireResetTime();
      await none({ pool, observed_at: observedAt });
      noCredits.push({ pool, name });
      read.add(pool);
      continue;
    }
    // The balance is checked before the spend, so that the field named is the
    // one that is wrong.
    // A populated malformed amount is more informative than an absent
    // currency. Missing in both fields still follows the usual checks.
    if (nested != null && nested !== 0 && (!object(nested) || nested.exponent !== 2))
      changed("balance", "balance.credits: exponent", numberProblem(nested?.exponent) || "unknown form");
    for (const field of ["amount", "amount_without_scoped_credits"]) {
      if (credits[field] != null) requireAmount("balance", field, credits[field], true);
    }
    if (typeof credits.currency !== "string" || !/^[A-Za-z]{3}$/.test(credits.currency)) {
      changed("balance", "currency", textProblem(credits.currency));
    }
    if (nested && nested.exponent !== 2) changed("balance", "balance.credits: exponent", numberProblem(nested.exponent) || "unknown form");
    requireAmount("balance", "amount", credits.amount, true);
    requireAmount("balance", "amount_without_scoped_credits", credits.amount_without_scoped_credits, true);
    const grants = [];
    for (const field of ["tranches", "promo_tranches"]) {
      for (const tranche of credits[field] || []) {
        if (!object(tranche)) changed("balance", field, absent(tranche) || "unknown form");
        const granted = field + ": granted_amount_minor_units", remaining = field + ": remaining_amount_minor_units";
        requireAmount("balance", granted, tranche.granted_amount_minor_units);
        requireAmount("balance", remaining, tranche.remaining_amount_minor_units);
        if (tranche.remaining_amount_minor_units > tranche.granted_amount_minor_units) changed("balance", remaining, "larger than granted");
        if (!timestamp(tranche.granted_at)) changed("balance", field + ": granted_at", dateProblem(tranche.granted_at));
        if (tranche.expires_at != null && !timestamp(tranche.expires_at)) changed("balance", field + ": expires_at", dateProblem(tranche.expires_at));
        grants.push({ name: String(tranche.name || "API credit").trim().slice(0, 120),
          granted: tranche.granted_amount_minor_units, remaining: tranche.remaining_amount_minor_units,
          granted_at: tranche.granted_at, expires_at: tranche.expires_at ?? null });
      }
    }
    const promotional = (credits.promo_tranches || []).reduce((sum, tranche) => sum + tranche.remaining_amount_minor_units, 0);
    const balance = credits.amount_without_scoped_credits + promotional;
    requireAmount("balance", "computed balance", balance, true);
    requireAmount("spend", "amount", spend?.amount);
    requireResetTime();
    if (Math.abs(balance - credits.amount) > Math.max(5, Math.abs(credits.amount) * 0.01)) {
      throw Object.assign(new Error("The parts of the balance do not add up"), { amounts: [balance, credits.amount], currency: credits.currency });
    }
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
      if (!Array.isArray(workspaces)) changed("workspaces", "workspaces", absent(workspaces) || "a list expected");
      const spaces = new Set(["default", ...workspaces.map(workspace => String(workspace.id || "")).filter(Boolean)]);
      const daily = {};
      for (const space of spaces) {
        const costs = await request(base + "/workspaces/" + encodeURIComponent(space) +
          "/usage_cost?starting_on=" + startingOn + "&ending_before=" + endingBefore + "&group_by=api_key_id", "daily costs");
        if (!object(costs?.costs)) changed("daily costs", "costs", absent(costs?.costs) || "unknown form");
        for (const kind of ["costs", "web_search_costs", "code_execution_costs", "session_usage_costs"]) {
          if (costs[kind] != null && !object(costs[kind])) changed("daily costs", kind);
          for (const [date, rows] of Object.entries(costs[kind] || {})) {
            if (!/^\d{4}-\d{2}-\d{2}$/.test(date)) changed("daily costs", kind + ": date", "not a date");
            if (!Array.isArray(rows)) changed("daily costs", kind, absent(rows) || "a list expected");
            for (const row of rows) {
              const problem = numberProblem(row?.total, false, false);
              if (problem) changed("daily costs", kind + ": total", problem);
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
      failures.push({ pool, name, at: observedAt, error: String(error?.message || error), status: error?.status, part: error?.part, ...(error?.field ? {field:error.field, problem:error.problem} : {}),
        amounts: error?.amounts, currency: error?.currency });
      first ??= error && typeof error.message === "string" ? error : new Error("Unknown error");
    }
  }
  // With no organization read, the whole poll failed. The error still says
  // which pools this session lists, and which of them failed.
  if (first && !payloads.length && !noCredits.length) throw Object.assign(first, { listed: [...listed], failures });
  if (!shared) {
    for (const pool of Object.keys(cache)) {
      if (!seen.has(pool)) delete cache[pool];
    }
  }
  return { status: "ok", payloads, listed: [...listed], failures, ...(noCredits.length ? { noCredits } : {}) };
}

globalThis.readConsole = readConsole;
if (typeof module !== "undefined") module.exports = { readConsole };
