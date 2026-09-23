package main

import (
	"errors"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/a-h/templ"
	"github.com/gofiber/fiber/v3"

	"github.com/baiello/brice-os/internal/store"
	"github.com/baiello/brice-os/templates"
)

const emailKey = "email"

// signedIn guards every workspace route: forms must come from this site with
// the CSRF token, and every request needs a live session.
func (s *server) signedIn(c fiber.Ctx) error {
	private(c)

	if c.Method() == fiber.MethodPost && (!s.sameOrigin(c) || !s.csrfMatches(c)) {
		return fiber.ErrForbidden
	}

	email, err := s.session(c)
	switch {
	case errors.Is(err, store.ErrNoSession):
		return c.Redirect().Status(fiber.StatusSeeOther).To("/login")
	case err != nil:
		return internalError("checking the session", err)
	}

	c.Locals(emailKey, email)

	return c.Next()
}

func (s *server) directory(c fiber.Ctx) error {
	l, err := s.layout(c, "Tous les espaces", nil)
	if err != nil {
		return err
	}
	l.InDirectory = true

	return s.render(c, fiber.StatusOK, templates.Directory(l))
}

func (s *server) showWorkspace(c fiber.Ctx) error {
	w, err := s.workspace(c, c.Params("id"))
	if w == nil {
		return err
	}

	l, err := s.layout(c, w.Name, w)
	if err != nil {
		return err
	}

	return s.render(c, fiber.StatusOK, templates.WorkspacePage(l, *w))
}

func (s *server) newWorkspace(c fiber.Ctx) error {
	return s.renderCreate(c, fiber.StatusOK, c.Query("from"), templates.WorkspaceForm{})
}

func (s *server) createWorkspace(c fiber.Ctx) error {
	form := templates.WorkspaceForm{Name: c.FormValue("name"), Type: c.FormValue("type")}

	name, nameErr := store.NormalizeWorkspaceName(form.Name)
	form.NameError = nameError(form.Name, nameErr)
	if !slices.Contains(store.WorkspaceTypes, form.Type) {
		form.Type, form.TypeError = "", templates.ErrorTypeMissing
	}
	if form.NameError != "" || form.TypeError != "" {
		return s.renderCreate(c, fiber.StatusUnprocessableEntity, c.FormValue("from"), form)
	}

	w, err := s.db.CreateWorkspace(c.Context(), name, form.Type)
	if err != nil {
		return internalError("creating a workspace", err)
	}

	return c.Redirect().Status(fiber.StatusSeeOther).To("/workspaces/" + w.ID)
}

func (s *server) editWorkspace(c fiber.Ctx) error {
	w, err := s.workspace(c, c.Params("id"))
	if w == nil {
		return err
	}

	return s.renderRename(c, fiber.StatusOK, w, templates.WorkspaceForm{Name: w.Name})
}

func (s *server) renameWorkspace(c fiber.Ctx) error {
	form := templates.WorkspaceForm{Name: c.FormValue("name")}

	w, err := s.db.RenameWorkspace(c.Context(), c.Params("id"), form.Name)
	switch {
	case errors.Is(err, store.ErrWorkspaceNotFound):
		return fiber.ErrNotFound
	case errors.Is(err, store.ErrWorkspaceName):
		current, err := s.db.Workspace(c.Context(), c.Params("id"))
		switch {
		case errors.Is(err, store.ErrWorkspaceNotFound):
			return fiber.ErrNotFound
		case err != nil:
			return internalError("reading a workspace", err)
		}
		form.NameError = nameError(form.Name, store.ErrWorkspaceName)

		return s.renderRename(c, fiber.StatusUnprocessableEntity, &current, form)
	case err != nil:
		return internalError("renaming a workspace", err)
	}

	return c.Redirect().Status(fiber.StatusSeeOther).To("/workspaces/" + w.ID)
}

func nameError(raw string, err error) string {
	switch {
	case err == nil:
		return ""
	case strings.TrimSpace(raw) == "":
		return templates.ErrorNameMissing
	case utf8.RuneCountInString(strings.TrimSpace(raw)) > store.MaxWorkspaceName:
		return templates.ErrorNameTooLong
	}

	return templates.ErrorNameInvalid
}

// workspace loads the workspace a URL names, or answers for the caller with
// nil: an unknown one sends the visitor back to the directory.
func (s *server) workspace(c fiber.Ctx, id string) (*store.Workspace, error) {
	w, err := s.db.Workspace(c.Context(), id)
	switch {
	case errors.Is(err, store.ErrWorkspaceNotFound):
		return nil, c.Redirect().Status(fiber.StatusSeeOther).To("/")
	case err != nil:
		return nil, internalError("reading a workspace", err)
	}

	return &w, nil
}

func (s *server) renderCreate(c fiber.Ctx, status int, from string, form templates.WorkspaceForm) error {
	var origin *store.Workspace
	if from != "" {
		if w, err := s.db.Workspace(c.Context(), from); err == nil {
			origin = &w
		} else if !errors.Is(err, store.ErrWorkspaceNotFound) {
			return internalError("reading a workspace", err)
		}
	}

	l, err := s.layout(c, "Créer un espace", origin)
	if err != nil {
		return err
	}

	return s.render(c, status, templates.CreatePage(l, form))
}

func (s *server) renderRename(c fiber.Ctx, status int, w *store.Workspace, form templates.WorkspaceForm) error {
	l, err := s.layout(c, "Renommer l'espace", w)
	if err != nil {
		return err
	}

	return s.render(c, status, templates.RenamePage(l, form))
}

func (s *server) layout(c fiber.Ctx, title string, current *store.Workspace) (templates.Layout, error) {
	token, err := s.issueCSRFToken(c)
	if err != nil {
		return templates.Layout{}, internalError("issuing a CSRF token", err)
	}

	list, err := s.db.ListWorkspaces(c.Context())
	if err != nil {
		return templates.Layout{}, internalError("listing the workspaces", err)
	}

	email, _ := c.Locals(emailKey).(string)

	return templates.Layout{Title: title, Email: email, CSRFToken: token, Workspaces: list, Current: current}, nil
}

func (s *server) render(c fiber.Ctx, status int, page templ.Component) error {
	body, err := templates.Render(c.Context(), page)
	if err != nil {
		return internalError("rendering a page", err)
	}

	c.Status(status)

	return send(c, fiber.MIMETextHTMLCharsetUTF8, body)
}
