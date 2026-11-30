# Architecture

CodeDrip is one Go binary. `codedrip serve` reads an estate profile, keeps a
SQLite store beside it, reads the estate's sources at pinned revisions, asks
models to propose facts and cards about what it read, refuses anything that
cannot quote and cite its source, and schedules the approved cards with FSRS.
The Vue UI is embedded in the binary.

## Why it is shaped this way

The owner increasingly directs code that a model writes, and depends on
platforms they never built a model of. A feed that explains those things is only
useful if it cannot invent. A wrong lesson about a domain the reader cannot
grade leaves them confidently wrong, which is worse than not knowing. So the
design starts from grounding and treats the model as a proposer whose output is
checked against fetched text.

## Packages

| Package | Owns |
|---|---|
| `cmd/codedrip` | Subcommands, wiring, version stamping. |
| `internal/domain` | The shared types. Store rows and API JSON are the same structs. |
| `internal/estate` | `estate.yaml`: loading, validation, defaults. |
| `internal/store` | SQLite, embedded forward-only migrations, every query. |
| `internal/source` | The git adapter (read at a SHA with plumbing), sync, drift. |
| `internal/redact` | The redaction pass applied to every prompt. |
| `internal/provider` | The `Provider` interface, Ollama, Claude Code headless, routing. |
| `internal/queue` | The persisted job queue and its worker. |
| `internal/generate` | Curriculum pick, writer prompts, grounding checks, the checker step. |
| `internal/review` | FSRS scheduling, the review queue, grade suggestion, stats. |
| `internal/chat` | Threads, retrieval over sources, answers with tagged claims. |
| `internal/api` | HTTP handlers for `docs/api.md`, and who a request is for (identity from Cloudflare Access, the owner-only guard). No business logic. |
| `internal/webui` | The embedded build of `web/`. |

Dependencies point one way: `api` calls the feature packages, the feature
packages call `store`, `provider`, `source` and `redact`, and everything shares
`domain`. `store` imports nothing but `domain`.

## The estate profile

One `estate.yaml` describes one estate. One process serves one estate from one
store. To have a home estate and a work estate, run the binary twice with two
files; nothing is shared and nothing syncs.

```yaml
estate: home
title: Home · Imperial Construct
store: ~/.codedrip/home.db
peers: []                       # other estates' URLs, for the switcher only

providers:
  gemma:       { kind: ollama, url: http://localhost:11434, model: "gemma4:31b", max_sensitivity: private }
  gemma-small: { kind: ollama, url: http://localhost:11434, model: "gemma4:e4b", max_sensitivity: private }
  claude:      { kind: claude-code, model: sonnet, max_sensitivity: internal, web: true, env: {} }

routing:
  writer:  [gemma]
  checker: [claude, gemma-small]
  grader:  [gemma-small, gemma]
  chat:    [claude, gemma]

sources:
  - id: argosy
    kind: git
    url: git@github.com:Einlanzerous/argosy.git   # or path: ~/projects/argosy
    pin: main
    service: Argosy
    sensitivity: internal
    include: ["**/*.go", "migrations/*.sql", ".github/workflows/*.yml", "docs/**/*.md"]
    exclude: ["**/*_test.go"]

redaction:
  deny_hosts: []

review:     { target_recall: 0.90, max_new_per_day: 8 }
generation: { daily_at: "06:00", facts_per_run: 10, cards_per_run: 6 }

access:                         # optional; see "Users" below
  team_domain: example.cloudflareaccess.com
  audience: 0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef
  owners: [owner@example.com]
```

Secrets never appear in this file. A provider's `env` holds non-secret switches
(`CLAUDE_CODE_USE_BEDROCK: "1"`, an AWS profile name); credentials come from the
process environment.

## Sources and pinning

A git source with a `url` is mirrored into a bare repository under the store's
directory and fetched on sync. A source with a `path` is read where it is and
never fetched or written. Either way a file is read with `git cat-file` at the
full SHA the pin resolved to, never from a working tree, so an excerpt always
belongs to a known revision.

Compose files, Actions workflows, migrations and repo docs are files in a
repository, so the git adapter covers them. Live platform state that is not in a
repository (Cloudflare Access, tunnels, DNS) needs a snapshot adapter with its
own read-only token; that is a later ticket.

Sync records each file's git blob SHA. Drift is then a comparison: an item whose
file has a different blob at the new SHA goes `stale`. Re-verifying a stale item
is deterministic. If its quote still occurs verbatim in the new file it is
re-pinned and returns to the deck; if not, it has to be regenerated.

## Providers and routing

Two provider kinds sit behind one interface: Ollama over HTTP, and Claude Code
headless (`claude -p`), which at work runs against Bedrock through its `env`.

Each provider has a `max_sensitivity`. A job carries the highest sensitivity of
the sources it quotes and may only go to a provider whose `max_sensitivity`
covers it. `routing` gives an ordered preference per role. Two rules have no
exceptions:

1. No fallback. If no allowed provider for a role is up, the job waits in the
   queue. It is never sent to a provider that is not allowed to see it.
2. The checker differs from the writer. The check job skips the provider label
   that wrote the item, and waits if that leaves nothing.

Every prompt passes `redact` before it reaches a provider: env-style values,
tokens and keys by pattern, email addresses, and hostnames on the estate's deny
list. The provider interface takes a redacted prompt type that only `redact` can
construct, so skipping the pass does not compile.

## Generation and grounding

1. **Pick.** The curriculum weights files by AI-authored churn, by change in the
   last seven days, and by how few items already cover them. A free-text topic
   instead retrieves matching files with `git grep` at the pinned SHA.
2. **Write.** The writer gets a numbered excerpt and returns facts and cards as
   JSON. Each must name the first and last line (as numbered in the excerpt) it rests on, list its claims, and cite. It never copies text.
3. **Check, deterministically.** The named line range is inside the window the
   writer was shown, ordered, at most 25 lines and not trivial; code cuts the
   quote from the file at the SHA. Each citation resolves (an estate file at a SHA, or a URL that answers).
   Nothing in the item trips the redaction patterns. It is not a near-duplicate
   of an existing item. The answer is one idea, within a length bound.
4. **Check, with a second model.** A different model tags each claim `verified`
   (the excerpt or a resolved citation supports it) or `inferred`, with a
   one-line reason.

A failed check in step 3 makes the item `blocked`. A blocked item can be
regenerated or rejected and cannot be approved; the API refuses, not just the
UI. Inferred claims do not block. They are shown as inferred wherever the item
is shown.

### How the pipeline runs

Every model call is a queue job; no HTTP handler calls a provider. A
`generate` job picks the excerpt, calls the writer and runs the deterministic
checks. A draft that fails one is stored at once as `blocked` with an empty
`checked_by` (it was never model-checked, and its claims stay `inferred`). Each
other draft gets its own `check` job, and the item is created only when that
job lands it, with `written_by` and `checked_by` set and different. With no
checker other than the writer available, the check job waits and no item
exists.

- **Pick.** A curriculum file scores `(ai_commits/commits + 0.2) x recency x
  1/(1 + items already grounded in it)`, recency 3x inside seven days and
  1.5x inside thirty. Files under ten lines are skipped, as are files an open
  generate job already writes from. Picks go round-robin across sources, best
  file first, so every service gets coverage. A topic is split into search
  terms, grepped at each source's pinned SHA, and files are ranked by the
  distinct terms they hold (rarer terms weigh more). A file must hold two terms
  to count. No match fails the job; nothing is written from memory.
- **Excerpt.** The file is read at the synced SHA and redacted first. The
  redacted text is what the writer sees, what the quote is matched against and
  what is stored, so a secret cannot reach a prompt or the store. Files over
  180 lines are windowed to 150: around the densest topic hits, around the
  lines a learned fact or a regenerated item used, or for the curriculum the
  window existing items cover least, favouring comment-dense regions. The
  writer is shown the prompts of earlier items from the same file.
- **Quote by line range.** The writer returns `quote_start_line` and
  `quote_end_line`, not text, because a model asked to copy lines slips (an
  elision, a dropped word, a comment and its code reordered) and the block for
  that wasted good items. Code cuts the quote from the redacted file at the
  SHA, so it is verbatim by construction. `quote_match` fails a range outside
  the shown window, inverted, over 25 lines, or whose text is blank or bare
  punctuation. Its detail reads "lines 27-30 of path at sha". `excerpt.text` is
  the quote with five lines either side. Because the quote is always real, the
  second-model check carries the weight of "do these lines support the claims";
  an item whose every claim is inferred lands `proposed` with a `claims` warning
  saying none is supported by the quoted lines.
- **Quote matching (fallback)** runs only when no range is given but a quote is
  (an edit, or a model that ignores the range). It compares with whitespace runs
  collapsed, a comment marker (`//`, `#`, `--`, `*`, `;`) that opens a line
  dropped and markdown `**`/`__` dropped, on both sides. A changed, reordered or
  invented word still fails. The stored quote is the file's own text for the
  span. A draft with neither fails the check.
- **Citations.** The item's own file is always citation 0. An estate citation
  must exist at the SHA in the same source. A web citation must be https, and
  every address its host resolves to must be public (not loopback, private,
  link-local, CGNAT or a ULA), checked before the request and again at dial
  time; it must answer 2xx. A refused, non-https, non-2xx or unknown-host URL
  fails the check. A timeout only warns, and that citation supports nothing.
  The visible text of each resolved citation (capped, cut to the parts that
  share words with the item) goes to the checker, delimited as untrusted.
- **Duplicates** are the cosine similarity of word and word-pair counts against
  proposed, approved, stale and flagged items of the same service and type, and
  against the other drafts of the same run; 0.8 or more fails. Blocked items are
  not compared against, so a blocked duplicate cannot block its original.
- **Length.** A card answer warns over 60 words and fails over 90; a prompt
  warns over 40 and fails over 60; a fact's "why it matters" uses the card
  answer bounds.
- **The checker** sees the stored excerpt, not the writer's whole window, so a
  claim it verifies is visible to the reader in the grounding pane. Code then
  enforces what the checker may not decide: a claim the writer rested on a
  citation that did not resolve is `inferred` whatever the checker says; a
  claim with no basis is `verified` only when the checker points at the
  excerpt; a claim the checker skipped is `inferred`.

### When an item lands

A **card** always lands `proposed` and waits for the owner in Triage. A
**fact** lands `approved`, straight into the Today deck, only when every check
passed (no warning) and no claim is inferred; that is what its VERIFIED badge
means. Any other fact lands `proposed`. Approval sets `approved_at` and creates
no schedule: a card with no schedule row is a new card, and the review package
schedules it at its first rating.

Editing re-runs the quote, secrets, duplicate and length checks (citations
cannot be edited, so their row is kept). An edit that fails blocks the item. A
blocked item an edit fixes was never model-checked, so it stays blocked and
goes to a check job, which moves it to `proposed`. Regenerating writes the item
again from its file at the current SHA and rejects the old one when the new one
lands. "Learn this" sends an approved fact through the same pipeline as a card
grounded in the fact's lines.

Re-verifying a stale item compares its quote against the file redacted the same
way generation reads it; the syncer is given the redactor's transform.

### The schedule

`serve` syncs the sources at startup and hourly (drift runs inside sync) and
runs the daily generation at `generation.daily_at` local time: enough
curriculum jobs, two facts and two cards each, to aim at `facts_per_run` and
`cards_per_run`. A run is skipped while an earlier run's generate jobs are
still open. A run missed while the process was down is not caught up.

## Users

One estate, one deck, several learners. Sources, facts, cards and their
grounding are shared and readable by everyone signed in. Progress is per user:
`schedules` (keyed `(user_id, card_id)`), `reviews.user_id`, `threads.user_id`
and `learns(user_id, fact_id)`. Every derived number (queue, today, stats,
concepts, recall) is computed from one user's rows.

`internal/api/identity.go` resolves every `/api/` request to a
`User{id, email, owner, via}` before any handler runs:

- **No `Cf-Access-Jwt-Assertion` header: the local owner**, id `local`. This
  holds with or without an `access:` section. It is how the LAN port and a work
  laptop's container serve the owner with no login, and it is deliberate.
- **An assertion, with `access:` configured**: verified by
  `construct-server/pkg/cfaccess` (the estate's one verifier, imported) against
  the configured audience, in principal mode. Invalid, expired or wrong
  audience is `401`; never a fall back to local. A service token is `403`. A
  person's email, trimmed and lowercased (ASCII only), is the user id; an email
  in `owners` is the local owner instead (id `local`), so the owner's phone
  through Cloudflare and their LAN browser share one history.
- **An assertion with no `access:` section** is ignored, with one warning.

`serve` starts the verifier's key refresh. `/healthz` and the SPA shell are
outside the middleware.

The owner alone triages, approves, rejects, edits, regenerates, re-verifies,
flags, proposes, syncs sources and turns a thread into cards; the handlers are
wrapped in `ownerOnly`, which answers `403 forbidden` to anyone else. A
non-owner's `GET /estate` omits the config file and its path (the file names the
owners), and their `GET /today` shows zero Triage counts. Anyone may "Learn
this": it records their `learns` row, and only the first learner of a fact
starts the card proposal, which goes to the owner's Triage like any other. Work
a non-owner starts (chat, grade suggestions, learn proposals) runs on the
owner's models under the same routing and redaction rules.

`0002_users` moved every existing row to `local` and made a `learns` row for
each fact that already had a card that was not rejected.

## Review

Approved cards get an FSRS schedule from go-fsrs, one per user who has rated
them. A user's review queue is their due cards plus new cards up to the daily
limit (counted per user), with stale and flagged cards held out. Among new
cards, those whose fact the user asked to learn come first, then the rest
oldest-approved first. If the user types an answer, a model may suggest a rating with one
sentence of reasoning. The rating that is recorded and scheduled is the one the
user picks.

## Running

At home it runs as a systemd user unit on the host, on port 4022. It is a host
process and not a container because `claude -p` and the SSH access the mirrors
need exist only on the host. See `docs/running.md`.

## What is not built yet

- Snapshot adapters for live platform config (Cloudflare first).
- Transcript gap mining from Amber, which fills `stats.gaps`.
- Wiki write-back through pull requests.
- The Wails desktop wrapper and the work estate profile.
- The Android client.
- A read-only tool surface for Eidolon.
- Topic sources for companies and concepts from Sextant.
