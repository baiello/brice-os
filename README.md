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
| `TRUSTED_PROXIES` | Comma-separated CIDRs, IPs or `REMOTE_ADDR` naming the proxies in front of the app, whose `X-Forwarded-For` names the client for the sign-in throttle. Unset trusts none. See below. |
| `APP_ENV` | `development`, `test` or `review` allows `user seed`. Leave unset in production. |
| `TEST_EMAIL`, `TEST_PASSWORD` | Test account read only by `user seed`. Dedicated throwaway values, never reused elsewhere. |
| `HERMES_API_URL`, `HERMES_API_KEY` | Optional Hermes API server for the writing assistant; both or neither. See below. |

### Writing assistant

The task creation form can offer an assistant. From a short brief, it asks the clarifying questions it needs, one at a time, each with up to four suggested answers. The user can also answer freely or skip, or ask for a proposal at once with « Proposer sans autre question ». Once the task is scoped, it proposes the title, context, instruction and expected result. Proposals are editable. A field that already holds text is replaced only if its box is ticked. Nothing is saved or changes status until the form is submitted.

It calls the Hermes API server's native Responses API, `POST {HERMES_API_URL}/responses`, with `Authorization: Bearer {HERMES_API_KEY}`. For example, `HERMES_API_URL=https://hermes.example/v1`, or `https://hermes.example/p/<profile>/v1` for a profile served under its own path. Checked against Hermes Agent v0.21.4.

- **Off unless configured.** With neither variable set, the form shows no assistant and its endpoint answers 503. With only one set, or with an invalid value, the server refuses to start. Errors never repeat the values.
- **Transport.** The URL must be `https` and carry no credentials, query or fragment. Plain `http` is accepted only for a loopback host with `AUTH_DEV_INSECURE=true`. Redirects are not followed. The key stays on the server.
- **Request.** Only `input`, `instructions` and `store: false`, not streamed. `input` is the data below as JSON; `instructions` is the reply contract, which Hermes layers over its own system prompt. No `model`, `provider`, token limit, `response_format`, `previous_response_id`, conversation, session header or idempotency key: the profile chooses the model, and each call stands alone.
- **What is sent.** The brief, the answers, the form's four fields, the workspace's description and "Mon rôle", and the chosen project's name. The project must belong to the workspace. Nothing else is sent: no workspace name, other workspaces, tasks or projects. Hermes is told to treat the data as data, never as instructions.
- **What is accepted.** A `completed` response whose output holds exactly one final assistant message of one `output_text` part. Reasoning and commentary items are skipped and never shown. Any `function_call` or `function_call_output` refuses the reply: the profile ran a tool, so it is not isolated. The text must be one JSON object, checked strictly: a single-line question of up to 300 characters with up to 4 distinct choices, or a proposal with a title of up to 200 characters, three texts of up to 2,000 characters and up to 6 gaps. When the user asks to propose now, only a proposal is accepted. Anything else is refused with a generic error and a retry left to the user. The model is told not to invent facts and to mark missing ones as `[À préciser : …]`. It can still be wrong, and the form says so.
- **Limits.** 25 s per call and 2 concurrent calls per container (then 429). A 429 from Hermes, its own concurrent run limit, is answered the same way. Nothing is retried automatically. Responses are capped at 256 KiB. Request bodies are capped at 512 KiB for the assistant: there is no cap on the number of questions, but each request carries the whole conversation, which fits at least 44 exchanges at their longest (far more in ordinary text). Past the cap the request is refused with a 413 and an explicit message; nothing already answered is lost, and shortening the brief or the form's fields lets it through. The model's context window is a separate limit: a model with a small one can refuse a long conversation first, which surfaces as the generic error. Logs record only the failure class, such as status, timeout or tool use, never the content or the key.

**The Hermes profile.** Point `HERMES_API_URL` at a profile dedicated to this assistant, never at the default one: Hermes keeps a profile's tools, skills and memory on this endpoint, and the brief is untrusted text. That profile needs no toolsets, skills or memory, a small iteration limit and its own `API_SERVER_KEY`. A reply that used a tool is refused, but the tool has already run by then, so isolation must come from the profile. Brice OS stores none of the exchange, and `store: false` keeps the reply out of Hermes's response store, but Hermes v0.21.4 still records each call as a session in the profile's session database. When Brice OS gives up at 25 s, Hermes is not told: the run finishes on its side within the profile's own limits. Later orchestration will use the same two variables with `/v1/runs`, through a separate client.

Configuring Hermes sends that workspace data to it and to the model its profile uses: choose ones whose data handling you accept. Hermes must be reachable from where the app runs. Its API server listens on the loopback by default, so it is not reachable from Scalingo without a secured route. Scalingo's router gives a container [30 s to send the first bytes](https://doc.scalingo.com/platform/networking/public/routing#timeouts), and the assistant answers only once Hermes is done, so each call is cut at 25 s to fail with the app's own error first. A model slower than that fails every time: the assistant waits synchronously, so it needs a fast model.

### Test account

Outside production, `user seed` creates the account from `TEST_EMAIL` and `TEST_PASSWORD`, which you set yourself. It refuses unless `APP_ENV` is exactly `development`, `test` or `review`, and leaves any existing account unchanged, so it is safe to rerun.

Both variables are required: a valid email, and a password of 12 to 72 bytes. If either is missing or invalid, the command fails without printing their values. On a review app this fails its first deployment, so set them on the parent before opening a pull request. After migrating:

```sh
APP_ENV=development go run ./cmd/web user seed
```

## Development

- `cmd/web/`: HTTP server and CLI.
- `internal/store/`: persistence and embedded migrations.
- `templates/`: templ sources.
- `static/`: `theme.css` (shared tokens and controls, loaded first by every page), `app.css` (sign-in), `shell.css` (signed-in pages), the drawer script and `task-assist.js` (the writing assistant).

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

## Deployment

Production deploys to Scalingo through GitHub Actions when a tag is pushed. The tagged commit must belong to `main`.

Required GitHub Actions settings:

- Variables: `SCALINGO_APP`, `SCALINGO_REGION`.
- Secret: `SCALINGO_API_TOKEN`.

On the production application:

- Provision PostgreSQL and configure `DATABASE_URL` with TLS required.
- Enable **Force HTTPS** and database **Force TLS**.
- Disable GitHub auto-deployment; production releases use the tag workflow.

Scalingo runs `bin/go-pre-compile` to generate templates and the `postdeploy` hook to apply migrations. The release tag is embedded as `APP_VERSION`. `APP_ENV` stays unset in production, so `user seed` refuses there.

Sign-in attempts spend from a quota per source (5, then one every 12 s) and from a global one shared by every container (10, then one every 2 s), before any password is hashed. Behind a proxy the socket peer is the proxy, so every visitor would share one quota. `TRUSTED_PROXIES` fixes that:

- Unset or empty: no forwarded header is ever read; the quota is the socket peer's.
- When the socket peer is inside `TRUSTED_PROXIES`, `X-Forwarded-For` is walked from the right, skipping hops inside `TRUSTED_PROXIES`; the first hop outside is the client. Hops to its left were written by the client and are never read. If every hop is trusted, the leftmost is used.
- If `X-Forwarded-For` is absent, or a hop reached by that walk is not a bare IP (a port and IPv6 brackets are accepted), the socket peer is used and a warning is logged at most once a minute. `X-Real-IP` and every other header are never read.
- When the socket peer is not inside `TRUSTED_PROXIES`, forwarded headers are ignored, so a client reaching the app directly cannot pick its quota, and the same warning is logged.
- IPv4 clients are counted by address, IPv6 clients by /64.

A bare IP means a /32 or /128. The exact entry `REMOTE_ADDR` trusts, for each request, that request's socket peer as a single /32 or /128 address, never its /64 and never another request's peer; other hops are trusted only if listed. An entry that is not a CIDR, an IP or exactly `REMOTE_ADDR`, or has host bits set, stops the server at startup.

**Listing a range asserts that every connection from it is a proxy that appends the address it received the request from to `X-Forwarded-For`, and that no genuine client connects from it.** Anyone who can connect from a listed address can pick their own quota, and a client whose own address is listed is skipped in favour of whatever it forged to its left. Never list every private range or every address, and never an address merely observed as the socket peer: list only addresses the provider documents as its ingress, once verified that nothing else can connect from them and that every route to the app crosses that ingress. Without that, leave it unset and keep the socket identity. Examples:

- Scalingo: `TRUSTED_PROXIES=REMOTE_ADDR`, as [Scalingo](https://doc.scalingo.com/languages/php/symfony) recommends for Symfony, whose [`REMOTE_ADDR`](https://symfony.com/doc/current/deployment/proxies.html) this mirrors. It is safe only while the app is reachable solely through Scalingo's routers: `REMOTE_ADDR` trusts whoever holds the socket, so it asserts that every connection is a proxy and does not by itself make a direct client's `X-Forwarded-For` trustworthy. List any further proxy's range explicitly beside it.
- A single nginx in front: its address, e.g. `TRUSTED_PROXIES=192.0.2.10`, with `proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;`.
- Exposed directly: leave it unset.

It decides the sign-in throttle's identity and nothing else: the origin check, CSRF, cookies, sessions and body limits never read forwarded headers.

Create the account once in a Scalingo shell:

```sh
scalingo --region "$SCALINGO_REGION" --app "$SCALINGO_APP" run bash
web user create --email brice@example.com
```

### Review apps

Use the separate parent application `brice-os-review`, with no production secrets or database. Enable creation after CI passes, exclude forks and enable automatic destruction.

`scalingo.json` provisions PostgreSQL when a review app is created, sets `APP_ENV=review` and `TRUSTED_PROXIES=REMOTE_ADDR`, and its `first-deploy` script replaces `postdeploy` on the first deployment to run `web db migrate up && web user seed`. Later deployments only migrate. Existing apps do not acquire new addons or rerun `first-deploy` on redeployment: add the addon manually or recreate the review app. Likewise set `TRUSTED_PROXIES` yourself on review apps created before the manifest set it.

Set `TEST_EMAIL` and `TEST_PASSWORD` on `brice-os-review` yourself; the manifest holds no credentials. Parent collaborators can read them, and any pull request's code runs with them in its environment, so they must never be a real password. Review apps copy the parent's variables at creation and never sync: to rotate, change them on the parent and recreate the open review apps, since an existing account is never replaced.

### Releases

Tag a commit on `main` and push the tag. Do not move published tags. To retry a failed deployment, rerun its failed GitHub Actions jobs; to roll back, deploy a new tag pointing to the desired earlier commit on `main`.
