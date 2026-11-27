package daemon_test

import (
	"regexp"
	"strings"
	"testing"
)

// §5.1: stopping the whole cluster and starting it again gives a new run
// with no action by the agent.
func TestAutomaticBoundaryWhenWholeClusterRestarts(t *testing.T) {
	e := start(t, nil)
	a, b := e.dial(), e.dial()
	a.send(ev("shop", "node-a", "INFO", "a up"))
	e.awaitLast("shop", "r1", 1)
	b.send(ev("shop", "node-b", "INFO", "b up"))
	e.awaitLast("shop", "r1", 2)
	if r := e.runs("shop"); len(r) != 1 || r["r1"][colState] != "open" || r["r1"][colBoundary] != "auto" {
		t.Fatalf("runs = %v", r)
	}

	a.close()
	b.close()
	e.awaitState("shop", "r1", "closed")

	a2, b2 := e.dial(), e.dial()
	a2.send(ev("shop", "node-a", "INFO", "a up again"))
	e.awaitLast("shop", "r2", 1)
	b2.send(ev("shop", "node-b", "INFO", "b up again"))
	e.awaitLast("shop", "r2", 2)

	r := e.runs("shop")
	if len(r) != 2 || r["r1"][colState] != "closed" || r["r2"][colState] != "open" || r["r2"][colBoundary] != "auto" {
		t.Errorf("runs = %v", r)
	}
	if r["r1"][colNodes] != "node-a,node-b" || r["r2"][colNodes] != "node-a,node-b" || r["r2"][colEntries] != "2 entries" {
		t.Errorf("runs = %v", r)
	}
	e.wantIDs(e.call("grep_logs", M{"run_id": "r1"}), "1 2")
	e.contains(e.call("grep_logs", M{"run_id": "r2"}), "  a up again", "  b up again")
}

// §5.1: one node restarting while others stay connected stays in the
// same run.
func TestNoBoundaryWhenOneNodeReconnects(t *testing.T) {
	e := start(t, nil)
	a, b := e.dial(), e.dial()
	a.send(ev("shop", "node-a", "INFO", "a up"))
	e.awaitLast("shop", "r1", 1)
	b.send(ev("shop", "node-b", "INFO", "b up"))
	e.awaitLast("shop", "r1", 2)

	b.close()
	b2 := e.dial()
	b2.send(ev("shop", "node-b", "INFO", "b reconnected"))
	e.awaitLast("shop", "r1", 3)
	if r := e.runs("shop"); len(r) != 1 || r["r1"][colState] != "open" {
		t.Errorf("runs = %v", r)
	}
}

// §5.1, §5.2: start_new_run with a connection that stays open. The
// connection belongs to the old run until its next log, which goes to the
// new run and moves the connection with it.
func TestStartNewRunWithConnectionThatStaysOpen(t *testing.T) {
	e := start(t, nil)
	db, app := e.dial(), e.dial()
	db.send(ev("shop", "db", "INFO", "db ready"))
	e.awaitLast("shop", "r1", 1)
	app.send(ev("shop", "app", "INFO", "app ready"))
	e.awaitLast("shop", "r1", 2)
	app.close()

	out := e.call("start_new_run", M{"project_id": "shop", "label": "after fix 2"})
	if !regexp.MustCompile(`^run r2 project shop started \d{4}-\d\d-\d\d \d\d:\d\d:\d\d open "after fix 2"$`).MatchString(out) {
		t.Errorf("start_new_run = %q", out)
	}
	r := e.runs("shop")
	// The database still belongs to r1, so r1 is open; r2 holds nothing
	// yet and is never closed.
	if r["r1"][colState] != "open" || r["r2"][colState] != "open" || r["r2"][colBoundary] != "manual" ||
		r["r2"][colEntries] != "0 entries" || r["r2"][colLast] != "last #0" || r["r2"][colLabel] != `"after fix 2"` {
		t.Errorf("runs = %v", r)
	}

	app2 := e.dial()
	app2.send(ev("shop", "app", "INFO", "app restarted"))
	e.awaitLast("shop", "r2", 1)
	if r := e.runs("shop"); len(r) != 2 || r["r1"][colState] != "open" {
		t.Errorf("r1 must stay open while the database belongs to it: %v", r)
	}

	// The database's next log goes to the new run and moves it there.
	db.send(ev("shop", "db", "INFO", "db checkpoint"))
	e.awaitLast("shop", "r2", 2)
	e.awaitState("shop", "r1", "closed")
	r = e.runs("shop")
	if r["r1"][colLast] != "last #2" || r["r2"][colNodes] != "app,db" || r["r2"][colState] != "open" {
		t.Errorf("runs = %v", r)
	}
}

// §5.1: if the latest run holds no entries yet, an automatic boundary
// does not create another one.
func TestNoSecondRunWhenLatestIsEmpty(t *testing.T) {
	e := start(t, nil)
	a := e.dial()
	a.send(ev("shop", "node-a", "INFO", "first execution"))
	e.awaitLast("shop", "r1", 1)
	a.close()
	e.awaitState("shop", "r1", "closed")

	e.contains(e.call("start_new_run", nil), "run r2 project shop ") // after stopping it

	a2 := e.dial() // the whole cluster starts: an automatic boundary would apply
	a2.send(ev("shop", "node-a", "INFO", "second execution"))
	e.awaitLast("shop", "r2", 1)
	if r := e.runs("shop"); len(r) != 2 || r["r2"][colBoundary] != "manual" {
		t.Errorf("runs = %v, want r1 and r2 only", r)
	}
}

// §5.2: a log carrying a run_id goes to ext:<value>, outside the
// automatic sequence; such connections neither start nor keep open an
// automatic run.
func TestExternalRuns(t *testing.T) {
	e := start(t, nil)
	x := e.dial()
	x.send(ev("shop", "node-x", "INFO", "parallel one", "logcreel.run", "par1"))
	e.awaitLast("shop", "ext:par1", 1)
	if r := e.runs("shop"); len(r) != 1 || r["ext:par1"][colBoundary] != "external" || r["ext:par1"][colState] != "open" {
		t.Fatalf("runs = %v", r)
	}

	y := e.dial()
	y.send(ev("shop", "node-y", "INFO", "plain one"))
	e.awaitLast("shop", "r1", 1)
	y.close()
	e.awaitState("shop", "r1", "closed")

	// x is still connected, but it is not counted: the next plain
	// connection starts r2.
	z := e.dial()
	z.send(ev("shop", "node-z", "INFO", "plain two"))
	e.awaitLast("shop", "r2", 1)

	// A second connection with the same run_id joins the same run.
	x2 := e.dial()
	x2.send(ev("shop", "node-x2", "ERROR", "parallel failed", "logcreel.run", "par1"))
	e.awaitLast("shop", "ext:par1", 2)
	r := e.runs("shop")
	if len(r) != 3 || r["ext:par1"][colNodes] != "node-x,node-x2" {
		t.Errorf("runs = %v", r)
	}
	out := e.call("grep_logs", M{"run_id": "ext:par1"})
	e.contains(out, "run ext:par1 project shop ", "  parallel one", "  parallel failed")
	e.lacks(out, "plain")
	e.wantIDs(e.call("grep_logs", M{"run_id": "ext:par1", "min_level": "ERROR"}), "2")

	x.close()
	x2.close()
	e.awaitState("shop", "ext:par1", "closed")
}

// §5.3: an omitted run_id means the most recently started run, and the
// first line of the output names the run chosen.
func TestDefaultRunSelection(t *testing.T) {
	e := start(t, nil)
	a := e.dial()
	a.send(ev("shop", "n", "ERROR", "in r1"))
	e.awaitLast("shop", "r1", 1)
	e.call("start_new_run", nil)
	a.send(ev("shop", "n", "ERROR", "in r2"), ev("shop", "n", "INFO", "also r2"))
	e.awaitLast("shop", "r2", 2)

	header := regexp.MustCompile(`^run r2 project shop started \d{4}-\d\d-\d\d \d\d:\d\d:\d\d open$`)
	for _, c := range []struct {
		tool string
		args M
	}{
		{"grep_logs", M{}},
		{"grep_logs", M{"min_level": "ERROR"}},
		{"get_log_detail", M{"log_id": 1}},
		{"get_surrounding_logs", M{"around": 1}},
	} {
		out := e.call(c.tool, c.args)
		if !header.MatchString(lines(out)[0]) {
			t.Errorf("%s: first line %q does not name r2", c.tool, lines(out)[0])
		}
		e.contains(out, "in r2")
		e.lacks(out, "in r1")

		args := M{"run_id": "r1"}
		for k, v := range c.args {
			args[k] = v
		}
		out = e.call(c.tool, args)
		if !strings.HasPrefix(out, "run r1 project shop started ") {
			t.Errorf("%s with run_id: first line %q", c.tool, lines(out)[0])
		}
		e.contains(out, "in r1")
		e.lacks(out, "in r2")
	}
	if got := e.fail("grep_logs", M{"run_id": "r9"}); got != `error: run "r9" is not held in project "shop"` {
		t.Errorf("got %q", got)
	}
}

// §5.3: an omitted project_id means the only project; with none or
// several it is an error listing the projects.
func TestProjectIDOmission(t *testing.T) {
	e := start(t, nil)
	if got := e.fail("grep_logs", nil); got != "error: no projects are held" {
		t.Errorf("got %q", got)
	}
	if got := e.call("list_runs", nil); got != "no projects are held: nothing has sent logs here yet (the logcreel skill says how to send them)" {
		t.Errorf("got %q", got)
	}

	s := e.dial()
	s.send(ev("alpha", "n", "ERROR", "only project"))
	e.awaitLast("alpha", "r1", 1)
	for tool, args := range map[string]M{
		"grep_logs": {}, "get_log_detail": {"log_id": 1},
		"get_surrounding_logs": {"around": 1}, "set_log_trap": {"pattern": "only"},
	} {
		e.contains(e.call(tool, args), "only project")
	}
	e.contains(e.call("start_new_run", nil), "run r2 project alpha ")

	s.send(ev("beta", "n", "INFO", "second project"))
	e.awaitLast("beta", "r1", 1)
	want := "error: project_id is required; projects held: alpha, beta"
	for tool, args := range map[string]M{
		"grep_logs": {}, "get_log_detail": {"log_id": 1},
		"get_surrounding_logs": {"around": 1}, "set_log_trap": {"pattern": "x"}, "check_log_traps": {}, "start_new_run": {},
	} {
		if got := e.fail(tool, args); got != want {
			t.Errorf("%s: got %q, want %q", tool, got, want)
		}
	}
	e.contains(e.call("grep_logs", M{"project_id": "beta"}), "second project")
	if got := e.fail("grep_logs", M{"project_id": "gamma"}); got != `error: project "gamma" is not held; projects held: alpha, beta` {
		t.Errorf("got %q", got)
	}

	// list_runs without project_id lists every project.
	out := e.call("list_runs", nil)
	e.contains(out, "project alpha\nr1  ", "\nproject beta\nr1  ")

	// A log without a project_id goes to project "default".
	s.send(`{"message":"no project"}`)
	e.awaitLast("default", "r1", 1)
	e.contains(e.call("grep_logs", M{"project_id": "default"}), "  no project")
}
