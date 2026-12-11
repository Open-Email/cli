package coreapi

import (
	"context"
	"encoding/json"
	"net/http"
)

// Identity is GET /identities/:id — the durable identity (keyed by the same
// ULID as the mailbox API) plus its bound store facets. Since core's binding
// model (identity-design §IX) an identity may exist without a mail store: a
// calendar-only identity has no "mail" facet and cannot speak the mail
// protocols, yet logs in, holds credentials, and owns a PIM store.
type Identity struct {
	ID             string  `json:"id"`
	PrimaryAddress *string `json:"primaryAddress"`
	QuotaBytes     *int64  `json:"quotaBytes"`
	AccountID      *string `json:"accountId"`
	CreatedAt      int64   `json:"createdAt"`
	// Ephemeral: created disposable (core #483), and immutable after: its DELETE
	// destroys it at once, with no undo window. False for every ordinary mailbox.
	Ephemeral bool `json:"ephemeral"`
	// Per-mailbox send policy (always present; the Identity component composes
	// the Mailbox schema).
	// Pointers for the reason Mailbox's copies are: null = the platform default
	// applies, 0 = explicitly unlimited.
	SendHold         *string `json:"sendHold"`
	SendMsgsPerDay   *int64  `json:"sendMsgsPerDay"`
	SendRcptsPerDay  *int64  `json:"sendRcptsPerDay"`
	SendMsgsPerHour  *int64  `json:"sendMsgsPerHour"`
	SendRcptsPerHour *int64  `json:"sendRcptsPerHour"`
	// RetentionDays is the identity's OWN age window (nil = the account default
	// applies, if any) — see Mailbox.RetentionDays.
	RetentionDays *int64 `json:"retentionDays"`
	// GroupAddress — see Mailbox.GroupAddress: non-nil iff this identity is a
	// group's persona.
	GroupAddress *string `json:"groupAddress"`
	// PermittedRecipients — see Mailbox.PermittedRecipients: nil = unrestricted,
	// empty = may send to nobody.
	PermittedRecipients []string `json:"permittedRecipients"`
	// Semantic — see Mailbox.Semantic: whether meaning-based search is on for
	// this identity's mail store. The Identity component composes Mailbox, so
	// this field is always present.
	Semantic bool `json:"semantic"`
	// SuspendedAt and SuspensionPending: see Mailbox's copies, the owner's
	// suspension and whether its enforcement is still being applied.
	SuspendedAt       *int64 `json:"suspendedAt"`
	SuspensionPending bool   `json:"suspensionPending"`
	// ProvisioningPending is present, and true, only while an identity created
	// with messageWebhook or eventWebhook is still setting up: mail to its
	// address and its calendar and contact writes are refused as temporary
	// (503 temporary_failure) until it is. Absent for every other identity.
	ProvisioningPending bool `json:"provisioningPending,omitempty"`
	// ReceiveHold, ReceiveHoldAt, ReceiveHoldPending and HasMailStore: see
	// Mailbox's copies, the owner's inbound hold and the mail capability.
	ReceiveHold        *string `json:"receiveHold"`
	ReceiveHoldAt      *int64  `json:"receiveHoldAt"`
	ReceiveHoldPending bool    `json:"receiveHoldPending"`
	HasMailStore       bool    `json:"hasMailStore"`
	// ActivityDay is the object directory's lifetime dormancy day for this
	// identity: UTC YYYY-MM-DD, or null for no recorded activity (the bearer's
	// own identity included). OMITTED, not null, for a grant holder reading a
	// mailbox shared with them (the owner's client activity is theirs alone,
	// like the client history itself) and for a mailbox credential scoped below
	// `full`, the rung the client history demands. The
	// retired lastClientAt stamp is not modelled; a core still sending it is
	// decoded past, like any unknown field.
	ActivityDay ActivityDay    `json:"activityDay,omitzero"`
	Facets      IdentityFacets `json:"facets"`
}

// IdentityFacets maps each bound store to its usage. A key is present iff a
// binding row exists ("teardown must reach this store"); Provisioned reports
// whether the store was actually claimed. Both keys may be absent.
type IdentityFacets struct {
	// Present distinguishes an authoritative facets object from an older or
	// malformed response. Missing data is never proof of an absent mail store.
	Present bool               `json:"-"`
	Mail    *IdentityMailFacet `json:"mail,omitempty"`
	Pim     *IdentityPimFacet  `json:"pim,omitempty"`
}

func (f *IdentityFacets) UnmarshalJSON(data []byte) error {
	type plain IdentityFacets
	var decoded plain
	if err := json.Unmarshal(data, &decoded); err != nil {
		return err
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return err
	}
	decoded.Present = fields != nil
	if mail, exists := fields["mail"]; exists && string(mail) == "null" {
		decoded.Present = false
	}
	*f = IdentityFacets(decoded)
	return nil
}

// IdentityMailFacet is the mail store's usage (live + trash tiers).
// Unavailable means core could not read the store in time: it is still bound,
// and Provisioned and the counts were not sent (zero here, never meaningful).
type IdentityMailFacet struct {
	StoreID       string `json:"storeId"`
	Unavailable   bool   `json:"unavailable,omitempty"`
	Provisioned   bool   `json:"provisioned"`
	MessageCount  int64  `json:"messageCount"`
	UsedBytes     int64  `json:"usedBytes"`
	ExpungedCount int64  `json:"expungedCount"`
	ExpungedBytes int64  `json:"expungedBytes"`
}

// MarshalJSON keeps an unavailable facet's counts absent, as core sent it.
func (f IdentityMailFacet) MarshalJSON() ([]byte, error) {
	if f.Unavailable {
		return json.Marshal(unavailableFacet{StoreID: f.StoreID, Unavailable: true})
	}
	type plain IdentityMailFacet
	return json.Marshal(plain(f))
}

// IdentityPimFacet is the PIM store's usage (calendars + addressbooks).
// Unavailable as on IdentityMailFacet.
type IdentityPimFacet struct {
	StoreID     string `json:"storeId"`
	Unavailable bool   `json:"unavailable,omitempty"`
	Provisioned bool   `json:"provisioned"`
	Collections int64  `json:"collections"`
	Objects     int64  `json:"objects"`
	Bytes       int64  `json:"bytes"`
}

// MarshalJSON keeps an unavailable facet's counts absent, as core sent it.
func (f IdentityPimFacet) MarshalJSON() ([]byte, error) {
	if f.Unavailable {
		return json.Marshal(unavailableFacet{StoreID: f.StoreID, Unavailable: true})
	}
	type plain IdentityPimFacet
	return json.Marshal(plain(f))
}

// unavailableFacet is the whole of a facet whose usage core could not read.
type unavailableFacet struct {
	StoreID     string `json:"storeId"`
	Unavailable bool   `json:"unavailable"`
}

// GetIdentity fetches an identity with per-facet usage. Non-adopting: reading
// never provisions a store. A mailbox principal may read its own (by the id
// /auth/whoami reports); account/system keys read identities they own; missing
// or foreign is 404.
func (c *Client) GetIdentity(ctx context.Context, identityID string) (*Identity, error) {
	var out Identity
	err := c.doJSON(ctx, request{
		method: http.MethodGet, path: "/identities/" + escapeSegment(identityID), idempotent: true,
	}, &out)
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// WhoamiResult is GET /auth/whoami — the exact scope of the current bearer,
// answered from the token alone (no extra lookups).
type WhoamiResult struct {
	Type         string  `json:"type"` // system | account | mailbox
	KeyID        *string `json:"keyId"`
	AccountID    *string `json:"accountId"`
	MailboxID    *string `json:"mailboxId"`
	CredentialID *string `json:"credentialId"`
	// Kind is display metadata core records at mint ("cli" for a key the browser
	// login produced), or nil. Never an authorization signal — the minting
	// caller chooses it.
	Kind *string `json:"kind"`
	// IdleExpiresAt is when this credential stops working from disuse (epoch
	// seconds), or nil when it never does. Present so the CLI can warn while the
	// key still works, rather than letting a 401 be the first news of it.
	IdleExpiresAt *int64 `json:"idleExpiresAt"`
	// Rights are an account key's rights (core migration 0175), in core's
	// order; nil for a key minted without rights and for every other
	// credential kind. Present, the key changes only what they name.
	Rights []string `json:"rights"`
	// Domains is an account key's DOMAIN SCOPE (core migration 0078), sorted —
	// absent for an unscoped key and for every other credential kind. Present,
	// this key reaches only these domains' directory and the mailboxes with an
	// address on one of them; a call outside that answers 404 (a resource) or
	// 403 account_credentials_required (the account tier, and JMAP). Here so a
	// holder can DISCOVER its own scope rather than infer it from refusals.
	Domains []string `json:"domains"`
	// Scope is a MAILBOX credential's rung (design D50), or nil for an API key,
	// which has no rung. Distinct from Domains: one bounds what a bearer may DO,
	// the other which domains it may do it to.
	Scope *string `json:"scope"`
	// PermittedRecipients is a MAILBOX credential's own outbound recipient
	// allowlist (design D50): exact addresses and `*@domain` wildcards,
	// intersected with the identity's at every submission site — a bound, not a
	// promise that everything in it is deliverable. ABSENT (nil) when the
	// credential carries no list of its own, the Domains convention: nil is "no
	// list", an empty list is a list that permits nothing.
	PermittedRecipients []string `json:"permittedRecipients"`
}

// Whoami introspects the current bearer.
func (c *Client) Whoami(ctx context.Context) (*WhoamiResult, error) {
	var out WhoamiResult
	err := c.doJSON(ctx, request{
		method: http.MethodGet, path: "/auth/whoami", idempotent: true,
	}, &out)
	if err != nil {
		return nil, err
	}
	return &out, nil
}
