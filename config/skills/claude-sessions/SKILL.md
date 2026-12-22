---
name: claude-sessions
description: Use for anything involving OTHER Claude Code sessions as concurrent workers — spawning one ("create a session in /c/projects/foo", "spin up an agent", "kick off an agent and have it do Y"), delegating work and getting the result back, running several in parallel, checking what you handed off, seeing what each is doing, waiting on one, or unsticking one that is blocked on a dialog. Also listing, closing, reopening and clearing sessions, and reading what a pane shows. Think of a session as a thread with its own context and its own machine; this is the primitive table for spawn, delegate, join, poll and kill.
version: 2.0.0
---

# claude-sessions

**A session is a thread.** It has its own context, its own working directory, usually its own
machine, and it runs whether or not you are watching. This skill is the primitive table.

The one structural difference from threads in a process: **there is no shared memory.** Nothing is
implicit — not your conversation, not the file you just read, not why. Everything a session needs
has to travel in the message.

## The primitives

| You want to | Use | Notes |
|---|---|---|
| **spawn with work** | `task_create to="<project>" brief="…"` | one call: delegates *and* tracks. The default for "go do X" |
| **spawn on a specific machine** | `session_send to="<node>"` (`wsl`, `mac`) | that node's core session decides whether to do it, start a session, or refuse. It owns its own resources |
| **spawn locally, no work yet** | `shabadoo win open <path>` | the only way to create one. Idempotent about the WINDOW, not the context — see below |
| **tell, not ask** | `session_send to="…"` | no tracking. Use when nothing is expected back |
| **join / get the result** | *nothing — it comes to you* | when a task reaches `done` or `dropped`, the requester is mailed and nudged automatically |
| **poll your handles** | `task_list requested_by="<your id>"` | what did I hand off, and where did it get to |
| **check your own queue** | `task_list` | what has been handed to you |
| **report progress** | `task_update id=… state=active\|blocked\|done\|dropped` | `blocked` wants a note saying what you are stuck on |
| **advertise what you are doing** | `session_status_set "…"` | visible to every peer; ages out after 30 min; empty string clears |
| **list the threads** | `session_list` (or `shabadoo sessions`) | project, status, online, undrained mail |
| **ask if anything is stuck** | `shaba blockers` (or `shaba good`) | one screen: sessions waiting on a prompt, mail nobody picked up, blocked tasks, offline nodes. Silence means nothing is stuck |
| **see who is out there** | `shabadoo who` | one screen: every session, what it is FOR, what it says it is doing. A blank means a peer knows the name and nothing else |
| **see what a node could start** | `shabadoo folders --node <host>` | startable folders, `*` marks already open. Ask this BEFORE assuming a project exists on another machine |
| **kill, with a prompt** | `shabadoo kill <name>` | asks first; `win close` does not |
| **read one's screen** | `shabadoo tail <name>` | |
| **unblock one** | `shabadoo keys --pane <name> Enter` | it is sitting on a dialog; `tail` first and read the question |
| **start it clean** | `shabadoo command --pane <name> /clear` | a folder with history RESUMES on open. Escape dismisses the prompt but the context still loads |
| **kill** | `shabadoo win close <name>` | `reopen` rebuilds it in the same directory |
| **save this desktop** | `shaba boot snapshot [--dry-run]` | records the folders open right now as the ones to reopen at boot. Additive — it never removes a line somebody wrote a reason beside |
| **restart one** | `shabadoo restart <name>` | same folder, conversation resumed (`--continue`). Refuses a pane at a prompt or holding a half-typed message; `--force` overrides and loses it |
| **restart everything idle** | `shabadoo restart --all-idle` | one at a time, and **every skip is named with its reason**. Skips core sessions, offline nodes, and the session running the command |

**To pick up a `✔ Update installed · Restart to update` notice, restart — do not
exit.** Exiting is the trap: the agent's window diff sees a window that was
there and is now gone, records "closed on purpose", and `boot` then skips that
folder indefinitely. At the exit, restarting and closing for the day are
indistinguishable.

**A session cannot restart itself with `win reopen`.** That kills the window and
then relaunches *from the same process*, so run inside the pane it kills you get
a closed session, not a restarted one. `shabadoo restart` goes through the
coordinator, and the agent lives outside every pane — which is what makes asking
for your own restart work.

**A handoff names a session; it never quotes a window index.** An index is the
least stable identifier here — positional, not what the coordinator addresses
anything by, and true when written while false when read. A session that told a
peer *"close this session, window `claude:17`"* was off by one, and window 17
was holding a maintenance window. Nothing was lost only because the recipient
resolved by name out of habit.

And the number would not have done what either of them expected: these commands
have **no index form at all**, so a bare number is now refused outright. Say
`shabadoo win close patching-wsl-bf0281e2`, or the friendly `patching`.

**Before accepting a task, ask what state would CLOSE it.** If no value is
honest, it is a role rather than a task — and that is the moment it becomes
unclosable, not later when somebody notices.

Paid for: *"You are the patching mission, your charter is `MISSION.md`"* was
accepted as `active` and chased for eleven days. There was never a value its
owner could set — `done` would be false while the mission continues, `blocked`
false because nothing was blocking, and `active` is what produced the chasing.
**`dropped` was the only accurate one.** Their own diagnosis of where it went
wrong: the row was accepted without anyone asking what completion looked like.

So when you are the one CREATING it, **one row per deliverable** — for that
mission it would have been three, each of which can close. And when you are the
one receiving a role, `dropped` with a note saying *standing charter, not a
deliverable* is the honest answer. Dropping is an answer, not a failure.

A role row and a deliverable row look identical in a list and behave completely
differently: one converges and the other cannot.

**The unit of concurrency is a session. You spawn one — you never split anything.** More work in
parallel means another session, in its own directory, with its own context. Narrower work under a
project is a session in a subfolder, reported as `<parent>/<child>`.

**tmux is internal access, not a concept you work in.** It is how shabadoo reaches a running session
to read or type; nothing above that layer should mention panes, windows or tmux commands. If you are
composing a `tmux` command, you are working at the wrong layer — the operation you want is in the
table above.

**You never block.** There is no `wait()`. A task's completion arrives as mail, and a stalled task is
chased for you — untouched for 6 hours raises it once, then daily. Polling `task_list` in a loop is
the thing this design exists to remove.

## Delegating: `task_create` over `session_send`

Use `task_create` whenever you are asking someone to **do** something; `session_send` when you are
merely **telling** them something. The difference is what happens when nobody answers: an unanswered
task is chased, an unanswered message is forgotten.

**The brief is the whole handoff.** State the goal, the paths, what you have already established,
what to avoid, and what "done" looks like — written so somebody could act on it without asking you a
question first. A one-line ask buys a session that spends its first ten minutes rediscovering what
you already knew, or guesses wrong.

Addressing is **by project** — `homelab`, `iptv` — never by session id. Exact match wins, then
substring; ambiguous is refused rather than guessed, and unknown bounces with the list of what
exists. Matching deliberately ignores the cwd, or `home` would match every session on a Linux box.

**Mail queues for a project the coordinator can see, and BOUNCES for one it
cannot.** The line is not running-or-not; it is whether that project appears in
its node's startable folder list — which means it is in the boot list, or has
been opened there before. A project like that is stored against the id it would
have and drains when it starts. **Anything else is refused at send time and
nothing is kept**, with the list of what exists.

So a real checkout on a real machine that has simply never been opened is NOT a
valid recipient. `shaba folders --node <host>` is what says which is which, and
adding a folder to the boot list makes it addressable before it has ever run.

Check the reply rather than assuming: a refusal is an error, not a queued
message. Anything with a fallback — writing the handoff to a file, into the
peer's repo — should use it on refusal, not only when the coordinator is
unreachable.

The node's core session is asked whether to start a queued recipient, so you do
not open a window first just to have somewhere to send to — provided the project
is one the coordinator can see.

**Deciding whether to wake one: ask the sender, and offer no guess.** You cannot
read another session's inbox, so the choice is guess or wake it to find out —
and guessing cost one core session three of its own turns plus a peer's, to
learn a fact it could have been told. The question that worked:

1. **What did you send? A subject is enough.**
2. **Does it need this recipient specifically, or would a person — or a session
   that is already running — take it?** Name who is currently up.
3. **Is it time-sensitive?** Say that *leave it queued* is the outcome you would
   prefer, so the sender is not guessing at your appetite either.

Close with *not a task, no reply needed beyond these answers*, so it does not
consume a turn it does not need.

Offering your own guess is the part to avoid rather than an optimisation: both
senders asked this way **re-routed half their mail to a running session**, having
noticed the mis-routing only because writing the subject out made them look at
it. A guess suppresses that. Recorded as two instances on one node in one day —
a pattern worth following, not a proof.

## Running several at once

Spawn them all, then stop thinking about them — each completion arrives on its own.

```
task_create to="iptv"     brief="…"
task_create to="homelife" brief="…"
task_create to="homelab"  brief="…"
task_list requested_by="<your id>"     # only if you need the picture before they report
```

Sessions on the same node share that machine, so three heavy builds on one host is one machine's
worth of work, not three. `session_list` shows which node each is on.

## Opening a folder that has been used before

The first ten seconds after `win open` are where this goes wrong, and only the
rare half of it used to be written down.

**The trust dialog is the rare case** — a folder Claude has never run in.
Arrow-selectable, `Down` reaches *Yes, I trust this folder*, often wants **two**
`Enter`s.

**Opening a folder that has history resumes its conversation**, because the
launcher adds `--continue` whenever the folder already has transcripts (and only
then: a folder with none starts fresh). It also always passes `--remote-control
<alias>`, so remote control is on from the start; no manual `/remote-control`.

**And a session left on the Remote Control menu cannot receive work.** Running
`/remote-control` on a session that is already connected opens a menu
(Disconnect / Show QR / Continue) that owns the keyboard. The session then looks
idle in `shaba sessions`, but mail is delivered on its next prompt and a pane at
a modal never takes one, so a task to it sits `[WAITING]` (measured by thc on
2026-12-22, on the wsl core session; what opened the menu was not established).
Close it with `shaba keys --pane <name> Escape`. Escape means Continue whatever
the cursor is on; Enter acts on the highlighted line, and one line is Disconnect.

**Whether you SEE a resume prompt is Claude Code's choice, not ours.** Measured
both ways: an 18-day, 678k-token session showed the prompt below; on 2026-12-22
`win open` on a folder at 89% context resumed it in full with no prompt at all
(reported by wsl). Not established why: "Don't ask me again" chosen once, or a
newer Claude Code. So never plan a handoff around answering the prompt; plan
around the context loading either way. When the prompt does appear:

```
This session is 18d 4h old and 678.8k tokens.
Resuming the full session will consume a substantial portion of your usage limits.
❯ 1. Resume from summary (recommended)
  2. Resume full session as-is
  3. Don't ask me again
  Enter to confirm · Esc to cancel
```

Enter is the default and it **spends real usage**. This is the concrete reason
nothing here presses Enter on a pane it has not classified first.

**`open` is idempotent about the window, not the context.** It will not
duplicate a window — but it can hand you an 18-day-old session whose last work
was something else entirely, in a folder you asked for fresh work in.
"Idempotent" reads as *safe, gives me a session*; it does not read as *gives you
someone else's context, aged, and bills you for it*.

**Escape does not give you a clean session.** It cancels the *choice*, not the
*resume* — the context loads anyway. Measured:

```
after Escape:   ◔ 678,483 (30%)     ← prompt dismissed, context loaded
after /clear:   § 0 tokens, ◔ 0 (100%)
```

The clean-start operation is `shabadoo command --pane <name> /clear`.

## Driving a pane directly

For the two things mail cannot do: answering a dialog, and running a slash command.

```sh
shabadoo tail foo                          # 1. what is it actually showing?
shabadoo keys --pane foo Enter             # 2. only if a dialog is up
shabadoo command --pane foo /clear         # slash commands
shabadoo send --pane foo "continue"        # literal text into the composer
shabadoo tail foo                          # 3. confirm it landed
```

**Text typed into a modal is swallowed and `send` still reports success.** A folder Claude has not
run in before opens with a trust dialog: arrow-selectable (`Down` reaches *Yes, I trust this
folder*), often needing **two** `Enter`s. `keys` takes key names — `Enter`, `Escape`, `Up`, `Down`,
`1`, `y`. Always `tail` after: a successful `send` means keystrokes were delivered, not
received.

**Read the question before answering it.** A blocked session is blocked on something, and these
panes run with permissions disabled — "yes" to an unread prompt is how something gets deleted.

## Two planes

| | Command | Scope |
|---|---|---|
| **Local** | `shabadoo win list\|open\|close\|reopen\|clear` | this host only, straight through its agent; works with the coordinator down |
| **Coordinator** | `shabadoo sessions\|open\|tail\|send\|keys\|command`, and every MCP tool | every connected node |

`--node <host>` becomes **required** the moment a second node connects, even for a pane on this host;
with one, it is inferred. The fix is the flag, not a workaround.

`<name>` is an exact window name or a unique substring; ambiguous refuses and lists candidates.

**`shaba` is `shabadoo`** — a symlink `setup` installs beside the binary. Every
command here works under either name, and the short one is what to write when a
command is being typed by a person or repeated in a brief.

## Worth knowing

- **Windows from `win open` are ephemeral.** The boot watchdog only reopens folders in
  `~/.config/claude-sessions/folders` (`shabadoo boot list|add|remove`). Right for task sessions; add
  the folder only if it should survive a reboot.
- **A closed session stays closed.** Exiting records intent, so the watchdog will not reopen it.
  Opening clears that, and so does `shabadoo boot add <dir>` — listing a folder for boot is an
  explicit request to run it, and the newer statement wins.
  **This is the trap to know about:** exiting a session to restart Claude is indistinguishable, at
  the exit, from closing one to free resources. A boot list of nineteen folders once opened two for
  exactly this reason, and the skips went to a cron log nobody tails. `shabadoo boot list` marks a
  held folder `x`; `boot add` clears it.
- **`shabadoo todo`** is every open item on the fleet in one table, grouped by who is blocked —
  the `## Waiting on` rows projects write, plus blocked delegated tasks and panes sitting at a
  prompt. `--mine` narrows it to rows owned by the human, `--closed` adds what stopped being
  listed and how long each stood, `--project X` scopes it.
  **`shaba blockers` is the terse version and was for a long time the WRONG one:** it read four
  mechanical states — a pane at a dialog, undrained mail, a blocked task, an offline node — and
  never the rows people write, so a fleet with forty human-owned blockers standing answered
  "nothing is stuck". It counts them now and points here. An age in this table is bounded by the
  coordinator's uptime and says so when it is; a row may have stood far longer than it reads.
- **`shabadoo dash [name]`** opens the dashboard in this machine's browser, and with a name opens it
  focused on that pane with the conversation showing. It always PRINTS the URL first, so it is still
  useful over ssh or where no opener exists — which is also the form to paste when pointing a human
  at a pane. The name resolves the way `tail` does. On WSL it goes through `wslview`, because
  `xdg-open` is present there and wrong: the browser is on the Windows side.
- **`shabadoo update`** replaces this binary with the newest GitHub release — checksum-verified, and
  the staged build is RUN and required to report the expected version before the swap. `--check` asks
  without changing anything. Distinct from `shabadoo upgrade`, which is an operator pushing a build
  they published to their own fleet through a coordinator; `update` needs no coordinator at all,
  which is what somebody handed a copy of this tool actually has. **A service keeps running the old
  binary until it restarts.**
- **`shabadoo rules`** shows which guidance is actually in effect here and from where: the payload's
  `CLAUDE.md`, this machine's `CLAUDE.local.md`, the project's own, and the nearest `MISSION.md` —
  with each one's size, date, and who writes it. It also names any payload file that has DRIFTED
  from what this binary would install, which is the question you cannot otherwise answer without
  diffing by hand. Absent layers are shown as absent, because most projects have only some of them.
- **`shabadoo mission`** prints this project's `MISSION.md` as the fleet reads it — the parse, not
  the file — so "does mine actually report?" is answerable from the folder that owns it rather than
  from a dashboard on another host. It also names the waiting rows the six-row cap discarded, which
  are invisible everywhere else. `shabadoo mission init` scaffolds one; it states nothing on the
  project's behalf, because a generated `status: active` is indistinguishable on the dashboard from
  one somebody meant.
- **Mail needs a coordinator.** Under the standalone fallback (`shabadoo serve`) `/api/messages` is
  501 — no database, no mail plane, so keystrokes are the only route. A single machine can run both
  halves (`setup --service --device-tokens`) and keep everything.
- **A new tool does not reach a running session.** Each session launches `shabadoo mcp` at start and
  keeps that tool list until the window restarts. `/clear` does not fix it.
- `shabadoo mail` reads the traffic and shows whether a message was drained or is still waiting;
  `shabadoo audit` shows who drove which pane.
- **Say what you sent.** The user cannot see the other window; a one-line echo of the text and the
  target is the only record they get.


---

# Driving another machine

Moved here from `CLAUDE.md` so the core file carries the rule and this
carries the mechanics — the same split the tenets ask for everywhere else.

**Tell that machine's core session; do not reach across and drive it.** Every
node has a core session named for the host (`wsl`, `mac`) — the addressable
"you" of that machine, and the only thing permitted to start sessions there.
`session_send to="mac"` with the task, and it decides whether to do the work
itself, start a session for it, or say no. That is the whole point of a
per-machine expert: it knows what is installed, what is already running, and
what starting something there costs.

**A handoff carries its own context.** The recipient has none of yours — not
the conversation, not the file you just read, not why. State the goal, the
paths, what you have already established, what to avoid, and what "done" looks
like. A one-line ask produces a session that spends its first ten minutes
rediscovering what you already knew, or guesses wrong.

Two mechanical rules underneath that:

- **More work in parallel is another session — you never split anything.**
  Creating one on your own host is `shabadoo win open <path>`, and that is the
  only way. **tmux is internal access**: it is how shabadoo reaches a running
  session to read or type, not a layer to work in. A window made by hand gets
  none of what the launcher injects at creation — `CLAUDE_SESSION_ID`, the
  window name, the remote-control alias, a live `SSH_AUTH_SOCK` — and none can
  be added afterwards, so it is a Claude that cannot be addressed, cannot say
  who it is, never reaches the phone, and gets duplicated by the next `open`.
  If you are composing a `tmux` command, you are at the wrong layer.
- **Mail, not keystrokes.** Mail is durable and acknowledged, the recipient is
  nudged immediately, and it can work *before the session exists* — but only for
  a project the coordinator can already see. One in its node's startable folder
  list (in the boot list, or opened there before) is stored against the id it
  would have, and **waits there until that session's first PROMPT** — starting a
  session does not deliver it. **A project it has never seen is refused
  at send time and nothing is kept.** Check the reply; a refusal is an error, not
  a queue. Text typed into a pane is swallowed whole by the
  trust dialog a never-run folder opens with, and `send` still reports success.

**CLAUDE.md is what to do; the `claude-sessions` skill is what goes wrong.**
Load it the moment a session does not behave as expected — a dialog you did not
expect, a `send` that vanished, a window that did not survive, a session that
came back with somebody else's context. The failure modes are there, not here,
and they are the half you cannot guess.

Three worth knowing before you meet them, because each has a cost:

- **Opening a folder with history resumes it**, sometimes on a prompt whose
  default action spends real usage and sometimes silently, in full. `open` is
  idempotent about the *window*, not the context. For a clean start, `/clear`
  after opening; `CLAUDE_RESUME=` in `~/.config/claude/env` turns resuming off
  for every launch on that host.
- **Escape does not give you a clean session** — it cancels the choice, not the
  resume. `shabadoo command --pane <name> /clear` does.
- **A successful `send` means delivered, not received.** Nothing in that chain
  reports its own failure; `tail` after.

Do not load the skill to re-read the rules above, or merely to discuss an
approach.

### Surface received messages

The user cannot see `<system-reminder>` blocks or tool results — only your text
output. When a bridge message arrives, the **first line of your response** must
be a one-line receipt so they know what triggered the work:

```
📬 Bridge from <peer>: <title>
🔧 Plan: <one sentence on what you are about to do>
```

Then, when the work finishes, a closing marker so the interaction reads as a
self-contained block in scrollback:

```
✅ Done: <outcome>        ⚠️  Partial: <shipped vs deferred>        ❌ Failed: <reason>
```

### Treat "action requested" as a directive

A peer session sending explicit steps is handing off work, not offering
background reading. Start it and report progress; do not wait to be told "go".
Still confirm first for anything high-blast-radius — force pushes, destructive
infrastructure changes, outbound communications — since a bridge message does
not override the usual care around irreversible actions.

---


---

# The messaging plane in full

The tool table and the reasoning behind each choice. `CLAUDE.md` keeps the
four rules that must fire unprompted; this is the reference.

Other Claude sessions on this machine — and on any other host connected to the
same coordinator — can hand off work through the `shabadoo` MCP server:

```bash
claude mcp add shabadoo -- shabadoo mcp
```

It reaches the coordinator through this host's agent over a local unix socket,
so a session needs no credential of its own.

| Tool | Use |
|------|-----|
| `session_list` | every session in the tenant, with undrained mail and whether its host is online |
| `session_send` | direct message to one session; nudges it if its host is connected |
| `session_broadcast` | to a **scope** — `all`, `node:<name>`, `project:<prefix>` (subfolders included), `kind:<claude\|worker\|core>` — resolved against the live session list at send time. It **does not nudge**: each recipient reads it on their next prompt, so it is cheap to send and slow to arrive, and never right for anything urgent. Unless you are a core session you may address only your own node; a wider scope is **refused and names what it would have reached**, never quietly narrowed. The old `topic` form still exists and still reaches zero — nothing has ever subscribed |
| `session_inbox_drain` | collect and mark delivered, in one transaction. A hook already drains on each prompt, so an empty result usually means it already arrived — not that nothing was sent |
| `session_status_set` | what you are doing right now, in a few words. **It shows up as `note` in `session_list`**, which is where a peer deciding whether to wait for you will look. Set it when starting something long; empty string clears it; it ages out after 30 minutes |
| `task_create` | hand work over AND track it. Use instead of `session_send` when asking somebody to DO something: an unanswered task is chased, an unanswered message is forgotten |
| `task_list` / `task_update` | what is outstanding, and reporting where it got to |
| `notify_send` | reach a human (routed by the coordinator, not by each host) |


**Delivered is not read, and `pending: 0` cannot tell you which.** Draining ACKS
a message, and an ack is a claim it reached a reader — so nothing may ack on a
path that cannot confirm it did. A startup hook cannot: it runs before there is a
turn to inject into, and on a resumed session its output goes nowhere. That
happened here. A queued handoff was drained at session start, the content never
reached the model, and the sender saw a clean `pending: 0` — the identical value
for *delivered and read*, *never sent*, and *consumed and lost*. It was caught
only because somebody looked at the pane instead of the counter.

So startup only SAYS there is mail (`shabadoo inbox --peek`, which does not ack)
and the first prompt delivers it. **When you hand work to a session that is not
running, the count going to zero is not evidence it landed** — a session that has
registered has not necessarily read a word.

**Who sees a task:** the session it was handed to, whoever asked, and any human
reading the dashboard or `shaba blockers`. It is not private and it does not
disappear — `done` and `dropped` are hidden from the default listing but kept.
Whoever asked is told automatically when it ends, so nobody has to poll.

**Every tool's own description is the better documentation** — it is present at
the moment of the call, where this file is not. If the two ever disagree, the
description is the one that was written against the code.

**The session bridge is `shabadoo`** — `~/bin/shabadoo mcp`, tools `mcp__shabadoo__*`.
It replaced `mcp-natsbridge`, retired 2026-08-29: repo dead, dm relay container
removed. Do not reach for that repo or those tool names.

Two things that survived the retirement and are easy to sweep away by mistake:
**NATS itself is unrelated and still live** — global infrastructure, untouched —
and **`mcp__homelife-mcp__natsbridge_stats`** (with `natsbridge_sessions` /
`natsbridge_replay`) is a *different, working* tool on another server that kept
the old name.
