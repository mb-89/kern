# kern: The host

## The host

One core runs per checkout, the nearest folder up from the working directory that holds `.git`
(or `--root`). Nobody needs to start it by hand: a hook runs `kern start`, which returns at once.
The verbs are one table in `cli/verbs.go`; an application adds its own with `cli.Add` and its
bare run with `cli.Bare`, and the help renders them all.

| command | what |
|---|---|
| `kern help [<verb>]` | prints the whole help on stdout and exits 0, as `--help` and `-h` do: every verb with its arguments, those hosts and hooks call under their own heading, and the exit codes; `kern <verb> -h` prints that verb's options; a bare `kern` prints the usage line on stderr and exits 2, unless the application sets a bare run (`cli.Bare`, as `se` does) |
| `kern start [--grace D] [--idle D]` | where no core runs and no other caller's claim stands, claims the start (`.se/.runtime/start.claim`) and spawns `kern serve` detached; says `started`, `starting` or `running` |
| `kern status [--wait D] [--json]` | `running` with the health (`get.core.health`, 200 ms wait), `starting`, or `not running` (exit 1) |
| `kern stop` | asks `call.core.stop` and waits until the process has exited |
| `kern serve [--grace D] [--idle D]` | the core in the foreground: reads `wiring.toml` where the checkout has one |
| `kern mcp [--grace D] [--idle D]` | the MCP door over stdio ([The MCP door](mcp.md#the-mcp-door)): starts the core with the grace and idle given, or attaches to it, and holds a session lease while the client is connected |
| `kern mcp --tools` | prints the tools the door would serve for the checkout, as `tools/list` answers them, indented JSON in served order, and exits 0: starts no core, takes no lease, reads no input ([The tool list's size](mcp.md#the-tool-lists-size)) |
| `kern hook <event> [--wait D] [--unanswered N]` | posts the host's hook JSON from stdin on `hook.<event>`, waiting up to 500 ms for a core whose start's claim stands; prints the answer as the host's hook JSON: a component's deny of the tool call with its reason, in the host's format, exit code 2 and the reason on stderr ([Agent tools](mcp.md#agent-tools)); else the bound command's output, else the context the components told on `PostToolUse`, `UserPromptSubmit` and `SessionStart` (the [GitHub component](../components/github/README.md)'s waiting tool calls) as `additionalContext`, nothing for a `pass` with nothing told; where no core answers, prints nothing; exits 0, or N where no command answered the event and nothing was told |
| `kern lint [--wait D] [--json]` | starts the core or attaches to it, as `mcp` does, asks the lsp component's `lsp lint` and prints every finding over the managed files, `path:line:col: rule: message` (a notice's rule followed by `notice`), and their count on stderr, or with `--json` the answer as JSON; exits 1 where a finding is an error, never for notices alone, 2 where no core runs the checker ([Language server](language-server.md#language-server)) |
| `kern lsp [--grace D] [--idle D]` | the language server over stdio, which an editor starts: the checker's findings as diagnostics on every managed file; starts the core with the grace and idle given, or attaches to it, beside the protocol, and holds a session lease while the editor is connected ([Language server](language-server.md#language-server)) |
| `kern forbids [--root DIR]` | scans the checkout's components (`components/`) against the forbid lists of the I/O components the binary carries and those declared there ([Forbid lists](tests.md#forbid-lists)): each use of another I/O module's entry is a line on stderr, naming the file, the line, the component's folder and the module that owns it, and the exit is 1; else one line on stdout and 0. It starts no core |

- **The standing file**, `.se/.runtime/standing.json`, readable by its owner alone: the bus's
  address, the pid with its start mark, the boot it runs in, the contract version and every bus
  user with its password. It reads as absent, and the next `serve` writes it anew, where it names
  an earlier boot, a pid that runs nowhere, or a pid now another process's.
  - The start mark is when the platform says the process started: Linux's `starttime` in
    `/proc/<pid>/stat`, macOS's `p_starttime`, Windows's creation time.
  - A pid whose mark differs, or whose bus accepts no connection, is another process's: a
    container restored from its snapshot hands out the last boot's pids, and may keep its boot id.
  - The core removes the claim once it has written the file.
- **The core's log**, `.se/.runtime/core.log`: each `serve` starts its lines with `kern: start
  <time>, boot <id>, pid <n>`, so a report of a core that ended quotes that core's run alone.
- **Leases.** Each `hook.<event>` with a `session_id` takes or renews that session's lease and
  `hook.SessionEnd` returns it; `call.core.lease`, `{"session_id": <id>, "end"?: true}`, does the
  same without a host's event, as the MCP door holds its session. A component beats on `lease.<i>` every 5 s; a placed instance's
  names read `stale` once three beats are missed.
- **The guidance record.** The core holds, per session, the guidance notes the session was
  printed, each by its name and the digest of its text, so a tool prints each note once (SE's
  docs/guidance.md "Once per session"). It is the name family `session/<id>/guidance`, which the
  core alone writes: `get` reads it as a list of `{"name", "digest"}`, by name, empty while none
  stands. `call.core.guidance`, `{"session_id": <id>, "clear"?: true, "notes"?: [{"name",
  "digest"}]}`, clears the record first where asked (a compaction), then sets each note's digest,
  and answers the record; a write for a session that holds no lease is refused. The record ends
  with the session's lease, and a wiring whose instance writes the family does not serve.
- **The roots.** The core holds, per session, the folders the session's MCP client opened, as the
  MCP door asks them ([The MCP door](mcp.md#the-mcp-door)), so a component finds work in each of
  them. It is the name `mcp/roots` (`host.RootsName`), which the core alone writes: `get` reads
  every leased session's roots as one list of absolute paths, sorted and once each, empty while
  none stands. `call.core.roots`, `{"session_id": <id>, "roots": [<absolute path>]}`, takes the
  place of the session's last roots and answers the name's paths; a write for a session that holds
  no lease, or of a root that is no absolute path, is refused. A session's roots end with its
  lease, and a wiring whose instance writes the name does not serve.
- **Placements.** A wiring instance with `command = [...]` runs in a process of its own, started
  with `CORE_BUS`, `CORE_USER` and `CORE_TOKEN`; it commits on `commit.<i>` and the core checks
  each write against the component's declaration. A Go component placed out of process may
  declare no derivation or command; a declared component's process answers both.
- **Declared components.** A component no binary carries is declared by its `component.toml`
  alone, in `components/<name>/` or `.se/components/<name>/` of the checkout, one instance each.
  Its process attaches first, and the core runs its derivations, commands and verbs over the bus,
  as [A component in Python](components.md#a-component-in-python) says.
- **The host's events.** An I/O component that declares `index.Hears` hears each `hook.<event>`
  with its payload before the core answers it; what it refuses goes to the core's log, and the
  hook passes. One that declares `index.Inlet` is handed its instance's commit at start, so it
  writes what comes in on its own. The [GitHub component](../components/github/README.md) does both.
  - The [session record](../components/session/README.md) hears every event and appends it to a
    file per session. It runs only where the checkout's ignored overlay `.se/wiring.toml` holds
    `[instances.session]` with `component = "session"`, after a restart of the core.
- **Time is an I/O module.** The [clock](../components/clock/README.md) writes `time`, the time since
  its start, 10 times a second, and `second`, `minute` and `hour`, counters that count up. A
  component that acts on time reads the counter it needs (`index.Reacts`) and keeps its interval
  with a `clock.Relay` over its count, as the GitHub component's refresh does; no component keeps
  a timer of its own, and the clock's forbid list refuses a component that reads the system time
  itself ([Forbid lists](tests.md#forbid-lists)). Every wait for an answer measures its limit
  against the host's clock (`host.Clock`), which a test replaces with a clock it moves itself.
- **An I/O module's zero value does no I/O.** Each I/O module's options (`github.Options`,
  `clock.Options`, `files.Options`, `session.Options`) reach nothing where a test leaves them
  unset: no token, no proxy, no cloud session, no watcher, and a clock no one moves
  (`host.Still`), so such a module reaches the outside only where its wiring and its options ask
  for it. Each module's `Environment()` names the environment, and the binary's component is built
  from it; the person blessed this on 24 Nov (kern's retro, finding 7).
- **Guards.** An I/O component that declares `index.Guards` is asked after the event is heard:
  the first instance that refuses it answers the effect `deny` with its reason, and no bound
  command runs. The [hooks door](mcp.md#the-hooks-door) is the guard behind which every door's rules
  answer; the [files component](../components/files/README.md) guards on its own where no hooks door
  runs ([Agent tools](mcp.md#agent-tools)).
- **Hooks a command answers.** The wiring's `[hooks]` binds a host's event to a command, such as
  `Stop = "work_tickets.py stop-check"`; the core refuses to start where no instance declares it.
  The core runs it with one argument, `--hook=` and the event's JSON, and answers the effect
  `output` with the command's text, which `kern hook` prints as the hook's output. Where the
  command's process has not attached yet, or the command fails, the core answers `pass` with the
  reason at once, so the caller can answer the event another way (`--unanswered`).
- **The idle end.** The core ends 60 s after the last session's lease is returned (or after its
  start, where none took one), or after 30 minutes without a hook event or a call.

## The start

From the core's process start until a client's first request is answered. Measured on 13 Nov in a
Claude Code cloud container, 4 cores, Linux amd64, Go 1.24.7, 5 runs each, the binary built warm
with `go build -o kern ./cmd/kern`:

| what | command | wall time |
|---|---|---|
| process start to the standing file, then a client's `get.core.health` answered | a probe that starts `kern serve --root <tmp>` and reads the standing file every 100 µs, then dials as `client` and asks | standing file 9.8 to 13.0 ms, answered 11.0 to 14.5 ms |
| the same with v5's one wait for the bus, `ReadyForConnections(10s)` | the probe against a build with that wait | standing file 33.4 to 36.5 ms, answered 34.4 to 38.0 ms |
| a hook's view: `kern start` returns, then `kern status --wait 5s` says running | `kern start --root $R; kern status --root $R --wait 5s`, timed with `date +%s%N` | start returns in 6.5 to 8.7 ms, running 15.8 to 20.8 ms after the start began |

The server's own wait sleeps 25 ms between looks at its listener for any wait above 25 ms, so the
bus looks in waits of 20 ms (`bus/bus.go`, `readyLook`), and stands as soon as it listens.

## The catalog check's budget

The start reads `wiring.toml` and checks the whole catalog before anything runs. The budget is
`CheckBudget` in `index/budget_test.go`, which a test holds the median of nine checks of a
200-instance catalog to; `go test -run XXX -bench . ./index/` measures it.

| catalog | measured on 13 Nov, 4 cores, Go 1.24.7, 5 runs |
|---|---|
| 20 instances | 0.16 to 0.20 ms |
| 200 instances | 1.54 to 1.74 ms |
