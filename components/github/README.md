# github

kern's GitHub component: the one I/O component that reaches GitHub. Every other component reads
GitHub through its verbs, so no other component holds a token or a client. It names no
application. Its design is SE's `docs/go-core.md`, "GitHub in the
cloud".

## The backends

The config key `backend` chooses at start, and the output `backend` names the choice:

| backend | where | how a read is answered |
|---|---|---|
| `token` | a token is found outside a cloud session: `GH_TOKEN`, else `GITHUB_TOKEN`, else `gh auth token` | GitHub's REST API, in process |
| `proxy` | no token is, or in a cloud session, and `GET /rate_limit` through the environment's HTTPS proxy answers 200 without one | GitHub's REST API, in process, through the proxy, which adds the credentials |
| `relay` | neither is | the session's own GitHub tool, its answer handed back by the PostToolUse hook |

`auto`, the default, takes them in that order. In a Claude Code cloud session
(`CLAUDE_CODE_REMOTE=true`) it looks for no token, since the session's `GH_TOKEN` is the proxy's
stand-in that code cannot use, and takes the proxy where REST answers through it (GraphQL is
refused there, and the component reads none), else the relay. `token` without a token refuses the
start; so does `proxy` where the probe does not answer 200, naming its answer.

- **The probe** is sent at start only where the environment names an HTTPS proxy for `api`
  (`HTTPS_PROXY` in the binary, `Options.Proxy` in a test), with no Authorization of kern's own and bounded by
  `RequestWait` on the clock; without a proxy nothing is sent, and the relay is taken.
- **The proxy backend** is the token backend without a token: every read and write below runs in
  process with its ETags, its refresh and its pacing, and sends no Authorization, so no token
  reaches the session. Nothing enters `outbox`, the verb `step` is refused, and a `SessionStart`
  is told that no GitHub tool call waits on the outbox. A GitHub tool answer the session gets on
  its own still lands.

- **The token backend**, and the proxy backend with it, keeps each path's ETag and answer, so a read of an unchanged one is
  answered `304` and costs no quota. A list read is paged, 100 items a page, and each page keeps
  its own ETag, so an unchanged page costs no quota either. Every `refresh` (2 minutes) it reads
  each snapshot and list it holds again, each page with its ETag; a thread of comments and the
  open lists send their cheap check first ([Comment threads](#comment-threads),
  [Open lists](#open-lists)). It keeps no timer: its input
  `second` reads the [clock](../clock/README.md)'s `clock/second`, a count of seconds, and on each
  count a `clock.Relay` returns at once until `refresh`, in whole seconds, has passed in counts
  since the last refresh.
  The refresh then runs on its own, so a slow GitHub never holds the clock, and a second that
  comes while one still runs starts none. A wiring that leaves `second` built-in refreshes
  nothing.
- **Its waits.** Every wait, `relay-wait`, `step-wait`, `tell-wait`, the pacing below and each REST
  request's limit (`RequestWait`, 30 s, its body read included), measures
  against the host's clock (`host.Clock`), `Options.Clock`, so a test drives each with a clock it
  moves and never waits.
- **Its pacing.** A `429`, or a `403` with `Retry-After` or `X-RateLimit-Remaining: 0`, is a rate
  limit. The backend waits what `Retry-After` asks, else until the quota's reset, else a minute,
  and every read waits with it, a later page of a list among them. It sends a page four times at
  most, and fails one whose wait is over `pace-max`. A `403` that is no rate limit fails at once.
- **The relay** answers a snapshot or list younger than `refresh` at once. Otherwise the read goes
  out as an entry of the family `outbox`: the tool's bare name and its input, and when it was
  asked. It waits up to `relay-wait` (`0s`) for the answer, else fails naming the tool call to
  run. A paged read's entry names the next page the session is to run, with the cursor or page the
  last answer gave; the entry stands until a PostToolUse answers it.
- **Every GitHub tool answer lands.** The component hears each PostToolUse the core is handed.
  - A single read: `<server>__issue_read` (method `get`) or `<server>__pull_request_read` (methods
    `get` and `get_check_runs`), with an owner, a repository and a number, lands in its snapshot.
  - A comment read: either tool's method `get_comments`, with an owner, a repository and a number,
    lands in `comments`, page by page.
  - A list read: `<server>__list_issues` (with a `state` and `labels`) or
    `<server>__list_pull_requests` (with a `state`), with an owner and a repository and nothing
    that narrows or reshapes the list further (`fields`, `since`, a sort, `head`, `base`), lands
    in `issue-lists` or `pull-lists`, page by page. One that names such a narrowing is another
    list than a name holds, so it passes unread.
  - Each lands asked or not, and drops its outbox entry; a paged answer lands its name once its
    last page is heard, and a first page nobody asked with more behind it lands nothing, since it
    is no whole list. Other tools and methods pass unread; an error answer is logged.

## Its options

`github.Options` are what the component reaches the outside with, and their zero value reaches
nothing: a clock no one moves (`host.Still`), no token, no proxy and no cloud session. A component
built from it takes the relay at start and does no I/O, so a test that leaves an option unset
never reaches the environment. `github.Environment()` names the environment, and the binary's
component (`github.Component`) is built from it: the wall clock (`host.Wall`), the token
`FindToken` finds (`GH_TOKEN`, else `GITHUB_TOKEN`, else `gh auth token`), the environment's HTTPS
proxy (`http.ProxyFromEnvironment`) and a cloud session where `CLAUDE_CODE_REMOTE=true`
(`InCloud`).

## The verb `step`: a write tool through the relay

The reads above are the tools the component knows; the verb `step` runs any GitHub tool through
the relay, so a command's write steps (open a pull request, merge, comment, close) reach GitHub
through the session the same way. It asks `github.step`, `{"tool", "input", "note"?, "match"?,
"wait"?}`: the tool's bare name (such as `merge_pull_request`), its input, the note the agent
watches for, the input keys an answer must carry equal, and how long to wait, up to `step-wait`
(`60m`).

- Without `match`, every input key whose value is no text over 200 bytes must match, so a long
  body the session re-wraps is read back from the answer; owner and repo match regardless of case.
- The step stands in `outbox` until a PostToolUse of that tool with that input answers it. The
  verb answers `github.step-answer`, `{"tool", "input", "read", "data"}`: the input the session
  sent and the tool's answer, as JSON where it is JSON, else its text.
- A tool use two waiting steps match answers the one asked first.
- A step whose note opens with `step <n>` (`se_relay.py` `numbered`) is kept by its number once
  answered. A PostToolUse that matches no waiting step but such an answered one answers nothing;
  its hook tells the one line `step <n> is answered: the current step is <m>` first, `m` the
  oldest numbered step waiting, then what waits.
- A step whose call is given up leaves `outbox` at once, so the agent is never told a step that
  no one waits for (`docs/go-core.md` "A call given up").
- Only the relay runs steps; on the token or the proxy a command runs its GitHub steps itself.

## Writes: filled templates only

The component files an issue and comments on one, and only from a filled template that the
application's template component made and accepts: a write takes the filled template as that
component answered it, never a title, a body or fields kern checks itself. Before anything reaches
GitHub the write verb asks, on its request port `template-accept` (kern's docs/components.md "Filled
templates"), whether the template component accepts it, and writes the title and the document it
answers as they stand. Every caller that writes through kern passes the same gate: an agent host
through the MCP door, a script through a command, another component through the verbs.

| verb | asks | answers |
|---|---|---|
| `issue-create` | `github.issue-create`, `{"owner", "repo", "labels"?, "filled"}` | `github.written` |
| `issue-comment` | `github.issue-comment`, `{"owner", "repo", "number", "filled"}` | `github.written` |

- **`github.written`** is `{"repo", "number", "url", "read", "via", "data"}`: the issue filed or
  commented on, the link to what was written, when, through which backend, and GitHub's answer.
- **No free text.** A request with any other key, a `body`, a `title`, a `template` or `fields`
  among them, is refused before the template component is asked.
- **The gate.** The verb asks `template-accept` with `{"target", "filled"}`: the target is
  `github issue-create` or `github issue-comment`, no template is required, and `filled` is the
  value as the write was handed it. A refusal of `accept` is the verb's error, naming the template
  to fill, and nothing reaches GitHub; so is an answer that holds no document or names the value
  free, and, for an issue, one without a title.
- **Unbound.** The application's wiring binds the port to its template component's verb
  `accept`, `"github.template-accept" = "<instance>.accept"`. Left unbound, the component starts
  and every write is refused, naming that binding.
- **The token and the proxy** post to REST (`POST /repos/<owner>/<repo>/issues`, `.../issues/<n>/comments`),
  waiting out the pace and bounded by `RequestWait` on the clock, as a read is. A rate limit
  refuses a write before GitHub takes it, so it is sent again, four times at most.
- **The relay** runs the write as a [step](#the-verb-step-a-write-tool-through-the-relay) of the
  session's own tool: `issue_write` with `method = "create"`, or `add_issue_comment`, with the
  accepted title and document.

## Pull requests: opened and updated as they stand

The component opens a pull request and updates one, through the verbs `pull-create` and
`pull-update`. They take the title and the body as they stand. Unlike `issue-create` and
`issue-comment`, they ask the template component nothing: an application's delivery writes a pull
request's description from its own report, as SE's Go delivery does. No command and no door tool
calls them, so an agent host never writes free text through them. Only another component asks them.

| verb | asks | answers |
|---|---|---|
| `pull-create` | `github.pull-create`, `{"owner", "repo", "head", "base", "title", "body", "draft"?}` | `github.written` |
| `pull-update` | `github.pull-update`, `{"owner", "repo", "number", "title"?, "body"?}` | `github.written` |

- **What they refuse.** Any other key is refused, a `labels` or a `state` among them. So is a
  `pull-create` without the owner, the repository, the head, the base or a title. So is a
  `pull-update` that sets neither a title nor a body, or sets an empty title. Nothing reaches GitHub
  for any of them.
- **The token and the proxy** send `POST /repos/<owner>/<repo>/pulls` and
  `PATCH /repos/<owner>/<repo>/pulls/<n>`. They pace, bound and retry a rate limit as a write does
  ([Writes](#writes-filled-templates-only)). `pull-update` sends only the fields the request sets.
- **The relay** runs the write as a [step](#the-verb-step-a-write-tool-through-the-relay) of the
  session's own tool: `create_pull_request` with `owner`, `repo`, `title`, `head`, `base`, `body` and
  `draft` where it is set, or `update_pull_request` with `pullNumber` and the fields the request
  sets. A body over `MatchTextMax` takes no part in matching the session's answer.
- **The answer** is the pull request's number and link, read from REST's `number` and `html_url`
  or from the tool's `url`.

### The commands, and the door's writing tool

`github issue-create --repo OWNER/REPO --filled JSON [--label LABEL]...` and
`github issue-comment --repo OWNER/REPO --number N --filled JSON` are writing commands
(`writes = true`), which kern's MCP door serves as the tool `github_write` (kern's docs/mcp.md "The MCP
door"). Each asks its verb on a request port of its own, `file-issue` and `file-comment`, which the
core delivers like any request: the ports are bound to the component's own verbs where the wiring
binds them to nothing (`index.RequestPort.Self`). `--filled` is the filled template as the
template component's fill answered it, one JSON value; the answer names the issue and the link.

## Telling the agent, on the hook

On each `PostToolUse`, `UserPromptSubmit` and `SessionStart` the component tells the agent the
tool calls `outbox` waits for, reads and steps, oldest first, each with its note, as the host's
hook `additionalContext`. On the proxy backend, where nothing waits, it tells a `SessionStart` that
no GitHub tool call waits on the outbox (`github.ProxyTell`), and the other events nothing. A PostToolUse that answered a step first waits up to `tell-wait`
(`300ms`) for the next step, so the agent is told it in the same hook: a step asked after that
answer, never one asked before it.

## Verbs and names

| verb | asks | answers |
|---|---|---|
| `issue` | `{"owner", "repo", "number"}` | the issue's snapshot |
| `pull` | the same | the pull request's snapshot |
| `check-runs` | the same | the snapshot of the check runs at the pull request's head |
| `comment-list` | the same | the snapshot of every comment of the issue or pull request, every page |
| `issue-list` | `{"owner", "repo", "state", "labels"}` | the list of the repository's issues in that state carrying every label |
| `pull-list` | `{"owner", "repo", "state"}` | the list of the repository's pull requests in that state |
| `open-list` | `{"owner", "repo"}` | the repository's open issues and open pull requests, every page of each ([Open lists](#open-lists)) |
| `step` | `github.step` | `github.step-answer`, the tool's answer |
| `issue-create`, `issue-comment` | a filled template the template component accepts ([Writes](#writes-filled-templates-only)) | `github.written` |
| `pull-create`, `pull-update` | a pull request's head, base, title and body, as they stand ([Pull requests](#pull-requests-opened-and-updated-as-they-stand)) | `github.written` |

`state` is `open` (the default), `closed` or `all`; `labels` lists issues alone, since GitHub
lists pull requests by none. A list read keeps the issues, not the pull requests GitHub's issues
list also holds.

A **snapshot** is `{"repo", "number", "read", "via", "data"}` and a **list** is
`{"repo", "state", "labels", "read", "via", "data"}`: `read` is the time it was read, `via` the
backend, `data` the answer as that backend read it (GitHub's REST JSON through the token or the
proxy, the tool's JSON through the relay — a list's `data` is every page's items in GitHub's order). A
snapshot stands at the key `<owner>.<repo>.<number>` and a list at `<owner>.<repo>.<state>`, then
each label in order, all in lower case, in its family:

```toml
[instances.github]
component = "github"
# config = { backend = "auto", refresh = "2m", relay-wait = "0s", pace-max = "60s", step-wait = "60m", tell-wait = "300ms" }

[wires]
"github.second" = "clock/second"          # the refresh's count of seconds; "built-in" refreshes nothing
"github.issues" = "github/issues/<key>"
"github.pulls" = "github/pulls/<key>"
"github.checks" = "github/checks/<key>"
"github.comments" = "github/comments/<key>"
"github.issue-lists" = "github/issue-lists/<key>"
"github.pull-lists" = "github/pull-lists/<key>"
"github.open-lists" = "github/open-lists/<key>"
"github.outbox" = "github/outbox/<key>"
"<component>.<request port>" = "github.issue"
"<component>.<request port>" = "github.step"
"github.template-accept" = "<template instance>.accept"   # the application's template component
```

An outbox entry stands at `<verb>.<key>`, a step's at `step.<tool>.<hash of its input>`. The component runs one instance per core. It is switched
off with `enabled = false`: it then looks for no token and hears nothing, and its names read their
built-in values.

## Open lists

The verb `open-list` lists what is open in one repository whole: its open issues (without the pull
requests GitHub's issues list holds) and its open pull requests, every page of each. It answers
`{"repo", "read", "checked", "via", "issues", "pulls"}`, which stands at `<owner>.<repo>` in
`open-lists`: `read` is when the lists were read, `checked` when the cheap check last found them
current.

- **The cheap check.** The token and the proxy first read one item, the repository's issue or pull
  request updated last in any state (`issues?state=all&sort=updated&direction=desc&per_page=1`),
  with its ETag. Any change to one, opened, closed, edited, labelled or commented on, makes it the
  one updated last and changes that page. Where the check answers `304` and the open lists stand,
  they are answered as they stand, checked now: one request, no quota, no list page read. Else
  both lists are read, each page with its own ETag.
- **The refresh** runs the same check every `refresh`, so an unchanged repository costs it one
  request.
- **The relay** asks both lists at once, `list_issues` and `list_pull_requests` in the state open,
  so both stand in `outbox`; a list younger than `refresh` is answered as it stands, the relay's
  check.

## Comment threads

The verb `comment-list` reads every comment of an issue or a pull request, every page, and its
snapshot stands at `<owner>.<repo>.<number>` in `comments`. A reader asks the verb or reads the
name `github/comments/<key>`, and knows nothing else of the component.

- **The cheap check.** Where the token or the proxy holds the thread, it first sends two requests,
  each with an ETag of the check's own: the issue (`issues/<n>`), whose comment count moves with
  every comment added or deleted, and the comments updated since the newest update the thread
  holds (`issues/<n>/comments?since=<updated_at>`), which an edit or an added comment changes.
  Where both answer `304`, the thread is answered as it stands, read now: two requests, no quota,
  no page read, however many pages it holds. Else every page is read, each with its own ETag. A
  thread not held is read without the check.
- **Its order.** The check goes before the pages, so a comment that moves while they are read
  changes the next check; a read that fails forgets the check, which never stands for a thread
  not read.
- **The refresh** runs the same every `refresh`, so an unchanged thread costs it two requests.
- **The relay** answers a thread younger than `refresh` as it stands, the relay's check.

## Its forbid list

The component forbids every other component reaching GitHub past it (`github.Forbidden`, kern's
README "Forbid lists"): the command `gh`, the host `api.github.com`, and the imports
`github.com/google/go-github` and `github.com/cli/go-gh`. Only its own folder may use them.

## Claims and its hot test

`expect.toml` claims the families `github.issues`, `github.pulls`, `github.checks`,
`github.issue-lists`, `github.pull-lists` and `github.open-lists`, which an application's
derivations read whole, the
name `github.comments`, and the read verbs' requests, `github.issue`, `github.pull`,
`github.check-runs`, `github.comment-list`, `github.issue-list`, `github.pull-list` and `github.open-list`,
and the verbs that write, `github.step`, `github.issue-create`, `github.issue-comment`,
`github.pull-create` and `github.pull-update`, marked `writes = true`. `hot_test.go` meets every expectation the checkout's readers pool under them,
against the fake REST server in the normal suite and against GitHub itself in its hot test (kern's
docs/tests.md "Hot tests"), which skips the verbs that write, so no hot run files or comments on
anything:

```sh
KERN_HOT=1 go test -count=1 -run '^TestHot$' ./components/github/
```

It reads the checkout's home from its origin and the token the component finds
(`KERN_HOT_GITHUB_API` names another API). A reader's ask names the owner `owner` and the
repository `repo`, which the hot test asks as the home's; every answer is written back with the
home as `owner/repo` and `owner.repo`, so no recording names it. The given `issue 1 is read` reads
the home's issue 1. The normal suite meets a write's expectation with the application's template
component faked to accept every filled template (its `template`, `title` and `document` as they
stand), and the given `the session answers the step` starts the component on the relay and answers
each step it stands in its outbox as the session's tool would (`kerntest.Module.Starts`,
`Fake.OnWrite`, `Fake.Hear`).

`githubtest` exports this module to applications: `githubtest.Module(t)` is the component's
`kerntest.Module` reaching a fake REST server of its own, which holds the placeholder repository
`owner/repo` (its open issue 1 and its comment, its open pull request 2) and takes the issue and
the comment a write files. It answers the issue and pull lists as GitHub does, every page with its
`Link` and ETag, the issues list holding the pull request too, and the open list's cheap check, so
a reader of `open-list`, `issue-list`, `pull-list` and `github.open-lists` is met in the
application's suite; the given `the open lists are read` reads them. It opens pull request 3
(`githubtest.NewPull`) and updates it or pull request 2, so a reader of `pull-create` and
`pull-update` is met there too. Its given `the session answers the step` answers
`create_pull_request` and `update_pull_request` as GitHub's MCP server does, with the pull
request's link.
An application meets its readers of the component's names against it, `githubtest.Module(t).Meet(pool)`,
and loads it in its wiring's check (`kerntest.Check`, `kerntest.CheckShared`), so it never fakes the
component; `githubtest.NewServer(t)` names what the server took (`Posted`, a PATCH prefixed
`PATCH`), and
`githubtest.Reaching(api, ...)` is the module reaching another API, the hot test's GitHub.

## Tests

`proxy_test.go` holds the proxy backend to a fake proxy that adds the credentials to REST and
refuses GraphQL and a request with its own Authorization: auto takes it in a cloud session and
without a token, a read runs in process with its ETag and writes no outbox entry, a list, a write
and a rate limit run as on the token, and a proxy that refuses REST leaves the relay as before.
Every other case names no proxy, as the zero `Options` names none, so none probes the
container's own; `zero_test.go` holds the zero `Options` to no network call, though the
environment names a token, a proxy and a cloud session. `github_test.go` and `lists_test.go` hold the token and relay backends to fakes: the token backend to a fake REST
server (per-page ETags, the refresh driven by a second's count the case writes, a check-runs read at the head, each kind of rate limit on a
single read and on a later page, paged issue, pull-request and comment reads), the relay to
PostToolUse payloads shaped as a cloud session's hook hands them (list_issues' cursor pages,
list_pull_requests' and get_comments' numbered pages, a list heard whole without being asked), and
both through the real core, from the
hook's post to a client's read of the snapshot name. `open_test.go` holds `open-list`: the token's check, answered `304` on an unchanged repository, read
alone on the refresh, and the lists read again once it changes, and the relay's two steps at once.
`step_test.go` holds the verb `step` and the
telling: a step waits for the tool use that matches it and answers that tool's answer, and the hook
of an answer tells the next step as the host's hook JSON. `write_test.go` holds the writes against a fake
template component that answers `accept`: the accepted title and document filed byte for byte, the
relay's `issue_write` step, free text refused before any GitHub call, an answer without a document
or an issue's title refused, and the port left unbound refused naming the binding. `door_test.go`
files an issue through kern's MCP door and the real core against the fake REST server, and holds a
value the template component refuses and free text to reaching GitHub not at all.
