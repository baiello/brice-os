package main

import (
	"context"
	"strings"
	"testing"
)

func TestListenAddress(t *testing.T) {
	tests := []struct {
		name     string
		port     string
		loopback bool
		want     string
	}{
		{name: "empty PORT falls back to 8080", port: "", want: ":8080"},
		{name: "default port", port: "8080", want: ":8080"},
		{name: "custom port", port: "3000", want: ":3000"},
		{name: "development mode binds the loopback only", port: "8080", loopback: true, want: "127.0.0.1:8080"},
		{name: "development mode with no PORT", port: "", loopback: true, want: "127.0.0.1:8080"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := listenAddress(tt.port, tt.loopback); got != tt.want {
				t.Errorf("listenAddress(%q, %v) = %q, want %q", tt.port, tt.loopback, got, tt.want)
			}
		})
	}
}

// The pages are private now, so a server with no database has nothing it could
// serve: it refuses to start rather than falling back to an open page.
func TestServeRequiresADatabase(t *testing.T) {
	err := serve(context.Background(), environment(nil))

	if err == nil {
		t.Fatal("serve with no DATABASE_URL: want an error, got none")
	}
	if !strings.Contains(err.Error(), "DATABASE_URL") {
		t.Errorf("serve with no DATABASE_URL = %v, want it to name the variable", err)
	}
}

func TestServeRefusesAnUnreadableConfiguration(t *testing.T) {
	err := serve(context.Background(), environment(map[string]string{
		"DATABASE_URL": "postgres://user:pass@127.0.0.1:1/db?sslmode=disable",
		"APP_ORIGIN":   "not an origin",
	}))

	if err == nil {
		t.Fatal("serve with an unusable APP_ORIGIN: want an error, got none")
	}
	if !strings.Contains(err.Error(), "APP_ORIGIN") {
		t.Errorf("serve with an unusable APP_ORIGIN = %v, want it to name the variable", err)
	}
}
