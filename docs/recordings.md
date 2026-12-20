# Recordings from the wearable: the coordinator as the receiver

**Status, 2026-12-19: live as v0.4.102 on dm** (`--recordings=/recordings
--recordings-node=wsl --recordings-marker=.recordings-disk`, bind mount
`/srv/shabadoo-recordings`), approved by Alex. Checked live with made-up data:
existing devices unaffected; a recorder token refused on every other endpoint
and able to renew; a recorder code declined by the browser without being used
up; a 25 MB upload at about 1 Mbit/s through Traefik in 215 s, landing intact on
the separate disk. homelab confirmed on 2026-12-20 that the 04:00 Proxmox image held only dm's
main disk (scsi0) and that borg has no `/srv` entries, so real recordings may be
uploaded. Keep anything that copies recordings out of `/docker/shabadoo/data`,
which borg backs up. Asked for by
shaba-esp32 (task cee07e8d) after Alex decided at about 01:25 that the receiver
belongs in shabadoo rather than in a separate service. Building and deploying it
need Alex's approval. The request, receipt and repeat rules are shaba-esp32's
`docs/upload.md` (draft 3), adopted here with the changes listed under
"Changes to draft 3".

## What it does

The iPhone app copies Opus recordings off the wearable over Bluetooth and
uploads each one to the coordinator: the audio, then a small details file. The
coordinator stores them outside the backed-up data directory, returns a receipt
once both are safely on disk and checksummed, and hands the recording to the
node that runs `minutes`. That node imports it (`minutes import --meta`), which
transcribes without delivering anything; a person reads it before it goes
anywhere. When the import is confirmed, the coordinator deletes its copy and
keeps only the receipt.

```
wearable ──BLE──► iPhone app ──PUT audio, PUT meta (recorder token)──► coordinator
                                                                         │ stores in /recordings, receipt in hub.db
                                                                         ▼
                                                     node with minutes ◄── command on the agent stream
                                                       │ GET the files (agent plane), check SHA-256
                                                       │ minutes import --meta   (transcribes, never delivers)
                                                       ▼
                                                     POST imported ──► coordinator deletes the files, keeps the receipt
```

## Why the coordinator and not a container beside it

The concern is fair: the coordinator is the single point of failure for every
node. The case for putting it here anyway is that everything the receiver needs
already exists and is already secured: enrolment by QR or code, per-device
revocable tokens with an audit trail, tenancy, and a command stream to the node
that has to do the work. A separate container would need its own credentials,
its own revocation and its own way to reach a node, which is a second security
model to keep correct.

The risk is resource exhaustion, so the receiver is bounded where it runs:

- **Streamed to disk, never buffered.** The body goes through `MaxBytesReader`
  into a temp file in the recordings directory while SHA-256 is computed on the
  way; memory use is a copy buffer, not the file.
- **25 MB per file**, refused with 413. The largest recording is about 22 MB.
- **A total quota** on the directory (default 2 GB). Over it, 503 with
  `Retry-After`: the app keeps the file and tries later, which is right, because
  the disk filling is the coordinator's problem, not the recording's.
- **At most 2 uploads at once** across the tenant, and a per-device rate limit.
  A third concurrent upload gets 503 and retries.
- **Its own disk.** On dm, `/srv/shabadoo-recordings` is a separate 4 GB virtual
  disk, excluded from the weekly Proxmox image of dm (homelab, 2026-12-19), so a
  deleted recording does not live on in a disk backup, and a full recordings
  disk cannot fill the one holding `hub.db`. Measured first: `/srv` was on the
  same disk as `/docker` and inside every weekly image.
- **No disk, no uploads.** `--recordings-marker .recordings-disk` names a file
  at the root of that disk; every upload checks for it and answers 503 when it
  is missing. If the disk failed to mount at boot, or mounted after the hub
  started, the folder beneath is just a folder on the backed-up disk, and
  recordings would land there silently. homelab also made that folder
  unwritable (root, mode 000, immutable), so there are two independent
  refusals.
- **A stalled upload holds nothing shared.** The body is read into a temp file
  before the receipt lock is taken, and a body that stops moving for 60 s is cut
  off, freeing its slot and temp file. Found by shaba-esp32: the first build
  read the body under the lock, so one stalled phone blocked every other upload.
- **Crash-safe.** Files are fsynced, renamed into place and the directory
  fsynced before `complete` is answered; temp files a crash leaves behind are
  removed at startup, since they count against the quota.

If the bounds turn out not to be enough, moving the endpoints into a second
container later costs little, because the storage, the receipts and the import
command are already behind their own interface. Starting separate costs the
whole security model up front.

## Storage

- **Directory:** `--recordings DIR`, off unless set (as `--releases` is). On dm,
  a new bind mount from `/srv/shabadoo-recordings`, deliberately NOT under
  `/docker/shabadoo/data`, which the nightly borg run backs up: a deleted
  recording would otherwise live on in months of backups. Homelab to confirm
  that path is outside every backup.
- **Files:** `<tenant>/<id>.ogg` and `<tenant>/<id>.meta.json`, written to a temp
  name, fsynced, then renamed into place. `id` must match
  `^[0-9]{6}-[0-9a-f]{4}$` before it is used in a path.
- **Receipts, in hub.db:** device id, recording id, audio SHA-256, size,
  whether the details have arrived, state (`received` → `complete` →
  `imported`), and timestamps. Nothing from the details file: no position, no
  title. An id, a checksum and a size describe the file without revealing it.
- **Never logged:** tokens, positions, titles, audio. The audit log records
  `recording.upload` and `recording.imported` with the recording id and size
  only. Nothing about recordings appears on the dashboard or in session mail.

## Endpoints (human plane, recorder scope)

| Request | Effect |
|---|---|
| `PUT /api/recordings/{id}/audio` | the Ogg file as it is, with `X-Content-SHA256`; returns the receipt |
| `PUT /api/recordings/{id}/meta` | the details file as it is; returns the receipt |
| `POST /api/devices/renew` | already exists: extends this token by 90 days |

`complete`, once true, stays true: a failed or conflicting import afterwards
does not undo that both halves were stored. The receipt and repeat rules are
draft 3's, unchanged:
`{"id","sha256","size","complete"}`, where `sha256` and `size` are computed
from the bytes written and `complete` is true only when both files are on disk
and the audio's checksum equals the one in the details. Same id and checksum
returns the same receipt; a different checksum is 409 and changes nothing. A
details file may be resent, and a known position is never replaced by
`unknown`, which means the coordinator parses the details file to compare
positions, without storing what it reads.

**Status codes the app can rely on**, matching its needs:

- 401 only when the token is unknown, expired or revoked. Tokens are checked
  against an in-memory table, so a database problem cannot produce a 401.
- 403 only when a valid token asks for something its scope does not allow.
  For the app that means a bug, never a refusal of the token; draft 3 treats
  403 as "stop and re-pair", which is acceptable but stricter than needed.
- 400 malformed id or body, 409 conflicting checksum, 413 over 25 MB: stop that
  one recording.
- 5xx (including 503 for a full quota or too many uploads at once): try later.

## The recorder scope, and fixing how scopes fail

Today a device token has one of two scopes: `""` (full) or `read`. **Any other
value is treated as full access**: `writeAllowed` returns true for every scope
except `read`, every scope may GET, and the code-minting path turns an unknown
requested scope into full. So a `recorder` token would have full access on any
build that does not know the word. That has to change before the scope exists:

1. **Fail closed on unknown scopes (ships first, on its own). BUILT
   2026-12-19, not yet deployed.** The identity
   middleware admits a request only if the scope is known: `""` everything,
   `read` the current read rules, anything else nothing (403). Minting refuses
   a scope it does not know instead of widening it, and `shabadoo pair` checks
   that the scope in the response is the one it asked for. Once this build is
   everywhere, a later downgrade can no longer turn a recorder token into a
   full one.
2. **`recorder`**: admits exactly the two upload endpoints and
   `/api/devices/renew`, and nothing else, not even a GET. Enforced in the
   middleware, where `read` is, not by handlers declining.

**Renewal:** yes. The coordinator already sends `X-Shabadoo-Token-Expires` on
every authenticated response, and `POST /api/devices/renew` slides the expiry
forward by 90 days without changing the token. The app renews whenever that
header says fewer than 30 days are left, so a phone that uploads at least once
every two months never lapses. One that is silent longer has to be paired again,
which is the right outcome for a lost phone.

**Pairing:** `shabadoo pair --scope recorder --qr` mints a single-use code that
expires in five minutes, as for any device. The QR holds one line of JSON with
the coordinator URL and that code; the app redeems it at
`POST /api/devices/redeem` for its token and keeps the token in the Keychain. A
code rather than a token means a photographed QR is useless five minutes later.

## The details file

Pinned by shaba-esp32 (2026-12-19). UTF-8 JSON, under 1 KB today; the
coordinator refuses one over 16 KB with 413. It reads only what it needs and
ignores fields it does not know, and passes the file to minutes byte for byte.

| Field | Notes |
|---|---|
| `id` | always present; must equal the id in the URL (else 400) |
| `audio.sha256` | 64 lowercase hex; present once the recording is finished; must equal the audio's |
| `audio.codec`, `audio.rate_hz`, `duration_s` | `"opus"`, `16000`, a number |
| `time_source` | `"iphone"` or `"unknown"` |
| `started_at`, `time_sync_age_s` | ISO 8601 with a UTC offset, and a number; both MISSING when `time_source` is `"unknown"` |
| `location.status` | `"fixed"`, `"approximate"` or `"unknown"` |
| `location.lat`, `lon`, `accuracy_m`, `age_s` | only when the status is not `"unknown"` |
| `location.reason` | optional, only with `"unknown"` |
| `bookmarks_s`, `title` | an array (empty today), and an optional string |

"A known position is never replaced by unknown" compares `location.status`.

## The node side: importing

**Late details are waited for.** The wearable can add a position and the clock
time up to 10 minutes after a recording starts, and the app then resends the
details. So when a recording becomes `complete` with `location.status` unknown
or `started_at` missing, the coordinator holds the import until 11 minutes after
the audio arrived, then sends the latest details. `complete` is still returned
at once, because the app deletes the wearable's copy on it.

**Nothing runs inside the node command.** A node command times out after 25
seconds, and even an import without transcription decodes the audio: minutes
measured 20.1 s and 23.5 s for a 3-hour file (ffmpeg's Opus decode alone was
17 s), which will exceed 25 s under load. So the op only starts the work: the
node acknowledges at once and runs the import in the background, inside the
long-running agent, and reports when it finishes. Transcription is a separate,
later step that never keeps the coordinator's copy alive, since the recording
is already safe on the node.

A new op on the existing agent stream, `recording_import`, sent to the node
named by `--recordings-node` (wsl today), with the id and checksum:

1. The node acknowledges the op at once, then works in the background. One
   import at a time per node.
2. It fetches both files from a new agent-plane endpoint,
   `GET /agent/recordings/{id}/{audio|meta}`, using its agent token. This is
   the release download path's shape: authenticated per request, streamed.
3. It writes them to a private temp directory and checks the audio's SHA-256
   against the receipt; a mismatch is reported, never imported.
4. It runs `minutes import --no-transcribe --meta <meta> <audio>` and reports
   the outcome to `POST /agent/recordings/{id}/result` by exit code:

   | Exit | Meaning (first stdout line) | Coordinator does |
   |---|---|---|
   | 0 | `imported <ID>` or `already imported <ID>` (deduplicated by audio SHA-256) | deletes both files, marks the receipt `imported` |
   | 75 | try later: the import lock is held, a write failed, or transcription failed after the audio was safely imported | keeps the files; the resend tries again |
   | 1 | bad input: undecodable, or the checksum disagrees with the details file | keeps the files, marks `failed`, stops resending; a person looks |
   | 3 | the recording id already holds DIFFERENT audio; nothing changed | keeps the files, marks `conflict`, stops resending; a person decides |
   | 2, other | usage error, a bug | keeps the files, marks `failed` |

5. After a 0, the node starts `minutes transcribe <ID>` in the background.
   It can be rerun after an interruption and refuses while another run of the
   same recording is going, so it needs no coordination from here. Imports are
   never delivered: `deliver` needs `--reviewed`.
6. The node deletes its temp copies whatever happens.

The coordinator sends the op when a recording becomes `complete` (or when its
11-minute wait for late details ends). The node normally reports on its own;
as a backstop, anything still `complete` and not imported is resent after 5
minutes on the coordinator's 2-minute watcher tick (the one `stuck.go` uses),
then hourly, so an offline node, or a node restarted mid-import, catches up
without the coordinator holding a copy an hour longer than it needs to. A resend during an import that is still
running gets 75 from the lock; once it has finished, 0 "already imported".

A recording still not imported a day after upload, for any reason (minutes
missing, the node offline, 75 every time), is told to a person once. A
transcription that fails is told too: the node reports its exit code. One cut
short by a restart cannot report, and re-running those is minutes' business,
since it knows which recordings lack a transcript.

A `failed` or `conflict` recording is never retried, and a person is told once,
through the same notifier as blocked sessions, with the recording id and the
outcome only: never a title, a position or a transcript. It keeps its files, so
it counts against the quota until a person deals with it. That is deliberate: deleting audio that
was never imported is the one mistake this flow must not make.

**minutes made `import` safe to repeat** (minutes-wsl, 2026-12-19; built,
waiting to be committed and installed). That was the gap shaba-esp32 found: a
second import used to exit 1 like a real failure, and folders were keyed on the
start time, so a resend could never finish and a fresh download could be
imported twice.

## Known limits, carried over

- The coordinator is tailnet-only, so the phone needs Tailscale on to upload;
  uploads wait on the phone otherwise. The wearable cannot upload directly in
  version one.
- Traefik stops reading a request after 60 seconds by default, which would cut
  off a 22 MB upload slower than about 3 Mbit/s. Homelab plans to raise it on
  the entry point; that has to be measured with a slow 25 MB upload, since the
  60 seconds is from the documentation.

## Changes to draft 3

- Paths are `/api/recordings/{id}/…` on the coordinator's host, not
  `/v1/recordings/…` on `recorder.florida.dumpr.io`.
- Tokens are shabadoo device tokens (enrolled by code, renewable, revoked with
  `shabadoo revoke`), not `recorder token create`.
- The QR carries a pairing code, not a token.
- A full quota or too many concurrent uploads is 503, retried, not a refusal.
- Storage is `/srv/shabadoo-recordings`, mounted into the coordinator.

## Order of work

1. Scopes fail closed (shabadoo, alone, deployed everywhere before step 2).
   Built 2026-12-19, with renewal answering 503 rather than 401 when it cannot
   save; waiting on Alex to deploy.
2. The `recorder` scope, `pair --scope recorder`, the two upload endpoints,
   receipts, quotas, and the `docs/mobile-client.md` entry the docs test
   requires. Built 2026-12-19 (`hub/recordings.go`), not deployed. Also built:
   the pairing page declines a recorder code without using it up, and audio
   that contradicts details already stored is 409.
3. The node side: the agent endpoints, the `recording_import` op, the resend.
   Built 2026-12-19 (`hub/recimport.go`, `node/recimport.go`,
   `--recordings-node`), not deployed. Smoke-tested through the real binary
   (upload, receipt, files on disk); the node import is tested against a
   stand-in minutes, not yet against the real one on a live coordinator.
4. Deploy: the bind mount and `--recordings` flags on dm (homelab confirms the
   path is not backed up and raises the Traefik timeout), then a slow 25 MB
   upload test and one end-to-end recording.

**Needed from others:** shaba-esp32-ios to switch the app to the new paths and
the code-based QR, and to renew on the expiry header; minutes to install
its safe-to-repeat `import` (built, exit codes above); homelab for the mount and
the timeout. (The details file's fields
are pinned above.)
