package coreapi

import (
	"context"
	"fmt"
	"net/http"
)

// Route mirrors the client-facing route shape (accountId stripped; webhookSecret
// never returned). paced is a real JSON boolean (core normalizes it at the
// endpoint boundary).
type Route struct {
	Address         string  `json:"address"`
	Domain          string  `json:"domain"`
	DestinationType string  `json:"destinationType"`
	MailboxID       *string `json:"mailboxId"`
	WebhookURL      *string `json:"webhookUrl"`
	// WebhookFormat is the payload shape that webhook receives: "parsed" (core's
	// default — decoded bodies and inlined attachments) or "reference" (headers
	// plus rawUrl, no MIME walk). Follows WebhookURL's dual meaning: the
	// destination's format on a webhook route, the tap's on any other. Nil when
	// the address carries no webhook at all.
	WebhookFormat *string `json:"webhookFormat"`
	RemoteAddress *string `json:"remoteAddress"`
	Paced         bool    `json:"paced"`
	CreatedAt     int64   `json:"createdAt"`
	// Posting ("open" | "members") and MemberCount are group-only and present
	// only on single-route answers (create/get/update) — absent on the list and
	// for other destination kinds.
	Posting     string `json:"posting,omitempty"`
	MemberCount *int64 `json:"memberCount,omitempty"`
	// PersonaMailboxID is the group's PERSONA: the address-less mailbox that
	// may send as the group address and, while Archive is on, keeps the
	// group's archive (core's docs/group-persona-design.md). Every group has
	// one, archive on or off. Group-only, single-route answers and the
	// type=group listing; nil while the group's delete is in flight.
	PersonaMailboxID *string `json:"personaMailboxId,omitempty"`
	// Archive is the group archive switch (core#1143, shipped by core#1146):
	// whether the persona keeps a copy of every message the group admits.
	// Group-only, on single-route answers and the type=group listing. A
	// pointer because false is the value that matters and --json re-marshals
	// this struct, so a plain bool with omitempty would drop it. nil means
	// core did not say: a non-group route, or a core that predates the
	// switch, which archives every group.
	Archive *bool `json:"archive,omitempty"`
}

// RouteMember is one group member.
type RouteMember struct {
	Address       string `json:"address"`
	MemberAddress string `json:"memberAddress"`
	CreatedAt     int64  `json:"createdAt"`
}

// RouteCreateInput is the POST /routes body. destinationType is required; the
// matching destination field must be set (core enforces).
type RouteCreateInput struct {
	Address         string `json:"address"`
	DestinationType string `json:"destinationType"`
	MailboxID       string `json:"mailboxId,omitempty"`
	WebhookURL      string `json:"webhookUrl,omitempty"`
	WebhookSecret   string `json:"webhookSecret,omitempty"`
	// WebhookFormat requires WebhookURL in the same body; empty = core's default
	// ("parsed"). "reference" is refused when the deployment has not configured
	// capability URLs, since that payload's bodies live only behind rawUrl.
	WebhookFormat string `json:"webhookFormat,omitempty"`
	RemoteAddress string `json:"remoteAddress,omitempty"`
	Paced         bool   `json:"paced"`
	// Posting is the group posting policy ("open" | "members"); group routes
	// only (core answers 400 otherwise). Empty = core's default.
	Posting string `json:"posting,omitempty"`
	// Archive is the group archive switch (core#1143, shipped by core#1146);
	// group routes only (core answers 400 validation_failed otherwise). nil
	// omits it, so core's default (on) applies; a pointer because false has
	// to reach the wire.
	Archive *bool `json:"archive,omitempty"`
}

// ArchiveNotAppliedError is a route write that set the group archive switch
// and got back a route reporting another value, or none at all. The write
// itself went through: the route was created or updated, and CreateRoute or
// UpdateRoute returns it as core answered it, beside this error.
type ArchiveNotAppliedError struct {
	Address   string
	Requested bool
	// Reported is the answer's archive. nil means core sent none, which a core
	// with the switch never does after a write that set it: it answers archive
	// on every group and refuses archive on any other route. This one predates
	// core#1146, dropped the field unread, and archives every group.
	Reported *bool
	// Create marks a POST. A create that reports a value at all, and a
	// different one, converged on a group that already existed: an identical
	// re-create answers the existing group as it stands and applies none of
	// its tuning fields, so the version of core is not the cause.
	Create bool
	// DestinationType is the answered route's type. On a non-group route the
	// message says archive is for groups, since a newer core refuses it there.
	DestinationType string
}

func (e *ArchiveNotAppliedError) Error() string {
	done := "the rest of the update was applied"
	if e.Create {
		done = "the route was created"
	}
	switch {
	case e.Reported == nil && e.DestinationType != "" && e.DestinationType != "group":
		// Upgrading core would not make this work: one with the switch refuses
		// archive on a non-group route.
		return fmt.Sprintf("core ignored archive=%t for %s (%s): archive applies only to group routes, and this is a %s route (a core with the switch, core#1146 or later, refuses it)",
			e.Requested, e.Address, done, e.DestinationType)
	case e.Reported == nil:
		return fmt.Sprintf("core ignored archive=%t for %s (%s): the group archive switch needs core#1146 or later",
			e.Requested, e.Address, done)
	case e.Create:
		return fmt.Sprintf("%s already exists as a group with archive=%t, and creating it again does not change an existing group's settings, so archive=%t was not applied",
			e.Address, *e.Reported, e.Requested)
	}
	return fmt.Sprintf("core answered archive=%t for %s after an update that set archive=%t",
		*e.Reported, e.Address, e.Requested)
}

// checkArchive is the echo check for the group archive switch. Core's route
// bodies strip unknown keys, so a core without the switch takes archive,
// ignores it, and answers 200 without the field, whatever was asked: false
// leaves a group that archives, and true on a non-group route goes through
// where a core with the switch refuses it. A core with the switch answers
// archive on every group it returns, so a write that set it and got no field
// back was not read, even when true matches what an old core does. The
// idempotent re-create answers an existing group without applying it. Each
// would otherwise read as success. It runs here rather than at each call site
// so the flag commands and the TUI forms fail alike (the ScopeNotRecordedError
// precedent). Nothing is undone: the route is what core answered, and an
// archiving group is the state the platform always had.
func checkArchive(r *Route, address string, requested *bool, create bool) error {
	if requested == nil {
		return nil
	}
	if r.Archive != nil && *r.Archive == *requested {
		return nil
	}
	if r.Address != "" {
		address = r.Address
	}
	return &ArchiveNotAppliedError{Address: address, Requested: *requested, Reported: r.Archive, Create: create, DestinationType: r.DestinationType}
}

// ListRoutes lists routes, optionally filtered by domain, mailbox, and/or
// destination type (mailbox|webhook|remote|group; empty = all). A type=group
// listing is ENRICHED: core adds posting + memberCount to every row precisely
// so a groups console needs no per-row GetRoute — other listings stay bare.
func (c *Client) ListRoutes(ctx context.Context, domain, mailboxID, routeType string, limit int, cursor string) (Page[Route], error) {
	q := pageValues(limit, cursor)
	if domain != "" {
		q.Set("domain", domain)
	}
	if mailboxID != "" {
		q.Set("mailboxId", mailboxID)
	}
	if routeType != "" {
		q.Set("type", routeType)
	}
	var out struct {
		Routes     []Route `json:"routes"`
		NextCursor string  `json:"nextCursor"`
	}
	err := c.doJSON(ctx, request{
		method: http.MethodGet, path: "/routes", query: q, idempotent: true,
	}, &out)
	if err != nil {
		return Page[Route]{}, err
	}
	return Page[Route]{Items: out.Routes, NextCursor: out.NextCursor}, nil
}

// CreateRoute creates a route. When in.Archive is set and the answer reports
// another value, it returns the route core answered together with an
// *ArchiveNotAppliedError (see checkArchive).
func (c *Client) CreateRoute(ctx context.Context, in RouteCreateInput) (*Route, error) {
	var out Route
	err := c.doJSON(ctx, request{
		method: http.MethodPost, path: "/routes", body: mustJSON(in), contentType: "application/json",
	}, &out)
	if err != nil {
		return nil, err
	}
	return &out, checkArchive(&out, in.Address, in.Archive, true)
}

func (c *Client) GetRoute(ctx context.Context, address string) (*Route, error) {
	var out Route
	err := c.doJSON(ctx, request{
		method: http.MethodGet, path: "/routes/" + escapeSegment(address), idempotent: true,
	}, &out)
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// UpdateRoute applies a partial patch. paced alone is partial; a destinationType
// with its fields atomically replaces the destination (destination fields
// without a type are rejected by core with destination_requires_type). A patch
// whose "archive" is a bool is echo-checked like CreateRoute's.
func (c *Client) UpdateRoute(ctx context.Context, address string, patch map[string]any) (*Route, error) {
	var out Route
	err := c.doJSON(ctx, request{
		method: http.MethodPatch, path: "/routes/" + escapeSegment(address),
		body: mustJSON(patch), contentType: "application/json",
	}, &out)
	if err != nil {
		return nil, err
	}
	var requested *bool
	if v, ok := patch["archive"].(bool); ok {
		requested = &v
	}
	return &out, checkArchive(&out, address, requested, false)
}

func (c *Client) DeleteRoute(ctx context.Context, address string) error {
	return c.doJSON(ctx, request{
		method: http.MethodDelete, path: "/routes/" + escapeSegment(address),
	}, nil)
}

// --- group members ---

func (c *Client) routeMembersPath(address string) string {
	return "/routes/" + escapeSegment(address) + "/members"
}

func (c *Client) ListMembers(ctx context.Context, address string, limit int, cursor string) (Page[RouteMember], error) {
	var out struct {
		Members    []RouteMember `json:"members"`
		NextCursor string        `json:"nextCursor"`
	}
	err := c.doJSON(ctx, request{
		method: http.MethodGet, path: c.routeMembersPath(address),
		query: pageValues(limit, cursor), idempotent: true,
	}, &out)
	if err != nil {
		return Page[RouteMember]{}, err
	}
	return Page[RouteMember]{Items: out.Members, NextCursor: out.NextCursor}, nil
}

// ReplaceMembers replaces the whole member list; returns the full normalized set.
func (c *Client) ReplaceMembers(ctx context.Context, address string, members []string) ([]RouteMember, error) {
	if members == nil {
		members = []string{}
	}
	var out struct {
		Members []RouteMember `json:"members"`
	}
	err := c.doJSON(ctx, request{
		method: http.MethodPut, path: c.routeMembersPath(address),
		body: mustJSON(map[string]any{"members": members}), contentType: "application/json", idempotent: true,
	}, &out)
	if err != nil {
		return nil, err
	}
	return out.Members, nil
}

// RouteMemberBatchResult reports one batch add's insertion counts:
// already-present members count as duplicates, never errors.
type RouteMemberBatchResult struct {
	AddedCount     int64 `json:"addedCount"`
	DuplicateCount int64 `json:"duplicateCount"`
}

// BatchAddMembers adds up to 1000 members in one atomic call. Idempotent by
// core's contract (a re-run reports the overlap as duplicates and converges),
// so the request retries on transport errors like a GET.
func (c *Client) BatchAddMembers(ctx context.Context, address string, members []string) (*RouteMemberBatchResult, error) {
	var out RouteMemberBatchResult
	err := c.doJSON(ctx, request{
		method: http.MethodPost, path: c.routeMembersPath(address) + "/batch",
		body: mustJSON(map[string]any{"members": members}), contentType: "application/json",
		idempotent: true,
	}, &out)
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// AddMember adds one member. 409 member_exists on collision.
func (c *Client) AddMember(ctx context.Context, address, memberAddress string) error {
	return c.doJSON(ctx, request{
		method: http.MethodPost, path: c.routeMembersPath(address),
		body: mustJSON(map[string]string{"memberAddress": memberAddress}), contentType: "application/json",
	}, nil)
}

// RemoveMember removes one member.
func (c *Client) RemoveMember(ctx context.Context, address, memberAddress string) error {
	return c.doJSON(ctx, request{
		method: http.MethodDelete,
		path:   c.routeMembersPath(address) + "/" + escapeSegment(memberAddress),
	}, nil)
}
