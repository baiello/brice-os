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

	return s.renderTaskCreate(c, fiber.StatusOK, w, templates.TaskForm{})
}

func (s *server) createTask(c fiber.Ctx) error {
	w, err := s.db.Workspace(c.Context(), c.Params("id"))
	switch {
	case errors.Is(err, store.ErrWorkspaceNotFound):
		return fiber.ErrNotFound
	case err != nil:
		return internalError("reading a workspace", err)
	}

	form := taskForm(c)
	if form.TitleError != "" || form.ContextError != "" || form.InstructionError != "" || form.ExpectedResultError != "" {
		return s.renderTaskCreate(c, fiber.StatusUnprocessableEntity, &w, form)
	}

	t, err := s.db.CreateTask(c.Context(), w.ID, form.Title, form.Context, form.Instruction, form.ExpectedResult)
	switch {
	case errors.Is(err, store.ErrWorkspaceNotFound):
		return fiber.ErrNotFound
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

	l, err := s.layout(c, t.Title, w)
	if err != nil {
		return err
	}

	return s.render(c, fiber.StatusOK, templates.TaskPage(l, *t))
}

func (s *server) editTask(c fiber.Ctx) error {
	w, t, err := s.task(c)
	if t == nil {
		return err
	}

	return s.renderTaskEdit(c, fiber.StatusOK, w, *t, templates.TaskForm{
		Title: t.Title, Context: t.Context, Instruction: t.Instruction, ExpectedResult: t.ExpectedResult, Status: t.Status,
	})
}

func (s *server) updateTask(c fiber.Ctx) error {
	current, err := s.db.Task(c.Context(), c.Params("id"), c.Params("task"))
	switch {
	case errors.Is(err, store.ErrTaskNotFound):
		return fiber.ErrNotFound
	case err != nil:
		return internalError("reading a task", err)
	}

	form := taskForm(c)
	form.Status = c.FormValue("status")
	if !slices.Contains(store.TaskStatuses, form.Status) {
		form.Status, form.StatusError = "", templates.ErrorStatusMissing
	}
	if form.TitleError != "" || form.StatusError != "" || form.ContextError != "" || form.InstructionError != "" || form.ExpectedResultError != "" {
		w, err := s.db.Workspace(c.Context(), current.WorkspaceID)
		if err != nil {
			return internalError("reading a workspace", err)
		}

		return s.renderTaskEdit(c, fiber.StatusUnprocessableEntity, &w, current, form)
	}

	t, err := s.db.UpdateTask(c.Context(), current.WorkspaceID, current.ID, form.Title, form.Context, form.Instruction, form.ExpectedResult, form.Status)
	switch {
	case errors.Is(err, store.ErrTaskNotFound):
		return fiber.ErrNotFound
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

func (s *server) renderTaskCreate(c fiber.Ctx, status int, w *store.Workspace, form templates.TaskForm) error {
	l, err := s.layout(c, "Nouvelle tâche", w)
	if err != nil {
		return err
	}

	return s.render(c, status, templates.TaskCreatePage(l, form))
}

func (s *server) renderTaskEdit(c fiber.Ctx, status int, w *store.Workspace, t store.Task, form templates.TaskForm) error {
	l, err := s.layout(c, "Modifier la tâche", w)
	if err != nil {
		return err
	}

	return s.render(c, status, templates.TaskEditPage(l, t, form))
}

func taskURL(t store.Task) string { return "/workspaces/" + t.WorkspaceID + "/tasks/" + t.ID }
