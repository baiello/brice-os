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
	Workspaces []store.Workspace

	// Current is the selected workspace; nil means all of them.
	Current     *store.Workspace
	InDirectory bool
}

// WorkspaceForm is the state of the create and rename forms.
type WorkspaceForm struct {
	Name      string
	Type      string
	NameError string
	TypeError string
}

// Form errors, worded for the field they sit under.
const (
	ErrorNameMissing = "Indiquez un nom."
	ErrorNameTooLong = "80 caractères maximum."
	ErrorNameInvalid = "Nom invalide."
	ErrorTypeMissing = "Choisissez un type."
)

var typeLabels = map[string]string{"personal": "Personnel", "company": "Entreprise", "client": "Client"}

var typeIcons = map[string]string{"personal": "person", "company": "company", "client": "client"}

var iconPaths = map[string]string{
	"search":  `<circle cx="7" cy="7" r="4.2"/><path d="M10.2 10.2 14 14"/>`,
	"chev":    `<path d="M4 6.2 8 10.2 12 6.2"/>`,
	"right":   `<path d="M6.2 4 10.2 8 6.2 12"/>`,
	"left":    `<path d="M9.8 4 5.8 8 9.8 12"/>`,
	"plus":    `<path d="M8 3.2v9.6M3.2 8h9.6"/>`,
	"menu":    `<path d="M2.6 4.2h10.8M2.6 8h10.8M2.6 11.8h10.8"/>`,
	"grid":    `<rect x="2.2" y="2.2" width="4.6" height="4.6" rx="1"/><rect x="9.2" y="2.2" width="4.6" height="4.6" rx="1"/><rect x="2.2" y="9.2" width="4.6" height="4.6" rx="1"/><rect x="9.2" y="9.2" width="4.6" height="4.6" rx="1"/>`,
	"person":  `<circle cx="8" cy="5.4" r="2.6"/><path d="M3 13.5c0-2.6 2.2-4.1 5-4.1s5 1.5 5 4.1"/>`,
	"company": `<rect x="2.6" y="2.4" width="7" height="11.2" rx="1"/><path d="M9.6 6.4h3.8v7.2H9.6"/><path d="M4.8 5h2.6M4.8 7.6h2.6M4.8 10.2h2.6"/>`,
	"client":  `<rect x="2" y="4.6" width="12" height="8.6" rx="1.2"/><path d="M5.8 4.6V3h4.4v1.6"/><path d="M2 8.4h12"/>`,
	"folder":  `<path d="M2 12.4V3.6h4.1l1.3 1.7H14v7.1z"/>`,
	"edit":    `<path d="M10.6 2.8 13.2 5.4 5.6 13H3v-2.6z"/>`,
	"logout":  `<path d="M6.4 2.8H3.2v10.4h3.2"/><path d="M10.2 5.2 13 8l-2.8 2.8M13 8H6.6"/>`,
}

func workspacePath(w store.Workspace) string { return "/workspaces/" + w.ID }

func (l Layout) currentName() string {
	if l.Current == nil {
		return "Tous les espaces"
	}

	return l.Current.Name
}

func (l Layout) currentIcon() string {
	if l.Current == nil {
		return "grid"
	}

	return typeIcons[l.Current.Type]
}

// origin is where leaving a form goes back to.
func (l Layout) origin() string {
	if l.Current == nil {
		return "/"
	}

	return workspacePath(*l.Current)
}

func (l Layout) createPath() string {
	if l.Current == nil {
		return "/workspaces/new"
	}

	return "/workspaces/new?from=" + l.Current.ID
}

// Render buffers a page, so a half-written one never reaches the client.
func Render(ctx context.Context, page templ.Component) ([]byte, error) {
	var buf bytes.Buffer

	if err := page.Render(ctx, &buf); err != nil {
		return nil, fmt.Errorf("rendering the page: %w", err)
	}

	return buf.Bytes(), nil
}
