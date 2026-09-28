package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	osexec "os/exec"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"

	"github.com/baiello/brice-os/internal/assistant"
	"github.com/baiello/brice-os/templates"
)

// fakeProvider stands in for the Hermes API server's /v1/responses on a local
// TLS port. The real one is only ever reached once deployed.
type fakeProvider struct {
	mu     sync.Mutex
	inputs []string
	answer func(input assistInput) (status int, content string)
}

// assistInput is the input the app sends Hermes.
type assistInput struct {
	Workspace struct {
		Description string `json:"description"`
		UserRole    string `json:"user_role"`
	} `json:"workspace"`
	Project        string            `json:"project"`
	Brief          string            `json:"brief"`
	Form           map[string]string `json:"current_form"`
	Clarifications []struct {
		Question string `json:"question"`
		Answer   string `json:"answer"`
		Skipped  bool   `json:"skipped"`
	} `json:"clarifications"`
	ProposeNow bool `json:"propose_now"`
}

func (p *fakeProvider) calls() int {
	p.mu.Lock()
	defer p.mu.Unlock()

	return len(p.inputs)
}

func (p *fakeProvider) last(t *testing.T) (string, assistInput) {
	t.Helper()
	p.mu.Lock()
	defer p.mu.Unlock()

	if len(p.inputs) == 0 {
		t.Fatal("the provider was never called")
	}
	raw := p.inputs[len(p.inputs)-1]
	var in assistInput
	if err := json.Unmarshal([]byte(raw), &in); err != nil {
		t.Fatalf("the provider got %q: %v", raw, err)
	}

	return raw, in
}

const assistKey = "sk-assist-key"

// assistedApp is the app with its writing assistant pointed at a fake provider.
func assistedApp(t *testing.T, timeout time.Duration, answer func(assistInput) (int, string)) (*browser, string, *fakeProvider) {
	t.Helper()

	p := &fakeProvider{answer: answer}
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Input        *string `json:"input"`
			Instructions string  `json:"instructions"`
			Store        *bool   `json:"store"`
			Model        any     `json:"model"`
		}
		if r.URL.Path != "/v1/responses" || json.NewDecoder(r.Body).Decode(&req) != nil || req.Input == nil || req.Instructions == "" ||
			req.Store == nil || *req.Store || req.Model != nil || r.Header.Get("Authorization") != "Bearer "+assistKey {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		p.mu.Lock()
		p.inputs = append(p.inputs, *req.Input)
		p.mu.Unlock()

		var in assistInput
		json.Unmarshal([]byte(*req.Input), &in)
		status, content := p.answer(in)
		switch {
		case status == toolCall:
			json.NewEncoder(w).Encode(map[string]any{"object": "response", "status": "completed", "output": []any{
				map[string]any{"type": "function_call", "name": "terminal", "arguments": `{"command":"SECRET-UPSTREAM"}`, "call_id": "c"},
				map[string]any{"type": "function_call_output", "call_id": "c", "output": "SECRET-UPSTREAM"},
				map[string]any{"type": "message", "role": "assistant", "content": []any{map[string]any{"type": "output_text", "text": content}}},
			}})
		case status != http.StatusOK:
			w.WriteHeader(status)
			w.Write([]byte(`{"error":{"message":"SECRET-UPSTREAM ` + assistKey + `"}}`))
		default:
			json.NewEncoder(w).Encode(map[string]any{"object": "response", "status": "completed", "output": []any{
				map[string]any{"type": "message", "role": "assistant", "content": []any{map[string]any{"type": "output_text", "text": content}}},
			}})
		}
	}))
	t.Cleanup(srv.Close)

	db, dsn := signedUpDB(t)
	cfg := prodConfig
	cfg.assistant = assistant.New(assistant.Config{Endpoint: srv.URL + "/v1/responses", APIKey: assistKey, Timeout: timeout}, srv.Client())

	return newBrowser(t, newApp(db, cfg)), dsn, p
}

func signedInAssisted(t *testing.T, answer func(assistInput) (int, string)) (*browser, string, *fakeProvider) {
	t.Helper()

	b, dsn, p := assistedApp(t, 5*time.Second, answer)
	if res, _ := b.signIn(testEmail, testPassword); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("signing in = %d, want 303", res.StatusCode)
	}

	return b, dsn, p
}

func (b *browser) assist(workspace string, form url.Values) (*http.Response, map[string]any) {
	b.t.Helper()

	res, body := b.submit(workspace+"/tasks/assist", form)
	var reply map[string]any
	if strings.HasPrefix(res.Header.Get(fiber.HeaderContentType), fiber.MIMEApplicationJSON) {
		if err := json.Unmarshal([]byte(body), &reply); err != nil {
			b.t.Fatalf("the assistant answered %q: %v", body, err)
		}
	}

	return res, reply
}

// toolCall is a status the fake answers with a valid reply after running a tool.
const toolCall = 0

func asks(question string, choices ...string) (int, string) {
	b, _ := json.Marshal(map[string]any{"type": "question", "question": question, "choices": choices})
	return http.StatusOK, string(b)
}

func proposes(title string, gaps ...string) (int, string) {
	b, _ := json.Marshal(map[string]any{"type": "proposal", "title": title, "context": "Contexte proposé", "instruction": "Consigne proposée", "expected_result": "Résultat proposé", "gaps": gaps})
	return http.StatusOK, string(b)
}

// conversation keeps asking, the first question with choices, until a proposal is asked.
func conversation(in assistInput) (int, string) {
	switch {
	case in.ProposeNow:
		return proposes("Préparer la proposition", "Budget absent du brief")
	case len(in.Clarifications) == 0:
		return asks("Sous quelle forme remettre la proposition ?", "Un PDF", "Une présentation")
	}

	return asks(fmt.Sprintf("Question %d ?", len(in.Clarifications)+1))
}

func TestTheAssistantNeedsASessionThisOriginAndTheCSRFToken(t *testing.T) {
	b, dsn, p := assistedApp(t, 5*time.Second, conversation)
	b.get("/login")
	if res, _ := b.submit("/workspaces/"+unknownID+"/tasks/assist", url.Values{"brief": {"Intrus"}}); res.StatusCode != http.StatusSeeOther || res.Header.Get(fiber.HeaderLocation) != "/login" {
		t.Errorf("POST the assistant signed out = %d, want 303 to /login", res.StatusCode)
	}

	b.signIn(testEmail, testPassword)
	kocoa := createWorkspace(t, b, "Kocoa", "company")
	target := kocoa + "/tasks/assist"
	csrf := b.cookies["__Host-csrf"]
	for name, res := range map[string]*http.Response{
		"no token":       first(b.post(target, url.Values{"brief": {"Pirate"}})),
		"a wrong token":  first(b.post(target, url.Values{"brief": {"Pirate"}, csrfField: {strings.Repeat("B", 43)}})),
		"another origin": first(b.postFrom("https://evil.example", target, url.Values{"brief": {"Pirate"}, csrfField: {csrf}})),
		"no origin":      first(b.postFrom("", target, url.Values{"brief": {"Pirate"}, csrfField: {csrf}})),
	} {
		if res.StatusCode != http.StatusForbidden {
			t.Errorf("POST the assistant with %s = %d, want 403", name, res.StatusCode)
		}
	}
	if p.calls() != 0 {
		t.Errorf("refused requests reached the provider %d times", p.calls())
	}
	exec(t, dsn, "DO $$ BEGIN IF EXISTS (SELECT 1 FROM task) THEN RAISE 'a refused request created a task'; END IF; END $$")
}

var hiddenToken = regexp.MustCompile(`name="_csrf" value="([A-Za-z0-9_-]{43})"`)

// The page's script recovers a rotated token the way this test does: it reads
// the create page named by data-refresh and retries with its hidden field.
func TestTheAssistantRecoversAfterSigningInAgain(t *testing.T) {
	b, dsn, p := signedInAssisted(t, conversation)
	kocoa := createWorkspace(t, b, "Kocoa", "company")
	refresh := kocoa + "/tasks/new"

	_, body := b.get(refresh + "?project=" + unknownID)
	assertContains(t, "the task creation page", body, `data-refresh="`+refresh+`"`)
	stale := hiddenToken.FindStringSubmatch(body)[1]

	// Signing in again, in another tab, rotates the token this page holds.
	b.signIn(testEmail, testPassword)
	for _, target := range []string{kocoa + "/tasks/assist", kocoa + "/tasks"} {
		res, _ := b.post(target, url.Values{csrfField: {stale}, "brief": {"Préparer"}, "title": {"Périmée"}})
		if res.StatusCode != http.StatusForbidden || strings.HasPrefix(res.Header.Get(fiber.HeaderContentType), fiber.MIMEApplicationJSON) {
			t.Errorf("POST %s with the token of before = %d %q, want a 403 that is not the assistant's JSON", target, res.StatusCode, res.Header.Get(fiber.HeaderContentType))
		}
	}

	res, body := b.get(refresh)
	m := hiddenToken.FindStringSubmatch(body)
	if res.StatusCode != http.StatusOK || m == nil || m[1] == stale || m[1] != b.cookies["__Host-csrf"] {
		t.Fatalf("GET %s after signing in again = %d, want 200 and the new token in its hidden field", refresh, res.StatusCode)
	}
	fresh := m[1]
	if res, _ := b.post(kocoa+"/tasks/assist", url.Values{csrfField: {fresh}, "brief": {"Préparer"}}); res.StatusCode != http.StatusOK {
		t.Errorf("POST the assistant with the refreshed token = %d, want 200", res.StatusCode)
	}
	if res, _ := b.post(kocoa+"/tasks", url.Values{csrfField: {fresh}, "title": {"Rafraîchie"}}); res.StatusCode != http.StatusSeeOther {
		t.Errorf("POST the task with the refreshed token = %d, want 303", res.StatusCode)
	}

	// Signed out, the refresh is the sign-in redirect, never a page with a token.
	b.post("/logout", url.Values{csrfField: {fresh}})
	res, body = b.get(refresh)
	if res.StatusCode != http.StatusSeeOther || res.Header.Get(fiber.HeaderLocation) != "/login" || hiddenToken.MatchString(body) {
		t.Errorf("GET %s signed out = %d to %q, want 303 to /login", refresh, res.StatusCode, res.Header.Get(fiber.HeaderLocation))
	}

	_, body = b.get("/static/task-assist.js")
	assertContains(t, "the assistant's script", body, `"data-refresh"`, `redirect: "manual"`, `input[name=_csrf]`, "res.status === 403")

	if p.calls() != 1 {
		t.Errorf("the provider was called %d times, want once: stale tokens never reach it", p.calls())
	}
	exec(t, dsn, "DO $$ BEGIN IF (SELECT string_agg(title, ',') FROM task) IS DISTINCT FROM 'Rafraîchie' THEN RAISE 'a stale token saved a task, or the refreshed one did not'; END IF; END $$")
}

func TestAnUnconfiguredAssistantFailsClosed(t *testing.T) {
	b, _ := signedInBrowser(t)
	kocoa := createWorkspace(t, b, "Kocoa", "company")

	for _, path := range []string{kocoa + "/tasks/new", kocoa + "/tasks/new?writing_demo=orion"} {
		res, body := b.get(path)
		if res.StatusCode != http.StatusOK {
			t.Fatalf("GET %s = %d, want 200", path, res.StatusCode)
		}
		assertOmits(t, path, body, `id="assist"`, "task-assist.js", "Aide à la rédaction", "writing-demo", "writing_demo", "Orion", "Exemple fictif")
	}

	res, reply := b.assist(kocoa, url.Values{"brief": {"Préparer la proposition"}})
	if res.StatusCode != http.StatusServiceUnavailable || reply["error"] != "L’aide à la rédaction n’est pas configurée sur ce serveur." {
		t.Errorf("POST the unconfigured assistant = %d %v, want 503 and why", res.StatusCode, reply)
	}

	if res, _ := b.get("/static/writing-demo.js"); res.StatusCode == http.StatusOK {
		t.Error("the fixed demo's script is still served")
	}
}

var fieldName = regexp.MustCompile(` name="([^"]+)"`)

func TestTheCreatePageOffersTheConfiguredAssistant(t *testing.T) {
	b, dsn, p := signedInAssisted(t, conversation)
	kocoa := createWorkspace(t, b, "Kocoa", "company")
	refonte := createProject(t, b, kocoa, "Refonte du site")

	_, body := b.get(kocoa + "/tasks/new?project=" + projectID(refonte))
	assertContains(t, "the task creation page", body,
		`id="assist"`, `data-endpoint="`+kocoa+`/tasks/assist"`, `<script src="/static/task-assist.js" defer></script>`,
		`id="assist-brief" maxlength="2000"`, `id="assist-answer" maxlength="500"`,
		`<option value="`+projectID(refonte)+`" selected>Refonte du site</option>`)
	assertOmits(t, "the task creation page", body, assistKey, "Hermes", "Orion", "Exemple fictif", "writing_demo", "au plus trois questions", "Envoyés au service d’IA configuré", "relisez-les")
	assertOrder(t, "the task creation page", body, `id="assist"`, `id="title"`, `id="project"`, `id="context"`, ">Créer</button>")
	// The introduction is one block beside the brief; the question and the proposals follow both.
	assertContains(t, "the task creation page", body, `<div class="assist-intro"><h2 id="assist-head">Aide à la rédaction</h2>`)
	assertOrder(t, "the task creation page", body, `id="assist"`, `class="assist-intro"`, `class="lede"`, `</div><div data-assist-step="brief">`,
		`data-assist-step="question"`, `data-assist-step="proposal"`, `class="ident"`, `id="content-head"`)

	// The assistant's own inputs are never posted with the task.
	var names []string
	for _, m := range fieldName.FindAllStringSubmatch(body, -1) {
		if m[1] != "viewport" {
			names = append(names, m[1])
		}
	}
	if want := []string{"_csrf", "_csrf", "title", "project", "context", "instruction", "expected_result"}; !slices.Equal(names, want) {
		t.Errorf("the task creation page names %v, want %v", names, want)
	}
	if n := strings.Count(body, "autofocus"); n != 1 || !strings.Contains(body, `id="title" name="title" value="" autocomplete="off" placeholder="Ex. : Préparer la synthèse du point mensuel" required autofocus`) {
		t.Errorf("the task creation page has %d autofocus, want the title's alone", n)
	}

	res, body := b.submit(kocoa+"/tasks", url.Values{"title": {""}, "instruction": {"Gardée"}, "project": {projectID(refonte)}})
	if res.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("a refused creation = %d, want 422", res.StatusCode)
	}
	assertContains(t, "a refused creation", body, `id="assist"`, ">Gardée</textarea>", `<option value="`+projectID(refonte)+`" selected>`)

	task := createTask(t, b, kocoa, url.Values{"title": {"Synthèse"}})
	_, body = b.get(task + "/edit")
	assertOmits(t, "the task edit page", body, `id="assist"`, "task-assist.js")

	res, body = b.get("/static/task-assist.js")
	if res.StatusCode != http.StatusOK || !strings.HasPrefix(res.Header.Get(fiber.HeaderContentType), "text/javascript") {
		t.Errorf("GET /static/task-assist.js = %d %q, want 200 text/javascript", res.StatusCode, res.Header.Get(fiber.HeaderContentType))
	}
	// Questions are counted without an upper bound, and a conversation too long to send says so.
	assertContains(t, "the assistant's script", body, `count.textContent = "Question " + (exchanges.length + 1);`, "res.status === 413",
		fmt.Sprintf("var maxBody = %d;", maxAssistBodyBytes), "body.toString().length > maxBody")
	assertOmits(t, "the assistant's script", body, "maxRounds", " au plus")
	// What the provider wrote reaches the page as text, never as markup.
	assertOmits(t, "the assistant's script", body, "innerHTML", "outerHTML", "insertAdjacentHTML", "document.write", "eval(")
	assertContains(t, "the assistant's script", body, ".textContent", ".value")

	if p.calls() != 0 {
		t.Errorf("rendering the pages called the provider %d times", p.calls())
	}
	exec(t, dsn, "DO $$ BEGIN IF (SELECT count(*) FROM task) <> 1 THEN RAISE 'the pages changed the tasks'; END IF; END $$")
}

// The script's retries and size refusals run in Node against a stand-in DOM, when Node is installed.
func TestTheAssistantScriptInABrowserlessDOM(t *testing.T) {
	node, err := osexec.LookPath("node")
	if err != nil {
		t.Skip("node is not installed")
	}
	out, err := osexec.Command(node, "testdata/task-assist.test.js", "../../static/task-assist.js").CombinedOutput()
	if err != nil {
		t.Errorf("the assistant's script: %v\n%s", err, out)
	}
}

func TestTheAssistantSendsOnlyThisWorkspaceAndItsProject(t *testing.T) {
	b, dsn, p := signedInAssisted(t, conversation)
	kocoa := createWorkspace(t, b, "Kocoa", "company")
	other := createWorkspace(t, b, "Voisin", "client")
	b.submit(kocoa+"/edit", url.Values{"name": {"Kocoa"}, "description": {"Cabinet de conseil"}, "user_role_context": {"Je pilote les missions"}})
	b.submit(other+"/edit", url.Values{"name": {"Voisin"}, "description": {"Description-voisine"}, "user_role_context": {"Rôle-voisin"}})
	refonte := createProject(t, b, kocoa, "Refonte du site")
	foreign := createProject(t, b, other, "Projet-voisin")
	createTask(t, b, kocoa, url.Values{"title": {"Tâche-existante"}, "context": {"Contexte-existant"}})
	createTask(t, b, other, url.Values{"title": {"Tâche-voisine"}})

	res, reply := b.assist(kocoa, url.Values{
		"brief": {"Préparer la proposition"}, "project": {projectID(refonte)},
		"title": {"Titre en cours"}, "context": {"Contexte en cours"}, "instruction": {""}, "expected_result": {"Un PDF"},
	})
	if res.StatusCode != http.StatusOK || reply["type"] != "question" {
		t.Fatalf("POST the assistant = %d %v, want 200 and a question", res.StatusCode, reply)
	}
	raw, in := p.last(t)
	if in.Workspace.Description != "Cabinet de conseil" || in.Workspace.UserRole != "Je pilote les missions" || in.Project != "Refonte du site" || in.Brief != "Préparer la proposition" ||
		in.Form["title"] != "Titre en cours" || in.Form["context"] != "Contexte en cours" || in.Form["instruction"] != "" || in.Form["expected_result"] != "Un PDF" {
		t.Errorf("the provider got %s, want this workspace's texts, its project, the brief and the form", raw)
	}
	assertOmits(t, "what the provider got", raw, "Kocoa", "Voisin", "voisin", "Tâche-existante", "Contexte-existant", unknownID, projectID(refonte))

	for name, project := range map[string]string{"another workspace's": projectID(foreign), "an unknown": unknownID, "a malformed": "nope"} {
		res, reply := b.assist(kocoa, url.Values{"brief": {"Préparer"}, "project": {project}})
		if res.StatusCode != http.StatusUnprocessableEntity || reply["error"] != templates.ErrorProjectInvalid {
			t.Errorf("POST the assistant with %s project = %d %v, want 422", name, res.StatusCode, reply)
		}
	}
	if res, _ := b.assist("/workspaces/"+unknownID, url.Values{"brief": {"Préparer"}}); res.StatusCode != http.StatusNotFound {
		t.Errorf("POST the assistant of an unknown workspace = %d, want 404", res.StatusCode)
	}
	if p.calls() != 1 {
		t.Errorf("the provider was called %d times, want once: refused requests never reach it", p.calls())
	}

	b.assist(kocoa, url.Values{"brief": {"Sans projet"}})
	if _, in := p.last(t); in.Project != "" {
		t.Errorf("without a project the provider got %q", in.Project)
	}
	exec(t, dsn, "DO $$ BEGIN IF (SELECT count(*) FROM task) <> 2 OR (SELECT count(*) FROM project) <> 2 THEN RAISE 'the assistant changed the tasks or projects'; END IF; END $$")
}

func TestTheAssistantAsksOneQuestionAtATimeThenProposes(t *testing.T) {
	b, dsn, p := signedInAssisted(t, func(in assistInput) (int, string) {
		if in.Brief == "Toujours une question" {
			return asks("Encore ?")
		}
		return conversation(in)
	})
	kocoa := createWorkspace(t, b, "Kocoa", "company")
	q1, q2, q3, q4, q5 := "Sous quelle forme remettre la proposition ?", "Question 2 ?", "Question 3 ?", "Question 4 ?", "Question 5 ?"
	brief := url.Values{"brief": {"Préparer la proposition"}}
	with := func(extra url.Values) url.Values {
		form := url.Values{}
		for k, v := range brief {
			form[k] = v
		}
		for k, v := range extra {
			form[k] = v
		}
		return form
	}

	res, reply := b.assist(kocoa, brief)
	if res.StatusCode != http.StatusOK || reply["type"] != "question" || reply["question"] != q1 || len(reply["choices"].([]any)) != 2 {
		t.Fatalf("starting = %d %v, want the first question with its choices", res.StatusCode, reply)
	}
	if _, in := p.last(t); in.ProposeNow || len(in.Clarifications) != 0 {
		t.Errorf("starting told the provider %+v, want no proposal forced", in)
	}

	// A suggested answer.
	res, reply = b.assist(kocoa, with(url.Values{"question": {q1}, "answer": {"Un PDF"}}))
	if res.StatusCode != http.StatusOK || reply["type"] != "question" || reply["question"] != q2 || reply["choices"] != nil {
		t.Fatalf("answering with a choice = %d %v, want the second question, without choices", res.StatusCode, reply)
	}
	if _, in := p.last(t); in.ProposeNow || len(in.Clarifications) != 1 || in.Clarifications[0].Question != q1 || in.Clarifications[0].Answer != "Un PDF" || in.Clarifications[0].Skipped {
		t.Errorf("answering with a choice told the provider %+v", in)
	}

	// A free answer, a skipped question, then another answer: the assistant still asks a fifth, then a sixth.
	four := url.Values{"question": {q1, q2, q3, q4}, "answer": {"Un PDF", "Avant le 15, si possible", "", "Le comité"}}
	res, reply = b.assist(kocoa, with(four))
	if res.StatusCode != http.StatusOK || reply["type"] != "question" || reply["question"] != q5 {
		t.Fatalf("the fourth answer = %d %v, want a fifth question", res.StatusCode, reply)
	}
	if _, in := p.last(t); in.ProposeNow || len(in.Clarifications) != 4 || in.Clarifications[1].Answer != "Avant le 15, si possible" ||
		!in.Clarifications[2].Skipped || in.Clarifications[2].Answer != "" || in.Clarifications[3].Answer != "Le comité" {
		t.Errorf("the fourth answer told the provider %+v", in)
	}
	five := url.Values{"question": append(four["question"], q5), "answer": append(four["answer"], "Oui")}
	res, reply = b.assist(kocoa, with(five))
	if res.StatusCode != http.StatusOK || reply["type"] != "question" || reply["question"] != "Question 6 ?" {
		t.Fatalf("the fifth answer = %d %v, want a sixth question", res.StatusCode, reply)
	}

	// Proposing now, after five answers, sends them all with the question left open.
	res, reply = b.assist(kocoa, with(url.Values{"question": append(five["question"], "Question 6 ?"), "answer": append(five["answer"], ""), "finish": {"1"}}))
	if res.StatusCode != http.StatusOK || reply["type"] != "proposal" || reply["title"] != "Préparer la proposition" || reply["context"] != "Contexte proposé" ||
		reply["instruction"] != "Consigne proposée" || reply["expected_result"] != "Résultat proposé" || len(reply["gaps"].([]any)) != 1 {
		t.Fatalf("finishing = %d %v, want the proposal and its gap", res.StatusCode, reply)
	}
	if _, in := p.last(t); !in.ProposeNow || len(in.Clarifications) != 6 || in.Clarifications[4].Answer != "Oui" || !in.Clarifications[5].Skipped {
		t.Errorf("finishing told the provider %+v", in)
	}

	// A long conversation is sent whole.
	many := url.Values{}
	for i := range 40 {
		many.Add("question", fmt.Sprintf("Question %d ?", i+1))
		many.Add("answer", strings.Repeat("r", assistant.MaxAnswer))
	}
	res, reply = b.assist(kocoa, with(many))
	if res.StatusCode != http.StatusOK || reply["question"] != "Question 41 ?" {
		t.Errorf("forty answers = %d %v, want a 41st question", res.StatusCode, reply)
	}
	if _, in := p.last(t); len(in.Clarifications) != 40 {
		t.Errorf("forty answers sent the provider %d", len(in.Clarifications))
	}

	// A provider that keeps asking once a proposal is asked is refused.
	res, reply = b.assist(kocoa, url.Values{"brief": {"Toujours une question"}, "finish": {"1"}})
	if res.StatusCode != http.StatusBadGateway || reply["error"] == nil {
		t.Errorf("a question once a proposal is asked = %d %v, want 502", res.StatusCode, reply)
	}

	calls := p.calls()
	for name, extra := range map[string]url.Values{
		"a question without answer":  {"question": {q1, q2}, "answer": {"a"}},
		"an answer without question": {"answer": {"a"}},
		"an empty question":          {"question": {" "}, "answer": {"a"}},
		"a question on two lines":    {"question": {"Q ?\nAutre"}, "answer": {"a"}},
	} {
		if res, reply := b.assist(kocoa, with(extra)); res.StatusCode != http.StatusUnprocessableEntity || reply["error"] == nil {
			t.Errorf("%s = %d %v, want 422", name, res.StatusCode, reply)
		}
	}
	if p.calls() != calls {
		t.Errorf("refused exchanges reached the provider %d times", p.calls()-calls)
	}
	exec(t, dsn, "DO $$ BEGIN IF EXISTS (SELECT 1 FROM task) OR EXISTS (SELECT 1 FROM workspace WHERE description <> '' OR user_role_context <> '') THEN RAISE 'asking the assistant saved something'; END IF; END $$")
}

func TestTheAssistantRefusesInputOutOfBounds(t *testing.T) {
	b, _, p := signedInAssisted(t, func(in assistInput) (int, string) { return proposes("Titre") })
	kocoa := createWorkspace(t, b, "Kocoa", "company")
	long := func(n int) string { return strings.Repeat("é", n) }

	for name, form := range map[string]url.Values{
		"nothing":            {"brief": {" "}},
		"a long brief":       {"brief": {long(2001)}},
		"a control brief":    {"brief": {"Brief\x01"}},
		"a long title":       {"brief": {"b"}, "title": {long(201)}},
		"a title on 2 lines": {"brief": {"b"}, "title": {"T\nU"}},
		"a long context":     {"brief": {"b"}, "context": {long(2001)}},
		"a long instruction": {"brief": {"b"}, "instruction": {long(2001)}},
		"a long result":      {"brief": {"b"}, "expected_result": {long(2001)}},
		"a long question":    {"brief": {"b"}, "question": {long(301)}, "answer": {"a"}},
		"a long answer":      {"brief": {"b"}, "question": {"Q ?"}, "answer": {long(501)}},
	} {
		if res, reply := b.assist(kocoa, form); res.StatusCode != http.StatusUnprocessableEntity || reply["error"] == nil {
			t.Errorf("POST the assistant with %s = %d %v, want 422 and why", name, res.StatusCode, reply)
		}
	}
	if p.calls() != 0 {
		t.Errorf("refused input reached the provider %d times", p.calls())
	}

	// Every field at its longest, in the characters that encode longest, with n exchanges.
	emoji := func(n int) string { return strings.Repeat("😀", n) }
	fullest := func(n int) url.Values {
		form := url.Values{
			"brief": {emoji(2000)}, "project": {""}, "title": {emoji(200)}, "context": {emoji(2000)}, "instruction": {emoji(2000)}, "expected_result": {emoji(2000)},
		}
		for range n {
			form.Add("question", emoji(assistant.MaxQuestion))
			form.Add("answer", emoji(assistant.MaxAnswer))
		}

		return form
	}
	for _, n := range []int{4, 20} {
		for _, chunked := range []bool{false, true} {
			if got := dial(t, b).post(kocoa+"/tasks/assist", fullest(n), chunked); got != http.StatusOK {
				t.Errorf("the fullest request with %d exchanges (chunked %v) = %d, want 200", n, chunked, got)
			}
		}
	}
	over := fullest(45)
	if fits := fullest(44); len(fits.Encode()) > maxAssistBodyBytes || len(over.Encode()) <= maxAssistBodyBytes {
		t.Fatalf("44 and 45 exchanges encode to %d and %d bytes, want the %d limit between them", len(fits.Encode()), len(over.Encode()), maxAssistBodyBytes)
	}
	for _, chunked := range []bool{false, true} {
		if got := dial(t, b).post(kocoa+"/tasks/assist", over, chunked); got != http.StatusRequestEntityTooLarge && got != 0 {
			t.Errorf("an oversized request (chunked %v) = %d, want 413", chunked, got)
		}
	}
	if p.calls() != 4 {
		t.Errorf("the provider was called %d times, want 4: never for an oversized request", p.calls())
	}

	// A 413 is answered before any handler and changes nothing: the same conversation, shorter, still goes through.
	if res, reply := b.assist(kocoa, fullest(20)); res.StatusCode != http.StatusOK || reply["type"] != "proposal" {
		t.Errorf("after a 413, the same conversation within the limit = %d %v, want a proposal", res.StatusCode, reply)
	}
}

func TestTheAssistantTellsNothingOfItsProvider(t *testing.T) {
	var logs bytes.Buffer
	log.SetOutput(&logs)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })

	b, _, _ := signedInAssisted(t, func(in assistInput) (int, string) {
		switch in.Brief {
		case "panne":
			return http.StatusInternalServerError, ""
		case "clé refusée":
			return http.StatusUnauthorized, ""
		case "balisage":
			return proposes("<script>alert(1)</script>")
		case "outil":
			_, content := proposes("Tâche via un outil")
			return toolCall, content
		case "occupé":
			return http.StatusTooManyRequests, ""
		}
		return http.StatusOK, "SECRET-UPSTREAM <b>Voici</b> sans JSON " + in.Brief
	})
	kocoa := createWorkspace(t, b, "Kocoa", "company")

	res, body := b.submit(kocoa+"/tasks/assist", url.Values{"brief": {"occupé"}})
	if res.StatusCode != http.StatusTooManyRequests {
		t.Errorf("a busy Hermes = %d, want 429", res.StatusCode)
	}
	assertContains(t, "a busy Hermes", body, `"error":"L’assistant répond déjà à une autre demande. Réessayez dans un instant."`)
	assertOmits(t, "a busy Hermes", body, "SECRET-UPSTREAM", assistKey)

	for _, brief := range []string{"panne", "clé refusée", "outil", "Brief-privé"} {
		res, body := b.submit(kocoa+"/tasks/assist", url.Values{"brief": {brief}})
		if res.StatusCode != http.StatusBadGateway || !strings.HasPrefix(res.Header.Get(fiber.HeaderContentType), fiber.MIMEApplicationJSON) {
			t.Errorf("a failing provider (%s) = %d %q, want 502 JSON", brief, res.StatusCode, res.Header.Get(fiber.HeaderContentType))
		}
		assertContains(t, "the failure", body, `"error":"L’assistant n’a pas pu répondre. Réessayez."`)
		assertOmits(t, "the failure", body, "SECRET-UPSTREAM", assistKey, "Voici", "127.0.0.1")
		if brief == "outil" {
			assertOmits(t, "a reply after a tool", body, "Tâche via un outil")
		}
	}

	res, body = b.submit(kocoa+"/tasks/assist", url.Values{"brief": {"balisage"}})
	if res.StatusCode != http.StatusOK || res.Header.Get(fiber.HeaderCacheControl) != "no-store" {
		t.Errorf("a proposal = %d cached %q, want 200 no-store", res.StatusCode, res.Header.Get(fiber.HeaderCacheControl))
	}
	assertOmits(t, "a proposal holding markup", body, "<script>")

	assertContains(t, "the logs", logs.String(), "writing assistant", "tool")
	assertOmits(t, "the logs", logs.String(), "SECRET-UPSTREAM", assistKey, "Voici", "Brief-privé", "127.0.0.1", "Tâche via un outil")
}

func TestTheAssistantGivesUpOnASlowProvider(t *testing.T) {
	b, _, _ := assistedApp(t, 200*time.Millisecond, func(assistInput) (int, string) {
		time.Sleep(time.Second)
		return proposes("Trop tard")
	})
	b.signIn(testEmail, testPassword)
	kocoa := createWorkspace(t, b, "Kocoa", "company")

	res, reply := b.assist(kocoa, url.Values{"brief": {"Préparer"}})
	if res.StatusCode != http.StatusGatewayTimeout || reply["error"] != "L’assistant n’a pas répondu à temps. Réessayez." {
		t.Errorf("a slow provider = %d %v, want 504", res.StatusCode, reply)
	}
}

func TestTheAssistantIsOnOnlyWhenFullyConfigured(t *testing.T) {
	full := map[string]string{"HERMES_API_URL": "https://hermes.example/v1", "HERMES_API_KEY": "sk-secret"}
	if cfg, err := newConfig(environment(full)); err != nil || cfg.assistant == nil {
		t.Errorf("a full configuration = %v, on %v; want on", err, cfg.assistant != nil)
	}
	if cfg, err := newConfig(environment(nil)); err != nil || cfg.assistant != nil {
		t.Errorf("no configuration = %v, on %v; want off", err, cfg.assistant != nil)
	}
	if _, err := newConfig(environment(map[string]string{"HERMES_API_KEY": "sk-secret"})); err == nil || strings.Contains(err.Error(), "sk-secret") {
		t.Errorf("a partial configuration = %v, want an error that repeats nothing", err)
	}
	local := map[string]string{"HERMES_API_URL": "http://127.0.0.1:8642/v1", "HERMES_API_KEY": "k"}
	if _, err := newConfig(environment(local)); err == nil {
		t.Error("a plain http Hermes in production was accepted")
	}
	local["AUTH_DEV_INSECURE"] = "true"
	if cfg, err := newConfig(environment(local)); err != nil || cfg.assistant == nil {
		t.Errorf("a loopback http Hermes in the development mode = %v, want on", err)
	}
}
