# Cookbook

Worked flows. Set a default mailbox first so `-m` is implicit:

```sh
openemail login
openemail mailboxes use alice@example.com
```

## Provision a new mailbox that receives mail

```sh
# 1. The domain. It only exists once you PROVE you control it: publish the TXT
#    record `openemail whoami` shows, then run create. Re-running create is the
#    onboarding loop — it re-checks DNS and activates sending once the
#    oe-bounce CNAME and both DKIM CNAMEs resolve. (Receiving needs nothing
#    but your MX pointing at us.)
openemail whoami                        # shows _openemail.<domain> TXT to publish
openemail domains create example.com    # refuses with the record until it is live
openemail domains dns example.com       # what is still missing, and what resolves

# 2. The mailbox — passing --address CLAIMS it: the address→mailbox route and
#    the label are created atomically, so the mailbox receives mail from this
#    one call. A taken address answers `address_taken` and creates nothing.
openemail mailboxes create --address alice@example.com

# 3. (Optional) An IMAP/SMTP login. The username defaults to the primary
#    address, which already routes to the mailbox after step 2.
openemail credentials create <mailboxId> --kind app-password

# Verify the chain end-to-end — 200 means mail to alice@ is deliverable.
openemail deliver check --to alice@example.com
```

`--address` is the whole provisioning step; there's no separate route to create.
Give a mailbox **additional** addresses (aliases, `+tags`, a second domain) with
the routes API — and it's idempotent, so re-running a bind is a safe no-op:

```sh
openemail routes create sales@example.com --type mailbox --mailbox <mailboxId>
openemail mailboxes update <mailboxId> --address sales@example.com   # relabel to a routed address
```

Use `--without-address` instead of `--address` for an identity that receives
nothing until you bind a route.

## A disposable mailbox for a support case

Create an ephemeral mailbox when its whole identity should disappear at the end
of a short-lived workflow:

```sh
openemail mailboxes create --address case-123@example.com --ephemeral
openemail mailboxes get <mailboxId>     # shows that the mailbox is ephemeral
openemail mailboxes list               # marks it [EPHEMERAL]

# When the case is finished, delete the mailbox and type its id to confirm.
openemail mailboxes delete <mailboxId>
```

`--ephemeral` is chosen at creation and cannot be changed later. It does not set
an expiry time: delete the mailbox when the workflow is done. JSON responses
include the `ephemeral` boolean.

Deleting an ephemeral mailbox is permanent, even without `--purge`: there is no
7-day undo window and no tombstone to restore. Its identity and addresses are
released immediately; storage cleanup runs asynchronously. The interactive
confirmation warns that there is no undo and requires the mailbox id. Pass
`--yes` only when a script is meant to bypass that confirmation.

Account credentials can delete their own ephemeral mailboxes this way. For an
ordinary mailbox, account credentials can delete it with a 7-day undo window:

```sh
openemail mailboxes delete <mailboxId>
openemail mailboxes list --deleted
openemail mailboxes restore <mailboxId>
```

Waiving an ordinary mailbox's undo window requires a system key, either with
`mailboxes delete <mailboxId> --purge` or, after deletion, with
`mailboxes purge <mailboxId>`. The latter command always requires a system key;
an ephemeral mailbox has already been removed by deletion. Purge makes the
mailbox non-restorable immediately; physical storage cleanup is asynchronous.


## Send-only domain — mailboxes stay with another provider

Some domains should *send* from here while their inbound mail keeps living at
Google, Microsoft, or wherever it is today. That is a mode, not a half-finished
setup, and it is chosen at create time so the DNS checklist never asks you to
point the MX at us (which would move your inbound mail):

```sh
openemail domains create example.com --send-only
openemail domains dns example.com       # bounce CNAME + DKIM only — no MX row
```

What the platform does with a send-only domain: mail from your own mailboxes to
addresses on it is relayed to the domain's real MX like any other external
address (a route on it is a sending identity, not a place mail lands), a group
member on it is a forward, and mail reaching our MX for it directly is refused.
Nothing infers the mode from DNS — a domain left in the default while its MX
stays elsewhere gets split delivery (your users' mail lands here, everyone
else's lands there), so choose it explicitly.

Flip it later either way; `--send-only=false` turns receiving here back on and
the MX record rejoins the checklist:

```sh
openemail domains update example.com --send-only
openemail domains update example.com --send-only=false
```

## Many domains behind one MX name

A provider that runs one MX hostname for all its customers (`mx.provider.com`)
claims it once, as the `mx` vanity hostname of a domain it holds, and names it
on every customer domain with `--mx-host`. The customer domain's DNS checklist
then asks for an MX record pointing at that name, with OpenEmail's MX host still
accepted:

```sh
# 1. Claim the shared name on the provider's domain. Leave its current DNS in place.
openemail domains create provider.com
openemail domains hostnames set provider.com mx mx.provider.com

# 2. Register each customer domain and set up its recipients. Existing MX
#    records that all name mx.provider.com can serve as the ownership proof.
openemail domains create customer.com --mx-host mx.provider.com
openemail mailboxes create --address alice@customer.com
openemail deliver check --to alice@customer.com
```

Repeat for every domain and recipient using the shared hostname. If you staged
a domain with `--send-only`, run `openemail domains update customer.com --send-only=false`
before cutover to enable receiving for it.

Once all recipients are ready, publish the NS records printed by the hostname
claim to switch delivery to OpenEmail. Then check the shared hostname and each
customer domain.

```sh
openemail domains hostnames check provider.com
openemail domains dns customer.com
```

- The hostname must be the `mx` hostname of **another** domain of the same
  account (claimed is enough). Anything else answers `mx_host_unavailable`.
  The MX row counts it as live only once that claim is verified; until then
  only OpenEmail's MX host does, and the note under the table of
  `domains dns` says so.
- The MX proof needs one MX record of the domain to name the hostname. Other
  hosts beside it (a backup MX of the customer's own, or OpenEmail's) change
  nothing, but a null MX or a CNAME at the name fails it. The claiming domain
  must have proven its own control: its claim is verified, or that domain was
  not itself created through an MX or DKIM proof. Otherwise the refusal is the
  usual one, with the TXT record to publish.
- Re-running `domains create customer.com` without `--mx-host` proves with the
  hostname the domain stores. No re-run changes it: one that passes `--mx-host`
  has that hostname checked and used for the proof, but not stored.
  `--send-only` keeps it waiting: a send-only domain is asked for no MX record.
- The setting changes DNS guidance. OpenEmail delivers mail according to the
  recipient's routes and the domain's receiving settings.

Change or clear it later. Making a domain an alias and setting its MX host are
two separate updates:

```sh
openemail domains update customer.com --mx-host mx.provider.com
openemail domains update customer.com --clear-mx-host
```

While any domain names it, `mx.provider.com` cannot be released or replaced
(`hostname_in_use`). The MX HOST column of `openemail domains list --all` shows
which domains still do. A domain that names one cannot claim an mx hostname of its
own (`domain_uses_mx_host`), and one that has its own cannot name another's
(`domain_has_mx_hostname`).

## Sending modes: a provider's own SPF, DKIM and return path

A provider whose customers' domains keep the provider's own sending records
(its SPF include, its DKIM selector names, its own return path) runs those
domains in **sending modes**. An operator opens them on the account once; the
account then sets what its domains name, and each domain picks its modes.

```sh
# 1. Operator, with a system key: open sending modes on the account.
openemail accounts update "$ACC" --sending-modes true
openemail accounts get "$ACC"                # Sending modes: yes

# 2. With an account key minted without rights, set the SPF include its
#    domains name at their apex. A provider hostname needs one SPF record
#    that authorizes the platform through an include or redirect.
openemail accounts spf-include set spf.provider.com

# 3a. Either a selector set: the provider's own selector names under one of
#     its domains, paired with the platform's oe1 and oe2. Keep the id.
SET=$(openemail --json accounts selector-sets create \
  --target provider.com --oe1 gm0 --oe2 gm1 | jq -er .id)
#     Then publish once, at gm0._domainkey.provider.com and
#     gm1._domainkey.provider.com, a CNAME to the paired platform name
#     (step 6 names it).

# 3b. Or the provider's own key, signing under its own selector.
openemail accounts dkim-keys import s2026 --private-key-file key.pem

# 4. Each customer domain names its modes.
openemail domains create customer.com --send-only --bounce sender --dkim "set:$SET"
openemail domains update other.com --bounce sender --dkim "set:$SET"   # one that exists

# 5. The records the modes ask for, and whether each is live.
openemail domains dns customer.com

# 6. The provider's half: the include's record and each set's two chains.
openemail accounts sending-health "$ACC"
```

- `--bounce sender` keeps the envelope sender as submitted, so bounces go to
  the provider's own systems and the platform learns nothing of them: no
  suppression and no delivery events from bounces that arrive later. The
  domain's SPF record at its apex must include the account's include. Add
  `include:spf.provider.com` to the SPF record the domain already publishes,
  before its `all`; a second SPF record breaks SPF. `domains dns` prints that
  under the table. The account can also use the platform's SPF hostname
  directly. `accounts sending-health` then checks that the platform hostname
  publishes one valid SPF record.
- `--dkim set:<id>`: each customer domain keeps a CNAME at
  `gm0._domainkey.customer.com` to `gm0._domainkey.provider.com` (and the same
  for `gm1`). A chain counts as live when it reaches the paired platform name
  within five hops counted from the customer's alias, so keep the provider's
  half to four. `domains dns` names the platform name each alias must reach
  and, when the check fails, the chain it found.
- The same CNAME proves control at `domains create`, so a customer domain
  whose aliases already point into the set needs no `_openemail` TXT record.
  One alias is enough, and only its first hop is read: it must be a CNAME at
  the alias name itself (not one a DNAME above it makes) to the same alias
  under the set's target. A CNAME straight to OpenEmail's `oe1`/`oe2` name
  proves nothing. The target must have proven its own control by its TXT
  record (or have been created by an operator), and the domain must not be the
  target itself. A re-run without `--dkim` proves with the set the domain
  stores.
- `--dkim key:<id>`: each domain publishes the key's TXT record at
  `s2026._domainkey.customer.com`, printed by `dkim-keys import` and
  `dkim-keys get`. It is one TXT record: a value over 255 characters goes in
  as several strings of that one record, and quotes inside the value break it.
  The private key is read from `--private-key-file` only (`-` for a pipe, never
  a terminal) and is never printed. Decrypt an encrypted key first with
  `openssl pkey -in key.pem -out plain.pem`. A remote API must use HTTPS.
- A re-run of `domains create` never changes the modes of a domain that
  exists. It warns, and names the `domains update` that would.
- On a domain that already sends, `domains update --bounce/--dkim` checks the
  new mode's records live first. Until they are published it refuses
  (`sending_records_not_live`) and prints them; publish them and run the same
  update again. Moving back to `default` needs no gate.
- A domain-scoped key reaches none of the `accounts` commands above, and on a
  domain may ask only for the default modes. Setting the include, and making
  or deleting a key or set, need an account key minted without rights, or a
  system key (`credential_rights` otherwise).
- `selector-sets create` and `dkim-keys import` make a new set or key on
  every run and are not retried after a 503: list before running one again.
  Sets and keys are immutable; to change one, make a new one, move the domains,
  then delete the old one.
- A key or set cannot be deleted while any domain names it
  (`dkim_key_in_use`, `selector_set_in_use`). After moving the last domain
  off, wait ten minutes before deleting it, or relays may send that domain's
  mail unsigned.
- Closing the gate (`--sending-modes false`) is refused while any domain uses
  a mode (`sending_modes_in_use`). The include, keys and sets stay stored.
- `domains dmarc` recognizes only the platform's own selectors, so mail a
  domain signs under a key or set is classed there as a third party's.

## Send a message

```sh
# Compose a simple text message.
openemail send --from alice@example.com --to bob@example.com \
  --subject "Lunch?" --text "Are you free Thursday?"

# Send a fully-formed MIME message (raw mode) and keep a Sent copy.
openemail send --from alice@example.com --to bob@example.com --file message.eml --save
cat message.eml | openemail send --from alice@example.com --to bob@example.com
```

The result is one of: `delivered` (stored locally), `filtered` (the recipient's
Sieve discarded it — accepted, nothing stored), or `queued` (webhook / remote
forward / group / relay — the final outcome shows up in the traffic log). Each
send generates a ULID `X-Delivery-Id` and reuses it on retry, so a 5xx never
duplicates the message.

## Reply to a conversation

```sh
# Everything but the body is derived from the thread.
openemail threads reply 01THREADID… --text "On it, thanks."

# See who is about to be answered before it goes.
openemail threads reply 01THREADID… --body-file reply.txt --show-context

# With an attachment, and without keeping a Sent copy.
openemail threads reply 01THREADID… --text "Signed." --attach contract.pdf --no-save
```

Prefer this over `compose` whenever a reply is what you mean. There is no `--to`,
no `--subject` and no `--in-reply-to` on purpose: the answerable address (Reply-To
before From, and the *recipient* when the newest member is your own Sent copy),
the `Re: …` subject, and a trimmed `References` chain are all computed server-side.
Rebuilding those client-side is the classic mail-client bug — a broken chain is
invisible to the sender and only shows up as someone else's client failing to
group the conversation.

`--subject` overrides the derived subject, which **renames the thread** for the
recipient; pass it only when you mean that. A thread with nobody to answer (a
null-sender bounce, say) is refused with `no_reply_target` rather than sent into
the void. The result is the same per-recipient shape as `compose`.

## File a message without sending it

```sh
# A draft: flagged draft+seen and filed into Drafts.
openemail messages compose --from alice@example.com --to bob@example.com \
  --subject "Half written" --text "…" --draft

# An import into an arbitrary label, backdated.
openemail messages compose --from old@example.com --to alice@example.com \
  --subject "From the archive" --body-file old.txt \
  --label Archive --internaldate 1600000000
```

Routing, relay and the Sent copy are all bypassed — nothing leaves the platform.
Use `openemail compose` when the message is meant to go somewhere, and
`openemail messages append` when you already hold raw RFC 5322 bytes rather than
fields. An explicit `--label` wins over `--draft`'s default.

## Train the spam filter

```sh
openemail messages junk 01MSGID…       # this is spam
openemail messages not-junk 01MSGID…   # this was wrongly classified

# Several ids are ONE call: core resolves them in a single read and submits the
# samples under one background budget. Up to 200 at a time. An id that is not in
# the live tier is reported not_found on its own row and exits non-zero.
openemail messages junk 01A 01B 01C
```

The explicit `junk` and `not-junk` commands train without moving mail. To take
mail out of Junk and teach the filter, use `unjunk`:

```sh
openemail messages unjunk 01MSGID…     # recover its filing and schedule ham training
openemail messages unjunk 01A 01B 01C  # one call, up to 200
```

`unjunk` keeps any labels the message still carries besides Junk. If none
remain, it restores core's recorded filing from before the move to Junk,
falling back to INBOX if none survives. Removing the label by hand with
`messages label` does not restore that filing. Repeated IDs are handled once,
in first-occurrence order. A message that exists but is not in Junk answers
`not_junked`, which is deliberately not `not_found`: an expunged id belongs to
`messages restore`.

Taking a message out of Junk automatically schedules ham training after core's
configured undo window, unless it remains in Trash. Moving it back during that
window cancels the pending training. A separate `not-junk` call is not needed;
explicit learning requests training without waiting for that window. Recovery
can succeed even if the spam filter is unavailable.

The sample trains **this mailbox's** personal overlay, so one person's idea of
junk never becomes another's. The explicit training commands do not move, flag
or delete mail. They are accepted fire-and-forget (a success means submitted,
not learned), and core suppresses repeated training for the same message and
class. A deployment with no spam filter configured answers `learning_unavailable`.

## Read a message and download an attachment

```sh
# Metadata only (flags, labels, envelope):
openemail message get 01MSGID…

# The email-client view: decoded headers, the text/html body, and an
# attachment list (each with a `section` handle).
openemail message content 01MSGID…

# Pull one part by its section number (from the attachments list). Decoded by
# default; -o dir/ saves it under the server-suggested filename.
openemail message part 01MSGID… 2 -o ./downloads/
openemail message part 01MSGID… 2 --raw -o invoice.b64   # the stored encoded slice

# The whole raw RFC822 message:
openemail message raw 01MSGID… -o message.eml
```

`content` and `part` serve **live** messages (a trashed message is `404`, like
`raw`); over-large messages answer `413` with `raw` as the fallback. Add `--json`
to `content` for the structured object.

## Work in the console

```sh
# Full-screen console: sidebar of resources, tables, detail views, and forms.
# `n` creates, `e` edits, `d` deletes (always behind a y/esc confirm), `/`
# filters, `esc` backs out, `q` quits. `M` on a group route edits its members;
# `D` on the Mailboxes screen shows restorable tombstones, where `u` restores.
# Open a mailbox for a LIVE message list (fed by the events WebSocket): enter
# previews, `c` composes a message FROM that mailbox (same semantics as
# `openemail send` compose mode, with a Save-to-Sent toggle), `R` replies to the
# selected message's thread, `/` opens a search form, `t` toggles read,
# `!` toggles flagged, `l` edits labels (a move is one atomic patch), `s`/`S`
# report junk / not-junk, `d` moves to trash, `T` opens the trash view where
# `u` restores. In a preview, `i` opens a calendar invitation to RSVP.
openemail ui
```

A mailbox row on the Mailboxes screen drills into its sub-resources: `C`
credentials, `F` filter rules (and `s` from there for the Sieve scripts behind
them), `c` calendars, `b` addressbooks, `p` POP3 pickups, `P` preferences, `V`
the out-of-office auto-reply. With an account key the sidebar also carries the
account's own lists, the same two screens the web console has: **Do-Not-Send**
(addresses the account never mails; `a` adds, `u` allows again) and
**Senders** (blocked and allowed senders for inbound mail, one table with the
verdict on each row; `a` adds, `f` flips block ↔ allow, `d` removes). Every
other list (per-domain, per-mailbox, or more named lists) is `openemail lists`.
With a system key the sidebar carries **Suppressions** instead (the
platform-wide do-not-send list, `u` lifts an entry) and **DKIM** (key
generations, `n` stages a rotation, `A` activates a staged key).

Two screens deliberately state a verdict rather than just listing rows, because
the row set alone does not answer the question people open them for: Filters and
Sieve both say whether anything is *actually* filtering delivered mail (only one
script can be active across both surfaces), and Pickups flags sources core has
auto-disabled — a broken pickup is otherwise silent, mail just stops arriving.

Console mutations mirror the flag commands' semantics exactly — create-and-bind
for mailbox addresses, atomic destination replace for routes/patterns, webhook
secrets preserved when left empty on edit, compare-and-swap on a preferences
edit. The rare destructive operations (domain delete, purges, trash empty,
forcing a DKIM activation past the resolver check) stay CLI-only on purpose.
Needs an account or system key (a mailbox app-password can't browse the
directory).

## Tail live events

```sh
# JSON lines to stdout; a reminder + status on stderr. Ctrl-C to stop.
openemail watch

# One-shot (no auto-reconnect):
openemail watch --reconnect=false
```

Events are **signals only** (identifiers, never content). On each frame, re-sync
via the REST commands (`messages get`, `threads get`, …). The session auto-renews
across the 12h server TTL.

## Migrate mail in with IMAP APPEND

```sh
# Import a maildir, preserving each message's original date.
for f in ~/Maildir/cur/*; do
  ts=$(date -r "$f" +%s)
  openemail messages append --label Archive --internaldate "$ts" -f "$f"
done
```

APPEND bypasses the routing ladder and never dedups — two identical appends are
two messages. Pass `--filter` to run the mailbox's active Sieve script on the
imported message.

## Manage Sieve filters

```sh
openemail sieve capabilities                       # supported extensions + limits
openemail sieve check -f filter.sieve              # dry-run compile (exit 1 if invalid)
openemail sieve scripts put main -f filter.sieve   # 422 shows the line:col on error
openemail sieve activate main
openemail sieve active                             # which script is active
openemail sieve scripts get main -o backup.sieve
```

## Delete old mail on a schedule (retention)

Retention is OFF everywhere until somebody sets a window, and the first thing
to do is preview — the count and size core measured, not a guess.

```sh
# What would 30, 90 and 365 days each move to trash in this mailbox?
openemail mailboxes retention get -m jo@acme.example --days 30,90,365

# Keep 90 days. Older mail moves to trash on the mailbox's next wake, where it
# stays restorable for 14 days; the answer previews what goes first.
openemail mailboxes retention set 90 -m jo@acme.example

# Stop: the account default, if any, applies again.
openemail mailboxes retention clear -m jo@acme.example --yes

# An ACCOUNT default applies to every mailbox without a window of its own —
# existing mailboxes included — so preview it per mailbox before setting it.
openemail accounts retention get --days 365
openemail accounts retention set 365
```

A window below the platform floor (30 days unless the operator raised it) is
refused with `retention_too_short`; the floor is on `retention get`. To undo a
wrong window, clear or raise it FIRST, then restore from trash — a message
restored under the same window is due again at once. Writes take the account
key; an app password may read the window but never set one.

## Rotate a webhook route's URL (keep the secret)

```sh
# Omitting --webhook-secret preserves the existing signing secret (write-only).
openemail routes update hook@example.com --type webhook \
  --webhook-url https://new.example.com/hook

# Change or clear the secret explicitly:
openemail routes update hook@example.com --type webhook \
  --webhook-url https://new.example.com/hook --webhook-secret 's3cr3t'
openemail routes update hook@example.com --type webhook \
  --webhook-url https://new.example.com/hook --clear-webhook-secret
```

## One address for several recipients (a group without an archive)

```sh
# sales@ reaches Ann and Bob, and no copy is kept anywhere else. Safe to run
# again: when the group already exists, the update switches its archive off.
openemail routes create sales@example.com --type group --archive=false ||
  openemail routes update sales@example.com --archive=false
# Add the members only once the server reports the archive off.
openemail routes get sales@example.com --json | jq -e '.archive == false' >/dev/null &&
  openemail routes members add sales@example.com ann@example.com bob@partner.example

# sales@ already receives mail: convert it with its archive still on, add the
# members (and, if the mailbox it reaches today should keep receiving, an
# address that routes to that mailbox), and switch the archive off last.
openemail routes update sales@example.com --type group
openemail routes members add sales@example.com ann@example.com bob@partner.example
openemail routes update sales@example.com --archive=false
openemail routes get sales@example.com          # Archive  no
```

A route has one destination, so an address that reaches two or more mailboxes or
outside addresses is a group. Every group has a persona, an address-less mailbox
that can send as the group address, and by default the persona also keeps a copy of
every message the group admits: the group's archive. That suits a mailing list, not
a plain alias. With `--archive=false` the members still receive everything and the
persona can still send as the group, but no copy is stored. Switching it off later
stops new copies; what the persona already holds stays.

Until it has members, a group whose archive is off refuses mail with a permanent
550 (core#1146), so add the members right away. Add them only once `routes get`
reports `archive` as `false`: members added to a group that still archives start
receiving mail while the persona keeps a copy of each message. For an address that
already receives mail, the order is the other way round, members first and the
archive off last, so no message is refused in between.

Running `routes create` again for a group that exists does not change its settings,
so when the archive asked for differs from the group's, the command fails (exit 1)
and names the `routes update` that changes it. That is why the flow above falls back
to `routes update` instead of chaining the members onto the create with `&&`, which
would skip them on a retry. A server without the switch (before core#1146) ignores
`--archive` on any route: it creates the group with its archive on, and the command
fails and says so instead of reporting success. The `jq -e` check then keeps the
members out.

## Configure a POP3 pickup source

```sh
openemail pickups create --host pop.gmail.com --port 995 --username you@gmail.com \
  --tls tls --interval 15 --name "gmail import"     # password prompted (or --password)
openemail pickups list
openemail pickups run <id>                          # fetch now
openemail pickups update <id> --disabled            # pause it
```

The password is write-only — never returned, and omitted on update to keep the
current one.

## Filter incoming mail without writing Sieve

```sh
openemail rules add --name "Acme" --if 'from:contains:@acme.com' --then 'label:Work'
openemail rules add --name "Newsletters" --if 'listId:exists' --then 'label:Lists' --then 'flag:seen' --stop
openemail rules list          # order, on/off, and whether the rules are the ACTIVE filter
openemail rules script        # read the Sieve they compile to
```

Conditions are `[!]field:op[:value]` (`from to cc toOrCc subject listId header body
size`; ops `contains is matches regex exists`, `body:contains`, `size:over|under`);
the `!` prefix inverts one. Actions are `label:<name>`, `flag:seen|answered|flagged`,
`redirect[-copy]:<addr>`, or `discard`.

Rules and hand-written Sieve are **two interfaces over one active filter**: saving
rules deactivates an active hand-written script, and `openemail sieve activate <name>`
deactivates the rules. `rules list` always says which is actually filtering mail.
In the console, `F` on a mailbox opens the same list with `t` toggle, `J`/`K` reorder,
and `d` delete.

## Find a message

```sh
openemail search invoice                                     # full text
openemail search --from boss@acme.com --after 7d --total     # structured filters
openemail search invoice --snippet                           # highlighted excerpts
openemail search --unread --has-attachment --sort receivedAt:desc --limit 10
openemail search --from a@x.com --position 25                # next page (offset paging)
```

Any structured flag switches from the text search to the filter search, which pages
by `--position` instead of a cursor. Core allows at most one full-text condition, so
a bare query and `--subject`/`--body` are mutually exclusive. Dates take RFC3339,
`YYYY-MM-DD`, or a relative `7d`/`24h`; sizes take a `k`/`m`/`g` suffix.

## Turn on semantic (meaning-based) search

```sh
# 1. the PLAN GATE, system key — lets this account's mailboxes opt in at all
openemail accounts update <accountId> --semantic true

# 2. the mailbox opts itself in — embeds new mail, backfills a recent window
openemail mailboxes update <mailboxId> --semantic true

# 3. reach further back than the default window
openemail mailboxes update <mailboxId> --semantic-floor all      # or 2025-01-01, 18m, 400d

# check either half
openemail accounts get <accountId>      # "Semantic search"
openemail mailboxes get <mailboxId>     # shown only when on, with how far back it reaches
```

Two gates, and searching before both are set answers `semantic_not_enabled` — one
code for both causes, so check the account first: a mailbox cannot opt in without
the plan gate. The gate is system-only because embedding spends a shared model
budget and keeps a derived copy of every message in a third store.

The floor takes `all`, a date, a relative age (`18m`, `400d`, `2y`) or unix
seconds. Lowering it on a mailbox that is already opted in is the "index my older
mail" verb; the backfill's default window is the later of 12 months and the 20,000
most recent messages.

`--semantic false` on a mailbox **deletes that mailbox's embeddings** — that is the
opt-out guarantee, not a side effect. Clearing the account gate while any mailbox
is still opted in is refused: opt them out first.

## Search by meaning

```sh
openemail search "the invoice from the Berlin supplier" --mode hybrid
openemail search "someone complaining the onboarding was confusing" --mode semantic
openemail search "what legal said about the lease" --mode hybrid --label Archive --snippet
```

`hybrid` fuses the word ranking into the meaning ranking, which is what keeps exact
identifiers (invoice numbers, surnames) findable — it is the one to reach for.
`semantic` asks for the vector ranking alone, which is mostly useful for comparing
the two.

This route filters by `--label`, `--before` and `--after` only. The structured flags
(`--from`, `--unread`, `--sort`, …) are refused rather than ignored, because
silently dropping them would answer a different question than the one asked. It also
answers the 100 most relevant candidates by construction, so `--all` is refused too:
there is no every-page to fetch.

While the backfill is still running the CLI says so above the results — they are the
best matches among the messages embedded *so far*, not the mailbox.

## List by the date the sender wrote, not by arrival

```sh
openemail messages list --sort-by date              # the Date header
openemail messages list --sort-by date --order asc  # oldest first
openemail threads list --sort-by date               # conversations, same key
openemail messages list --trash --sort-by date      # the trash tier too
```

A message carries two dates and they do not have to agree: `receivedAt` (when it
reached the mailbox) and the `Date:` header (when the sender says they wrote it).
They diverge for a delayed relay, a sender with a wrong clock, a POP3 backfill,
and imported mail — and that is when a listing looks out of order.

`--sort-by arrival` is the default and lists in the order mail landed here.
`--sort-by date` is what a mail client's Date column implies, and is how to make
a listing agree with what Thunderbird or the webmail shows. A message with no
parseable `Date:` header sorts by its arrival rather than sinking to the end.
The **DATE column follows the flag**, so the dates you see always explain the
order you see.

Cursors follow the key, so hold `--sort-by` constant while paging: a cursor from
the other key is refused (`invalid_cursor`) rather than quietly returning a
differently-windowed page. `--all` holds it for you.

## Send with attachments

```sh
openemail compose --from me@example.com --to you@example.com \
  --subject "Q3 report" --text "See attached." --attach report.pdf --attach data.csv
```

`compose` sends a structured message: each `--attach` is staged with an upload first
(bytes never ride inside the JSON), the server assembles the MIME, and you get one
result per recipient — so a partial failure names the address that failed and exits
non-zero. `--to/--cc/--bcc` repeat and also accept `"Name <addr>"` and comma lists.
Use `openemail send --file` instead when you already hold raw RFC 5322 bytes.

## Keep a team calendar

```sh
openemail calendars create work --display-name "Work" --color '#0A84FF'
openemail calendars objects put work standup.ics --file standup.ics
openemail calendars events list work --start 2026-08-01 --end 2026-09-01 --expand

# Share it read-write with a teammate (grant + visibility are BOTH required),
# and hand read-only access to everyone else as an unauthenticated feed URL.
openemail calendars update work --visibility shared
openemail calendars shares set work teammate@example.com --permission read-write
openemail calendars tokens create work --label "team feed" --expires-in 90d

# The teammate reads it by ULID (find it via `openemail pim shared`):
openemail pim shared
openemail calendars objects list <collectionId> --owner <ownerMailboxId>
```

An organizer's `objects put`/`delete` fans out iTIP invitations (REQUEST/CANCEL)
to the attendees the event names; `calendars respond <cal> <href> accepted`
records your RSVP and tells the organizer — a local organizer's copy is patched
in place, a remote one is mailed a `METHOD:REPLY`.

## Track to-dos

```sh
openemail calendars tasks add tasks "Buy milk" --due 2026-08-10
openemail calendars tasks list tasks --open
openemail calendars tasks done tasks <href>
openemail calendars tasks set tasks <href> --due 2026-08-14 --priority 1
```

A to-do is a `VTODO` stored in a calendar — same collection, same href, same
ETag, same sharing and feed tokens as an event — so there is no separate `tasks`
tree, and `calendars objects list <cal> --component task` reaches the same rows.
What `tasks` adds is honesty about the differences: core keeps a to-do's **DUE**
in the field an event uses for its end, most to-dos have no start at all, and
`STATUS` is the only thing that says whether one is finished. So the task table
shows `DUE` and `STATUS`, and the mixed listing labels the shared column
`END/DUE`.

`done` writes three properties, not one — `STATUS:COMPLETED`,
`PERCENT-COMPLETE:100` and the `COMPLETED` timestamp — which is why setting
`STATUS` by hand leaves other clients showing the task as partly done.
`--reopen` is the exact inverse. `set` is a read-modify-write of the JSCalendar
Task under `If-Match`, so recurrence, alarms and every property core preserved
through its escape hatches survive an edit untouched.

A bare `YYYY-MM-DD` due is a whole-day deadline; pass an RFC3339 timestamp for a
particular moment. `--open` filters client-side, so pair it with `--all` on a
calendar bigger than one page.

Core schedules to-dos as well as events (RFC 5546 §3.4), so an assigned task
arrives as mail and is answered exactly like an invitation — see below.
Completing a task somebody assigned you updates your own copy only: the iTIP
fan-out belongs to the organizer, so tell them with `calendars respond`. In the
console (`openemail ui`), `t` on a calendar row toggles a to-do done or reopens
it.

## Answer an invitation that arrived by email

```sh
openemail calendars invitations show <messageId>     # the event, and can you answer it?
openemail calendars invitations respond accepted --message <messageId>
```

Name the message and the server does the rest: it locates the scheduling part,
parses it, files an attendee copy into your default calendar if the event is not
stored yet, records the reply, and tells the organizer — patching their copy when
they are local, mailing a `METHOD:REPLY` when they are not. Re-answering later is
the same command; it updates the existing copy instead of filing a second one.

`show` is worth running first because it answers a question you cannot work out
locally: **can answer** is the respond endpoint's own verdict. You cannot answer
your own invitation (an organizer edits their copy instead), nor a message that is
itself someone else's reply or a cancellation — and being the organizer is decided
on any routing tier, so an invitation that reached you through an alias still
counts as yours.

`--section` pins a particular part when a message carries more than one; omitted,
the server picks the message's own scheduling part.

For an `.ics` that is not in a mailbox at all — a file someone handed you — the
inline form still applies, and reads stdin when `--file` is omitted:

```sh
openemail calendars invitations respond accepted --file invite.ics
```

Prefer the `--message` form otherwise. The bytes are already on the server, so
piping the part in only makes the client fetch them, decode the charset, and post
them straight back. For an event already in a calendar, `openemail calendars
respond <calendar> <href> <partstat>` addresses it directly.

## Set an out-of-office auto-reply

```sh
openemail vacation show
openemail vacation on --subject "Away until the 15th" --text "Back on the 15th." \
  --from 2026-08-01 --to 2026-08-15
openemail vacation set --text "Back on the 20th, not the 15th."   # fix the wording
openemail vacation off
```

Core sends one reply per correspondent **per absence**, so a mailing list or a
persistent sender is not answered over and over.

The distinction between `on` and `set` is the part worth knowing, because getting
it wrong is embarrassing rather than merely wrong: turning the reply **on** starts
a new absence, which makes everyone eligible for a reply again — including people
who already heard from you during the last one. Editing while you are already away
deliberately re-notifies nobody. So fix a typo with `set`; never with `off` then
`on`.

## Forward mail to another address

```sh
openemail forwarding add me@elsewhere.example          # mails that address a code
openemail forwarding verify me@elsewhere.example ABCD1234
openemail forwarding all me@elsewhere.example          # forward everything to it
openemail forwarding show
```

The middle step is not a formality. Adding a destination forwards **nothing** —
core mails the address an eight-character code, good for 24 hours, and mail moves
only once that code comes back. The person who receives the forwarded mail is the
one who consents to receiving it, which is why the proof is theirs to give and not
yours to assert.

`add` is also the resend verb: run it again for an address that already exists and
a fresh code goes out, whether the last one expired or the recipient stopped the
forwarding from their end (they can, using the disable link core puts in every
forwarded message — such a destination reads as `stopped by recipient` here).

The destination has to be **one person's address**. An address we host that reaches
several — a group, an alias, a webhook, a route that forwards on again — is refused
as `destination_fans_out`: nobody there can answer the code on the others' behalf,
and the disable link in every forwarded message would stop this mailbox's forwarding
for whoever clicked it first. The same check runs again at `forwarding all`, because
a destination that proved a code as a single mailbox can be retargeted at a group
afterwards.

There is also a limit on how many confirmation mails a mailbox may send in a day.
Past it, `add` answers 429 — the same answer as re-running it too soon for one
address, deliberately, so the verb cannot be used to find out whether someone else
recently solicited an address. Either way the fix is to wait, not to try another
address.

To stop for a while, `pause`; the destination stays verified, so `resume` costs no
second ceremony. `off` gives up the setting but keeps the destination proven.
Every command takes the address itself or the destination id.

## Send a draft you filed earlier

```sh
openemail messages compose --to you@example.com --subject "Proposal" --text-file draft.txt
openemail messages submit <messageId>
```

`compose` files a message without sending it; `submit` sends it **byte-for-byte as
stored** — core derives the envelope from the message's own headers, strips `Bcc`
from the wire copy, and turns the draft row itself into the Sent copy. Nothing is
rebuilt, so what arrives is exactly what you reviewed.

Both steps take an idempotency key by default, so a re-run after a partial failure
converges instead of mailing the recipients who already succeeded a second time. A
submission core is still retrying reports itself as such and exits **zero** — do not
re-run it; that is the one thing that could send the message twice.

Dates are optional and bound the absence (`--from ''` clears one). They are given
as `YYYY-MM-DD`, an RFC3339 instant, or unix seconds, and are normalized to UTC.
Relative forms like `7d` are refused here — they mean "ago" elsewhere in the CLI,
which would silently backdate the start of an absence.

Writes are compare-and-swap on the document's state, so a change made from another
device since you read it is refused (`--force` overrides, `--if-match <state>`
pins an explicit one). An unmentioned field keeps its value; a flag given empty
clears it.

## Edit calendar and contact objects as JSON

```sh
openemail calendars objects get work standup.ics --jscalendar -o event.json
# edit event.json …
openemail calendars objects put work standup.ics --jscalendar --file event.json
```

`--jscalendar` (calendars) and `--jscontact` (address books) read and write
JSCalendar (RFC 8984) / JSContact (RFC 9553) instead of raw iCalendar/vCard, so a
program never has to parse wire text. Core converts on the way in, which means
ETags, `--if-match`, and invitation fan-out behave identically. The CLI warns when
an object converts to JSON but could never be converted back, rather than letting
you edit something unsavable.

The global `--json` on `get` answers the whole envelope (`href`, `etag`,
`writable`, `data`); the document is its `.data`. `put` refuses the envelope
itself: core would read it as an object with none of its fields.

## Store client preferences

```sh
openemail prefs get                          # the document plus its version
openemail prefs set theme=dark density=3     # edit single keys (CAS-guarded)
openemail prefs set zip='"01234"'            # quotes force a string, not a number
openemail prefs get --raw > prefs.json       # back it up
openemail prefs put --file prefs.json        # restore (version from the file guards it)
```

The blob is opaque to core — clients own its schema — and belongs to the **identity**,
so it follows a user across mail, calendars, and devices. Every write is a
compare-and-swap on `version`: a stale write is refused (412) instead of silently
clobbering another device. `--force` overrides that deliberately.

## Migrate contacts in

```sh
openemail addressbooks import default --file contacts.vcf   # idempotent (hrefs derive from UIDs)
openemail addressbooks contacts list default
openemail addressbooks objects get default --uid <uid> -o one.vcf
```

## A calendar-only identity (no email at all)

```sh
openemail mailboxes create --without-address                # no email address
openemail credentials create <id> --kind password --username roomcal --password …
openemail identities get <id>                               # pim facet bound, mail facet absent
```

The @-free username skips the address-ownership check — such a login works for
DAV/JMAP clients but can never send or receive mail. `openemail whoami` and
`openemail admin verify-login` both report the identity id and its facets.

## Empty the trash / purge

```sh
openemail messages list --trash                     # what's in the trash
openemail messages restore <id>                     # undo one soft-delete
openemail messages restore <id> <id> <id>           # undo a bulk delete, atomically
openemail messages unjunk <id>                      # the Junk counterpart (see "Train the spam filter")
openemail messages trash empty                       # purge all (typed confirm)
openemail messages delete <id> --purge               # hard-delete one (typed confirm)
```

Several ids are **one call** against the mailbox, and that is the point: undoing a
bulk delete lands in a single commit rather than as an arbitrary partial subset if
something fails halfway. Up to 200 at a time. Each message comes back under the
labels it had before it was expunged (or INBOX if none survive), with fresh UIDs
as IMAP requires.

An id that is missing, already live, or already purged is reported `not_found` on
its own row without stopping the others, and the command exits non-zero so a
script notices without parsing the table.

## Receive events on your laptop

The event webhook POSTs signed, fact-only batches — ids, states, an actor and
a sequence, never content — to one URL per mailbox or per domain. To see them
locally, put a tunnel in front of a local receiver and point the hook at it:

```sh
# any tunnel that gives you a public HTTPS host works; e.g. cloudflared
cloudflared tunnel --url http://localhost:8787 &
openemail domains webhook set acme.example --url https://<tunnel-host>/events --secret "$(openssl rand -hex 32)"
openemail domains webhook test acme.example     # queues one webhook.test batch
openemail domains webhook get acme.example      # last delivered / last failure
```

The secret is stored write-only — keep your copy. `set` again with `--url`
alone keeps it; `--secret` rotates it (the next attempt signs with the new
one); `--clear-secret` removes it. A hook failing for 24h is auto-disabled
and any `set` re-enables it.

## Verify a batch

Two steps, in this order, and the order is the whole point: verify the HMAC
over the RAW body bytes first, THEN parse and check `sentAt` against your
tolerance. The mistake every framework invites is hashing a re-serialised
object — key order, whitespace and number formatting all change the bytes.
Read the raw buffer.

```js
// Node (express with a raw body)
import { createHmac, timingSafeEqual } from "node:crypto";
app.post("/events", express.raw({ type: "application/json" }), (req, res) => {
  const expected = "sha256=" + createHmac("sha256", SECRET).update(req.body).digest("hex");
  const got = req.get("X-OpenEmail-Signature") ?? "";
  if (got.length !== expected.length || !timingSafeEqual(Buffer.from(got), Buffer.from(expected))) return res.sendStatus(401);
  const batch = JSON.parse(req.body);
  if (Math.abs(Date.now() - batch.sentAt) > 5 * 60_000) return res.sendStatus(401);
  // dedupe on batch.id, order by batch.sequence, reconcile on events.gap
  res.sendStatus(200);
});
```

```go
// Go
raw, _ := io.ReadAll(r.Body)
mac := hmac.New(sha256.New, secret); mac.Write(raw)
want := "sha256=" + hex.EncodeToString(mac.Sum(nil))
if !hmac.Equal([]byte(r.Header.Get("X-OpenEmail-Signature")), []byte(want)) { w.WriteHeader(401); return }
var batch struct{ ID string; SentAt int64 `json:"sentAt"` }
_ = json.Unmarshal(raw, &batch)
```

```python
# Python
raw = request.get_data()                       # bytes, before any parse
want = "sha256=" + hmac.new(SECRET, raw, hashlib.sha256).hexdigest()
if not hmac.compare_digest(request.headers.get("X-OpenEmail-Signature", ""), want): abort(401)
batch = json.loads(raw)
```

Answer 2xx as soon as the batch is durably yours — a 30s handler is a failed
attempt, and every non-2xx (3xx included) retries for ~3 days.

## Start from a baseline, resync after a gap

A domain `set` arms every mailbox on the domain in the background — the
response is not a promise about mutations already in flight. Take a baseline
right after it returns, and reconcile from that state whenever a batch's
`sequence` has a hole or carries an `events.gap`:

```sh
openemail domains webhook set acme.example --url https://…
# The changes feed is REST (`GET /mailboxes/:id/messages/changes`) with no
# dedicated command yet; `openemail api` calls it with your profile's key.
# Record a baseline state token for each mailbox:
for id in $(openemail mailboxes list --json | jq -r '.mailboxes[].id'); do
  openemail api GET "/mailboxes/$id/messages/changes" | jq -r '.state'   # keep per mailbox
done
# later, on a gap: openemail api GET "/mailboxes/$id/messages/changes" --query since="$saved_state"
```

## Scripting with a system key (operator)

```sh
export OPENEMAIL_API_KEY=oek_system_…
openemail admin verify-login alice@example.com --password …   # check IMAP/SMTP creds
openemail admin reindex <mailboxId>                            # rebuild the FTS index
openemail --json api GET /accounts | jq '.accounts[].id'      # any route + jq
```

## "Why is mail to this address not going out?" (operator)

```sh
openemail admin suppressions get bounced@example.com   # 404 here means clear to send
openemail admin suppressions list --all                 # the whole do-not-send list
openemail admin suppressions lift bounced@example.com   # once the cause is fixed
```

The suppression list is **deployment-global**: an address on it is refused for
every account, because the evidence is a receiver's own hard bounce or spam
complaint rather than a per-tenant setting. Rows are normally written by the
feedback-loop consumer and the relay's own in-session bounce writer; `add` is
the operator's stand-in for a complaint the consumer could not prove. `get` on
a clear address is a normal "not suppressed" answer, not a failure.

Lift with care. A hard bounce that is still a hard bounce simply re-suppresses on
the next attempt, and a lifted complaint means mailing someone who asked you to
stop — the exact thing that damages a sending reputation. The prompt shows the
recorded reason and diagnostic first; `--yes` skips it.

Tenants have their own, separate answer to the same question. An **account's
own do-not-send list** (`openemail suppressions …`, no system key needed) holds
addresses that account decided never to mail, and its `remove` also lifts a
platform **hard-bounce** block on the address — the self-healing case an
account key is allowed. A platform **complaint** row stays operator-only:

```sh
openemail suppressions add them@example.net --note "unsubscribed"
openemail suppressions check them@example.net
openemail suppressions remove them@example.net
```

## Stop a tenant that is spamming (operator)

```sh
openemail accounts send-usage 01JARQ00000000000000000001                 # how much have they spent today?
openemail accounts traffic 01JARQ00000000000000000001                    # is the volume real, and where?
openemail domains events example.com --outcome relayed                   # which mailbox is sending it
openemail admin hold account 01JARQ00000000000000000001 --pause          # hold everything while you look
openemail admin hold account 01JARQ00000000000000000001 --stop           # or stop it outright
openemail admin release account 01JARQ00000000000000000001               # once it is sorted out
```

**Reach for `--pause` first.** It refuses submissions temporarily (429 → a 451
over SMTP, so the sender's own MTA holds the mail) and DEFERS the queued backlog
instead of bouncing it, so nothing is destroyed while you investigate. `--stop`
is the abuse stop: permanent (403 → 550) and the backlog is bounced. A hold can
be escalated to a stop (run `admin hold` again with `--stop`); bounced mail
cannot be recalled.

Start at the ACCOUNT scope, because it is the only view that can see this shape.
Per-mailbox and per-domain surfaces are keyed one at a time, so a tenant
spreading volume across fifty mailboxes looks healthy fifty times over while the
account total is fifty times what anyone intended. `send-usage` is the cheaper
of the two and answers "how much of their allowance is gone"; `traffic` shows
where it went.

If the answer is "they are legitimately busy", the fix is a bigger number rather
than a freeze:

```sh
openemail accounts update 01JARQ00000000000000000001 --send-msgs-per-day 20000
openemail accounts update 01JARQ00000000000000000001 --send-rcpts-per-day unlimited
```

Note `unlimited` and `default` are different words on purpose: `default` drops
the override and inherits the platform number, which may well be tighter than
what you just removed.

The hourly (burst) caps, the inbound receive allowance and the per-domain
forward cap take the same words (`--send-msgs-per-hour`, `--recv-msgs-per-day`,
`--recv-bytes-per-day 100G`, `--forward-msgs-per-day`). A tenant that mints
mailboxes in bulk and wants every one of them above the platform's per-mailbox
numbers sets the account's DEFAULTS for them, instead of an override on each
mailbox after the fact:

```sh
openemail accounts update 01JARQ00000000000000000001 \
  --mailbox-send-msgs-per-day 2000 --mailbox-send-msgs-per-hour 300 \
  --mailbox-send-rcpts-per-day 8000 --mailbox-send-rcpts-per-hour 1200
```

A mailbox's own override still wins over the account default, and core records
every number such a PATCH writes as the account's agreed limit, which a later
vet or billing change lays back over its preset rather than losing.

The same goes for a tenant provisioning in bulk who hits `429
mailbox_creates_per_day`. That is the create VELOCITY bound (per rolling 24h),
not the `--max-mailboxes` ceiling, and it drains on its own; raise it for that
one account rather than the platform-wide var:

```sh
openemail accounts update 01JARQ00000000000000000001 --mailbox-creates-per-day 500
openemail accounts update 01JARQ00000000000000000001 --address-creates-per-day 2000 --domain-creates-per-day 50
```

Vetting the account to the trusted preset stamps all three as well, so an
override here lasts until the next preset is applied.

Two independent choices: **scope** (how much) and **mode** (how permanent).

Scope is scope, not strength — all three cover the same ground at different
widths, and all three reach the queued backlog:

| scope | stop | hold |
|---|---|---|
| one mailbox | `admin hold mailbox <id> --stop` | `admin hold mailbox <id> --pause` |
| the whole tenant | `admin hold account <id> --stop` | `admin hold account <id> --pause` |
| one domain | `admin hold domain <d> --stop` | `admin hold domain <d> --pause` |

One verb, three scopes, because the API is one field (`sendHold: null | "paused" |
"disabled"`) at every scope. `admin release <scope> <id>` lifts either. A domain has
one more "no" that is nobody's enforcement: `sendVerified: false`, the state before
its bounce + DKIM records were proven — the tenant fixes that with DNS, and `domains
get` says which of the three it is.

Reach for the ACCOUNT scope when you do not yet know how many mailboxes are
involved: it covers mailboxes the tenant creates *after* you act, which a loop
over the mailboxes they hold right now does not. It is one call, so nothing races
the tenant's own creates.

Mode is the question "should this mail survive?":

- **`--pause`** — non-payment, or a suspicion you expect to clear. Submissions
  answer 429 and the sending MTA queues; the relay defers its backlog. Nothing
  is destroyed. One caveat: a hold outliving the relay's ~3.2-day retry window
  dead-letters that backlog — it is preserved and redrivable, but no longer
  automatic, so resolve long holds before then.
- **`--stop`** — abuse. Submissions answer 403 and the client gives up; the
  backlog is bounced. This is what you want for a spammer, whose client should
  stop retrying against you.

Both are **send-only**. A stopped or held account keeps receiving mail and every
mailbox stays readable — which is what makes either safe to use before you have
finished the investigation. Neither expires on its own; `admin release` when you
are done, and the very next submission goes through (there is no cache to wait
out).

Revoking credentials is the *narrower* tool, not the faster one: it stops the
credential, so nothing new can be submitted with it, but it cannot reach mail
that is already queued. Use it when one app password leaked; freeze or pause
when the tenant is the problem.

## Check what is signing outbound mail (operator)

```sh
openemail admin dkim status                        # generations, active selector, alarm
openemail admin dkim status --domain example.com   # paste-ready customer CNAME rows
openemail admin dkim rotate                        # stage the next key
openemail admin dkim activate                      # flip early, once DNS resolves
```

One shared key signs all outbound mail, with `d=` set to each sender's own domain
so DMARC still aligns; customers publish two CNAMEs once and never touch DNS
again, because rotation happens on our side by alternating selectors. The cycle
is automatic (generate + publish every 30 days, 7-day soak, then flip) — these
commands observe it, and `rotate`/`activate` only make it happen sooner.

`rotate` does not change what is signing today: the current key keeps signing
through the soak. On a deployment with no keys at all it bootstraps the first
one, active immediately. A `rotate` that races the scheduler answers `409
rotation_in_progress`, which is the scheduler having got there first rather than
an error to work around.

`activate` is refused with `dkim_dns_not_ready` while the staged TXT is not
resolver-visible. `--force` skips that check and signs with a key receivers may
not be able to fetch — every message sent before the record propagates fails DKIM
and DMARC with it. Use it only when you know the DoH view is stale rather than
the record missing.

Unset config (`DKIM_ZONE_ID` / `DKIM_DNS_ROOT` / `CF_DNS_API_TOKEN` / `DKIM_KEK`)
leaves the whole feature inert: `status` says so plainly, and mail relays
unsigned rather than deferring.
