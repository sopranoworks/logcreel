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
	const want = "LogCreel has already collected the logs of the JVM servers that send to it — every node, as they run. Nothing has to be added to a server to get its logs, and the console output of several servers is interleaved, while here each line carries its node. Each start of the system is a run (`list_runs`). After starting the servers, check they came up with `grep_logs` (`output: count` gives a count per node) or wait with `wait_for_log`. When a test or a request fails, look for what happened on the server side: `grep_logs` with `min_level: ERROR` (each line shows the exception and its root cause), then `get_surrounding_logs` around the `#id` you found, then `get_log_detail` for the whole entry and its stack trace."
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
		"wait_for_log":         "Wait until a log line appears in the current run — after starting the servers, to know a node is up or a step has happened. Matches like `grep_logs`.",
		"grep_logs":            "grep over the servers' logs of a run, every node. To check the system came up: `min_level: INFO`, a `pattern` from the startup message, `output: count` (a count per node). To find what went wrong when a test or request failed: `min_level: ERROR`; each line shows the exception and its root cause. `pattern` matches everything shown of an entry, stack trace and fields included.",
		"get_surrounding_logs": "What happened just before and after an entry you found: `around` its `#id`, optionally on its node only (`nodes`).",
		"get_log_detail":       "One entry in full: the whole message, the stack trace as logged, and every field.",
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
		"grep_logs.regex":              "default false",
		"grep_logs.output":             "lines (default)",
		"grep_logs.count":              "default 50",
		"get_surrounding_logs.before":  "default 30",
		"get_surrounding_logs.after":   "default 5",
		"wait_for_log.regex":           "default false",
		"wait_for_log.timeout_seconds": "default 30",
		"grep_logs.run_id":             "omitted, the most recently started run",
		"wait_for_log.run_id":          "omitted, the latest run, or the next run to start",
		"grep_logs.project_id":         "omitted, the only project held",
		"list_runs.project_id":         "omitted, every project",
		"grep_logs.nodes":              "omitted, all nodes",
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
