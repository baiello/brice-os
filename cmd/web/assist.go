package main

import (
	"errors"
	"log"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/gofiber/fiber/v3"

	"github.com/baiello/brice-os/internal/assistant"
	"github.com/baiello/brice-os/internal/store"
	"github.com/baiello/brice-os/templates"
)

// assistTask asks the writing assistant for its next question or its proposal.
// It reads the workspace and the chosen project, and writes nothing.
func (s *server) assistTask(c fiber.Ctx) error {
	if s.cfg.assistant == nil {
		return assistError(c, fiber.StatusServiceUnavailable, "L’aide à la rédaction n’est pas configurée sur ce serveur.")
	}

	w, err := s.db.Workspace(c.Context(), c.Params("id"))
	switch {
	case errors.Is(err, store.ErrWorkspaceNotFound):
		return assistError(c, fiber.StatusNotFound, "Cet espace n’existe pas.")
	case err != nil:
		return internalError("reading a workspace", err)
	}

	in, problem := assistForm(c)
	if problem != "" {
		return assistError(c, fiber.StatusUnprocessableEntity, problem)
	}
	in.WorkspaceDescription, in.UserRole = w.Description, w.UserRoleContext

	if id := c.FormValue("project"); id != "" {
		p, err := s.db.Project(c.Context(), w.ID, id)
		switch {
		case errors.Is(err, store.ErrProjectNotFound):
			return assistError(c, fiber.StatusUnprocessableEntity, templates.ErrorProjectInvalid)
		case err != nil:
			return internalError("reading a project", err)
		}
		in.Project = p.Name
	}

	reply, err := s.cfg.assistant.Next(c.Context(), in)
	if err != nil {
		// The error names what failed, never what the provider or the user wrote.
		log.Printf("writing assistant: %v", err)

		switch {
		case errors.Is(err, assistant.ErrBusy):
			return assistError(c, fiber.StatusTooManyRequests, "L’assistant répond déjà à une autre demande. Réessayez dans un instant.")
		case errors.Is(err, assistant.ErrTimeout):
			return assistError(c, fiber.StatusGatewayTimeout, "L’assistant n’a pas répondu à temps. Réessayez.")
		}

		return assistError(c, fiber.StatusBadGateway, "L’assistant n’a pas pu répondre. Réessayez.")
	}

	return c.JSON(reply)
}

// assistForm reads the brief, the form as it stands and the exchanges so far,
// or words why they cannot be sent.
func assistForm(c fiber.Ctx) (assistant.Input, string) {
	in := assistant.Input{
		Brief: c.FormValue("brief"),
		Form: assistant.Fields{
			Title: c.FormValue("title"), Context: c.FormValue("context"),
			Instruction: c.FormValue("instruction"), ExpectedResult: c.FormValue("expected_result"),
		},
		Finish: c.FormValue("finish") == "1",
	}

	var err error
	if in.Brief, err = store.NormalizeWorkspaceText(in.Brief); err != nil {
		return in, "Le brief doit faire 2 000 caractères au plus, sans caractère de contrôle."
	}
	var ok bool
	if in.Form.Title, ok = assistLine(in.Form.Title, store.MaxTaskTitle); !ok {
		return in, "Corrigez le titre avant de lancer l’aide : une ligne de 200 caractères au plus."
	}
	for _, text := range []*string{&in.Form.Context, &in.Form.Instruction, &in.Form.ExpectedResult} {
		if *text, err = store.NormalizeWorkspaceText(*text); err != nil {
			return in, "Corrigez les champs avant de lancer l’aide : 2 000 caractères au plus chacun."
		}
	}
	if in.Brief == "" && in.Form == (assistant.Fields{}) {
		return in, "Décrivez la tâche dans le brief, ou commencez à remplir le formulaire."
	}

	args := c.Request().PostArgs()
	questions, answers := args.PeekMulti("question"), args.PeekMulti("answer")
	if len(questions) != len(answers) {
		return in, "Les réponses ne correspondent plus aux questions : recommencez l’aide."
	}
	for i := range questions {
		q, ok := assistLine(string(questions[i]), assistant.MaxQuestion)
		if !ok || q == "" {
			return in, "Les réponses ne correspondent plus aux questions : recommencez l’aide."
		}
		a, ok := assistLine(string(answers[i]), assistant.MaxAnswer)
		if !ok {
			return in, "Une réponse doit tenir sur une ligne de 500 caractères au plus."
		}
		in.Exchanges = append(in.Exchanges, assistant.Exchange{Question: q, Answer: a})
	}

	return in, ""
}

// assistLine trims a line of at most max characters, maybe empty; ok is false for a long or invalid one.
func assistLine(raw string, max int) (string, bool) {
	s := strings.TrimSpace(raw)

	return s, utf8.ValidString(s) && utf8.RuneCountInString(s) <= max && !strings.ContainsFunc(s, unicode.IsControl)
}

func assistError(c fiber.Ctx, status int, message string) error {
	return c.Status(status).JSON(fiber.Map{"error": message})
}
