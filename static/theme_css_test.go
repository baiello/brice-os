package static

import (
	"regexp"
	"strings"
	"testing"
)

var stylesheets = map[string][]byte{"theme.css": ThemeCSS, "app.css": AppCSS, "shell.css": ShellCSS}

// One visual identity: the tokens and the font are set once, in the theme,
// and the page stylesheets only use them.
func TestTheThemeAloneSetsTheTokensAndTheFont(t *testing.T) {
	theme := string(ThemeCSS)
	for _, want := range []string{"--ink:", "--line:", "--blue:", "--r:", "--ring:", "-apple-system", "system-ui"} {
		if !strings.Contains(theme, want) {
			t.Errorf("theme.css does not set %q", want)
		}
	}

	token := regexp.MustCompile(`(?m)^\s*--(ink|ink-2|ink-3|line|line-2|side|blue|blue-ink|blue-soft|red|r|ring)\s*:`)
	for name, css := range stylesheets {
		if name != "theme.css" && token.Match(css) {
			t.Errorf("%s sets a theme token again: %q", name, token.Find(css))
		}
		for _, banned := range []string{"Arial,", "@import", "url(http", "//fonts."} {
			if strings.Contains(string(css), banned) {
				t.Errorf("%s contains %q", name, banned)
			}
		}
	}
}

// The email field is typed email, so every rule that dresses a password field
// has to name it too — otherwise the browser draws its own native control.
func TestEveryStylesheetStylesEmailLikeTheOtherFields(t *testing.T) {
	for name, css := range stylesheets {
		for _, block := range strings.Split(string(css), "}") {
			brace := strings.LastIndexByte(block, '{')
			if brace < 0 {
				continue
			}
			selector := block[:brace]
			if strings.Contains(selector, "input[type=password]") && !strings.Contains(selector, "input[type=email]") {
				t.Errorf("%s: selector %q styles the password field but not the email one", name, strings.TrimSpace(selector))
			}
		}
	}
}
