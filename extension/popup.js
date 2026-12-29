"use strict";

const element = id => document.getElementById(id);

function paragraph(text, className) {
  const p = document.createElement("p");
  p.textContent = text;
  if (className) p.className = className;
  return p;
}

function row(name, value, className) {
  const div = document.createElement("div");
  div.className = "row" + (className ? " " + className : "");
  div.append(paragraph(name), paragraph(value));
  return div;
}

function link(text, href) {
  const a = document.createElement("a");
  a.textContent = text;
  a.href = href;
  a.target = "_blank";
  return a;
}

function code(text) {
  const element = document.createElement("code");
  element.textContent = text;
  return element;
}

// fix is a warning followed by the one action that clears it.
function fix(text, action, className = "warn") {
  const p = paragraph(text + " ", className);
  p.append(action);
  return p;
}

// openClaude asks the worker to open a pinned claude.ai tab and read it.
function openClaude() {
  const button = document.createElement("button");
  button.type = "button";
  button.textContent = "Open Claude";
  button.addEventListener("click", async () => {
    button.disabled = true;
    button.textContent = "Opening…";
    try {
      if (await chrome.runtime.sendMessage("open-claude") === false) throw new Error("the worker could not open a pinned tab");
    } catch {
      button.disabled = false;
      button.textContent = "Couldn't open Claude. Try again.";
    }
  });
  return button;
}

// allowAccess asks Chrome to grant one site, which the account reading needs.
// Chrome shows its prompt only for a click, so the request is made here, in the
// handler. A refused or failed request rereads the block, which offers the
// button again.
function allowAccess(origin) {
  const button = document.createElement("button");
  button.type = "button";
  button.textContent = "Allow access";
  button.addEventListener("click", async () => {
    button.disabled = true;
    button.textContent = "Asking…";
    try {
      await chrome.permissions.request({ origins: [origin] });
    } catch {}
    void loadAccountWarnings();
  });
  return button;
}

const money = (minor, currency) => {
  try {
    return new Intl.NumberFormat(undefined, { style: "currency", currency }).format(minor / 100);
  } catch {
    return (minor / 100).toFixed(2) + " " + currency;
  }
};

// connection says whether the last readings reached the Clawmeter app. A
// check that sent nothing carries what the check before it found.
function connection(status) {
  if (!status) return { text: "Waiting for the first reading", tone: "" };
  if (status.off === "foreign") return { text: "Another user's Clawmeter is answering on this computer", tone: "bad" };
  if (status.off) return { text: "The Clawmeter app isn't running", tone: "bad" };
  if (status.refused === "rejected") return { text: "Clawmeter refused a reading; update Clawmeter", tone: "bad" };
  if (status.refused === "failed") return { text: "Clawmeter couldn't save a reading", tone: "bad" };
  if (status.refused === "clock") return { text: "Clawmeter refused the reading time; check your computer clock", tone: "bad" };
  if (!status.delivery?.length) return { text: "Nothing to send to Clawmeter yet", tone: "" };
  return { text: "Sending to Clawmeter", tone: "ok" };
}

// An incomplete reading is not evidence that an account is absent.
function unchecked(status) {
  return status.unchecked ? [paragraph("Some account numbers couldn't be checked. Visit the site to refresh them.", "warn")] : [];
}

// untracked tells how to add accounts that Clawmeter does not track.
function untracked(accounts) {
  return accounts.some(account => account.delivery === "ignored")
    ? [fix("Add it to Clawmeter with", code("clawmeter providers source help claude"), "muted")]
    : [];
}

const claudeSite = { name: "claude.ai", home: "https://claude.ai/", signIn: "https://claude.ai/login" };
const consoleSite = { name: "the Claude Console", home: "https://platform.claude.com/", signIn: "https://platform.claude.com/",
  billing: "https://platform.claude.com/settings/billing" };

// why says in plain words why a read failed and what the person can do. It
// never repeats an error's text, which can hold a piece of an answer.
function why(site, { error = "", status, part, amounts, currency }) {
  const what = ["organizations", "balance", "spend", "workspaces", "daily costs"].includes(part) ? "the " + part : "its data";
  const retry = "Clawmeter tries again by itself.";
  const open = () => link("Open " + site.name, site.home);
  if (/daily costs do not match the spend yet/.test(error)) {
    const sums = Number.isFinite(amounts?.[0]) ? ` (${money(amounts[0], currency)} of ${money(amounts[1], currency)})` : "";
    return [`The daily costs don't add up to the month's spend yet${sums}, often because they arrive late. ${retry} If this lasts for hours,`, report()];
  }
  if (/balance do not add up/.test(error)) {
    return [`The parts of the balance add up to ${money(amounts[0], currency)}, but the Claude Console says ${money(amounts[1], currency)}. Update Clawmeter. If it is up to date,`, report()];
  }
  if (/changed format/.test(error)) {
    return [`The answer for ${what} has a form this version doesn't know. Update Clawmeter. If it is up to date,`, report()];
  }
  if (status === 401) return [`${capital(site.name)} asks you to sign in again.`, link("Sign in", site.signIn)];
  if (status === 403) return [`${capital(site.name)} doesn't show ${what} to this sign-in (error 403).`, site.billing ? link("See if you can open billing", site.billing) : open()];
  if (status === 404) return [`${capital(site.name)} has no answer for ${what} (error 404).`, open()];
  if (status === 429) return [`${capital(site.name)} asks for fewer requests (error 429). ${retry}`];
  if (status >= 500) return [`${capital(site.name)} had a problem of its own (error ${Number(status)}). ${retry}`];
  if (Number.isInteger(status)) return [`${capital(site.name)} refused ${what} (error ${status}). ${retry} If this lasts for hours,`, report()];
  if (error === "Redirected") return [`${capital(site.name)} sent Clawmeter to another page. You may have to sign in again.`, open()];
  if (error === "Unreadable answer") return [`${capital(site.name)} sent a page instead of data. It may want something from you.`, open()];
  if (error === "Tab did not answer") return ["Clawmeter couldn't check the latest numbers. Visit the site to refresh them.", open()];
  if (error === "Timeout" || error === "Not reached") return [`${capital(site.name)} couldn't be reached. ${retry} If this lasts,`, link("open it yourself", site.home)];
  return [`Clawmeter doesn't know why. ${retry} If this lasts for hours,`, report()];
}

const capital = text => text === "claude.ai" ? text : text[0].toUpperCase() + text.slice(1);
const report = () => link("report it", "https://github.com/tnunamak/clawmeter/issues");

// unread is a row for something that could not be read, with the reason below.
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

function unread(site, failure) {
  const div = document.createElement("div");
  div.className = "unread";
  const [text, action] = why(site, failure);
  div.append(row(failure.name, "couldn't read", "warn"), action ? fix(text, action, "reason") : paragraph(text, "reason"));
  const detail = diagnosticOf(failure);
  if (failure.error === "Claude Console credit data changed format" && detail.field) div.append(paragraph(detail.field + ": " + detail.problem, "reason"));
  return div;
}

// resetText says how many weekly and Fable resets an account has. A Fable
// reset refills only the Fable allowance, so it is never counted as a reset
// of the week.
function resetText(account) {
  const plural = (n, word) => `${n} ${word}${n === 1 ? "" : "s"}`;
  const parts = [];
  if (account.resets) parts.push(plural(account.resets, "reset"));
  if (account.fableResets) parts.push(plural(account.fableResets, "Fable reset"));
  return parts.length ? parts.join(", ") : "no resets";
}

function claude(status) {
  if (!status) return [paragraph("Not read yet.", "muted")];
  switch (status.state) {
    case "ok":
      if (!status.accounts?.length) {
        return status.unchecked ? unchecked(status) : [paragraph("No Claude plan in this browser.", "muted")];
      }
      return [...status.accounts.map(account => account.error ? unread(claudeSite, account) : account.delivery === "ignored"
        ? row(account.name, "not in Clawmeter", "muted")
        : row(account.name, resetText(account))),
        ...unchecked(status), ...untracked(status.accounts)];
    case "no_tab":
      return [fix("Visit claude.ai to refresh account numbers.", openClaude(), "muted")];
    case "signed_out":
      return [fix("Signed out of claude.ai.", link("Sign in", "https://claude.ai/login"))];
    default:
      return [unread(claudeSite, { ...status, name: "claude.ai" })];
  }
}

function credits(status) {
  if (!status) return [paragraph("Not read yet.", "muted")];
  if (status.state === "signed_out") return [fix("Signed out of the Claude Console.", link("Sign in", "https://platform.claude.com/"))];
  if (status.state !== "ok") return [unread(consoleSite, { ...status, name: "The Claude Console" })];
  const rows = status.pools.map(pool => row(pool.name, money(pool.balance, pool.currency)));
  for (const pool of status.noCredits || []) rows.push(row(pool.name, "no credits", "muted"));
  for (const failure of status.failures || []) rows.push(unread(consoleSite, failure));
  rows.push(...unchecked(status));
  return rows.length ? rows : [paragraph("No API organizations.", "muted")];
}

function render(status) {
  const state = connection(status);
  element("connection").className = state.tone;
  element("connection-text").textContent = state.text;
  element("claude").replaceChildren(...claude(status?.claude));
  element("console").replaceChildren(...credits(status?.console));
  if (status?.openai) {
    const delivery = status.openai.delivery;
    const message = {
      saved: "Billing reading saved. Balances and offers appear separately in Clawmeter.",
      clock: "Clawmeter refused the billing reading time. Check your computer clock.",
      rejected: "Clawmeter couldn't use the billing reading. Reopen billing to try again.",
      failed: "Clawmeter couldn't save the billing reading. Reopen billing to try again.",
    }[delivery] ?? "The billing reading couldn't reach Clawmeter. Open the app, then reopen billing.";
    element("openai").replaceChildren(paragraph(message, delivery === "saved" ? "muted" : "warn"));
    element("open-openai").textContent = "Open OpenAI billing…";
  }
  element("updated").textContent = status?.at
    ? "Updated " + new Date(status.at).toLocaleTimeString(undefined, { hour: "numeric", minute: "2-digit" })
    : "";
}

// Saved-account warnings come from one UI-only reply. A refresh can finish
// before the opening read, so only the latest reply is shown.
let freshnessGeneration = 0;

async function loadAccountWarnings() {
  const block = element("account-warnings");
  if (!block) return;
  const generation = ++freshnessGeneration;
  let reply = null;
  try {
    reply = await chrome.runtime.sendMessage("account-freshness");
  } catch {}
  if (generation !== freshnessGeneration) return;
  const origins = reply?.origins ?? {};
  const result = typeof accountWarnings === "function"
    ? accountWarnings(reply?.answer ?? null, reply?.siteAccess ?? {})
    : { state: "unavailable", message: "Couldn't check account numbers.", rows: [] };
  block.replaceChildren(...(result.state === "unavailable"
    ? [paragraph(result.message, "warn")]
    : result.rows.map(row => row.kind === "site_access" && origins[row.source]
      ? fix(row.text, allowAccess(origins[row.source]))
      : paragraph(row.text, "warn"))));
}

let statusGeneration = 0;

async function load() {
  const generation = ++statusGeneration;
  const { status } = await chrome.storage.session.get("status");
  if (generation === statusGeneration) render(status);
}

const refreshButton = element("refresh");
const refreshNotice = paragraph("", "warn");
refreshNotice.setAttribute("role", "status");
refreshButton.after(refreshNotice);
refreshButton.addEventListener("click", async () => {
  const button = refreshButton;
  refreshNotice.textContent = "";
  button.disabled = true;
  button.textContent = "Reading…";
  try {
    if (await chrome.runtime.sendMessage("poll") === false) throw new Error("the refresh failed");
    await load();
  } catch {
    refreshNotice.textContent = "Couldn't refresh. Try again.";
  } finally {
    button.disabled = false;
    button.textContent = "Refresh";
    void loadAccountWarnings();
  }
});

// A check that was already running when the popup opened lands here.
chrome.storage.session.onChanged.addListener(changes => {
  if (!changes.status) return;
  ++statusGeneration;
  render(changes.status.newValue);
});

void load();
void loadAccountWarnings();

// showIfReplaced says when the browser still runs the worker of an older
// Clawmeter. This popup already comes from the new files. A worker from
// before this check does not know the question and answers nothing.
async function showIfReplaced() {
  const response = await fetch(chrome.runtime.getURL("background.js"), { cache: "no-store" });
  const installed = /^const build = "(\w+)";$/m.exec(await response.text())?.[1];
  if (!installed || installed === await chrome.runtime.sendMessage("build")) return;
  const button = document.createElement("button");
  button.type = "button";
  button.textContent = "Reload it";
  button.addEventListener("click", () => chrome.runtime.reload());
  const notice = element("replaced");
  notice.replaceChildren(fix("Your browser still runs an older version of this extension.", button));
  notice.hidden = false;
}
void showIfReplaced().catch(() => {});

element("open-openai")?.addEventListener("click", async () => {
  const button = element("open-openai");
  button.disabled = true;
  try {
    // Permission follows an explicit user gesture; upgrades never enable it.
    const allowed = await chrome.permissions.request({ origins: ["https://platform.openai.com/*"] });
    if (!allowed) return;
    const opened = await chrome.runtime.sendMessage("open-openai");
    element("openai").replaceChildren(paragraph(opened ? "Open Billing overview and Credit grants. Clawmeter reads the page's checks; it never links or claims for you." : "Couldn't open billing. Try again.", opened ? "muted" : "warn"));
  } catch {
    element("openai").replaceChildren(paragraph("Couldn't connect OpenAI billing. Try again.", "warn"));
  } finally { button.disabled = false; }
});
