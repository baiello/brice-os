package main

import (
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v3"
)

var projectPath = regexp.MustCompile(`^/workspaces/[0-9a-f-]{36}/projects/[0-9a-f-]{36}$`)

// createProject goes through the form and returns the new project's path.
func createProject(t *testing.T, b *browser, workspace, name string) string {
	t.Helper()

	res, _ := b.submit(workspace+"/projects", url.Values{"name": {name}})
	location := res.Header.Get(fiber.HeaderLocation)
	if res.StatusCode != http.StatusSeeOther || !projectPath.MatchString(location) || !strings.HasPrefix(location, workspace+"/projects/") {
		t.Fatalf("creating the project %q = %d to %q, want 303 to a project of %s", name, res.StatusCode, location, workspace)
	}

	return location
}

func projectID(project string) string { return project[strings.LastIndex(project, "/")+1:] }

func TestProjectPagesRequireASession(t *testing.T) {
	db, dsn := signedUpDB(t)
	b := newBrowser(t, newTestApp(t, db))
	base := "/workspaces/" + unknownID + "/projects"

	for _, path := range []string{base + "/new", base + "/" + unknownID} {
		res, body := b.get(path)
		if res.StatusCode != http.StatusSeeOther || res.Header.Get(fiber.HeaderLocation) != "/login" {
			t.Errorf("GET %s signed out = %d to %q, want 303 to /login", path, res.StatusCode, res.Header.Get(fiber.HeaderLocation))
		}
		assertOmits(t, path, body, ">Espaces</span>")
	}

	b.get("/login")
	if res, _ := b.submit(base, url.Values{"name": {"Intrus"}}); res.StatusCode != http.StatusSeeOther || res.Header.Get(fiber.HeaderLocation) != "/login" {
		t.Errorf("POST %s signed out = %d, want 303 to /login", base, res.StatusCode)
	}
	exec(t, dsn, "DO $$ BEGIN IF EXISTS (SELECT 1 FROM project) THEN RAISE 'a signed-out post created a project'; END IF; END $$")
}

func TestProjectPostsNeedTheCSRFTokenAndThisOrigin(t *testing.T) {
	b, dsn := signedInBrowser(t)
	kocoa := createWorkspace(t, b, "Kocoa", "company")
	csrf := b.cookies["__Host-csrf"]
	target := kocoa + "/projects"

	for name, res := range map[string]*http.Response{
		"no token":       first(b.post(target, url.Values{"name": {"Pirate"}})),
		"a wrong token":  first(b.post(target, url.Values{"name": {"Pirate"}, csrfField: {strings.Repeat("B", 43)}})),
		"another origin": first(b.postFrom("https://evil.example", target, url.Values{"name": {"Pirate"}, csrfField: {csrf}})),
		"no origin":      first(b.postFrom("", target, url.Values{"name": {"Pirate"}, csrfField: {csrf}})),
	} {
		if res.StatusCode != http.StatusForbidden {
			t.Errorf("POST %s with %s = %d, want 403", target, name, res.StatusCode)
		}
	}
	exec(t, dsn, "DO $$ BEGIN IF EXISTS (SELECT 1 FROM project) THEN RAISE 'a refused post created a project'; END IF; END $$")
}

func first(res *http.Response, _ string) *http.Response { return res }

func TestProjectLifecycle(t *testing.T) {
	b, dsn := signedInBrowser(t)
	kocoa := createWorkspace(t, b, "Kocoa", "company")
	loose := createTask(t, b, kocoa, url.Values{"title": {"Tâche libre"}})

	_, body := b.get(kocoa)
	assertContains(t, "a workspace without projects", body,
		`<h2 id="h-projects">Projets</h2>`, `class="btn primary" href="`+kocoa+`/projects/new"`, `class="btn primary" href="`+kocoa+`/tasks/new"`, "Nouveau projet", "Aucun projet dans cet espace pour l’instant.")
	assertOrder(t, "a workspace without projects", body, `<h2 id="h-projects">`, `<h2 id="h-tasks">`, `href="`+loose+`"`)

	res, body := b.get(kocoa + "/projects/new")
	if res.StatusCode != http.StatusOK {
		t.Fatalf("GET the project creation page = %d, want 200", res.StatusCode)
	}
	assertContains(t, "the project creation page", body,
		"<title>Nouveau projet &middot; Brice OS</title>", `<h1 id="form-title">Nouveau projet</h1>`,
		`<form method="post" action="`+kocoa+`/projects"`, `name="_csrf" value="`+b.cookies["__Host-csrf"]+`"`,
		`name="name"`, "Le projet est créé dans Kocoa.", ">Créer</button>", `href="`+kocoa+`">Annuler</a>`, `aria-label="Retour à Kocoa"`)
	assertOmits(t, "the project creation page", body, `name="description"`, "<textarea")
	if n := strings.Count(body, "autofocus"); n != 1 || !regexp.MustCompile(`id="name"[^>]*autofocus`).MatchString(body) {
		t.Errorf("the project creation page has %d autofocus, want only on the name", n)
	}

	for name, tc := range map[string]struct{ value, want string }{
		"no name":   {"  ", "Indiquez un nom."},
		"long name": {strings.Repeat("é", 81), "80 caractères maximum."},
		"two lines": {"Deux\nlignes", "Nom invalide."},
	} {
		res, body := b.submit(kocoa+"/projects", url.Values{"name": {tc.value}})
		if res.StatusCode != http.StatusUnprocessableEntity {
			t.Errorf("creating a project with %s = %d, want 422", name, res.StatusCode)
		}
		assertContains(t, "creating a project with "+name, body, tc.want, `aria-invalid="true"`, `value="`+tc.value+`"`, `action="`+kocoa+`/projects"`)
	}
	exec(t, dsn, "DO $$ BEGIN IF EXISTS (SELECT 1 FROM project) THEN RAISE 'a refused form created a project'; END IF; END $$")

	refonte := createProject(t, b, kocoa, "  Refonte du site  ")
	res, body = b.get(refonte)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("GET %s = %d, want 200", refonte, res.StatusCode)
	}
	assertContains(t, "an empty project", body,
		"<title>Refonte du site &middot; Brice OS</title>", ">Refonte du site</h1>", `aria-label="Retour à Kocoa"`,
		"Aucune tâche dans ce projet pour l’instant.", `href="`+kocoa+`/tasks/new?project=`+projectID(refonte)+`"`)
	assertOmits(t, "an empty project", body, "Tâche libre", `class="trow`)
	achats := createProject(t, b, kocoa, "Achats")

	_, body = b.get(kocoa)
	assertContains(t, "a workspace with projects", body, `class="trow one" href="`+refonte+`"`, `<span class="nm">Refonte du site</span>`)
	assertOrder(t, "the project list", body, `href="`+achats+`"`, `href="`+refonte+`"`, `<h2 id="h-tasks">`)

	_, body = b.get(kocoa + "/tasks/new?project=" + projectID(refonte))
	assertContains(t, "the task creation page from a project", body,
		`<select id="project" name="project"`, `<option value="">Aucun projet</option>`,
		`<option value="`+projectID(refonte)+`" selected>Refonte du site</option>`, `<option value="`+projectID(achats)+`">Achats</option>`,
		`aria-label="Retour à Refonte du site"`, `href="`+refonte+`">Annuler</a>`)
	assertOrder(t, "the task creation page", body, `id="title"`, `id="project"`, `id="context"`)
	_, body = b.get(kocoa + "/tasks/new")
	assertContains(t, "the task creation page from the workspace", body, `<option value="" selected>Aucun projet</option>`, `aria-label="Retour à Kocoa"`)

	task := createTask(t, b, kocoa, url.Values{"title": {"Maquette"}, "project": {projectID(refonte)}})
	_, body = b.get(task)
	assertContains(t, "a task in a project", body, `<a href="`+refonte+`">Refonte du site</a>`, `aria-label="Retour à Kocoa"`)
	_, body = b.get(refonte)
	assertContains(t, "a project with a task", body, `class="trow" href="`+task+`"`, `<span class="nm">Maquette</span>`, `<span class="ty">Brouillon</span>`)
	// The project is known there: its list shows only the title and status.
	assertContains(t, "a project with a task", body, `<span>Tâche</span><span>Statut</span>`)
	assertOmits(t, "a project with a task", body, "Tâche libre", "Sans projet", "Aucune tâche", `class="pj`, `<span>Projet</span>`)

	// The workspace lists every task with its project, as plain text, or leaves the cell blank.
	_, body = b.get(kocoa)
	assertContains(t, "a workspace with a task in a project", body, `<span>Tâche</span><span>Projet</span><span>Statut</span>`)
	assertTaskRow(t, "a task in a project", body, task, "Maquette", "Refonte du site", "Brouillon")
	assertTaskRow(t, "a task without a project", body, loose, "Tâche libre", "", "Brouillon")
	assertOmits(t, "a workspace with a task without a project", body, "Sans projet")

	_, body = b.get(task + "/edit")
	assertContains(t, "the edit page of a task in a project", body, `<option value="`+projectID(refonte)+`" selected>Refonte du site</option>`)
	assertOrder(t, "the task edit page", body, `id="title"`, `name="status"`, `id="project"`, `id="context"`)
	if n := strings.Count(body, "autofocus"); n != 1 {
		t.Errorf("the task edit page has %d autofocus, want 1", n)
	}

	res, _ = b.submit(task+"/edit", url.Values{"title": {"Maquette"}, "status": {"ready"}, "context": {"Contexte"}, "instruction": {"Consigne"}, "expected_result": {"Résultat"}, "project": {projectID(achats)}})
	if res.StatusCode != http.StatusSeeOther {
		t.Fatalf("changing the project = %d, want 303", res.StatusCode)
	}
	_, body = b.get(achats)
	assertContains(t, "the project a task moved to", body, `href="`+task+`"`, `<span class="ty">Prête</span>`)
	_, body = b.get(refonte)
	assertOmits(t, "the project a task left", body, `href="`+task+`"`)
	_, body = b.get(kocoa)
	assertTaskRow(t, "a task moved to another project", body, task, "Maquette", "Achats", "Prête")

	res, _ = b.submit(task+"/edit", url.Values{"title": {"Maquette"}, "status": {"ready"}, "context": {"Contexte"}, "instruction": {"Consigne"}, "expected_result": {"Résultat"}, "project": {""}})
	if res.StatusCode != http.StatusSeeOther {
		t.Fatalf("detaching the task = %d, want 303", res.StatusCode)
	}
	_, body = b.get(task)
	assertOmits(t, "a detached task", body, "Achats", "/projects/")
	_, body = b.get(achats)
	assertOmits(t, "the project a task was detached from", body, `href="`+task+`"`)
	_, body = b.get(kocoa)
	assertTaskRow(t, "a detached task", body, task, "Maquette", "", "Prête")
	exec(t, dsn, "DO $$ BEGIN IF EXISTS (SELECT 1 FROM task WHERE project_id IS NOT NULL) OR (SELECT count(*) FROM task WHERE status = 'ready') <> 1 THEN RAISE 'the detach was not stored'; END IF; END $$")
}

func TestTaskFormsRefuseAProjectOfAnotherWorkspace(t *testing.T) {
	b, dsn := signedInBrowser(t)
	kocoa := createWorkspace(t, b, "Kocoa", "company")
	other := createWorkspace(t, b, "Autre", "client")
	own := createProject(t, b, kocoa, "Maison")
	foreign := createProject(t, b, other, "Secret")
	task := createTask(t, b, kocoa, url.Values{"title": {"Synthèse"}, "project": {projectID(own)}})

	for _, project := range []string{projectID(foreign), unknownID, "nope"} {
		res, body := b.submit(kocoa+"/tasks", url.Values{"title": {"Gardé"}, "instruction": {"Gardée"}, "project": {project}})
		if res.StatusCode != http.StatusUnprocessableEntity {
			t.Errorf("creating a task in the project %q = %d, want 422", project, res.StatusCode)
		}
		assertContains(t, "creating a task in the project "+project, body,
			"Choisissez un projet de cet espace.", `value="Gardé"`, ">Gardée</textarea>", `<option value="" selected>Aucun projet</option>`)
		assertOmits(t, "creating a task in the project "+project, body, "Secret")
		if !regexp.MustCompile(`id="project"[^>]*autofocus`).MatchString(body) {
			t.Errorf("creating a task in the project %q does not focus the project", project)
		}

		res, body = b.submit(task+"/edit", url.Values{"title": {"Volée"}, "status": {"canceled"}, "project": {project}})
		if res.StatusCode != http.StatusUnprocessableEntity {
			t.Errorf("moving a task to the project %q = %d, want 422", project, res.StatusCode)
		}
		assertContains(t, "moving a task to the project "+project, body, "Choisissez un projet de cet espace.", `value="Volée"`, `value="canceled" checked`)
	}

	// A project that vanishes between the check and the write is still refused as a form error.
	exec(t, dsn, `CREATE FUNCTION steal() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN NEW.project_id := '`+projectID(foreign)+`'; RETURN NEW; END $$`)
	exec(t, dsn, "CREATE TRIGGER steal BEFORE INSERT OR UPDATE ON task FOR EACH ROW EXECUTE FUNCTION steal()")
	if res, body := b.submit(kocoa+"/tasks", url.Values{"title": {"Course"}, "project": {projectID(own)}}); res.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, "Choisissez un projet de cet espace.") {
		t.Errorf("creating a task that loses the race on its project = %d, want 422", res.StatusCode)
	}
	if res, _ := b.submit(task+"/edit", url.Values{"title": {"Course"}, "status": {"ready"}, "context": {"Contexte"}, "instruction": {"Consigne"}, "expected_result": {"Résultat"}, "project": {projectID(own)}}); res.StatusCode != http.StatusUnprocessableEntity {
		t.Errorf("editing a task that loses the race on its project = %d, want 422", res.StatusCode)
	}
	exec(t, dsn, "DROP TRIGGER steal ON task")

	exec(t, dsn, "DO $$ BEGIN IF (SELECT count(*) FROM task) <> 1 OR EXISTS (SELECT 1 FROM task WHERE title <> 'Synthèse' OR status <> 'draft' OR project_id IS NULL) THEN RAISE 'a refused project changed the tasks'; END IF; END $$")
}

func TestUnknownAndForeignProjectsAreNotFound(t *testing.T) {
	b, dsn := signedInBrowser(t)
	kocoa := createWorkspace(t, b, "Kocoa", "company")
	other := createWorkspace(t, b, "Autre", "client")
	secret := createProject(t, b, kocoa, "Secret")
	id := projectID(secret)

	for _, path := range []string{other + "/projects/" + id, kocoa + "/projects/" + unknownID, kocoa + "/projects/nope", kocoa + "/projects/%27%3B"} {
		res, body := b.get(path)
		if res.StatusCode != http.StatusNotFound {
			t.Errorf("GET %s = %d, want 404", path, res.StatusCode)
		}
		assertOmits(t, path, body, "Secret")
	}
	for _, path := range []string{"/workspaces/nope/projects/new", "/workspaces/" + unknownID + "/projects/new", "/workspaces/" + unknownID + "/projects/" + id} {
		res, _ := b.get(path)
		if res.StatusCode != http.StatusSeeOther || res.Header.Get(fiber.HeaderLocation) != "/" {
			t.Errorf("GET %s = %d to %q, want 303 to /", path, res.StatusCode, res.Header.Get(fiber.HeaderLocation))
		}
	}
	for _, path := range []string{"/workspaces/nope/projects", "/workspaces/" + unknownID + "/projects", secret + "/edit"} {
		if res, _ := b.submit(path, url.Values{"name": {"Volé"}}); res.StatusCode != http.StatusNotFound {
			t.Errorf("POST %s = %d, want 404", path, res.StatusCode)
		}
	}
	exec(t, dsn, "DO $$ BEGIN IF (SELECT count(*) FROM project) <> 1 OR EXISTS (SELECT 1 FROM project WHERE name <> 'Secret') THEN RAISE 'a foreign post changed the projects'; END IF; END $$")

	// Another workspace's project is not offered, nor preselected.
	res, body := b.get(other + "/tasks/new?project=" + id)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("GET a task creation page naming a foreign project = %d, want 200", res.StatusCode)
	}
	assertContains(t, "a task creation page naming a foreign project", body, `<option value="" selected>Aucun projet</option>`, `aria-label="Retour à Autre"`)
	assertOmits(t, "a task creation page naming a foreign project", body, "Secret", id)
	_, body = b.get(other)
	assertOmits(t, "another workspace", body, "Secret", id)
}

// assertTaskRow checks a workspace row holds the title, the project cell and the status, and nothing else.
// A row without a project keeps a blank cell and says so in its class, for the mobile layout.
func assertTaskRow(t *testing.T, page, body, href, title, project, status string) {
	t.Helper()
	class := `class="trow( off)?"`
	if project == "" {
		class = `class="trow( off)? nopj"`
	}
	row := class + ` href="` + regexp.QuoteMeta(href) + `"><span class="tx"><span class="nm">` + regexp.QuoteMeta(title) + `</span></span>\s*` +
		`<span class="pj">` + regexp.QuoteMeta(project) + `</span>\s*<span class="ty">` + regexp.QuoteMeta(status) + `</span>\s*<span class="go">`
	if !regexp.MustCompile(row).MatchString(body) {
		t.Errorf("%s: the row of %s does not show %q, %q and %q alone", page, href, title, project, status)
	}
}
