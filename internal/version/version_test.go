package version

import "testing"

// §2: a module version from the build information is the version only
// when it is a release version; a pseudo-version, a local build and a
// version with build metadata are not.
func TestFromModule(t *testing.T) {
	for v, want := range map[string]string{
		"v1.0.0-rc1":                           "1.0.0-rc1",
		"v1.0.0":                               "1.0.0",
		"v1.2.3-rc.2":                          "1.2.3-rc.2",
		"(devel)":                              "",
		"":                                     "",
		"v0.0.0-20261230120000-abcdef123456":   "",
		"v1.0.1-0.20261230120000-abcdef123456": "",
		"v1.0.0-rc1.0.20261230120000-abcdef123456": "",
		"v1.0.0-rc1+dirty":                         "",
		"v0.0.0-20261230120000-abcdef123456+dirty": "",
		"1.0.0": "",
	} {
		if got := fromModule(v); got != want {
			t.Errorf("fromModule(%q) = %q, want %q", v, got, want)
		}
	}
}
