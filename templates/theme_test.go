package templates_test

import (
	"context"
	"strings"
	"testing"

	"github.com/baiello/brice-os/templates"
)

// Every page loads the shared theme first, then its own stylesheet.
func TestEveryPageLoadsTheThemeBeforeItsOwnStylesheet(t *testing.T) {
	login := renderComponent(t, context.Background(), templates.English)
	shell, err := templates.Render(context.Background(), templates.Directory(templates.Layout{Title: "Espaces"}))
	if err != nil {
		t.Fatal(err)
	}

	for page, own := range map[string]string{login: "/static/app.css", string(shell): "/static/shell.css"} {
		theme := strings.Index(page, `<link rel="stylesheet" href="/static/theme.css">`)
		sheet := strings.Index(page, `<link rel="stylesheet" href="`+own+`">`)
		if theme < 0 || sheet < theme || strings.Count(page, `rel="stylesheet"`) != 2 {
			t.Errorf("the page loading %s: theme at %d, own stylesheet at %d; want the theme first, and nothing else", own, theme, sheet)
		}
	}
	if !strings.Contains(login, `<body class="auth">`) {
		t.Error("the sign-in page body is not scoped as the auth page")
	}
}
