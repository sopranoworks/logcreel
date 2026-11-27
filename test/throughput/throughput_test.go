//go:build throughput

package throughput

import (
	"context"
	"fmt"
	"net"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/sopranoworks/logcreel/internal/config"
	"github.com/sopranoworks/logcreel/internal/daemon"
)

const (
	// lineBytes is the length of every line sent, its newline included.
	lineBytes = 300
	// total is the number of lines of one round. With the default
	// general_bucket_bytes (64 MiB) all of them stay held: an entry made
	// from one of these lines is entryBytes bytes (§4.2), so the bucket
	// holds about 220,000 of them.
	total = 200000
	// entryBytes is checked against the daemon's own count below.
	entryBytes = 304
	// covered is how long the sending of one case lasts at least, all
	// its rounds together.
	covered = 3 * time.Second
	// traps is the default traps.max_per_run.
	traps = 32

	project = "throughput"
)

// line builds the i-th line of a node: a JSON object of the shape the
// recommended Log4j2 template sends, padded to lineBytes.
func line(node string, i int) []byte {
	head := fmt.Sprintf(`{"@timestamp":"2026-11-27T12:00:01.234Z","log.level":"INFO","message":"Order %07d accepted for customer 4711, 3 items, total 42.00 EUR `, i)
	tail := fmt.Sprintf(`","log.logger":"com.example.shop.OrderService","process.thread.name":"http-nio-8080-exec-7","logcreel.project":"%s","logcreel.node":"%s"}`+"\n", project, node)
	pad := lineBytes - len(head) - len(tail)
	if pad < 0 {
		panic("the line is longer than lineBytes")
	}
	return []byte(head + strings.Repeat("x", pad) + tail)
}

var lastRE = regexp.MustCompile(`  (\d+) entries  last #(\d+)  `)

// TestThroughput sends total lines of lineBytes bytes over TCP to a
// daemon with the default configuration and measures the time from the
// first line sent until list_runs shows all of them held: from one
// connection and from four at once, each with no trap and with 32 regex
// traps on the run that no line matches, so that every line is matched
// against all 32.
//
// One round cannot last several seconds: the default general bucket
// holds no more than about 220,000 of these lines, and they are held in
// well under a second. A case is therefore several rounds, each on a
// daemon of its own, until the rounds together have lasted covered; its
// result is all the lines sent divided by the summed time of the rounds.
//
// Only what a test must not share with a real daemon differs from the
// defaults: the two listeners are on ephemeral ports, and the usage log
// is written in the test's temporary directory.
func TestThroughput(t *testing.T) {
	if got := config.Default().Traps.MaxPerRun; got != traps {
		t.Fatalf("the default traps.max_per_run is %d, this test sets %d traps", got, traps)
	}
	if max := config.Default().Storage.GeneralBucketBytes; int64(total)*entryBytes > max {
		t.Fatalf("%d entries of %d bytes are more than the default general bucket holds (%d bytes)", total, entryBytes, max)
	}
	for _, c := range []struct{ conns, traps int }{{1, 0}, {1, traps}, {4, 0}, {4, traps}} {
		name := fmt.Sprintf("%d connection(s), %d traps", c.conns, c.traps)
		t.Run(name, func(t *testing.T) {
			var sum time.Duration
			rounds := 0
			for sum < covered {
				took := round(t, c.conns, c.traps)
				rounds++
				sum += took
				t.Logf("round %d: %d lines in %.3fs", rounds, total, took.Seconds())
			}
			lines := rounds * total
			t.Logf("RESULT %s: %d lines of %d bytes in %d rounds, %.3fs = %.0f lines/s",
				name, lines, lineBytes, rounds, sum.Seconds(), float64(lines)/sum.Seconds())
		})
	}
}

// round sends total lines to a daemon of its own and returns the time
// from the first line sent until all are held.
func round(t *testing.T, conns, ntraps int) time.Duration {
	cfg := config.Default()
	cfg.Server.TCPListenAddr = "127.0.0.1:0"
	cfg.Server.MCPHTTPAddr = "127.0.0.1:0"
	cfg.UsageLog.Path = filepath.Join(t.TempDir(), "usage.jsonl")
	d, err := daemon.Start(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()

	ctx := context.Background()
	client := mcp.NewClient(&mcp.Implementation{Name: "logcreel-throughput", Version: "0"}, nil)
	cs, err := client.Connect(ctx, &mcp.StreamableClientTransport{Endpoint: d.MCPURL()}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()
	call := func(tool string, args map[string]any) string {
		res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: tool, Arguments: args})
		if err != nil {
			t.Fatalf("%s: %v", tool, err)
		}
		text := res.Content[0].(*mcp.TextContent).Text
		if res.IsError {
			t.Fatalf("%s(%v): %s", tool, args, text)
		}
		return text
	}

	// The traps are set before the first line, so they wait for the
	// next run and take the one the first line starts: every line of
	// the run is matched against each of them. None matches any line.
	for i := 1; i <= ntraps; i++ {
		pattern := fmt.Sprintf(`Started OrderService%02d in [0-9.]+ seconds`, i)
		if out := call("set_log_trap", map[string]any{"project_id": project, "pattern": pattern, "regex": true}); !strings.Contains(out, "waiting for the next run") {
			t.Fatalf("set_log_trap: %s", out)
		}
	}

	// What each connection sends is built before the clock starts.
	payloads := make([][]byte, conns)
	for c := range payloads {
		node := "node-" + strconv.Itoa(c+1)
		n := total / conns
		buf := make([]byte, 0, n*lineBytes)
		for i := 0; i < n; i++ {
			buf = append(buf, line(node, i)...)
		}
		if len(buf) != n*lineBytes {
			t.Fatalf("a line is not %d bytes", lineBytes)
		}
		payloads[c] = buf
	}
	socks := make([]net.Conn, conns)
	for c := range socks {
		if socks[c], err = net.Dial("tcp", d.TCPAddr()); err != nil {
			t.Fatal(err)
		}
		defer socks[c].Close()
	}

	begin := time.Now()
	var wg sync.WaitGroup
	for c := range socks {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := socks[c].Write(payloads[c]); err != nil {
				t.Errorf("write: %v", err)
			}
		}()
	}
	// Held: list_runs shows the run's last log_id at total.
	var held, last int
	var took time.Duration
	for {
		out, _ := cs.CallTool(ctx, &mcp.CallToolParams{Name: "list_runs", Arguments: map[string]any{}})
		took = time.Since(begin)
		if out != nil && len(out.Content) == 1 {
			if m := lastRE.FindStringSubmatch(out.Content[0].(*mcp.TextContent).Text); m != nil {
				held, _ = strconv.Atoi(m[1])
				last, _ = strconv.Atoi(m[2])
			}
		}
		if last >= total || took > 2*time.Minute {
			break
		}
		time.Sleep(time.Millisecond)
	}
	wg.Wait()

	runs := call("list_runs", nil)
	if last != total || held != total {
		t.Fatalf("LINES LOST: %d sent, %d received (last log_id), %d held\n%s", total, last, held, runs)
	}
	if n := strings.Count(runs, "\n"); n != 1 {
		t.Fatalf("the lines are in %d runs, want one", n)
	}
	// Nothing flowed out, and the entry size is what this test assumes.
	if got := d.Store.TotalBytes(); got != int64(total)*entryBytes {
		t.Fatalf("the daemon holds %d bytes, want %d entries of %d bytes", got, total, entryBytes)
	}
	// Every trap is on the run, still waiting: each line was matched
	// against all of them and matched none.
	if ntraps > 0 {
		out := call("check_log_traps", map[string]any{"run_id": "r1"})
		if n := strings.Count(out, "] waiting on r1 since "); n != ntraps {
			t.Fatalf("%d traps are waiting on r1, want %d:\n%s", n, ntraps, out)
		}
	}
	return took
}
