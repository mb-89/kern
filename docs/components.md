# kern: Components

## Filled templates

A write that only a template may shape takes a filled template, never free text: a value the
application's template component made and checked (SE's `components/template`, SE#1683). kern
imports no application, so it never checks the value itself. It asks the template component,
through a request port the application's wiring binds, whether it accepts the value, and writes
what that component answers as it stands.

- **One port definition.** Package `filled` declares it for every target: `filled.NewPort(help)`
  is the request port `template-accept`, of the shapes `filled.RequestShape` (`template.accept`) →
  `filled.AnswerShape` (`template.accepted`), the shapes of the template component's verb
  `accept`. It asks `filled.Request`, `{"target", "template"?, "path"?, "filled"}`, and
  `filled.Answer` reads `filled.Accepted`, `{"free", "template"?, "version"?, "title"?,
  "document"?}`. The application binds each target's port to the same verb:

  ```toml
  [wires]
  "files.template-accept" = "template.accept"
  "github.template-accept" = "template.accept"
  ```

- **Asked by a command or a verb.** The files module's writing commands ask the port in their
  requests. The GitHub component's write verbs ask it while they serve
  (`index.RequestPort.Within`), so every caller passes the same gate: an agent host through the
  MCP door, a script through a command, another component through the verb. The core delivers the
  ask to the verb the wiring binds, as it delivers a command's request; outside a call of the
  core, as where a test serves the verb itself, the ask is refused, and asks within asks end 16
  deep, a cycle of verbs.
- **Unbound, as each target says.** A refusal of `accept` is the write's error, naming the
  template to fill, and nothing is written. Where the wiring binds the port to nothing, each
  target decides:
  - The [files module](../components/files/README.md#template-only-paths) binds it to a verb of its
    own, `filled.FreeVerb`, which answers every path free, so an application without templates
    writes as it did.
  - The [GitHub component](../components/github/README.md#writes-filled-templates-only)'s
    `issue-create` and `issue-comment` declare it optional (`index.RequestPort.Optional`): a
    wiring without a template component starts, and each write is refused, naming the wire that
    binds it, `"github.template-accept" = "<instance>.<verb>"`. GitHub takes no free text.

## A component in Python

`python/kern/` is the SDK, standard library only (SE's
`docs/go-core.md`, "How a component in another language attaches"). A
component is a folder: its `component.toml`, and an `__init__.py` that makes it with
`kern.component("<name>")` and decorates its functions; `contract/fixture/tally/` is the sample.
The wiring places it with `command = ["python", "-m", "kern", "run", "components/<name>"]`, the
SDK on `PYTHONPATH`.

| subject | the process | the core |
|---|---|---|
| `commit.<i>` | first `{"attach": {"contract": 1, "hash": "sha256:<hex>"}}`, then `{"writes": [...]}` | refuses another contract, another declaration, and a write before the attach |
| `run.<i>` | hears that an input moved: reads `in.<i>`, commits each derivation's value | sends it after each commit that moves an input, and on the attach |
| `in.<i>` | asks its inputs | answers them by local port, `config/<key>` among them, at the newest revision |
| `cmd.<i>.<command>` | answers one step: `text`, `writes`, `requests`, `then`, or `error`; its lines go out on `say.<i>.<call>`. A message without a reply, `{"call", "stop"}`, is the stop word: it drops that call's continuation and sets its `kern.abandoned()` | sends the first step with the arguments and inputs, each later one with the answers; the stop word once it gives up a call whose step runs or whose continuation waits (`docs/go-core.md` "A call given up") |
| `io.<i>.<verb>` | an I/O component answers `{"answer": ...}` or `{"error": ...}` to `{"call", "request"}` | sends a request bound to the verb; and, without a reply, `{"call", "stop"}` once it stops waiting for that request (SE's `docs/go-core.md` "A call given up") |
| `say.<i>.<call>` | says a step's line as it goes, `{"line"}`, and beats `{}` every 5 s while the step runs, on its own call's subject; where the bus refused the step's answer, says `{"refused"}` with the bus's reason | hands each line on to the call's caller; each word restarts the step's wait, `StepWait` (10 minutes, `KERN_STEP_WAIT` for a served core), so a step that beats runs as long as its process, its answer taken however late (`KERN_REPLY_WAIT` bounds it for a test); `{"refused"}` fails the step at once |
| `call.<command>` | | a client's call: `{"args": [...], "progress"?}`, answered with the lines, the text or the error; with a progress subject in the caller's inbox, each line goes there as it is said and a beat every 5 s (`docs/go-core.md` "Progress and long calls"); `call.core.abandon`, `{"call": <its reply subject>}`, gives up a call in the asker's own inbox; a call whose reply subject no connection hears any more, its caller killed, is given up the same way |

- **The declaration hash** is the SHA-256 of `component.toml`'s bytes, line ends read as LF,
  written `sha256:<hex>`: the bytes, not what they parse to, so Go and Python answer one hash.
- **Subject tokens.** A name's segments are one token each, and every byte of a segment, a command
  name or a verb but letters, digits, dashes and underscores rides percent-encoded:
  `tally note` rides as `tally%20note`, the family key `v1.2` as `v1%2E2`. `get.<name>` also reads
  the name from its body. `contract/subjects.json` holds Go and Python to it.
- **Types** are `int`, `float`, `string`, `bool`, `[T]` or a named JSON shape such as
  `github.issues`, which Go reads as `any`; a wire joins equal types and equal shapes.
- **A family read whole.** A Go input of type `map[string]T` bound to a family of `T` reads every
  key standing, `{}` where none does, and its derivation runs once for a change at any key; an input
  of type `T` reads the family at the key that changed, once per key. A command may read a family
  only whole.

## Files

kern holds named values in memory with one writer each, and with the files component it holds
files too, the warm model: an application names its managed folders in its settings (`folders`),
and the component holds each managed file as names in the index: its path, its content hash and,
below `content-limit`, its content. This is the person's decision of 22 Nov (deck "The warm model",
option B).

- **Reads and searches** over managed folders answer from the model, through its verbs `read`,
  `list` and `search`.
- **A write** through its verbs `write` and `remove` names the version it read and is refused,
  naming "re-read", where the file changed since.
- **A hand edit**, and a host without hooks, still write the disk past it, which is acceptable: a
  file watcher keeps the model in step, a hash reconcile at start and on the watcher's overflow
  catches what the watcher missed, and a cookie at start finds a deaf watcher out, after which
  reads read the disk.
- **Template-only paths**: a write of a path a template claims takes only a filled template, the
  type an application's template component constructs (SE#1683). The component asks the gate, its
  request port `template-accept` (`filled/`), which the application's wiring binds to its template
  component's verb `accept`: free text there is refused, naming the template to fill, and every
  other path, and every path while the gate is bound to nothing, is free ([its
  README](../components/files/README.md#template-only-paths)).
- **Outside managed folders** nothing changes.

The component's [README](../components/files/README.md) is its contract.
