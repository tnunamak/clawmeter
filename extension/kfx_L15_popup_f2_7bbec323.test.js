"use strict";

const test = require("node:test");
const assert = require("node:assert/strict");
const { readFileSync } = require("node:fs");
const vm = require("node:vm");

// popup loads popup.js against a minimal DOM and returns the rendered text.
function popup(initialStatus) {
  const node = tag => ({ tag, children: [], textContent: "", className: "", handlers: {},
    append(...nodes) { this.children.push(...nodes); },
    after(node) { this.sibling = node; },
    setAttribute(name, value) { this[name] = value; },
    replaceChildren(...nodes) { this.children = nodes; },
    addEventListener(type, handler) { this.handlers[type] = handler; } });
  const elements = {};
  const context = vm.createContext({
    document: { createElement: node, getElementById: id => (elements[id] ??= node()) },
    chrome: { storage: { session: { get: async () => ({ status: initialStatus }), onChanged: { addListener() {} } } }, runtime: { sendMessage: async () => true } },
    Intl, Date,
  });
  vm.runInContext(readFileSync(require.resolve("./popup.js"), "utf8"), context);
  const text = n => typeof n === "string" ? n : [n.textContent, ...n.children.map(text)].filter(Boolean).join(" | ");
  return { context, text };
}

test("a partial Claude reading guides the failed account without echoing provider text", () => {
  const { context, text } = popup();
  const status = { claude: { state: "ok", accounts: [
    { name: "Working account", resets: 2 },
    { name: "Changed response", error: "Claude reset data changed format" },
    { name: "Failed request", error: "Claude request failed", status: 503 },
    { name: "Unknown failure", error: "private-provider-fixture" },
  ] } };
  context.render(status);
  const section = context.document.getElementById("claude");
  const output = section.children.map(text).join("\n");
  assert.match(output, /Working account.*2 resets/);
  assert.match(output, /Changed response.*Update Clawmeter/);
  assert.match(output, /Failed request.*problem of its own.*error 503.*tries again by itself/);
  assert.match(output, /Unknown failure.*couldn't read.*doesn't know why/);
  assert.doesNotMatch(output, /private-provider-fixture/);
});
