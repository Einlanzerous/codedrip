# HTTP API

The contract between `codedrip serve` and its clients (the embedded Vue UI, and
later Wails, Flutter and Eidolon). JSON in, JSON out, under `/api/v1`. The
object shapes are the structs in `internal/domain/types.go`; this file names
them and does not repeat their fields.

One process serves one estate. There is no estate parameter anywhere.

## Who is asking

Every `/api/` request is for one user, resolved from the
`Cf-Access-Jwt-Assertion` header (rules in `docs/architecture.md`, Users). No
header is the local owner. Content (sources, facts, cards, grounding) is
shared; progress (schedules, reviews, learned facts, threads) is the asking
user's, and every route below that reads or writes progress sees only theirs.
Routes marked **owner only** answer `403 forbidden` to anyone else.

`GET /api/v1/me`

```json
{"id": "local", "email": "", "owner": true, "via": "local"}
```

`id` is `local` for the owner (on the local path or through Access with an
owner email) and the email for anyone else. `via` is `local` or `access`.

## Conventions

- Timestamps are RFC 3339 UTC.
- An error is `{"error": {"code": "snake_case", "message": "..."}}` with a 4xx
  or 5xx status. Codes used: `not_found`, `bad_request`, `conflict`,
  `blocked` (the action is refused because the item failed grounding),
  `no_provider` (no allowed model is up; the work was queued, not dropped),
  `unauthorized` (401: the Access assertion is invalid, expired or for another
  application; reload to sign in again), `forbidden` (403: an owner-only route,
  or a service token), `unavailable` (503: Access keys could not be fetched, so
  no assertion can be checked yet).
- Lists are wrapped: `{"items": [...], "total": n}`. `limit` (default 50, max
  200) and `offset` page them.
- A `Job`'s `payload` and `result` are JSON values, not strings.
- Model work is asynchronous. An endpoint that starts model work returns `202`
  with `{"job": Job}`. Poll `GET /api/v1/jobs/{id}` until `state` is `done` or
  `failed`. A job in `waiting` has no allowed provider up and will run when one
  returns.
- A "provider label" is `"<provider id>/<model>"`, for example
  `"gemma/gemma4:31b"`.

## Health

`GET /healthz` (no prefix, no auth)

```json
{"status": "ok", "version": "dev", "sha": null}
```

`version` is bare semver or `dev`; `sha` is 40 hex or `null`. On a failing
store the status is 503 with the same keys and `"status": "degraded"`.

## Estate

`GET /api/v1/estate`

```json
{
  "id": "home",
  "title": "Home · Imperial Construct",
  "meta": "9 services · Ollama + Claude Code",
  "peers": [{"id": "work", "title": "Work · ...", "meta": "...", "url": "http://..."}],
  "store": "~/.codedrip/home.db",
  "config_path": "~/.codedrip/estate.yaml",
  "config_yaml": "estate: home\n...",
  "sources": [Source],
  "providers": [
    {"id": "gemma", "kind": "ollama", "model": "gemma4:31b", "label": "gemma/gemma4:31b",
     "max_sensitivity": "private", "web": false, "up": true, "detail": "localhost:11434"}
  ],
  "routing": {
    "writer": ["gemma"], "checker": ["claude", "gemma-small"],
    "grader": ["gemma-small"], "chat": ["claude", "gemma"],
    "rules": ["private sources stay on ...", "..."]
  },
  "review": {"target_recall": 0.9, "max_new_per_day": 8},
  "redaction": {"classes": ["env_value", "token", "email", "host"], "deny_hosts": 2}
}
```

`peers` are other estates the config lists, for the estate switcher. Picking one
navigates the browser to its `url`; nothing is shared. `config_yaml` is the file
as written, which holds no secrets by construction (secrets are referenced by
environment variable name). `rules` are the routing rules rendered as sentences.
For a user who is not the owner, `config_yaml` and `config_path` are left out:
the file names the owners.

`POST /api/v1/sources/sync` (**owner only**) starts a sync and drift pass now. `202` with
`{"started": true}`; the result shows up in `sources[].synced_at`.

## Today

`GET /api/v1/today`

```json
{
  "date": "2026-11-29",
  "fact_count": 214,
  "services": [{"name": "Argosy", "count": 38}],
  "due": {"total": 14, "review": 9, "new": 5, "stale": 3, "minutes": 11,
          "focus": ["Cloudflare edge", "release tooling"]},
  "triage": {"proposed": 5, "stale": 3, "flagged": 1},
  "recall_30d": 0.87,
  "recent": [{"service": "argosy", "at": "2026-11-26T10:00:00Z", "text": "..."}],
  "fading": [{"concept": "Cloudflare Access policies", "recall": 0.44, "services": ["Purser", "Argosy"]}]
}
```

`fact_count` and `services` count approved facts. `recall_30d` is `null` with no
reviews yet. `recent` is the newest events (at most 6). `fading` is the three
concepts with the lowest average retrievability, for the phone layout. `due`,
`recall_30d` and `fading` are the asking user's. `triage` is all zeros for a
user who is not the owner.

`GET /api/v1/facts?service=<name>&limit=&offset=`

Approved facts, as `{"items": [Item], "total": n}`, in a stable order that
rotates daily so the deck opens on a different fact each day. Each item also
carries `"learned": bool` (the asking user asked to learn it).

`POST /api/v1/facts/{id}/learn`

Records that the asking user wants to learn the fact; its card then leads
their new cards. The first time anyone asks, it also turns the fact into a
proposed card that goes through the owner's Triage: `202` with `{"job": Job}`.
When a card for the fact exists or is already being written, there is one card
for everyone and nothing to wait for: `200` with `{"job": null}`. `409
conflict` if this user already asked.

## Review

`GET /api/v1/review/queue`

```json
{"items": [ReviewCard], "total": 14}
```

The asking user's session: their due cards first (oldest due first), then new
cards up to `max_new_per_day`, counted per user. A new card is an approved card
this user has never rated, whoever else has; among them the ones whose fact
this user learned come first, then the rest oldest-approved first. Stale and
flagged cards are never in it.

`ReviewCard`:

```json
{
  "item": Item,
  "schedule": Schedule,
  "new": false,
  "intervals": {"again": "10 min", "hard": "4 days", "good": "16 days", "easy": "41 days"},
  "history": {"reviews": 6, "last_rating": "good", "last_interval_days": 9}
}
```

`intervals` is what each rating would schedule, computed by FSRS at request
time. `schedule` is `null` for a new card.

`POST /api/v1/review/{id}/suggest` with `{"answer": "what the user typed"}`

Asks a model to compare the typed answer with the card's. `202` with
`{"job": Job}`; the finished job's `result` is
`{"rating": "hard", "why": "one sentence"}`. This is a suggestion only.

`POST /api/v1/review/{id}/rate` with
`{"rating": "good", "answer": "...", "suggested": "hard"}`

Records the asking user's rating and reschedules their copy of the card; no
one else's schedule moves. `answer` and `suggested` are optional. Returns
`{"schedule": Schedule, "review": Review}`, both carrying `user_id`. `409` if
the card is not approved.

`POST /api/v1/items/{id}/flag` (**owner only**) with `{"reason": "..."}`

"Flag as wrong": the card leaves the deck and shows under Triage, Flagged.

## Triage

`GET /api/v1/triage?queue=proposed|stale|flagged&type=card|fact`

```json
{"counts": {"proposed": 5, "stale": 3, "flagged": 1}, "items": [Item], "total": 5}
```

`proposed` includes `blocked` items, which show their failing check. `type` is
optional; without it both facts and cards are listed.

Triage and every action in this section are **owner only**.

- `POST /api/v1/items/{id}/approve`: into the shared deck (a card, new to every
  user until they rate it) or the Today deck (a fact). `409` with code `blocked` if any check failed.
- `POST /api/v1/items/{id}/reject`
- `PATCH /api/v1/items/{id}` with any of `{"prompt", "answer", "concept",
  "domain", "kind"}`: edit. Editing re-runs the deterministic checks.
- `POST /api/v1/items/{id}/regenerate`: write it again from its source at the
  current SHA. `202` with `{"job": Job}`; the old item is rejected when the new
  one lands.
- `POST /api/v1/items/{id}/reverify`: for a stale item. If the quote still
  occurs verbatim in the file at the current SHA, the item is re-pinned and
  returns to `approved`; otherwise `409` with code `blocked` and a message
  saying the quoted text is gone, and the item stays stale.

All of these return the updated `Item` unless noted.

`GET /api/v1/items/{id}` returns one `Item` (any user).

## Proposing

`POST /api/v1/propose` (**owner only**) with one of:

```json
{"topic": "how do Cloudflare Access groups differ from policies"}
{"source_id": "argosy", "path": "internal/stream/router.go"}
{}
```

A free-text topic, a named file, or (empty body) the curriculum's own pick.
`202` with `{"jobs": [Job]}`. A topic is answered only from estate sources that
match it; if nothing matches, the job fails with a message saying so instead of
writing from the model's memory.

## Stats

`GET /api/v1/stats` and `GET /api/v1/concepts` are the asking user's: `due`,
`recall_30d`, the grid's retrievabilities and a concept's `recall` come from
their own schedules and reviews. The deck counts, drift and authorship are
shared.

```json
{
  "due": {"total": 14, "review": 9, "new": 5},
  "recall_30d": 0.87,
  "target_recall": 0.9,
  "concepts": 62,
  "services": 9,
  "stale": 3,
  "domains": ["Security", "Architecture", "Networking", "Data", "Release & ops"],
  "grid": [{"service": "Argosy", "cells": [0.61, 0.88, 0.79, 0.83, 0.47]}],
  "drift": [{"source_id": "construct-server", "path": "docker-compose.yml",
             "old_sha": "4e1c0aa...", "new_sha": "9b27d3f...", "cards": 2,
             "concepts": ["Traefik entrypoints"], "at": "..."}],
  "authorship": [{"source_id": "lyceum", "service": "Lyceum", "ai_commits": 68, "total_commits": 90}],
  "gaps": []
}
```

A grid cell is the average FSRS retrievability of the approved cards for that
service and domain that have been reviewed at least once, or `null` where there
are none to average: no approved cards (a gap), or only cards never reviewed
(those count as new in `due`). A cell mixing reviewed and new cards averages the
reviewed ones. Rows are the services with any approved card, sorted by name.
`concepts` and `services` count approved cards. `drift` lists the newest drift
event of each file in the last 30 days that still has stale cards, at most 10.
`authorship` is sorted by AI share, highest first. `gaps` is the transcript-mined
list; it is empty until the transcript source exists.

A concept's `recall` is `null` when none of its cards has been reviewed.

`GET /api/v1/concepts` returns
`{"items": [{"concept": "...", "service": "...", "domain": "...", "cards": 3, "recall": 0.71}], "total": n}`.

## Jobs

`GET /api/v1/jobs/{id}` returns `Job` (any user: it is how a learner polls a
grade suggestion or a learn proposal).
`GET /api/v1/jobs?state=queued|waiting|running|failed&limit=` (**owner only**)
lists them. It is the owner's because a grade job's payload is one user's typed
answer.

## Chat

A thread belongs to the user who started it (`Thread.user_id`). Another user's
thread id answers `404 not_found` on every route below, exactly as a missing
one does.

- `GET /api/v1/threads` lists the asking user's threads, newest first, as
  `{"items": [Thread], "total": n}`.
- `POST /api/v1/threads` with
  `{"mode": "revisit", "message": "...", "mentions": ["drydock", "construct-server/docs"], "web": false, "provider": "claude"}`
  creates a thread and its first exchange. `202` with
  `{"thread": Thread, "messages": [Message, Message]}`: the user's message and a
  `pending` assistant message. `mode` defaults to `explain`. The thread's title
  is the first message on one line, cut to 70 characters.
- `GET /api/v1/threads/{id}` returns `{"thread": Thread, "messages": [Message]}`.
  Poll it while any message is `pending`. A pending answer whose job is waiting
  for a provider stays pending; the UI's queued state is the generic one, so
  the message carries no job id.
- `POST /api/v1/threads/{id}/messages` with the same body (`mode` is ignored)
  adds an exchange. `202` with `{"messages": [user Message, pending assistant
  Message]}`. `409 conflict` while the thread's last answer is still pending.
  A follow-up that names no source keeps the scope of the thread's latest
  message that did (the `@source` tokens in the earlier bodies), so it does not
  silently widen to the whole estate.
- `POST /api/v1/threads/{id}/cards` (**owner only**) proposes cards from the thread's last
  finished answer: one named-file generation job for each estate file that
  answer verified a claim in (at most three). `202` with `{"jobs": [Job]}`.
  `409 conflict` when the answer has no verified claim from an estate file to
  ground a card in. The cards go through the same checks and Triage as any
  other; the writer picks its own window of the cited file.

A mention is a source id, optionally followed by a path prefix (`source` or
`source/path-prefix`). An unknown source is `bad_request`. A prefix that is
exactly a file reads that file even when no word of the question hits it. The
answer is written from excerpts retrieved from the mentioned sources (or, with
no mention, from a search across all sources the chosen provider may see). `web`
allows web research and is honoured only by a provider configured with
`web: true`.

**Routing.** The job's sensitivity is the highest among the sources actually
retrieved from, and its role is `chat`. A request is refused with `bad_request`,
and a message saying why, when it names a `provider` that is not in the estate's
`chat` routing list or may not see the mentioned sources, when it asks for `web`
of a provider without `web: true`, or when `web` is on and no chat provider with
`web: true` may see the mentioned sources. A named provider is used or the job
waits; it is never swapped for another. With a mention and no named provider the
sources are read and the first allowed provider that is up answers; if none is,
the job waits. With no mention and no named provider the provider is decided
first, for public content, and retrieval is limited to sources it may see, so a
private source never reaches a prompt for a provider that may not see it.

**The answer.** `Message.body` is plain prose (paragraphs and inline code).
Each claim is `verified` only when code found its quote in the excerpt it named
(same matcher as card generation; the message then gains an estate citation with
label `path @shortsha`) or, with web on, when its URL resolves through the
guarded fetcher (a web citation). Every other claim is `inferred` with a `note`
saying why. `Message.sources` lists every excerpt the model was given, redacted,
with `quote` set on those that verified a claim. When no estate source matches
and web is off, the answer is a plain statement of that, with no claims and no
provider, and no model is called. A job that fails after its retries marks the
message `failed` with a readable `error`.
