package main

import (
	"os"
	"testing"
)

func TestListenAddress(t *testing.T) {
	tests := []struct {
		name string
		port string
		want string
	}{
		{name: "empty PORT falls back to 8080", port: "", want: ":8080"},
		{name: "default port", port: "8080", want: ":8080"},
		{name: "custom port", port: "3000", want: ":3000"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("PORT", tt.port)

			if got := listenAddress(os.Getenv("PORT")); got != tt.want {
				t.Errorf("listenAddress(%q) = %q, want %q", tt.port, got, tt.want)
			}
		})
	}
}
