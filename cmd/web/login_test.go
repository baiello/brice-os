package main

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v3"
	"github.com/valyala/fasthttp"

	"github.com/baiello/brice-os/templates"
)

func get(t *testing.T, method, target string) (*http.Response, string) {
	t.Helper()

	res, err := newApp().Test(httptest.NewRequest(method, target, nil))
	if err != nil {
		t.Fatalf("%s %s: %v", method, target, err)
	}
	defer res.Body.Close()

	body, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatalf("reading body of %s %s: %v", method, target, err)
	}

	return res, string(body)
}

func TestLoginPageIsServedOnBothRoutes(t *testing.T) {
	for _, target := range []string{"/", "/login"} {
		t.Run(target, func(t *testing.T) {
			res, body := get(t, http.MethodGet, target)

			if res.StatusCode != http.StatusOK {
				t.Fatalf("GET %s = %d, want %d", target, res.StatusCode, http.StatusOK)
			}
			if ct := res.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/html") {
				t.Errorf("GET %s Content-Type = %q, want text/html", target, ct)
			}
			if !strings.Contains(body, `<html lang="en">`) {
				t.Errorf("GET %s: page is not declared as English", target)
			}
		})
	}
}

func TestLoginPageIsTheRenderedComponent(t *testing.T) {
	want, err := templates.RenderLogin(context.Background(), templates.English)
	if err != nil {
		t.Fatalf("RenderLogin: %v", err)
	}

	_, body := get(t, http.MethodGet, "/login")

	if body != string(want) {
		t.Error("the served page is not the component rendered with the English page data")
	}
}

func TestLoginHandlerRendersWithTheRequestContext(t *testing.T) {
	app := newApp()

	fctx := &fasthttp.RequestCtx{}
	c := app.AcquireCtx(fctx)
	defer app.ReleaseCtx(c)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	c.SetContext(ctx)

	err := login(c)

	if !errors.Is(err, fiber.ErrInternalServerError) {
		t.Errorf("login with a cancelled request context = %v, want a plain 500", err)
	}
	if body := fctx.Response.Body(); len(body) != 0 {
		t.Errorf("login wrote %d bytes of page body on failure, want none", len(body))
	}
}

func TestLoginPageShowsEnglishLabelsAndDisabledButton(t *testing.T) {
	_, body := get(t, http.MethodGet, "/login")

	wants := []string{
		`<label for="username">Username</label>`,
		`<label for="password">Password</label>`,
		`id="username"`,
		`id="password"`,
		"Sign in",
	}
	for _, want := range wants {
		if !strings.Contains(body, want) {
			t.Errorf("login page is missing %q", want)
		}
	}

	if !strings.Contains(body, `<button type="button" disabled`) {
		t.Error("the Sign in button must be an inert disabled button, not a submit button")
	}
}

func TestLoginPageShowsNoNotice(t *testing.T) {
	_, body := get(t, http.MethodGet, "/login")

	for _, unwanted := range []string{
		"not connected",
		"interface only",
		`class="note"`,
		`id="note"`,
		"aria-describedby",
	} {
		if strings.Contains(body, unwanted) {
			t.Errorf("login page still contains the removed notice %q", unwanted)
		}
	}
}

func TestLoginPageSubmitsNothing(t *testing.T) {
	_, body := get(t, http.MethodGet, "/login")

	for _, unwanted := range []string{"<form", "action=", "method=", "type=\"submit\"", "fetch(", "<script"} {
		if strings.Contains(body, unwanted) {
			t.Errorf("login page must not contain %q", unwanted)
		}
	}
}

func TestNoAuthenticationRoutes(t *testing.T) {
	targets := []struct{ method, target string }{
		{http.MethodPost, "/login"},
		{http.MethodPost, "/"},
		{http.MethodGet, "/logout"},
	}

	for _, tt := range targets {
		res, _ := get(t, tt.method, tt.target)

		if res.StatusCode == http.StatusOK {
			t.Errorf("%s %s = 200, want no such route", tt.method, tt.target)
		}
	}
}

func TestStylesheetIsServed(t *testing.T) {
	res, body := get(t, http.MethodGet, "/static/app.css")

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
