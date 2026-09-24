package main

import (
	"errors"

	"github.com/gofiber/fiber/v3"

	"github.com/baiello/brice-os/internal/store"
	"github.com/baiello/brice-os/templates"
)

func (s *server) newProject(c fiber.Ctx) error {
	w, err := s.workspace(c, c.Params("id"))
	if w == nil {
		return err
	}

	return s.renderProjectCreate(c, fiber.StatusOK, w, templates.ProjectForm{})
}

func (s *server) createProject(c fiber.Ctx) error {
	w, err := s.db.Workspace(c.Context(), c.Params("id"))
	switch {
	case errors.Is(err, store.ErrWorkspaceNotFound):
		return fiber.ErrNotFound
	case err != nil:
		return internalError("reading a workspace", err)
	}

	form := templates.ProjectForm{Name: c.FormValue("name")}
	_, err = store.NormalizeProjectName(form.Name)
	form.NameError = lineError(form.Name, err, store.MaxProjectName, templates.ErrorNameMissing, templates.ErrorNameTooLong, templates.ErrorNameInvalid)
	if form.NameError != "" {
		return s.renderProjectCreate(c, fiber.StatusUnprocessableEntity, &w, form)
	}

	p, err := s.db.CreateProject(c.Context(), w.ID, form.Name)
	switch {
	case errors.Is(err, store.ErrWorkspaceNotFound):
		return fiber.ErrNotFound
	case err != nil:
		return internalError("creating a project", err)
	}

	return c.Redirect().Status(fiber.StatusSeeOther).To(projectURL(p))
}

func (s *server) showProject(c fiber.Ctx) error {
	w, err := s.workspace(c, c.Params("id"))
	if w == nil {
		return err
	}

	p, err := s.db.Project(c.Context(), w.ID, c.Params("project"))
	switch {
	case errors.Is(err, store.ErrProjectNotFound):
		return fiber.ErrNotFound
	case err != nil:
		return internalError("reading a project", err)
	}

	tasks, err := s.db.ListProjectTasks(c.Context(), w.ID, p.ID)
	if err != nil {
		return internalError("listing the project's tasks", err)
	}

	l, err := s.layout(c, p.Name, w)
	if err != nil {
		return err
	}

	return s.render(c, fiber.StatusOK, templates.ProjectPage(l, p, tasks))
}

func (s *server) renderProjectCreate(c fiber.Ctx, status int, w *store.Workspace, form templates.ProjectForm) error {
	l, err := s.layout(c, "Nouveau projet", w)
	if err != nil {
		return err
	}

	return s.render(c, status, templates.ProjectCreatePage(l, form))
}

func projectURL(p store.Project) string { return "/workspaces/" + p.WorkspaceID + "/projects/" + p.ID }
