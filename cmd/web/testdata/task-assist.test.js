// Runs static/task-assist.js against a minimal stand-in DOM and fetch; run by TestTheAssistantScriptInABrowserlessDOM.
"use strict";
const assert = require("node:assert/strict");
const fs = require("node:fs");
const vm = require("node:vm");

const source = fs.readFileSync(process.argv[2], "utf8");

class El {
  constructor(tag) {
    this.tagName = (tag || "div").toUpperCase();
    this.attrs = {};
    this.listeners = {};
    this.children = [];
    this.hidden = false;
    this.disabled = false;
    this.value = "";
    this.textContent = "";
  }
  getAttribute(n) { return n in this.attrs ? this.attrs[n] : null; }
  setAttribute(n, v) { this.attrs[n] = String(v); }
  addEventListener(t, f) { (this.listeners[t] = this.listeners[t] || []).push(f); }
  click() { if (!this.disabled) (this.listeners.click || []).forEach((f) => f({})); }
  type(text) { this.value = text; (this.listeners.input || []).forEach((f) => f({})); }
  focus() {}
  replaceChildren() { this.children = []; }
  appendChild(c) { this.children.push(c); }
}

// page builds the assistant's box and form, and returns what a test drives.
function page() {
  const parts = {};
  const part = (sel, tag) => (parts[sel] = parts[sel] || new El(tag));
  const box = part("#assist");
  box.attrs = { "data-endpoint": "/assist", "data-refresh": "/new" };
  part("[data-assist-gaps]").querySelector = () => new El("ul");
  box.querySelector = (sel) => part(sel, /data-assist-(start|answer|skip|finish|retry|restart|apply)\]/.test(sel) ? "button" : "div");
  box.querySelectorAll = (sel) => (sel === "button" ? Object.values(parts).filter((e) => e.tagName === "BUTTON") : []);
  const csrf = new El("input");
  csrf.value = "t".repeat(43);
  const elements = { _csrf: csrf, project: new El("select") };
  ["title", "context", "instruction", "expected_result"].forEach((f) => (elements[f] = new El("input")));
  box.closest = () => ({ elements });

  const calls = [];
  const replies = [];
  const fetch = (url, init) => {
    calls.push(new URLSearchParams(init.body.toString()));
    const [status, reply] = replies.shift();
    return Promise.resolve({
      type: "basic", ok: status < 400, status,
      headers: { get: () => "application/json" },
      json: () => Promise.resolve(reply),
    });
  };
  const document = {
    getElementById: (id) => (id === "assist" ? box : null),
    createElement: (tag) => new El(tag),
    querySelectorAll: () => [csrf],
  };
  vm.runInNewContext(source, { document, fetch, URLSearchParams, Promise, Error, TypeError });

  const settle = () => new Promise((r) => setImmediate(r));
  return {
    part, calls, elements,
    // reply queues the server's next answer.
    reply: (status, body) => replies.push([status, body]),
    click: async (sel) => { part(sel).click(); await settle(); await settle(); },
    pick: async (i) => { part("[data-assist-choices]").children[i].click(); await settle(); await settle(); },
    sent: () => {
      const b = calls[calls.length - 1];
      return { questions: b.getAll("question"), answers: b.getAll("answer"), finish: b.get("finish") };
    },
    error: () => (part("[data-assist-error]").hidden ? "" : part("[data-assist-error-text]").textContent),
  };
}

const question = (q, ...choices) => [200, { type: "question", question: q, choices }];
const proposal = [200, { type: "proposal", title: "T", context: "C", instruction: "I", expected_result: "R", gaps: [] }];
const failure = [502, { error: "L’assistant n’a pas pu répondre. Réessayez." }];

const tests = {
  "a retried free answer sends the answer as corrected": async () => {
    const p = page();
    p.part("#assist-brief").value = "Brief";
    p.reply(...question("Q1 ?"));
    await p.click("[data-assist-start]");
    p.part("#assist-answer").type("premier jet");
    p.reply(...failure);
    await p.click("[data-assist-answer]");
    assert.notEqual(p.error(), "");
    p.part("#assist-answer").type("corrigé");
    p.reply(...question("Q2 ?"));
    await p.click("[data-assist-retry]");
    assert.deepEqual(p.sent(), { questions: ["Q1 ?"], answers: ["corrigé"], finish: null });
    assert.equal(p.part("#assist-q").textContent, "Q2 ?");
  },

  "a retried free answer whose box was emptied keeps the answer given": async () => {
    const p = page();
    p.part("#assist-brief").value = "Brief";
    p.reply(...question("Q1 ?"));
    await p.click("[data-assist-start]");
    p.part("#assist-answer").type("réponse");
    p.reply(...failure);
    await p.click("[data-assist-answer]");
    p.part("#assist-answer").type("  ");
    p.reply(...question("Q2 ?"));
    await p.click("[data-assist-retry]");
    assert.deepEqual(p.sent().answers, ["réponse"]);
  },

  "a retried choice or skip is sent as chosen, whatever the answer box holds": async () => {
    const p = page();
    p.part("#assist-brief").value = "Brief";
    p.reply(...question("Q1 ?", "Un PDF", "Une présentation"));
    await p.click("[data-assist-start]");
    p.reply(...failure);
    await p.pick(0);
    p.part("#assist-answer").type("autre chose");
    p.reply(...question("Q2 ?"));
    await p.click("[data-assist-retry]");
    assert.deepEqual(p.sent(), { questions: ["Q1 ?"], answers: ["Un PDF"], finish: null });

    p.reply(...failure);
    await p.click("[data-assist-skip]");
    p.part("#assist-answer").type("finalement");
    p.reply(...question("Q3 ?"));
    await p.click("[data-assist-retry]");
    assert.deepEqual(p.sent(), { questions: ["Q1 ?", "Q2 ?"], answers: ["Un PDF", ""], finish: null });
  },

  "a retried proposal keeps the accepted history, the request to propose, and the answer as corrected": async () => {
    const p = page();
    p.part("#assist-brief").value = "Brief";
    p.reply(...question("Q1 ?", "Un PDF"));
    await p.click("[data-assist-start]");
    p.reply(...question("Q2 ?"));
    await p.pick(0);
    p.part("#assist-answer").type("brouillon");
    p.reply(...failure);
    await p.click("[data-assist-finish]");
    p.part("#assist-answer").type("définitif");
    p.reply(...proposal);
    await p.click("[data-assist-retry]");
    assert.deepEqual(p.sent(), { questions: ["Q1 ?", "Q2 ?"], answers: ["Un PDF", "définitif"], finish: "1" });

    // Emptied, the box leaves the open question skipped: proposing needs no answer.
    const q = page();
    q.part("#assist-brief").value = "Brief";
    q.reply(...question("Q1 ?"));
    await q.click("[data-assist-start]");
    q.part("#assist-answer").type("brouillon");
    q.reply(...failure);
    await q.click("[data-assist-finish]");
    q.part("#assist-answer").type("");
    q.reply(...proposal);
    await q.click("[data-assist-retry]");
    assert.deepEqual(q.sent(), { questions: ["Q1 ?"], answers: [""], finish: "1" });
  },

  "a retried start sends no exchange, even with an answer box holding text": async () => {
    const p = page();
    p.part("#assist-brief").value = "Brief";
    p.part("#assist-answer").type("rien");
    p.reply(...failure);
    await p.click("[data-assist-start]");
    p.reply(...question("Q1 ?"));
    await p.click("[data-assist-retry]");
    assert.deepEqual(p.sent(), { questions: [], answers: [], finish: null });
    assert.equal(p.part("#assist-q").textContent, "Q1 ?");
  },

  "a 413 says so and keeps the answers; a shorter retry goes through": async () => {
    const p = page();
    p.part("#assist-brief").value = "Brief";
    p.reply(...question("Q1 ?"));
    await p.click("[data-assist-start]");
    p.part("#assist-answer").type("réponse");
    p.reply(413, {});
    await p.click("[data-assist-answer]");
    assert.match(p.error(), /trop longue/);
    p.part("#assist-brief").value = "Bref";
    p.reply(...question("Q2 ?"));
    await p.click("[data-assist-retry]");
    assert.deepEqual(p.sent().answers, ["réponse"]);
    assert.equal(p.calls[p.calls.length - 1].get("brief"), "Bref");
  },

  "a request over the limit is refused before it is sent": async () => {
    const p = page();
    p.part("#assist-brief").value = "é".repeat(100000);
    await p.click("[data-assist-start]");
    assert.equal(p.calls.length, 0);
    assert.match(p.error(), /trop longue/);
  },
};

(async () => {
  let failed = 0;
  for (const [name, test] of Object.entries(tests)) {
    try {
      await test();
    } catch (e) {
      failed++;
      console.log("FAIL " + name + "\n" + e.message);
    }
  }
  process.exit(failed ? 1 : 0);
})();
