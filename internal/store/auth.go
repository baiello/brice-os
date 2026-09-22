package store

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"math"
	"time"

	"github.com/jackc/pgx/v5"
	"golang.org/x/crypto/bcrypt"
)

const (
	// SessionLifetime is the absolute age a session may reach, checked on
	// every request: there is no sliding renewal.
	SessionLifetime = 7 * 24 * time.Hour

	// MaxSessionsPerAccount bounds what one account can keep in storage. The
	// oldest is pruned, which revokes the cookie that carried it.
	MaxSessionsPerAccount = 20

	// LoginBurst and LoginRefill are the token bucket every sign-in attempt
	// spends from, before any password is hashed.
	LoginBurst  = 5
	LoginRefill = 12 * time.Second

	accountID   = 1
	tokenBytes  = 32
	tokenLength = 43 // 32 bytes, base64url, unpadded.
)

// dummyHash is compared against when no account matches, so a wrong address
// costs the same as a wrong password. It is a cost-12 hash of a password
// nobody holds.
const dummyHash = "$2a$12$Ob0nbHYmJ/xNpC4XJ0oSruoJG/ZWBvZbzWQOZXdZEvqEseCCxOU6u"

var (
	// ErrInvalidCredentials is the one answer a failed sign-in gets, whichever
	// half of it was wrong.
	ErrInvalidCredentials = errors.New("the email address or the password is wrong")

	// ErrNoSession reports a cookie that matches no live session.
	ErrNoSession = errors.New("no session matches this token")
)

// Authenticate checks a sign-in and returns the account it belongs to. Every
// failure returns ErrInvalidCredentials; anything else is a database fault the
// caller must not read as a refusal.
func (db *DB) Authenticate(ctx context.Context, email string, password []byte) (int, error) {
	email, err := NormalizeEmail(email)
	if err != nil || len(password) > MaxPasswordBytes {
		return 0, ErrInvalidCredentials
	}

	ctx, cancel := context.WithTimeout(ctx, operationTimeout)
	defer cancel()

	var (
		id   int
		hash string
	)

	err = db.pool.QueryRow(ctx, "SELECT id, password_hash FROM account WHERE email = $1", email).Scan(&id, &hash)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		// Hash anyway: the time this takes must not say whether the account exists.
		_ = bcrypt.CompareHashAndPassword([]byte(dummyHash), password)

		return 0, ErrInvalidCredentials
	case err != nil:
		return 0, db.fail("reading the account", err)
	}

	if bcrypt.CompareHashAndPassword([]byte(hash), password) != nil {
		return 0, ErrInvalidCredentials
	}

	return id, nil
}

// AllowLoginAttempt spends one token from the global bucket. It returns how
// long to wait when there is none left, and an error when the bucket cannot be
// read — which the caller treats as a refusal.
func (db *DB) AllowLoginAttempt(ctx context.Context) (bool, time.Duration, error) {
	ctx, cancel := context.WithTimeout(ctx, operationTimeout)
	defer cancel()

	// Refill and spend in one statement: concurrent attempts queue on the row
	// and re-test the bucket, so the burst holds across containers.
	const spend = `UPDATE login_throttle
		SET tokens = least($1::numeric, tokens + extract(epoch FROM (now() - updated_at)) / $2::numeric) - 1,
		    updated_at = now()
		WHERE id = 1
		  AND least($1::numeric, tokens + extract(epoch FROM (now() - updated_at)) / $2::numeric) >= 1
		RETURNING tokens`

	refill := LoginRefill.Seconds()

	var left float64
	switch err := db.pool.QueryRow(ctx, spend, LoginBurst, refill).Scan(&left); {
	case err == nil:
		return true, 0, nil
	case !errors.Is(err, pgx.ErrNoRows):
		return false, 0, db.fail("spending a sign-in attempt", err)
	}

	const wait = `SELECT greatest(0, (1 - least($1::numeric, tokens + extract(epoch FROM (now() - updated_at)) / $2::numeric)) * $2::numeric)
		FROM login_throttle WHERE id = 1`

	var seconds float64
	if err := db.pool.QueryRow(ctx, wait, LoginBurst, refill).Scan(&seconds); err != nil {
		// The bucket row is missing or unreadable: refuse, and ask for a full
		// period rather than inviting an immediate retry.
		return false, LoginRefill, nil
	}

	return false, time.Duration(math.Ceil(seconds*float64(time.Second/time.Millisecond))) * time.Millisecond, nil
}

// ReplaceSession opens a session and revokes the token the caller arrived
// with, in one transaction: either the old token is dead and the new one
// works, or nothing changed and the caller reports a failure. The token is
// never stored: the row is keyed by its hash. Passing an empty revoke opens a
// session without revoking anything.
func (db *DB) ReplaceSession(ctx context.Context, account int, revoke string) (string, time.Time, error) {
	var raw [tokenBytes]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", time.Time{}, err
	}
	token := base64.RawURLEncoding.EncodeToString(raw[:])
	expires := time.Now().Add(SessionLifetime)

	ctx, cancel := context.WithTimeout(ctx, operationTimeout)
	defer cancel()

	tx, err := db.pool.Begin(ctx)
	if err != nil {
		return "", time.Time{}, db.fail("opening the session", err)
	}
	defer tx.Rollback(ctx)

	// Issuance is serialised on the account row. The sweep below counts the
	// rows this transaction can see, and one that cannot see a concurrent
	// insert prunes nothing for it: without this lock, simultaneous sign-ins
	// each leave a row over the cap.
	if _, err := tx.Exec(ctx, "SELECT FROM account WHERE id = $1 FOR UPDATE", account); err != nil {
		return "", time.Time{}, db.fail("opening the session", err)
	}

	if len(revoke) == tokenLength {
		if _, err := tx.Exec(ctx, "DELETE FROM session WHERE id = $1", sessionKey(revoke)); err != nil {
			return "", time.Time{}, db.fail("revoking the previous session", err)
		}
	}

	if _, err := tx.Exec(ctx,
		"INSERT INTO session (id, account_id, expires_at) VALUES ($1, $2, $3)",
		sessionKey(token), account, expires); err != nil {
		return "", time.Time{}, db.fail("opening the session", err)
	}

	// Sweep on the way in: expired rows go, and so does anything past the cap,
	// oldest first. Storage stays bounded without a job to schedule.
	const sweep = `DELETE FROM session
		WHERE account_id = $1
		  AND (expires_at <= now() OR id NOT IN (
		        SELECT id FROM session
		        WHERE account_id = $1 AND expires_at > now()
		        ORDER BY created_at DESC, id DESC
		        LIMIT $2))`

	if _, err := tx.Exec(ctx, sweep, account, MaxSessionsPerAccount); err != nil {
		return "", time.Time{}, db.fail("pruning the sessions", err)
	}

	if err := tx.Commit(ctx); err != nil {
		return "", time.Time{}, db.fail("opening the session", err)
	}

	return token, expires, nil
}

// LookupSession returns the address the account behind a live token signs in
// under, or ErrNoSession. The account row is joined in, so a session whose
// account is gone is a miss like any other.
func (db *DB) LookupSession(ctx context.Context, token string) (string, error) {
	if len(token) != tokenLength {
		return "", ErrNoSession
	}

	ctx, cancel := context.WithTimeout(ctx, operationTimeout)
	defer cancel()

	const read = `SELECT a.email FROM session s
		JOIN account a ON a.id = s.account_id
		WHERE s.id = $1 AND s.expires_at > now()`

	var email string
	switch err := db.pool.QueryRow(ctx, read, sessionKey(token)).Scan(&email); {
	case errors.Is(err, pgx.ErrNoRows):
		return "", ErrNoSession
	case err != nil:
		return "", db.fail("reading the session", err)
	}

	return email, nil
}

// DeleteSession revokes a token. A token that is already gone is not an error.
func (db *DB) DeleteSession(ctx context.Context, token string) error {
	if len(token) != tokenLength {
		return nil
	}

	ctx, cancel := context.WithTimeout(ctx, operationTimeout)
	defer cancel()

	if _, err := db.pool.Exec(ctx, "DELETE FROM session WHERE id = $1", sessionKey(token)); err != nil {
		return db.fail("closing the session", err)
	}

	return nil
}

func sessionKey(token string) []byte {
	sum := sha256.Sum256([]byte(token))

	return sum[:]
}
