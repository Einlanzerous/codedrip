# Review instructions

What a review of *this* repo is for. The shared reviewer (construct-server
`docs/pr-reviewer.md`) supplies the procedure; this file supplies the judgement.
`CLAUDE.md` states the invariants, so read it first, and read `docs/architecture.md`
before reviewing a change to the domain, the store, routing or the API.

## What CI already proves

Do not spend the review re-proving these.

| job | proves |
|---|---|
| `verify` | `make verify`: `vue-tsc`, eslint (no static inline styles, no `v-html`) and vitest over `web/`; the web build into the embed directory; `gofmt -l`, `go vet`, golangci-lint v2 (`standard` set) and `go test -race` over `./cmd/... ./internal/...`, including the `/healthz` body and content type, that an unknown `/api/` path is a JSON 404, and that a SPA route returns `index.html` |

What it does not prove: that a test asserts the property the ticket asked for,
or any of the properties below.

## Always check

### 1. Provenance (invariant 1)

Each of these is **Important**:

- a fact or card written without its source ref, pinned full SHA (or snapshot
  hash), quoted excerpt, `citations[]` and `claims[]`;
- a `claims[]` entry with no `verified|inferred` tag, or one tagged `verified`
  whose quote is not found in the source at that SHA;
- a card with no quote or no citation that can reach `approved`, or any
  transition, query or UI action that approves a blocked card;
- a source ref pinned to a branch name, a short SHA or "HEAD" instead of the
  full SHA.

### 2. Who schedules and who grades (invariants 2 and 3)

Each is **Important**:

- model output written to a due date, interval, stability, difficulty or a stored
  grade; the model suggests a rating and the user's pick is what is stored;
- a review row recorded without a user action;
- a checker that can resolve to the same provider and model as the writer of the
  card, including through a default or a fallback.

### 3. Routing and redaction (invariants 4 and 5)

Each is **Important**:

- a fallback, retry or "next provider" path that can send a `private` source to a
  provider the estate does not mark inside its boundary (a queued job is correct);
- a call to a provider, or a prompt built for one, that does not pass through the
  redaction pass; a new provider type that constructs its own request path;
- a redaction rule that is bypassed by a flag, an env var or a test-only seam in
  production code;
- a prompt, excerpt or provider response written to a log line.

### 4. Sources (invariant 6)

Each is **Important**:

- a read of a source file through the filesystem path of a working tree instead
  of git plumbing (`cat-file`, `ls-tree`, `show`) at a pinned SHA;
- a write path to a source: a `git` command that can modify a repo, a push, a
  checkout, or a credential that is not read-only;
- a token or URL with credentials echoed into a log or an error.

### 5. Estates (invariant 7)

One estate per process and per store. A query, join, cache or file path that
reads or writes a second estate's data, a sync or merge between estates, or a
store path derived from anything but the loaded estate, is **Important**.

### 6. Users and identity (invariants 10 and 11)

Each is **Important**:

- a query on `schedules`, `reviews`, `learns` or `threads` that is not scoped to
  the requesting user's id, or a write that takes the id from anywhere but
  `userFrom(ctx)` (a body field, a query parameter);
- a thread reachable by id from another user (it must be a 404, not a 403);
- an owner-only action (Triage and its item actions, propose, flag, sync,
  cards from a thread) registered without `ownerOnly`, or missing from the
  route table in `TestNonOwnerIsRefusedOwnerRoutes`;
- an assertion that fails verification and is then served as the local owner,
  or a service-token principal admitted as a learner;
- JWT verification written or copied here instead of imported from
  `construct-server/pkg/cfaccess`;
- the `codedrip_devauth` tag passed by a Make target, CI job or release, or
  that verifier compiled into a normal build.

A request with no assertion being the local owner is the design, not a hole.
Do not report it.

### 7. Version reporting (PRINCIPLES §4)

`GET /healthz` keeps `{"status","version","sha"}` on every path, `Content-Type:
application/json`, unauthenticated, and registered ahead of the SPA fallback. The
version is bare semver or `dev`; the sha is 40 hex characters or `null`. A version
inferred from `go.mod`, `package.json`, `git describe` or a VCS stamp, or a
Makefile that derives `VERSION` or `COMMIT` by default, is **Important**. The
fallback to `dev` lives in code (`buildVersion()`), not in an `-X` default.

### 8. API surface

- Every path under `/api/` answers JSON, a 404 included; none falls through to
  the SPA. A new route is registered above the `/api/` catch-all.
- Errors use `{"error":{"code","message"}}` through `writeError`.
- Unsafe methods are not exposed without a decision in the ticket about who may
  call them: every user, or the owner only (section 6). A route that returns
  one user's progress to another, or the owner's config (`config_yaml` names
  the owners) to a non-owner, is **Important**.

### 9. Store

- Migrations in `internal/store/migrations/` are never edited once merged to
  `main`; a change is a new file. Editing a released migration is **Important**.
- SQLite stays the pure-Go driver with `CGO_ENABLED=0`. A cgo dependency is
  **Important**.

### 10. No sample data (invariant 9)

Seed data, a hard-coded card, a lorem-ipsum lesson or a stub response in code that
ships in the binary or the UI is **Important**. Test fixtures live in `_test.go`
files and `testdata/`.

### 11. Frontend (diffs that touch `.vue` or `.css`)

The UI is built from the Claude Design artifact (`CLAUDE.md`, Conventions). The PR
names the design and the screens checked and lists deliberate departures; a UI PR
that does not is a **Nit**, and one that visibly invents UI the design lacks is
**Important**. Firefox is the primary browser, floor 160. Each of these is
**Important** unless noted:

- motion (a transition, animation or smooth scroll) not gated on
  `prefers-reduced-motion`;
- a modal that is not a `<dialog>` opened with `showModal()` (a non-modal
  `popover` for a menu or picker is fine);
- an Enter handler that does not guard `e.isComposing`;
- `outline: none` without a `:focus-visible` ring beside it;
- a CSS feature Firefox 160 lacks (check MDN) that is not behind `@supports` with
  a working fallback, anchor positioning being the usual one;
- a `::-webkit-` rule without its standard property (`scrollbar-width` and
  `scrollbar-color` for scrollbars);
- a Google Fonts or other third-party font or script link (fonts are self-hosted);
- a colour that is not a token from `web/src/styles/tokens.css`.

## Severity

- **🔴 Important**: breaks an invariant, leaks private source text, or does not do
  what the ticket asked.
- **🟡 Nit**: conventions, clarity, a comment that will mislead. Never blocking.
- **🟣 Pre-existing**: real, not introduced here. At most two per review.

Cap nits at five; beyond that say "plus N similar" in the summary.

## Verification bar

Report a finding only when you can point at the line that causes it and name the
concrete failure: the input, state or sequence that produces the wrong outcome.
Where a probe is cheap, run it. Never run one against a real estate file, the
owner's real repositories or a real provider.

## Summary shape

Open with a one-line tally, `2 important, 1 nit`, or **No blocking issues**.
Then findings, most severe first, each with the file, the concrete failure and
the fix. Close with what you checked and could not fault. If the diff is clean,
say so in one line and stop.

## Reviewing a plan

For Switchyard's adversarial plan pass (PRINCIPLES §5). DRIP is not on the
pass's project list yet; this section is what it owes when it joins.

### What you verify against this tree

1. Cited paths, symbols and line numbers exist on `main`.
2. Ruling premises hold against the code, the migrations, `docs/architecture.md`
   and `docs/api.md`.
3. The invariants in `CLAUDE.md` are blocking checks. A plan that breaks one on
   its recommended path is a blocking finding; name the invariant. The ones a plan
   most often breaks: a card path with no quote or citation (1), a model that
   writes a date or a grade (2), a checker that can equal the writer (3), a
   fallback that can send a private source out of the boundary (4), a provider
   call that skips redaction (5).
4. Numbers copied from another service carry that service's constraints: a port,
   a timeout or a model's context size is that service's or that model's, and a
   plan that reuses one says why it holds here. Port 4022 and the `modernc.org/sqlite`
   single-writer limit are this repo's.
5. Every criterion has a `method` and can be discharged by this ticket, or names
   the ticket that does.
6. A section of `docs/architecture.md` marked as decided in another ticket is not
   assumed by a plan for a different ticket.
7. A claim about a neighbouring repository, a provider's behaviour (Ollama,
   `claude -p`) or the Claude Design artifact is *unverified*, never *false*,
   unless the check was performed.

### Your standing

Advisory on a passing check. Blocking only for a hole a person would bounce: a
false premise on the recommended path, a criterion nobody can run, an either/or
argued in prose with no ruling, or a broken invariant. Scrutiny goes to a
ruling's recommended option; a non-recommended option gets an honesty check
only. You never pick a ruling, never supersede, and never approve a plan
carrying a human-only ruling.

### Ready for a human

All of:

- no blocking finding on the recommended path;
- every either/or has a ruling, and each ruling's recommendation does not
  contradict its own option text;
- every criterion is runnable and belongs to this ticket or names the one it
  does;
- every cited path and symbol exists, and claims about neighbouring repositories,
  providers or the design artifact are marked unverified.

Reaching it means a person is owed the rulings, not that the plan is approved.
