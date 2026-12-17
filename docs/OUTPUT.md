# Output & the `--json` contract

The CLI has two audiences: humans at a terminal and scripts parsing output. It
serves both without compromise.

## Streams

- **stdout** is *data* — the one pipeable artifact of a command: a table, a JSON
  document, a raw message body, a one-time token, a stream of event frames.
- **stderr** is *everything else* — success/`✓` lines, warnings, prompts,
  progress, the "more results" hint, and the update notice.

They never intermix, so `openemail … > out` captures exactly the data and nothing
else, and a failed command still writes its data-or-nothing to stdout while the
error goes to stderr.

## `--json`

`--json` switches stdout to machine JSON. The shapes are a contract:

- **Single resources** are emitted as the object itself (`mailboxes get`,
  `messages get`, `domains get`, …).
- **Cursor-paginated lists** are wrapped `{ "<plural>": [ … ], "nextCursor": "<cursor|"">" }`.
  `nextCursor` is **always present** (empty string on the last page). Pass it back
  with `--cursor`, or use `--all` to drain every page client-side.
- **Delivery & append results** (`send`, `deliver inbound`, `messages append`,
  `admin pickup ingest`) are echoed as **core's exact response bytes** — so union
  discriminators (`status`), `duplicate:false`, and null `uid`/`uidValidity`/
  `threadId` are preserved verbatim rather than lost to Go's `omitempty`.
  `accounts sending-health` is echoed the same way, so a verdict core left out
  (`ok` absent: the lookup failed) stays absent rather than reading as `false`.
- **A refusal with records to publish** writes them to stdout as
  `{"error": "<code>", ...}`: `domains create` on `domain_not_verified` (with
  `record`), and `domains update` on `sending_records_not_live` (with `records`,
  the new sending mode's records as the live check found them). The command
  still exits non-zero.
- **Timestamps** are epoch **seconds** (as core emits them). Human output renders
  them in local time; `--json` keeps the raw number. One exception: an all-day
  invitation (`calendars invitations show`, the console's RSVP banner) is shown
  as its calendar dates with no time, because core sends its date as midnight
  UTC, which in local time can fall on the day before.
- **Booleans** are always real JSON `true`/`false` (never `0/1`).

Pagination exceptions (mirroring core):

- `labels messages` and `labels uids` are a **UID window** (`--uid-min/--uid-max/
  --limit`), not a cursor. Page forward with `--uid-min <lastUid+1>`. `uids` is
  the folder-sync projection (uid, modseq, flags, keywords, size, dates,
  blobHash) at up to 10000 rows a page; `messages` is the full metadata at 1000.
- `search --group-thread` is single-page (a `--cursor` there is rejected).
- Structured search pages by `--position`, not `--cursor` or `--all`.
- `search --mode hybrid|semantic` returns ranked candidates and accepts
  `--cursor`, but does not support `--all`.
- `labels list`, `sieve scripts list`, `credentials list`,
  `accounts dkim-keys list` (`{"dkimKeys": [...]}`) and
  `accounts selector-sets list` (`{"selectorSets": [...]}`) are unpaginated.

## Exit codes

| Code | Meaning |
|---|---|
| `0` | success |
| `1` | a runtime/API error (rendered on stderr) |
| `2` | a usage error (bad flags/args; also non-TTY refusing to prompt) |
| `3` | accepted but still being applied (`mailboxes suspend`/`resume`) |
| `4` | authentication required / failed (`login` needed, or a 401) |
| `130` | interrupted with Ctrl-C |

A few commands use the exit code as a signal: `sieve check` exits `1` when a
script does not compile (the report is still emitted), `deliver check` exits `1`
on a rejected recipient, and `api` exits `1` when the response status is ≥ 400.

The per-recipient send verbs — `compose`, `threads reply`, and `templates send` —
exit `1` when any recipient failed, even though the submission itself succeeded
(core answers `207`). The full per-recipient report is still printed, so a script
can notice the failure from the exit code without parsing it. `messages restore`
with several ids does the same when any id came back `not_found`: the ones that
restored still did, and the table says which.

## Errors

Every error is core's `{ "error": "<snake_case_code>", … }` envelope, surfaced as
`error: <code> (HTTP <status>): <message>` on stderr, plus any validation issues
or extra fields, plus a compile `line:col` when present. A `404` adds the honesty
note that the resource may simply not be accessible with the current key — core
never distinguishes "missing" from "not yours" (no existence leaks).
