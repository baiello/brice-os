# Brice OS

Brice OS is a web application project for managing personal work, business operations, and client engagements in one place, with the help of specialized agents.

## Stack

- **Go 1.27.1** — version declared in `go.mod`.
- **Fiber v3** — HTTP server.
- **GitHub Actions** — tests, static analysis, and builds.

## Installation

Prerequisites: Git and a Go toolchain compatible with the version declared in `go.mod`.

```sh
git clone https://github.com/baiello/brice-os.git
cd brice-os
go mod download
```

## Running the application

```sh
go run ./cmd/web
```

Open [http://localhost:8080](http://localhost:8080).

Stop the server with `Ctrl+C`.

### Configuration

The server listens on `:8080` on all network interfaces. The address is defined in `cmd/web/main.go`; no environment variable is currently used to configure it.

## Development

### Local development

Start the server with `go run ./cmd/web`.

### Formatting

```sh
go fmt ./...
```

### Tests and static analysis

```sh
go test ./...
go vet ./...
```

### Building

```sh
go build -o brice-os ./cmd/web
```

Then run the binary:

```sh
./brice-os
```

### Before opening a pull request

```sh
go fmt ./...
go test ./...
go vet ./...
go build ./cmd/web
```

The GitHub Actions workflow runs on pushes and pull requests. It downloads dependencies, runs `go test` and `go vet`, and builds the server.
