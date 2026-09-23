package store

import (
	"context"
	"fmt"
	"net/netip"
	"sync"
	"testing"
	"time"
)

var (
	sourceA = netip.MustParsePrefix("203.0.113.7/32")
	sourceB = netip.MustParsePrefix("2001:db8:1:2::/64")
)

func allow(t *testing.T, db *DB, source netip.Prefix) (bool, time.Duration) {
	t.Helper()

	allowed, wait, err := db.AllowLoginAttempt(context.Background(), source)
	if err != nil {
		t.Fatalf("AllowLoginAttempt(%s): %v", source, err)
	}

	return allowed, wait
}

func spend(t *testing.T, db *DB, source netip.Prefix, n int) {
	t.Helper()

	for i := range n {
		if allowed, _ := allow(t, db, source); !allowed {
			t.Fatalf("attempt %d from %s refused, want %d allowed", i, source, n)
		}
	}
}

func execSQL(t *testing.T, db *DB, statement string, args ...any) {
	t.Helper()

	if _, err := db.pool.Exec(context.Background(), statement, args...); err != nil {
		t.Fatalf("running %q: %v", statement, err)
	}
}

func globalTokens(t *testing.T, db *DB) float64 {
	t.Helper()

	var tokens float64
	if err := db.pool.QueryRow(context.Background(), "SELECT tokens FROM login_throttle WHERE id = 1").Scan(&tokens); err != nil {
		t.Fatalf("reading the global bucket: %v", err)
	}

	return tokens
}

func sourceRows(t *testing.T, db *DB) int {
	t.Helper()

	var count int
	if err := db.pool.QueryRow(context.Background(), "SELECT count(*) FROM login_source_throttle").Scan(&count); err != nil {
		t.Fatalf("counting sources: %v", err)
	}

	return count
}

// fillGlobal starts the tests from a full global bucket rather than the
// migration's five tokens.
func fillGlobal(t *testing.T, db *DB) {
	t.Helper()

	execSQL(t, db, "UPDATE login_throttle SET tokens = $1, updated_at = now()", LoginGlobalBurst)
}

func TestASourceSpendsItsBurstWithoutDrainingTheGlobalBucket(t *testing.T) {
	db := migratedDB(t)
	fillGlobal(t, db)

	spend(t, db, sourceA, LoginSourceBurst)

	for range 3 {
		allowed, wait := allow(t, db, sourceA)
		if allowed {
			t.Fatal("an exhausted source was allowed")
		}
		if wait <= 0 || wait > LoginSourceRefill {
			t.Errorf("retry after = %v, want between 0 and %v", wait, LoginSourceRefill)
		}
	}

	if got := globalTokens(t, db); got < LoginGlobalBurst-LoginSourceBurst || got >= LoginGlobalBurst-LoginSourceBurst+1 {
		t.Errorf("global tokens = %v, want about %d: refused attempts must not spend it", got, LoginGlobalBurst-LoginSourceBurst)
	}

	spend(t, db, sourceB, LoginSourceBurst)
}

func TestTheGlobalBucketBoundsEverySource(t *testing.T) {
	db := migratedDB(t)
	fillGlobal(t, db)

	spend(t, db, sourceA, 1)
	var expires time.Time
	if err := db.pool.QueryRow(context.Background(), "SELECT expires_at FROM login_source_throttle").Scan(&expires); err != nil {
		t.Fatal(err)
	}

	execSQL(t, db, "UPDATE login_throttle SET tokens = 0, updated_at = now()")

	for _, source := range []netip.Prefix{sourceA, sourceB} {
		allowed, wait := allow(t, db, source)
		if allowed {
			t.Errorf("%s allowed on an empty global bucket", source)
		}
		if wait <= 0 || wait > LoginGlobalRefill {
			t.Errorf("retry after = %v, want between 0 and %v", wait, LoginGlobalRefill)
		}
	}

	if got := sourceRows(t, db); got != 1 {
		t.Errorf("%d source rows, want 1: a refused source must not be stored", got)
	}
	var after time.Time
	var tokens float64
	if err := db.pool.QueryRow(context.Background(), "SELECT expires_at, tokens FROM login_source_throttle").Scan(&after, &tokens); err != nil {
		t.Fatal(err)
	}
	if !after.Equal(expires) || tokens != LoginSourceBurst-1 {
		t.Errorf("the refused source moved to %v with %v tokens, want %v with %d", after, tokens, expires, LoginSourceBurst-1)
	}
}

func TestBucketsRefillButNeverPastTheirBurst(t *testing.T) {
	db := migratedDB(t)
	fillGlobal(t, db)

	spend(t, db, sourceA, LoginSourceBurst)
	execSQL(t, db, "UPDATE login_source_throttle SET updated_at = updated_at - make_interval(secs => $1), expires_at = expires_at - make_interval(secs => $1)",
		2*LoginSourceRefill.Seconds())
	spend(t, db, sourceA, 2)
	if allowed, _ := allow(t, db, sourceA); allowed {
		t.Error("a third attempt was allowed, want only what two periods refilled")
	}

	execSQL(t, db, "UPDATE login_throttle SET tokens = 0, updated_at = now() - interval '1 day'")
	spend(t, db, sourceB, LoginSourceBurst)
	spend(t, db, netip.MustParsePrefix("198.51.100.1/32"), LoginGlobalBurst-LoginSourceBurst)
	if allowed, _ := allow(t, db, netip.MustParsePrefix("198.51.100.2/32")); allowed {
		t.Errorf("an idle day refilled the global bucket past its burst of %d", LoginGlobalBurst)
	}

	execSQL(t, db, "UPDATE login_throttle SET tokens = 0, updated_at = now() - make_interval(secs => $1)",
		2.5*LoginGlobalRefill.Seconds())
	spend(t, db, netip.MustParsePrefix("198.51.100.3/32"), 1)
	spend(t, db, netip.MustParsePrefix("198.51.100.4/32"), 1)
	allowed, wait := allow(t, db, netip.MustParsePrefix("198.51.100.5/32"))
	if allowed {
		t.Error("a third attempt was allowed, want only what two and a half global periods refilled")
	}
	if wait <= 0 || wait > LoginGlobalRefill/2 {
		t.Errorf("retry after = %v, want at most the half period left", wait)
	}
	if got := globalTokens(t, db); got < 0.5 || got >= 1 {
		t.Errorf("global tokens = %v, want the half token left over", got)
	}
}

func TestAClockThatGoesBackRefillsNothing(t *testing.T) {
	db := migratedDB(t)

	execSQL(t, db, "UPDATE login_throttle SET tokens = 1, updated_at = now() + interval '1 hour'")
	execSQL(t, db, `INSERT INTO login_source_throttle (source, tokens, updated_at, expires_at)
		VALUES ($1::cidr, 1, now() + interval '1 hour', now() + interval '1 hour 10 minutes')`, sourceA.String())

	spend(t, db, sourceA, 1)
	allowed, wait := allow(t, db, sourceA)
	if allowed {
		t.Error("a bucket stamped in the future refilled")
	}
	if wait < 59*time.Minute+LoginSourceRefill || wait > time.Hour+LoginSourceRefill {
		t.Errorf("source retry after = %v, want until the stamp plus one source period", wait)
	}

	allowed, wait = allow(t, db, sourceB)
	if allowed {
		t.Error("a global bucket stamped in the future refilled")
	}
	if wait < 59*time.Minute+LoginGlobalRefill || wait > time.Hour+LoginGlobalRefill {
		t.Errorf("global retry after = %v, want until the stamp plus one global period", wait)
	}

	var stale int
	if err := db.pool.QueryRow(context.Background(),
		`SELECT (SELECT count(*) FROM login_throttle WHERE updated_at < now() + interval '59 minutes')
		      + (SELECT count(*) FROM login_source_throttle WHERE updated_at < now() + interval '59 minutes')`).Scan(&stale); err != nil {
		t.Fatal(err)
	}
	if stale != 0 {
		t.Error("a stored time moved backwards")
	}
}

func TestExpiredSourcesAreForgottenInBoundedBatches(t *testing.T) {
	db := migratedDB(t)
	fillGlobal(t, db)

	execSQL(t, db, `INSERT INTO login_source_throttle (source, tokens, updated_at, expires_at)
		SELECT ('10.0.' || (i / 256) || '.' || (i % 256))::cidr, 0, now() - interval '20 minutes', now() - interval '10 minutes'
		FROM generate_series(0, 99) i`)
	execSQL(t, db, `INSERT INTO login_source_throttle (source, tokens, updated_at, expires_at)
		VALUES ($1::cidr, 0, now() - interval '11 minutes', now() - interval '1 minute')`, sourceA.String())

	// The source's own expired row goes too, and it starts over with a full burst.
	spend(t, db, sourceA, 1)
	if got, want := sourceRows(t, db), 100-expiredBatch+1; got != want {
		t.Errorf("%d source rows, want %d: expired ones are cleared %d at a time", got, want, expiredBatch)
	}
	spend(t, db, sourceA, LoginSourceBurst-1)
	if got := sourceRows(t, db); got != 1 {
		t.Errorf("%d source rows after five attempts, want only the live one", got)
	}
}

func TestAFullTableRefusesNewSourcesOnly(t *testing.T) {
	db := migratedDB(t)
	fillGlobal(t, db)

	spend(t, db, sourceA, 1)
	execSQL(t, db, `INSERT INTO login_source_throttle (source, tokens, updated_at, expires_at)
		SELECT ('10.' || (i / 65536) || '.' || (i / 256 % 256) || '.' || (i % 256))::cidr, 5, now(), now() + interval '5 minutes'
		FROM generate_series(1, $1) i`, MaxLoginSources-1)

	allowed, wait := allow(t, db, sourceB)
	if allowed {
		t.Fatal("a new source was stored past the cap")
	}
	if wait < 4*time.Minute || wait > sourceTTL {
		t.Errorf("retry after = %v, want until the earliest row expires", wait)
	}
	if got := sourceRows(t, db); got != MaxLoginSources {
		t.Errorf("%d source rows, want the cap of %d", got, MaxLoginSources)
	}

	spend(t, db, sourceA, 1)
}

func TestConcurrentContainersKeepBothQuotas(t *testing.T) {
	dsn := testDSN(t)
	first := openTestDB(t, dsn)
	if err := first.MigrateUp(context.Background()); err != nil {
		t.Fatal(err)
	}
	fillGlobal(t, first)
	containers := []*DB{first, openTestDB(t, dsn), openTestDB(t, dsn)}

	sources := []netip.Prefix{sourceA, sourceB}
	for i := range 4 {
		sources = append(sources, netip.MustParsePrefix(fmt.Sprintf("192.0.2.%d/32", i)))
	}

	var (
		wait    sync.WaitGroup
		mu      sync.Mutex
		allowed = map[netip.Prefix]int{}
		total   int
	)
	for i := range 60 {
		wait.Add(1)
		go func() {
			defer wait.Done()

			source := sources[i%len(sources)]
			ok, _, err := containers[i%len(containers)].AllowLoginAttempt(context.Background(), source)
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				t.Errorf("AllowLoginAttempt: %v", err)

				return
			}
			if ok {
				allowed[source]++
				total++
			}
		}()
	}
	wait.Wait()

	for source, n := range allowed {
		if n > LoginSourceBurst {
			t.Errorf("%s was allowed %d times, want at most %d", source, n, LoginSourceBurst)
		}
	}
	if total > LoginGlobalBurst+1 || total < LoginGlobalBurst {
		t.Errorf("%d attempts allowed in all, want the global burst of %d", total, LoginGlobalBurst)
	}
}

func TestTheThrottleFailsClosed(t *testing.T) {
	t.Run("a held lock", func(t *testing.T) {
		db := migratedDB(t)
		ctx := context.Background()

		holder, err := db.pool.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer holder.Rollback(ctx) //nolint:errcheck // Only releases the lock.
		if _, err := holder.Exec(ctx, "SELECT FROM login_throttle WHERE id = 1 FOR UPDATE"); err != nil {
			t.Fatal(err)
		}

		start := time.Now()
		allowed, wait, err := db.AllowLoginAttempt(ctx, sourceA)
		if err != nil || allowed || wait != time.Second {
			t.Errorf("AllowLoginAttempt behind a held lock = %v, %v, %v, want a refusal to retry after 1s", allowed, wait, err)
		}
		if elapsed := time.Since(start); elapsed > quotaTimeout {
			t.Errorf("the refusal took %v, want under %v", elapsed, quotaTimeout)
		}
		if got := sourceRows(t, db); got != 0 {
			t.Errorf("%d source rows, want none after a refusal", got)
		}

		if err := holder.Rollback(ctx); err != nil {
			t.Fatal(err)
		}
		spend(t, db, sourceA, 1)
		if got := globalTokens(t, db); got < 3 || got >= 5 {
			t.Errorf("global tokens = %v, want one spent from the migration's five", got)
		}
	})

	t.Run("no global row", func(t *testing.T) {
		db := migratedDB(t)
		execSQL(t, db, "DELETE FROM login_throttle")

		if allowed, _, err := db.AllowLoginAttempt(context.Background(), sourceA); err == nil || allowed {
			t.Errorf("AllowLoginAttempt without the global row = %v, %v, want an error", allowed, err)
		}
	})

	t.Run("a source that is not a key", func(t *testing.T) {
		db := migratedDB(t)

		for _, source := range []string{"203.0.113.0/24", "2001:db8::1/128", "2001:db8::1/64", "::ffff:203.0.113.7/128"} {
			if allowed, _, err := db.AllowLoginAttempt(context.Background(), netip.MustParsePrefix(source)); err == nil || allowed {
				t.Errorf("AllowLoginAttempt(%s) = %v, %v, want an error", source, allowed, err)
			}
		}
		if got := sourceRows(t, db); got != 0 {
			t.Errorf("%d source rows, want none", got)
		}
	})
}

func TestTheSourceTableRefusesOtherKeys(t *testing.T) {
	db := migratedDB(t)

	for _, source := range []string{"203.0.113.0/24", "2001:db8::/48", "2001:db8::1/128"} {
		if _, err := db.pool.Exec(context.Background(),
			"INSERT INTO login_source_throttle VALUES ($1::cidr, 1, now(), now() + interval '1 minute')", source); err == nil {
			t.Errorf("the table stored %s", source)
		}
	}
	if _, err := db.pool.Exec(context.Background(),
		"INSERT INTO login_source_throttle VALUES ($1::cidr, 6, now(), now() + interval '1 minute')", sourceA.String()); err == nil {
		t.Error("the table stored more tokens than the burst")
	}
}
