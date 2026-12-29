package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// §13.1: the ref update and make-current sync without --ref is the tag
// v<version> only with the default source and a release version; with
// --repo, or a devel build, the source's default branch (""). --ref
// always wins.
func TestSkillRef(t *testing.T) {
	for _, c := range []struct {
		repo, ref, version, want string
	}{
		{"", "", "1.0.0-rc1", "v1.0.0-rc1"},
		{"", "", "devel", ""},
		{"", "main", "1.0.0-rc1", "main"},
		{"", "main", "devel", "main"},
		{"/src/logcreel", "", "1.0.0-rc1", ""},
		{"/src/logcreel", "", "devel", ""},
		{"/src/logcreel", "main", "1.0.0-rc1", "main"},
		{"/src/logcreel", "main", "devel", "main"},
		{"  ", "", "1.0.0-rc1", "v1.0.0-rc1"},
	} {
		if got := skillRef(c.repo, c.ref, c.version); got != c.want {
			t.Errorf("skillRef(repo %q, ref %q, version %q) = %q, want %q", c.repo, c.ref, c.version, got, c.want)
		}
	}
}

// §13.1, with the built binary: a binary of version 1.0.0-rc1 given
// --repo syncs the source's default branch, also when the source has a
// tag v1.0.0-rc1 at another commit. The tag is only for the default
// source.
func TestSkillRepoSyncsTheDefaultBranchWhateverTheVersion(t *testing.T) {
	e := newSkillEnv(t)
	e.bin = buildBinary(t, filepath.Join(e.root, "bin-rc"), "1.0.0-rc1")
	if out, _, _ := runBinary(t, e.bin, "version"); out != "1.0.0-rc1\n" {
		t.Fatalf("version = %q", out)
	}
	e.git("tag", "v1.0.0-rc1")
	e.change("Only on the default branch, after the tag.")

	e.run("update", "--repo", e.source)
	e.run("install", "--repo", e.source)
	installed := e.read(filepath.Join(e.target, ".claude", "skills", "logcreel", "SKILL.md"))
	if !strings.Contains(string(installed), "Only on the default branch, after the tag.") {
		t.Errorf("the skill installed is not the default branch's:\n%s", installed)
	}
	e.installedEqualsSource(filepath.Join(e.target, ".claude", "skills"))

	// make-current likewise.
	e.change("A second line on the default branch.")
	e.want(e.run("make-current", "--repo", e.source), "  updated: logcreel\n", "  upgraded: logcreel\n")
	e.installedEqualsSource(filepath.Join(e.target, ".claude", "skills"))

	// --ref still wins: the tag's skill.
	e.run("update", "--repo", e.source, "--ref", "v1.0.0-rc1")
	e.run("upgrade", "--repo", e.source)
	installed = e.read(filepath.Join(e.target, ".claude", "skills", "logcreel", "SKILL.md"))
	if strings.Contains(string(installed), "Only on the default branch") {
		t.Errorf("--ref v1.0.0-rc1 installed the default branch's skill:\n%s", installed)
	}
	if want, err := os.ReadFile(filepath.Join("skills", "logcreel", "SKILL.md")); err != nil || string(installed) != string(want) {
		t.Errorf("--ref v1.0.0-rc1 did not install the tagged skill (%v)", err)
	}
}
