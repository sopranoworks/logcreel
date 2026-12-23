---
name: logcreel
description: Use when you start, test or debug JVM servers that send their logs to LogCreel — to check the servers came up, or to find why a test or a request failed. The logs of every node are already collected and can be grepped through the LogCreel MCP tools. Also when a process's logs or data are not in LogCreel yet — how to send them (Log4j2, Logback, or any process over TCP).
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
- Which code wrote a line (its logger), its thread, MDC and every other
  field sent with it are not on the line: `get_log_detail` with
  `log_id: <#id>` shows them. When you ask yourself where a line comes
  from, look there before saying the logs do not show it.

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

## When the logs are not in LogCreel

If `list_runs` shows no project for the processes you work on, or not
the nodes you expect, they do not send here yet. Add a sender beside
their existing output: a logger can have several appenders, and the
console or file output stays as it is. Name the system with
`logcreel.project` (one name for all its processes) and each process
with `logcreel.node`.

- **Log4j2**: put `senders/log4j2/LogCreelLayout.json` on the classpath
  and add the `SocketAppender` of `senders/log4j2/log4j2.xml`; start
  each JVM with `-Dlogcreel.project=… -Dlogcreel.node=…`.
- **Logback**: add the dependency
  `net.logstash.logback:logstash-logback-encoder` and the `LOGCREEL`
  appender of `senders/logback/logback.xml` to the root logger; the same
  `-D` properties.
- **Any other process** (a script, a feed of sensor data, another
  language): open TCP to `127.0.0.1:9514` and write one JSON object per
  line:

  ```
  {"@timestamp":"2026-11-27T12:00:01.234Z","level":"INFO","message":"reading 42.1","logcreel.project":"sensors","logcreel.node":"probe-1"}
  ```

  Other fields are kept and can be grepped. In a stream that never
  stops, old lines flow out: send at WARN what must not be lost, and
  trap what you wait for.

The `senders/` files are in this skill's directory.
