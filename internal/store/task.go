package store

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
)

// MaxTaskTitle is counted in characters, as the database counts them.
const MaxTaskTitle = 200

// TaskStatuses are the states a task can be in, in the order they are offered.
// None of them starts anything.
var TaskStatuses = []string{"draft", "ready", "canceled"}

var (
	ErrTaskTitle    = fmt.Errorf("the task title must be 1 to %d characters", MaxTaskTitle)
	ErrTaskStatus   = errors.New("the task status must be draft, ready or canceled")
	ErrTaskNotFound = errors.New("no task has this id in this workspace")
)

// Task is a piece of work that belongs to one workspace.
type Task struct {
	ID             string
	WorkspaceID    string
	Title          string
	Context        string
	Instruction    string
	ExpectedResult string
	Status         string
}

// TaskSummary is what a workspace's task list shows of a task.
type TaskSummary struct {
	ID     string
	Title  string
	Status string
}

const taskColumns = "id::text, workspace_id::text, title, context, instruction, expected_result, status"

// NormalizeTaskTitle trims a title and checks it can be stored.
func NormalizeTaskTitle(raw string) (string, error) {
	title, ok := normalizeLine(raw, MaxTaskTitle)
	if !ok {
		return "", ErrTaskTitle
	}

	return title, nil
}

// ListTasks returns a workspace's tasks, newest first, canceled ones last.
func (db *DB) ListTasks(ctx context.Context, workspaceID string) ([]TaskSummary, error) {
	var workspace pgtype.UUID
	if workspace.Scan(workspaceID) != nil {
		return nil, ErrWorkspaceNotFound
	}

	ctx, cancel := context.WithTimeout(ctx, operationTimeout)
	defer cancel()

	rows, err := db.pool.Query(ctx, `SELECT id::text, title, status FROM task WHERE workspace_id = $1
		ORDER BY status = 'canceled', created_at DESC, id`, workspace)
	if err != nil {
		return nil, db.fail("listing the tasks", err)
	}

	list, err := pgx.CollectRows(rows, pgx.RowToStructByPos[TaskSummary])
	if err != nil {
		return nil, db.fail("listing the tasks", err)
	}

	return list, nil
}

// Task returns one task of a workspace, or ErrTaskNotFound for an unknown or
// malformed id, or one that belongs to another workspace.
func (db *DB) Task(ctx context.Context, workspaceID, id string) (Task, error) {
	return db.oneTask(ctx, "reading the task", `SELECT `+taskColumns+` FROM task WHERE workspace_id = $1 AND id = $2`, workspaceID, id)
}

// CreateTask stores a new draft in a workspace, or returns ErrWorkspaceNotFound.
func (db *DB) CreateTask(ctx context.Context, workspaceID, title, taskContext, instruction, expectedResult string) (Task, error) {
	title, taskContext, instruction, expectedResult, err := normalizeTask(title, taskContext, instruction, expectedResult)
	if err != nil {
		return Task{}, err
	}
	var workspace pgtype.UUID
	if workspace.Scan(workspaceID) != nil {
		return Task{}, ErrWorkspaceNotFound
	}

	ctx, cancel := context.WithTimeout(ctx, operationTimeout)
	defer cancel()

	var t Task
	err = db.pool.QueryRow(ctx, `INSERT INTO task (workspace_id, title, context, instruction, expected_result)
		SELECT id, $2, $3, $4, $5 FROM workspace WHERE id = $1 RETURNING `+taskColumns,
		workspace, title, taskContext, instruction, expectedResult).Scan(&t.ID, &t.WorkspaceID, &t.Title, &t.Context, &t.Instruction, &t.ExpectedResult, &t.Status)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return Task{}, ErrWorkspaceNotFound
	case err != nil:
		return Task{}, db.fail("storing the task", err)
	}

	return t, nil
}

// UpdateTask changes a task's texts and status in one statement; it starts nothing.
func (db *DB) UpdateTask(ctx context.Context, workspaceID, id, title, taskContext, instruction, expectedResult, status string) (Task, error) {
	title, taskContext, instruction, expectedResult, err := normalizeTask(title, taskContext, instruction, expectedResult)
	if err != nil {
		return Task{}, err
	}
	if !slices.Contains(TaskStatuses, status) {
		return Task{}, ErrTaskStatus
	}

	return db.oneTask(ctx, "updating the task",
		`UPDATE task SET title = $3, context = $4, instruction = $5, expected_result = $6, status = $7
		WHERE workspace_id = $1 AND id = $2 RETURNING `+taskColumns,
		workspaceID, id, title, taskContext, instruction, expectedResult, status)
}

func normalizeTask(title, taskContext, instruction, expectedResult string) (string, string, string, string, error) {
	title, err := NormalizeTaskTitle(title)
	if err != nil {
		return "", "", "", "", err
	}
	if taskContext, err = NormalizeWorkspaceText(taskContext); err != nil {
		return "", "", "", "", err
	}
	if instruction, err = NormalizeWorkspaceText(instruction); err != nil {
		return "", "", "", "", err
	}
	if expectedResult, err = NormalizeWorkspaceText(expectedResult); err != nil {
		return "", "", "", "", err
	}

	return title, taskContext, instruction, expectedResult, nil
}

func (db *DB) oneTask(ctx context.Context, what, query, workspaceID, id string, args ...any) (Task, error) {
	var workspace, key pgtype.UUID
	if workspace.Scan(workspaceID) != nil || key.Scan(id) != nil {
		return Task{}, ErrTaskNotFound
	}

	ctx, cancel := context.WithTimeout(ctx, operationTimeout)
	defer cancel()

	var t Task
	err := db.pool.QueryRow(ctx, query, append([]any{workspace, key}, args...)...).
		Scan(&t.ID, &t.WorkspaceID, &t.Title, &t.Context, &t.Instruction, &t.ExpectedResult, &t.Status)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return Task{}, ErrTaskNotFound
	case err != nil:
		return Task{}, db.fail(what, err)
	}

	return t, nil
}
