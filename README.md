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

LogCreel comes as a `.deb` for Linux, as a `tar.gz` for macOS, and as a
Dockerfile with a compose file (below, from [Linux: a system
service](#linux-a-system-service)). From the source, with Go 1.26.2 or
later:

```sh
go build -o logcreel .
./logcreel start
```

```
logcreel: config /home/me/.config/logcreel/config.yaml; receiving logs on 127.0.0.1:9514; MCP at http://127.0.0.1:9515/mcp
```

| | default |
|---|---|
| Log input | TCP `127.0.0.1:9514`, newline-delimited JSON |
| MCP | Streamable HTTP, `http://127.0.0.1:9515/mcp` |

Both listeners bind to loopback by default, the usual case: LogCreel and
the JVMs on one development machine.

### The commands

```
logcreel start [--config PATH] [--daemon]
logcreel stop  [--config PATH]
logcreel version
logcreel skill …
logcreel help | -h | --help
```

`logcreel` alone prints this usage, with a line on what each command
does, on standard error and exits 2; `help`, `-h` and `--help` print it
on standard output and exit 0. An unknown command is refused with
`logcreel: unknown command "<x>"` and the usage, exit 2. Nothing starts
a daemon but `start`.

- `logcreel start` runs the daemon in the foreground: it prints the
  startup line above on standard error and runs until Ctrl-C or
  `SIGTERM`. This is how systemd, launchd and Docker run it (below).
- `logcreel start --daemon` (Linux and macOS) runs it detached. It starts
  `logcreel start` again as a child in a new session, with its standard
  output and error appended to `daemon.log_file`, waits until the child
  is listening, writes the pid file `daemon.pid_file` and prints the
  child's startup line, then exits 0 while the daemon goes on. The pid
  file is one line, `<pid> <MCP URL> <TCP address>`, with the addresses
  as actually bound. If a daemon started this way is already running, it
  is refused: `logcreel: already running (pid <n>, MCP at <url>)`, exit
  1. If the child exits first, or does not listen within 10 seconds,
  `start --daemon` prints `logcreel: the daemon did not start; its log:
  <daemon.log_file>` and the last lines the child wrote there (at most
  20), exits 1 and leaves no pid file.
- `logcreel stop` (Linux and macOS) ends the daemon that `start --daemon`
  started, the one its pid file names: `SIGTERM`, then `logcreel:
  stopped (pid <n>)` once it has exited, exit 0. With no pid file it
  answers `logcreel: no daemon started with --daemon (no pid file at
  <path>)`, exit 1. A pid file whose process is gone, or whose MCP URL
  does not answer (a pid taken again by another process), is stale:
  `stop` removes it and answers `logcreel: not running (stale pid file
  <path> removed)`, exit 1, and `start --daemon` replaces it. If the
  daemon has not exited within 10 seconds, `stop` says so, exit 1, and
  sends nothing stronger. A daemon in the foreground is ended by its
  signal, a service by its service manager.
- `logcreel version` prints the version.
- `logcreel skill …` installs LogCreel's skill ([Install the
  skill](#install-the-skill)).

`start --daemon` and `stop` read the same configuration as the daemon
(`--config`, `LOGCREEL_CONFIG`, the default path), so a `stop` given the
same `--config` finds the daemon its `start --daemon` started.

### The version

The version is built into the binary. The packages are built with it
(`1.0.0-rc1` is the first); a `go install
github.com/sopranoworks/logcreel@v1.0.0-rc1` takes it from the module;
any other build, such as `go build` from a checkout, is `devel`.
`logcreel version` prints it, and MCP clients are given it as the
server's version.

## Linux: a system service

On Ubuntu 22.04 and 24.04 (amd64 or arm64), the `.deb` makes LogCreel
the machine's: a system service, started at boot, used by every user and
by headless and sandboxed processes that have no user session.

```sh
sudo dpkg -i logcreel_1.0.0-rc1_amd64.deb
```

It installs:

- `/usr/bin/logcreel`;
- `/etc/logcreel/config.yaml`, a conffile (changes made to it are kept
  across upgrades): the defaults below, with the usage log at
  `/var/lib/logcreel/usage.jsonl` and the pid and log files of `start
  --daemon` at `/var/lib/logcreel/logcreel.pid` and `.log` (the user
  `logcreel` has no home); both listeners are on loopback;
- `/usr/lib/systemd/system/logcreel.service`, which runs `logcreel start
  --config /etc/logcreel/config.yaml` as the user `logcreel`, restarts it
  if it fails, and keeps its state in `/var/lib/logcreel`.

The package's own version, as dpkg sees it, writes the pre-release with
`~`: `1.0.0~rc1` for `1.0.0-rc1`, so that dpkg orders it before `1.0.0`
and the release replaces the rc on upgrade. The file name and the
binary's version keep `1.0.0-rc1`.

On install the package creates the system user and group `logcreel` (no
login shell, no home) and the directory `/var/lib/logcreel` owned by it,
and enables and starts the service; an upgrade
restarts it; removal stops and disables it. A purge leaves the user and
group, which may own files.

Every user of the machine reaches it at `127.0.0.1:9514` and
`http://127.0.0.1:9515/mcp`: loopback is the machine's, not a user's.
What one user's processes send, any user can read, since LogCreel has no
authentication; projects are kept apart by name only. Each user
installs the skill into their own repositories with `logcreel skill …`.

Without systemd (a container, a sandbox) the package installs all the
same, and LogCreel is run with `logcreel start`, in the foreground or
with `--daemon`.

## macOS: a LaunchAgent

On macOS LogCreel runs as a LaunchAgent of your user: started when you
log in, started again if it exits, with your configuration
(`~/.config/logcreel/config.yaml`; without one, the defaults). Its
output goes to `~/Library/Logs/logcreel.log`. The `tar.gz` for your Mac
(`darwin-arm64` for Apple silicon, `darwin-amd64` for Intel) holds
`logcreel`, `com.sopranoworks.logcreel.plist` and `INSTALL.md`, which
says:

In the directory the archive was unpacked into:

```sh
sudo mkdir -p /usr/local/bin
sudo cp logcreel /usr/local/bin/
sed "s|__HOME__|$HOME|g" com.sopranoworks.logcreel.plist > ~/Library/LaunchAgents/com.sopranoworks.logcreel.plist
launchctl bootstrap gui/$(id -u) ~/Library/LaunchAgents/com.sopranoworks.logcreel.plist
```

To stop it:

```sh
launchctl bootout gui/$(id -u)/com.sopranoworks.logcreel
```

It starts again at your next login while the plist is in
`~/Library/LaunchAgents/`; move the plist out of there to keep it
stopped.

## Docker

The repository has a `Dockerfile` and a `compose.yaml`; no image is
published. From the repository:

```sh
docker compose up -d
```

The ports are published on the host's loopback only. Agents on the host
use `http://127.0.0.1:9515/mcp`; JVMs on the host send to
`127.0.0.1:9514`, and JVMs in containers on the same compose network to
`logcreel:9514`. When 9514 or 9515 is taken on the host, as by a
LogCreel already running there, `LOGCREEL_TCP_PORT` and
`LOGCREEL_MCP_PORT` move the host side:

```sh
LOGCREEL_TCP_PORT=19514 LOGCREEL_MCP_PORT=19515 docker compose up -d
```

In the container LogCreel listens on `0.0.0.0` (its warning about that
on standard error is expected) and runs as a non-root user. Its
configuration is `/etc/logcreel/config.yaml`, the defaults below with
both listeners on `0.0.0.0` and the usage log in the volume
`/var/lib/logcreel`. To use a configuration of your own, mount it over
that file, for example in a `compose.override.yaml`:

```yaml
services:
  logcreel:
    volumes:
      - ./my-logcreel.yaml:/etc/logcreel/config.yaml:ro
```

The image's binary reports the version `devel` unless one is given when
it is built:

```sh
docker compose build --build-arg VERSION=1.0.0-rc1
```

## Release artifacts

The packages are built by one script, given the version:

```sh
sh scripts/package.sh 1.0.0-rc1
```

It needs only Docker: the binaries are built with `CGO_ENABLED=0` and
the version set, in the `golang` image, and the `.deb` with nfpm from its
image. It writes into `dist/`, which git does not track:

```
dist/logcreel_1.0.0-rc1_amd64.deb
dist/logcreel_1.0.0-rc1_arm64.deb
dist/logcreel_1.0.0-rc1_darwin-amd64.tar.gz
dist/logcreel_1.0.0-rc1_darwin-arm64.tar.gz
dist/SHA256SUMS
```

A GitHub Actions workflow (`.github/workflows/release.yml`), run when a
tag `v*` is pushed, first checks that CI (`ci.yml`, see [CI](#ci))
succeeded on the tagged commit (`scripts/release-check-ci.sh`, which
only reads the GitHub API); if it did not, the workflow fails, naming
the commit and what it found, before building or creating anything.
It then runs the same script with the tag's version (the tag without
its `v`) and attaches these five files to that tag's GitHub Release
(`scripts/release-upload.sh`). If the tag has no Release, it creates one titled the tag, a
pre-release when the version has a pre-release part (`1.0.0-rc1`), so
that GitHub does not show an rc as the latest release. If the Release
exists, the files are added to it; a file of the same name already
attached is never replaced: the workflow fails, naming it, before
uploading any. It pushes, tags and publishes nothing else. The same command
run locally builds the same files, so they can be checked before a tag
exists.

What is built comes from the tag; what talks to GitHub comes from the
workflow's own commit. The packages are built from the tag's tree, with
the tag's `scripts/package.sh` and packaging files. The CI check and the
upload (`scripts/release-check-ci.sh`, `scripts/release-upload.sh`) are
run from a second checkout, of the commit the workflow runs from: the
tag when the tag is pushed, `main`'s head when the workflow is run by
hand.

### Releasing a version

1. Push `main`.
2. Wait for `ci.yml` to pass on that commit.
3. Run `scripts/ci.sh` locally on `git archive` of that commit (see
   [CI](#ci)).
4. Push the tag `v<version>` on that commit.

If the release run fails after the tag is pushed, run it again for the
same tag by hand: Actions, `release`, Run workflow, with the tag as
input (`workflow_dispatch`). The workflow checks out that tag and does
the same. Run by hand from `main`, it takes from `main` the workflow
file, `scripts/release-check-ci.sh` and `scripts/release-upload.sh`, and
from the tag the source, `scripts/package.sh` and the packaging files.
So if the failure was on GitHub's side (the workflow or one of those two
scripts), fix it on `main` first, and the hand run uses the fix. The
tag and the version stay: a version is never changed because a release
run failed.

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
  enabled: true                                  # default true until 1.0.0 (the rc versions included), false from 1.0.0
  path: "~/.local/state/logcreel/usage.jsonl"
  max_bytes: 10485760                            # rotate past this size (10 MiB)

daemon:                                          # only for --daemon and stop
  pid_file: "~/.local/state/logcreel/logcreel.pid"
  log_file: "~/.local/state/logcreel/logcreel.log"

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

`daemon` names the pid file and the log file of `start --daemon` and
`stop` ([The commands](#the-commands)); a leading `~` is the home
directory, as in `usage_log.path`. A daemon in the foreground uses
neither.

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
the same way `shoka-cli skill` distributes Shoka's skills. The packages
do not install it: each user installs it into their own repositories.
From that repository:

```sh
logcreel skill update
logcreel skill install
```

`update` fetches the skill set into a local cache; `install` copies it
from the cache into `.claude/skills/`. Without `--repo` the source is
LogCreel's own repository on GitHub,
`https://github.com/sopranoworks/logcreel.git`, so `update` needs `git`
and the network. It fetches the tag of the binary's own version,
`v<version>` (`v1.0.0-rc1` for `1.0.0-rc1`), so that the skill installed
is the one written for that binary's tools.

`--repo` with the path of a local LogCreel repository is for
development. With `--repo`, or with a `devel` build, `update` fetches
the source's default branch. `--ref` names a branch or tag, and always
wins.

```sh
logcreel skill update  --repo <path of the LogCreel repository>
logcreel skill install --repo <path of the LogCreel repository>
```

The cache is kept per source, so every subcommand takes the same
`--repo`. The local repository and the one on GitHub are different
sources with different caches: a project's skill is kept up to date
from the source it was installed from.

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

## Usage log

Every tool call is recorded, so that how agents use the tools can be
read afterwards. The log is for the operator: no tool reads it, and it
changes nothing an agent sees.

It is an option, `usage_log.enabled`. Until `1.0.0`, the rc versions
included, its default is `true`, so that use during development and the
rc period is recorded without anyone turning it on; from `1.0.0` the
default is `false`.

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
sh test/package/run.sh <scratch directory>   # the release packages
sh test/docker/run.sh    # the Dockerfile and compose.yaml
```

The last four need Docker. The two JVM tests each build and run
LogCreel (`logcreel start`) in one container and real JVMs in another:
Log4j2 using the files in `skills/logcreel/senders/log4j2/` unchanged,
Logback using `logstash-logback-encoder` and the sample
`skills/logcreel/senders/logback/logback.xml` unchanged. Both containers
are removed when it ends.

`test/package/run.sh` runs `scripts/package.sh 1.0.0-rc1`, checks each
`.deb`'s files and control data (the control version `1.0.0~rc1`, which
dpkg orders before `1.0.0`), installs the amd64 one in Ubuntu 24.04
and 22.04 containers and runs it there as the user `logcreel`, in the
foreground and with `start --daemon` and `stop`, checks
the unit with `systemd-analyze verify`, removes and purges the package;
on macOS it unpacks the two archives into the scratch directory given
and checks them (nothing is loaded into launchd); and it verifies
`SHA256SUMS`. `test/docker/run.sh` brings LogCreel up with `docker
compose` under a project name of its own, on free host ports, sends a
line and reads it back over MCP (from a container that reaches the host's
loopback at `host.docker.internal` on Docker Desktop, from the host's
network on Docker Engine on Linux), and takes everything down with `docker
compose down -v`; the image it built is left (`sh test/docker/run.sh
--no-cache` builds it without Docker's build cache). Every container the
scripts start is removed when they end.

## CI

`scripts/ci.sh` is the whole of CI. Given a source tree, it runs, each
in new containers of the images the tests use, with no Go module or
build cache mounted or kept and no Docker build cache:

1. `go vet ./...` and `go vet -tags <tag>` of each build-tagged test
   package (`log4j2`, `logback`, `docker`, `package`, `throughput`), and
   `actionlint` v1.7.12 (`go run` in the `golang` image) on the
   workflow files `ci.yml` and `release.yml`, so that an error in a
   workflow is caught by CI and by a local run, not by the first tag.
   actionlint finds workflows only in a git repository, and a tree made
   by `git archive` is not one (the runner's checkout is), so it runs in
   a copy of the tree made a git repository (`git init`) inside its
   container; nothing is written to the tree;
2. `go test -race -count=1 ./...`;
3. `scripts/package.sh 0.0.0-ci`;
4. `scripts/release-upload.sh` and `scripts/release-check-ci.sh` against
   a stub `gh` (`scripts/ci/release-cases.sh`), which reaches nothing;
5. `test/package/run.sh` and `test/docker/run.sh --no-cache`;
6. `test/log4j2/run.sh` and `test/logback/run.sh`.

It stops at the first step that fails, naming it, and prints each
step's time and the total. It needs only Docker and a POSIX shell.

GitHub Actions runs it (`.github/workflows/ci.yml`) on every push to
`main` and every pull request, on `ubuntu-latest`, within 20 minutes.
It publishes, pushes and uploads nothing.

Locally, run it on a tree made by `git archive` of a commit into a new
directory, not on the working tree, so that nothing untracked, ignored
or cached there can make it pass:

```sh
mkdir /tmp/logcreel-ci
git archive HEAD | tar -x -C /tmp/logcreel-ci
sh scripts/ci.sh /tmp/logcreel-ci
```

It writes only under that directory (`dist/`). What passes this way is
what the runner runs; the two differ only in their Docker (Docker
Desktop's containers reach the host's ports at `host.docker.internal`,
the runner's from the host's network).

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
