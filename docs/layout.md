# kern: Layout

## Layout

The design's layout ("The core's repository"), relative to `kern/`; the parts later steps add are
named in the design's plan.

| path | what | from |
|---|---|---|
| `go.mod` | the module and its pinned Go version, which CI reads | |
| `index/` | names, families, the store, snapshots, a single writer per name, built-in values, the catalog check at start, waves, actions, the collector, and `wiring.toml` read at start | `src/index` at `ff01204` |
| `index/fixture/` | the fixture components the index and the fake core are tested with, their expectation files ([Expectations](tests.md#expectations)), and the recordings a hot test wrote beside the watcher's ([Hot tests](tests.md#hot-tests)) | `src/index/fixture` |
| `kerntest/` | the Go fake core: seed by local name, run, assert writes and requests, answer each request, give a call up as the core does (`Begin`, `BeginServe`, `Abandon`, `Gone`); answer a component from its expectations, meet the pooled ones it claims, check a wiring's completeness, and hold each name it shares to the pool ([Expectations](tests.md#expectations)); an I/O module's hot test and the recordings it writes ([Hot tests](tests.md#hot-tests)) | `src/index/indextest` |
| `bus/` | the embedded NATS server on loopback, a user and permissions per component instance, so the bus refuses a second writer | quackitect v5 `src/index/bus.go` |
| `host/` | the core's process: the standing file, the detached start and its claim file, leases, placements, the idle end | v5 `src/index/detach*.go`, `start.go`, `door.go` |
| `git/` | kern's git door: every git command kern and SE's Go components run, real git outside tests and the fake (`git/gitfake/`) in them, both held to one contract (`git/contract_test.go`); a test that chose no backend is refused real git, and `SE_GIT_DOOR` picks a process's backend, its `fake:<state file>` the state SE's Python fake shares, each command read from it and written back under its lock (`git/gitfake/state.go`) | SE's `scripts/git_door.py` |
| `cli/` | the core's command line, the same for the bare core and every application: `<name> start`, `status`, `stop`, `serve`, `hook`, `mcp`, `lint`, `lsp` | |
| `mcp/` | the MCP door, `<name> mcp`: the catalog's read-only and writing commands as tools over stdio ([The MCP door](mcp.md#the-mcp-door)) | |
| `lint/` | the one checker of managed files: each file's template or schema, links that reach nothing, names over their caps, generated files marked and declared; the language server, `<name> lint` and the tests ask it ([Language server](language-server.md#language-server)) | quackitect v5 `Sweep` |
| `lsp/` | the language server, `<name> lsp`: the checker's findings as diagnostics over stdio, which an editor starts ([Language server](language-server.md#language-server)) | quackitect v5 `spec/design_output/lsp.md` |
| `filled/` | the gate of every templated target in kern: the request port `template-accept` and its shapes `template.accept` → `template.accepted`, which an application's wiring binds to its template component's verb `accept` ([Filled templates](components.md#filled-templates), [Files](components.md#files)) | SE's `components/template` `accept` |
| `form/` | the templates the checker reads: `<name>.json`, its fields' shapes and schema, which the checker holds a rendered file to ([Templates](language-server.md#templates)) | `components/github/template.go` |
| `cmd/kern/` | the bare binary: `kern start`, `kern status`, `kern stop`, `kern serve`, `kern hook`, `kern lint`, `kern lsp`, carrying kern's shared components | |
| `components/clock/` | the clock: time as names, `time` since its start 10 times a second, and `second`, `minute` and `hour` counting up, which a component reads instead of keeping a timer ([its README](../components/clock/README.md)) | |
| `components/files/` | the files component: the managed folders held in memory as names, reads and searches from the model, compare-and-swap writes, a watcher and a hash reconcile ([Files](components.md#files), [its README](../components/files/README.md)) | quackitect v4 `src/engine/indexwatch.go`, v5 `src/modules/files/watch.go` |
| `components/lsp/` | the lsp component: the checker over the warm model, its findings a name in step with every managed file, and `lsp lint`, which the language server, `<name> lint` and the tests ask ([Language server](language-server.md#language-server), [its README](../components/lsp/README.md)) | quackitect v5 `lsp` I/O module |
| `components/github/` | the GitHub component: the token, proxy and relay backends and the snapshot names ([its README](../components/github/README.md)) | the design's step 7 |
| `components/github/githubtest/` | the GitHub component's claimer module with its fake REST server, which an application checks its readers against ([its README](../components/github/README.md#claims-and-its-hot-test)) | |
| `components/hooks/` | the hooks door: every posted hook event, a shell command's included, answered by the doors' rules (files, GitHub, git) with pass, refuse or hold, a shell command parsed once and refused on its one segment, behind one switch ([The hooks door](mcp.md#the-hooks-door), [its README](../components/hooks/README.md)) | quackitect v5 hooks door |
| `components/session/` | the session record, off by default: one JSON line per host event, a file per session under `.se/.runtime/sessions/` ([its README](../components/session/README.md)) | |
| `contract/` | the contract suite: the built binary held to the bus's and the host's promises, and `cases.json` held against the Go fake, the Python fake and the real core with a Python component attached | |
| `contract/fixture/` | tally, the suite's fixture and the sample Python component (`component.toml`, `__init__.py`), and the declarations of the two peers the real leg plays | |
| `python/kern/` | the Python SDK, standard library only: the NATS peer, `component.toml`'s reader, the component and its decorators, the fake core, expectations and their pool (`expect.py`, `pool.py`), a hot test's recordings (`record.py`), the runner `python -m kern run <folder>` | |
| `python/tests/` | the Python fake's leg of the contract suite and the sample component's test, run by `se.toml` `[tests.beside.python]` | |
| `release.toml` | kern's version and the one URL its release is published under ([Release](release.md#release)) | |
| `tools/release/` | builds the release: six archives and `SHA256SUMS` | |
| `waiting/` | how a test waits without the wall clock: `waiting.Fails`, the failure case of a select on an event, and `waiting.Until`, a look at a state that gives no event, both bounded by `waiting.Bound` alone ([Tests](tests.md#tests)) | SE's `tests/waiting.py` |
| `offline/` | the network cut of every test binary of kern: imported by a test file of each package with tests, it drops the tokens, points the proxy variables at a closed port and refuses each host name's lookup at init ([Tests](tests.md#tests)) | |
| `forbid/` | the scan that holds every I/O module to its forbid list: the Go and Python code under `components/` that uses another I/O module's entry ([Forbid lists](tests.md#forbid-lists)) | |
| `tools/expect/` | `pending`: lists the pending expectations per claimer ([Pending expectations](tests.md#pending-expectations)) | |
| `template/` | the bare application every new application starts from ([The template](release.md#the-template)) | |

The NATS server is a Go dependency, `github.com/nats-io/nats-server/v2` v2.11.9 with
`github.com/nats-io/nats.go` v1.45.0, v5's versions; `go.mod` owns them.
