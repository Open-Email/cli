package coreapi

// Wire types mirror openemail-core's JSON responses exactly (camelCase; epoch
// SECONDS for timestamps; byte/count fields int64; nullable fields are pointers
// so null is distinguishable from zero).

// APIKey is one row of GET /api-keys (tokens are never returned by list).
type APIKey struct {
	ID          string  `json:"id"`
	Name        string  `json:"name"`
	Role        string  `json:"role"`
	AccountID   *string `json:"accountId"`
	AccountName *string `json:"accountName"` // owning account's name; null for system keys
	CreatedAt   int64   `json:"createdAt"`
	LastUsedAt  *int64  `json:"lastUsedAt"`
	RevokedAt   *int64  `json:"revokedAt"`
	// Managed marks an infrastructure-held key (e.g. the console's session
	// key). Account-scoped listings exclude them, so account callers only ever
	// see false.
	Managed bool `json:"managed"`
	// RequireActing (core migration 0046): a system key that must name an
	// acting mailbox on every call.
	RequireActing bool `json:"requireActing"`
	// RequireActingCredential (core migration 0081): a system key whose acting
	// calls must ALSO declare `X-Acting-Credential`, the mailbox credential the
	// call acts under, or are refused `403 acting_credential_required` — so a
	// credential's scope and recipient list survive being relayed under it.
	RequireActingCredential bool `json:"requireActingCredential"`
	// Kind (core migration 0051) is what the key IS — "cli" for one the browser
	// login minted, null otherwise. Display metadata: the minting caller sets
	// it, so nothing may authorize on it.
	Kind *string `json:"kind"`
	// Rights (core migration 0175) are the rights the key was minted with, in
	// core's order (routing, sharing, credentials, filters, templates); nil for
	// a key minted without rights, which holds every right. A key with rights
	// is a delegate: it changes only what they name, and core refuses it the
	// rest (403 credential_rights).
	Rights []string `json:"rights"`
	// Domains is the key's DOMAIN SCOPE (core migration 0078), sorted — ABSENT
	// for an unscoped key, which is every key minted before 0078 and every key
	// minted without one. Nil therefore means "the whole account", and that
	// asymmetry is deliberate: absent is not empty. An EMPTY list is a stored
	// scope core could not read (a hand-edited row, a build skew): such a key
	// refuses to authenticate, and the listing says so with `[]` rather than
	// omitting the field, which would show a dead key as reaching everything.
	// Core never MINTS an empty scope. ScopeLabel renders the three cases.
	Domains []string `json:"domains"`
	// IdleTTLS is the configured seconds of disuse before the key stops
	// working; null for a key that never lapses, which is every key minted
	// before core 0051 and every key created outside the browser login.
	IdleTTLS *int64 `json:"idleTtlS"`
	// IdleExpiresAt is when that lapse falls, derived from IdleTTLS and the last
	// use (or creation, for a key never presented). Null when it never lapses.
	IdleExpiresAt *int64 `json:"idleExpiresAt"`
}

// CreatedAPIKey is POST /api-keys — the only place the plaintext token appears.
type CreatedAPIKey struct {
	ID        string  `json:"id"`
	Name      string  `json:"name"`
	Role      string  `json:"role"`
	AccountID *string `json:"accountId"`
	Token     string  `json:"token"`
	Managed   bool    `json:"managed"`
	// Echoed back from the mint (core migration 0051) so a caller knows what it
	// got without re-reading the key: see APIKey.Kind and APIKey.IdleTTLS.
	Kind     *string `json:"kind"`
	IdleTTLS *int64  `json:"idleTtlS"`
	// The rights core recorded for the new key (core migration 0175),
	// normalized: nil when it was minted without rights, holding every right;
	// an empty list is a key with no right at all.
	Rights []string `json:"rights"`
	// The domain scope core actually RECORDED (core migration 0078), sorted and
	// normalized. This is the echo `CreateAPIKey` documents: nil after asking
	// for a scope means the key was minted UNSCOPED and must not be used.
	Domains []string `json:"domains"`
	// When the key would lapse if never used. Computed by core from the TTL it
	// just recorded, so a caller shows the date without doing the arithmetic
	// against a clock that is not the one enforcing the lapse.
	IdleExpiresAt *int64 `json:"idleExpiresAt"`
}

// Account is an accounts row.
type Account struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// BillingTier is what the billing tool sold the account ("free" | "pro"),
	// system-written. Not a limit: the numbers follow the vetted plan.
	BillingTier string `json:"billingTier"`
	// MaxMailboxes is how many mailboxes the account may HOLD. NIL = the
	// platform default (MAX_MAILBOXES_DEFAULT), never unlimited: core has no
	// unlimited value for this one (the column is positive-or-null).
	MaxMailboxes *int64 `json:"maxMailboxes"`
	// MaxDomains is how many domains the account may HOLD, aliases included.
	// NIL and 0 both mean no limit: unlike MaxMailboxes, a nil follows no
	// platform default. Past it, an add with the account's own key answers 403
	// domain_limit_reached; a domain the account already holds is never refused.
	MaxDomains *int64 `json:"maxDomains"`
	// VerificationToken is the value this account publishes in
	// `_openemail.<domain>` TXT to claim a domain. Per-account and stable, so it
	// is knowable before the first domain exists. Public by construction (it
	// lives in DNS) — a claim capability, never an authentication credential.
	VerificationToken *string `json:"verificationToken"`
	// SendHold is the TENANT-SCALE send enforcement over every mailbox on every
	// domain this account owns, at submission and in the already-queued relay
	// backlog: nil = none, "paused" = the reversible hold (429 sending_paused —
	// SMTP submission gets a 451, the sending MTA queues, the backlog is
	// DEFERRED; for non-payment or an investigation), "disabled" = the
	// permanent stop (403 — 550, the backlog bounced; the abuse response). One
	// field, so there is no precedence to know. Egress only — a held account
	// still receives its mail. System-writable only.
	SendHold *string `json:"sendHold"`
	// BillingHold is the billing tool's own hold, set with PUT
	// /accounts/:accountId/billing-hold: "card_required" while the account must
	// add a card and has none, nil = none. It holds sending exactly as SendHold
	// "paused" does (429 sending_paused, the backlog deferred, forward copies
	// not sent, receiving untouched), and it is lifted on its own: neither hold
	// lifts the other, so an account can carry both.
	BillingHold *string `json:"billingHold"`
	// VerifiedRecipientsOnly is true while the account may send only to its
	// verified recipients (GET /accounts/:accountId/verified-recipients):
	// addresses on its own domains, and outside addresses whose owners
	// confirmed them. Any other outside recipient is refused 403
	// recipient_not_verified, that recipient alone. Stamped by the vetting
	// label (`untrusted` on, `trusted` off; system-written through POST
	// /accounts/:accountId/plan), and false for an account never vetted.
	VerifiedRecipientsOnly bool `json:"verifiedRecipientsOnly"`
	// Account-tier daily caps. NIL = the platform default is in force; 0 =
	// explicitly unlimited. Pointers because those are DIFFERENT states and
	// collapsing them inverts the meaning in the direction that removes a bound.
	SendMsgsPerDay  *int64 `json:"sendMsgsPerDay"`
	SendRcptsPerDay *int64 `json:"sendRcptsPerDay"`
	// The BURST window (core migration 0047): the same two axes over one hour,
	// same nil/0 spelling.
	SendMsgsPerHour  *int64 `json:"sendMsgsPerHour"`
	SendRcptsPerHour *int64 `json:"sendRcptsPerHour"`
	// SendRcptsPerMessage is how many recipients one message may name. NIL =
	// no number of the plan's, only the request's own bound of 100; 0 =
	// unlimited. Past it a send answers 403 too_many_recipients with reason
	// "rcpts_per_message".
	SendRcptsPerMessage *int64 `json:"sendRcptsPerMessage"`
	// The inbound RECEIVE allowance (core migration 0048) — a platform
	// backstop, not a plan axis: over it inbound is DEFERRED, never bounced.
	RecvMsgsPerDay  *int64 `json:"recvMsgsPerDay"`
	RecvBytesPerDay *int64 `json:"recvBytesPerDay"`
	// RecvMsgsPerHour is the hourly inbound allowance across the account,
	// counted over the preceding 60 minutes. NIL = no hourly limit (it has no
	// platform default); 0 = unlimited. Over it inbound is deferred, never
	// bounced.
	RecvMsgsPerHour *int64 `json:"recvMsgsPerHour"`
	// The account's DEFAULTS for its mailboxes' send caps (core migration
	// 0154): a mailbox's own override, then these, then the platform number.
	// Same nil/0 spelling.
	MailboxSendMsgsPerDay   *int64 `json:"mailboxSendMsgsPerDay"`
	MailboxSendRcptsPerDay  *int64 `json:"mailboxSendRcptsPerDay"`
	MailboxSendMsgsPerHour  *int64 `json:"mailboxSendMsgsPerHour"`
	MailboxSendRcptsPerHour *int64 `json:"mailboxSendRcptsPerHour"`
	// The per-day CREATE bounds — churn limits, not ceilings: MaxMailboxes is
	// the ceiling, and these bound how fast the account may walk toward it.
	// Same nil/0 spelling as the send axes.
	MailboxCreatesPerDay *int64 `json:"mailboxCreatesPerDay"`
	AddressCreatesPerDay *int64 `json:"addressCreatesPerDay"`
	DomainCreatesPerDay  *int64 `json:"domainCreatesPerDay"`
	// ForwardMsgsPerDay is inbound-driven EGRESS: mail leaving because a route
	// was configured, with no local sender to charge. NIL = the platform
	// default, 0 = unlimited. Its ledger is per ACCOUNT, one that every domain
	// of the account spends, and it never spends the send allowance.
	ForwardMsgsPerDay *int64 `json:"forwardMsgsPerDay"`
	// ForwardMsgsPerHour is the same egress per rolling hour, over the same
	// account ledger. NIL = no hourly limit (it has no platform default); 0 =
	// unlimited. It binds only while the platform's daily forwarding limit is
	// switched on.
	ForwardMsgsPerHour *int64 `json:"forwardMsgsPerHour"`
	// MailboxForwardMsgsPerDay and MailboxForwardMsgsPerHour are the default
	// for each of the account's mailboxes: how many messages a mailbox may
	// forward itself (its forward-everything), over the mailbox's own ledger and
	// on top of the account's. NIL = no per-mailbox limit (no platform
	// default); 0 = unlimited. They bind only while the platform's daily
	// forwarding limit is switched on.
	MailboxForwardMsgsPerDay  *int64 `json:"mailboxForwardMsgsPerDay"`
	MailboxForwardMsgsPerHour *int64 `json:"mailboxForwardMsgsPerHour"`
	// RetentionDays is the account DEFAULT time-based age window, applied to
	// every mailbox with no window of its own; nil = none, which is the
	// default. Deliberately OUTSIDE the plan system, and written only through
	// PUT/DELETE /accounts/:id/retention — never the operator PATCH.
	RetentionDays *int64 `json:"retentionDays"`
	// NoticeMailboxID is where limit notices land as local postmaster mail
	// (core migration 0049); nil = console-only.
	NoticeMailboxID *string `json:"noticeMailboxId"`
	// Plan is the service-class LABEL last applied (core migration 0050) —
	// display and billing only; enforcement reads the stamped columns.
	Plan *string `json:"plan"`
	// StorageLimitBytes is the account storage pool: NIL = platform default,
	// 0 = explicitly unlimited/metered.
	StorageLimitBytes *int64 `json:"storageLimitBytes"`
	// MaxMailTemplates is the ceiling on the account's stored mail templates
	// (core templated-mail-design D1): NIL = the platform default, 0 =
	// unlimited. The vetting presets set it (untrusted holds five, trusted
	// lifts it to the default); over it, a create answers 409
	// template_limit_reached carrying the effective number. System-written.
	MaxMailTemplates *int64 `json:"maxMailTemplates"`
	// NoticeLanguage is the language platform mail about this account is
	// written in when the recipient has no identity here (an invitee, a
	// forwarding destination): a BCP 47 tag, NIL = English. Someone with an
	// identity gets their own webmail language first. System-written.
	NoticeLanguage *string `json:"noticeLanguage"`
	// VanityHosts is whether this account may claim VANITY HOSTNAMES — its own
	// `mail.`/`smtp.`/`webmail.`/`dav.` names in front of the platform services.
	// Off by default: each one costs a certificate order and a persistent key on
	// our own fleets, or a billable Cloudflare custom hostname. It gates CLAIMING
	// only — clearing it never revokes hostnames already serving clients.
	VanityHosts bool `json:"vanityHosts"`
	// SendingModes is the operator gate for core#1068's sending modes: while
	// true the account may set its SPF include, import DKIM keys, make
	// selector sets, and put its domains in bounce mode "sender" or sign them
	// with its own key or selector set. Written only by a system key (PATCH
	// /accounts/:accountId); not a plan field. A pointer so a core that
	// predates the field prints nothing rather than a false it never sent.
	SendingModes *bool `json:"sendingModes,omitempty"`
	// SpfInclude is the hostname the account's domains authorize with
	// `include:<hostname>` at their apex in bounce mode "sender", normalized
	// (lowercase, no trailing dot); nil = none set. Written with PUT/DELETE
	// /accounts/:accountId/spf-include. No omitempty: null is core's answer
	// "no include" and --json keeps it.
	SpfInclude *string `json:"spfInclude"`
	// WebmailBranding is whether this account may set webmail branding: a
	// domain's brand name, logo or icon (OPE-393).
	WebmailBranding bool `json:"webmailBranding"`
	// Semantic is the PLAN GATE for meaning-based search: whether this account's
	// mailboxes may turn it on at all. System-written only. Clearing it stops
	// new opt-ins and darkens the semantic read routes (409
	// semantic_not_enabled) without deleting embeddings already built.
	Semantic bool `json:"semantic"`
	// RecoverySelfService is whether mailbox users in this account may recover
	// their OWN password, via recovery codes. False is the admin_only policy,
	// under which existing codes and addresses are KEPT rather than destroyed:
	// the flag gates the self-service PATH, so flipping it back restores what
	// was already issued instead of forcing every user to re-enrol.
	RecoverySelfService bool  `json:"recoverySelfService"`
	CreatedAt           int64 `json:"createdAt"`
	// ActivityDay is the object directory's lifetime dormancy day across the
	// account's identities: UTC YYYY-MM-DD, or null for no recorded activity —
	// the dormancy and offboarding signal. Every protocol counts, and it is not
	// credentials' lastUsedAt, which frontend caching under-reports. The
	// retired lastClientAt stamp is not modelled; a core still sending it is
	// decoded past, like any unknown field.
	ActivityDay ActivityDay `json:"activityDay,omitzero"`
	// Deletion lifecycle (core migration 0038). All three are epoch SECONDS and
	// all three are nil on a live account.
	//
	// DeletedAt set = the account is FENCED but INTACT: its API key reaches only
	// its own lifecycle routes, its mailbox credentials no longer authenticate,
	// inbound mail DEFERS (429, so the sending MTA queues rather than bounces)
	// and outbound is held. Nothing has been destroyed — a restore before
	// PurgeAt puts everything back.
	//
	// PurgeAt is the instant core PROMISED at delete time. It is a stored value,
	// not one derived from a platform setting, so it is the number to count
	// down against and it does not move.
	//
	// PurgedAt set = the teardown has run and this row is a scrubbed tombstone:
	// an id and these timestamps, nothing else. It survives because the usage
	// ledger's open days cannot close without it.
	DeletedAt *int64 `json:"deletedAt"`
	PurgeAt   *int64 `json:"purgeAt"`
	PurgedAt  *int64 `json:"purgedAt"`
}

// AccountDeleteResult is DELETE /accounts/:accountId — what the soft delete
// promised. Idempotent: a repeat answers the FIRST call's instants, so a
// retried command never silently extends a window somebody is waiting out.
type AccountDeleteResult struct {
	ID string `json:"id"`
	// Deleted is core's own confirmation that the soft delete took. The two
	// instants below are meaningless without it.
	Deleted   bool  `json:"deleted"`
	DeletedAt int64 `json:"deletedAt"`
	PurgeAt   int64 `json:"purgeAt"`
	// Restorable is false only for a ?purge=true delete, which starts the
	// teardown at once.
	Restorable bool `json:"restorable"`
}

// AccountSendUsage is GET /accounts/:accountId/send-usage — the tenant-scale
// allowance window: what the account has SENT, how many mailboxes it has
// MINTED, and whether sending is disabled. The cross-mailbox reading a
// per-mailbox send-usage call cannot give.
type AccountSendUsage struct {
	AccountID string `json:"accountId"`
	// SendHold is the account's own hold, named: nil, "paused" (refused
	// temporarily, 429) or "disabled" (refused permanently) — the two are
	// different answers for a support agent, "we are holding them" vs "we
	// disabled them".
	SendHold *string `json:"sendHold"`
	Send     struct {
		Messages    int64  `json:"messages"`
		Recipients  int64  `json:"recipients"`
		MsgsPerDay  *int64 `json:"msgsPerDay"`
		RcptsPerDay *int64 `json:"rcptsPerDay"`
		// The burst window's consumption and limits (current + previous hourly
		// bucket, summed across the account's ledger shards).
		MessagesHour   int64  `json:"messagesHour"`
		RecipientsHour int64  `json:"recipientsHour"`
		MsgsPerHour    *int64 `json:"msgsPerHour"`
		RcptsPerHour   *int64 `json:"rcptsPerHour"`
	} `json:"send"`
	Creates struct {
		Mailboxes int64  `json:"mailboxes"`
		PerDay    *int64 `json:"perDay"`
		// Addresses (routes) and domain onboardings in the same rolling 24h
		// window, beside their per-day limits. A limit of nil is unenforced,
		// and its count is then 0, since nothing is counted while the limit
		// is off. A count of nil means core could not read it this time (the
		// rest of the answer stands; read again), so it is a pointer: nil and
		// 0 are different answers.
		Addresses       *int64 `json:"addresses"`
		AddressesPerDay *int64 `json:"addressesPerDay"`
		Domains         *int64 `json:"domains"`
		DomainsPerDay   *int64 `json:"domainsPerDay"`
	} `json:"creates"`
	WindowSeconds      int64 `json:"windowSeconds"`
	BurstWindowSeconds int64 `json:"burstWindowSeconds"`
}

// Mailbox is a live mailbox row; the stats fields are populated only by
// GET /mailboxes/:id (MailboxGet), absent from list rows.
type Mailbox struct {
	ID             string  `json:"id"`
	PrimaryAddress *string `json:"primaryAddress"`
	QuotaBytes     *int64  `json:"quotaBytes"`
	AccountID      *string `json:"accountId"`
	CreatedAt      int64   `json:"createdAt"`
	// Ephemeral: created disposable (core #483), and immutable after: its DELETE
	// destroys it at once, with no undo window. False for every ordinary mailbox.
	Ephemeral bool `json:"ephemeral"`
	// Per-mailbox send policy. The caps are POINTERS because core distinguishes
	// three states and a plain int64 can only carry two: null = no override, so
	// the platform default applies; 0 = explicitly unlimited; n = that cap.
	// Decoding null into 0 would read "inherit the default" as "unlimited",
	// which is the one misreading that removes a bound instead of adding one.
	// SendHold is the mailbox-scope operator enforcement: nil, "paused" (429
	// sending_paused at submission, DEFER in the relay) or "disabled" (403,
	// the backlog bounced). One field, no precedence to know.
	SendHold         *string `json:"sendHold"`
	SendMsgsPerDay   *int64  `json:"sendMsgsPerDay"`
	SendRcptsPerDay  *int64  `json:"sendRcptsPerDay"`
	SendMsgsPerHour  *int64  `json:"sendMsgsPerHour"`
	SendRcptsPerHour *int64  `json:"sendRcptsPerHour"`
	// RetentionDays is the mailbox's OWN age window; nil = none of its own, so
	// the account default applies if one is set. Nil therefore does NOT mean
	// "no retention" — GET /mailboxes/:id/retention reports the window in
	// force, with a preview of what a given window would expunge.
	RetentionDays *int64 `json:"retentionDays"`
	// GroupAddress is set iff this identity is a group's PERSONA: the group
	// address it may send as, and whose archive it keeps while the group's
	// archive switch is on (core#1143). Such an
	// identity has no primary address, refuses its own DELETE (delete the
	// group route instead) and is exempt from max_mailboxes.
	GroupAddress *string `json:"groupAddress"`
	// PermittedRecipients is the mailbox's outbound recipient allowlist
	// (system-written): exact addresses or `*@domain` wildcards. nil (null) =
	// unrestricted, the default; empty (`[]`) = may send to nobody. Egress only.
	PermittedRecipients []string `json:"permittedRecipients"`
	// Semantic is whether MEANING-BASED search is on for this mailbox: messages
	// are embedded after delivery and the semantic read routes answer.
	// Tenant-set but gated by the account's Semantic plan flag; off by default.
	// Turning it OFF deletes the mailbox's embeddings.
	Semantic bool `json:"semantic"`
	// SemanticFloor is the earliest arrival time (epoch SECONDS) the backfill
	// embeds — mail older than it stays lexically searchable only. 0 means
	// everything; nil means semantic search is off, so it is a pointer: 0 and
	// "not applicable" are different answers and collapsing them would report
	// full coverage for a mailbox that has none. GET-only alongside the stats.
	SemanticFloor *int64 `json:"semanticFloor,omitempty"`
	// SuspendedAt is when the account OWNER suspended this mailbox (epoch
	// seconds), nil while it is not suspended. A suspended mailbox's logins are
	// refused, its sending is held and its sessions end; it still receives mail.
	// Owner state, distinct from the operator's SendHold.
	SuspendedAt *int64 `json:"suspendedAt"`
	// SuspensionPending is true while the current suspendedAt (set or cleared)
	// has not yet reached every gate core enforces it at: the PATCH answered
	// 202, and GET reports false once it holds everywhere.
	SuspensionPending bool `json:"suspensionPending"`
	// ProvisioningPending is present, and true, only while an identity created
	// with messageWebhook or eventWebhook is still setting up: mail to its
	// address and its calendar and contact writes are refused as temporary
	// (503 temporary_failure) until it is. Absent for every other identity.
	ProvisioningPending bool `json:"provisioningPending,omitempty"`
	// ReceiveHold is the account OWNER's hold on this mailbox's receiving,
	// independent of suspension and of SendHold: nil = receiving, "paused" =
	// senders are told to retry later (SMTP 451; they give up after four to
	// five days), "disabled" = mail to it is rejected at once (SMTP 550).
	// ReceiveHoldAt is when the current hold was set (epoch seconds), nil while
	// receiving; ReceiveHoldPending is true until the hold has reached the
	// mailbox's store (the PATCH answered 202).
	ReceiveHold        *string `json:"receiveHold"`
	ReceiveHoldAt      *int64  `json:"receiveHoldAt"`
	ReceiveHoldPending bool    `json:"receiveHoldPending"`
	// HasMailStore is false for a calendar/contacts-only identity, which has
	// no mail capability. It says nothing about whether a store holds mail.
	HasMailStore bool `json:"hasMailStore"`

	MessageCount  *int64 `json:"messageCount,omitempty"`
	UsedBytes     *int64 `json:"usedBytes,omitempty"`
	ExpungedCount *int64 `json:"expungedCount,omitempty"`
	ExpungedBytes *int64 `json:"expungedBytes,omitempty"`
	// Store-level stats (GET-only, like the four above): the DO's own SQLite
	// footprint and the live-events socket occupancy.
	DatabaseSize       *int64           `json:"databaseSize,omitempty"`
	DatabaseLimitBytes *int64           `json:"databaseLimitBytes,omitempty"`
	LiveSockets        *int64           `json:"liveSockets,omitempty"`
	SocketCapacity     *int64           `json:"socketCapacity,omitempty"`
	SocketsByClass     map[string]int64 `json:"socketsByClass,omitempty"`
}

// SendUsage is a mailbox's outbound send allowance for the current rolling
// window (GET /mailboxes/{id}/send-usage).
//
// Messages counts DISTINCT CONTENT rather than submissions, so a fan-out that
// posts the same bytes once per recipient — which is what the SMTP submission
// path does — spends one message here, not one per recipient.
type SendUsage struct {
	Messages   int64 `json:"messages"`
	Recipients int64 `json:"recipients"`
	// The limits in force: the mailbox override if it has one, else the
	// platform default. Null means that axis is not enforced at all.
	MsgsPerDay  *int64 `json:"msgsPerDay"`
	RcptsPerDay *int64 `json:"rcptsPerDay"`
	// The burst window (current + previous hourly bucket) and its limits.
	MessagesHour   int64  `json:"messagesHour"`
	RecipientsHour int64  `json:"recipientsHour"`
	MsgsPerHour    *int64 `json:"msgsPerHour"`
	RcptsPerHour   *int64 `json:"rcptsPerHour"`
	// SendHold is the mailbox's own hold: nil, "paused" (refused temporarily,
	// 429) or "disabled" (refused permanently regardless of usage).
	SendHold           *string `json:"sendHold"`
	WindowSeconds      int64   `json:"windowSeconds"`
	BurstWindowSeconds int64   `json:"burstWindowSeconds"`
}

// DeletedMailbox is a restorable tombstone (GET /identities?state=deleted).
type DeletedMailbox struct {
	ID              string  `json:"id"`
	AccountID       *string `json:"accountId"`
	PrimaryAddress  *string `json:"primaryAddress"`
	QuotaBytes      *int64  `json:"quotaBytes"`
	DeletedAt       int64   `json:"deletedAt"`
	Restorable      bool    `json:"restorable"`
	RestorableUntil *int64  `json:"restorableUntil,omitempty"`
	// When the deadman wipe is due (or was due — WipeOverdue flags a wipe the
	// alarm has not executed yet).
	WipeDueAt   *int64 `json:"wipeDueAt,omitempty"`
	WipeOverdue *bool  `json:"wipeOverdue,omitempty"`
}

// MailboxCreateInput is the POST /identities body (all fields optional; accountId
// is honored only for system callers).
type MailboxCreateInput struct {
	PrimaryAddress *string `json:"primaryAddress,omitempty"`
	// WithoutAddress creates an identity with no email address (calendars
	// and contacts; no login until a credential names a username). Core takes
	// exactly one of the two: neither is 400 primary_address_required, both
	// is 400 without_address_has_address. Spelled pimOnly before core #140.
	WithoutAddress *bool `json:"withoutAddress,omitempty"`
	// Ephemeral is fixed at creation: deleting this identity has no undo window.
	Ephemeral  bool    `json:"ephemeral,omitempty"`
	QuotaBytes *int64  `json:"quotaBytes,omitempty"`
	AccountID  *string `json:"accountId,omitempty"`
}

// MailboxDeleteResult is the DELETE /identities/:id body.
type MailboxDeleteResult struct {
	Deleted         bool   `json:"deleted"`
	Purged          bool   `json:"purged,omitempty"`
	Restorable      bool   `json:"restorable"`
	RestorableUntil *int64 `json:"restorableUntil,omitempty"`
}

// MailboxPurgeResult is the POST /identities/:id/purge body. Restorable is
// always false (the tombstone is now non-restorable).
type MailboxPurgeResult struct {
	Purged     bool `json:"purged"`
	Restorable bool `json:"restorable"`
}

// MailboxRestoreResult is the POST /identities/:id/restore body.
type MailboxRestoreResult struct {
	Restored       bool    `json:"restored"`
	ID             string  `json:"id"`
	AccountID      *string `json:"accountId"`
	QuotaBytes     *int64  `json:"quotaBytes"`
	PrimaryAddress *string `json:"primaryAddress"`
	AddressChanged bool    `json:"addressChanged"`
}
