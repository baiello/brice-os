package main

import (
	"errors"
	"slices"

	"github.com/gofiber/fiber/v3"

	"github.com/baiello/brice-os/internal/store"
	"github.com/baiello/brice-os/templates"
)

func (s *server) newTask(c fiber.Ctx) error {
	w, err := s.workspace(c, c.Params("id"))
	if w == nil {
		return err
	}

	projects, err := s.db.ListProjects(c.Context(), w.ID)
	if err != nil {
		return internalError("listing the projects", err)
	}

	// A project page opens the form with its project chosen; any other is ignored.
	form := templates.TaskForm{ProjectID: c.Query("project")}
	chooseProject(&form, projects)
	form.ProjectError = ""

	return s.renderTaskCreate(c, fiber.StatusOK, w, form, projects)
}

func (s *server) createTask(c fiber.Ctx) error {
	w, err := s.db.Workspace(c.Context(), c.Params("id"))
	switch {
	case errors.Is(err, store.ErrWorkspaceNotFound):
		return fiber.ErrNotFound
	case err != nil:
		return internalError("reading a workspace", err)
	}

	projects, err := s.db.ListProjects(c.Context(), w.ID)
	if err != nil {
		return internalError("listing the projects", err)
	}

	form := taskForm(c)
	chooseProject(&form, projects)
	if form.TitleError != "" || form.ProjectError != "" || form.ContextError != "" || form.InstructionError != "" || form.ExpectedResultError != "" {
		return s.renderTaskCreate(c, fiber.StatusUnprocessableEntity, &w, form, projects)
	}

	t, err := s.db.CreateTask(c.Context(), w.ID, form.Title, form.Context, form.Instruction, form.ExpectedResult, form.ProjectID)
	switch {
	case errors.Is(err, store.ErrWorkspaceNotFound):
		return fiber.ErrNotFound
	case errors.Is(err, store.ErrProjectNotFound):
		form.ProjectID, form.ProjectError = "", templates.ErrorProjectInvalid

		return s.renderTaskCreate(c, fiber.StatusUnprocessableEntity, &w, form, projects)
	case err != nil:
		return internalError("creating a task", err)
	}

	return c.Redirect().Status(fiber.StatusSeeOther).To(taskURL(t))
}

func (s *server) showTask(c fiber.Ctx) error {
	w, t, err := s.task(c)
	if t == nil {
		return err
	}

	var project *store.Project
	if t.ProjectID != "" {
		p, err := s.db.Project(c.Context(), w.ID, t.ProjectID)
		if err != nil {
			return internalError("reading a task's project", err)
		}
		project = &p
	}

	l, err := s.layout(c, t.Title, w)
	if err != nil {
		return err
	}

	return s.render(c, fiber.StatusOK, templates.TaskPage(l, *t, project))
}

func (s *server) editTask(c fiber.Ctx) error {
	w, t, err := s.task(c)
	if t == nil {
		return err
	}

	projects, err := s.db.ListProjects(c.Context(), w.ID)
	if err != nil {
		return internalError("listing the projects", err)
	}

	return s.renderTaskEdit(c, fiber.StatusOK, w, *t, templates.TaskForm{
		Title: t.Title, Context: t.Context, Instruction: t.Instruction, ExpectedResult: t.ExpectedResult, Status: t.Status, ProjectID: t.ProjectID,
	}, projects)
}

func (s *server) updateTask(c fiber.Ctx) error {
	current, err := s.db.Task(c.Context(), c.Params("id"), c.Params("task"))
	switch {
	case errors.Is(err, store.ErrTaskNotFound):
		return fiber.ErrNotFound
	case err != nil:
		return internalError("reading a task", err)
	}

	projects, err := s.db.ListProjects(c.Context(), current.WorkspaceID)
	if err != nil {
		return internalError("listing the projects", err)
	}

	form := taskForm(c)
	form.Status = c.FormValue("status")
	if !slices.Contains(store.TaskStatuses, form.Status) {
		form.Status, form.StatusError = "", templates.ErrorStatusMissing
	}
	if form.Status == "ready" {
		requireReadyTexts(&form)
	}
	chooseProject(&form, projects)
	if form.TitleError != "" || form.StatusError != "" || form.ProjectError != "" || form.ContextError != "" || form.InstructionError != "" || form.ExpectedResultError != "" {
		return s.refuseTaskEdit(c, current, form, projects)
	}

	t, err := s.db.UpdateTask(c.Context(), current.WorkspaceID, current.ID, form.Title, form.Context, form.Instruction, form.ExpectedResult, form.Status, form.ProjectID)
	switch {
	case errors.Is(err, store.ErrTaskNotFound):
		return fiber.ErrNotFound
	case errors.Is(err, store.ErrProjectNotFound):
		form.ProjectID, form.ProjectError = "", templates.ErrorProjectInvalid

		return s.refuseTaskEdit(c, current, form, projects)
	case errors.Is(err, store.ErrTaskIncomplete):
		requireReadyTexts(&form)

		return s.refuseTaskEdit(c, current, form, projects)
	case err != nil:
		return internalError("updating a task", err)
	}

	return c.Redirect().Status(fiber.StatusSeeOther).To(taskURL(t))
}

// taskForm reads and checks the fields both task forms share; the status is the edit's alone.
func taskForm(c fiber.Ctx) templates.TaskForm {
	form := templates.TaskForm{
		Title: c.FormValue("title"), Context: c.FormValue("context"),
		Instruction: c.FormValue("instruction"), ExpectedResult: c.FormValue("expected_result"),
		ProjectID: c.FormValue("project"),
	}

	_, err := store.NormalizeTaskTitle(form.Title)
	form.TitleError = lineError(form.Title, err, store.MaxTaskTitle, templates.ErrorTitleMissing, templates.ErrorTitleTooLong, templates.ErrorTitleInvalid)
	_, err = store.NormalizeWorkspaceText(form.Context)
	form.ContextError = textError(err)
	_, err = store.NormalizeWorkspaceText(form.Instruction)
	form.InstructionError = textError(err)
	_, err = store.NormalizeWorkspaceText(form.ExpectedResult)
	form.ExpectedResultError = textError(err)

	return form
}

// requireReadyTexts refuses each text a ready task cannot leave empty, unless it is already refused.
func requireReadyTexts(form *templates.TaskForm) {
	require := func(raw string, fieldError *string) {
		if text, _ := store.NormalizeWorkspaceText(raw); *fieldError == "" && text == "" {
			*fieldError = templates.ErrorReadyMissing
		}
	}
	require(form.Context, &form.ContextError)
	require(form.Instruction, &form.InstructionError)
	require(form.ExpectedResult, &form.ExpectedResultError)
}

// chooseProject refuses a project that is not one of the workspace's; empty is none.
func chooseProject(form *templates.TaskForm, projects []store.Project) {
	if form.ProjectID != "" && !slices.ContainsFunc(projects, func(p store.Project) bool { return p.ID == form.ProjectID }) {
		form.ProjectID, form.ProjectError = "", templates.ErrorProjectInvalid
	}
}

// task loads the task a URL names inside its workspace, or answers for the
// caller with nil: an unknown workspace sends the visitor back to the
// directory, and an unknown task, or one of another workspace, is not found.
func (s *server) task(c fiber.Ctx) (*store.Workspace, *store.Task, error) {
	w, err := s.workspace(c, c.Params("id"))
	if w == nil {
		return nil, nil, err
	}

	t, err := s.db.Task(c.Context(), w.ID, c.Params("task"))
	switch {
	case errors.Is(err, store.ErrTaskNotFound):
		return nil, nil, fiber.ErrNotFound
	case err != nil:
		return nil, nil, internalError("reading a task", err)
	}

	return w, &t, nil
}

func (s *server) renderTaskCreate(c fiber.Ctx, status int, w *store.Workspace, form templates.TaskForm, projects []store.Project) error {
	l, err := s.layout(c, "Nouvelle tâche", w)
	if err != nil {
		return err
	}

	return s.render(c, status, templates.TaskCreatePage(l, form, projects, s.cfg.assistant != nil))
}

func (s *server) refuseTaskEdit(c fiber.Ctx, current store.Task, form templates.TaskForm, projects []store.Project) error {
	w, err := s.db.Workspace(c.Context(), current.WorkspaceID)
	if err != nil {
		return internalError("reading a workspace", err)
	}

	return s.renderTaskEdit(c, fiber.StatusUnprocessableEntity, &w, current, form, projects)
}

func (s *server) renderTaskEdit(c fiber.Ctx, status int, w *store.Workspace, t store.Task, form templates.TaskForm, projects []store.Project) error {
	l, err := s.layout(c, "Modifier la tâche", w)
	if err != nil {
		return err
	}

	return s.render(c, status, templates.TaskEditPage(l, t, form, projects))
}

func taskURL(t store.Task) string { return "/workspaces/" + t.WorkspaceID + "/tasks/" + t.ID }
