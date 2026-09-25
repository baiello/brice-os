package main

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v3"
	"github.com/valyala/fasthttp"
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

	for _, path := range []string{"/", "/workspaces/new", "/workspaces/" + unknownID, "/workspaces/" + unknownID + "/edit", "/workspaces/nope"} {
		res, body := b.get(path)
		if res.StatusCode != http.StatusSeeOther || res.Header.Get(fiber.HeaderLocation) != "/login" {
			t.Errorf("GET %s signed out = %d to %q, want 303 to /login", path, res.StatusCode, res.Header.Get(fiber.HeaderLocation))
		}
		assertOmits(t, path, body, ">Espaces</span>")
	}

	// A visitor holding a CSRF token but no session still gets nowhere.
	b.get("/login")
	for _, path := range []string{"/workspaces", "/workspaces/" + unknownID + "/edit"} {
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
			res, _ := b.post(target, pirate(url.Values{}))
			return res
		},
		"a wrong token": func(target string) *http.Response {
			res, _ := b.post(target, pirate(url.Values{csrfField: {strings.Repeat("B", 43)}}))
			return res
		},
		"another origin": func(target string) *http.Response {
			res, _ := b.postFrom("https://evil.example", target, pirate(url.Values{csrfField: {csrf}}))
			return res
		},
		"no origin": func(target string) *http.Response {
			res, _ := b.postFrom("", target, pirate(url.Values{csrfField: {csrf}}))
			return res
		},
	}
	for name, attempt := range attempts {
		for _, target := range []string{"/workspaces", path + "/edit"} {
			if res := attempt(target); res.StatusCode != http.StatusForbidden {
				t.Errorf("POST %s with %s = %d, want 403", target, name, res.StatusCode)
			}
		}
	}
	exec(t, dsn, "DO $$ BEGIN IF (SELECT count(*) FROM workspace) <> 1 OR EXISTS (SELECT 1 FROM workspace WHERE name <> 'Kocoa' OR description <> '' OR user_role_context <> '') THEN RAISE 'a refused post changed the workspaces'; END IF; END $$")
}

// pirate fills a form with every field a forged post could try to change.
func pirate(form url.Values) url.Values {
	for field, value := range map[string]string{"name": "Pirate", "type": "client", "description": "Pirate", "user_role_context": "Pirate"} {
		form.Set(field, value)
	}

	return form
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
		`value="personal"`, `value="company"`, `value="client"`, ">Créer</button>", `href="/">Annuler</a>`, ">Espaces</span>",
		"Description de l’espace", "Mon rôle dans cet espace", "Facultatif · 2 000 caractères max.")
	assertOmits(t, "the creation page", body, "checked", "Créer et ouvrir", "<dialog", `maxlength`, `class="fr row`)
	order := []string{`name="type"`, `name="name"`, `name="description"`, `name="user_role_context"`, ">Créer</button>"}
	for i := 1; i < len(order); i++ {
		if before, after := strings.Index(body, order[i-1]), strings.Index(body, order[i]); before < 0 || after < before {
			t.Fatalf("the creation page does not ask for %s before %s", order[i-1], order[i])
		}
	}
	if n := strings.Count(body, "autofocus"); n != 1 || !regexp.MustCompile(`value="personal"[^>]*autofocus`).MatchString(body) {
		t.Errorf("the creation page has %d autofocus, want only on the first type", n)
	}

	kocoa := createWorkspace(t, b, "  Kocoa  ", "company")
	valeur := createWorkspace(t, b, "VALEUR & CONFORMITÉ", "client")

	res, _ = b.submit("/workspaces", url.Values{"name": {"Contexte"}, "type": {"personal"},
		"description": {" Mes\r\nprojets "}, "user_role_context": {"\tMoi\n"}})
	if res.StatusCode != http.StatusSeeOther || res.Header.Get(fiber.HeaderLocation) != "/" {
		t.Fatalf("creating with context = %d to %q, want 303 to /", res.StatusCode, res.Header.Get(fiber.HeaderLocation))
	}
	exec(t, dsn, `DO $$ BEGIN IF NOT EXISTS (SELECT 1 FROM workspace WHERE name = 'Contexte' AND type = 'personal' AND description = E'Mes\nprojets' AND user_role_context = 'Moi') THEN RAISE 'the context was not stored at creation'; END IF; END $$`)
	exec(t, dsn, "DO $$ BEGIN IF EXISTS (SELECT 1 FROM workspace WHERE name <> 'Contexte' AND (description <> '' OR user_role_context <> '')) THEN RAISE 'a creation without context stored some'; END IF; END $$")

	// A second process, the same database.
	b.app = newTestApp(t, openDB(t, dsn))

	res, body = b.get(valeur)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("GET %s = %d, want 200", valeur, res.StatusCode)
	}
	assertContains(t, "the workspace", body,
		">VALEUR &amp; CONFORMITÉ</h1>", "Client", `href="`+valeur+`/edit"`, `aria-label="Modifier l'espace"`, ">Modifier</span>",
		`class="nav" href="/"`, ">Espaces</span>")
	assertOmits(t, "the workspace", body, `href="`+kocoa+`"`, `aria-current`, `id="scope"`, "Renommer", "Cet espace est vide", `class="context"`)

	res, body = b.get("/")
	if res.StatusCode != http.StatusOK {
		t.Fatalf("GET / = %d, want 200", res.StatusCode)
	}
	assertContains(t, "the directory", body, `href="`+kocoa+`"`, `href="`+valeur+`"`, "Entreprise")
	if contexte, k, v := strings.Index(body, ">Contexte</span>"), strings.Index(body, `href="`+kocoa+`"`), strings.Index(body, `href="`+valeur+`"`); contexte < 0 || k < contexte || v < k {
		t.Error("the directory does not list personal, then company, then client")
	}
	assertOmits(t, "the directory", body, "Mes\nprojets")

	res, body = b.get(kocoa + "/edit")
	if res.StatusCode != http.StatusOK {
		t.Fatalf("GET the edit page = %d, want 200", res.StatusCode)
	}
	assertContains(t, "the edit page", body,
		`<form method="post" action="`+kocoa+`/edit"`, "Modifier l’espace", `value="Kocoa"`,
		`name="description"`, `name="user_role_context"`, "Description de l’espace", "Mon rôle dans cet espace",
		">Enregistrer</button>", `href="`+kocoa+`">Annuler</a>`, ">Espaces</span>")
	assertOmits(t, "the edit page", body, `name="type"`, "maxlength")
	if strings.Index(body, ">Enregistrer</button>") > strings.Index(body, ">Annuler</a>") {
		t.Error("the edit page puts Annuler before Enregistrer")
	}

	res, _ = b.submit(kocoa+"/edit", url.Values{"name": {" Kocoa SAS "}, "description": {" Studio\r\nde conseil "}, "user_role_context": {"  "}})
	if res.StatusCode != http.StatusSeeOther || res.Header.Get(fiber.HeaderLocation) != kocoa {
		t.Fatalf("editing = %d to %q, want 303 to %s", res.StatusCode, res.Header.Get(fiber.HeaderLocation), kocoa)
	}
	_, body = b.get(kocoa)
	assertContains(t, "the edited workspace", body, ">Kocoa SAS</h1>", "Entreprise",
		"Description de l’espace</h2><p>Studio\nde conseil</p>")
	assertOmits(t, "the edited workspace", body, "Mon rôle dans cet espace")

	_, body = b.get(kocoa + "/edit")
	assertContains(t, "the edit page after an edit", body, `value="Kocoa SAS"`, ">Studio\nde conseil</textarea>")

	_, body = b.get("/")
	assertOmits(t, "the directory", body, "Studio")

	if res, _ := b.get(kocoa + "/rename"); res.StatusCode != http.StatusNotFound {
		t.Errorf("GET the old rename page = %d, want 404", res.StatusCode)
	}
	if res, _ := b.submit(kocoa+"/rename", url.Values{"name": {"Ancien"}}); res.StatusCode != http.StatusNotFound {
		t.Errorf("POST the old rename page = %d, want 404", res.StatusCode)
	}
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
		focus string
	}{
		{"no name", url.Values{"name": {"   "}, "type": {"client"}}, []string{"Indiquez un nom.", `aria-invalid="true"`, `value="client" checked`}, `id="name"`},
		{"no type", url.Values{"name": {"Kocoa"}}, []string{"Choisissez un type.", `value="Kocoa"`}, `value="personal"`},
		{"an unknown type", url.Values{"name": {"Kocoa"}, "type": {"team"}}, []string{"Choisissez un type."}, `value="personal"`},
		{"a long name", url.Values{"name": {strings.Repeat("é", 81)}, "type": {"client"}}, []string{"80 caractères maximum."}, `id="name"`},
		{"a control character", url.Values{"name": {"Kocoa\tSAS"}, "type": {"client"}}, []string{"Nom invalide."}, `id="name"`},
		{"no type and a long description", url.Values{"name": {"Kocoa"}, "description": {strings.Repeat("é", 2001)}, "user_role_context": {"Gardé"}},
			[]string{"Choisissez un type.", "2000 caractères maximum.", `value="Kocoa"`, ">Gardé</textarea>"}, `value="personal"`},
		{"no name and a bad role", url.Values{"name": {""}, "type": {"company"}, "description": {"Gardée"}, "user_role_context": {"a\x1bb"}},
			[]string{"Indiquez un nom.", "Texte invalide.", `value="company" checked`, ">Gardée</textarea>"}, `id="name"`},
		{"a long description", url.Values{"name": {"Kocoa"}, "type": {"client"}, "description": {strings.Repeat("😀", 2001)}, "user_role_context": {"Gardé"}},
			[]string{"2000 caractères maximum.", `value="Kocoa"`, `value="client" checked`, ">" + strings.Repeat("😀", 2001) + "</textarea>", ">Gardé</textarea>"}, `id="description"`},
		{"a control character in the role", url.Values{"name": {"Kocoa"}, "type": {"client"}, "description": {"Gardée"}, "user_role_context": {"a\x1bb"}},
			[]string{"Texte invalide.", `value="Kocoa"`, ">Gardée</textarea>", `aria-describedby="user_role_context-hint user_role_context-err"`}, `id="user_role_context"`},
	}
	for _, tc := range cases {
		res, body := b.submit("/workspaces", tc.form)
		if res.StatusCode != http.StatusUnprocessableEntity {
			t.Errorf("creating with %s = %d, want 422", tc.name, res.StatusCode)
		}
		assertContains(t, "creating with "+tc.name, body, tc.wants...)
		if n := strings.Count(body, "autofocus"); n != 1 || !regexp.MustCompile(regexp.QuoteMeta(tc.focus)+`[^>]*autofocus`).MatchString(body) {
			t.Errorf("creating with %s: %d autofocus, want only on %s", tc.name, n, tc.focus)
		}
	}
	exec(t, dsn, "DO $$ BEGIN IF EXISTS (SELECT 1 FROM workspace) THEN RAISE 'a refused form created a workspace'; END IF; END $$")

	kocoa := createWorkspace(t, b, "Kocoa", "company")
	edits := []struct {
		name  string
		form  url.Values
		wants []string
		focus string
	}{
		{"no name", url.Values{"name": {""}, "description": {"Gardée"}, "user_role_context": {"Gardé"}},
			[]string{"Indiquez un nom.", ">Gardée</textarea>", ">Gardé</textarea>"}, "name"},
		{"a long description", url.Values{"name": {"Nouveau"}, "description": {strings.Repeat("é", 2001)}, "user_role_context": {"Gardé"}},
			[]string{"2000 caractères maximum.", `value="Nouveau"`, ">Gardé</textarea>"}, "description"},
		{"a control character in the role", url.Values{"name": {"Nouveau"}, "description": {"Gardée"}, "user_role_context": {"a\x1bb"}},
			[]string{"Texte invalide.", `value="Nouveau"`, ">Gardée</textarea>"}, "user_role_context"},
	}
	for _, tc := range edits {
		res, body := b.submit(kocoa+"/edit", tc.form)
		if res.StatusCode != http.StatusUnprocessableEntity {
			t.Errorf("editing with %s = %d, want 422", tc.name, res.StatusCode)
		}
		assertContains(t, "editing with "+tc.name, body, tc.wants...)
		assertContains(t, "editing with "+tc.name, body, `aria-invalid="true"`, `aria-label="Retour à Kocoa"`)
		if n := strings.Count(body, "autofocus"); n != 1 || !regexp.MustCompile(`id="`+tc.focus+`"[^>]*autofocus`).MatchString(body) {
			t.Errorf("editing with %s: %d autofocus, want only on %s", tc.name, n, tc.focus)
		}
	}

	_, body := b.get(kocoa)
	assertContains(t, "the workspace after refused edits", body, ">Kocoa</h1>")
	exec(t, dsn, "DO $$ BEGIN IF EXISTS (SELECT 1 FROM workspace WHERE name <> 'Kocoa' OR description <> '' OR user_role_context <> '') THEN RAISE 'a refused edit changed the workspace'; END IF; END $$")
}

func TestUnknownWorkspacesLeadBackToTheDirectory(t *testing.T) {
	b, _ := signedInBrowser(t)

	for _, path := range []string{"/workspaces/nope", "/workspaces/" + unknownID, "/workspaces/" + unknownID + "/edit", "/workspaces/1/edit", "/workspaces/%27%3B"} {
		res, _ := b.get(path)
		if res.StatusCode != http.StatusSeeOther || res.Header.Get(fiber.HeaderLocation) != "/" {
			t.Errorf("GET %s = %d to %q, want 303 to /", path, res.StatusCode, res.Header.Get(fiber.HeaderLocation))
		}
	}

	for _, path := range []string{"/workspaces/nope/edit", "/workspaces/" + unknownID + "/edit"} {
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
	for _, page := range []string{"/", path, path + "/edit", "/workspaces/new?from=" + strings.TrimPrefix(path, "/workspaces/")} {
		_, body := b.get(page)
		assertOmits(t, page, body, "<script>", `alert("x")`)
		assertContains(t, page, body, escaped)
	}

	res, _ := b.submit(path+"/edit", url.Values{"name": {attack}, "description": {attack}, "user_role_context": {attack}})
	if res.StatusCode != http.StatusSeeOther {
		t.Fatalf("editing with markup = %d, want 303", res.StatusCode)
	}
	for _, page := range []string{path, path + "/edit"} {
		_, body := b.get(page)
		assertOmits(t, page, body, "<script>", `alert("x")`)
		if n := strings.Count(body, escaped); n < 3 {
			t.Errorf("%s shows the escaped markup %d times, want at least 3", page, n)
		}
	}
	res, body := b.submit(path+"/edit", url.Values{"name": {""}, "description": {attack}, "user_role_context": {attack}})
	if res.StatusCode != http.StatusUnprocessableEntity || strings.Contains(body, "<script>") || strings.Count(body, escaped) < 2 {
		t.Errorf("a refused edit with markup = %d, echoing it unescaped or not at all", res.StatusCode)
	}
}

func TestTheShellAssetsAreServed(t *testing.T) {
	app := newApp(nil, prodConfig)

	for path, contentType := range map[string]string{
		"/static/shell.css":   "text/css",
		"/static/theme.css":   "text/css",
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

// wire is one real keep-alive connection to the app, for what app.Test cannot
// send: chunked bodies, and several requests over the same connection.
type wire struct {
	t      *testing.T
	b      *browser
	conn   net.Conn
	reader *bufio.Reader
}

func dial(t *testing.T, b *browser) *wire {
	t.Helper()

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go b.app.Listener(ln, fiber.ListenConfig{DisableStartupMessage: true}) //nolint:errcheck // Shutdown ends it.
	t.Cleanup(func() { b.app.Shutdown() })                                 //nolint:errcheck // Nothing is left to report.

	conn, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })

	return &wire{t: t, b: b, conn: conn, reader: bufio.NewReader(conn)}
}

// post sends a signed-in form and returns the status, or 0 when the server
// closed the connection instead of answering.
func (w *wire) post(target string, form url.Values, chunked bool) int {
	w.t.Helper()

	form.Set(csrfField, w.b.cookies["__Host-csrf"])
	body := form.Encode()
	var cookies []string
	for name, value := range w.b.cookies {
		cookies = append(cookies, name+"="+value)
	}

	var req strings.Builder
	fmt.Fprintf(&req, "POST %s HTTP/1.1\r\nHost: brice.example\r\nOrigin: %s\r\nCookie: %s\r\nContent-Type: %s\r\n",
		target, testOrigin, strings.Join(cookies, "; "), fiber.MIMEApplicationForm)
	if chunked {
		req.WriteString("Transfer-Encoding: chunked\r\n\r\n")
		for rest := body; rest != ""; {
			n := min(1000, len(rest))
			fmt.Fprintf(&req, "%x\r\n%s\r\n", n, rest[:n])
			rest = rest[n:]
		}
		req.WriteString("0\r\n\r\n")
	} else {
		fmt.Fprintf(&req, "Content-Length: %d\r\n\r\n%s", len(body), body)
	}

	if _, err := io.WriteString(w.conn, req.String()); err != nil {
		return 0
	}
	res, err := http.ReadResponse(w.reader, nil)
	if err != nil {
		return 0
	}
	defer res.Body.Close()
	io.Copy(io.Discard, res.Body) //nolint:errcheck // Only the status matters.

	return res.StatusCode
}

// Two texts of 2000 emojis are about 48 KB once URL-encoded: the create and
// edit routes alone read up to 64 KiB, and every other route keeps 4 KiB.
func TestOnlyTheWorkspaceFormsReadLargeBodies(t *testing.T) {
	b, dsn := signedInBrowser(t)
	path := createWorkspace(t, b, "Kocoa", "company")
	full := strings.Repeat("😀", 2000)
	edit := func() url.Values {
		return url.Values{"name": {"Kocoa"}, "description": {full}, "user_role_context": {full}}
	}
	create := func(name string) url.Values {
		return url.Values{"name": {name}, "type": {"client"}, "description": {full}, "user_role_context": {full}}
	}
	signIn := func() url.Values {
		return url.Values{"email": {testEmail}, "password": {strings.Repeat("a", maxBodyBytes)}}
	}
	huge := strings.Repeat("a", 64<<10)

	w := dial(t, b)
	if got := w.post("/workspaces", url.Values{"name": {"Petit"}, "type": {"client"}}, false); got != http.StatusSeeOther {
		t.Fatalf("a small creation = %d, want 303", got)
	}
	if got := w.post(path+"/edit", edit(), false); got != http.StatusSeeOther {
		t.Fatalf("an edit with two full texts after a small post = %d, want 303", got)
	}
	if got := w.post("/workspaces", create("Plein"), false); got != http.StatusSeeOther {
		t.Fatalf("a creation with two full texts after a large edit = %d, want 303", got)
	}
	exec(t, dsn, "DO $$ BEGIN IF (SELECT count(*) FROM workspace WHERE description = repeat('😀', 2000) AND user_role_context = repeat('😀', 2000)) <> 2 OR NOT EXISTS (SELECT 1 FROM workspace WHERE name = 'Plein' AND type = 'client' AND description = repeat('😀', 2000)) THEN RAISE 'the full texts were not stored exactly'; END IF; END $$")
	if got := w.post("/login", signIn(), false); got != http.StatusRequestEntityTooLarge && got != 0 {
		t.Errorf("a sign-in over 4 KiB after a large creation on the same connection = %d, want 413", got)
	}

	if got := dial(t, b).post(path+"/edit", edit(), true); got != http.StatusSeeOther {
		t.Errorf("a chunked edit with two full texts = %d, want 303", got)
	}
	if got := dial(t, b).post("/workspaces", create("Découpé"), true); got != http.StatusSeeOther {
		t.Errorf("a chunked creation with two full texts = %d, want 303", got)
	}
	for name, attempt := range map[string]func(*wire) int{
		"an edit over 64 KiB": func(w *wire) int {
			return w.post(path+"/edit", url.Values{"name": {"Kocoa"}, "description": {huge}}, false)
		},
		"a chunked edit over 64 KiB": func(w *wire) int {
			return w.post(path+"/edit", url.Values{"name": {"Kocoa"}, "description": {huge}}, true)
		},
		"a creation over 64 KiB": func(w *wire) int {
			return w.post("/workspaces", url.Values{"name": {"Énorme"}, "type": {"client"}, "description": {huge}}, false)
		},
		"a chunked creation over 64 KiB": func(w *wire) int {
			return w.post("/workspaces", url.Values{"name": {"Énorme"}, "type": {"client"}, "description": {huge}}, true)
		},
		"a sign-in over 4 KiB":         func(w *wire) int { return w.post("/login", signIn(), false) },
		"a chunked sign-in over 4 KiB": func(w *wire) int { return w.post("/login", signIn(), true) },
		"a sign-out over 4 KiB": func(w *wire) int {
			return w.post("/logout", url.Values{"pad": {strings.Repeat("a", maxBodyBytes)}}, true)
		},
	} {
		if got := attempt(dial(t, b)); got != http.StatusRequestEntityTooLarge && got != 0 {
			t.Errorf("%s = %d, want 413", name, got)
		}
	}
	exec(t, dsn, "DO $$ BEGIN IF (SELECT count(*) FROM workspace) <> 4 OR EXISTS (SELECT 1 FROM workspace WHERE description LIKE 'aaa%' OR name = 'Énorme') THEN RAISE 'an oversized body changed the workspaces'; END IF; END $$")
	if res, _ := b.get("/"); res.StatusCode != http.StatusOK {
		t.Errorf("an oversized sign-out ended the session: GET / = %d", res.StatusCode)
	}
}

func TestTheLargeBodyLimitMatchesOnlyTheWorkspaceForms(t *testing.T) {
	const id = "0f8fad5b-d9cb-469f-a165-70867728950e"

	for target, want := range map[string]int{
		"/workspaces":                      maxWorkspaceBodyBytes,
		"/workspaces/":                     maxBodyBytes,
		"/workspaces?x=1":                  maxBodyBytes,
		"/workspaces/new":                  maxBodyBytes,
		"/Workspaces":                      maxBodyBytes,
		"/workspaces/../login":             maxBodyBytes,
		"https://brice.example/workspaces": maxBodyBytes,
		"/logout":                          maxBodyBytes,
		"/workspaces/" + id + "/edit":      maxWorkspaceBodyBytes,
		"/workspaces/" + strings.ToUpper(id) + "/edit":     maxBodyBytes,
		"/workspaces/" + id + "/edit/":                     maxBodyBytes,
		"/workspaces/" + id + "/edit?x=1":                  maxBodyBytes,
		"/workspaces/" + id + "/edit/../../../login":       maxBodyBytes,
		"/workspaces/nope/edit":                            maxBodyBytes,
		"/workspaces/" + id:                                maxBodyBytes,
		"/login":                                           maxBodyBytes,
		"https://brice.example/workspaces/" + id + "/edit": maxBodyBytes,
	} {
		var h fasthttp.RequestHeader
		h.SetMethod(fasthttp.MethodPost)
		h.SetRequestURI(target)
		if got := requestLimits(&h).MaxRequestBodySize; got != want {
			t.Errorf("POST %s may read %d bytes, want %d", target, got, want)
		}
	}

	for _, target := range []string{"/workspaces", "/workspaces/" + id + "/edit"} {
		var h fasthttp.RequestHeader
		h.SetMethod(fasthttp.MethodPut)
		h.SetRequestURI(target)
		if got := requestLimits(&h).MaxRequestBodySize; got != maxBodyBytes {
			t.Errorf("PUT %s may read %d bytes, want %d", target, got, maxBodyBytes)
		}
	}
}
