package main

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/jackc/pgx/v5"
)

func TestSourcePrefixGroupsAHost(t *testing.T) {
	for addr, want := range map[string]string{
		"203.0.113.7":          "203.0.113.7/32",
		"::ffff:203.0.113.7":   "203.0.113.7/32",
		"2001:db8:1:2:3:4:5:6": "2001:db8:1:2::/64",
		"::1":                  "::/64",
	} {
		if got := sourcePrefix(netip.MustParseAddr(addr)).String(); got != want {
			t.Errorf("sourcePrefix(%s) = %s, want %s", addr, got, want)
		}
	}
}

// guess sends a wrong password, forging each value as both an X-Forwarded-For
// and an X-Real-IP header line.
func (b *browser) guess(forged ...string) *http.Response {
	b.t.Helper()

	b.get("/login")
	form := url.Values{csrfField: {b.cookies[csrfCookieName(prodConfig)]}, "email": {testEmail}, "password": {"not the password"}}
	req := httptest.NewRequest(http.MethodPost, testOrigin+"/login", strings.NewReader(form.Encode()))
	req.Header.Set(fiber.HeaderContentType, fiber.MIMEApplicationForm)
	req.Header.Set(fiber.HeaderOrigin, testOrigin)
	for _, ip := range forged {
		req.Header.Add("X-Forwarded-For", ip)
		req.Header.Add("X-Real-IP", ip)
	}
	res, _ := b.send(req)

	return res
}

func storedSources(t *testing.T, dsn string) []string {
	t.Helper()

	ctx := context.Background()
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)

	rows, err := conn.Query(ctx, "SELECT source::text FROM login_source_throttle")
	if err != nil {
		t.Fatal(err)
	}
	sources, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(sources)

	return sources
}

func TestUnsetTrustedProxiesIgnoresForwardedHeaders(t *testing.T) {
	db, dsn := signedUpDB(t)
	b := newBrowser(t, newTestApp(t, db))

	if res := b.guess(); res.StatusCode != http.StatusUnauthorized {
		t.Fatalf("the first guess = %d, want 401", res.StatusCode)
	}
	exec(t, dsn, "UPDATE login_source_throttle SET tokens = 0")

	for _, forged := range [][]string{{"198.51.100.1"}, {"198.51.100.2", "198.51.100.3"}, {"198.51.100.4, 198.51.100.5"}, {"unknown"}} {
		if res := b.guess(forged...); res.StatusCode != http.StatusTooManyRequests {
			t.Errorf("a guess forging %q = %d, want 429 from the socket's bucket", forged, res.StatusCode)
		}
	}
	if got := storedSources(t, dsn); len(got) != 1 {
		t.Errorf("stored sources = %v, want only the socket peer", got)
	}
}

// liveServer serves app on a loopback socket, so the peer is 127.0.0.1.
func liveServer(t *testing.T, app *fiber.App) string {
	t.Helper()

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go app.Listener(ln, fiber.ListenConfig{DisableStartupMessage: true}) //nolint:errcheck // Shutdown ends it.
	t.Cleanup(func() { app.Shutdown() })                                 //nolint:errcheck // Nothing is left to report.

	return "http://" + ln.Addr().String()
}

// liveGuess sends a wrong password over the socket with the given
// X-Forwarded-For header lines, and returns the status.
func liveGuess(t *testing.T, base string, forwardedFor ...string) int {
	t.Helper()

	return liveGuessWith(t, base, http.Header{"X-Forwarded-For": forwardedFor})
}

// liveGuessWith sends a wrong password over the socket with the given extra
// header lines, and returns the status.
func liveGuessWith(t *testing.T, base string, header http.Header) int {
	t.Helper()

	get, err := http.NewRequest(http.MethodGet, base+"/login", nil)
	if err != nil {
		t.Fatal(err)
	}
	get.Host = "brice.example"
	res, err := http.DefaultClient.Do(get)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	csrf := cookieIn(res, csrfCookieName(prodConfig))
	if csrf == nil {
		t.Fatal("the sign-in page set no CSRF cookie")
	}

	form := url.Values{csrfField: {csrf.Value}, "email": {testEmail}, "password": {"not the password"}}
	post, err := http.NewRequest(http.MethodPost, base+"/login", strings.NewReader(form.Encode()))
	if err != nil {
		t.Fatal(err)
	}
	post.Host = "brice.example"
	post.Header.Set(fiber.HeaderContentType, fiber.MIMEApplicationForm)
	post.Header.Set(fiber.HeaderOrigin, testOrigin)
	post.AddCookie(csrf)
	for name, values := range header {
		for _, v := range values {
			post.Header.Add(name, v)
		}
	}
	client := http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err = client.Do(post)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()

	return res.StatusCode
}

func trustedApp(t *testing.T, proxies string) (string, string) {
	t.Helper()

	cfg, err := newConfig(environment(map[string]string{"TRUSTED_PROXIES": proxies}))
	if err != nil {
		t.Fatal(err)
	}
	db, dsn := signedUpDB(t)
	exec(t, dsn, "UPDATE login_throttle SET tokens = 10")

	return liveServer(t, newApp(db, cfg)), dsn
}

func TestATrustedProxyGivesEachForwardedClientItsOwnQuota(t *testing.T) {
	base, dsn := trustedApp(t, "127.0.0.1")

	for _, xff := range []string{"203.0.113.7", "2001:db8:1:2::1, 127.0.0.1"} {
		if got := liveGuess(t, base, xff); got != http.StatusUnauthorized {
			t.Errorf("X-Forwarded-For %q = %d, want 401", xff, got)
		}
	}
	if got, want := storedSources(t, dsn), []string{"2001:db8:1:2::/64", "203.0.113.7/32"}; !slices.Equal(got, want) {
		t.Fatalf("stored sources = %v, want %v", got, want)
	}

	exec(t, dsn, "UPDATE login_source_throttle SET tokens = 0 WHERE source = '203.0.113.7/32'")
	if got := liveGuess(t, base, "203.0.113.7"); got != http.StatusTooManyRequests {
		t.Errorf("the exhausted client = %d, want 429", got)
	}
	if got := liveGuess(t, base, "2001:db8:1:2::2"); got != http.StatusUnauthorized {
		t.Errorf("another client while the first is exhausted = %d, want 401", got)
	}
}

func TestAForgedForwardedPrefixCannotMintQuota(t *testing.T) {
	base, dsn := trustedApp(t, "127.0.0.1")
	const attacker = "198.51.100.66"

	if got := liveGuess(t, base, attacker); got != http.StatusUnauthorized {
		t.Fatalf("the first guess = %d, want 401", got)
	}
	exec(t, dsn, "UPDATE login_source_throttle SET tokens = 0")

	for _, forged := range [][]string{{"203.0.113.1, " + attacker}, {"203.0.113.2", attacker}, {"127.0.0.1, " + attacker}, {"unknown, " + attacker}} {
		if got := liveGuess(t, base, forged...); got != http.StatusTooManyRequests {
			t.Errorf("X-Forwarded-For %q = %d, want 429 from the attacker's bucket", forged, got)
		}
	}
	if got, want := storedSources(t, dsn), []string{attacker + "/32"}; !slices.Equal(got, want) {
		t.Errorf("stored sources = %v, want %v", got, want)
	}
}

func TestXRealIPNeverNamesTheClient(t *testing.T) {
	base, dsn := trustedApp(t, "127.0.0.1")
	const attacker = "198.51.100.66"

	if got := liveGuessWith(t, base, http.Header{"X-Forwarded-For": {attacker}, "X-Real-Ip": {"203.0.113.1"}}); got != http.StatusUnauthorized {
		t.Fatalf("a guess with conflicting headers = %d, want 401", got)
	}
	if got := liveGuessWith(t, base, http.Header{"X-Real-Ip": {"203.0.113.2"}}); got != http.StatusUnauthorized {
		t.Fatalf("a guess with only X-Real-IP = %d, want 401", got)
	}
	if got, want := storedSources(t, dsn), []string{"127.0.0.1/32", attacker + "/32"}; !slices.Equal(got, want) {
		t.Fatalf("stored sources = %v, want %v", got, want)
	}
	exec(t, dsn, "UPDATE login_source_throttle SET tokens = 0")

	for _, h := range []http.Header{
		{"X-Forwarded-For": {attacker}, "X-Real-Ip": {"203.0.113.3"}},
		{"X-Forwarded-For": {"203.0.113.4", attacker}, "X-Real-Ip": {"203.0.113.5"}},
		{"X-Real-Ip": {"203.0.113.6"}},
		{"X-Forwarded-For": {attacker + ", nonsense"}, "X-Real-Ip": {"203.0.113.7"}},
	} {
		if got := liveGuessWith(t, base, h); got != http.StatusTooManyRequests {
			t.Errorf("headers %v = %d, want 429 from an exhausted bucket", h, got)
		}
	}
	if got, want := storedSources(t, dsn), []string{"127.0.0.1/32", attacker + "/32"}; !slices.Equal(got, want) {
		t.Errorf("stored sources = %v, want %v", got, want)
	}
}

func TestTheRemoteAddrForwardsForEachClient(t *testing.T) {
	base, dsn := trustedApp(t, "REMOTE_ADDR")
	const attacker = "198.51.100.66"

	for _, h := range []http.Header{
		{"X-Forwarded-For": {"1.1.1.1, " + attacker}},
		{"X-Forwarded-For": {"203.0.113.7"}, "Remote-Addr": {attacker}},
		{"X-Real-Ip": {"203.0.113.8"}},
	} {
		if got := liveGuessWith(t, base, h); got != http.StatusUnauthorized {
			t.Errorf("headers %v = %d, want 401", h, got)
		}
	}
	if got, want := storedSources(t, dsn), []string{"127.0.0.1/32", attacker + "/32", "203.0.113.7/32"}; !slices.Equal(got, want) {
		t.Fatalf("stored sources = %v, want %v", got, want)
	}

	exec(t, dsn, "UPDATE login_source_throttle SET tokens = 0 WHERE source = '"+attacker+"/32'")
	if got := liveGuess(t, base, "203.0.113.1, "+attacker); got != http.StatusTooManyRequests {
		t.Errorf("the exhausted client behind a forged prefix = %d, want 429", got)
	}
	if got := liveGuess(t, base, "203.0.113.7"); got != http.StatusUnauthorized {
		t.Errorf("another client while the first is exhausted = %d, want 401", got)
	}
}

func TestAnUntrustedPeerCannotForward(t *testing.T) {
	base, dsn := trustedApp(t, "10.0.0.0/8")

	for _, xff := range []string{"203.0.113.7", "203.0.113.8"} {
		if got := liveGuess(t, base, xff); got != http.StatusUnauthorized {
			t.Errorf("X-Forwarded-For %q = %d, want 401", xff, got)
		}
	}
	if got, want := storedSources(t, dsn), []string{"127.0.0.1/32"}; !slices.Equal(got, want) {
		t.Errorf("stored sources = %v, want only the socket peer %v", got, want)
	}
}

func TestTheServerTimeoutsAreSet(t *testing.T) {
	cfg := newApp(nil, prodConfig).Config()
	if cfg.ReadTimeout != 10*time.Second || cfg.WriteTimeout != 15*time.Second || cfg.IdleTimeout != 60*time.Second {
		t.Errorf("timeouts = %v read, %v write, %v idle, want 10s, 15s, 60s", cfg.ReadTimeout, cfg.WriteTimeout, cfg.IdleTimeout)
	}
}

// slowServer is the production app with its timeouts scaled down, on a real
// socket: the hook still runs, so its zero timeouts must keep these.
func slowServer(t *testing.T, read, idle time.Duration) string {
	t.Helper()

	app := newApp(nil, prodConfig)
	app.Server().ReadTimeout = read
	app.Server().IdleTimeout = idle

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go app.Listener(ln, fiber.ListenConfig{DisableStartupMessage: true}) //nolint:errcheck // Shutdown ends it.
	t.Cleanup(func() { app.Shutdown() })                                 //nolint:errcheck // Nothing is left to report.

	return ln.Addr().String()
}

// closedAfter writes a request, then waits for the server to hang up.
func closedAfter(t *testing.T, addr, request string) time.Duration {
	t.Helper()

	conn, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()

	start := time.Now()
	if _, err := io.WriteString(conn, request); err != nil {
		t.Fatal(err)
	}
	conn.SetReadDeadline(time.Now().Add(5 * time.Second)) //nolint:errcheck // Checked by the read.
	if _, err := io.Copy(io.Discard, conn); err != nil {
		if timeout, ok := err.(net.Error); ok && timeout.Timeout() {
			t.Fatalf("the server still held the connection after 5s")
		}
	}

	return time.Since(start)
}

func TestSlowClientsAreCutOff(t *testing.T) {
	const bound = 300 * time.Millisecond
	head := "Host: brice.example\r\nContent-Type: application/x-www-form-urlencoded\r\n"

	requests := map[string]string{
		"slow headers":        "GET /static/app.css HTTP/1.1\r\nHost: brice.example\r\n",
		"slow login body":     "POST /login HTTP/1.1\r\n" + head + "Content-Length: 1000\r\n\r\n" + strings.Repeat("a", 100),
		"slow workspace body": "POST /workspaces HTTP/1.1\r\n" + head + "Content-Length: 60000\r\n\r\n" + strings.Repeat("a", 30000),
	}
	for name, request := range requests {
		t.Run(name, func(t *testing.T) {
			addr := slowServer(t, bound, time.Minute)
			if elapsed := closedAfter(t, addr, request); elapsed < bound || elapsed > 3*time.Second {
				t.Errorf("closed after %v, want soon after the %v read timeout", elapsed, bound)
			}
		})
	}

	t.Run("idle keep-alive", func(t *testing.T) {
		addr := slowServer(t, time.Minute, bound)
		elapsed := closedAfter(t, addr, "GET /static/app.css HTTP/1.1\r\nHost: brice.example\r\n\r\n")
		if elapsed < bound || elapsed > 3*time.Second {
			t.Errorf("closed after %v, want soon after the %v idle timeout", elapsed, bound)
		}
	})
}
