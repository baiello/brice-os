# Brice OS

Brice OS is a web application project for managing personal work, business operations, and client engagements in one place, with the help of specialized agents.

## Stack

- **Go 1.27.1** — version declared in `go.mod`.
- **Fiber v3** — HTTP server.
- **templ v0.3.1020** — typed HTML components compiled to Go. The compiler is
  pinned in `go.mod` by a `tool` directive, so everyone regenerates with the
  same version.
- **`go:embed`** — for the stylesheet only. The pages are compiled Go, so there
  is no HTML file left to embed.
- **GitHub Actions** — code generation, tests, static analysis, and builds.

## Installation

Prerequisites: Git and a Go toolchain compatible with the version declared in `go.mod`.

```sh
git clone https://github.com/baiello/brice-os.git
cd brice-os
go mod download
go tool templ generate
```

The last step is not optional: the `_templ.go` files are generated and are not
committed, so a fresh clone does not compile until they exist. See
[Generated code](#generated-code).

## Running the application

```sh
go tool templ generate
go run ./cmd/web
```

Open [http://localhost:8080](http://localhost:8080).

Stop the server with `Ctrl+C`.

### Generated code

**`*_templ.go` is generated, and it is not committed.** `.gitignore` ignores
`*_templ.go`, so a generated file cannot be added by accident.

- Do not edit a `_templ.go` file. Edit the `.templ` file next to it and
  regenerate:

  ```sh
  go tool templ generate
  ```

  `go tool` runs the templ version pinned by the `tool` directive in `go.mod`
  (v0.3.1020), downloading it on first use. There is nothing to install
  globally, and no one can regenerate with a different compiler by accident.

- The `.templ` files are the only source. Generation is a build step, so it has
  to run before anything that compiles Go — `go run`, `go test`, `go vet`,
  `go build` — in a fresh clone and after every `.templ` change. Without it the
  package does not compile: the component function it declares does not exist
  yet.

- Nothing can drift, because there is no second copy to drift from. The same
  one-line script, `bin/go-pre-compile`, is what regenerates everywhere: CI runs
  it before it tests, and Scalingo's Go buildpack runs it on the builder before
  it compiles. Every build therefore compiles the `.templ` sources of the commit
  it is running on. See [The pre-compile hook](#the-pre-compile-hook).

- A commit therefore contains the `.templ` change alone. Reviewing a pull
  request means reading the markup, not a generated diff next to it.

### Configuration

The server listens on all network interfaces, on the port given by the `PORT` environment variable. When `PORT` is unset or empty, it falls back to `8080`.

```sh
PORT=3000 go run ./cmd/web
```

## Development

### Local development

Run `go tool templ generate` — or `./bin/go-pre-compile`, which is that command
and nothing else — then start the server with `go run ./cmd/web`.
Generation comes first on a fresh clone and again after every `.templ` edit —
`go run` compiles the generated Go, not the `.templ` source.

### Formatting

```sh
go fmt ./...
go tool templ fmt .
```

`templ fmt` formats `.templ` files the way `go fmt` formats Go files.

### Tests and static analysis

```sh
go tool templ generate
go test -race ./...
go vet ./...
```

The rendering tests live in `templates/login_test.go`. They render the real
component and check that the page data is interpolated, that it is escaped
whatever it contains, that a write failure is reported rather than swallowed,
and that a cancelled context stops the render instead of producing a page no
caller is waiting for.

### Building

```sh
go tool templ generate
go build -o bin/brice-os ./cmd/web
```

Then run the binary (everything in `bin/` is ignored by Git, except the
committed `bin/go-pre-compile` hook):

```sh
./bin/brice-os
```

### Before opening a pull request

```sh
go tool templ generate
go fmt ./...
go test ./...
go vet ./...
go build ./cmd/web
git status --porcelain --untracked-files=all   # must be empty apart from your changes
```

The generated `_templ.go` files never appear in that `git status`: they are
ignored, so the only thing left to review is your own change.

The GitHub Actions workflow runs on pushes and pull requests. It downloads dependencies, generates the templ components by running `bin/go-pre-compile` — the very hook Scalingo runs — then runs `go test -race` and `go vet`, and builds the server. CI runs the test suite once, under the race detector only: `go test -race` runs the same tests as a plain `go test`, so running both would test everything twice for nothing.

## Deployment

The application is deployed to [Scalingo](https://scalingo.com) by the `deploy` job of the CI workflow (`.github/workflows/ci.yaml`).

### The pre-compile hook

`bin/go-pre-compile` is the only build step the platform needs, and it is three
commands:

```sh
#!/usr/bin/env sh
set -eu

cd "$(dirname "$0")/.."

go tool templ generate
```

- Scalingo's Go buildpack runs `bin/go-pre-compile`, when it exists, after it
  unpacks the sources and **before** it compiles them. Generation therefore
  happens on the builder, with the Go toolchain and the templ version the
  repository pins — nothing has to be generated in advance and shipped in.
- It is **committed and executable**. `.gitignore` ignores `/bin/*` — the built
  binaries — but re-includes `!/bin/go-pre-compile`: the hook is source, not a
  build product. Git records its mode (`100755`), so the archive carries a file
  the buildpack can execute.
- It moves to the repository root itself instead of trusting the caller's
  working directory, so running it by hand from anywhere does the same thing.
- `set -eu` and the fact that generation is its last command mean a generation
  failure is the hook's exit status. A broken `.templ` file fails the build
  there, with the templ error, instead of failing later on a missing symbol.
- CI runs the same script — not its own copy of the command — so the step that
  is tested on every pull request is the step the platform runs.

### Releasing a version

Deployments are triggered by tags, not by pushes to `main`:

```sh
git checkout main
git pull
git tag 2026-09-20.1
git push origin 2026-09-20.1
```

Any tag name works; the tag is what the release is called everywhere afterwards. The tagged commit must belong to `main` — it does not have to be its tip, so tagging an older commit on `main` is a supported way to redeploy a known-good release.

### How it works

- The `test` job still runs on every branch, pull request, and tag.
- The `deploy` job runs only after `test` succeeds, and only on pushes of `refs/tags/*`. Pushes to branches and pull requests never deploy.
- The job checks out the full history, resolves the tag down to a commit (`^{commit}`, so annotated tags work), fetches `origin/main`, and verifies with `git merge-base --is-ancestor` that the tagged commit is an ancestor of `main`. A tag on a commit that is not on `main` fails the job instead of deploying.
- It installs the official Scalingo CLI 1.49.0 from the published release archive and verifies it against the published `checksums.txt`.
- It exports the tagged commit into a staging directory outside the working tree, adds `.profile.d/app-version.sh`, repacks the whole thing as a single-rooted `brice-os/` tarball, and deploys it with `scalingo deploy <archive> <tag>`, which blocks until the deployment succeeds or fails. The tag is therefore both the version label on Scalingo and the version baked into the artifact.
- The deploy job needs **no Go toolchain**: it no longer generates anything. The archive carries the `.templ` sources and `bin/go-pre-compile`, and the builder generates from them — so the deployed code is compiled from the `.templ` sources of the tagged commit, with the templ version pinned by the `tool` directive in `go.mod`.
- An archive of a commit is therefore **deployable as it is**. Deploying by hand is `git archive` plus `scalingo deploy`; the only thing the workflow still adds on top is `APP_VERSION`.
- Deployments run in a dedicated concurrency group that never cancels a run in progress, so a live deployment is always allowed to finish.
- `Procfile` declares the `web` process, and the `// +scalingo install ./cmd/web` directive in `go.mod` tells the Go buildpack which package to build.

### `APP_VERSION`

The running container exposes the deployed tag as `APP_VERSION`. Scalingo sources every `.profile.d/*.sh` script at container boot, and the generated `app-version.sh` contains a single `export APP_VERSION=<tag>` line, with the tag shell-quoted by Python's `shlex.quote` — nothing is evaluated or interpolated.

Two consequences worth keeping in mind:

- The hook is generated by the workflow and is never committed; it exists only inside the deployed archive. The tag never reaches a shell through a GitHub expression, only through the `RELEASE_TAG` environment variable.
- `APP_VERSION` is deliberately **not** set as a Scalingo environment variable from the dashboard. It travels with the artifact, so a failed build or a rollback to an earlier release still reports the version that is actually running, instead of the version someone last typed into the dashboard.

### Required GitHub configuration

Set these in the repository settings (Settings → Secrets and variables → Actions). They are mandatory: if any is missing, the deploy job fails with an explicit error before anything is deployed, instead of silently skipping and leaving the impression that the tag went live.

| Kind | Name | Value |
| --- | --- | --- |
| Variable | `SCALINGO_APP` | Name of the Scalingo application |
| Variable | `SCALINGO_REGION` | Scalingo region, e.g. `osc-fr1` |
| Secret | `SCALINGO_API_TOKEN` | Scalingo API token used for authentication |

### Scalingo setup

- Create the API token from a dedicated Scalingo account used only for CI, and give that account collaborator access to this application only — no more than the minimum needed to deploy.
- Disable the Scalingo GitHub integration (auto-deploy / review apps) on the **production** application. Deployments must come from this workflow only, otherwise the same commit would be deployed twice. Review apps belong to their own parent application — see [Review apps](#review-apps).
- Never commit a token. `SCALINGO_API_TOKEN` lives only in GitHub secrets.

### Review apps

A **review app** is a temporary Scalingo application built from a pull request,
so a change can be opened in a browser before it is merged. They are a native
Scalingo feature and need no workflow: because `bin/go-pre-compile` generates on
the builder, the branch of a pull request is deployable as it is.

Review apps are attached to a **separate parent application, `brice-os-review`**
— never to the production application. Production keeps the Scalingo GitHub
integration disabled, so the only thing that ever deploys it is the tag-driven
`deploy` job. A review app is a throwaway copy of the code, next to production,
not a door into it.

The settings the parent application is meant to carry:

| Setting | Value | Why |
| --- | --- | --- |
| Parent application | `brice-os-review` | Keeps review apps off the production application |
| Environment | No production secret, no production database | A review app is disposable and visible to anyone with the link |
| Automatic creation | On pull request, **after the CI checks pass** | A branch that does not build or test is not worth a deployment |
| Pull requests from forks | Excluded | A fork's branch is untrusted code; building it would run it against this project's settings |
| Automatic destruction | On pull request close, and after the configured period of inactivity | Nothing outlives the pull request that created it |

Two practical consequences:

- **CI gates the creation, nothing more.** The review app is created once the
  workflow is green, so a review app that exists is a branch that generated,
  tested and built. That is a check on the code's state, not a trust boundary:
  the app still runs the branch's code.
- **Pull requests opened before review apps were enabled do not get one on
  their own.** Creating one for an existing pull request is a manual action in
  the Scalingo dashboard, on the `brice-os-review` application.

This repository only carries what review apps need in the code: the hook and
this documentation. **No remote setting has been changed and nothing
has been deployed** — creating `brice-os-review` and enabling the integration on
it is done in the Scalingo dashboard.

### Rerunning a failed deployment

In the Actions tab, open the failed workflow run and use **Re-run failed jobs**. This replays the deploy job for the same tag, deploying the exact same commit and the same `APP_VERSION`.

If the failure needs a code fix, push the fix to `main` and create a new tag — tags are immutable release markers and should not be moved. Re-running an old tag's workflow deploys that old tag again, which is the intended way to roll back deliberately, so make sure that is what you want.
