package store

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

// testDSN gives the test a schema of its own inside the shared test database:
// tests can run in parallel, and each one starts on an empty schema.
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

// migratedDB is what most tests start from: an empty schema with the schema
// applied to it.
func migratedDB(t *testing.T) *DB {
	t.Helper()

	db := openTestDB(t, testDSN(t))
	if err := db.MigrateUp(context.Background()); err != nil {
		t.Fatalf("MigrateUp: %v", err)
	}

	return db
}

func openTestDB(t *testing.T, dsn string) *DB {
	t.Helper()

	db, err := Open(context.Background(), dsn)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(db.Close)

	return db
}

func TestOpenBoundsThePool(t *testing.T) {
	db := openTestDB(t, testDSN(t))

	config := db.pool.Config()
	if config.MaxConns != 4 {
		t.Errorf("MaxConns = %d, want 4", config.MaxConns)
	}
	if config.ConnConfig.ConnectTimeout != 5*time.Second {
		t.Errorf("ConnectTimeout = %v, want 5s", config.ConnConfig.ConnectTimeout)
	}
}

func TestOpenRejectsAnUnusableConnectionStringWithoutLeakingIt(t *testing.T) {
	const dsn = "postgres://brice:hunter2-very-secret@example.invalid:5432/brice?sslmode=disable&pool_max_conns=nonsense"

	_, err := Open(context.Background(), dsn)
	if err == nil {
		t.Fatal("Open on an unparsable connection string: want an error, got none")
	}

	assertNoSecret(t, err.Error(), "hunter2-very-secret", dsn)
}

func TestPingReportsAnUnreachableServerWithoutLeakingTheDSN(t *testing.T) {
	const dsn = "postgres://brice:hunter2-very-secret@127.0.0.1:1/brice?sslmode=disable"

	db, err := Open(context.Background(), dsn)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer db.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	err = db.Ping(ctx)
	if err == nil {
		t.Fatal("Ping on a closed port: want an error, got none")
	}

	assertNoSecret(t, err.Error(), "hunter2-very-secret", dsn)
}

func TestSanitizeRedactsTheConnectionStringAndItsPassword(t *testing.T) {
	const dsn = "postgres://brice:hunter2-very-secret@db.example.com:5432/brice"

	tests := []struct {
		name    string
		message string
	}{
		{name: "the whole DSN", message: "failed to connect to " + dsn + ": timeout"},
		{name: "the password alone", message: `failed to connect: password "hunter2-very-secret" rejected`},
		{name: "nothing secret", message: "relation \"account\" does not exist"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := sanitize(dsn, errors.New(tt.message))
			if got == nil {
				t.Fatal("sanitize returned nil for a non-nil error")
			}

			assertNoSecret(t, got.Error(), "hunter2-very-secret", dsn)
		})
	}

	if sanitize(dsn, nil) != nil {
		t.Error("sanitize(nil) = non-nil, want nil")
	}
}

func assertNoSecret(t *testing.T, message, password, dsn string) {
	t.Helper()

	if strings.Contains(message, password) {
		t.Errorf("message leaks the password: %q", message)
	}
	if strings.Contains(message, dsn) {
		t.Errorf("message leaks the connection string: %q", message)
	}
}
