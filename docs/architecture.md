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
| `internal/api` | HTTP handlers for `docs/api.md`. No business logic. |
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
   JSON. Each must name the lines it quotes, list its claims, and cite.
3. **Check, deterministically.** The quote occurs verbatim in the file at the
   SHA. Each citation resolves (an estate file at a SHA, or a URL that answers).
   Nothing in the item trips the redaction patterns. It is not a near-duplicate
   of an existing item. The answer is one idea, within a length bound.
4. **Check, with a second model.** A different model tags each claim `verified`
   (the excerpt or a resolved citation supports it) or `inferred`, with a
   one-line reason.

A failed check in step 3 makes the item `blocked`. A blocked item can be
regenerated or rejected and cannot be approved; the API refuses, not just the
UI. Inferred claims do not block. They are shown as inferred wherever the item
is shown.

## Review

Approved cards get an FSRS schedule from go-fsrs. The review queue is the due
cards plus new cards up to the daily limit, with stale and flagged cards held
out. If the user types an answer, a model may suggest a rating with one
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
