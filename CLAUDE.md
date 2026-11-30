# CLAUDE.md — CodeDrip

A daily micro-learning and spaced-repetition feed over the owner's own code and
platform config. One Go binary, `codedrip serve`, is the HTTP API with a Vue 3
web UI embedded in it. It reads sources (repos, compose files, configs) at a
pinned SHA, asks a model to propose small cards that quote and cite what they
teach, and schedules review with FSRS. Each estate profile (an `estate.yaml`)
has its own SQLite file; one process serves one estate.

Tracked in Switchyard under **DRIP**. The design lives in `docs/architecture.md`
and the API in `docs/api.md`: read them before changing the domain, the store,
routing or the API.

## Layout

Go service under `cmd/` and `internal/` (`ls internal` is the tour); Vue app in
`web/`, built into `internal/webui/dist` and embedded; SQL migrations in
`internal/store/migrations/`, embedded, applied in name order at boot and never
edited once released (a change is a new file).

- `cmd/codedrip/main.go`: subcommand dispatch (stdlib `flag`, no cobra) through
  the `commands` map. New subcommands (`sources`, `providers`, `generate`)
  register there. `version` and `commit` are stamped by ldflags and read only
  through `buildVersion()` and `buildCommit()`.
- `internal/api/`: the router. `/healthz` and the `/api/` JSON 404 catch-all are
  registered ahead of the SPA fallback. Register every `/api/` route above the
  catch-all. Every `/api/` route runs behind `identify` (the request's `User`
  is `userFrom(ctx)`); wrap an owner-only route in `a.ownerOnly(...)` and add
  it to the table in `TestNonOwnerIsRefusedOwnerRoutes`.
- `cmd/codedrip/devauth.go` is a TEST-ONLY verifier that trusts the header,
  compiled only with `-tags codedrip_devauth`. Nothing in the Makefile, CI or
  release passes that tag; keep it that way.
- `internal/webui/`: `//go:embed all:dist`. `dist/` is built output; only
  `.gitkeep` is tracked, so `go:embed` compiles before the first web build.
- `internal/estate/`: reads `estate.yaml`.
- `internal/store/`: SQLite through `modernc.org/sqlite`.
- `internal/domain/`: the domain types.
- `web/`: Vue 3, Vite, TypeScript, vue-router, vitest. Views in `web/src/views/`
  are placeholders until built from the design.

## Conventions

- Go 1.26, stdlib `net/http` ServeMux with method patterns, `slog` (JSON to
  stderr), SQLite through `modernc.org/sqlite` (pure Go, `CGO_ENABLED=0`).
- Bun 1.4.4, pinned in CI, `bun.lock` frozen. Vue 3 Composition API with
  TypeScript.
- Browser target: Firefox is the primary browser, floor Firefox 160. `firefox160`
  is in `build.target` in `web/vite.config.ts`. Anything newer is progressive
  enhancement behind `@supports` or feature detection.
- Go tooling is scoped to `./cmd/... ./internal/...` so it never walks
  `web/node_modules`. Make targets are in the `Makefile`.
- Commits follow PRINCIPLES §3 with the key in the subject:
  `feat(api): serve the today feed (DRIP-12)`. Branches are `{type}/{slug}-{key}`.
- Frontend work opens the design first: the Claude Design artifact
  `https://claude.ai/artifact/NJj6YDqiCP5FMNk3wdqdhb`, read through the
  claude-artifacts `list_files` and `read_file` tools (`project/canvas.json`,
  then `project/*.dc.html`). If it cannot be opened, stop the UI work and say
  so. The PR names the design and screens checked and lists departures.
- Port 4022. CodeDrip runs as a host process (a systemd user unit), not a
  container.
- `make verify` is green before handover; CI runs the same gate.

### Deliberate deviations from PRINCIPLES §2

- **SQLite instead of the shared Postgres.** The same binary has to run on a
  work laptop with no infrastructure. Estates never sync and there is a single
  writer, so a shared server buys nothing.
- **A host process instead of a container.** `claude -p` and the local repo
  checkouts exist only on the host. Precedent: drydock-daemon and signet.

## Invariants — don't break these

1. **Every fact and card stores its source ref, the pinned full SHA (or snapshot
   hash), a quoted excerpt, `citations[]` and `claims[]` tagged
   `verified|inferred`. A card that cannot quote and cite its source is blocked
   and is never approvable.** An invented lesson about a domain the owner cannot
   grade is worse than no lesson.
2. **The model never schedules and never records a grade.** FSRS schedules; the
   model proposes cards and suggests a rating; the user's pick is what is stored.
   Otherwise the review history stops being the owner's own signal.
3. **The checker of a card is never the model that wrote it.** A model grading
   its own output agrees with itself.
4. **Routing never falls back.** A `private` source is sent only to a provider
   the estate marks inside its boundary; if none is up, the job queues. A silent
   fallback is a leak.
5. **Every prompt passes the redaction pass before it leaves the process.** There
   is no code path to a provider that skips it, so a new provider cannot forget.
6. **Sources are read at a pinned SHA with git plumbing, never from the working
   tree, and with read-only credentials only.** The working tree holds
   uncommitted edits and secrets that no citation can point at.
7. **One estate per process and per store; nothing syncs between estates.** A
   work estate and a home estate must not be able to see each other's data.
8. **`/healthz` reports per PRINCIPLES §4:** bare semver or `dev`, a 40-char sha
   or `null`, never guessed. The delivery ledger compares by equality.
9. **No sample or stub data in the shipped UI.** A placeholder card looks like a
   lesson and is not one.
10. **Progress is per user; content is shared.** Schedules, reviews, learns and
    threads carry a `user_id` and every read of them is scoped to the asking
    user; sources, facts, cards and grounding are one shared deck. Triage,
    proposing, flagging and source sync are the owner's, enforced in the handler
    with `ownerOnly`. Otherwise one learner's ratings move another's schedule.
11. **No Access assertion means the local owner, by design; an invalid one is
    refused, never downgraded.** The same binary serves the LAN port and runs at
    work in a container with no login in front of it, and there it is the
    owner's deck (`internal/api/identity.go`). Do not "fix" that into a
    refusal. A `Cf-Access-Jwt-Assertion` that fails `pkg/cfaccess` is a 401 and
    a service token a 403; falling back to local would let any bad token in as
    the owner. Verification is `pkg/cfaccess` only, never a second verifier.

## Testing

- `go test -race ./...` through `make test`, with `httptest`, `fstest.MapFS` for
  the web build and synthetic inputs. Tests never touch a real estate file,
  a real repo of the owner's, or a real provider.
- `make web-check` runs `vue-tsc`, eslint (no static inline styles, no `v-html`)
  and vitest.
- `make verify` is the full gate: web check, web build, gofmt, vet,
  golangci-lint, tests.
