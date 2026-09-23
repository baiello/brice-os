package store

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
)

func TestWorkspacesAreCreatedListedOpenedAndRenamed(t *testing.T) {
	dsn := testDSN(t)
	db := openTestDB(t, dsn)
	ctx := context.Background()
	if err := db.MigrateUp(ctx); err != nil {
		t.Fatalf("MigrateUp: %v", err)
	}

	list, err := db.ListWorkspaces(ctx)
	if err != nil || len(list) != 0 {
		t.Fatalf("ListWorkspaces on a fresh schema = %v, %v; want none", list, err)
	}

	valeur, err := db.CreateWorkspace(ctx, "  VALEUR & CONFORMITÉ \t", "client")
	if err != nil {
		t.Fatalf("CreateWorkspace: %v", err)
	}
	if valeur.ID == "" || valeur.Name != "VALEUR & CONFORMITÉ" || valeur.Type != "client" {
		t.Fatalf("CreateWorkspace = %+v, want a trimmed client with an id", valeur)
	}
	var kocoaIDs []string
	for _, w := range [][2]string{{"kocoa", "company"}, {"alpha", "client"}, {"Zeta", "personal"}, {"Kocoa", "company"}, {"Personnel", "personal"}, {"Kocoa", "company"}} {
		created, err := db.CreateWorkspace(ctx, w[0], w[1])
		if err != nil {
			t.Fatalf("CreateWorkspace(%q): %v", w[0], err)
		}
		if created.Name == "Kocoa" {
			kocoaIDs = append(kocoaIDs, created.ID)
		}
	}
	slices.Sort(kocoaIDs)

	// A second pool is a restart: what was created is stored, not held.
	db = openTestDB(t, dsn)

	list, err = db.ListWorkspaces(ctx)
	if err != nil {
		t.Fatalf("ListWorkspaces: %v", err)
	}
	var names []string
	for _, w := range list {
		names = append(names, w.Type+" "+w.Name)
	}
	want := []string{"personal Personnel", "personal Zeta", "company Kocoa", "company Kocoa", "company kocoa", "client alpha", "client VALEUR & CONFORMITÉ"}
	if !slices.Equal(names, want) {
		t.Errorf("ListWorkspaces = %q, want %q (by type, then by name case-insensitively, duplicates allowed)", names, want)
	}
	if len(list) == len(want) && (list[2].ID != kocoaIDs[0] || list[3].ID != kocoaIDs[1]) {
		t.Errorf("the duplicate Kocoa workspaces are not ordered by id: %+v", list[2:4])
	}

	got, err := db.Workspace(ctx, valeur.ID)
	if err != nil || got != valeur {
		t.Fatalf("Workspace(%s) = %+v, %v; want %+v", valeur.ID, got, err, valeur)
	}

	renamed, err := db.RenameWorkspace(ctx, valeur.ID, " Valeur ")
	if err != nil {
		t.Fatalf("RenameWorkspace: %v", err)
	}
	if renamed.Name != "Valeur" || renamed.Type != "client" || renamed.ID != valeur.ID {
		t.Errorf("RenameWorkspace = %+v, want the same client named Valeur", renamed)
	}
	if got, _ := db.Workspace(ctx, valeur.ID); got.Name != "Valeur" {
		t.Errorf("the rename was not stored: %+v", got)
	}
}

func TestWorkspaceNamesAndTypesAreValidated(t *testing.T) {
	db := migratedDB(t)
	ctx := context.Background()

	cases := []struct {
		name, kind string
		want       error
	}{
		{"", "personal", ErrWorkspaceName},
		{" \t\n ", "personal", ErrWorkspaceName},
		{strings.Repeat("a", 81), "personal", ErrWorkspaceName},
		{"line\nbreak", "personal", ErrWorkspaceName},
		{"\xff\xfe", "personal", ErrWorkspaceName},
		{"Kocoa", "", ErrWorkspaceType},
		{"Kocoa", "Company", ErrWorkspaceType},
		{"Kocoa", "team", ErrWorkspaceType},
	}
	for _, tc := range cases {
		if _, err := db.CreateWorkspace(ctx, tc.name, tc.kind); !errors.Is(err, tc.want) {
			t.Errorf("CreateWorkspace(%q, %q) = %v, want %v", tc.name, tc.kind, err, tc.want)
		}
	}
	if list, _ := db.ListWorkspaces(ctx); len(list) != 0 {
		t.Fatalf("refused workspaces were stored: %+v", list)
	}

	// The bound is 80 characters, not 80 bytes.
	long := strings.Repeat("é", 80)
	w, err := db.CreateWorkspace(ctx, long, "personal")
	if err != nil {
		t.Fatalf("CreateWorkspace with 80 characters: %v", err)
	}

	if _, err := db.RenameWorkspace(ctx, w.ID, "   "); !errors.Is(err, ErrWorkspaceName) {
		t.Errorf("RenameWorkspace to blanks = %v, want ErrWorkspaceName", err)
	}
	if _, err := db.RenameWorkspace(ctx, w.ID, long+"é"); !errors.Is(err, ErrWorkspaceName) {
		t.Errorf("RenameWorkspace to 81 characters = %v, want ErrWorkspaceName", err)
	}
	if got, _ := db.Workspace(ctx, w.ID); got.Name != long {
		t.Errorf("a refused rename changed the name to %q", got.Name)
	}

	// An astral character is one character, not two UTF-16 units.
	astral := strings.Repeat("A", 79) + "😀"
	if _, err := db.RenameWorkspace(ctx, w.ID, astral); err != nil {
		t.Fatalf("RenameWorkspace to 80 characters ending in an emoji: %v", err)
	}
	if _, err := db.RenameWorkspace(ctx, w.ID, astral+"😀"); !errors.Is(err, ErrWorkspaceName) {
		t.Errorf("RenameWorkspace to 81 characters ending in emoji = %v, want ErrWorkspaceName", err)
	}
}

func TestUnknownOrMalformedWorkspaceIDsAreNotFound(t *testing.T) {
	db := migratedDB(t)
	ctx := context.Background()

	for _, id := range []string{"", "1", "new", "not-a-uuid", "'; DROP TABLE workspace; --", "00000000-0000-0000-0000-000000000000"} {
		if _, err := db.Workspace(ctx, id); !errors.Is(err, ErrWorkspaceNotFound) {
			t.Errorf("Workspace(%q) = %v, want ErrWorkspaceNotFound", id, err)
		}
		if _, err := db.RenameWorkspace(ctx, id, "Kocoa"); !errors.Is(err, ErrWorkspaceNotFound) {
			t.Errorf("RenameWorkspace(%q) = %v, want ErrWorkspaceNotFound", id, err)
		}
	}
}

// The database holds the rules on its own, for rows written without the store.
func TestTheWorkspaceTableRefusesInvalidRows(t *testing.T) {
	db := migratedDB(t)
	ctx := context.Background()

	for _, row := range [][2]string{
		{"", "personal"},
		{" Kocoa", "personal"},
		{"Kocoa ", "personal"},
		{strings.Repeat("a", 81), "personal"},
		{"Kocoa", "team"},
	} {
		if _, err := db.pool.Exec(ctx, "INSERT INTO workspace (name, type) VALUES ($1, $2)", row[0], row[1]); err == nil {
			t.Errorf("inserting %q: want a check violation, got none", row)
		}
	}
	if _, err := db.pool.Exec(ctx, "INSERT INTO workspace (name, type) VALUES ($1, 'client')", strings.Repeat("é", 80)); err != nil {
		t.Errorf("inserting 80 characters: %v", err)
	}
}

// Workspaces arrive after two releases: applying them keeps the account, and
// rolling them back drops only what they added.
func TestMigrateWorkspacesIsAdditive(t *testing.T) {
	db := openTestDB(t, testDSN(t))
	ctx := context.Background()

	if err := db.migrateUp(ctx, embeddedUpTo(t, "0001_account.sql", "0002_auth.sql")); err != nil {
		t.Fatalf("migrating the released schema: %v", err)
	}
	seedAccount(t, db)

	if err := db.MigrateUp(ctx); err != nil {
		t.Fatalf("MigrateUp: %v", err)
	}
	if _, err := db.CreateWorkspace(ctx, "Kocoa", "company"); err != nil {
		t.Fatalf("CreateWorkspace after the upgrade: %v", err)
	}

	if err := db.MigrateDown(ctx); err != nil {
		t.Fatalf("MigrateDown: %v", err)
	}
	if got, want := appliedVersions(t, db), []int64{1, 2}; !slices.Equal(got, want) {
		t.Errorf("applied versions after the rollback = %v, want %v", got, want)
	}
	if tableExists(t, db, "workspace") {
		t.Error("the workspace table survived its rollback")
	}
	for _, table := range []string{"account", "session", "login_throttle"} {
		if !tableExists(t, db, table) {
			t.Errorf("rolling back the workspaces dropped the %s table", table)
		}
	}
	assertAccountIntact(t, db)
}
