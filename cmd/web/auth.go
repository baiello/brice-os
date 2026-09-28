package main

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"log"
	"math"
	"net"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"

	"github.com/baiello/brice-os/internal/assistant"
	"github.com/baiello/brice-os/internal/store"
	"github.com/baiello/brice-os/templates"
)

const (
	// What the server agrees to read before it reads anything.
	maxBodyBytes = 4096

	csrfField   = "_csrf"
	tokenLength = 43 // 32 random bytes, base64url, unpadded.
)

// config is what the environment says about the deployment. The zero value is
// production: https, __Host- cookies, and the request Host as the origin.
type config struct {
	// devInsecure serves plain http on the loopback: no Secure flag, and no
	// __Host- prefix, neither of which a http://127.0.0.1 page can use.
	devInsecure bool

	// origin pins the canonical origin. Empty means the request Host, never a
	// forwarded header.
	origin string

	// version is shown in the sidebar footer.
	version string

	// trustedProxies are the peers whose forwarded headers name the client
	// for the sign-in throttle, and for nothing else. Empty trusts none.
	trustedProxies trustedProxies

	// assistant is the writing assistant's Hermes client; nil turns it off.
	assistant *assistant.Client
}

func newConfig(getenv func(string) string) (config, error) {
	cfg := config{devInsecure: getenv("AUTH_DEV_INSECURE") == "true"}

	proxies, err := parseTrustedProxies(getenv("TRUSTED_PROXIES"))
	if err != nil {
		return config{}, err
	}
	cfg.trustedProxies = proxies

	provider, on, err := assistant.LoadConfig(getenv, cfg.devInsecure)
	if err != nil {
		return config{}, err
	}
	if on {
		cfg.assistant = assistant.New(provider, nil)
	}

	origin := strings.TrimSuffix(strings.TrimSpace(getenv("APP_ORIGIN")), "/")
	if origin == "" {
		return cfg, nil
	}

	// The value is never repeated in an error: a mistyped APP_ORIGIN is often a
	// pasted URL that still carries credentials, and errors are logged.
	parsed, err := url.Parse(origin)
	if err != nil {
		return config{}, errors.New("APP_ORIGIN is not a URL")
	}
	if parsed.Scheme == "" || parsed.Host == "" || parsed.Path != "" || parsed.RawQuery != "" || parsed.Fragment != "" {
		return config{}, errors.New("APP_ORIGIN must be a scheme and a host and nothing else, like https://brice.example")
	}
	if parsed.User != nil {
		return config{}, errors.New("APP_ORIGIN must not carry a username or a password")
	}
	if parsed.Scheme != cfg.scheme() {
		return config{}, fmt.Errorf("APP_ORIGIN must be %s here: it is the origin the browser is told to match, and a mismatch refuses every form post", cfg.scheme())
	}
	if cfg.devInsecure && !loopback(parsed.Hostname()) {
		return config{}, errors.New("APP_ORIGIN must be a loopback host in the development mode, which serves plain http")
	}

	cfg.origin = parsed.Scheme + "://" + parsed.Host

	return cfg, nil
}

func loopback(host string) bool {
	if host == "localhost" {
		return true
	}

	ip := net.ParseIP(host)

	return ip != nil && ip.IsLoopback()
}

func (c config) scheme() string {
	if c.devInsecure {
		return "http"
	}

	return "https"
}

func sessionCookieName(c config) string {
	if c.devInsecure {
		return "session"
	}

	return "__Host-session"
}

func csrfCookieName(c config) string {
	if c.devInsecure {
		return "csrf"
	}

	return "__Host-csrf"
}

type server struct {
	db       *store.DB
	cfg      config
	fallback *fallbackWarning
}

func newServer(db *store.DB, cfg config) *server {
	return &server{db: db, cfg: cfg, fallback: &fallbackWarning{}}
}

// showLogin serves the form, or sends a visitor who already has a session home.
func (s *server) showLogin(c fiber.Ctx) error {
	private(c)

	switch _, err := s.session(c); {
	case err == nil:
		return c.Redirect().Status(fiber.StatusSeeOther).To("/")
	case !errors.Is(err, store.ErrNoSession):
		return internalError("checking the session", err)
	}

	return s.renderLogin(c, fiber.StatusOK, "")
}

// submitLogin is the only place a password is read. The order is deliberate:
// same-origin first, then the source and global buckets, and only then any
// hashing.
func (s *server) submitLogin(c fiber.Ctx) error {
	private(c)

	if !s.sameOrigin(c) || !s.csrfMatches(c) {
		return fiber.ErrForbidden
	}

	source, ok := s.loginSource(c)
	if !ok {
		return fiber.ErrBadRequest
	}

	allowed, retryAfter, err := s.db.AllowLoginAttempt(c.Context(), source)
	if err != nil {
		return internalError("reading the sign-in throttle", err)
	}
	if !allowed {
		c.Set("Retry-After", strconv.Itoa(max(1, int(math.Ceil(retryAfter.Seconds())))))

		return s.renderLogin(c, fiber.StatusTooManyRequests, templates.ErrorThrottled)
	}

	accountID, err := s.db.Authenticate(c.Context(), c.FormValue("email"), []byte(c.FormValue("password")))
	switch {
	case errors.Is(err, store.ErrInvalidCredentials):
		return s.renderLogin(c, fiber.StatusUnauthorized, templates.ErrorCredentials)
	case err != nil:
		return internalError("checking the credentials", err)
	}

	// The session the browser arrived with is revoked in the same transaction
	// that opens its replacement, before the redirect reports success: a copy
	// of the old cookie cannot outlive the sign-in.
	token, expires, err := s.db.ReplaceSession(c.Context(), accountID, c.Cookies(sessionCookieName(s.cfg)))
	if err != nil {
		return internalError("opening the session", err)
	}

	// The CSRF token is rotated here and nowhere else: the sign-in is the
	// boundary, so a token an attacker planted cannot survive it.
	s.setCookie(c, sessionCookieName(s.cfg), token, expires)
	if _, err := s.rotateCSRFToken(c); err != nil {
		return internalError("issuing a CSRF token", err)
	}

	return c.Redirect().Status(fiber.StatusSeeOther).To("/")
}

// loginSource is the key the sign-in throttle counts against: the socket peer,
// or the client a trusted proxy forwarded for. See clientAddr.
func (s *server) loginSource(c fiber.Ctx) (netip.Prefix, bool) {
	peer, ok := peerAddr(c.RequestCtx().RemoteIP())
	if !ok {
		return netip.Prefix{}, false
	}

	// PeekAll returns a scratch slice the next Peek overwrites, so it is
	// consumed before any other header is read.
	addr, fallback := clientAddr(peer, c.Request().Header.PeekAll(fiber.HeaderXForwardedFor), s.cfg.trustedProxies)
	if fallback {
		if n, ok := s.fallback.note(time.Now()); ok {
			log.Printf("untrusted peer, or absent or unparseable X-Forwarded-For; falling back to socket identity (%d since the last warning, latest from %s)", n, peer)
		}
	}

	return sourcePrefix(addr), true
}

// sourcePrefix groups an IPv6 client by its /64, which one host usually holds
// whole; IPv4-mapped addresses count as the IPv4 address.
func sourcePrefix(addr netip.Addr) netip.Prefix {
	addr = addr.Unmap()
	if addr.Is4() {
		return netip.PrefixFrom(addr, 32)
	}

	prefix, _ := addr.Prefix(64)

	return prefix
}

// logout revokes the session before it clears the cookie, so a failure leaves
// a cookie whose token is already dead.
func (s *server) logout(c fiber.Ctx) error {
	private(c)

	if !s.sameOrigin(c) || !s.csrfMatches(c) {
		return fiber.ErrForbidden
	}

	if err := s.db.DeleteSession(c.Context(), c.Cookies(sessionCookieName(s.cfg))); err != nil {
		return internalError("closing the session", err)
	}

	s.clearCookie(c, sessionCookieName(s.cfg))

	return c.Redirect().Status(fiber.StatusSeeOther).To("/login")
}

func (s *server) renderLogin(c fiber.Ctx, status int, message string) error {
	token, err := s.issueCSRFToken(c)
	if err != nil {
		return internalError("issuing a CSRF token", err)
	}

	page := templates.English
	page.CSRFToken = token
	page.Error = message

	body, err := templates.RenderLogin(c.Context(), page)
	if err != nil {
		return internalError("rendering the sign-in page", err)
	}

	c.Status(status)

	return send(c, fiber.MIMETextHTMLCharsetUTF8, body)
}

// session returns the address the cookie signs in as, or ErrNoSession.
func (s *server) session(c fiber.Ctx) (string, error) {
	return s.db.LookupSession(c.Context(), c.Cookies(sessionCookieName(s.cfg)))
}

// issueCSRFToken keeps the token the visitor already holds, so a form open in
// one tab is not invalidated by a page loaded in another.
func (s *server) issueCSRFToken(c fiber.Ctx) (string, error) {
	if held := c.Cookies(csrfCookieName(s.cfg)); tokenShaped(held) {
		return held, nil
	}

	return s.rotateCSRFToken(c)
}

// rotateCSRFToken replaces the token whatever the visitor arrived with.
func (s *server) rotateCSRFToken(c fiber.Ctx) (string, error) {
	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	token := base64.RawURLEncoding.EncodeToString(raw[:])

	s.setCookie(c, csrfCookieName(s.cfg), token, time.Now().Add(store.SessionLifetime))

	return token, nil
}

func (s *server) csrfMatches(c fiber.Ctx) bool {
	cookie := c.Cookies(csrfCookieName(s.cfg))
	field := c.FormValue(csrfField)

	if !tokenShaped(cookie) || !tokenShaped(field) {
		return false
	}

	return subtle.ConstantTimeCompare([]byte(cookie), []byte(field)) == 1
}

// tokenShaped rejects anything that is not one of our tokens before it is
// compared, so a truncated or padded cookie cannot match by accident.
func tokenShaped(token string) bool {
	if len(token) != tokenLength {
		return false
	}

	for _, r := range token {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_':
		default:
			return false
		}
	}

	return true
}

// sameOrigin proves the browser sent the form from this site. Referer stands in
// when Origin is absent; a request carrying neither is refused, not trusted.
func (s *server) sameOrigin(c fiber.Ctx) bool {
	want := s.expectedOrigin(c)

	if origin := c.Get(fiber.HeaderOrigin); origin != "" {
		return origin == want
	}

	referer := c.Get(fiber.HeaderReferer)
	if referer == "" {
		return false
	}

	parsed, err := url.Parse(referer)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return false
	}

	return parsed.Scheme+"://"+parsed.Host == want
}

// expectedOrigin is APP_ORIGIN, or the Host of the request line itself — never
// X-Forwarded-Host or X-Forwarded-Proto, which anyone can send.
func (s *server) expectedOrigin(c fiber.Ctx) string {
	if s.cfg.origin != "" {
		return s.cfg.origin
	}

	return s.cfg.scheme() + "://" + string(c.Request().Header.Host())
}

func (s *server) setCookie(c fiber.Ctx, name, value string, expires time.Time) {
	c.Cookie(&fiber.Cookie{
		Name:     name,
		Value:    value,
		Path:     "/",
		Expires:  expires,
		Secure:   !s.cfg.devInsecure,
		HTTPOnly: true,
		SameSite: fiber.CookieSameSiteLaxMode,
	})
}

func (s *server) clearCookie(c fiber.Ctx, name string) {
	c.Cookie(&fiber.Cookie{
		Name:     name,
		Value:    "",
		Path:     "/",
		Expires:  time.Unix(1, 0),
		MaxAge:   -1,
		Secure:   !s.cfg.devInsecure,
		HTTPOnly: true,
		SameSite: fiber.CookieSameSiteLaxMode,
	})
}

// private marks a page that must not be held by a cache or a proxy.
func private(c fiber.Ctx) {
	c.Set(fiber.HeaderCacheControl, "no-store")
}

// internalError logs what went wrong and says nothing to the client: the
// message carries a connection string often enough to be worth the rule.
func internalError(what string, err error) error {
	log.Printf("%s: %v", what, err)

	return fiber.ErrInternalServerError
}
