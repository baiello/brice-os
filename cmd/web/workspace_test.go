package main

import (
	"context"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v3"
)

const unknownID = "00000000-0000-4000-8000-000000000000"

// submit posts a form the signed-in page would send, CSRF token included.
func (b *browser) submit(target string, form url.Values) (*http.Response, string) {
	b.t.Helper()

	form.Set(csrfField, b.cookies["__Host-csrf"])

	return b.post(target, form)
}

func signedInBrowser(t *testing.T) (*browser, string) {
	t.Helper()

	db, dsn := signedUpDB(t)
	b := newBrowser(t, newTestApp(t, db))
	if res, _ := b.signIn(testEmail, testPassword); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("signing in = %d, want 303", res.StatusCode)
	}

	return b, dsn
}

// createWorkspace goes through the form and returns the new workspace's path.
func createWorkspace(t *testing.T, b *browser, name, kind string) string {
	t.Helper()

	before := directoryLinks(t, b)
	res, _ := b.submit("/workspaces", url.Values{"name": {name}, "type": {kind}})
	if location := res.Header.Get(fiber.HeaderLocation); res.StatusCode != http.StatusSeeOther || location != "/" {
		t.Fatalf("creating %q = %d to %q, want 303 to /", name, res.StatusCode, location)
	}

	var added []string
	for link := range directoryLinks(t, b) {
		if !before[link] {
			added = append(added, link)
		}
	}
	if len(added) != 1 {
		t.Fatalf("creating %q added %d directory links, want 1", name, len(added))
	}

	return added[0]
}

var directoryLink = regexp.MustCompile(`class="srow" href="(/workspaces/[0-9a-f-]{36})"`)

// directoryLinks lists the workspace paths the directory links to.
func directoryLinks(t *testing.T, b *browser) map[string]bool {
	t.Helper()

	res, body := b.get("/")
	if res.StatusCode != http.StatusOK {
		t.Fatalf("GET / = %d, want 200", res.StatusCode)
	}
	links := map[string]bool{}
	for _, m := range directoryLink.FindAllStringSubmatch(body, -1) {
		links[m[1]] = true
	}

	return links
}

func assertContains(t *testing.T, page, body string, wants ...string) {
	t.Helper()

	for _, want := range wants {
		if !strings.Contains(body, want) {
			t.Errorf("%s is missing %q", page, want)
		}
	}
}

func assertOmits(t *testing.T, page, body string, unwanted ...string) {
	t.Helper()

	for _, s := range unwanted {
		if strings.Contains(body, s) {
			t.Errorf("%s contains %q", page, s)
		}
	}
}

func TestWorkspacePagesRequireASession(t *testing.T) {
	db, dsn := signedUpDB(t)
	b := newBrowser(t, newTestApp(t, db))

	for _, path := range []string{"/", "/workspaces/new", "/workspaces/" + unknownID, "/workspaces/" + unknownID + "/rename", "/workspaces/nope"} {
		res, body := b.get(path)
		if res.StatusCode != http.StatusSeeOther || res.Header.Get(fiber.HeaderLocation) != "/login" {
			t.Errorf("GET %s signed out = %d to %q, want 303 to /login", path, res.StatusCode, res.Header.Get(fiber.HeaderLocation))
		}
		assertOmits(t, path, body, ">Espaces</span>")
	}

	// A visitor holding a CSRF token but no session still gets nowhere.
	b.get("/login")
	for _, path := range []string{"/workspaces", "/workspaces/" + unknownID + "/rename"} {
		res, _ := b.submit(path, url.Values{"name": {"Intrus"}, "type": {"client"}})
		if res.StatusCode != http.StatusSeeOther || res.Header.Get(fiber.HeaderLocation) != "/login" {
			t.Errorf("POST %s signed out = %d, want 303 to /login", path, res.StatusCode)
		}
	}
	exec(t, dsn, "DO $$ BEGIN IF EXISTS (SELECT 1 FROM workspace) THEN RAISE 'a signed-out post created a workspace'; END IF; END $$")
}

func TestWorkspacePostsNeedTheCSRFTokenAndThisOrigin(t *testing.T) {
	b, dsn := signedInBrowser(t)
	path := createWorkspace(t, b, "Kocoa", "company")
	csrf := b.cookies["__Host-csrf"]

	attempts := map[string]func(target string) *http.Response{
		"no token": func(target string) *http.Response {
			res, _ := b.post(target, url.Values{"name": {"Pirate"}, "type": {"client"}})
			return res
		},
		"a wrong token": func(target string) *http.Response {
			res, _ := b.post(target, url.Values{csrfField: {strings.Repeat("B", 43)}, "name": {"Pirate"}, "type": {"client"}})
			return res
		},
		"another origin": func(target string) *http.Response {
			res, _ := b.postFrom("https://evil.example", target, url.Values{csrfField: {csrf}, "name": {"Pirate"}, "type": {"client"}})
			return res
		},
		"no origin": func(target string) *http.Response {
			res, _ := b.postFrom("", target, url.Values{csrfField: {csrf}, "name": {"Pirate"}, "type": {"client"}})
			return res
		},
	}
	for name, attempt := range attempts {
		for _, target := range []string{"/workspaces", path + "/rename"} {
			if res := attempt(target); res.StatusCode != http.StatusForbidden {
				t.Errorf("POST %s with %s = %d, want 403", target, name, res.StatusCode)
			}
		}
	}
	exec(t, dsn, "DO $$ BEGIN IF (SELECT count(*) FROM workspace) <> 1 OR EXISTS (SELECT 1 FROM workspace WHERE name <> 'Kocoa') THEN RAISE 'a refused post changed the workspaces'; END IF; END $$")
}

func TestWorkspaceLifecycle(t *testing.T) {
	b, dsn := signedInBrowser(t)

	res, body := b.get("/")
	if res.StatusCode != http.StatusOK {
		t.Fatalf("GET / = %d, want 200", res.StatusCode)
	}
	assertContains(t, "the empty directory", body,
		`<html lang="fr">`, "<title>Espaces &middot; Brice OS</title>", "<h1>Espaces</h1>", "Aucun espace pour l'instant",
		`href="/workspaces/new"`, "Nouvel espace", ">Espaces</span>", testEmail, `action="/logout"`,
		`href="/static/favicon.svg"`, `class="nav on" href="/" aria-current="page"`)
	assertOmits(t, "the directory", body, "Démo", "<dialog", "Personnel", `class="mark"`, `class="brand"`, `id="scope"`, "Tous les espaces")

	res, body = b.get("/workspaces/new")
	if res.StatusCode != http.StatusOK {
		t.Fatalf("GET /workspaces/new = %d, want 200", res.StatusCode)
	}
	assertContains(t, "the creation page", body,
		`<form method="post" action="/workspaces"`, `name="_csrf" value="`+b.cookies["__Host-csrf"]+`"`,
		"Créer un espace", `name="name"`,
		`value="personal"`, `value="company"`, `value="client"`, ">Créer</button>", `href="/">Annuler</a>`, ">Espaces</span>")
	assertOmits(t, "the creation page", body, "checked", "Créer et ouvrir", "<dialog", `maxlength="80"`)
	if strings.Index(body, `name="type"`) > strings.Index(body, `name="name"`) {
		t.Fatal("the creation page asks for the name before the type")
	}

	kocoa := createWorkspace(t, b, "  Kocoa  ", "company")
	valeur := createWorkspace(t, b, "VALEUR & CONFORMITÉ", "client")

	// A second process, the same database.
	b.app = newTestApp(t, openDB(t, dsn))

	res, body = b.get(valeur)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("GET %s = %d, want 200", valeur, res.StatusCode)
	}
	assertContains(t, "the workspace", body,
		">VALEUR &amp; CONFORMITÉ</h1>", "Client", `href="`+valeur+`/rename"`, "Renommer", "Cet espace est vide",
		`class="nav" href="/"`, ">Espaces</span>")
	assertOmits(t, "the workspace", body, `href="`+kocoa+`"`, `aria-current`, `id="scope"`)

	res, body = b.get("/")
	if res.StatusCode != http.StatusOK {
		t.Fatalf("GET / = %d, want 200", res.StatusCode)
	}
	assertContains(t, "the directory", body, `href="`+kocoa+`"`, `href="`+valeur+`"`, "Entreprise")

	res, body = b.get(kocoa + "/rename")
	if res.StatusCode != http.StatusOK {
		t.Fatalf("GET the rename page = %d, want 200", res.StatusCode)
	}
	assertContains(t, "the rename page", body,
		`<form method="post" action="`+kocoa+`/rename"`, `value="Kocoa"`, ">Enregistrer</button>", `href="`+kocoa+`">Annuler</a>`)
	assertContains(t, "the rename page", body, ">Espaces</span>")
	assertOmits(t, "the rename page", body, `name="type"`, `maxlength="80"`)

	res, _ = b.submit(kocoa+"/rename", url.Values{"name": {" Kocoa SAS "}})
	if res.StatusCode != http.StatusSeeOther || res.Header.Get(fiber.HeaderLocation) != kocoa {
		t.Fatalf("renaming = %d to %q, want 303 to %s", res.StatusCode, res.Header.Get(fiber.HeaderLocation), kocoa)
	}
	_, body = b.get(kocoa)
	assertContains(t, "the renamed workspace", body, ">Kocoa SAS</h1>", "Entreprise")
}

func TestCreatingFromAWorkspaceReturnsToIt(t *testing.T) {
	b, _ := signedInBrowser(t)
	kocoa := createWorkspace(t, b, "Kocoa", "company")
	from := strings.TrimPrefix(kocoa, "/workspaces/")

	_, body := b.get("/workspaces/new?from=" + from)
	assertContains(t, "the creation page opened from a workspace", body,
		`href="`+kocoa+`">Annuler</a>`, `name="from" value="`+from+`"`, `aria-label="Retour à Kocoa"`, ">Espaces</span>")

	res, body := b.submit("/workspaces", url.Values{"name": {""}, "type": {"client"}, "from": {from}})
	if res.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("an invalid creation = %d, want 422", res.StatusCode)
	}
	assertContains(t, "the refused creation", body, `href="`+kocoa+`">Annuler</a>`, `name="from" value="`+from+`"`)

	for _, bogus := range []string{"nope", unknownID, `"><script>`} {
		_, body = b.get("/workspaces/new?from=" + url.QueryEscape(bogus))
		assertContains(t, "the creation page with an unknown origin", body, `href="/">Annuler</a>`, `aria-label="Retour à Espaces"`)
		assertOmits(t, "the creation page with an unknown origin", body, `name="from"`, "<script>")
	}
}

func TestWorkspaceFormsRefuseInvalidInput(t *testing.T) {
	b, dsn := signedInBrowser(t)

	cases := []struct {
		name  string
		form  url.Values
		wants []string
	}{
		{"no name", url.Values{"name": {"   "}, "type": {"client"}}, []string{"Indiquez un nom.", `aria-invalid="true"`, `value="client" checked`}},
		{"no type", url.Values{"name": {"Kocoa"}}, []string{"Choisissez un type.", `value="Kocoa"`}},
		{"an unknown type", url.Values{"name": {"Kocoa"}, "type": {"team"}}, []string{"Choisissez un type."}},
		{"a long name", url.Values{"name": {strings.Repeat("é", 81)}, "type": {"client"}}, []string{"80 caractères maximum."}},
		{"a control character", url.Values{"name": {"Kocoa\tSAS"}, "type": {"client"}}, []string{"Nom invalide."}},
	}
	for _, tc := range cases {
		res, body := b.submit("/workspaces", tc.form)
		if res.StatusCode != http.StatusUnprocessableEntity {
			t.Errorf("creating with %s = %d, want 422", tc.name, res.StatusCode)
		}
		assertContains(t, "creating with "+tc.name, body, tc.wants...)
	}
	exec(t, dsn, "DO $$ BEGIN IF EXISTS (SELECT 1 FROM workspace) THEN RAISE 'a refused form created a workspace'; END IF; END $$")

	kocoa := createWorkspace(t, b, "Kocoa", "company")
	res, body := b.submit(kocoa+"/rename", url.Values{"name": {""}})
	if res.StatusCode != http.StatusUnprocessableEntity {
		t.Errorf("renaming to nothing = %d, want 422", res.StatusCode)
	}
	assertContains(t, "the refused rename", body, "Indiquez un nom.", `aria-invalid="true"`)

	_, body = b.get(kocoa)
	assertContains(t, "the workspace after a refused rename", body, ">Kocoa</h1>")
}

func TestUnknownWorkspacesLeadBackToTheDirectory(t *testing.T) {
	b, _ := signedInBrowser(t)

	for _, path := range []string{"/workspaces/nope", "/workspaces/" + unknownID, "/workspaces/" + unknownID + "/rename", "/workspaces/1/rename", "/workspaces/%27%3B"} {
		res, _ := b.get(path)
		if res.StatusCode != http.StatusSeeOther || res.Header.Get(fiber.HeaderLocation) != "/" {
			t.Errorf("GET %s = %d to %q, want 303 to /", path, res.StatusCode, res.Header.Get(fiber.HeaderLocation))
		}
	}

	for _, path := range []string{"/workspaces/nope/rename", "/workspaces/" + unknownID + "/rename"} {
		for _, name := range []string{"Kocoa", ""} {
			if res, _ := b.submit(path, url.Values{"name": {name}}); res.StatusCode != http.StatusNotFound {
				t.Errorf("POST %s with the name %q = %d, want 404", path, name, res.StatusCode)
			}
		}
	}
}

func TestWorkspaceNamesAreEscapedEverywhere(t *testing.T) {
	b, _ := signedInBrowser(t)

	const attack = `<script>alert("x")</script>&'`
	path := createWorkspace(t, b, attack, "personal")

	const escaped = "&lt;script&gt;alert(&#34;x&#34;)&lt;/script&gt;&amp;&#39;"
	for _, page := range []string{"/", path, path + "/rename", "/workspaces/new?from=" + strings.TrimPrefix(path, "/workspaces/")} {
		_, body := b.get(page)
		assertOmits(t, page, body, "<script>", `alert("x")`)
		assertContains(t, page, body, escaped)
	}
}

func TestTheShellAssetsAreServed(t *testing.T) {
	app := newApp(nil, prodConfig)

	for path, contentType := range map[string]string{
		"/static/shell.css":   "text/css",
		"/static/shell.js":    "text/javascript",
		"/static/favicon.svg": "image/svg+xml",
	} {
		req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, testOrigin+path, nil)
		res, err := app.Test(req)
		if err != nil {
			t.Fatalf("GET %s: %v", path, err)
		}
		res.Body.Close()
		if res.StatusCode != http.StatusOK || !strings.HasPrefix(res.Header.Get(fiber.HeaderContentType), contentType) {
			t.Errorf("GET %s = %d %q, want 200 %s", path, res.StatusCode, res.Header.Get(fiber.HeaderContentType), contentType)
		}
	}
}
