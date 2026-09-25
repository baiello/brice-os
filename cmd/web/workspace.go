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

// signedIn guards every workspace, project and task route: forms must come from this site with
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
	l, err := s.layout(c, "Espaces", nil)
	if err != nil {
		return err
	}
	l.InDirectory = true

	if l.Workspaces, err = s.db.ListWorkspaces(c.Context()); err != nil {
		return internalError("listing the workspaces", err)
	}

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

	projects, err := s.db.ListProjects(c.Context(), w.ID)
	if err != nil {
		return internalError("listing the projects", err)
	}

	tasks, err := s.db.ListTasks(c.Context(), w.ID)
	if err != nil {
		return internalError("listing the tasks", err)
	}

	return s.render(c, fiber.StatusOK, templates.WorkspacePage(l, *w, projects, tasks))
}

func (s *server) newWorkspace(c fiber.Ctx) error {
	return s.renderCreate(c, fiber.StatusOK, c.Query("from"), templates.WorkspaceForm{})
}

func (s *server) createWorkspace(c fiber.Ctx) error {
	form := templates.WorkspaceForm{
		Name: c.FormValue("name"), Type: c.FormValue("type"),
		Description: c.FormValue("description"), UserRoleContext: c.FormValue("user_role_context"),
	}

	_, err := store.NormalizeWorkspaceName(form.Name)
	form.NameError = nameError(form.Name, err)
	if !slices.Contains(store.WorkspaceTypes, form.Type) {
		form.Type, form.TypeError = "", templates.ErrorTypeMissing
	}
	_, err = store.NormalizeWorkspaceText(form.Description)
	form.DescriptionError = textError(err)
	_, err = store.NormalizeWorkspaceText(form.UserRoleContext)
	form.UserRoleContextError = textError(err)
	if form.NameError != "" || form.TypeError != "" || form.DescriptionError != "" || form.UserRoleContextError != "" {
		return s.renderCreate(c, fiber.StatusUnprocessableEntity, c.FormValue("from"), form)
	}

	if _, err := s.db.CreateWorkspace(c.Context(), form.Name, form.Type, form.Description, form.UserRoleContext); err != nil {
		return internalError("creating a workspace", err)
	}

	return c.Redirect().Status(fiber.StatusSeeOther).To("/")
}

func (s *server) editWorkspace(c fiber.Ctx) error {
	w, err := s.workspace(c, c.Params("id"))
	if w == nil {
		return err
	}

	return s.renderEdit(c, fiber.StatusOK, w, templates.WorkspaceForm{
		Name: w.Name, Description: w.Description, UserRoleContext: w.UserRoleContext,
	})
}

func (s *server) updateWorkspace(c fiber.Ctx) error {
	current, err := s.db.Workspace(c.Context(), c.Params("id"))
	switch {
	case errors.Is(err, store.ErrWorkspaceNotFound):
		return fiber.ErrNotFound
	case err != nil:
		return internalError("reading a workspace", err)
	}

	form := templates.WorkspaceForm{
		Name: c.FormValue("name"), Description: c.FormValue("description"), UserRoleContext: c.FormValue("user_role_context"),
	}
	_, err = store.NormalizeWorkspaceName(form.Name)
	form.NameError = nameError(form.Name, err)
	_, err = store.NormalizeWorkspaceText(form.Description)
	form.DescriptionError = textError(err)
	_, err = store.NormalizeWorkspaceText(form.UserRoleContext)
	form.UserRoleContextError = textError(err)
	if form.NameError != "" || form.DescriptionError != "" || form.UserRoleContextError != "" {
		return s.renderEdit(c, fiber.StatusUnprocessableEntity, &current, form)
	}

	w, err := s.db.UpdateWorkspace(c.Context(), current.ID, form.Name, form.Description, form.UserRoleContext)
	switch {
	case errors.Is(err, store.ErrWorkspaceNotFound):
		return fiber.ErrNotFound
	case err != nil:
		return internalError("updating a workspace", err)
	}

	return c.Redirect().Status(fiber.StatusSeeOther).To("/workspaces/" + w.ID)
}

func nameError(raw string, err error) string {
	return lineError(raw, err, store.MaxWorkspaceName, templates.ErrorNameMissing, templates.ErrorNameTooLong, templates.ErrorNameInvalid)
}

// lineError words why a single-line field was refused.
func lineError(raw string, err error, max int, missing, tooLong, invalid string) string {
	switch {
	case err == nil:
		return ""
	case strings.TrimSpace(raw) == "":
		return missing
	case utf8.RuneCountInString(strings.TrimSpace(raw)) > max:
		return tooLong
	}

	return invalid
}

func textError(err error) string {
	switch {
	case err == nil:
		return ""
	case errors.Is(err, store.ErrWorkspaceTextTooLong):
		return templates.ErrorTextTooLong
	}

	return templates.ErrorTextInvalid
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

func (s *server) renderEdit(c fiber.Ctx, status int, w *store.Workspace, form templates.WorkspaceForm) error {
	l, err := s.layout(c, "Modifier l’espace", w)
	if err != nil {
		return err
	}

	return s.render(c, status, templates.EditPage(l, form))
}

func (s *server) layout(c fiber.Ctx, title string, current *store.Workspace) (templates.Layout, error) {
	token, err := s.issueCSRFToken(c)
	if err != nil {
		return templates.Layout{}, internalError("issuing a CSRF token", err)
	}

	email, _ := c.Locals(emailKey).(string)

	return templates.Layout{Title: title, Email: email, CSRFToken: token, Current: current, Version: s.cfg.version}, nil
}

func (s *server) render(c fiber.Ctx, status int, page templ.Component) error {
	body, err := templates.Render(c.Context(), page)
	if err != nil {
		return internalError("rendering a page", err)
	}

	c.Status(status)

	return send(c, fiber.MIMETextHTMLCharsetUTF8, body)
}
