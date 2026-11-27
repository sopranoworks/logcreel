package store

import (
	"fmt"
	"strconv"
	"time"
)

// TrapSpec is the conditions of a trap (§8.6), as they are shown in its
// line and compared with those of the traps already held.
type TrapSpec struct {
	Run      string   // the run_id given; empty if none was
	Nodes    []string // sorted, each once; empty for all nodes
	Service  string
	MinLevel string // the level's name; empty if none was given
	Pattern  string
	Regex    bool

	// Match is the test of MinLevel and Pattern, as in grep_logs (§8.3).
	Match func(*Entry) bool
}

// key identifies the conditions: two traps with the same key and the
// same run are the same trap.
func (c *TrapSpec) key() string {
	return fmt.Sprintf("%q %q %q %q %q %v", c.Run, c.Nodes, c.Service, c.MinLevel, c.Pattern, c.Regex)
}

// trap is one trap of a project. Guarded by the project lock.
type trap struct {
	id     string
	n      int // the number in the id
	spec   TrapSpec
	key    string
	filter func(*Entry) bool // nodes and service_name
	set    time.Time

	run *Run // nil: the trap waits for the next run to start

	caught   bool
	caughtID uint64
	headline string // of the caught entry, as it was when it matched
	more     int    // entries of the run that matched after the caught one
}

// offer shows the trap an entry of its run: the first one that matches
// is caught, the later ones are counted.
func (t *trap) offer(e *Entry) {
	if !t.filter(e) || !t.spec.Match(e) {
		return
	}
	if t.caught {
		t.more++
		return
	}
	t.caught, t.caughtID, t.headline = true, e.id, e.headline
}

// TrapInfo describes a trap at the time of a call.
type TrapInfo struct {
	ID   string
	Spec TrapSpec
	Set  time.Time
	On   string // the trap's run; empty while it waits for the next run

	Caught   bool
	CaughtID uint64 // the caught entry's log_id
	Headline string // its entry line without the log_id, as it was when it matched
	More     int    // entries of the run that matched after it
}

func (t *trap) info() TrapInfo {
	i := TrapInfo{
		ID: t.id, Spec: t.spec, Set: t.set,
		Caught: t.caught, CaughtID: t.caughtID, Headline: t.headline, More: t.more,
	}
	if t.run != nil {
		i.On = t.run.id
	}
	return i
}

// SetTrap serves set_log_trap (§8.6). A named project not yet held is
// created. The trap's run is the one given; without one, the latest run
// unless it is closed or the project has no run yet, in which case the
// trap takes the next run of any kind when it starts. The held entries
// already in the run are searched in log_id order, and from then on
// every entry is matched as it is received. If a trap with the same
// conditions and the same run is held, that trap is returned. A trap is
// never moved to another run, and is kept as long as its run is held,
// that is, until the project is released. A run has at most
// traps.max_per_run traps, those waiting for it counted: one more is
// refused, but a call that returns a trap already held is not. Nothing
// waits.
func (s *Store) SetTrap(sel Sel, spec TrapSpec) (TrapInfo, error) {
	for {
		p, err := s.named(sel.Project)
		if err != nil {
			return TrapInfo{}, err
		}
		sel.saw(p.name, "")
		p.mu.Lock()
		if p.released {
			p.mu.Unlock()
			continue
		}
		var run *Run
		if spec.Run != "" {
			if run, err = p.pick(spec.Run); err != nil {
				p.mu.Unlock()
				return TrapInfo{}, err
			}
		} else if n := len(p.runs); n > 0 && !p.runs[n-1].closed() {
			run = p.runs[n-1]
		}
		if run != nil {
			sel.saw(p.name, run.id)
		}
		// The traps the new one would join: its run's, or those waiting
		// for the next run.
		held := &p.waiting
		if run != nil {
			held = &run.traps
		}
		key := spec.key()
		for _, t := range *held {
			if t.key == key {
				info := t.info()
				p.mu.Unlock()
				return info, nil
			}
		}
		if len(*held) >= s.maxTraps {
			p.mu.Unlock()
			if run != nil {
				return TrapInfo{}, fmt.Errorf("run %s has %d traps already (traps.max_per_run)", run.id, s.maxTraps)
			}
			return TrapInfo{}, fmt.Errorf("the next run has %d traps already (traps.max_per_run)", s.maxTraps)
		}
		p.trapN++
		filter := Sel{Nodes: spec.Nodes, Service: spec.Service}
		t := &trap{
			id: "t" + strconv.Itoa(p.trapN), n: p.trapN, spec: spec, key: key,
			filter: filter.filter(), set: s.now(), run: run,
		}
		if run != nil {
			for _, e := range run.heldEntries() {
				t.offer(e)
			}
		}
		*held = append(*held, t)
		info := t.info()
		p.mu.Unlock()
		return info, nil
	}
}

// Traps serves check_log_traps (§8.7): the project §5.3 gives for name,
// and in id order the traps of the run runID names, or, with runID
// empty, those of the project's most recently started run of any kind
// and those waiting for the next run. A run not held is an error.
func (s *Store) Traps(name, runID string, seen *Resolved) (string, []TrapInfo, error) {
	p, err := s.project(name)
	if err != nil {
		return "", nil, err
	}
	if seen != nil {
		*seen = Resolved{Project: p.name}
	}
	p.mu.RLock()
	defer p.mu.RUnlock()
	var run *Run
	if runID != "" {
		if run, err = p.pick(runID); err != nil {
			return "", nil, err
		}
		if seen != nil {
			seen.Run = run.id
		}
	} else if n := len(p.runs); n > 0 {
		run = p.runs[n-1]
	}
	var of, waiting []*trap
	if run != nil {
		of = run.traps
	}
	if runID == "" {
		waiting = p.waiting
	}
	// Both are in id order; so is what is returned.
	var out []TrapInfo
	for len(of) > 0 || len(waiting) > 0 {
		if len(waiting) == 0 || (len(of) > 0 && of[0].n < waiting[0].n) {
			out = append(out, of[0].info())
			of = of[1:]
		} else {
			out = append(out, waiting[0].info())
			waiting = waiting[1:]
		}
	}
	return p.name, out, nil
}
