package templates

import "github.com/baiello/brice-os/internal/store"

// TaskForm is the state of the task create and edit forms.
type TaskForm struct {
	Title          string
	Context        string
	Instruction    string
	ExpectedResult string
	Status         string

	TitleError          string
	ContextError        string
	InstructionError    string
	ExpectedResultError string
	StatusError         string
}

// Task form errors, worded for the field they sit under.
const (
	ErrorTitleMissing  = "Indiquez un titre."
	ErrorTitleTooLong  = "200 caractères maximum."
	ErrorTitleInvalid  = "Titre invalide."
	ErrorStatusMissing = "Choisissez un statut."
)

var statusLabels = map[string]string{"draft": "Brouillon", "ready": "Prête", "canceled": "Annulée"}

func taskPath(t store.Task) string { return "/workspaces/" + t.WorkspaceID + "/tasks/" + t.ID }
