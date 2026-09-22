package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"net/url"
	"os"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"golang.org/x/crypto/bcrypt"
)

const (
	testPassword = "correct horse battery staple"
	testEmail    = "brice@example.com"
)

func testDSN(t *testing.T) string {
	t.Helper()

	base := os.Getenv("TEST_DATABASE_URL")
	if base == "" {
		t.Skip("TEST_DATABASE_URL is not set")
	}

	var suffix [8]byte
	if _, err := rand.Read(suffix[:]); err != nil {
		t.Fatalf("random schema name: %v", err)
	}
	schema := "test_" + hex.EncodeToString(suffix[:])

	ctx := context.Background()
	conn, err := pgx.Connect(ctx, base)
	if err != nil {
		t.Fatalf("connecting to TEST_DATABASE_URL: %v", err)
	}
	defer conn.Close(ctx)

	quoted := pgx.Identifier{schema}.Sanitize()
	if _, err := conn.Exec(ctx, "CREATE SCHEMA "+quoted); err != nil {
		t.Fatalf("creating schema %s: %v", schema, err)
	}

	t.Cleanup(func() {
		ctx := context.Background()
		conn, err := pgx.Connect(ctx, base)
		if err != nil {
			t.Errorf("dropping schema %s: %v", schema, err)

			return
		}
		defer conn.Close(ctx)

		if _, err := conn.Exec(ctx, "DROP SCHEMA "+quoted+" CASCADE"); err != nil {
			t.Errorf("dropping schema %s: %v", schema, err)
		}
	})

	parsed, err := url.Parse(base)
	if err != nil {
		t.Fatalf("parsing TEST_DATABASE_URL: %v", err)
	}
	query := parsed.Query()
	query.Set("search_path", schema)
	parsed.RawQuery = query.Encode()

	return parsed.String()
}

type recorder struct {
	cli
	stdout *bytes.Buffer
	stderr *bytes.Buffer
}

func newCLI(dsn, stdin string) *recorder {
	stdout, stderr := &bytes.Buffer{}, &bytes.Buffer{}

	return &recorder{
		cli: cli{
			getenv: func(name string) string {
				if name == "DATABASE_URL" {
					return dsn
				}

				return ""
			},
			stdin:  strings.NewReader(stdin),
			stdout: stdout,
			stderr: stderr,
		},
		stdout: stdout,
		stderr: stderr,
	}
}

func storedAccount(t *testing.T, dsn string) (string, string) {
	t.Helper()

	ctx := context.Background()
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatalf("connecting to the test schema: %v", err)
	}
	defer conn.Close(ctx)

	var email, hash string
	if err := conn.QueryRow(ctx, "SELECT email, password_hash FROM account WHERE id = 1").Scan(&email, &hash); err != nil {
		t.Fatalf("reading the account row: %v", err)
	}

	return email, hash
}

func TestRunMigratesThenCreatesTheAccount(t *testing.T) {
	dsn := testDSN(t)
	ctx := context.Background()

	migrate := newCLI(dsn, "")
	if err := run(ctx, migrate.cli, []string{"db", "migrate"}); err != nil {
		t.Fatalf("db migrate: %v", err)
	}
	if out := migrate.stdout.String(); !strings.Contains(out, "migration") {
		t.Errorf("db migrate printed %q, want a word about the migrations", out)
	}

	create := newCLI(dsn, testPassword+"\n")
	if err := run(ctx, create.cli, []string{"user", "create", "--email", testEmail, "--password-stdin"}); err != nil {
		t.Fatalf("user create: %v", err)
	}
	if out := create.stdout.String(); !strings.Contains(out, testEmail) {
		t.Errorf("user create printed %q, want the email", out)
	}
	if out := create.stdout.String() + create.stderr.String(); strings.Contains(out, testPassword) {
		t.Error("user create echoed the password")
	}

	email, hash := storedAccount(t, dsn)
	if email != testEmail {
		t.Errorf("stored email = %q, want %q", email, testEmail)
	}
	if strings.Contains(hash, testPassword) {
		t.Fatal("the stored hash contains the password in clear")
	}
	if err := bcrypt.CompareHashAndPassword([]byte(hash), []byte(testPassword)); err != nil {
		t.Errorf("the stored hash does not verify the password: %v", err)
	}

	again := newCLI(dsn, "another password entirely\n")
	err := run(ctx, again.cli, []string{"user", "create", "--email", "someone-else@example.com", "--password-stdin"})
	if err == nil {
		t.Fatal("creating the account twice: want an error, got none")
	}
	if !strings.Contains(err.Error(), "already") {
		t.Errorf("second user create = %v, want an error about the existing account", err)
	}

	if name, second := storedAccount(t, dsn); name != testEmail || second != hash {
		t.Error("the second run overwrote the account")
	}
}

func TestRunCreateAcceptsAnInteractiveConfirmation(t *testing.T) {
	dsn := testDSN(t)
	ctx := context.Background()

	if err := run(ctx, newCLI(dsn, "").cli, []string{"db", "migrate"}); err != nil {
		t.Fatalf("db migrate: %v", err)
	}

	prompts := []string{}
	c := newCLI(dsn, "")
	c.cli.readPassword = func(prompt string) ([]byte, error) {
		prompts = append(prompts, prompt)

		return []byte(testPassword), nil
	}

	if err := run(ctx, c.cli, []string{"user", "create", "--email", testEmail}); err != nil {
		t.Fatalf("user create: %v", err)
	}
	if len(prompts) != 2 {
		t.Fatalf("the password was asked %d time(s), want twice", len(prompts))
	}

	if _, hash := storedAccount(t, dsn); bcrypt.CompareHashAndPassword([]byte(hash), []byte(testPassword)) != nil {
		t.Error("the confirmed password was not the one stored")
	}
}

func TestRunCreateRejectsAMistypedConfirmation(t *testing.T) {
	dsn := testDSN(t)
	ctx := context.Background()

	if err := run(ctx, newCLI(dsn, "").cli, []string{"db", "migrate"}); err != nil {
		t.Fatalf("db migrate: %v", err)
	}

	answers := []string{testPassword, testPassword + " typo"}
	c := newCLI(dsn, "")
	c.cli.readPassword = func(string) ([]byte, error) {
		answer := answers[0]
		answers = answers[1:]

		return []byte(answer), nil
	}

	err := run(ctx, c.cli, []string{"user", "create", "--email", testEmail})
	if err == nil {
		t.Fatal("mistyped confirmation: want an error, got none")
	}
	if strings.Contains(err.Error(), testPassword) {
		t.Errorf("the error echoes the password: %v", err)
	}

	conn, connErr := pgx.Connect(ctx, dsn)
	if connErr != nil {
		t.Fatalf("connecting to the test schema: %v", connErr)
	}
	defer conn.Close(ctx)

	var rows int
	if err := conn.QueryRow(ctx, "SELECT count(*) FROM account").Scan(&rows); err != nil {
		t.Fatalf("counting the account rows: %v", err)
	}
	if rows != 0 {
		t.Errorf("a mistyped confirmation created %d account row(s)", rows)
	}
}

func TestRunCreateWithoutATerminalAsksForPasswordStdin(t *testing.T) {
	c := newCLI("postgres://unused", "")

	err := run(context.Background(), c.cli, []string{"user", "create", "--email", testEmail})
	if err == nil {
		t.Fatal("prompting without a terminal: want an error, got none")
	}
	if !strings.Contains(err.Error(), "--password-stdin") {
		t.Errorf("error = %v, want it to point at --password-stdin", err)
	}
}

func TestRunRejectsAPasswordPassedAsAnArgument(t *testing.T) {
	const secret = "hunter2-on-the-command-line"

	commands := []struct {
		name string
		args []string
	}{
		{name: "--password value", args: []string{"user", "create", "--email", testEmail, "--password", secret}},
		{name: "--password=value", args: []string{"user", "create", "--email", testEmail, "--password=" + secret}},
		{name: "-p value", args: []string{"user", "create", "--email", testEmail, "-p", secret}},
		{name: "--passwd=value", args: []string{"user", "create", "--email", testEmail, "--passwd=" + secret}},
		{name: "--pwd=value", args: []string{"user", "create", "--email", testEmail, "--pwd=" + secret}},
		{name: "--secret=value", args: []string{"user", "create", "--email", testEmail, "--secret=" + secret}},
		{name: "on another command", args: []string{"db", "migrate", "--password=" + secret}},
	}

	for _, tt := range commands {
		t.Run(tt.name, func(t *testing.T) {
			args := tt.args
			c := newCLI("postgres://unused", "")

			err := run(context.Background(), c.cli, args)
			if err == nil {
				t.Fatal("want an error, got none")
			}
			if strings.Contains(err.Error(), secret) {
				t.Errorf("the error echoes the secret: %v", err)
			}
			if out := c.stdout.String() + c.stderr.String(); strings.Contains(out, secret) {
				t.Errorf("the output echoes the secret: %q", out)
			}
			if !strings.Contains(err.Error(), "--password-stdin") {
				t.Errorf("error = %v, want it to point at --password-stdin", err)
			}
		})
	}
}

func TestRunNeverEchoesTheArgumentsItRefuses(t *testing.T) {
	const token = "--arbitrary-sensitive-token"

	commands := []struct {
		name string
		args []string
	}{
		{name: "unknown flag on user create", args: []string{"user", "create", "--email", testEmail, token}},
		{name: "unknown flag alone on user create", args: []string{"user", "create", token}},
		{name: "unknown flag valued on user create", args: []string{"user", "create", token + "=value"}},
		{name: "unknown top-level command", args: []string{token}},
		{name: "unknown db command", args: []string{"db", token}},
		{name: "unknown user command", args: []string{"user", token}},
		{name: "extra argument after db migrate", args: []string{"db", "migrate", token}},
	}

	for _, tt := range commands {
		t.Run(tt.name, func(t *testing.T) {
			c := newCLI("postgres://unused", "")

			err := run(context.Background(), c.cli, tt.args)
			if err == nil {
				t.Fatal("want an error, got none")
			}
			if strings.Contains(err.Error(), token) {
				t.Errorf("the error echoes the refused argument: %v", err)
			}
			if out := c.stdout.String() + c.stderr.String(); strings.Contains(out, token) {
				t.Errorf("the output echoes the refused argument: %q", out)
			}
		})
	}
}

func TestRunRequiresTheDatabaseURL(t *testing.T) {
	commands := [][]string{
		{"db", "migrate"},
		{"user", "create", "--email", testEmail, "--password-stdin"},
	}

	for _, args := range commands {
		t.Run(args[0]+" "+args[1], func(t *testing.T) {
			c := newCLI("", testPassword+"\n")

			err := run(context.Background(), c.cli, args)
			if err == nil {
				t.Fatal("want an error, got none")
			}
			if !strings.Contains(err.Error(), "DATABASE_URL") {
				t.Errorf("error = %v, want it to name DATABASE_URL", err)
			}
		})
	}
}

func TestRunReportsAnUnreachableDatabaseWithoutLeakingTheDSN(t *testing.T) {
	const dsn = "postgres://brice:hunter2-very-secret@127.0.0.1:1/brice?sslmode=disable"

	c := newCLI(dsn, "")

	err := run(context.Background(), c.cli, []string{"db", "migrate"})
	if err == nil {
		t.Fatal("migrating against a closed port: want an error, got none")
	}
	if strings.Contains(err.Error(), "hunter2-very-secret") || strings.Contains(err.Error(), dsn) {
		t.Errorf("the error leaks the connection string: %v", err)
	}
}

func TestRunRejectsUnknownCommands(t *testing.T) {
	commands := [][]string{
		{"nonsense"},
		{"db"},
		{"db", "rollback"},
		{"user"},
		{"user", "delete"},
		{"db", "migrate", "extra"},
		{"db", "migrate", "sideways"},
		{"db", "migrate", "down", "--yes"},
		{"db", "migrate", "up", "--confirm-destructive"},
		{"user", "create", "--email", testEmail, "--password-stdin", "extra"},
		{"user", "create", "--unknown-flag"},
	}

	for _, args := range commands {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			c := newCLI("postgres://unused", "")

			if err := run(context.Background(), c.cli, args); err == nil {
				t.Fatal("want an error, got none")
			}
		})
	}
}

func TestRunCreateRequiresAnEmail(t *testing.T) {
	c := newCLI("postgres://unused", testPassword+"\n")

	err := run(context.Background(), c.cli, []string{"user", "create", "--password-stdin"})
	if err == nil {
		t.Fatal("want an error, got none")
	}
	if !strings.Contains(err.Error(), "--email") {
		t.Errorf("error = %v, want it to name --email", err)
	}
}

func TestRunMigrateUpAppliesTheMigrations(t *testing.T) {
	dsn := testDSN(t)

	c := newCLI(dsn, "")
	if err := run(context.Background(), c.cli, []string{"db", "migrate", "up"}); err != nil {
		t.Fatalf("db migrate up: %v", err)
	}
	if out := c.stdout.String(); !strings.Contains(out, "migration") {
		t.Errorf("printed %q, want a word about the migrations", out)
	}
	if !hasTable(t, dsn, "account") {
		t.Error("the account table is missing after the migrations ran")
	}
}

func TestRunMigrateDownRollsBackOneStep(t *testing.T) {
	dsn := testDSN(t)
	ctx := context.Background()

	if err := run(ctx, newCLI(dsn, "").cli, []string{"db", "migrate", "up"}); err != nil {
		t.Fatalf("db migrate up: %v", err)
	}

	// One step is one migration: the authentication tables go first, and the
	// account table only on the step after.
	c := newCLI(dsn, "")
	if err := run(ctx, c.cli, []string{"db", "migrate", "down", "--confirm-destructive"}); err != nil {
		t.Fatalf("db migrate down --confirm-destructive: %v", err)
	}
	if hasTable(t, dsn, "session") {
		t.Error("the session table survived the confirmed rollback")
	}
	if !hasTable(t, dsn, "account") {
		t.Error("the rollback went past the authentication schema")
	}

	if err := run(ctx, newCLI(dsn, "").cli, []string{"db", "migrate", "down", "--confirm-destructive"}); err != nil {
		t.Fatalf("the second db migrate down: %v", err)
	}
	if hasTable(t, dsn, "account") {
		t.Error("the account table survived its own rollback")
	}

	if err := run(ctx, newCLI(dsn, "").cli, []string{"db", "migrate", "up"}); err != nil {
		t.Fatalf("db migrate up after the rollback: %v", err)
	}
	for _, table := range []string{"account", "session", "login_throttle"} {
		if !hasTable(t, dsn, table) {
			t.Errorf("the %s table was not re-created", table)
		}
	}
}

// The refusal must come before anything touches the database: pointed at a
// closed port, the command still fails on the missing confirmation.
func TestRunMigrateDownRefusesBeforeOpeningTheDatabase(t *testing.T) {
	const dsn = "postgres://brice:hunter2-very-secret@127.0.0.1:1/brice?sslmode=disable"

	c := newCLI(dsn, "")

	err := run(context.Background(), c.cli, []string{"db", "migrate", "down"})
	if err == nil {
		t.Fatal("db migrate down without the confirmation: want an error, got none")
	}
	if !strings.Contains(err.Error(), "--confirm-destructive") {
		t.Errorf("error = %v, want the refusal rather than a connection failure", err)
	}
	if strings.Contains(err.Error(), "hunter2-very-secret") || strings.Contains(err.Error(), dsn) {
		t.Errorf("the error leaks the connection string: %v", err)
	}
}

func hasTable(t *testing.T, dsn, name string) bool {
	t.Helper()

	ctx := context.Background()
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatalf("connecting to the test schema: %v", err)
	}
	defer conn.Close(ctx)

	var exists bool
	if err := conn.QueryRow(ctx,
		"SELECT EXISTS (SELECT 1 FROM pg_tables WHERE schemaname = current_schema() AND tablename = $1)", name).Scan(&exists); err != nil {
		t.Fatalf("looking for the table %s: %v", name, err)
	}

	return exists
}

func TestRunCreateRefusesAnInvalidEmailBeforeAskingForAPassword(t *testing.T) {
	for _, bad := range []string{"brice", "Brice <brice@example.com>", "brice@localhost", "a@b.c, d@e.fr"} {
		c := newCLI("postgres://unused", testPassword+"\n")
		c.cli.readPassword = func(string) ([]byte, error) {
			t.Errorf("the password was asked for before %q was refused", bad)

			return []byte(testPassword), nil
		}

		err := run(context.Background(), c.cli, []string{"user", "create", "--email", bad})
		if err == nil {
			t.Fatalf("user create --email %q: want an error, got none", bad)
		}
		if !strings.Contains(err.Error(), "email") {
			t.Errorf("error = %v, want it to name the email address", err)
		}
	}
}

func TestUsageNamesTheCreateCommand(t *testing.T) {
	if !strings.Contains(usage, "user create --email") {
		t.Error("the usage does not name `user create --email`")
	}
}
