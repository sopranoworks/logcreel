package main

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sopranoworks/skilldist"
	"github.com/sopranoworks/skilldist/skillmeta"
)

// skillEnv is the built logcreel binary, a temporary git repository
// that is the --repo, and a temporary target directory the commands run
// in. The cache and the user-level directories are inside the test's
// temporary directory: HOME and XDG_CACHE_HOME point there for the
// length of the test.
type skillEnv struct {
	t      *testing.T
	bin    string
	root   string // the test's temporary directory
	home   string
	source string // the git repository given as --repo
	target string // the working directory of the commands
}

func newSkillEnv(t *testing.T) *skillEnv {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	e := &skillEnv{t: t, root: root,
		bin:    filepath.Join(root, "bin", "logcreel"),
		home:   filepath.Join(root, "home"),
		source: filepath.Join(root, "source"),
		target: filepath.Join(root, "target"),
	}
	// Built before HOME is moved, with the caches go already uses.
	if out, err := exec.Command("go", "build", "-o", e.bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}
	for _, dir := range []string{e.home, e.target, filepath.Join(e.source, "skills", "logcreel")} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("HOME", e.home)
	t.Setenv("XDG_CACHE_HOME", filepath.Join(root, "cache"))

	// The source: a copy of this repository's skills/logcreel as its
	// skills/.
	for _, name := range []string{"SKILL.md", skillmeta.FileYAML} {
		data, err := os.ReadFile(filepath.Join("skills", "logcreel", name))
		if err != nil {
			t.Fatal(err)
		}
		e.write(filepath.Join(e.source, "skills", "logcreel", name), data)
	}
	e.git("init", "-q")
	e.commit("the skill set")
	return e
}

func (e *skillEnv) write(path string, data []byte) {
	e.t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		e.t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		e.t.Fatal(err)
	}
}

func (e *skillEnv) read(path string) []byte {
	e.t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		e.t.Fatal(err)
	}
	return data
}

// git runs git in the source repository.
func (e *skillEnv) git(args ...string) {
	e.t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = e.source
	if out, err := cmd.CombinedOutput(); err != nil {
		e.t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
}

// commit commits everything in the source repository. The identity is
// given on the command, not in any configuration.
func (e *skillEnv) commit(message string) {
	e.t.Helper()
	e.git("add", "--all")
	e.git("-c", "user.name=LogCreel Test", "-c", "user.email=test@logcreel.invalid", "commit", "-q", "-m", message)
}

// change rewrites the source's skill with one more line, stamps its
// .skill-meta.yaml again as skill-meta does, and commits.
func (e *skillEnv) change(line string) {
	e.t.Helper()
	dir := filepath.Join(e.source, "skills", "logcreel")
	e.write(filepath.Join(dir, "SKILL.md"), append(e.read(filepath.Join(dir, "SKILL.md")), []byte("\n"+line+"\n")...))
	m, err := skillmeta.Build(dir, skillSignature, skillmeta.Source{})
	if err != nil {
		e.t.Fatal(err)
	}
	if err := skillmeta.Write(dir, m); err != nil {
		e.t.Fatal(err)
	}
	e.commit(line)
}

// run runs `logcreel skill <args>` in the target directory and returns
// its standard output; it must exit with 0 and write nothing on
// standard error.
func (e *skillEnv) run(args ...string) string {
	e.t.Helper()
	stdout, stderr, code := e.exec(args...)
	if code != 0 || stderr != "" {
		e.t.Fatalf("logcreel skill %s: exit code %d\nstdout: %s\nstderr: %s", strings.Join(args, " "), code, stdout, stderr)
	}
	e.t.Logf("$ logcreel skill %s\n%s", strings.Join(args, " "), stdout)
	return stdout
}

func (e *skillEnv) exec(args ...string) (stdout, stderr string, code int) {
	e.t.Helper()
	cmd := exec.Command(e.bin, append([]string{"skill"}, args...)...)
	cmd.Dir = e.target
	var out, errOut bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errOut
	err := cmd.Run()
	var exit *exec.ExitError
	switch {
	case err == nil:
	case errors.As(err, &exit):
		code = exit.ExitCode()
	default:
		e.t.Fatal(err)
	}
	return out.String(), errOut.String(), code
}

func (e *skillEnv) want(got string, parts ...string) {
	e.t.Helper()
	for _, p := range parts {
		if !strings.Contains(got, p) {
			e.t.Errorf("output lacks %q:\n%s", p, got)
		}
	}
}

// installedEqualsSource checks the skill installed under conv: its
// SKILL.md is the source's, byte for byte, it holds nothing but the
// source's files, and its .skill-meta.yaml verifies (LogCreel's
// signature, and the file hashes it records are those on disk).
func (e *skillEnv) installedEqualsSource(conv string) {
	e.t.Helper()
	dir := filepath.Join(conv, "logcreel")
	src := filepath.Join(e.source, "skills", "logcreel")
	if !bytes.Equal(e.read(filepath.Join(dir, "SKILL.md")), e.read(filepath.Join(src, "SKILL.md"))) {
		e.t.Errorf("%s/SKILL.md differs from the source's", dir)
	}
	if got, want := names(e.t, dir), names(e.t, src); got != want {
		e.t.Errorf("%s holds %q, the source %q", dir, got, want)
	}
	// Its .skill-meta.yaml is the source's with the commit it was
	// fetched at added: same signature, same file hashes.
	installed, err := skillmeta.Read(dir)
	if err != nil {
		e.t.Fatal(err)
	}
	source, err := skillmeta.Read(src)
	if err != nil {
		e.t.Fatal(err)
	}
	if installed.Signature != source.Signature || installed.Files["SKILL.md"] != source.Files["SKILL.md"] || len(installed.Files) != len(source.Files) {
		e.t.Errorf("%s: .skill-meta.yaml %+v, the source's %+v", dir, installed, source)
	}
	if installed.Source.Commit == "" {
		e.t.Errorf("%s: .skill-meta.yaml records no commit", dir)
	}
	v, err := skilldist.Config{ConventionPath: conv, Signature: skillSignature, SkillMarker: "SKILL.md"}.Verify("logcreel")
	if err != nil {
		e.t.Fatal(err)
	}
	if want := (skilldist.VerifyResult{Installed: true, HasMeta: true, Owned: true, Intact: true}); v != want {
		e.t.Errorf("%s: verify = %+v, want %+v", dir, v, want)
	}
}

func names(t *testing.T, dir string) string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, entry := range entries {
		out = append(out, entry.Name())
	}
	return strings.Join(out, " ")
}

func (e *skillEnv) absent(path string) {
	e.t.Helper()
	if _, err := os.Stat(path); !errors.Is(err, fs.ErrNotExist) {
		e.t.Errorf("%s exists: %v", path, err)
	}
}

// §13.1, end to end with the built binary: update, install, list,
// outdated, upgrade, make-current and prune against a git repository
// that holds the skill set.
func TestSkillCommands(t *testing.T) {
	e := newSkillEnv(t)
	conv := filepath.Join(e.target, ".claude", "skills")

	// Before the first update the cache is empty.
	e.want(e.run("list", "--repo", e.source), "no skills in the cache (", "run `logcreel skill update` first")
	if _, stderr, code := e.exec("install", "--repo", e.source); code != 1 || !strings.HasPrefix(stderr, "logcreel: ") {
		t.Errorf("install from an empty cache: exit code %d, stderr %q", code, stderr)
	}
	e.absent(filepath.Join(e.target, ".claude"))

	// update: the cache is inside the test's temporary directory.
	out := e.run("update", "--repo", e.source)
	e.want(out, "syncing skills from "+e.source+"\n", "synced skills cache at "+e.root+string(filepath.Separator), "  added: logcreel\n")
	e.want(e.run("update", "--repo", e.source), "  up to date (1 skill(s) cached)\n")
	e.want(e.run("list", "--repo", e.source), "skills in the cache (", "  logcreel                         not installed\n",
		"install the whole set with `logcreel skill install` (no name)\n")

	// install, with no name: the whole set.
	if out := e.run("install", "--repo", e.source); out != "installed logcreel -> .claude/skills/logcreel\n" {
		t.Errorf("install: %q", out)
	}
	e.installedEqualsSource(conv)
	e.want(e.run("list", "--repo", e.source), "  logcreel                         installed\n")
	if out := e.run("outdated", "--repo", e.source); out != "all installed skills are up to date with the cache\n" {
		t.Errorf("outdated: %q", out)
	}
	if out := e.run("upgrade", "--repo", e.source); out != "nothing to upgrade; all installed skills match the cache\n" {
		t.Errorf("upgrade: %q", out)
	}
	if out := e.run("prune", "--repo", e.source); out != "nothing to prune; no managed skills were removed upstream\n" {
		t.Errorf("prune: %q", out)
	}

	// A change to the source: update, outdated (one), upgrade.
	e.change("One more line.")
	e.want(e.run("update", "--repo", e.source), "  updated: logcreel\n")
	if out := e.run("outdated", "--repo", e.source); out != "outdated skills (installed content differs from the cache):\n  logcreel\nrun `logcreel skill upgrade` to update them\n" {
		t.Errorf("outdated: %q", out)
	}
	if bytes.Equal(e.read(filepath.Join(conv, "logcreel", "SKILL.md")), e.read(filepath.Join(e.source, "skills", "logcreel", "SKILL.md"))) {
		t.Error("the installed skill changed before upgrade")
	}
	if out := e.run("upgrade", "--repo", e.source); out != "upgraded logcreel -> .claude/skills/logcreel\n" {
		t.Errorf("upgrade: %q", out)
	}
	e.installedEqualsSource(conv)
	if out := e.run("outdated", "--repo", e.source); out != "all installed skills are up to date with the cache\n" {
		t.Errorf("outdated after upgrade: %q", out)
	}

	// make-current: update and upgrade in one step.
	e.change("And another.")
	if out := e.run("make-current", "--repo", e.source); out != "making skills current from "+e.source+"\n  updated: logcreel\n  upgraded: logcreel\n" {
		t.Errorf("make-current: %q", out)
	}
	e.installedEqualsSource(conv)
	if out := e.run("make-current", "--repo", e.source); out != "making skills current from "+e.source+"\n  cache already current with the source\n  installed skills already current\n" {
		t.Errorf("make-current again: %q", out)
	}
	e.want(e.run("make-current", "--repo", e.source, "--force"), "  installed skills already current\n")

	// A skill LogCreel did not distribute is never pruned.
	own := filepath.Join(conv, "my-own", "SKILL.md")
	e.write(own, []byte("---\nname: my-own\n---\n"))

	// The skill is removed from the source. The source keeps a skills/
	// directory (update refuses a source without one), holding another
	// skill.
	e.git("rm", "-r", "-q", "skills/logcreel")
	e.write(filepath.Join(e.source, "skills", "another", "SKILL.md"), []byte("---\nname: another\n---\n"))
	e.commit("replace the skill")
	e.want(e.run("update", "--repo", e.source), "  added: another\n", "  removed: logcreel\n")
	if out := e.run("prune", "--repo", e.source); out != "pruned logcreel\n" {
		t.Errorf("prune: %q", out)
	}
	e.absent(filepath.Join(conv, "logcreel"))
	if _, err := os.Stat(own); err != nil {
		t.Errorf("a skill of the user's own was pruned: %v", err)
	}

	// Nothing was written outside the test's directory by way of HOME.
	if got := names(t, e.home); got != "" && got != "Library" {
		t.Errorf("the home directory holds %q", got)
	}
}

// §13.1: install takes names; --runtime and --global say where the
// files go.
func TestSkillInstallPlaces(t *testing.T) {
	e := newSkillEnv(t)
	e.run("update", "--repo", e.source)

	if out := e.run("install", "--repo", e.source, "logcreel"); out != "installed logcreel -> .claude/skills/logcreel\n" {
		t.Errorf("install logcreel: %q", out)
	}
	e.installedEqualsSource(filepath.Join(e.target, ".claude", "skills"))
	e.absent(filepath.Join(e.target, ".gemini"))
	e.absent(filepath.Join(e.home, ".claude"))

	if out := e.run("install", "--repo", e.source, "--runtime", "gemini"); out != "installed logcreel -> .gemini/skills/logcreel\n" {
		t.Errorf("install --runtime gemini: %q", out)
	}
	e.installedEqualsSource(filepath.Join(e.target, ".gemini", "skills"))
	e.absent(filepath.Join(e.home, ".gemini"))

	global := filepath.Join(e.home, ".claude", "skills")
	if out := e.run("install", "--repo", e.source, "--global"); out != "installed logcreel -> "+global+"/logcreel\n" {
		t.Errorf("install --global: %q", out)
	}
	e.installedEqualsSource(global)

	global = filepath.Join(e.home, ".gemini", "skills")
	if out := e.run("install", "--repo", e.source, "--global", "--runtime", "gemini"); out != "installed logcreel -> "+global+"/logcreel\n" {
		t.Errorf("install --global --runtime gemini: %q", out)
	}
	e.installedEqualsSource(global)
	e.want(e.run("list", "--repo", e.source, "--global", "--runtime", "gemini"), "  logcreel                         installed\n")

	// A name that is not in the cache is an error.
	if stdout, stderr, code := e.exec("install", "--repo", e.source, "no-such-skill"); code != 1 || stdout != "" || !strings.HasPrefix(stderr, "logcreel: ") || !strings.Contains(stderr, "no-such-skill") {
		t.Errorf("install no-such-skill: exit code %d, stdout %q, stderr %q", code, stdout, stderr)
	}
}

// §13.1: what is not a skill subcommand, a runtime or a flag is an
// error on standard error with exit code 1, as in shoka-cli.
func TestSkillCommandErrors(t *testing.T) {
	e := newSkillEnv(t)
	for _, c := range []struct {
		args []string
		want string
	}{
		{nil, "logcreel: skill: a subcommand is required (update, install, list, outdated, upgrade, make-current, prune)\n"},
		{[]string{"remove"}, "logcreel: unknown skill subcommand \"remove\" (expected: update, install, list, outdated, upgrade, make-current, prune)\n"},
		{[]string{"install", "--runtime", "cursor"}, "logcreel: unknown runtime \"cursor\" (expected: claude, gemini)\n"},
		{[]string{"list", "--no-such-flag"}, "logcreel: flag provided but not defined: -no-such-flag\n"},
	} {
		stdout, stderr, code := e.exec(c.args...)
		if code != 1 || stdout != "" || !strings.HasSuffix(stderr, c.want) {
			t.Errorf("logcreel skill %v: exit code %d, stdout %q, stderr %q, want %q", c.args, code, stdout, stderr, c.want)
		}
	}
	e.absent(filepath.Join(e.target, ".claude"))
}
