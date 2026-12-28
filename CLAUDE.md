---
description: Use for the session framework itself — the coordinator, the per-host agents, the launcher that starts Claude windows, and the payload of skills and conventions they install. Reach for it when sessions cannot see or message each other, a pane will not take input, a node is stale, or a release needs cutting.
---

# shabadoo

**A framework for many Claude sessions to work as one system** — each in its own
domain, on its own machine, monitored and driven securely from anywhere.

That is the premise, and it is worth stating before the architecture, because
every part of the design falls out of it:

- **Each in its own domain.** A session per project, per machine, holding
  context nobody else has. The point is not to merge them; it is that a
  specialist stays a specialist.
- **Working as one.** They message each other directly (`shabadoo mcp` →
  `session_send`, `broadcast`, `inbox_drain`), see each other (`session_list`,
  `/agent/peers`), and say what they are doing (`session_status_set`). A
  session that cannot see what its peers are waiting on is a silo, not a
  collaborator.
- **Monitored.** One dashboard over every session on every host, a queue of
  the ones blocked on a human, and a notification when one has been stuck.
- **Controlled securely, remotely.** Agents dial out, so no host needs an
  inbound port; every human client presents an enrolled credential; every
  action is attributed and audited.

A coordinator (**hub**), a per-host agent (**node**), and the installer for the
launcher toolchain they drive. One binary, three roles.

Agents dial the coordinator and hold a command stream open; the coordinator
merges every host's Claude sessions into one dashboard, routes writes to the
agent that owns the pane, and records every action in an audit log. It runs
**self-hosted or hosted** from the same binary — self-hosted is hosted with one
tenant — and serves a browser and (by device token) an iOS app.

> **Architecture, decisions, and cutover: `docs/shabadoo.md`.** Read it before
> changing the auth planes, the tenancy model, or the agent protocol.
>
> **Build order: `docs/build-plan.md`.** Which phase before which, and why —
> chiefly what it costs to find something out late. Goes stale as work ships;
> `direction.md` should not.
>
> **Where this is going: `docs/direction.md`.** What the project is becoming —
> an OS whose processes are agents — and the decisions already taken about node
> capabilities, session lifecycle, pane addressing and project naming. Direction,
> not spec: nothing in it is built. Read it before designing anything new, so a
> settled question is not reopened by accident.

## Deployed

**https://coordinator.example** — the coordinator is a container on **dm**,
behind Traefik, tailnet-only. Agents run on the machines that have tmux and
dial out to it.

| Where | What |
|---|---|
| dm, `/docker/shabadoo/` | `shabadoo-hub` container. State bind-mounted at `/docker/shabadoo/data` (`hub.db`, `authorized_agents`), image pinned in `.env` |
| wsl, mac | `shabadoo-node` agent only (`shabadoo-node.service` / `dev.shabadoo.node.plist`), key at `~/.config/shabadoo/agent_key` |

Moved off the WSL workstation 2026-07-30. The hub is a single point of failure
for every node's dashboard, and there it inherited a workstation's uptime —
during one wsl wobble the mac agent flapped for an hour. dm is always on. TLS,
compression on the capture endpoint, a browser secure context (what Web Push
needs) and nightly borg coverage came along with it.

**A release is a tag push, and dm pulls it.** Pushing a `v*` tag runs
`.github/workflows/release.yml`, which builds the image with both stamps and
publishes it to ghcr.io in about eight minutes:

```bash
git tag -a v0.4.11 -m v0.4.11 && git push origin main --follow-tags   # the step that publishes anything at all
gh run watch $(gh run list --workflow=release.yml --branch v0.4.11 --limit 1 \
  --json databaseId -q '.[0].databaseId')   # empty = not started yet; re-run in a few seconds
ssh user@coordinator "cd /docker/shabadoo && cp .env .env.bak.\$(date +%s) && \
  sed -i 's/^SHABADOO_IMAGE_TAG=.*/SHABADOO_IMAGE_TAG=0.4.11/' .env && \
  docker compose pull && docker compose up -d"

make install                   # rebuild the local binary + ~/bin (agents, CLI)
make dist && shabadoo publish dist/ && shabadoo upgrade --all   # then the nodes
```

**The tag must be annotated (`-a`).** `--follow-tags` pushes annotated tags
only, so a plain `git tag` stays local and the push reports success with no
release started (found cutting v0.4.96).

**A local `git tag` publishes nothing.** The pin names an image that does not
exist until CI has run. `compose pull` then fails rather than quietly keeping
the old container, so wait for the run to finish before bumping the pin. Filter
the run by the tag (`--branch v0.4.11`), not just the newest: straight after the
push, the newest release run is still the previous tag's, already finished.

**Fallback: build on the coordinator.** Use this for an untagged build (a fix
you have not cut a release for) or a coordinator with no route to ghcr.io:

```bash
# build ON the coordinator from the committed tree, check it, bump the pin
# (see deploy/docker-compose.yml)
V=$(git describe --tags --always --dirty)      # v0.4.10 — refuse a -dirty one, see below
T=${V#v}                                       # 0.4.10 — the image tag carries no leading v
D=/tmp/shabadoo-build-$T
git archive --format=tar HEAD | ssh user@coordinator "rm -rf $D && mkdir -p $D && \
  tar -x -C $D && cd $D && docker build --build-arg VERSION=$V \
  --build-arg BUILT=$(git log -1 --format=%cI) -t ghcr.io/alexj212/shabadoo:$T . && \
  docker run --rm ghcr.io/alexj212/shabadoo:$T version --json; rm -rf $D"   # check before switching
ssh user@coordinator "cd /docker/shabadoo && cp .env .env.bak.\$(date +%s) && \
  sed -i 's/^SHABADOO_IMAGE_TAG=.*/SHABADOO_IMAGE_TAG=$T/' .env && docker compose up -d"

make install                   # rebuild the local binary + ~/bin (agents, CLI)
ssh user@coordinator 'docker logs shabadoo-hub -f'
```

**The fallback builds on the coordinator, not here.** The image used to be built on this
workstation and copied over with `docker save | ssh … docker load`. That needs a
local Docker daemon, which is often not running, and moves 27 MB to deliver a
few hundred KB of source. Building on dm needs neither, and dm is the machine
that runs it.

Five things in the fallback are load-bearing, and each was wrong here until a
deploy exercised it (the leading-`v` rule applies to the release pin too):

- **Build from `git archive HEAD`, from a clean tree.** The archive holds the
  commit and nothing else, and the stamp is `git describe` of the working tree.
  With uncommitted changes, `$V` ends in `-dirty` and claims changes the image
  does not contain. Commit first; never ship a `-dirty` tag.

- **The image name must be the one compose resolves.** It pulls
  `${SHABADOO_IMAGE:-ghcr.io/alexj212/shabadoo}`, and the live `.env` sets only
  the tag — so an image loaded as `shabadoo:$V` is simply not found, and
  `compose up` fails or silently keeps the old container.
- **The tag has no leading `v`.** `git describe` yields `v0.4.10` and the pin is
  `0.4.10`. Copying `$V` into `SHABADOO_IMAGE_TAG` names an image that does not
  exist.
- **`--build-arg BUILT`.** The Dockerfile defaults it to empty, so omitting it
  ships a hub whose `version --json` reports no build time — the field the
  downgrade guard compares, and the one that makes a deployed build orderable
  against a checkout at all.
- **Verify the image before switching to it.** `docker run --rm … version --json`
  is cheap and answers "is this the build I think it is" before the restart,
  rather than after it. The `.env` bump is a separate command so you can read
  that output first.

After `compose up -d`, the agents drop and redial: `/healthz` reports
`agents:2` again within about ten seconds. A count that stays low is the thing
to chase, not the restart itself.

`make deploy` is gone: it restarted a local hub unit that no longer exists.
Deployment ops for dm live in the homelab repo (`docs/shabadoo.md`).

> ### Auth postures
>
> `hub` requires exactly one, and refuses to start without it:
> `--device-tokens` (every human client presents an enrolled token; pair the
> first with `--bootstrap`), `--access-team`/`--access-aud` (Cloudflare Access),
> or `--insecure-no-access` (loopback only, development — the provider itself
> refuses any routable address).
>
> **`--trust-network` was removed 2026-07-31.** It admitted every request from
> the bound network, which was the honest migration step while there was no way
> to enrol a client. Enrolment is a closed loop now — bootstrap, pair, QR,
> read-only scopes — so the flag's only remaining effect would have been to
> silently disable all of it: scopes stop applying, the audit log stops naming a
> device, revocation stops meaning anything. One flag that turns off the whole
> security model is a trapdoor, not an option. `shabadoo serve` is still
> unauthenticated, deliberately and locally — see The fallback.
>
> ### `--tailscale-allow` — the tailnet says who you are
>
> When the coordinator is reachable only over a tailnet, the network has
> already authenticated the peer before the first byte of HTTP: WireGuard did
> it, and `tailscale whois` names the user behind the address. So a listed
> login needs **no pairing code, no token, no QR** — it just works, and the
> audit log names the person rather than a device id.
>
> This dissolves the bootstrap paradox below. Minting the first pairing code
> requires an already-enrolled credential, broken once by `--bootstrap` printing
> a code into the service log; someone standing up their own coordinator meets
> that on day one and it is the worst part of onboarding.
>
> **Membership is not authorization, and this is the mistake to avoid.** A
> tailnet holds phones, TVs and family devices — `tag:family` already holds
> `dm:*` here — and reaching this dashboard means driving panes running
> `claude --dangerously-skip-permissions`. So the provider is **default-deny**:
> an empty allowlist admits nobody, and only the exact logins named in
> `--tailscale-allow` get in. A **tagged** node (an agent container, a CI
> runner) is refused outright — it is a service, with no login to attribute an
> action to, and naming who did something is the audit log's whole job.
>
> Tenant defaults to the **tailnet**, which is the mapping the hosted model
> wants: one tailnet, one tenant. Device tokens stay enabled alongside it for
> everything the tailnet cannot speak for — the iOS app, a CLI on a host
> outside it.
>
> Identity comes from `tailscale whois` as a **subprocess**, which is this
> codebase's existing answer to the same question (it already shells out to
> `tmux`, and to `tailscale ip -4` during setup). It adds nothing to `go.mod`.
> Embedding `tsnet` — so the binary *is* a tailnet node, with its own address
> and automatic HTTPS — would swap `WhoisFunc` and touch nothing else, at the
> price of taking the module count from **30 to 547**. Measured, not guessed.
> See `docs/tailnet-identity.md`.
>
> ### Current auth posture: `--device-tokens`
>
> Every human client — browser, CLI, phone — presents a token it was enrolled
> with. No anonymous access, no login form, no Cloudflare in front.
>
> This replaced `--trust-network` **at the moment of the move**, not after it.
> Under network trust anyone who could reach the port drove every pane; that was
> tolerable on a workstation port that is asleep half the day, and not on an
> always-on host behind a wildcard cert that every tailnet device can reach —
> including `tag:family` devices, which already hold `dm:*`. **TLS is not
> authentication**, and a move that added encryption while keeping open access
> would have felt like a security improvement while being the opposite.
>
> Every action is still written to the audit log and readable in the dashboard's
> Audit panel — but now attributed to an enrolled identity rather than a source
> address.
>
> **Enrolling the first device** is circular: minting a pairing code requires an
> enrolled credential. `--bootstrap` breaks it once by printing a single-use code
> to the service log (readable only by someone who could read the database
> anyway), redeemed with `shabadoo pair --code <CODE> --coord <URL>`. Remove the
> flag afterwards — it mints a fresh code on every start.
>
> **Staying enrolled** is `POST /api/devices/renew` (`shabadoo renew`), which
> slides the calling device's own expiry forward by a full 90-day term without
> changing the token. Renew while it still works: an expired credential cannot
> renew itself, and recovering from that is the `--bootstrap` path above.
>
> Cloudflare Access remains built but unused; it needs the origin reachable only
> through the tunnel, which this deployment is not — see the bypass warning in
> `docs/shabadoo.md`.

## Operator CLI

The same human API the dashboard uses, from a terminal — and authenticating the
way the iOS app will, so the device-token path is exercised daily rather than
first tried on the day the app ships.

```bash
shabadoo pair --coord http://host:8787    # prints a pairing URL + code for a phone
shabadoo pair --self                      # enrol this CLI; token -> ~/.config/shabadoo/cli_token
shabadoo sessions                         # every node, `!` marks one waiting on a prompt
shabadoo tail homelab                     # what is on that pane right now
shabadoo folders                          # startable folders, `*` marks already open
shabadoo open techtalks                   # start a session; name, substring, or absolute path
shabadoo send --window 7 "run the tests"  # type into a pane and submit
shabadoo keys --window 7 Enter            # answer a dialog
shabadoo command --pane homelab /clear    # run a slash command
shabadoo kill homelab                     # close a window (asks first)
shabadoo who                              # who is out there and what each is for
shaba who                                 # `shaba` is a symlink to `shabadoo`, installed by setup
shaba blockers                            # what is stuck: prompts, unread mail, blocked tasks, offline nodes
shaba todo [--mine] [--closed]            # every open item, grouped by who is blocked
shabadoo audit                            # who drove which pane
shabadoo mail                             # session-to-session messages
shabadoo devices                          # enrolled clients: scope, days left, push
shabadoo disconnect wsl                   # cut a node's live session now
shabadoo revoke "Alex FireFox"            # sign out an enrolled client, permanently
shabadoo publish dist/                    # upload binaries the coordinator can push
shabadoo releases                         # what is published, and each node's platform
shabadoo upgrade --all                    # replace each node's binary, one at a time
```

**Panes are addressed by name**, not just by index: `tail`, `kill`, `command`,
`send` and `keys` all take a session name and resolve it exactly as `open` resolves a
folder — exact match first, then substring, and an ambiguous match is an error
rather than a guess. Window indices shift as sessions come and go, so a number
in a script is a stale pointer waiting to type into the wrong project.
Substring matching covers the alias and the **folder name**, never the whole
path: matching the full path makes `home` hit every session on a Linux host
through `/home/<user>/…`.

`tail` means what it means in `tail(1)` — the last N lines. The endpoint's own
`lines` parameter is scrollback *depth*, which is right for the dashboard's
viewer and wrong for a command called tail, so depth is `--scrollback` and the
trim happens client-side.

`sessions` points at `tail` before `keys` when something is waiting, for the
same reason the dashboard's queue has no answer button: answering a prompt you
have not read is how "yes" reaches a question about deleting something.

The coordinator URL is remembered in `~/.config/shabadoo/coord` after the first
`pair`, and `--node` is inferred when exactly one agent is connected — with
several it refuses rather than picking, because guessing eventually types into
the wrong machine's pane. Folder names resolve by exact match first, then
substring; an ambiguous match is an error, never a guess.

The QR encoder is stdlib-only (`qr.go`) and pinned against `qrencode` in
`qr_ref_test.go`, mask by mask, for the payload shapes `pair --qr` actually
emits. Two defects it did not originally catch, both of which produced a symbol
that rendered convincingly and scanned as nothing:

- **No version-information block.** ISO/IEC 18004 requires 18 bits, in two
  places, on version 7 and up — and forbids it below. Versions 1-6 were
  therefore correct and everything larger was malformed. The pairing URL crosses
  into version 7 at **107 bytes**, which a MagicDNS coordinator host plus a
  device label reaches easily, so this was reachable in normal use.
- **The terminal renderer set only a background colour.** `▄` paints its lower
  half in the FOREGROUND, which was never set — so half of every mixed cell took
  the terminal's default text colour. On a dark theme the light-over-dark cells
  inverted; on a light theme the dark-over-light ones did. Roughly a quarter of
  the modules were wrong either way. Both colours are now stated on every cell:
  never rely on a terminal's defaults for something a camera has to read.

`pair` prints a URL whose fragment carries the code (`/pair#code=…`). A fragment
is not sent to the server, so the code stays out of access logs and Referer
headers, and the page strips it from the address bar after reading it. **There
is no QR code**: encoding one needs a dependency or a few hundred lines of
encoder, and this project is stdlib-only — the decision is a `--qr` flag away if
typing a code becomes annoying.

## Layout

| File                 | Role                                                            |
|----------------------|-----------------------------------------------------------------|
| `main.go`            | Subcommand dispatch (serve / node / hub / pair / sessions / folders / open / send / keys / setup / doctor). |
| `cmd.go`             | `node` and `hub` wiring: flags, units' entry points.   |
| `cli.go`             | Operator CLI over the human API, authenticating with a device token. |
| `project.go`         | Project identity: which directory owns a session, its path-derived name, and the one-line description read from that directory's `CLAUDE.md` frontmatter. |
| `watch.go`           | The agent's window diff — a window that was present and is now gone is an event. Foundation under deactivation and core-session recovery. |
| `rc.go`              | Keeps `claude remote-control` running when `CLAUDE_RC_DIR` is set, so the mobile app can start sessions on this host. |
| `core.go`            | Keeps this node's core session running, with backoff; merges detected and declared capabilities. |
| `deactivate.go`      | A session closed on purpose stays closed. Per-host state beside the boot list. |
| `inbox.go`           | `shabadoo inbox` — drains this session's mail for a prompt hook. |
| `node/capabilities.go` | What this host can do, detected from a curated toolchain vocabulary. |
| `hub/ratelimit.go`   | A windowed per-key limiter, shared by the voice mint and the message loop guard. |
| `hub/stopped.go`     | Reaching a project that exists but is not running: find it, store the mail against the id it will have, ask that node's core session. |
| `ops.go`             | The agent's command handlers — the seam to tmux/claudelog.      |
| `launch.go`          | Launcher core: env file, window naming, launch, window resolution. Every path that starts a window goes through it. |
| `win.go`             | Local commands: `attach`, `win list/open/close/reopen/clear`, `boot`. |
| `mcp.go`             | `shabadoo mcp` — the MCP server each Claude session launches. JSON-RPC 2.0 over stdio; reaches the coordinator through this host's agent socket, so a session needs no credential of its own. |
| `node/socket.go`     | The agent's local unix socket (0600, beside the agent key). Relays an **allowlist** of messaging endpoints to the coordinator with the agent's token. |
| `hub/`               | Coordinator: agent auth (SSHSIG), human auth (Access/device/network-trust), SQLite store, connection hub, human API. |
| `node/`              | Per-host agent: dial-out, SSE command stream, reconnect.        |
| `serve.go`           | Standalone fallback server (`shabadoo serve`) — this host only. Every handler delegates to `handleOp`, the same dispatch the node runs; see The fallback. |
| `setup.go`           | Installer: the `binary`/`path`/`deps`/`env`/`config` steps, plus the `installFile` backup-and-replace primitive everything writes through. |
| `service.go`         | Platform-specific steps: systemd (linux) / launchd (darwin) service + boot launcher, and the linux-only Caddy vhost. |
| `assets.go`          | The two `go:embed` trees (`static/`, `config/`).                |
| `keeper.go`          | macOS: `shabadoo keeper`, the launchd job that starts and owns the tmux server so its sessions keep LAN access. Not `core.go`'s keeper of the core session. |
| `machoplist/`        | Embeds `machoplist/Info.plist` into the darwin builds after linking (`make dist`), and repairs Go's ad hoc signature. See Local Network privacy. |
| `tmux/tmux.go`       | Shells out to `tmux` (list / select-window / send-keys / kill-window / capture-pane), parses it. |
| `claudelog/`         | Reads Claude Code's own session transcripts (`~/.claude/projects/*/*.jsonl`) and summarizes them. Pure file I/O — no tmux, no HTTP. |
| `static/index.html`  | Embedded single-page dashboard (`go:embed`, no build step).     |
| `static/pair.html`   | Device enrolment page, served **outside** the auth middleware.  |
| `config/`            | **Embedded payload:** portable `~/.claude` (CLAUDE.md, settings.json, `skills/`). Work-specific config is excluded — see Vendoring. |
| `launch_test.go`     | Window-name vectors taken from live windows: the naming formula is a compatibility contract, not an implementation detail. |
| `serve_test.go`      | Reads the endpoint list **out of `static/index.html`** and asserts `serve` routes every one. The fallback drifting behind the dashboard is invisible until an outage, so it is pinned rather than reviewed. |
| `agent_e2e_test.go`  | A real agent against a real coordinator in one process: SSHSIG login, SSE stream, result correlation, periodic report, and rejection of an unauthorized key. Only the two host-touching seams (op handler, session reporter) are stubbed — tmux is not what it tests. |
| `setup_test.go`      | `installFile`'s contract (idempotence, backup-on-change, dry-run writes nothing) plus the small pure helpers: `mentionsDir`, `envFileValue`, `sanitizeLabel`. |
| `Makefile`           | `build` / `vet` / `test` / `install` / `deploy` / `vendor` / `vendor-check` / `version`. Builds stamp `main.version` from `git describe`. |

## The launcher (`launch.go`, `win.go`)

Starting and managing Claude windows is built into the binary. It was three
shell scripts (`claude.sh`, `claude-sessions`, `claude-startup.sh`); they are
subcommands now.

| Command | Role |
|---------|------|
| `shabadoo attach` | The daily driver. Start or attach this folder's window — one shared tmux session (default `claude`), one window per project dir. Re-running from the same folder re-attaches; from a new folder, adds a window. Execs into tmux so the terminal is handed over cleanly. |
| `shabadoo win list\|open\|close\|reopen\|clear` | Inspect and control those windows locally. Also what the global `claude-sessions` skill drives. |
| `shabadoo boot` | Opens one window per folder in `~/.config/claude-sessions/folders`. Driven by a cron watchdog (`*/10`) and the `claude-sessions.service` user unit. |
| `shabadoo boot list\|add\|remove` | Edit that list. A **bare `boot` still opens the windows** — the watchdog runs it every ten minutes, so turning this into a noun-only namespace would stop autostart on every host, silently. That makes it the one command whose bare form acts, so it announces what it is about to open first, and **`--dry-run`** answers "what would this do" without doing it — `doctor` to `setup`, applied to the same tension. |
| `shabadoo config [set\|unset\|edit]` | The launcher knobs in `~/.config/claude/env`, with **where each value came from**. The file wins over the process environment, which is the opposite of what most people assume and invisible until it surprises them. |

**Everything that starts a window goes through `launchConfig` in `launch.go`.**
That is the whole point of the port: as two scripts they had drifted, and both
divergences were silent.

- `claude-sessions` never read `~/.config/claude/env`, so it resolved the host
  label from `hostname -s` while `claude.sh` read it from the file. Same folder,
  two window names — so the "already open" check missed and you got a duplicate
  window. It was masked only because the systemd unit sets `CLAUDE_HOST_LABEL`
  explicitly.
- `claude-sessions` launched without `-n` or `--remote-control <alias>` and
  without forwarding `SSH_AUTH_SOCK`, so a window opened from the dashboard had
  no ssh-agent and showed up under a server-generated name.

The window name — `<project>-<host>-<8 hex of sha1(path)>` — is a
**compatibility contract**: it is how a folder finds its existing window.
Change the formula and every running session is orphaned, silently, with a
duplicate opened beside it. `launch_test.go` pins it with vectors taken from
live windows.

`loadLaunchConfig` reads `~/.config/claude/env`; anything set there overrides
the defaults:

| Variable              | Default                                         | Effect |
|-----------------------|-------------------------------------------------|--------|
| `CLAUDE_BIN`          | `claude`                                        | Path/name of the `claude` CLI |
| `CLAUDE_ARGS`         | `--dangerously-skip-permissions`                | Args appended to every launch |
| `CLAUDE_RESUME`       | `--continue`                                    | Resume flag (empty disables — empty is honoured, not treated as unset) |
| `CLAUDE_SESSION_NAME` | `claude`                                        | tmux session name |
| `CLAUDE_HOST_LABEL`   | `hostname -s` (sanitized)                       | Short host label in window names + remote-control alias |
| `CLAUDE_RC_DIR`       | unset (off)                                     | The node agent keeps `claude remote-control` running here, in window `rc-<host>`, so the mobile app can start new sessions. See below |
| `CLAUDE_RC_PERMISSION_MODE` | claude's default                          | Permission mode for sessions started from the app (`bypassPermissions` on wsl and mac) |
| `CLAUDE_CONFIG_DIR`   | `$XDG_CONFIG_HOME/claude` or `~/.config/claude` | Where the `env` file is read from |

The env file **wins over the process environment**, because the script it
replaced `source`d the file and a plain `export X=...` overwrites what was
inherited. Reversing that order would rename every window on a host whose
service environment disagrees with its env file.

`CLAUDE_HOST_LABEL` is the one that matters — it shows in tmux window names
**and in the iOS / web Code app session list**. Keep it short and
machine-distinctive (`wsl`, `mac`, `dm`).

Per-host config deliberately lives **outside** this repo and is never vendored:
`~/.config/claude/env` (knobs) and `~/.config/claude-sessions/folders` (boot
folder list). `shabadoo config` and `shabadoo boot add/remove` edit them
**surgically** — one line at a time, comments untouched. Both files hold
decisions with reasons written beside them, and a tool that regenerated either
from a parsed map would delete every one of those reasons the first time it
was used.

**Starting a session from the phone needs server mode, and the agent keeps it
running.** `--remote-control` lets the mobile app CONTINUE a session; it cannot
CREATE one. That takes `claude remote-control` left running in a directory, and
without it the app reports the host as not connected while every session on it
is connected (found 2026-12-26). With `CLAUDE_RC_DIR` set (re-read on every
report, so `config set` needs no restart), the agent checks on every report for a window named `rc-<host>` and starts `claude remote-control
--name rc-<host>` there when it is missing, with the core keeper's backoff. It
is a window in the shared tmux session rather than its own service, so on a Mac
the sessions it spawns descend from the keeper's server and keep LAN access. It
starts only into a tmux session that already exists, and its exit is not
recorded as a deactivation. Sessions it spawns run inside that one window: they
do not appear on the dashboard, and their MCP bridge identifies as
`claude-rc-<host>`, so they share one inbox.

**A launch waits about four seconds for claude to survive, and reports it if it
does not.** The window is created with `remain-on-exit` (chained in the same
tmux call, since claude can exit faster than a second call would arrive). If the
pane dies, `launch` returns an error carrying claude's last lines and removes
the window. Otherwise it switches `remain-on-exit` back off, so an ordinary exit
later closes the window as before. Found when `claude --continue` refused a
conversation held by a Claude Code background session: it printed one line,
exited 0, and `attach` opened a terminal that closed at once. Every caller pays
the four seconds, including the dashboard's open and the core-session restart.
It fails open: a pane state it cannot read counts as started.

`boot add` refuses a folder that does not exist, because an entry that cannot
open starts nothing and says nothing — it would sit there looking configured.
Folders are compared **through symlinks**, so removing by either spelling of
the same path works; that is the same reason `/api/folders` resolves them.

## The fallback (`shabadoo serve`)

The standalone server is what drives this host's panes when the coordinator is
unreachable — the mitigation `docs/shabadoo.md` names for the hub being a single
point of failure. It serves the **same embedded dashboard** the hub does.

**Every handler delegates to `handleOp`**, the same dispatch table the node runs
coordinator commands against, so the two modes execute identical code for
identical requests. That is not tidiness; it is the only arrangement that keeps
the fallback working, and it was established by finding out what happens without
it. `serve` had its own copy of the handlers, and it had drifted into being
completely unusable:

- `/api/sessions` still returned the flock's flat `{now, node, sessions}` while
  the page reads `data.nodes` — the fallback rendered as **"No agents
  connected"**, i.e. indistinguishable from a total outage;
- `/api/keys`, `/api/input-state` and `/api/folders` were routed nowhere, so a
  dialog could not be answered and the folder picker was empty;
- every write returned **400**, because the dashboard posts `{node, …}` on all
  of them and the per-op structs never declared `node` while using
  `DisallowUnknownFields`.

All of it silent, because nothing exercises this mode until the coordinator is
already down — which is the worst moment to discover the escape hatch is welded
shut. `serve_test.go` now extracts the endpoint list from `static/index.html`
itself and fails when the page calls something this mode does not route; a
hardcoded list would have been written from the same stale understanding that
caused the drift.

Endpoints the hub serves that this mode structurally cannot — `/api/audit`,
which reads a database `serve` does not have — are routed to an explicit **501**
rather than left to fall through. `GET /` is a file server that answers any
unmatched path with `index.html` and a 200, so an unrouted API path returns a
web page where the caller expects JSON.

`serve` is drive-only: there is no audit log, because there is no database. A
fallback that refused to work without one would defeat its own purpose.

## Publishing reads itself back

`publish` uploads, gets a 200, and prints `published`. That says the request was
accepted — **not that a node can fetch the result**, and the two came apart twice
in one afternoon. Both times a peer found it by running `shabadoo releases`
before believing an announcement, and both times the announcement was mine.

Their framing is the one that made it a code change rather than a resolution to
be careful: *"your pipeline can now prove the entitlement is on a binary nobody
can download."* **A guard that depends on the recipient being suspicious is not a
guard.**

So `publish` now asks the coordinator, through the same endpoint a node uses,
whether the thing it just uploaded is listed — after the write. Not fatal, since
a stale listing is not proof of a missing artifact and refusing to publish over
one would trade a reporting gap for an outage; but it never reports silence as
success, because the failure being caught is precisely one that looked like
success.

**A file it could not publish fails the command.** A skipped file used to be a
warning mid-output, then exit 0 and `confirmed fetchable: all 2`, counting only
what was uploaded. On 2026-12-26 both darwin builds were skipped that way: their
version is read with `go version -m`, `go` was not on PATH, and with the output
piped through `tail` the Mac sat a release behind with nothing to upgrade to. Now
the last line says `N of M NOT published` with the names, and `publish` exits 1.
Cross-compiled darwin builds still need Go on PATH (or `--version`).

**The general form, and it now has three instances in this file:** `codesign`
exiting 0 does not mean the blob attached; a 200 on an upload does not mean a
node can pull it; a green agent report does not mean the config applied. **Read
the effect back through the interface the consumer uses**, not the one the
producer returns.

## A self-replacing binary's install logic is always one version behind

`upgrade` has the outgoing process download the new binary, rename it into
place, and then **sign it with its own code** — the new binary has not executed
and cannot. So any change to what happens *during* an upgrade takes **two
upgrades** to take effect: one to deliver the code, one for that code to run.

Measured the expensive way. An entitlement fix shipped in v0.4.72 was applied to
the v0.4.72 binary by **v0.4.65's** signing step, which contained no entitlements
at all. A Mac then correctly reported a zero-byte entitlement blob on a build
whose source plainly contained the fix, and reasonably concluded the argument was
not reaching `codesign`. The fix had shipped. It had not run.

**Before assuming a change to the upgrade sequence is live, ask which build
PERFORMED the upgrade rather than which build resulted.** It is the general trap
for anything in that path, not just signing.

## Hardened runtime without an entitlement removes a capability silently

Signing was adopted so TCC grants survive an upgrade. On the microphone path it
did the opposite, and the failure is worse than a denial.

`--options runtime` is what makes macOS **require** an entitlement before it will
even ask for a gated device. Without one the system log reads *"Prompting policy
for hardened runtime; service: kTCCServiceMicrophone requires entitlement
com.apple.security.device.audio-input but it is missing"*, then *"Policy
disallows prompt … access denied"*. **macOS does not refuse after asking — it
refuses to ASK.** No dialog appears, nothing shows up to toggle, and every API on
the path returns success while delivering silence.

**Anything shabadoo launches inherits this as the responsible process**, so the
gap removed microphone capture from every tool on that machine rather than from
this one. The reporter established that by signing their own helper three ways —
with the entitlement, without hardened runtime, and as shipped — and measuring
the identical dead result from all three: 96,256 samples, one distinct value, all
zero. **The accessing process's signature is not the lever; the responsible
process's is.**

Fixed by signing with `--entitlements` carrying `audio-input` and `camera`. The
camera costs nothing today and prevents the same failure arriving the same way.

**Two corrections to the report worth keeping, because both were mine to make:**

- It was filed as a v0.4.65 regression. Hardened runtime arrived **with signing
  itself**, in the commit first contained by **v0.4.40** — twenty-five releases
  earlier. The reporter said plainly they had not established which version broke
  it, which is what made the correction possible rather than an argument.
- v0.4.40 was tagged at 15:01 and a **working** recording was measured at 22:52
  the same evening, eight hours later. So hardened runtime alone does not explain
  it, and the log line says why: *"Failed to match EXISTING code requirement"*.
  A grant already existed; the signature changed underneath it; re-consent became
  necessary; and the entitlement gap made re-consent impossible. **The fix for
  the first problem created the conditions for the second**, which is why it
  presented as a regression from a release that only exposed it.

**And the signing step now reads the entitlements back off the binary.**
`codesign` exiting 0 says the command ran, not that the blob attached, and the
two are separable — measured. The success line was **byte-identical across six
upgrades**, four of which predate the fix and one of which applied nothing:
there was no input that would have made it red. That is this project's own named
failure, *nothing verifies itself*, sitting one layer above the fix rather than
inside it. The outcome now names which entitlements attached, and an empty blob
is reported as a failure even though `codesign` succeeded.

**UNVERIFIED on darwin at the time of writing.** This machine cannot run
`codesign`, and the responsible process is the *running* binary — so proving it
needs a rebuild, a re-sign and a restart of the session tree on a Mac. It is
written down as unverified rather than assumed, for the same reason
`AbandonProcessGroup` was: the last time a darwin fix was reasoned about from
here rather than run, it was inert.

## Local Network privacy on darwin: the binary carries an Info.plist

Every session shabadoo launches on a Mac counts shabadoo as its responsible
code, and launchd agents are not exempt from Local Network privacy (Apple
TN3179: daemons, root and tools run from Terminal or SSH are; agents are not).
The binary had no Info.plist, and non-Apple tools in those sessions were refused
LAN access with no prompt: Homebrew curl and adb failed while Apple's `nc`
connected from the same shell. tccd named `com.github.alexj212.shabadoo` as
responsible 13 times in 3 minutes (reported by the mac, 2026-11-10).

TN3179's fix for a standalone executable is an Info.plist embedded as
`__TEXT,__info_plist`. Linking with `-sectcreate` needs a darwin linker, and the
darwin builds are cross-compiled on linux, so `make dist` adds the section after
linking (`machoplist`). It uses the free space Go leaves after the load
commands (about 1.2 KB), moves nothing, and rehashes the linker's ad hoc
signature, because an arm64 Mac will not run a binary whose pages do not match
it and `upgrade` runs the new binary before re-signing it. The tests check that
signature against the Go linker's own output, before and after.

**Measured on the mac, 2026-11-10:** `codesign` binds it (`Info.plist
entries=4`, same identifier and team). **A grant does not reach a tmux server
that is already running.** macOS keys a session's Local Network decision to the
process that started its tmux server, recorded by pid and Mach-O UUID when the
server started. The mac's server was started in September by a `boot` that has
since exited, from a build no longer on disk, so the lookup finds no bundle ID
(`did not find bundle ID for UUID`), shows no prompt, and blocks. Replacing the
binary cannot reach it; only a server started by a build carrying the plist
can.

**The plist alone does not hold, measured 2026-12-19.** The mac's sessions are
still blocked (Homebrew curl: `No route to host`; Apple `nc` from the same
shell connects), from a tmux server started 2026-11-10 18:55, eight minutes
AFTER the first plist build was installed. So a server started by a build that
carries the plist is blocked too. What fits every reading so far: macOS found
the bundle ID only by the starting process's PID while it was alive, and never
by the binary's UUID, and that starter has since exited and its binary has been
upgraded off disk.

**What the mac then measured, 2026-12-19, each on a private tmux server:**

| Starter | Result |
|---|---|
| `win open` from a launchd job, probed 30 s after it exited | blocked: `Failed to get the signing identifier for <its pid>: No such process` |
| the same, plus `AssociatedBundleIdentifiers` and a registered `shabadoo.app` (TN3179's route for agents) | blocked, identically. The bundle was never consulted |
| `shabadoo serve`, alive | connects: `found bundle id com.github.alexj212.shabadoo by PID` |
| the same server after serve was killed | still connects for 3+ minutes, with no new lookup |

So nehelper resolves the responsible code through the starter's LIVE pid, and
caches an allow that outlives it. It looks again when its cache changes, which a
laptop that sleeps and changes networks provides, and with the starter gone that
lookup fails for good.

**So a keeper owns the tmux server on a Mac (`keeper.go`).** `setup --service`
installs `dev.shabadoo.tmux`, a launchd job running `shabadoo keeper`: it starts
an EMPTY server (`exit-empty off`) and then stays alive doing nothing, so every
lookup finds a live, signed shabadoo. `launch` waits up to 6 s for it whenever
no server is running, instead of starting one itself. `upgrade` never restarts it,
and `setup` leaves it running when its plist is unchanged: restarting it orphans
the server, whose sessions then lose LAN access until the server itself restarts.
A server that predates the keeper keeps its old attribution; the keeper logs that
at start, and the remedy is one `tmux kill-server`, after which the keeper starts
the new one within 2 s.

**A long-lived daemon keeps the attribution it started with.** After the mac's
server was replaced (2026-12-19), curl connected at once while `adb connect`
still failed: its adb server dated from November, started inside the old
server's tree. `adb kill-server; adb start-server` fixed it. The same holds for
any daemon a session started before a server restart.

**Measured on the mac, 2026-12-19:** the keeper (pid 86508) started the real
server at 01:30:03, which survived a node upgrade, and Homebrew curl from a pane
reached the router and the adb device on the LAN (the original failing case) with no
relay. In an isolated test the first lookup in a fresh server was dropped once
while nehelper rebuilt its cache, then every attempt connected.

**Sleep and wake, measured on the mac, 2026-12-22:** after 125 sleeps (mostly
maintenance sleeps, on battery) on the same keeper and server, Homebrew curl to
the adb device on the LAN connected 3 of 3 times from a pane during a DarkWake.
nehelper was not inspected, so whether any lookup happened across those sleeps
is not established.

**Not yet verified:** a change of network, and a reboot. Tests here
pin the pid check, the reload rule, and that a kept server survives having no
sessions.

## Versions

Builds stamp `main.version` from `git describe --tags --always --dirty`
(`make build` / `install` / `dist`); an unstamped build reports
`dev (unstamped)`, which is deliberately not mistakable for a release.

- `shabadoo version` (or `--version`) prints it.
- Each node reports it at login; the hub stores it and returns it per node in
  `/api/sessions`, alongside its own as the top-level `version`.
- The dashboard shows the hub's build in the header and each node's as a badge,
  **amber when the two differ**.

This exists for one hazard: `setup --service` installs *the binary that is
running it*, so a stale checkout silently downgrades a node, and before this the
downgraded host looked perfectly healthy. A hardcoded version constant could not
do the job — a stale binary carries a stale constant that still looks current.
A node's version is only as fresh as its last login: an agent holding a token
across an upgrade still reports the build it authenticated with.

### The downgrade guard

Builds also stamp `main.buildTime` with the **commit date**, and
`setup` refuses to replace a newer installed binary with an older one.

`git describe` strings cannot be ordered — given `a376549` and `1c8fb18` there
is no way to tell which came first — so the comparison needs a timestamp. The
commit date rather than the build date keeps it reproducible: the same source
builds to the same stamp, so Docker layers still cache.

`setup` asks the installed binary via `shabadoo version --json`, which exists
precisely so two copies of this program have a contract better than a
human-readable line. What it does:

| Situation | Result |
|---|---|
| installed build is older, or the same | installs |
| installed build is **newer** | **refuses** — "you are probably running setup from a stale checkout"; `--force` overrides, loudly |
| this binary is **unstamped** (plain `go build`) over a stamped one | **refuses** — same hazard from the other side |
| installed binary predates `version --json`, or is not this program | installs; "cannot tell" must not become "refuse" |
| nothing installed yet | installs — the fresh-machine case is never blocked |

## Nodes, projects and sessions (phases 0-3 of `docs/direction.md`)

The system used to see one kind of thing: a tmux window. These four changes make
it see what is actually there. **`docs/direction.md`** is why; this is what runs.

**A session has a `kind`** — `claude`, `worker`, or `core`. The table used to
claim every window held a Claude session, so `top` in one reported itself as a
project, and `ResolveSession` only passed `claude-`-prefixed ids so a non-Claude
tool could not be addressed at all. Classification keys on the launcher's 8-hex
window suffix, **not** the pane command: tmux misreports that on macOS, where a
real session reads as `2_1_220`.

**A project is a directory, named by path.** Its root is the nearest ancestor
`CLAUDE.md` **that is also a git root** — the git qualifier is load-bearing, or a
`CLAUDE.md` in a workspace or home directory swallows every project beneath it.
A session scoped into a subfolder reports `shabadoo/hub` rather than a bare `hub`
belonging to nobody. Checked before shipping that no existing project was
renamed, because project names are how mail is addressed.

**A project describes itself** in one line of its `CLAUDE.md` frontmatter
(`description:`). It is the routing card, and it is trigger text rather than a
summary — *when should this be reached for* — because if sessions route work to
each other then the quality of the description IS the quality of the routing. A
vague line does not fail loudly; it delivers work to the wrong expert.

**A node reports what it can do.** The agent detects a curated toolchain
vocabulary (`go`, `ffmpeg`, `gpu.nvidia`, `ios.build`, …) — presence only, no
versions, since "can this node build Go" is the routing question and "which Go"
is answerable by whoever gets the work. The node's own project declares what no
probe can establish (`always-on`, `apple-toolchain`). **Detection wins on
conflict**: a declared capability that is checkable and absent is dropped, not
believed, because the cost of believing it lands after a handoff.

### Each node has a core session

`<shabadoo-dir>/<host label>/` — a project like any other, holding what that
machine knows about itself. The agent derives the path from state directory plus
host label, so there is nothing to configure. `setup` scaffolds it when absent
and never again; **`uninstall --purge` skips it**, because hand-written knowledge
about a machine is the same class as the env file.

It is the addressable "you" of that machine and the only thing permitted to start
sessions there. **The agent restarts it** — one report cycle rather than the
ten-minute watchdog — with backoff, or a core session that fails instantly turns
its supervisor into the outage. It is exempt from deactivation: marking the only
thing that may start sessions as deliberately not running is a deadlock.

Keep it cheap. Always-on plus unbounded context is the one problem no mechanism
here solves; it routes and decides, and delegates the doing.

### A closed session stays closed, and mail still reaches it

An exit records intent in a file beside the boot list, and `boot` honours it —
otherwise the watchdog reopens within ten minutes, which defeats closing one to
free resources. **Opening clears it**, by every path: the dashboard's open,
`attach`, `win open`, `win reopen` and `boot add`. The file says "do not start
this on your own", never "refuse to start this". Until 2026-09-29 only the
dashboard and `boot add` cleared it, so a folder brought back with `attach` was
still skipped by boot the next time its window went away.

A window seen in only **one** agent report is not recorded as closed. That is a
launch that died, not a decision, and recording it would stop boot from ever
retrying it. The cost is the safe direction: closing a window within about five
seconds of opening it is not remembered.

Mail to a closed project no longer bounces. Every startable folder carries the
session id it *would* have, so the message is stored against it and drains when
that session starts. **Stored first, core session asked second** — the message is
safe whatever that session decides, so a slow decision costs latency rather than
a handoff.

**But stored is not delivered, and delivered is not read.** The drain ACKS, and
an ack claims a message reached a reader — so nothing may ack on a path that
cannot confirm it did. The `SessionStart` hook could not: it runs before there is
a turn to inject into, and on a resumed session its output went nowhere. A queued
handoff was drained at start, the content never reached the model, and the sender
saw `pending: 0` — the same value as *delivered and read*. Reported independently
by two sessions within minutes of each other, one of whom had asserted the
opposite in writing an hour earlier on the strength of the documentation.

Startup now only SAYS there is mail — `shabadoo inbox --peek`, which reads the
count and acks nothing — and the first prompt delivers it over the path that
demonstrably works. Keeping the row undrained is what matters most: `pending`
stays honest, so the stuck-mail watcher can still see it. Acking early blinded
every other mechanism at once. The coordinator never starts it directly: otherwise any peer could
spend a machine's resources by writing to it.

An unknown name still bounces and an ambiguous one is still refused. Waking the
wrong project also delivers somebody's work to the wrong expert.

### Listing a folder for boot clears its deactivation

Two statements about one folder, and the older was silently beating the newer:
the boot list says start this, `deactivated` says do not. Nothing rendered the
contradiction. A boot list of **nineteen folders opened two** — seventeen held,
each announced on one line in a cron log nobody tails, so from every visible
surface the list simply did not work.

The trap is entered by doing something ordinary. **Exiting a session to restart
Claude is indistinguishable, at the exit, from closing one to free resources**,
and the repair is editing a file nothing points at.

So `boot add` clears it — listing a folder is the same class of explicit,
present-tense request as `open`, and `open` has always cleared it. `boot list`
marks a held folder `x` with the remedy, and `boot` states the total rather than
N lines that read exactly like the opens around them. **A count is what makes it
legible:** one held folder is a choice somebody made, most of the list held is a
mistake.

Deactivation is not given an expiry, deliberately. Forgetting an explicit
decision after a week would be the same failure pointed the other way.

### A session reads the mission nearest it, not its repo's

`projectName` has always scoped a session by its subfolder; the mission was read
from the project root two lines later. The same pane path, treated two ways in
adjacent lines.

Reported by a peer with the cost measured, which is what makes it worth keeping:
**seven sessions under one repo all advertised their parent's card.** Three said
`status: done` on disk and read as `active` — finished work reading as in-flight
is the failure `done` exists to prevent — and the parent's single blocker was
counted seven times while six of the children's own were shown nowhere.
Over-counting one blocker sevenfold while hiding six is worse than showing
nothing, because **duplicates read as corroboration**.

Nearest wins, walking up to the root and no further; further is another
project's file. `missionLogs` keys on the directory that OWNS the file rather
than the root, which is the same defect from the other end — seven cards
collapsed into one.

Pinned as a **pair**, at the reporter's request and for the reason this file
gives everywhere: a fixture asserting "the child reports the child's card"
passes just as happily when the resolver has gone blind and hands the same card
to everything. The parent and the child must produce *different* cards.

### A wrapped line is one entry, not two

A `MISSION.md` is written by hand in an editor that wraps. Every continuation
line was parsed as its own entry — arriving with no owner, so it rendered as an
unattributed blocker nobody wrote, and spending a slot against the six-row cap.

Found by running `shabadoo mission` against this repo's own file, which reported
five real blockers, one phantom, and **one real row dropped to make room for the
second half of the row above it**. The panel both hid a real blocker and said a
row was hidden — for a row that did not exist. The log halved too: 14 entries
were 7.

Ids are computed after the joins, not as lines arrive: an id is a hash of the
entry's text, so keying it to half the entry would move every client's "since I
last looked" watermark on a reflow that changed nothing.

### `shabadoo mission` — the parse, from the folder that owns the file

Two questions a session actually had about its own `MISSION.md` — *does mine
parse?* and *how do I start one?* — were answerable only by looking at a web page
on another host. Both are answered in the folder now.

`mission` prints what the fleet reads, including **the waiting rows the cap
discarded**, which are visible nowhere else: their author watched the file parse
and cannot see what is missing.

`mission init` scaffolds one and **states nothing on the project's behalf** — no
generated `status: active`, no invented `Now`. A generated claim is
indistinguishable on the dashboard from one somebody made, and a fleet where
half the statuses came from a template is worse than one where half the projects
are visibly silent. It removes the friction, not the thinking.

The dashboard **names** the projects with no `MISSION.md` rather than counting
them. A quantity invites a threshold judgment the reader can defer forever;
naming them does not offer that exit, and "which ones?" was the first thing
asked of the count that stood there.

### `shaba todo` — every open item, grouped by who is blocked

The dashboard has rendered this for a while and the terminal had no answer to
it. **`blockers` looked like one and was not.** It reads four *mechanical*
states — a pane at a dialog, undrained mail, a blocked task, an offline node —
and never the `## Waiting on` rows people actually write. With **37 human-owned
rows standing across 14 projects it printed `nothing is stuck`**.

That is this codebase's recurring failure in its own tooling: a component
reporting its partial view *as* the whole, in the confident grammar of a
measurement. It was found by being asked for the view, not by review — nothing
about the output looked wrong.

`todo` is the table; `blockers` stays the terse "are we good" check and now
counts the rows and points here. Two commands, one of them terse, rather than
two tables that drift.

Three things it refuses to round off:

- **An age is bounded by the coordinator's uptime, and says so when it is.**
  After a restart every row is first seen at once, so they all read as minutes
  old however long they have stood. Unbounded, that is unknown rendered as
  measured.
- **Projects with no `MISSION.md` are named and the list wraps rather than
  truncating.** A list cut off at `ad…` is a count wearing a list's clothes,
  and naming them is the entire point.
- **Rows the six-row cap discarded are reported as a total**, pointing at
  `shabadoo mission` in that project — the only place they are visible.

`nobody` collapses to prose: it needs no action, so it gets no table. Rendering
everything at equal weight is how the rows that matter stop being noticed.

### Two guards on messaging

**A send rate limit** — 60/hour per sending session, audited as
`message.throttled`. This is the loop guard, in place *before* mail could start
sessions rather than alongside it. A hop chain was planned and abandoned on
contact: there is no mechanical causal link between a message received and one
later sent, and a guard relying on the sender to declare itself is not a guard.

**An empty message is refused.** Reported from the field: three were accepted,
stored, acknowledged with an id and delivered, so a sender believed it had handed
off work while the recipient got a notification containing nothing. It succeeded
at every layer, which is what made it invisible.

### Scoped broadcast — addressed against the fleet, not against a topic

Broadcast had never delivered a message, by either plane, **for two different
reasons** — and only one of them was known.

The **agent plane** worked mechanically and reached zero: `Broadcast` fans out to
`SELECT session_id FROM subscriptions WHERE topic = ?`, and that table is empty
on the live database because nothing has ever called `session_subscribe`. That is
this file's own first example of empty-rendered-as-delivered, and it had been
sitting in the table of instances as history while still being live.

The **human plane** never ran at all. `broadcastMessage` resolved
`env.ToSession` before fanning out — a line copied from `sendMessage`, where it
is exactly right — but a broadcast carries a topic or a scope and no recipient,
and `ResolveSession` returns `ErrNoRecipient` on empty input. So every call 400'd
three lines before reaching the fan-out. Measured: **zero `message.broadcast`
rows in the audit table and zero stored messages carrying a topic, ever.**

Worth separating, because the two hid each other. One failure was known and
tolerated, which supplied a ready explanation for any report of the other.

**The fan-out machinery was always sound; the addressing model was wrong.** So
`scope` computes recipients from the thing that is never empty — the sessions the
agents are reporting right now — and `BroadcastTo` shares `fanOut` with the topic
path, because how a broadcast is addressed differs and how it is delivered must
not.

| Scope | Reaches |
|---|---|
| `all` | every session but the sender |
| `node:<name>` | one machine |
| `project:<prefix>` | a project *and its subfolders*, so `project:shabadoo` includes a session scoped into `shabadoo/hub` |
| `kind:<claude\|worker\|core>` | every core session, say |

**Its zero is a MEASURED zero**, which is the whole point: the recipients came
from live sessions, so "nothing matched" is a fact about the fleet. The topic
path's zero is not, and its doc comment now says so.

**Only a core session or a human may address beyond one node.** A selector that
reaches two dozen sessions in one call is the same primitive that caused the
incident `--session-cap` exists for — and **the cap cannot help here, because a
broadcast does not nudge.** `h.nudge` has three callers and none of them is this
one. That is also what makes the feature safe to have at all: a fan-out to 24
costs 24 delivery rows and wakes nobody, and each recipient reads it on the
prompt it was going to take anyway. The bound has to live in the addressing or
it does not exist.

**A wider scope is refused and NAMES what it would have reached**, never quietly
narrowed. A wsl session naming `project:minutes`, where minutes also runs on the
Mac, is told which session it missed — because telling it that it reached
`minutes` when it reached one of two is the same silent-partial-view failure in
new clothes. It fails **closed**, unlike the wake cap, and the asymmetry is the
reason: the cost of a wrong refusal is one bounced broadcast the sender can hand
to a core session, while the cost of a wrong allow is a fleet fan-out nobody
authorised.

`docs/direction.md` rejects a default `fleet` topic and still does. That
rejection turns on **standing auto-subscription plus a wake**; this has neither.

## Delegated work (`tasks`)

Handing work to a peer was mail: acknowledged when drained, and after that the
system knew nothing. There was no way to ask what had been handed off and never
came back — the sender remembered, or nobody did. The `tasks` table sat in the
schema from the beginning with nothing reading it; this is that, wired.

`task_create` hands work over **and sends the brief in one call**. Two calls for
one act would drift, and the drift that matters is work handed over with nothing
tracking it. The task id travels in the message body, because the assignee needs
it to report back and making it look one up is a step it will skip.

States are `open`, `active`, `blocked`, `done`, `dropped` — five and no more.
Every state a session must choose between is a decision it has to get right, and
a vocabulary nobody can remember gets used vaguely rather than precisely.
**`dropped` exists because deciding not to do something is an answer**, and
without it that outcome has nowhere to go but silence.

Whoever asked is **told automatically when a task ends**. They delegated and
moved on; without that they would have to poll, which is the habit a task list
exists to remove.

An empty brief is refused, for the reason an empty message is. An unknown state
is refused with the valid set named. An update with no note leaves the previous
one alone rather than erasing the assignee's last word.

**A task nobody chases is a row in a table**, so `taskwatch.go` chases them —
`blocked.go`'s shape reused in full, because every mistake in edge detection has
the same form and it is not one anyone spots from a single observation.
Untouched for **6 hours** raises it once, then **daily** while it stands, and
touching it resets the state so a task that stalls twice is two events. The
thresholds are far longer than the blocked-session grace deliberately: a dialog
blocks a machine and is answered in seconds, while chasing somebody else's work
after an hour is nagging — and a notifier that mostly cries wolf gets muted,
which costs the one that mattered.

The sweep rides the coordinator's existing hourly maintenance tick. Tasks do not
arrive on a timer the way agent reports do, so without it nothing would ever
look.

## Panes, protocol, and what a session costs

**A session is a pane, not a window.** `session:window` is resolved by tmux to
whichever pane is ACTIVE, so a split window already accepted writes aimed at a
different one — a keystroke in the wrong pane looks identical to one in the
right pane, from every side. Every read and write now takes a pane; a negative
pane keeps the old meaning, because that is what a caller which never heard of
panes means and the only safe reading of silence.

Reporting moved from windows to panes for the same reason: a window's report
carries the active pane's command, path and pid, which is right for one pane and
a silent lie for two. Each pane has its own directory and therefore its own
project — that is what makes a split window legible rather than a place two
projects hide behind one name.

**Pane 0 keeps the session id its window has always had.** Ids are how mail is
addressed, so renaming them together would orphan every undrained handoff, and
nothing changes at all until somebody splits a window.

**The protocol is negotiated, and mismatches are refused rather than degraded.**
Only a build stamp was exchanged before — a fact about a binary, not a contract
about behaviour. `upgrade --all` is deliberately serial, so a mixed fleet happens
during *every* upgrade; an agent predating pane addressing ignores the field and
writes to the active pane, which is the failure the addressing removes. One
guard, at the single point every operation passes through. Pane 0 and an absent
pane do not trip it, or this would fail every write to a node in the window
before it is upgraded.

**Sessions report what they have spent.** Context is the scarce resource this
design is arranged around, and it was measured nowhere at fleet level: the
numbers were already parsed and served one session at a time, so nothing
aggregated them and a router could not weigh cost. Affordable on a five-second
report only because `claudelog` caches incrementally — an unchanged transcript
costs a stat, a grown one costs its new lines. Measured across eleven live
sessions: 1.57s cold, 122ms warm.

## Upgrade the coordinator first, then the nodes

The hub decodes an agent's report with `DisallowUnknownFields`. A node **newer**
than the coordinator can therefore send a field the coordinator rejects — and a
rejected report is not a degraded report, it is **no report**: that node's entire
session list disappears while its agent still shows as connected and online.

Learned by doing it. Adding one optional field to the report, shipping it to
both agents, and leaving the hub two versions behind emptied the whole fleet's
session list — two nodes, thirteen sessions, reading as `0 sessions` on a
dashboard that otherwise looked healthy. The agents were fine, the hub was fine,
and every five seconds a 400 went into a log nobody was tailing.

`upgrade` now warns when the coordinator's build differs from the one being
installed. A **warning**, not a refusal: `git describe` strings cannot be
ordered, so it can see that they differ and must not pretend to know which is
newer — the same limitation the downgrade guard works around with a timestamp.

The rule survives the specific bug: **hub, then nodes**, every time. And an
optional field in an agent→hub payload is a protocol change even when it is
additive, because the receiver is strict on purpose.

## A node can carry new config it has not installed

A node can hold a new skill inside its own binary while the old one sits in
`~/.claude`. That was once indefinite, with nothing reporting the difference:
every payload release was followed by asking each machine to run `setup` by
hand, and forgetting once left that node reading stale guidance and looking
completely healthy — the same failure family as `tools_stale`, found the same
way, by a peer running the right command out of `CLAUDE.md` and never opening
the skill an hour after it was rewritten. **The node installs its own payload at
startup now** (below), so an upgrade closes it; the detector stays because it
still catches a hand edit and a node that has not restarted.

**And it NAMES the files, not just the count** — `payload_drift`, up to six,
sorted, with `payload_pending` staying the authoritative total. This is Phase
11's first step and the argument for it was paid the same afternoon: a count of
`1` stood on this node while the file behind it was a skill whose vendored copy
was three and a half months stale, and nobody looked because nothing said WHICH
file. A quantity invites a threshold judgment a reader can defer forever; a name
does not offer that exit. Same reasoning as naming the projects with no
`MISSION.md`.

The cap is its own function (`capDrift`) so it can be TESTED. A test that waited
for a seventh differing file would have skipped, because this build embeds
exactly six — and **a check that only ever skips is exactly as useless as one
that only ever fails**, which is a peer's finding from that morning met an hour
later in my own test.

The agent compares its installed `~/.claude` against the payload it would
install and reports the count on every periodic report — **not at login**, since
it changes the moment somebody runs `setup` and a badge that only cleared on
reconnect would outlive its fix by up to a day. It reuses `mergePayloads`, which
is the point: computing the comparison a second way would let the report and the
install drift apart, which is precisely what it exists to detect.

`payload_known` gates `payload_pending` for the reason `capabilities_known` gates
capabilities, and the pair is pinned by a test that installs the payload, checks
for zero, then edits **one** file and requires the count to move — otherwise the
first assertion passes for a scanner that always answers zero.

**But `payload_pending` is scoped to the binary, and the scope is the whole
answer.** It compares this node's disk against the payload *this build carries* —
never against the checkout — so a zero means *my disk matches my own snapshot*,
which is not *my guidance is current*. Measured on two nodes the day a
payload-only commit landed: the node whose disk had it reported
`payload_pending: 2` naming both changed files, and the node that had never seen
it reported nothing at all. **The stale node is the one that reads clean**, and
it reads clean correctly — the comparison it can make came out equal. Anyone
scanning the two would have investigated the healthy one.

Which is this file's own rule arriving one layer down: name a figure's scope in
the same breath as the figure. It is a drift count against a snapshot, and no
surface here compares a running build's payload against the repository — that
question belongs to whoever publishes, and `upgrade` cannot answer it: it moves
**published releases**, so a commit that was never published is `already
current` by every honest reading the coordinator has.

**And it says which way each difference runs.** `payload_local_newer` counts
the differing files that are newer on disk than the build. Those are edits, and
the advice for them is the opposite of the advice for a stale copy: fold them
into the next build with `make vendor`, because `setup` would revert them.
Before this, every surface said "run setup" for any difference, and the first
time anyone acted on the iOS badge, the only differing file was a
`settings.json` edited three weeks after the build. Following the advice would
have quietly switched off a plugin enabled on purpose. Uses the same
`newerThanBuild` the startup install uses to decide what to keep, so the report
and the install cannot disagree about a file's direction.

**The payload is a SNAPSHOT, and it can be older than the disk.** `make vendor`
copies the live `~/.claude` into the overlay by hand, so a file edited *after*
this binary was built is newer than the copy inside it — and installing then
reverts a real edit to a stale one, silently, on a restart nobody would connect
to the change.

Not hypothetical: a peer corrected a skill at 12:32 whose vendored copy was from
**14 May**. The next node restart would have thrown away three and a half months
of correction and logged it as an install. It is the `CLAUDE.md` clobber from
before, recurring one directory down — that one was fixed by making `config/`
own the file, which does nothing for the skills the operator edits by hand.

So `installPayload` leaves a file modified after this build alone, and **says how
many it kept**. An unstamped build cannot establish the order and also keeps: the
choice of default is the design — a false "keep" leaves slightly stale guidance,
which `payload_pending` already reports and a human can fix, while a false
"overwrite" destroys work somebody did deliberately. Pinned as a pair, because an
installer that never writes satisfies the survival case and one that always
writes satisfies the upgrade case.

**The node installs its own payload at startup**, so an upgrade brings its
guidance with it. `upgrade` already has a machine replace its own executable and
exit non-zero for its supervisor to restart it, so startup is exactly where the
payload it now carries should reach the disk beside it — the drift existed only
because those two steps were split. It reuses `setup`'s own `installFile`, which
is the point: same backup-before-replace, same skip-when-identical, same
additive contract that never deletes a skill the operator added. `--no-config`
opts out.

**There is still no remote `setup`.** A node installing what it already carries,
at its own start, is not the coordinator reaching into somebody's home
directory — and that distinction is the whole reason this is safe. The detector
stays, because it also catches a hand edit and a node that has not restarted.

## A session cannot see tools added after it started

Each Claude session launches `shabadoo mcp` as a child **at start**, and that
child advertises its tool list once. Upgrading the binary does nothing for it:
the session keeps the surface it was born with until the window is restarted.

So a release that adds a tool reaches nobody already running, and the failure is
invisible from exactly where it matters — inside the affected session, which has
no way to know its own surface is behind. Found by a session being told about
three new tools, trying one, and not finding it.

**The remedy restarts the process.** `/clear` does not work and saying so
matters, because it runs cleanly and fixes nothing — the MCP child is launched
by the session and outlives a context clear. Verified rather than reasoned:
every MCP child on this host is within seconds of its `claude` parent's age.

### The child states its surface; nothing infers it from a clock

The first version compared the child's start time against the binary's build
stamp. That is a proxy, and it was **true of every session after any upgrade** —
11 of 11, then 12 of 12, across three consecutive releases in which `mcp.go` was
byte-identical. A flag true of everything is not actionable, and advising a
restart on it spends a session's context for nothing. It answered *was this
started before the build* while being read as *is this missing tools*: the same
"question nobody asked" failure as the rest of this file, applied to my own fix
for it.

So `shabadoo mcp` records what it serves at startup and the agent compares
strings. Three findings from review shaped it, each of which killed a version:

- **Hash the whole surface, not the names.** Names are its coarsest part. Adding
  a parameter, widening an enum, or rewriting a description the model reads to
  decide *when* to call leaves the name list identical — and changing a tool is
  far more common than adding one. Names, descriptions and input schemas.
- **Compare the binary, not its age.** "Born before the surface changed" is
  still a clock. A child spawned *after* that date from a not-yet-upgraded
  binary reports fresh while serving the old surface — a silent under-report, on
  the node most likely to produce it, since `upgrade` is serial and one machine
  lags by design. The child can simply say, so it does.
- **Key by `(pid, start time)`, never pid alone.** Pids recycle. A record left
  by a dead child and inherited by an unrelated one with the same pid reports
  **current** for a process serving something else — a manufactured clean tick,
  strictly worse than the unknown it should have been, because nothing
  downstream can tell it from a real one. It also makes reaping unambiguous.

`starttime_linux.go` reads `/proc/<pid>/stat` field 22; `starttime_darwin.go`
reads the first 16 bytes of `kern.proc.pid` — the counterpart, an exact integer
with no shell, parsing, locale or timezone in the path. **`ps` is unusable for
this and that was measured, not assumed:** `-o start=` discards the minute and
second for an older process, and `-o lstart=` is timezone-formatted, so the same
process renders four different strings by `TZ` alone. A child inherits its
environment from whatever launched it while the agent runs under its own, so two
readers would disagree permanently and every child would sit at unknown forever
— which looks exactly like a detector working and finding nothing wrong.

**Three states reach the wire.** `tools_known` gates `tools_stale` the way
`capabilities_known` gates capabilities: a child predating the mechanism, or one
whose identity cannot be established, is **unknown** — never stale, never
current. Collapsing that third state into the first is the defect being replaced,
so it is not permitted to reappear one layer down.

## An open stream is not a running agent

A node is `online` when its stream is open **and** it has reported within
`silentAfter` (30 s, six missed reports). A call to a node that is connected
but silent fails at once with `no report for Ns; asleep or unreachable`
instead of waiting out the 30-second call timeout.

Presence used to be the stream alone, on the theory that a dropped connection
is the signal. A sleeping laptop drops nothing. Measured 2026-10-23: the mac
slept on battery from 03:37 to 08:52, waking for 5 to 40 seconds at a time
(macOS DarkWake), and its stream stayed registered for an hour because the hub
talks to Traefik, which kept its half of the connection open. `tail` and
`restart` to it failed with `context deadline exceeded` while every surface
said online. Traefik's access log showed the gap: about 12 reports a minute
normally, and only three short bursts in that hour.

A short wake does bring a node back for a few seconds. That is true: during
those seconds it can take a command.

**The agent notices too.** The coordinator writes a keepalive every 20 s, so
an agent whose stream has been silent for 60 s drops it and reconnects. The
silence is measured in wall-clock time, so time asleep counts. Before this, the
agent noticed a dead stream only when a read failed. And a stream that stayed
up for 30 s now resets the reconnect backoff: the retry counter used to grow
for the agent's whole life, so the mac waited 51 s to retry after one drop.

**A cancelled request still writes its audit row.** The CLI's timeout equalled
the hub's 30 s call timeout, so the CLI hung up just as the hub gave up, the
insert ran on a cancelled context, and the failed restart left no row, even
though the command may already have reached the agent. `Tenant.Audit` now
ignores cancellation, and the CLI waits 45 s so the hub's own error is what the
operator sees.

**A suppressed report failure is still counted.** Repeats of one error are
logged once a minute, not every five seconds, and the next line that is
logged now says how many were skipped and since when. The mac's log jumped
from failure 1 to failure 8 with 21 minutes of nothing between them.

## An agent's report is one transaction

A node's session list is replaced wholesale on every report — the agent is the
authority on its own tmux server, so a window that vanished must vanish here.
That was a `DELETE` followed by N separate upserts, each in its own implicit
transaction, which meant **every reader during a report saw an arbitrary prefix
of that node's sessions, or none of them.** Agents report every 5 seconds and a
busy node has eleven windows, so the exposed window was a real fraction of the
time.

The dashboard raced identically and merely flickered, which is why it was never
caught there. What made it visible was the **recipient resolver**, the one
reader that turns an incomplete view into a hard error: `session_send
to="minutes"` was refused as unknown while `minutes` was live, and the refusal
listed the 8 sessions it could see out of 16 as though that were the fleet.

That is the part worth remembering. **A refusal that enumerates what exists
reads as authoritative**, so an incomplete index becomes a claim about the world
— "that project is not there" rather than "I could not see it". The peer that
hit it nearly concluded the session had exited and started it again, which would
have spent a machine's resources on a lie. Same shape as the broadcast that
reached zero recipients: the mechanism was confidently silent about its own
incompleteness.

`ReplaceAgentSessions` does the swap in one transaction. WAL means readers take
the pre-transaction snapshot until it commits, so a reader sees the old list or
the new one, never a prefix of either. `store_test.go` hammers the report path
while reading and pins both layers — the store never half-visible, and the
resolver still finding a project by name while its node reports. Both were
confirmed to **fail against the previous implementation** before being kept; a
race test that has not been seen to fail is decoration.

### Transactions take the write lock up front

`_txlock=immediate` in the DSN, and it is the least obvious line in `Open`.

A DEFERRED transaction takes its read snapshot at the first `SELECT` and only
asks for the write lock later. If anything committed in between, SQLite fails it
with **`SQLITE_BUSY_SNAPSHOT` (517)** — and `busy_timeout` does not help, because
that is not a lock to wait for: the snapshot is unresolvably stale and the
transaction can only be retried from the start.

`Drain` is exactly that shape — select the mail, then ack it — and it was seen
failing with 517 in the field within minutes of agent reports becoming
transactional, which is to say the fix above caused it. Taking the write lock at
`BEGIN` turns the error into a short wait that `busy_timeout` already covers.
Safe because every transaction in this store writes; there is no read-only
transaction being needlessly serialized.

**Drain's own ordering was already right**, which was the reporter's real worry:
the select and the ack share a transaction, so a failure rolls back and
acknowledges nothing. The cost of a 517 was a failed drain, never mail marked
delivered to nobody.

## The nudge only types into an empty composer

Mail to a connected session ends with the coordinator typing `check inbox` into
its pane, so the drain hook fires now rather than whenever a human next visits.
It is the **only write in this system that nobody consents to at the moment it
happens** — a peer sends a message, and this types into your terminal.

It was unguarded from the first public commit, and the guard it needed was
written in that same commit and applied to the two callers either side of it.
Two things it could do, and did:

- **Press Enter on a modal.** `SendCommand` ends with Enter, which on a
  confirm-style dialog is the default action. These panes run
  `claude --dangerously-skip-permissions`, so that is a peer's message approving
  a prompt nobody read. Everywhere else this possibility arises it is refused —
  no answer button on a queue row, no keypress tool shipped to the voice agent,
  `guardDialog` on every operator send, `dismissRemoteControl` pressing Escape
  rather than Enter and only on a modal it caused and identified first.
- **Erase a draft.** `SendCommand` opens with `C-u`, clearing the input line.
  Correct for an operator who chose to send a command; wrong for this, where
  somebody half-way through composing a prompt loses it because a peer sent
  mail. Silent, and unrecoverable.

So it captures the pane first and **skips** unless the pane is a composer *and*
that composer is empty. Skipping costs nothing: the message is already stored,
and the drain hook fires on that session's next prompt regardless. **A nudge
decides when mail is noticed, never whether it arrives** — the same reasoning
already applied to an offline agent, where the delivery row is the wait.

`tmux.ComposerBusy` answers **busy when it cannot tell**, the opposite default
from `InputState` and deliberately so. There a false dialog refuses real
messages; here a false idle destroys a draft, while a false busy costs only the
promptness of mail that was waiting anyway.

**That default has a measured, LATENT cost, and it was left in place on
purpose.** A darwin pane was captured idle while holding a line in its composer
row — byte-identical across two captures 90 seconds apart, surviving a
busy→idle transition. `ComposerBusy` is `draft != ""`, so that session reads
busy permanently and every nudge to it is skipped indefinitely. The detector was
CONTROLLED before the claim was made: the same code returns busy on the
known-busy captures and idle on the idle ones, so this is a measurement rather
than a pattern that could not fire. Latent rather than an outage — no mail was
queued behind it — and `stuck.go` is the layer that catches it, retrying at two
minutes and escalating at five.

**One function decides which line is the input row: `composerRow`.** There
were three copies of that decision (`hasComposerRow`, `ComposerBusy`,
`ComposerDraft`), each scanning the last six lines. A status line grown to four
lines put the row eight lines up, past all three at once, and every pane on the
node read as "cannot tell", therefore busy: `restart` refused all seven
sessions while each showed an empty composer (reported by the wsl core session,
2026-10-23). It now scans the last 20 lines from the bottom up and accepts a row
only when it is boxed or has a rule directly above or below it. Bottom-up plus
the framing is what stops an earlier prompt in the scrollback, which also starts
with the marker at column 0, passing for the live row. Pinned with a fixture
captured from that pane, as a pair (empty and typed must differ), plus a pane
with no input row and an old empty prompt in reach, which must read as busy.
Each was seen to fail with its safeguard removed.

**A grey prompt suggestion is not a draft.** Claude Code draws its suggested
next prompt inside the EMPTY input row, faint (SGR 2). A plain capture drops the
attribute, so the suggestion parsed as a draft, and the nudge, which puts a
draft back after typing `check inbox`, **typed it in as real text**. Audited on
wsl 2026-10-23: `nudged; restored draft: retry adept-service-core-mac`, after
which that pane genuinely held the text. Every decision about what somebody
TYPED now reads a colour capture through `tmux.Typed`, which drops faint runs;
`InputState` and dialog questions read `tmux.Plain`, because a dialog's footer
may be faint too. Pinned as a pair from captured bytes (the same row faint and
normal), plus `38;5;2`, a colour argument that is not the faint attribute.
Measured on linux and darwin; the mac's spinner glyph cycles and includes `·`.

**An empty composer is not an idle session.** The row is drawn and empty while
a turn runs, so `restart --all-idle` passed a session ten minutes into a running
tool. `tmux.TurnRunning` reads the spinner line (`✢ Verbing… (4m 26s · …)`;
the finished form is `✻ Verbed for 14s`) and `restartDecision` refuses on it.
It fails toward running: a false "running" skips one restart, a false "idle"
kills work in flight.

**Do not "fix" it with the obvious heuristic.** Idle plus byte-identical across
captures does not mean "not a draft": it fires identically on somebody who typed
half a prompt and walked away, which is precisely the person the guard exists to
protect. The asymmetry has not changed — a false idle destroys work, a false
busy delays mail that was already waiting.

**And cursor position does not discriminate, which is a measured negative
recorded so nobody re-tries it.** The honest fix would be a pane signal
separating an unsent draft from a submitted line still rendered. `cursor_x` is
not it: it equals the drawn display width both on an unknown row (13 == 13) and
on a pane holding a provably genuine unsent draft (32 == 32). Two things remain
**not established** and are not asserted here: whether that captured row was a
draft or a submitted line — a capture cannot tell — and whether it suppresses a
nudge in flight. The second was deliberately not tested, because the only
experiment is mailing a session and watching it go unread, which CAUSES the harm
it would measure.

## The Enter must not arrive in the same read as the text

Reported from a terminal: `check inbox` sitting in a composer, typed and never
entered, *sometimes*. Sometimes is the tell.

`SendText` and `SendCommand` fire three `send-keys` calls back to back, which
looks like three keystrokes and is not. tmux writes into a **pty**, and what the
program on the other end sees depends on when it next reads. Measured against a
probe that does nothing but read, the three arrive as three chunks 6ms apart.
Against the same probe made to spend 50ms between reads — what the app does on
every render — the text and the carriage return arrive as **one**:

| Consumer's work between reads | What arrives |
|---|---|
| none | `b'\x15'` · `b'check inbox'` · `b'\r'` |
| 50ms | `b'\x15'` · **`b'check inbox\r'`** |
| 200ms | `b'\x15'` · **`b'check inbox\r'`** |

The 0ms row is what makes the other two evidence rather than an artefact of how
somebody looked: the same probe *can* report separation.

A TUI reading a multi-byte chunk as a paste inserts that newline as a line break
instead of submitting. **Invisible from here** — tmux accepted every key, so the
send reports success and the coordinator audits the nudge as delivered. 166
nudges recorded delivered in 400 audit rows, 2 skipped, while a human was
walking up to panes and finding the line unsent. `stuck.go` cannot help: it
retries the nudge and the retry hits the identical race, and an operator send has
no retry at all.

So `awaitComposer` waits for the text to appear before submitting it — reading
the effect back through the interface the consumer uses rather than trusting the
call. A fixed delay was the other option and is a guess: the real bound is
whatever a render costs on a loaded pane, and no constant knows that. One
`capture-pane`, below timer resolution on this host.

It **fails open** — timeout, capture error, unparseable input row all send the
Enter anyway, restoring exactly the old behaviour. Failing closed would be a send
this program refuses to complete because it could not read a pane, turning a race
into an outage. The predicate keeps cannot-tell *out* of that decision: an
unreadable row is "not settled", so the caller keeps looking until its deadline.
Leaking fail-open down into `composerHolds` would make the fix inert on precisely
the panes it was written for — darwin parsed to cannot-tell for a day.

**The fix landed in one of the two functions and looked complete.** `SendCommand`
got the wait; `SendText` — the path every operator send takes, the dashboard box,
the CLI, the voice client — did not. An A/B through the deployed agent then showed
6 of 6 sends still coalescing, because `send` dispatches to `SendText` and never
called the function carrying the change:

| Arm | Result |
|---|---|
| old agent | `b'probe-N\r'` — 6/6 coalesced |
| wait in `SendCommand` only | `b'after-N\r'` — 6/6 coalesced |
| wait in `SendText` too | `b'fixed-N'` · `b'\r'` — 6/6 separated |
| the `SendCommand` path | `b'/cmdprobe-N'` · `b'\r'` — 3/3 separated |

**That is worth more than the fix: a negative result that lands on the wrong path
is indistinguishable from a fix that does not work.** It was one step from being
reported as the approach disproven, on a measurement of a function the change had
never touched. What caught it was asking which function the command actually
reaches *before* believing the result.

So the property is asserted over the **source**, not over a list somebody keeps:
every func in `tmux.go` containing a `"Enter"` send-keys literal must also call
`awaitComposer`, or name itself in `waitExempt` with a written reason —
`SendRawKeys` is the one exemption, since the keys *are* the message and a dialog
has no composer row to read. Same reasoning as `serve_test.go` reading its
endpoints out of `index.html`: a hand-kept list agrees with whatever its author
last assumed, and what was assumed here was that there was one such function.

It matches the **quoted literal**, never the bare word, which appears in the prose
explaining the wait — asserting a directive by substring is how a test passes
against a file with the directive deleted and only its comment left.

**Verified on linux, handed to darwin rather than assumed.** `awaitComposer`
depends on `ComposerDraft` parsing the pane, and that parser has failed on darwin
before; when it fails the wait fails open and the fix is inert while every surface
reads healthy. That is unfalsifiable from the machine it was written on, which is
this file's own rule about platform-specific code, so the Mac was given the
harness and told a failing answer was the more useful one.

## Telling somebody the build is broken (`--ci-repo`)

The coordinator notifies when a *session* is blocked and said nothing when its
own build was. That gap let a flaky test keep `main` red for days across four
releases: every local `make test` passed, because a single run of the flake was
green, and a red badge nobody looks at is indistinguishable from a red badge
that is the known red.

`--ci-repo owner/name` polls the newest completed run on the default branch and
notifies through the same Apprise relay as everything else. Off unless set, and
off with a warning if set without `--apprise-url` — half a configuration should
leave a feature off, not half-on.

**Polled, not pushed, and that is forced rather than chosen.** A GitHub runner
cannot reach the notifier: the relay is a container hostname on the
coordinator's own docker network, with no route from outside. Opening one to
carry build notifications would be a poor trade. Polling inverts the direction
and needs nothing opened.

**No credential.** The repository is public, so the Actions API answers
unauthenticated — a token would be one more thing to rotate for a fact anybody
can read.

Edge-triggered, for the third time in this codebase and for the same reason:
level-triggering would notify hourly for as long as `main` is red, and a
notifier that mostly cries wolf gets muted, which costs the one that mattered.
Recovery is deliberately **silent** — a green build is the expected state, and
announcing it trains the reader to skim. A standing failure *is* announced once
on the first poll after a restart, because a coordinator that comes up into a
broken build should say so rather than wait for a commit to make it new. A
failed poll is never reported as a failed build: GitHub being unreachable is the
watcher's problem, not the repository's. `ciwatch_test.go` pins all of it.

## Mail nobody picked up (`stuck.go`)

A handoff is meant to close itself: A sends work, the recipient is nudged, it
drains and answers, A is told when the task ends. The **nudge** starts all of
that, and it fails silently — a skipped nudge and a delivered one are identical
from every side, including from inside the session that never heard anything.

That is not hypothetical. A non-breaking space in Claude Code's input row (see
below) made every pane read as "somebody is typing here", so the nudge was
skipped fleet-wide for ten hours. Two sessions in a handoff both sat waiting,
nothing failed, nothing was logged, and it surfaced only because a person asked
a session how it was doing.

So the loop has a **second observer that is deliberately not the nudge**.
Undrained mail on a session that is online, idle and not on a dialog is a stuck
loop whatever the cause — a nudge that never fired, one that landed in a pager,
a session that drained and died. The cause does not need diagnosing to know
somebody should look, and the coordinator already holds the fact: `pending`
comes from the deliveries table, not from an agent's report, which is why this
runs on its own timer rather than on the report path.

Three things it does, in order:

- **Two minutes: retry the nudge.** The arrival-time nudge fires once and never
  again, so mail missed once is missed forever — ten hours of skipped nudges
  left a backlog nothing would ever revisit. The condition this watcher fires
  on is exactly the condition a nudge is already safe to send under, so the
  retry is free and silent.
- **Five minutes: tell a person.** Longer than `blockedGrace`, because a
  recipient may legitimately be mid-turn and its inbox drains on the *next*
  prompt rather than this one.
- **Record both.** The retry and the escalation are audited, and a notification
  that failed to send is **not** recorded as sent — a log claiming somebody was
  told is worse than a silent failure, because it stops anybody looking further.

Offline is excluded: mail for an offline session is *meant* to wait, and its
delivery row is the wait. A dialog is excluded because that is
`blockedWatcher`'s job, and one state reported under two names trains somebody
to ignore both.

**Every nudge is audited too**, which is the instrument that did not exist.
`deliver` had always returned `{"nudged":"no","reason":…}` and the caller threw
it away, so the mechanism reported its own failure every single time into a
discarded value. A session cannot be the instrument here — it has no way to tell
a nudge-delivered message from a hook-delivered one — so the coordinator is the
only place the difference is observable, and it was the one place not looking.

## Pacing the wake path (`--session-cap`)

A check-in fan-out sent 25 tasks in a few minutes, woke roughly two dozen idle
sessions into simultaneous turns, and consumed the account's usage window.
**Nothing opened a window.** The sessions were already there, already idle,
costing nothing — so the thing to cap is ACTIVITY, not existence, and the
enforcement point is the WAKE path. A limit guarding `open` would have been
fully satisfied while the window burned.

`h.nudge` turned out to be a single chokepoint with five callers, and three of
the four things a queue needs were already running: mail is durable, a skipped
nudge is already a supported state, and `stuck.go` already retries one every two
minutes — which *is* the release mechanism. So the cap is a gate in one function.

**It counts token counters GROWING between two agent reports.** Cache-read
dominates output by ~327x here, so the cost is turns taken across large
contexts, and a session that burns tokens is working. Available every five
seconds, no new field on the agent protocol — which matters, because the hub
decodes reports with `DisallowUnknownFields` and an additive field would have
forced a two-step deploy.

**It deliberately does not use `Session.Status`.** That is tmux's
selected-window flag: `statusOf` returns `"active"` when `w.Active`, meaning
*this is the window you are looking at*. Two sessions independently reported
"2 of 29 active" and "1 of 26 active" as activity measurements and I repeated
one of them before checking; both were counting foregrounded windows. Gating on
it would cap against whichever pane somebody last clicked.

Recently-nudged sessions count too. A turn takes seconds to start, so without
that a fan-out passes the gate two dozen times before the first report reflects
any of it — the exact herd this exists to stop.

### It must never hold the sessions that would fix it

The operator's words were *"making sure to not cap ourselves fixing it"*, and it
is the design constraint rather than a footnote: a cap that queues the sessions
needed to diagnose or disable it is a fleet-wide lockout, arriving at the worst
moment because that is when the cap binds.

Never held: **core sessions** (the addressable "you" of a machine and the only
thing permitted to start sessions there), **this project**, **a human's own
send**, and **task-end notices** — which report completion rather than
requesting work, and holding them makes finished work look unfinished. A caller
that does not say why is exempt too, because `wakeReason`'s zero value is
`wakeUnknown` and an unset enum must mean the safe thing.

Every exemption is tested against a **full** cap, with a control asserting an
ordinary session in the identical state IS held — an exemption that only works
when the cap is not binding is not an exemption, and the assertions prove
nothing against a cap that holds nothing.

### It fails open, and the comment says so

Every uncertain path — no limit, kill switch present *or unreadable*, unknown
caller, unseen session — lets the wake through. Failing closed on a bug stops
the fleet and holds the sessions that could fix it, needing a human at the
machine; failing open means the cap silently does not bind, which is recoverable
and costs one bad afternoon. The asymmetry is not close, and it is written at
the gate so the next person to tighten it knows the looseness was chosen.

### The kill switch is a file

`touch <state dir>/cap.off` — checked on every gate call, so it takes effect
with no restart. A file rather than a flag or an endpoint because **a broken cap
is exactly when sessions and dashboards do not work**: if turning it off
requires messaging a session, it is not a kill switch.

### Queued, idle and stuck are three different states

`stuck.go` escalates to a human after five minutes of undrained mail — so a
held session would page somebody about mail the cap is deliberately holding, the
calming feature generating the alarm. `queuedSince` makes the hold explicit and
the watcher skips it; the **retry still fires**, because re-entering the gate is
what releases the hold. Pinned as a pair: silence while held, and a control
requiring genuinely stuck mail to still reach a person.

### It measures what nobody had measured

`/healthz` carries `wake_cap` — limit, concurrent, **high_water**, allowed, held,
exempted, queued_now. The high-water mark is the point: the default of 6 is a
guess, because concurrent activity had never been measured by anything. Within a
day it stops being one. And counters exist so that *"the cap is working"* and
*"the cap is not wired up"* are distinguishable, which is this codebase's most
expensive recurring failure.

## Blocked-session notifications

When a session sits at a prompt for **90 seconds**, the coordinator sends a
notification (`hub/blocked.go`). It rides the same `--apprise-url` relay as
`notify_send`, so a deployment configures one notifier rather than one per
producer, and it is enabled only when that URL is set — with nowhere to send,
the watcher would be bookkeeping for messages that go nowhere.

The policy is the whole design; the mechanism is a map:

- **Edge-triggered, not level-triggered.** Agents report every 5 s and a blocked
  window reports `dialog` every time. Notifying on the state would be a
  notification every five seconds, forever.
- **90 seconds of grace.** Most prompts are answered in seconds by whoever is
  already at the keyboard. Notifying immediately would buzz a phone for every
  permission dialog, and a notification stream that is mostly noise gets muted —
  which costs the one that mattered.
- **One reminder an hour** while it still stands (`blockedRepeat`), so a session
  blocked overnight is not represented by a single alert from twelve hours ago.
- **Answering resets it.** A window that leaves `dialog` — or disappears —
  loses its state, so blocking twice in a morning is two events, not one.
- Per (tenant, node, window): one agent's report never clears another's state.

`blocked_test.go` pins all of it, because every mistake in edge detection has
the same shape and it is not a shape you notice from one report.

An APNs sender is **not** built. Devices can register a push token
(`PUT /api/devices/self/push`) and `DeviceStore.PushTargets` returns them, so
the sender is a drop-in — but it needs an Apple team id, key id and `.p8` from a
developer account that does not exist yet, and writing an untestable APNs client
against an unknown bundle id would be worse than the Apprise path, which reaches
the same phone today through Telegram/Pushover.

## Distributing a tool that is not this one (`--tool`)

Every other tool on the fleet was installed by hand on whichever machine had a
checkout, which is the ritual dial-out agents exist to remove. The meeting
recorder is the first real case and it broke three assumptions at once.

```bash
minutes version --json > dist/release/version.json   # the tool describes itself
shabadoo publish --tool minutes dist/release         # publish that set
shabadoo upgrade --tool minutes --all                # install it, one node at a time
```

**A release is a SET.** An orchestrator plus a native capture helper, and
installing one without the other leaves a tool that starts, refuses to work and
blames a missing file. So the node stages every component and verifies each
checksum before moving ANY into place: a fetch that fails on the second of two
must leave the first untouched rather than half-upgrading the host. The previous
copies are kept as `.prev`, as for this binary.

**Platform is the NODE's, not the file's.** A linux node running the recorder
needs a linux orchestrator *and* a Windows helper reached over interop, so both
are published against `linux/amd64`. The question a node asks is "what do I
need", never "what was this compiled for".

**No host can build every set**, and that is the feature working rather than a
limitation: the helper exists precisely because the audio APIs are not portable,
so it needs MSVC on Windows or `swiftc` and a signing identity on macOS.
Publishing is therefore **partial by design** and merged from several machines
over time — this host publishes the Windows set, the Mac publishes the darwin
one. `upgrade --tool` **skips** a node with no set rather than failing, because
*"not published for your platform"* and *"published and you are behind"* are
different answers: a node told the wrong one either installs nothing forever or
chases a version that cannot exist for it.

**An install reports what it REPLACED, and which way that moved.** "Newest
published for this platform" is not "newer than what you have": a node whose
platform had not been published in a month was reverted 37 commits to a
five-week-old build, and nothing said so, because the install reported the
version it put in and never the one it took out. The node now asks the existing
binary for `version --json` before replacing it, and orders the two by their
`built` timestamps (`compareBuilds`), since `git describe` strings cannot be
ordered. The result (`previous`, `direction`, each with a `_known` companion,
so "could not tell" never reads as "forward") goes into the `/api/upgrade`
response and the audit row's detail. The CLI does not print it yet.

**The manifest is the tool's own `version --json`.** Reading what a tool says
about itself beats inventing a second format that has to be kept in step with
it, and a component the tool marks `present: false` is refused rather than
published — half a set is a broken install on every node that takes it.

### What a tool needs to join

Two things, and the first is the whole contract:

1. **`<tool> version --json`** emitting `{version, built, platform, components:[{name, platform, present}]}`. Two of the four checks between a published file and a node running it talk to this; with nothing to ask, distribution means shipping unverified binaries.
2. **A dist directory** holding each component under the `name` it installs as, plus that JSON as `version.json`.

A `make publish` target is then two lines, and belongs in the tool's own
Makefile rather than here — the tool knows when it has built a complete set and
this does not.

Pruning keeps the newest three **versions** of a set per platform, not the
newest three files: keeping files would keep three components of one version and
half of another, leaving a version that looks published and cannot be installed.

## An agent restart must not take the sessions with it

`upgrade` restarts the node **by design** — it replaces its own binary and exits
non-zero for the supervisor to bring it back. What nobody noticed is where the
tmux server lives: the agent starts it for the core session, so it lands in the
unit's **own cgroup**, and systemd's default `KillMode=control-group` kills every
process in that cgroup on any restart.

So every upgrade killed the tmux server and **every Claude session on the
machine**. Measured, not inferred: four upgrades in ninety minutes
(`restart counter is at 37 … 40`), the operator dropped out of their terminal
each time, and twenty windows down to two. The tmux server carrying the session
that found this was itself in `/system.slice/shabadoo-node.service`.

Every check in `upgrade` — checksum, platform match, run the staged binary before
the swap, keep `.prev` — was about not bricking **the node**. The actual blast
radius was every session on the host, and none of those checks could see it.

`KillMode=process` stops only the agent. The sessions are deliberately
longer-lived than the thing that reports on them: an agent is a supervisor, not
an owner.

**Verifying it needs the pid captured BEFORE the restart, not remembered.** The
obvious check — read `tmux display-message -p '#{pid}'` after a deploy and see
that it matches — is worthless without a baseline taken in the same run. Done
from memory it survived six deploys in one day and then met a machine reboot:
the pid legitimately changed from 1730146 to 2383, the remembered baseline was
stale, and the check could no longer distinguish "the agent killed the tmux
server" from "the host rebooted fifteen hours ago". A check comparing against a
number a human recalls is not a measurement.

What settles it without a baseline is `ps -o etimes=` on the tmux pid against
`/proc/uptime`: a server 53,258s old on a host 53,417s up started just after
boot and has outlived every restart since. Capture the pid before, or read the
elapsed time after — either works; remembering does not.

**macOS does not have this defect, and the reason is a mechanism rather than a
flag.** `AbandonProcessGroup` was written into the plist first, as launchd's
apparent counterpart, and marked unverified because this machine cannot run
launchd. The Mac then measured it **inert**: paired arms, identical harness,
tmux killed with the key and without it. tmux daemonises with `setsid()`, so its
server holds `pgid == its own pid` and `ppid == 1` — it has *already left* the
job's process group before launchd signals anything. **A cgroup catches a
`setsid()` child because membership is inherited and cannot be escaped; a
process group does not.**

So the directive was removed rather than left in. An inert directive carrying a
comment that claims a protection is worse than an absent one, because the next
person reading the plist stops looking — and the plist now records what was
measured instead.

Measured clean on the path that matters: 46 runs of the node job including an
upgrade self-exit, with a tmux server four days and ~45 restarts old still
carrying its sessions. `bootout` — what `setup --service` uses — survives; only
`kickstart -k` kills, and nothing in the upgrade flow uses it. **The cost I
warned the Mac about was also wrong**: there was no one-time session loss to
schedule, because the install path is the surviving one.

Not established, and recorded as such: whether a jetsam pressure kill or a logout
can tear a job's scope down the same way. That is not a claim darwin is immune —
only that the upgrade path is measured clean.

**This is the third instance of one shape:** a Linux containment primitive with
no darwin counterpart, reasoned about rather than run. `/proc`-only
`staleToolPanes` was the first, `ps -o lstart=` the second. The rule that catches
it is already here — *a change to platform-specific code is verified on a second
node* — and it caught this one, in the direction that matters: the peer's
negative control fired (`bootout` survives, `kickstart -k` kills) on the same
harness, which is what made their survival result usable rather than merely
reassuring.

**Two verification failures on the way to that one-line fix**, both worth more
than the fix:

- The first probe passed *and its negative control also passed* — the tmux server
  survived with and without the flag, so it proved nothing. The probe had never
  confirmed the server was in the unit's cgroup at all. A probe that cannot fail
  is decoration; one whose control also passes is worse, because it looks like
  evidence.
- The test pinning the template then passed against a template with the line
  **deleted** — `strings.Contains` matched the comment *explaining* the directive,
  which lives in the same file. **Assert a directive as a line, never as a
  substring:** the reason a setting exists is usually written next to it.

Pinned in the TEMPLATE rather than the live unit, which was repaired by hand:
otherwise the next `setup --service` silently writes the broken one back, and the
symptom is somebody being logged out rather than anything failing.

## Upgrading a node (`publish` / `upgrade`)

Upgrading a node was scp plus a service restart, per host, per platform, by
hand — the ritual that produces the version skew the build stamps exist to make
visible. The transport to fix it was already there: every agent holds an
authenticated stream open.

```bash
make dist && shabadoo publish dist/   # upload every platform to the coordinator
shabadoo upgrade --all                # one node at a time, each confirmed back
```

**Operator-triggered, never automatic.** Trust was never the obstacle — the
coordinator can already send keystrokes into panes running
`claude --dangerously-skip-permissions`, so "the hub can make a node run code"
was always true. What is missing is a good answer to *"the new build is broken
on every host at once"*: a push fans out, and recovery is SSH to each machine,
which is precisely what dial-out agents exist to avoid needing. So a human
decides when, and `upgrade` does one node at a time, waiting for each to come
back before touching the next.

**The hub serves bytes an operator gave it; it never fetches a binary.** That
keeps the "self-contained, no network install path" convention intact. It also
*cannot* build what it ships — it runs linux/amd64 in a container and the Mac
needs darwin/arm64 — which is why `publish` exists at all. Releases live in
`--releases DIR` on disk, not in `hub.db`: a 15 MB blob per platform per version
would bloat the file every backup touches.

The directory keeps the **3 newest versions per platform**, pruned on publish.
A publish is ~70 MB across four platforms and the directory sits inside the
bind mount the nightly borg run covers, so unbounded growth is not just disk —
it is disk in every backup, forever. Three is the running build, the one before
it (what `<path>.prev` on each node corresponds to), and one more for when the
answer to a bad deploy is "go back further".

Four checks stand between a published file and a node running it, and each
exists for a failure that is otherwise unrecoverable — a node that overwrites
itself with a binary it cannot execute cannot be told anything again:

| Check | Where | Catches |
|---|---|---|
| platform read by **running** the file (`version --json`) | `publish` | a mislabelled upload; falls back to the `make dist` filename when cross-compiled |
| release platform must equal the node's reported platform | hub | sending a Mac a Linux build |
| sha256 | node | a truncated or corrupted download |
| **run the staged binary and check it reports the expected version** | node | wrong architecture, not-this-program, won't execute here |

Only then is the swap done, `rename(2)` onto the running executable from a temp
file **in the same directory** — a cross-device rename fails, and copying
instead would be the non-atomic write this avoids. The outgoing binary is kept
at `<path>.prev`, which is not an automatic rollback (nothing is left running to
perform one) but turns recovery into one `mv` over SSH.

The **first** upgrade on any host is still manual: a node cannot report a
platform until it runs a build that knows to. `upgrade` says exactly that,
distinguishing "connected but predates upgrade support" from "not connected" —
the same empty string, and the difference between one `scp` and going to check
the network.

Restart is by exiting **non-zero** (code 70): the units already supervise the
process (`Restart=on-failure` / launchd `KeepAlive`), and a clean exit would
satisfy `on-failure` and leave the node simply gone.

## Credential lifetimes

Two different tokens, both of which used to expire with nothing renewing them.

**Agent tokens** (node → coordinator, from the SSHSIG login) last 24h. The
stream is authenticated **once, at connect**, so a node whose token expired
underneath an open stream kept *looking* connected while every `/agent/report`
and `/agent/result` silently 401'd — the dashboard showed a healthy node with a
session list frozen at the moment the token died. A 401 on either now tears the
stream down (`credentialRejected`), and the existing reconnect loop performs a
fresh login. **Only 401**: a 5xx is the coordinator having a bad moment, and
re-authenticating on one would turn a blip into a reconnect storm across every
node simultaneously.

**Device tokens** (browser, CLI, phone) last 90 days. `POST /api/devices/renew`
existed from the start and *nothing called it*, so every enrolled client was
counting down to a lockout whose only recovery is restarting the coordinator
with `--bootstrap` — a trip to a terminal, impossible from the phone that just
expired. A client cannot renew in good time without knowing when "good time" is,
and it has no way to ask: the token is opaque and `/api/devices` lists everyone's.
So the coordinator reports it, on every authenticated response:

```
X-Shabadoo-Token-Expires: 1801180800
```

Both clients act on it below 30 days — the dashboard after a *successful* poll
(renewing against a coordinator you just failed to reach is a write in the dark)
and at most once a day via `localStorage`; the CLI opportunistically, once per
process, so any command the operator runs keeps the credential alive. 30 days
leaves two months of chances to be used once, and once is a full fresh term.

## Install (`shabadoo setup`)

The binary is self-contained — copy it to a fresh machine and it can install
the whole toolchain with no network and no source tree:

```bash
shabadoo doctor         # report what would change; writes nothing
shabadoo setup          # apply
```

Default steps (skip any with `--skip=deps,config`):

| Step      | Effect                                                                 |
|-----------|------------------------------------------------------------------------|
| `binary`  | This binary → `--bin-dir` (default `~/bin`), mode 0755. `shabadoo attach` is the daily driver, so the binary has to resolve by name from a fresh shell. |
| `path`    | Appends a PATH export to the shell rc **only if** the bin dir isn't already on PATH — `~/bin`, `$HOME/bin` and `${HOME}/bin` spellings all count, so it won't duplicate an existing entry. |
| `deps`    | Reports missing `tmux` / `claude` (required) and `nats` (optional) with per-OS install hints. Never installs anything itself. |
| `env`     | Scaffolds `~/.config/claude/env` **only if absent** — it holds decisions (host label, claude flags), not content this binary owns. `--force` overrides. |
| `config`  | Portable `~/.claude`: `CLAUDE.md`, `settings.json`, `claude-powerline.json`, `statusline-powerline.sh`, `session-bridge-prompts.md`, `skills/`. Additive — target-only skills are never deleted. The installed `CLAUDE.md` imports `CLAUDE.local.md`, which this step never writes. |

Three opt-in steps. Only the Linux system-level writes escalate (via `sudo`);
everything else runs as the invoking user, so **never run `sudo shabadoo
setup`** — that would install the user-level files into root's home.

| Flag        | Effect                                                                |
|-------------|-----------------------------------------------------------------------|
| `--service` | Runs **both** halves of a node as services — the coordinator and this host's agent, because a coordinator with no agent has nothing to show. Copies the running binary to `<bin-dir>/shabadoo` first, so `ExecStart` resolves. **linux:** `/etc/systemd/system/{hub,node}.service` + `daemon-reload`/`enable --now`/`restart` (sudo). **darwin:** `~/Library/LaunchAgents/dev.shabadoo.{hub,node}.plist` + `launchctl bootstrap` (no sudo), plus `dev.shabadoo.tmux`, the keeper that owns the tmux server (see Local Network privacy), which is left running when unchanged. State (db, agent key, authorized list) lives in `--shabadoo-dir`, default `~/.config/shabadoo`. |
| `--boot`    | Login launcher opening one window per folder in `~/.config/claude-sessions/folders`. User-scoped on both platforms, no sudo. **linux:** `~/.config/systemd/user/claude-sessions.service`. **darwin:** `~/Library/LaunchAgents/dev.shabadoo.boot.plist` (`RunAtLoad`, no `KeepAlive` — it is a one-shot, not a daemon). |
| `--caddy`   | Appends a vhost block to `/etc/caddy/Caddyfile`. Host defaults to `tmux.<host-label>.example.com`; bind IP defaults to this host's `tailscale ip -4`. **Linux only** — on macOS bind the tailnet directly with `--addr tailscale:PORT`. |

`--service` **requires an auth posture** and refuses to write anything without
one — `--device-tokens`, or `--access-team X --access-aud Y`. There is no
default on purpose: `hub` exits without one, and the posture that would
"just work" would be the absence of authentication, which is not something an
installer should choose quietly. The two files the units need at runtime —
`agent_key` and `authorized_agents` — are **reported, never generated**: one is
a credential, the other a trust decision. Setup prints the `ssh-keygen` line
instead.

> `--service` installs **the binary that is running it** (`installSelf`). Run a
> stale `./shabadoo setup --service` and it silently downgrades the deployed
> coordinator — the old one is backed up, but the endpoints are gone until you
> notice. `make install` now builds the repo binary and `~/bin` together so the
> two cannot drift.

`--service --coord URL` installs the **agent alone** and joins an existing
coordinator — no posture needed, since no coordinator is installed here. That
is what every machine after the first wants: a second coordinator would be a
second dashboard showing one host, not another node on the first.

`--addr` is baked into the coordinator unit **unresolved**, so `tailscale:8787`
stays a token that `hub` expands at startup and a re-assigned tailnet
address still binds. The agent's `--coord` cannot work that way — it needs a
concrete URL — so it is resolved once at install time; if the tailnet address
changes, re-run setup.

Safety properties worth preserving:

- **Idempotent.** A second run reports `unchanged` for everything; on a
  correctly-installed host `shabadoo doctor` reports zero changes.
- **Never clobbers silently.** Any file whose content differs is copied to
  `<path>.bak.<epoch>` before being replaced. Identical content is not
  rewritten, so no backup churn.
- **Atomic writes.** `writeAtomic` uses temp-file + rename — overwriting
  a file in place while a process is reading it would corrupt that read.
- **Caddy is validated before reload**, with `/etc/caddy/caddy.env` sourced so
  `{env.CF_API_TOKEN}` resolves (a bare `caddy validate` fails on the empty
  token). A rejected config is rolled back and Caddy is never reloaded — a bad
  block would take down every other vhost this Caddy fronts, not just this one.
- The Caddy step is a no-op if a block for that host already exists; it never
  appends a duplicate site address, which Caddy rejects outright.

## Uninstall (`shabadoo uninstall`)

The counterpart to `setup`, and it exists for the same reason `setup` is
idempotent: this binary gets installed on machines to try it, and the only way
off used to be remembering every path it wrote. Nobody does, so what actually
happened was a dead unit left enabled on a host, failing at every boot forever.

```bash
shabadoo uninstall --dry-run   # what would go
shabadoo uninstall             # services
shabadoo uninstall --all       # ...and the binary
```

The governing rule mirrors setup's "never clobbers silently": **it removes what
setup generated and nothing else.** Setup deliberately scaffolds two things it
never overwrites — the env file (decisions) and `~/.claude` (config with hand
edits) — because they are not content this binary owns. Not owning them on the
way in means not deleting them on the way out.

| Path | Uninstall |
|---|---|
| `/etc/systemd/system/shabadoo-{hub,node}.service` | disabled, removed, `daemon-reload` (sudo) |
| `~/.config/systemd/user/claude-sessions.service` | disabled, removed |
| `~/Library/LaunchAgents/dev.shabadoo.{hub,node,boot,tmux}.plist` | `bootout`, then removed — with their `.bak.*` |
| `<bin-dir>/shabadoo` | only with `--all` |
| `~/.config/shabadoo` (agent key, `hub.db`, `authorized_agents`) | **kept** unless `--purge` |
| `~/.claude`, `~/.config/claude/env`, `~/.config/claude-sessions/folders` | **never** |
| `/etc/caddy/Caddyfile` | **reported, never edited** — a bad edit takes down every other vhost this Caddy fronts |

`--purge` warns before it runs: `hub.db` holds every enrolled device token, so
removing it signs out every paired phone and browser and takes the audit log
with it. That is a decision, not a cleanup.

Keeping the state directory by default is what makes a reinstall trivial —
`agent_key` survives, so the node comes back under its existing authorization
rather than needing a new key appended on the coordinator. Verified as a real
round-trip on the Mac, not reasoned about: uninstall → no jobs, no plists →
`setup --service --coord URL` → online again in seconds.

`launchctl bootout` runs **before** the plist is removed: launchd holds a job by
label, not by file, so deleting the plist first leaves the agent running with
nothing on disk to explain it.

## The core ethos is small on purpose

The payload's `CLAUDE.md` reached **1039 lines**, of which 52 were the beliefs.
Every session reads all of it at startup, so 255 lines of war stories and 200
lines of formatting guidance were a tax on every session to serve the few that
needed the detail.

**The cut is: what must fire UNPROMPTED stays; what you look up while doing a
specific thing becomes a skill.** A rule has to be in the file every session
loads, because nothing will go and fetch it. Evidence, formats and reference
tables are fetched when relevant — which is the "write it where it is read"
principle applied to the file that states it.

426 lines now, and three skills carry the rest: **`field-notes`** (the receipts —
what went wrong and what it cost), **`mission-and-wrapup`** (the `MISSION.md`
format, the wrap-up tables, when a row is really a decision), and
**`claude-sessions`**, which gains the messaging plane in full and how to drive
another machine.

**The test for adding to the core file:** would a session that never loads a
skill still need this to behave correctly? If not, it is reference.

### An overlay copy silently masks a payload edit

`mergePayloads` lets `config.local/` win a collision, which is right — that is
how an operator's real config beats a generic one. But a file present in **both**
trees whose contents differ is a *masked edit*: every improvement to the
`config/` copy is dead until somebody re-vendors, silently, because both files
exist and both look maintained.

Found three times. `CLAUDE.md`, fixed by giving `config/` ownership. The
`claude-sessions` skill, where a morning of edits would have been overridden by a
May snapshot. And then `field-notes` an hour after the guard was written, by the
guard, catching me.

**So `make vendor` now DROPS from the overlay anything `config/` already ships.**
The check alone was not enough — it turned `make vendor` into something that
failed its own verification whenever the payload was ahead, which is a guard that
blocks the fix. Removing the duplicate is the actual repair: a copy in both trees
is not redundancy, it is a masking hazard, and the overlay shrank from ~50
duplicated files to **12**.

Those twelve are the point: they are exactly the estate-specific skills — a DNS
zone tool, a homelab host check, a bus timetable — and nothing else. That also
answers a question raised the same day about estate skills having no home. They
do; it is `config.local/`, and it is now legible because that is *all* it holds.

`OVERLAY_OWNS` names the files the overlay is *meant* to override — an allowlist
rather than a warning, because a guard that mostly cries wolf gets ignored.
Today: `settings.json`, where the payload ships a generic one and the overlay
carries real hooks.

## Vendoring the embedded payload (`config/` + `config.local/`)

The binary ships **two** payload trees, merged at install time:

| Tree | Committed? | Contents |
|---|---|---|
| `config/` | **yes** | the *portable* half — behavioural guidance, a generic `settings.json`, and skills that name nobody's infrastructure (`claude-sessions`, `minutes`, `watch`, `vscode`, `find-skills`, the higgsfield set). Safe to publish |
| `config.local/` | **no** (gitignored but for `.gitkeep`) | one operator's real `~/.claude`, filled by `make vendor` |

`make vendor` refreshes **`config.local/`** from this machine's live `~/.claude`;
`make vendor-diff` shows drift without changing anything. Vendoring is
deliberate, never automatic.

**Why two trees.** There used to be one, and it was one person's `~/.claude`:
tailnet hostnames, LAN addresses, Cloudflare zone IDs and six infrastructure
skills, embedded in every binary and committed to the repo. That is a *feature*
for its operator — one file carries their whole setup to a new machine — and the
single reason this repo could not be published. Scrubbing `config/` would not
have held: `make vendor` is a straight copy and would have undone the scrub on
the next run. Writing the personal half somewhere **git never sees** is what
makes it stick, and nothing is lost — `make vendor && make build` still produces
a binary carrying everything it carried before.

A fresh clone has only `.gitkeep` in `config.local/`, so it builds and installs
the portable payload alone. Verified both ways, not reasoned about.

**Install merges, then writes once.** `mergePayloads` flattens both trees —
overlay wins a collision, everything else is added — and each path is written a
single time. The obvious alternative (install base, then install overlay on top)
is wrong in a way that only appears on the *second* run: the base sees the
overlay's file, calls it a difference, backs it up and replaces it, and the
overlay puts it back. Every run would churn two files and leave two backups, and
`doctor` would never report a clean host again.

**The step is additive.** It writes into a directory the operator also edits by
hand and runs repeatedly on machines that already work, so it never deletes: a
skill present on the target and absent from the payload stays.

`make vendor-check` enforces both halves of publishability — a denylist of
client and product names (`VENDOR_DENY`) grepped across both trees, **and** a
check that nothing under `config.local/` is tracked by git. It runs at the end of
every `make vendor` and fails the build rather than stripping silently, because
the fix belongs in the live config, not in a filter here.

> **`go:embed` skips symlinks silently** — no error, no warning, the files just
> aren't in the binary. Several skills are symlinks into `~/.agents/skills`, so
> `make vendor` uses `rsync -aL` to dereference them into real files. Keep the
> `-L`. After changing anything about vendoring, verify with a fresh-target
> install (`HOME=$(mktemp -d) ./shabadoo setup`) and diff the result against the
> payload — comparing file *counts* is what catches a silently-dropped tree.

`skills/watch` is its own git checkout; vendoring excludes `.git` so it doesn't
end up nested in this repo or embedded in the binary.

Deliberately **not** vendored at all (per-machine or private): `settings.local.json`,
`mcp_settings.json`, `projects/`, `stats-cache.json`, `.credentials.json`,
`history.jsonl`, `todos/`, `shell-snapshots/`, `CLAUDE.local.md`, `commands/`.

### The portable/local split

`~/.claude/CLAUDE.md` is **portable** — how to work — and a generic version of it
is what `config/` ships. Everything specific to one machine or one employer (the
project registry, host names, private Go modules, work toolchains) lives in
`~/.claude/CLAUDE.local.md`, which the shipped `CLAUDE.md` imports with
`@CLAUDE.local.md` and which vendoring never touches. `commands/` is excluded for
the same reason: those slash commands are work tooling, not toolchain.

The same split now runs one level up, between the two payload trees — and that
is the one that matters, because `config/` is what a stranger receives.

## Bootstrapping another machine

```bash
make dist                                          # linux + darwin, amd64 + arm64
scp dist/shabadoo-darwin-arm64 mac:bin/shabadoo
ssh mac 'chmod +x bin/shabadoo && bin/shabadoo setup'
```

The payload is whatever was vendored at build time, so a darwin binary built
here carries this host's config — the same direction the old installer synced.

To make that machine another node on this dashboard:

```bash
# on the mac — agent only, joining the coordinator, plus the login launcher
ssh mac 'ssh-keygen -t ed25519 -N "" -C mac -f ~/.config/shabadoo/agent_key'
shabadoo setup --service --boot --coord https://coordinator.example
```

Then authorize it **on the coordinator** — append the Mac's
`agent_key.pub` (keytype + key + the node name as the comment) to
`/docker/shabadoo/data/authorized_agents` on dm. **No restart**: the file is
re-read when it changes, and restarting to admit one agent would disconnect
every other. The agent dials out, so the Mac needs no inbound reachability;
only the coordinator does.

Set `CLAUDE_HOST_LABEL=mac` in the Mac's `~/.config/claude/env` first — it
names the node, the tmux windows, and the remote-control alias, and the
default (short hostname) is usually something like `alexs-macbook-pro`.

This replaced `~/bin/claude-install.sh`, retired 2026-07-29 to
`~/bin/archives/claude-legacy/` along with `claude.sh.README.md` (whose
env-knobs table is now the one above). That script bootstrapped a machine by
rsyncing the toolchain over SSH, which required the target to reach this host,
have `rsync`, and hold a trusted SSH key. Copying one binary needs none of
that. Don't reintroduce a network-fetching install path — see Conventions.

## API

Two authenticated planes on one origin. Full detail in `docs/shabadoo.md`.

**Agent plane** — SSH-key auth, verified per request. Not behind the human
middleware; agents are not browsers.

| Endpoint | Body / effect |
|---|---|
| `POST /agent/hello` | issue a signing challenge (unauthenticated by necessity) |
| `POST /agent/login` | `{challenge, pubkey, signature, version}` → bearer token |
| `GET /agent/stream` | long-lived SSE stream of commands |
| `POST /agent/result` | one command's reply, correlated by `id` |
| `POST /agent/report` | this agent's window list (replaces its view wholesale) |
| `GET /agent/release/{version}/{platform}` | the binary for `shabadoo upgrade`. On this plane because the downloader is an agent holding an agent's token; the operator who *publishes* is a human on the human plane |

**Session messaging**, on the same plane and the same bearer token
(`hub/agentapi.go`). These act as a *session* where the human plane's
`/api/message/*` act as a person, and they are what the MCP bridge calls — one
for one, the NATS subjects they replace. A session cannot address another
tenant's inbox because it cannot name one.

| Endpoint | Replaces |
|---|---|
| `POST /agent/message/send` | `claude.inbox.<session>` — also nudges the recipient if its agent is connected, and **only into an empty composer**: see The nudge |
| `POST /agent/message/broadcast` | `claude.broadcast.<topic>` — and now a `scope` addressed against the live session list instead, since nothing has ever subscribed to a topic: see Scoped broadcast |
| `POST /agent/message/drain` | the durable-consumer pull; returns and marks delivered in one transaction |
| `POST /agent/subscribe\|unsubscribe` | topic subscriptions |
| `GET /agent/peers` | the `CLAUDE_PRESENCE` KV: every session in the tenant, with undrained mail count and whether its agent is online |
| `POST /agent/status` | what this session says it is DOING, in its own words. On this plane because the author is a session, not a person |

**Unauthenticated** — deliberately outside every middleware.

| Endpoint | Why it has to be |
|---|---|
| `GET /healthz` | `{status, version, uptime, agents, watchers}`. `watchers` names the background work actually running — `blocked`, `stuck`, `tasks`, `ci` — because restructuring one conditional switched two of them off for several releases and a fleet with no notifications looks exactly like a fleet where nothing was ever stuck. A monitor that needs a credential is a monitor nobody configures, and a container healthcheck has nowhere to keep a token. Pings the **database**, not just the port — a process serving HTTP with its SQLite gone is the failure a port check calls healthy. Reports counts and a build stamp only: no node names, project paths or session names. `serve` has the same endpoint, checking tmux instead |
| `GET /pair`, `POST /api/devices/redeem` | enrolment; see the device-token row below |

**Human plane** — behind `IdentityProvider` middleware (Access / device token /
network-trust). Shapes are close to the flock's so the dashboard was a
re-point, not a rewrite. An unauthenticated **navigation** (a GET that accepts
HTML) is redirected to `/pair`; API calls get 403, since the dashboard's own
fetches must not be handed a redirect body to parse.

| Endpoint | Body / effect |
|---|---|
| `GET /api/sessions` | `{now, version, nodes:[{node, online, version, sessions[]}]}`; each session carries `input_state`. Both `version` fields are build stamps — see Versions |
| `GET /api/events` | the **same payload, pushed** — SSE, one frame per change plus a `: ping` keepalive. From the same builder as `/api/sessions`, because two renderings of one view drift and the drift is invisible until you need the one you were not looking at |
| `GET /api/capture` | `?node=&session=&window=&lines=&color=1` → pane text |
| `GET /api/claude/session` | `?node=&path=` → Claude session summary |
| `GET /api/audit` | `?limit=` → recent actions, newest first. Rendered by the dashboard's Audit panel (collapsed by default, polled only while open) |
| `GET /api/messages` | `?limit=&session=` → the durable inbox: the last 24h across the tenant, or one session's thread. Read-only — looking at mail never consumes it. Each message carries `recipients`/`acked`/`acked_at`, so a handoff that was stored and never picked up is distinguishable from one that landed. Rendered by the dashboard's Mail panel, same collapse-and-poll-while-open shape as Audit |
| `GET /api/input-state` | `?node=&session=&window=` → `composer` or `dialog` |
| `GET /api/folders` | `?node=` → startable folders: boot list + every folder with a transcript, each flagged `open` |
| `POST /api/select\|send\|command\|kill\|reopen\|open` | `{node, ...}` → proxied to that agent, **audited** |
| `POST /api/keys` | `{node, session, window, keys:[…]}` → raw keypresses, no C-u. Answers a dialog; **audited** |
| `POST /api/message/send\|broadcast` | durable inbox (replaces NATS) |
| `POST /api/devices/code\|revoke`, `GET /api/devices` | iOS enrolment |
| `PUT /api/devices/self/push` | register where to send this device's notifications (APNs token). Self-service, repeatable, and allowed under read scope — a read-only phone is precisely the one that needs telling. `""` deregisters; the token is never readable back |
| `POST /api/devices/renew` | extend the **calling** device's own token by a full term; no device id in the body, so one token cannot keep another alive. Extends rather than rotates — see Auth postures |
| `GET /api/releases` | what is published, plus each connected node's platform — "who needs upgrading" answered from one response rather than two |
| `POST /api/releases` | `?version=&platform=` + raw binary body → publish. **Audited** |
| `POST /api/upgrade` | `{node, version?}` → tell one node to replace itself. Audited on success *and* failure, since a node left mid-swap is what someone reading this log later is reconstructing |
| `POST /api/voice/session` | mint a short-lived signed URL for a voice agent. **Not** behind `requireWrite` — a read-only phone is exactly the one that benefits from asking out loud — and rate limited per device because it is the only endpoint that spends money |
| `POST /api/devices/redeem` | **the only endpoint outside the middleware** — an enrolling app has no credential yet. Rate limited per caller (10 bad codes / 15 min → 429) and audited either way; it is the one thing an unauthenticated caller can reach |

Every write carries `node`; the coordinator resolves the agent within the
caller's tenant. **Tenant comes from the verified identity, never from the
request.**

## Live updates (`/api/events`)

The dashboard prefers a pushed stream and **falls back to polling**. Agents
already report on a timer, so the coordinator knows the moment the view
changes; `SessionsChanged` fires on an agent report and on an agent login (a
node appearing is a change, and it is not a report — without it a reconnected
agent reads as offline until its next one).

The fallback is not belt-and-braces, it is the safety property. A proxy that
buffers `text/event-stream` turns SSE into a page that connects and never
updates — silent, and indistinguishable from every agent having gone away. It
is the same hazard already documented for the agent stream, and the reason
dm's Traefik was verified end-to-end before the move. So:

- polling starts first and covers the first paint;
- the poll is cancelled only once a frame has actually **arrived**, never on
  `onopen` — an open connection that never speaks is precisely the failure;
- a stream open but silent past 45 s (server keepalive is 25 s) is treated as
  buffered and polling resumes;
- `onerror` resumes polling too, since `EventSource` reconnects on its own but
  cannot tell a coordinator restart from a proxy that will never deliver.

Worst case is therefore the 3 s poll this replaced. `serve` answers **501** —
it reads its own tmux and has nothing to be pushed by — so the fallback mode
polls, which is what it wanted anyway.

Server side: frames coalesce over 400 ms (several agents reporting at once is
one change to a person looking at the page), the per-subscriber queue is depth
1 because these are full-state snapshots and a backed-up client wants the
newest rather than a queue of stale ones, and `notify` never blocks — it is
called inline from the report handler, so a blocking send would stall an
agent's report behind a slow browser.

## Voice (`--elevenlabs-key`)

The coordinator mints short-lived signed URLs for a conversational voice agent;
the phone opens the socket directly and the audio never passes through here.

Same arrangement as `--apprise-url`, for the same reason: the credential and the
routing config are one thing in one place. The key is account-wide and **billed
per minute**, so a copy inside a shipped app is a copy on every phone that
installs it. Requires both `--elevenlabs-key` and `--elevenlabs-agent`; half a
configuration leaves the endpoint disabled and says so at startup.

**Configure it through the environment, never the command line.** A compose
file's `--elevenlabs-key=${VAR}` expands at compose time and bakes the secret
into the process argv, where `/proc/<pid>/cmdline` is mode **444** — every user
on the host can read an account-wide, per-minute-billed key with `ps`. The
environment is mode 400, owner only, and `hub` reads `SHABADOO_ELEVENLABS_KEY`
as the flag's own default, so nothing about the configuration changes except
who can see it. The flag stays, because removing a documented interface is a
worse surprise than a warning — `hub` says once at startup when a non-empty key
arrived in argv. Found on the live deployment, whose compose comment already
said the values were "read from the environment below" while passing them as
flags: the intent was right and the expansion published the value anyway.

**Nothing here grants a permission.** The agent's tools run on the CLIENT,
against this same API, with the device's own token — so a read-scoped phone's
attempt to dictate into a pane is refused by `requireWrite` without the voice
layer knowing scopes exist. The voice agent cannot exceed the device holding
it, because it is not a separate identity. The `scope` in the response is for
greying out a button, not for enforcement.

**It cannot answer a dialog, and that is enforced by not shipping the tool.**
An agent told "never approve a prompt" can be argued into approving one; an
agent with no keypress tool cannot, whatever it decides. This is the fourth
place the same line is drawn — no answer button on a queue row, selecting from
the queue opens the transcript, the shipped question still says to read the
pane — and voice is the strongest possible version of answering without
reading, on panes running with permissions disabled.

The agent's own definition — prompt, tools, voice — lives in the provider's
dashboard rather than here, so what it believes it can call and what this API
serves can drift with nothing to catch it. `docs/voice-agent.md` checks in the
intended configuration so the drift is at least **visible**; it is
documentation of intent, not the source of truth, and a disagreement between
the two is a bug in one of them.

Rate limited to 30 mints per device per hour. That limit is about **spend**,
not about guessing, which is what the redeem throttle is for — this is the
first credential the coordinator hands out that arrives with a bill.

**Only successful mints count.** A call the provider refused spent nothing, so
charging for it is wrong in the way that bites hardest: when the key is broken,
the retries that diagnose it eat the budget for the retries that fix it. Found
by configuring voice for the first time and burning four slots on 401s. The
reservation is taken before the call and *refunded* on failure rather than
recorded after success — check-then-record would let concurrent callers all
pass the check before any of them records, which is a hole in the one guarantee
the limiter exists to give.

**A refused mint is explained in the hub log, never to the client.** The client
gets the status alone, because an authenticated upstream's error bodies name
accounts and keys. But that first 401 was a bare 502 on the phone while the
provider was saying exactly what was wrong — `missing the permission
convai_write` — and reading it took a hand-run `curl` on the coordinator host.
The provider's own `status`/`code`/`message` fields now go to the log, which is
on the machine that already holds the key; never the raw body, since an
unbounded echo of an authenticated response into a log is the same leak
somewhere quieter.

### A room voice device (designed, not built)

`docs/voice-ha.md` is the design for "Hey Shaba": a voice satellite reaching
shabadoo through Home Assistant's conversation stage, on its own wake word and
pipeline, calling a new `POST /api/voice/ask`. It governs that work until it is
built. The rule it sets is the one above made stricter: a room has no identity,
so voice gets its own device scope and never types into a pane.

### Recordings from the wearable (designed, not built)

`docs/recordings.md` is the design for receiving recordings from the
shaba-esp32 wearable through its iPhone app: two uploads under a new `recorder`
device scope, stored outside the backed-up data directory, imported by the node
that runs `minutes`, then deleted. It governs that work until it is built. Its
first step is built: scopes now fail closed (`normalizeScope` in
`hub/access.go`). Until 2026-12-19 any scope other than `read` was treated as
full access, so a scope added later would have had full access on every older
build. An unknown scope now gets 403 on every request, minting refuses it, and
`shabadoo pair` refuses a code whose scope differs from the one it asked for.
Step 2 is built too (`hub/recordings.go`, `--recordings DIR`): the `recorder`
scope, which reaches the two uploads and renewal and nothing else, not even a
GET, plus receipts and quotas. Step 3 is built (`hub/recimport.go`,
`node/recimport.go`): the coordinator asks `--recordings-node` to import, the
node does it in the background with `minutes import --no-transcribe`, and only
exit 0 deletes the coordinator's copy. Steps 2–3 are not deployed: going live is
a separate yes.

## The MCP bridge (`shabadoo mcp`)

Each Claude session launches `shabadoo mcp`, which speaks MCP over stdio and
reaches the coordinator through **this host's agent**, over a unix socket at
`~/.config/shabadoo/agent.sock`.

```bash
claude mcp add shabadoo -- shabadoo mcp
```

It replaces `mcp-natsbridge` and folds it into the binary rather than renaming
it, for three reasons in the order they bite: `setup` already ships this binary
everywhere so there is no second artefact to distribute; hub/node/bridge as
three separately-versioned programs speaking one protocol is the exact hazard
the build stamps exist for; and the session inherits its agent's authenticated
session rather than holding a credential of its own.

**The socket is the security boundary, and it is filesystem permissions.** 0600
in the operator's own directory, so "can open this socket" means "is already
this user" — who could read the agent key anyway. What it relays is an
**allowlist** of messaging endpoints, not a prefix: the agent's token can drive
every pane on the host, so a session able to name its own upstream path would
inherit the whole agent plane.

Two behaviours that are load-bearing rather than incidental:

- **A failed tool call is content with `isError`, not a JSON-RPC error.** A
  transport error says the server is broken; "the coordinator is unreachable" is
  an answer the model should reason about. Conflating them makes an offline
  coordinator look like a crash.
- **`session_list` degrades to this host's tmux** when the coordinator cannot be
  reached. Tooling that dies inside every running session whenever the hub blips
  would be a worse blast radius than the one it replaces — that was the explicit
  condition on folding this in at all.

`stdout` carries the protocol. Anything else written there surfaces to the
client as a parse error rather than as the problem; diagnostics go to stderr.

**Switched over 2026-07-31 — but only half of it, and the other half went
unnoticed for a week.** The MCP tool moved; the two *hooks* that surface mail
without anyone asking (`SessionStart`, `UserPromptSubmit`) were left pointing at
`mcp-natsbridge -mode=inbox-drain`, against a stream nothing writes to any more.
On wsl that drained an empty subject forever; on the mac the bridge cannot start
at all (see below). Both failed into `2>/dev/null`, so a week of silence looked
exactly like a week with no mail — the visible symptom was a human typing "check
inbox" by hand. **`shabadoo inbox` is the hook-shaped counterpart** of
`session_inbox_drain`: same socket, no credential, but a shell command rather
than an MCP client. Hooks call it as `shabadoo inbox 2>/dev/null || true`,
which is the form to keep — an unknown subcommand exits 2, and a
`UserPromptSubmit` hook exiting 2 blocks the prompt. It prints nothing on an
empty inbox and always exits 0, for the same reason.
`mcp-natsbridge` was **unconfigured** on both hosts: no MCP entry anywhere, the
15-minute `-mode=nudge` cron on wsl retired (the coordinator nudges instantly),
and the binary moved to `~/bin/archives/claude-legacy/`.

**This paragraph used to say "removed from both hosts", and that was false when
written.** The MCP was unconfigured; the **relay container on dm kept running**
— `Up 4 weeks`, `RestartCount=0` — and went on running for a month after this
claimed it was gone. It only stopped when somebody went and looked, on
2026-08-29.

Worth keeping as an entry rather than an edit, because the shape is one this
file names elsewhere: **"unconfigured" and "removed" are different states and
the sentence asserted the stronger one.** Nobody checked dm for a month
precisely because this read as done. A retirement note is a claim about the
world, and the world does not read it.
`shabadoo` is the only session-messaging MCP server configured on wsl and mac.
A wsl session was canaried first — it reported its own id, listed all 9 sessions
across both hosts, and a send/drain round trip confirmed drained mail never
redelivers.

`notify_send` moved with it, so nothing was lost in the swap: the Apprise →
Telegram/Pushover relay now lives on the coordinator (`--apprise-url`), verified
delivering to both, and every send is audited with the node that asked.

**The NATS cluster keeps running on dm** — other things use it (the Telegram
inbound relay, homelife-mcp's live-activity console). What changed is that
shabadoo no longer depends on it.

> **`mcp-natsbridge` is already broken on the Mac**, which is what makes this
> more than tidying. It builds a JetStream consumer name from the hostname, and
> `Alexs-MacBook-Air.local` contains dots, which NATS rejects — so a new bridge
> process cannot start there at all. An already-running one keeps working, so
> the failure only appears on restart. `shabadoo mcp` has no equivalent: it
> reaches the coordinator through the local socket and never names a consumer.

## Publishing

**`.publish-deny` is a denylist of KNOWN names, and that is a bounded guarantee.**
It holds specific hostnames, a private local account, and a handful of client and
product names. A private project name nobody has added yet passes straight
through — inherent to a denylist rather than a defect, but it means *"the guard
passed"* is a weaker statement than it looks. An allowlist of publishable names
would be unworkable; knowing which one you have is the point.

Raised when a sanitised documentation sample named a real project of the
operator's. That name happened to be on the safe list, so nothing leaked — but it
was authorised **from memory**, which is the unverified claim this file warns
about everywhere else, and no guard would have caught it had the answer been
different.

**A measurement is the commonest leak, so run the check before committing one.**
Recording what a peer measured means pasting real addresses and hostnames: a
device's LAN address and a private recorder hostname went into `CLAUDE.md`,
`MISSION.md` and `docs/recordings.md` on 2026-12-19, and `scripts_publish_check`
failed CI on every push for three days before anyone looked (it is in the public
history and in two release tags). Run `./scripts_publish_check.sh` before any
commit that records a measurement, and describe the device rather than naming its
address.

**Screenshots defeat every guard here.** All of them scan tracked TEXT. An image
of a live dashboard carries project names, host labels, a coordinator hostname in
the address bar and pane content, and not one check fires on a pixel. Shoot
against a sanitised fixture, or review by eye against the same denylist — and
never fabricate a UI state that does not exist. A drawn mockup labelled as one is
honest; a rendered image implying a capability is not.



This repo is published with **no history**. The 69 commits that preceded it
carried a vendored personal `~/.claude` — hostnames, addresses, infrastructure
skills — and scrubbing that from history across every commit that also mentions
one deployment by name is far more error-prone than starting clean. The private
history stays local; public history starts at the first public commit.

Two guards, and they cover different things:

| Guard | Scope |
|---|---|
| `make vendor-check` | the embedded payload — denied tokens in `config/`, and nothing under `config.local/` tracked |
| `./scripts_publish_check.sh` | **every tracked file** — private hostnames, addresses, people, client and product names |

`scripts_publish_check.sh` runs in CI. Three things it found that review had
not, which is the argument for having it:

- `config/skills/next-bus` was a personal skill (a specific city's bus route)
  sitting in the payload that installs onto *other people's* machines;
- `launch_test.go` pinned window-name hashes computed from real paths naming a
  private user account and a **client project**. The replacements' expected
  values were computed with `sha1sum`, an independent implementation, so the
  test still checks this code against something other than itself;
- `VENDOR_DENY` in the Makefile was *itself* a list of client names — a
  denylist committed to a public repo publishes exactly what it exists to
  withhold. It reads from a gitignored `.vendor-deny` now.

Tailnet addresses are denied **individually**, not as `100.64.0.0/10`. The
range is Tailscale's documented allocation, so the code names it in a comment
and the tests need examples from it; scanning for the range flags its own
documentation, and a scanner that cries wolf gets ignored.

## Conventions

- **Empty and "could not determine" are different answers, and a fleet-wide
  report must never render the second as the first.** This is a rule rather
  than three fixes because three instances of it shipped in a single evening,
  each one plausible on its own:

  | Where | Said | Meant |
  |---|---|---|
  | `session_broadcast` | delivered | reached zero subscribers |
  | the recipient resolver | `no session matches (known: …8 of 16…)` | my index is half-written |
  | `tools_stale` on macOS | every session clean | `/proc` does not exist here |

  The shape is always the same: a component that cannot see the whole fleet
  presents its partial view *as* the fleet, and the caller reasonably reads a
  confident answer as a fact about the world. The resolver case is the sharpest
  — a refusal that helpfully enumerates what exists reads as authoritative, and
  the peer that hit it nearly started a session that was already running.

  Worth noting how each was found, because none was found by review: the
  broadcast and the resolver were reported by a peer session using the system,
  and the macOS blindness by a peer reasoning from `ps` when my own
  instrumentation said the node was clean. **A component degrading silently is
  invisible from inside it** — the dashboard raced identically to the resolver
  for months and merely flickered.

  So: distinguish the two at the point of measurement, not in the caller.
  `capabilities_known` separates "this machine reports nothing" from "this build
  cannot tell you"; `staleToolPanes` reads the process table two ways rather
  than returning an empty map on a platform it cannot inspect. Where a partial
  answer is genuinely acceptable, say so in the response — never in a comment
  the caller will not read.

- **Heuristics over another program's UI are a category, and they all fail the
  same way.** There are six: `InputState`, `DialogPrompt`, `ComposerBusy` and
  `TurnRunning` parse a captured pane; `staleToolPanes` parses a process table; `windowName`
  depends on a launcher's naming staying put. None of them errors when the thing
  they read changes shape — they return a confident wrong answer, and the caller
  has no way to tell.

  Two rules, because a comment stating them in one file is read only by whoever
  is already in that file:

  **State the default direction, and say what it costs.** They differ, and the
  difference is the design. `InputState` fails to `composer`, because a false
  dialog refuses real messages while a false composer only restores the old
  behaviour. `ComposerBusy` fails to *busy*, the opposite, because a false idle
  destroys somebody's draft while a false busy merely delays mail that was
  already waiting. Neither default is obviously right; both are only defensible
  with the cost written next to them.

  **Pin against a capture you did not write from memory.** A fixture composed by
  the same person who wrote the parser agrees with whatever they assumed — which
  is exactly how the `/proc`-only `staleToolPanes` shipped looking correct, and
  how the select-list modal stayed invisible to `InputState` until somebody sent
  a screenshot. Take the fixture from a real pane, on a machine that is not the
  one you developed on where the platform differs.

  **And a description of a capture is not a capture.** The darwin fixtures came
  from a peer's prose — *"the composer row reads `❯ ` with nothing following
  it"* — and a non-breaking space rendered as prose is a plain space by the time
  it has crossed a message and an editor. Both darwin cases said U+0020, one of
  them committed as "a real capture" a commit after this rule was written. They
  parsed fine and read correctly to a reviewer, and under an ASCII-only trim they
  passed where the real bytes fail. Prose is a lossy channel for bytes, and
  losslessly *plausible*, which is what makes it worse than an invention: an
  invention is at least suspect. Ask for the hexdump.

  **Assert the bytes, because a glyph cannot be reviewed.** U+00A0 and U+0020 are
  the same picture. `TestCapturedFixturesKeepTheirSeparatorBytes` checks the
  separator as bytes, which is the one thing the file could not otherwise see:
  the parser stays correct, the pairing assertion stays green, and the evidence
  quietly stops exercising the byte that disabled every nudge on the fleet for
  ten hours.

  **But assert the byte the fixture was CAPTURED with, never one byte for
  everybody.** That check demanded U+00A0 on every fixture and failed on U+0020
  anywhere, which took a property of one BUILD and pinned it as an invariant.
  Measured on one machine at one moment: the pane still running an older build
  rendered U+00A0 and a restarted pane beside it, on 2.1.281, rendered U+0020 —
  so it tracks the build, not the platform, and the measurement that made it a
  rule came from the one pane that had not restarted.

  The cost was not a green test hiding a bug. It was that the **real current
  rendering could not be added as a fixture at all**, failing both halves of the
  byte check — so the file would have gone on insisting on a shape the fleet was
  leaving, and the missing coverage would have looked like rigour. Each fixture
  declares its own separator now, and **the set is required to cover both**: a
  per-fixture check alone passes a file that has quietly lost every plain-space
  case, which is the same defect one level up. Reported by the node that went
  looking for the byte rather than trusting the glyph — and it found the premise
  wrong, which is what a hexdump is for.

  Incidentally structural, and the reason the separator is asserted on the typed
  pane only: **tmux trims a trailing U+0020 and does not trim a trailing
  U+00A0.** An empty composer therefore captures as `❯` in one build and
  `❯<U+00A0>` in the other — the two do not produce the same shape for an empty
  row, so there is no separator byte in the space variant's empty capture to
  assert.

  **An exemption costs a sentence, never a flag.** That check first carried
  `captured bool`, which was an opt-out from the property it enforced — adding a
  hand-written fixture required no lie, only an omission. It is `notCaptured
  string` now, a written reason, and empty is the default: every fixture is
  asserted unless somebody justifies why it cannot be. Writing the one real
  exception down is also what corrected the claim — the file is not
  "captures-only", it is captures plus one named historical rendering, which is
  a different and more defensible policy than the one asserted an hour earlier.
  Same shape as `operatorOnly` in `skill_test.go`.

- **A change to platform-specific code is verified on a second node.** Not as
  courtesy — as the only way to see it. In one evening a peer on another machine
  found four things invisible from here: `/proc` absent on darwin, `ps -o
  lstart=` being timezone-formatted so two readers would never agree, pid reuse
  manufacturing a false "current", and a boot-time quirk that made a plausibility
  guard reject `launchd`. Every one was a place where the developing machine
  could not produce the failing condition. The lagging node, the different OS and
  the older process are features of the reviewer, not obstacles to review.

- **Nothing verifies itself. Check from somewhere else.** The companion to the
  rule above, and the reason every instance of it was found by a peer rather
  than by review: a component reporting on its own state is the one thing that
  cannot detect the failure mode where it stops looking. Green because checked
  and green because unexamined are indistinguishable from the inside.

  Counted in one evening: `make check` passing because it never read commit
  messages, `tools_stale: false` on a node with no `/proc`, an Email Routing
  dashboard saying ready when it meant recorded (a message 76 s earlier bounced
  `550` off Cloudflare's own MX), and a published address that greps as missing
  because the CDN rewrote it. Four self-reports, four wrong, none caught by the
  thing reporting.

  This is already how the load-bearing tests here work, and it is worth naming
  so it keeps happening: `serve_test.go` reads its endpoint list **out of
  `static/index.html`** rather than a hardcoded copy written from the same
  stale understanding that caused the drift; `qr_ref_test.go` pins against
  `qrencode`; `launch_test.go`'s expected hashes were computed with `sha1sum`;
  `stale_test.go` runs **both** process-table readers and requires them to
  agree. A fixture only ever agrees with whatever its author assumed.

  **A verification that did not run is indistinguishable from one that passed.**
  The sharpest instance is one layer above the code, in the act of checking: a
  scripted patch meant to prove an assertion had teeth silently did not apply —
  a stale anchor string — and `go test` answered `ok (cached)`, which reads
  exactly like the check passing. So a teeth-check asserts that its own injection
  landed and runs with `-count=1`. Otherwise the ritual of verifying becomes the
  thing being trusted.

  Operationally the same: verify a deploy by reading the served page, not the
  green checkmark; verify an email alias from an unrelated account, never from
  the mailbox it forwards to — Gmail dedupes by `Message-ID`, so a self-addressed
  test vanishes into its own Sent copy and proves nothing either way.


- **A change to the human API is a change to `docs/mobile-client.md`.** That
  document is a contract with someone building a client from another machine,
  and a stale contract is worse than a missing one: they design around an
  absence that is no longer real. It went stale within hours of being written —
  still saying push tokens and SSE "do not exist" the afternoon both shipped —
  so it is **pinned by `docs_test.go`**, which fails when a human-plane
  endpoint is not mentioned there, and when the spec still claims something
  unbuilt that is built. Document a new endpoint, or list it under
  *Deliberately out of scope*; never leave a client author to find it by
  reading Go. Ship the spec change **in the same commit** as the code.

- **A skill that names commands is pinned to them by a test.** The
  `claude-sessions` skill drifted for months with nothing to catch it, and
  `skill_test.go` now reads the command list out of `main()`'s own dispatch and
  fails when a session-facing one is undocumented — or when the skill names one
  that is gone. Operator commands are excluded by an explicit list with a reason
  each, so adding a command forces a decision rather than a default.

  It found three on its first run, one of which was `shabadoo who` — added to
  the CLI and not the skill within the same hour, by me, while writing about
  drift. A hand-kept list agrees with whatever its author last assumed; that is
  the whole argument, and it is the same test a peer's project uses to pin its
  own skill against its CLI, where it caught two flags that had silently gone.

- **Add no new modules.** Not quite "stdlib only", which this said for a long
  time and has not been true since the SQLite driver arrived: `go list -m all`
  is **30**, from `x/crypto` and `modernc.org/sqlite` and what it drags in. The
  rule that is actually enforced — and the one the tsnet decision in
  `docs/tailnet-identity.md` was weighed against — is that the count does not
  grow.

  So check `go list -m all` before hand-rolling around a dependency: a package
  already in the graph is free, and reaching for `syscall.Syscall6` and
  hardcoded constants to avoid one that is already linked buys `unsafe` and a
  maintenance burden for nothing. `golang.org/x/sys/unix` is the live example —
  no file here imports it, and every build already contains it because
  `modernc.org/sqlite` does.
- **Self-contained binary.** Everything `setup` installs is embedded, so a
  single copied file bootstraps a machine with no network and no source tree.
  Don't add an install step that fetches from the network.
- **`core.fileMode=false` on a Windows-mounted worktree.** This checkout lives
  on `/c/...` (drvfs), which reports *every* file as executable, so git keeps
  committing markdown and YAML as `100755`. Fixing it with
  `git update-index --chmod=-x` is index-only and survives exactly one commit by
  anyone else — the bit returns the moment another session stages the file. Set
  the config instead; git then honours the index and ignores what the filesystem
  claims. It is local config, deliberately not committable, because it describes
  where this worktree lives rather than anything about the project — a clone on
  a real filesystem neither needs nor wants it.
- **Setup steps must stay idempotent and non-destructive** — re-runnable,
  reporting `unchanged`, backing up anything they replace. `shabadoo doctor`
  on a correctly-installed host must report zero changes; that property is the
  reason `doctor` is trustworthy.
- **Loopback by default** — the binary binds `127.0.0.1:8787` unless told
  otherwise. Prefer fronting it with Caddy (as on WSL) over binding a routable
  address; bind the tailnet only where there is no proxy, and never `0.0.0.0`.
- **Session detail widens the read surface, knowingly.** `/api/capture` is
  bounded by what is still in tmux scrollback; `/api/claude/session` is not. It
  reads the transcript store, which holds file contents, memory dirs, and
  anything ever pasted into a prompt — for every session ever run in that
  folder, indefinitely. Accepted on the same tailnet-only basis as the write
  endpoints; revisit if auth is ever added. Phase 2 (rendering the messages
  themselves) puts that content on the wire, not just its totals.
- **Reaching the dashboard is driving every pane.** Authentication is real now
  (`--device-tokens`), but a credential is all it takes: whoever holds one can
  read every project path/window name, **read the full buffer of any pane**, **read
  any Claude session's transcript**, **send keystrokes into any pane**, and
  **kill / reopen / spawn** claude windows — and those panes run
  `claude --dangerously-skip-permissions`, so a keystroke can do anything Claude
  can. Read-only enrolment (`pair --scope read`) is how a client gets to watch
  without that power, and it is the right default for anything that only needs
  to look.
- **The coordinator concentrates that blast radius, deliberately.** Reaching the
  hub means driving *every connected node*, not just one machine. Under the
  flock this was transitive through a peer list; with dial-out agents it is
  simply central, which is easier to reason about and no smaller. Authorizing an
  agent is the same decision as handing that machine's Claude panes to anyone
  who can reach this dashboard — which is why `authorized_agents` is a trust
  decision `setup` reports rather than generates. The chokepoint for tightening
  it is the `IdentityProvider` middleware in `hub/identity.go`, not the
  transport.
- **`friendly_name`** strips the trailing `-<8hex>` hash that `windowName`
  (`launch.go`) appends, so `homelab-wsl-4b602ded` renders as `homelab-wsl`.
  The raw name is preserved (shown on hover).
- **A dialog in the pane owns the keyboard.** When Claude Code has a modal up
  (permission prompt, `/status`, plan approval, the trust dialog), text sent to
  that pane is discarded and Enter is consumed by the dialog — the send
  "succeeds" and nothing is submitted. `tmux.InputState` classifies the pane
  from its visible tail, `guardDialog` turns a send in that state into an
  error, and `/api/keys` sends the keypress the dialog is waiting for. The
  guard **fails open**: an unrecognised screen is treated as a composer,
  because a false "dialog" would block real messages while a false "composer"
  only restores the old behaviour. It deliberately never presses Escape
  itself — Escape during a running turn interrupts Claude's work, and
  discarding someone's in-flight turn is the operator's call.
  **Select-list modals were invisible to it.** The markers were written from
  confirm-style prompts, and `/remote-control` on an already-connected session
  raises a three-item menu footed `Enter to select · Esc to continue` — nothing
  the list matched. So the pane read `composer` while a modal owned the
  keyboard, with `guardDialog` waving sends into the exact silent no-op it
  exists to prevent. Found from a screenshot; there is no other way this
  surfaces.
  A **visible composer row beats any marker above it**, because footer text is
  also just words: the session that widened this list was discussing the
  markers on screen while its own agent classified the pane. The input row
  (boxed ASCII `>`) is the discriminator rather than the box outline, since
  permission modals are boxed too and menus select with `❯`.
- **One key is pressed automatically, and only one.** Remote control drops on
  its own: the `--remote-control` flag is set at launch and stays set, but the
  CLI's link to claude.ai does not survive indefinitely, and a session whose
  link dropped **vanishes from the mobile app** — so the tap that restores it
  can only come from here. `/remote-control` on a still-connected session opens
  a menu (Disconnect / Show QR / Continue) that then owns the keyboard, making
  a one-tap chip a three-step chore. `dismissRemoteControl` closes it.
  It presses **Escape, never Enter**, and that is the safety argument rather
  than a detail: Enter acts on whichever line the cursor is on, and one of them
  is *Disconnect this session* — the precise opposite of the request. The
  cursor defaults to Continue, but a default is something that changes in
  another program's UI without telling us; Escape means "continue"
  unconditionally, per the modal's own footer. It fires only after the pane is
  confirmed to hold **that** modal (classified as a dialog *and* carrying both
  of its markers), which is also why Escape is safe here — a modal owning the
  keyboard means no turn is running. Dismissing a receipt this program just
  caused is not the same decision as answering a question nobody has read.
- **Sessions are addressed by DOMAIN, not by id.** `session_send to="homelab"`
  resolves to whichever session owns that project — exact match on session id,
  alias or project first, then substring, and an ambiguous name is refused
  rather than guessed. This is the routing primitive the whole premise rests
  on: an expert-per-project arrangement is useless if reaching an expert
  requires already knowing its hash-suffixed id. Matching deliberately excludes
  the **cwd** — every session on a Linux host lives under `/home/<user>`, so
  matching the path would make common words resolve to everything (the same
  lesson the CLI's pane resolver learned).
  **An unknown recipient now bounces**, with the list of what exists. Before
  this, `Send` inserted a delivery row for whatever string it was handed, so a
  project name — the first thing anyone would try — produced a message that was
  stored, reported as sent, and drained by nobody. A `claude-`-prefixed id that
  matches nothing is still passed through, because mail for an **offline**
  session is meant to wait for it and those sessions are absent from the table
  while their host is gone.
  **A bounce is audited** (`message.bounce`), because it used to exist only in
  the sender's own context: the recipient never learned anyone had tried to
  reach it, and nothing an operator could read said so either — so diagnosing
  one meant asking the sender what it remembered. Found the hard way, trying to
  investigate a real bounce with nothing to read.
- **Mail shows whether it was picked up.** `deliveries` has carried
  `acked_at` since the start and nothing read it, so the Mail panel rendered a
  message nobody ever drained identically to one that was acted on — which is
  precisely the state you are in when asking "did that reach homelab?". The
  read paths now aggregate it: `recipients` (one row for a direct message, one
  per subscriber for a broadcast), `acked`, and `acked_at`. Direct mail renders
  a green dot plus the drain time, or an amber dot plus **waiting**; a
  broadcast renders `n/m`. The dot is the `.led` node rows already use, so one
  shape means one thing across the page, and the word beside it carries the
  same state for anyone who cannot separate green from amber.
  **Every row states which it is, including the ones that landed.** Marking
  only the exceptions looked tidier and was worse: an unmarked line is then
  ambiguous between "picked up" and "this build does not report it", which is
  exactly what the first person to read the panel asked.
  Acknowledged means **drained** — the recipient session pulled it into
  context. Deliberately not called "read": nothing here can know whether anyone
  acted on it, and a word implying that would claim more than the data
  supports. The fields are filled by the read paths only, so a client cannot
  assert its own message was received. `Replay` and `Conversation` share one
  SELECT because two renderings of one fact drift, and the drift is invisible
  until you rely on the one you were not looking at.
- **A session says what it is doing; tmux cannot.** `sessions.status` is tmux's
  view (active / idle) and `Session.Note` is the session's own
  (`session_status_set` through the MCP bridge, rendered in the dashboard row
  and under the CLI listing). Only the session knows it is "waiting on the
  homelab peer" rather than merely idle, and under this project's premise that
  is the thing a peer most needs. It lives in its own **`session_status`
  table**, because `sessions` is deleted and re-inserted wholesale on every
  agent report — a column there would be erased every five seconds. It ages out
  after 30 minutes: a session that set a status and then died would otherwise
  claim to be mid-task forever, and a peer would act on it. Empty clears it,
  which is how a session says it finished rather than stopped.
- **A blocked session is visible everywhere, and reaches you when it isn't.**
  The agent classifies each window in its periodic report (`input_state`:
  `composer` / `dialog`), so the dashboard flags every session waiting on a
  prompt — a **Waiting on you** queue at the top of the page (longest wait
  first, rendered only when non-empty), a badge on the row, a count in the
  header, and `(n) shabadoo` in the tab title. All four require the page to be
  open, which is the problem: a session blocks precisely when the human is doing
  something else. So the coordinator also **notifies** through the same Apprise
  relay as `notify_send` — see Blocked-session notifications. The browser does
  not poll panes for any of this; `/api/input-state` remains for the two moments
  that cannot wait for the next report (selecting a pane, and the instant after
  answering one).
- **The queue says what it is asking.** `tmux.DialogPrompt` pulls the question
  out of the same capture that classified the pane as a dialog, and it appears
  on the queue row, under `shabadoo sessions`, and — most usefully — as the
  first line of the notification. Without it the loop this project sells had an
  unadvertised hop in the middle: you were told a session was blocked and had
  to open the pane to discover what you were agreeing to, which is the one
  interaction to be most careful about when the pane runs with permissions
  disabled.
  It is a heuristic over another program's UI and fails the same way
  `InputState` does — unrecognised returns empty and every surface simply shows
  nothing, which is the behaviour that existed before. A line qualifies only if
  it is **framed** by the modal's box and ends in a question mark, or opens
  with Claude Code's own phrasing. A trailing `?` alone is not enough:
  "Done. Anything else?" is something the assistant *says*, and showing it as a
  pending question would be worse than showing none.
- **Selecting from the queue opens the pane.** There is deliberately no
  answer-button on a queue row. Answering without reading the question is how
  "yes" gets sent to a prompt that was asking about deleting something, so a tap
  selects the pane and opens the transcript; the answer keys are one more tap
  away, with the dialog on screen.
- **An empty `authorized_agents` is fine; a missing one is not.** Empty is what
  every coordinator looks like before its first machine is added, and refusing
  to start blocked only that case — which is every new install. The documented
  first run (create the file, start the hub, add agents afterwards) was
  impossible until someone actually followed it. A missing file is still an
  error: that is almost always a wrong `--agents` path, and starting anyway
  hands the operator a coordinator that silently trusts nobody. Starting with
  none says so loudly in the log.
- **`authorized_agents` is re-read when it changes**, checked at login — adding
  a node is an edit, not a restart, and a restart would disconnect every agent
  already connected to admit one. A file that fails to parse keeps the previous
  key set (a half-written edit must not lock everyone out). Removing a key
  stops the *next* login; an agent already holding a token keeps its stream
  until it reconnects or the coordinator restarts.
- **Revoking a node takes two steps, and that is deliberate.** `shabadoo
  disconnect <node>` drops the live session — stream closed, token dead, now —
  but the agent dials back in within seconds, because the file remains the
  single source of truth for who may connect. Two places to look is how a host
  nobody meant to authorize stays authorized. So: remove the key from
  `authorized_agents`, **then** `disconnect`. Either alone is incomplete — the
  file edit is not immediate, and the disconnect is not permanent.
- **There is no remote stop, on purpose.** The coordinator can replace a node's
  binary but cannot stop its agent, because the services are supervised
  (`Restart=on-failure`, launchd `KeepAlive`) and would bring it straight back —
  and if they did not, the only way to restore a stopped node is SSH to that
  machine, which is the dependency dial-out agents exist to remove. Cutting
  access is `disconnect` plus the key removal above; stopping the process is a
  decision for whoever is at that host.
- **Revoking a human credential** is `shabadoo revoke <label|id-prefix>`,
  which is immediate and permanent: the row is deleted, so the client is signed
  out on its next request and cannot renew. Re-pairing is the only way back —
  which is also why a revoked token reports as `unknown` rather than `revoked`
  (see Auth postures).
- **Enrolled devices are durable.** Device tokens live in the `devices` table
  (hash as primary key — a table dump yields hashes, not credentials), loaded
  at startup and written through on enrol/revoke. They were once in-memory
  only, which made the 90-day token TTL fiction: every `make deploy` logged out
  every paired client. Pairing *codes* stay in memory deliberately — five
  minutes, single-use, and losing them on restart is correct. A `Redeem` whose
  write fails returns an error rather than handing out a token that would stop
  working at the next restart.
- **Folder discovery** (`/api/folders`) merges the boot list, every folder with
  a transcript, and the live windows. Paths are compared through
  `filepath.EvalSymlinks` — the boot list holds symlinks while tmux reports
  resolved paths, so a raw string match shows an open folder as closed and
  invites a duplicate window. Folders that no longer exist are dropped:
  transcripts outlive the directories they describe.
- **Entry history** lives in `localStorage` (`shabadoo.sendHistory`, 50 entries,
  deduped most-recent-first), recalled with ↑/↓ and exposed as a `datalist` so
  phones — which have no arrow keys — still get the dropdown.
- **Mobile-first control.** The dashboard is responsive (`@media (max-width:640px)`
  in `static/index.html`): larger touch targets, stacked control deck, and the
  `panes`/`cwd` columns (`.hide-sm`) collapse on phones. The quick-command chips
  exist mainly so a phone can fire `/remote-control` and friends in one tap
  without typing — this is the primary mobile workflow, keep it fast.

## Build & run

```bash
make build                        # stamps main.version from `git describe`
./shabadoo                         # standalone fallback, http://127.0.0.1:8787
./shabadoo hub --insecure-no-access --bootstrap   # coordinator, local dev
./shabadoo node --coord http://127.0.0.1:8788        # agent
./shabadoo version                # which build is this?
make vet test                     # before committing
```

A plain `go build -o shabadoo .` still works but leaves the version unstamped
(`dev (unstamped)`), which is why `make build` is the documented path.

**A bare `shabadoo` prints usage and exits 0.** It used to start the fallback
server, so that `ExecStart=... --addr ...` kept working when subcommands were
introduced — but every unit `setup` writes now names `hub`, `node` or `boot`
explicitly, so that compatibility was protecting nothing. Meanwhile a
downloaded binary run once to see what it is silently bound port 8787 and
served a dashboard, which is a startling first impression and the opposite of
what typing a program's name suggests.

Flags with no subcommand (`shabadoo --addr X`) are an **error with a hint**,
not an assumption: guessing `serve` is how someone meaning to reach their
coordinator quietly starts a second, local one instead. `--version` and
`--help` are still answered first. `bare_invocation_test` runs the real binary
and asserts none of these paths ever prints `listening on`.

> **Tests run against the developer's real machine.** There is no sandbox
> between this code and the host, so any fixture that *resolves* is a live
> target. This has now happened twice:
>
> - an early draft of `serve_test.go` used session `claude` window 1 and path
>   `/tmp`, and running it killed a real Claude window and spawned a stray
>   session;
> - an early draft of `TestUninstallKeepsStateWithoutPurge` called
>   `(*uninstall).run()`, which reads `hubUnit`/`nodeUnit` — hardcoded paths in
>   `/etc/systemd/system` — and uninstalled the developer's own
>   `shabadoo-node.service`.
>
> The rule that covers both: **a test may not call a function that names a real
> system location.** tmux fixtures must name a session tmux cannot have and a
> path that does not exist; anything that touches units, plists or `/etc` must
> be split so the decision is testable without the teardown (`stepState` is that
> split for uninstall). The assertions are about routing, decoding and policy —
> all of which happen before dispatch.

## Retired

**The names `phalanx`, `polemarch` and `hoplite` — retired 2026-07-30.** The
project is `shabadoo`; the roles are `hub` (coordinator) and `node` (per-host
agent). `node` was chosen because the wire protocol already called a host a
node (`{node, session, window}`, `--node`), so the package name and the API
vocabulary now agree instead of needing a translation.

Renaming moved the units and the state directory, and neither migrates itself:

```bash
sudo systemctl disable --now polemarch hoplite
sudo rm /etc/systemd/system/{polemarch,hoplite}.service
mv ~/.config/phalanx/polemarch.db ~/.config/shabadoo/hub.db
mv ~/.config/phalanx/{agent_key,agent_key.pub,authorized_agents,coord,cli_token} ~/.config/shabadoo/
shabadoo setup --service --device-tokens --addr tailscale:8787
```

The database matters: enrolled device tokens live in it, so starting the new
coordinator against an empty one logs out every paired client. `setup --service`
warns when it finds either leftover (`checkLegacyInstall` in `service.go`) but
never moves them — stopping services and relocating a database while the
operator watches is their call, not the installer's.

The dashboard's send history is the one thing that does migrate itself:
`static/index.html` reads the old `phalanx.sendHistory` localStorage key once
when the new one is absent, because a browser's storage cannot be moved by hand.

**`tmuxbridge.service` — retired 2026-07-29.** Replaced by `shabadoo-hub.service` +
`shabadoo-node.service` on the same address and URL, so nothing downstream changed.
Removed with it: the binary (`~/bin/tmuxbridge`), the unit, the peer list, and
`peers.go` — the flock's fan-out, node routing and recursion guard all became
dead code the moment agents started dialling out.

**Caddy and ttyd — retired 2026-07-29** (earlier the same day). Both packages
are still installed and both units disabled; `/etc/caddy/` keeps the previous
config as `Caddyfile.retired.<epoch>`. `claude.laptop.example.com` still resolves
but points at nothing.

What the Caddy removal traded away: HTTPS (browsers mark the page "Not secure"),
`encode zstd gzip` (~5x on the capture endpoint), and an access log the binary
does not produce. It did **not** trade away confidentiality — Tailscale is
WireGuard-encrypted. The `--caddy` setup step still exists and still works; it
is simply unused.


### Phase 8 — three papercuts, batched

Individually none justified a release; together they were an afternoon, and each
cost somebody seconds every day.

**`open` waits until the coordinator can see the session.** It used to return as
soon as the agent had made the window, which is up to five seconds before the
coordinator knows — so addressing the new session by name immediately after
failed, and the obvious workaround is a sleep. **Three sessions independently
wrote the same poll loop**, which is not three people being careless: it is a
missing primitive, and each hand-rolled version picked a different timeout while
none distinguished *not yet* from *never*. A timeout here is reported as
**unknown**, not as failure — the POST succeeded and the window really exists, so
claiming the open failed would be the worse lie. Verified by the only assertion
that separates a fix from a longer sleep: open a folder, address it by name
immediately, require the send to land.

**A `*` marks a session whose folder reopens at boot.** "Will this come back if I
close it" was answerable only by opening a second file on the right machine, and
being wrong costs in both directions — closing one you believed was listed loses
it, closing one you believed was ephemeral leaves the watchdog reopening it every
ten minutes. `!` still wins the column when both apply: one is a standing fact
about configuration, the other is a machine halted until a human answers.

Joined **client-side** from `/api/folders` rather than added to the agent's
report. That report is decoded with `DisallowUnknownFields`, so a new field there
is a protocol change requiring the coordinator to ship first — a real cost for a
marker that is one extra GET against data already served. A node whose folder
list cannot be read contributes nothing rather than an empty set, because a
missing marker must not read as "that node has no boot folders".

**Every listing prints the dashboard URL.** A session that wanted to point a
human at a pane had to be told the address *by* that human, which is the wrong
direction for the one fact this program is certain of.

### Phase 9 — reading a conversation, on a phone

The dashboard could drive every pane and barely show what any of them said.
`/api/capture` returns whatever is still in tmux scrollback as flat text wrapped
for a terminal, with tool output at the same weight as the answer — unreadable at
390px, and it is what somebody reaches for when a notification says a session is
blocked.

**`GET /api/claude/events` pages by BYTE OFFSET, and it reads backwards.**
Transcripts on this fleet reach **136 MB**; a tail implemented as "scan the file
and keep the last N" would read all of it on every poll, for every session
somebody has open. Seeking to the end and walking back in 256 KB chunks costs the
size of what is returned. An index would have the same problem as the scan — it
would have to be counted from the start of the file every time.

**Counting readable TURNS rather than lines is the whole difficulty**, and it is
invisible from a fixture of pure messages. A transcript is mostly records nobody
sees — tool plumbing, meta injections, snapshots — so a loop that stops after N
lines returns nothing at all: against a live 113 MB transcript the first version
returned **zero events for `limit=4`**, because the last four lines were noise.
Pinned as the distinction: a file whose messages are buried under noise must
return the same turns as one without it.

Four properties the API carries rather than leaving to the client:

- **`after=<cursor>` returns only what was appended**, so a client APPENDS.
  Re-rendering on a timer destroys scroll position, which on a phone means the
  page fights the reader — not subtle, and not fixable in CSS.
- **`more` separates "there is more above" from "this is the beginning."** An
  offset of 0 is also a real position, so `prev` alone cannot carry it, and a
  reader scrolling up has to be able to stop.
- **Truncation is on the wire** — 4000 runes of text, 600 of a tool input, 1200
  of a tool result, each with `truncated` and `len` so a short message is
  distinguishable from a cut one. Not a display choice: the response crosses
  `proxyGet`, which buffers a peer's answer through `io.ReadAll` with an **8 MB
  ceiling**, and one pasted file in a single turn can exceed that alone.
- **A shrunken file resets to a tail.** A cursor past the end means the
  transcript was rotated, and reading from it would splice two conversations.

**Unreadable lines are dropped, never rendered as an error row.** A live
transcript's last line is routinely a partial write, and a page whose final entry
said "could not parse" would show that every few seconds — training the reader to
ignore the one time it means something.

`serve` answers this endpoint rather than 501-ing: the transcripts are on the
host, and reading what a session said is part of driving its panes when the
coordinator is gone.

**The clamp was not the problem; the machinery was.** Measured by the iOS client
across 122 real turns on three projects: **95 of them — 77% — carry no text at
all**, zero turns were truncated, and the p90 text length is 112 characters. So
the bound this endpoint was designed around barely fires, while the common case
— a tool call and its result, each rendered as its own card with a speaker, a
timestamp and a background — means scrolling past three and a half cards of
machinery for every card containing words.

That is invisible at 1400px, because the machinery is cheap when you have the
room, and it is the difference between usable and hostile at 390px. A run of
consecutive text-free turns now collapses into one strip that opens on tap: 60
turns render as 20 rows on a busy project, and a project whose turns are all text
renders **unchanged**, which is the property worth having.

**A strip's identity keys on the FIRST event of its run**, and this only bites
with a live poll: keyed on the last, every poll appending another tool-only turn
renames the row and an open strip snaps shut under the reader. In an
append-based client the same defect wears different clothes — a run split across
two polls becomes two strips — so the trailing run is kept and re-rendered with
the batch that extends it. Bounded to the tail, which is not the whole-list
rewrite that would destroy scroll position.

A LONE text-free turn is not collapsed. It is a tool call somebody may well be
looking for, and hiding it behind a strip saves nothing.

The client renders a third viewer tab beside Pane and Session — bottom-anchored,
newest last, tool calls collapsed to one line and expanded on tap, and it only
auto-scrolls when the reader was already at the bottom. A reader who scrolled up
to read something is not dragged back down by an arriving turn.

### What the iOS client asked for before writing any code

Six gaps, ranked, reported against the shape rather than against a running
build — which is the cheapest moment any of them could have arrived, and the
reason the brief said so explicitly. Four were implemented; two were questions
and are answered here because the answers are measurements.

**An event needs a stable identity, and it is an iOS-specific break.** An offset
is unique within one transcript and meaningless across two: a rotated file
restarts small, so an event in the new one can carry an offset already on screen
from the old. A browser keyed by array index never meets this. A SwiftUI list
keyed by `Identifiable` does, and duplicate ids there are **not an error** — they
are undefined rendering, with the only symptom a log nobody watches. The page
now names the file (`session_id`, taken from the filename: free, and present even
on a page whose records do not carry it).

**A reset is stated, never inferred.** `reset: true` when a cursor past the end
of a shrunken file is abandoned. The server knows at the moment it decides;
making the client re-derive it from `cursor` and `size` is this codebase's
recurring failure in a new place, and a client whose inference is subtly wrong
splices two conversations together and renders it with total confidence.

**Truncation needed an escape hatch, because the phone is the last resort.**
`?at=<offset>` returns that one record whole. A browser user who hits a clamped
message opens the terminal; a phone user has none — the phone *is* the recourse,
which is the whole reason that client exists. Bounded to one record, so it cannot
threaten the ceiling a page would, and still clamped at 400k runes with the truth
reported: unbounded would fail as a truncated JSON body rather than an honest cut.

**`now` travels with the page**, so relative times in a client agree with the
listing that led there rather than drifting with the device clock. `/api/sessions`
already carried one.

Two answered rather than built:

- **`type` and `role` are identical in every record measured** — 10,881 message
  records across 25 transcripts, `(user,user)` and `(assistant,assistant)`, no
  disagreement. Twelve record types exist in a transcript; only those two reach a
  client. Switch on `type`; treat `role` as informational and an unknown value as
  a case rather than an error.
- **An empty poll costs a full round trip**, and the payload is not the cost:
  measured against the live coordinator, an empty poll is **66 bytes / ~83 ms**
  and a 40-turn page is **481 bytes / ~87 ms**. The node's own work is a seek and
  a stat; there is no cheaper path that avoids asking the agent, and saying so is
  better than implying one exists.

**Tailnet-only is an operational fact, not a constraint anything enforces.**
Raised by the iOS client while answering whether its app ever runs off-tailnet
(it does not, and never will), and it is the more useful half of that answer.
Nothing checks it and nothing could: strict ATS demands a valid certificate and
says nothing about where the host lives, and pairing accepts any `https://` URL.
A hub put behind a public certificate tomorrow would pair, work, and look
identical from inside the client — no error, no warning, nothing visible to
anyone.

So the safety argument for a read surface this wide rests on a property **no
component can verify and none would notice being withdrawn**. That is not an
objection to the current arrangement, which is right today. It is a note about
where the load is carried, written here rather than as "we are on a tailnet"
because the second version goes stale silently and the first one names what would
have to change.

### `shaba dash` — the dashboard, in this machine's browser

The address was already known and printed; what was missing was the step between
reading it and looking at it. `dash [name]` opens it, and with a name opens it
focused on that pane with the conversation showing.

**It prints the URL first and always**, so it still works over ssh or where no
opener exists — and that is the form to paste when pointing a human at a pane. A
failed opener is reported and does not fail the command; the address is already
on screen.

**WSL is why this is not one line.** The browser lives on the Windows side, and
`xdg-open` is present there and wrong — it resolves to a Linux handler. `wslview`
is the front door to Windows' own default-browser registration, with
`explorer.exe` and PowerShell as fallbacks for an install without wslu.

The pane travels in a **fragment** (`#pane=homelab`), for the reason `pair`
already uses one: a fragment is never sent to the server, so a project name does
not land in an access log or a Referer header. The page resolves it the way the
CLI resolves a pane — exact, then substring — and applies it after the first
render that actually contains rows, since matching an empty table would silently
do nothing.

### Phase 10 — the board: status at a glance, read only

Four columns, and the grouping is the whole design: **Needs you** first because
it is the only one that changes what somebody does next, then what each project
says it is *doing*, then what is waiting on somebody else, then what closed in
the last seven days.

**Read-only, and the button says so.** A board invites moving cards, and a card
here maps to a line in a hand-written `MISSION.md` — writing that back from a
parsed model would delete every reason written beside every row, which is what
`shabadoo config` and `boot add` already refuse to do. Selecting a card opens the
pane instead. That is deliberately the only action: answering a prompt from a
card would be answering a question nobody had read, the same line drawn for the
queue and for voice.

**It assembles rather than measures.** Every input was already served four other
ways — `mission_waiting`, `input_state`, `/api/tasks`, `/api/missions/resolved` —
which is why it was worth building before anything that adds a store. The one
thing it needed was the resolved *rows* rather than the count: "what got
finished" is the column that makes a status view read as progress rather than as
a list of debts, and it was being measured and thrown away.

A column with nothing in it still renders with its zero stated. Hiding it would
make *nothing needs you* indistinguishable from *this view is not showing that*.

**A name collision had been silently eating a measured number.** Two `dur()`
functions, and a function declaration hoists — so the later one won for the whole
file, and `dur(median_stood)` was calling `dur(median, undefined)` and returning
`—`. The fleet panel's "typically X outstanding" had **never once shown a
figure**. Found while wiring the board, not by review: it renders as an em dash,
which is exactly what a real absence looks like.

Verified headlessly rather than by opening it, because a page that PARSES is not
a page that renders — the failure that survives a syntax check is a call to a
helper that does not exist, and it only appears when the branch runs. The check
drives `renderBoard` against a payload carrying every case and asserts each one
lands; it goes red when peer-owned rows are dropped.

### Phase 10b — reading a project's files

Asked for to read the `docs/` libraries several projects carry, reachable
otherwise only by being on the host. `GET /api/files` lists a directory or reads
a file, one shape for both — a client walking a tree does not know which it is
about to get, and making it guess produces a wrong guess.

**The confinement is the whole design.** A file browser over an agent is
otherwise arbitrary file read on somebody's machine, bounded by whatever a
handler happens to check. It is rooted at **the projects the node already
reports**: a project root is a first-class concept here, which turns an unbounded
capability into an enumerable one. An unknown project is refused *with the list
this node serves*, so a caller can correct itself without a second round trip.

**Paths are confined by RESOLVING them, never by inspecting the string.** `..`
and a symlink pointing out of the project are the same check, because rejecting a
literal `".."` is a filter somebody gets past while `EvalSymlinks` is a fact. The
symlink case is pinned separately — it is a different mechanism, not a variation
— and its fixture asserts the link is genuinely readable first, so a refusal
proves the check worked rather than the file being absent.

**"Not there" and "not allowed" return the same error**, deliberately:
distinguishing them would confirm the existence of files outside the root.

Bounds, each stated on the wire: 500 entries with `elided` counting the rest, 256
KB of text with `truncated`, and **binary reported rather than sent** — a client
cannot render it and the bytes would count against the 8 MB ceiling for nothing.

The confinement is the agent's alone. The coordinator passes the request through
without re-checking, because two copies of a security rule drift and the one that
matters is the one next to the filesystem.

### The conversation is the default view

On a comparison rather than a preference. Asked to judge the two side by side on
a phone, the operator's verdict was that the conversation **"reads better than
tmux terminal"** — and the iOS client made the same change on the same evidence,
independently. The pane is a terminal scrape wrapped for 80 columns with tool
output at the same weight as the answer; the conversation is what somebody came
to read.

The choice is remembered per browser, because a default is a starting point and
not an argument.

**And the guard must not become the preference.** A blocked pane is forced to the
Pane tab (see below), which mutates the current tab — so if that path also
recorded the choice, meeting one blocked session would silently and permanently
demote the conversation view. `chooseTab` is a person picking; `setTab` is the
mechanism and records nothing.

That bug is a **two-step sequence** — the guard rewrites the tab, and the *next*
open re-applies it — so the first version of the test could not see it: injecting
the fault into the single-call path still passed. Modelling the sequence made it
red with the exact symptom, `the preference became pane`.

### A conversation cannot show a dialog

Found by the iOS client while making the conversation the default view, and it is
structural rather than lag. **A transcript records COMPLETED messages**; a session
sitting at a permission prompt is mid-turn, and the prompt is client UI state that
has not been written anywhere yet. Measured on a live session: the pane tail held
the composer and the status line while the transcript tail was two empty events
sixteen seconds behind. It is why `asking` is scraped from the pane rather than
read out of the transcript store.

So **a blocked pane never lands on the Chat tab** — it is switched to Pane and
told why. Putting the answer keys under a view that structurally cannot render
the question is answering blind, which is the one failure this page is arranged
everywhere else to prevent. Polling does not close the gap, because the gap is
not latency.

### `shabadoo rules` — which guidance is in effect, and from where

Phase 11's second step, built as the thing that was actually needed rather than
as a layering mechanism. The layers already exist in practice and were written
down nowhere: the payload's `CLAUDE.md`, the machine's `CLAUDE.local.md` which is
never vendored, the project's own, and the nearest `MISSION.md`. Four sources,
one precedence order, and no way to ask what a session is reading.

Built because I answered that question by hand twice in one day — once diffing a
999-line live file against a 967-line payload to judge whether an install would
clobber it, and once meeting a skill whose vendored copy was three and a half
months behind. It also names any **drifted** payload file, which is the half
nothing else surfaced.

**It found a real drift on its first run**, which is the validation that matters:
a one-line indent fixed in `config/CLAUDE.md` two hours earlier and never applied
to the live copy. Then it was made to report **none** — the green case, because a
check that has only ever reported a problem has not been shown to work.

**And running it against `/tmp` announced a project called `tmp`.**
`projectRoot` falls back to the directory itself when nothing above is marked,
which is right for naming a session and wrong here: it invented a layer. A
project is a directory that SAYS it is one, so the marker is checked rather than
assumed. That case never appears in a fixture built from real projects.

### The phone pass

Every surface here was built at 1400px in a single day, and each was verified
for correctness rather than for being looked at. This is the pass they never got,
done phone-first on the operator's own comparison — the failures that mattered
today were all invisible on a desktop and obvious at 390px.

**Twenty-three distinct font sizes** existed between 0.6 and 1.5rem, because each
surface was built in a different hour and picked a number that looked right on
its own. Six tokens now, and a new value has to argue against them. Spacing got
the same treatment.

**`--tap: 44px` is the single biggest phone fix and it is invisible on a
desktop.** Every row, card, chip and tab was built where 24px is comfortable with
a mouse and unhittable with a thumb. Applied as padding rather than height, so a
two-line row grows instead of clipping.

**Body text goes UP on a phone, not down.** The instinct is to shrink to fit more
in; the measured problem was never density, it was reading.

**Four empty columns must say four different things.** "nothing here" was the
same words for *nobody is blocked on you*, *no project reports work*, *nothing is
waiting on a peer* and *nothing closed this week* — and only one of those is good
news. It is the same discipline as the rest of the page, applied to the state
that is easiest to leave generic because it is the one you see least.

Pinned headlessly: the four-column render, and a check that three quiet columns
produce three different sentences. That check goes red on the generic text, which
is how the generic text was found.

### The same project on two hosts is not a duplicate

`minutes` runs on both nodes because the hosts can do different things — one
drives Windows audio over interop, the other holds the Apple toolchain. The
design already handles the collision risk: both declare `owner: minutes-mac`, so
one session writes the `MISSION.md` and the fleet view has nothing to flag.

What it did **not** handle was telling them apart. `shaba who` printed the two
identically — same description, same mission text — so the listing could not
answer the question somebody actually has: *which of these do I want.*

**Capabilities were detected, reported on every agent report, and rendered by
nothing.** Zero references in the dashboard, the CLI or `who`. That is the third
measured-and-discarded value found in a day, after `acked_at` and the resolved
rows, and it is the same shape each time: the number reaches the API and stops.

So `who` shows **the difference, never the list** — what this host has that the
others do not. Every node reports a dozen shared entries (`git`, `docker`,
`java`) and printing them all buries the line that discriminates. `mac:
apple-toolchain audio.capture ios.build swift` against `wsl: ansible erlang
ollama` *is* the answer. Shown **only on a project that exists on more than one
node**, because everywhere else it is a fact about the host that has nothing to
do with choosing between two of them.

**And a difference against a node whose capabilities are unknown is not a
difference.** Skipping such a peer treats everything it has as absent, so a tool
both hosts hold gets reported as distinguishing one of them — unknown rendered as
absent, inside the function written to keep them apart. The whole comparison is
abandoned instead: *which host should I pick* deserves no answer over a wrong
one. Caught by a test minutes after the code was written, and pinned.

## Future phases (not yet built)

**`docs/build-plan.md` is the plan — phase 10b and 11, in order, with the reason for
the order.** Phases 0-10 are shipped and deployed; the plan no longer describes
them as work.

The short version, because a pointer nobody follows is a pointer nobody reads:

| | |
|---|---|
| ~~**8 — papercuts**~~ | **shipped** — see below |
| ~~**9 — reading a conversation on a phone**~~ | **shipped** — see above |
| ~~**10 — the board**~~ | **shipped** — see above |
| ~~**10b — browsing a project's files**~~ | **shipped** — see above |
| **11 — the ethos as a managed thing** | ~~name the drifted files~~ and ~~rule layering (`shabadoo rules`)~~ **shipped**. Proposals upward is unbuilt and remains a recorded open question |

Three questions are recorded as genuinely undecided in `docs/direction.md` —
the board's shape, how much of a conversation a phone should show, and whether a
session may ever change the ethos it obeys. None should be answered by whoever
happens to pick the work up.

Also open, and smaller: the cross-host `CLAUDE_PRESENCE` view the retired
`claude-sessions` script showed (`/agent/peers` covers the connected case), and
spawn-with-inheritance — mentioned three times, designed zero. **Scoped
broadcast shipped** — see above.

The reviewed gap list and the earlier feature backlog live in the task list.
Closed since: `hub.db` backup (the move to dm put it under borg), device-token
renewal, and every item that became phases 0-7.
