package store

import (
	"context"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sopranoworks/logcreel/internal/config"
)

type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *clock) advance(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

func newTest(mutate func(*config.Config)) (*Store, *clock) {
	cfg := config.Default()
	if mutate != nil {
		mutate(cfg)
	}
	s := New(cfg)
	c := &clock{t: time.Date(2026, 11, 19, 12, 0, 0, 0, time.UTC)}
	s.now = c.now
	return s, c
}

func line(project, node, level, msg string) string {
	return fmt.Sprintf(`{"logcreel.project":%q,"logcreel.node":%q,"log.level":%q,"message":%q}`, project, node, level, msg)
}

func idsOf(es []*Entry) string {
	var b strings.Builder
	for i, e := range es {
		if i > 0 {
			b.WriteByte(' ')
		}
		fmt.Fprint(&b, e.ID())
	}
	return b.String()
}

func logs(t *testing.T, s *Store, project string) string {
	t.Helper()
	f, err := s.Grep(Sel{Project: project}, Query{Count: 1000})
	if err != nil {
		return "error: " + err.Error()
	}
	return idsOf(f.Entries)
}

// generalIDs lists what the project's general bucket holds, applying
// expiry as an access does.
func generalIDs(s *Store, project string) string {
	p, err := s.project(project)
	if err != nil {
		return "error: " + err.Error()
	}
	p.mu.RLock()
	defer p.mu.RUnlock()
	return idsOf(p.general.view())
}

// heldBytes is the size of the held entries of the project's latest
// run, each measured as §4.2 says: its text plus its headline.
func heldBytes(t *testing.T, s *Store, project string) int64 {
	t.Helper()
	f, err := s.Grep(Sel{Project: project}, Query{Count: 1 << 20})
	if err != nil {
		t.Fatal(err)
	}
	var sum int64
	for _, e := range f.Entries {
		sum += int64(len(e.Text()) + len(e.Headline()))
	}
	return sum
}

func errs(t *testing.T, s *Store, project string) string {
	t.Helper()
	f, err := s.Grep(Sel{Project: project}, Query{Count: 1000, Match: func(e *Entry) bool { return e.Rank() >= RankWarn }})
	if err != nil {
		return "error: " + err.Error()
	}
	return idsOf(f.Entries)
}

// §4.3: an entry leaves the general bucket general_ttl after its arrival
// and an error leaves the error bucket error_ttl after its arrival, with
// its context; expiry is applied on access and by the sweep.
func TestTTLFromArrival(t *testing.T) {
	s, c := newTest(func(cfg *config.Config) {
		cfg.Storage.GeneralTTL = config.Duration(time.Hour)
		cfg.Storage.ErrorTTL = config.Duration(6 * time.Hour)
	})
	conn := s.OpenConn("test")
	conn.Receive([]byte(line("p", "n", "INFO", "context")))
	c.advance(10 * time.Minute)
	conn.Receive([]byte(line("p", "n", "ERROR", "failure")))
	c.advance(10 * time.Minute)
	conn.Receive([]byte(line("p", "n", "INFO", "later")))

	c.advance(40*time.Minute - time.Nanosecond) // #1 is 1h - 1ns old
	if got := logs(t, s, "p"); got != "1 2 3" {
		t.Errorf("before general_ttl: %q", got)
	}
	c.advance(time.Nanosecond)
	if got := generalIDs(s, "p"); got != "2 3" || logs(t, s, "p") != "1 2 3" { // applied on access, no sweep
		t.Errorf("at general_ttl of #1: the general bucket holds %q, held %q", got, logs(t, s, "p"))
	}
	c.advance(20 * time.Minute)
	if got := generalIDs(s, "p"); got != "" || logs(t, s, "p") != "1 2 3" {
		t.Errorf("after general_ttl of all: the general bucket holds %q, held %q", got, logs(t, s, "p"))
	}
	// The error and its context are still held by the error bucket.
	if got := errs(t, s, "p"); got != "2" {
		t.Errorf("errors: %q", got)
	}
	if f, err := s.Surrounding(Sel{Project: "p"}, 2, 30, 5); err != nil || idsOf(f.Entries) != "1 2 3" {
		t.Errorf("context: %q, %v", idsOf(f.Entries), err)
	}
	if got, want := s.TotalBytes(), heldBytes(t, s, "p"); got != want || want == 0 {
		t.Errorf("total bytes %d, the three entries held are %d", got, want)
	}

	c.advance(4*time.Hour + 50*time.Minute - time.Nanosecond) // the error is 6h - 1ns old
	s.Sweep()
	if got := errs(t, s, "p"); got != "2" {
		t.Errorf("before error_ttl: %q", got)
	}
	c.advance(time.Nanosecond)
	s.Sweep() // applied by the sweep
	if got := s.TotalBytes(); got != 0 {
		t.Errorf("after error_ttl %d bytes are still held", got)
	}
	if _, _, err := s.Detail("p", "", 1); err == nil || err.Error() != "#1 has flowed out" {
		t.Errorf("context after error_ttl: %v", err)
	}
}

// §4.1: a project that has held no entries for empty_project_release is
// released entirely; §4.3: the daemon then calls debug.FreeOSMemory.
func TestEmptyProjectReleaseAndFreeOSMemory(t *testing.T) {
	s, c := newTest(func(cfg *config.Config) {
		cfg.Storage.GeneralTTL = config.Duration(time.Hour)
		cfg.Storage.EmptyProjectRelease = config.Duration(30 * time.Minute)
	})
	var freed atomic.Int32
	s.freeOSMemory = func() { freed.Add(1) }

	conn := s.OpenConn("test")
	conn.Receive([]byte(line("p", "n", "INFO", "only entry")))
	c.advance(time.Hour)
	s.Sweep() // the project is empty from now
	if got := s.Projects(); len(got) != 1 {
		t.Fatalf("projects = %v", got)
	}
	c.advance(30*time.Minute - time.Second)
	s.Sweep()
	if got := s.Projects(); len(got) != 1 {
		t.Fatalf("released early: %v", got)
	}
	if freed.Load() != 0 {
		t.Errorf("FreeOSMemory called %d times before any large release", freed.Load())
	}
	c.advance(time.Second)
	s.Sweep()
	if got := s.Projects(); len(got) != 0 {
		t.Fatalf("not released: %v", got)
	}
	if freed.Load() != 1 {
		t.Errorf("FreeOSMemory called %d times after releasing a project, want 1", freed.Load())
	}

	// The open connection delivers again: a new project, starting at r1.
	conn.Receive([]byte(line("p", "n", "INFO", "again")))
	if runs, err := s.ListRuns("p"); err != nil || len(runs) != 1 || len(runs[0]) != 1 || runs[0][0].ID != "r1" || runs[0][0].LastID != 1 {
		t.Errorf("after re-creation: %+v, %v", runs, err)
	}

	// A project that receives again before the delay is kept.
	c.advance(time.Hour)
	s.Sweep()
	c.advance(29 * time.Minute)
	conn.Receive([]byte(line("p", "n", "INFO", "in time")))
	c.advance(29 * time.Minute)
	s.Sweep()
	if got := s.Projects(); len(got) != 1 {
		t.Errorf("released although it received in time: %v", got)
	}
}

// §4.3: a sweep that frees a large share calls debug.FreeOSMemory.
func TestFreeOSMemoryAfterLargeSweep(t *testing.T) {
	s, c := newTest(func(cfg *config.Config) { cfg.Storage.GeneralTTL = config.Duration(time.Hour) })
	var freed atomic.Int32
	s.freeOSMemory = func() { freed.Add(1) }
	conn := s.OpenConn("test")
	big := line("p", "n", "INFO", strings.Repeat("x", 64<<10))
	for i := 0; i < 40; i++ { // about 2.5 MiB
		conn.Receive([]byte(big))
	}
	c.advance(30 * time.Minute)
	for i := 0; i < 200; i++ {
		conn.Receive([]byte(line("p", "n", "INFO", "small")))
	}
	s.Sweep()
	if freed.Load() != 0 {
		t.Fatalf("FreeOSMemory called with nothing freed")
	}
	c.advance(30 * time.Minute) // the large entries expire, the small stay
	s.Sweep()
	if freed.Load() != 1 {
		t.Errorf("FreeOSMemory called %d times after a large sweep, want 1", freed.Load())
	}
	c.advance(30 * time.Minute) // a small release
	conn.Receive([]byte(big))
	s.Sweep()
	if freed.Load() != 1 {
		t.Errorf("FreeOSMemory called for a small release")
	}
}

// §4.2: an entry is its columns and its text and nothing else; the
// received JSON is not kept, and every byte count is the length of the
// text plus the length of the headline.
func TestEntryIsColumnsAndTextOnly(t *testing.T) {
	// By inspection of the type: the columns, the text, and the three
	// fields that say where the entry is and which bucket references it.
	want := []string{
		"id uint64", "arrival int64", "ts int64", "level string", "node *store.node",
		"service string", "trace string", "headline string", "text string",
		"run *store.Run", "inGeneral bool", "errRefs int32",
	}
	typ := reflect.TypeOf(Entry{})
	var got []string
	for i := 0; i < typ.NumField(); i++ {
		got = append(got, typ.Field(i).Name+" "+typ.Field(i).Type.String())
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Entry has fields\n%q\nwant\n%q", got, want)
	}

	s, _ := newTest(nil)
	conn := s.OpenConn("test")
	raw := `{"@timestamp":"2026-11-19T12:00:01.234Z","logcreel.project":"p","logcreel.node":"n","log.level":"ERROR",` +
		`"message":"plain message","log.logger":"com.example.A","service.name":"orders","trace.id":"t-1",` +
		`"error.type":"java.lang.Error","error.stack_trace":"java.lang.Error: x\n\tat a.B.c(B.java:1)\n","labels":{"tenant":"acme"}}`
	conn.Receive([]byte(raw))
	conn.Receive([]byte(line("p", "n", "INFO", "second")))
	conn.Receive([]byte("not json"))
	_, e, err := s.Detail("p", "", 1)
	if err != nil {
		t.Fatal(err)
	}
	stamp := time.Date(2026, 11, 19, 12, 0, 1, 234e6, time.UTC).Local()
	wantText := stamp.Format("2006-01-02 15:04:05.000") + " ERROR n orders\n" +
		"plain message\n" +
		"java.lang.Error: x\n\tat a.B.c(B.java:1)\n" +
		"log.logger=com.example.A\ntrace.id=t-1\nlabels.tenant=acme"
	if e.Text() != wantText {
		t.Errorf("text =\n%s\nwant\n%s", e.Text(), wantText)
	}
	if want := stamp.Format("15:04:05.000") + " ERROR n  plain message  ! java.lang.Error"; e.Headline() != want {
		t.Errorf("headline = %q, want %q", e.Headline(), want)
	}
	if e.Level() != "ERROR" || e.Rank() != RankError || e.Node() != "n" || e.Service() != "orders" ||
		e.TraceID() != "t-1" || !e.Time().Equal(stamp) || e.ID() != 1 {
		t.Errorf("columns: %s %d %s %s %s %s #%d", e.Level(), e.Rank(), e.Node(), e.Service(), e.TraceID(), e.Time(), e.ID())
	}
	// Nothing of the JSON is left: no quoted key, no brace.
	for _, part := range []string{`"message"`, `{`, `"labels"`} {
		if strings.Contains(e.Text(), part) || strings.Contains(e.Headline(), part) {
			t.Errorf("the entry still carries %s of the received line", part)
		}
	}

	// The byte accounting: the daemon's total and the general bucket's
	// count are the sum of text and headline lengths of what is held.
	f, err := s.Grep(Sel{Project: "p"}, Query{Count: 1000})
	if err != nil || len(f.Entries) != 3 {
		t.Fatalf("held %d entries, err %v", len(f.Entries), err)
	}
	var sum int64
	for _, x := range f.Entries {
		sum += int64(len(x.Text()) + len(x.Headline()))
	}
	p, _ := s.project("p")
	p.mu.RLock()
	gen := p.genBytes
	p.mu.RUnlock()
	if s.TotalBytes() != sum || gen != sum {
		t.Errorf("total %d, general bucket %d; the texts and headlines held are %d bytes", s.TotalBytes(), gen, sum)
	}
}

// §4.2: log_id is monotonic within its run and never reused.
func TestLogIDNeverReused(t *testing.T) {
	s, _ := newTest(func(cfg *config.Config) { cfg.Storage.GeneralBucketBytes = 200 })
	conn := s.OpenConn("test")
	for i := 0; i < 50; i++ {
		conn.Receive([]byte(line("p", "n", "INFO", "m")))
	}
	f, err := s.Grep(Sel{}, Query{Count: 100})
	info, es := f.Run, f.Entries
	if err != nil || info.LastID != 50 || len(es) == 0 || es[len(es)-1].ID() != 50 || es[0].ID() < 48 {
		t.Errorf("last %d, held %q, %v", info.LastID, idsOf(es), err)
	}
}

// §3: literal dotted key first, then the nested path; empty values count
// as absent.
func TestMapperLookup(t *testing.T) {
	mp := newMapper(config.DefaultMapping())
	for _, c := range []struct{ raw, project, node, run string }{
		{`{"logcreel.project":"lit","logcreel.node":"n1"}`, "lit", "n1", ""},
		{`{"logcreel":{"project":"nested","node":"n2","run":"x"}}`, "nested", "n2", "x"},
		{`{"logcreel.project":"lit","logcreel":{"project":"nested"}}`, "lit", "", ""},
		{`{"logcreel.project":"","logcreel":{"project":"nested"}}`, "nested", "", ""},
		{`{"logcreel.project":null,"projectId":"second"}`, "second", "", ""},
		{`{ "project" : { "id" : "third" } , "nodeId" : "a\"b" }`, "third", `a"b`, ""},
		{`{"message":"no ids","logcreel.run":""}`, "", "", ""},
		{`{"x":{"logcreel.project":"deep"},"y":["logcreel.node",{"logcreel.node":"no"}],"z":"\"logcreel.run\":\"no\""}`, "", "", ""},
	} {
		p, ok := mp.parse(c.raw)
		if !ok || p.project != c.project || p.node != c.node || p.run != c.run {
			t.Errorf("%s: project %q node %q run %q ok %v", c.raw, p.project, p.node, p.run, ok)
		}
	}
	for _, raw := range []string{`[1,2]`, `"text"`, `42`, `null`} {
		if _, ok := mp.parse(raw); ok {
			t.Errorf("%s accepted as an object", raw)
		}
	}
}

// §10: a blocked Wait holds no lock: receipt and queries proceed, and
// cancellation ends it.
func TestWaitHoldsNoLock(t *testing.T) {
	s, _ := newTest(nil)
	conn := s.OpenConn("test")
	conn.Receive([]byte(line("p", "n", "INFO", "first")))
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, _, err := s.Wait(ctx, Sel{Project: "p"}, func(*Entry) bool { return false }, time.Minute)
		done <- err
	}()
	time.Sleep(50 * time.Millisecond)
	for i := 0; i < 1000; i++ {
		conn.Receive([]byte(line("p", "n", "INFO", "more")))
		if _, err := s.StartNewRun("p", ""); err != nil {
			t.Fatal(err)
		}
	}
	if got := logs(t, s, "p"); got != "" { // the latest run is empty
		t.Errorf("logs = %q", got)
	}
	cancel()
	select {
	case err := <-done:
		if err != context.Canceled {
			t.Errorf("err = %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Wait did not end on cancellation")
	}
}

// §10: receipt on many connections with queries, sweeps and the global
// limit all at once; the byte accounting stays exact.
func TestConcurrentReceiptAndQueries(t *testing.T) {
	s, _ := newTest(func(cfg *config.Config) {
		cfg.Storage.GeneralBucketBytes = 20000
		cfg.Storage.ErrorBucketBytes = 8000
		cfg.Storage.GlobalLimitBytes = 50000
		cfg.Storage.ContextBefore, cfg.Storage.ContextAfter = 3, 2
	})
	s.freeMinBytes = 1
	var wg sync.WaitGroup
	stop := make(chan struct{})
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			conn := s.OpenConn(fmt.Sprint("sender-", g))
			defer conn.Close()
			project := fmt.Sprint("p", g%3)
			for i := 0; i < 2000; i++ {
				level := "INFO"
				if i%7 == 0 {
					level = "ERROR"
				}
				conn.Receive([]byte(line(project, fmt.Sprint("n", g), level, fmt.Sprint("message ", i))))
				if i%500 == 0 {
					conn.Receive([]byte("not json"))
				}
			}
		}()
	}
	var readers sync.WaitGroup
	for g := 0; g < 4; g++ {
		readers.Add(1)
		go func() {
			defer readers.Done()
			for {
				select {
				case <-stop:
					return
				default:
				}
				project := fmt.Sprint("p", g%3)
				s.ListRuns("")
				s.Sweep()
				if f, err := s.Grep(Sel{Project: project}, Query{Count: 5, Match: func(e *Entry) bool { return e.Rank() >= RankWarn }}); err == nil {
					for _, e := range f.Entries {
						s.Surrounding(Sel{Project: project}, int64(e.ID()), 5, 5)
						s.Detail(project, "", e.ID())
					}
				}
				s.Grep(Sel{Project: project}, Query{Count: 10, Match: func(e *Entry) bool { return strings.Contains(e.Text(), "message 1") }})
				ctx, cancel := context.WithTimeout(context.Background(), time.Millisecond)
				s.Wait(ctx, Sel{Project: project}, func(e *Entry) bool { return false }, time.Millisecond)
				cancel()
				if g == 0 {
					s.StartNewRun(project, "")
				}
			}
		}()
	}
	wg.Wait()
	close(stop)
	readers.Wait()

	if got := s.TotalBytes(); got > 50000 {
		t.Errorf("total %d bytes exceeds global_limit_bytes", got)
	}
	// Recount what is held and compare with the counters.
	var total int64
	for _, name := range s.Projects() {
		p := s.projects[name]
		seen := map[*Entry]bool{}
		var gen, errB int64
		for _, e := range p.general.view() {
			gen += e.size()
			seen[e] = true
		}
		kept := map[*Entry]bool{}
		for _, r := range p.errors.view() {
			kept[r.e] = true
			for _, x := range r.ctx {
				kept[x] = true
			}
		}
		for e := range kept {
			errB += e.size()
			seen[e] = true
		}
		if gen != p.genBytes || gen > 20000 {
			t.Errorf("%s: general bucket counts %d bytes, holds %d", name, p.genBytes, gen)
		}
		if errB != p.errBytes || errB > 8000 {
			t.Errorf("%s: error bucket counts %d bytes, holds %d", name, p.errBytes, errB)
		}
		if len(seen) != p.live {
			t.Errorf("%s: %d live entries counted, %d held", name, p.live, len(seen))
		}
		for e := range seen {
			total += e.size()
		}
		for _, r := range p.runs {
			if r.members != 0 {
				t.Errorf("%s %s: %d connections still belong after all closed", name, r.id, r.members)
			}
		}
	}
	if total != s.TotalBytes() {
		t.Errorf("daemon counts %d bytes, holds %d", s.TotalBytes(), total)
	}
}
