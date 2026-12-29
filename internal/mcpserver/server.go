// Package mcpserver serves LogCreel's seven tools over MCP. Every tool
// returns a single plain-text content block, and none waits: every call
// returns at once (§1).
package mcpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/sopranoworks/logcreel/internal/store"
	"github.com/sopranoworks/logcreel/internal/usagelog"
	"github.com/sopranoworks/logcreel/internal/version"
)

type server struct {
	st    *store.Store
	usage *usagelog.Log
}

// NewHandler returns the Streamable HTTP handler for the MCP endpoint.
// A client is given Instructions when it connects (§12.1), and the
// version of the binary (§2) as the server's version.
// Every tool call is recorded in usage, which may be nil (§11).
func NewHandler(st *store.Store, usage *usagelog.Log) http.Handler {
	s := &server{st: st, usage: usage}
	srv := mcp.NewServer(&mcp.Implementation{Name: "logcreel", Version: version.String()}, &mcp.ServerOptions{Instructions: Instructions})
	for _, t := range s.tools() {
		srv.AddTool(&mcp.Tool{Name: t.name, Description: t.desc, InputSchema: t.schema}, s.wrap(t.name, t.run))
	}
	return mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return srv }, nil)
}

type tool struct {
	name   string
	desc   string
	schema map[string]any
	run    toolFunc
}

// toolFunc answers one call. It records in seen the project and run the
// call resolved to.
type toolFunc func(ctx context.Context, args json.RawMessage, seen *store.Resolved) (string, error)

// wrap turns a tool function into a handler whose result is one text
// block; an error becomes a single line beginning "error:". When the
// call returns it is recorded in the usage log (§11).
func (s *server) wrap(name string, run toolFunc) mcp.ToolHandler {
	return func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		start := time.Now()
		var seen store.Resolved
		text, err := run(ctx, req.Params.Arguments, &seen)
		if err != nil {
			text = "error: " + oneLine(err.Error())
		}
		if s.usage != nil {
			rec := usagelog.Record{
				Time:     usagelog.Stamp(start),
				Tool:     name,
				Args:     req.Params.Arguments,
				Project:  orNull(seen.Project),
				Run:      orNull(seen.Run),
				Error:    err != nil,
				OutBytes: len(text),
				OutLines: strings.Count(text, "\n") + 1,
				MS:       time.Since(start).Milliseconds(),
			}
			if req.Session != nil {
				rec.Session = req.Session.ID()
				if init := req.Session.InitializeParams(); init != nil && init.ClientInfo != nil {
					rec.Client = init.ClientInfo.Name + " " + init.ClientInfo.Version
				}
			}
			s.usage.Write(rec)
		}
		return &mcp.CallToolResult{
			Content: []mcp.Content{&mcp.TextContent{Text: text}},
			IsError: err != nil,
		}, nil
	}
}

// orNull is a name for the usage log: null when there is none.
func orNull(name string) *string {
	if name == "" {
		return nil
	}
	return &name
}

// decode reads tool arguments strictly: unknown parameters are errors.
func decode(args json.RawMessage, into any) error {
	if len(bytes.TrimSpace(args)) == 0 || string(bytes.TrimSpace(args)) == "null" {
		return nil
	}
	dec := json.NewDecoder(bytes.NewReader(args))
	dec.DisallowUnknownFields()
	if err := dec.Decode(into); err != nil {
		return fmt.Errorf("invalid arguments: %s", strings.TrimPrefix(err.Error(), "json: "))
	}
	return nil
}

type common struct {
	ProjectID   string   `json:"project_id"`
	RunID       string   `json:"run_id"`
	Nodes       []string `json:"nodes"`
	ServiceName string   `json:"service_name"`
}

func (c common) sel(seen *store.Resolved) store.Sel {
	return store.Sel{Project: c.ProjectID, Run: c.RunID, Nodes: c.Nodes, Service: c.ServiceName, Seen: seen}
}

func optInt(v *int, def int, name string, min int) (int, error) {
	if v == nil {
		return def, nil
	}
	if *v < min {
		return 0, fmt.Errorf("%s must be at least %d", name, min)
	}
	return *v, nil
}

// lines joins the non-empty lines of an answer.
func lines(parts ...string) string {
	kept := parts[:0]
	for _, p := range parts {
		if p != "" {
			kept = append(kept, p)
		}
	}
	return strings.Join(kept, "\n")
}

// entryLines renders entries one per line.
func entryLines(es []*store.Entry) string {
	out := make([]string, len(es))
	for i, e := range es {
		out[i] = entryLine(e)
	}
	return strings.Join(out, "\n")
}

const levelNames = "TRACE, DEBUG, INFO, WARN, ERROR, FATAL"

// matcher builds the test of min_level, trace_id and pattern (§8.3):
// pattern is matched against the entry's text and its headline, as a
// case-sensitive substring or, with regex, as Go RE2 in which, as in
// grep, ^ and $ match at the start and end of every line.
func matcher(minLevel, traceID string, pattern *string, regex bool) (func(*store.Entry) bool, error) {
	minRank := 0
	if minLevel != "" {
		rank, ok := store.ParseLevel(minLevel)
		if !ok {
			return nil, fmt.Errorf("min_level %q is not one of %s", minLevel, levelNames)
		}
		minRank = rank
	}
	text := func(string) bool { return true }
	switch {
	case pattern == nil:
	case regex:
		if _, err := regexp.Compile(*pattern); err != nil {
			return nil, fmt.Errorf("invalid regex: %v", err)
		}
		re, err := regexp.Compile("(?m)" + *pattern)
		if err != nil {
			return nil, fmt.Errorf("invalid regex: %v", err)
		}
		text = re.MatchString
	default:
		text = func(s string) bool { return strings.Contains(s, *pattern) }
	}
	return func(e *store.Entry) bool {
		if e.Rank() < minRank || (traceID != "" && e.TraceID() != traceID) {
			return false
		}
		return pattern == nil || text(e.Text()) || text(e.Headline())
	}, nil
}

func (s *server) listRuns(_ context.Context, raw json.RawMessage, seen *store.Resolved) (string, error) {
	var a struct {
		ProjectID string `json:"project_id"`
	}
	if err := decode(raw, &a); err != nil {
		return "", err
	}
	groups, err := s.st.RunsByProject(a.ProjectID)
	if err != nil {
		return "", err
	}
	if a.ProjectID != "" {
		seen.Project = a.ProjectID
	}
	if len(groups) == 0 {
		return noProjects, nil
	}
	var b strings.Builder
	for _, g := range groups {
		fmt.Fprintf(&b, "project %s\n", g.Project)
		for _, r := range g.Runs {
			b.WriteString(runLine(r))
			b.WriteString("\n")
		}
	}
	return strings.TrimRight(b.String(), "\n"), nil
}

func (s *server) startNewRun(_ context.Context, raw json.RawMessage, seen *store.Resolved) (string, error) {
	var a struct {
		ProjectID string `json:"project_id"`
		Label     string `json:"label"`
	}
	if err := decode(raw, &a); err != nil {
		return "", err
	}
	r, err := s.st.StartNewRun(a.ProjectID, oneLine(a.Label))
	if err != nil {
		return "", err
	}
	*seen = store.Resolved{Project: r.Project, Run: r.ID}
	return runHeader(r), nil
}

func (s *server) grepLogs(_ context.Context, raw json.RawMessage, seen *store.Resolved) (string, error) {
	var a struct {
		common
		MinLevel  string  `json:"min_level"`
		Pattern   *string `json:"pattern"`
		Regex     bool    `json:"regex"`
		TraceID   string  `json:"trace_id"`
		NewerThan *int64  `json:"newer_than"`
		Output    string  `json:"output"`
		Count     *int    `json:"count"`
	}
	if err := decode(raw, &a); err != nil {
		return "", err
	}
	if a.Output != "" && a.Output != "lines" && a.Output != "count" {
		return "", fmt.Errorf("output %q is not one of lines, count", a.Output)
	}
	count, err := optInt(a.Count, 50, "count", 1)
	if err != nil {
		return "", err
	}
	match, err := matcher(a.MinLevel, a.TraceID, a.Pattern, a.Regex)
	if err != nil {
		return "", err
	}
	f, err := s.st.Grep(a.sel(seen), store.Query{Match: match, NewerThan: a.NewerThan, Count: count})
	if err != nil {
		return "", err
	}
	if a.Output == "count" {
		return lines(runHeader(f.Run), countLine(f), note(f.Flowed)), nil
	}
	return lines(runHeader(f.Run), entryLines(f.Entries), matchLine(f, a.NewerThan), note(f.Flowed)), nil
}

func (s *server) getLogDetail(_ context.Context, raw json.RawMessage, seen *store.Resolved) (string, error) {
	var a struct {
		ProjectID string `json:"project_id"`
		RunID     string `json:"run_id"`
		LogID     *int64 `json:"log_id"`
	}
	if err := decode(raw, &a); err != nil {
		return "", err
	}
	if a.LogID == nil {
		return "", errors.New("log_id is required")
	}
	if *a.LogID < 1 {
		return "", errors.New("log_id must be at least 1")
	}
	r, e, err := s.st.DetailOf(store.Sel{Project: a.ProjectID, Run: a.RunID, Seen: seen}, uint64(*a.LogID))
	if err != nil {
		return "", err
	}
	return runHeader(r) + "\n" + detail(e), nil
}

func (s *server) getSurroundingLogs(_ context.Context, raw json.RawMessage, seen *store.Resolved) (string, error) {
	var a struct {
		common
		Around *int64 `json:"around"`
		Before *int   `json:"before"`
		After  *int   `json:"after"`
	}
	if err := decode(raw, &a); err != nil {
		return "", err
	}
	if a.Around == nil {
		return "", errors.New("around is required")
	}
	before, err := optInt(a.Before, 30, "before", 0)
	if err != nil {
		return "", err
	}
	after, err := optInt(a.After, 5, "after", 0)
	if err != nil {
		return "", err
	}
	f, err := s.st.Surrounding(a.sel(seen), *a.Around, before, after)
	if err != nil {
		return "", err
	}
	return lines(runHeader(f.Run), entryLines(f.Entries), note(f.Flowed)), nil
}

func (s *server) setLogTrap(_ context.Context, raw json.RawMessage, seen *store.Resolved) (string, error) {
	var a struct {
		common
		MinLevel string  `json:"min_level"`
		Pattern  *string `json:"pattern"`
		Regex    bool    `json:"regex"`
	}
	if err := decode(raw, &a); err != nil {
		return "", err
	}
	if a.Pattern == nil {
		return "", errors.New("pattern is required")
	}
	match, err := matcher(a.MinLevel, "", a.Pattern, a.Regex)
	if err != nil {
		return "", err
	}
	// The conditions are held normalised, so that the same conditions
	// written another way are the same trap: the level by its name, the
	// nodes sorted and each once.
	spec := store.TrapSpec{
		Run: a.RunID, Service: a.ServiceName,
		Pattern: *a.Pattern, Regex: a.Regex, Match: match,
	}
	if a.MinLevel != "" {
		rank, _ := store.ParseLevel(a.MinLevel)
		spec.MinLevel = store.LevelName(rank)
	}
	if len(a.Nodes) > 0 {
		nodes := append([]string(nil), a.Nodes...)
		sort.Strings(nodes)
		spec.Nodes = nodes[:1]
		for _, n := range nodes[1:] {
			if n != spec.Nodes[len(spec.Nodes)-1] {
				spec.Nodes = append(spec.Nodes, n)
			}
		}
	}
	t, err := s.st.SetTrap(store.Sel{Project: a.ProjectID, Seen: seen}, spec)
	if err != nil {
		return "", err
	}
	return trapLine(t), nil
}

func (s *server) checkLogTraps(_ context.Context, raw json.RawMessage, seen *store.Resolved) (string, error) {
	var a struct {
		ProjectID string `json:"project_id"`
		RunID     string `json:"run_id"`
	}
	if err := decode(raw, &a); err != nil {
		return "", err
	}
	project, traps, err := s.st.Traps(a.ProjectID, a.RunID, seen)
	if err != nil {
		return "", err
	}
	out := []string{"project " + project}
	for _, t := range traps {
		out = append(out, trapLine(t))
	}
	if len(traps) == 0 {
		out = append(out, "no traps")
	}
	return strings.Join(out, "\n"), nil
}

func obj(required []string, props map[string]any) map[string]any {
	m := map[string]any{"type": "object", "properties": props, "additionalProperties": false}
	if len(required) > 0 {
		m["required"] = required
	}
	return m
}

func prop(typ, desc string) map[string]any {
	return map[string]any{"type": typ, "description": desc}
}

func with(base map[string]any, more map[string]any) map[string]any {
	out := map[string]any{}
	for k, v := range base {
		out[k] = v
	}
	for k, v := range more {
		out[k] = v
	}
	return out
}

// noProjects is list_runs's answer when the daemon holds no project (§7).
const noProjects = "no projects are held: nothing has sent logs here yet (the logcreel skill says how to send them)"

// Instructions is what the server tells a client when it connects
// (§12.1).
const Instructions = "LogCreel has already collected the logs of the JVM servers that send to it — every node, as they run. " +
	"Nothing has to be added to a server to get its logs, and the console output of several servers is interleaved, while here each line carries its node. " +
	"Each start of the system is a run (`list_runs`). " +
	"To know when the servers have come up, set a trap for each startup line with `set_log_trap` (before or right after starting them), go on with your work, and look with `check_log_traps`; nothing here waits. " +
	"`grep_logs` with `output: count` gives a count per node. " +
	"When a test or a request fails, look for what happened on the server side: `grep_logs` with `min_level: ERROR` (each line shows the exception and its root cause), " +
	"then `get_surrounding_logs` around the `#id` you found, then `get_log_detail` for the whole entry and its stack trace. " +
	"A line shows only its time, level, node and message: to know which code wrote it (its logger), its thread, or anything else sent with it, call `get_log_detail` with its `#id`; every field is there. " +
	"If `list_runs` shows nothing for the processes you work on, they do not send here yet: the logcreel skill says how to add a sender beside their existing output."

// The tool descriptions (§12.2).
const (
	descListRuns           = "The runs of each project: one per start of the system, with its nodes. Use it to see which run is current, or to name an older one."
	descStartNewRun        = "Logs received from now on go into a new run. Call it before starting the system again, or after stopping it."
	descSetLogTrap         = "Set a trap for a log line that has not appeared yet — a node's startup message, a step of a test — and go on with your work. It returns at once. The trap catches the first line that matches (as in `grep_logs`) in the current run, or in the next run if the system is stopped. Look later with `check_log_traps`."
	descCheckLogTraps      = "The traps of the current run, and those waiting for the next run, with what each has caught: the first matching line, or still waiting. `run_id` shows an earlier run's traps. Returns at once; call it whenever you want to know."
	descGrepLogs           = "grep over the servers' logs of a run, every node. To check the system came up: `min_level: INFO`, a `pattern` from the startup message, `output: count` (a count per node). To find what went wrong when a test or request failed: `min_level: ERROR`; each line shows the exception and its root cause. `pattern` matches everything shown of an entry, stack trace and fields included."
	descGetSurroundingLogs = "What happened just before and after an entry you found: `around` its `#id`, optionally on its node only (`nodes`)."
	descGetLogDetail       = "One entry in full: the whole message, the stack trace as logged, and every field sent with it — the logger (which code wrote the line), the thread, MDC and the rest. Use it on a line's `#id` when you need to know where the line came from or what it carries beyond what the line shows."
)

// tools lists the seven tools. Each parameter description is one sentence
// and carries the default of §8.
func (s *server) tools() []tool {
	project := prop("string", "The project; omitted, the only project held.")
	run := prop("string", "The run (r1, r2, … or ext:<value>); omitted, the most recently started run.")
	nodes := map[string]any{"type": "array", "items": map[string]any{"type": "string"},
		"description": "Only these nodes; omitted, all nodes."}
	commonProps := map[string]any{
		"project_id":   project,
		"run_id":       run,
		"nodes":        nodes,
		"service_name": prop("string", "Only entries of this service; omitted, every service."),
	}
	minLevel := prop("string", "Only entries at this level or above, one of "+levelNames+"; omitted, every level.")
	pattern := "A case-sensitive substring matched against everything shown of an entry, its line and its text (message, stack trace and key=value fields)"
	regex := prop("boolean", "Treat pattern as a Go RE2 regular expression ((?i) for case-insensitive) in which, as in grep, ^ and $ match at the start and end of every line; default false.")
	return []tool{
		{
			name: "list_runs",
			desc: descListRuns,
			schema: obj(nil, map[string]any{
				"project_id": prop("string", "The project; omitted, every project."),
			}),
			run: s.listRuns,
		},
		{
			name: "start_new_run",
			desc: descStartNewRun,
			schema: obj(nil, map[string]any{
				"project_id": project,
				"label":      prop("string", "A label for the run, e.g. 'after fix 2'; omitted, no label."),
			}),
			run: s.startNewRun,
		},
		{
			name: "grep_logs",
			desc: descGrepLogs,
			schema: obj(nil, with(commonProps, map[string]any{
				"min_level":  minLevel,
				"pattern":    prop("string", pattern+"; omitted, every entry matches."),
				"regex":      regex,
				"trace_id":   prop("string", "Only entries with exactly this trace id; omitted, any."),
				"newer_than": prop("integer", "A position in the run's log_id order (any integer), only entries above which are searched; omitted, the whole run."),
				"output":     map[string]any{"type": "string", "enum": []string{"lines", "count"}, "description": "lines (default) lists the matching entries and then the match line, count gives only the number of matches per node."},
				"count":      prop("integer", "The most entry lines shown, the newest ones or with newer_than the first above it; default 50, at least 1."),
			})),
			run: s.grepLogs,
		},
		{
			name: "get_surrounding_logs",
			desc: descGetSurroundingLogs,
			schema: obj([]string{"around"}, with(commonProps, map[string]any{
				"around": prop("integer", "The position to look around, in the run's log_id order (any integer); required."),
				"before": prop("integer", "How many entries below the position are shown, those with the highest log_ids; default 30."),
				"after":  prop("integer", "How many entries above the position are shown, those with the lowest log_ids; default 5."),
			})),
			run: s.getSurroundingLogs,
		},
		{
			name: "get_log_detail",
			desc: descGetLogDetail,
			schema: obj([]string{"log_id"}, map[string]any{
				"project_id": project,
				"run_id":     run,
				"log_id":     prop("integer", "The entry's exact log_id (the number after #), at least 1; required."),
			}),
			run: s.getLogDetail,
		},
		{
			name: "set_log_trap",
			desc: descSetLogTrap,
			schema: obj([]string{"pattern"}, with(commonProps, map[string]any{
				"run_id":    prop("string", "The run (r1, r2, … or ext:<value>) the trap is on; omitted, the latest run, or the next run to start if the latest is closed or the project has no run yet."),
				"min_level": minLevel,
				"pattern":   prop("string", pattern+"; required."),
				"regex":     regex,
			})),
			run: s.setLogTrap,
		},
		{
			name: "check_log_traps",
			desc: descCheckLogTraps,
			schema: obj(nil, map[string]any{
				"project_id": project,
				"run_id":     prop("string", "The run (r1, r2, … or ext:<value>) whose traps are shown; omitted, the most recently started run and the traps waiting for the next run."),
			}),
			run: s.checkLogTraps,
		},
	}
}
