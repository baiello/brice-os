package templates

import (
	"bytes"
	"context"
	"fmt"
)

type LoginPage struct {
	Title         string
	Heading       string
	UsernameLabel string
	PasswordLabel string
	SubmitLabel   string
}

var English = LoginPage{
	Title:         "Sign in",
	Heading:       "Sign in",
	UsernameLabel: "Username",
	PasswordLabel: "Password",
	SubmitLabel:   "Sign in",
}

func RenderLogin(ctx context.Context, page LoginPage) ([]byte, error) {
	// Buffer first: a half-written page must never reach the client under a 200.
	var buf bytes.Buffer

	if err := Login(page).Render(ctx, &buf); err != nil {
		return nil, fmt.Errorf("rendering the sign-in page: %w", err)
	}

	return buf.Bytes(), nil
}
