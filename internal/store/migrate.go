package store

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"io/fs"

	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"
	"github.com/pressly/goose/v3/lock"
)

//go:embed migrations/*.sql
var migrationFS embed.FS

const migrationDir = "migrations"

// The identifier every migrating process contends on, so two deploys cannot
// migrate the same database at once.
const migrationLock int64 = 7_395_204_118_477_301

// ErrNothingToRollBack reports that the history is already empty.
var ErrNothingToRollBack = errors.New("no migration is left to roll back")

// MigrateUp applies every embedded migration the database has not run yet.
func (db *DB) MigrateUp(ctx context.Context) error {
	fsys, err := embeddedMigrations()
	if err != nil {
		return err
	}

	return db.migrateUp(ctx, fsys)
}

// MigrateDown rolls back the migration applied last, and only that one.
func (db *DB) MigrateDown(ctx context.Context) error {
	fsys, err := embeddedMigrations()
	if err != nil {
		return err
	}

	return db.migrateDown(ctx, fsys)
}

func (db *DB) migrateUp(ctx context.Context, fsys fs.FS) error {
	return db.migrating(ctx, fsys, func(ctx context.Context, provider *goose.Provider) error {
		if _, err := provider.Up(ctx); err != nil {
			return db.fail("applying the migrations", err)
		}

		return nil
	})
}

func (db *DB) migrateDown(ctx context.Context, fsys fs.FS) error {
	return db.migrating(ctx, fsys, func(ctx context.Context, provider *goose.Provider) error {
		switch _, err := provider.Down(ctx); {
		case errors.Is(err, goose.ErrNoNextVersion):
			return ErrNothingToRollBack
		case err != nil:
			return db.fail("rolling back the last migration", err)
		}

		return nil
	})
}

// migrating runs one step against a goose provider of its own: the provider
// borrows connections from the pool, so migrations run under the same settings
// as the rest of the program, search_path included.
func (db *DB) migrating(ctx context.Context, fsys fs.FS, step func(context.Context, *goose.Provider) error) error {
	locker, err := lock.NewPostgresSessionLocker(lock.WithLockID(migrationLock))
	if err != nil {
		return db.fail("preparing the migration lock", err)
	}

	sqlDB := stdlib.OpenDBFromPool(db.pool)
	// Returns the borrowed connections to the pool; the pool itself stays open.
	defer sqlDB.Close()

	provider, err := goose.NewProvider(goose.DialectPostgres, sqlDB, fsys,
		goose.WithSessionLocker(locker),
		goose.WithDisableGlobalRegistry(true),
	)
	if err != nil {
		return db.fail("preparing the migrator", err)
	}

	ctx, cancel := context.WithTimeout(ctx, operationTimeout)
	defer cancel()

	return step(ctx, provider)
}

func embeddedMigrations() (fs.FS, error) {
	fsys, err := fs.Sub(migrationFS, migrationDir)
	if err != nil {
		return nil, fmt.Errorf("reading the embedded migrations: %w", err)
	}

	return fsys, nil
}
