package usagelog

import (
	"errors"
	"testing"
)

// §11: ~ is the user's home directory. The expansion is tested here
// with a home directory given, so HOME is left as it is.
func TestExpand(t *testing.T) {
	home := func() (string, error) { return "/home/me", nil }
	for path, want := range map[string]string{
		"~/.local/state/logcreel/usage.jsonl": "/home/me/.local/state/logcreel/usage.jsonl",
		"~":                                   "/home/me",
		"~/usage.jsonl":                       "/home/me/usage.jsonl",
		"/var/log/usage.jsonl":                "/var/log/usage.jsonl",
		"relative/usage.jsonl":                "relative/usage.jsonl",
		"~other/usage.jsonl":                  "~other/usage.jsonl",
		"/var/~/usage.jsonl":                  "/var/~/usage.jsonl",
		"":                                    "",
	} {
		if got, err := Expand(path, home); err != nil || got != want {
			t.Errorf("Expand(%q) = %q, %v; want %q", path, got, err, want)
		}
	}

	lost := func() (string, error) { return "", errors.New("no home") }
	if _, err := Expand("~/usage.jsonl", lost); err == nil {
		t.Error("Expand with no home directory succeeded")
	}
	if got, err := Expand("/var/log/usage.jsonl", lost); err != nil || got != "/var/log/usage.jsonl" {
		t.Errorf("a path without ~ needs no home directory: %q, %v", got, err)
	}
}
