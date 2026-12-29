//go:build linux || darwin

package main

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/sopranoworks/logcreel/internal/config"
	"github.com/sopranoworks/logcreel/internal/usagelog"
)

// readyFDVar tells a child started by `start --daemon` which file
// descriptor is the pipe it reports on once it is listening. It is
// internal to start --daemon (§14.1): not a flag, not documented.
const readyFDVar = "_LOGCREEL_READY_FD"

// daemonWait is how long start --daemon waits for the child's startup
// line, and stop for the daemon to exit (§14.1).
const daemonWait = 10 * time.Second

// reportReady writes the startup line to the pipe start --daemon passed,
// if it passed one, and closes it.
func reportReady(getenv func(string) string, line string) {
	n, err := strconv.Atoi(getenv(readyFDVar))
	if err != nil || n < 3 {
		return
	}
	f := os.NewFile(uintptr(n), "ready")
	if f == nil {
		return
	}
	f.WriteString(line)
	f.Close()
}

// daemonFiles are the daemon keys of the configuration with ~ expanded.
func daemonFiles(cfg *config.Config) (pidFile, logFile string, err error) {
	if pidFile, err = usagelog.Expand(cfg.Daemon.PidFile, os.UserHomeDir); err != nil {
		return "", "", err
	}
	if logFile, err = usagelog.Expand(cfg.Daemon.LogFile, os.UserHomeDir); err != nil {
		return "", "", err
	}
	return pidFile, logFile, nil
}

// pidRecord is the one line of the pid file: <pid> <MCP URL> <TCP address>.
type pidRecord struct {
	pid    int
	mcpURL string
	tcp    string
}

// readPidFile reads the pid file. exists is false when there is none; a
// file that cannot be parsed exists and is returned with pid 0.
func readPidFile(path string) (rec pidRecord, exists bool, err error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return rec, false, nil
	}
	if err != nil {
		return rec, false, err
	}
	f := strings.Fields(string(data))
	if len(f) == 3 {
		if pid, err := strconv.Atoi(f[0]); err == nil && pid > 0 {
			rec = pidRecord{pid: pid, mcpURL: f[1], tcp: f[2]}
		}
	}
	return rec, true, nil
}

// processExists reports whether a process with this pid exists.
func processExists(pid int) bool {
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}

// running reports whether the pid file names a running LogCreel: its
// process exists and its MCP URL answers an HTTP request, with any
// status (§14.1). The second test keeps a reused pid from being taken
// for the daemon.
func running(rec pidRecord) bool {
	if rec.pid <= 0 || !processExists(rec.pid) {
		return false
	}
	client := &http.Client{Timeout: 2 * time.Second}
	resp, err := client.Get(rec.mcpURL)
	if err != nil {
		return false
	}
	resp.Body.Close()
	return true
}

// startDetached is `logcreel start --daemon` (§14.1).
func startDetached(configFlag string, getenv func(string) string, stderr io.Writer) int {
	_, cfg, err := loadConfig(configFlag, getenv)
	if err != nil {
		fmt.Fprintf(stderr, "logcreel: %v\n", err)
		return 1
	}
	pidFile, logFile, err := daemonFiles(cfg)
	if err != nil {
		fmt.Fprintf(stderr, "logcreel: %v\n", err)
		return 1
	}
	rec, exists, err := readPidFile(pidFile)
	if err != nil {
		fmt.Fprintf(stderr, "logcreel: %v\n", err)
		return 1
	}
	if exists && running(rec) {
		fmt.Fprintf(stderr, "logcreel: already running (pid %d, MCP at %s)\n", rec.pid, rec.mcpURL)
		return 1
	}
	// A stale pid file is replaced; it is taken away now, so that a child
	// that does not start leaves none.
	if exists {
		if err := os.Remove(pidFile); err != nil {
			fmt.Fprintf(stderr, "logcreel: %v\n", err)
			return 1
		}
	}

	if err := os.MkdirAll(filepath.Dir(logFile), 0o755); err != nil {
		fmt.Fprintf(stderr, "logcreel: %v\n", err)
		return 1
	}
	logf, err := os.OpenFile(logFile, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o644)
	if err != nil {
		fmt.Fprintf(stderr, "logcreel: %v\n", err)
		return 1
	}
	defer logf.Close()
	// What the child writes is read back from here if it does not start.
	logStart, err := logf.Seek(0, io.SeekEnd)
	if err != nil {
		fmt.Fprintf(stderr, "logcreel: %v\n", err)
		return 1
	}
	devnull, err := os.Open(os.DevNull)
	if err != nil {
		fmt.Fprintf(stderr, "logcreel: %v\n", err)
		return 1
	}
	defer devnull.Close()
	exe, err := os.Executable()
	if err != nil {
		fmt.Fprintf(stderr, "logcreel: %v\n", err)
		return 1
	}
	readyR, readyW, err := os.Pipe()
	if err != nil {
		fmt.Fprintf(stderr, "logcreel: %v\n", err)
		return 1
	}
	defer readyR.Close()

	// The same executable as `start`, with the same --config and without
	// --daemon, in a new session.
	childArgs := []string{"start"}
	if configFlag != "" {
		childArgs = append(childArgs, "--config", configFlag)
	}
	cmd := exec.Command(exe, childArgs...)
	cmd.Stdin = devnull
	cmd.Stdout = logf
	cmd.Stderr = logf
	cmd.ExtraFiles = []*os.File{readyW} // descriptor 3 in the child
	cmd.Env = append(os.Environ(), readyFDVar+"=3")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		readyW.Close()
		fmt.Fprintf(stderr, "logcreel: %v\n", err)
		return 1
	}
	readyW.Close()

	lineCh := make(chan string, 1)
	go func() {
		data, _ := io.ReadAll(readyR)
		lineCh <- string(data)
	}()
	exited := make(chan struct{})
	go func() {
		cmd.Wait()
		close(exited)
	}()

	fail := func() int {
		fmt.Fprintf(stderr, "logcreel: the daemon did not start; its log: %s\n", logFile)
		for _, l := range lastLines(logFile, logStart, 20) {
			fmt.Fprintln(stderr, l)
		}
		return 1
	}
	timeout := time.NewTimer(daemonWait)
	defer timeout.Stop()
	var line string
	select {
	case line = <-lineCh:
		// The pipe closes when the child has written its line, or when
		// it exits without one.
		if line == "" {
			<-exited
			return fail()
		}
	case <-timeout.C:
		cmd.Process.Signal(syscall.SIGTERM)
		select {
		case <-exited:
		case <-time.After(daemonWait):
		}
		return fail()
	}
	tcp, mcpURL, ok := startupAddrs(line)
	if !ok {
		cmd.Process.Signal(syscall.SIGTERM)
		fmt.Fprintf(stderr, "logcreel: unexpected startup line %q\n", line)
		return fail()
	}
	if err := os.MkdirAll(filepath.Dir(pidFile), 0o755); err == nil {
		err = os.WriteFile(pidFile, []byte(fmt.Sprintf("%d %s %s\n", cmd.Process.Pid, mcpURL, tcp)), 0o644)
	}
	if err != nil {
		cmd.Process.Signal(syscall.SIGTERM)
		fmt.Fprintf(stderr, "logcreel: %v\n", err)
		return 1
	}
	fmt.Fprint(stderr, line)
	return 0
}

// lastLines returns at most n last lines of what was written to path
// from offset on.
func lastLines(path string, offset int64, n int) []string {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	if _, err := f.Seek(offset, io.SeekStart); err != nil {
		return nil
	}
	data, _ := io.ReadAll(f)
	var lines []string
	sc := bufio.NewScanner(bytes.NewReader(data))
	sc.Buffer(make([]byte, 64*1024), 1<<20)
	for sc.Scan() {
		lines = append(lines, sc.Text())
	}
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return lines
}

// stopCommand is `logcreel stop` (§14.1): it ends only the daemon its
// pid file names, with SIGTERM.
func stopCommand(args []string, getenv func(string) string, stdout, stderr io.Writer) int {
	configFlag, _, code, ok := commandFlags("stop", args, false, stdout, stderr)
	if !ok {
		return code
	}
	_, cfg, err := loadConfig(configFlag, getenv)
	if err != nil {
		fmt.Fprintf(stderr, "logcreel: %v\n", err)
		return 1
	}
	pidFile, _, err := daemonFiles(cfg)
	if err != nil {
		fmt.Fprintf(stderr, "logcreel: %v\n", err)
		return 1
	}
	rec, exists, err := readPidFile(pidFile)
	if err != nil {
		fmt.Fprintf(stderr, "logcreel: %v\n", err)
		return 1
	}
	if !exists {
		fmt.Fprintf(stderr, "logcreel: no daemon started with --daemon (no pid file at %s)\n", pidFile)
		return 1
	}
	if !running(rec) {
		if err := os.Remove(pidFile); err != nil {
			fmt.Fprintf(stderr, "logcreel: %v\n", err)
			return 1
		}
		fmt.Fprintf(stderr, "logcreel: not running (stale pid file %s removed)\n", pidFile)
		return 1
	}
	if err := syscall.Kill(rec.pid, syscall.SIGTERM); err != nil {
		fmt.Fprintf(stderr, "logcreel: %v\n", err)
		return 1
	}
	deadline := time.Now().Add(daemonWait)
	for processExists(rec.pid) {
		if time.Now().After(deadline) {
			fmt.Fprintf(stderr, "logcreel: pid %d did not exit within 10 s\n", rec.pid)
			return 1
		}
		time.Sleep(50 * time.Millisecond)
	}
	if err := os.Remove(pidFile); err != nil && !errors.Is(err, os.ErrNotExist) {
		fmt.Fprintf(stderr, "logcreel: %v\n", err)
		return 1
	}
	fmt.Fprintf(stderr, "logcreel: stopped (pid %d)\n", rec.pid)
	return 0
}
