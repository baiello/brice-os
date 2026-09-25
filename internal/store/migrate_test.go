package store

import (
	"context"
	"errors"
	"io/fs"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/jackc/pgx/v5"
	"golang.org/x/crypto/bcrypt"
)

// allVersions is spelled out rather than counted from the embedded files: a
// migration that is added, or lost, has to be a deliberate edit here.
var allVersions = []int64{1, 2, 3, 4, 5, 6, 7}

func TestMigrateUpCreatesTheAccountTable(t *testing.T) {
	db := migratedDB(t)
	ctx := context.Background()

	var count int
	if err := db.pool.QueryRow(ctx, "SELECT count(*) FROM account").Scan(&count); err != nil {
		t.Fatalf("querying the account table: %v", err)
	}
	if count != 0 {
		t.Errorf("a fresh account table holds %d rows, want 0", count)
	}
}

func TestMigrateUpEnforcesASingleAccountRow(t *testing.T) {
	db := migratedDB(t)
	ctx := context.Background()

	if _, err := db.pool.Exec(ctx, "INSERT INTO account (id, email, password_hash) VALUES (2, 'second@example.com', 'hash')"); err == nil {
		t.Error("inserting a second account row: want an error, got none")
	}

	if _, err := db.pool.Exec(ctx, "INSERT INTO account (id, email, password_hash) VALUES (1, 'first@example.com', 'hash')"); err != nil {
		t.Fatalf("inserting the first account row: %v", err)
	}
	if _, err := db.pool.Exec(ctx, "INSERT INTO account (id, email, password_hash) VALUES (1, 'again@example.com', 'hash')"); err == nil {
		t.Error("inserting the account row twice: want an error, got none")
	}
}

func TestMigrateUpIsIdempotent(t *testing.T) {
	db := migratedDB(t)
	ctx := context.Background()

	if _, err := db.pool.Exec(ctx, "INSERT INTO account (id, email, password_hash) VALUES (1, 'brice@example.com', 'hash')"); err != nil {
		t.Fatalf("inserting the account row: %v", err)
	}

	for range 3 {
		if err := db.MigrateUp(ctx); err != nil {
			t.Fatalf("running MigrateUp again: %v", err)
		}
	}

	if got, want := appliedVersions(t, db), allVersions; !slices.Equal(got, want) {
		t.Errorf("applied versions after four runs = %v, want %v", got, want)
	}

	var email string
	if err := db.pool.QueryRow(ctx, "SELECT email FROM account WHERE id = 1").Scan(&email); err != nil {
		t.Fatalf("reading the account row back: %v", err)
	}
	if email != "brice@example.com" {
		t.Errorf("email = %q after re-running the migrations, want %q", email, "brice@example.com")
	}
}

func TestMigrateDownDropsTheWholeSchemaAndUpBringsItBack(t *testing.T) {
	db := migratedDB(t)
	ctx := context.Background()

	for range allVersions {
		if err := db.MigrateDown(ctx); err != nil {
			t.Fatalf("MigrateDown: %v", err)
		}
	}
	for _, table := range []string{"account", "session", "login_throttle", "workspace", "login_source_throttle", "task", "project"} {
		if tableExists(t, db, table) {
			t.Errorf("the %s table survived the rollback", table)
		}
	}
	if applied := appliedVersions(t, db); len(applied) != 0 {
		t.Errorf("%d migration(s) still recorded after the rollback, want 0", len(applied))
	}

	if err := db.MigrateUp(ctx); err != nil {
		t.Fatalf("MigrateUp after the rollback: %v", err)
	}
	for _, table := range []string{"account", "session", "login_throttle", "workspace", "login_source_throttle", "task", "project"} {
		if !tableExists(t, db, table) {
			t.Errorf("the %s table was not re-created", table)
		}
	}
	if got, want := appliedVersions(t, db), allVersions; !slices.Equal(got, want) {
		t.Errorf("applied versions after up/down/up = %v, want %v", got, want)
	}
}

// The authentication schema is added to a database that already holds the
// account created before it existed: applying it, and rolling it back, must
// leave that row untouched.
func TestMigrateAuthIsAdditiveAndPreservesTheAccount(t *testing.T) {
	db := openTestDB(t, testDSN(t))
	ctx := context.Background()

	if err := db.migrateUp(ctx, embeddedUpTo(t, "0001_account.sql")); err != nil {
		t.Fatalf("migrating the account schema alone: %v", err)
	}
	seedAccount(t, db)

	if err := db.migrateUp(ctx, embeddedUpTo(t, "0001_account.sql", "0002_auth.sql")); err != nil {
		t.Fatalf("migrating the authentication schema onto the existing account: %v", err)
	}
	if got, want := appliedVersions(t, db), []int64{1, 2}; !slices.Equal(got, want) {
		t.Fatalf("applied versions = %v, want %v", got, want)
	}
	assertAccountIntact(t, db)

	if _, _, err := db.ReplaceSession(ctx, accountID, ""); err != nil {
		t.Fatalf("ReplaceSession after the upgrade: %v", err)
	}

	if err := db.MigrateDown(ctx); err != nil {
		t.Fatalf("MigrateDown: %v", err)
	}
	if got, want := appliedVersions(t, db), []int64{1}; !slices.Equal(got, want) {
		t.Errorf("applied versions after the rollback = %v, want %v", got, want)
	}
	for _, table := range []string{"session", "login_throttle"} {
		if tableExists(t, db, table) {
			t.Errorf("the %s table survived its rollback", table)
		}
	}
	if !tableExists(t, db, "account") {
		t.Fatal("rolling back the authentication schema dropped the account table")
	}
	assertAccountIntact(t, db)
}

func TestMigrateSourceThrottleKeepsTheDataAndTheGlobalBalance(t *testing.T) {
	db := openTestDB(t, testDSN(t))
	ctx := context.Background()

	release := embeddedUpTo(t, "0001_account.sql", "0002_auth.sql", "0003_workspace.sql", "0004_workspace_context.sql")
	if err := db.migrateUp(ctx, release); err != nil {
		t.Fatalf("migrating the previous release: %v", err)
	}
	seedAccount(t, db)
	if _, _, err := db.ReplaceSession(ctx, accountID, ""); err != nil {
		t.Fatalf("ReplaceSession: %v", err)
	}
	if _, err := db.CreateWorkspace(ctx, "Kocoa", "company", "A description", ""); err != nil {
		t.Fatalf("CreateWorkspace: %v", err)
	}
	execSQL(t, db, "UPDATE login_throttle SET tokens = 2")

	if err := db.migrateUp(ctx, embeddedUpTo(t, "0001_account.sql", "0002_auth.sql", "0003_workspace.sql", "0004_workspace_context.sql", "0005_login_source_throttle.sql")); err != nil {
		t.Fatalf("MigrateUp: %v", err)
	}
	if got := globalTokens(t, db); got != 2 {
		t.Errorf("global tokens = %v after the upgrade, want the balance of 2 kept", got)
	}
	execSQL(t, db, "UPDATE login_throttle SET tokens = 9")
	spend(t, db, sourceA, 1)

	if err := db.MigrateDown(ctx); err != nil {
		t.Fatalf("MigrateDown: %v", err)
	}
	if got, want := appliedVersions(t, db), []int64{1, 2, 3, 4}; !slices.Equal(got, want) {
		t.Errorf("applied versions after the rollback = %v, want %v", got, want)
	}
	if tableExists(t, db, "login_source_throttle") {
		t.Error("the source table survived its rollback")
	}
	if got := globalTokens(t, db); got != 5 {
		t.Errorf("global tokens = %v after the rollback, want the previous burst of 5", got)
	}
	assertAccountIntact(t, db)
	if got := sessionCount(t, db); got != 1 {
		t.Errorf("%d sessions after the rollback, want 1", got)
	}
	workspaces, err := db.ListWorkspaces(ctx)
	if err != nil || len(workspaces) != 1 {
		t.Fatalf("workspaces after the rollback = %+v, %v, want the one created", workspaces, err)
	}
	if w, err := db.Workspace(ctx, workspaces[0].ID); err != nil || w.Description != "A description" {
		t.Errorf("workspace after the rollback = %+v, %v, want its description kept", w, err)
	}
}

// seedAccount writes the account row straight in, with a real cost-12 hash.
func seedAccount(t *testing.T, db *DB) {
	t.Helper()

	hash, err := bcrypt.GenerateFromPassword([]byte(testPassword), bcryptCost)
	if err != nil {
		t.Fatalf("hashing the password: %v", err)
	}

	if _, err := db.pool.Exec(context.Background(),
		"INSERT INTO account (id, email, password_hash) VALUES (1, $1, $2)", testEmail, string(hash)); err != nil {
		t.Fatalf("inserting the account row: %v", err)
	}
}

func assertAccountIntact(t *testing.T, db *DB) {
	t.Helper()

	var email, hash string
	if err := db.pool.QueryRow(context.Background(),
		"SELECT email, password_hash FROM account WHERE id = 1").Scan(&email, &hash); err != nil {
		t.Fatalf("reading the account row: %v", err)
	}
	if email != testEmail {
		t.Errorf("email = %q, want %q", email, testEmail)
	}
	if !strings.HasPrefix(hash, "$2a$12$") {
		t.Errorf("password hash = %q, want the stored cost-12 bcrypt hash", hash)
	}
}

// embeddedUpTo is the embedded schema as it stood at an earlier release: the
// named migrations and nothing after them.
func embeddedUpTo(t *testing.T, names ...string) fs.FS {
	t.Helper()

	fsys := fstest.MapFS{}
	for _, name := range names {
		body, err := fs.ReadFile(migrationFS, migrationDir+"/"+name)
		if err != nil {
			t.Fatalf("reading %s: %v", name, err)
		}
		fsys[name] = &fstest.MapFile{Data: body}
	}

	return fsys
}

func TestMigrateDownReportsAnEmptyHistory(t *testing.T) {
	db := openTestDB(t, testDSN(t))

	err := db.MigrateDown(context.Background())
	if !errors.Is(err, ErrNothingToRollBack) {
		t.Errorf("rolling back an empty history = %v, want ErrNothingToRollBack", err)
	}
}

func TestMigrateUpRollsBackAFailedMigration(t *testing.T) {
	dsn := testDSN(t)
	db := openTestDB(t, dsn)
	ctx := context.Background()

	broken := fstest.MapFS{
		"0001_first.sql":  &fstest.MapFile{Data: []byte("-- +goose Up\nCREATE TABLE first (id integer);\n-- +goose Down\nDROP TABLE first;\n")},
		"0002_broken.sql": &fstest.MapFile{Data: []byte("-- +goose Up\nCREATE TABLE second (id integer);\nINSERT INTO second (id) VALUES (no_such_column);\n-- +goose Down\nDROP TABLE second;\n")},
	}

	err := db.migrateUp(ctx, broken)
	if err == nil {
		t.Fatal("migrating a broken migration: want an error, got none")
	}
	assertNoSecret(t, err.Error(), "local-testing-only", dsn)

	if tableExists(t, db, "second") {
		t.Error("the table the failed migration created was not rolled back")
	}
	if got, want := appliedVersions(t, db), []int64{1}; !slices.Equal(got, want) {
		t.Errorf("applied versions = %v, want %v: the failed migration must not be recorded", got, want)
	}
}

func TestMigrateUpIsSafeToRunConcurrently(t *testing.T) {
	dsn := testDSN(t)
	ctx := context.Background()

	const runners = 4

	var wait sync.WaitGroup
	errs := make([]error, runners)

	for i := range runners {
		db := openTestDB(t, dsn)

		wait.Add(1)
		go func() {
			defer wait.Done()

			errs[i] = db.MigrateUp(ctx)
		}()
	}
	wait.Wait()

	for i, err := range errs {
		if err != nil {
			t.Errorf("concurrent MigrateUp %d: %v", i, err)
		}
	}

	db := openTestDB(t, dsn)
	if got, want := appliedVersions(t, db), allVersions; !slices.Equal(got, want) {
		t.Errorf("applied versions after %d concurrent runs = %v, want %v", runners, got, want)
	}
}

func TestMigrateUpHonoursACancelledCaller(t *testing.T) {
	db := openTestDB(t, testDSN(t))

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	start := time.Now()
	err := db.MigrateUp(ctx)
	if err == nil {
		t.Fatal("migrating with a cancelled context: want an error, got none")
	}
	if !errors.Is(err, context.Canceled) {
		t.Errorf("error = %v, want it to unwrap to context.Canceled", err)
	}
	if elapsed := time.Since(start); elapsed > operationTimeout {
		t.Errorf("a cancelled caller waited %v, want the call to give up at once", elapsed)
	}
}

func TestMigrateUpGivesUpWhenCancelledWaitingForTheLock(t *testing.T) {
	dsn := testDSN(t)
	db := openTestDB(t, dsn)
	ctx := context.Background()

	holder, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatalf("connecting the lock holder: %v", err)
	}
	defer holder.Close(ctx)

	if _, err := holder.Exec(ctx, "SELECT pg_advisory_lock($1)", migrationLock); err != nil {
		t.Fatalf("taking the migration lock: %v", err)
	}

	waiting, cancel := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() { done <- db.MigrateUp(waiting) }()

	waitUntil(t, "the migrator to wait on the held lock", func() bool {
		return db.pool.Stat().AcquiredConns() > 0
	})
	cancel()

	select {
	case err := <-done:
		if err == nil {
			t.Fatal("migrating while another connection holds the lock: want an error, got none")
		}
		if !errors.Is(err, context.Canceled) {
			t.Errorf("error = %v, want it to unwrap to context.Canceled", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the cancelled migration is still waiting for the lock")
	}

	if tableExists(t, db, "account") {
		t.Error("the cancelled run migrated while the lock was held elsewhere")
	}
	waitUntil(t, "the cancelled run to return its connection", func() bool {
		return db.pool.Stat().AcquiredConns() == 0
	})

	if _, err := holder.Exec(ctx, "SELECT pg_advisory_unlock($1)", migrationLock); err != nil {
		t.Fatalf("releasing the migration lock: %v", err)
	}

	if err := db.MigrateUp(ctx); err != nil {
		t.Fatalf("MigrateUp once the lock was released: %v", err)
	}
	if got, want := appliedVersions(t, db), allVersions; !slices.Equal(got, want) {
		t.Errorf("applied versions = %v, want %v", got, want)
	}

	var count int
	if err := db.pool.QueryRow(ctx, "SELECT count(*) FROM account").Scan(&count); err != nil {
		t.Fatalf("querying the account table through the pool: %v", err)
	}
}

func waitUntil(t *testing.T, what string, condition func() bool) {
	t.Helper()

	deadline := time.Now().Add(10 * time.Second)
	for !condition() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func appliedVersions(t *testing.T, db *DB) []int64 {
	t.Helper()

	ctx := context.Background()
	rows, err := db.pool.Query(ctx, "SELECT version_id FROM goose_db_version WHERE is_applied AND version_id > 0 ORDER BY version_id")
	if err != nil {
		t.Fatalf("reading the goose history: %v", err)
	}
	defer rows.Close()

	versions := []int64{}
	for rows.Next() {
		var version int64
		if err := rows.Scan(&version); err != nil {
			t.Fatalf("reading the goose history: %v", err)
		}
		versions = append(versions, version)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("reading the goose history: %v", err)
	}

	return versions
}

func tableExists(t *testing.T, db *DB, name string) bool {
	t.Helper()

	var exists bool
	if err := db.pool.QueryRow(context.Background(),
		"SELECT EXISTS (SELECT 1 FROM pg_tables WHERE schemaname = current_schema() AND tablename = $1)", name).Scan(&exists); err != nil {
		t.Fatalf("looking for the table %s: %v", name, err)
	}

	return exists
}
