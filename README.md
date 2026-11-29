# kern

```sh
git clone https://<host>/<owner>/kern && cd kern && go run ./cmd/kern start && go run ./cmd/kern status --wait 5s && go run ./cmd/kern stop
```

It builds the bare core, starts it in the clone, asks it until it answers and stops it again: it
exits non-zero where any step fails. Then read [kern's documentation](docs/layout.md).

kern is the Go core every application builds on: the index of names, its NATS bus and the host that
runs one core per checkout. It is for those who write an application's components, in Go or in
Python, and for the agents that work on them. Each component reads and writes names, so the core
can check a whole wiring before anything runs and refuse a second writer. Its fakes and contract
suite hold every component to the same promises in tests that need no network. Its design is SE's
`docs/go-core.md` until kern owns its contract.

- [Layout](docs/layout.md): what each folder holds
- [The host](docs/host.md): the core's process, its start and its budgets
- [The MCP door and agent tools](docs/mcp.md)
- [Components](docs/components.md): filled templates, a component in Python, files
- [The language server](docs/language-server.md): the one checker, templates, generated files
- [Tests](docs/tests.md): the suite, expectations, hot tests, forbid lists
- [Release](docs/release.md): the release, the battery, the template, branch cleanup
- [The rules for agents](AGENTS.md)
- [License](LICENSE)
