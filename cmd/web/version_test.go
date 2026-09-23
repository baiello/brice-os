package main

import (
	"runtime/debug"
	"testing"
)

func TestAppVersionPrefersTheReleaseTag(t *testing.T) {
	env := map[string]string{"APP_VERSION": " v0.0.7 ", "CONTAINER_VERSION": "0123456789abcdef0123456789abcdef01234567"}
	if got := appVersion(func(k string) string { return env[k] }); got != "v0.0.7" {
		t.Errorf("appVersion = %q, want v0.0.7", got)
	}

	delete(env, "APP_VERSION")
	if got := appVersion(func(k string) string { return env[k] }); got != "0123456" {
		t.Errorf("appVersion without a tag = %q, want the short commit 0123456", got)
	}
}

func TestVCSVersion(t *testing.T) {
	const sha = "abcdef0123456789abcdef0123456789abcdef01"
	for _, tc := range []struct {
		settings []debug.BuildSetting
		want     string
	}{
		{nil, "dev"},
		{[]debug.BuildSetting{{Key: "vcs.revision", Value: sha}}, "abcdef0"},
		{[]debug.BuildSetting{{Key: "vcs.revision", Value: sha}, {Key: "vcs.modified", Value: "true"}}, "abcdef0-dirty"},
	} {
		if got := vcsVersion(tc.settings); got != tc.want {
			t.Errorf("vcsVersion(%v) = %q, want %q", tc.settings, got, tc.want)
		}
	}
}
