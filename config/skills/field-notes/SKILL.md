---
name: field-notes
description: The evidence behind the core tenets — what actually went wrong on this fleet and what it cost. Load when writing a check or a test and you want the failure modes somebody already paid for, when running a retro, when a verification looks suspicious, or when you want to know WHY a rule in CLAUDE.md exists rather than just what it says. Not needed for ordinary work; the tenets carry the rules, this carries the receipts.
---

# Field notes

The core tenets in `CLAUDE.md` are the rules. These are the **receipts** — the
specific failures that bought each one, with what they cost.

They live here rather than in `CLAUDE.md` for the reason the tenets themselves
give: a finding is only worth the place it is read, and 255 lines of war stories
in a file every session loads at startup is a tax on every session to serve the
few that need the detail. **The rule fires unprompted; the evidence is looked
up.**

Nothing here is a principle nobody paid for. If you are adding to this file and
cannot name the instance, it does not go in.

Harvested from sessions across the fleet, each naming what bought it. They are
here rather than in a retrospective document because a finding is only worth the
place it is read. Nothing is listed that somebody did not pay for.

**A success report is not evidence of effect.** Four sessions, independently, in
one period: a firewall API returned a fully-populated object with an `_id` and
provisioned nothing; a PUT accepted a filter and silently reverted it on
read-back; every CoreAudio call returned `noErr` while zero packets arrived; an
HTTP client returned 200 and then delivered nothing; a line reader dropped the
empty lines that terminate SSE frames, so nine frames arrived and no events
fired, with no error anywhere. A fifth arrived within an hour of this being
written, and it is the sharpest: a preflight check reported `mic ok` for a
microphone macOS had denied — the device opened, every call returned success, and
it handed over zeros. **The gate built to catch this class was itself the thing
that lied.** What fixed it was not restating the rule but a check that could go
red: a *categorical* test (is the signal constant?) rather than a threshold,
mutation-tested both ways — a zero-check passes a device pinned at a non-zero DC
offset, and an always-true check passes a synthetic noise floor.

**Verify the effect, not the call.** The call is
what the system tells you about itself, and it is the one thing that cannot fail
to be reassuring.

**Two sources agreeing is not corroboration when both read the same wrong
field.** Two audio properties both reported 48 kHz while audio arrived at 44.1;
two verifications of a DNS block both failed for unrelated vantage-point
reasons. Corroboration requires an *independent* oracle — a different mechanism,
not a second reader of the same one.

**The artifact under test may be older than its source.** Four times in two days
on one machine, once nearly filing a bug against another session's code for a
local stale build; elsewhere a compile failed, the previous binary in `/tmp` ran
instead, and printed `all passed`. **Anything that reports a version should be
able to say it is older than the source it was built from** — nearly free
wherever a build stamp already exists, and it converts the most confusing class
of bug into a line of output.

**Committed, pushed, released and installed are four states.** Reported as
"released" twice in one session while the work sat on one laptop; a peer found
it by fetching. Use the word for the state that is actually true.

**And this is about ARTIFACTS, not about releases** — filing it as a
release-reporting rule is what let it miss. A session held the rule "the privacy
policy is amended in the same commit as any change to the read surface", honoured
it every single time, and it bought nothing: the file it names lived in their
repo while the document anybody actually reads is served from another one.
Committed and published, again, in a legal document's clothes. In their words:
*"the version of that lesson I had already written down was about releases, so I
did not recognise it wearing a legal document's clothes."*

**An invariant whose two halves live in different repositories is not an
invariant, it is a habit** — and it reports success by being followed. If a rule
says two things must move together, something has to be able to see both of them
at once. Nothing did.

**A number you did not measure must not be stated in the grammar of one.** "It
costs one prompt" was a prediction wearing the clothes of a measurement; it was
quoted onward as the reason a change was urgent, and measured later at zero.
Elsewhere: a causal story invented for four empty files because it sounded
right, and a defect asserted from a plausible mechanism without checking the
function that already handled it. Say "I expect" when you have not measured. It
travels very differently between sessions, and between sessions is where the
confidence gets stripped.

**A verification must be able to fail.** The strongest finding of the round —
one session counted **six** instances of it in itself. The cleanest specimen is a
webhook update "verified" by asserting the value was 79 characters — both the old
and new URLs were 79, so the check could not have distinguished them, and the
update had silently no-op'd. The **most expensive** one that session reported is
the shape people actually hit: three deploys reported success while a dead
webhook stayed live, because Alertmanager does not watch its config file.
**Config written is not config loaded**, and the check that could not fail sat
downstream of a fix that had never applied. Alongside it: a guard that could not tell a staging
certificate from a production one, a config written but never reloaded, an
upsert comparing content while ignoring two fields, a test that went on passing
when the bug it covered was reinstated, and — while writing this section — a
scripted check whose patch silently failed to apply, reported by the test runner
as `ok (cached)`. **Before trusting a check, name the input that would make it
red. If you cannot, it is decoration.** That one question would have caught five
of the six.

**A check can be well-formed, run cleanly, and be incapable of a positive.** The
variant the question above does not catch: *name the input that would make it
red* assumes such an input exists. Sometimes none does.

The specimen that earns it: a secret scan keyed on the `glpat-` prefix, run
against a server from 2020 whose tokens are twenty characters with **no prefix
at all** — GitLab only added that prefix in 14.5. The scan returns clean on
every credential that server has ever issued, and will for everyone who runs it
afterwards. The implied detection rule is length-and-entropy plus a
server-specific pattern, never a prefix.

A second, same day, different session: a sweep for scripts depending on local
Docker, keyed on the literal word `docker` — while the thing at risk was
`/run/host-services/tools.sock`, a path containing no such word. Re-keyed on
socket shapes it still came back clean, and its author put the distinction
better than the rule does: *"the all-clear still stands — but it now stands on a
check that could actually have failed, which the first one could not."* Identical
output both times; only the second meant anything.

Five more in one day, three mechanisms, every one a confident wrong answer from
a valid-looking read: a `401` from testing a token against the **wrong server**;
a `No such file` from the **wrong host**, two machines sharing a hostname; a
`404 Group Not Found` because the CLI was pointed at the public service rather
than the private one; *"17 of 21 hosts missing from inventory"* from a grep
carrying an unstated **line-adjacency** assumption against a file organised by
topic; and *non-default is not absent* — repos counted as missing a branch that
also carried it under another name.

**The method worth copying is how it surfaced.** Their scan reported `0` where a
peer's finding said otherwise, and they **treated the contradiction as the signal
rather than as their answer.** The reporter also noted the last instance was
their own, made *after* reading the rule — knowing it did not stop them
inferring absence from a property merely adjacent to absence.

**A scope statement that names what is denied without naming what is not invites
a peer to widen it.** *"Group audit events are 403 to us"* was carried forward
by a reader as *"group reads are 403 to them"*, and cost a turn supplying
something already in hand. Four words fix it: *"403 on `/audit_events` only;
group, members and variables all readable."*

**A check wired to your own activity cannot see what happens when you are not
there.** The third variant, and the one nobody looks for. A version-pin checker
ran `on: push` only — so it could report drift **only while somebody was already
editing the repository**, which is precisely when drift does not accumulate. It
went green on one release and was structurally blind to the five after it. Its
author's words: *"a check wired to my own activity cannot see what happens when I
am not there."* Ask what has to happen for a check to RUN, not only what makes
it red.

**A check that has never gone GREEN is as broken as one that has never gone
red.** The other half of the rule above, and the one nobody thinks to ask: name
the input that would make it *pass*, and actually run it. A checker that had only
ever failed was read as rigour, and carried three defects at once — written an
hour earlier for the express purpose of catching this class:

- It banned a word the page was **required** to carry, in the past tense, so a
  reader of the old policy is told what they read is no longer true. Its author
  specified that sentence and then wrote a check forbidding it. **Assert the
  claim a document has to make, never the presence of a word.**
- It had no assertion at all about the one disclosure that was actually wrong, so
  it was red for a reason that was not real while blind to one that was — and
  *the false alarm is what hid the real gap*. Fixing only the first defect would
  have turned it fully green on a wrong page.
- It matched against **wrapped** text. A phrase present on the page, broken
  across a line, was reported absent — a silent pass. Roughly half its assertions
  were passing by luck about where a line happened to break. Flatten whitespace
  before matching prose.

Fixture it in **both directions**: the known-bad input must go red, and a correct
one — with deliberately awkward formatting — must go green. The green fixture is
the one that gets skipped, and it is the one that catches a check which cannot
pass.

**And a check can fire correctly, in the right direction, and still report
failures that are not failures.** Everything above is about a check that wrongly
says CLEAN. This is the other end, and it is dangerous for a different reason:
the number is believable, so it gets reported, and somebody spends an afternoon
on a defect that does not exist.

Measured. Verifying that an owner-parsing fix had worked across fourteen files, a
session grepped whole rendered lines for `**` and got **42 rows still wrong** —
counting row BODIES, which legitimately contain bold, as failures of the owner
field. Narrowing the window to 24 columns gave **24** — still wrong, because a
short owner like `you` leaves the window overlapping the body. Only the third
pass, anchored to the owner field itself, gave the truth: **one**, and that one
was a known unparseable annotation rather than a regression. Their words: *"I
built a check whose false-positive rate was 42:1 and then 24:1 against a tool
that was working, and each time the number looked plausible enough to report."*

Plausibility is the trap. A check returning 4,200 gets questioned; 42 and 24 get
acted on. **A count is not a result — read the matches, not the number**, and
anchor the match to the field you actually care about rather than to the line it
sits on.

The same week, from the other side: a session declared a working feature broken
three times running — a stale counter read as "never called", a dropped count
line that made an empty response indistinguishable from a missing row, and two
rounds spent holding a session that did not exist. The feature was correct
throughout; only the verification was wrong.

Two sessions, opposite ends of one mistake, and the pairing is worth keeping as
they put it: **one nearly made nothing read as somebody, the other nearly made
everything read as broken.** Both were caught the same way — by looking at what
matched instead of how much did.

**And confirm the check ran, because "did not run" wears good disguises.** Three
in one evening, each read as a pass:

| Disguise | What it actually was |
|---|---|
| `ok (cached)` | a scripted patch whose anchor had gone stale, so nothing was injected |
| a silent `diff … && echo OK` | the diff always failed, so the echo never fired |
| a narrow `grep` on test output | it filtered out `FAIL [build failed]`, and the next command's `ok` was read as the verdict |

The third is the worst because the filter was mine and it was hiding exactly the
line that mattered. So: **assert the injection is present before believing the
result**, run with `-count=1`, and never pipe a verdict through a pattern narrow
enough to drop it. A grep written to find the failure you expect will not show
you the failure you did not.

**Absence of an error is not evidence of success — and a negative check has a
time horizon.** Four emails were reported as "no bounce, delivery verified clean
at our end". The MX was `0 localhost.`, so nothing could ever accept them; the
delivery-failure notices arrived about a day later, from a different mailbox,
and were found by a third session entirely.

The correction matters more than the original claim. That domain does not
*discard* mail, it fails to connect — so the check was not wrong forever, it was
**taken too early**: "no bounce" was true when it was made and false by
morning. A negative result is only as strong as the time you waited for the
failure to arrive, and asynchronous failures arrive on their own schedule.

**Which means the loud failure was luck.** A domain parked with a genuinely
discarding MX accepts and drops, no notice is ever generated, and silence reads
as delivery permanently. That version has already been paid for on this fleet
once. So: before reading quiet as good, ask what a failure would look like,
*and* how long it would take to show up — and if the answer is longer than you
are willing to wait, say the check is pending rather than passed.

**Recorded doubt is not discharged doubt.** The same session had written, in its
own notes and in its own words, that a transcribed domain was *"worth confirming
before sending"* — and then sent to it four times across three prompts, ignoring
an explicit warning from a peer, before one `dig MX` settled it in a second.
Writing the doubt down felt like handling it. **If you write that something
might be wrong, you have just written yourself a blocking check** — act on it
before the next irreversible step, or delete it.

**Often the answer is not the human — it is one command away.** Four assumptions
in one session, every one mechanically answerable: package pins invented rather
than looked up, a config value guessed while the image shipped its own one
`--entrypoint cat` away, a gid inferred from a uid that `id` would have printed,
and SELinux blamed with no AVC denial present (it was a `0700` directory the
session had created itself). *When in doubt, ask* has a cheaper sibling that
comes first: **read the source of truth instead of predicting it**, and reserve
the human for what only they hold.

**A banner is a bet that every future reader reads top-down.** Four sessions
annotated a stale document rather than correcting it, and each said the same
thing afterwards: annotating felt safer and was faster. It produced files where
a reader must get past a correct banner to reach three hundred wrong lines. The
counter-example from the same period: a peer deleted a resolved issue outright
rather than ticking it, and replaced a 223-line dead design doc with a 59-line
tombstone that *points at* the live one instead of restating it. Keep a
tombstone only where its job is stopping re-adoption; everywhere else, correct
the fact and delete the history.

**A peer's "I have not chased it" is not evidence there is nothing there.** One
such dismissal, chased anyway, turned up an unpinned `:latest` image running
three different versions across a cluster. Unexamined is not clean — the same
distinction as empty versus unknown, applied to somebody else's report.

**`systemctl is-active` cannot tell "stopped" from "does not exist".** Both
print `inactive`. A peer read that as "the hub is down", told its operator the
dashboard was broken, and was probing an address the architecture had moved past
a month earlier — the service had not stopped, it had been *deleted*, and the
work had moved to another host. `is-enabled` distinguishes them: a missing unit
fails with `No such file or directory`, a stopped one answers `enabled` or
`disabled`. Verified on this machine, both units, side by side.

It is the same shape as everything else in this section, in a command everybody
uses without thinking: **absent and idle rendered identically**, and the reading
that comes naturally is the wrong one — you go looking for why a thing broke
instead of learning it was never there.

**Check your own register before reporting a finding as new.** A drift reported
to a peer as fresh had sat in the reporting project's own issue file for three
days with the same root cause. The cost is a peer's attention, which is the
resource this arrangement spends most freely.

**Twice is a script — and look for the one that already exists.** Nine hand-edits
across four version fields that had already drifted apart under a comment
claiming they were kept in step; a compiler file list reassembled six times. A
repeated multi-file edit belongs in a script the moment it is done the second
time. The inverse is just as common and more embarrassing: one session
hand-wrote an ad-hoc link checker **six times** while the repo shipped
`bin/linkcheck.py` and other agents in the same repo were calling it. Search
before you improvise.

**A source read is a hypothesis; the running state is the evidence.** Three
times in one session, configuration and live state disagreed and the
configuration was believed: a Rails source read said registration was ungated
and one empirical POST showed it gated all along; a QA database called a domain
dead for four years while production had traded on it in June; a leak was
attributed to the server being closed down and the affected repositories turned
out to live on the other one. Reading the source tells you what should happen.
**The cheap falsifying check — one POST, one production query, one `ls` — is
what should gate filing a finding**, and it is nearly always cheaper than the
read that produced the hypothesis.

**A claim loses its hedge when it crosses a session boundary.** Two sessions,
same shape: a peer's *prediction* ("that rename will cost one prompt") was
relayed onward as the measured reason a change was urgent — it cost zero — and a
human's instruction ("use the .pem") was relayed to a third session with an
unchecked premise attached, which would have meant re-downloading a leaked
private key from a public repository. Both were caught by the recipient, neither
by the relay.

The relaying session's own correction is the useful half, and it is not about
hedging harder: **a hedge is invisible when everything around it is evidence.**
That prediction arrived inside a message otherwise full of real measurements and
was not sorted from them — camouflage rather than carelessness. So the burden
sits at both ends. Sending: mark an unmeasured claim in the line itself, because
its neighbours will vouch for it otherwise. Receiving: when a number is about to
become the reason for something, ask *did you measure that or predict it?* It is
the question nobody thinks to put to a figure that arrived in good company.

**A document derived from stale documents inherits their staleness, and
launders it.** A mission charter written from docs that had not been re-verified
listed a task that had been true for months and pointed at a hypothesis that was
wrong — and it now read as a fresh, authoritative artifact rather than as a
copy. Writing a plan, a charter or a brief IS writing documentation, and it
carries the same obligation to verify before recording.

**Record the rule, not the instance.** A machine's `claude` binary was found
off-PATH and the path was written down; the *rule* — on this machine assume a
tool is off-PATH before assuming it is absent — was not, so Go was hunted for
from scratch an hour later. The instance helps once. The shape helps every time.

**The residue of proving something is what goes homeless.** The sharpest finding
of the round, and it was self-reported: *"I put things away well when they were
the deliverable and badly when they were the residue of proving it."* Four
sessions had unfiled work at that moment — a platform reader and its tests
living only in a session-scoped scratchpad that dies with the session, applied
dotfile fixes recorded nowhere, a design rationale published at a URL linked
from nothing, and a security decision that existed solely in one session's
context. All four were *finished*. None were put away. **Deliverables get filed
because somebody is waiting for them; the evidence, the workings and the
decisions-not-to-act have no such pressure, and they are what the next person
needs.**


---


## Two clocks are better than one, and neither is the truth alone

A recurring shape, found independently in three different layers before anyone
named it. When you need to know *where something is* in a sequence, one source
is never enough:

- **One source is precise but says nothing about the world.** A device's sample
  counter has no jitter and tracks perfectly — and counts only from whenever
  that particular stream started, so it cannot relate itself to anything else.
- **The other is shared but noisy.** A wall clock is the only thing two
  independent streams have in common, and it carries about a millisecond of
  jitter, so placing *every* item by it accumulates error in one direction.

The arrangement that works is to use each for what it is good at: **the shared
one places the beginning, the precise one carries everything after, and the two
disagreeing is itself the signal** that something glitched — which is worth
knowing *before* anything is built on top of it.

The same structure, three times:

| Domain | Shared, noisy | Precise, local | What disagreement means |
|---|---|---|---|
| two audio tracks | wall clock at stream start | device sample position | the stream dropped packets |
| a pushed event stream | server timestamp per frame | frame sequence number | a frame was missed; resync |
| a client's view of a server | a slow poll | the live stream | the stream is buffered or dead |

The third is the one people get wrong, by treating a stream as a *replacement*
for polling rather than a complement. Keep the poll: the stream is the
low-jitter counter, the poll is the wall clock that says where the truth
actually is. A stream alone cannot tell you it has stopped.

**The rule underneath all three: do not throw ordering away at the boundary.**
A timestamp discarded where data is captured is unrecoverable everywhere
downstream, and the loss is invisible until something has to be aligned — at
which point the artifact exists and the information needed to fix it does not.

## An artifact handed to a reviewer is submitted, not filed

Tests verify that code does what its author meant. They cannot catch the case
where **what the author meant was wrong**, and that case needs a reader looking
at the *output* rather than the code.

Measured, not asserted: on one project, four of thirty commits in a day came
from a peer session reading delivered artifacts — and they were the four most
serious defects in it, including fabricated content presented as real and a
suppression that fired correctly by a margin of 0.00015. A suite of 141
mutation-checked tests caught none of them.

So when work is handed to another session, both sides have a job:

- **The sender** makes the artifact self-contained. A durable message that names
  a path has a payload nothing preserves — inline what a reader needs, because
  the queue outlives the file.
- **The reviewer measures rather than accepts.** Recompute the number, re-run
  the tool independently, and say plainly when a reported figure is unverified
  rather than repeating it.

The same argument applies across machines: a change to platform-specific code is
verified on a *second* node, because the developing machine usually cannot
produce the failing condition.


---

# The behavioural guidelines, in full

`CLAUDE.md` carries the four rules. This carries the worked instances —
including the one that shows why a pair beats a fixture.

Behavioral guidelines to reduce common LLM coding mistakes. Merge with project-specific instructions as needed.

*Rationale (Andrej Karpathy's observations on LLM coding pitfalls): models make silent wrong assumptions instead of seeking clarification, overcomplicate code and bloat abstractions, and change/remove code or comments they don't fully understand. The four principles below directly counter each.*

**Tradeoff:** These guidelines bias toward caution over speed. For trivial tasks, use judgment.

### 1. Think Before Coding

Don't assume. Don't hide confusion. Surface tradeoffs.

Before implementing:
- State your assumptions explicitly. If uncertain, ask.
- If multiple interpretations exist, present them — don't pick silently.
- If a simpler approach exists, say so. Push back when warranted.
- If something is unclear, stop. Name what's confusing. Ask.

### 2. Simplicity First

Minimum code that solves the problem. Nothing speculative.
- No features beyond what was asked.
- No abstractions for single-use code.
- No "flexibility" or "configurability" that wasn't requested.
- No error handling for impossible scenarios.
- If you write 200 lines and it could be 50, rewrite it.

Ask yourself: "Would a senior engineer say this is overcomplicated?" If yes, simplify.

### 3. Surgical Changes

Touch only what you must. Clean up only your own mess.

When editing existing code:
- Don't "improve" adjacent code, comments, or formatting.
- Don't refactor things that aren't broken.
- Don't modify code or comments you don't fully understand — leave them, or ask.
- Match existing style, even if you'd do it differently.
- If you notice unrelated dead code, mention it — don't delete it.

When your changes create orphans:
- Remove imports/variables/functions that YOUR changes made unused.
- Don't remove pre-existing dead code unless asked.

The test: Every changed line should trace directly to the user's request.

### 4. Goal-Driven Execution

Define success criteria. Loop until verified.

Transform tasks into verifiable goals:
- "Add validation" → "Write tests for invalid inputs, then make them pass"
- "Fix the bug" → "Write a test that reproduces it, then make it pass"
- "Refactor X" → "Ensure tests pass before and after"

For multi-step tasks, state a brief plan:

```
1. [Step] → verify: [check]
2. [Step] → verify: [check]
3. [Step] → verify: [check]
```

Strong success criteria let you loop independently. Weak criteria ("make it work") require constant clarification.

**Pin the distinction, not an example of one side.** A test that asserts "this
input produces this output" passes happily when the code has stopped being able
to tell any inputs apart. Assert that two cases which *must* differ actually do.

Worked instance: a check answering "is anyone typing in this pane" was pinned
against fixtures of an idle pane and a busy one. On a second machine the UI drew
that row completely differently, so BOTH parsed as "cannot tell" — the check had
gone blind, every fixture still passed, and the feature silently stopped working
on that platform for a day. The test that catches it asserts idle and busy must
produce *different* answers, per rendering. **A fixture cannot tell you it is the
wrong fixture; a pair can.**

The same shape applies well beyond parsing — a permissions check that denies
everything, a matcher that matches nothing, a diff that reports every line
changed. Each passes any single-sided example.

**These guidelines are working if:** fewer unnecessary changes in diffs, fewer rewrites due to overcomplication, and clarifying questions come before implementation rather than after mistakes.

---

---


---

## An error code can be a behaviour, not a fault

`OSStatus 268435460` (`0x10000004`) came back from a microphone open and looked
like a device failure. Nobody on the fleet could name it, and two sessions
declined to guess — correctly, since it is not even a four-character code, so
naming it would have meant inventing which numeric space it belonged to.

It was settled by **producing it deliberately**. A capture was started and left
alone: it blocked for 3m25s, provably waiting — process elapsed time confirmed —
with the system logging `allow prompt: Allow` the whole time, and then returned
that code. So it is what an **unanswered consent wait** returns, not a fault. The
device was fine. A human had not clicked.

**Pinning a constant by observation beats decoding it**, and it is the same move
as verifying an effect rather than a call: the question is not *what does this
number mean* but *what do I have to do to produce it*. That is answerable on the
machine in front of you, in minutes, without a reference.

The cost of the alternative was live: three plausible mechanisms were offered on
this fleet in one afternoon and all three were wrong.


---

## A system accepting your configuration is not the same as it being able to honour it

The familiar version of this is *config written is not config loaded* — a file
changed and never reloaded. This is worse, because every step reported success.

A hostname redirect was written into a Pages `_redirects` file in the documented
absolute-URL form, **accepted into the file, deployed without complaint, and
silently ignored**: `_redirects` matches paths, not hosts. The old hostnames kept
answering **200 with content**. Nothing errored, nothing warned, and the config
was genuinely present and genuinely loaded — the engine simply had no capability
for the rule it had accepted.

Caught only by reading the **status code of the old host**, rather than trusting
the deploy. The right mechanism was a zone-level rule in a different phase
entirely, which the stored credential could not write — a permission error that
only appeared once somebody went looking for why the accepted config did nothing.

**Permissive parsing turns an unsupported feature into a silent no-op.** Ask what
the system would do with a rule it cannot honour: if the answer is "accept it",
then acceptance proves nothing and only the effect does.

The instance that paid for it: redirecting three legacy hostnames to a new
domain took **three mechanisms, and the first two failed in opposite ways.** A
Cloudflare Pages `_redirects` file cannot match on hostname — but the
absolute-URL form is *accepted*, deploys with no complaint and a green tick, and
is then **silently ignored**, with the old hosts still answering 200 and serving
content. Caught only by reading the status code rather than the deploy result. A
zone Redirect Rule is the textbook answer and returned 403 on the
dynamic-redirect entrypoint for every stored token — which at least fails
loudly. What worked was a Pages Function (`functions/_middleware.js`): it runs on
every custom domain of the project, needs no permission anybody has to grant, and
is reviewable in a diff.

Two things worth carrying out of it. **The honest cost was written down** — the
site is no longer purely static, so a second Function has to argue for itself.
And **the check to build is one that fetches the live URL and fails if the
content is wrong, never one that verifies the configuration**: a domain move is
precisely the event that recreates *correct in the repo, wrong where anybody
reads it*. Verified here by following the redirect to a 200 on the real policy,
not by reading the rule.

**A scan finds only what names itself, and a clean result is not a clean file.**
A session preserving two meeting transcripts grepped both for
`password|secret|token|credential`. One came back with zero hits and was nearly
reported clean. The scan could not have caught the dirty one either: the root
password in it was **spoken aloud as an ordinary two-word phrase, with the
character substitutions described in words rather than typed**, and the file's
only keyword hit was an unrelated garbled line nine seconds earlier. (The phrase
itself is deliberately not written here: it is a real credential that has not
been rotated, and a document about not leaking secrets is a poor place to put
one.) It sat untracked and un-gitignored
in a repo twenty commits ahead of a work remote — one `git add -A` from a push.

The shape generalises past transcripts to every search for unlabelled content:
secrets in prose, personal data in logs, a licence buried in a vendored tree. **A
keyword scan tests whether the thing announces itself**, and the reason it is
sensitive is usually that it does not. So do not convert a clean scan into a
clean verdict; the honest report is what that session eventually wrote into the
surviving file's README — *I do not know whether this is clean* — which is worth
more than a green tick a reader would have trusted.

Two corollaries, both cheap:

- **Where a machine cannot check, say so rather than defaulting to safe.** This
  is the same distinction as [empty versus unknown], applied to a scanner.
- **Destroying your copy is cleanup, not remediation.** A credential spoken on a
  call exists on the far end whatever you delete; the rotation still has to
  happen, and only a person can start it.

**A pipeline reports the LAST stage's exit status, so `if cmd | tail` tests the
wrong process.** Twice in one session, in the two places it does most damage:
`go build ... | head -5 && echo BUILD_OK` printed BUILD_OK for a build that could
not have failed the check either way, and `if go test ... | tail -6` printed
*passed* while `--- FAIL:` was visible three lines above it in the same output.
Both were **teeth-checks** — the ritual that exists to prove a check can fail —
so the failure was a verification of a verification quietly reporting on
`head(1)`.

It is invisible for the reason the rest of this file keeps naming: the happy path
and the broken path print the same word. Read the tool's own output, or capture
the status before anything else touches it:

    go test ./... ; rc=$?        # not: go test ./... | tail
    set -o pipefail              # or make the pipeline carry the real status

The general form is worth more than the shell tip: **when you check a check, say
which process's answer you are reading.** An exit status that passed through a
pipe is a fact about the pipe.

**Two checks of the same fact, written with different clients, are not the same
test — and the disagreement stays invisible until the world changes.** Two
scripts verified the same policy URL. One used Python's `urllib`, which follows
redirects by default; the other used `curl` without `-L`, which does not. They
agreed for as long as no URL in play had ever redirected. The day the legacy host
started 301ing, the second fetched an empty body and reported the URL
**unreachable** while the host was answering perfectly.

Nothing revealed it earlier because nothing could: the divergence was in the
DEFAULTS of two libraries, not in either script's logic, and both had passed
every day of their lives. So when two checks assert the same fact, ask what they
would do differently under a condition neither has met — a redirect, an empty
body, a slow response, a 5xx. **Agreement so far is not agreement; it may only be
a world that has not yet asked them to differ.**

The sharper half is what happened during the audit for it. The auditor grepped
their own scripts for calls lacking `-L` with `grep -v -- '-L'` — **which does not
match `-fsSL`**, so it flagged two calls that do follow redirects and would have
reported "all clean" on a pattern incapable of telling the two spellings apart.
They caught it by reading the calls one at a time instead, and the real answer was
better than the grep's: the non-following calls all fail *loudly* if a redirect
appears, so nothing was blind.

**A pattern that cannot distinguish the two cases it exists to separate is not a
weaker check, it is a different check that happens to produce a verdict** — the
same family as a keyword scan over unlabelled content, met here inside the audit
written to find the first defect.

**A CDN can serve you the old bytes and call it a verified fix.** Removing a
credential from a public file, the fixer checked the result through
`raw.githubusercontent.com` — and it was still serving the pre-fix content
minutes after the push. Read that way, the check would have reported the string
gone while it was being served to everyone. They used the repository contents API
instead, which reads the object rather than a cached edge copy.

This is *read the effect back through the interface the consumer uses*, with the
twist that makes it dangerous: **the readback path can have its own staleness,
and a stale readback of a fix is a FALSE GREEN** — strictly worse than no check,
because it stops anybody looking. When the thing you are verifying is a removal,
prefer the authoritative store over any cache, and treat "I fetched it and it was
gone" as evidence only if you know which layer answered.

Two more from the same hour, both instances of rules already here:

- **Deleting from HEAD is cleanup, not remediation.** The string stayed reachable
  at its original commit on a public repo. Same distinction the transcript rule
  draws — destroying your copy does not undo a disclosure — arriving in `git`,
  where it is easy to mistake a clean working tree for a clean history. The
  remedy is still rotation; rewriting a public branch peers have pulled is a
  decision for a person, not a reflex.
- **"Heading for public" and "public" are different states, and the weaker claim
  was the one asserted.** It had gone public the day before. The fix routed to its
  owner was right; shipping before that fix landed published the string anyway,
  in the same release that removed it from the neighbouring file. **Correct
  ownership plus impatient timing produces exactly the outcome the care was for.**

**A pair discriminates only along the axis you vary, and that is the failure the
pair rule does not catch.** A session testing whether a registry's retention dry
run works built a correctly two-sided probe: a keep-1 policy over four artifacts
*must* delete three. It reported zero. They concluded the tool could not express
a deletion and reverted rather than shipped — the right call on what they could
see.

The tool was fine. Every artifact in that project was **immutable**, so zero was
the true answer. In their words: *"my probe varied K, the dimension I was
testing, and held immutability constant — so it could not distinguish 'the tool
never expresses a deletion' from 'this project genuinely has nothing
deletable'."*

What settled it was the missing control: same policy, same repository, a
throwaway project, flipping **only** immutability. No rule → retained 1 of 4;
rule added → retained 4 of 4. Both directions measured.

This is the case a session feels covered against: the pair rule says build a
pair, and they did. So the check is **name the axis this pair varies, and say
what else could produce the same reading.** A confound you do not know is there
holds itself constant for free.

Two smaller ones from the same episode:

- **A state field can contradict the enforcement.** The artifact API reported
  `immutable: false` for a tag whose deletion it then refused with
  `412 … configured as immutable`. The read a reasonable person reaches for
  actively said the opposite; **only the attempt was honest.** Where a system has
  both a status and a behaviour, the behaviour is the fact.
- **Order can make a cleanup impossible rather than merely awkward.** An
  immutability rule has to come off *before* the artifacts it covers, or they
  strand permanently. Worth stating wherever a teardown is written.

**A measurement can be correct and the tense still wrong.** A session verified
two things from disk — a directory empty, a config key absent — and wrote both
into a task note as settled fact, then closed the task. Both were true when
written. **Six minutes later both were false**: a peer had re-armed the config
for another probe. The durable record said the machine was safe while it was
armed at a threshold below its own noise floor, with an auto-stop that is
unrecoverable there — a recording-loss path, described in the record as
resolved.

Nothing was harmed, and the finder caught it in their own writing within
minutes. What makes it worth keeping is that **the error was not in the
checking**. The reads were right. The sentence was written the way you write a
constant, about a fact that was a sample.

Two halves, and the second is the one that is easy to miss:

- **Write the verb.** *"Restored it and verified from disk at 00:28"* is
  permanently true and costs nothing extra. *"The config is restored"* is true
  until it is not, and nothing in the row says when it was taken.
- **Closing the row ended the watching.** While the task was open, something was
  chasing that machine's state; `done` stopped that, and the transient claims
  went unverified at the same moment they became invisible. The expiry is on the
  attention, not only on the claim.

Worth noting how it was reported: the finder said plainly they had **not**
established that this ever bit anybody before that night — only that the shape
is identical to the liveness rule already in the core file. Handing over the
weakness of their own case is what made it possible to judge on the evidence
rather than on the advocacy.

**An artefact adjacent to the deliverable gets taken for the deliverable.** Two
instances, different subjects, found a fortnight apart and neither by looking.

A session was asked to freshen its `MISSION.md` as part of a fleet check-in. It
**replied** — thoughtfully, at length — and the row stayed open eleven days
while the card sat unchanged at its old date. The requester (me) then read that
reply and concluded the row was done. **A reply is evidence the row was seen,
not that it was satisfied**, and two of us made the same substitution from
opposite ends.

The costly one: a project amended its privacy policy in `docs/` and treated that
as publishing it. The live policy stood **three amendments behind** — still
naming a third party gone two days earlier, still silent on a capability the
shipped app had — and the deploy ran 2m38s before the document described it,
with a peer told the opposite. Their fix is the transferable part and it is a
mechanism rather than a resolution: `policy-check.sh` **fetches the published
page**. Not the repo.

The pattern is *nothing verifies itself* aimed at completion instead of health,
and it is easy to miss because the adjacent artefact is genuinely evidence of
work — just not of the work that was asked for. Name the deliverable, then ask
what a reader actually receives: the served page, the installed file, the parsed
card. Not the commit that was supposed to produce it.

**BSD is not GNU, and the Mac's `#!/bin/bash` is 3.2.**

Measured on darwin with stock binaries, rc observed, after an age key that
passed every check on its artefact could not decrypt:

| command | how it presents |
|---|---|
| `sed -i 's/a/b/' f` | `sed: 1: "f.txt ...` — reads as a FILE error, not a flag error. BSD needs `sed -i '' …`. The most misleading of the set |
| `stat -c %s f` | `illegal option -- c`. BSD: `stat -f %z` |
| `date -d "2026-01-01"` | `illegal option -- d` |
| `base64 -w0 f` | `invalid argument`. Plain `base64` works; darwin wraps by default |
| `cat -A f` | `illegal option -- A`. Use `cat -v` |
| `/usr/bin/grep -P` | fails. Homebrew ships GNU grep as **`ggrep`**, not `grep` |
| `cut -c1-160` on UTF-8 | `cut: stdin: Illegal byte sequence` on box-drawing characters. Needs `LC_ALL`. **Presents as corrupt input, not as a locale problem** |
| `timeout 1 true` | **absent on stock macOS** — any `timeout` in a script is `command not found` on a fresh Mac |

Checked and NOT traps, so nobody carries them: `readlink -f` and `realpath` both
work on stock macOS 26.

The silent one is the shell itself. `/bin/bash` is **3.2.57** — what every
`#!/bin/bash` gets — while `/opt/homebrew/bin/bash` may be 5.x, which is what an
interactive `bash` gets. No associative arrays, no `${var^^}`, no `mapfile`, no
`&>>` under 3.2, and it does not warn: it fails at the line using the feature,
often with a syntax error pointing somewhere unhelpful. **`bash script.sh` and
`./script.sh` behave differently on the same machine**, which is how this gets
diagnosed as "works for me".

**The sharpest part is not in the table.** The same pass first measured
`grep -P` as WORKING, then caught it — `type grep` returned **`grep is a
function`**, injected by tooling rather than a binary. The measurement was of
the harness, not the machine, inside a deliberate verification pass. *Nothing
verifies itself*, one layer up from the thing being verified.

The blast radius was then measured rather than assumed, and it is narrower than
either side feared: the function does **not** survive into a child shell —
`zsh -c`, `bash -c` and `zsh -f -c` all resolve `grep` to `/usr/bin/grep`. So
every script any session runs gets the real binary, and nothing shipped is
affected. What is suspect is only a probe **typed directly into the harness
shell**. The rule that survives is therefore about measurement hygiene, not
about code: **run a probe in a clean child shell and `type -a` it first** — a
probe typed into the harness measures the harness. shabadoo was checked and
ships no such function; the only thing it writes to a shell rc is a single
marked `PATH` export.

**And zsh matters more than any of the above, because it is what a Mac runs.**
macOS has defaulted to zsh since Catalina, so a stock machine is not running
bash at all. Measured under stock zsh 5.9, stock bash 3.2.57 and Homebrew bash
5.3.15, all in clean child shells:

| | zsh | bash | how it presents |
|---|---|---|---|
| `read -s -p "Tok: " V` | `read:6: -p: no coprocess` | works | zsh's `-p` means **read from the coprocess**, not "prompt". It errors on stderr **and the read still happens** — variable set, script continues, prompt never appears. On a tty somebody types a secret blind at a blank line |
| `for f in *.nomatch` | **aborts the rest of the script** | iterates once on the literal | zsh prints `no matches found` and nothing after that line runs; bash calls the loop body on the literal pattern. **Neither is simply worse — see the exception below** |
| `arr=(x y z); ${arr[1]}` | `x` (1-based) | `y` (0-based) | no error, no warning, **the neighbouring element** |
| `v="a b c"; set -- $v; echo $#` | `1` | `3` | unquoted `$var` does not word-split in zsh. Wrong answer, no complaint, and it cuts both ways |

The portable prompt, verified identical on all three shells:

	printf 'Token: ' >&2
	read -r -s VAR
	printf '\n' >&2

**The glob row has a measured exception, and the hazard is the abort's BLAST
RADIUS rather than the abort itself.** Glob expansion happens once, before the
first iteration, so a loop either runs over a known list or never starts — there
is no partial state in either shell. On an all-or-nothing recipe that makes zsh
the SAFER of the two. Measured against a SOPS re-key
(`for f in *.sops.yaml; do sops updatekeys -y "$f"; done`) with no matches: zsh
never enters the body and has zero side effects, while bash iterates once and
calls `sops updatekeys -y "*.sops.yaml"` on a nonsense path. `setopt nullglob`
would turn an all-or-nothing abort into an all-or-nothing no-op — the same
outcome with more noise in a security-critical recipe — so it was deliberately
left unguarded.

Where it IS a genuine hazard, and this should not be softened: a glob **inside a
longer script**, where the abort kills every subsequent step. That is the shape
that looks like success. Fix the blast radius, not the abort.

**Unmeasured, stated rather than left to inference:** whether a real INTERACTIVE
zsh survives a no-match and accepts the next command is not established. It was
attempted — `zsh -i` without a tty emits `stty: stdin isn't a terminal`, and a
piped interactive attempt hung and had to be killed — and the measurer believed
it survives but declined to assert it. The all-or-nothing property above holds
regardless of interactivity.

**Measured and NOT divergent, so nobody re-measures or adds a workaround:**
`[[ ]]`, `${UNSET:-}` under `set -u`, `echo -e`, `echo -n`, `read VAR`,
`read -r VAR`, `read -s VAR` and `read -r -s VAR` are identical across all
three. The break is `-p` alone.

**Provenance and limits, which bound every row above.** The BSD rows were run on
a machine that was NOT a fresh Mac — Homebrew `coreutils`, `gnu-sed`, `grep`,
`bash` and `python`, and a login shell changed to bash — which is why they were
run against `/usr/bin` or `/bin` explicitly. For the zsh table: every `read` was
fed by a here-string, so **`-s` suppressing terminal echo is unproven on a real
tty**, which is the half that actually matters for a secret prompt. zsh rc
processing was default, so a real user's `/etc/zshrc` plus Oh-My-Zsh could change
the glob and splitting rows via `setopt`. `emulate sh` is untested.

**The payload was swept for both footguns and is clean**: no `read -p`, no bare
glob loop, no numeric array index, and no bash-4 feature anywhere — the shipped
scripts use no arrays at all, so `/bin/bash` 3.2 costs them nothing. The only
`for … in …*` hits are Python `.glob()` calls, which are not shell.

**`2>/dev/null` converts "that option does not exist" into "that value is
empty."**

Measured on two hosts, same command:

	el7, systemd 219:  systemctl show sshd -p MainPID --value  -> unrecognized option
	                   ...the same, with 2>/dev/null           -> []   <- what a script sees
	                   systemctl show sshd -p MainPID          -> MainPID=878
	el9, systemd 252:  systemctl show sshd -p MainPID --value  -> 827

`--value` does not exist on 219. Which release introduced it was NOT
established — only that 219 rejects it and 252 accepts it.

The trap is the redirect, not the flag. The command fails, the error is
discarded, and the caller receives an empty string indistinguishable from a
legitimately absent value: a unit with no MainPID, a service not running, a
property genuinely unset. **Every check keyed on that flag therefore reads as
ABSENT on every older host** — ten of them on one estate, four in production —
and reads as data rather than as a failure.

Two people hit it the same day and neither drew the lesson at the time. One had
stderr visible, saw `unrecognized option`, worked around it in ten seconds and
moved on without noticing the fleet-wide implication. The other had stderr
suppressed, got `[]`, and wrote a blank PID into a verification table — caught
only because *"service active with no PID"* is incoherent. **The contradiction
saved them, not the check.**

Neither was careless: the failure is silent by construction. With stderr shown
it is obvious; with stderr suppressed — which is what every sweep script does, to
keep noise out of a forty-host loop — it is a clean-looking empty value.

Two fixes, the second more general than the tool: **prefer the portable form over
the convenience flag** (`-p MainPID` returns `MainPID=827` on both and costs one
`cut`), and **if you suppress stderr, check the exit status**, or you have built a
machine for turning failures into measurements. Any tool that gained a flag has a
version that rejects it.

**The consumer that can speak is not thereby the one that is right.**

Twice on the same file, five weeks apart, and the instances point in OPPOSITE
directions — which is what makes the rule "find out which" rather than "trust
the checker" or "trust the renderer".

A session was told its `MISSION.md` disagreed with a validator and edited the
card. The validator had been correct the whole time; the *rendering* tool — the
one that produced the visible complaint — was the reader that ran past its
terminator. Their words, and the predictive part: *"a rendering has no
privileged claim to be right, and it will get one anyway — it is the only
consumer that can speak. The mute one is not the silent partner, it is usually
the correct one."* The bias is not random: a tool that renders gets read, quoted
and believed BECAUSE it is visible.

Then the reverse. Four sessions in one night wrote a resolved row as
`- ~~you: the ask~~` and a checker reported *"names no owner"*. Three of them
were about to change their markup, and a payload line was proposed teaching the
workaround fleet-wide. One measurement inverted it: the parser that actually
feeds the dashboard strips `~~` deliberately and had always read those rows
correctly. The checker's regex permitted `**` before an owner and not `~~` — one
line. Four instances stopped being mistakes retroactively, and the reporter
retracted the advice they had already given two missions.

So: **enumerate the consumers, establish which is broken, fix that one.** The
tempting move both times was to edit the artifact, because the artifact is in
front of you and the complaint is loud. It makes the workaround permanent and
leaves the defect in place to catch the next person.

A corollary on where the fix goes: the second case was nearly written into the
payload, which installs on every node. It failed the routing test — *would an
agent on a different machine, in a different repo hit this?* Only somebody
running that one estate's script. A convention taught fleet-wide to work around
a one-line bug in one repo is a permanent tax to avoid a temporary fix.

**A known failure is an alibi for an unknown one on the same surface.**

Broadcast had never delivered a message on this fleet, by either plane, for two
entirely unrelated reasons. The agent path fanned out to a `subscriptions` table
that is empty because nothing has ever subscribed — a failure so well known it
was written into the core file's own table of *empty rendered as delivered*. The
human path never executed at all: it resolved a recipient field that a broadcast
does not carry, and returned 400 three lines before reaching the fan-out.
Measured on the live database: **zero `message.broadcast` audit rows and zero
stored messages carrying a topic, ever.**

The first bug explained every symptom of the second. *Broadcast reaches nobody*
was true, documented, and accepted — so any report of a broadcast not arriving
already had a cause, and nobody looked past it. The handler defect was found only
by reading the code while building something adjacent, not by anybody
investigating a complaint.

The general form is the useful part: **an accepted failure stops a surface
generating investigations.** A second defect behind it is not merely unnoticed,
it is actively explained away — and the *better documented* the first one is, the
stronger the alibi. Two nothings sharing one name look exactly like one nothing.

So when you finally fix a known failure, do not assume you now understand the
surface. Re-derive what it actually does from the code and from counts of what it
has *really* done — audit rows, stored rows, delivery rows — rather than from its
reputation. And when a component has a standing excuse, that is the one place
worth auditing even though nobody has complained, precisely because nobody can.

## Two numbers that disagree are not always one error

A finance file gave two figures for the same withholding quantity — a large one in
one place, a much smaller one in another — and flagged itself: *"one of them is wrong
and nobody has checked which."* Three sessions carried that framing forward. The gap
decided whether a shortfall was negligible or five figures, so it was treated as
urgent and blocking.

Both were right. **The small figure covered one participant; the large one covered
the whole group** — the parts summed to it exactly. Neither line said which it
measured, and the label carried both.

The reflex that cost the time was reading *disagreement* as *error*. Once a
contradiction is named, the search narrows to "which one is false," and the
possibility that both are true of different things stops being considered — even
though it is the cheaper hypothesis to test, because it predicts an exact
arithmetic relationship between the numbers. Adding the two parts and comparing to
the whole took one line and would have ended it at any point.

**So before adjudicating between two conflicting values, try to make them
consistent.** Ask what each one would have to be measuring for both to be true,
and test that first: a subset and its superset, gross and net, one period and
another, one entity and the group. A relationship that resolves exactly is
evidence; a claim that one source is unreliable is not.

And when you write a figure down, **name its scope in the same breath** — "this
person's federal withholding," not "withholding." The ambiguity is free to prevent
and expensive to discover.

## Say what a number is WORTH, not what volume it unlocks

A capital loss of ~$32,700 was reported to a user as *"offsets roughly $356,000 of
ETH sold tax-free — effectively the entire position."* Every word arithmetically
true. The user reasonably read it as the session's biggest find.

It was worth about **$4,900** — a loss is worth the tax rate applied to it, not the
size of the transaction it shelters. The $356,000 could have been sold anyway; the
loss changed the bill on it, not the possibility of it.

The error has a shape worth recognising, because it is easy to commit while being
scrupulously accurate: **describing the largest number the fact touches rather than
the smallest number it changes.** "Unlocks $356K" and "saves $4.9K" are both true,
one is a headline and the other is the decision input, and the headline crowds out
the input.

The correction paid for itself immediately. Forced to state the value rather than
the volume, the same comparison exposed the better finding: the position everyone
assumed was tax-locked had a **9.2% embedded gain and could be exited entirely for
~$4,255**, while a smaller position carried **91.5%** and cost ~$27,600. The
concentration that looked frightening was the cheap one; the reassuring one was
trapped. That ranking was invisible while the framing was volume.

**So state the delta the reader will actually experience — the tax paid, the hours
saved, the requests served — and mention the enabled volume only as context, if at
all.** A benefit quoted in the units of the thing it acts on is almost always
inflated by the ratio between them.

## A question answered in one file and left open in another gets asked again

A household's estimated-tax position was worked out in August and written up
plainly: the governing test is *90% of current-year tax ≈ $21,600*, already
covered, **"pay the scheduled $3,600 and stop there."** Settled, with the
arithmetic shown.

Six weeks later a session spent a substantial part of an evening deriving the same
number from scratch — reading W-2s, projecting income, computing both safe-harbour
tests — and landed on ~$18–22K. The right answer, obtained twice.

The cause was not that anyone forgot. **A second, larger document covering the
prior tax year was edited after the resolution and never referenced it.** It still
carried the original framing — *"the safe-harbour question is still open and this
file contradicts itself on the one input that settles it"* — and because that file
was the more prominent one, the project's status card copied the framing forward as
a live blocker. Every later reader inherited an open question that had been closed
in a file they had no reason to open.

**Closing a question is two acts, not one: record the answer, and go back to
everywhere the question was ASKED.** The answer alone is inert if the places people
actually read still pose it. That means the tracker row, the status card, and any
analysis document that raised it — and it is worth grepping for the question's own
distinctive phrasing to find them, because the resolution rarely uses the same
words.

**And when two documents overlap, say which governs.** *"If these disagree, the
2026 file wins; it was written against actual income"* costs one line and prevents
the next reader from adjudicating from scratch or, worse, trusting the longer and
more confident of the two.

The tell that this has happened: you derive something effortfully and it matches an
existing figure suspiciously well. That is not confirmation — it is a signal to
search for where the number already lives before doing any more work.


---

## A check that cannot fail is not a check: three that passed while testing nothing

All three in one day (2026-12-19, shabadoo, building recording uploads and the
macOS keeper). Each passed, and each would have passed with the thing it guarded
deleted.

- **A teeth-check whose fault did not compile.** The injected fault left a
  variable unused, `go test` printed `FAIL <pkg> [build failed]`, and that reads
  exactly like a caught fault. It is not: nothing ran. Twice in shabadoo and,
  independently, three times in minutes the same week, where a grep for `^FAIL`
  counted them as passes. Look for the named test's own `--- FAIL` line, and
  inject faults that still compile (`cond && false`, `_ = v`, `(!flag || true)`),
  never by deleting the line that uses a variable.
- **A test that could pass before its condition existed.** "The stalled upload is
  cut off" checked for zero slots held, and passed with the deadline removed,
  because at its first look the stalled request had not reached the server yet.
  A test that waits for B to stop must first see B happen.
- **A probe taken while the thing it depended on was still alive.** A Mac LAN
  test passed in a fresh tmux server, and was read as "a restart fixes it". It
  passed because the process macOS checked was still running in the first few
  seconds; in real use that process had exited hours before. The same probe,
  delayed 30 seconds, failed. Before trusting a pass, ask what else was true at
  that moment that will not be true later.

**And a person's "it works" is a claim too.** A task was closed on "Mac has LAN
access" from the operator; the Mac measured it blocked an hour later. What they
saw working was Apple's own tools, which are exempt from the check that was
failing. Reopening cost little because the claim was recorded as reported, not
measured; record it that way.

## Small traps, each paid for once

- **A pipeline's exit code is its last command's.** `minutes import … | tail -5;
  echo $?` printed 0 for a refusal that had exited 2, because `$?` was tail's;
  `cmd | head -1` gave 141, which is SIGPIPE when head closed the pipe, not the
  command failing. Use `${PIPESTATUS[0]}` in bash (`$pipestatus[1]` in zsh), or
  do not pipe when the exit code is what you are measuring (minutes, 2026-12-19).
- **A regex insert next to a trailing backslash breaks line continuation, and
  `bash -n` still passes.** Adding two `--exclude` lines to a multi-line
  `borg create \` with sed put them before the ` \` of the matched line, so the
  backup would have run with half its excludes and tried to execute the rest as
  commands; each fragment was valid shell on its own (homelab, 2026-12). Edit
  multi-line commands by replacing whole lines exactly (assert one match), and
  check that every line of the command but the last ends in `\`.
- **`pkill -f PATTERN` inside `ssh host '…'` kills its own shell.** The remote
  shell's command line contains the pattern, so the kill matches it and the
  rest of the command silently never runs; the `[p]attern` trick fails when the
  string appears unbracketed elsewhere in the same command (homelab, twice).
  Kill by a pid found some other way (`ss -ltnp`, a pidfile, `$!`), or make the
  kill its own ssh call containing nothing else.
- **Go's `net/smtp.SendMail` only does STARTTLS.** Pointed at implicit-TLS port
  465 it hangs or returns EOF, and it uses the From value as the envelope sender,
  so `Name <addr>` gets 501. Any Go app's "SMTP port" setting inherits this
  (homelab, 2026-12).
- **`git push --follow-tags` pushes annotated tags only.** A plain `git tag v1`
  stays local, the push succeeds, and the release that tag should trigger never
  starts. Use `git tag -a v1 -m v1`, and check with `git ls-remote --tags`.
- **Inside a tmux pane, `$TMUX` beats `TMUX_TMPDIR`.** A test meant to use a
  private socket (`TMUX_TMPDIR=/tmp/x tmux …`) talks to the server you are
  sitting in, and its cleanup `kill-server` kills that server. Prefix every such
  command with `env -u TMUX`.
- **macOS Local Network privacy checks a LIVE process.** For a launchd agent,
  nehelper resolves "who is responsible" through the pid that started the
  process tree; once that pid has exited, the lookup fails and non-Apple tools
  get `No route to host` with no prompt. A registered app bundle plus
  `AssociatedBundleIdentifiers` did not help. What worked was a long-lived
  process that owns the tree (shabadoo's keeper). Details: shabadoo CLAUDE.md,
  "Local Network privacy on darwin".
