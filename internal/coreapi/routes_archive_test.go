package coreapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// The group archive switch (core#1143, shipped by core#1146) on the wire.
//
// false is the one value that matters, so it has to survive every hop: the
// request body, the decoded answer, and the re-marshal behind --json. A plain
// bool with omitempty would drop it at each of them.

func boolRef(b bool) *bool { return &b }

const archiveGroup = `{"address":"team@x.test","domain":"x.test","destinationType":"group",` +
	`"mailboxId":null,"webhookUrl":null,"remoteAddress":null,"paced":false,"createdAt":1,` +
	`"posting":"open","memberCount":2,"personaMailboxId":"01PERSONA"`

// groupAnswer is a group route as core answers it; archive is spliced in only
// when given, so nil reproduces a core that predates the switch.
func groupAnswer(archive *bool) string {
	if archive == nil {
		return archiveGroup + `}`
	}
	if *archive {
		return archiveGroup + `,"archive":true}`
	}
	return archiveGroup + `,"archive":false}`
}

func TestRouteArchiveDecodesAndKeepsFalse(t *testing.T) {
	var r Route
	if err := json.Unmarshal([]byte(groupAnswer(boolRef(false))), &r); err != nil {
		t.Fatal(err)
	}
	if r.Archive == nil || *r.Archive {
		t.Fatalf("archive:false must decode to a non-nil false, got %v", r.Archive)
	}
	out, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(out), `"archive":false`) {
		t.Fatalf("--json must keep archive:false, got %s", out)
	}

	var bare Route
	if err := json.Unmarshal([]byte(groupAnswer(nil)), &bare); err != nil {
		t.Fatal(err)
	}
	if bare.Archive != nil {
		t.Fatalf("an absent archive must stay nil, got %v", *bare.Archive)
	}
	out, _ = json.Marshal(bare)
	if strings.Contains(string(out), `"archive"`) {
		t.Fatalf("an absent archive must stay absent in --json, got %s", out)
	}
}

// The type=group listing carries archive on every row (core enriches it with
// the rest of the group fields).
func TestListRoutesDecodesArchive(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"routes":[` + groupAnswer(boolRef(false)) + `],"nextCursor":""}`))
	}))
	defer srv.Close()
	pg, err := testClient(t, srv.URL).ListRoutes(context.Background(), "", "", "group", 0, "")
	if err != nil {
		t.Fatal(err)
	}
	if a := pg.Items[0].Archive; a == nil || *a {
		t.Fatalf("listing archive = %v, want a non-nil false", a)
	}
}

// archiveCore records the last body and answers a group route whose archive
// is whatever answer says (nil = the field absent).
func archiveCore(t *testing.T, answer *bool) (*httptest.Server, *map[string]any) {
	t.Helper()
	body := map[string]any{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		body = map[string]any{}
		_ = json.Unmarshal(raw, &body)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(groupAnswer(answer)))
	}))
	t.Cleanup(srv.Close)
	return srv, &body
}

// Omitted means core's default (on); set means set, false included.
func TestCreateRouteSendsArchiveOnlyWhenSet(t *testing.T) {
	srv, body := archiveCore(t, boolRef(true))
	if _, err := testClient(t, srv.URL).CreateRoute(context.Background(), RouteCreateInput{
		Address: "team@x.test", DestinationType: "group",
	}); err != nil {
		t.Fatal(err)
	}
	if v, present := (*body)["archive"]; present {
		t.Fatalf("an unset archive must be omitted, sent %v", v)
	}

	srv, body = archiveCore(t, boolRef(false))
	if _, err := testClient(t, srv.URL).CreateRoute(context.Background(), RouteCreateInput{
		Address: "team@x.test", DestinationType: "group", Archive: boolRef(false),
	}); err != nil {
		t.Fatal(err)
	}
	if v, present := (*body)["archive"]; !present || v != false {
		t.Fatalf("archive=false must reach the body as false, got %v (present=%v)", v, present)
	}
}

// THE ECHO CHECK. Core's route bodies strip unknown keys, so a core without
// the switch (core#1146) takes archive, ignores it, and answers 200 without
// the field, whatever was asked: false leaves a group that archives, and true
// on a non-group route is not refused. And the idempotent re-create answers
// an existing group as it stands, tuning fields unapplied. Both come back as
// an ArchiveNotAppliedError that tells the two apart, with the route core
// answered beside it (the write itself went through, so there is nothing to
// undo).
func TestCreateRouteArchiveEchoCheck(t *testing.T) {
	for _, tc := range []struct {
		name      string
		requested *bool
		answer    *bool
		wantErr   bool
		converge  bool
	}{
		{"old core ignores false", boolRef(false), nil, true, false},
		{"converge onto an archiving group", boolRef(false), boolRef(true), true, true},
		{"converge onto an archive-off group", boolRef(true), boolRef(false), true, true},
		{"old core ignores true", boolRef(true), nil, true, false},
		{"false applied", boolRef(false), boolRef(false), false, false},
		{"true applied", boolRef(true), boolRef(true), false, false},
		{"not asked, off reported", nil, boolRef(false), false, false},
		{"not asked, old core", nil, nil, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv, _ := archiveCore(t, tc.answer)
			r, err := testClient(t, srv.URL).CreateRoute(context.Background(), RouteCreateInput{
				Address: "team@x.test", DestinationType: "group", Archive: tc.requested,
			})
			if !tc.wantErr {
				if err != nil {
					t.Fatalf("want no error, got %v", err)
				}
				return
			}
			var na *ArchiveNotAppliedError
			if !errors.As(err, &na) {
				t.Fatalf("want ArchiveNotAppliedError, got %v", err)
			}
			if r == nil || r.Address != "team@x.test" {
				t.Fatalf("the route core answered must come back beside the error, got %+v", r)
			}
			if na.Address != "team@x.test" || na.Requested != *tc.requested || !na.Create {
				t.Fatalf("error fields = %+v", na)
			}
			msg := err.Error()
			if tc.converge {
				if na.Reported == nil || *na.Reported == *tc.requested {
					t.Fatalf("converge must carry the reported value, got %+v", na)
				}
				if strings.Contains(msg, "core#") {
					t.Fatalf("a converge must not blame the core's version: %s", msg)
				}
				if !strings.Contains(msg, "already exists") {
					t.Fatalf("a converge must say the group already existed: %s", msg)
				}
				return
			}
			if na.Reported != nil {
				t.Fatalf("an old core reports nothing, got %v", *na.Reported)
			}
			if !strings.Contains(msg, "core#1146 or later") {
				t.Fatalf("an old core's error must name the requirement: %s", msg)
			}
			if !strings.Contains(msg, "created") {
				t.Fatalf("the error must say the route was created anyway: %s", msg)
			}
		})
	}
}

// A patch that sets archive is checked the same way; one that does not is
// never checked (an archive-off group answering false is not an error).
func TestUpdateRouteArchiveEchoCheck(t *testing.T) {
	srv, body := archiveCore(t, nil)
	r, err := testClient(t, srv.URL).UpdateRoute(context.Background(), "team@x.test",
		map[string]any{"posting": "members", "archive": false})
	var na *ArchiveNotAppliedError
	if !errors.As(err, &na) {
		t.Fatalf("an old core that dropped archive=false must fail the update, got %v", err)
	}
	if r == nil || na.Create || na.Reported != nil {
		t.Fatalf("route=%v err=%+v", r, na)
	}
	if msg := err.Error(); !strings.Contains(msg, "core#1146 or later") || !strings.Contains(msg, "rest of the update") {
		t.Fatalf("update error = %s", msg)
	}
	if (*body)["archive"] != false {
		t.Fatalf("the patch must carry archive=false verbatim, got %v", *body)
	}

	srv, _ = archiveCore(t, boolRef(false))
	if _, err := testClient(t, srv.URL).UpdateRoute(context.Background(), "team@x.test",
		map[string]any{"archive": false}); err != nil {
		t.Fatalf("an applied archive=false is no error: %v", err)
	}

	srv, _ = archiveCore(t, boolRef(false))
	if _, err := testClient(t, srv.URL).UpdateRoute(context.Background(), "team@x.test",
		map[string]any{"paced": true}); err != nil {
		t.Fatalf("a patch without archive is never checked: %v", err)
	}

	srv, _ = archiveCore(t, boolRef(true))
	_, err = testClient(t, srv.URL).UpdateRoute(context.Background(), "team@x.test",
		map[string]any{"archive": false})
	if !errors.As(err, &na) || na.Reported == nil || !*na.Reported {
		t.Fatalf("a reported value that differs after a patch must fail, got %v", err)
	}
}

// oldCoreRoute is a core without the switch answering a write: it strips
// archive unread and answers 200 with the route as it stands, the field
// absent. typ is the route's destination type; a core with the switch refuses
// archive on a non-group route (400), so a 200 here never comes from one.
func oldCoreRoute(t *testing.T, typ string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		// A core without the switch strips the unknown key, so a PATCH that
		// carried archive alone is empty to it (core main routes.ts, empty_patch).
		if r.Method == http.MethodPatch {
			delete(body, "archive")
			if len(body) == 0 {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusBadRequest)
				_, _ = io.WriteString(w, `{"error":"empty_patch"}`)
				return
			}
		}
		route := map[string]any{
			"address": "team@x.test", "domain": "x.test", "destinationType": typ,
			"mailboxId": nil, "webhookUrl": nil, "remoteAddress": nil, "paced": false, "createdAt": 1,
		}
		switch typ {
		case "group":
			route["posting"], route["memberCount"], route["personaMailboxId"] = "open", 2, "01PERSONA"
		case "mailbox":
			route["mailboxId"] = "01MAILBOX"
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(route)
	}))
	t.Cleanup(srv.Close)
	return srv
}

// archive=true is no safer than false against a core without the switch: the
// answer reports no archive, so the switch was not read, and on a non-group
// route a core with it would have refused the write. Create and update both
// fail, on a group and on a mailbox route, naming the core that has it.
func TestArchiveTrueOnAnOldCoreFails(t *testing.T) {
	for _, typ := range []string{"group", "mailbox"} {
		for _, requested := range []bool{true, false} {
			t.Run(fmt.Sprintf("create %s archive=%t", typ, requested), func(t *testing.T) {
				in := RouteCreateInput{Address: "team@x.test", DestinationType: typ, Archive: boolRef(requested)}
				if typ == "mailbox" {
					in.MailboxID = "01MAILBOX"
				}
				r, err := testClient(t, oldCoreRoute(t, typ).URL).CreateRoute(context.Background(), in)
				var na *ArchiveNotAppliedError
				if !errors.As(err, &na) {
					t.Fatalf("want ArchiveNotAppliedError, got %v", err)
				}
				if r == nil || r.DestinationType != typ {
					t.Fatalf("the route core answered must come back beside the error, got %+v", r)
				}
				if na.Reported != nil || na.Requested != requested || !na.Create {
					t.Fatalf("error fields = %+v", na)
				}
				msg := err.Error()
				if !strings.Contains(msg, fmt.Sprintf("core ignored archive=%t", requested)) ||
					!strings.Contains(msg, "core#1146 or later") || !strings.Contains(msg, "created") {
					t.Fatalf("create error = %s", msg)
				}
				// On a non-group route a core with the switch refuses archive, so
				// the message must not read as "upgrade core and it works".
				if onlyGroups := strings.Contains(msg, "applies only to group routes"); onlyGroups != (typ != "group") {
					t.Fatalf("create %s error, group-only note = %t: %s", typ, onlyGroups, msg)
				}
			})
			t.Run(fmt.Sprintf("update %s archive=%t", typ, requested), func(t *testing.T) {
				// Paired with paced: archive alone is an empty patch to such a core.
				r, err := testClient(t, oldCoreRoute(t, typ).URL).UpdateRoute(context.Background(), "team@x.test",
					map[string]any{"archive": requested, "paced": true})
				var na *ArchiveNotAppliedError
				if !errors.As(err, &na) {
					t.Fatalf("want ArchiveNotAppliedError, got %v", err)
				}
				if r == nil || na.Reported != nil || na.Requested != requested || na.Create {
					t.Fatalf("route=%+v err=%+v", r, na)
				}
				msg := err.Error()
				if !strings.Contains(msg, fmt.Sprintf("core ignored archive=%t", requested)) ||
					!strings.Contains(msg, "core#1146 or later") || !strings.Contains(msg, "rest of the update") {
					t.Fatalf("update error = %s", msg)
				}
				if onlyGroups := strings.Contains(msg, "applies only to group routes"); onlyGroups != (typ != "group") {
					t.Fatalf("update %s error, group-only note = %t: %s", typ, onlyGroups, msg)
				}
			})
		}
	}
	// archive alone: such a core answers empty_patch, which surfaces as is.
	_, err := testClient(t, oldCoreRoute(t, "group").URL).UpdateRoute(context.Background(), "team@x.test",
		map[string]any{"archive": false})
	var na *ArchiveNotAppliedError
	if err == nil || errors.As(err, &na) || !strings.Contains(err.Error(), "empty_patch") {
		t.Fatalf("archive-only update on an old core: want its empty_patch, got %v", err)
	}
}
