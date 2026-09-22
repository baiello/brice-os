package store

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

	"golang.org/x/crypto/bcrypt"
)

const (
	testPassword = "correct horse battery staple"
	testEmail    = "brice@example.com"
)

func storedAccount(t *testing.T, db *DB) (string, string) {
	t.Helper()

	var email, hash string
	err := db.pool.QueryRow(context.Background(), "SELECT email, password_hash FROM account WHERE id = 1").Scan(&email, &hash)
	if err != nil {
		t.Fatalf("reading the account row: %v", err)
	}

	return email, hash
}

func TestCreateAccountStoresABcryptHashAndNotThePassword(t *testing.T) {
	db := migratedDB(t)

	if err := db.CreateAccount(context.Background(), testEmail, []byte(testPassword)); err != nil {
		t.Fatalf("CreateAccount: %v", err)
	}

	email, hash := storedAccount(t, db)
	if email != testEmail {
		t.Errorf("email = %q, want %q", email, testEmail)
	}
	if strings.Contains(hash, testPassword) {
		t.Fatal("the stored hash contains the password in clear")
	}
	if !strings.HasPrefix(hash, "$2a$") {
		t.Errorf("stored hash = %q, want a bcrypt hash", hash)
	}

	cost, err := bcrypt.Cost([]byte(hash))
	if err != nil {
		t.Fatalf("reading the cost of the stored hash: %v", err)
	}
	if cost != 12 {
		t.Errorf("bcrypt cost = %d, want 12", cost)
	}

	if err := bcrypt.CompareHashAndPassword([]byte(hash), []byte(testPassword)); err != nil {
		t.Errorf("the stored hash does not verify the password: %v", err)
	}
	if err := bcrypt.CompareHashAndPassword([]byte(hash), []byte("another password")); err == nil {
		t.Error("the stored hash verifies a wrong password")
	}
}

func TestCreateAccountNeverOverwritesAnExistingAccount(t *testing.T) {
	db := migratedDB(t)
	ctx := context.Background()

	if err := db.CreateAccount(ctx, testEmail, []byte(testPassword)); err != nil {
		t.Fatalf("CreateAccount: %v", err)
	}
	_, first := storedAccount(t, db)

	err := db.CreateAccount(ctx, "someone-else@example.com", []byte("another password entirely"))
	if !errors.Is(err, ErrAccountExists) {
		t.Fatalf("second CreateAccount = %v, want ErrAccountExists", err)
	}

	email, hash := storedAccount(t, db)
	if email != testEmail || hash != first {
		t.Errorf("the account row was overwritten: email = %q, hash changed = %t", email, hash != first)
	}
}

func TestCreateAccountLetsASingleConcurrentCallerWin(t *testing.T) {
	db := migratedDB(t)
	ctx := context.Background()

	const callers = 4

	var wait sync.WaitGroup
	errs := make([]error, callers)

	start := make(chan struct{})
	for i := range callers {
		wait.Add(1)
		go func() {
			defer wait.Done()

			<-start
			errs[i] = db.CreateAccount(ctx, "caller@example.com", []byte(testPassword))
		}()
	}
	close(start)
	wait.Wait()

	created := 0
	for i, err := range errs {
		switch {
		case err == nil:
			created++
		case errors.Is(err, ErrAccountExists):
		default:
			t.Errorf("concurrent CreateAccount %d: %v", i, err)
		}
	}
	if created != 1 {
		t.Errorf("%d concurrent callers created the account, want 1", created)
	}

	var rows int
	if err := db.pool.QueryRow(ctx, "SELECT count(*) FROM account").Scan(&rows); err != nil {
		t.Fatalf("counting the account rows: %v", err)
	}
	if rows != 1 {
		t.Errorf("the account table holds %d rows, want 1", rows)
	}
}

func TestCreateAccountChecksThePasswordLengthInBytes(t *testing.T) {
	tests := []struct {
		name     string
		password string
		wantErr  bool
	}{
		{name: "eleven bytes is too short", password: strings.Repeat("a", 11), wantErr: true},
		{name: "twelve bytes is the minimum", password: strings.Repeat("a", 12)},
		{name: "seventy-two bytes is the maximum", password: strings.Repeat("a", 72)},
		{name: "seventy-three bytes is too long", password: strings.Repeat("a", 73), wantErr: true},
		// "é" is two bytes: eleven of them are eleven characters but
		// twenty-two bytes, and thirty-seven of them exceed the limit.
		{name: "eleven two-byte characters pass the byte minimum", password: strings.Repeat("é", 11)},
		{name: "five two-byte characters are too short", password: strings.Repeat("é", 5), wantErr: true},
		{name: "thirty-seven two-byte characters are too long", password: strings.Repeat("é", 37), wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			db := migratedDB(t)

			err := db.CreateAccount(context.Background(), testEmail, []byte(tt.password))
			if tt.wantErr {
				if !errors.Is(err, ErrPasswordLength) {
					t.Fatalf("CreateAccount = %v, want ErrPasswordLength", err)
				}

				var rows int
				if err := db.pool.QueryRow(context.Background(), "SELECT count(*) FROM account").Scan(&rows); err != nil {
					t.Fatalf("counting the account rows: %v", err)
				}
				if rows != 0 {
					t.Errorf("a rejected password created %d rows", rows)
				}

				return
			}

			if err != nil {
				t.Fatalf("CreateAccount: %v", err)
			}
		})
	}
}

func TestCreateAccountRejectsAnythingThatIsNotAnEmail(t *testing.T) {
	db := migratedDB(t)

	for _, email := range []string{"", "   ", "brice", "brice@localhost", "Brice <brice@example.com>"} {
		if err := db.CreateAccount(context.Background(), email, []byte(testPassword)); !errors.Is(err, ErrEmailInvalid) {
			t.Errorf("CreateAccount(%q) = %v, want ErrEmailInvalid", email, err)
		}
	}

	var rows int
	if err := db.pool.QueryRow(context.Background(), "SELECT count(*) FROM account").Scan(&rows); err != nil {
		t.Fatalf("counting the account rows: %v", err)
	}
	if rows != 0 {
		t.Errorf("a refused address created %d rows", rows)
	}
}

func TestCreateAccountStoresTheCanonicalForm(t *testing.T) {
	db := migratedDB(t)
	ctx := context.Background()

	if err := db.CreateAccount(ctx, "  Brice@Example.COM \t", []byte(testPassword)); err != nil {
		t.Fatalf("CreateAccount: %v", err)
	}

	email, _ := storedAccount(t, db)
	if email != testEmail {
		t.Errorf("stored email = %q, want the canonical %q", email, testEmail)
	}
	if _, err := db.Authenticate(ctx, "BRICE@example.com", []byte(testPassword)); err != nil {
		t.Errorf("Authenticate with a differently cased address: %v", err)
	}
}

func TestCreateAccountReportsAMissingSchema(t *testing.T) {
	db := openTestDB(t, testDSN(t))

	err := db.CreateAccount(context.Background(), testEmail, []byte(testPassword))
	if !errors.Is(err, ErrNotMigrated) {
		t.Fatalf("CreateAccount before Migrate = %v, want ErrNotMigrated", err)
	}
}

func TestCreateAccountRefusesAnAddressTheSignInWouldReject(t *testing.T) {
	db := migratedDB(t)

	if err := db.CreateAccount(context.Background(), overLongEmail, []byte(testPassword)); !errors.Is(err, ErrEmailInvalid) {
		t.Fatalf("CreateAccount with %d bytes = %v, want ErrEmailInvalid", len(overLongEmail), err)
	}

	// The cap is the one Authenticate enforces, so anything created can sign in.
	if err := db.CreateAccount(context.Background(), atCapEmail, []byte(testPassword)); err != nil {
		t.Fatalf("CreateAccount at the cap: %v", err)
	}
	if _, err := db.Authenticate(context.Background(), atCapEmail, []byte(testPassword)); err != nil {
		t.Fatalf("Authenticate at the cap: %v", err)
	}
}
