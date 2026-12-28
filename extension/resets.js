"use strict";

const claudeOrigin = "https://claude.ai";
// The Console's plan renewal date changes monthly, so each organization's
// link state is read at most once an hour.
const linkStateTTL = 60 * 60 * 1000;
// After a failed renewal request, try again this soon instead of an hour.
const linkStateRetry = 5 * 60 * 1000;

// readResets reads promotional reset grants for each claude.ai organization in
// the signed-in session and posts one payload per organization. The receiver
// keeps only organizations that match a Claude source set up in Clawmeter.
// A caller that reads several sessions passes one set of organizations
// already read; one that failed in a session can still be read by the next.
// links caches each organization's renewal lookup across polls. postDuet
// receives each organization's Claude Duet weekly bonus, which the same usage
// response carries, whether or not the organization has reset grants.
async function readResets(getJSON, now, post = async () => {}, read = new Set(), links = new Map(), postDuet = async () => {}) {
  const clock = typeof now === "function" ? now : () => now;
  const time = new Date(clock()).getTime();
  if (!Number.isFinite(time)) throw new Error("Invalid poll time");
  const changed = () => { throw new Error("Claude reset data changed format"); };
  const timestamp = value => typeof value === "string" && Number.isFinite(Date.parse(value));
  const request = async path => {
    const result = await getJSON(claudeOrigin + path);
    const status = result !== null && typeof result === "object" && !Array.isArray(result) &&
      Number.isFinite(result.status) ? result.status : undefined;
    if (status === undefined || status < 200 || status >= 300) {
      const error = new Error("Claude request failed");
      error.status = status;
      throw error;
    }
    return result.body;
  };
  // The renewal date is extra: any failure or unexpected answer means none.
  const renewalOf = async (id, at) => {
    const cached = links.get(id);
    if (cached && Math.max(0, at - cached.at) < linkStateTTL) return cached.next;
    let next = null;
    try {
      const state = await request(`/api/quirky-lollipop/link-state?organization_uuid=${encodeURIComponent(id)}`);
      if (state?.status === "linked" && timestamp(state.next_grant_at)) next = new Date(Date.parse(state.next_grant_at)).toISOString();
    } catch {
      // A failed request is tried again after five minutes, and the date
      // known before stays in use until then. Dating the entry back by the
      // rest of the hour keeps the saved { at, next } shape: a version that
      // only knows the hour also retries then and shows the same date
      // meanwhile, and entries it saved are read the same way here.
      next = cached?.next ?? null;
      links.set(id, { at: at - (linkStateTTL - linkStateRetry), next });
      return next;
    }
    links.set(id, { at, next });
    return next;
  };
  let data;
  try {
    data = await request("/api/organizations");
  } catch (error) {
    if (error.status === 401 || error.status === 403) return { status: "signed_out", payloads: [] };
    throw error;
  }
  const organizations = Array.isArray(data) ? data : data?.organizations;
  if (!Array.isArray(organizations)) changed();
  const payloads = [];
  // Each organization's name and what Clawmeter did with its reading, for
  // the popup.
  const accounts = [];
  // The organizations that answered and have no reset grants.
  const without = [];
  const seen = new Set();
  let failure = null;
  for (const organization of organizations) {
    const id = String(organization?.uuid || organization?.id || "");
    if (!id || seen.has(id) || read.has(id)) continue;
    seen.add(id);
    const name = String(organization?.name || "Claude").trim().slice(0, 120);
    // One organization's failure must not hide the others.
    try {
      // A Duet bonus is dated from before the request, so its age is never
      // understated by the time the request took.
      const asked = clock();
      let usage;
      try {
        usage = await request(`/api/organizations/${encodeURIComponent(id)}/usage?at_wall=1&skip_spend=1`);
      } catch (error) {
        // Organizations without a chat plan, such as API-only ones, have no usage.
        if (error.status === 403 || error.status === 404) continue;
        throw error;
      }
      await sendDuet(usage?.maple_sundial, id, asked, postDuet);
      if (!usage || typeof usage !== "object" || Array.isArray(usage)) changed();
      const resets = usage?.cedar_ember;
      if (resets == null) {
        // Another member of the organization, signed in elsewhere, may have
        // some, so it does not count as read.
        without.push(id);
        continue;
      }
      const offered = resets.eligible === false ? [] : resets.grants;
      if (!Array.isArray(offered) || offered.length > 100) changed();
      const grants = [];
      for (const grant of offered) {
        if (!Number.isInteger(grant?.resets_left) || grant.resets_left < 0 || (grant.resets_left > 0 &&
            (typeof grant.paused !== "boolean" || !timestamp(grant.starts_at) || !timestamp(grant.ends_at) ||
              Date.parse(grant.starts_at) >= Date.parse(grant.ends_at))) ||
            (grant.type !== undefined && typeof grant.type !== "string")) changed();
        // "weekly" resets the week; "full" is a Fable reset, which refills only
        // the Fable allowance. The receiver counts them apart.
        const forwarded = { resets_left: grant.resets_left, starts_at: grant.starts_at, ends_at: grant.ends_at, paused: grant.paused };
        if (typeof grant.type === "string") forwarded.type = grant.type.slice(0, 32);
        grants.push(forwarded);
      }
      // Date each organization by its own read; a slow poll must not age later ones.
      const observed = clock();
      const payload = { observed_at: new Date(observed).toISOString(), organization: id, grants };
      const nextCredit = await renewalOf(id, observed);
      if (nextCredit) payload.next_credit_at = nextCredit;
      const delivery = await post(payload);
      payloads.push(payload);
      read.add(id);
      // Count only resets usable now; the receiver gets every grant.
      const usable = grants.filter(grant => grant.resets_left > 0 && !grant.paused &&
        Date.parse(grant.starts_at) <= observed && observed < Date.parse(grant.ends_at));
      const count = type => usable.filter(grant => (grant.type ?? "weekly") === type)
        .reduce((sum, grant) => sum + grant.resets_left, 0);
      accounts.push({ name, resets: count("weekly"), fableResets: count("full"), delivery });
    } catch (error) {
      failure ??= error;
      accounts.push({ organization: id, name, error: String(error?.message || error), status: error?.status });
    }
  }
  // With no organization read, the whole poll failed. The error still says
  // which organizations failed.
  if (failure && !payloads.length && !without.length) {
    throw Object.assign(failure && typeof failure.message === "string" ? failure : new Error("Unknown error"), { failures: accounts.filter(account => account.error) });
  }
  return { status: "ok", payloads, accounts, without };
}

// The fields of claude.ai's Duet bonus object that Clawmeter reads. Only
// these are forwarded, so a new field on claude.ai's side changes nothing.
const duetFields = ["limit_dollars", "remaining_dollars", "resets_at", "ends_at", "state", "locked_reason", "daily_remaining_dollars"];

// sendDuet posts an organization's Duet bonus, dated when it was asked for.
// The page read is the only source: no copy is kept, so Clawmeter's freshness
// limit stops Duet work as soon as reads stop. A read with no bonus object,
// or one that is not an object, posts a null bonus, which revokes the last
// one at once.
async function sendDuet(bonus, organization, asked, postDuet) {
  let forwarded = null;
  if (bonus !== null && typeof bonus === "object" && !Array.isArray(bonus)) {
    forwarded = {};
    for (const field of duetFields) {
      if (field in bonus) forwarded[field] = bonus[field];
    }
  }
  await postDuet({ observed_at: new Date(asked).toISOString(), organization, bonus: forwarded });
}

if (typeof module !== "undefined") module.exports = { readResets };
