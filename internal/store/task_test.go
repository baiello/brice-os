package store

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
)

func twoWorkspaces(t *testing.T, db *DB) (Workspace, Workspace) {
	t.Helper()

	ctx := context.Background()
	kocoa, err := db.CreateWorkspace(ctx, "Kocoa", "company", "", "")
	if err != nil {
		t.Fatalf("CreateWorkspace: %v", err)
	}
	other, err := db.CreateWorkspace(ctx, "Autre", "client", "", "")
	if err != nil {
		t.Fatalf("CreateWorkspace: %v", err)
	}

	return kocoa, other
}

func TestTasksAreCreatedAsDraftsReadAndEdited(t *testing.T) {
	dsn := testDSN(t)
	db := openTestDB(t, dsn)
	ctx := context.Background()
	if err := db.MigrateUp(ctx); err != nil {
		t.Fatalf("MigrateUp: %v", err)
	}
	kocoa, _ := twoWorkspaces(t, db)

	if list, err := db.ListTasks(ctx, kocoa.ID); err != nil || len(list) != 0 {
		t.Fatalf("ListTasks on a new workspace = %v, %v; want none", list, err)
	}

	created, err := db.CreateTask(ctx, kocoa.ID, "  Préparer la synthèse \t", "\r\nLe point mensuel\ra eu lieu ", " Rassembler\r\nles décisions\r ", "", "")
	if err != nil {
		t.Fatalf("CreateTask: %v", err)
	}
	want := Task{ID: created.ID, WorkspaceID: kocoa.ID, Title: "Préparer la synthèse", Context: "Le point mensuel\na eu lieu", Instruction: "Rassembler\nles décisions", Status: "draft"}
	if created.ID == "" || created != want {
		t.Fatalf("CreateTask = %+v, want %+v", created, want)
	}

	// A second pool is a restart: what was created is stored, not held.
	db = openTestDB(t, dsn)
	if got, err := db.Task(ctx, kocoa.ID, created.ID); err != nil || got != want {
		t.Fatalf("Task after a restart = %+v, %v; want %+v", got, err, want)
	}

	for _, status := range []string{"ready", "canceled", "draft", "ready"} {
		got, err := db.UpdateTask(ctx, kocoa.ID, created.ID, " Synthèse ", " Un client\r\nexigeant ", " Lire\r\n", "\tUne note\n", status, "")
		if err != nil {
			t.Fatalf("UpdateTask to %s: %v", status, err)
		}
		want = Task{ID: created.ID, WorkspaceID: kocoa.ID, Title: "Synthèse", Context: "Un client\nexigeant", Instruction: "Lire", ExpectedResult: "Une note", Status: status}
		if got != want {
			t.Errorf("UpdateTask to %s = %+v, want %+v", status, got, want)
		}
	}
	if got, _ := openTestDB(t, dsn).Task(ctx, kocoa.ID, created.ID); got != want {
		t.Errorf("the edit was not stored: %+v", got)
	}

	// An empty context clears the stored one.
	got, err := db.UpdateTask(ctx, kocoa.ID, created.ID, "Synthèse", " \r\n ", "", "", "draft", "")
	if err != nil || got.Context != "" {
		t.Errorf("clearing the context = %+v, %v; want an empty context", got, err)
	}
}

func TestTasksAreListedNewestFirstWithCanceledLast(t *testing.T) {
	db := migratedDB(t)
	ctx := context.Background()
	kocoa, other := twoWorkspaces(t, db)

	ids := map[string]string{}
	for _, title := range []string{"Première", "Annulée tôt", "Deuxième", "Annulée tard", "Troisième"} {
		task, err := db.CreateTask(ctx, kocoa.ID, title, "", "", "", "")
		if err != nil {
			t.Fatalf("CreateTask(%q): %v", title, err)
		}
		ids[title] = task.ID
	}
	if _, err := db.CreateTask(ctx, other.ID, "Ailleurs", "", "", "", ""); err != nil {
		t.Fatalf("CreateTask elsewhere: %v", err)
	}
	for _, title := range []string{"Annulée tôt", "Annulée tard"} {
		if _, err := db.UpdateTask(ctx, kocoa.ID, ids[title], title, "", "", "", "canceled", ""); err != nil {
			t.Fatalf("UpdateTask: %v", err)
		}
	}
	if _, err := db.UpdateTask(ctx, kocoa.ID, ids["Première"], "Première", "Contexte", "Consigne", "Résultat", "ready", ""); err != nil {
		t.Fatalf("UpdateTask: %v", err)
	}

	list, err := db.ListTasks(ctx, kocoa.ID)
	if err != nil {
		t.Fatalf("ListTasks: %v", err)
	}
	var titles []string
	for _, task := range list {
		titles = append(titles, task.Title)
	}
	if want := []string{"Troisième", "Deuxième", "Première", "Annulée tard", "Annulée tôt"}; !slices.Equal(titles, want) {
		t.Errorf("ListTasks = %q, want %q", titles, want)
	}
	if list[2].Status != "ready" || list[3].Status != "canceled" || list[0].ID != ids["Troisième"] {
		t.Errorf("ListTasks lost a status or id: %+v", list)
	}
}

func TestTaskTitlesTextsAndStatusesAreValidated(t *testing.T) {
	db := migratedDB(t)
	ctx := context.Background()
	kocoa, _ := twoWorkspaces(t, db)

	long := strings.Repeat("é", MaxTaskTitle)
	astral := strings.Repeat("A", MaxTaskTitle-1) + "😀"
	full := strings.Repeat("😀", MaxWorkspaceText)
	for _, title := range []string{long, astral, "a" + strings.Repeat(" ", 3) + "b"} {
		if _, err := db.CreateTask(ctx, kocoa.ID, title, full, full, full, ""); err != nil {
			t.Errorf("CreateTask with the title %.12q and three full texts: %v", title, err)
		}
	}

	for _, tc := range []struct {
		title, context, instruction, result string
		want                                error
	}{
		{"", "", "", "", ErrTaskTitle},
		{" \t\n ", "", "", "", ErrTaskTitle},
		{long + "é", "", "", "", ErrTaskTitle},
		{astral + "😀", "", "", "", ErrTaskTitle},
		{"line\nbreak", "", "", "", ErrTaskTitle},
		{"a\x1bb", "", "", "", ErrTaskTitle},
		{"\xff\xfe", "", "", "", ErrTaskTitle},
		{"Titre", full + "😀", "", "", ErrWorkspaceTextTooLong},
		{"Titre", "", full + "😀", "", ErrWorkspaceTextTooLong},
		{"Titre", "", "", full + "😀", ErrWorkspaceTextTooLong},
		{"Titre", "a\x1bb", "", "", ErrWorkspaceTextInvalid},
		{"Titre", "\xff", "", "", ErrWorkspaceTextInvalid},
		{"Titre", "", "a\x00b", "", ErrWorkspaceTextInvalid},
		{"Titre", "", "", "\xff", ErrWorkspaceTextInvalid},
	} {
		if _, err := db.CreateTask(ctx, kocoa.ID, tc.title, tc.context, tc.instruction, tc.result, ""); !errors.Is(err, tc.want) {
			t.Errorf("CreateTask(%.12q, %.12q, %.12q, %.12q) = %v, want %v", tc.title, tc.context, tc.instruction, tc.result, err, tc.want)
		}
	}
	if list, _ := db.ListTasks(ctx, kocoa.ID); len(list) != 3 {
		t.Errorf("refused creations left %d tasks, want 3", len(list))
	}

	task, err := db.CreateTask(ctx, kocoa.ID, "Avant", "Avant", "Avant", "Avant", "")
	if err != nil {
		t.Fatalf("CreateTask: %v", err)
	}
	for _, tc := range []struct {
		title, text, status string
		want                error
	}{
		{"Titre", "Texte", "", ErrTaskStatus},
		{"Titre", "Texte", "done", ErrTaskStatus},
		{"Titre", "Texte", "Ready", ErrTaskStatus},
		{"", "Texte", "ready", ErrTaskTitle},
		{"Titre", "a\x1bb", "ready", ErrWorkspaceTextInvalid},
		{"Titre", full + "😀", "ready", ErrWorkspaceTextTooLong},
	} {
		if _, err := db.UpdateTask(ctx, kocoa.ID, task.ID, tc.title, tc.text, "", "", tc.status, ""); !errors.Is(err, tc.want) {
			t.Errorf("UpdateTask(%q, context %.12q, %q) = %v, want %v", tc.title, tc.text, tc.status, err, tc.want)
		}
		if _, err := db.UpdateTask(ctx, kocoa.ID, task.ID, tc.title, "", tc.text, tc.text, tc.status, ""); !errors.Is(err, tc.want) {
			t.Errorf("UpdateTask(%q, %.12q, %q) = %v, want %v", tc.title, tc.text, tc.status, err, tc.want)
		}
	}
	for _, tc := range []struct{ context, instruction, result string }{
		{" \r\n ", "Consigne", "Résultat"},
		{"Contexte", "", "Résultat"},
		{"Contexte", "Consigne", "\t"},
	} {
		if _, err := db.UpdateTask(ctx, kocoa.ID, task.ID, "Titre", tc.context, tc.instruction, tc.result, "ready", ""); !errors.Is(err, ErrTaskIncomplete) {
			t.Errorf("UpdateTask(ready, %q, %q, %q) = %v, want %v", tc.context, tc.instruction, tc.result, err, ErrTaskIncomplete)
		}
	}
	if got, _ := db.Task(ctx, kocoa.ID, task.ID); got != task {
		t.Errorf("a refused edit changed %+v to %+v", task, got)
	}
}

// A task is only ever reached through its own workspace.
func TestTasksStayInsideTheirWorkspace(t *testing.T) {
	db := migratedDB(t)
	ctx := context.Background()
	kocoa, other := twoWorkspaces(t, db)

	task, err := db.CreateTask(ctx, kocoa.ID, "Secrète", "Contexte", "Consigne", "", "")
	if err != nil {
		t.Fatalf("CreateTask: %v", err)
	}

	if _, err := db.Task(ctx, other.ID, task.ID); !errors.Is(err, ErrTaskNotFound) {
		t.Errorf("Task through another workspace = %v, want ErrTaskNotFound", err)
	}
	if _, err := db.UpdateTask(ctx, other.ID, task.ID, "Volée", "", "", "", "canceled", ""); !errors.Is(err, ErrTaskNotFound) {
		t.Errorf("UpdateTask through another workspace = %v, want ErrTaskNotFound", err)
	}
	if list, err := db.ListTasks(ctx, other.ID); err != nil || len(list) != 0 {
		t.Errorf("ListTasks of another workspace = %+v, %v; want none", list, err)
	}
	if got, _ := db.Task(ctx, kocoa.ID, task.ID); got != task {
		t.Errorf("an edit through another workspace changed %+v to %+v", task, got)
	}

	malformed := []string{"", "1", "new", "not-a-uuid", "'; DROP TABLE task; --"}
	for _, id := range append(malformed, "00000000-0000-0000-0000-000000000000") {
		if _, err := db.Task(ctx, kocoa.ID, id); !errors.Is(err, ErrTaskNotFound) {
			t.Errorf("Task(%q) = %v, want ErrTaskNotFound", id, err)
		}
		if _, err := db.Task(ctx, id, task.ID); !errors.Is(err, ErrTaskNotFound) {
			t.Errorf("Task in the workspace %q = %v, want ErrTaskNotFound", id, err)
		}
		if _, err := db.UpdateTask(ctx, kocoa.ID, id, "Titre", "", "", "", "draft", ""); !errors.Is(err, ErrTaskNotFound) {
			t.Errorf("UpdateTask(%q) = %v, want ErrTaskNotFound", id, err)
		}
		if _, err := db.UpdateTask(ctx, id, task.ID, "Titre", "", "", "", "draft", ""); !errors.Is(err, ErrTaskNotFound) {
			t.Errorf("UpdateTask in the workspace %q = %v, want ErrTaskNotFound", id, err)
		}
		if _, err := db.CreateTask(ctx, id, "Titre", "", "", "", ""); !errors.Is(err, ErrWorkspaceNotFound) {
			t.Errorf("CreateTask in the workspace %q = %v, want ErrWorkspaceNotFound", id, err)
		}
	}
	for _, id := range malformed {
		if _, err := db.ListTasks(ctx, id); !errors.Is(err, ErrWorkspaceNotFound) {
			t.Errorf("ListTasks(%q) = %v, want ErrWorkspaceNotFound", id, err)
		}
	}

	var count int
	if err := db.pool.QueryRow(ctx, "SELECT count(*) FROM task").Scan(&count); err != nil || count != 1 {
		t.Errorf("%d tasks stored, %v; want only the one created", count, err)
	}
}

// The database holds the rules on its own, for rows written without the store.
func TestTheTaskTableRefusesInvalidRows(t *testing.T) {
	db := migratedDB(t)
	ctx := context.Background()
	kocoa, _ := twoWorkspaces(t, db)

	insert := "INSERT INTO task (workspace_id, title, context, instruction, expected_result, status) VALUES ($1, $2, $3, $4, $5, $6)"
	for _, row := range [][5]string{
		{"", "", "", "", "draft"},
		{" Titre", "", "", "", "draft"},
		{"Titre ", "", "", "", "draft"},
		{strings.Repeat("é", 201), "", "", "", "draft"},
		{"Titre", strings.Repeat("é", 2001), "", "", "draft"},
		{"Titre", "", strings.Repeat("é", 2001), "", "draft"},
		{"Titre", "", "", strings.Repeat("é", 2001), "draft"},
		{"Titre", "", "", "", "done"},
	} {
		if _, err := db.pool.Exec(ctx, insert, kocoa.ID, row[0], row[1], row[2], row[3], row[4]); err == nil {
			t.Errorf("inserting %.20q: want a check violation, got none", row)
		}
	}
	if _, err := db.pool.Exec(ctx, insert, kocoa.ID, strings.Repeat("é", 200), strings.Repeat("é", 2000), strings.Repeat("é", 2000), strings.Repeat("é", 2000), "canceled"); err != nil {
		t.Errorf("inserting the longest row: %v", err)
	}
	if _, err := db.pool.Exec(ctx, "INSERT INTO task (workspace_id, title) VALUES ('00000000-0000-4000-8000-000000000000', 'Orpheline')"); err == nil {
		t.Error("inserting a task without a workspace: want a foreign key violation, got none")
	}
	if _, err := db.pool.Exec(ctx, "INSERT INTO task (title) VALUES ('Sans espace')"); err == nil {
		t.Error("inserting a task with no workspace: want a not-null violation, got none")
	}

	var status, instruction string
	if err := db.pool.QueryRow(ctx, "INSERT INTO task (workspace_id, title) VALUES ($1, 'Défauts') RETURNING status, context || instruction || expected_result", kocoa.ID).Scan(&status, &instruction); err != nil || status != "draft" || instruction != "" {
		t.Errorf("a bare row = %q, %q, %v; want a draft with empty texts", status, instruction, err)
	}

	// Nothing cascades: a workspace holding tasks cannot vanish under them.
	if _, err := db.pool.Exec(ctx, "DELETE FROM workspace WHERE id = $1", kocoa.ID); err == nil {
		t.Error("deleting a workspace that holds tasks: want a foreign key violation, got none")
	}
}

// Tasks arrive on a schema that already holds workspaces: applying them keeps
// those, and rolling them back drops only the tasks.
func TestMigrateTasksIsAdditive(t *testing.T) {
	db := openTestDB(t, testDSN(t))
	ctx := context.Background()

	release := []string{"0001_account.sql", "0002_auth.sql", "0003_workspace.sql", "0004_workspace_context.sql", "0005_login_source_throttle.sql"}
	if err := db.migrateUp(ctx, embeddedUpTo(t, release...)); err != nil {
		t.Fatalf("migrating the released schema: %v", err)
	}
	seedAccount(t, db)
	kocoa, err := db.CreateWorkspace(ctx, "Kocoa", "company", "Studio", "Fondateur")
	if err != nil {
		t.Fatalf("CreateWorkspace: %v", err)
	}

	if err := db.migrateUp(ctx, embeddedUpTo(t, append(release, "0006_task.sql")...)); err != nil {
		t.Fatalf("migrating the tasks: %v", err)
	}
	if got, err := db.Workspace(ctx, kocoa.ID); err != nil || got != kocoa {
		t.Errorf("Workspace after the upgrade = %+v, %v; want %+v", got, err, kocoa)
	}
	// Read without the store, whose columns belong to the latest schema.
	var status, taskContext string
	if err := db.pool.QueryRow(ctx, "INSERT INTO task (workspace_id, title, context) VALUES ($1, 'Tâche', 'Un contexte') RETURNING status, context", kocoa.ID).Scan(&status, &taskContext); err != nil {
		t.Fatalf("inserting a task: %v", err)
	}
	if status != "draft" || taskContext != "Un contexte" {
		t.Errorf("a task after the upgrade = %q, %q; want a draft with its context", status, taskContext)
	}

	if err := db.MigrateDown(ctx); err != nil {
		t.Fatalf("MigrateDown: %v", err)
	}
	if got, want := appliedVersions(t, db), []int64{1, 2, 3, 4, 5}; !slices.Equal(got, want) {
		t.Errorf("applied versions after the rollback = %v, want %v", got, want)
	}
	if tableExists(t, db, "task") {
		t.Error("the task table survived its rollback")
	}
	if got, err := db.Workspace(ctx, kocoa.ID); err != nil || got != kocoa {
		t.Errorf("Workspace after the rollback = %+v, %v; want %+v", got, err, kocoa)
	}
	assertAccountIntact(t, db)
}
