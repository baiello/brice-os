package templates_test

import (
	"context"
	"strings"
	"testing"

	"github.com/baiello/brice-os/templates"
)

const layersIcon = `<path d="M8 2.3 13.7 5.2 8 8.1 2.3 5.2Z"/>`

func TestShellFooterShowsTheVersionBeforeTheLogoutForm(t *testing.T) {
	page, err := templates.Render(context.Background(), templates.Directory(templates.Layout{
		Title: "Espaces", Email: "brice@example.test", CSRFToken: "tok", InDirectory: true, Version: "v1.2.3",
	}))
	if err != nil {
		t.Fatal(err)
	}
	got := string(page)

	account := strings.Index(got, `<div class="acct">`)
	version := strings.Index(got, `<span class="ver">v1.2.3</span>`)
	logout := strings.Index(got, `<form method="post" action="/logout"><input type="hidden" name="_csrf" value="tok">`)
	if account < 0 || version < account || logout < version {
		t.Errorf("footer order: account %d, version %d, logout %d; want them in that order", account, version, logout)
	}

	// Only the Espaces nav: no workspace selector.
	if n := strings.Count(got, layersIcon); n != 1 {
		t.Errorf("layers icon drawn %d times, want 1", n)
	}
}
