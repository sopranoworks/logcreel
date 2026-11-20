// Package daemon runs LogCreel: the TCP receiver, the MCP endpoint and
// the periodic sweep.
package daemon

import (
	"bufio"
	"errors"
	"io"
	"net"
	"net/http"
	"sync"
	"time"

	"github.com/sopranoworks/logcreel/internal/config"
	"github.com/sopranoworks/logcreel/internal/mcpserver"
	"github.com/sopranoworks/logcreel/internal/store"
)

// sweepInterval is the period of the TTL and empty-project sweep.
const sweepInterval = time.Second

// headKeep is how much of an oversized line is kept for its ERROR entry.
const headKeep = 256

// Daemon is a running LogCreel.
type Daemon struct {
	Store *store.Store

	cfg  *config.Config
	tcp  net.Listener
	web  net.Listener
	http *http.Server

	mu    sync.Mutex
	conns map[net.Conn]struct{}
	shut  bool
	done  chan struct{}
	once  sync.Once
	wg    sync.WaitGroup
}

// Start binds both listeners and begins serving.
func Start(cfg *config.Config) (*Daemon, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	tcp, err := net.Listen("tcp", cfg.Server.TCPListenAddr)
	if err != nil {
		return nil, err
	}
	web, err := net.Listen("tcp", cfg.Server.MCPHTTPAddr)
	if err != nil {
		tcp.Close()
		return nil, err
	}
	d := &Daemon{
		Store: store.New(cfg),
		cfg:   cfg,
		tcp:   tcp,
		web:   web,
		conns: map[net.Conn]struct{}{},
		done:  make(chan struct{}),
	}
	mux := http.NewServeMux()
	mux.Handle(cfg.Server.MCPEndpoint, mcpserver.NewHandler(d.Store, cfg.Output))
	d.http = &http.Server{Handler: mux}

	d.wg.Add(3)
	go func() { defer d.wg.Done(); d.http.Serve(web) }()
	go func() { defer d.wg.Done(); d.accept() }()
	go func() { defer d.wg.Done(); d.sweep() }()
	return d, nil
}

// TCPAddr is the address the log receiver is bound to.
func (d *Daemon) TCPAddr() string { return d.tcp.Addr().String() }

// MCPURL is the URL of the MCP endpoint.
func (d *Daemon) MCPURL() string {
	return "http://" + d.web.Addr().String() + d.cfg.Server.MCPEndpoint
}

// Close stops the daemon and waits for its goroutines.
func (d *Daemon) Close() {
	d.once.Do(func() {
		close(d.done)
		d.tcp.Close()
		d.http.Close()
		d.mu.Lock()
		d.shut = true
		for c := range d.conns {
			c.Close()
		}
		d.mu.Unlock()
	})
	d.wg.Wait()
}

func (d *Daemon) sweep() {
	t := time.NewTicker(sweepInterval)
	defer t.Stop()
	for {
		select {
		case <-d.done:
			return
		case <-t.C:
			d.Store.Sweep()
		}
	}
}

func (d *Daemon) accept() {
	for {
		c, err := d.tcp.Accept()
		if err != nil {
			select {
			case <-d.done:
				return
			default:
			}
			if errors.Is(err, net.ErrClosed) {
				return
			}
			time.Sleep(50 * time.Millisecond)
			continue
		}
		d.mu.Lock()
		if d.shut {
			d.mu.Unlock()
			c.Close()
			return
		}
		d.conns[c] = struct{}{}
		d.mu.Unlock()
		d.wg.Add(1)
		go func() {
			defer d.wg.Done()
			d.serve(c)
			c.Close()
			d.mu.Lock()
			delete(d.conns, c)
			d.mu.Unlock()
		}()
	}
}

// serve reads newline-delimited lines until the sender closes. Bad input
// never closes the connection (§4.5).
func (d *Daemon) serve(c net.Conn) {
	sc := d.Store.OpenConn(c.RemoteAddr().String())
	defer sc.Close()
	limit := d.Store.MaxLineBytes()
	br := bufio.NewReaderSize(c, 64<<10)
	var buf []byte
	for {
		line, total, over, err := readLine(br, buf[:0], limit)
		switch {
		case over:
			sc.TooLarge(total, line)
		case len(line) > 0:
			sc.Receive(line)
		}
		if err != nil {
			return
		}
		if buf = line; cap(buf) > 1<<20 {
			buf = nil
		}
	}
}

// readLine reads one line into buf without its terminator. The length is
// counted while reading; once it passes limit the rest of the line is
// discarded unheld, over is true, and line is only the head of the line.
// total is the line's length in bytes.
func readLine(br *bufio.Reader, buf []byte, limit int) (line []byte, total int, over bool, err error) {
	for {
		chunk, e := br.ReadSlice('\n')
		end := e == nil
		if end {
			chunk = chunk[:len(chunk)-1]
		}
		total += len(chunk)
		// One byte of slack: a trailing \r is part of the terminator.
		if !over && total > limit+1 {
			over = true
			buf = append(buf, chunk...)
			if len(buf) > headKeep {
				buf = append([]byte(nil), buf[:headKeep]...)
			}
		} else if !over {
			buf = append(buf, chunk...)
		}
		if e == bufio.ErrBufferFull {
			continue
		}
		if !over && len(buf) > 0 && buf[len(buf)-1] == '\r' {
			buf = buf[:len(buf)-1]
			total--
		}
		if !over && total > limit {
			over = true
			if len(buf) > headKeep {
				buf = append([]byte(nil), buf[:headKeep]...)
			}
		}
		if e != nil && e != io.EOF {
			// A read error mid-line: drop the fragment.
			return nil, 0, false, e
		}
		return buf, total, over, e
	}
}
