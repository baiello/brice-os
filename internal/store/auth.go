package store

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"math"
	"net/netip"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"golang.org/x/crypto/bcrypt"
)

const (
	// SessionLifetime is the absolute age a session may reach, checked on
	// every request: there is no sliding renewal.
	SessionLifetime = 7 * 24 * time.Hour

	// MaxSessionsPerAccount bounds what one account can keep in storage. The
	// oldest is pruned, which revokes the cookie that carried it.
	MaxSessionsPerAccount = 20

	// LoginSourceBurst and LoginSourceRefill are the bucket each source spends
	// from; LoginGlobalBurst and LoginGlobalRefill bound the hashing every
	// source shares, across containers. A cost-12 comparison takes about
	// 0.23 s of one local core, so the global rate is under an eighth of it.
	LoginSourceBurst  = 5
	LoginSourceRefill = 12 * time.Second
	LoginGlobalBurst  = 10
	LoginGlobalRefill = 2 * time.Second

	// MaxLoginSources bounds the source rows. A source is kept sourceTTL after
	// its last admitted attempt, longer than an empty bucket takes to refill,
	// so forgetting it grants nothing.
	MaxLoginSources = 4096
	sourceTTL       = 10 * time.Minute
	expiredBatch    = 64
	quotaTimeout    = time.Second
	lockTimeout     = "250ms"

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

// AllowLoginAttempt spends one token from the source's bucket and one from the
// global bucket, both or neither, before any password is hashed. It returns how
// long to wait when either is empty, and an error when the buckets cannot be
// read — which the caller treats as a refusal.
func (db *DB) AllowLoginAttempt(ctx context.Context, source netip.Prefix) (bool, time.Duration, error) {
	if !LoginSource(source) {
		return false, 0, errors.New("the sign-in source is not a masked /32 or /64")
	}

	// A queue of attempts waits on one row: better to refuse quickly than to
	// hold a connection of the small pool for the general timeout.
	ctx, cancel := context.WithTimeout(ctx, quotaTimeout)
	defer cancel()

	tx, err := db.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.ReadCommitted})
	if err != nil {
		return false, 0, db.fail("reading the sign-in throttle", err)
	}
	defer tx.Rollback(ctx)

	allowed, wait, err := spendLoginTokens(ctx, tx, source)
	var pgErr *pgconn.PgError
	switch {
	case errors.As(err, &pgErr) && pgErr.Code == "55P03":
		// Another attempt holds the throttle: this one is refused, not failed.
		return false, time.Second, nil
	case err != nil:
		return false, 0, db.fail("reading the sign-in throttle", err)
	}

	if err := tx.Commit(ctx); err != nil {
		return false, 0, db.fail("spending a sign-in attempt", err)
	}

	return allowed, wait, nil
}

// spendLoginTokens decides under the global row lock, which every writer of
// either table takes first: refill, cleanup, count and insert are serialised
// across containers, and no two transactions lock in different orders.
func spendLoginTokens(ctx context.Context, tx pgx.Tx, source netip.Prefix) (bool, time.Duration, error) {
	if _, err := tx.Exec(ctx, "SELECT set_config('lock_timeout', $1, true)", lockTimeout); err != nil {
		return false, 0, err
	}

	var global bucket
	if err := tx.QueryRow(ctx, "SELECT tokens, updated_at FROM login_throttle WHERE id = 1 FOR UPDATE").
		Scan(&global.tokens, &global.at); err != nil {
		return false, 0, err
	}

	// The clock is read once the lock is held: the transaction clock would be
	// as old as the wait.
	var now time.Time
	if err := tx.QueryRow(ctx, "SELECT clock_timestamp()").Scan(&now); err != nil {
		return false, 0, err
	}

	key := source.String()

	const cleanup = `DELETE FROM login_source_throttle
		WHERE source IN (SELECT source FROM login_source_throttle WHERE expires_at <= $1 ORDER BY expires_at LIMIT $2)
		   OR (source = $3::cidr AND expires_at <= $1)`
	if _, err := tx.Exec(ctx, cleanup, now, expiredBatch, key); err != nil {
		return false, 0, err
	}

	own := bucket{tokens: LoginSourceBurst, at: now}
	switch err := tx.QueryRow(ctx, "SELECT tokens, updated_at FROM login_source_throttle WHERE source = $1::cidr", key).
		Scan(&own.tokens, &own.at); {
	case errors.Is(err, pgx.ErrNoRows):
		var stored int
		var earliest *time.Time
		if err := tx.QueryRow(ctx, "SELECT count(*), min(expires_at) FROM login_source_throttle").Scan(&stored, &earliest); err != nil {
			return false, 0, err
		}
		if stored >= MaxLoginSources {
			wait := sourceTTL
			if earliest != nil {
				wait = min(sourceTTL, max(time.Second, earliest.Sub(now)))
			}

			return false, wait, nil
		}
	case err != nil:
		return false, 0, err
	default:
		own.refill(now, LoginSourceBurst, LoginSourceRefill)
		if own.tokens < 1 {
			return false, own.wait(now, LoginSourceRefill), nil
		}
	}

	global.refill(now, LoginGlobalBurst, LoginGlobalRefill)
	if global.tokens < 1 {
		return false, global.wait(now, LoginGlobalRefill), nil
	}

	if _, err := tx.Exec(ctx, "UPDATE login_throttle SET tokens = $1, updated_at = $2 WHERE id = 1",
		global.tokens-1, global.at); err != nil {
		return false, 0, err
	}

	const upsert = `INSERT INTO login_source_throttle (source, tokens, updated_at, expires_at)
		VALUES ($1::cidr, $2, $3, $4)
		ON CONFLICT (source) DO UPDATE SET tokens = excluded.tokens, updated_at = excluded.updated_at, expires_at = excluded.expires_at`
	if _, err := tx.Exec(ctx, upsert, key, own.tokens-1, own.at, own.at.Add(sourceTTL)); err != nil {
		return false, 0, err
	}

	return true, 0, nil
}

// LoginSource reports whether a prefix is a key the source throttle accepts:
// one IPv4 address, or one IPv6 /64.
func LoginSource(source netip.Prefix) bool {
	switch {
	case !source.IsValid() || source != source.Masked():
		return false
	case source.Addr().Is4():
		return source.Bits() == 32
	default:
		return !source.Addr().Is4In6() && source.Addr().Zone() == "" && source.Bits() == 64
	}
}

type bucket struct {
	tokens float64
	at     time.Time
}

// refill brings the bucket to now. A clock that went back refills nothing,
// and the stored time never moves backwards.
func (b *bucket) refill(now time.Time, burst int, period time.Duration) {
	if now.After(b.at) {
		b.tokens = min(float64(burst), b.tokens+now.Sub(b.at).Seconds()/period.Seconds())
		b.at = now
	}
}

// wait counts from the stored time, which a clock that went back leaves ahead
// of now: refilling only starts once now reaches it.
func (b bucket) wait(now time.Time, period time.Duration) time.Duration {
	seconds := max(0, b.at.Sub(now).Seconds()) + max(0, (1-b.tokens)*period.Seconds())

	return time.Duration(math.Ceil(seconds*1000)) * time.Millisecond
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
