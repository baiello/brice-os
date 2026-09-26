package store

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
)

func TestProjectsAreCreatedListedAndHoldTheirTasks(t *testing.T) {
	dsn := testDSN(t)
	db := openTestDB(t, dsn)
	ctx := context.Background()
	if err := db.MigrateUp(ctx); err != nil {
		t.Fatalf("MigrateUp: %v", err)
	}
	kocoa, other := twoWorkspaces(t, db)

	if list, err := db.ListProjects(ctx, kocoa.ID); err != nil || len(list) != 0 {
		t.Fatalf("ListProjects on a new workspace = %v, %v; want none", list, err)
	}

	refonte, err := db.CreateProject(ctx, kocoa.ID, "  Refonte du site \t")
	if err != nil {
		t.Fatalf("CreateProject: %v", err)
	}
	if want := (Project{ID: refonte.ID, WorkspaceID: kocoa.ID, Name: "Refonte du site"}); refonte.ID == "" || refonte != want {
		t.Fatalf("CreateProject = %+v, want %+v", refonte, want)
	}
	for _, name := range []string{"clôture", "Achats", "Clôture"} {
		if _, err := db.CreateProject(ctx, kocoa.ID, name); err != nil {
			t.Fatalf("CreateProject(%q): %v", name, err)
		}
	}
	if _, err := db.CreateProject(ctx, other.ID, "Ailleurs"); err != nil {
		t.Fatalf("CreateProject elsewhere: %v", err)
	}

	// A second pool is a restart: what was created is stored, not held.
	db = openTestDB(t, dsn)
	if got, err := db.Project(ctx, kocoa.ID, refonte.ID); err != nil || got != refonte {
		t.Fatalf("Project after a restart = %+v, %v; want %+v", got, err, refonte)
	}
	list, err := db.ListProjects(ctx, kocoa.ID)
	if err != nil {
		t.Fatalf("ListProjects: %v", err)
	}
	var names []string
	for _, p := range list {
		names = append(names, p.Name)
	}
	if want := []string{"Achats", "Clôture", "clôture", "Refonte du site"}; !slices.Equal(names, want) {
		t.Errorf("ListProjects = %q, want %q (by name, case-insensitively)", names, want)
	}

	loose, err := db.CreateTask(ctx, kocoa.ID, "Sans projet", "", "", "", "")
	if err != nil {
		t.Fatalf("CreateTask without a project: %v", err)
	}
	if loose.ProjectID != "" {
		t.Errorf("a task created without a project has %q", loose.ProjectID)
	}
	attached, err := db.CreateTask(ctx, kocoa.ID, "Maquette", "", "", "", refonte.ID)
	if err != nil {
		t.Fatalf("CreateTask in a project: %v", err)
	}
	if attached.ProjectID != refonte.ID {
		t.Errorf("CreateTask in a project = %+v, want the project %s", attached, refonte.ID)
	}
	moved, err := db.CreateTask(ctx, kocoa.ID, "Déplacée", "", "", "", "")
	if err != nil {
		t.Fatalf("CreateTask: %v", err)
	}
	if moved, err = db.UpdateTask(ctx, kocoa.ID, moved.ID, "Déplacée", "Contexte", "Consigne", "Résultat", "ready", refonte.ID); err != nil || moved.ProjectID != refonte.ID {
		t.Fatalf("attaching a task = %+v, %v; want it in the project", moved, err)
	}

	tasks, err := db.ListProjectTasks(ctx, kocoa.ID, refonte.ID)
	if err != nil {
		t.Fatalf("ListProjectTasks: %v", err)
	}
	if want := []TaskSummary{{moved.ID, "Déplacée", "ready", ""}, {attached.ID, "Maquette", "draft", ""}}; !slices.Equal(tasks, want) {
		t.Errorf("ListProjectTasks = %+v, want %+v", tasks, want)
	}
	all, err := db.ListTasks(ctx, kocoa.ID)
	if want := []TaskSummary{{moved.ID, "Déplacée", "ready", "Refonte du site"}, {attached.ID, "Maquette", "draft", "Refonte du site"}, {loose.ID, "Sans projet", "draft", ""}}; err != nil || !slices.Equal(all, want) {
		t.Errorf("ListTasks = %+v, %v; want every task with its project name, or none", all, err)
	}

	achats := list[0]
	if got, err := db.UpdateTask(ctx, kocoa.ID, moved.ID, "Déplacée", "Contexte", "Consigne", "Résultat", "ready", achats.ID); err != nil || got.ProjectID != achats.ID {
		t.Errorf("changing the project = %+v, %v; want %s", got, err, achats.ID)
	}
	if got, err := db.UpdateTask(ctx, kocoa.ID, attached.ID, "Maquette", "", "", "", "draft", ""); err != nil || got.ProjectID != "" {
		t.Errorf("detaching = %+v, %v; want no project", got, err)
	}
	if tasks, _ := db.ListProjectTasks(ctx, kocoa.ID, refonte.ID); len(tasks) != 0 {
		t.Errorf("the project still lists %+v after its tasks left", tasks)
	}
	if got, _ := db.Task(ctx, kocoa.ID, moved.ID); got.ProjectID != achats.ID || got.Status != "ready" {
		t.Errorf("the change of project was not stored: %+v", got)
	}
	all, err = db.ListTasks(ctx, kocoa.ID)
	if want := []TaskSummary{{moved.ID, "Déplacée", "ready", "Achats"}, {attached.ID, "Maquette", "draft", ""}, {loose.ID, "Sans projet", "draft", ""}}; err != nil || !slices.Equal(all, want) {
		t.Errorf("ListTasks after a move and a detach = %+v, %v; want %+v", all, err, want)
	}
}

// A project, and a task's link to one, never cross a workspace.
func TestProjectsStayInsideTheirWorkspace(t *testing.T) {
	db := migratedDB(t)
	ctx := context.Background()
	kocoa, other := twoWorkspaces(t, db)

	foreign, err := db.CreateProject(ctx, other.ID, "Secret")
	if err != nil {
		t.Fatalf("CreateProject: %v", err)
	}
	task, err := db.CreateTask(ctx, kocoa.ID, "Tâche", "", "", "", "")
	if err != nil {
		t.Fatalf("CreateTask: %v", err)
	}

	if _, err := db.Project(ctx, kocoa.ID, foreign.ID); !errors.Is(err, ErrProjectNotFound) {
		t.Errorf("Project through another workspace = %v, want ErrProjectNotFound", err)
	}
	if list, err := db.ListProjectTasks(ctx, kocoa.ID, foreign.ID); err != nil || len(list) != 0 {
		t.Errorf("ListProjectTasks through another workspace = %+v, %v; want none", list, err)
	}
	if _, err := db.CreateTask(ctx, kocoa.ID, "Volée", "", "", "", foreign.ID); !errors.Is(err, ErrProjectNotFound) {
		t.Errorf("CreateTask in another workspace's project = %v, want ErrProjectNotFound", err)
	}
	if _, err := db.UpdateTask(ctx, kocoa.ID, task.ID, "Volée", "Contexte", "Consigne", "Résultat", "ready", foreign.ID); !errors.Is(err, ErrProjectNotFound) {
		t.Errorf("UpdateTask into another workspace's project = %v, want ErrProjectNotFound", err)
	}
	if got, _ := db.Task(ctx, kocoa.ID, task.ID); got != task {
		t.Errorf("a refused move changed %+v to %+v", task, got)
	}

	malformed := []string{"1", "new", "not-a-uuid", "'; DROP TABLE project; --"}
	for _, id := range append(malformed, unknownProject) {
		if _, err := db.Project(ctx, kocoa.ID, id); !errors.Is(err, ErrProjectNotFound) {
			t.Errorf("Project(%q) = %v, want ErrProjectNotFound", id, err)
		}
		if _, err := db.Project(ctx, id, foreign.ID); !errors.Is(err, ErrProjectNotFound) {
			t.Errorf("Project in the workspace %q = %v, want ErrProjectNotFound", id, err)
		}
		if _, err := db.CreateTask(ctx, kocoa.ID, "Titre", "", "", "", id); !errors.Is(err, ErrProjectNotFound) {
			t.Errorf("CreateTask in the project %q = %v, want ErrProjectNotFound", id, err)
		}
		if _, err := db.UpdateTask(ctx, kocoa.ID, task.ID, "Titre", "", "", "", "draft", id); !errors.Is(err, ErrProjectNotFound) {
			t.Errorf("UpdateTask into the project %q = %v, want ErrProjectNotFound", id, err)
		}
		if _, err := db.CreateProject(ctx, id, "Projet"); !errors.Is(err, ErrWorkspaceNotFound) {
			t.Errorf("CreateProject in the workspace %q = %v, want ErrWorkspaceNotFound", id, err)
		}
	}
	for _, id := range malformed {
		if _, err := db.ListProjects(ctx, id); !errors.Is(err, ErrWorkspaceNotFound) {
			t.Errorf("ListProjects(%q) = %v, want ErrWorkspaceNotFound", id, err)
		}
		if _, err := db.ListProjectTasks(ctx, kocoa.ID, id); !errors.Is(err, ErrProjectNotFound) {
			t.Errorf("ListProjectTasks(%q) = %v, want ErrProjectNotFound", id, err)
		}
	}

	for _, name := range []string{"", " \t ", strings.Repeat("é", MaxProjectName+1), "Deux\nlignes", "a\x1bb", "\xff"} {
		if _, err := db.CreateProject(ctx, kocoa.ID, name); !errors.Is(err, ErrProjectName) {
			t.Errorf("CreateProject(%.12q) = %v, want ErrProjectName", name, err)
		}
	}
	if _, err := db.CreateProject(ctx, kocoa.ID, strings.Repeat("é", MaxProjectName)); err != nil {
		t.Errorf("CreateProject with the longest name: %v", err)
	}
	if list, _ := db.ListProjects(ctx, kocoa.ID); len(list) != 1 {
		t.Errorf("refused names left %d projects, want 1", len(list))
	}
}

const unknownProject = "00000000-0000-4000-8000-000000000000"

// The database holds the rule on its own, for rows written without the store.
func TestTheDatabaseRefusesACrossWorkspaceProject(t *testing.T) {
	db := migratedDB(t)
	ctx := context.Background()
	kocoa, other := twoWorkspaces(t, db)
	own, _ := db.CreateProject(ctx, kocoa.ID, "Maison")
	foreign, _ := db.CreateProject(ctx, other.ID, "Ailleurs")

	insert := "INSERT INTO task (workspace_id, title, project_id) VALUES ($1, 'Tâche', $2)"
	if _, err := db.pool.Exec(ctx, insert, kocoa.ID, foreign.ID); err == nil {
		t.Error("inserting a task in another workspace's project: want a foreign key violation, got none")
	}
	if _, err := db.pool.Exec(ctx, insert, kocoa.ID, unknownProject); err == nil {
		t.Error("inserting a task in an unknown project: want a foreign key violation, got none")
	}
	var id string
	if err := db.pool.QueryRow(ctx, "INSERT INTO task (workspace_id, title, project_id) VALUES ($1, 'Tâche', $2) RETURNING id::text", kocoa.ID, own.ID).Scan(&id); err != nil {
		t.Fatalf("inserting a task in its own workspace's project: %v", err)
	}
	if _, err := db.pool.Exec(ctx, "UPDATE task SET project_id = $2 WHERE id = $1", id, foreign.ID); err == nil {
		t.Error("moving a task into another workspace's project: want a foreign key violation, got none")
	}
	if _, err := db.pool.Exec(ctx, "UPDATE task SET workspace_id = $2 WHERE id = $1", id, other.ID); err == nil {
		t.Error("moving a task in a project to another workspace: want a foreign key violation, got none")
	}

	for _, name := range []string{"", " Nom", "Nom ", strings.Repeat("é", 81)} {
		if _, err := db.pool.Exec(ctx, "INSERT INTO project (workspace_id, name) VALUES ($1, $2)", kocoa.ID, name); err == nil {
			t.Errorf("inserting the project name %.12q: want a check violation, got none", name)
		}
	}
	if _, err := db.pool.Exec(ctx, "INSERT INTO project (workspace_id, name) VALUES ($1, 'Orphelin')", unknownProject); err == nil {
		t.Error("inserting a project without a workspace: want a foreign key violation, got none")
	}
}

// Projects arrive on a schema that already holds tasks: applying them keeps
// those, and rolling them back drops only the projects and the links to them.
func TestMigrateProjectsIsAdditive(t *testing.T) {
	db := openTestDB(t, testDSN(t))
	ctx := context.Background()

	release := []string{"0001_account.sql", "0002_auth.sql", "0003_workspace.sql", "0004_workspace_context.sql", "0005_login_source_throttle.sql", "0006_task.sql"}
	if err := db.migrateUp(ctx, embeddedUpTo(t, release...)); err != nil {
		t.Fatalf("migrating the released schema: %v", err)
	}
	seedAccount(t, db)
	kocoa, err := db.CreateWorkspace(ctx, "Kocoa", "company", "Studio", "Fondateur")
	if err != nil {
		t.Fatalf("CreateWorkspace: %v", err)
	}
	var kept, linked string
	for title, id := range map[string]*string{"Gardée": &kept, "Rattachée": &linked} {
		if err := db.pool.QueryRow(ctx, "INSERT INTO task (workspace_id, title, context, status) VALUES ($1, $2, 'Un contexte', 'ready') RETURNING id::text", kocoa.ID, title).Scan(id); err != nil {
			t.Fatalf("inserting a task: %v", err)
		}
	}

	if err := db.migrateUp(ctx, embeddedUpTo(t, append(release, "0007_project.sql")...)); err != nil {
		t.Fatalf("migrating the projects: %v", err)
	}
	want := Task{ID: kept, WorkspaceID: kocoa.ID, Title: "Gardée", Context: "Un contexte", Status: "ready"}
	if got, err := db.Task(ctx, kocoa.ID, kept); err != nil || got != want {
		t.Errorf("Task after the upgrade = %+v, %v; want %+v without a project", got, err, want)
	}
	project, err := db.CreateProject(ctx, kocoa.ID, "Refonte")
	if err != nil {
		t.Fatalf("CreateProject: %v", err)
	}
	if _, err := db.UpdateTask(ctx, kocoa.ID, linked, "Rattachée", "Un contexte", "Consigne", "Résultat", "ready", project.ID); err != nil {
		t.Fatalf("attaching a task: %v", err)
	}

	if err := db.MigrateDown(ctx); err != nil {
		t.Fatalf("MigrateDown: %v", err)
	}
	if got, want := appliedVersions(t, db), []int64{1, 2, 3, 4, 5, 6}; !slices.Equal(got, want) {
		t.Errorf("applied versions after the rollback = %v, want %v", got, want)
	}
	if tableExists(t, db, "project") {
		t.Error("the project table survived its rollback")
	}
	var count int
	if err := db.pool.QueryRow(ctx, "SELECT count(*) FROM task WHERE workspace_id = $1 AND title IN ('Gardée', 'Rattachée') AND context = 'Un contexte' AND status = 'ready'", kocoa.ID).Scan(&count); err != nil || count != 2 {
		t.Errorf("%d tasks kept after the rollback, %v; want both", count, err)
	}
	if err := db.pool.QueryRow(ctx, "SELECT count(*) FROM information_schema.columns WHERE table_schema = current_schema() AND table_name = 'task' AND column_name = 'project_id'").Scan(&count); err != nil || count != 0 {
		t.Errorf("the task table keeps %d project_id column(s) after the rollback, %v", count, err)
	}
	if got, err := db.Workspace(ctx, kocoa.ID); err != nil || got != kocoa {
		t.Errorf("Workspace after the rollback = %+v, %v; want %+v", got, err, kocoa)
	}
	assertAccountIntact(t, db)
}
