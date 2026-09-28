package main

import (
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v3"
	"github.com/valyala/fasthttp"
)

var taskPath = regexp.MustCompile(`^/workspaces/[0-9a-f-]{36}/tasks/[0-9a-f-]{36}$`)

// createTask goes through the form and returns the new task's path.
func createTask(t *testing.T, b *browser, workspace string, form url.Values) string {
	t.Helper()

	res, _ := b.submit(workspace+"/tasks", form)
	location := res.Header.Get(fiber.HeaderLocation)
	if res.StatusCode != http.StatusSeeOther || !taskPath.MatchString(location) || !strings.HasPrefix(location, workspace+"/tasks/") {
		t.Fatalf("creating the task %q = %d to %q, want 303 to a task of %s", form.Get("title"), res.StatusCode, location, workspace)
	}

	return location
}

func TestTaskPagesRequireASession(t *testing.T) {
	db, dsn := signedUpDB(t)
	b := newBrowser(t, newTestApp(t, db))
	base := "/workspaces/" + unknownID + "/tasks"

	for _, path := range []string{base + "/new", base + "/" + unknownID, base + "/" + unknownID + "/edit", base + "/nope"} {
		res, body := b.get(path)
		if res.StatusCode != http.StatusSeeOther || res.Header.Get(fiber.HeaderLocation) != "/login" {
			t.Errorf("GET %s signed out = %d to %q, want 303 to /login", path, res.StatusCode, res.Header.Get(fiber.HeaderLocation))
		}
		assertOmits(t, path, body, ">Espaces</span>")
	}

	b.get("/login")
	for _, path := range []string{base, base + "/" + unknownID + "/edit"} {
		res, _ := b.submit(path, url.Values{"title": {"Intruse"}, "status": {"ready"}})
		if res.StatusCode != http.StatusSeeOther || res.Header.Get(fiber.HeaderLocation) != "/login" {
			t.Errorf("POST %s signed out = %d, want 303 to /login", path, res.StatusCode)
		}
	}
	exec(t, dsn, "DO $$ BEGIN IF EXISTS (SELECT 1 FROM task) THEN RAISE 'a signed-out post created a task'; END IF; END $$")
}

func TestTaskPostsNeedTheCSRFTokenAndThisOrigin(t *testing.T) {
	b, dsn := signedInBrowser(t)
	kocoa := createWorkspace(t, b, "Kocoa", "company")
	task := createTask(t, b, kocoa, url.Values{"title": {"Synthèse"}})
	csrf := b.cookies["__Host-csrf"]
	forged := func(form url.Values) url.Values {
		for field, value := range map[string]string{"title": "Pirate", "context": "Pirate", "instruction": "Pirate", "expected_result": "Pirate", "status": "canceled"} {
			form.Set(field, value)
		}
		return form
	}

	for name, attempt := range map[string]func(target string) *http.Response{
		"no token": func(target string) *http.Response {
			res, _ := b.post(target, forged(url.Values{}))
			return res
		},
		"a wrong token": func(target string) *http.Response {
			res, _ := b.post(target, forged(url.Values{csrfField: {strings.Repeat("B", 43)}}))
			return res
		},
		"another origin": func(target string) *http.Response {
			res, _ := b.postFrom("https://evil.example", target, forged(url.Values{csrfField: {csrf}}))
			return res
		},
		"no origin": func(target string) *http.Response {
			res, _ := b.postFrom("", target, forged(url.Values{csrfField: {csrf}}))
			return res
		},
	} {
		for _, target := range []string{kocoa + "/tasks", task + "/edit"} {
			if res := attempt(target); res.StatusCode != http.StatusForbidden {
				t.Errorf("POST %s with %s = %d, want 403", target, name, res.StatusCode)
			}
		}
	}
	exec(t, dsn, "DO $$ BEGIN IF (SELECT count(*) FROM task) <> 1 OR EXISTS (SELECT 1 FROM task WHERE title <> 'Synthèse' OR context <> '' OR instruction <> '' OR expected_result <> '' OR status <> 'draft') THEN RAISE 'a refused post changed the tasks'; END IF; END $$")
}

func TestTaskLifecycle(t *testing.T) {
	b, dsn := signedInBrowser(t)
	kocoa := createWorkspace(t, b, "Kocoa", "company")

	_, body := b.get(kocoa)
	assertContains(t, "a workspace without tasks", body,
		`<h2 id="h-tasks">Tâches</h2>`, "Aucune tâche dans cet espace pour l’instant.",
		`href="`+kocoa+`/tasks/new"`, "Nouvelle tâche", ">Kocoa</h1>")
	assertOmits(t, "a workspace without tasks", body, `class="trow`, `class="n"`)

	res, body := b.get(kocoa + "/tasks/new")
	if res.StatusCode != http.StatusOK {
		t.Fatalf("GET the task creation page = %d, want 200", res.StatusCode)
	}
	assertContains(t, "the task creation page", body,
		"<title>Nouvelle tâche &middot; Brice OS</title>", `<h1 id="form-title">Nouvelle tâche</h1>`,
		`<form method="post" action="`+kocoa+`/tasks"`, `name="_csrf" value="`+b.cookies["__Host-csrf"]+`"`,
		`name="title"`, `name="context"`, `name="instruction"`, `name="expected_result"`, "Contexte", "Consigne", "Résultat attendu",
		">Créer</button>", `href="`+kocoa+`">Annuler</a>`,
		`aria-label="Retour à Kocoa"`, ">Espaces</span>", `<span class="opt">Facultatif</span>`)
	// readyHints are the hints of the three texts a ready task requires.
	readyHints := []string{
		`id="context-hint">Requis pour Prête · 2 000 caractères max.</span>`,
		`id="instruction-hint">Requis pour Prête · 2 000 caractères max.</span>`,
		`id="expected_result-hint">Requis pour Prête · 2 000 caractères max.</span>`,
	}
	assertContains(t, "the task creation page", body, readyHints...)
	assertOmits(t, "the task creation page", body, `name="status"`, "Brouillon", "maxlength", "avec le contexte utile", "Facultatif · 2 000 caractères max.")
	assertOrder(t, "the task creation page", body, `id="title"`, `id="context"`, `id="instruction"`, `id="expected_result"`)
	if n := strings.Count(body, "autofocus"); n != 1 || !regexp.MustCompile(`id="title"[^>]*autofocus`).MatchString(body) {
		t.Errorf("the task creation page has %d autofocus, want only on the title", n)
	}
	// The creation form alone lays out the title beside the project, then the texts under their own heading.
	assertContains(t, "the task creation page", body, `class="formwrap compose"`, `<div class="ident">`,
		`<section class="content" aria-labelledby="content-head"><h2 class="divider" id="content-head">Contenu de la tâche</h2>`)
	assertOrder(t, "the task creation page", body, `class="ident"`, `id="title"`, `id="project"`, `id="content-head"`, `id="context"`, ">Créer</button>")

	// Only the title is needed, and a new task is always a draft.
	draft := createTask(t, b, kocoa, url.Values{"title": {"  Relire la proposition  "}, "status": {"ready"}})
	res, body = b.get(draft)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("GET %s = %d, want 200", draft, res.StatusCode)
	}
	assertContains(t, "a new draft", body,
		"<title>Relire la proposition &middot; Brice OS</title>", ">Relire la proposition</h1>",
		`class="status draft">Brouillon</span>`, `href="`+kocoa+`"`, `aria-label="Retour à Kocoa"`,
		`href="`+draft+`/edit"`, `aria-label="Modifier la tâche"`, "Contexte", "Consigne", "Résultat attendu")
	if n := strings.Count(body, `class="unset">Non renseigné</p>`); n != 3 {
		t.Errorf("a new draft shows %d empty placeholders, want 3", n)
	}
	assertOmits(t, "a new draft", body, "Prête", "is-canceled")

	res, body = b.get(draft + "/edit")
	if res.StatusCode != http.StatusOK {
		t.Fatalf("GET the task edit page = %d, want 200", res.StatusCode)
	}
	assertContains(t, "the task edit page", body,
		"<title>Modifier la tâche &middot; Brice OS</title>", `<form method="post" action="`+draft+`/edit"`,
		`value="Relire la proposition"`, `value="draft" checked`, `value="ready"`, `value="canceled"`,
		"Brouillon", "Prête", "Annulée", "Prête exige un titre, un contexte, une consigne et un résultat attendu. Aucune exécution ne démarre.",
		">Enregistrer</button>", `href="`+draft+`">Annuler</a>`, `aria-label="Retour à Relire la proposition"`)
	assertContains(t, "the task edit page", body, readyHints...)
	assertOmits(t, "the task edit page", body, "Facultatif · 2 000 caractères max.", "compose", `class="ident"`, "Contenu de la tâche")
	assertContains(t, "the task edit page", body, `class="formwrap stacked"`)
	if n := strings.Count(body, `name="status"`); n != 3 {
		t.Errorf("the task edit page offers %d statuses, want 3", n)
	}
	if n := strings.Count(body, "autofocus"); n != 1 || !regexp.MustCompile(`id="title"[^>]*autofocus`).MatchString(body) {
		t.Errorf("the task edit page has %d autofocus, want only on the title", n)
	}
	assertOrder(t, "the task edit page", body, `id="title"`, `name="status"`, `id="context"`, `id="instruction"`, `id="expected_result"`)

	// Prête needs a title and all three texts, and starts nothing.
	res, _ = b.submit(draft+"/edit", url.Values{"title": {" Relire la refonte "}, "status": {"ready"},
		"context": {"\r\nLe client hésite\r\nentre deux offres "}, "instruction": {" Lire\r\nla proposition "}, "expected_result": {"\tUne note\n"}})
	if res.StatusCode != http.StatusSeeOther || res.Header.Get(fiber.HeaderLocation) != draft {
		t.Fatalf("editing the task = %d to %q, want 303 to %s", res.StatusCode, res.Header.Get(fiber.HeaderLocation), draft)
	}
	exec(t, dsn, `DO $$ BEGIN IF NOT EXISTS (SELECT 1 FROM task WHERE title = 'Relire la refonte' AND context = E'Le client hésite\nentre deux offres' AND instruction = E'Lire\nla proposition' AND expected_result = 'Une note' AND status = 'ready') THEN RAISE 'the edit was not stored'; END IF; END $$`)

	// A second process, the same database.
	b.app = newTestApp(t, openDB(t, dsn))

	_, body = b.get(draft)
	assertContains(t, "a ready task", body, ">Relire la refonte</h1>", `class="status ready">Prête</span>`,
		"<p>Le client hésite\nentre deux offres</p>", "<p>Lire\nla proposition</p>", "<p>Une note</p>")
	assertOmits(t, "a ready task", body, "Non renseigné")
	assertOrder(t, "a ready task", body, ">Contexte</h2>", "<p>Le client hésite", ">Consigne</h2>", "<p>Lire", ">Résultat attendu</h2>")

	_, body = b.get(draft + "/edit")
	assertContains(t, "the edit page of a task with a context", body, ">Le client hésite\nentre deux offres</textarea>")

	canceled := createTask(t, b, kocoa, url.Values{"title": {"Atelier de rentrée"}, "instruction": {"Proposer un format"}})
	res, _ = b.submit(canceled+"/edit", url.Values{"title": {"Atelier de rentrée"}, "instruction": {"Proposer un format"}, "status": {"canceled"}})
	if res.StatusCode != http.StatusSeeOther {
		t.Fatalf("canceling a task = %d, want 303", res.StatusCode)
	}
	_, body = b.get(canceled)
	assertContains(t, "a canceled task", body, `class="status canceled">Annulée</span>`, "is-canceled", "<p>Proposer un format</p>")
	newest := createTask(t, b, kocoa, url.Values{"title": {"Synthèse du point mensuel"}, "instruction": {"Rassembler les décisions\npuis les regrouper"}})

	_, body = b.get(kocoa)
	assertContains(t, "a workspace with tasks", body, `<h2 id="h-tasks">Tâches</h2>`,
		`href="`+newest+`"`, `<span class="nm">Synthèse du point mensuel</span>`, `<span class="nm">Relire la refonte</span>`,
		`<span class="nm">Atelier de rentrée</span>`, `<span class="ty">Prête</span>`, `<span class="ty">Annulée</span>`,
		`class="trow off nopj" href="`+canceled+`"`, `<span>Tâche</span><span>Projet</span><span>Statut</span>`)
	// The list shows the title, a plain project and a plain status, never a badge, the context or the instruction.
	assertOmits(t, "a workspace with tasks", body, `class="status`, `class="n"`, "Aucune tâche", "Consigne non renseignée", "Le client hésite",
		"Lire la proposition", "Proposer un format", "Rassembler les décisions")
	assertOrder(t, "the task list", body, `href="`+newest+`"`, `href="`+draft+`"`, `href="`+canceled+`"`)

	// Any status can come back: a canceled task can be a draft again.
	res, _ = b.submit(canceled+"/edit", url.Values{"title": {"Atelier de rentrée"}, "status": {"draft"}})
	if res.StatusCode != http.StatusSeeOther {
		t.Fatalf("restoring a canceled task = %d, want 303", res.StatusCode)
	}
	_, body = b.get(canceled)
	assertContains(t, "a restored task", body, `class="status draft">Brouillon</span>`)
	assertOmits(t, "a restored task", body, "is-canceled")
	_, body = b.get(kocoa)
	assertContains(t, "a workspace with a restored task", body, `class="trow nopj" href="`+canceled+`"`, `<span class="ty">Brouillon</span>`)
	assertOmits(t, "a workspace with a restored task", body, `class="status`)

	// A ready task cannot lose its instruction; as a draft, it can.
	res, body = b.submit(draft+"/edit", url.Values{"title": {"Relire la refonte"}, "status": {"ready"}, "context": {"Le client hésite\nentre deux offres"}, "instruction": {" \r\n "}, "expected_result": {"Une note"}})
	if res.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("clearing the instruction of a ready task = %d, want 422", res.StatusCode)
	}
	assertContains(t, "clearing the instruction of a ready task", body, "Requis pour une tâche prête.", `value="ready" checked`, ">Le client hésite\nentre deux offres</textarea>", `aria-describedby="instruction-hint instruction-err"`)
	assertContains(t, "clearing the instruction of a ready task", body, readyHints...)
	assertOmits(t, "clearing the instruction of a ready task", body, "Facultatif · 2 000 caractères max.")
	if n := strings.Count(body, "autofocus"); n != 1 || !regexp.MustCompile(`id="instruction"[^>]*autofocus`).MatchString(body) {
		t.Errorf("clearing the instruction of a ready task: %d autofocus, want only on the instruction", n)
	}
	exec(t, dsn, `DO $$ BEGIN IF NOT EXISTS (SELECT 1 FROM task WHERE title = 'Relire la refonte' AND instruction = E'Lire\nla proposition' AND status = 'ready') THEN RAISE 'a refused edit changed the ready task'; END IF; END $$`)
	res, _ = b.submit(draft+"/edit", url.Values{"title": {"Relire la refonte"}, "status": {"draft"}, "context": {"Le client hésite\nentre deux offres"}, "instruction": {" \r\n "}})
	if res.StatusCode != http.StatusSeeOther {
		t.Fatalf("clearing the instruction of a draft = %d, want 303", res.StatusCode)
	}
	exec(t, dsn, `DO $$ BEGIN IF NOT EXISTS (SELECT 1 FROM task WHERE title = 'Relire la refonte' AND context = E'Le client hésite\nentre deux offres' AND instruction = '') THEN RAISE 'the cleared instruction was not stored'; END IF; END $$`)
	_, body = b.get(kocoa)
	assertTaskRow(t, "a workspace after clearing an instruction", body, draft, "Relire la refonte", "", "Brouillon")
	assertOmits(t, "a workspace after clearing an instruction", body, "Consigne non renseignée", "Le client hésite", "Lire la proposition")

	// A ready task stored before the texts were required still opens, and saves only once complete or no longer ready.
	exec(t, dsn, `UPDATE task SET status = 'ready' WHERE title = 'Relire la refonte'`)
	for _, path := range []string{draft, draft + "/edit"} {
		if res, body = b.get(path); res.StatusCode != http.StatusOK || !strings.Contains(body, "Relire la refonte") {
			t.Fatalf("GET %s of an incomplete ready task = %d, want 200", path, res.StatusCode)
		}
	}
	assertContains(t, "the edit page of an incomplete ready task", body, `value="ready" checked`)
	res, body = b.submit(draft+"/edit", url.Values{"title": {"Relire la refonte"}, "status": {"ready"}, "context": {"Le client hésite"}, "expected_result": {"Une note"}})
	if res.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("saving an incomplete ready task = %d, want 422", res.StatusCode)
	}
	assertContains(t, "saving an incomplete ready task", body, "Requis pour une tâche prête.", `id="instruction-err"`, ">Une note</textarea>")
	res, _ = b.submit(draft+"/edit", url.Values{"title": {"Relire la refonte"}, "status": {"draft"}, "context": {"Le client hésite"}, "expected_result": {"Une note"}})
	if res.StatusCode != http.StatusSeeOther {
		t.Fatalf("saving an incomplete ready task as a draft = %d, want 303", res.StatusCode)
	}
	exec(t, dsn, `DO $$ BEGIN IF NOT EXISTS (SELECT 1 FROM task WHERE title = 'Relire la refonte' AND status = 'draft' AND instruction = '' AND expected_result = 'Une note' AND project_id IS NULL) THEN RAISE 'the incomplete task was not saved as a draft'; END IF; END $$`)
}

// assertOrder checks each piece appears, after the one before it.
func assertOrder(t *testing.T, page, body string, pieces ...string) {
	t.Helper()

	for i := 1; i < len(pieces); i++ {
		if before, after := strings.Index(body, pieces[i-1]), strings.Index(body, pieces[i]); before < 0 || after < before {
			t.Errorf("%s does not show %s before %s", page, pieces[i-1], pieces[i])
		}
	}
}

func TestTaskFormsRefuseInvalidInput(t *testing.T) {
	b, dsn := signedInBrowser(t)
	kocoa := createWorkspace(t, b, "Kocoa", "company")

	creates := []struct {
		name  string
		form  url.Values
		wants []string
		focus string
	}{
		{"no title", url.Values{"title": {"  "}, "instruction": {"Gardée"}}, []string{"Indiquez un titre.", `aria-invalid="true"`, ">Gardée</textarea>"}, "title"},
		{"a long title", url.Values{"title": {strings.Repeat("é", 201)}}, []string{"200 caractères maximum.", `value="` + strings.Repeat("é", 201) + `"`}, "title"},
		{"a title on two lines", url.Values{"title": {"Deux\nlignes"}}, []string{"Titre invalide."}, "title"},
		{"a long instruction", url.Values{"title": {"Gardé"}, "instruction": {strings.Repeat("😀", 2001)}, "expected_result": {"Gardé"}},
			[]string{"2000 caractères maximum.", `value="Gardé"`, ">Gardé</textarea>", `aria-describedby="instruction-hint instruction-err"`}, "instruction"},
		{"a control character in the result", url.Values{"title": {"Gardé"}, "expected_result": {"a\x1bb"}}, []string{"Texte invalide."}, "expected_result"},
		{"no title and a bad result", url.Values{"title": {""}, "expected_result": {"a\x1bb"}}, []string{"Indiquez un titre.", "Texte invalide."}, "title"},
		{"a long context", url.Values{"title": {"Gardé"}, "context": {strings.Repeat("😀", 2001)}, "instruction": {"Gardée\nici"}},
			[]string{"2000 caractères maximum.", `value="Gardé"`, ">Gardée\nici</textarea>", `aria-describedby="context-hint context-err"`, `id="context-err"`}, "context"},
		{"a bad context and a bad instruction", url.Values{"title": {"Gardé"}, "context": {"a\x1bb"}, "instruction": {strings.Repeat("é", 2001)}},
			[]string{"Texte invalide.", "2000 caractères maximum.", `aria-describedby="context-hint context-err"`, `aria-describedby="instruction-hint instruction-err"`}, "context"},
	}
	for _, tc := range creates {
		res, body := b.submit(kocoa+"/tasks", tc.form)
		if res.StatusCode != http.StatusUnprocessableEntity {
			t.Errorf("creating a task with %s = %d, want 422", tc.name, res.StatusCode)
		}
		assertContains(t, "creating a task with "+tc.name, body, tc.wants...)
		assertContains(t, "creating a task with "+tc.name, body, `action="`+kocoa+`/tasks"`, `aria-label="Retour à Kocoa"`)
		if n := strings.Count(body, "autofocus"); n != 1 || !regexp.MustCompile(`id="`+tc.focus+`"[^>]*autofocus`).MatchString(body) {
			t.Errorf("creating a task with %s: %d autofocus, want only on %s", tc.name, n, tc.focus)
		}
	}
	exec(t, dsn, "DO $$ BEGIN IF EXISTS (SELECT 1 FROM task) THEN RAISE 'a refused form created a task'; END IF; END $$")

	task := createTask(t, b, kocoa, url.Values{"title": {"Synthèse"}})
	edits := []struct {
		name  string
		form  url.Values
		wants []string
		focus string
	}{
		{"no title", url.Values{"title": {""}, "status": {"ready"}, "instruction": {"Gardée"}},
			[]string{"Indiquez un titre.", `value="ready" checked`, ">Gardée</textarea>"}, `id="title"`},
		{"no status", url.Values{"title": {"Gardé"}, "instruction": {"Gardée"}},
			[]string{"Choisissez un statut.", `value="Gardé"`, ">Gardée</textarea>", `aria-describedby="status-note status-err"`}, `value="draft"`},
		{"an unknown status", url.Values{"title": {"Gardé"}, "status": {"done"}}, []string{"Choisissez un statut."}, `value="draft"`},
		{"a long result", url.Values{"title": {"Gardé"}, "status": {"canceled"}, "expected_result": {strings.Repeat("é", 2001)}},
			[]string{"2000 caractères maximum.", `value="canceled" checked`}, `id="expected_result"`},
		{"a bad status and a bad instruction", url.Values{"title": {"Gardé"}, "status": {"x"}, "instruction": {"a\x1bb"}},
			[]string{"Choisissez un statut.", "Texte invalide."}, `value="draft"`},
		{"a bad context", url.Values{"title": {"Gardé"}, "status": {"ready"}, "context": {"a\x1bb"}, "instruction": {"Gardée"}},
			[]string{"Texte invalide.", `value="ready" checked`, ">Gardée</textarea>", `aria-describedby="context-hint context-err"`}, `id="context"`},
		{"a long context and a bad result", url.Values{"title": {"Gardé"}, "status": {"draft"}, "context": {strings.Repeat("é", 2001)}, "expected_result": {"a\x1bb"}},
			[]string{"2000 caractères maximum.", "Texte invalide."}, `id="context"`},
		{"ready without texts", url.Values{"title": {"Gardé"}, "status": {"ready"}, "context": {" \r\n "}, "instruction": {"Gardée"}},
			[]string{"Requis pour une tâche prête.", `id="context-err"`, `id="expected_result-err"`, `value="ready" checked`, ">Gardée</textarea>"}, `id="context"`},
		{"ready without a title or a result", url.Values{"title": {" "}, "status": {"ready"}, "context": {"Gardé"}, "instruction": {"Gardée"}},
			[]string{"Indiquez un titre.", "Requis pour une tâche prête.", `id="expected_result-err"`, `value="ready" checked`}, `id="title"`},
	}
	for _, tc := range edits {
		res, body := b.submit(task+"/edit", tc.form)
		if res.StatusCode != http.StatusUnprocessableEntity {
			t.Errorf("editing a task with %s = %d, want 422", tc.name, res.StatusCode)
		}
		assertContains(t, "editing a task with "+tc.name, body, tc.wants...)
		assertContains(t, "editing a task with "+tc.name, body, `aria-invalid="true"`, `aria-label="Retour à Synthèse"`, "Aucune exécution ne démarre.")
		if n := strings.Count(body, "autofocus"); n != 1 || !regexp.MustCompile(regexp.QuoteMeta(tc.focus)+`[^>]*autofocus`).MatchString(body) {
			t.Errorf("editing a task with %s: %d autofocus, want only on %s", tc.name, n, tc.focus)
		}
	}
	exec(t, dsn, "DO $$ BEGIN IF EXISTS (SELECT 1 FROM task WHERE title <> 'Synthèse' OR context <> '' OR instruction <> '' OR expected_result <> '' OR status <> 'draft') THEN RAISE 'a refused edit changed the task'; END IF; END $$")
}

func TestUnknownAndForeignTasksAreNotFound(t *testing.T) {
	b, dsn := signedInBrowser(t)
	kocoa := createWorkspace(t, b, "Kocoa", "company")
	other := createWorkspace(t, b, "Autre", "client")
	task := createTask(t, b, kocoa, url.Values{"title": {"Secrète"}, "instruction": {"Confidentielle"}})
	id := strings.TrimPrefix(task, kocoa+"/tasks/")
	foreign := other + "/tasks/" + id

	for _, path := range []string{
		foreign, foreign + "/edit",
		kocoa + "/tasks/" + unknownID, kocoa + "/tasks/" + unknownID + "/edit",
		kocoa + "/tasks/nope", kocoa + "/tasks/nope/edit", kocoa + "/tasks/%27%3B",
	} {
		res, body := b.get(path)
		if res.StatusCode != http.StatusNotFound {
			t.Errorf("GET %s = %d, want 404", path, res.StatusCode)
		}
		assertOmits(t, path, body, "Secrète", "Confidentielle")
	}

	for _, path := range []string{"/workspaces/nope/tasks/new", "/workspaces/" + unknownID + "/tasks/new", "/workspaces/" + unknownID + "/tasks/" + id, "/workspaces/nope/tasks/" + id + "/edit"} {
		res, _ := b.get(path)
		if res.StatusCode != http.StatusSeeOther || res.Header.Get(fiber.HeaderLocation) != "/" {
			t.Errorf("GET %s = %d to %q, want 303 to /", path, res.StatusCode, res.Header.Get(fiber.HeaderLocation))
		}
	}

	for _, path := range []string{"/workspaces/nope/tasks", "/workspaces/" + unknownID + "/tasks", foreign + "/edit", kocoa + "/tasks/" + unknownID + "/edit", kocoa + "/tasks/nope/edit", "/workspaces/" + unknownID + "/tasks/" + id + "/edit"} {
		for _, title := range []string{"Volée", ""} {
			if res, _ := b.submit(path, url.Values{"title": {title}, "status": {"canceled"}}); res.StatusCode != http.StatusNotFound {
				t.Errorf("POST %s with the title %q = %d, want 404", path, title, res.StatusCode)
			}
		}
	}
	for _, path := range []string{kocoa + "/tasks/" + id + "/status", kocoa + "/tasks/" + id + "/delete"} {
		if res, _ := b.submit(path, url.Values{"status": {"canceled"}}); res.StatusCode != http.StatusNotFound {
			t.Errorf("POST %s = %d, want 404", path, res.StatusCode)
		}
	}
	exec(t, dsn, "DO $$ BEGIN IF (SELECT count(*) FROM task) <> 1 OR EXISTS (SELECT 1 FROM task WHERE title <> 'Secrète' OR status <> 'draft') THEN RAISE 'a foreign post changed the tasks'; END IF; END $$")

	_, body := b.get(other)
	assertOmits(t, "another workspace", body, "Secrète", id)
}

func TestTaskTextsAreEscapedEverywhere(t *testing.T) {
	b, _ := signedInBrowser(t)
	kocoa := createWorkspace(t, b, "Kocoa", "company")

	const attack = `<script>alert("x")</script>&'`
	const escaped = "&lt;script&gt;alert(&#34;x&#34;)&lt;/script&gt;&amp;&#39;"
	task := createTask(t, b, kocoa, url.Values{"title": {attack}, "context": {attack}, "instruction": {attack}, "expected_result": {attack}})
	for page, want := range map[string]int{kocoa: 1, task: 5, task + "/edit": 5} {
		_, body := b.get(page)
		assertOmits(t, page, body, "<script>", `alert("x")`)
		if n := strings.Count(body, escaped); n < want {
			t.Errorf("%s shows the escaped markup %d times, want at least %d", page, n, want)
		}
	}

	res, body := b.submit(task+"/edit", url.Values{"title": {""}, "status": {"ready"}, "context": {attack}, "instruction": {attack}, "expected_result": {attack}})
	if res.StatusCode != http.StatusUnprocessableEntity || strings.Contains(body, "<script>") || strings.Count(body, escaped) < 3 {
		t.Errorf("a refused edit with markup = %d, echoing it unescaped or not at all", res.StatusCode)
	}
}

// A title and three texts of 2000 emojis are about 75 KB once URL-encoded.
func TestTaskFormsReadLargeBodies(t *testing.T) {
	b, dsn := signedInBrowser(t)
	kocoa := createWorkspace(t, b, "Kocoa", "company")
	task := createTask(t, b, kocoa, url.Values{"title": {"Synthèse"}})
	full := strings.Repeat("😀", 999) + "\n" + strings.Repeat("😀", 1000)
	title := strings.Repeat("😀", 200)
	form := func(status string) url.Values {
		return url.Values{"title": {title}, "context": {full}, "instruction": {full}, "expected_result": {full}, "status": {status}}
	}
	huge := strings.Repeat("a", maxTaskBodyBytes)

	w := dial(t, b)
	if got := w.post(task+"/edit", url.Values{"title": {"Petite"}, "status": {"draft"}}, false); got != http.StatusSeeOther {
		t.Fatalf("a small edit = %d, want 303", got)
	}
	if got := w.post(kocoa+"/tasks", form(""), false); got != http.StatusSeeOther {
		t.Fatalf("a creation with three full multiline texts = %d, want 303", got)
	}
	if got := w.post(task+"/edit", form("ready"), false); got != http.StatusSeeOther {
		t.Fatalf("an edit with three full multiline texts = %d, want 303", got)
	}
	if got := w.post("/login", url.Values{"email": {testEmail}, "password": {strings.Repeat("a", maxBodyBytes)}}, false); got != http.StatusRequestEntityTooLarge && got != 0 {
		t.Errorf("a sign-in over 4 KiB after a large task edit on the same connection = %d, want 413", got)
	}
	if got := dial(t, b).post(kocoa+"/tasks", form(""), true); got != http.StatusSeeOther {
		t.Errorf("a chunked creation with three full texts = %d, want 303", got)
	}
	if got := dial(t, b).post(task+"/edit", form("canceled"), true); got != http.StatusSeeOther {
		t.Errorf("a chunked edit with three full texts = %d, want 303", got)
	}
	exec(t, dsn, "DO $$ BEGIN IF (SELECT count(*) FROM task WHERE title = repeat('😀', 200) AND char_length(context) = 2000 AND position(E'\\n' in context) = 1000 AND context = instruction AND instruction = expected_result) <> 3 OR NOT EXISTS (SELECT 1 FROM task WHERE status = 'canceled' AND title = repeat('😀', 200)) THEN RAISE 'the full texts were not stored exactly'; END IF; END $$")

	for name, attempt := range map[string]func(*wire) int{
		"a creation over 96 KiB": func(w *wire) int {
			return w.post(kocoa+"/tasks", url.Values{"title": {"Énorme"}, "instruction": {huge}}, false)
		},
		"a chunked creation over 96 KiB": func(w *wire) int {
			return w.post(kocoa+"/tasks", url.Values{"title": {"Énorme"}, "instruction": {huge}}, true)
		},
		"an edit over 96 KiB": func(w *wire) int {
			return w.post(task+"/edit", url.Values{"title": {"Énorme"}, "status": {"draft"}, "instruction": {huge}}, false)
		},
		"a chunked edit over 96 KiB": func(w *wire) int {
			return w.post(task+"/edit", url.Values{"title": {"Énorme"}, "status": {"draft"}, "instruction": {huge}}, true)
		},
		"an unknown task post over 4 KiB": func(w *wire) int {
			return w.post(task+"/status", url.Values{"pad": {strings.Repeat("a", maxBodyBytes)}}, true)
		},
	} {
		if got := attempt(dial(t, b)); got != http.StatusRequestEntityTooLarge && got != 0 {
			t.Errorf("%s = %d, want 413", name, got)
		}
	}
	exec(t, dsn, "DO $$ BEGIN IF (SELECT count(*) FROM task) <> 3 OR EXISTS (SELECT 1 FROM task WHERE title = 'Énorme') THEN RAISE 'an oversized body changed the tasks'; END IF; END $$")
}

func TestTheLargeBodyLimitMatchesOnlyTheTaskForms(t *testing.T) {
	const id = "0f8fad5b-d9cb-469f-a165-70867728950e"
	const task = "6ba7b810-9dad-41d1-80b4-00c04fd430c8"
	base := "/workspaces/" + id + "/tasks"

	for target, want := range map[string]int{
		base:                            maxTaskBodyBytes,
		base + "/" + task + "/edit":     maxTaskBodyBytes,
		base + "/":                      maxBodyBytes,
		base + "?x=1":                   maxBodyBytes,
		base + "/new":                   maxBodyBytes,
		base + "/" + task:               maxBodyBytes,
		base + "/" + task + "/edit/":    maxBodyBytes,
		base + "/" + task + "/edit?x=1": maxBodyBytes,
		base + "/" + task + "/status":   maxBodyBytes,
		base + "/" + strings.ToUpper(task) + "/edit":     maxBodyBytes,
		base + "/nope/edit":                              maxBodyBytes,
		base + "/assist":                                 maxAssistBodyBytes,
		base + "/assist/":                                maxBodyBytes,
		base + "/assist?x=1":                             maxBodyBytes,
		"/workspaces/nope/tasks/assist":                  maxBodyBytes,
		base + "/" + task + "/edit/../../../../../login": maxBodyBytes,
		"/workspaces/nope/tasks":                         maxBodyBytes,
		"/workspaces/" + id + "/projects":                maxBodyBytes,
		"/workspaces/" + id + "/Tasks":                   maxBodyBytes,
		"https://brice.example" + base:                   maxBodyBytes,
	} {
		var h fasthttp.RequestHeader
		h.SetMethod(fasthttp.MethodPost)
		h.SetRequestURI(target)
		if got := requestLimits(&h).MaxRequestBodySize; got != want {
			t.Errorf("POST %s may read %d bytes, want %d", target, got, want)
		}
	}

	for _, target := range []string{base, base + "/" + task + "/edit", base + "/assist"} {
		var h fasthttp.RequestHeader
		h.SetMethod(fasthttp.MethodGet)
		h.SetRequestURI(target)
		if got := requestLimits(&h).MaxRequestBodySize; got != maxBodyBytes {
			t.Errorf("GET %s may read %d bytes, want %d", target, got, maxBodyBytes)
		}
	}
}
