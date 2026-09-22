package templates

import (
	"bytes"
	"context"
	"fmt"
)

type LoginPage struct {
	Title         string
	Heading       string
	EmailLabel    string
	PasswordLabel string
	SubmitLabel   string

	// CSRFToken is the value the form mirrors back from the cookie, and Error
	// the one message a refused sign-in gets.
	CSRFToken string
	Error     string
}

var English = LoginPage{
	Title:         "Sign in",
	Heading:       "Sign in",
	EmailLabel:    "Email",
	PasswordLabel: "Password",
	SubmitLabel:   "Sign in",
}

// The two things that can go wrong, worded so that neither says which half of
// the credentials was wrong, or whether the account exists.
const (
	ErrorCredentials = "Incorrect email or password."
	ErrorThrottled   = "Too many sign-in attempts. Try again in a moment."
)

type HomePage struct {
	Title          string
	Heading        string
	GreetingFormat string
	SubmitLabel    string

	CSRFToken string
	Email     string
}

var HomeEnglish = HomePage{
	Title:          "Home",
	Heading:        "Brice OS",
	GreetingFormat: "Signed in as %s.",
	SubmitLabel:    "Sign out",
}

// Greeting names the signed-in account. The template escapes it like any other
// page data.
func (p HomePage) Greeting() string {
	return fmt.Sprintf(p.GreetingFormat, p.Email)
}

func RenderLogin(ctx context.Context, page LoginPage) ([]byte, error) {
	// Buffer first: a half-written page must never reach the client under a 200.
	var buf bytes.Buffer

	if err := Login(page).Render(ctx, &buf); err != nil {
		return nil, fmt.Errorf("rendering the sign-in page: %w", err)
	}

	return buf.Bytes(), nil
}

func RenderHome(ctx context.Context, page HomePage) ([]byte, error) {
	var buf bytes.Buffer

	if err := Home(page).Render(ctx, &buf); err != nil {
		return nil, fmt.Errorf("rendering the home page: %w", err)
	}

	return buf.Bytes(), nil
}
