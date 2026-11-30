# kern: Tests

## Tests

```sh
go vet ./... && go test ./...
```

kern's `se.toml` declares its tests, with their time and budget (SE's README "Test budget"):
`[tests]` is kern's Go tests, and beside them `[tests.beside.python]` the Python SDK's tests
(`python/tests`, pytest through uv from the root's `pyproject.toml`), `[tests.beside.template]`
the template's, and `[tests.beside.release-guard]` (below).
SE's suite command, `work_tickets.py suite --worktree .` at the SE that runs, runs them all
within their budgets when SE lands a change, so a red test refuses the integration; kern's CI runs
the same tests without SE (below).

No test waits on the wall clock. A time limit under test (a step wait, a reply's expiry, a hang-up,
a beat) is shortened to milliseconds through the core's options or its `KERN_*` variables, or the
case reads a fake clock or the state that settles it instead; a deadline only bounds a wait for
something that happens at once where the test passes. That deadline is `waiting.Bound`'s, and
`waiting/` is its one home: a select on an event fails with `waiting.Fails()`, and a look at a
state that gives no event of its own, such as a process's end, repeats through `waiting.Until`.
The wait check, `kerntest/waits_test.go`, refuses in every `_test.go` of kern a `time.Sleep`, a
`time.After`, a `time.NewTimer` and a deadline from `time.Now` (`time.Now().Add`), under any import
name of package `time`. It runs in `go test ./...`, so the landing's suite, the push to `main`
(which needs a passing suite recorded) and CI's `check` refuse a test that waits on the wall clock,
and SE's commit hook runs it as kern's commit check `waits` (`se.toml` `[commit_checks]`), so a
commit is held to it too.

kern's suite runs with the network cut. Every package of kern with tests imports `kern/offline`
in a test file, `offline_test.go`, and `kerntest/offline_test.go` refuses one that does not. At
init its test binary drops `GH_TOKEN`, `GITHUB_TOKEN` and `CLAUDE_CODE_REMOTE`, points every proxy
variable at `127.0.0.1:9`, where nothing listens, with loopback alone reached without it, turns
`GOPROXY` off, and answers each host name outside the hosts file with a refusal. So a test that
reaches past its fakes fails at once, in the binary and in every process it starts, and the fakes
on loopback answer as before. `python/tests/conftest.py` cuts the Python SDK's tests the same way,
refusing every lookup of an address that is no loopback one. A hot test's run (`KERN_HOT`) leaves
the network whole ([Hot tests](#hot-tests)).

`.github/workflows/check.yml` is the check `main`'s ruleset requires, `check`. It runs kern's own
checks only, and clones no SE: its job `check` fails where `gofmt -l` lists a file, vets kern and
runs the Go tests, the Python SDK's tests, the template's tests and the release guard. The job
`kern-platforms` runs kern's vet and tests on Windows, where the detached start and the stop
differ; `check` needs it and fails unless every leg passed. kern is built for darwin, and not
tested there: no leg runs on macOS. SE's own checks (the public check, the issue rule, the field
report, the suite in its budget) reach kern through SE: `integrate` runs them before it lands.

SE's commit hook runs kern's own commit checks, `se.toml` `[commit_checks]`, on the staged tree:
`vet`, `formatted` (`kerntest/gofmt_test.go`, which refuses what `gofmt -l` lists), `waits`,
`generated` ([Generated files](language-server.md#generated-files)) and `forbids`
([Forbid lists](#forbid-lists)).

The contract suite runs `contract/cases.json` three times: against the Go fake
(`contract/fake_test.go`), against the real core with tally's Python process placed and attached
(`contract/real_test.go`, Python 3.11 or later, from `KERN_PYTHON` or the path), and against the
Python fake (`python/tests/`, `se.toml` `[tests.beside.python]`, which needs no Go).

The git door's contract (`git/contract_test.go`) holds the fake (`git/gitfake`) to real git, never
to SE's Python fake: where the two fakes differ, the Go fake answers as git does, and a case pins
the answer the real leg gives. A case compares a path the fake answers by the folder it lies in,
links resolved, never by the path itself: the fake holds no `.git` on disk, so on Windows such a
path keeps a short name (`RUNNER~1`) that resolving a folder that exists expands.
A test that runs git through a state file (`SE_GIT_DOOR=fake:<file>`) runs on a copy in its
temporary folder, never on `git/gitfake/testdata`: every command writes the state back, so a run
on the tracked file changes it.

The long-step case, `contract/longstep_test.go`, asks a relay step after a local phase longer than
the server's expiry of a reply permission, NATS's two minutes, the one limit on the path that no
fake clock reaches. It runs in `go test ./...` in under a second: `KERN_REPLY_DEFAULT` (`cli`)
shortens that expiry to 150 ms and the phase works 0.3 s, so the answer the bus refused on 14 Nov
is refused again with the fix reverted. Its fast guards, in milliseconds: `bus/expiry_test.go` holds
that an instance's reply permission never expires where the core sets no reply wait, and
`host/refused_test.go` that a step whose answer the bus refused fails at once.

## Expectations

A component's tests never fake the component on the other side of a name. Each component keeps
beside its tests one expectation file, stating what its tests rely on of each name it reads and
each request it sends, and the names and requests it claims. The expectations pool by name, never
by component, and the components one wiring loads claim and meet them. This is the person's
decision of 22 Nov, after Pact's consumer expectations and provider states, without Pact's
contracts between named pairs.

```toml
[[expect]]                   # a value it reads
name = "numbers"             # the name it pools under
port = "numbers"             # its own input port, which the fake seeds
given = "numbers stand"      # optional: the precondition its claimer sets up
value = [1, 2, 3]            # the least it relies on

[[expect]]                   # a request it sends
name = "lines.append"
request = "post"             # its own request port, which the fake answers
ask = ""                     # what it sends
refused = true               # what it relies on: refused, or answer = <value>
exact = ["ask"]              # the paths matched by equality; match = "exact" is all of them

[[claim]]                    # a name it writes, on its output port
name = "numbers"
port = "numbers"

[[claim]]                    # a request it answers, with its verb
name = "lines.append"
verb = "append"
writes = true                # optional: the verb writes to the outside thing; no hot test meets it
```

- **Its name** is lowercase words joined by dots, such as `github.issues`. It is the only thing a
  reader and its claimer share. A file is `expect.toml` in a component's folder, or
  `<component>.expect.toml` where a folder holds several components.
- **Matched by type.** A value or an answer meets its expectation where it holds the same kinds: a
  whole number for an integer, any number for a float, a string, a bool, a list with at least one
  item where the expectation's has one (each item like one of the expectation's), and a table with
  at least the expectation's keys. The paths `exact` names (`value.number`, `answer`,
  `value.labels[]` for each item) are matched by equality, so an expectation states only what
  would break its reader if it changed.
- **Declare: the reader's test.** `kerntest.Expecting(c, file)` and `kern.fake.expecting(c, file)`
  answer a component's tests from its own file. Each input port reads its expectation's value, and
  each request gets the answer or the refusal of the first expectation whose ask it matches. An
  expectation that holds its ask exact goes first, then one matched by type. Within each, one of
  the givens `Given` names goes before one with none. Such a fake refuses `Seed` and `Answer`, and
  a request no expectation answers fails the test.
- **Claim: the writer's test.** `kerntest.ReadPool(files...)` pools the readers' files by name, and
  `kerntest.Module{Component, File, Given}.Meet(pool)` holds the component to every expectation
  pooled under the names it claims, each in a fake of its own. It runs the setup its test gives for
  that expectation's given, then reads the claimed output (derived where it is a derivation) or
  serves the ask on the claimed verb. `kern.pool.Module(...).meet(pool)` is the same in Python.
  A verb it serves asks its own request ports of the answers `Fake.Answer` set, and a given in
  `Module.Starts` starts the module its own way in place of `Start`, for a module that starts once
  and meets that given reached otherwise; `Fake.Hear` hands the started instance a host's event,
  and `Fake.OnWrite` tells each write it commits.
- **The completeness check**, `kerntest.Check(wiring, modules...)` and `kern.pool.check`, runs over
  the components a wiring's switched-on instances load. Every expectation of a loaded component is
  claimed by exactly one loaded component and met by it, else it fails with `unclaimed`, `claimed
  twice` or `unmet`, naming the name, the expectation and the reader's file. Two components that
  claim one name, two doors to two trackers, both pass where no wiring loads both. The check runs
  the claimers' own setups and never answers for a component itself. A component declared by its
  `component.toml` alone takes part as a reader. As a claimer it is met by its own language's
  tests, so a Go check cannot run it.
- **The shared names**, `kerntest.SharedNames(wiring, components...)`, are derived from the
  components' declarations and the wiring's wires, never listed by hand: each switched-on reader's
  input bound to another switched-on instance's output, and each request port bound to another
  instance's verb, as the index's catalog binds them (an input's `PortInfo.Writer`).
  `kerntest.CheckShared(wiring, modules...)` is the completeness check over a complete wiring that
  also refuses each shared name that is not pooled, as `unpooled`, naming the wire: the reader's
  file states no expectation on the bound port or request port, or the writer's file claims no
  name of it on the bound output or verb. So a reader cannot read a shared name its writer's test
  never meets; an application holds its whole wiring to it.
- **The worked example**, `index/fixture/expect_test.go`. tally (`tally.expect.toml`) and the clerk
  (`clerk.expect.toml`) are answered from their files. counter claims `numbers` and the ledger
  claims `lines.append`, and each meets the pool of the Go fixtures and of the sample Python
  component (`contract/fixture/tally/expect.toml`, tested in `python/tests/test_kern_sample.py`).
  A wiring that loads them is complete, every name it shares is pooled (`CheckShared`), and one
  without counter leaves `numbers` unclaimed.
  `kerntest/testdata/expect-cases.json` holds the Go and Python readers to the same refusals and
  matches.

## Hot tests

An I/O module reaches the outside world, and its fake answers from memory. Its hot test, its run
against the real service, is the only proof that the fake tells the truth. So the hot test meets
every expectation pooled under the names the module claims against the real service, and records
each real answer beside the expectation it met. The readers' fakes then answer with those
recordings. This is the person's decision of 22 Nov (deck "Who provides the fakes", option B):
hand-written answers for outside services were not picked, since nothing checks them against the
world.

- **One command runs it.** `KERN_HOT=1 go test -count=1 -run '^TestHot$' ./components/github/`
  is the GitHub component's. `kerntest.Hot{Name, Module, Ask, Answer}.Record(pool)` meets the pool
  of every expectation file in the checkout (`kerntest.ExpectationFiles`). The module's `Start`
  sets each fresh fake up against the real service and starts it (`Fake.Start` runs its inlet),
  and `Fresh` makes it a component of its own each time. Without `KERN_HOT` the test is skipped,
  and the normal suite meets the same pool against the module's fake service
  (`Module.Meet`, `kerntest.Check`).
- **A hot run writes nothing.** A claim marked `writes = true`, a verb that writes to the outside
  thing (the GitHub component's `step`, `issue-create`, `issue-comment`, `pull-create` and
  `pull-update`), is met by the normal
  suite against the fake service alone: `Hot.Meet` skips it, so no hot run files an issue or
  posts a comment, and no recording stands for it.
- **A recording** stands beside its reader's expectation file, `<file>.recorded.json` beside
  `<file>.toml`. Each names its expectation (its place, name, port or request, given and ask), its
  hot test and the time it was recorded. Its value or answer is the real one, trimmed to the keys
  and items the expectation states. So it holds what the reader relies on and nothing else of the
  service, and no recording names kern's home (the GitHub hot test also writes the home back as
  the placeholders `owner` and `repo`). It is a generated file in a format without comments
  ([Generated files](language-server.md#generated-files)), so `.gitattributes` marks every recording, `*.recorded.json
  linguist-generated generated-by=kerntest:Hot.Record`, and `generated.yaml` declares it; an
  application that records adds the same two.
- **The reader's fake answers from it.** `kerntest.Expecting` and `kern.fake.expecting` answer an
  expectation with its recording where one exists, else with what the file states. `Stale()`
  (`stale` in Python) names each recording older than `kerntest.RecordingAge`, 30 days, or the age
  the test sets (`MaxAge`, `max_age`). Such a recording still answers.
- **A recording that no longer fits its expectation fails.** One whose value or answer no longer
  meets its expectation, or that is of another name, port, request, given or ask, or of an
  expectation its file no longer holds, is refused as `misfit` by the reader's fake and by the
  completeness check, naming the hot test to run again. A hot run that fails keeps the earlier
  recordings of what it did not meet, to age, and drops those that no longer fit.
  `kerntest/testdata/record-cases.json` holds the Go and Python readers to the same refusals and
  stale lines.
- **The order.** The hot tests run first and the readers' tests read what they recorded:
  `.github/workflows/hot.yml` runs each I/O module's hot test, then the complete Go suite. It runs
  on every pull request and push to `main` that touches an I/O module, and nightly. It is no
  required check, so its failure blocks no unrelated work: it opens an issue, `hot test failed`,
  or comments on the one still open. A change to an I/O module runs its hot test and commits the
  recordings it writes.
- **The worked example.** The GitHub component claims `github.issues`, `github.comments`, its read verbs
  and its write verbs (`components/github/expect.toml`, `hot_test.go`). The watcher fixture
  (`index/fixture/watcher.expect.toml`) expects `github.issue` and `github.issues`, and its test
  is answered from the real recordings beside it. The replies fixture
  (`index/fixture/replies.expect.toml`) expects `github.comment-list` and `github.comments`: an
  issue's comments read through the names alone. The filer fixture (`index/fixture/filer.expect.toml`)
  expects the writes, `github.issue-create`, `github.issue-comment` and `github.step`, which the
  normal suite meets against the fake REST server and the hot test skips.

## Pending expectations

A reader's new expectation is an input to its reader, never an order to its claimer: it is pending
until its claimer first meets it, and while it is pending it blocks only its reader. This is the
person's decision of 22 Nov (deck "Who provides the fakes", option B), after Pact's pending pacts.

- **No flag.** Nothing stores that an expectation is pending. The reader's check refuses to land a
  change whose expectation its claimer does not meet, so every expectation the integration branch
  holds is one its claimer met when it landed. An expectation is **new** where the reader's file
  at the base holds none with the same terms (its place in the file does not count), and
  **pending** where it is new and its claimer's test, run now, does not meet it.
- **The base** is the git revision `KERN_EXPECT_BASE` names, such as `origin/main`, read with real
  git by `kerntest.ReadPool` and `kerntest.Check`: the variable is the choice the git door asks
  of a test binary, and the read only shows files. Unset, there is no base and every expectation
  counts as landed, as on the integration branch itself. A file no repository holds counts as
  landed; a file the base lacks is new throughout. `kerntest.ReadPoolSince(base, files...)` and
  `kerntest.CheckSince(base, wiring, modules...)` take the base as a `kerntest.Base`, and
  `kerntest.GitBase(backend, ref)` is the one `KERN_EXPECT_BASE` names.
- **The claimer's test** stays green: `Module.Meet(pool)` fails only on landed expectations, as
  `unmet`, and `Module.MeetPending(pool)` also answers the pending ones, each a line `pending: name
  "numbers": expect 6 (port numbers, given "four numbers stand") of tally.expect.toml waits on
  counter, which does not meet it yet: <why>`, which the test logs.
- **The reader's check** refuses the change with the same line, naming the claimer that must meet
  it. Once the claimer meets it, the two land and the expectation is an ordinary one.
- **Hot tests and recordings** ([Hot tests](#hot-tests)). A hot run (`kerntest.Hot.Meet`,
  `Record`) is a claimer's test too: a pending expectation fails it not, it records nothing of it,
  and it appends the pending line to `KERN_PENDING`'s file; once met and landed, the hot run
  records it like any other. A recording is checked against the reader's file as it stands,
  pending or not, so the completeness check refuses a `misfit` beside a pending expectation as it
  does elsewhere, and a reader's fake answers a pending expectation from its file until a hot run
  records it.
- **In Python**, `kern.pool.read_pool(files..., base=...)`, `Module(...).meet(pool)`, which answers
  the pending ones, and `kern.pool.check(wiring, modules..., base=...)` are the same, with
  `kern.pool.git_base(ref)` the base `KERN_EXPECT_BASE` names.
- **The requests.** `go run ./tools/expect pending [--base origin/main]` runs kern's tests against
  the base, each pending line appended to the file `KERN_PENDING` names, and lists the pending
  expectations per claimer, so an integrator turns them into requests for that module. Its design
  decides on each: it meets it, or declines it, a judgment call that climbs as an escalation.

## Forbid lists

Only an I/O module reaches its outside thing, and every I/O module declares a forbid list of what
it replaces: the calls, imports, commands and hosts only its own code may use. Any other
component that uses an entry is refused, mechanically, before the code is committed. This is the
person's decision of 22 Nov: a component that reaches past its I/O module is hidden from the index
and cannot be faked in tests. Prior art: Go's `depguard` and Python's `import-linter`.

```toml
[forbids]                                    # in component.toml, beside io = true
calls = ["time.Now", "time.sleep"]           # Go's <import path>.<name>, Python's <module>.<name>
imports = ["github.com/google/go-github"]    # a package, and every one below it
commands = ["gh"]                            # a program run by name, named in a string
hosts = ["api.github.com"]                   # a host named in a string
on = "folders"                               # optional: forbidden only on the folders this config key names
```

- **Declared.** A Go component declares it with `index.Forbids(index.Forbidden{...})`, a
  declared one with `[forbids]` in its `component.toml`; both readers refuse one on a component
  without the I/O flag, an entry of no kind's form, an entry named twice and a list that names
  nothing (`contract/declarations.json`). The clock forbids reading and waiting on the system
  time ([its README](../components/clock/README.md)), the GitHub component `gh`, the REST API's host
  and the Go clients of GitHub ([its README](../components/github/README.md)), and the files module
  direct file writes on the folders it manages ([its README](../components/files/README.md)).
- **A list on some folders.** A list whose `on` names a config key of its module (a list of
  strings, the files module's `folders`) forbids its entries only on the folders that key names
  in the checkout's wiring (`wiring.toml` and its overlay), and its built-in value. Another
  component may use one where it declares the folders it writes, `index.Writes(...)` in Go or
  `writes = [...]` at the top of its `component.toml`, an I/O component's alone, and none of them
  is, holds or lies in a managed folder; one that declares none is refused, since it may write
  one. The session record declares `.se/.runtime/sessions`, so its writes pass until a wiring
  manages that folder.
- **The scan** (`forbid/`) reads the Go and Python files under `components/`, but tests
  (`*_test.go`, `test_*.py`, `*_test.py`, `conftest.py`) and the folders `testdata`, `tests` and
  hidden ones. In Go it reads each import, each selector of an imported package under any import
  name, and each string literal; in Python each import, each dotted name with the names an import
  binds read as what they stand for (`from datetime import datetime as dt` makes `dt.now`
  `datetime.datetime.now`, which `datetime.now` names), and each string. A comment names nothing.
  A method of a value, such as `p.write_text` on a path in a variable, is no dotted name of an
  import, so only `Path.write_text` itself is caught.
  A command is used by a string that is its name or a command line starting with it, a host by a
  string that holds it between characters no host name holds.
- **Whose code may use an entry.** The owner's own folder: a Go component's is the folder of the
  package that declared it (`index.Component.Package`), where that lies in the checkout's Go
  module; a declared one's is the folder of its `component.toml`. A kern component that an
  application's binary carries has no folder in the application's checkout, so no code there may
  use its entries.
- **When it runs.** Before code is committed, never at start: the catalog check does not scan, as
  that is too late and costs every start. `kern forbids` (an application's `<name> forbids`) is
  the command, and `cmd/kern/forbids_test.go` holds kern's own tree to it in `go test ./...`, so
  the landing's suite and CI's `check` refuse a change that breaks it, and SE's commit hook runs
  the command as kern's commit check `forbids`.
- **The core** (`host/`, `bus/`, `cli/`, `mcp/`) is no module and is not scanned: its waits for an
  answer read `host.Clock`, and the timers check (`kerntest/timers_test.go`) holds every file of
  kern to starting no timer outside the clock component and the host's clock.
