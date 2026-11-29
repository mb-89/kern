# kern: Release

## Release

`release.toml` owns kern's version and where its release is published, a path under the home the
checkout's origin names ([home](../home/home.go)), so it names no host, owner or repository:

```toml
version = "0.14.0"
download = "releases/download/v{version}"
binary = "kern"
package = "./cmd/kern"
```

- **The assets:** `<binary>-<version>-<os>-<arch>.tar.gz` for `linux` and `darwin`, `.zip` for
  `windows`, each on `amd64` and `arm64`, each holding the one binary (`<binary>.exe` on windows),
  and `SHA256SUMS` over the six, which `sha256sum -c SHA256SUMS` checks. `go run ./tools/release
  build --dir <folder> --out <dir>` builds them, the same bytes for the same commit. The binary is
  `kern` from `./cmd/kern` by default; an application names its own with `binary` and `package` in
  its `release.toml`, and the tool builds its folder (`--dir`).
- **A binary input changes with its version:** `go run ./tools/release guard --dir <folder>`
  refuses where the tag the folder's `release.toml` names is cut already and a file its binary is
  built from (each imported package's files but tests and prose, embedded files, the modules'
  `go.mod` and `go.sum`) differs since that tag; it names the files and the `release.toml` to
  raise. A tag not cut yet passes: the push to `main` that carries the version cuts it. kern's
  suite runs it for the bare core beside its tests, `se.toml` `[tests.beside.release-guard]`. On
  a work branch `$SE_COMPONENT_KINDS` (`se=patch,kern=minor`) names the kinds its field report states, and a
  changed binary of a stated kind passes: SE's landing assigns its version (SE's README
  "Component versions").
- **The public surface breaks only in a major:** `go run ./tools/release api --dir <folder>`
  compares every exported name of every package a consumer can import (not `main`, `internal/`,
  `testdata/`, a nested module or tests) and its signature, read from the sources, with the last
  release's, the tag of the newest version not newer than `release.toml`'s. It refuses a removed
  name or a changed signature unless the release kind is major, and a removed name the last
  release did not mark with Go's doc paragraph `Deprecated: <what to use instead>`, whatever the
  kind: deprecate in one release, remove in a later major. The kind is the one
  `$SE_COMPONENT_KINDS` states for the binary on a work branch (below 1.0.0 a minor is a major),
  else the bump from the last release's version to `release.toml`'s. kern's suite runs it beside
  its tests, `se.toml` `[tests.beside.release-api]`.
- **The workflow:** `.github/workflows/release.yml` builds the six for the bare core on every pull
  request and push to `main`, checks them with `sha256sum -c`, and runs [the template](#the-template)'s
  tests. On `main` its job `proves` runs `api` and then SE's suite against the candidate,
  `go run ./tools/release consumers --se <SE's checkout> --candidate <commit>`, which runs
  `se_modules.py candidate kern <commit>` in SE's checkout (SE's docs/modules.md "Candidates
  before the tag"): a failure refuses a release that is not major, and a major one is tagged for
  SE to move to by the upgrade guide. Then it publishes the release `v<version>` under kern's own
  releases, where it does not exist yet, so the push that changes `version` cuts it; a release that exists is never
  changed. Its notes, `go run ./tools/release notes --landing <subject>`, name the platforms and
  then what the release carries: the title of the landing commit it is cut on, since one landing
  assigns each version. A rerun is `workflow_dispatch`. The release tool reads the tag from `download` and the
  repository from the checkout's origin, and refuses to publish into another repository than the
  one it runs in (`plan --repository`).
- **An application's release:** an application builds its own binary through the reusable
  `kern-release.yml`, the copy SE writes into it (SE's `scripts/se_workflows.py`, which keeps only
  `workflow_call`), called with its binary's folder:

```yaml
  jobs:
    release:
      uses: ./.github/workflows/kern-release.yml
      with:
        directory: <the application's binary folder>
```

- **Fetching it:** `<download>/kern-<version>-<os>-<arch>.tar.gz` and `<download>/SHA256SUMS`, the
  download under the home origin names, the archive checked against its line, then unpacked.
  Where origin names no home, nothing is fetched: the start builds the binary from its folder.

| asset | measured on 13 Nov in a Claude Code cloud container, 4 cores, Linux amd64, 5 runs |
|---|---|
| `kern-0.1.0-linux-amd64.tar.gz`, 6.44 MB (16.0 MB unpacked), built by `tools/release` and served from loopback: download, `SHA256SUMS`, `sha256sum -c`, `tar -xzf`, first run | 157 to 176 ms |
| nats-server v2.11.9 linux-amd64, 6.35 MB, from its GitHub release through the container's proxy: the same steps | 0.68 to 1.27 s |
| building the six, `go run ./tools/release build`, warm module cache | 17.5 to 18.7 s each, 110 s in all |

## The major in the path

kern follows Go's import compatibility rule: from major 2 on, the module path carries the major,
so `go.mod` names `kern/v4` at 4.x and every import reads `kern/v4/<package>`. A consumer requires
`kern/v4 v4.<minor>.<patch>`, never a `+incompatible` version.

- **Rename at each major:** the landing whose kind is major renames the module to `kern/v<N>` on
  `main` and rewrites every import in kern and in `template/` (the template's `require` and
  `replace` included), mechanically: a tool such as gomajor, or a rewrite of `"kern/v<N-1>/` to
  `"kern/v<N>/`. No `v<N>/` copy folder: the history stays on one branch.
  `tools/release`'s test `TestKernsModulePathCarriesItsMajor` holds the path to `release.toml`'s
  major, or the next one on the branch that renames it.
- **An optional facade:** an old API may stay importable as a thin facade over the new one, at the
  old path, each name forwarding to the new major's and marked `Deprecated: <what to use instead>`.
- **At most two APIs:** the current major and one facade, never more.
- **The facade retires** as soon as no known consumer imports it, and at the latest with the next
  major.
- **The upgrade guide** ([upgrading.md](upgrading.md)) names the import rewrite in the major's
  section.

## The battery

`kern-battery.yml` is the reusable CI every kern application calls. SE ships it to each
application, as the battery runs SE's `integrator-pass` action: the application calls the copy SE
writes into it (SE's `scripts/se_workflows.py`):

```yaml
jobs:
  check:
    uses: ./.github/workflows/kern-battery.yml
```

It sets up the Go of the application's `go.mod` and uv, vets the Go code, and runs the
application's `se.toml` `[tests]` command, its Go tests and its Python tests, held to that table's
one budget: over `target_seconds` it warns, over `limit_seconds` or on a failed test it fails, as
SE's own suite (SE's README "Test budget"). Its input `directory` names the application's
folder, `.` by default.

Where the application's `se.toml` sets `trust_integrator`, the battery's job `trust` passes it on
the integrator's record of exactly its tree, and the vet and tests do not run; the template
keeps it off (SE's README "Trusted landings").

## The template

`template/` is the bare application ([its README](../template/README.md)): the core with no
components, an empty `wiring.toml`, `components/`, `types/`, `se.toml` with its `[tests]` budget
and `[modules.kern]`, an `AGENTS.md`, a battery that starts the bare core, and a `check.yml` that
calls the battery. It is a Go module of its own, so kern's `go test ./...` leaves it out; the
release workflow runs its tests on every change to kern.

## Branch cleanup

`.github/workflows/clean-branches.yml` deletes kern's spent branches, with the run's token, since a
cloud session cannot delete a ref itself. On a pull request's close it deletes that pull request's
head branch, unless the branch is `main`, a cloud session's own (`ccr-`, `claude/`), the head of
another open pull request, or moved since the pull request's head. Run by hand (Actions,
clean-branches, Run workflow, with `dry_run` to list only), it sweeps every branch whose newest
closed pull request names its work issues and all of them are closed; a landing's pull request is
followed to its work pull request's description. It is kern's own file, copied once from
obs-html's.
