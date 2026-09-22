package store

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5/pgconn"
	"golang.org/x/crypto/bcrypt"
)

const (
	MinPasswordBytes = 12
	MaxPasswordBytes = 72
	bcryptCost       = 12
	undefinedTable   = "42P01"
)

var (
	ErrAccountExists  = errors.New("an account already exists")
	ErrPasswordLength = fmt.Errorf("the password must be between %d and %d bytes long", MinPasswordBytes, MaxPasswordBytes)
	ErrNotMigrated    = errors.New("the database schema is missing: run the migrations first")
)

// CreateAccount stores the one account. The address is canonicalised first, so
// nothing can be created that the sign-in would then refuse to look up.
func (db *DB) CreateAccount(ctx context.Context, email string, password []byte) error {
	email, err := NormalizeEmail(email)
	if err != nil {
		return err
	}
	if len(password) < MinPasswordBytes || len(password) > MaxPasswordBytes {
		return ErrPasswordLength
	}

	hash, err := bcrypt.GenerateFromPassword(password, bcryptCost)
	if err != nil {
		return fmt.Errorf("hashing the password: %w", err)
	}

	ctx, cancel := context.WithTimeout(ctx, operationTimeout)
	defer cancel()

	tag, err := db.pool.Exec(ctx, `INSERT INTO account (id, email, password_hash)
		VALUES (1, $1, $2)
		ON CONFLICT (id) DO NOTHING`, email, string(hash))
	if err != nil {
		if missingSchema(err) {
			return ErrNotMigrated
		}

		return db.fail("storing the account", err)
	}

	if tag.RowsAffected() == 0 {
		return ErrAccountExists
	}

	return nil
}

// missingSchema reports how an un-migrated database answers: the table is not
// there at all.
func missingSchema(err error) bool {
	var pgErr *pgconn.PgError

	return errors.As(err, &pgErr) && pgErr.Code == undefinedTable
}
