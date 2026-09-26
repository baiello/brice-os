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

	valeur, err := db.CreateWorkspace(ctx, "  VALEUR & CONFORMITÉ \t", "client", "", "")
	if err != nil {
		t.Fatalf("CreateWorkspace: %v", err)
	}
	if valeur.ID == "" || valeur.Name != "VALEUR & CONFORMITÉ" || valeur.Type != "client" {
		t.Fatalf("CreateWorkspace = %+v, want a trimmed client with an id", valeur)
	}
	var kocoaIDs []string
	for _, w := range [][2]string{{"kocoa", "company"}, {"alpha", "client"}, {"Zeta", "personal"}, {"Kocoa", "company"}, {"Personnel", "personal"}, {"Kocoa", "company"}} {
		created, err := db.CreateWorkspace(ctx, w[0], w[1], "", "")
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

	if valeur.Description != "" || valeur.UserRoleContext != "" {
		t.Errorf("a new workspace has context %+v, want none", valeur)
	}

	renamed, err := db.UpdateWorkspace(ctx, valeur.ID, " Valeur ", "", "")
	if err != nil {
		t.Fatalf("UpdateWorkspace: %v", err)
	}
	if renamed.Name != "Valeur" || renamed.Type != "client" || renamed.ID != valeur.ID {
		t.Errorf("UpdateWorkspace = %+v, want the same client named Valeur", renamed)
	}
	if got, _ := db.Workspace(ctx, valeur.ID); got.Name != "Valeur" {
		t.Errorf("the rename was not stored: %+v", got)
	}
}

func TestWorkspaceContextIsNormalizedStoredAndCleared(t *testing.T) {
	dsn := testDSN(t)
	db := openTestDB(t, dsn)
	ctx := context.Background()
	if err := db.MigrateUp(ctx); err != nil {
		t.Fatalf("MigrateUp: %v", err)
	}

	kocoa, err := db.CreateWorkspace(ctx, "Kocoa", "company", "", "")
	if err != nil {
		t.Fatalf("CreateWorkspace: %v", err)
	}
	other, err := db.CreateWorkspace(ctx, "Autre", "personal", "", "")
	if err != nil {
		t.Fatalf("CreateWorkspace: %v", err)
	}

	got, err := db.UpdateWorkspace(ctx, kocoa.ID, " Kocoa ", "  Studio\r\nde\rconseil\t\n ", "Fondateur")
	if err != nil {
		t.Fatalf("UpdateWorkspace: %v", err)
	}
	want := Workspace{ID: kocoa.ID, Name: "Kocoa", Type: "company", Description: "Studio\nde\nconseil", UserRoleContext: "Fondateur"}
	if got != want {
		t.Errorf("UpdateWorkspace = %+v, want %+v", got, want)
	}

	db = openTestDB(t, dsn)
	if got, err := db.Workspace(ctx, kocoa.ID); err != nil || got != want {
		t.Errorf("Workspace after a restart = %+v, %v; want %+v", got, err, want)
	}
	summary := WorkspaceSummary{ID: kocoa.ID, Name: "Kocoa", Type: "company"}
	if list, _ := db.ListWorkspaces(ctx); len(list) != 2 || list[1] != summary {
		t.Errorf("ListWorkspaces = %+v, want %+v second", list, summary)
	}

	for _, blank := range []string{"", "   \r\n\t"} {
		cleared, err := db.UpdateWorkspace(ctx, kocoa.ID, "Kocoa", blank, blank)
		if err != nil {
			t.Fatalf("UpdateWorkspace with %q: %v", blank, err)
		}
		if cleared != (Workspace{ID: kocoa.ID, Name: "Kocoa", Type: "company"}) {
			t.Errorf("clearing with %q = %+v, want empty texts", blank, cleared)
		}
		var stored string
		if err := db.pool.QueryRow(ctx, "SELECT description || '|' || user_role_context FROM workspace WHERE id = $1", kocoa.ID).Scan(&stored); err != nil || stored != "|" {
			t.Errorf("stored texts after clearing with %q = %q, %v; want empty strings", blank, stored, err)
		}
	}
	if got, _ := db.Workspace(ctx, other.ID); got != other {
		t.Errorf("updating one workspace changed another: %+v", got)
	}

	created, err := db.CreateWorkspace(ctx, " Valeur ", "client", "  Audit\r\nannuel\r ", "\tAssocié\n")
	if err != nil {
		t.Fatalf("CreateWorkspace with context: %v", err)
	}
	want = Workspace{ID: created.ID, Name: "Valeur", Type: "client", Description: "Audit\nannuel", UserRoleContext: "Associé"}
	if created != want {
		t.Errorf("CreateWorkspace with context = %+v, want %+v", created, want)
	}
	if got, err := openTestDB(t, dsn).Workspace(ctx, created.ID); err != nil || got != want {
		t.Errorf("Workspace after creating with context = %+v, %v; want %+v", got, err, want)
	}
}

func TestWorkspaceContextIsCheckedBeforeCreating(t *testing.T) {
	db := migratedDB(t)
	ctx := context.Background()

	full := strings.Repeat("😀", MaxWorkspaceText)
	w, err := db.CreateWorkspace(ctx, "Kocoa", "company", full, full)
	if err != nil || w.Description != full || w.UserRoleContext != full {
		t.Fatalf("CreateWorkspace with two full texts = %+v, %v", w, err)
	}

	for _, tc := range []struct {
		name, kind, description, role string
		want                          error
	}{
		{"Trop", "client", full + "😀", "", ErrWorkspaceTextTooLong},
		{"Trop", "client", "", full + "😀", ErrWorkspaceTextTooLong},
		{"Trop", "client", "a\x1bb", "", ErrWorkspaceTextInvalid},
		{"Trop", "client", "", "\xff", ErrWorkspaceTextInvalid},
		{"", "client", "Bonne", "Bon", ErrWorkspaceName},
		{"Trop", "team", "Bonne", "Bon", ErrWorkspaceType},
	} {
		if _, err := db.CreateWorkspace(ctx, tc.name, tc.kind, tc.description, tc.role); !errors.Is(err, tc.want) {
			t.Errorf("CreateWorkspace(%q, %q, %.10q, %.10q) = %v, want %v", tc.name, tc.kind, tc.description, tc.role, err, tc.want)
		}
	}
	if list, _ := db.ListWorkspaces(ctx); len(list) != 1 {
		t.Errorf("refused creations left %d workspaces, want 1", len(list))
	}
}

func TestWorkspaceContextIsBoundedAndRefusedWhole(t *testing.T) {
	db := migratedDB(t)
	ctx := context.Background()

	w, err := db.CreateWorkspace(ctx, "Kocoa", "company", "", "")
	if err != nil {
		t.Fatalf("CreateWorkspace: %v", err)
	}
	w, err = db.UpdateWorkspace(ctx, w.ID, "Kocoa", "Avant", "Avant")
	if err != nil {
		t.Fatalf("UpdateWorkspace: %v", err)
	}

	accented := strings.Repeat("é", MaxWorkspaceText)
	astral := strings.Repeat("A", MaxWorkspaceText-1) + "😀"
	cases := []struct {
		text string
		want error
	}{
		{accented, nil},
		{accented + "é", ErrWorkspaceTextTooLong},
		{astral, nil},
		{astral + "😀", ErrWorkspaceTextTooLong},
		{"a\nb", nil},
		{"a\tb", nil},
		{"\xff", ErrWorkspaceTextInvalid},
		{"a\x00b", ErrWorkspaceTextInvalid},
		{"a\x1bb", ErrWorkspaceTextInvalid},
	}
	for _, tc := range cases {
		for _, field := range []string{"description", "user_role_context"} {
			description, role := tc.text, "Rôle"
			if field == "user_role_context" {
				description, role = "Description", tc.text
			}
			got, err := db.UpdateWorkspace(ctx, w.ID, "Kocoa", description, role)
			if !errors.Is(err, tc.want) {
				t.Errorf("UpdateWorkspace with a %d-character %s = %v, want %v", len([]rune(tc.text)), field, err, tc.want)
			}
			if tc.want == nil {
				if got.Description != description || got.UserRoleContext != role {
					t.Errorf("UpdateWorkspace stored %q / %q for %s", got.Description, got.UserRoleContext, field)
				}
				continue
			}
			if stored, _ := db.Workspace(ctx, w.ID); stored.Name != "Kocoa" || stored.Description == tc.text || stored.UserRoleContext == tc.text {
				t.Errorf("a refused %s was stored: %+v", field, stored)
			}
		}
	}

	// One invalid field refuses the whole edit.
	before, _ := db.Workspace(ctx, w.ID)
	if _, err := db.UpdateWorkspace(ctx, w.ID, "Nouveau", "Nouvelle", accented+"é"); !errors.Is(err, ErrWorkspaceTextTooLong) {
		t.Errorf("UpdateWorkspace with one long field = %v, want ErrWorkspaceTextTooLong", err)
	}
	if _, err := db.UpdateWorkspace(ctx, w.ID, "", "Nouvelle", "Nouveau"); !errors.Is(err, ErrWorkspaceName) {
		t.Errorf("UpdateWorkspace with no name = %v, want ErrWorkspaceName", err)
	}
	if after, _ := db.Workspace(ctx, w.ID); after != before {
		t.Errorf("a refused edit changed %+v to %+v", before, after)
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
		if _, err := db.CreateWorkspace(ctx, tc.name, tc.kind, "", ""); !errors.Is(err, tc.want) {
			t.Errorf("CreateWorkspace(%q, %q) = %v, want %v", tc.name, tc.kind, err, tc.want)
		}
	}
	if list, _ := db.ListWorkspaces(ctx); len(list) != 0 {
		t.Fatalf("refused workspaces were stored: %+v", list)
	}

	// The bound is 80 characters, not 80 bytes.
	long := strings.Repeat("é", 80)
	w, err := db.CreateWorkspace(ctx, long, "personal", "", "")
	if err != nil {
		t.Fatalf("CreateWorkspace with 80 characters: %v", err)
	}

	if _, err := db.UpdateWorkspace(ctx, w.ID, "   ", "", ""); !errors.Is(err, ErrWorkspaceName) {
		t.Errorf("UpdateWorkspace to blanks = %v, want ErrWorkspaceName", err)
	}
	if _, err := db.UpdateWorkspace(ctx, w.ID, long+"é", "", ""); !errors.Is(err, ErrWorkspaceName) {
		t.Errorf("UpdateWorkspace to 81 characters = %v, want ErrWorkspaceName", err)
	}
	if got, _ := db.Workspace(ctx, w.ID); got.Name != long {
		t.Errorf("a refused rename changed the name to %q", got.Name)
	}

	// An astral character is one character, not two UTF-16 units.
	astral := strings.Repeat("A", 79) + "😀"
	if _, err := db.UpdateWorkspace(ctx, w.ID, astral, "", ""); err != nil {
		t.Fatalf("UpdateWorkspace to 80 characters ending in an emoji: %v", err)
	}
	if _, err := db.UpdateWorkspace(ctx, w.ID, astral+"😀", "", ""); !errors.Is(err, ErrWorkspaceName) {
		t.Errorf("UpdateWorkspace to 81 characters ending in emoji = %v, want ErrWorkspaceName", err)
	}
}

func TestUnknownOrMalformedWorkspaceIDsAreNotFound(t *testing.T) {
	db := migratedDB(t)
	ctx := context.Background()

	for _, id := range []string{"", "1", "new", "not-a-uuid", "'; DROP TABLE workspace; --", "00000000-0000-0000-0000-000000000000"} {
		if _, err := db.Workspace(ctx, id); !errors.Is(err, ErrWorkspaceNotFound) {
			t.Errorf("Workspace(%q) = %v, want ErrWorkspaceNotFound", id, err)
		}
		if _, err := db.UpdateWorkspace(ctx, id, "Kocoa", "", ""); !errors.Is(err, ErrWorkspaceNotFound) {
			t.Errorf("UpdateWorkspace(%q) = %v, want ErrWorkspaceNotFound", id, err)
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

	for _, column := range []string{"description", "user_role_context"} {
		insert := "INSERT INTO workspace (name, type, " + column + ") VALUES ('Kocoa', 'client', $1)"
		if _, err := db.pool.Exec(ctx, insert, strings.Repeat("é", 2001)); err == nil {
			t.Errorf("inserting a %s of 2001 characters: want a check violation, got none", column)
		}
		if _, err := db.pool.Exec(ctx, insert, strings.Repeat("é", 2000)); err != nil {
			t.Errorf("inserting a %s of 2000 characters: %v", column, err)
		}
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

	if err := db.migrateUp(ctx, embeddedUpTo(t, "0001_account.sql", "0002_auth.sql", "0003_workspace.sql")); err != nil {
		t.Fatalf("migrating the workspaces: %v", err)
	}
	if _, err := db.pool.Exec(ctx, "INSERT INTO workspace (name, type) VALUES ('Kocoa', 'company')"); err != nil {
		t.Fatalf("inserting a workspace: %v", err)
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

// The context arrives on a schema that already holds workspaces: applying it
// keeps them with empty texts, and rolling it back drops only the texts.
func TestMigrateWorkspaceContextIsAdditive(t *testing.T) {
	db := openTestDB(t, testDSN(t))
	ctx := context.Background()

	if err := db.migrateUp(ctx, embeddedUpTo(t, "0001_account.sql", "0002_auth.sql", "0003_workspace.sql")); err != nil {
		t.Fatalf("migrating the released schema: %v", err)
	}
	seedAccount(t, db)
	if _, err := db.pool.Exec(ctx, "INSERT INTO session (id, account_id, expires_at) VALUES (sha256('t'), 1, now() + interval '1 day')"); err != nil {
		t.Fatalf("inserting a session: %v", err)
	}
	var ids []string
	for _, w := range [][2]string{{"Kocoa", "company"}, {"Perso", "personal"}} {
		var id string
		if err := db.pool.QueryRow(ctx, "INSERT INTO workspace (name, type) VALUES ($1, $2) RETURNING id::text", w[0], w[1]).Scan(&id); err != nil {
			t.Fatalf("inserting %s: %v", w[0], err)
		}
		ids = append(ids, id)
	}

	for range 2 {
		if err := db.migrateUp(ctx, embeddedUpTo(t, "0001_account.sql", "0002_auth.sql", "0003_workspace.sql", "0004_workspace_context.sql")); err != nil {
			t.Fatalf("migrating the workspace context: %v", err)
		}
	}
	for i, want := range []Workspace{{ID: ids[0], Name: "Kocoa", Type: "company"}, {ID: ids[1], Name: "Perso", Type: "personal"}} {
		if got, err := db.Workspace(ctx, ids[i]); err != nil || got != want {
			t.Errorf("Workspace after the upgrade = %+v, %v; want %+v", got, err, want)
		}
	}

	if err := db.MigrateDown(ctx); err != nil {
		t.Fatalf("MigrateDown: %v", err)
	}
	if got, want := appliedVersions(t, db), []int64{1, 2, 3}; !slices.Equal(got, want) {
		t.Errorf("applied versions after the rollback = %v, want %v", got, want)
	}
	var columns, workspaces, sessions int
	if err := db.pool.QueryRow(ctx, `SELECT
		(SELECT count(*) FROM information_schema.columns WHERE table_schema = current_schema() AND table_name = 'workspace'),
		(SELECT count(*) FROM workspace WHERE (id::text = $1 AND name = 'Kocoa' AND type = 'company') OR (id::text = $2 AND name = 'Perso' AND type = 'personal')),
		(SELECT count(*) FROM session)`, ids[0], ids[1]).Scan(&columns, &workspaces, &sessions); err != nil {
		t.Fatalf("reading the rolled back schema: %v", err)
	}
	if columns != 3 || workspaces != 2 || sessions != 1 {
		t.Errorf("after the rollback: %d workspace columns, %d workspaces, %d sessions; want 3, 2, 1", columns, workspaces, sessions)
	}
	assertAccountIntact(t, db)
}
