# Brice OS

A workspace for personal work, business operations and client engagements, with specialized agents.

## Stack

Go 1.27.1, Fiber v3, templ and PostgreSQL 17. SQL access uses pgx; migrations use Goose.

## Local setup

Install Go and PostgreSQL, then create a local database and set its connection string:

```sh
git clone https://github.com/baiello/brice-os.git
cd brice-os
export DATABASE_URL='postgres://USER:PASSWORD@127.0.0.1:5432/brice?sslmode=disable'
export AUTH_DEV_INSECURE=true

go mod download
go tool templ generate
go run ./cmd/web db migrate up
go run ./cmd/web user create --email brice@example.com
go run ./cmd/web
```

Replace the connection-string placeholders with your local credentials. Open <http://localhost:8080>.

There is one account, created from the CLI; no public registration. The command prompts for a password and confirmation (12–72 bytes). For scripts, use `--password-stdin` to read it from standard input, never a command-line argument.

### Configuration

| Variable | Purpose |
| --- | --- |
| `DATABASE_URL` | Required PostgreSQL connection string. Use `sslmode=require` in production. |
| `PORT` | HTTP port; defaults to `8080`. |
| `APP_ORIGIN` | Optional canonical HTTPS origin, e.g. `https://brice.example`. |
| `AUTH_DEV_INSECURE` | `true` allows local HTTP and binds to `127.0.0.1`. Never enable in production. |
| `TEST_DATABASE_URL` | Disposable PostgreSQL database for integration tests. |

## Development

- `cmd/web/`: HTTP server and CLI.
- `internal/store/`: persistence and embedded migrations.
- `templates/`: templ sources.
- `static/`: stylesheets.

Generated `*_templ.go` files are not committed. Regenerate after changing a `.templ` file and before compiling a fresh checkout.

```sh
go tool templ generate
go fmt ./...
go tool templ fmt .
go test -race ./...
go vet ./...
go build -o bin/brice-os ./cmd/web
```

Set `TEST_DATABASE_URL` to run database-backed tests; otherwise they are skipped. Tests create and remove isolated schemas. CI supplies PostgreSQL and runs generation, tests, vet and build.

## Migrations

```sh
go run ./cmd/web db migrate up
go run ./cmd/web db migrate down --confirm-destructive
```

`up` applies pending migrations. `down` undoes **one migration and deletes its data**; back up first. Application rollbacks never run `down` automatically.

Databases from earlier iterations of this PR must be recreated before using this schema, including review databases.

## Deployment

Production deploys to Scalingo through GitHub Actions when a tag is pushed. The tagged commit must belong to `main`.

Required GitHub Actions settings:

- Variables: `SCALINGO_APP`, `SCALINGO_REGION`.
- Secret: `SCALINGO_API_TOKEN`.

On the production application:

- Provision PostgreSQL and configure `DATABASE_URL` with TLS required.
- Enable **Force HTTPS** and database **Force TLS**.
- Disable GitHub auto-deployment; production releases use the tag workflow.

Scalingo runs `bin/go-pre-compile` to generate templates and the `postdeploy` hook to apply migrations. The release tag is embedded as `APP_VERSION`.

Create the account once in a Scalingo shell:

```sh
scalingo --region "$SCALINGO_REGION" --app "$SCALINGO_APP" run bash
web user create --email brice@example.com
```

### Review apps

Use the separate parent application `brice-os-review`, with no production secrets or database. Enable creation after CI passes, exclude forks and enable automatic destruction.

`scalingo.json` provisions PostgreSQL when a review app is created. Existing apps do not acquire new addons on redeployment: add the addon manually or recreate the review app.

### Releases

Tag a commit on `main` and push the tag. Do not move published tags. To retry a failed deployment, rerun its failed GitHub Actions jobs; to roll back, deploy a new tag pointing to the desired earlier commit on `main`.
