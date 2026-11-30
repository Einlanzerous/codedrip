# Running CodeDrip

CodeDrip is a host process. At home it runs as a systemd user unit on
`imperial-construct`, port 4022, for the estate described by
`~/.codedrip/estate.yaml`.

## Why a host process

Two things it needs exist only in the owner's login on the host: the Claude Code
CLI with its credentials, and SSH access to the git remotes it mirrors. A
container would need both mounted in, which the estate avoids (see the amber
note in construct-server's compose file about never mounting `~/.claude`).
drydock-daemon and signet run on the host for the same kind of reason.

## Install or upgrade

```
make install
```

That builds the binary, copies it to `~/.local/bin/codedrip`, installs
`host/codedrip.service` into `~/.config/systemd/user/`, and enables and
restarts the unit. The unit keeps running without a login session because
lingering is enabled for the user (`loginctl show-user $USER -p Linger`).

Until the release pipeline exists (DRIP-16) this is a local build, so
`/healthz` reports `version: "dev"` and `sha: null`, which is what PRINCIPLES §4
requires of a build that is not a release.

## Where things live

| What | Where |
|---|---|
| Estate profile | `~/.codedrip/estate.yaml` (no secrets) |
| Store | `~/.codedrip/home.db` (SQLite, WAL) |
| Git mirrors | `~/.codedrip/mirrors/<source>.git` (bare, safe to delete; the next sync re-clones) |
| Logs | `journalctl --user -u codedrip` (JSON lines) |

## Day to day

```
systemctl --user status codedrip
journalctl --user -u codedrip -f
curl -s localhost:4022/healthz
codedrip sources sync          # one sync and drift pass, prints a table
codedrip providers check       # which model would get which work right now
codedrip generate --wait       # one generation run in the foreground
```

The server syncs sources at start and hourly, and runs the daily generation at
`generation.daily_at`. Editing `estate.yaml` needs a restart:
`systemctl --user restart codedrip`.

## Backing up the store

The store is the only state worth keeping: the review history cannot be
regenerated. Copy it with SQLite's online backup so the copy is consistent
while the server runs:

```
sqlite3 ~/.codedrip/home.db ".backup '/path/to/backup/home-$(date +%F).db'"
```

It is not yet part of the estate's scheduled backup (DRIP-16).

## Reaching it

- LAN and tailnet: `http://imperial-construct:4022`.
- Public hostname behind Cloudflare Access: `codedrip.zerogravity.industries`
  (DRIP-9), whose policy admits a group of people.

## Who is asking

The cards are shared; each person's progress (schedules, reviews, "Learn
this" adds, chat threads) is their own. Who a request is for comes from the
Cloudflare Access assertion when there is one:

| Request | Is |
|---|---|
| No `Cf-Access-Jwt-Assertion` header | the local owner, id `local`, with or without an `access:` section |
| Valid assertion for an email in `access.owners` | the local owner: same id `local`, same history as the LAN path |
| Valid assertion for any other email | that person, id = the email, not an owner |
| Invalid, expired or other-audience assertion | `401 unauthorized`, never the local owner |
| Valid assertion for a service token | `403 forbidden` |
| Any assertion, no `access:` section | ignored: the local owner (one warning in the log) |

Turn it on with an `access:` section in `estate.yaml`:

```yaml
access:
  team_domain: example.cloudflareaccess.com   # the Zero Trust team domain
  audience: 0123abcd...                       # the Access application's AUD tag
  owners: [owner@example.com]                 # these emails are the owner through Access
```

`team_domain` and `audience` are required when the section is present. Keys
come from the team's certs endpoint and are refreshed hourly; the assertion is
verified with `construct-server/pkg/cfaccess`.

**What the LAN port means now.** It still has no login, and a request with no
assertion is the owner: that is how the same binary serves the LAN, and how it
runs at work in docker or podman with nothing in front of it. So anyone who can
reach port 4022 directly is the owner. That is acceptable here only because the
port is not forwarded from the WAN and the public hostname goes through
Cloudflare. If the port is ever exposed some other way, it needs its own guard;
it does not get one from this.

Only the owner sees Triage, proposes, flags, syncs sources or turns a chat into
cards; everyone else gets `403` there, and `GET /estate` leaves out the
config file, which names the owners. Chat, grade suggestions and learn
proposals by anyone run on the owner's models.
