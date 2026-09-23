package templates_test

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/baiello/brice-os/templates"
)

var otherCopy = templates.LoginPage{
	Title:         "Tab title",
	Heading:       "Heading text",
	EmailLabel:    "Identifier",
	PasswordLabel: "Secret",
	SubmitLabel:   "Enter",
}

func renderComponent(t *testing.T, ctx context.Context, page templates.LoginPage) string {
	t.Helper()

	var buf bytes.Buffer
	if err := templates.Login(page).Render(ctx, &buf); err != nil {
		t.Fatalf("rendering the sign-in component: %v", err)
	}

	return buf.String()
}

func TestLoginComponentInterpolatesPageData(t *testing.T) {
	got := renderComponent(t, context.Background(), otherCopy)

	wants := []string{
		"<title>Tab title &middot; Brice OS</title>",
		">Heading text</h1>",
		`<label for="email">Identifier</label>`,
		`<label for="password">Secret</label>`,
		">Enter</button>",
		`<link rel="icon" type="image/svg+xml" href="/static/favicon.svg">`,
	}
	for _, want := range wants {
		if !strings.Contains(got, want) {
			t.Errorf("rendered page is missing %q", want)
		}
	}

	for _, unwanted := range []string{"Sign in", "Email", "Password"} {
		if strings.Contains(got, unwanted) {
			t.Errorf("rendered page still contains hard-coded copy %q", unwanted)
		}
	}
}

func TestLoginComponentEscapesPageData(t *testing.T) {
	const attack = `<script>alert("xss")</script>`

	got := renderComponent(t, context.Background(), templates.LoginPage{
		Title:         attack,
		Heading:       attack,
		EmailLabel:    attack,
		PasswordLabel: attack,
		SubmitLabel:   attack,
	})

	for _, unwanted := range []string{"<script", "</script", `alert("xss")`} {
		if strings.Contains(got, unwanted) {
			t.Errorf("rendered page contains unescaped %q", unwanted)
		}
	}

	const escaped = "&lt;script&gt;alert(&#34;xss&#34;)&lt;/script&gt;"
	if n := strings.Count(got, escaped); n != 5 {
		t.Errorf("found %d escaped fields, want 5 (all page data escaped)", n)
	}
}

func TestRenderLoginHonoursACancelledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	page, err := templates.RenderLogin(ctx, templates.English)

	if !errors.Is(err, context.Canceled) {
		t.Errorf("RenderLogin with a cancelled context = %v, want context.Canceled", err)
	}
	if page != nil {
		t.Errorf("RenderLogin with a cancelled context returned %d bytes, want none", len(page))
	}
}
