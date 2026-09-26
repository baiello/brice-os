package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"regexp"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/valyala/fasthttp"

	"github.com/baiello/brice-os/internal/store"
	"github.com/baiello/brice-os/static"
)

func listenAddress(port string, loopback bool) string {
	if port == "" {
		port = "8080"
	}
	if loopback {
		return "127.0.0.1:" + port
	}

	return ":" + port
}

func send(c fiber.Ctx, contentType string, body []byte) error {
	c.Set(fiber.HeaderContentType, contentType)

	return c.Send(body)
}

func newApp(db *store.DB, cfg config) *fiber.App {
	app := fiber.New(fiber.Config{
		BodyLimit: maxBodyBytes,
		// Fiber never reads forwarded headers: the expected origin comes from
		// the request itself, or from APP_ORIGIN. Only the sign-in throttle's
		// identity may, from TRUSTED_PROXIES.
		TrustProxy: false,
		// A client that trickles its request, or idles on a kept-alive
		// connection, is cut off rather than holding the connection.
		ReadTimeout:  readTimeout,
		WriteTimeout: writeTimeout,
		IdleTimeout:  idleTimeout,
	})
	app.Server().HeaderReceived = requestLimits

	s := newServer(db, cfg)

	app.Use(securityHeaders(cfg))

	app.Get("/login", s.showLogin)
	app.Post("/login", s.submitLogin)
	app.Post("/logout", s.logout)

	app.Get("/", s.signedIn, s.directory)
	app.Get("/workspaces/new", s.signedIn, s.newWorkspace)
	app.Post("/workspaces", s.signedIn, s.createWorkspace)
	app.Get("/workspaces/:id", s.signedIn, s.showWorkspace)
	app.Get("/workspaces/:id/edit", s.signedIn, s.editWorkspace)
	app.Post("/workspaces/:id/edit", s.signedIn, s.updateWorkspace)
	app.Get("/workspaces/:id/projects/new", s.signedIn, s.newProject)
	app.Post("/workspaces/:id/projects", s.signedIn, s.createProject)
	app.Get("/workspaces/:id/projects/:project", s.signedIn, s.showProject)
	app.Get("/workspaces/:id/tasks/new", s.signedIn, s.newTask)
	app.Post("/workspaces/:id/tasks", s.signedIn, s.createTask)
	app.Post("/workspaces/:id/tasks/assist", s.signedIn, s.assistTask)
	app.Get("/workspaces/:id/tasks/:task", s.signedIn, s.showTask)
	app.Get("/workspaces/:id/tasks/:task/edit", s.signedIn, s.editTask)
	app.Post("/workspaces/:id/tasks/:task/edit", s.signedIn, s.updateTask)

	app.Get("/static/theme.css", func(c fiber.Ctx) error {
		return send(c, "text/css; charset=utf-8", static.ThemeCSS)
	})
	app.Get("/static/app.css", func(c fiber.Ctx) error {
		return send(c, "text/css; charset=utf-8", static.AppCSS)
	})
	app.Get("/static/shell.css", func(c fiber.Ctx) error {
		return send(c, "text/css; charset=utf-8", static.ShellCSS)
	})
	app.Get("/static/shell.js", func(c fiber.Ctx) error {
		return send(c, "text/javascript; charset=utf-8", static.ShellJS)
	})
	app.Get("/static/task-assist.js", func(c fiber.Ctx) error {
		return send(c, "text/javascript; charset=utf-8", static.TaskAssistJS)
	})
	app.Get("/static/favicon.svg", func(c fiber.Ctx) error {
		return send(c, "image/svg+xml", static.FaviconSVG)
	})

	return app
}

const (
	readTimeout  = 10 * time.Second
	writeTimeout = 15 * time.Second
	idleTimeout  = 60 * time.Second
)

// maxWorkspaceBodyBytes fits a name and two texts of 2000 emojis, URL-encoded.
const maxWorkspaceBodyBytes = 64 << 10

// maxTaskBodyBytes fits a title and three texts of 2000 emojis, URL-encoded.
const maxTaskBodyBytes = 96 << 10

// maxAssistBodyBytes fits a task, a brief and 44 exchanges of emojis, URL-encoded.
// The number of questions is not capped; only the encoded size of the request is.
const maxAssistBodyBytes = 512 << 10

const uuidPattern = `[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}`

// workspaceFormTarget is the workspace create and edit posts.
var workspaceFormTarget = regexp.MustCompile(`^/workspaces(/` + uuidPattern + `/edit)?$`)

// taskFormTarget is the task create and edit posts.
var taskFormTarget = regexp.MustCompile(`^/workspaces/` + uuidPattern + `/tasks(/` + uuidPattern + `/edit)?$`)

// assistTarget is the writing assistant's post.
var assistTarget = regexp.MustCompile(`^/workspaces/` + uuidPattern + `/tasks/assist$`)

// requestLimits lets only a workspace or task create or edit post, or the writing assistant's, exceed maxBodyBytes; it authorizes nothing.
// Its zero timeouts keep the server's.
func requestLimits(h *fasthttp.RequestHeader) fasthttp.RequestConfig {
	switch {
	case !h.IsPost():
	case taskFormTarget.Match(h.RequestURI()):
		return fasthttp.RequestConfig{MaxRequestBodySize: maxTaskBodyBytes}
	case assistTarget.Match(h.RequestURI()):
		return fasthttp.RequestConfig{MaxRequestBodySize: maxAssistBodyBytes}
	case workspaceFormTarget.Match(h.RequestURI()):
		return fasthttp.RequestConfig{MaxRequestBodySize: maxWorkspaceBodyBytes}
	}

	return fasthttp.RequestConfig{MaxRequestBodySize: maxBodyBytes}
}

// securityHeaders applies to every response, including the stylesheet. HSTS is
// what keeps a second visit off plain http, where a look-alike form could take
// the password; the development mode serves http on purpose, so it is spared.
// No includeSubDomains: this deployment does not speak for its subdomains.
func securityHeaders(cfg config) fiber.Handler {
	return func(c fiber.Ctx) error {
		c.Set(fiber.HeaderXContentTypeOptions, "nosniff")
		c.Set(fiber.HeaderXFrameOptions, "DENY")
		c.Set(fiber.HeaderContentSecurityPolicy, "default-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'")
		if !cfg.devInsecure {
			c.Set(fiber.HeaderStrictTransportSecurity, "max-age=31536000")
		}

		return c.Next()
	}
}

// serve boots the HTTP server. Every page it serves is either the sign-in form
// or private, so the database is required: there is nothing to fall back to.
//
// It returns its error rather than exiting, so the pool is released on the way
// out instead of being abandoned by a log.Fatal that skips the defers.
func serve(ctx context.Context, getenv func(string) string) error {
	cfg, err := newConfig(getenv)
	if err != nil {
		return err
	}
	cfg.version = appVersion(getenv)

	db, err := openDatabase(ctx, getenv, serverNeedsDatabase)
	if err != nil {
		return fmt.Errorf("connecting to the database: %w", err)
	}
	defer db.Close()

	// The development mode turns the cookie protections off, so it is bound to
	// the loopback: nothing on the network can reach it.
	return newApp(db, cfg).Listen(listenAddress(getenv("PORT"), cfg.devInsecure))
}

// main is the server when it is called with no argument, and the command line
// tool when it is called with one. One binary is what makes `db migrate` run
// the migrations of the commit that is deployed, from the container that is
// deployed, with no second artifact to keep in step.
func main() {
	args := os.Args[1:]
	if len(args) == 0 {
		if err := serve(context.Background(), os.Getenv); err != nil {
			log.Fatal(err)
		}

		return
	}

	command := cli{
		getenv: os.Getenv,
		stdin:  os.Stdin,
		stdout: os.Stdout,
		stderr: os.Stderr,
	}

	if err := run(context.Background(), command, args); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
