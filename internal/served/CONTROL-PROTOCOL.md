# Managed trial control API

The protocol Hyperclay Local's adapter (`trial/go-document-host.cjs`) speaks to
the managed trial host. Everything here is what this repository implements; the
one client is Local's own Node code, and the Go host is the only writer of a
served root in the managed trial.

## Transport

- The control listener from G1: the `control` URL of the `READY` line. Its
  address is loopback and its port is ephemeral.
- Every request carries `Authorization: Bearer <secret>`; the secret is the 64
  lowercase hex characters the binary read from `--control-fd`. A request with
  no header, or a wrong secret, is `401` with `{"error":"unauthorized"}`.
- Request bodies are JSON (`Content-Type: application/json`). Answers are JSON,
  except the event stream, which is newline-delimited JSON.
- Bytes travel as `{ "encoding": "utf8" | "base64", "data": "..." }`. In a
  request, `utf8` means the caller sent a string and `base64` means it sent
  binary. In an answer, a value the lane holds as a string is `utf8`, and bytes
  are `utf8` when they are valid UTF-8 text without NUL and `base64` otherwise.
  A value a lane did not name is `null`.
- A request never carries a file path. A request names a root by the id the
  `READY` line gave it (`root-0`, `root-1`, ...) plus the logical name; Go
  resolves the canonical path itself (G3), and a name that resolves outside the
  root is refused.

## `POST /v1/commit`

```json
{ "opId": "…", "root": "root-0", "name": "index.html", "kind": "browser-save",
  "expected": { "type": "checksum", "value": "…" },
  "bytes": { "encoding": "utf8", "data": "<!doctype html>…" },
  "edit": false, "safety": false, "modifiedAt": 1762000000000,
  "blockeditorRecord": { "v": 1, "rev": "…", "tag": "…" },
  "saveId": "…", "userDriven": true,
  "opHandle": "…", "headers": { "if-match": "…" }, "origin": "…",
  "captureId": "…" }
```

`kind` is one of G6's `KINDS`: `browser-save`, `data-api`, `restore`,
`guard-restore`, `sync-download`, `external-rebase`, `create`, and the ordered
room's `room-establish` and `room-final`. `bytes`,
`expected`, `blockeditorRecord`, `modifiedAt`, `saveId`, `userDriven`, `edit` and
`safety` are optional, and `userDriven` is a tri-state: absent means the save
names no provenance (Local's `ui-unknown`). `noVersionOf` is the checksum of the
bytes a `sync-download` may replace without keeping them as a version.

`room-establish` and `room-final` are a served folder's ordered room writing a
Sheet (plan 09b): the establishing commit that starts a new generation, and the
room's own commit of the edits its tabs left in it. Both carry `ifMatch`, the
logical document's ETag the room read, and are refused `changed` under the
document's lock when it is absent or no longer names the document on disk.
`room-final` runs the save lane, version included. `room-establish` keeps the
bytes it replaces as a version and reads the file again just before its rename,
as a save does, so another program's write that lands while the service admits
it is kept too. It runs no data-loss guard, because its cells are the ones
already on disk. Both record the file's last writer as `save`.

With a service attached, four more fields reach the write's consultation.
`opHandle` is the opId the service sent with this commit, echoed in every
consultation call so the service finds its own state by it. `headers` are the
request headers Local's lanes read, by lower-case name, sent with `admit`.
`origin` names the write's origin to the service when it is not the lane's own
(a checkpoint). `captureId` is the checkpoint capture the write stores, marked
saved on `settle`.

The request runs G6's `commit` with that kind under the document's lock and
answers Local's `CommitResult` plus the frame it produced:

```json
{ "outcome": "committed" | "refused" | "indeterminate",
  "reason": null | "changed" | "…",
  "etag": null | "…", "checksum": null | "…",
  "stored": { "encoding": "utf8", "data": "…" } | null,
  "content": { "encoding": "base64", "data": "…" } | null,
  "refusal": null | { "status": 409, "code": "…",
                      "body": { … } | null, "headers": { "…": "…" } },
  "opId": "…", "cursor": "<epoch>:<seq>" }
```

`opId` is the caller's, or one Go made up when the caller sent none. `checksum`
is the lane's own checksum when it computes one (`sync-download`) and `null`
where Local answers `null`. `refusal` is the refusal the JS service decided, as
it was decided: its `status`, its `code`, its `body` and the `headers` it
answers the client with. It is `null` for every write the service did not
refuse.

Refusals by the API itself, all `400` with `{"error": "…"}`:

- an unknown `kind`: `Unknown document write kind: <kind>`, Local's message;
- `"hooks"` present in the body at all: `hooks ended in M16`, Local's message
  (the native stage has no hook carrier and Local refuses `hooks` too);
- `kind: "checkpoint"`: `checkpoint needs rooms`, because the native stage has
  no rooms to capture. (`checkpoint` is a separate entry point in Local, not a
  commit kind.)

A name Go cannot resolve, or a lane that fails before writing, answers `400`;
a write whose bytes landed but whose directory entry may not survive still
answers `200` with `outcome: "indeterminate"`, never `committed`.

## `POST /v1/checkpoint`

```json
{ "opId": "…", "root": "root-0", "name": "index.html",
  "roomIdentity": "…", "generation": 12 | null }
```

Local's checkpoint, run by this host: the JS service's checkpoint scheduler
posts one for a dirty room, and Go does the write. A checkpoint needs the JS
service (404 `{"error":"checkpoint needs the service"}` without one), a page
document and a room identity (400 otherwise). Under the document's lock, after
refusing a barred document and reading the identity, the bytes and the
snapshot, Go asks the service to render the room with `POST
/v1/render-checkpoint`: the consultation's usual fields plus `roomIdentity`,
`generation` and `current`, with `opHandle` set to this opId and `lane` `save`
and `origin` `checkpoint`. There is no `claim` and no `captureId` in that call:
the room, its target and the admission claim are the service's, found by
`opHandle`.

A `render` answer runs the save lane with origin `checkpoint`,
`userDriven: false`, `saveId: ""` and `dataLossPrev` from the file it read,
through the same lock: `admit` and `settle` run as they do for any save. The
file's identity is checked again immediately before the rename, as Local's
checkpoint does; a file that changed since it was read answers `refused` with
`invalid-identity`, and nothing replaces it.

```json
{ "kind": "ok", "revision": 4 | null,
  "written": { "encoding": "utf8", "data": "…" } | null,
  "opId": "…", "cursor": "<epoch>:<seq>" } |
{ "kind": "clean" | "current", "reason": null | "…",
  "opId": "…", "cursor": null } |
{ "kind": "refused", "reason": "…" | "invalid-identity",
  "opId": "…", "cursor": null } |
{ "kind": "indeterminate", "reason": "…",
  "opId": "…", "cursor": "<epoch>:<seq>" }
```

`ok` reports the render's `revision` and the save's `written` bytes (`null`
unless the write committed), plus the opId and its frame's cursor, whatever the
save's outcome other than indeterminate. `clean`, `current` and `refused` are
the render's own answers passed through, with its `reason`. `refused` with
`invalid-identity` is the identity check before the rename.

A barred document, or a service that cannot be reached, answers `503` with
`{"reason":"unconfirmed","retryable":true}` or
`{"reason":"service-unavailable","retryable":true}` and a `Retry-After`, so the
service's checkpoint throws and its scheduler retries.

## `POST /v1/artifact`

```json
{ "opId": "…", "root": "root-0", "name": "index.html",
  "artifactId": "…", "type": "recovered-copy",
  "logical": { "encoding": "utf8", "data": "…" } }
```

A recovered copy the service produced outside any consultation: a room the
service retired over a frame it received, not over a document write. A
consultation's artifact batches write their recovered copies themselves; this
route is the same write (`writeArtifact`, under the document's lock) for a copy
with no write to carry it. It needs the JS service (404
`{"error":"artifacts need the service"}` without one); `type` must be
`recovered-copy` or `kept-data` (400 otherwise), because a safety version exists
only inside the write it protects. Under the document's lock the copy is written
with Local's recovered-copy naming, under the named root's own recovered folder.

`kept-data` is the last known data people added to a page: its tags marked
`live kept`, one after another. It is written as `.kept-data.html` or
`.kept-data.htmlclay` into the folder of the page's versions, over the one before.

```json
{ "artifactId": "…", "type": "recovered-copy", "root": "root-0",
  "name": "index.html", "version": "…", "sha256": "…", "error": null }
```

`200` carries the receipt whatever the write's outcome: `version` names the file
written and `sha256` is the hex SHA-256 of its bytes, or `error` says why nothing
was written (`invalid artifactId`, a payload that does not decode, `unknown
root`, `unknown artifact type`). Only a receipt without an `error` is a
recovered copy the service may record as published. An opId reused from an
earlier control write is refused with `409` `{"error":"op-reused"}`, as on
every control write.

## `POST /v1/restructure`

```json
{ "opId": "…", "root": "root-0", "kind": "move", "opHandle": "…" | null,
  "steps": [ { "from": "a.html", "to": "b.html" } ] }
```

`kind` is one of G6b's `STRUCTURE_KINDS` (`move`, `trash`, `duplicate`,
`sync-move`, `sync-trash`) or one of the two workspace kinds: `folder`, whose
steps carry only `to` and each make one new directory (never its parents), and
`empty-trash`, which takes no steps and removes everything inside the root's
`.trash/`. A step may carry `"blockeditorState": "move"` (kinds `move`, `sync-move`) or
`"blockeditorState": "drop"` (kinds `trash`, `sync-trash`): after the moves, every
completed step's page state is moved or dropped (the folder form for a
directory) inside the same exclusive section, as Local's workspace command does
after a completed step. A restructure holds the process-wide structure gate, so
no document write and no other structure change runs until it answers. Go
resolves both names of every step and answers Local's `StructureResult`:

```json
{ "outcome": "committed" | "partial" | "failed" | "refused",
  "completed": 1, "reason": null | "ENOENT" | "…",
  "refusal": { "status": 409, "code": "…", "body": {…}, "headers": {…} } | null,
  "blockeditorState": null | "ENOENT" | "…",
  "opId": "…", "cursor": "<epoch>:<seq>" }
```

A restructure is not a document commit, so it appends no frame; `cursor` is
where the stream stands when it answers.

With a service attached, the five `STRUCTURE_KINDS` consult it inside the
structure gate, before the first move: `move`, `trash`, `duplicate`,
`sync-move` and `sync-trash` post `/v1/structure/prepare` with the
consultation's usual fields (`origin` is the kind, `opHandle` the body's) and
`steps`, each step the kind, its root-relative `from` and `to` names
(`name`), the locations those names resolve to under the root (`location`),
the canonical paths this host resolved (`canonicalPath`), and `from`'s
`isDir` and `isSymlink`. A `proceed` answer names the `holdId` the settle
releases; a service `refuse` is answered as `outcome: "refused"` with its
`reason` and its `refusal` as it was decided, and nothing moves; a service
that cannot be reached is the host's own
`refusal` `{status: 503, code: "service-unavailable"}`. After the moves, and
before the blockeditor-state work, `/v1/structure/settle` carries `holdId`,
`completed` (the steps that finished), `copiedSteps` (the indices of the
steps that copied rather than renamed, and every completed step of a
`duplicate`) and `outcome`, so the service moves the completed steps' rooms
and releases its hold. A settle without a good answer still answers the move
as it happened and retries `abort settle-failed`. The two workspace kinds,
`folder` and `empty-trash`, are not composed in the service's v1 protocol and
are not consulted.

## `POST /v1/blockeditor-state`

```json
{ "opId": "…", "root": "root-0", "op": "write",
  "name": "a.html", "to": "b.html", "record": { "v": 1, "rev": "…", "tag": "…" } }
```

`op` is one of Local's host `blockeditorState` operations, run over G4b's store:

- `write` takes `record` and writes the document's sidecar;
- `move` takes `to` and carries the sidecar to the new name;
- `moveDir` takes `to` and carries a folder's whole blockeditor-state mirror;
- `drop` removes the sidecar;
- `dropDir` removes a folder's mirror.

Each returns nothing in Local, so the answer body is `null` with status `200`.
Any other `op` is `400` with `Unknown blockeditor-state operation: <op>`. A `write`
holds the document's lock; `move`, `moveDir`, `drop` and `dropDir` hold the
structure gate.

## `POST /v1/snapshot/take`

```json
{ "root": "root-0", "name": "a.html" }
```

Local's `getAndClearSnapshot` (`server.js:187-194`): what the document owes the
platform on its next sync upload, read once through the relay's snapshot map
(G6a's store) and cleared, so a second upload cannot send the same working state
twice.

```json
{ "snapshot": { "html": "<!doctype html>…", "userDriven": true } } |
{ "snapshot": { "html": null, "userDriven": true } } |
{ "snapshot": null }
```

`html` is the last snapshot the document relayed through `POST /_/sync`, and
`null` when only a save has written the entry. `userDriven` is the provenance
bit the document's last save left, and it is absent when neither lane named one
(Local's `undefined`, the `ui-unknown` an upload reports). `snapshot` is `null`
when the document owes nothing: no entry at all, or an entry that names neither
half. An entry older than five minutes is dropped by the host's sweep before any
caller can take it.

## `GET /v1/read?root=root-0&name=a.html`

Local's `read` (`document-host.js:137-146`), taken under the document's lock:

```json
{ "exists": true,
  "checksum": "<Local's calculateChecksum of the file's bytes>",
  "bytes": { "encoding": "utf8", "data": "…" } }
```

A file that is not there answers `200` with `{"exists": false, "checksum": null,
"bytes": null}`; an unreadable one answers `500`.

The read holds the document's lock, so it never sees a sidecar written for bytes
not yet renamed into place. After `exists`, `checksum` and `bytes` it carries
`fileSha256`, `identity` (`dev`, `ino`, `mtimeNs` as decimal strings, `size` as a
number: Node's bigint `stat`, volume serial and file index on Windows), and, for a
page document whose bytes are UTF-8, `logical` (the document with its merge state
put back) and `sidecar` (the stored blockeditor-state record as the sidecar holds it
(`v`, `rev`, `tag`, `generation`, `prev`), or null); each is null when it does not
apply.

## `POST /v1/durable`

```json
{ "root": "root-0", "name": "a.html", "checksum": "<the bytes' checksum>" }
```

```json
{ "durable": true, "checksum": "<the checksum>" } |
{ "changed": true, "checksum": "<the current checksum>" | null }
```

Under the document's lock, if the file still holds the bytes `checksum` names, Go
fsyncs the file, its blockeditor-state sidecar and their directories; the JS service
uses it to prove a checkpoint durable after an `indeterminate` write. `changed`
answers when the file holds other bytes or is not there, and changes nothing.

## `POST /v1/sync/file`

```json
{ "opId": "<16 to 64 hex>", "root": "root-0", "op": "put" | "remove",
  "rel": ".hyperclay/sync-root.json",
  "bytes": { "encoding": "utf8" | "base64", "data": "…" } }
```

```json
{ "outcome": "committed", "sha256": "<hex, put only>", "opId": "…" } |
{ "outcome": "refused", "reason": "not-allowed" | "<errno name>", "opId": "…" }
```

The files sync keeps for itself in a served folder, written by Go like every other
write. `rel` is exactly `.hyperclay/sync-root.json` (put only), or starts with
`.hyperclay/conflicts/` followed by one or more segments that are not empty, not
`.` or `..`, not hidden, and at most 255 UTF-16 units. Anything else, and any path
whose existing folders lead out of the root once links are followed, is
`not-allowed`; the versions folder is never written here. A put writes a temporary
file and renames it, making missing folders under `.hyperclay/`; a remove of a file
that is not there is `committed`. A reused opId answers 409 `op-reused`.

## `POST /v1/sync/report`

The attached service's sync state (08-sync.md, C4). Only the service calls it: the
request carries both epochs, and a detached service, or a host with no service link,
answers 404 `{"error":"no service is attached"}`.

```json
{ "seq": 41,
  "sessions": [ { "sessionId": "…", "rootId": "…", "accountId": 12, "status": "syncing",
    "running": true, "paused": null, "pendingCount": 0, "conflicts": 0, "blocked": 0,
    "lastSyncAt": null, "lastError": null, "progress": null, "removalsHeld": [],
    "record": { } } ],
  "keyRefused": false,
  "accounts": null,
  "events": [ { "id": "<session id>:<n>", "sessionId": "…", "rootId": "…", "at": "<ISO time>",
    "action": "download", "file": "apps/index.html", "type": "site" } ] }
```

- Go hands the report to the sink the app set (`Host.SetSyncSink`), then answers
  `{"ok":true,"seq":41}`. The service treats only an answer naming the seq it sent
  as an acknowledgement.
- `removalsHeld` lists what went missing here and stays on the server until the person
  answers: `{ "key", "reason", "folder", "files", "replaced" }`. `reason` is
  `attachments` (many removed at once), `disk` (missing on a disk that is back in
  `folder`) or `away` (on a disk that is not there; `replaced` when something else is).
  `POST /sync/v1/removal` on the service takes `{ "sessionId", "key", "choice" }`.
- With no sink set yet, Go answers 503 `{"error":"not-ready"}` and keeps nothing, so
  the service sends the newest state again later.
- A body that does not decode, or a negative `seq`, answers 400.
- The service keeps at most 1,000 unacknowledged events, dropping the oldest. An
  event id is `<session id>:<n>`, where `n` starts with a prefix of the service
  process, so a restarted service never repeats an id; the sink drops ids it already
  stored.

## `GET /v1/op/<opId>`

```json
{ "state": "unknown" } |
{ "state": "running" } |
{ "state": "committed", "checksum": "…", "cursor": "<epoch>:<seq>" } |
{ "state": "refused",   "cursor": "<epoch>:<seq>" } |
{ "state": "indeterminate", "checksum": "…", "cursor": "<epoch>:<seq>" }
```

`unknown` is any opId this process never saw. A caller's opId is 16 to 64
lowercase hex (400 otherwise) and new to this process: a reused one is refused
`409 {"error":"op-reused"}` while its outcome is kept. With none, Go makes one.
Outcomes are kept for this process only: the last 10,000, or 10 minutes,
whichever is smaller. Commits and restructures and blockeditor-state operations are all
recorded; an operation that failed is recorded as `refused`.

A finished commit's record also carries `answer`: the exact reply `/v1/commit`
answered for it, so a caller whose reply was lost (for example under the
`drop-reply` fault) reads the answer it missed from `/v1/op` before it retries.

## `POST /v1/fault`

```json
{ "point": "kill-before-rename", "rel": "doc.html", "count": 1 }
```

```json
{ "armed": 1 } | { "armed": 0 }
```

A harness arms one of the trial's fault points, and the next matching write takes
it: `kill-before-rename` and `kill-after-rename` kill the process on either side
of the replacing rename, `durable-fail` makes the directory sync after the rename
fail so the room is left dirty, and `drop-reply` closes a commit's connection
with no answer so a retry must ask `/v1/op` first. `rel` is the logical document
path (or path suffix) the fault fires for, `count` is how many writes take it
(1 to 100, 1 when absent), and `point: "clear"` disarms every fault and answers
`{"armed":0}`. Anything else is a 400.

`tailwind-hold` stops a save's Tailwind compile before it starts, and `rel` is
the stylesheet name, the `<name>` of `/tailwindcss/<name>.css`. The save answers
and the stylesheet stays as it was until the harness lets the compile go:

```json
{ "point": "tailwind-hold", "rel": "site", "count": 1 }
```

```json
{ "point": "release", "rel": "site" }
```

```json
{ "released": 1 } | { "released": 0 }
```

`release` lets every held compile of `rel` go on and answers how many were
waiting; an empty `rel` releases them all. A compile still refuses to write when
the document no longer holds the bytes it compiled from, so an older compile
released after a newer save installs nothing. `held` answers how many compiles of
`rel` are waiting:

```json
{ "point": "held", "rel": "site" }
```

```json
{ "held": 1 }
```

## `GET /v1/events?since=<cursor>&view=<root id>`

Newline-delimited JSON frames. A cursor is `<epoch>:<seq>`: the epoch is 16
random hex characters made once at process start, and `seq` counts frames from
1. An empty or absent `since` streams from now, replaying nothing.

Frames, in the order they happened:

```json
{ "type": "change", "root": "root-0", "event": "add" | "addDir" | "change" | "unlink" | "unlinkDir",
  "rel": "a.html", "size": 4096, "mtime": 1798563657864, "cursor": "<epoch>:<seq>" }
{ "type": "folder", "root": "root-0", "present": false | true, "cursor": "<epoch>:<seq>" }
{ "type": "commit", "root": "root-0", "kind": "browser-save", "rel": "a.html",
  "outcome": "committed" | "refused" | "indeterminate",
  "checksum": null | "…", "opId": "…", "cursor": "<epoch>:<seq>" }
{ "type": "gap", "cursor": "<epoch>:<seq>" }
```

- `change` frames are the watcher's observations of a served root. `size` and
  `mtime` (milliseconds) are what the name's row in `/v1/tree` says now, on
  `add`, `addDir` and `change`. A link, a pipe or a device has `"link": true`
  instead, because it has no row. A `change` with neither is an edit that another
  part of the app told of; the watcher's own frame follows.
- `folder` frames say that the served folder itself is gone, or is there (again).
  Only the dashboard's list needs them.
- `commit` frames are every write that reached the commit core, from any route:
  `/v1/commit` with the caller's opId, and HTTP writes (`/_/save`, a version
  restore, a guard restore, and every later writer) with an opId Go made up. The
  frame's `checksum` is the lane's checksum when it computes one, else the etag
  it stamped.
- `gap` comes first, before any other frame, when `since` names another epoch
  (a different process) or a sequence older than the ring still holds. Its
  `cursor` is where the stream stands when the client reconnects, and the
  frames that follow start from the oldest one the ring still holds.
- A `gap` also comes later in the stream, where a connected client read so slowly
  that the ring dropped frames it had not been sent. Its `cursor` is the last
  frame that was lost, and the next frame is the one after it.

The ring keeps the last 10,000 frames, and every frame of the last minute up to
250,000. An idle stream writes `{}` every 25
seconds. The stream ends when the client disconnects or the process stops.

Every `change` and `commit` frame names its `root` (the READY line's id), and its
`rel` is relative to that root. The ring is one per process, so a client for one
root ignores frames whose `root` is another's.

`view` names the root whose list somebody is looking at, for as long as the stream
is open ("The watcher").

## `GET /v1/tree?root=<id>`

Every name of a served folder that was reported, for the dashboard's list:

```json
{ "root": "root-0", "cursor": "<epoch>:<seq>", "missing": false,
  "entries": [["area", "d", 0, 1798563657864], ["area/page.html", "f", 4096, 1798563657864]] }
```

An entry is path, `d` or `f`, size, and modified time in milliseconds, by path.
Links, pipes, devices and the ignored names are left out, and no file is opened. The
rows are what the frames up to `cursor` add up to, so `/v1/events?since=<cursor>` goes
on from them. While the folder itself is gone `missing` is true and there are no
entries. The answer waits for a full check that is running.

## The watcher

Every root is checked in full every 100 ms (`SYNC_CONFIG.FILE_STABILIZATION`), and
less often when a check takes longer: a folder of 100,000 files every 15 seconds.
A page with a live stream open is looked at on its own every 250 ms, whatever the
size of the folder. A path is reported only after it has looked the same for
1000 ms, which is `awaitWriteFinish` in Local's `root-observer.js`. A name that is
gone waits as long, so a file that is moved aside while it is saved is one
`change`, and a file that was emptied waits 10 seconds for its content. A folder's
`addDir` comes before anything in it and its `unlinkDir` after. A file whose bytes
are not on this disk (`online-only`) is reported from its size and time and never
read.

When the served folder itself is gone (renamed, moved, or on a drive that was
unplugged) nothing in it is reported. It is looked for every second, and when it is
back a full check reports what changed meanwhile.

While a stream names the root as its `view`, the folders whose own time moved and
the folder on the screen are listed every 2 seconds, and the rest between full
checks is cut to 20 times what the last one took, or to 2 seconds when that is
longer: about 9 seconds with 100,000 files. `POST /v1/look {root, folder}` names the
folder on the screen, the empty name for the top one, and has it looked at now.

Changed pages are judged one by one, and first those an open tab shows: its page, or
any script or stylesheet.

The ignored paths are Local's
`IGNORED`: any leading-dot file or folder anywhere (`.hyperclay`, `.trash`,
`.DS_Store`), `node_modules`, `sites-versions`, `tailwindcss` and `Thumbs.db`.

A changed document is judged by the data-loss guard's outside-edit pass from
G7a, with external provenance, exactly as `root-observer.js` calls it: if the
bytes on disk are not the ones this host last committed there, the guard runs on
those bytes. A write this host made is therefore one `change` frame and no guard
pass; a document that loses data is one `change` frame and a guard event on
disk. The `kind: 'external'` live emission of Local's observer belongs to G9's
live hook, which the native stage does not attach.

## The full-host stage: the JS service

`--bootstrap-stdin` (instead of `--control-fd`, never both) reads one JSON line
from stdin before serving: `{"v":1,"secret":"<64 hex>","service":{"url":"http://127.0.0.1:<port>","secret":"<64 hex>","epoch":"<16 hex>"}|null}`.
The rest of stdin is unchanged: EOF still shuts the host down. READY gains
`"epoch"`, the cursor epoch. With a service attached, Go's own live hub
publishes nothing: every notification becomes a `notice` frame,
`{"type":"notice","root","rel","payload":<Local's notify payload>,"cursor"}`,
and saves are published by the service. A request carrying `X-Trial-Epoch`
must come from the attached service (`X-Trial-Peer-Epoch` is Go's epoch,
`X-Trial-Epoch` the service's), else `409 {"error":"epoch","epoch":"<Go's>"}`;
requests without it (the supervisor) are unchanged. `POST /v1/peer` replaces
the service's address after the supervisor restarts it. A page document Go
wrote without the service confirming it is listed by `GET /v1/unconfirmed`,
announced once by an `{"type":"unconfirmed","root","rel","cursor"}` frame, and
lifted by `POST /v1/reconciled {root, name}`.

A consultation (`consult.go`) sends `admit` with `current` (the `/v1/read`
snapshot read under the held lock), `versions` (the version files a stale-save
rebase reads) and the five lane headers, every one present; runs artifact
batches until an answer is not pending (at most 16); writes `safety-version`
beside the document's versions and `recovered-copy` under the named root's
`.hyperclay/recovered/`, and `kept-data` beside the versions; and sends `settle`
with the written file's `identity`. `noVersion: true` on a `proceed` says that only
the data people add to the page changes and that a recent version holds the page
itself: neither the replaced bytes nor the new ones become a version.
A failed settle after the bytes landed marks the document unconfirmed and
retries `abort settle-failed`.

With a service attached, a save-lane write (`browser-save`, `data-api`) to a
page document asks `admit` before its first backup and stores the service's
`logical` and `file` (no `canonicalForWrite`, AD2 refusal or `splitWrite` of its
own), then `settle`s after the rename and the etag record and publishes nothing
itself. A service refusal is answered with its own status, body and headers; an
unreachable service or an unconfirmed document is
`503 {"reason":"service-unavailable"|"unconfirmed","retryable":true}` with
`Retry-After: 1`, and nothing is written.

A `room-establish` write consults the same way with origin `room`, and keeps the
bytes it replaces as a save does. A `room-final` write is a save-lane write with origin `room`. The
service refuses neither as a stale page and tells the room about neither,
because the room made them; every other committed write to a page document is
told to the room (plan 09b).

A program's save-lane write (the agent lane's save, restore and data write, and a
`POST /_/api` no page sent) sends `admit` with `recover: true`; every other
`admit` sends `recover: false`. The service (`service/recover.cjs`) then keeps the
unsaved edits of a room open on the document as a `recovered-copy` artifact of
that consultation, one copy per room state, so the copy is on disk before the
first byte of the document changes. The room stays open and still holds the edits.

The other write lanes consult the service the same way:

- a `replace` write (`restore`, `guard-restore`) to a page document asks `admit`
  with `edit` and `safety` and its request kind as `origin`, stores the service's
  `logical` and `file` (no normalization, no safety backup and no `splitWrite` of
  its own; a `safety-version` artifact is written before its own version backup),
  then `settle`s with sender `server-save`;
- an `external-rebase` write asks `admit` (the service recovers the room's
  unsaved edits as artifacts) with origin `external`, writes the answered bytes,
  then `settle`s with sender `file-watcher`;
- a `sync-download` write to a page document asks no `admit`, and `settle`s once
  the bytes and the mtime are on disk with origin `sync-download` and sender
  `sync-engine`; a failed settle answers `indeterminate`;
- a `create` write to a page document asks no `admit`, and `settle`s with origin
  `create` and sender `server-save`; a failed settle answers `indeterminate`.

The watcher's observations reach the service as `/v1/observe`: after its guard
pass, for every blockeditor-document `add`, `change` and `unlink` the watcher reports,
Go takes the document's lock, reads the `/v1/read` snapshot and sends `observe`
with that `current` and the event. Every reported event is sent, the ones its
own writes cause included: the service judges its own confirmed writes `none`
from the authority's stamp, so Go keeps no record of them. A `rebase` answer
runs the `external-rebase` lane under the same lock with `expected` the
snapshot's `checksum`, so an edit that landed meanwhile refuses `changed` and is
observed on its own at the next look. An unconfirmed document is skipped (the service
reconciles it from a fresh read), and a failure is logged: the watcher has no
caller to answer.

`POST /v1/look {root, name}` asks for the same judgement of a page nobody saw
change: one that was rewritten while the app was closed, or one the service could
not judge before. It answers `{"ok":true}` once the page is judged and, when it had
to be, written. With `folder` in place of `name` it is about the dashboard's list
("The watcher") and answers at once.

`/v1/artifact-lines {html}` goes the other way: before Go shows a page that names
`claude` or `storage`, the service answers it with the tag for its data and the
script that answers its calls. The file is not changed. Without an answer the page
is shown as it is stored.

## The forwarded public routes

With a service attached, the public routes that talk to a room are the
service's. Go stays the only public listener and the only writer: it forwards
those requests to `<service>/v1/route<the public path>`, the query unchanged.
The forwarded requests are every live stream (`GET`/`HEAD` `/sync` and
`/live-sync/stream`), the relay (`POST` `/sync` and `/live-sync/save`, on the
bare address or under `/_/`), `GET`/`POST` `/_/sync/data`, `POST /_/presence`,
and the data API (`GET`/`POST` `/_/api/` and `/_/api`, and the plain
`<name>.html?data=` form). The data API is forwarded only when the document's
composed form has a live page store, which is Local's `hasPageStore`: a
`<script>` whose `merge` attribute is `page` or `page.<digits>` and whose `clay`
attribute names the `live` token. Every other request — and a data API request
to a document with no page store — keeps its native route, and with no service
attached nothing changes.

Go drops every client header named `X-Trial-*` and the client's
`Authorization`, and sets its own:

- `Authorization: Bearer <the service's secret>`;
- `X-Trial-Epoch`, Go's epoch, and `X-Trial-Peer-Epoch`, the service's;
- `X-Trial-Root`, the id of the root the request names;
- `X-Trial-Public-Origin` and `X-Trial-Public-Host`, the public origin and host
  the client asked for;
- `X-Trial-Canonical`, the canonical path Go resolved, for a data API request
  only.

Request bodies and answers stream both ways and the answer is flushed as soon
as a chunk arrives, so a live stream reaches the tab without waiting for the
service to finish; the upstream request ends when the client's does. A service
that cannot be reached answers the recoverable
`503 {"reason":"service-unavailable","retryable":true}` with `Retry-After: 1`,
and a data API write to a document the service has not confirmed answers the
same `503` with reason `unconfirmed`, without reaching the service.
