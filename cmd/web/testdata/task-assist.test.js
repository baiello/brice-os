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
  const csrf = new El("input");
  csrf.value = "t".repeat(43);
  const elements = { _csrf: csrf, project: new El("select") };
  const rows = {};
  ["title", "context", "instruction", "expected_result"].forEach((f) => {
    elements[f] = new El("input");
    const row = (rows[f] = new El("div"));
    row.attrs["data-assist-prop"] = f;
    const own = { "input[type=checkbox]": new El("input"), ["#assist-" + f]: new El("textarea"), "[data-assist-filled]": new El("span") };
    row.querySelector = (sel) => own[sel];
  });
  box.querySelectorAll = (sel) =>
    sel === "button" ? Object.values(parts).filter((e) => e.tagName === "BUTTON")
      : sel === "[data-assist-prop]" ? Object.values(rows) : [];
  box.closest = () => ({ elements });

  const calls = [];
  const replies = [];
  const fetch = (url, init) => {
    if (init.body) calls.push(new URLSearchParams(init.body.toString()));
    const { status, body, type, gate } = replies.shift();
    return gate.then(() => ({
      type: "basic", ok: status < 400, status,
      headers: { get: () => type },
      json: () => Promise.resolve(body),
      text: () => Promise.resolve(body),
    }));
  };
  const document = {
    getElementById: (id) => (id === "assist" ? box : null),
    createElement: (tag) => new El(tag),
    querySelectorAll: () => [csrf],
  };
  // The refreshed page is reduced to its token.
  class DOMParser { parseFromString(html) { return { querySelector: () => ({ value: html }) }; } }
  vm.runInNewContext(source, { document, fetch, DOMParser, URLSearchParams, Promise, Error, TypeError });

  const settle = () => new Promise((r) => setImmediate(r));
  const queue = (status, body, type = "application/json") => {
    let release;
    replies.push({ status, body, type, gate: new Promise((r) => (release = r)) });
    return release;
  };
  return {
    part, calls, elements,
    // prop reads a proposal row: whether its box is checked, its text, and whether it warns of a replacement.
    prop: (f) => {
      const r = rows[f];
      return { checked: r.querySelector("input[type=checkbox]").checked, text: r.querySelector("#assist-" + f).value, replaces: !r.querySelector("[data-assist-filled]").hidden };
    },
    // check sets a box as a click would, which fires change only when the box flips.
    check: (f, on = true) => {
      const c = rows[f].querySelector("input[type=checkbox]");
      if (c.checked === on) return;
      c.checked = on;
      (c.listeners.change || []).forEach((fn) => fn({ target: c }));
    },
    settle: async () => { for (let i = 0; i < 6; i++) await settle(); },
    // reply queues the server's next answer; hold queues one that waits for the returned release.
    reply: (status, body, type) => queue(status, body, type)(),
    hold: queue,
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

  "a reply to a brief or form edited in flight is discarded; a retry sends them as edited": async () => {
    const p = page();
    p.part("#assist-brief").value = "Brief";
    p.reply(...question("Q1 ?"));
    await p.click("[data-assist-start]");
    p.part("#assist-answer").type("réponse");
    const release = p.hold(...question("Q2 ?"));
    await p.click("[data-assist-answer]");
    p.part("#assist-brief").value = "Autre brief";
    release();
    await p.settle();
    assert.equal(p.part("#assist-q").textContent, "Q1 ?");
    assert.match(p.error(), /modifié/);
    p.reply(...question("Q2 ?"));
    await p.click("[data-assist-retry]");
    assert.deepEqual(p.sent(), { questions: ["Q1 ?"], answers: ["réponse"], finish: null });
    assert.equal(p.calls[p.calls.length - 1].get("brief"), "Autre brief");
    assert.equal(p.part("#assist-q").textContent, "Q2 ?");
    assert.equal(p.error(), "");

    for (const f of ["project", "title", "context", "instruction", "expected_result"]) {
      const q = page();
      q.part("#assist-brief").value = "Brief";
      const release = q.hold(...question("Q1 ?"));
      await q.click("[data-assist-start]");
      q.elements[f].value = "modifié";
      release();
      await q.settle();
      assert.equal(q.part("#assist-q").textContent, "", f);
      assert.match(q.error(), /modifié/, f);
    }
  },

  "an edit made while a stale token is refreshed is sent, and its reply kept": async () => {
    const p = page();
    p.part("#assist-brief").value = "Brief";
    p.reply(403, "", "text/plain");
    await p.click("[data-assist-start]");
    assert.match(p.error(), /jeton/);
    const release = p.hold(200, "u".repeat(43), "text/html");
    p.reply(...question("Q1 ?"));
    await p.click("[data-assist-retry]");
    p.part("#assist-brief").value = "Autre brief";
    release();
    await p.settle();
    assert.equal(p.calls[p.calls.length - 1].get("brief"), "Autre brief");
    assert.equal(p.calls[p.calls.length - 1].get("_csrf"), "u".repeat(43));
    assert.equal(p.part("#assist-q").textContent, "Q1 ?");
    assert.equal(p.error(), "");
  },

  "a field filled after the proposal is not replaced unless its box is checked again": async () => {
    const fields = ["title", "context", "instruction", "expected_result"];
    const texts = { title: "T", context: "C", instruction: "I", expected_result: "R" };
    for (const f of fields) {
      const p = page();
      p.part("#assist-brief").value = "Brief";
      p.reply(...proposal);
      await p.click("[data-assist-start]");
      for (const g of fields) assert.deepEqual(p.prop(g), { checked: true, text: texts[g], replaces: false }, g);
      p.elements[f].value = "ma saisie";
      await p.click("[data-assist-apply]");
      for (const g of fields) assert.equal(p.elements[g].value, g === f ? "ma saisie" : texts[g], f + " → " + g);
      assert.deepEqual(p.prop(f), { checked: false, text: texts[f], replaces: true }, f);
      assert.match(p.part("[data-assist-applied]").textContent, /3 champs remplis.*1 champ modifié depuis la proposition n’a pas été remplacé/, f);

      p.check(f);
      await p.click("[data-assist-apply]");
      assert.equal(p.elements[f].value, texts[f], f);
      assert.match(p.part("[data-assist-applied]").textContent, /^4 champs remplis/, f);
    }
  },

  "a box checked by hand replaces a field filled before the proposal": async () => {
    const p = page();
    p.elements.title.value = "Mon titre";
    p.part("#assist-brief").value = "Brief";
    p.reply(...proposal);
    await p.click("[data-assist-start]");
    assert.deepEqual(p.prop("title"), { checked: false, text: "T", replaces: true });
    p.check("title");
    await p.click("[data-assist-apply]");
    assert.equal(p.elements.title.value, "T");
    assert.match(p.part("[data-assist-applied]").textContent, /^4 champs remplis/);

    for (const g of ["context", "instruction", "expected_result"]) p.check(g, false);
    p.elements.title.value = "Autre titre";
    p.check("title");
    await p.click("[data-assist-apply]");
    assert.equal(p.elements.title.value, "Autre titre");
    assert.match(p.part("[data-assist-applied]").textContent, /^Aucun champ rempli : le formulaire n’a pas changé\. 1 champ modifié/);

    await p.click("[data-assist-apply]");
    assert.equal(p.part("[data-assist-applied]").textContent, "Aucun champ rempli : le formulaire n’a pas changé.");
  },

  "a box checked by hand after an edit replaces it at once; an edit after the check is kept": async () => {
    const p = page();
    p.elements.title.value = "Mon titre";
    p.part("#assist-brief").value = "Brief";
    p.reply(...proposal);
    await p.click("[data-assist-start]");
    p.elements.title.value = "Autre titre";
    p.check("title");
    await p.click("[data-assist-apply]");
    assert.equal(p.elements.title.value, "T");
    assert.match(p.part("[data-assist-applied]").textContent, /^4 champs remplis[^.]*\.[^.]*\.$/);

    const q = page();
    q.elements.title.value = "Mon titre";
    q.part("#assist-brief").value = "Brief";
    q.reply(...proposal);
    await q.click("[data-assist-start]");
    q.check("title");
    q.elements.title.value = "Autre titre";
    await q.click("[data-assist-apply]");
    assert.equal(q.elements.title.value, "Autre titre");
    assert.deepEqual(q.prop("title"), { checked: false, text: "T", replaces: true });
    assert.match(q.part("[data-assist-applied]").textContent, /^3 champs remplis.*1 champ modifié/);
  },

  "the wait announced matches the server's 25 s bound on the assistant": async () => {
    const p = page();
    p.part("#assist-brief").value = "Brief";
    const release = p.hold(...question("Q1 ?"));
    await p.click("[data-assist-start]");
    assert.match(p.part("[data-assist-status]").textContent, /jusqu’à 30 secondes/);
    release();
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
