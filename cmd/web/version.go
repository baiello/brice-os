package main

import (
	"runtime/debug"
	"strings"
)

// appVersion is the release tag the deploy job ships in APP_VERSION, else the
// commit Scalingo deployed (review apps), else the commit the binary was built
// from, else "dev". The tag is only ever set on the artifact built from that
// tag's commit, so it cannot outlive a newer one.
func appVersion(getenv func(string) string) string {
	if tag := strings.TrimSpace(getenv("APP_VERSION")); tag != "" {
		return tag
	}
	if v := strings.TrimSpace(getenv("CONTAINER_VERSION")); v != "" {
		return shortCommit(v)
	}

	info, ok := debug.ReadBuildInfo()
	if !ok {
		return "dev"
	}

	return vcsVersion(info.Settings)
}

// shortCommit abbreviates a full commit hash and leaves anything else alone.
func shortCommit(v string) string {
	if len(v) == 40 && strings.Trim(v, "0123456789abcdef") == "" {
		return v[:7]
	}

	return v
}

func vcsVersion(settings []debug.BuildSetting) string {
	var revision string
	var modified bool
	for _, s := range settings {
		switch s.Key {
		case "vcs.revision":
			revision = s.Value
		case "vcs.modified":
			modified = s.Value == "true"
		}
	}

	if revision == "" {
		return "dev"
	}
	revision = shortCommit(revision)
	if modified {
		revision += "-dirty"
	}

	return revision
}
