package daemon_test

import (
	"regexp"
	"strings"
	"testing"
)

// §5.1, §8.2: an ext: run started after an empty automatic run does not
// affect the empty-run rule, for start_new_run or the automatic boundary.
func TestExtRunDoesNotAffectEmptyRunRule(t *testing.T) {
	e := start(t, nil)
	s := e.dial()
	s.send(ev("shop", "node-a", "INFO", "first execution"))
	e.awaitLast("shop", "r1", 1)
	s.close()
	e.awaitState("shop", "r1", "closed")
	empty := e.call("start_new_run", M{"project_id": "shop", "label": "before"})
	if !regexp.MustCompile(`^run r2 project shop ` + headerRE + ` "before"$`).MatchString(empty) {
		t.Fatalf("start_new_run = %q", empty)
	}

	// An ext: run starts after r2 and receives an entry: it is now the
	// most recently started run of any kind.
	x := e.dial()
	x.send(ev("shop", "node-x", "INFO", "parallel", "logcreel.run", "p1"))
	e.awaitLast("shop", "ext:p1", 1)
	e.contains(e.call("grep_logs", nil), "run ext:p1 project shop ")

	// r2 is still the latest run of the automatic sequence and has
	// received nothing: start_new_run returns it.
	if got := e.call("start_new_run", M{"project_id": "shop"}); got != empty {
		t.Errorf("start_new_run = %q, want %q", got, empty)
	}
	if got, want := e.call("start_new_run", M{"project_id": "shop", "label": "after"}), strings.Replace(empty, `"before"`, `"after"`, 1); got != want {
		t.Errorf("start_new_run with a label = %q, want %q", got, want)
	}
	// The automatic boundary does not create another one either: the
	// whole cluster starts, and its first log goes into r2.
	a := e.dial()
	a.send(ev("shop", "node-a", "INFO", "second execution"))
	e.awaitLast("shop", "r2", 1)
	r := e.runs("shop")
	if len(r) != 3 || r["r1"] == nil || r["r2"] == nil || r["ext:p1"] == nil || r["r2"][colLabel] != `"after"` || r["r2"][colBoundary] != "manual" {
		t.Errorf("runs = %v, want r1, r2 and ext:p1 only", r)
	}
}
