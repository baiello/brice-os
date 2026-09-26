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

// MaxWorkspaceName and MaxWorkspaceText are counted in characters, as the
// database counts them.
const (
	MaxWorkspaceName = 80
	MaxWorkspaceText = 2000
)

// WorkspaceTypes are the kinds a workspace can be, in the order they are offered.
var WorkspaceTypes = []string{"personal", "company", "client"}

var (
	ErrWorkspaceName     = fmt.Errorf("the workspace name must be 1 to %d characters", MaxWorkspaceName)
	ErrWorkspaceType     = errors.New("the workspace type must be personal, company or client")
	ErrWorkspaceNotFound = errors.New("no workspace has this id")

	ErrWorkspaceTextTooLong = fmt.Errorf("a workspace text must be at most %d characters", MaxWorkspaceText)
	ErrWorkspaceTextInvalid = errors.New("a workspace text must be valid UTF-8 without control characters")
)

// Workspace is a named space of a given type; the type is descriptive only.
type Workspace struct {
	ID              string
	Name            string
	Type            string
	Description     string
	UserRoleContext string
}

// WorkspaceSummary is what the directory shows of a workspace.
type WorkspaceSummary struct {
	ID   string
	Name string
	Type string
}

const workspaceColumns = "id::text, name, type, description, user_role_context"

// NormalizeWorkspaceName trims a name and checks it can be stored.
func NormalizeWorkspaceName(raw string) (string, error) {
	name, ok := normalizeLine(raw, MaxWorkspaceName)
	if !ok {
		return "", ErrWorkspaceName
	}

	return name, nil
}

// normalizeLine trims a single line of 1 to max characters, refusing control characters.
func normalizeLine(raw string, max int) (string, bool) {
	line := strings.TrimSpace(raw)
	if line == "" || !utf8.ValidString(line) || utf8.RuneCountInString(line) > max {
		return "", false
	}

	return line, strings.IndexFunc(line, unicode.IsControl) < 0
}

// NormalizeWorkspaceText unifies line endings, trims, and allows only \n and \t as control characters.
func NormalizeWorkspaceText(raw string) (string, error) {
	if !utf8.ValidString(raw) {
		return "", ErrWorkspaceTextInvalid
	}
	text := strings.TrimSpace(strings.NewReplacer("\r\n", "\n", "\r", "\n").Replace(raw))
	if strings.IndexFunc(text, func(r rune) bool { return unicode.IsControl(r) && r != '\n' && r != '\t' }) >= 0 {
		return "", ErrWorkspaceTextInvalid
	}
	if utf8.RuneCountInString(text) > MaxWorkspaceText {
		return "", ErrWorkspaceTextTooLong
	}

	return text, nil
}

// ListWorkspaces returns every workspace, personal then company then client,
// each sorted by name.
func (db *DB) ListWorkspaces(ctx context.Context) ([]WorkspaceSummary, error) {
	ctx, cancel := context.WithTimeout(ctx, operationTimeout)
	defer cancel()

	rows, err := db.pool.Query(ctx, `SELECT id::text, name, type FROM workspace
		ORDER BY CASE type WHEN 'personal' THEN 0 WHEN 'company' THEN 1 ELSE 2 END, lower(name), name COLLATE "C", id`)
	if err != nil {
		return nil, db.fail("listing the workspaces", err)
	}

	list, err := pgx.CollectRows(rows, pgx.RowToStructByPos[WorkspaceSummary])
	if err != nil {
		return nil, db.fail("listing the workspaces", err)
	}

	return list, nil
}

// Workspace returns one workspace, or ErrWorkspaceNotFound for an unknown or
// malformed id.
func (db *DB) Workspace(ctx context.Context, id string) (Workspace, error) {
	return db.oneWorkspace(ctx, "reading the workspace", `SELECT `+workspaceColumns+` FROM workspace WHERE id = $1`, id)
}

// CreateWorkspace stores a new workspace and its texts in one statement.
func (db *DB) CreateWorkspace(ctx context.Context, name, kind, description, userRoleContext string) (Workspace, error) {
	name, err := NormalizeWorkspaceName(name)
	if err != nil {
		return Workspace{}, err
	}
	if !slices.Contains(WorkspaceTypes, kind) {
		return Workspace{}, ErrWorkspaceType
	}
	if description, err = NormalizeWorkspaceText(description); err != nil {
		return Workspace{}, err
	}
	if userRoleContext, err = NormalizeWorkspaceText(userRoleContext); err != nil {
		return Workspace{}, err
	}

	ctx, cancel := context.WithTimeout(ctx, operationTimeout)
	defer cancel()

	w := Workspace{Name: name, Type: kind, Description: description, UserRoleContext: userRoleContext}
	if err := db.pool.QueryRow(ctx, `INSERT INTO workspace (name, type, description, user_role_context) VALUES ($1, $2, $3, $4) RETURNING id::text`,
		name, kind, description, userRoleContext).Scan(&w.ID); err != nil {
		return Workspace{}, db.fail("storing the workspace", err)
	}

	return w, nil
}

// UpdateWorkspace changes a workspace's name and texts in one statement; its type stays.
func (db *DB) UpdateWorkspace(ctx context.Context, id, name, description, userRoleContext string) (Workspace, error) {
	name, err := NormalizeWorkspaceName(name)
	if err != nil {
		return Workspace{}, err
	}
	if description, err = NormalizeWorkspaceText(description); err != nil {
		return Workspace{}, err
	}
	if userRoleContext, err = NormalizeWorkspaceText(userRoleContext); err != nil {
		return Workspace{}, err
	}

	return db.oneWorkspace(ctx, "updating the workspace",
		`UPDATE workspace SET name = $2, description = $3, user_role_context = $4 WHERE id = $1 RETURNING `+workspaceColumns,
		id, name, description, userRoleContext)
}

func (db *DB) oneWorkspace(ctx context.Context, what, query, id string, args ...any) (Workspace, error) {
	var key pgtype.UUID
	if key.Scan(id) != nil {
		return Workspace{}, ErrWorkspaceNotFound
	}

	ctx, cancel := context.WithTimeout(ctx, operationTimeout)
	defer cancel()

	var w Workspace
	err := db.pool.QueryRow(ctx, query, append([]any{key}, args...)...).Scan(&w.ID, &w.Name, &w.Type, &w.Description, &w.UserRoleContext)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return Workspace{}, ErrWorkspaceNotFound
	case err != nil:
		return Workspace{}, db.fail(what, err)
	}

	return w, nil
}
