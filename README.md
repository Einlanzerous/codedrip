# CodeDrip

A daily micro-learning feed over your own code and platform config. CodeDrip
reads sources you point it at (at a pinned commit), has a model propose small
cards that quote and cite what they teach, and schedules review with FSRS. It
is one Go binary: an HTTP API with the Vue web UI embedded. Each estate profile
has its own SQLite file, and one process serves one estate.

It runs as a host process on port 4022, not in a container. Model providers are
Ollama (HTTP) and Claude Code headless (`claude -p`).

## Quick start

Needs Go 1.26 and Bun 1.4.

```sh
make build
./bin/codedrip serve --estate ~/.codedrip/estate.yaml
```

`--estate` defaults to `$CODEDRIP_ESTATE`, then `~/.codedrip/estate.yaml`;
`--addr` defaults to `:4022`. For now the server starts without an estate file
and logs a warning. Then:

```sh
curl -s localhost:4022/healthz
```

`make help` lists the other targets. `make verify` is the full gate CI runs.
For UI work, run `make run` in one shell and `make web-dev` in another (Vite on
:5173, proxying `/api` and `/healthz` to :4022).

## More

- `CLAUDE.md`: layout, conventions and the invariants.
- `REVIEW.md`: what a review checks.
- `docs/architecture.md` and `docs/api.md`: the design and the HTTP API.
