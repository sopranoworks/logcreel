package main

import (
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/sopranoworks/logcreel/internal/version"
	"github.com/sopranoworks/skilldist"
)

// DefaultSkillsRepo is the default source of LogCreel's skill set: its
// own repository, whose skills/ directory holds it (§13.1), offered for
// use from 1.0.0-rc1. --repo with a local repository's path is for
// development.
const DefaultSkillsRepo = "https://github.com/sopranoworks/logcreel.git"

// skillSignature is the distributor identity in each skill's
// .skill-meta.yaml: what install, upgrade and prune recognise as
// LogCreel's own.
const skillSignature = "logcreel"

const skillSubcommands = "update, install, list, outdated, upgrade, make-current, prune"

// runSkill is `logcreel skill …` (§13.1): it distributes the skill set
// to an agent runtime through skilldist, as `shoka-cli skill` does. It
// uses git and the file system only and never starts the daemon.
func runSkill(args []string, stdout, stderr io.Writer) int {
	if err := cmdSkill(args, stdout, stderr); err != nil {
		fmt.Fprintln(stderr, "logcreel: "+err.Error())
		return 1
	}
	return 0
}

func cmdSkill(args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 {
		return fmt.Errorf("skill: a subcommand is required (%s)", skillSubcommands)
	}
	c := skillCmd{stdout: stdout, stderr: stderr}
	switch args[0] {
	case "update":
		return c.update(args[1:])
	case "install":
		return c.install(args[1:])
	case "list":
		return c.list(args[1:])
	case "outdated":
		return c.outdated(args[1:])
	case "upgrade":
		return c.upgrade(args[1:])
	case "make-current":
		return c.makeCurrent(args[1:])
	case "prune":
		return c.prune(args[1:])
	default:
		return fmt.Errorf("unknown skill subcommand %q (expected: %s)", args[0], skillSubcommands)
	}
}

type skillCmd struct {
	stdout, stderr io.Writer
}

// target is the flags that say where skills are installed and which
// source's cached set is meant.
type target struct {
	runtime *string
	global  *bool
	repo    *string
}

func (c skillCmd) flags(name string) *flag.FlagSet {
	fs := flag.NewFlagSet("skill "+name, flag.ContinueOnError)
	fs.SetOutput(c.stderr)
	return fs
}

func targetFlags(fs *flag.FlagSet, globalUsage, repoUsage string) target {
	return target{
		runtime: fs.String("runtime", "claude", "target agent runtime: claude | gemini"),
		global:  fs.Bool("global", false, globalUsage),
		repo:    fs.String("repo", "", repoUsage),
	}
}

func (t target) config() (skilldist.Config, error) {
	return skilldistConfig(*t.runtime, *t.global, *t.repo)
}

// refUsage describes --ref for update and make-current.
const refUsage = "branch or tag to sync (default: with the default source and a release build, the tag v<version> of this binary; with --repo, or for a devel build, the source's default branch)"

// skillRef is the ref update and make-current sync (§13.1): --ref when
// given; else, with the default source and a release version, the tag
// v<version>, so that the skill installed is the one written for this
// binary's tools; else "", the source's default branch.
func skillRef(repo, ref, ver string) string {
	if ref != "" {
		return ref
	}
	if strings.TrimSpace(repo) == "" && version.IsRelease(ver) {
		return "v" + ver
	}
	return ""
}

// skilldistConfig is the whole of what is LogCreel's own in the
// distribution: the source, the cache name, the convention path and the
// signature.
func skilldistConfig(runtime string, global bool, repo string) (skilldist.Config, error) {
	conv, err := skillsConventionDir(runtime, global)
	if err != nil {
		return skilldist.Config{}, err
	}
	if strings.TrimSpace(repo) == "" {
		repo = DefaultSkillsRepo
	}
	return skilldist.Config{
		Source:         repo,
		AppName:        "logcreel",
		ConventionPath: conv,
		Signature:      skillSignature,
		SkillsSubdir:   "skills",
		SkillMarker:    "SKILL.md",
	}, nil
}

// skillsConventionDir is where a runtime keeps its skills:
//
//	claude -> .claude/skills   (~/.claude/skills with --global)
//	gemini -> .gemini/skills   (~/.gemini/skills with --global)
//
// Without --global it is relative to the current working directory.
func skillsConventionDir(runtime string, global bool) (string, error) {
	var name string
	switch runtime {
	case "claude":
		name = ".claude"
	case "gemini":
		name = ".gemini"
	default:
		return "", fmt.Errorf("unknown runtime %q (expected: claude, gemini)", runtime)
	}
	if global {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("resolve home dir for --global: %w", err)
		}
		return filepath.Join(home, name, "skills"), nil
	}
	return filepath.Join(name, "skills"), nil
}

// update fetches the skills/ directory of the source into the local
// cache. It is the one subcommand that needs the network.
func (c skillCmd) update(args []string) error {
	fs := c.flags("update")
	repo := fs.String("repo", "", "skills repository (URL or local path) to sync from (default: the project repo "+DefaultSkillsRepo+")")
	ref := fs.String("ref", "", refUsage)
	if err := fs.Parse(args); err != nil {
		return err
	}
	cfg, err := skilldistConfig("claude", false, *repo) // update needs no convention directory
	if err != nil {
		return err
	}
	cacheDir, err := cfg.CacheDir()
	if err != nil {
		return err
	}
	fmt.Fprintf(c.stdout, "syncing skills from %s\n", cfg.Source)
	res, err := cfg.Sync(skillRef(*repo, *ref, version.String()))
	if err != nil {
		return err
	}
	fmt.Fprintf(c.stdout, "synced skills cache at %s\n", cacheDir)
	c.reportSync("added", res.Added)
	c.reportSync("updated", res.Updated)
	c.reportSync("removed", res.Removed)
	if len(res.Added) == 0 && len(res.Updated) == 0 && len(res.Removed) == 0 {
		fmt.Fprintf(c.stdout, "  up to date (%d skill(s) cached)\n", len(res.Unchanged))
	}
	return nil
}

func (c skillCmd) reportSync(label string, names []string) {
	for _, n := range names {
		fmt.Fprintf(c.stdout, "  %s: %s\n", label, n)
	}
}

// install copies cached skills into the runtime's convention directory:
// the whole set when no name is given, else the named ones. Offline.
func (c skillCmd) install(args []string) error {
	fs := c.flags("install")
	t := targetFlags(fs, "install at the user level instead of the current working directory",
		"which source's cached set to install (default: the project repo)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	cfg, err := t.config()
	if err != nil {
		return err
	}
	var installed []string
	if names := fs.Args(); len(names) == 0 {
		installed, err = cfg.InstallSet()
	} else {
		installed, err = cfg.Install(names...)
	}
	if err != nil {
		return err
	}
	for _, n := range installed {
		fmt.Fprintf(c.stdout, "installed %s -> %s/%s\n", n, cfg.ConventionPath, n)
	}
	return nil
}

// list shows the cached set and whether each skill is installed.
func (c skillCmd) list(args []string) error {
	fs := c.flags("list")
	t := targetFlags(fs, "inspect the user-level install location instead of the current working directory",
		"which source's cached set to list (default: the project repo)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	cfg, err := t.config()
	if err != nil {
		return err
	}
	cacheDir, err := cfg.CacheDir()
	if err != nil {
		return err
	}
	cached, err := cfg.ListCache()
	if err != nil {
		return err
	}
	if len(cached) == 0 {
		fmt.Fprintf(c.stdout, "no skills in the cache (%s); run `logcreel skill update` first\n", cacheDir)
		return nil
	}
	installed, err := cfg.ListInstalled()
	if err != nil {
		return err
	}
	isInstalled := make(map[string]bool, len(installed))
	for _, n := range installed {
		isInstalled[n] = true
	}
	fmt.Fprintf(c.stdout, "skills in the cache (%s):\n", cacheDir)
	for _, name := range cached {
		status := "not installed"
		if isInstalled[name] {
			status = "installed"
		}
		fmt.Fprintf(c.stdout, "  %-32s %s\n", name, status)
	}
	fmt.Fprintln(c.stdout, "install the whole set with `logcreel skill install` (no name)")
	return nil
}

// outdated shows the installed skills whose content differs from the
// cache. It changes nothing.
func (c skillCmd) outdated(args []string) error {
	fs := c.flags("outdated")
	t := targetFlags(fs, "inspect the user-level install location instead of the current working directory",
		"which source's cache to compare against (default: the project repo)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	cfg, err := t.config()
	if err != nil {
		return err
	}
	drift, err := cfg.Outdated()
	if err != nil {
		return err
	}
	if len(drift) == 0 {
		fmt.Fprintln(c.stdout, "all installed skills are up to date with the cache")
		return nil
	}
	fmt.Fprintln(c.stdout, "outdated skills (installed content differs from the cache):")
	for _, d := range drift {
		fmt.Fprintf(c.stdout, "  %s\n", d)
	}
	fmt.Fprintln(c.stdout, "run `logcreel skill upgrade` to update them")
	return nil
}

// upgrade copies again, from the cache, every installed skill whose
// cached content differs. Offline.
func (c skillCmd) upgrade(args []string) error {
	fs := c.flags("upgrade")
	t := targetFlags(fs, "upgrade the user-level install location instead of the current working directory",
		"which source's cache to upgrade from (default: the project repo)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	cfg, err := t.config()
	if err != nil {
		return err
	}
	upgraded, err := cfg.Upgrade()
	if err != nil {
		return err
	}
	if len(upgraded) == 0 {
		fmt.Fprintln(c.stdout, "nothing to upgrade; all installed skills match the cache")
		return nil
	}
	for _, n := range upgraded {
		fmt.Fprintf(c.stdout, "upgraded %s -> %s/%s\n", n, cfg.ConventionPath, n)
	}
	return nil
}

// makeCurrent does update, upgrade and prune in one step.
func (c skillCmd) makeCurrent(args []string) error {
	fs := c.flags("make-current")
	t := targetFlags(fs, "operate on the user-level install location instead of the current working directory",
		"skills repository to refresh from (default: the project repo)")
	ref := fs.String("ref", "", refUsage)
	force := fs.Bool("force", false, "refresh even if the cached commit already matches the remote")
	if err := fs.Parse(args); err != nil {
		return err
	}
	cfg, err := t.config()
	if err != nil {
		return err
	}
	fmt.Fprintf(c.stdout, "making skills current from %s\n", cfg.Source)
	rep, err := cfg.MakeCurrent(skillRef(*t.repo, *ref, version.String()), *force)
	if err != nil {
		return err
	}
	if rep.Synced {
		c.reportSync("added", rep.Sync.Added)
		c.reportSync("updated", rep.Sync.Updated)
		c.reportSync("removed", rep.Sync.Removed)
	} else {
		fmt.Fprintln(c.stdout, "  cache already current with the source")
	}
	for _, n := range rep.Upgraded {
		fmt.Fprintf(c.stdout, "  upgraded: %s\n", n)
	}
	for _, n := range rep.Pruned {
		fmt.Fprintf(c.stdout, "  pruned: %s\n", n)
	}
	if len(rep.Upgraded) == 0 && len(rep.Pruned) == 0 {
		fmt.Fprintln(c.stdout, "  installed skills already current")
	}
	return nil
}

// prune removes the installed skills that are no longer in the cached
// set and carry LogCreel's signature; it never touches another skill.
func (c skillCmd) prune(args []string) error {
	fs := c.flags("prune")
	t := targetFlags(fs, "operate on the user-level install location instead of the current working directory",
		"which source's set defines what is current (default: the project repo)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	cfg, err := t.config()
	if err != nil {
		return err
	}
	pruned, err := cfg.Prune()
	if err != nil {
		return err
	}
	if len(pruned) == 0 {
		fmt.Fprintln(c.stdout, "nothing to prune; no managed skills were removed upstream")
		return nil
	}
	for _, n := range pruned {
		fmt.Fprintf(c.stdout, "pruned %s\n", n)
	}
	return nil
}
