"use strict";
const test = require("node:test"), assert = require("node:assert/strict");
const vm = require("node:vm"), fs = require("node:fs"), { webcrypto } = require("node:crypto");
function setup(crypto = webcrypto) {
  let at = Date.parse("2026-10-29T12:00:00Z"); const receipts = [];
  const context = vm.createContext({ URL, Date, Headers, crypto, TextEncoder, Uint8Array });
  for (const file of ["openai.js", "openai-observer.js"]) vm.runInContext(fs.readFileSync(require.resolve("./"+file), "utf8"), context);
  const observe = context.createOpenAICollector({ emit: r => receipts.push(JSON.parse(JSON.stringify(r))), hash: async s => webcrypto.subtle.digest("SHA-256", new TextEncoder().encode(s)).then(b => Buffer.from(b).toString("hex")), now: () => at });
  const read = (url, body, extra={}) => observe({ url, body, at, ...extra });
  return { read, receipts, advance: ms => { at += ms; }, now: () => at, context };
}
const base = "https://chatgpt.com/backend-api/product-account-links/";
const offer = () => ({ eligible:true, offer:{currency:"USD",cadence:"monthly",period_credit_amount_usd:"70.00",claimable_credit_amount_usd:"35",expires_at:"2026-11-20T00:00:00Z"} });
const discovery = org => ({destinations:[{destination_type:"api_org",destination_account_id:org,display_name:"Synthetic organization"}]});
test("ordinary annual credit offer preserves a zero claimable amount", () => {
  const s=setup();
  const body=offer();
  body.offer={...body.offer,cadence:"annual",claimable_credit_amount_usd:"0"};
  const result=s.context.normalizeOpenAIBenefit(body,s.now());
  assert.equal(result.cadence,"annual");
  assert.equal(result.period_credit,7000);
  assert.equal(result.claimable_credit,0);
});
test("an ineligible credit offer does not display offer terms", () => {
  const s=setup();
  const result=s.context.normalizeOpenAIBenefit({...offer(),eligible:false},s.now());
  assert.deepEqual({...result},{eligible:false,observed_at:new Date(s.now()).toISOString()});
});
test("an offer needs an exact account to organization discovery binding, regardless of arrival order", async () => {
  const s=setup();
  await s.read(base+"accounts/account-a/benefits/chatgpt_api_credits_promo?destination_type=api_org",offer());
  assert.equal(s.receipts.length,0);
  await s.read(base+"discovery?account_id=account-b&destination_type=api_org",discovery("org-b"));
  assert.equal(s.receipts.length,0);
  await s.read(base+"discovery?account_id=account-a&destination_type=api_org",discovery("org-a"));
  assert.equal(s.receipts.length,1);
  assert.equal(s.receipts[0].benefit.claimable_credit,3500);
  assert.equal(s.receipts[0].benefit.link_state,"unknown");
  assert.match(s.receipts[0].pool,/^[a-f0-9]{64}$/);
  assert.doesNotMatch(JSON.stringify(s.receipts),/org-a|account-a|balance/);
});
test("active recurring terms are sent only to the organization linked to that account", async () => {
  const s=setup();
  const active={eligible:false,ineligibility_reason:"already_linked",offer:null,
    benefit:{currency:"USD",cadence:"monthly",period_credit_amount_usd:"200.00",expires_at:"2026-12-15T17:40:08Z"}};
  await s.read(base+"discovery?account_id=account-a&destination_type=api_org",discovery("org-a"));
  await s.read(base+"organizations/org-a",{link:null,can_link:true});
  await s.read(base+"accounts/account-a/benefits/chatgpt_api_credits_promo?destination_type=api_org",active);
  assert.equal(s.receipts.at(-1).benefit.period_credit,undefined);
  s.advance(1);
  await s.read(base+"organizations/org-a",{link:{source_account_id:"account-a"},can_link:false});
  const receipt=s.receipts.at(-1);
  assert.equal(receipt.benefit.eligible,false);
  assert.equal(receipt.benefit.link_state,"linked");
  assert.equal(receipt.benefit.period_credit,20000);
  assert.equal(receipt.benefit.currency,"USD");
  const holder=Buffer.from(await webcrypto.subtle.digest("SHA-256",new TextEncoder().encode("clawmeter:openai-account:v1:account-a"))).toString("hex");
  assert.equal(receipt.benefit.holder,holder);
  assert.equal(s.receipts.findLast(r=>r.link).link.holder,holder);
  assert.doesNotMatch(JSON.stringify(s.receipts),/account-a|org-a|already_linked/);
  // Another account's offer never overwrites the holder's terms.
  const before=s.receipts.length;
  await s.read(base+"discovery?account_id=account-c&destination_type=api_org",discovery("org-a"));
  await s.read(base+"accounts/account-c/benefits/chatgpt_api_credits_promo?destination_type=api_org",{eligible:false,offer:null});
  assert.equal(s.receipts.length,before);
  // A relink to another account names a different holder on the link.
  s.advance(1);
  await s.read(base+"organizations/org-a",{link:{source_account_id:"account-b"},can_link:false});
  assert.notEqual(s.receipts.findLast(r=>r.link).link.holder,holder);
});
test("link changes have their own observation time and never freshen the offer", async () => {
  const s=setup();
  await s.read(base+"discovery?account_id=account-a&destination_type=api_org",discovery("org-a"));
  await s.read(base+"accounts/account-a/benefits/chatgpt_api_credits_promo?destination_type=api_org",offer());
  const first=s.receipts[0].benefit.observed_at;
  s.advance(60000);
  await s.read(base+"organizations/org-a",{link:{},can_link:false});
  assert.equal(s.receipts[1].link.state,"linked");
  assert.equal(s.receipts[1].benefit,undefined);
  assert.notEqual(s.receipts[1].link.observed_at,first);
  // A late older response cannot revive the unlinked state.
  await s.read(base+"organizations/org-a",{link:null,can_link:true},{at:s.now()-1});
  assert.equal(s.receipts.length,2);
});
test("stale discovery, wrong origin, unrelated endpoints and mutation responses never create offers", async () => {
  const s=setup();
  await s.read(base+"discovery?account_id=account-a&destination_type=api_org",discovery("org-a"));
  s.advance(300001);
  await s.read(base+"accounts/account-a/benefits/chatgpt_api_credits_promo?destination_type=api_org",offer());
  await s.read(base+"organizations/org-a",{link:null,can_link:true},{method:"POST"});
  await s.read("https://untrusted.example/backend-api/product-account-links/organizations/org-a",{link:null,can_link:true});
  assert.equal(s.receipts.length,0);
});
test("credit receipts require an explicit organization header and retain genuine zero", async () => {
  const s=setup(), url="https://api.openai.com/v1/dashboard/billing/credit_grants";
  const body={object:"credit_summary",total_granted:0,total_used:0,total_available:0,grants:{object:"list",data:[]}};
  await s.read(url,body); assert.equal(s.receipts.length,0);
  await s.read(url,body,{organization:"org-a"});
  assert.equal(s.receipts[0].credits.balance,0); assert.equal(s.receipts[0].benefit,undefined);
  s.advance(1); await s.read(url,{...body,total_available:undefined},{organization:"org-a"}).then(()=>assert.fail("malformed receipt accepted"),()=>{});
  assert.equal(s.receipts.length,1);
});
test("duplicate and older credit observations leave the latest balance intact", async () => {
  const s=setup(), url="https://api.openai.com/v1/dashboard/billing/credit_grants";
  const body={object:"credit_summary",total_granted:10,total_used:0,total_available:10,grants:{object:"list",data:[]}};
  const organization="fixture-org";
  const at=s.now();
  await s.read(url,body,{organization});
  await s.read(url,{...body,total_used:8,total_available:2},{organization});
  await s.read(url,{...body,total_used:9,total_available:1},{organization,at:at-1});
  assert.deepEqual(s.receipts.map(r=>r.credits.balance),[1000]);
  s.advance(1);
  await s.read(url,{...body,total_used:7,total_available:3},{organization});
  assert.deepEqual(s.receipts.map(r=>r.credits.balance),[1000,300]);
});

test("credit observation time expires at the exact freshness boundary", async () => {
  const s=setup(), url="https://api.openai.com/v1/dashboard/billing/credit_grants";
  const body={object:"credit_summary",total_granted:1,total_used:0,total_available:1,grants:{object:"list",data:[]}};
  const at=s.now()-300000, organization="fixture-org";
  await s.read(url,body,{organization,at});
  assert.equal(s.receipts.length,0);
  await s.read(url,body,{organization,at:at+1});
  assert.equal(s.receipts.length,1);
});

test("installed fetch observer returns the original response and emits only normalized financial data", {timeout:5000}, async () => {
  let releaseHash;
  const hashReady=new Promise(resolve=>{releaseHash=resolve;});
  const s=setup({subtle:{digest:async(...args)=>{await hashReady;return webcrypto.subtle.digest(...args);}}}), emitted=[];
  const url="https://api.openai.com/v1/dashboard/billing/credit_grants";
  const body={object:"credit_summary",total_granted:0,total_used:0,total_available:0,grants:{object:"list",data:[]}};
  const response={ok:true,url,clone:()=>({text:async()=>JSON.stringify(body)})};
  function XHR() {} XHR.prototype.open=function(){}; XHR.prototype.setRequestHeader=function(){};
  let finish;
  const delivered=new Promise(resolve=>{finish=resolve;});
  const win={location:{origin:"https://platform.openai.com",href:"https://platform.openai.com/settings/organization/billing/overview"},fetch:async()=>response,XMLHttpRequest:XHR,postMessage:r=>{emitted.push(r);finish();}};
  s.context.installOpenAIObserver(win);
  assert.equal(await win.fetch(url,{headers:{"OpenAI-Organization":"org-a",Authorization:"synthetic-secret"}}),response);
  // Fetch returns before hashing completes. Wait for the actual delivery,
  // independent of WebCrypto thread scheduling or runner speed.
  assert.equal(emitted.length,0);
  releaseHash();
  await delivered;
  assert.equal(emitted.length,1);
  assert.doesNotMatch(JSON.stringify(emitted),/synthetic-secret|Authorization|org-a/);
  assert.equal(emitted[0].receipt.credits.balance,0);
});

for (const responseType of ["json", "text"]) test(`reused XHR ${responseType} responses retain their own organization and immutable body`, {timeout:5000}, async () => {
  let release, entered;
  const blocked=new Promise(resolve=>{release=resolve;});
  const hashing=new Promise(resolve=>{entered=resolve;});
  const s=setup({subtle:{digest:async(...args)=>{entered();await blocked;return webcrypto.subtle.digest(...args);}}});
  const url="https://api.openai.com/v1/dashboard/billing/credit_grants";
  const body=amount=>({object:"credit_summary",total_granted:amount,total_used:0,total_available:amount,grants:{object:"list",data:[]}});
  class XHR {
    constructor(){this.listeners=[];this.responseType=responseType;}
    open(){} setRequestHeader(){}
    addEventListener(type,fn){if(type==="load")this.listeners.push(fn);}
    complete(value){
      this.status=200;this.responseURL=url;this.response=value;this.responseText=JSON.stringify(value);
      const callbacks=this.listeners;this.listeners=[];for(const fn of callbacks)fn();
    }
  }
  let finish;const delivered=new Promise(resolve=>{finish=resolve;});const emitted=[];
  const win={location:{origin:"https://platform.openai.com",href:"https://platform.openai.com/settings/organization/billing/overview"},
    fetch:async()=>({ok:true,url,clone:()=>({text:async()=>JSON.stringify(body(1))})}),XMLHttpRequest:XHR,
    postMessage:r=>{emitted.push(r.receipt);if(emitted.length===3)finish();}};
  s.context.installOpenAIObserver(win);
  await win.fetch(url,{headers:{"OpenAI-Organization":"org-blocker"}});await hashing;
  const xhr=new XHR(), first=body(2);
  xhr.open("GET",url);xhr.setRequestHeader("OpenAI-Organization","org-a");xhr.complete(first);
  // User code can mutate a JSON response as well as reuse the XHR instance.
  first.total_granted=99;first.total_available=99;
  xhr.open("GET",url);xhr.setRequestHeader("OpenAI-Organization","org-b");xhr.complete(body(3));
  release();await delivered;
  const pool=async org=>Buffer.from(await webcrypto.subtle.digest("SHA-256",new TextEncoder().encode("clawmeter:openai-api-org:v1:"+org))).toString("hex");
  const poolA=await pool("org-a"), poolB=await pool("org-b");
  assert.equal(emitted.find(r=>r.pool===poolA)?.credits.balance,200);
  assert.equal(emitted.find(r=>r.pool===poolB)?.credits.balance,300);
});

for (const [name, rejectedBody] of [["malformed JSON", "{"], ["oversized JSON", " ".repeat(262145)]]) {
  test(`a ${name} response clone does not block the next observation`, {timeout:5000}, async () => {
    const s=setup(), emitted=[];
    const url="https://api.openai.com/v1/dashboard/billing/credit_grants";
    const valid={object:"credit_summary",total_granted:0,total_used:0,total_available:0,grants:{object:"list",data:[]}};
    const replies=[rejectedBody, JSON.stringify(valid)].map(text=>({ok:true,url,clone:()=>({text:async()=>text})}));
    let fetches=0, finish;
    const ready=new Promise(resolve=>{finish=resolve;});
    function XHR() {} XHR.prototype.open=function(){}; XHR.prototype.setRequestHeader=function(){};
    const win={location:{origin:"https://platform.openai.com",href:"https://platform.openai.com/"},
      fetch:async()=>replies[fetches++], XMLHttpRequest:XHR, postMessage:event=>{emitted.push(event);finish();}};
    s.context.installOpenAIObserver(win);
    for (const response of replies) assert.equal(await win.fetch(url,{headers:{"OpenAI-Organization":"synthetic-org"}}),response);
    await ready;
    assert.equal(emitted.length,1);
    assert.equal(emitted[0].receipt.credits.balance,0);
  });
}
