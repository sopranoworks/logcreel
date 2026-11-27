package daemon_test

import (
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/sopranoworks/logcreel/internal/config"
)

var headerRE = `started \d{4}-\d\d-\d\d \d\d:\d\d:\d\d open`

// §5.1, §8.2: start_new_run when the latest run has received no entries
// creates nothing; it returns that run, and a given label replaces its
// label.
func TestStartNewRunReturnsEmptyLatestRun(t *testing.T) {
	e := start(t, nil)
	s := e.dial()
	s.send(ev("shop", "n", "INFO", "first execution"))
	e.awaitLast("shop", "r1", 1)

	first := e.call("start_new_run", M{"project_id": "shop", "label": "after fix 1"})
	if !regexp.MustCompile(`^run r2 project shop ` + headerRE + ` "after fix 1"$`).MatchString(first) {
		t.Fatalf("start_new_run = %q", first)
	}
	// Again, without a label: the same run, its label kept.
	if got := e.call("start_new_run", M{"project_id": "shop"}); got != first {
		t.Errorf("second start_new_run = %q, want %q", got, first)
	}
	// Again, from the other client, with a label: the same run, relabelled.
	relabelled, isErr := e.callOn(e.b, "start_new_run", M{"project_id": "shop", "label": "after fix 2"})
	if want := strings.Replace(first, `"after fix 1"`, `"after fix 2"`, 1); isErr || relabelled != want {
		t.Errorf("third start_new_run = %q, want %q", relabelled, want)
	}
	r := e.runs("shop")
	if len(r) != 2 || r["r2"][colBoundary] != "manual" || r["r2"][colEntries] != "0 entries" || r["r2"][colLabel] != `"after fix 2"` {
		t.Errorf("runs = %v, want r1 and one empty r2 labelled after fix 2", r)
	}

	// Once r2 has received an entry, start_new_run starts r3.
	s.send(ev("shop", "n", "INFO", "second execution"))
	e.awaitLast("shop", "r2", 1)
	third := e.call("start_new_run", M{"project_id": "shop"})
	if !regexp.MustCompile(`^run r3 project shop ` + headerRE + `$`).MatchString(third) {
		t.Errorf("start_new_run after entries = %q", third)
	}
	if got := e.call("start_new_run", nil); got != third {
		t.Errorf("start_new_run on the empty r3 = %q, want %q", got, third)
	}
	if r := e.runs("shop"); len(r) != 3 {
		t.Errorf("runs = %v, want r1, r2, r3", r)
	}
}

// §4.1, §8.2: start_new_run creates a project that is not yet held.
func TestStartNewRunCreatesProject(t *testing.T) {
	e := start(t, nil)
	// With project_id omitted §5.3 still applies.
	if got := e.fail("start_new_run", M{"label": "x"}); got != "error: no projects are held" {
		t.Errorf("got %q", got)
	}

	out := e.call("start_new_run", M{"project_id": "fresh", "label": "first start"})
	if !regexp.MustCompile(`^run r1 project fresh ` + headerRE + ` "first start"$`).MatchString(out) {
		t.Fatalf("start_new_run = %q", out)
	}
	r := e.runs("fresh")
	if len(r) != 1 || r["r1"][colState] != "open" || r["r1"][colBoundary] != "manual" || r["r1"][colEntries] != "0 entries" || r["r1"][colLast] != "last #0" {
		t.Errorf("runs = %v", r)
	}
	if got := e.call("start_new_run", M{"project_id": "fresh"}); got != out {
		t.Errorf("second start_new_run = %q, want %q", got, out)
	}
	// It is the only project now, and its run is empty.
	if got := e.call("grep_logs", nil); got != out+"\n0 matches, 0 shown" {
		t.Errorf("grep_logs on the empty run = %q", got)
	}

	// The first log goes into that run: no second run.
	s := e.dial()
	s.send(ev("fresh", "node-a", "INFO", "booting"))
	e.awaitLast("fresh", "r1", 1)
	if r := e.runs("fresh"); len(r) != 1 || r["r1"][colBoundary] != "manual" {
		t.Errorf("runs = %v, want r1 only", r)
	}
}

// §4.1, §5.3, §8.6: set_log_trap creates a project that is not yet held
// and its trap takes the project's first run; every other tool answers
// error: for a project not held.
func TestSetLogTrapCreatesProjectAndTakesFirstRun(t *testing.T) {
	e := start(t, nil)
	if got := e.fail("set_log_trap", M{"pattern": "x"}); got != "error: no projects are held" {
		t.Errorf("got %q", got)
	}
	for tool, args := range map[string]M{
		"list_runs": {}, "grep_logs": {}, "check_log_traps": {},
		"get_log_detail": {"log_id": 1}, "get_surrounding_logs": {"around": 1},
	} {
		args["project_id"] = "later"
		if got := e.fail(tool, args); got != `error: project "later" is not held; no projects are held` {
			t.Errorf("%s: got %q", tool, got)
		}
	}
	if got := e.call("list_runs", nil); got != "no projects are held: nothing has sent logs here yet (the logcreel skill says how to send them)" {
		t.Errorf("a failed call created a project: %q", got)
	}

	// Set before the project's first log; it catches the first run's entry.
	e.contains(e.trap(M{"project_id": "later", "pattern": "Server ready"}), `t1 [pattern "Server ready"] waiting for the next run since `)
	s := e.dial()
	s.send(ev("later", "node-a", "INFO", "booting"), ev("later", "node-a", "INFO", "Server ready"))
	e.awaitLast("later", "r1", 2)
	e.contains(e.trapLine("later", "t1"), "] caught in r1: #2 ", " INFO node-a  Server ready")

	// The first run may be of any kind.
	e.contains(e.trap(M{"project_id": "parallel", "pattern": "Server ready"}), "] waiting for the next run since ")
	s.send(ev("parallel", "node-a", "INFO", "Server ready", "logcreel.run", "p1"))
	e.awaitLast("parallel", "ext:p1", 1)
	e.contains(e.trapLine("parallel", "t1"), "] caught in ext:p1: #1 ")

	// With nothing arriving the trap goes on waiting, and the project is
	// held with no run yet.
	e.contains(e.trap(M{"project_id": "quiet", "pattern": "Server ready"}), "] waiting for the next run since ")
	if got := e.call("list_runs", M{"project_id": "quiet"}); got != "project quiet" {
		t.Errorf("list_runs = %q", got)
	}
	e.contains(e.call("list_runs", nil), "project later\nr1  ", "\nproject quiet")
	if got := e.fail("grep_logs", M{"project_id": "quiet"}); got != `error: project "quiet" has no runs` {
		t.Errorf("got %q", got)
	}
	// start_new_run makes r1, which the trap takes; it catches there.
	e.contains(e.call("start_new_run", M{"project_id": "quiet"}), "run r1 project quiet ")
	e.contains(e.trapLine("quiet", "t1"), "] waiting on r1 since ")
	s.send(ev("quiet", "node-a", "INFO", "Server ready"))
	e.awaitLast("quiet", "r1", 1)
	e.contains(e.trapLine("quiet", "t1"), "] caught in r1: #1 ")
}

// §2: all state is in memory and is lost on restart: a new daemon on the
// same addresses holds nothing from the previous one.
func TestStateIsLostOnRestart(t *testing.T) {
	e := start(t, nil)
	s := e.dial()
	s.send(ev("shop", "node-a", "ERROR", "from the first daemon"), ev("other", "node-b", "INFO", "also held"))
	e.awaitLast("shop", "r1", 1)
	e.awaitLast("other", "r1", 1)
	e.call("start_new_run", M{"project_id": "shop", "label": "kept only in memory"})
	e.contains(e.call("list_runs", nil), "project other", "project shop", `"kept only in memory"`)

	tcp := e.d.TCPAddr()
	web := strings.TrimSuffix(strings.TrimPrefix(e.d.MCPURL(), "http://"), "/mcp")
	e.d.Close()

	e2 := start(t, func(c *config.Config) {
		c.Server.TCPListenAddr = tcp
		c.Server.MCPHTTPAddr = web
	})
	if e2.d.TCPAddr() != tcp {
		t.Fatalf("restarted on %s, want %s", e2.d.TCPAddr(), tcp)
	}
	if got := e2.call("list_runs", nil); got != "no projects are held: nothing has sent logs here yet (the logcreel skill says how to send them)" {
		t.Errorf("the restarted daemon holds: %q", got)
	}
	if got := e2.d.Store.TotalBytes(); got != 0 {
		t.Errorf("the restarted daemon holds %d bytes", got)
	}
	if got := e2.fail("grep_logs", M{"project_id": "shop", "min_level": "ERROR"}); got != `error: project "shop" is not held; no projects are held` {
		t.Errorf("got %q", got)
	}
	// Runs and log_ids start again.
	s2 := e2.dial()
	s2.send(ev("shop", "node-a", "INFO", "from the second daemon"))
	e2.awaitLast("shop", "r1", 1)
	out := e2.call("grep_logs", nil)
	e2.contains(out, "run r1 project shop ", "#1 ", "  from the second daemon")
	e2.lacks(out, "first daemon")
	if r := e2.runs("shop"); len(r) != 1 {
		t.Errorf("runs = %v, want r1 only", r)
	}
}

// §5.2, limitation: with a connection kept open and no start_new_run,
// the run never closes, the next execution stays in it, and a trap set
// without run_id catches the earlier execution's entry.
func TestRunNeverClosesWhileConnectionStaysOpen(t *testing.T) {
	e := start(t, nil)
	db, app := e.dial(), e.dial()
	db.send(ev("shop", "db", "INFO", "db ready"))
	e.awaitLast("shop", "r1", 1)
	app.send(ev("shop", "app", "INFO", "Server ready"))
	e.awaitLast("shop", "r1", 2)

	// The application stops; the database connection stays open.
	app.close()
	time.Sleep(500 * time.Millisecond)
	if r := e.runs("shop"); len(r) != 1 || r["r1"][colState] != "open" {
		t.Fatalf("runs = %v, want r1 still open", r)
	}

	// The agent starts the application again and sets a trap for it,
	// without start_new_run. Before the new process has logged anything
	// the trap has already caught the previous execution's entry.
	out := e.trap(M{"pattern": "Server ready"})
	e.contains(out, `t1 [pattern "Server ready"] caught in r1: #2 `, " INFO app  Server ready")

	// The new process's logs go into the same run.
	app2 := e.dial()
	app2.send(ev("shop", "app", "INFO", "booting"))
	e.awaitLast("shop", "r1", 3)
	if r := e.runs("shop"); len(r) != 1 || r["r1"][colState] != "open" {
		t.Errorf("runs = %v, want r1 only, open", r)
	}

	// Once the database has closed too, the run closes.
	app2.close()
	db.close()
	e.awaitState("shop", "r1", "closed")
}
