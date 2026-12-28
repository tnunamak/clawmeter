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
  button.textContent = "Open a pinned tab";
  button.addEventListener("click", async () => {
    button.disabled = true;
    button.textContent = "Opening…";
    try {
      if (await chrome.runtime.sendMessage("open-claude") === false) throw new Error("the worker could not open a pinned tab");
    } catch {
      button.disabled = false;
      button.textContent = "Couldn't open a pinned tab. Try again.";
    }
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
  if (!status.delivery?.length) return { text: "Nothing to send to Clawmeter yet", tone: "" };
  return { text: "Sending to Clawmeter", tone: "ok" };
}

// unchecked says that some tabs were asleep or did not answer, so accounts
// signed in only there are missing from this reading.
function unchecked(status) {
  const count = status.unchecked || 0;
  return count ? [paragraph(`${count} tab${count === 1 ? "" : "s"} didn't answer; accounts signed in only there aren't shown. Open ${count === 1 ? "it" : "them"} to include ${count === 1 ? "it" : "them"}.`, "warn")] : [];
}

// untracked tells how to add accounts that Clawmeter does not track.
function untracked(accounts) {
  return accounts.some(account => account.delivery === "ignored")
    ? [fix("Add it to Clawmeter with", code("clawmeter providers source help claude"), "muted")]
    : [];
}

function claudeAccountWarning(error) {
  if (error === "Claude reset data changed format") return "Claude changed its format. Update Clawmeter.";
  if (error === "Claude request failed") return "Couldn't read. Refresh to try again.";
  return "couldn't read";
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
      return [...status.accounts.map(account => account.error ? row(account.name, claudeAccountWarning(account.error), "warn") : account.delivery === "ignored"
        ? row(account.name, "not in Clawmeter", "muted")
        : row(account.name, resetText(account))),
        ...unchecked(status), ...untracked(status.accounts)];
    case "no_tab":
      return [fix("Resets are read while a claude.ai tab is open.", openClaude(), "muted")];
    case "signed_out":
      return [fix("Signed out of claude.ai.", link("Sign in", "https://claude.ai/login"))];
    default:
      return [paragraph("Couldn't read claude.ai: " + status.error, "warn")];
  }
}

function credits(status) {
  if (!status) return [paragraph("Not read yet.", "muted")];
  if (status.state === "signed_out") return [fix("Signed out of the Claude Console.", link("Sign in", "https://platform.claude.com/"))];
  if (status.state !== "ok") return [paragraph("Couldn't read the Claude Console: " + status.error, "warn")];
  const rows = status.pools.map(pool => row(pool.name, money(pool.balance, pool.currency)));
  for (const failure of status.failures || []) rows.push(row(failure.name, "couldn't read", "warn"));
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
    const ok = status.openai.delivery === "saved";
    element("openai").replaceChildren(paragraph(ok ? "Billing reading saved. Balances and offers appear separately in Clawmeter." : "The billing reading couldn't reach Clawmeter. Open the app, then reopen billing.", ok ? "muted" : "warn"));
    element("open-openai").textContent = "Open OpenAI billing…";
  }
  element("updated").textContent = status?.at
    ? "Updated " + new Date(status.at).toLocaleTimeString(undefined, { hour: "numeric", minute: "2-digit" })
    : "";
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
  }
});

// A check that was already running when the popup opened lands here.
chrome.storage.session.onChanged.addListener(changes => {
  if (!changes.status) return;
  ++statusGeneration;
  render(changes.status.newValue);
});

void load();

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
