package main

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"golang.org/x/term"

	"github.com/baiello/brice-os/internal/store"
)

const usage = `usage:
  brice-os                                                     start the web server
  brice-os db migrate up                                       apply the database migrations
  brice-os db migrate                                          the same thing, spelled shorter
  brice-os db migrate down --confirm-destructive               undo the last migration, losing what it created
  brice-os user create --email <address> [--password-stdin]    create the one account
  brice-os user seed                                           create the non-production test account unless one exists

The database is read from the DATABASE_URL environment variable. user seed runs only
when APP_ENV is development, test or review, and reads TEST_EMAIL and
TEST_PASSWORD.`

const (
	commandNeedsDatabase = "DATABASE_URL is not set: point it at the PostgreSQL database"
	serverNeedsDatabase  = "DATABASE_URL is not set: the pages are private now, so the server has no account to sign in and refuses to start"
)

type cli struct {
	getenv func(name string) string
	stdin  io.Reader
	stdout io.Writer
	stderr io.Writer

	readPassword func(prompt string) ([]byte, error)
}

func run(ctx context.Context, c cli, args []string) error {
	if err := rejectValuedPasswordStdin(args); err != nil {
		return err
	}

	if len(args) == 0 {
		return fmt.Errorf("no command given\n\n%s", usage)
	}

	switch args[0] {
	case "db":
		return runDB(ctx, c, args[1:])
	case "user":
		return runUser(ctx, c, args[1:])
	default:
		return fmt.Errorf("unknown command\n\n%s", usage)
	}
}

// rejectValuedPasswordStdin refuses --password-stdin=<secret>. flag.Parse
// refuses it too, but only the generic "invalid arguments": here the operator
// is told the value was read as a password. Any other way of putting a
// password on the command line is an unknown flag, and unknown flags are
// already refused without repeating what they held.
func rejectValuedPasswordStdin(args []string) error {
	for _, arg := range args {
		if !strings.HasPrefix(arg, "-") {
			continue
		}

		if name, _, hasValue := strings.Cut(strings.TrimLeft(arg, "-"), "="); hasValue && name == "password-stdin" {
			return errors.New("--password-stdin takes no value: it reads the password from standard input. Pass it on its own and pipe the password in")
		}
	}

	return nil
}

func runDB(ctx context.Context, c cli, args []string) error {
	if len(args) == 0 || args[0] != "migrate" {
		return fmt.Errorf("unknown db command\n\n%s", usage)
	}

	args = args[1:]

	direction := "up"
	if len(args) > 0 {
		direction, args = args[0], args[1:]
	}

	switch direction {
	case "up":
		if len(args) != 0 {
			return fmt.Errorf("db migrate up takes no argument\n\n%s", usage)
		}

		return migrateUp(ctx, c)
	case "down":
		return migrateDown(ctx, c, args)
	default:
		return fmt.Errorf("unknown db migrate command\n\n%s", usage)
	}
}

func migrateUp(ctx context.Context, c cli) error {
	ctx, stop := interruptible(ctx)
	defer stop()

	db, err := openDatabase(ctx, c.getenv, commandNeedsDatabase)
	if err != nil {
		return err
	}
	defer db.Close()

	if err := db.MigrateUp(ctx); err != nil {
		return err
	}

	fmt.Fprintln(c.stdout, "The migrations are applied.")

	return nil
}

func migrateDown(ctx context.Context, c cli, args []string) error {
	flags := flag.NewFlagSet("db migrate down", flag.ContinueOnError)
	flags.SetOutput(io.Discard)

	confirmed := flags.Bool("confirm-destructive", false, "go ahead with a rollback that destroys data")

	if err := flags.Parse(args); err != nil {
		return fmt.Errorf("invalid db migrate down arguments\n\n%s", usage)
	}
	if flags.NArg() != 0 {
		return fmt.Errorf("db migrate down takes no positional argument\n\n%s", usage)
	}

	// Refused before the database is even opened: an unconfirmed rollback
	// never reaches it.
	if !*confirmed {
		return errors.New("db migrate down undoes the last migration and drops what it created, data included: nothing was done. Pass --confirm-destructive to go ahead")
	}

	ctx, stop := interruptible(ctx)
	defer stop()

	db, err := openDatabase(ctx, c.getenv, commandNeedsDatabase)
	if err != nil {
		return err
	}
	defer db.Close()

	switch err := db.MigrateDown(ctx); {
	case errors.Is(err, store.ErrNothingToRollBack):
		return errors.New("there is no migration left to roll back: nothing was done")
	case err != nil:
		return err
	}

	fmt.Fprintln(c.stdout, "The last migration is rolled back.")

	return nil
}

func runUser(ctx context.Context, c cli, args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("unknown user command\n\n%s", usage)
	}

	switch args[0] {
	case "create":
		return createUser(ctx, c, args[1:])
	case "seed":
		return seedUser(ctx, c, args[1:])
	default:
		return fmt.Errorf("unknown user command\n\n%s", usage)
	}
}

func createUser(ctx context.Context, c cli, args []string) error {
	flags := flag.NewFlagSet("user create", flag.ContinueOnError)
	flags.SetOutput(io.Discard)

	address := flags.String("email", "", "address the account signs in under")
	passwordStdin := flags.Bool("password-stdin", false, "read the password from standard input instead of prompting")

	if err := flags.Parse(args); err != nil {
		return fmt.Errorf("invalid user create arguments\n\n%s", usage)
	}
	if flags.NArg() != 0 {
		return fmt.Errorf("user create takes no positional argument\n\n%s", usage)
	}
	if strings.TrimSpace(*address) == "" {
		return fmt.Errorf("user create needs --email\n\n%s", usage)
	}

	// Checked before anything is typed: a refused address must not cost the
	// operator two password prompts.
	email, err := store.NormalizeEmail(*address)
	if err != nil {
		return err
	}

	password, err := passwordFor(c, *passwordStdin)
	if err != nil {
		return err
	}

	ctx, stop := interruptible(ctx)
	defer stop()

	db, err := openDatabase(ctx, c.getenv, commandNeedsDatabase)
	if err != nil {
		return err
	}
	defer db.Close()

	switch err := db.CreateAccount(ctx, email, password); {
	case errors.Is(err, store.ErrAccountExists):
		return errors.New("an account already exists: this application signs in a single user, and its account is never replaced from the command line")
	case errors.Is(err, store.ErrNotMigrated):
		return errors.New("the database schema is missing: run `brice-os db migrate up` first")
	case err != nil:
		return err
	}

	fmt.Fprintf(c.stdout, "The account %q is created.\n", email)

	return nil
}

func seedUser(ctx context.Context, c cli, args []string) error {
	if len(args) != 0 {
		return fmt.Errorf("user seed takes no argument\n\n%s", usage)
	}

	switch c.getenv("APP_ENV") {
	case "development", "test", "review":
	default:
		return errors.New("user seed refused: APP_ENV must be exactly development, test or review. Nothing else was read")
	}

	address := c.getenv("TEST_EMAIL")
	password := c.getenv("TEST_PASSWORD")

	var missing []string
	if address == "" {
		missing = append(missing, "TEST_EMAIL")
	}
	if password == "" {
		missing = append(missing, "TEST_PASSWORD")
	}
	if len(missing) > 0 {
		return fmt.Errorf("user seed needs %s: set it in the environment", strings.Join(missing, " and "))
	}

	email, err := store.NormalizeEmail(address)
	if err != nil {
		return err
	}
	if len(password) < store.MinPasswordBytes || len(password) > store.MaxPasswordBytes {
		return store.ErrPasswordLength
	}

	ctx, stop := interruptible(ctx)
	defer stop()

	db, err := openDatabase(ctx, c.getenv, commandNeedsDatabase)
	if err != nil {
		return err
	}
	defer db.Close()

	switch err := db.CreateAccount(ctx, email, []byte(password)); {
	case errors.Is(err, store.ErrAccountExists):
		fmt.Fprintln(c.stdout, "An account already exists: it is left unchanged.")

		return nil
	case errors.Is(err, store.ErrNotMigrated):
		return errors.New("the database schema is missing: run `brice-os db migrate up` first")
	case err != nil:
		return err
	}

	fmt.Fprintf(c.stdout, "The account %q is seeded.\n", email)

	return nil
}

func interruptible(ctx context.Context) (context.Context, context.CancelFunc) {
	return signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
}

func passwordFor(c cli, fromStdin bool) ([]byte, error) {
	if fromStdin {
		return passwordFromStdin(c.stdin)
	}

	ask := c.readPassword
	if ask == nil {
		ask = terminalPassword(c.stdin, c.stderr)
	}

	first, err := ask("Password: ")
	if err != nil {
		return nil, err
	}

	confirmation, err := ask("Confirm the password: ")
	if err != nil {
		return nil, err
	}

	if !bytes.Equal(first, confirmation) {
		return nil, errors.New("the two passwords do not match: nothing was stored")
	}

	return first, nil
}

func passwordFromStdin(stdin io.Reader) ([]byte, error) {
	const readLimit = store.MaxPasswordBytes + 2

	line, err := bufio.NewReader(io.LimitReader(stdin, readLimit)).ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("reading the password from standard input: %w", err)
	}

	password := strings.TrimRight(line, "\r\n")
	if len(password) > store.MaxPasswordBytes {
		return nil, store.ErrPasswordLength
	}

	return []byte(password), nil
}

func terminalPassword(stdin io.Reader, stderr io.Writer) func(string) ([]byte, error) {
	return func(prompt string) ([]byte, error) {
		file, ok := stdin.(*os.File)
		if !ok || !term.IsTerminal(int(file.Fd())) {
			return nil, errors.New("standard input is not a terminal, so the password cannot be asked for without echoing it: pipe it in and pass --password-stdin")
		}

		fmt.Fprint(stderr, prompt)
		password, err := term.ReadPassword(int(file.Fd()))
		fmt.Fprintln(stderr)
		if err != nil {
			return nil, fmt.Errorf("reading the password: %w", err)
		}

		return password, nil
	}
}

// openDatabase opens the pool DATABASE_URL points at and proves the database
// answers, so a caller holding a pool holds a usable one. The address is
// required everywhere; refused says why, because the command line and the
// server refuse for different reasons.
//
// The empty check is what produces that message: ParseConfig accepts an empty
// string, falling back to the PG* variables.
func openDatabase(ctx context.Context, getenv func(string) string, refused string) (*store.DB, error) {
	dsn := getenv("DATABASE_URL")
	if dsn == "" {
		return nil, errors.New(refused)
	}

	db, err := store.Open(ctx, dsn)
	if err != nil {
		return nil, err
	}

	if err := db.Ping(ctx); err != nil {
		db.Close()

		return nil, err
	}

	return db, nil
}
