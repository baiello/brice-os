package templates

import "github.com/baiello/brice-os/internal/store"

// TaskForm is the state of the task create and edit forms.
type TaskForm struct {
	Title          string
	Context        string
	Instruction    string
	ExpectedResult string
	Status         string
	ProjectID      string

	TitleError          string
	ContextError        string
	InstructionError    string
	ExpectedResultError string
	StatusError         string
	ProjectError        string
}

// Task form errors, worded for the field they sit under.
const (
	ErrorTitleMissing   = "Indiquez un titre."
	ErrorTitleTooLong   = "200 caractères maximum."
	ErrorTitleInvalid   = "Titre invalide."
	ErrorStatusMissing  = "Choisissez un statut."
	ErrorProjectInvalid = "Choisissez un projet de cet espace."
	ErrorReadyMissing   = "Requis pour une tâche prête."
)

const readyTextHint = "Requis pour Prête · 2 000 caractères max."

var statusLabels = map[string]string{"draft": "Brouillon", "ready": "Prête", "canceled": "Annulée"}

func taskPath(t store.Task) string { return "/workspaces/" + t.WorkspaceID + "/tasks/" + t.ID }

// taskOrigin is where the task create form goes back to: the chosen project, or the workspace.
func (l Layout) taskOrigin(f TaskForm, projects []store.Project) link {
	for _, p := range projects {
		if p.ID == f.ProjectID {
			return link{projectPath(p), p.Name}
		}
	}

	return link{workspacePath(*l.Current), l.Current.Name}
}
