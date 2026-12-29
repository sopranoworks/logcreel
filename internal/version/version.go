// Package version is LogCreel's version, built into the binary (§2).
package version

import (
	"regexp"
	"runtime/debug"
	"strings"
)

// Devel is the version of a build that was given none.
const Devel = "devel"

// value is set by the packaging script (§14.5):
//
//	go build -ldflags "-X github.com/sopranoworks/logcreel/internal/version.value=1.0.0-rc1"
var value string

// release is a semantic version as Go writes a module's: v1.0.0,
// v1.0.0-rc1. Build metadata (+dirty, +incompatible) is not one.
var release = regexp.MustCompile(`^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(-[0-9A-Za-z.-]+)?$`)

// pseudo is the tail of a pseudo-version (v0.0.0-20261230120000-abcdef123456):
// a commit, not a release.
var pseudo = regexp.MustCompile(`(^|[-.])[0-9]{14}-[0-9a-f]{12}$`)

// String is the version: the one set at build time, else the module's
// version from the build information when it is a release version (a
// `go install …@v1.0.0-rc1`), else "devel". It has no leading v.
func String() string {
	if value != "" {
		return value
	}
	if bi, ok := debug.ReadBuildInfo(); ok {
		if v := fromModule(bi.Main.Version); v != "" {
			return v
		}
	}
	return Devel
}

// fromModule returns a module version without its v when it is a release
// version, else "".
func fromModule(v string) string {
	if !release.MatchString(v) || pseudo.MatchString(v) {
		return ""
	}
	return strings.TrimPrefix(v, "v")
}

// IsRelease reports whether v is a release version, that is not "devel".
func IsRelease(v string) bool { return v != Devel }
