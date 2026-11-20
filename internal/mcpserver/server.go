// Package mcpserver serves LogCreel's six tools over MCP. Every tool
// returns a single plain-text content block.
package mcpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/sopranoworks/logcreel/internal/config"
	"github.com/sopranoworks/logcreel/internal/store"
	"github.com/sopranoworks/logcreel/internal/usagelog"
)

// Version is reported to MCP clients.
const Version = "0.0.0"

type server struct {
	st    *store.Store
	out   config.Output
	usage *usagelog.Log
}

// NewHandler returns the Streamable HTTP handler for the MCP endpoint.
// Every tool call is recorded in usage, which may be nil (§11).
func NewHandler(st *store.Store, out config.Output, usage *usagelog.Log) http.Handler {
	s := &server{st: st, out: out, usage: usage}
	srv := mcp.NewServer(&mcp.Implementation{Name: "logcreel", Version: Version}, nil)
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
		return "no projects are held", nil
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

func (s *server) waitForLog(ctx context.Context, raw json.RawMessage, seen *store.Resolved) (string, error) {
	var a struct {
		common
		MinLevel       string  `json:"min_level"`
		Pattern        *string `json:"pattern"`
		Regex          bool    `json:"regex"`
		TimeoutSeconds *int    `json:"timeout_seconds"`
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
	secs, err := optInt(a.TimeoutSeconds, 30, "timeout_seconds", 0)
	if err != nil {
		return "", err
	}
	if secs > s.out.WaitTimeoutMaxSeconds {
		secs = s.out.WaitTimeoutMaxSeconds
	}
	start := time.Now()
	r, e, err := s.st.Wait(ctx, a.sel(seen), match, time.Duration(secs)*time.Second)
	if err != nil {
		return "", err
	}
	ms := time.Since(start).Milliseconds()
	if e == nil {
		return fmt.Sprintf("timeout after %ds elapsed %dms", secs, ms), nil
	}
	return fmt.Sprintf("matched run %s elapsed %dms\n%s", r.ID, ms, entryLine(e)), nil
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

func (s *server) tools() []tool {
	project := prop("string", "Project. May be omitted when exactly one project is held.")
	run := prop("string", "Run id (r1, r2, ... or ext:<value>). Omitted: the most recently started run.")
	nodes := map[string]any{"type": "array", "items": map[string]any{"type": "string"},
		"description": "Only these nodes. Omitted: all nodes."}
	commonProps := map[string]any{
		"project_id":   project,
		"run_id":       run,
		"nodes":        nodes,
		"service_name": prop("string", "Only this service."),
	}
	minLevel := prop("string", "Only entries at this level or above: "+levelNames+".")
	pattern := "Matched against everything shown of an entry, its line and its text (message, stack trace and key=value fields): a case-sensitive substring."
	regex := prop("boolean", "Treat pattern as a Go RE2 regular expression ((?i) for case-insensitive); as in grep, ^ and $ match at the start and end of every line. Default false.")
	return []tool{
		{
			name: "list_runs",
			desc: "See the runs of each project: id, started, open or closed, boundary (auto, manual, external), entry count, last log_id, nodes, label.",
			schema: obj(nil, map[string]any{
				"project_id": prop("string", "Project. Omitted: every project."),
			}),
			run: s.listRuns,
		},
		{
			name: "start_new_run",
			desc: "Logs received from now on go into a new run. Call it before starting the system again, or after stopping it.",
			schema: obj(nil, map[string]any{
				"project_id": project,
				"label":      prop("string", "Optional label for the run, e.g. 'after fix 2'."),
			}),
			run: s.startNewRun,
		},
		{
			name: "grep_logs",
			desc: "grep over the logs of a run: filter by level, pattern, trace id, node and service, then list the matches one line each or only count them. " +
				"To check that the system came up: min_level INFO, a pattern (e.g. 'Server ready') and output count, which answers the number of matches per node, or '0 matches'. " +
				"To find errors: min_level ERROR; each line carries the exception after '!' and its root cause after '<-'. " +
				"Lines are in log_id order (arrival order) and end with a match line such as '40 matches, newest 20 shown'. " +
				"A last line 'note: #a-#b have partly flowed out' says the search reached logs that are no longer all held. " +
				"Use get_surrounding_logs to look around a match and get_log_detail to open one.",
			schema: obj(nil, with(commonProps, map[string]any{
				"min_level":  minLevel,
				"pattern":    prop("string", pattern+" Omitted: every entry."),
				"regex":      regex,
				"trace_id":   prop("string", "Only entries with exactly this trace id."),
				"newer_than": prop("integer", "A position in the run's log_id order (any integer; it need not be the log_id of an entry): only entries above it."),
				"output":     map[string]any{"type": "string", "enum": []string{"lines", "count"}, "description": "lines (default): the matching entries, then the match line. count: only the number of matches, per node."},
				"count":      prop("integer", "The most entry lines shown. Default 50, at least 1. Without newer_than the newest are shown; with it, the first above it, nothing in between skipped."),
			})),
			run: s.grepLogs,
		},
		{
			name: "get_surrounding_logs",
			desc: "Look around what was found: the held entries around a position in a run, in log_id order: what led to an error and what followed. " +
				"A last line 'note: #a-#b have partly flowed out' says the range looked at includes logs that are no longer all held.",
			schema: obj([]string{"around"}, with(commonProps, map[string]any{
				"around": prop("integer", "The position to look around, in the run's log_id order (any integer; it need not be the log_id of a held entry). The entry at it is included if it is held and matches the filters."),
				"before": prop("integer", "Entries with the highest log_ids below the position. Default 30."),
				"after":  prop("integer", "Entries with the lowest log_ids above the position. Default 5."),
			})),
			run: s.getSurroundingLogs,
		},
		{
			name: "get_log_detail",
			desc: "Open one entry: its text, which is a first line with date and time, level, node and service, then the whole message, the whole stack trace, and one key=value line for every other field it was sent with. An entry no longer held answers 'has flowed out'; a log_id above the run's last one answers 'does not exist'.",
			schema: obj([]string{"log_id"}, map[string]any{
				"project_id": project,
				"run_id":     run,
				"log_id":     prop("integer", "The entry's exact log_id (the number after #), at least 1."),
			}),
			run: s.getLogDetail,
		},
		{
			name: "wait_for_log",
			desc: "Wait for the system to come up: block until an entry matches the pattern or the timeout passes. With run_id omitted it watches the latest run, or the next run to start if the latest is closed or the project has no run yet.",
			schema: obj([]string{"pattern"}, with(commonProps, map[string]any{
				"min_level":       minLevel,
				"pattern":         prop("string", pattern),
				"regex":           regex,
				"timeout_seconds": prop("integer", fmt.Sprintf("Default 30, at most %d.", s.out.WaitTimeoutMaxSeconds)),
			})),
			run: s.waitForLog,
		},
	}
}
