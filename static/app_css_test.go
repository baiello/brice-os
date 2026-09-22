package static

import (
	"strings"
	"testing"
)

// The email field is typed email, so every rule that dresses a text field has
// to name it too — otherwise the browser draws its own native control.
func TestAppCSSStylesEmailLikeTheOtherFields(t *testing.T) {
	css := string(AppCSS)

	for _, block := range strings.Split(css, "}") {
		brace := strings.LastIndexByte(block, '{')
		if brace < 0 {
			continue
		}
		selector := block[:brace]
		if !strings.Contains(selector, "input[type=password]") {
			continue
		}
		if !strings.Contains(selector, "input[type=email]") {
			t.Errorf("selector %q styles the password field but not the email one", strings.TrimSpace(selector))
		}
	}
}
