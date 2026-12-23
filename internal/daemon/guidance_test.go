package daemon_test

import (
	"context"
	"sort"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// §12.1: the server instructions, as a client receives them in the
// result of initialize, are the text of §12.1 exactly.
func TestServerInstructions(t *testing.T) {
	e := start(t, nil)
	const want = "LogCreel has already collected the logs of the JVM servers that send to it — every node, as they run. Nothing has to be added to a server to get its logs, and the console output of several servers is interleaved, while here each line carries its node. Each start of the system is a run (`list_runs`). To know when the servers have come up, set a trap for each startup line with `set_log_trap` (before or right after starting them), go on with your work, and look with `check_log_traps`; nothing here waits. `grep_logs` with `output: count` gives a count per node. When a test or a request fails, look for what happened on the server side: `grep_logs` with `min_level: ERROR` (each line shows the exception and its root cause), then `get_surrounding_logs` around the `#id` you found, then `get_log_detail` for the whole entry and its stack trace. A line shows only its time, level, node and message: to know which code wrote it (its logger), its thread, or anything else sent with it, call `get_log_detail` with its `#id`; every field is there. If `list_runs` shows nothing for the processes you work on, they do not send here yet: the logcreel skill says how to add a sender beside their existing output."
	for name, cs := range map[string]*mcp.ClientSession{"a": e.a, "b": e.b} {
		res := cs.InitializeResult()
		if res == nil {
			t.Fatalf("client %s has no initialize result", name)
		}
		if res.Instructions != want {
			t.Errorf("client %s: instructions:\n got %q\nwant %q", name, res.Instructions, want)
		}
	}
	t.Logf("instructions as received:\n%s", e.a.InitializeResult().Instructions)
}

// §12.2: every tool's description, as a client receives it in the tool
// list, is the text of §12.2 exactly.
func TestToolDescriptions(t *testing.T) {
	e := start(t, nil)
	res, err := e.a.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"list_runs":            "The runs of each project: one per start of the system, with its nodes. Use it to see which run is current, or to name an older one.",
		"start_new_run":        "Logs received from now on go into a new run. Call it before starting the system again, or after stopping it.",
		"set_log_trap":         "Set a trap for a log line that has not appeared yet — a node's startup message, a step of a test — and go on with your work. It returns at once. The trap catches the first line that matches (as in `grep_logs`) in the current run, or in the next run if the system is stopped. Look later with `check_log_traps`.",
		"check_log_traps":      "The traps of the current run, and those waiting for the next run, with what each has caught: the first matching line, or still waiting. `run_id` shows an earlier run's traps. Returns at once; call it whenever you want to know.",
		"grep_logs":            "grep over the servers' logs of a run, every node. To check the system came up: `min_level: INFO`, a `pattern` from the startup message, `output: count` (a count per node). To find what went wrong when a test or request failed: `min_level: ERROR`; each line shows the exception and its root cause. `pattern` matches everything shown of an entry, stack trace and fields included.",
		"get_surrounding_logs": "What happened just before and after an entry you found: `around` its `#id`, optionally on its node only (`nodes`).",
		"get_log_detail":       "One entry in full: the whole message, the stack trace as logged, and every field sent with it — the logger (which code wrote the line), the thread, MDC and the rest. Use it on a line's `#id` when you need to know where the line came from or what it carries beyond what the line shows.",
	}
	seen := map[string]bool{}
	for _, tool := range res.Tools {
		seen[tool.Name] = true
		if tool.Description != want[tool.Name] {
			t.Errorf("%s description:\n got %q\nwant %q", tool.Name, tool.Description, want[tool.Name])
		}
		t.Logf("%s: %s", tool.Name, tool.Description)
	}
	for name := range want {
		if !seen[name] {
			t.Errorf("no tool %s", name)
		}
	}
}

// §12.2: every parameter has a description of one sentence, and the
// parameters that have a default in §8 say it.
func TestParameterDescriptions(t *testing.T) {
	e := start(t, nil)
	res, err := e.a.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defaults := map[string]string{
		"grep_logs.regex":             "default false",
		"grep_logs.output":            "lines (default)",
		"grep_logs.count":             "default 50",
		"get_surrounding_logs.before": "default 30",
		"get_surrounding_logs.after":  "default 5",
		"set_log_trap.regex":          "default false",
		"grep_logs.run_id":            "omitted, the most recently started run",
		"set_log_trap.run_id":         "omitted, the latest run, or the next run to start",
		"grep_logs.project_id":        "omitted, the only project held",
		"list_runs.project_id":        "omitted, every project",
		"check_log_traps.project_id":  "omitted, the only project held",
		"check_log_traps.run_id":      "omitted, the most recently started run and the traps waiting for the next run",
		"grep_logs.nodes":             "omitted, all nodes",
	}
	said := map[string]bool{}
	for _, tool := range res.Tools {
		schema, _ := tool.InputSchema.(map[string]any)
		props, _ := schema["properties"].(map[string]any)
		var params []string
		for name := range props {
			params = append(params, name)
		}
		sort.Strings(params)
		for _, name := range params {
			key := tool.Name + "." + name
			p, _ := props[name].(map[string]any)
			desc, _ := p["description"].(string)
			t.Logf("%s: %s", key, desc)
			// One sentence: it ends with its only full stop. ("e.g." is
			// the one abbreviation used.)
			body := strings.ReplaceAll(desc, "e.g.", "")
			if desc == "" || !strings.HasSuffix(desc, ".") || strings.Contains(strings.TrimSuffix(body, "."), ". ") {
				t.Errorf("%s: not one sentence: %q", key, desc)
			}
			if want, ok := defaults[key]; ok {
				said[key] = true
				if !strings.Contains(desc, want) {
					t.Errorf("%s: description lacks %q: %q", key, want, desc)
				}
			}
		}
	}
	for key := range defaults {
		if !said[key] {
			t.Errorf("no parameter %s", key)
		}
	}
}
