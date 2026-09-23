package main

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/jackc/pgx/v5"

	"github.com/baiello/brice-os/internal/store"
)

const (
	testHost   = "brice.example"
	testOrigin = "https://brice.example"
)

func openDB(t *testing.T, dsn string) *store.DB {
	t.Helper()

	db, err := store.Open(context.Background(), dsn)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(db.Close)

	return db
}

// signedUpDB is the state the application runs in: the schema applied and the
// one account created.
func signedUpDB(t *testing.T) (*store.DB, string) {
	t.Helper()

	dsn := testDSN(t)
	db := openDB(t, dsn)

	ctx := context.Background()
	if err := db.MigrateUp(ctx); err != nil {
		t.Fatalf("MigrateUp: %v", err)
	}
	if err := db.CreateAccount(ctx, testEmail, []byte(testPassword)); err != nil {
		t.Fatalf("CreateAccount: %v", err)
	}

	return db, dsn
}

// exec runs a statement against the test schema, for the states only the
// database can put the application in.
func exec(t *testing.T, dsn, statement string) {
	t.Helper()

	ctx := context.Background()
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatalf("connecting to the test schema: %v", err)
	}
	defer conn.Close(ctx)

	if _, err := conn.Exec(ctx, statement); err != nil {
		t.Fatalf("running %q: %v", statement, err)
	}
}

// browser is the client the tests sign in with: it keeps cookies the way a
// browser does, and nothing else.
type browser struct {
	t       *testing.T
	app     *fiber.App
	cookies map[string]string
}

func newBrowser(t *testing.T, app *fiber.App) *browser {
	t.Helper()

	return &browser{t: t, app: app, cookies: map[string]string{}}
}

func (b *browser) send(req *http.Request) (*http.Response, string) {
	b.t.Helper()

	for name, value := range b.cookies {
		req.AddCookie(&http.Cookie{Name: name, Value: value})
	}

	res, err := b.app.Test(req, fiber.TestConfig{Timeout: 30 * time.Second, FailOnTimeout: true})
	if err != nil {
		b.t.Fatalf("%s %s: %v", req.Method, req.URL, err)
	}
	defer res.Body.Close()

	for _, cookie := range res.Cookies() {
		if cookie.MaxAge < 0 || (!cookie.Expires.IsZero() && cookie.Expires.Before(time.Now())) {
			delete(b.cookies, cookie.Name)

			continue
		}
		b.cookies[cookie.Name] = cookie.Value
	}

	body, err := io.ReadAll(res.Body)
	if err != nil {
		b.t.Fatalf("reading the body of %s %s: %v", req.Method, req.URL, err)
	}

	return res, string(body)
}

func (b *browser) get(target string) (*http.Response, string) {
	b.t.Helper()

	return b.send(httptest.NewRequest(http.MethodGet, testOrigin+target, nil))
}

// post sends a form the way the rendered page would: same origin, and the CSRF
// token the page was served with.
func (b *browser) post(target string, form url.Values) (*http.Response, string) {
	b.t.Helper()

	return b.postFrom(testOrigin, target, form)
}

func (b *browser) postFrom(origin, target string, form url.Values) (*http.Response, string) {
	b.t.Helper()

	req := httptest.NewRequest(http.MethodPost, testOrigin+target, strings.NewReader(form.Encode()))
	req.Header.Set(fiber.HeaderContentType, fiber.MIMEApplicationForm)
	if origin != "" {
		req.Header.Set(fiber.HeaderOrigin, origin)
	}

	return b.send(req)
}

// signIn walks the pages a browser walks: read the form, send it back.
func (b *browser) signIn(email, password string) (*http.Response, string) {
	b.t.Helper()

	b.get("/login")

	return b.post("/login", url.Values{
		csrfField:  {b.cookies[csrfCookieName(prodConfig)]},
		"email":    {email},
		"password": {password},
	})
}

var prodConfig = config{}

func newTestApp(t *testing.T, db *store.DB) *fiber.App {
	t.Helper()

	return newApp(db, prodConfig)
}

func cookieIn(res *http.Response, name string) *http.Cookie {
	for _, cookie := range res.Cookies() {
		if cookie.Name == name {
			return cookie
		}
	}

	return nil
}

func TestLoginPageCarriesACSRFTokenAndIsNotCached(t *testing.T) {
	db, _ := signedUpDB(t)
	b := newBrowser(t, newTestApp(t, db))

	res, body := b.get("/login")

	if res.StatusCode != http.StatusOK {
		t.Fatalf("GET /login = %d, want 200", res.StatusCode)
	}
	if !strings.Contains(res.Header.Get(fiber.HeaderCacheControl), "no-store") {
		t.Errorf("Cache-Control = %q, want no-store", res.Header.Get(fiber.HeaderCacheControl))
	}

	cookie := cookieIn(res, "__Host-csrf")
	if cookie == nil {
		t.Fatal("GET /login set no __Host-csrf cookie")
	}
	if !cookie.Secure || !cookie.HttpOnly || cookie.Path != "/" || cookie.Domain != "" {
		t.Errorf("the CSRF cookie is %+v, want Secure, HttpOnly, Path=/ and no Domain", cookie)
	}
	if !strings.Contains(body, `name="_csrf" value="`+cookie.Value+`"`) {
		t.Error("the form does not mirror the CSRF cookie in a hidden field")
	}
	if !strings.Contains(body, `<form method="post" action="/login"`) {
		t.Error("the sign-in page has no form posting to /login")
	}
	if !strings.Contains(body, `<html lang="en">`) || !strings.Contains(body, `<label for="email">Email</label>`) {
		t.Error("the English sign-in page was replaced rather than wired up")
	}
}

func TestHomeIsPrivate(t *testing.T) {
	db, _ := signedUpDB(t)
	b := newBrowser(t, newTestApp(t, db))

	res, body := b.get("/")

	if res.StatusCode != http.StatusSeeOther {
		t.Fatalf("GET / signed out = %d, want 303", res.StatusCode)
	}
	if location := res.Header.Get(fiber.HeaderLocation); location != "/login" {
		t.Errorf("Location = %q, want /login", location)
	}
	if strings.Contains(body, "Se déconnecter") {
		t.Error("the private page leaked to a signed-out visitor")
	}
}

func TestSignInLifecycle(t *testing.T) {
	db, _ := signedUpDB(t)
	b := newBrowser(t, newTestApp(t, db))

	res, _ := b.signIn(testEmail, testPassword)

	if res.StatusCode != http.StatusSeeOther {
		t.Fatalf("POST /login = %d, want 303", res.StatusCode)
	}
	if location := res.Header.Get(fiber.HeaderLocation); location != "/" {
		t.Errorf("Location = %q, want /", location)
	}

	session := cookieIn(res, "__Host-session")
	if session == nil {
		t.Fatal("signing in set no __Host-session cookie")
	}
	if !session.Secure || !session.HttpOnly || session.Path != "/" || session.Domain != "" {
		t.Errorf("the session cookie is %+v, want Secure, HttpOnly, Path=/ and no Domain", session)
	}
	if session.SameSite != http.SameSiteLaxMode {
		t.Errorf("SameSite = %v, want Lax", session.SameSite)
	}
	if lifetime := time.Until(session.Expires); lifetime < 6*24*time.Hour || lifetime > 7*24*time.Hour+time.Minute {
		t.Errorf("the session cookie lives %v, want about 7 days", lifetime)
	}

	res, body := b.get("/")
	if res.StatusCode != http.StatusOK {
		t.Fatalf("GET / signed in = %d, want 200", res.StatusCode)
	}
	if !strings.Contains(body, testEmail) {
		t.Error("the private page does not name the signed-in account")
	}
	if !strings.Contains(body, `<form method="post" action="/logout"`) {
		t.Error("the private page has no sign-out form")
	}
	if !strings.Contains(res.Header.Get(fiber.HeaderCacheControl), "no-store") {
		t.Error("the private page is cacheable")
	}

	token := b.cookies["__Host-session"]

	res, _ = b.post("/logout", url.Values{csrfField: {b.cookies["__Host-csrf"]}})
	if res.StatusCode != http.StatusSeeOther {
		t.Fatalf("POST /logout = %d, want 303", res.StatusCode)
	}
	if cleared := cookieIn(res, "__Host-session"); cleared == nil || cleared.Value != "" {
		t.Error("signing out did not clear the session cookie")
	}

	// The cookie is gone from the browser, and the token behind it is gone
	// from the database: replaying it changes nothing.
	b.cookies["__Host-session"] = token
	res, _ = b.get("/")
	if res.StatusCode != http.StatusSeeOther {
		t.Errorf("replaying a signed-out token = %d, want 303 to /login", res.StatusCode)
	}
}

func TestSessionSurvivesAServerRestart(t *testing.T) {
	db, dsn := signedUpDB(t)
	b := newBrowser(t, newTestApp(t, db))

	b.signIn(testEmail, testPassword)

	// A second process, a second pool, the same database.
	restarted := newTestApp(t, openDB(t, dsn))
	b.app = restarted

	res, body := b.get("/")
	if res.StatusCode != http.StatusOK {
		t.Fatalf("GET / after a restart = %d, want 200: the session is stored, not held in memory", res.StatusCode)
	}
	if !strings.Contains(body, testEmail) {
		t.Error("the restarted server does not recognise the session")
	}
}

func TestExpiredSessionIsRefused(t *testing.T) {
	db, dsn := signedUpDB(t)
	b := newBrowser(t, newTestApp(t, db))

	b.signIn(testEmail, testPassword)
	exec(t, dsn, "UPDATE session SET expires_at = now() - interval '1 second'")

	res, _ := b.get("/")
	if res.StatusCode != http.StatusSeeOther {
		t.Errorf("GET / with an expired session = %d, want 303 to /login", res.StatusCode)
	}
}

func TestSigningInRotatesTheCookiesAnAttackerCouldHaveSet(t *testing.T) {
	db, _ := signedUpDB(t)
	b := newBrowser(t, newTestApp(t, db))

	b.get("/login")
	planted := b.cookies["__Host-csrf"]
	b.cookies["__Host-session"] = strings.Repeat("A", 43)

	res, _ := b.post("/login", url.Values{
		csrfField:  {planted},
		"email":    {testEmail},
		"password": {testPassword},
	})
	if res.StatusCode != http.StatusSeeOther {
		t.Fatalf("POST /login = %d, want 303", res.StatusCode)
	}

	if b.cookies["__Host-session"] == strings.Repeat("A", 43) {
		t.Error("signing in kept the session token the visitor arrived with")
	}
	if b.cookies["__Host-csrf"] == planted {
		t.Error("signing in kept the CSRF token the visitor arrived with")
	}
}

func TestLoginRefusesABadCSRFToken(t *testing.T) {
	db, _ := signedUpDB(t)

	cases := map[string]func(b *browser) url.Values{
		"no field": func(b *browser) url.Values {
			return url.Values{"email": {testEmail}, "password": {testPassword}}
		},
		"wrong field": func(b *browser) url.Values {
			return url.Values{csrfField: {strings.Repeat("B", 43)}, "email": {testEmail}, "password": {testPassword}}
		},
		"no cookie": func(b *browser) url.Values {
			field := b.cookies["__Host-csrf"]
			delete(b.cookies, "__Host-csrf")

			return url.Values{csrfField: {field}, "email": {testEmail}, "password": {testPassword}}
		},
	}

	for name, form := range cases {
		t.Run(name, func(t *testing.T) {
			b := newBrowser(t, newTestApp(t, db))
			b.get("/login")

			res, _ := b.post("/login", form(b))

			if res.StatusCode != http.StatusForbidden {
				t.Errorf("POST /login with %s = %d, want 403", name, res.StatusCode)
			}
			if cookieIn(res, "__Host-session") != nil {
				t.Error("a refused sign-in still opened a session")
			}
		})
	}
}

func TestPostsMustComeFromThisOrigin(t *testing.T) {
	db, _ := signedUpDB(t)

	t.Run("a cross-origin sign-in is refused", func(t *testing.T) {
		b := newBrowser(t, newTestApp(t, db))
		b.get("/login")

		res, _ := b.postFrom("https://evil.example", "/login", url.Values{
			csrfField:  {b.cookies["__Host-csrf"]},
			"email":    {testEmail},
			"password": {testPassword},
		})
		if res.StatusCode != http.StatusForbidden {
			t.Errorf("a cross-origin POST /login = %d, want 403", res.StatusCode)
		}
	})

	t.Run("a sign-in with no origin at all is refused", func(t *testing.T) {
		b := newBrowser(t, newTestApp(t, db))
		b.get("/login")

		res, _ := b.postFrom("", "/login", url.Values{
			csrfField:  {b.cookies["__Host-csrf"]},
			"email":    {testEmail},
			"password": {testPassword},
		})
		if res.StatusCode != http.StatusForbidden {
			t.Errorf("POST /login with neither Origin nor Referer = %d, want 403", res.StatusCode)
		}
	})

	t.Run("Referer stands in for a missing Origin", func(t *testing.T) {
		b := newBrowser(t, newTestApp(t, db))
		b.get("/login")

		req := httptest.NewRequest(http.MethodPost, testOrigin+"/login", strings.NewReader(url.Values{
			csrfField:  {b.cookies["__Host-csrf"]},
			"email":    {testEmail},
			"password": {testPassword},
		}.Encode()))
		req.Header.Set(fiber.HeaderContentType, fiber.MIMEApplicationForm)
		req.Header.Set(fiber.HeaderReferer, testOrigin+"/login")

		res, _ := b.send(req)
		if res.StatusCode != http.StatusSeeOther {
			t.Errorf("POST /login with a same-origin Referer = %d, want 303", res.StatusCode)
		}
	})

	t.Run("a cross-origin sign-out is refused", func(t *testing.T) {
		b := newBrowser(t, newTestApp(t, db))
		b.signIn(testEmail, testPassword)

		res, _ := b.postFrom("https://evil.example", "/logout", url.Values{csrfField: {b.cookies["__Host-csrf"]}})
		if res.StatusCode != http.StatusForbidden {
			t.Errorf("a cross-origin POST /logout = %d, want 403", res.StatusCode)
		}

		res, _ = b.get("/")
		if res.StatusCode != http.StatusOK {
			t.Error("the refused sign-out closed the session anyway")
		}
	})

	t.Run("a sign-out with no CSRF token is refused", func(t *testing.T) {
		b := newBrowser(t, newTestApp(t, db))
		b.signIn(testEmail, testPassword)

		res, _ := b.post("/logout", url.Values{})
		if res.StatusCode != http.StatusForbidden {
			t.Errorf("POST /logout with no CSRF token = %d, want 403", res.StatusCode)
		}
	})
}

func TestForwardedHeadersCannotMoveTheExpectedOrigin(t *testing.T) {
	db, _ := signedUpDB(t)
	b := newBrowser(t, newTestApp(t, db))
	b.get("/login")

	req := httptest.NewRequest(http.MethodPost, testOrigin+"/login", strings.NewReader(url.Values{
		csrfField:  {b.cookies["__Host-csrf"]},
		"email":    {testEmail},
		"password": {testPassword},
	}.Encode()))
	req.Header.Set(fiber.HeaderContentType, fiber.MIMEApplicationForm)
	req.Header.Set(fiber.HeaderOrigin, "https://evil.example")
	req.Header.Set("X-Forwarded-Host", "evil.example")
	req.Header.Set("X-Forwarded-Proto", "https")

	res, _ := b.send(req)
	if res.StatusCode != http.StatusForbidden {
		t.Errorf("a POST claiming a forwarded host = %d, want 403", res.StatusCode)
	}
}

func TestAppOriginPinsWhatIsExpected(t *testing.T) {
	db, _ := signedUpDB(t)

	cfg, err := newConfig(environment(map[string]string{"APP_ORIGIN": "https://app.example"}))
	if err != nil {
		t.Fatalf("newConfig: %v", err)
	}

	b := newBrowser(t, newApp(db, cfg))
	b.get("/login")

	form := func() url.Values {
		return url.Values{
			csrfField:  {b.cookies["__Host-csrf"]},
			"email":    {testEmail},
			"password": {testPassword},
		}
	}

	res, _ := b.postFrom(testOrigin, "/login", form())
	if res.StatusCode != http.StatusForbidden {
		t.Errorf("a POST from the request Host while APP_ORIGIN is pinned = %d, want 403", res.StatusCode)
	}

	res, _ = b.postFrom("https://app.example", "/login", form())
	if res.StatusCode != http.StatusSeeOther {
		t.Errorf("a POST from APP_ORIGIN = %d, want 303", res.StatusCode)
	}
}

func TestTheSameAnswerForEveryBadCredential(t *testing.T) {
	db, _ := signedUpDB(t)

	answers := map[string]string{}
	for name, credentials := range map[string][2]string{
		"unknown email":     {"someone-else@example.com", testPassword},
		"wrong password":    {testEmail, "not the password"},
		"oversized field":   {strings.Repeat("a", 300), testPassword},
		"empty credentials": {"", ""},
	} {
		b := newBrowser(t, newTestApp(t, db))

		res, body := b.signIn(credentials[0], credentials[1])
		if res.StatusCode != http.StatusUnauthorized {
			t.Errorf("signing in with an %s = %d, want 401", name, res.StatusCode)
		}
		if cookieIn(res, "__Host-session") != nil {
			t.Errorf("signing in with an %s opened a session", name)
		}
		if !strings.Contains(body, "Incorrect email or password") {
			t.Errorf("signing in with an %s does not answer with the generic message", name)
		}
		if strings.Contains(body, credentials[0]) && credentials[0] != "" {
			t.Errorf("the answer to an %s echoes it back", name)
		}

		answers[name] = strings.ReplaceAll(body, b.cookies["__Host-csrf"], "")
	}

	var first, firstName string
	for name, body := range answers {
		if first == "" {
			first, firstName = body, name

			continue
		}
		if body != first {
			t.Errorf("the answer to a %s differs from the answer to a %s: it says which half was wrong", name, firstName)
		}
	}
}

func TestAnOversizedBodyIsRefusedOutright(t *testing.T) {
	db, _ := signedUpDB(t)
	b := newBrowser(t, newTestApp(t, db))
	b.get("/login")

	form := url.Values{
		csrfField:  {b.cookies["__Host-csrf"]},
		"email":    {testEmail},
		"password": {strings.Repeat("a", maxBodyBytes)},
	}.Encode()

	req := httptest.NewRequest(http.MethodPost, testOrigin+"/login", strings.NewReader(form))
	req.Header.Set(fiber.HeaderContentType, fiber.MIMEApplicationForm)
	req.Header.Set(fiber.HeaderOrigin, testOrigin)

	// The body is refused as it is read, so the server may drop the connection
	// instead of answering. What must never happen is a sign-in.
	res, err := b.app.Test(req, fiber.TestConfig{Timeout: 30 * time.Second, FailOnTimeout: true})
	if err != nil {
		if !strings.Contains(err.Error(), "body size") {
			t.Fatalf("POST /login with a body over the limit: %v", err)
		}

		return
	}
	defer res.Body.Close()

	if res.StatusCode != http.StatusRequestEntityTooLarge {
		t.Errorf("POST /login with a body over the limit = %d, want 413", res.StatusCode)
	}
	if cookieIn(res, "__Host-session") != nil {
		t.Error("an oversized body still opened a session")
	}
}

func TestTheThrottleStopsGuessingBeforeTheHashing(t *testing.T) {
	db, dsn := signedUpDB(t)
	b := newBrowser(t, newTestApp(t, db))

	res, _ := b.signIn(testEmail, "not the password")
	if res.StatusCode != http.StatusUnauthorized {
		t.Fatalf("the first guess = %d, want 401", res.StatusCode)
	}

	// Emptying the bucket here rather than by guessing keeps the test off the
	// clock: hashing four more passwords takes longer than a token takes to
	// refill, so the burst would come back while the test was spending it.
	// What the bucket refuses once it is empty is what this test is about; how
	// it fills is covered where the arithmetic lives.
	exec(t, dsn, "UPDATE login_throttle SET tokens = 0, updated_at = now()")

	// The bucket is empty, so even the right password waits its turn: the
	// attempt is refused without the credentials being looked at at all.
	res, body := b.signIn(testEmail, testPassword)
	if res.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("the attempt on an empty bucket = %d, want 429", res.StatusCode)
	}
	if retry := res.Header.Get("Retry-After"); retry == "" {
		t.Error("the refusal carries no Retry-After")
	} else if seconds, err := strconv.Atoi(retry); err != nil || seconds <= 0 {
		t.Errorf("Retry-After = %q, want a positive number of seconds", retry)
	}
	if !strings.Contains(body, "Too many sign-in attempts") {
		t.Error("the throttled answer does not say what happened")
	}
	if cookieIn(res, "__Host-session") != nil {
		t.Error("a throttled attempt opened a session")
	}
}

func TestTheThrottleHoldsAcrossConcurrentAttempts(t *testing.T) {
	db, _ := signedUpDB(t)
	app := newTestApp(t, db)

	const attempts = 16

	var (
		wait      sync.WaitGroup
		mu        sync.Mutex
		refused   int
		unauthzed int
	)

	for range attempts {
		wait.Add(1)
		go func() {
			defer wait.Done()

			b := newBrowser(t, app)
			res, _ := b.signIn(testEmail, "not the password")

			mu.Lock()
			defer mu.Unlock()
			switch res.StatusCode {
			case http.StatusTooManyRequests:
				refused++
			case http.StatusUnauthorized:
				unauthzed++
			default:
				t.Errorf("a concurrent attempt = %d, want 401 or 429", res.StatusCode)
			}
		}()
	}
	wait.Wait()

	if unauthzed > store.LoginSourceBurst {
		t.Errorf("%d of %d concurrent guesses were hashed, want at most the burst of %d", unauthzed, attempts, store.LoginSourceBurst)
	}
	if refused != attempts-unauthzed {
		t.Errorf("%d refused and %d hashed, want them to add up to %d", refused, unauthzed, attempts)
	}
}

func TestADatabaseFailureIsNotAnOpenDoor(t *testing.T) {
	db, _ := signedUpDB(t)
	b := newBrowser(t, newTestApp(t, db))

	b.signIn(testEmail, testPassword)
	b.get("/login")
	csrf := b.cookies["__Host-csrf"]

	db.Close()

	res, body := b.get("/")
	if res.StatusCode != http.StatusInternalServerError {
		t.Errorf("GET / with the database gone = %d, want 500 rather than a guess", res.StatusCode)
	}
	if strings.Contains(body, ">Espaces</span>") {
		t.Error("the private page rendered while the session could not be checked")
	}

	res, body = b.post("/login", url.Values{
		csrfField:  {csrf},
		"email":    {testEmail},
		"password": {testPassword},
	})
	if res.StatusCode != http.StatusInternalServerError {
		t.Errorf("POST /login with the database gone = %d, want 500", res.StatusCode)
	}
	if cookieIn(res, "__Host-session") != nil {
		t.Error("a sign-in the database could not check still opened a session")
	}
	for _, secret := range []string{"local-testing-only", "postgres://"} {
		if strings.Contains(body, secret) {
			t.Errorf("the failure page leaks %q", secret)
		}
	}
}

func TestDevInsecureModeDropsTheHostPrefixAndTheSecureFlag(t *testing.T) {
	db, _ := signedUpDB(t)

	cfg, err := newConfig(environment(map[string]string{"AUTH_DEV_INSECURE": "true"}))
	if err != nil {
		t.Fatalf("newConfig: %v", err)
	}
	if !cfg.devInsecure {
		t.Fatal("AUTH_DEV_INSECURE=true did not turn the development mode on")
	}

	b := newBrowser(t, newApp(db, cfg))

	res, _ := b.get("/login")
	cookie := cookieIn(res, "csrf")
	if cookie == nil {
		t.Fatal("the development mode still uses a __Host- CSRF cookie, which a plain http page cannot set")
	}
	if cookie.Secure {
		t.Error("the development cookie is marked Secure, which http will not send back")
	}

	// http, not https, is the origin a loopback development server is reached on.
	req := httptest.NewRequest(http.MethodPost, testOrigin+"/login", strings.NewReader(url.Values{
		csrfField:  {b.cookies["csrf"]},
		"email":    {testEmail},
		"password": {testPassword},
	}.Encode()))
	req.Header.Set(fiber.HeaderContentType, fiber.MIMEApplicationForm)
	req.Header.Set(fiber.HeaderOrigin, "http://"+testHost)

	res, _ = b.send(req)
	if res.StatusCode != http.StatusSeeOther {
		t.Fatalf("POST /login in development mode = %d, want 303", res.StatusCode)
	}
	if session := cookieIn(res, "session"); session == nil || session.Secure {
		t.Error("the development session cookie must be a plain, non-Secure cookie")
	}
}

func TestConfigReadsTheEnvironment(t *testing.T) {
	tests := []struct {
		name    string
		env     map[string]string
		want    config
		wantErr bool
	}{
		{name: "nothing set", env: nil, want: config{}},
		{name: "an origin", env: map[string]string{"APP_ORIGIN": "https://app.example"}, want: config{origin: "https://app.example"}},
		{name: "a trailing slash is trimmed", env: map[string]string{"APP_ORIGIN": "https://app.example/"}, want: config{origin: "https://app.example"}},
		{name: "development mode", env: map[string]string{"AUTH_DEV_INSECURE": "true"}, want: config{devInsecure: true}},
		{name: "anything but true is off", env: map[string]string{"AUTH_DEV_INSECURE": "1"}, want: config{}},
		{name: "an origin with a path", env: map[string]string{"APP_ORIGIN": "https://app.example/app"}, wantErr: true},
		{name: "an origin with no scheme", env: map[string]string{"APP_ORIGIN": "app.example"}, wantErr: true},
		{name: "an unreadable origin", env: map[string]string{"APP_ORIGIN": "https://%zz"}, wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := newConfig(environment(tt.env))

			if tt.wantErr {
				if err == nil {
					t.Fatalf("newConfig(%v) = %+v, want an error", tt.env, got)
				}

				return
			}
			if err != nil {
				t.Fatalf("newConfig(%v): %v", tt.env, err)
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("newConfig(%v) = %+v, want %+v", tt.env, got, tt.want)
			}
		})
	}
}

func environment(values map[string]string) func(string) string {
	return func(name string) string { return values[name] }
}

func TestSigningInAgainRevokesTheSessionTheBrowserArrivedWith(t *testing.T) {
	db, _ := signedUpDB(t)
	b := newBrowser(t, newTestApp(t, db))

	b.signIn(testEmail, testPassword)
	first := b.cookies["__Host-session"]

	b.signIn(testEmail, testPassword)
	second := b.cookies["__Host-session"]
	if first == second {
		t.Fatal("signing in again kept the same session token")
	}

	b.cookies["__Host-session"] = first
	if res, _ := b.get("/"); res.StatusCode != http.StatusSeeOther {
		t.Errorf("GET / with the token replaced at sign-in = %d, want 303 to /login", res.StatusCode)
	}

	// The copy must stay dead once the replacement is signed out too.
	b.cookies["__Host-session"] = second
	b.post("/logout", url.Values{csrfField: {b.cookies["__Host-csrf"]}})

	b.cookies["__Host-session"] = first
	if res, _ := b.get("/"); res.StatusCode != http.StatusSeeOther {
		t.Errorf("GET / with the replaced token after a sign-out = %d, want 303 to /login", res.StatusCode)
	}
}

func TestASecondTabKeepsTheCSRFTokenTheFirstWasServed(t *testing.T) {
	db, _ := signedUpDB(t)
	b := newBrowser(t, newTestApp(t, db))

	b.get("/login")
	first := b.cookies["__Host-csrf"]

	b.get("/login")
	if b.cookies["__Host-csrf"] != first {
		t.Fatal("loading the form in a second tab replaced the token the first tab holds")
	}

	// The form the first tab still shows must post successfully.
	res, _ := b.post("/login", url.Values{
		csrfField:  {first},
		"email":    {testEmail},
		"password": {testPassword},
	})
	if res.StatusCode != http.StatusSeeOther {
		t.Fatalf("POST /login from the older tab = %d, want 303", res.StatusCode)
	}
	if b.cookies["__Host-csrf"] == first {
		t.Error("signing in did not rotate the CSRF token")
	}

	// A signed-in page keeps the token too, so two open tabs can both sign out.
	signedIn := b.cookies["__Host-csrf"]
	b.get("/")
	if b.cookies["__Host-csrf"] != signedIn {
		t.Error("loading the directory replaced the CSRF token")
	}
}

func TestProductionSendsTheTransportHeaders(t *testing.T) {
	db, _ := signedUpDB(t)

	b := newBrowser(t, newTestApp(t, db))
	res, _ := b.get("/login")

	if got := res.Header.Get("Strict-Transport-Security"); got != "max-age=31536000" {
		t.Errorf("Strict-Transport-Security = %q, want %q", got, "max-age=31536000")
	}
	if got := res.Header.Get("X-Content-Type-Options"); got != "nosniff" {
		t.Errorf("X-Content-Type-Options = %q, want nosniff", got)
	}
	if got := res.Header.Get("X-Frame-Options"); got != "DENY" {
		t.Errorf("X-Frame-Options = %q, want DENY", got)
	}
	if got := res.Header.Get("Content-Security-Policy"); !strings.Contains(got, "frame-ancestors 'none'") {
		t.Errorf("Content-Security-Policy = %q, want frame-ancestors 'none'", got)
	}

	dev := newBrowser(t, newApp(db, config{devInsecure: true}))
	res, _ = dev.get("/login")
	if got := res.Header.Get("Strict-Transport-Security"); got != "" {
		t.Errorf("the development mode sent Strict-Transport-Security = %q, want none", got)
	}
}

func TestConfigRefusesAnOriginTheDeploymentCannotServe(t *testing.T) {
	secret := "https://user:s3cr3t@app.example"

	tests := []struct {
		name string
		env  map[string]string
	}{
		{name: "plain http in production", env: map[string]string{"APP_ORIGIN": "http://app.example"}},
		{name: "https in development", env: map[string]string{"AUTH_DEV_INSECURE": "true", "APP_ORIGIN": "https://app.example"}},
		{name: "a development origin off the loopback", env: map[string]string{"AUTH_DEV_INSECURE": "true", "APP_ORIGIN": "http://app.example"}},
		{name: "credentials in production", env: map[string]string{"APP_ORIGIN": secret}},
		{name: "credentials in development", env: map[string]string{"AUTH_DEV_INSECURE": "true", "APP_ORIGIN": secret}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := newConfig(environment(tt.env))
			if err == nil {
				t.Fatalf("newConfig(%v) = %+v, want an error", tt.env, got)
			}
			if strings.Contains(err.Error(), "s3cr3t") || strings.Contains(err.Error(), "app.example") {
				t.Errorf("the error repeats the configured value: %v", err)
			}
		})
	}

	for _, origin := range []string{"http://127.0.0.1:8080", "http://localhost:8080", "http://[::1]:8080"} {
		t.Run("development accepts "+origin, func(t *testing.T) {
			got, err := newConfig(environment(map[string]string{"AUTH_DEV_INSECURE": "true", "APP_ORIGIN": origin}))
			if err != nil {
				t.Fatalf("newConfig(%q): %v", origin, err)
			}
			if got.origin != origin {
				t.Errorf("newConfig(%q).origin = %q", origin, got.origin)
			}
		})
	}
}
