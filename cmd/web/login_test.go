package main

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v3"
	"github.com/valyala/fasthttp"
)

func TestLoginPageIsServedInEnglish(t *testing.T) {
	db, _ := signedUpDB(t)
	b := newBrowser(t, newTestApp(t, db))

	res, body := b.get("/login")

	if res.StatusCode != http.StatusOK {
		t.Fatalf("GET /login = %d, want %d", res.StatusCode, http.StatusOK)
	}
	if ct := res.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/html") {
		t.Errorf("Content-Type = %q, want text/html", ct)
	}
	if !strings.Contains(body, `<html lang="en">`) {
		t.Error("the page is not declared as English")
	}

	wants := []string{
		`<label for="email">Email</label>`,
		`<label for="password">Password</label>`,
		`id="email"`,
		`name="email"`,
		`type="email"`,
		`inputmode="email"`,
		`autocomplete="username"`,
		`id="password"`,
		"Sign in",
	}
	for _, want := range wants {
		if !strings.Contains(body, want) {
			t.Errorf("the sign-in page is missing %q", want)
		}
	}
}

func TestLoginHandlerRendersWithTheRequestContext(t *testing.T) {
	db, _ := signedUpDB(t)
	app := newTestApp(t, db)

	fctx := &fasthttp.RequestCtx{}
	c := app.AcquireCtx(fctx)
	defer app.ReleaseCtx(c)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	c.SetContext(ctx)

	err := newServer(db, prodConfig).showLogin(c)

	if !errors.Is(err, fiber.ErrInternalServerError) {
		t.Errorf("the sign-in page with a cancelled request context = %v, want a plain 500", err)
	}
	if body := fctx.Response.Body(); len(body) != 0 {
		t.Errorf("the failed render wrote %d bytes of page body, want none", len(body))
	}
}

// The identifier is the address and nothing else: no username field survives
// under another name, and autocomplete="username" is the WHATWG token for the
// sign-in identifier, not a second field.
func TestTheSignInPageOffersNoUsernameField(t *testing.T) {
	db, _ := signedUpDB(t)
	b := newBrowser(t, newTestApp(t, db))

	_, body := b.get("/login")

	for _, unwanted := range []string{"Username", `name="username"`, `id="username"`, "for=\"username\""} {
		if strings.Contains(body, unwanted) {
			t.Errorf("the sign-in page still carries %q", unwanted)
		}
	}
}

func TestThereIsNoWayToRegisterOrResetAPassword(t *testing.T) {
	db, _ := signedUpDB(t)
	b := newBrowser(t, newTestApp(t, db))

	_, body := b.get("/login")
	for _, unwanted := range []string{"register", "Register", "Forgot", "reset", "Google", "Sign up"} {
		if strings.Contains(body, unwanted) {
			t.Errorf("the sign-in page offers %q, and this application has a single account created from the command line", unwanted)
		}
	}

	for _, target := range []string{"/register", "/signup", "/password/reset", "/auth/google", "/oauth/callback"} {
		res, _ := b.get(target)
		if res.StatusCode != http.StatusNotFound {
			t.Errorf("GET %s = %d, want 404", target, res.StatusCode)
		}
	}

	// Signing out is a form post, never a link something else can follow.
	res, _ := b.get("/logout")
	if res.StatusCode != http.StatusMethodNotAllowed && res.StatusCode != http.StatusNotFound {
		t.Errorf("GET /logout = %d, want it refused", res.StatusCode)
	}
}

func TestStylesheetIsServedWithoutASession(t *testing.T) {
	db, _ := signedUpDB(t)
	b := newBrowser(t, newTestApp(t, db))

	res, body := b.get("/static/app.css")

	if res.StatusCode != http.StatusOK {
		t.Fatalf("GET /static/app.css = %d, want %d", res.StatusCode, http.StatusOK)
	}
	if ct := res.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/css") {
		t.Errorf("Content-Type = %q, want text/css", ct)
	}
	if !strings.Contains(body, "font-size:16px") {
		t.Error("the stylesheet must keep inputs at 16px on small screens")
	}
}
