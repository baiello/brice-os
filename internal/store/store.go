// Package store keeps the single account this application signs in, and
// owns the connection pool the rest of the program borrows connections from.
package store

import (
	"context"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	maxConns       = 4
	connectTimeout = 5 * time.Second

	pingTimeout      = 5 * time.Second
	operationTimeout = 30 * time.Second
)

// DB is a pool of connections to the application's database.
type DB struct {
	pool *pgxpool.Pool

	// Every error leaving this package goes through sanitize, which needs
	// the DSN to know what to redact.
	dsn string
}

// Open prepares a connection pool without connecting: callers that need to know
// whether the database answers have to Ping.
func Open(ctx context.Context, dsn string) (*DB, error) {
	config, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		return nil, sanitize(dsn, fmt.Errorf("reading the connection string: %w", err))
	}

	config.MaxConns = maxConns
	config.ConnConfig.ConnectTimeout = connectTimeout

	pool, err := pgxpool.NewWithConfig(ctx, config)
	if err != nil {
		return nil, sanitize(dsn, fmt.Errorf("opening the connection pool: %w", err))
	}

	return &DB{pool: pool, dsn: dsn}, nil
}

// Close releases every connection in the pool.
func (db *DB) Close() {
	db.pool.Close()
}

// Ping reports whether the database answers.
func (db *DB) Ping(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, pingTimeout)
	defer cancel()

	if err := db.pool.Ping(ctx); err != nil {
		return db.fail("reaching the database", err)
	}

	return nil
}

// fail wraps a driver error in a message of our own and redacts the connection
// string out of the whole thing.
func (db *DB) fail(what string, err error) error {
	return sanitize(db.dsn, fmt.Errorf("%s: %w", what, err))
}

// redactedError carries a message the secrets have been taken out of, while
// still unwrapping to the original error.
type redactedError struct {
	message string
	err     error
}

func (e *redactedError) Error() string { return e.message }
func (e *redactedError) Unwrap() error { return e.err }

// sanitize removes the connection string and its password from an error
// message: driver errors quote the DSN they failed on, and that DSN carries the
// database password.
func sanitize(dsn string, err error) error {
	if err == nil {
		return nil
	}

	message := err.Error()
	for _, secret := range secretsIn(dsn) {
		message = strings.ReplaceAll(message, secret, "[redacted]")
	}

	return &redactedError{message: message, err: err}
}

// secretsIn lists what must never appear in an error, longest match first.
func secretsIn(dsn string) []string {
	secrets := []string{}
	if dsn != "" {
		secrets = append(secrets, dsn)
	}

	parsed, err := url.Parse(dsn)
	if err != nil || parsed.User == nil {
		return secrets
	}
	if password, set := parsed.User.Password(); set && password != "" {
		secrets = append(secrets, password)
	}

	return secrets
}
