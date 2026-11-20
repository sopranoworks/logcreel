package store

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"
)

// RunInfo describes a run at the time of a call.
type RunInfo struct {
	Project  string
	ID       string
	Label    string
	Started  time.Time
	Closed   bool
	Boundary string
	Entries  int
	Nodes    []string
	LastID   uint64
}

func (r *Run) info() RunInfo {
	nodes := make([]string, 0, len(r.nodes))
	for n := range r.nodes {
		nodes = append(nodes, n)
	}
	sort.Strings(nodes)
	return RunInfo{
		Project: r.p.name, ID: r.id, Label: r.label, Started: r.started,
		Closed: r.closed(), Boundary: r.boundary, Entries: r.held,
		Nodes: nodes, LastID: r.lastID,
	}
}

// Sel selects a run and filters entries (§8 common parameters).
type Sel struct {
	Project string
	Run     string
	Nodes   []string
	Service string

	// Seen, if not nil, receives the project and run the call resolved
	// to (§11).
	Seen *Resolved
}

// Resolved names the project and the run a call resolved to; a field is
// empty where the call resolved to none.
type Resolved struct {
	Project string
	Run     string
}

// saw records what the call resolved to so far.
func (sel *Sel) saw(project, run string) {
	if sel.Seen != nil {
		*sel.Seen = Resolved{Project: project, Run: run}
	}
}

func (sel *Sel) filter() func(*Entry) bool {
	var set map[string]bool
	if len(sel.Nodes) > 0 {
		set = make(map[string]bool, len(sel.Nodes))
		for _, n := range sel.Nodes {
			set[n] = true
		}
	}
	svc := sel.Service
	return func(e *Entry) bool {
		if set != nil && !set[e.node.name] {
			return false
		}
		return svc == "" || e.Service() == svc
	}
}

// Projects lists the projects held, sorted.
func (s *Store) Projects() []string {
	s.mu.RLock()
	names := make([]string, 0, len(s.projects))
	for n := range s.projects {
		names = append(names, n)
	}
	s.mu.RUnlock()
	sort.Strings(names)
	return names
}

func (s *Store) held() string {
	names := s.Projects()
	if len(names) == 0 {
		return "no projects are held"
	}
	return "projects held: " + strings.Join(names, ", ")
}

// project applies §5.3 to project_id and applies expiry to the project.
func (s *Store) project(name string) (*Project, error) {
	for {
		s.mu.RLock()
		var p *Project
		n := len(s.projects)
		if name != "" {
			p = s.projects[name]
		} else if n == 1 {
			for _, only := range s.projects {
				p = only
			}
		}
		s.mu.RUnlock()
		if p == nil {
			if name == "" {
				if n == 0 {
					return nil, fmt.Errorf("no projects are held")
				}
				return nil, fmt.Errorf("project_id is required; %s", s.held())
			}
			return nil, fmt.Errorf("project %q is not held; %s", name, s.held())
		}
		p.mu.Lock()
		released := p.released
		if !released {
			p.expire(s.now())
		}
		p.mu.Unlock()
		if !released {
			return p, nil
		}
	}
}

// pick applies §5.3 to run_id. The project lock is held.
func (p *Project) pick(id string) (*Run, error) {
	if id == "" {
		if len(p.runs) == 0 {
			return nil, fmt.Errorf("project %q has no runs", p.name)
		}
		return p.runs[len(p.runs)-1], nil
	}
	r := p.byID[id]
	if r == nil {
		return nil, fmt.Errorf("run %q is not held in project %q", id, p.name)
	}
	return r, nil
}

// ListRuns lists the runs of one project, or of every project if name is
// empty, grouped by project.
func (s *Store) ListRuns(name string) ([][]RunInfo, error) {
	groups, err := s.RunsByProject(name)
	if err != nil {
		return nil, err
	}
	var out [][]RunInfo
	for _, g := range groups {
		out = append(out, g.Runs)
	}
	return out, nil
}

// ProjectRuns is one project and its runs in start order. A project
// created by start_new_run or wait_for_log may have no run yet.
type ProjectRuns struct {
	Project string
	Runs    []RunInfo
}

// RunsByProject lists the runs of one project, or of every project if
// name is empty.
func (s *Store) RunsByProject(name string) ([]ProjectRuns, error) {
	var names []string
	if name != "" {
		names = []string{name}
	} else {
		names = s.Projects()
	}
	var out []ProjectRuns
	for _, n := range names {
		p, err := s.project(n)
		if err != nil {
			if name != "" {
				return nil, err
			}
			continue
		}
		p.mu.RLock()
		infos := make([]RunInfo, 0, len(p.runs))
		for _, r := range p.runs {
			infos = append(infos, r.info())
		}
		p.mu.RUnlock()
		out = append(out, ProjectRuns{Project: p.name, Runs: infos})
	}
	return out, nil
}

// named returns the project for a tool that creates the project it
// names (start_new_run, wait_for_log): a project not yet held is created.
// With an empty name §5.3 applies as for every tool.
func (s *Store) named(name string) (*Project, error) {
	if name == "" {
		return s.project("")
	}
	now := s.now()
	p := s.lockProject(name, now)
	p.expire(now)
	p.mu.Unlock()
	return p, nil
}

// StartNewRun starts a run by manual boundary (§5.1). If the latest run
// has received no entries, no run is created: that run is returned, and
// a non-empty label replaces its label (§8.2).
func (s *Store) StartNewRun(name, label string) (RunInfo, error) {
	for {
		p, err := s.named(name)
		if err != nil {
			return RunInfo{}, err
		}
		p.mu.Lock()
		if p.released {
			p.mu.Unlock()
			continue
		}
		run := p.cur
		if run != nil && run.lastID == 0 {
			if label != "" {
				run.label = label
			}
		} else {
			run = p.newAutoRun(BoundaryManual, label, s.now())
		}
		info := run.info()
		p.mu.Unlock()
		return info, nil
	}
}

// Range is a range of log_ids, lowest to highest. The zero Range is
// empty.
type Range struct {
	Lo, Hi uint64
	Any    bool
}

// heldEntries returns the run's held entries (§4.3) in log_id order: the
// general bucket's suffix, preceded by the entries only the error bucket
// still references. The project lock is held.
func (r *Run) heldEntries() []*Entry {
	g := r.general.view()
	es := make([]*Entry, 0, len(g)+len(r.kept))
	for _, x := range r.kept {
		if !x.inGeneral {
			es = append(es, x)
		}
	}
	sort.Slice(es, func(i, j int) bool { return es[i].id < es[j].id })
	return append(es, g...)
}

// flowedOut returns the lowest and the highest log_id from lo to hi that
// is not among held, which is in log_id order: the log_ids there that
// have flowed out.
func flowedOut(held []*Entry, lo, hi uint64) Range {
	if lo < 1 {
		lo = 1
	}
	if lo > hi {
		return Range{}
	}
	a := lo
	for i := sort.Search(len(held), func(i int) bool { return held[i].id >= lo }); i < len(held) && held[i].id == a; i++ {
		a++
	}
	if a > hi {
		return Range{}
	}
	b := hi
	for i := sort.Search(len(held), func(i int) bool { return held[i].id > hi }) - 1; i >= 0 && held[i].id == b; i-- {
		b--
	}
	return Range{Lo: a, Hi: b, Any: true}
}

// NodeCount is the number of matches from one node.
type NodeCount struct {
	Node string
	N    int
}

// Found is the answer of grep_logs or get_surrounding_logs.
type Found struct {
	Run     RunInfo
	Entries []*Entry    // in log_id order
	Matches int         // grep_logs: all matches, shown or not
	Nodes   []NodeCount // grep_logs: matches per node, in order of first match
	Flowed  Range       // the lowest and highest flowed-out log_ids within what was searched
}

// snapshot applies §5.3 and returns the run's held entries in log_id
// order.
func (s *Store) snapshot(sel *Sel) (RunInfo, []*Entry, error) {
	p, err := s.project(sel.Project)
	if err != nil {
		return RunInfo{}, nil, err
	}
	sel.saw(p.name, "")
	p.mu.RLock()
	defer p.mu.RUnlock()
	run, err := p.pick(sel.Run)
	if err != nil {
		return RunInfo{}, nil, err
	}
	sel.saw(p.name, run.id)
	return run.info(), run.heldEntries(), nil
}

// above reports whether a log_id lies above a position, which is any
// integer (§8).
func above(id uint64, pos int64) bool { return pos < 0 || id > uint64(pos) }

// Query holds grep_logs' own parameters.
type Query struct {
	Match     func(*Entry) bool // nil: every entry
	NewerThan *int64            // a position; only entries above it
	Count     int               // the most entries returned
}

// Grep serves grep_logs (§8.3): it searches the run's held entries, above
// NewerThan if given, counts every match, and returns the newest Count of
// them, or with NewerThan the first Count above it. What was searched is
// log_ids 1, or NewerThan + 1, up to the run's last.
func (s *Store) Grep(sel Sel, q Query) (Found, error) {
	run, es, err := s.snapshot(&sel)
	if err != nil {
		return Found{}, err
	}
	f := Found{Run: run}
	from := uint64(1)
	if q.NewerThan != nil {
		i := sort.Search(len(es), func(i int) bool { return above(es[i].id, *q.NewerThan) })
		if *q.NewerThan >= 0 {
			from = uint64(*q.NewerThan) + 1
		}
		f.Flowed = flowedOut(es[i:], from, run.LastID)
		es = es[i:]
	} else {
		f.Flowed = flowedOut(es, from, run.LastID)
	}
	filter := sel.filter()
	var matched []*Entry
	seen := map[string]int{}
	for _, e := range es {
		if !filter(e) || (q.Match != nil && !q.Match(e)) {
			continue
		}
		matched = append(matched, e)
		name := e.node.name
		i, ok := seen[name]
		if !ok {
			i = len(f.Nodes)
			seen[name] = i
			f.Nodes = append(f.Nodes, NodeCount{Node: name})
		}
		f.Nodes[i].N++
	}
	f.Matches = len(matched)
	switch {
	case len(matched) <= q.Count:
		f.Entries = matched
	case q.NewerThan == nil:
		f.Entries = matched[len(matched)-q.Count:]
	default:
		f.Entries = matched[:q.Count]
	}
	return f, nil
}

// FlowedOutError says a log_id was assigned in the run but its entry is
// no longer held (§8.4).
type FlowedOutError struct{ ID uint64 }

func (e *FlowedOutError) Error() string { return fmt.Sprintf("#%d has flowed out", e.ID) }

// NoSuchEntryError says a log_id is above the run's last one (§8.4).
type NoSuchEntryError struct{ ID, Last uint64 }

func (e *NoSuchEntryError) Error() string {
	return fmt.Sprintf("#%d does not exist (last #%d)", e.ID, e.Last)
}

// find returns the entry with the given log_id from either bucket.
func (r *Run) find(id uint64) *Entry {
	g := r.general.view()
	if i := sort.Search(len(g), func(i int) bool { return g[i].id >= id }); i < len(g) && g[i].id == id {
		return g[i]
	}
	return r.kept[id]
}

// Detail serves get_log_detail.
func (s *Store) Detail(project, runID string, id uint64) (RunInfo, *Entry, error) {
	return s.DetailOf(Sel{Project: project, Run: runID}, id)
}

// DetailOf is Detail for a selection; only its project and run are used.
func (s *Store) DetailOf(sel Sel, id uint64) (RunInfo, *Entry, error) {
	p, err := s.project(sel.Project)
	if err != nil {
		return RunInfo{}, nil, err
	}
	sel.saw(p.name, "")
	p.mu.RLock()
	defer p.mu.RUnlock()
	run, err := p.pick(sel.Run)
	if err != nil {
		return RunInfo{}, nil, err
	}
	sel.saw(p.name, run.id)
	e := run.find(id)
	if e == nil {
		if id > run.lastID {
			return RunInfo{}, nil, &NoSuchEntryError{id, run.lastID}
		}
		return RunInfo{}, nil, &FlowedOutError{id}
	}
	return run.info(), e, nil
}

// Surrounding serves get_surrounding_logs (§8.5): from the held entries
// that match the filters, the entry at the position around if there is
// one, the before entries with the highest log_ids below it and the after
// entries with the lowest log_ids above it, in log_id order. What was
// searched is from the lowest entry returned below the position (1 if
// fewer than before were found) to the highest returned above it (the
// run's last if fewer than after were found).
func (s *Store) Surrounding(sel Sel, around int64, before, after int) (Found, error) {
	run, es, err := s.snapshot(&sel)
	if err != nil {
		return Found{}, err
	}
	filter := sel.filter()
	var match []*Entry
	for _, e := range es {
		if filter(e) {
			match = append(match, e)
		}
	}
	// match[lo:at] lie below the position, match[up:hi] above it.
	at := sort.Search(len(match), func(i int) bool { return around <= 0 || match[i].id >= uint64(around) })
	up := at
	if at < len(match) && around > 0 && match[at].id == uint64(around) {
		up = at + 1
	}
	lo, hi := at-before, up+after
	if before > at {
		lo = 0
	}
	if after > len(match)-up {
		hi = len(match)
	}

	// The position itself bounds the search on a side where no entries
	// were asked for.
	from, to := uint64(1), run.LastID
	switch {
	case at-lo < before:
	case before > 0:
		from = match[lo].id
	case around > 0:
		from = uint64(around)
	}
	switch {
	case hi-up < after:
	case after > 0:
		to = match[hi-1].id
	case around < 1:
		to = 0
	case uint64(around) < to:
		to = uint64(around)
	}
	return Found{Run: run, Entries: match[lo:hi], Flowed: flowedOut(es, from, to)}, nil
}

// Wait serves wait_for_log. A named project not yet held is created.
// With an empty run_id the target is the latest run unless it is closed
// or the project has no run yet, in which case it is the next run of any
// kind to start. Entries already in the target are searched first, then
// new arrivals in log_id order. No lock is held while waiting.
func (s *Store) Wait(ctx context.Context, sel Sel, match func(*Entry) bool, timeout time.Duration) (RunInfo, *Entry, error) {
	p, err := s.named(sel.Project)
	if err != nil {
		return RunInfo{}, nil, err
	}
	sel.saw(p.name, "")
	var target *Run
	after := -1 // with no target yet: wait for a run started after this one
	p.mu.RLock()
	if sel.Run != "" {
		target, err = p.pick(sel.Run)
	} else if n := len(p.runs); n > 0 {
		if latest := p.runs[n-1]; latest.closed() {
			after = latest.order
		} else {
			target = latest
		}
	}
	p.mu.RUnlock()
	if err != nil {
		return RunInfo{}, nil, err
	}

	timer := time.NewTimer(timeout)
	defer timer.Stop()
	f := sel.filter()
	var cursor uint64
	for {
		p.mu.RLock()
		if p.released {
			// The project was released while waiting: go on with the
			// project of that name, whose runs all start from now.
			p.mu.RUnlock()
			if p, err = s.named(p.name); err != nil {
				return RunInfo{}, nil, err
			}
			target, after, cursor = nil, -1, 0
			sel.saw(p.name, "")
			continue
		}
		if target == nil {
			for _, r := range p.runs {
				if r.order > after {
					target = r
					break
				}
			}
		}
		var fresh []*Entry
		var info RunInfo
		if target != nil {
			g := target.general.view()
			if cursor == 0 {
				// Entries already in the run: all held ones (§4.3).
				g = target.heldEntries()
			}
			i := sort.Search(len(g), func(i int) bool { return g[i].id > cursor })
			fresh = append(fresh, g[i:]...)
			info = target.info()
			sel.saw(p.name, target.id)
		}
		ch := p.notify
		p.waiters.Add(1)
		p.mu.RUnlock()

		for _, e := range fresh {
			cursor = e.id
			if f(e) && match(e) {
				p.waiters.Add(-1)
				return info, e, nil
			}
		}
		select {
		case <-ch:
			p.waiters.Add(-1)
		case <-timer.C:
			p.waiters.Add(-1)
			return info, nil, nil
		case <-ctx.Done():
			p.waiters.Add(-1)
			return info, nil, ctx.Err()
		}
	}
}
