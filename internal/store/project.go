package store

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
)

// MaxProjectName is counted in characters, as the database counts them.
const MaxProjectName = 80

var (
	ErrProjectName     = fmt.Errorf("the project name must be 1 to %d characters", MaxProjectName)
	ErrProjectNotFound = errors.New("no project has this id in this workspace")
)

// Project groups some of a workspace's tasks.
type Project struct {
	ID          string
	WorkspaceID string
	Name        string
}

const projectColumns = "id::text, workspace_id::text, name"

// NormalizeProjectName trims a name and checks it can be stored.
func NormalizeProjectName(raw string) (string, error) {
	name, ok := normalizeLine(raw, MaxProjectName)
	if !ok {
		return "", ErrProjectName
	}

	return name, nil
}

// ListProjects returns a workspace's projects, sorted by name.
func (db *DB) ListProjects(ctx context.Context, workspaceID string) ([]Project, error) {
	var workspace pgtype.UUID
	if workspace.Scan(workspaceID) != nil {
		return nil, ErrWorkspaceNotFound
	}

	ctx, cancel := context.WithTimeout(ctx, operationTimeout)
	defer cancel()

	rows, err := db.pool.Query(ctx, `SELECT `+projectColumns+` FROM project WHERE workspace_id = $1
		ORDER BY lower(name), name COLLATE "C", id`, workspace)
	if err != nil {
		return nil, db.fail("listing the projects", err)
	}

	list, err := pgx.CollectRows(rows, pgx.RowToStructByPos[Project])
	if err != nil {
		return nil, db.fail("listing the projects", err)
	}

	return list, nil
}

// Project returns one project of a workspace, or ErrProjectNotFound for an
// unknown or malformed id, or one that belongs to another workspace.
func (db *DB) Project(ctx context.Context, workspaceID, id string) (Project, error) {
	var workspace, key pgtype.UUID
	if workspace.Scan(workspaceID) != nil || key.Scan(id) != nil {
		return Project{}, ErrProjectNotFound
	}

	ctx, cancel := context.WithTimeout(ctx, operationTimeout)
	defer cancel()

	var p Project
	err := db.pool.QueryRow(ctx, `SELECT `+projectColumns+` FROM project WHERE workspace_id = $1 AND id = $2`, workspace, key).
		Scan(&p.ID, &p.WorkspaceID, &p.Name)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return Project{}, ErrProjectNotFound
	case err != nil:
		return Project{}, db.fail("reading the project", err)
	}

	return p, nil
}

// CreateProject stores a new project in a workspace, or returns ErrWorkspaceNotFound.
func (db *DB) CreateProject(ctx context.Context, workspaceID, name string) (Project, error) {
	name, err := NormalizeProjectName(name)
	if err != nil {
		return Project{}, err
	}
	var workspace pgtype.UUID
	if workspace.Scan(workspaceID) != nil {
		return Project{}, ErrWorkspaceNotFound
	}

	ctx, cancel := context.WithTimeout(ctx, operationTimeout)
	defer cancel()

	var p Project
	err = db.pool.QueryRow(ctx, `INSERT INTO project (workspace_id, name) SELECT id, $2 FROM workspace WHERE id = $1 RETURNING `+projectColumns,
		workspace, name).Scan(&p.ID, &p.WorkspaceID, &p.Name)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return Project{}, ErrWorkspaceNotFound
	case err != nil:
		return Project{}, db.fail("storing the project", err)
	}

	return p, nil
}

// ListProjectTasks returns a project's tasks in the order ListTasks uses.
func (db *DB) ListProjectTasks(ctx context.Context, workspaceID, projectID string) ([]TaskSummary, error) {
	var workspace, project pgtype.UUID
	if workspace.Scan(workspaceID) != nil || project.Scan(projectID) != nil {
		return nil, ErrProjectNotFound
	}

	return db.taskSummaries(ctx, `SELECT id::text, title, status, '' FROM task WHERE workspace_id = $1 AND project_id = $2
		ORDER BY status = 'canceled', created_at DESC, id`, workspace, project)
}
