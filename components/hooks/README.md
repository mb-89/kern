# hooks

kern's hooks door: the one component behind which every agent tool call the bridgehead posts, a
shell command's included, is answered by the doors' rules. The person's decision of 23 Nov: the
shell is a door for agents too, behind the same bridgehead.

> the idea is if the agent wants to call a shell, he has to go through the shell door. That's the
> idea.

## The answer

The request port `hook-answer`, bound to the verb `answer` where the wiring binds it to nothing,
takes a posted event (`hooks.Posted`: `event`, `tool_name`, `tool_input`, `cwd`, or the host's own
`payload` in either field style) and answers `hooks.Answer`:

| field | what |
|---|---|
| `effect` | `pass`, `refuse` (a tool call refused) or `hold` (the agent held at its Stop) |
| `text` | for a refusal or a hold, why, naming the door's own command to use; for a pass the switch waived, the refusal it waived |
| `door` | the door whose rule refused, held or was waived |
| `segment` | for a shell command, the one segment that broke the rule |
| `switch` | the switch's state, in every answer |

The door is also the core's guard (`index.Guards`): `kern hook PreToolUse` denies a refused call
with the answer's text, and a held Stop the same way, so a host without the bridgehead is answered
by the same rules.

## One parse

`host.ParseEvent` reads the event once: its tool call (`host.ParseToolCall`) and, for a shell call
(Bash, the Copilot CLI's `bash` and `powershell`), its command cut into segments at `;`, `&&`, `||`,
`|`, `&`, `(`, `)` and newlines (`host.ParseShell`), quotes taken off and a heredoc's body dropped.
Each segment carries its words, past assignments and wrappers, with whether each is sure, the
folder it runs in after any `cd` before it, and the files it writes. Every door's rule reads that
parse; none parses the payload again. A chain is refused on the first segment that breaks a rule,
`segment N of M, "<segment>": <the door's text>`.

A word the parser cannot be sure of, a variable, a glob, a command substitution or a leading `~`,
is read by no rule: a target that cannot be read passes, as does a program or a command word that
cannot.

## The doors

A door is a `host.Door`: its name at the switch and its rule. The binary's door
(`hooks.Component`) asks, in order:

| door | refuses | names |
|---|---|---|
| `files` | a write to a managed file: a native Write or Edit, a shell segment that writes one ([files](../files/README.md#the-guard)); answers a search over a managed folder from the model | `files read`, then `files edit`, `files write` or `files remove` |
| `github` | a shell's `gh issue create` and `gh issue comment` | `github issue-create`, `github issue-comment` |
| `git` | a shell's `git <subcommand>` the config `git-owns` names, each `SUBCOMMAND=COMMAND` | the application's `COMMAND` |

kern's git door (`git/`) is a library with no command of its own for an agent, so what the git
door refuses is the application's to name: with no `git-owns` it refuses nothing. A malformed entry
refuses the start.

**Fronting.** The files component also refuses on its own, through its own guard, where no hooks
door runs, so a wiring without one keeps its refusals. A door that does so is a `host.Fronted`: the
hooks door's start calls its `Front`, and from then on its own guard passes, so its rule answers
once, through the hooks door and behind its switch.

## The switch

The door holds one switch: `hooks switch --off all` turns every door's refusals off (god mode),
`--off <door>` one door's, `--on` turns them back on; with no flag it prints the state. The config
`off` sets it at the start, and the output `state` names it. A refused call passes while its door
is switched off, and the answer says so: its `switch` reads `on: ...`, and its `text` names the
refusal waived. A door the switch does not know is refused, naming those it does.

The switch is the escape while kern is up. While kern is down, the bridgehead refuses guarded calls,
and its own switch is SE's side.

## Its options

`hooks.Options` reach nothing: `Root` is the checkout's root, else the core's working directory read
at start. One instance runs per core.

## One core per worktree

The comment of 26 Nov on kern#51 asked whether every agent can run a core of its own, now that
every guarded tool call needs one. Measured on 29 Nov in a Claude Code cloud container, 4 cores,
Linux amd64, the bare `kern` with a files instance over 200 managed files and a hooks instance:

| measure | value |
|---|---|
| `kern start` until `kern status` answers running | 17 ms |
| resident memory, idle | 22 MB |
| 600 `kern hook PreToolUse` events (300 shell commands with a refused segment, 300 Greps answered from the model) | 8.6 s wall, 7.4 s of the core's CPU (about 12 ms per event); resident 30 MB, peak 36 MB |

At SE's worker limit of 4 per machine that is about 90 MB idle and 145 MB at peak, so one core per
worktree stays, as docs/host.md "The host" says.

**Not picked:** one shared core per repository or per machine, which registers each worktree as a
root. It would save memory, but every agent's call would queue through one process, one crash would
stop every agent at once, and adding and removing roots is new state that can go stale. Its trigger
is the measured cost per worker times the worker limit grown too high for a developer machine.
