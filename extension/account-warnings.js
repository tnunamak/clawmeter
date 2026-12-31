"use strict";

// Pure presentation of an established account list. No browser, network or
// account lookup is performed here. A successful empty list is different from
// a missing or malformed list. The caller must supply current observations.
//
// age_seconds is the age of the account's last reading, or null when it has
// none. Five minutes matches the app's existing snapshot freshness rule.
// Whether a source is live right now does not make its recent numbers old.
const ACCOUNT_FRESH_SECONDS = 300;
const sourceNames = Object.freeze({
  api_credits: "Claude Console",
  resets: "Claude",
  openai: "OpenAI",
});
const months = ["Jan", "Feb", "Mar", "Apr", "May", "Jun", "Jul", "Aug", "Sep", "Oct", "Nov", "Dec"];

// OpenAI numbers arrive only when the billing page makes its own requests, so
// an open page that is idle can hold old numbers. Say when they were last seen
// instead of implying that the account itself is stale.
function oldText(source, name, age, now) {
  const seen = now - age * 1000;
  // An age too large for a date cannot be shown as a time, so keep the plain wording.
  if (source !== "openai" || Number.isNaN(new Date(seen).getTime())) return name + ": numbers are old.";
  return name + ": last seen " + lastSeen(seen, now) + ". Open or reload OpenAI billing to refresh.";
}

function lastSeen(ms, now) {
  const seen = new Date(ms), current = new Date(now);
  const sameDay = seen.getFullYear() === current.getFullYear() && seen.getMonth() === current.getMonth() && seen.getDate() === current.getDate();
  return sameDay ? clock(seen) : months[seen.getMonth()] + " " + seen.getDate() + ", " + clock(seen);
}

function clock(date) {
  return (date.getHours() % 12 || 12) + ":" + String(date.getMinutes()).padStart(2, "0") + (date.getHours() < 12 ? " AM" : " PM");
}

function isAccount(account) {
  return account !== null && typeof account === "object" &&
    Object.hasOwn(sourceNames, account.source) &&
    typeof account.name === "string" && account.name.trim().length > 0 &&
    typeof account.live === "boolean" &&
    (account.age_seconds === null || (Number.isFinite(account.age_seconds) && account.age_seconds >= 0));
}

// siteAccess is optional, already established status keyed by source. An
// unknown or failed account-list read cannot establish that browser access was
// denied. Neither a stale reading nor live:false establishes that either.
function accountWarnings(dto, siteAccess = {}, now = Date.now()) {
  if (!Array.isArray(dto?.accounts) || !Array.from(dto.accounts).every(isAccount)) {
    return { state: "unavailable", message: "Couldn't check account numbers.", rows: [] };
  }
  const rows = [];
  const sources = new Set();
  for (const account of dto.accounts) {
    const { source, name, age_seconds: age } = account;
    sources.add(source);
    if (age === null) {
      rows.push({ kind: "missing", source, name, text: name + ": numbers are missing.", requiresAction: false });
    } else if (age > ACCOUNT_FRESH_SECONDS) {
      rows.push({ kind: "old", source, name, text: oldText(source, name, age, now), requiresAction: false });
    }
  }
  // Report known site access separately and only for a source with an
  // established account. This model neither determines nor changes access.
  for (const source of sources) {
    if (siteAccess && Object.hasOwn(siteAccess, source) && siteAccess[source] === "denied") {
      rows.push({ kind: "site_access", source, text: sourceNames[source] + ": site access is unavailable.", requiresAction: true });
    }
  }
  return { state: "ok", rows };
}

if (typeof module !== "undefined" && module.exports) {
  module.exports = { ACCOUNT_FRESH_SECONDS, accountWarnings };
}
