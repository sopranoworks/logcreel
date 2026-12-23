package daemon_test

import (
	"strings"
	"testing"
	"time"

	"github.com/sopranoworks/logcreel/internal/config"
)

// §4.1, §5.2, §8.6, as an agent sees them: a project released while
// idle comes back numbering its runs and traps from where it was, not
// from r1 and t1, so the ids an agent wrote down earlier never name
// another run or trap. Another project's numbering is not touched.
func TestRunAndTrapNumbersContinueAcrossARelease(t *testing.T) {
	e := start(t, func(c *config.Config) {
		c.Storage.GeneralTTL = config.Duration(500 * time.Millisecond)
		c.Storage.ErrorTTL = config.Duration(500 * time.Millisecond)
		c.Storage.EmptyProjectRelease = config.Duration(time.Second)
	})
	s := e.dial()
	s.send(ev("gone", "n", "INFO", "first start"))
	e.awaitLast("gone", "r1", 1)
	wantLine(t, e.trap(M{"project_id": "gone", "pattern": "ready 1"}), `t1 \[pattern "ready 1"\] waiting on r1 since `+reSince)
	if got := e.call("start_new_run", M{"project_id": "gone"}); !strings.HasPrefix(got, "run r2 project gone started ") {
		t.Fatalf("start_new_run: %q", got)
	}
	s.send(ev("gone", "n", "INFO", "second start"))
	e.awaitLast("gone", "r2", 1)
	wantLine(t, e.trap(M{"project_id": "gone", "pattern": "ready 2"}), `t2 \[pattern "ready 2"\] waiting on r2 since `+reSince)
	if r := e.runs("gone"); len(r) != 2 || r["r1"] == nil || r["r2"] == nil {
		t.Fatalf("runs of gone before the release = %v, want r1 and r2", r)
	}

	s.send(ev("stays", "n", "INFO", "hello"))
	e.awaitLast("stays", "r1", 1)
	wantLine(t, e.trap(M{"project_id": "stays", "pattern": "ready"}), `t1 \[pattern "ready"\] waiting on r1 since `+reSince)

	// "stays" keeps receiving; "gone" does not.
	stop := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			select {
			case <-stop:
				return
			case <-time.After(100 * time.Millisecond):
				s.send(ev("stays", "n", "INFO", "tick"))
			}
		}
	}()
	await(t, "release of the empty project", func() bool {
		out, _ := e.callOn(e.a, "list_runs", nil)
		return !strings.Contains(out, "project gone")
	})
	close(stop)
	<-done
	if got := e.fail("check_log_traps", M{"project_id": "gone"}); !strings.Contains(got, `project "gone" is not held`) {
		t.Errorf("check_log_traps of the released project: %q", got)
	}

	// Logs for the same name create it again: list_runs shows r3 alone.
	s.send(ev("gone", "n", "INFO", "back"))
	e.awaitLast("gone", "r3", 1)
	if r := e.runs("gone"); len(r) != 1 || r["r3"] == nil || r["r3"][colEntries] != "1 entries" {
		t.Errorf("runs of gone after re-creation = %v, want r3 alone with 1 entry", r)
	}
	if got := e.call("list_runs", M{"project_id": "gone"}); !strings.HasPrefix(got, "project gone\nr3  ") {
		t.Errorf("list_runs after re-creation:\n%s", got)
	}
	// Its runs and traps went with it.
	if got := e.call("check_log_traps", M{"project_id": "gone"}); got != "project gone\nno traps" {
		t.Errorf("check_log_traps after re-creation:\n%s", got)
	}
	for _, old := range []string{"r1", "r2"} {
		e.fail("check_log_traps", M{"project_id": "gone", "run_id": old})
		e.fail("grep_logs", M{"project_id": "gone", "run_id": old})
	}
	// The next trap set is t3, and check_log_traps shows it.
	third := e.trap(M{"project_id": "gone", "pattern": "ready 3"})
	wantLine(t, third, `t3 \[pattern "ready 3"\] waiting on r3 since `+reSince)
	if got := e.call("check_log_traps", M{"project_id": "gone"}); got != "project gone\n"+third {
		t.Errorf("check_log_traps:\n%s\nwant:\n%s", got, "project gone\n"+third)
	}
	if got, isErr := e.callOn(e.b, "check_log_traps", M{"project_id": "gone", "run_id": "r3"}); isErr || got != "project gone\n"+third {
		t.Errorf("check_log_traps of r3 from another session: %q (isError %v)", got, isErr)
	}
	// And the numbers go on from there.
	if got := e.call("start_new_run", M{"project_id": "gone"}); !strings.HasPrefix(got, "run r4 project gone started ") {
		t.Errorf("start_new_run after re-creation: %q", got)
	}
	wantLine(t, e.trap(M{"project_id": "gone", "pattern": "ready 4"}), `t4 \[pattern "ready 4"\] waiting on r4 since `+reSince)

	// The other project's numbering is not touched.
	if r := e.runs("stays"); len(r) != 1 || r["r1"] == nil {
		t.Errorf("runs of stays = %v, want r1 alone", r)
	}
	wantLine(t, e.trapLine("stays", "t1"), `t1 \[pattern "ready"\] waiting on r1 since `+reSince)
	if got := e.call("start_new_run", M{"project_id": "stays"}); !strings.HasPrefix(got, "run r2 project stays started ") {
		t.Errorf("start_new_run of stays: %q", got)
	}
	wantLine(t, e.trap(M{"project_id": "stays", "pattern": "ready again"}), `t2 \[pattern "ready again"\] waiting on r2 since `+reSince)
}

// §4.1, §8.6, as an agent sees them: a project created only by a trap
// (no run) and released: its next trap is t2 and its first run is r1.
func TestTrapNumberContinuesForAProjectCreatedOnlyByATrap(t *testing.T) {
	const noProjects = "no projects are held: nothing has sent logs here yet (the logcreel skill says how to send them)"
	e := start(t, func(c *config.Config) { c.Storage.EmptyProjectRelease = config.Duration(400 * time.Millisecond) })
	wantLine(t, e.trap(M{"project_id": "trapped", "pattern": "Server ready"}), `t1 \[pattern "Server ready"\] waiting for the next run since `+reSince)
	await(t, "release of the project holding only a trap", func() bool {
		out, _ := e.callOn(e.a, "list_runs", nil)
		return out == noProjects
	})

	second := e.trap(M{"project_id": "trapped", "pattern": "Server ready"})
	wantLine(t, second, `t2 \[pattern "Server ready"\] waiting for the next run since `+reSince)
	s := e.dial()
	s.send(ev("trapped", "node-a", "INFO", "booting"))
	e.awaitLast("trapped", "r1", 1)
	if r := e.runs("trapped"); len(r) != 1 || r["r1"] == nil {
		t.Errorf("runs after the release = %v, want r1 alone", r)
	}
	// The waiting trap took that run.
	wantLine(t, e.trapLine("trapped", "t2"), `t2 \[pattern "Server ready"\] waiting on r1 since `+reSince)
	if got := e.call("check_log_traps", M{"project_id": "trapped", "run_id": "r1"}); len(lines(got)) != 2 {
		t.Errorf("check_log_traps of r1:\n%s\nwant t2 alone", got)
	}
}
