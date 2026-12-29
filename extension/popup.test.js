"use strict";

const test = require("node:test");
const assert = require("node:assert/strict");
const { readFileSync } = require("node:fs");
const vm = require("node:vm");

// popup loads popup.js against a minimal DOM and returns the rendered text.
function popup(initialStatus, readStatus = async () => ({ status: initialStatus }), sendMessage = async () => true) {
  const node = tag => ({ tag, children: [], textContent: "", className: "", handlers: {},
    append(...nodes) { this.children.push(...nodes); },
    after(node) { this.sibling = node; },
    setAttribute(name, value) { this[name] = value; },
    replaceChildren(...nodes) { this.children = nodes; },
    addEventListener(type, handler) { this.handlers[type] = handler; } });
  const elements = {};
  let onStorageChange;
  const context = vm.createContext({
    document: { createElement: node, getElementById: id => (elements[id] ??= node()) },
    chrome: { storage: { session: { get: readStatus, onChanged: { addListener(listener) { onStorageChange = listener; } } } }, runtime: { sendMessage } },
    Intl, Date,
  });
  vm.runInContext(readFileSync(require.resolve("./account-warnings.js"), "utf8"), context);
  vm.runInContext(readFileSync(require.resolve("./popup.js"), "utf8"), context);
  const text = n => typeof n === "string" ? n : [n.textContent, ...n.children.map(text)].filter(Boolean).join(" | ");
  return { context, text, changeStatus: status => onStorageChange({ status: { newValue: status } }) };
}

test("a delayed initial status cannot replace a newer session change", async () => {
  let resolveRead;
  const read = new Promise(resolve => { resolveRead = resolve; });
  const { context, changeStatus } = popup(undefined, () => read);
  const state = context.document.getElementById("connection-text");

  changeStatus({ off: "foreign" });
  assert.match(state.textContent, /Another user's Clawmeter/);
  resolveRead({ status: { off: true } });
  await new Promise(resolve => setImmediate(resolve));
  assert.match(state.textContent, /Another user's Clawmeter/);
});

test("an ordinary initial read still paints when no status changed", async () => {
  let resolveRead;
  const read = new Promise(resolve => { resolveRead = resolve; });
  const { context } = popup(undefined, () => read);
  const state = context.document.getElementById("connection-text");
  resolveRead({ status: { off: true } });
  await new Promise(resolve => setImmediate(resolve));
  assert.match(state.textContent, /Clawmeter app isn't running/);
});

test("a failed refresh preserves the last status and can retry", async () => {
  const initialStatus = { delivery: ["saved"], claude: { state: "ok", accounts: [] } };
  const { context } = popup(initialStatus);
  context.render(initialStatus);
  const button = context.document.getElementById("refresh");
  const status = context.document.getElementById("connection-text");
  const previous = status.textContent;
  let calls = 0;
  context.chrome.runtime.sendMessage = async message => {
    assert.equal(message, "poll");
    if (++calls === 1) throw new Error("synthetic poll error");
    return true;
  };
  await button.handlers.click();
  assert.equal(button.disabled, false);
  assert.equal(button.textContent, "Refresh");
  assert.equal(status.textContent, previous);
  assert.equal(button.sibling.role, "status");
  assert.match(button.sibling.textContent, /Couldn't refresh/);
  await button.handlers.click();
  assert.equal(button.sibling.textContent, "");
  assert.equal(calls, 2);
});

test("opening a pinned tab can be retried after the worker rejects", async () => {
  const { context } = popup();
  let sends = 0;
  context.chrome.runtime.sendMessage = async message => {
    assert.equal(message, "open-claude");
    if (++sends === 1) throw new Error("synthetic worker failure");
    return true;
  };
  const button = context.openClaude();
  await button.handlers.click();
  assert.equal(button.disabled, false);
  assert.match(button.textContent, /Try again/);
  await button.handlers.click();
  assert.equal(sends, 2);
});

test("opening a pinned tab can be retried after the worker replies false", async () => {
  const { context } = popup();
  let sends = 0;
  context.chrome.runtime.sendMessage = async () => ++sends === 1 ? false : true;
  const button = context.openClaude();
  await button.handlers.click();
  assert.equal(button.disabled, false);
  assert.match(button.textContent, /Try again/);
  await button.handlers.click();
  assert.equal(sends, 2);
});

test("a partial claude.ai reading with no accounts says numbers could not be checked, not that there is no plan", () => {
  const { context, text } = popup();
  const rendered = context.claude({ state: "ok", accounts: [], unchecked: 1 }).map(text).join("\n");
  assert.match(rendered, /Some account numbers couldn't be checked/);
  assert.doesNotMatch(rendered, /\btabs?\b/i);
  assert.doesNotMatch(rendered, /No Claude plan/);
  assert.match(context.claude({ state: "ok", accounts: [], unchecked: 0 }).map(text).join("\n"), /No Claude plan/);
});

test("a partial Console reading lists its pools and notes unchecked numbers", () => {
  const { context, text } = popup();
  const rendered = context.credits({ state: "ok", unchecked: 2, failures: [],
    pools: [{ name: "Team", balance: 1250, currency: "USD" }] }).map(text).join("\n");
  assert.match(rendered, /Team/);
  const expected = new Intl.NumberFormat(undefined, { style: "currency", currency: "USD" }).format(12.5);
  assert.ok(rendered.includes(expected), `expected ${expected} in ${rendered}`);
  assert.match(rendered, /Some account numbers couldn't be checked/);
  assert.doesNotMatch(rendered, /\btabs?\b/i);
});

test("each warning carries the action that clears it", () => {
  const { context, text } = popup();
  const [noTab] = context.claude({ state: "no_tab" });
  assert.match(text(noTab), /Visit claude\.ai to refresh account numbers/);
  assert.doesNotMatch(text(noTab), /\btabs?\b/i);
  // A closed tab is a normal state, not a warning.
  assert.equal(noTab.className, "muted");
  assert.equal(noTab.children.at(-1).tag, "button");
  assert.equal(noTab.children.at(-1).textContent, "Open Claude");
  const [signedOut] = context.claude({ state: "signed_out" });
  assert.equal(signedOut.children.at(-1).href, "https://claude.ai/login");
  const [consoleOut] = context.credits({ state: "signed_out" });
  assert.equal(consoleOut.children.at(-1).href, "https://platform.claude.com/");
});

test("an account Clawmeter does not track says how to add it", () => {
  const { context, text } = popup();
  const rendered = account => context.claude({ state: "ok", accounts: [account] }).map(text).join("\n");
  assert.match(rendered({ name: "Team", resets: 0, delivery: "ignored" }), /not in Clawmeter[\s\S]*providers source help claude/);
  assert.doesNotMatch(rendered({ name: "Max", resets: 1, delivery: "saved" }), /providers source/);
});

test("Fable resets are shown apart from weekly resets", () => {
  const { context, text } = popup();
  const rendered = account => context.claude({ state: "ok", accounts: [account] }).map(text).join("\n");
  assert.match(rendered({ name: "Max", resets: 2, fableResets: 3, delivery: "saved" }), /2 resets, 3 Fable resets/);
  assert.match(rendered({ name: "Max", resets: 0, fableResets: 1, delivery: "saved" }), /1 Fable reset/);
  assert.match(rendered({ name: "Max", resets: 0, fableResets: 0, delivery: "saved" }), /no resets/);
});

test("the connection line names each way a reading can fail", () => {
  const { context } = popup();
  assert.match(context.connection(undefined).text, /Waiting for the first reading/);
  assert.equal(context.connection({ delivery: ["saved", "ignored"] }).tone, "ok");
  assert.match(context.connection({ delivery: ["unreachable"], off: true }).text, /isn't running/);
  assert.match(context.connection({ delivery: ["rejected"], refused: "rejected" }).text, /update Clawmeter/);
  assert.match(context.connection({ delivery: ["clock"], refused: "clock" }).text, /check your computer clock/i);
  assert.match(context.connection({ delivery: ["saved", "failed"], refused: "failed" }).text, /couldn't save/);
  // A check that sent nothing shows what the last one found.
  assert.match(context.connection({ delivery: [], off: true }).text, /isn't running/);
  assert.match(context.connection({ delivery: ["foreign"], off: "foreign" }).text, /Another user's Clawmeter/);
  assert.match(context.connection({ delivery: [], refused: "failed" }).text, /couldn't save/);
  assert.match(context.connection({ delivery: [], refused: "rejected" }).text, /update Clawmeter/);
  assert.match(context.connection({ delivery: [] }).text, /Nothing to send/);
});

test("the billing row explains a refused clock reading", () => {
  const { context, text } = popup();
  context.render({ openai: { delivery: "clock" } });
  assert.match(text(context.document.getElementById("openai")), /check your computer clock/i);
});

test("a refresh the worker answers false shows the failed notice; undefined does not", async () => {
  const { context } = popup({ delivery: ["saved"], claude: { state: "ok", accounts: [] } });
  const button = context.document.getElementById("refresh");
  const answers = [false, undefined, true];
  context.chrome.runtime.sendMessage = async message => {
    assert.equal(message, "poll");
    return answers.shift();
  };
  await button.handlers.click();
  assert.equal(button.disabled, false);
  assert.equal(button.textContent, "Refresh");
  assert.match(button.sibling.textContent, /Couldn't refresh\. Try again\./);
  await button.handlers.click();
  assert.equal(button.sibling.textContent, "");
  await button.handlers.click();
  assert.equal(button.sibling.textContent, "");
});

for (const [worker, answer, shown] of [["the same worker", "aa11", false], ["an older worker", "0099", true], ["a worker that does not know the question", undefined, true]]) {
  test(`the popup ${shown ? "offers a reload to" : "says nothing about"} ${worker}`, async () => {
    const { context, text } = popup();
    let reloads = 0;
    context.fetch = async () => ({ text: async () => '"use strict";\nconst build = "aa11";\n' });
    context.chrome.runtime.getURL = path => path;
    context.chrome.runtime.reload = () => { reloads++; };
    context.chrome.runtime.sendMessage = async () => answer;
    const notice = context.document.getElementById("replaced");
    notice.hidden = true;
    await context.showIfReplaced();
    assert.equal(notice.hidden, !shown);
    if (!shown) return;
    assert.match(text(notice), /still runs an older version/);
    notice.children[0].children[0].handlers.click();
    assert.equal(reloads, 1);
  });
}

test("a row that couldn't be read says why and what to do, never an answer's text", () => {
  const { context, text } = popup();
  const shown = failure => context.credits({ state: "ok", pools: [], failures: [{ name: "Team", ...failure }] }).map(text).join("\n");
  const failure = { error: "Claude Console request failed", part: "daily costs" };
  for (const [input, expected] of [
    [{ ...failure, status: 401 }, /sign in again.*Sign in/],
    [{ ...failure, status: 403 }, /doesn't show the daily costs to this sign-in \(error 403\).*open billing/],
    [{ ...failure, status: 404 }, /no answer for the daily costs \(error 404\).*Open the Claude Console/],
    [{ ...failure, status: 429 }, /fewer requests.*tries again by itself/],
    [{ ...failure, status: 503 }, /problem of its own.*error 503.*tries again by itself/],
    [{ ...failure, status: 418 }, /error 418.*report it/],
    [{ error: "Claude Console credit data changed format", part: "balance" }, /answer for the balance.*Update Clawmeter/],
    [{ error: "Team: the daily costs do not match the spend yet. It will be tried again by itself." }, /don't add up.*tries again by itself/],
    [{ error: "Team: the daily costs do not match the spend yet. It will be tried again by itself.", amounts: [310, 500], currency: "usd" }, /spend yet \(\D*3\.10\D* of \D*5\.00\D*\)/],
    [{ error: "The parts of the balance do not add up", amounts: [310, 500], currency: "usd" }, /add up to \D*3\.10\D*, but the Claude Console says \D*5\.00\D*\. Update/],
    [{ error: "Redirected" }, /another page.*sign in again.*Open the Claude Console/],
    [{ error: "Unreadable answer" }, /a page instead of data.*Open the Claude Console/],
    [{ error: "Tab did not answer" }, /couldn't check the latest numbers.*Open the Claude Console/],
    [{ error: "Not reached" }, /couldn't be reached.*tries again by itself/],
    [{ error: "secret-fixture", part: "secret-fixture" }, /doesn't know why.*tries again by itself.*report it/],
  ]) {
    const rendered = shown(input);
    assert.match(rendered, /^Team \| couldn't read \| /);
    assert.match(rendered, expected);
    assert.doesNotMatch(rendered, /secret-fixture/);
  }
  for (const section of ["credits", "claude"]) {
    const rendered = context[section]({ state: "error", error: "secret-fixture" }).map(text).join("\n");
    assert.match(rendered, /couldn't read.*doesn't know why/);
    assert.doesNotMatch(rendered, /secret-fixture/);
  }
});

test("a format refusal adds only the fixed field and problem; a zero-credit organization is named", () => {
  const {context, text} = popup();
  const render = failures => context.credits({state:"ok", pools:[], noCredits:[{name:"Empty"}], failures}).map(text).join("\n");
  const row = {name:"Example", error:"Claude Console credit data changed format", part:"balance", field:"currency", problem:"missing"};
  const shown=render([row]);
  assert.match(shown,/The answer for the balance has a form/);
  assert.match(shown,/currency: missing/);
  assert.match(shown,/Empty.*no credits/);
  assert.doesNotMatch(render([{...row,field:"PRIVATE_FIELD_987654321",problem:"PRIVATE_PROBLEM"}]),/PRIVATE_FIELD|PRIVATE_PROBLEM/);
});

const accountFreshnessReply = (accounts, siteAccess = {}, origins = {}) => ({ answer: { accounts }, siteAccess, origins });
const freshnessAccount = (source, name, age_seconds) => ({ source, name, age_seconds, live: false });
const settleFreshness = () => new Promise(resolve => setImmediate(resolve));

test("account numbers name missing and old accounts without tab wording", async () => {
  const { context, text } = popup(undefined, undefined, async message => message === "account-freshness"
    ? accountFreshnessReply([
      freshnessAccount("api_credits", "Example team", null),
      freshnessAccount("resets", "Example person", 301),
      freshnessAccount("openai", "Fresh example", 300),
    ]) : true);
  await settleFreshness();
  const block = context.document.getElementById("account-warnings");
  assert.equal(block.children.length, 2);
  assert.equal(text(block.children[0]), "Example team: numbers are missing.");
  assert.equal(text(block.children[1]), "Example person: numbers are old.");
  assert.doesNotMatch(text(block), /\btabs?\b/i);
  assert.equal(block.children[0].className, "warn");
});

test("unavailable account numbers show one line for absent and failed replies", async () => {
  for (const answer of [null, undefined, { answer: null }, new Error("synthetic worker failure")]) {
    const { context, text } = popup(undefined, undefined, async message => {
      if (message !== "account-freshness") return true;
      if (answer instanceof Error) throw answer;
      return answer;
    });
    await settleFreshness();
    const block = context.document.getElementById("account-warnings");
    assert.equal(block.children.length, 1);
    assert.equal(text(block.children[0]), "Couldn't check account numbers.");
    assert.equal(block.children[0].className, "warn");
  }
});

test("site access text only names known denied sources with accounts", async () => {
  const { context, text } = popup(undefined, undefined, async message => message === "account-freshness"
    ? accountFreshnessReply([
      freshnessAccount("api_credits", "Example team", 0),
      freshnessAccount("api_credits", "Example other", 0),
      freshnessAccount("resets", "Example person", 0),
    ], { api_credits: "denied", resets: "unknown", openai: "denied" }) : true);
  await settleFreshness();
  const block = context.document.getElementById("account-warnings");
  assert.equal(block.children.length, 1);
  assert.match(text(block), /Claude Console: site access is unavailable/);
  assert.doesNotMatch(text(block), /OpenAI|\btabs?\b/i);
});

test("a denied site gets one button that asks Chrome for that site, then rereads", async () => {
  const requests = [];
  const whileAsking = [];
  let reads = 0;
  const { context, text } = popup(undefined, undefined, async message => {
    if (message !== "account-freshness") return true;
    reads++;
    return accountFreshnessReply([freshnessAccount("api_credits", "Example team", 0)],
      { api_credits: "denied" }, { api_credits: "https://platform.claude.com/*" });
  });
  context.chrome.permissions = { request: async request => {
    whileAsking.push({ disabled: button.disabled, text: button.textContent });
    requests.push(request);
    return true;
  } };
  await settleFreshness();
  const block = context.document.getElementById("account-warnings");
  const button = block.children[0].children.at(-1);
  assert.equal(button.tag, "button");
  assert.equal(button.textContent, "Allow access");
  assert.match(text(block), /Claude Console: site access is unavailable\./);
  await button.handlers.click();
  await settleFreshness();
  assert.deepEqual(JSON.parse(JSON.stringify(requests)), [{ origins: ["https://platform.claude.com/*"] }]);
  assert.deepEqual(whileAsking, [{ disabled: true, text: "Asking…" }]);
  assert.equal(reads, 2);
});

test("a site request that is refused or fails still rereads the numbers and offers the button again", async () => {
  let reads = 0;
  const { context } = popup(undefined, undefined, async message => {
    if (message !== "account-freshness") return true;
    reads++;
    return accountFreshnessReply([freshnessAccount("openai", "Example org", 0)],
      { openai: "denied" }, { openai: "https://platform.openai.com/*" });
  });
  context.chrome.permissions = { request: async () => { throw new Error("synthetic refusal"); } };
  await settleFreshness();
  const block = context.document.getElementById("account-warnings");
  await block.children[0].children.at(-1).handlers.click();
  await settleFreshness();
  const again = block.children[0].children.at(-1);
  assert.equal(reads, 2);
  assert.equal(again.textContent, "Allow access");
  assert.ok(!again.disabled);
});

test("fresh accounts with granted or unknown access show no warnings", async () => {
  const { context } = popup(undefined, undefined, async message => message === "account-freshness"
    ? accountFreshnessReply([
      freshnessAccount("api_credits", "Example team", 0),
      freshnessAccount("resets", "Example person", 300),
    ], { api_credits: "granted", resets: "unknown", openai: "denied" }) : true);
  await settleFreshness();
  assert.equal(context.document.getElementById("account-warnings").children.length, 0);
});

test("Refresh rereads account numbers and a late initial reply cannot replace the newer block", async () => {
  let resolveInitial;
  const opening = new Promise(resolve => { resolveInitial = resolve; });
  let reads = 0;
  const { context, text } = popup(undefined, undefined, async message => {
    if (message !== "account-freshness") return true;
    if (++reads === 1) return opening;
    return accountFreshnessReply([freshnessAccount("resets", "New example", 301)]);
  });
  await context.document.getElementById("refresh").handlers.click();
  await settleFreshness();
  const block = context.document.getElementById("account-warnings");
  assert.equal(reads, 2);
  assert.equal(text(block), "New example: numbers are old.");
  resolveInitial(accountFreshnessReply([freshnessAccount("resets", "Old example", null)]));
  await settleFreshness();
  assert.equal(text(block), "New example: numbers are old.");
});
