"use strict";
// The isolated-world relay has extension privileges; the page observer does not.
// It can run again in a page that stays open, so it takes the place of an earlier one.
window.removeEventListener("message", globalThis.clawmeterRelay);
globalThis.clawmeterRelay = event => {
  if (event.source !== window || event.origin !== "https://platform.openai.com" || event.data?.type !== "clawmeter-openai-receipt") return;
  void chrome.runtime.sendMessage({ type: "openai-receipt", receipt: event.data.receipt }).catch(() => {});
};
window.addEventListener("message", globalThis.clawmeterRelay);
