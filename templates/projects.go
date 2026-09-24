package templates

import "github.com/baiello/brice-os/internal/store"

// ProjectForm is the state of the project create form.
type ProjectForm struct {
	Name      string
	NameError string
}

func projectPath(p store.Project) string { return "/workspaces/" + p.WorkspaceID + "/projects/" + p.ID }
