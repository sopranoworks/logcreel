// Package store holds LogCreel's in-memory state: projects, runs, entries
// the two buckets of each project and its traps.
package store

import (
	"encoding/json"
	"fmt"
	"runtime/debug"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/sopranoworks/logcreel/internal/config"
)

// DefaultProject receives logs that carry no project_id.
const DefaultProject = "default"

// ownNode is the node of entries LogCreel adds itself (§4.5).
const ownNode = "logcreel"

// headBytes is how much of a rejected line is quoted in its ERROR entry.
const headBytes = 200

// Boundary kinds of a run.
const (
	BoundaryAuto     = "auto"
	BoundaryManual   = "manual"
	BoundaryExternal = "external"
)

// Store is the whole daemon's state.
type Store struct {
	st       config.Storage
	maxTraps int // traps.max_per_run (§8.6)
	mapper   *mapper
	builtin  *mapper
	now      func() time.Time

	mu       sync.RWMutex
	projects map[string]*Project
	// The last run number and trap number of every project that has
	// been released: a project created again under that name goes on
	// from them (§4.1). Kept until the daemon stops.
	numbers map[string]numbers

	total   atomic.Int64 // bytes of live entries, each counted once
	evictMu sync.Mutex
	connSeq atomic.Uint64

	freeOSMemory func()
	freeMinBytes int64
}

// New creates an empty store.
func New(cfg *config.Config) *Store {
	return &Store{
		st:           cfg.Storage,
		maxTraps:     cfg.Traps.MaxPerRun,
		mapper:       newMapper(cfg.Mapping),
		builtin:      newMapper(config.DefaultMapping()),
		now:          time.Now,
		projects:     map[string]*Project{},
		numbers:      map[string]numbers{},
		freeOSMemory: debug.FreeOSMemory,
		freeMinBytes: 1 << 20,
	}
}

// TotalBytes is the number of bytes of live entries in the daemon.
func (s *Store) TotalBytes() int64 { return s.total.Load() }

// MaxLineBytes is the largest line that is read whole (§4.5).
func (s *Store) MaxLineBytes() int { return int(s.st.GeneralBucketBytes) }

// numbers is what a release does not take from a project (§4.1): the
// number of its last run of the automatic sequence and of its last
// trap.
type numbers struct{ run, trap int }

// Project is one project: a general bucket, an error bucket, its runs
// and its traps (§4.1).
type Project struct {
	s    *Store
	name string

	mu       sync.RWMutex
	released bool

	runs  []*Run // in start order
	byID  map[string]*Run
	cur   *Run // latest run of the automatic sequence
	autoN int  // number of that run; never reused, a release included (§5.2)

	general  deque[*Entry]
	genBytes int64
	errors   deque[*errRec]
	errBytes int64

	live       int       // live entries
	emptySince time.Time // since when the project has held no entries
	lastUpdate atomic.Int64

	// The traps waiting for the next run, in id order. A trap that has
	// a run is held by that run (Run.traps); all are kept until the
	// project is released (§8.6).
	waiting []*trap
	trapN   int // number of the last trap set; never reused, a release included (§8.6)

	conns map[*Conn]*membership
}

// empty reports whether the project holds no entries. Traps do not keep
// a project held (§4.1).
func (p *Project) empty() bool { return p.live == 0 }

// Run is one box of logs within a project (§5).
type Run struct {
	p        *Project
	id       string
	label    string
	started  time.Time
	boundary string
	order    int

	lastID  uint64
	members int // open connections that belong to this run

	general deque[*Entry]
	kept    map[uint64]*Entry // entries the error bucket references
	held    int               // live entries

	nodes map[string]*node

	traps []*trap // the run's traps, in id order; at most traps.max_per_run
}

type node struct {
	name    string
	recent  deque[*Entry] // last context_before entries still in the general bucket
	pending []*errRec     // errors still collecting context_after
}

// errRec is one error in the error bucket with its context references.
type errRec struct {
	e    *Entry
	ctx  []*Entry
	need int // context_after entries still to come
	gone bool
}

type membership struct {
	run  *Run
	auto bool // has delivered a log without run_id for this project
}

// Conn is one TCP connection. Its methods are called from the
// connection's own goroutine.
type Conn struct {
	s        *Store
	name     string
	remote   string
	projects map[*Project]struct{}

	lastProject string
	lastRun     *Run
}

// OpenConn registers a new connection.
func (s *Store) OpenConn(remote string) *Conn {
	n := s.connSeq.Add(1)
	return &Conn{
		s:        s,
		name:     "conn-" + strconv.FormatUint(n, 10),
		remote:   remote,
		projects: map[*Project]struct{}{},
	}
}

// Name is the connection's display name, conn-<n>.
func (c *Conn) Name() string { return c.name }

// Close ends the connection's membership of every project it delivered to.
func (c *Conn) Close() {
	for p := range c.projects {
		p.mu.Lock()
		if m := p.conns[c]; m != nil {
			if m.run != nil {
				m.run.members--
			}
			delete(p.conns, c)
		}
		p.mu.Unlock()
	}
	c.projects = map[*Project]struct{}{}
}

// Receive handles one complete non-empty line.
func (c *Conn) Receive(line []byte) {
	s := c.s
	if !json.Valid(line) {
		s.reject(c, "not valid JSON", len(line), line)
		return
	}
	raw := string(line)
	pr, ok := s.mapper.parse(raw)
	if !ok {
		s.reject(c, "not a JSON object", len(line), line)
		return
	}
	now := s.now()
	cv := s.mapper.convert(raw, &pr, c.name, now)
	if size := cv.size(); size > s.st.GeneralBucketBytes {
		s.reject(c, fmt.Sprintf("larger than general_bucket_bytes (%d) after conversion (%d bytes)",
			s.st.GeneralBucketBytes, size), len(line), line)
		return
	}
	name := pr.project
	if name == "" {
		name = DefaultProject
	}
	p := s.lockProject(name, now)
	p.expire(now)
	run := p.route(c, pr.run, now)
	p.insert(run, cv, now)
	p.mu.Unlock()
	c.lastProject, c.lastRun = p.name, run
	s.enforceGlobal()
}

// TooLarge handles a line longer than general_bucket_bytes; head is its
// beginning, the only part that was kept.
func (c *Conn) TooLarge(total int, head []byte) {
	c.s.reject(c, fmt.Sprintf("larger than general_bucket_bytes (%d)", c.s.st.GeneralBucketBytes), total, head)
}

// reject adds LogCreel's own ERROR entry in place of a line that was not
// stored.
func (s *Store) reject(c *Conn, reason string, nbytes int, head []byte) {
	if len(head) > headBytes {
		head = head[:headBytes]
	}
	now := s.now()
	line, _ := json.Marshal(struct {
		TS    string `json:"@timestamp"`
		Level string `json:"log.level"`
		Msg   string `json:"message"`
		Node  string `json:"logcreel.node"`
	}{
		TS:    now.Format(time.RFC3339Nano),
		Level: "ERROR",
		Msg: fmt.Sprintf("LogCreel did not store a line: %s; %d bytes; connection %s (%s); head: %s",
			reason, nbytes, c.name, c.remote, strings.ToValidUTF8(string(head), "�")),
		Node: ownNode,
	})
	raw := string(line)
	pr, _ := s.builtin.parse(raw)
	cv := s.builtin.convert(raw, &pr, ownNode, now)

	name := c.lastProject
	if name == "" {
		name = DefaultProject
	}
	p := s.lockProject(name, now)
	p.expire(now)
	run := c.lastRun
	if run == nil || run.p != p {
		if p.cur == nil {
			p.newAutoRun(BoundaryAuto, "", now)
		}
		run = p.cur
	}
	p.insert(run, cv, now)
	p.mu.Unlock()
	s.enforceGlobal()
}

// lockProject returns the named project, created if needed, with its
// write lock held.
func (s *Store) lockProject(name string, now time.Time) *Project {
	for {
		s.mu.RLock()
		p := s.projects[name]
		s.mu.RUnlock()
		if p == nil {
			s.mu.Lock()
			if p = s.projects[name]; p == nil {
				// A name held before goes on from its last run and
				// trap numbers (§4.1).
				last := s.numbers[name]
				p = &Project{
					s:          s,
					name:       strings.Clone(name),
					byID:       map[string]*Run{},
					conns:      map[*Conn]*membership{},
					emptySince: now,
					autoN:      last.run,
					trapN:      last.trap,
				}
				s.projects[name] = p
			}
			s.mu.Unlock()
		}
		p.mu.Lock()
		if !p.released {
			return p
		}
		p.mu.Unlock()
	}
}

func (p *Project) newRun(id, label, boundary string, now time.Time) *Run {
	r := &Run{
		p:        p,
		id:       id,
		label:    label,
		started:  now,
		boundary: boundary,
		order:    len(p.runs),
		kept:     map[uint64]*Entry{},
		nodes:    map[string]*node{},
	}
	p.runs = append(p.runs, r)
	p.byID[id] = r
	// The traps waiting for the next run take this one (§8.6).
	for _, t := range p.waiting {
		t.run = r
	}
	r.traps, p.waiting = p.waiting, nil
	return r
}

func (p *Project) newAutoRun(boundary, label string, now time.Time) *Run {
	p.autoN++
	p.cur = p.newRun("r"+strconv.Itoa(p.autoN), label, boundary, now)
	return p.cur
}

// closed reports §5.2: the run has received entries and no open
// connection belongs to it.
func (r *Run) closed() bool { return r.lastID > 0 && r.members == 0 }

// route decides the run a log from c goes to and moves the connection to
// it (§5.1, §5.2).
func (p *Project) route(c *Conn, runID string, now time.Time) *Run {
	m := p.conns[c]
	if m == nil {
		m = &membership{}
		p.conns[c] = m
		c.projects[p] = struct{}{}
	}
	var run *Run
	if runID != "" {
		id := "ext:" + runID
		if run = p.byID[id]; run == nil {
			run = p.newRun(id, "", BoundaryExternal, now)
		}
	} else {
		if !m.auto {
			others := false
			for oc, om := range p.conns {
				if oc != c && om.auto {
					others = true
					break
				}
			}
			if !others && (p.cur == nil || p.cur.lastID > 0) {
				p.newAutoRun(BoundaryAuto, "", now)
			}
			m.auto = true
		}
		run = p.cur
	}
	if m.run != run {
		if m.run != nil {
			m.run.members--
		}
		m.run = run
		run.members++
	}
	return run
}

// insert stores one converted entry in run. The project lock is held
// for writing.
func (p *Project) insert(run *Run, cv converted, now time.Time) {
	st := &p.s.st
	size := cv.size()
	if size > st.GeneralBucketBytes {
		// Only an entry of LogCreel's own can come here: Receive
		// rejects a received one of this size (§4.5).
		return
	}
	for p.genBytes+size > st.GeneralBucketBytes && p.general.len() > 0 {
		p.dropGeneralFront()
	}

	nd := run.nodes[cv.node]
	if nd == nil {
		nd = &node{name: strings.Clone(cv.node)}
		run.nodes[nd.name] = nd
	}

	run.lastID++
	e := &Entry{
		id: run.lastID, arrival: now.UnixNano(), ts: cv.ts, level: cv.level, node: nd,
		service: cv.service, trace: cv.trace, headline: cv.headline, text: cv.text, run: run,
	}
	rank := levelRank(cv.level)

	e.inGeneral = true
	p.general.push(e)
	run.general.push(e)
	p.genBytes += size
	p.live++
	run.held++
	p.s.total.Add(size)

	// This entry is context_after for the node's errors still collecting.
	if len(nd.pending) > 0 {
		keep := nd.pending[:0]
		for _, r := range nd.pending {
			if r.gone {
				continue
			}
			p.addContext(r, e)
			r.need--
			if r.need > 0 {
				keep = append(keep, r)
			}
		}
		for i := len(keep); i < len(nd.pending); i++ {
			nd.pending[i] = nil
		}
		nd.pending = keep
	}

	if rank >= RankWarn && size <= st.ErrorBucketBytes {
		for p.errBytes+size > st.ErrorBucketBytes && p.errors.len() > 0 && e.errRefs == 0 {
			p.dropErrorFront()
		}
		r := &errRec{e: e, need: st.ContextAfter}
		p.errors.push(r)
		p.ref(e)
		for i := nd.recent.len() - 1; i >= 0; i-- {
			if !p.addContext(r, nd.recent.at(i)) {
				break
			}
		}
		if r.need > 0 {
			nd.pending = append(nd.pending, r)
		}
	}

	nd.recent.push(e)
	for nd.recent.len() > st.ContextBefore {
		nd.recent.pop()
	}

	// The entry is matched against the traps of its run, caught or not;
	// the traps of other runs are not visited (§10).
	for _, t := range run.traps {
		t.offer(e)
	}

	p.emptySince = time.Time{}
	p.lastUpdate.Store(now.UnixNano())
}

// addContext makes the error bucket reference x as context of r, removing
// older errors to make room. It reports false if x does not fit even with
// r the oldest error left.
func (p *Project) addContext(r *errRec, x *Entry) bool {
	if x.errRefs == 0 {
		for p.errBytes+x.size() > p.s.st.ErrorBucketBytes {
			if p.errors.len() == 0 || p.errors.front() == r {
				return false
			}
			p.dropErrorFront()
		}
	}
	p.ref(x)
	r.ctx = append(r.ctx, x)
	return true
}

func (p *Project) ref(x *Entry) {
	x.errRefs++
	if x.errRefs == 1 {
		p.errBytes += x.size()
		x.run.kept[x.id] = x
	}
}

func (p *Project) unref(x *Entry) {
	x.errRefs--
	if x.errRefs == 0 {
		p.errBytes -= x.size()
		delete(x.run.kept, x.id)
		if !x.inGeneral {
			p.free(x)
		}
	}
}

// free accounts for an entry neither bucket references any more.
func (p *Project) free(x *Entry) {
	p.live--
	x.run.held--
	p.s.total.Add(-x.size())
	if p.empty() {
		p.emptySince = p.s.now()
	}
}

// dropGeneralFront removes the oldest entry from the general bucket.
func (p *Project) dropGeneralFront() {
	e := p.general.pop()
	e.run.general.pop()
	p.genBytes -= e.size()
	e.inGeneral = false
	if nd := e.node; nd.recent.len() > 0 && nd.recent.front() == e {
		nd.recent.pop()
	}
	if e.errRefs == 0 {
		p.free(e)
	}
}

// dropErrorFront removes the oldest error from the error bucket and
// releases its context references.
func (p *Project) dropErrorFront() {
	r := p.errors.pop()
	r.gone = true
	p.unref(r.e)
	for _, x := range r.ctx {
		p.unref(x)
	}
	r.ctx = nil
}

// expire applies both TTLs. The project lock is held for writing.
func (p *Project) expire(now time.Time) {
	st := &p.s.st
	cut := now.Add(-time.Duration(st.GeneralTTL)).UnixNano()
	for p.general.len() > 0 && p.general.front().arrival <= cut {
		p.dropGeneralFront()
	}
	cut = now.Add(-time.Duration(st.ErrorTTL)).UnixNano()
	for p.errors.len() > 0 && p.errors.front().e.arrival <= cut {
		p.dropErrorFront()
	}
}

// enforceGlobal removes entries, least recently updated project first,
// until the daemon is within global_limit_bytes.
func (s *Store) enforceGlobal() {
	limit := s.st.GlobalLimitBytes
	if s.total.Load() <= limit {
		return
	}
	s.evictMu.Lock()
	before := s.total.Load()
	s.mu.RLock()
	ps := make([]*Project, 0, len(s.projects))
	for _, p := range s.projects {
		ps = append(ps, p)
	}
	s.mu.RUnlock()
	sort.Slice(ps, func(i, j int) bool { return ps[i].lastUpdate.Load() < ps[j].lastUpdate.Load() })
	for _, p := range ps {
		if s.total.Load() <= limit {
			break
		}
		p.mu.Lock()
		for s.total.Load() > limit && p.general.len() > 0 {
			p.dropGeneralFront()
		}
		for s.total.Load() > limit && p.errors.len() > 0 {
			p.dropErrorFront()
		}
		p.mu.Unlock()
	}
	freed := before - s.total.Load()
	s.evictMu.Unlock()
	if s.largeRelease(freed, before) {
		go s.freeOSMemory()
	}
}

func (s *Store) largeRelease(freed, before int64) bool {
	return freed >= s.freeMinBytes && freed*4 >= before
}

// Sweep applies the TTLs to every project and releases projects that have
// held no entries for empty_project_release, their runs and traps with
// them; the last run and trap numbers of a released project are kept
// (§4.1).
func (s *Store) Sweep() {
	now := s.now()
	before := s.total.Load()
	s.mu.RLock()
	ps := make([]*Project, 0, len(s.projects))
	for _, p := range s.projects {
		ps = append(ps, p)
	}
	s.mu.RUnlock()
	released := false
	for _, p := range ps {
		p.mu.Lock()
		p.expire(now)
		stale := p.empty() && !p.emptySince.IsZero() &&
			now.Sub(p.emptySince) >= time.Duration(s.st.EmptyProjectRelease)
		p.mu.Unlock()
		if !stale {
			continue
		}
		s.mu.Lock()
		p.mu.Lock()
		if p.empty() && !p.released && s.projects[p.name] == p {
			p.released = true
			// The runs, traps and entries go with the project; its
			// last run and trap numbers stay (§4.1).
			s.numbers[p.name] = numbers{run: p.autoN, trap: p.trapN}
			delete(s.projects, p.name)
			released = true
		}
		p.mu.Unlock()
		s.mu.Unlock()
	}
	if released || s.largeRelease(before-s.total.Load(), before) {
		s.freeOSMemory()
	}
}
