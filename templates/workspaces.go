package templates

import (
	"bytes"
	"context"
	"fmt"

	"github.com/a-h/templ"

	"github.com/baiello/brice-os/internal/store"
)

// Layout is what every signed-in page shows around its content.
type Layout struct {
	Title      string
	Email      string
	CSRFToken  string
	Workspaces []store.WorkspaceSummary

	// Current is the selected workspace; nil means none.
	Current     *store.Workspace
	InDirectory bool

	Version string
}

// WorkspaceForm is the state of the create and edit forms.
type WorkspaceForm struct {
	Name            string
	Type            string
	Description     string
	UserRoleContext string

	NameError            string
	TypeError            string
	DescriptionError     string
	UserRoleContextError string
}

// Form errors, worded for the field they sit under.
const (
	ErrorNameMissing = "Indiquez un nom."
	ErrorNameTooLong = "80 caractères maximum."
	ErrorNameInvalid = "Nom invalide."
	ErrorTypeMissing = "Choisissez un type."
	ErrorTextTooLong = "2000 caractères maximum."
	ErrorTextInvalid = "Texte invalide."
)

const textHint = "Facultatif · 2 000 caractères max."

var typeLabels = map[string]string{"personal": "Personnel", "company": "Entreprise", "client": "Client"}

var typeIcons = map[string]string{"personal": "person", "company": "company", "client": "client"}

var iconPaths = map[string]string{
	"right":   `<path d="M6.2 4 10.2 8 6.2 12"/>`,
	"left":    `<path d="M9.8 4 5.8 8 9.8 12"/>`,
	"plus":    `<path d="M8 3.2v9.6M3.2 8h9.6"/>`,
	"menu":    `<path d="M2.6 4.2h10.8M2.6 8h10.8M2.6 11.8h10.8"/>`,
	"layers":  `<path d="M8 2.3 13.7 5.2 8 8.1 2.3 5.2Z"/><path d="M2.3 8.1 8 11 13.7 8.1"/><path d="M2.3 10.9 8 13.8 13.7 10.9"/>`,
	"grid":    `<rect x="2.2" y="2.2" width="4.6" height="4.6" rx="1"/><rect x="9.2" y="2.2" width="4.6" height="4.6" rx="1"/><rect x="2.2" y="9.2" width="4.6" height="4.6" rx="1"/><rect x="9.2" y="9.2" width="4.6" height="4.6" rx="1"/>`,
	"person":  `<circle cx="8" cy="5.4" r="2.6"/><path d="M3 13.5c0-2.6 2.2-4.1 5-4.1s5 1.5 5 4.1"/>`,
	"company": `<rect x="2.6" y="2.4" width="7" height="11.2" rx="1"/><path d="M9.6 6.4h3.8v7.2H9.6"/><path d="M4.8 5h2.6M4.8 7.6h2.6M4.8 10.2h2.6"/>`,
	"client":  `<rect x="2" y="4.6" width="12" height="8.6" rx="1.2"/><path d="M5.8 4.6V3h4.4v1.6"/><path d="M2 8.4h12"/>`,
	"edit":    `<path d="M10.6 2.8 13.2 5.4 5.6 13H3v-2.6z"/>`,
	"logout":  `<path d="M6.4 2.8H3.2v10.4h3.2"/><path d="M10.2 5.2 13 8l-2.8 2.8M13 8H6.6"/>`,
}

// link is where a back link and Annuler lead, and what the back link says.
type link struct{ Href, Label string }

func workspacePath(w store.Workspace) string { return "/workspaces/" + w.ID }

func summaryPath(w store.WorkspaceSummary) string { return "/workspaces/" + w.ID }

func (l Layout) currentName() string {
	if l.Current == nil {
		return "Espaces"
	}

	return l.Current.Name
}

func describedBy(field, err string) string {
	if err == "" {
		return field + "-hint"
	}

	return field + "-hint " + field + "-err"
}

// origin is where leaving a form goes back to.
func (l Layout) origin() string {
	if l.Current == nil {
		return "/"
	}

	return workspacePath(*l.Current)
}

// Render buffers a page, so a half-written one never reaches the client.
func Render(ctx context.Context, page templ.Component) ([]byte, error) {
	var buf bytes.Buffer

	if err := page.Render(ctx, &buf); err != nil {
		return nil, fmt.Errorf("rendering the page: %w", err)
	}

	return buf.Bytes(), nil
}
