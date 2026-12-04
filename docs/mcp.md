# kern: The MCP door and agent tools

## The MCP door

`<name> mcp` (package `mcp/`) is an MCP server over stdio, built on the official Go SDK,
`github.com/modelcontextprotocol/go-sdk` (`go.mod` owns its version). A host spawns its configured
stdio servers as a session starts and drops one that is slow to answer, so the door never waits on
the core to answer its handshake and `tools/list`. It speaks both handshakes: `server/discover` of
the MCP spec of 2026-07-28, and the legacy `initialize` of a host that knows only an older one.
A repeated `initialize` on the same connection returns the first result and keeps the original
client capabilities; the session remains usable.
A host runs it as `<name> mcp --root <checkout>`, the binary on its PATH or reached through a
launcher, since its working directory need not be the checkout.

- **The catalog without the core.** `host.Catalog` reads what the core would serve: the binary's
  components, the checkout's wiring (`cli.Wiring`, its ad hoc overlay included) and the declared
  components' `component.toml`, and runs the catalog check. The tools come from it.
- **Start or attach.** Inside a checkout (a folder with `.git`) the door starts the core detached
  where none runs (`host.Start`, with its `--grace` and `--idle`), or attaches to the one that runs.
  Once the core runs it takes a session lease on `call.core.lease` and renews it every 30 s and on
  every call, each renewal an event; on EOF and on SIGTERM it returns the lease. A core that ended,
  idle or crashed, is started anew and the lease taken again.
- **The supervisor's step** is one pure function, `mcp.Next` (`mcp/step.go`): from the core's
  state, the lease, a start in flight and whether a call asked, it answers lease, start, fail or
  wait, with the span to wait; the supervisor only carries it out.
- **A call wakes the supervisor.** A call that finds no core running leaves the supervisor one
  signal, which never blocks the call and ends its wait, so a core that is gone is started at once,
  one start however many calls arrive. A core that ended at its start answers `failed` until Renew
  has passed: no signal starts it again before, so a wiring that cannot start is not spawned in a
  loop.
- **A call before the core stands** waits up to 5 s, then answers the typed error `starting`, its
  structured content `{"error": "starting", "message", "remedy"}`, while a start is in flight.
  The other kinds are `failed` (the core ended at its start, with what it said, or none runs and
  none starts), `no-checkout` and `command-failed`.
- **The client's roots.** A client that declares the roots capability at the legacy `initialize`
  is asked `roots/list` once it says `notifications/initialized`, and again on each
  `notifications/roots/list_changed`. The door reads each `file://` URI as its path
  (`mcp.RootPath`: `file:///C:/w` reads `C:\w` on Windows) and leaves out any other. Where its core
  takes roots (`mcp.RootsCore`, as `mcp.Host` does), it writes them to the core's name `mcp/roots`
  (`call.core.roots`, [the host](host.md)) once its lease stands, and again to a core it starts
  anew; a core that takes none is never asked. A client without the capability is not asked, and
  so the handshake of 2026-07-28, which deprecates roots (SEP-2577): its session adds no roots.
- **It never exits early.** Without a root folder or a path to its own binary it serves all the
  same, and every call answers `failed` with why; only EOF ends it.
- **Long answers come in pages** of at most 45,000 bytes (`mcp.PageLimit`), below a host's cut at
  about 50,000. Each page says how many there are; the tool's `page` argument asks the next, read
  from the kept answer, not run again.

| tool | what |
|---|---|
| `status` | the core's state and health, as `kern status --json`, and `core`, how the door came to it: `attached`, `started` or `started again` |
| `greeting` | the names and read-only commands the application names in `cli.Greeting`, read in order; a part the catalog lacks is left out, and with no part there is no greeting tool |
| `<instance>` | one per switched-on instance with read-only commands, named in snake_case (`mcp.ToolName`: `retro-due` reads `retro_due`): `command`, one of them, `args` and `page`; its description lists each with its `mcp` line and usage |
| `<instance>_write` | one per switched-on instance with writing commands, its arguments and description as `<instance>`'s: it runs one of them, which writes |
| `<served>` | one per output a switched-on instance serves under one name, in snake_case (`work-queue` reads `work_queue`): `role`, `head`, `json` and `page`; it reads the output as it stands ([Served outputs](#served-outputs)) |

- **Read-only or writing, command by command.** A command's declaration says `read-only = true`
  where it changes nothing (`index.CommandDecl.ReadOnly`), whatever its class: an interactive
  command may still write, as one that syncs the checkout does. It says `writes = true` where it
  writes only through its requests (`index.CommandDecl.Writes`), never both. Only those two are
  tools: a command declared neither is in none.
  - A read-only tool carries `readOnlyHint`, `destructiveHint: false` and `idempotentHint`.
  - A writing tool says it writes: `readOnlyHint: false`, `destructiveHint: true` (MCP's reading
    of a writing tool that says no more, since the door cannot know a write only adds) and no
    `idempotentHint`.
  - `openWorldHint` is set on every tool that runs a component's command, which may reach an
    outside service. The hints neither grant nor force a host's approval.
- **A write goes through its I/O component.** A writing tool's call is the command's call,
  `call.<command>`, as a read-only tool's is: the core runs the command, commits what it writes
  and delivers each request it answers to the I/O verb the wiring binds its port to (`index`
  `Call`), so a write through the door passes the wire's type check and the verb's own, and
  leaves the record any call leaves. The door reaches no outside service itself.
  - An I/O component's own writing command asks its own verb the same way: a request port that
    names a verb of its component (`index.RequestPort.Self`) is bound to it where the wiring binds
    the port to nothing. The port takes a name of its own, such as `file-issue` for the verb
    `issue-create`: the catalog check refuses a component that declares a port (a request port, an
    input or an output) and a verb of one name, naming both, since a wire to that name would bind
    the port and never the verb.
  - The [GitHub component](../components/github/README.md) serves `github_write`: its commands
    `github issue-create` and `github issue-comment`, through its verbs of those names. They take a
    filled template, never free text, which the application's template component accepts before
    anything reaches GitHub ([Filled templates](components.md#filled-templates),
    [its README](../components/github/README.md#writes-filled-templates-only)).
  - `components/github/door_test.go` files an issue through the door and the real core against
    the component's fake REST server.
- **The catalog check.** `mcp.Tools` refuses a read-only or writing command without its `mcp`
  line, when an agent uses it (`index.CommandDecl.MCP`; both declaration readers read every key),
  a writing command whose instance has no request port to write through, an instance whose tool
  name takes one of the door's own or another tool's, and a greeting entry not declared read-only.
  The door then serves the
  tools it made, and its status tool names the refusal; an application's test holds its own
  catalog to the check, as SE's `components/cmd/se/mcp_test.go` does.
- **Tests.** `mcp/door_test.go` drives the door with a fake client, JSON-RPC lines over pipes,
  against a fake core, and `mcp/step_test.go` holds `mcp.Next`'s table. The one contract test with the SDK's own client runs against the built
  binary and the real core: SE's `components/cmd/se/mcp_test.go`.
  `mcp/roots_test.go` holds the roots: the fake client against the fake core, and the SDK's
  client through the door to the real core in the process, whose `mcp/roots` a reader finds.

### Served outputs

A component serves an output under one name, so an agent and a person read it the same way, as
one tool of the door and one verb of the command line, each with the same flags, instead of
composing their own reads (kern#62).

- **The declaration.** A plain output says the name it is served under and when an agent reads
  it: `index.Output(...).Served("work-queue", "<when to use it>")` in Go, `serve = "work-queue"`
  and `mcp = "..."` under its `[outputs.<port>]` in a `component.toml` (`index.Port.Serve`,
  `ServeMCP`). Both readers, Go's and Python's, refuse a served family, a served name of other
  than letters, digits and dashes, a served output without its `mcp` line and an `mcp` line on an
  output served under no name (`contract/declarations.json`).
- **The tool** is the served name in snake_case, read-only and closed-world (`mcp.ServedOf`,
  `mcp.Tools`): its description is the output's help and its `mcp` line, its arguments `role`,
  `head`, `json` and `page`. A call reads the name the wiring binds the output to from the core
  (`Core.Get`) and runs no command. The catalog check refuses a served name whose tool takes the
  door's own or another tool's.
- **The verb** is `<name> <served> [--root DIR] [--home DIR] [--wait D] [--head N] [--role ROLE]
  [--json]`: a name the table of verbs lacks is looked up among the outputs the checkout's
  catalog serves (`cli.Run`), the core started or attached to as `lint` does. A verb of the table
  wins over a served output of its name, which the door alone then serves. It exits 0 with the
  value, 2 where it cannot be read or rendered.
- **How it reads** (`mcp.Render`, `mcp.View`): a value that holds a list of entries, an object
  with `entries`, each an object with its `role` and mostly a `title`, a `link` and a `next` step
  (`mcp.Items`), is printed grouped by role in the order the roles first come, each heading with
  its count. `role` keeps one role's entries, `head` the first N after it, and the text names how
  many it cut; `json` prints the value as JSON with its entries so kept and every other key as it
  stands. Any other value is printed as its JSON and refuses `role` and `head`. A value nothing
  provides yet, or whose writer stopped beating, says so first.
- **Tests.** `mcp/served_test.go` serves one through the door against the fake core,
  `cli/served_test.go` runs its verb against a fake read, `index/served_test.go` holds the Go
  declaration and `contract/declarations.json` both readers.

### The tool list's size

The tool list rides in every turn on every host, and a host may cut a long description without a
notice, so it is measured and can be held.

- **`<name> mcp --tools`** prints it: `mcp.Listed` asks the door's own server, with the SDK's
  client over an in-memory connection, so the list is the served one, in the SDK's order (by
  name), and two runs print the same bytes. A catalog the check refuses is said on stderr and its
  tools listed all the same; without the flag `mcp` serves as before.
- **`mcp.Measure`** (`mcp/measure.go`) is pure: tools in; their count, order, each description's
  bytes and characters, each tool's bytes as served and their sum out. `Surface.Over` holds it to
  an `mcp.Budget` of three numbers (most tools, most bytes for one description, most bytes for the
  list), each unset at 0; `Surface.Table` writes it as Markdown.
- **An application holds its own**: SE's `components/cmd/se/mcp_surface_test.go` compares its
  committed `testdata/tools.json` with the live list, naming the command that rewrites it, and
  logs the measure against its budget, `surfaceBudget`, which reports only while unset.

## Agent tools

The person's decision of 22 Nov (deck "Files, templates and agent tools", lean routing): kern
refuses only a write to a managed file, naming the way to do it, and answers a search over a
managed folder from the warm model; every other tool call passes, and with kern down every one
does. It does so through the hook every
host the person uses runs before a tool, never a path only one host has.

> Just understand that we're not only using Claude Code. We're also using Copilot, and the hooks
> need to. We can't use hooks of which we know that they only work in Claude Code in general.

### What is refused

Only a write to a managed file ([Files](components.md#files)): the files component guards `PreToolUse`
(`index.Guards`, [its README](../components/files/README.md#the-guard)) and denies a call that writes
one, naming the files and its tools `files` and `files_write` (`files read`, then `files edit`,
`files write` or `files remove`, each naming the version read). What a call writes is
`host.ToolCall.Writes`:

- **File tools:** Claude Code's Write, Edit, MultiEdit and NotebookEdit; the Copilot CLI's
  `create`, `edit`, `str_replace_editor` (but its `view`) and `apply_patch`, each mapped onto its
  Claude name (`host.CopilotTools`).
- **Shell commands** (Bash; the Copilot CLI's `bash` and `powershell`), parsed, never run or
  blocked whole (`host.ShellWrites`): output redirections, `tee`, `cp`, `mv`, `install`, `ln`,
  `rm`, `unlink`, `touch`, `truncate`, `shred`, `dd of=`, `sed -i`, `perl -i` and PowerShell's
  content and item cmdlets, each target resolved against the call's working directory and any `cd`
  before it. A target the parser cannot be sure of, a variable, a glob or a command substitution,
  is no write, and a script that writes from inside (`python -c`) is not seen: the lean routing
  refuses only what it knows, and the watcher and compare-and-swap keep the model right past it.
- **Everything else passes:** reads, files outside the managed folders, kern's own folder `.se/`,
  every event but `PreToolUse`, and every call while no files instance runs.

### Searches answered from the model

A Grep or a Glob over a managed folder (Claude Code's, the Copilot CLI's `grep`, `rg` and `glob`)
is answered from the warm model as the deny's reason, which says it is the search's result and not
an error, so the native tool does not run (`files` `answerSearch`, [its
README](../components/files/README.md#the-guard)):

- **Grep** answers, as the native tool does, the files that match (`Found N files` and their
  paths, its default), their lines (`output_mode` `content`, `path:line:text`) or their counts
  (`count`), with `-i`, `glob` and `head_limit`; paths are absolute and sorted by path, where the
  native tool sorts by time.
- **Glob** answers the managed files the pattern matches, `**` any number of folders; literal
  folders at the pattern's start move its base, so `docs/**/*.md` from the root is answered.
- **On any doubt it passes**, and the native tool reads the disk: the model is not watched (the
  cookie was not heard), the path reaches past the managed folders (a Grep of the whole checkout),
  an argument the model does not answer (context lines, `type`, `multiline`, `offset`, any other),
  a pattern Go's `regexp` does not take or a glob with braces, a file the Grep would read that the
  model holds by hash alone (larger than `content-limit`; a binary one is skipped, as ripgrep
  does), or more than 1000 answers.
- The model holds every managed file but `.git`, `node_modules` and its own, hidden ones
  included, and reads no `.gitignore`: within a managed folder the answer may name a file
  ripgrep would skip.

### How each host receives the deny

`kern hook PreToolUse` (or `preToolUse`) reads the host's payload through `host.ParseToolCall`,
either field style, and prints a deny in the shape that payload's host reads
(`cli.DenyOutput`), with exit code 2 and the reason on stderr (`cli.DenyExit`):

| host | registers | payload | the deny it reads |
|---|---|---|---|
| Claude Code | `PreToolUse` | `tool_name`, `tool_input` | `hookSpecificOutput.permissionDecision` `deny` and `permissionDecisionReason`, which the agent reads; exit code 2 blocks and takes that reason |
| Copilot CLI, VS Code compatible format | `PreToolUse` (PascalCase), as SE's `.github/hooks/se.json` does | `tool_name` as the Claude name (`bash` reads `Bash`), `tool_input` | `hookSpecificOutput`, as VS Code's; exit code 2 denies the call in the CLI whatever JSON it reads |
| Copilot CLI, camelCase format | `preToolUse` | `toolName` as the runtime name (`create`, `edit`, `bash`, `grep`, `glob`), `toolArgs`, an object or a JSON string | `permissionDecision` `deny` and `permissionDecisionReason` at the top level; exit code 2 denies |
| VS Code (Copilot harness) | `PreToolUse` | `tool_name`, `tool_input` | `hookSpecificOutput`; exit code 2 hands the model the standard error, the reason |

### Which hosts have such a hook

The comment of 22 Nov on kern#21 asks which hosts have a hook that can refuse a tool call; where
one has none, its writes go past the warm model, which the person accepted: the watcher and
compare-and-swap keep the model right.

> So a host without hooks or any other tool still writes past it. Yeah, that's acceptable.

| host | its hook | the gap |
|---|---|---|
| Claude Code (terminal, IDE, cloud) | `PreToolUse` | none known |
| Copilot CLI | `preToolUse` / `PreToolUse`, from user, project and plugin hook files | a command hook that crashes fails closed (`kern hook` exits 0 on every error, 2 only on a deny); which reason the CLI shows for exit code 2 with JSON on stdout its reference does not say, so the reason is on both |
| Copilot cloud agent (github.com) | the repository's hook files, `bash` entries alone; `preToolUse` fires | the runner has no kern binary unless the repository's setup steps place one; without it the hook prints nothing and every call passes |
| VS Code, Copilot harness | `PreToolUse`, the CLI's runtime and Claude names | none known |
| VS Code, Local harness (deprecated, removed February 2027) | `PreToolUse` | its tool names differ and are not mapped (`host.CopilotTools` holds the CLI's), so its writes and searches pass |
| any MCP host without a hook that refuses a call | none | its native writes pass; the MCP door's `files` and `files_write` are the same way in, served to every host that runs the door |

Registering the hook is the application's: SE's Claude Code plugin runs `kern hook` on
`PreToolUse` through its `se_hook.sh`; its Copilot hook files register `SessionStart` and `Stop`
alone, so a Copilot session under SE sees no deny until they register `PreToolUse` too.

Every host fails open on a hook's time-out, and `kern hook` prints nothing and exits 0 where no
core answers: with kern down every tool call passes, reads and searches included. Sources: the
Copilot CLI's hooks reference (docs.github.com, copilot/reference/hooks-reference), VS Code's
(code.visualstudio.com, docs/agents/reference/hooks-reference) and Claude Code's
(code.claude.com, docs/en/hooks), each read 2026-11-22.

## The hooks door

The person's decision of 23 Nov: the shell is a door for agents too, behind the same bridgehead, so
a door's rule holds wherever the agent reaches past the door's own tool. The
[hooks door](../components/hooks/README.md) (`components/hooks/`, an instance `component = "hooks"`)
answers each posted hook event, through its request port `hook-answer` and as the core's guard:

- **One parse:** `host.ParseEvent` reads the tool call and cuts a shell command into its segments
  once (`host.ParseShell`); each door's rule (`host.Door`) reads that parse, and a chain is refused
  on the one segment that breaks a rule, naming it.
- **The doors:** files refuses a write to a managed file, GitHub a shell's `gh issue create` and
  `gh issue comment` (naming `github issue-create` and `github issue-comment`), and git the
  subcommands the application names in `git-owns`, naming its command.
- **A target it cannot read passes:** a variable, a glob, a command substitution, a leading `~`.
- **The switch:** `hooks switch --off all` turns every refusal off (god mode), `--off <door>` one
  door's; every answer reports its state.
- **Without it:** where the wiring runs no hooks door, the files component guards on its own, as
  [Agent tools](#agent-tools) says; once a hooks door starts, it fronts the files component, whose
  own guard then passes.
