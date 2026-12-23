package store

import (
	"strings"
	"testing"
	"time"

	"github.com/sopranoworks/logcreel/internal/config"
)

// setTrap sets a trap on a pattern, as set_log_trap does without run_id,
// and returns its id and its run ("" while it waits for the next run).
func setTrap(t *testing.T, s *Store, project, pattern string) (id, on string) {
	t.Helper()
	info, err := s.SetTrap(Sel{Project: project}, TrapSpec{
		Pattern: pattern,
		Match:   func(e *Entry) bool { return strings.Contains(e.Text(), pattern) },
	})
	if err != nil {
		t.Fatalf("SetTrap(%s, %q): %v", project, pattern, err)
	}
	return info.ID, info.On
}

// runIDs lists the ids of the runs a project holds, in start order.
func runIDs(t *testing.T, s *Store, project string) string {
	t.Helper()
	groups, err := s.ListRuns(project)
	if err != nil || len(groups) != 1 {
		t.Fatalf("ListRuns(%s): %+v, %v", project, groups, err)
	}
	var ids []string
	for _, r := range groups[0] {
		ids = append(ids, r.ID)
	}
	return strings.Join(ids, " ")
}

// trapIDs lists the ids of the traps check_log_traps shows for a project
// (runID "" for the latest run and those waiting for the next).
func trapIDs(t *testing.T, s *Store, project, runID string) string {
	t.Helper()
	_, traps, err := s.Traps(project, runID, nil)
	if err != nil {
		t.Fatalf("Traps(%s, %q): %v", project, runID, err)
	}
	var ids []string
	for _, tr := range traps {
		ids = append(ids, tr.ID)
	}
	return strings.Join(ids, " ")
}

// §4.1, §5.2, §8.6: a release takes a project's runs, traps and entries
// but not its last run number and last trap number. A project with runs
// r1, r2 and traps t1, t2, released and created again by logs for the
// same name, has r3 as its first run and t3 as its next trap. Another
// project's numbering is not touched, and a name never held starts at
// r1 and t1.
func TestRunAndTrapNumbersContinueAcrossARelease(t *testing.T) {
	s, c := newTest(func(cfg *config.Config) {
		cfg.Storage.GeneralTTL = config.Duration(time.Hour)
		cfg.Storage.EmptyProjectRelease = config.Duration(30 * time.Minute)
	})
	s.freeOSMemory = func() {}

	shop := s.OpenConn("shop")
	shop.Receive([]byte(line("shop", "n", "INFO", "first start")))
	if id, on := setTrap(t, s, "shop", "ready 1"); id != "t1" || on != "r1" {
		t.Fatalf("first trap = %s on %q, want t1 on r1", id, on)
	}
	if r, err := s.StartNewRun("shop", ""); err != nil || r.ID != "r2" {
		t.Fatalf("StartNewRun = %+v, %v, want r2", r, err)
	}
	shop.Receive([]byte(line("shop", "n", "INFO", "second start")))
	if id, on := setTrap(t, s, "shop", "ready 2"); id != "t2" || on != "r2" {
		t.Fatalf("second trap = %s on %q, want t2 on r2", id, on)
	}
	if got := runIDs(t, s, "shop"); got != "r1 r2" {
		t.Fatalf("runs of shop = %q, want r1 r2", got)
	}

	other := s.OpenConn("other")
	other.Receive([]byte(line("other", "n", "INFO", "hello")))
	if id, on := setTrap(t, s, "other", "ready"); id != "t1" || on != "r1" {
		t.Fatalf("trap of other = %s on %q, want t1 on r1", id, on)
	}

	// shop's entries expire and it stays empty for the delay; other
	// receives in between and is kept.
	c.advance(time.Hour)
	other.Receive([]byte(line("other", "n", "INFO", "still here")))
	s.Sweep()
	c.advance(30 * time.Minute)
	s.Sweep()
	if got := s.Projects(); len(got) != 1 || got[0] != "other" {
		t.Fatalf("projects after the release = %v, want other alone", got)
	}

	// Logs for the same name create it again: its first run is r3, and
	// the runs and traps it had are gone.
	shop.Receive([]byte(line("shop", "n", "INFO", "back")))
	if got := runIDs(t, s, "shop"); got != "r3" {
		t.Errorf("runs of shop after re-creation = %q, want r3 alone", got)
	}
	if got := trapIDs(t, s, "shop", ""); got != "" {
		t.Errorf("traps of shop after re-creation = %q, want none", got)
	}
	for _, old := range []string{"r1", "r2"} {
		if _, _, err := s.Traps("shop", old, nil); err == nil {
			t.Errorf("run %s is still held after the release", old)
		}
	}
	// The next trap set is t3.
	if id, on := setTrap(t, s, "shop", "ready 3"); id != "t3" || on != "r3" {
		t.Errorf("trap after re-creation = %s on %q, want t3 on r3", id, on)
	}
	if got := trapIDs(t, s, "shop", ""); got != "t3" {
		t.Errorf("traps of shop = %q, want t3 alone", got)
	}
	// And the numbers go on from there.
	if r, err := s.StartNewRun("shop", ""); err != nil || r.ID != "r4" {
		t.Errorf("StartNewRun after re-creation = %+v, %v, want r4", r, err)
	}
	if id, _ := setTrap(t, s, "shop", "ready 4"); id != "t4" {
		t.Errorf("second trap after re-creation = %s, want t4", id)
	}

	// The other project's numbering is not touched.
	if got := runIDs(t, s, "other"); got != "r1" {
		t.Errorf("runs of other = %q, want r1 alone", got)
	}
	if r, err := s.StartNewRun("other", ""); err != nil || r.ID != "r2" {
		t.Errorf("StartNewRun(other) = %+v, %v, want r2", r, err)
	}
	if id, _ := setTrap(t, s, "other", "ready again"); id != "t2" {
		t.Errorf("next trap of other = %s, want t2", id)
	}
	// Nor is a name never held given another's numbers.
	fresh := s.OpenConn("fresh")
	fresh.Receive([]byte(line("fresh", "n", "INFO", "hello")))
	if got := runIDs(t, s, "fresh"); got != "r1" {
		t.Errorf("runs of fresh = %q, want r1", got)
	}
	if id, _ := setTrap(t, s, "fresh", "ready"); id != "t1" {
		t.Errorf("first trap of fresh = %s, want t1", id)
	}

	// A second release keeps the numbers reached since the first.
	c.advance(time.Hour)
	other.Receive([]byte(line("other", "n", "INFO", "still here")))
	fresh.Receive([]byte(line("fresh", "n", "INFO", "still here")))
	s.Sweep()
	c.advance(30 * time.Minute)
	s.Sweep()
	if _, err := s.ListRuns("shop"); err == nil {
		t.Fatalf("shop was not released a second time: %v", s.Projects())
	}
	shop.Receive([]byte(line("shop", "n", "INFO", "back again")))
	if got := runIDs(t, s, "shop"); got != "r5" {
		t.Errorf("runs of shop after the second release = %q, want r5 alone", got)
	}
	if id, _ := setTrap(t, s, "shop", "ready 5"); id != "t5" {
		t.Errorf("trap after the second release = %s, want t5", id)
	}
}

// §4.1, §8.6: a project created only by a trap, with no run, and
// released: its next trap is t2, and its first run is r1, since it had
// none.
func TestNumbersOfAProjectCreatedOnlyByATrap(t *testing.T) {
	s, c := newTest(func(cfg *config.Config) {
		cfg.Storage.EmptyProjectRelease = config.Duration(30 * time.Minute)
	})
	s.freeOSMemory = func() {}

	if id, on := setTrap(t, s, "trapped", "Server ready"); id != "t1" || on != "" {
		t.Fatalf("first trap = %s on %q, want t1 waiting for the next run", id, on)
	}
	if got := runIDs(t, s, "trapped"); got != "" {
		t.Fatalf("runs of the project the trap created = %q, want none", got)
	}
	c.advance(30 * time.Minute)
	s.Sweep()
	if got := s.Projects(); len(got) != 0 {
		t.Fatalf("not released: %v", got)
	}

	if id, on := setTrap(t, s, "trapped", "Server ready"); id != "t2" || on != "" {
		t.Errorf("trap after the release = %s on %q, want t2 waiting for the next run", id, on)
	}
	if got := trapIDs(t, s, "trapped", ""); got != "t2" {
		t.Errorf("traps after the release = %q, want t2 alone", got)
	}
	conn := s.OpenConn("trapped")
	conn.Receive([]byte(line("trapped", "n", "INFO", "booting")))
	if got := runIDs(t, s, "trapped"); got != "r1" {
		t.Errorf("runs after the release = %q, want r1", got)
	}
	// The waiting trap took that run.
	if got := trapIDs(t, s, "trapped", "r1"); got != "t2" {
		t.Errorf("traps of r1 = %q, want t2", got)
	}
}
