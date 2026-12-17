package coreapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
)

// The account half of core#1068's sending modes. An operator opens the gate
// (Account.SendingModes, PATCH /accounts/:accountId); the account then sets
// the SPF include its domains name at their apex, imports its own DKIM keys
// and makes selector sets, and its domains name them through Domain.Bounce
// and Domain.DKIM. Every write here except the include's DELETE needs an
// account key minted without rights, or a system key.

// AccountSpfInclude is PUT and DELETE /accounts/:accountId/spf-include: the
// stored include, normalized, or nil once cleared.
type AccountSpfInclude struct {
	SpfInclude *string `json:"spfInclude"`
}

// AccountDkimKey is one of the account's own DKIM keys. Never carries private
// material: core keeps the private key sealed and returns only the public
// half. PublicTxt is the record to publish at `<selector>._domainkey.<domain>`
// for every domain that signs with the key. Keys are immutable.
type AccountDkimKey struct {
	ID       string `json:"id"`
	Selector string `json:"selector"`
	Bits     int64  `json:"bits"`
	// PublicKey is the base64 SPKI DER, the `p=` value.
	PublicKey string `json:"publicKey"`
	// PublicTxt is `v=DKIM1; k=rsa; p=<publicKey>`. Over 255 characters it
	// goes in as several strings of ONE TXT record; quotes stored inside the
	// value break it.
	PublicTxt string `json:"publicTxt"`
	CreatedAt int64  `json:"createdAt"`
}

// SelectorAliases pairs a selector set's own names with the platform's two
// rotating selectors: OE1 is the alias that reaches `oe1.`, OE2 `oe2.`.
type SelectorAliases struct {
	OE1 string `json:"oe1"`
	OE2 string `json:"oe2"`
}

// AccountSelectorSet is one of the account's selector sets: a provider's own
// selector names under Target, each paired with oe1 or oe2. A domain naming
// the set signs with the platform's key under those names. Immutable: to
// change one, make a new set, move the domains, delete the old.
type AccountSelectorSet struct {
	ID        string          `json:"id"`
	Target    string          `json:"target"`
	Aliases   SelectorAliases `json:"aliases"`
	CreatedAt int64           `json:"createdAt"`
}

// SendingHealth is GET /accounts/:accountId/sending-health: whether the
// account's own records (its SPF include, the reseller half of each selector
// set's chains) reach the platform's. It reports and gates nothing. A reading
// is reused for up to a minute, and a fresh one spends the account's DNS
// check budget (429 rate_limited past it).
type SendingHealth struct {
	CheckedAt int64 `json:"checkedAt"`
	// SpfInclude is nil when the account has no include.
	SpfInclude   *SpfIncludeHealth   `json:"spfInclude"`
	SelectorSets []SelectorSetHealth `json:"selectorSets"`
}

// SpfIncludeHealth is the include's own SPF record. OK is nil when the
// lookup failed or the deployment names no platform include: unknown, never
// false.
type SpfIncludeHealth struct {
	Name     string   `json:"name"`
	Type     string   `json:"type"`
	Expected string   `json:"expected"`
	OK       *bool    `json:"ok,omitempty"`
	Found    []string `json:"found"`
}

// SelectorSetHealth is one set's two reseller chains, oe1 first.
type SelectorSetHealth struct {
	ID      string                   `json:"id"`
	Target  string                   `json:"target"`
	Aliases []SelectorSetAliasHealth `json:"aliases"`
}

// SelectorSetAliasHealth is one alias's chain from `<alias>._domainkey.<target>`
// toward Reaches, the platform name it must reach within five hops. Found is
// each CNAME hop's target in order. OK nil is unknown; OK and Reaches are
// both absent on a deployment with no DKIM root.
type SelectorSetAliasHealth struct {
	Selector string   `json:"selector"`
	Alias    string   `json:"alias"`
	Name     string   `json:"name"`
	Reaches  string   `json:"reaches,omitempty"`
	OK       *bool    `json:"ok,omitempty"`
	Found    []string `json:"found"`
}

func accountSub(accountID, sub string) string {
	return "/accounts/" + escapeSegment(accountID) + "/" + sub
}

// SetAccountSpfInclude stores the account's SPF include. Re-sending the value
// already held succeeds, so the PUT may be replayed after a 503.
func (c *Client) SetAccountSpfInclude(ctx context.Context, accountID, hostname string) (*AccountSpfInclude, error) {
	var out AccountSpfInclude
	err := c.doJSON(ctx, request{
		method:      http.MethodPut,
		path:        accountSub(accountID, "spf-include"),
		body:        mustJSON(map[string]string{"spfInclude": hostname}),
		contentType: "application/json",
		idempotent:  true,
	}, &out)
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// ClearAccountSpfInclude removes it; refused 409 spf_include_in_use while a
// domain of the account is in bounce mode "sender".
func (c *Client) ClearAccountSpfInclude(ctx context.Context, accountID string) (*AccountSpfInclude, error) {
	var out AccountSpfInclude
	err := c.doJSON(ctx, request{
		method: http.MethodDelete, path: accountSub(accountID, "spf-include"),
	}, &out)
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// GetAccountSendingHealth returns the reading and core's exact bytes, so
// --json can print the body unchanged.
func (c *Client) GetAccountSendingHealth(ctx context.Context, accountID string) (*SendingHealth, []byte, error) {
	var out SendingHealth
	raw, err := c.doJSONRaw(ctx, request{
		method: http.MethodGet, path: accountSub(accountID, "sending-health"), idempotent: true,
	}, &out)
	if err != nil {
		return nil, nil, err
	}
	return &out, raw, nil
}

// CreateAccountDkimKey imports a private key (unencrypted PEM, PKCS#8 or
// PKCS#1 RSA) under selector. NOT idempotent: two keys may share a selector,
// so a replay after a 503 core had committed would store a second key.
func (c *Client) CreateAccountDkimKey(ctx context.Context, accountID, selector, privateKey string) (*AccountDkimKey, error) {
	var out AccountDkimKey
	err := c.doJSON(ctx, request{
		method:      http.MethodPost,
		path:        accountSub(accountID, "dkim-keys"),
		body:        mustJSON(map[string]string{"selector": selector, "privateKey": privateKey}),
		contentType: "application/json",
	}, &out)
	if err != nil {
		return nil, dkimImportError(err)
	}
	return &out, nil
}

// A proxy or server can reflect the request in its diagnostics. Keep only
// known codes and structured details that cannot include the private key.
func dkimImportError(err error) error {
	ae, ok := asAPIError(err)
	if !ok {
		switch {
		case errors.Is(err, context.Canceled):
			return context.Canceled
		case errors.Is(err, context.DeadlineExceeded):
			return context.DeadlineExceeded
		default:
			return errors.New("DKIM key import failed before a valid response was received")
		}
	}
	safe := &APIError{Status: ae.Status, Method: ae.Method, Path: ae.Path}
	switch ae.Code {
	case "invalid_dkim_key":
		safe.Code = ae.Code
		switch reason := strField(ae.Extra["reason"]); reason {
		case "not_pem", "not_private_key", "encrypted", "not_rsa", "key_size",
			"malformed_key", "unsupported_key", "inconsistent_key":
			safe.Extra = map[string]any{"reason": reason}
		}
	case "dkim_key_limit_reached":
		safe.Code = ae.Code
		if limit, ok := ae.Extra["limit"].(float64); ok {
			safe.Extra = map[string]any{"limit": limit}
		}
	case "credential_rights":
		safe.Code = ae.Code
		if strField(ae.Extra["required"]) == "unrestricted" {
			safe.Extra = map[string]any{"required": "unrestricted"}
		}
	case "validation_failed":
		safe.Code = ae.Code
		safe.Message = "check the selector and private key file"
	case "dkim_selector_reserved", "dkim_not_configured", "sending_modes_disabled",
		"account_deleted", "not_found", "account_credentials_required", "insufficient_scope",
		"unauthorized", "forbidden", "rate_limited", "temporary_failure", "internal_error":
		safe.Code = ae.Code
	}
	return safe
}

// ListAccountDkimKeys returns every key, oldest first (unpaginated).
func (c *Client) ListAccountDkimKeys(ctx context.Context, accountID string) ([]AccountDkimKey, error) {
	var out struct {
		DkimKeys []AccountDkimKey `json:"dkimKeys"`
	}
	err := c.doJSON(ctx, request{
		method: http.MethodGet, path: accountSub(accountID, "dkim-keys"), idempotent: true,
	}, &out)
	if err != nil {
		return nil, err
	}
	return out.DkimKeys, nil
}

func (c *Client) GetAccountDkimKey(ctx context.Context, accountID, keyID string) (*AccountDkimKey, error) {
	var out AccountDkimKey
	err := c.doJSON(ctx, request{
		method:     http.MethodGet,
		path:       accountSub(accountID, "dkim-keys/"+escapeSegment(keyID)),
		idempotent: true,
	}, &out)
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// DeleteAccountDkimKey is refused 409 dkim_key_in_use while any domain names
// the key.
func (c *Client) DeleteAccountDkimKey(ctx context.Context, accountID, keyID string) error {
	return c.doJSON(ctx, request{
		method: http.MethodDelete, path: accountSub(accountID, "dkim-keys/"+escapeSegment(keyID)),
	}, nil)
}

// CreateAccountSelectorSet makes a set pairing oe1 and oe2 with the
// provider's own names under target. NOT idempotent: two sets may hold the
// same target and aliases.
func (c *Client) CreateAccountSelectorSet(ctx context.Context, accountID, target, oe1, oe2 string) (*AccountSelectorSet, error) {
	var out AccountSelectorSet
	body := struct {
		Target  string          `json:"target"`
		Aliases SelectorAliases `json:"aliases"`
	}{target, SelectorAliases{OE1: oe1, OE2: oe2}}
	err := c.doJSON(ctx, request{
		method:      http.MethodPost,
		path:        accountSub(accountID, "selector-sets"),
		body:        mustJSON(body),
		contentType: "application/json",
	}, &out)
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// ListAccountSelectorSets returns every set, oldest first (unpaginated).
func (c *Client) ListAccountSelectorSets(ctx context.Context, accountID string) ([]AccountSelectorSet, error) {
	var out struct {
		SelectorSets []AccountSelectorSet `json:"selectorSets"`
	}
	err := c.doJSON(ctx, request{
		method: http.MethodGet, path: accountSub(accountID, "selector-sets"), idempotent: true,
	}, &out)
	if err != nil {
		return nil, err
	}
	return out.SelectorSets, nil
}

func (c *Client) GetAccountSelectorSet(ctx context.Context, accountID, setID string) (*AccountSelectorSet, error) {
	var out AccountSelectorSet
	err := c.doJSON(ctx, request{
		method:     http.MethodGet,
		path:       accountSub(accountID, "selector-sets/"+escapeSegment(setID)),
		idempotent: true,
	}, &out)
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// DeleteAccountSelectorSet is refused 409 selector_set_in_use while any
// domain names the set.
func (c *Client) DeleteAccountSelectorSet(ctx context.Context, accountID, setID string) error {
	return c.doJSON(ctx, request{
		method: http.MethodDelete, path: accountSub(accountID, "selector-sets/"+escapeSegment(setID)),
	}, nil)
}

// SendingRecordsNotLive returns the records from a PATCH /domains 409
// sending_records_not_live: the changed modes' records with what the live
// check found. Nothing was written; the caller publishes them and retries.
func SendingRecordsNotLive(err error) ([]DNSRecordCheck, bool) {
	ae, ok := asAPIError(err)
	if !ok || ae.Code != "sending_records_not_live" {
		return nil, false
	}
	var body struct {
		Records []DNSRecordCheck `json:"records"`
	}
	if json.Unmarshal(ae.Body, &body) != nil || len(body.Records) == 0 {
		return nil, false
	}
	return body.Records, true
}
