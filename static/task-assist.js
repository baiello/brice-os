// Drives the task form's writing assistant: replies are shown as text, and only checked proposals are copied into the form, which alone saves.
"use strict";
(function () {
  var box = document.getElementById("assist");
  if (!box) return;

  var form = box.closest("form");
  var fields = ["title", "context", "instruction", "expected_result"];
  // maxBody is the server's limit on this request, in bytes; the encoded body is ASCII.
  var maxBody = 524288;
  var brief = box.querySelector("#assist-brief");
  var question = box.querySelector("#assist-q");
  var count = box.querySelector("[data-assist-count]");
  var choices = box.querySelector("[data-assist-choices]");
  var answer = box.querySelector("#assist-answer");
  var answerButton = box.querySelector("[data-assist-answer]");
  var gaps = box.querySelector("[data-assist-gaps]");
  var applied = box.querySelector("[data-assist-applied]");
  var status = box.querySelector("[data-assist-status]");
  var error = box.querySelector("[data-assist-error]");

  // exchanges are the questions answered so far; an empty answer is a skipped question.
  var exchanges = [];
  var current = "";
  var pending = null;
  // seen holds each field as it read when its box was last set, so that text typed since is never replaced unseen.
  var seen = {};

  // show keeps the brief in view, with the question or the proposal under it.
  function show(step) {
    box.querySelectorAll("[data-assist-step]").forEach(function (s) {
      var name = s.getAttribute("data-assist-step");
      s.hidden = name !== "brief" && name !== step;
    });
  }

  function busy(on) {
    box.setAttribute("aria-busy", on ? "true" : "false");
    box.querySelectorAll("button").forEach(function (b) { b.disabled = on; });
    if (!on) answerButton.disabled = !answer.value.trim();
    status.textContent = on ? "L’assistant réfléchit… cela peut prendre jusqu’à 30 secondes." : "";
  }

  var login = box.querySelector("[data-assist-login]");
  var signedOut = "Votre session a expiré. Reconnectez-vous dans un autre onglet, puis cliquez sur « Réessayer » : le brief, vos réponses et le formulaire sont conservés.";
  var staleToken = "Cette page n’est plus reconnue, sans doute après une reconnexion dans un autre onglet. Cliquez sur « Réessayer » : un nouveau jeton sera récupéré, rien de ce que vous avez saisi n’est perdu.";
  var edited = "Le brief ou le formulaire a été modifié pendant que l’assistant réfléchissait : sa réponse est écartée. Cliquez sur « Réessayer » pour l’interroger sur le texte actuel en gardant vos réponses, ou sur « Recommencer avec ce brief » pour les écarter si le brief a beaucoup changé.";
  var tooLong = "La conversation est devenue trop longue pour être envoyée. Vos réponses sont conservées, mais cette requête ne peut aboutir : raccourcissez le brief ou les champs du formulaire, ou recommencez avec un brief qui reprend l’essentiel.";
  // stale is set once a request is refused for its session or its token: the next one first fetches a fresh token.
  var stale = false;

  function fail(message, signIn) {
    box.querySelector("[data-assist-error-text]").textContent = message + " ";
    login.hidden = !signIn;
    error.hidden = false;
  }

  function refused(message, signIn) {
    var e = new Error(message);
    e.refused = true;
    e.signIn = signIn;
    return e;
  }

  // refresh reads the create page's hidden token, which the server keeps equal to the current cookie, into every form of this page.
  function refresh() {
    return fetch(box.getAttribute("data-refresh"), {
      credentials: "same-origin", redirect: "manual", cache: "no-store", headers: { Accept: "text/html" }
    }).then(function (res) {
      if (res.type === "opaqueredirect") throw refused(signedOut, true);
      if (!res.ok) throw new Error("La page n’a pas pu être rechargée. Réessayez.");
      return res.text();
    }).then(function (html) {
      var field = new DOMParser().parseFromString(html, "text/html").querySelector("input[name=_csrf]");
      if (!field || !/^[A-Za-z0-9_-]{43}$/.test(field.value)) throw new Error("La page n’a pas pu être rechargée. Réessayez.");
      document.querySelectorAll("input[name=_csrf]").forEach(function (i) { i.value = field.value; });
      stale = false;
    });
  }

  // send asks for the next step with these exchanges, keeping them only once the server answers.
  // typed marks a last answer read from the answer box, which a retry reads again.
  function send(next, finish, typed) {
    pending = { exchanges: next, finish: finish, typed: typed };
    error.hidden = true;
    applied.hidden = true;
    busy(true);
    var sent;
    (stale ? refresh() : Promise.resolve()).then(function () {
      sent = inputs();
      return post(next, finish);
    }).then(function (reply) {
      busy(false);
      if (inputs() !== sent) return fail(edited);
      exchanges = pending.exchanges;
      if (reply.type === "question") ask(reply);
      else propose(reply);
    }, function (e) {
      busy(false);
      if (e.refused) stale = true;
      fail(e instanceof TypeError ? "Le serveur est injoignable. Vérifiez la connexion, puis réessayez." : e.message, e.signIn);
    });
  }

  // inputs is what a reply depends on besides the exchanges.
  function inputs() {
    return JSON.stringify([brief.value, form.elements.project.value].concat(fields.map(function (f) { return form.elements[f].value; })));
  }

  function post(next, finish) {
    var body = new URLSearchParams();
    body.set("_csrf", form.elements._csrf.value);
    body.set("brief", brief.value);
    body.set("project", form.elements.project.value);
    fields.forEach(function (f) { body.set(f, form.elements[f].value); });
    next.forEach(function (e) {
      body.append("question", e.question);
      body.append("answer", e.answer);
    });
    if (finish) body.set("finish", "1");
    if (body.toString().length > maxBody) return Promise.reject(new Error(tooLong));

    return fetch(box.getAttribute("data-endpoint"), {
      method: "POST", body: body, credentials: "same-origin", redirect: "manual", headers: { Accept: "application/json" }
    }).then(function (res) {
      // A lost session redirects to the sign-in page, which is not followed: the form stays as it is.
      if (res.type === "opaqueredirect") throw refused(signedOut, true);
      // The assistant words its own refusals in JSON; a bare 403 is the token check, stale after a sign-in elsewhere.
      var json = (res.headers.get("Content-Type") || "").indexOf("application/json") === 0;
      if (res.status === 403 && !json) throw refused(staleToken, false);
      // The conversation outgrew the request size: the answers are kept, and retrying would fail the same way.
      if (res.status === 413) throw new Error(tooLong);
      return res.json().catch(function () { return {}; }).then(function (reply) {
        if (!res.ok || (reply.type !== "question" && reply.type !== "proposal")) throw new Error(reply.error || "L’assistant n’a pas pu répondre. Réessayez.");
        return reply;
      });
    });
  }

  function ask(reply) {
    current = reply.question;
    question.textContent = reply.question;
    count.textContent = "Question " + (exchanges.length + 1);
    choices.replaceChildren();
    (reply.choices || []).forEach(function (text) {
      var b = document.createElement("button");
      b.type = "button";
      b.className = "btn choice";
      b.textContent = text;
      b.addEventListener("click", function () { respond(text); });
      choices.appendChild(b);
    });
    answer.value = "";
    answerButton.disabled = true;
    show("question");
    question.focus();
  }

  function respond(text, typed) {
    send(exchanges.concat([{ question: current, answer: text }]), false, typed);
  }

  function propose(reply) {
    box.querySelectorAll("[data-assist-prop]").forEach(function (row) {
      var f = row.getAttribute("data-assist-prop");
      var filled = form.elements[f].value.trim() !== "";
      seen[f] = form.elements[f].value;
      row.querySelector("#assist-" + f).value = reply[f] || "";
      // A field that already holds text is only replaced if its box is checked by hand.
      row.querySelector("input[type=checkbox]").checked = !filled;
      row.querySelector("[data-assist-filled]").hidden = !filled;
    });
    var list = gaps.querySelector("ul");
    list.replaceChildren();
    (reply.gaps || []).forEach(function (text) {
      var li = document.createElement("li");
      li.textContent = text;
      list.appendChild(li);
    });
    gaps.hidden = list.children.length === 0;
    show("proposal");
    box.querySelector("#assist-props").focus();
  }

  var start = box.querySelector("[data-assist-start]");
  start.addEventListener("click", function () {
    start.textContent = "Recommencer avec ce brief";
    send([], false);
  });
  answer.addEventListener("input", function () { answerButton.disabled = !answer.value.trim(); });
  answerButton.addEventListener("click", function () { respond(answer.value.trim(), true); });
  box.querySelector("[data-assist-skip]").addEventListener("click", function () { respond(""); });
  box.querySelector("[data-assist-finish]").addEventListener("click", function () {
    send(exchanges.concat([{ question: current, answer: answer.value.trim() }]), true, true);
  });
  // A retry sends the answer box as it now reads, unless emptied where an answer is required; a choice or a skip is sent as it was.
  box.querySelector("[data-assist-retry]").addEventListener("click", function () {
    var text = answer.value.trim();
    if (!pending.typed || (!text && !pending.finish)) return send(pending.exchanges, pending.finish, pending.typed);
    send(exchanges.concat([{ question: current, answer: text }]), pending.finish, true);
  });

  // Enter in one of the assistant's one-line fields never submits the task form.
  box.addEventListener("keydown", function (e) {
    if (e.key !== "Enter" || e.isComposing || e.target.tagName !== "INPUT" || e.target.type !== "text") return;
    e.preventDefault();
    if (e.target === answer && !answerButton.disabled) answerButton.click();
  });

  box.querySelector("[data-assist-restart]").addEventListener("click", function () {
    exchanges = [];
    error.hidden = true;
    applied.hidden = true;
    show("brief");
    brief.focus();
  });

  // A box checked by hand accepts the field as it then reads.
  box.querySelectorAll("[data-assist-prop]").forEach(function (row) {
    var f = row.getAttribute("data-assist-prop");
    row.querySelector("input[type=checkbox]").addEventListener("change", function (e) {
      if (e.target.checked) seen[f] = form.elements[f].value;
    });
  });

  box.querySelector("[data-assist-apply]").addEventListener("click", function () {
    var n = 0, kept = 0;
    box.querySelectorAll("[data-assist-prop]").forEach(function (row) {
      var check = row.querySelector("input[type=checkbox]");
      if (!check.checked) return;
      var f = row.getAttribute("data-assist-prop");
      var value = form.elements[f].value;
      // Text typed since the box was set keeps its place, and its box is cleared for a deliberate second choice.
      if (value !== seen[f] && value.trim() !== "") {
        check.checked = false;
        row.querySelector("[data-assist-filled]").hidden = false;
        kept++;
        return;
      }
      form.elements[f].value = seen[f] = row.querySelector("#assist-" + f).value;
      n++;
    });
    applied.textContent = (n === 0
      ? "Aucun champ rempli : le formulaire n’a pas changé."
      : (n > 1 ? n + " champs remplis" : "1 champ rempli") + " ci-dessous, modifiables librement. Rien n’est enregistré avant « Créer ».")
      + (kept === 0 ? ""
        : kept === 1 ? " 1 champ modifié depuis la proposition n’a pas été remplacé : cochez à nouveau sa case puis « Appliquer au formulaire » pour le remplacer."
        : " " + kept + " champs modifiés depuis la proposition n’ont pas été remplacés : cochez à nouveau leur case puis « Appliquer au formulaire » pour les remplacer.");
    applied.hidden = false;
    applied.focus();
  });
})();
