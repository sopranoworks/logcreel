# LogCreel

LogCreel is a single-binary, in-memory daemon that receives Log4j2 logs
from the JVM processes on a development machine and serves them to AI
agents over MCP. An agent can start a cluster, find the error that
matters, trace back what led to it, fix the code, and run again.

JVM servers are what LogCreel is built for. Any other process can send
too — a script, a feed of sensor data, a program in another language —
by writing JSON lines over TCP ([below](#any-other-process)); everything
here applies to its lines as to a JVM's.

- **Let the water flow; keep the catch.** Ordinary logs pass through a
  bounded bucket and are dropped oldest-first. Warnings and errors are
  kept longer in a separate bucket, together with the entries of the same
  node that came just before and after them.
- **One instance per machine, every project.** LogCreel does not build or
  start anything. A project appears when its first log arrives, or when
  `start_new_run` or `set_log_trap` names it.
- **Runs.** Logs are grouped into runs, one per execution of the system
  under test. Stopping the whole cluster and starting it again begins a
  new run by itself.
- **Plain text for agents.** Each entry is turned into text when it is
  received, and that text is what is stored, searched and shown. A
  search answers one line per match, with the exception and its root
  cause; an entry's whole text only when asked.

All state is in memory and is lost when the daemon stops: a daemon
started again holds nothing, and numbers every project's runs from `r1`
and its traps from `t1`.

## Run it

Go 1.26.2 or later.

```sh
go build -o logcreel .
./logcreel
```

```
logcreel: config /home/me/.config/logcreel/config.yaml; receiving logs on 127.0.0.1:9514; MCP at http://127.0.0.1:9515/mcp
```

| | default |
|---|---|
| Log input | TCP `127.0.0.1:9514`, newline-delimited JSON |
| MCP | Streamable HTTP, `http://127.0.0.1:9515/mcp` |

Both listeners bind to loopback by default, the usual case: LogCreel and
the JVMs on one development machine. Stop the daemon with Ctrl-C or
`SIGTERM`.

## Configuration

The configuration file is `~/.config/logcreel/config.yaml`. Another path
can be given with `--config <path>` or the `LOGCREEL_CONFIG` environment
variable (`--config` wins). A missing file means all defaults; a file may
set only the keys it wants to change. There is no per-project
configuration.

The defaults:

```yaml
server:
  tcp_listen_addr: "127.0.0.1:9514"
  mcp_http_addr: "127.0.0.1:9515"
  mcp_endpoint: "/mcp"

storage:
  general_bucket_bytes: 67108864      # per project, all levels (64 MiB)
  error_bucket_bytes: 16777216        # per project, WARN and above + context (16 MiB)
  global_limit_bytes: 536870912       # whole daemon (512 MiB)
  general_ttl: "1h"                   # per entry, from arrival
  error_ttl: "6h"                     # per error entry, from arrival
  empty_project_release: "30m"        # an empty project is released after this
  context_before: 30                  # entries kept before each error, same node
  context_after: 5                    # entries kept after each error, same node

traps:
  max_per_run: 32                     # traps on one run

usage_log:
  enabled: true                                  # default true until the first release, false after
  path: "~/.local/state/logcreel/usage.jsonl"
  max_bytes: 10485760                            # rotate past this size (10 MiB)

json_mapping:
  timestamp:     ["@timestamp", "timestamp", "time"]
  level:         ["log.level", "level", "severity"]
  message:       ["message", "msg"]
  logger:        ["log.logger", "logger", "loggerName", "logger_name"]
  thread:        ["process.thread.name", "thread", "threadName", "thread_name"]
  service_name:  ["service.name", "serviceName", "app"]
  project_id:    ["logcreel.project", "projectId", "project.id"]
  node_id:       ["logcreel.node", "nodeId", "node.id"]
  run_id:        ["logcreel.run", "runId", "run.id"]
  trace_id:      ["trace.id", "traceId", "correlationId"]
  error_type:    ["error.type", "exception.class"]
  error_message: ["error.message", "exception.message"]
  stack_trace:   ["error.stack_trace", "stackTrace", "exception.stacktrace", "stack_trace"]
```

`tcp_listen_addr` and `mcp_http_addr` may be any address, for processes
LogCreel cannot run beside: on a machine with few resources, in
containers, on another host. LogCreel has no authentication and no
encryption: on an address that is not loopback, anyone who can reach it
can send logs and use the tools. That is your responsibility. At start
LogCreel warns once on standard error about each listen address that is
not loopback; it does not refuse it.

`json_mapping` says where each field is found in a log line. Each entry
is a list of candidate keys tried in order. A candidate containing dots
is tried first as one literal key (`"log.level"`, as ECS writes it) and
then as a nested path (`log` → `level`). With the recommended template
below, `json_mapping` needs no change; it is there for projects that keep
an existing JSON layout.

JSON is only how an entry arrives. On receipt it is converted, once, to
the text an agent reads (below, under `get_log_detail`) and the one line
the searches show; the JSON is not kept. When a bucket is full its
oldest entries are removed. An entry is counted by the length of its
text plus the length of that one line. A line longer than
`general_bucket_bytes`, one that is not a JSON object, or one whose
entry is larger than `general_bucket_bytes` once converted is not
stored; LogCreel records an ERROR entry of its own (node `logcreel`) in
its place and keeps the connection open.

## Point a JVM at it

The sender files are part of the skill, in `skills/logcreel/senders/`,
so that they reach every repository the skill is installed in
([Install the skill](#install-the-skill)); there they are under
`.claude/skills/logcreel/senders/`. For Log4j2 the recommended setup is:

- `skills/logcreel/senders/log4j2/LogCreelLayout.json` — a
  `JsonTemplateLayout` event template based on ECS. The stack trace is
  sent as one string.
- `skills/logcreel/senders/log4j2/log4j2.xml` — a sample configuration
  with a `SocketAppender` that sends to `127.0.0.1:9514` using that
  template.

Put both files on the application's classpath, add
`log4j-layout-template-json` next to `log4j-core`, and start each JVM
with:

```sh
java -Dlogcreel.project=shop -Dlogcreel.node=node-a ... 
```

The sample configuration sends four additional fields, each read from a
system property set at JVM start:

| field | property | required | meaning |
|---|---|---|---|
| `logcreel.project` | `-Dlogcreel.project=…` | yes | The project the logs belong to. Without it they go to project `default`. |
| `logcreel.node` | `-Dlogcreel.node=…` | yes for clusters | The node within the cluster. Context around an error is collected per node, and without it a reconnecting JVM shows up as a new node. |
| `logcreel.run` | `-Dlogcreel.run=…` | no (parallel executions only) | Puts the logs in a run named `ext:<name>`, to keep parallel executions of the same project apart. |
| `service.name` | `-Dlogcreel.service=…` | no | The service name. |

Each field is written with `format="JSON"` and a default-empty lookup,
`value='"${sys:logcreel.project:-}"'`, so a property that is not set
arrives as `""`, which LogCreel counts as absent. MDC is not used for
these, because threads without the MDC value would split a run.
`trace.id` is taken from the thread-context key `trace.id`.

If an application already has a `log4j2.xml`, copy the `<Socket>`
appender from the sample into it and reference it from the loggers,
beside the appenders it already has: the console or file output stays
as it is.

### Logback

A JVM that logs through Logback can send to LogCreel with
[`logstash-logback-encoder`](https://github.com/logfellow/logstash-logback-encoder):
its `LogstashTcpSocketAppender` with the default `LogstashEncoder` sends
one JSON object per line. The names it gives its fields (`@timestamp`,
`level`, `message`, `logger_name`, `thread_name`, `stack_trace`) are
among the default candidates, so `json_mapping` needs no change.
`logcreel.project`, `logcreel.node` and, if used, `logcreel.run` and
`service.name` are given as the encoder's `customFields`.

The skill ships a sample, `skills/logcreel/senders/logback/logback.xml`:
a console appender as an existing configuration would have, and beside
it, attached to the root logger, the appender to add:

```xml
<appender name="LOGCREEL" class="net.logstash.logback.appender.LogstashTcpSocketAppender">
  <destination>${logcreel.destination:-127.0.0.1:9514}</destination>
  <encoder class="net.logstash.logback.encoder.LogstashEncoder">
    <customFields>{"logcreel.project":"${logcreel.project:-}","logcreel.node":"${logcreel.node:-}"}</customFields>
  </encoder>
</appender>
```

The names come from the same system properties as for Log4j2
(`-Dlogcreel.project=…`, `-Dlogcreel.node=…`); a property that is not
set arrives as `""`, which LogCreel counts as absent.

`LogstashEncoder` sends no separate exception type and message: an
entry's line takes what follows `!` from the first line of the stack
trace.

### Any other process

A process that is neither (a script, a feed of sensor data, a program
in another language) sends by opening TCP to the input address and
writing one JSON object per line, for example:

```
{"@timestamp":"2026-11-27T12:00:01.234Z","level":"INFO","message":"reading 42.1","logcreel.project":"sensors","logcreel.node":"probe-1"}
```

The fields are found by the default `json_mapping`; every other field is
kept in the entry's text and can be grepped. A connection that stays
open stays in its run. In a stream that never stops, old lines flow out:
what must not be lost is sent at WARN or above.

## Register it with an MCP client

LogCreel speaks MCP over Streamable HTTP. Register the URL
`http://127.0.0.1:9515/mcp` as an HTTP server in the client; for clients
configured with a JSON file this usually looks like:

```json
{
  "mcpServers": {
    "logcreel": {
      "type": "http",
      "url": "http://127.0.0.1:9515/mcp"
    }
  }
}
```

Several agents can be connected at once. How an agent works, and the
tool for each step:

| step | tool |
|---|---|
| see and separate runs | `list_runs`, `start_new_run` |
| know when the system has come up, or a step has happened | `set_log_trap`, then `check_log_traps` |
| check it came up; find errors | `grep_logs` |
| look around what was found | `get_surrounding_logs` |
| open one entry | `get_log_detail` |

There is no tool for reading a run through from one end to the other,
and no tool that waits: every call returns at once.

`project_id` may be omitted while only one project is held, and `run_id`
defaults to the most recently started run. `start_new_run` and
`set_log_trap` create a project that is not held yet, so a first start
can be labelled and trapped; the trap then takes the project's first
run. While the latest run has received nothing,
`start_new_run` returns that run instead of starting another, and a
given label replaces its label. `nodes` and `service_name` filter every
tool that returns entries. Every tool answers in plain text, and
everything is selected and shown in `log_id` order, which is arrival
order.

### `grep_logs`

grep over the logs of a run. Parameters, all optional: `min_level` (this
level or above), `pattern` (matched against everything shown of an
entry, its text and its line: the message, the stack trace with its
causes, and the `key=value` fields; a case-sensitive substring), `regex`
(`pattern` is Go RE2; `(?i)` for case-insensitive; as in grep, `^` and
`$` match at the start and end of every line of the text), `trace_id`
(exact), `newer_than` (a position; only entries above it), `output`
(`lines`, the default, or `count`) and `count` (the most entry lines
shown, default 50).

To check that the system came up, count the matches per node:

```
grep_logs {"min_level": "INFO", "pattern": "Server ready", "output": "count"}

run r2 project shop started 2026-11-19 12:00:01 open
3 matches: node-a 1, node-b 1, node-c 1
```

Nodes are in order of their first match; with none it answers
`0 matches`.

To find errors:

```
grep_logs {"min_level": "ERROR"}

run r2 project shop started 2026-11-19 12:00:01 open
#1042 12:00:01.234 ERROR node-a  Order 778 failed  [+3 lines]  ! java.lang.IllegalStateException: pool exhausted  <- java.net.ConnectException: Connection refused
1 matches, 1 shown
```

### Line formats

One line per entry, from `grep_logs` and `get_surrounding_logs`, and
inside a trap line:

```
#1042 12:00:01.234 ERROR node-a  Order 778 failed  [+3 lines]  ! java.lang.IllegalStateException: pool exhausted  <- java.net.ConnectException: Connection refused
```

- `#1042` is the entry's `log_id` within its run; the time is the
  entry's own timestamp.
- `[+N lines]` marks a multi-line message cut to its first line.
- `! <type>: <message>` is there when the entry has an exception, and
  `<- <root cause>` when its stack trace has a root cause (the last
  `Caused by:` line).

A line shows only the entry's time, level, node and message. Which code
wrote it (its logger), its thread, MDC values and every other field it
was sent with are not on the line: `get_log_detail` with the line's
`#id` shows them.

After the entries `grep_logs` writes the match line:

```
12 matches, 12 shown
40 matches, newest 20 shown
40 matches, first 20 after #300 shown
```

Without `newer_than` the newest `count` matches are shown; with it, the
first `count` above it, so nothing between it and them is skipped.

`grep_logs` and `get_surrounding_logs` end with a note only when the
`log_id`s they searched include some that have flowed out:

```
note: #21-#59 have partly flowed out; only errors and their context remain there
```

`#21-#59` are the lowest and highest flowed-out `log_id`s within what was
searched: for `grep_logs`, `log_id`s 1 (or `newer_than` + 1) up to the
run's last; for `get_surrounding_logs`, from the lowest entry returned
below `around` to the highest returned above it, or to the run's first
or last `log_id` on a side where fewer entries were found than asked
for.

`get_surrounding_logs` takes `around` (required), `before` (default 30)
and `after` (default 5). From the held entries that match the filters it
returns the entry at `around` if there is one, the `before` entries with
the highest `log_id`s below it and the `after` entries with the lowest
`log_id`s above it. A position (`newer_than`, `around`) is any integer:
it need not be the `log_id` of a held entry, or of any entry.

`get_log_detail` takes an exact `log_id`, the `#id` of a line, and
returns the entry in full: the whole message, the stack trace as logged,
and every field it was sent with — the logger (which code wrote the
line), the thread, MDC and the rest. It is the last step after a
failure, and it is also where to look whenever the question is where a
line came from or what it carries beyond what the line shows. The answer
is the entry's text, as it was stored:

```
run r2 project shop started 2026-11-19 12:00:01 open
#1042
2026-11-19 12:00:01.234 ERROR node-a orders
Order 778 failed
java.lang.IllegalStateException: pool exhausted
	at com.example.Pool.take(Pool.java:88)
Caused by: java.net.ConnectException: Connection refused
	at sun.nio.ch.Net.connect0(Native Method)
log.logger=com.example.OrderService
process.thread.name=main
trace.id=4bf92f3577b34da6
labels.tenant=acme
```

The first line of the text is the time with its date, the level, the
node and the service (`-` if absent). Then come the whole message, the
whole stack trace, and one `key=value` line for every other field the
entry was sent with, in the order received: nested objects are flattened
with dots, a line break inside a string value is written `\n`, and a
value that is not a string is written as JSON. The logger, the thread,
MDC values and the trace id are among these lines; the project and the
run are not, because the first line of the answer names them. An entry that is no longer held answers
`error: #<id> has flowed out`; a `log_id` above the run's last one,
`error: #<id> does not exist (last #<last>)`.

`list_runs` writes `project <name>` and one line per run:

```
r1  2026-11-19 11:58:46  closed  auto  812 entries  last #1050  node-a,node-b  "label"
```

A project's runs are named `r1`, `r2`, …, and its traps `t1`, `t2`, …;
a number is not used again while the daemon runs, also when the project
was released in between (below, under [Traps](#traps)).

While the daemon holds no project, `list_runs` without `project_id`
answers:

```
no projects are held: nothing has sent logs here yet (the logcreel skill says how to send them)
```

### Traps

No tool waits for a log line. To know when a node has come up or a step
of a test has happened, set a trap and look at it later:

```
set_log_trap {"nodes": ["login"], "min_level": "INFO", "pattern": "incoming servers:"}

t1 [nodes login, min_level INFO, pattern "incoming servers:"] waiting on r3 since 17:45:05
```

`set_log_trap` takes `pattern` (required), `regex` and `min_level` as
`grep_logs` does, with `nodes`, `service_name` and `run_id`. It returns
at once. Without `run_id` the trap is on the latest run; if that run is
closed, or the project has no run yet, it is for the next run to start,
so that it does not catch the previous execution:

```
t2 [pattern "Started OrderService"] waiting for the next run since 17:45:05
```

The trap catches the first entry that matches — among those the run
already holds, then as entries are received — and keeps that entry's
line, so what was caught stays visible after the entry itself has
flowed out. `check_log_traps` shows the traps of the most recently
started run and those waiting for the next run, whichever agent set
them:

```
check_log_traps {}

project shop
t1 [nodes login, min_level INFO, pattern "incoming servers:"] caught in r3: #441 17:46:35.807 INFO login  incoming servers:List(…)  (+2 more)
t2 [pattern "Started OrderService"] waiting for the next run since 17:45:05
```

`(+N more)` counts the entries of that run that matched after the
caught one. The conditions are written in the order `run`, `nodes`,
`service_name`, `min_level`, `pattern` (`regex "…"` with `regex`), the
level by its name and the nodes sorted; setting a trap with the same
conditions on the same run returns the trap already held. With no trap
to show, the answer is `no traps` after the `project` line.

A trap belongs to its run. A trap waiting for the next run takes the
next run that starts, by itself or from `start_new_run`. A trap that has
a run catches only that run's entries and is never moved to another: a
new run starts with no trap of its own except those that were waiting
for it, so to trap the same line in the next run the trap is set again.
An earlier run's traps, with what they caught, are shown with `run_id`;
a run that is not held is an error:

```
check_log_traps {"run_id": "r2"}
```

A trap and what it caught are kept as long as its run is held, that is,
until the project is released. There is no time limit and no tool to
remove a trap. Traps do not keep a project held: a project that has held
no entries for `empty_project_release` is released, its runs, traps and
entries with it.

What a release does not take is the project's last run number and last
trap number. The daemon keeps them for every project name it has held,
and a project created again under that name goes on from them: after
`r3` its first run is `r4`, after `t13` its first trap is `t14`. A run
or trap id written down earlier therefore never comes to name another
run or trap. A project that had no run when it was released (one a trap
created) still starts at `r1`. The numbers are lost only when the daemon
stops: a daemon started again begins at `r1` and `t1`.

A run has at most `traps.max_per_run` traps (default 32, at least 1);
the traps waiting for the next run count towards it. Every entry that
arrives is matched against every trap of its run, caught or not, so
traps cost receipt time ([Throughput](#throughput)); the traps of other
runs are not visited. Setting one more is refused, while a call that
returns a trap already set is not:

```
error: run r3 has 32 traps already (traps.max_per_run)
error: the next run has 32 traps already (traps.max_per_run)
```

## Install the skill

The repository's `skills/` directory holds one skill, `logcreel`, which
tells an agent that the servers' logs are already collected and which
tool to reach for when, and, where a process does not send to LogCreel
yet, how to add a sender; the sender files above are in its `senders/`
directory. `logcreel skill …` installs it into a target
repository — the one whose JVM servers send their logs to LogCreel — in
the same way `shoka-cli skill` distributes Shoka's skills. From that
repository:

```sh
logcreel skill update  --repo <path of the LogCreel repository>
logcreel skill install --repo <path of the LogCreel repository>
```

`update` fetches the skill set into a local cache (it needs `git`);
`install` copies it from the cache into `.claude/skills/`. The cache is
kept per source, so every subcommand takes the same `--repo`.

Without `--repo` the source is LogCreel's own repository on GitHub,
`https://github.com/sopranoworks/logcreel.git`. The repository is there,
but it is not yet offered for use: for now the skill is installed, as
above, and updated with `--repo` and the path of the local repository:

```sh
logcreel skill update  --repo <path of the LogCreel repository>
logcreel skill upgrade --repo <path of the LogCreel repository>
```

The local repository and the one on GitHub are different sources with
different caches: a project's skill is kept up to date from the source
it was installed from.

```
logcreel skill update       [--repo URL-OR-PATH] [--ref REF]
logcreel skill install      [--repo URL-OR-PATH] [--runtime claude|gemini] [--global] [<name>...]
logcreel skill list         [--repo URL-OR-PATH] [--runtime claude|gemini] [--global]
logcreel skill outdated     [--repo URL-OR-PATH] [--runtime claude|gemini] [--global]
logcreel skill upgrade      [--repo URL-OR-PATH] [--runtime claude|gemini] [--global]
logcreel skill make-current [--repo URL-OR-PATH] [--ref REF] [--force] [--runtime claude|gemini] [--global]
logcreel skill prune        [--repo URL-OR-PATH] [--runtime claude|gemini] [--global]
```

- `--runtime gemini` installs into `.gemini/skills/` instead; `--global`
  into `~/.claude/skills/` or `~/.gemini/skills/`.
- `install` without a name installs the whole set.
- `outdated` lists the installed skills that differ from the cache and
  `upgrade` copies those again; `make-current` does `update`, `upgrade`
  and `prune` in one step.
- `prune` removes installed skills that are no longer in the set, and
  only ones LogCreel distributed: each carries a `.skill-meta.yaml`
  with the signature `logcreel`.

In the target repository the installed skill is agent material and is
not committed. The agent also needs the MCP server registered, as
above.

`logcreel` with no subcommand runs the daemon.

## Usage log

Every tool call is recorded, so that how agents use the tools can be
read afterwards. The log is for the operator: no tool reads it, and it
changes nothing an agent sees.

It is an option, `usage_log.enabled`. Until the first release its
default is `true`, so that use during development is recorded without
anyone turning it on; from the first release the default is `false`.

When enabled, it is written to `~/.local/state/logcreel/usage.jsonl`
(`usage_log.path`, which must not be empty; `~` is the home directory,
and the directory is created if missing). One JSON object per line is
appended when a call returns:

```json
{"time":"2026-11-20T10:00:01.234+09:00","session":"…","client":"claude-code 2.1.306","tool":"grep_logs","args":{"min_level":"ERROR","pattern":"ConnectException"},"project":"shop","run":"r3","error":false,"out_bytes":412,"out_lines":4,"ms":3}
```

| field | |
|---|---|
| `time` | when the call arrived, in the daemon's local time |
| `session` | the MCP session id |
| `client` | the client's name and version from its `initialize`, as given |
| `tool` | the tool called |
| `args` | the arguments as received, including any that were refused |
| `project`, `run` | the project and run the call resolved to, `null` if it resolved to none |
| `error` | whether the result was an `error:` line |
| `out_bytes`, `out_lines` | the size of the text returned; the text itself is not recorded |
| `ms` | wall time of the call |

When the file would exceed `usage_log.max_bytes` it is renamed to
`<path>.1`, replacing any earlier one, and a new file is started. A
failure to write the log never fails a call; it is reported once on
standard error.

To turn the log off, whatever `path` says (nothing is recorded and
nothing is created):

```yaml
usage_log:
  enabled: false
```

## Tests

```sh
go vet ./...
go test -race ./...
sh test/log4j2/run.sh    # a real Log4j2 JVM sending to LogCreel, in Docker
sh test/logback/run.sh   # a real Logback JVM sending to LogCreel, in Docker
```

The last two need Docker. Each builds and runs LogCreel in one container
and real JVMs in another: Log4j2 using the files in
`skills/logcreel/senders/log4j2/` unchanged, Logback using
`logstash-logback-encoder` and the sample
`skills/logcreel/senders/logback/logback.xml` unchanged. Both containers
are removed when it ends.

## Throughput

Lines per second received and held, with the default configuration:

| lines sent from | no trap | 32 regex traps on the run |
|---|---|---|
| one connection | 497,790 | 230,554 |
| four connections at once | 1,430,210 | 304,943 |

- Each line is 300 bytes, newline included: a JSON object of the shape
  the Log4j2 template sends (timestamp, level, message, logger, thread,
  project, node).
- The 32 traps (`traps.max_per_run`) are regular expressions,
  `Started OrderService01 in [0-9.]+ seconds` to `…32…`, that no line
  matches, so every line is matched against all 32.
- Measured on an Intel Core i9-13900K (32 logical CPUs), 64 GB of
  memory, macOS 15.7.5, Go 1.27.2, with the sender and the daemon in one
  process. Each figure is the median of three runs.

It is measured by a test in the repository, run on demand:

```sh
nice -n 10 go test -tags throughput -count=1 -v ./test/throughput/
```

The test sends over TCP to a daemon with the default configuration (on
ephemeral ports, its usage log in a temporary directory) and takes the
time from the first line sent until `list_runs` shows every line held.
The default general bucket holds about 220,000 such lines, which are
received in well under a second, so one case is several rounds of
200,000 lines, each to a daemon of its own, until the rounds together
have lasted three seconds; the figure is all the lines sent divided by
the summed time. A round in which fewer lines are held than were sent
fails the test.

## License

MIT. See [LICENSE](LICENSE).
