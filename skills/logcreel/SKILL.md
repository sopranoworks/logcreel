---
name: logcreel
description: Use when you start, test or debug JVM servers that send their logs to LogCreel — to check the servers came up, or to find why a test or a request failed. The logs of every node are already collected and can be grepped through the LogCreel MCP tools.
---

# LogCreel

The JVM servers of this project send their logs to LogCreel as they run.
Every node's logs are already there; nothing has to be added to a
server to get them. The LogCreel MCP server (usually
`http://127.0.0.1:9515/mcp`) is how they are read.

## Where things are

- A **project** is the name the servers send as `logcreel.project`; a
  **node** is what they send as `logcreel.node`. This repository's
  runbook or logging configuration says which.
- A **run** is one start of the system. `list_runs` shows the runs and
  their nodes; tools use the latest run unless given `run_id`.
- Each line is `#id time LEVEL node  message`, with `! exception` and
  `<- root cause` when the entry has them.

## Starting the servers

- Before starting them, or right after, `set_log_trap` with a `pattern`
  from the startup line of each node you need, then go on with your
  work: nothing waits. `check_log_traps` shows which traps have caught
  their line. A trap belongs to one run: set it again before each
  start.
- Check all of them at once: `grep_logs` with `min_level: INFO`, the
  `pattern`, `output: count` — the answer has a count per node.

## When a test or a request fails

1. `grep_logs` with `min_level: ERROR` (or `WARN`), narrowed with
   `pattern` or `nodes` if there are many.
2. `get_surrounding_logs` with `around: <#id>` — what led to it, on its
   node with `nodes`.
3. `get_log_detail` with `log_id: <#id>` — the whole entry and its stack
   trace.

## Before running again

`start_new_run` if something stays connected across runs (a database
that also logs here); otherwise stopping and starting the servers
starts a new run by itself.

If something you need was not kept (only errors and what led to them
are kept for long), raise its log level to WARN and run again.
