package store

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"
)

func accountDB(t *testing.T) *DB {
	t.Helper()

	db := migratedDB(t)
	if err := db.CreateAccount(context.Background(), testEmail, []byte(testPassword)); err != nil {
		t.Fatalf("CreateAccount: %v", err)
	}

	return db
}

func TestAuthenticateAcceptsTheAccountPassword(t *testing.T) {
	db := accountDB(t)

	id, err := db.Authenticate(context.Background(), testEmail, []byte(testPassword))
	if err != nil {
		t.Fatalf("Authenticate: %v", err)
	}
	if id != accountID {
		t.Errorf("account id = %d, want %d", id, accountID)
	}
}

func TestAuthenticateCanonicalisesTheEmailTheWayTheCLIDoes(t *testing.T) {
	db := accountDB(t)

	if _, err := db.Authenticate(context.Background(), "  Brice@Example.COM\t", []byte(testPassword)); err != nil {
		t.Errorf("Authenticate with a padded, mixed-case address: %v", err)
	}
	if _, err := db.Authenticate(context.Background(), testEmail, []byte(" "+testPassword)); !errors.Is(err, ErrInvalidCredentials) {
		t.Errorf("Authenticate with a padded password = %v, want ErrInvalidCredentials: the password is never trimmed", err)
	}
}

func TestAuthenticateRejectsAWrongPassword(t *testing.T) {
	db := accountDB(t)

	if _, err := db.Authenticate(context.Background(), testEmail, []byte("not-the-password")); !errors.Is(err, ErrInvalidCredentials) {
		t.Errorf("Authenticate with a wrong password = %v, want ErrInvalidCredentials", err)
	}
}

func TestAuthenticateComparesADummyHashForAnAbsentAccount(t *testing.T) {
	db := accountDB(t)

	if _, err := db.Authenticate(context.Background(), "someone-else@example.com", []byte(testPassword)); !errors.Is(err, ErrInvalidCredentials) {
		t.Errorf("Authenticate with an unknown address = %v, want ErrInvalidCredentials", err)
	}

	// The absent-account path must do the same work as the present one, or the
	// response time tells an attacker which addresses exist.
	cost, err := bcrypt.Cost([]byte(dummyHash))
	if err != nil {
		t.Fatalf("the dummy hash is not a bcrypt hash: %v", err)
	}
	if cost != bcryptCost {
		t.Errorf("dummy hash cost = %d, want %d", cost, bcryptCost)
	}
	if bcrypt.CompareHashAndPassword([]byte(dummyHash), []byte(testPassword)) == nil {
		t.Error("the dummy hash matches a real password")
	}
}

func TestAuthenticateRejectsOversizedFieldsWithoutHashing(t *testing.T) {
	db := accountDB(t)
	ctx := context.Background()

	if _, err := db.Authenticate(ctx, overLongEmail, []byte(testPassword)); !errors.Is(err, ErrInvalidCredentials) {
		t.Errorf("Authenticate with an oversized address = %v, want ErrInvalidCredentials", err)
	}
	if _, err := db.Authenticate(ctx, testEmail, []byte(strings.Repeat("a", MaxPasswordBytes+1))); !errors.Is(err, ErrInvalidCredentials) {
		t.Errorf("Authenticate with an oversized password = %v, want ErrInvalidCredentials", err)
	}
	if _, err := db.Authenticate(ctx, "", []byte(testPassword)); !errors.Is(err, ErrInvalidCredentials) {
		t.Errorf("Authenticate with an empty address = %v, want ErrInvalidCredentials", err)
	}
}

func TestSessionRoundTrip(t *testing.T) {
	db := accountDB(t)
	ctx := context.Background()

	token, expires, err := db.ReplaceSession(ctx, accountID, "")
	if err != nil {
		t.Fatalf("ReplaceSession: %v", err)
	}
	if len(token) != tokenLength {
		t.Errorf("token length = %d, want %d", len(token), tokenLength)
	}
	if want := time.Now().Add(SessionLifetime); expires.Sub(want).Abs() > time.Minute {
		t.Errorf("expiry = %v, want about %v", expires, want)
	}

	email, err := db.LookupSession(ctx, token)
	if err != nil {
		t.Fatalf("LookupSession: %v", err)
	}
	if email != testEmail {
		t.Errorf("session email = %q, want %q", email, testEmail)
	}

	// The cookie value must not be what the database stores.
	var stored [][]byte
	rows, err := db.pool.Query(ctx, "SELECT id FROM session")
	if err != nil {
		t.Fatalf("reading the session table: %v", err)
	}
	for rows.Next() {
		var id []byte
		if err := rows.Scan(&id); err != nil {
			t.Fatalf("reading the session table: %v", err)
		}
		stored = append(stored, id)
	}
	rows.Close()

	if len(stored) != 1 {
		t.Fatalf("%d session rows, want 1", len(stored))
	}
	if string(stored[0]) == token || strings.Contains(string(stored[0]), token) {
		t.Error("the session table stores the token itself, want its hash")
	}
	if len(stored[0]) != 32 {
		t.Errorf("stored session id is %d bytes, want a 32-byte SHA-256", len(stored[0]))
	}
}

func TestLookupSessionRefusesAnExpiredOrUnknownToken(t *testing.T) {
	db := accountDB(t)
	ctx := context.Background()

	token, _, err := db.ReplaceSession(ctx, accountID, "")
	if err != nil {
		t.Fatalf("ReplaceSession: %v", err)
	}

	if _, err := db.LookupSession(ctx, "not-a-token"); !errors.Is(err, ErrNoSession) {
		t.Errorf("LookupSession with an unknown token = %v, want ErrNoSession", err)
	}

	if _, err := db.pool.Exec(ctx, "UPDATE session SET expires_at = now() - interval '1 second'"); err != nil {
		t.Fatalf("expiring the session: %v", err)
	}
	if _, err := db.LookupSession(ctx, token); !errors.Is(err, ErrNoSession) {
		t.Errorf("LookupSession with an expired token = %v, want ErrNoSession", err)
	}
}

func TestDeleteSessionRevokesTheToken(t *testing.T) {
	db := accountDB(t)
	ctx := context.Background()

	token, _, err := db.ReplaceSession(ctx, accountID, "")
	if err != nil {
		t.Fatalf("ReplaceSession: %v", err)
	}

	if err := db.DeleteSession(ctx, token); err != nil {
		t.Fatalf("DeleteSession: %v", err)
	}
	if _, err := db.LookupSession(ctx, token); !errors.Is(err, ErrNoSession) {
		t.Errorf("LookupSession after DeleteSession = %v, want ErrNoSession", err)
	}

	// Deleting a token that is not there is not an error: a stale cookie logs
	// out just as cleanly as a live one.
	if err := db.DeleteSession(ctx, "not-a-token"); err != nil {
		t.Errorf("DeleteSession with an unknown token: %v", err)
	}
}

func TestReplaceSessionCapsStoredSessionsAndRevokesTheOldest(t *testing.T) {
	db := accountDB(t)
	ctx := context.Background()

	first, _, err := db.ReplaceSession(ctx, accountID, "")
	if err != nil {
		t.Fatalf("ReplaceSession: %v", err)
	}

	var last string
	for range MaxSessionsPerAccount {
		last, _, err = db.ReplaceSession(ctx, accountID, "")
		if err != nil {
			t.Fatalf("ReplaceSession: %v", err)
		}
	}

	if got := sessionCount(t, db); got != MaxSessionsPerAccount {
		t.Errorf("%d session rows, want the cap of %d", got, MaxSessionsPerAccount)
	}
	if _, err := db.LookupSession(ctx, first); !errors.Is(err, ErrNoSession) {
		t.Errorf("the oldest session survived the cap: %v", err)
	}
	if _, err := db.LookupSession(ctx, last); err != nil {
		t.Errorf("the newest session was pruned: %v", err)
	}
}

// Sign-ins that land together must not each leave a row over the cap: the
// sweep counts what its own transaction can see, so issuance is serialised on
// the account row. Without that lock this stores 21 or 22 rows.
func TestReplaceSessionHoldsTheCapUnderConcurrency(t *testing.T) {
	db := accountDB(t)
	ctx := context.Background()

	for range MaxSessionsPerAccount {
		if _, _, err := db.ReplaceSession(ctx, accountID, ""); err != nil {
			t.Fatalf("filling to the cap: %v", err)
		}
	}

	const concurrent = 4

	var wait sync.WaitGroup
	start := make(chan struct{})
	for range concurrent {
		wait.Add(1)
		go func() {
			defer wait.Done()

			<-start
			if _, _, err := db.ReplaceSession(ctx, accountID, ""); err != nil {
				t.Errorf("concurrent ReplaceSession: %v", err)
			}
		}()
	}
	close(start)
	wait.Wait()

	if got := sessionCount(t, db); got != MaxSessionsPerAccount {
		t.Errorf("%d session rows after %d concurrent sign-ins, want the cap of %d", got, concurrent, MaxSessionsPerAccount)
	}
}

func TestReplaceSessionClearsExpiredRows(t *testing.T) {
	db := accountDB(t)
	ctx := context.Background()

	if _, _, err := db.ReplaceSession(ctx, accountID, ""); err != nil {
		t.Fatalf("ReplaceSession: %v", err)
	}
	if _, err := db.pool.Exec(ctx, "UPDATE session SET expires_at = now() - interval '1 day'"); err != nil {
		t.Fatalf("expiring the session: %v", err)
	}

	if _, _, err := db.ReplaceSession(ctx, accountID, ""); err != nil {
		t.Fatalf("ReplaceSession: %v", err)
	}
	if got := sessionCount(t, db); got != 1 {
		t.Errorf("%d session rows, want 1: the expired row must be swept", got)
	}
}

func TestAllowLoginAttemptSpendsTheBurstThenRefuses(t *testing.T) {
	db := accountDB(t)
	ctx := context.Background()

	for i := range LoginBurst {
		allowed, _, err := db.AllowLoginAttempt(ctx)
		if err != nil {
			t.Fatalf("AllowLoginAttempt %d: %v", i, err)
		}
		if !allowed {
			t.Fatalf("attempt %d refused, want the first %d allowed", i, LoginBurst)
		}
	}

	allowed, retryAfter, err := db.AllowLoginAttempt(ctx)
	if err != nil {
		t.Fatalf("AllowLoginAttempt: %v", err)
	}
	if allowed {
		t.Errorf("attempt %d allowed, want it refused once the bucket is empty", LoginBurst+1)
	}
	if retryAfter <= 0 || retryAfter > LoginRefill {
		t.Errorf("retry after = %v, want between 0 and %v", retryAfter, LoginRefill)
	}
}

func TestAllowLoginAttemptRefillsOverTime(t *testing.T) {
	db := accountDB(t)
	ctx := context.Background()

	drainThrottle(t, db)

	// Two refill periods have gone by, so two attempts are owed and no more.
	if _, err := db.pool.Exec(ctx,
		"UPDATE login_throttle SET tokens = 0, updated_at = now() - make_interval(secs => $1)", 2*LoginRefill.Seconds()); err != nil {
		t.Fatalf("ageing the bucket: %v", err)
	}

	for i := range 2 {
		allowed, _, err := db.AllowLoginAttempt(ctx)
		if err != nil {
			t.Fatalf("AllowLoginAttempt %d: %v", i, err)
		}
		if !allowed {
			t.Errorf("refilled attempt %d refused, want it allowed", i)
		}
	}

	allowed, _, err := db.AllowLoginAttempt(ctx)
	if err != nil {
		t.Fatalf("AllowLoginAttempt: %v", err)
	}
	if allowed {
		t.Error("a third attempt was allowed, want only what the elapsed time refilled")
	}
}

func TestAllowLoginAttemptNeverExceedsTheBurstHoweverLongItWaited(t *testing.T) {
	db := accountDB(t)
	ctx := context.Background()

	if _, err := db.pool.Exec(ctx, "UPDATE login_throttle SET tokens = 0, updated_at = now() - interval '1 day'"); err != nil {
		t.Fatalf("ageing the bucket: %v", err)
	}

	for i := range LoginBurst {
		allowed, _, err := db.AllowLoginAttempt(ctx)
		if err != nil {
			t.Fatalf("AllowLoginAttempt %d: %v", i, err)
		}
		if !allowed {
			t.Fatalf("attempt %d refused, want the burst allowed", i)
		}
	}

	allowed, _, err := db.AllowLoginAttempt(ctx)
	if err != nil {
		t.Fatalf("AllowLoginAttempt: %v", err)
	}
	if allowed {
		t.Errorf("an idle day refilled more than the burst of %d", LoginBurst)
	}
}

func TestAllowLoginAttemptIsAtomicUnderConcurrency(t *testing.T) {
	db := accountDB(t)
	ctx := context.Background()

	const attempts = 24

	var (
		wait    sync.WaitGroup
		mu      sync.Mutex
		allowed int
	)

	for range attempts {
		wait.Add(1)
		go func() {
			defer wait.Done()

			ok, _, err := db.AllowLoginAttempt(ctx)
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				t.Errorf("AllowLoginAttempt: %v", err)

				return
			}
			if ok {
				allowed++
			}
		}()
	}
	wait.Wait()

	if allowed != LoginBurst {
		t.Errorf("%d of %d concurrent attempts were allowed, want exactly the burst of %d", allowed, attempts, LoginBurst)
	}
}

func TestAuthenticationFailsClosedWhenTheDatabaseIsGone(t *testing.T) {
	db := accountDB(t)
	ctx := context.Background()

	token, _, err := db.ReplaceSession(ctx, accountID, "")
	if err != nil {
		t.Fatalf("ReplaceSession: %v", err)
	}

	db.Close()

	if _, err := db.LookupSession(ctx, token); err == nil || errors.Is(err, ErrNoSession) {
		t.Errorf("LookupSession on a closed pool = %v, want a real error, not a plain miss", err)
	}
	if _, err := db.Authenticate(ctx, testEmail, []byte(testPassword)); err == nil || errors.Is(err, ErrInvalidCredentials) {
		t.Errorf("Authenticate on a closed pool = %v, want a real error", err)
	}

	allowed, _, err := db.AllowLoginAttempt(ctx)
	if err == nil {
		t.Error("AllowLoginAttempt on a closed pool: want an error, got none")
	}
	if allowed {
		t.Error("AllowLoginAttempt allowed an attempt while the database was unreachable, want it to fail closed")
	}
}

func drainThrottle(t *testing.T, db *DB) {
	t.Helper()

	if _, err := db.pool.Exec(context.Background(), "UPDATE login_throttle SET tokens = 0, updated_at = now()"); err != nil {
		t.Fatalf("draining the throttle: %v", err)
	}
}

func sessionCount(t *testing.T, db *DB) int {
	t.Helper()

	var count int
	if err := db.pool.QueryRow(context.Background(), "SELECT count(*) FROM session").Scan(&count); err != nil {
		t.Fatalf("counting sessions: %v", err)
	}

	return count
}
