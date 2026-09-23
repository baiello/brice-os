package store

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
)

// MaxWorkspaceName is counted in characters, as the database counts it.
const MaxWorkspaceName = 80

// WorkspaceTypes are the kinds a workspace can be, in the order they are offered.
var WorkspaceTypes = []string{"personal", "company", "client"}

var (
	ErrWorkspaceName     = fmt.Errorf("the workspace name must be 1 to %d characters", MaxWorkspaceName)
	ErrWorkspaceType     = errors.New("the workspace type must be personal, company or client")
	ErrWorkspaceNotFound = errors.New("no workspace has this id")
)

// Workspace is a named space of a given type; the type is descriptive only.
type Workspace struct {
	ID   string
	Name string
	Type string
}

// NormalizeWorkspaceName trims a name and checks it can be stored.
func NormalizeWorkspaceName(raw string) (string, error) {
	name := strings.TrimSpace(raw)
	if name == "" || !utf8.ValidString(name) || utf8.RuneCountInString(name) > MaxWorkspaceName {
		return "", ErrWorkspaceName
	}
	if strings.IndexFunc(name, unicode.IsControl) >= 0 {
		return "", ErrWorkspaceName
	}

	return name, nil
}

// ListWorkspaces returns every workspace, personal then company then client,
// each sorted by name.
func (db *DB) ListWorkspaces(ctx context.Context) ([]Workspace, error) {
	ctx, cancel := context.WithTimeout(ctx, operationTimeout)
	defer cancel()

	rows, err := db.pool.Query(ctx, `SELECT id::text, name, type FROM workspace
		ORDER BY CASE type WHEN 'personal' THEN 0 WHEN 'company' THEN 1 ELSE 2 END, lower(name), name COLLATE "C", id`)
	if err != nil {
		return nil, db.fail("listing the workspaces", err)
	}

	list, err := pgx.CollectRows(rows, pgx.RowToStructByPos[Workspace])
	if err != nil {
		return nil, db.fail("listing the workspaces", err)
	}

	return list, nil
}

// Workspace returns one workspace, or ErrWorkspaceNotFound for an unknown or
// malformed id.
func (db *DB) Workspace(ctx context.Context, id string) (Workspace, error) {
	return db.oneWorkspace(ctx, "reading the workspace", `SELECT id::text, name, type FROM workspace WHERE id = $1`, id)
}

// CreateWorkspace stores a new workspace.
func (db *DB) CreateWorkspace(ctx context.Context, name, kind string) (Workspace, error) {
	name, err := NormalizeWorkspaceName(name)
	if err != nil {
		return Workspace{}, err
	}
	if !slices.Contains(WorkspaceTypes, kind) {
		return Workspace{}, ErrWorkspaceType
	}

	ctx, cancel := context.WithTimeout(ctx, operationTimeout)
	defer cancel()

	w := Workspace{Name: name, Type: kind}
	if err := db.pool.QueryRow(ctx, `INSERT INTO workspace (name, type) VALUES ($1, $2) RETURNING id::text`, name, kind).Scan(&w.ID); err != nil {
		return Workspace{}, db.fail("storing the workspace", err)
	}

	return w, nil
}

// RenameWorkspace changes a workspace's name; its type stays.
func (db *DB) RenameWorkspace(ctx context.Context, id, name string) (Workspace, error) {
	name, err := NormalizeWorkspaceName(name)
	if err != nil {
		return Workspace{}, err
	}

	return db.oneWorkspace(ctx, "renaming the workspace",
		`UPDATE workspace SET name = $2 WHERE id = $1 RETURNING id::text, name, type`, id, name)
}

func (db *DB) oneWorkspace(ctx context.Context, what, query, id string, args ...any) (Workspace, error) {
	var key pgtype.UUID
	if key.Scan(id) != nil {
		return Workspace{}, ErrWorkspaceNotFound
	}

	ctx, cancel := context.WithTimeout(ctx, operationTimeout)
	defer cancel()

	var w Workspace
	err := db.pool.QueryRow(ctx, query, append([]any{key}, args...)...).Scan(&w.ID, &w.Name, &w.Type)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return Workspace{}, ErrWorkspaceNotFound
	case err != nil:
		return Workspace{}, db.fail(what, err)
	}

	return w, nil
}
