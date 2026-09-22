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
	UsernameLabel: "Identifier",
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
		`<label for="username">Identifier</label>`,
		`<label for="password">Secret</label>`,
		">Enter</button>",
	}
	for _, want := range wants {
		if !strings.Contains(got, want) {
			t.Errorf("rendered page is missing %q", want)
		}
	}

	for _, unwanted := range []string{"Sign in", "Username", "Password"} {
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
		UsernameLabel: attack,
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

type failingWriter struct{}

var errWriteFailed = errors.New("write failed")

func (failingWriter) Write([]byte) (int, error) { return 0, errWriteFailed }

func TestLoginComponentReportsAWriteFailure(t *testing.T) {
	err := templates.Login(templates.English).Render(context.Background(), failingWriter{})

	if !errors.Is(err, errWriteFailed) {
		t.Errorf("Render to a failing writer = %v, want it to report %v", err, errWriteFailed)
	}
}

func TestRenderLoginBuffersTheWholePage(t *testing.T) {
	page, err := templates.RenderLogin(context.Background(), otherCopy)
	if err != nil {
		t.Fatalf("RenderLogin: %v", err)
	}

	if want := renderComponent(t, context.Background(), otherCopy); string(page) != want {
		t.Error("RenderLogin did not return the whole rendered component")
	}
	if !bytes.HasSuffix(page, []byte("</html>")) {
		t.Error("RenderLogin returned a page that is not complete")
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

func BenchmarkRenderLogin(b *testing.B) {
	ctx := context.Background()

	b.ReportAllocs()
	for b.Loop() {
		if _, err := templates.RenderLogin(ctx, templates.English); err != nil {
			b.Fatalf("RenderLogin: %v", err)
		}
	}
}

func TestEnglishPageDataHoldsTheEnglishCopy(t *testing.T) {
	want := templates.LoginPage{
		Title:         "Sign in",
		Heading:       "Sign in",
		UsernameLabel: "Username",
		PasswordLabel: "Password",
		SubmitLabel:   "Sign in",
	}

	if templates.English != want {
		t.Errorf("English = %+v, want %+v", templates.English, want)
	}
}
