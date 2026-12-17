package cli

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/spf13/cobra"

	"github.com/Open-Email/cli/internal/coreapi"
)

// --file input is people-made: comments, blank lines, and stray whitespace must
// not become member addresses.
func TestParseMemberList(t *testing.T) {
	got := parseMemberList("# team\n\n  a@x.test  \nb@x.test\n\t# trailing comment\nc@x.test\n")
	want := []string{"a@x.test", "b@x.test", "c@x.test"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("parseMemberList = %v, want %v", got, want)
	}
	if out := parseMemberList(""); out != nil {
		t.Errorf("empty input must yield nil, got %v", out)
	}
}

// Dedupe is case-insensitive (core lowercases addresses, so A@x and a@x would
// land as one member) and keeps first-seen order so the chunk boundaries are
// deterministic across re-runs.
func TestDedupeMembers(t *testing.T) {
	got := dedupeMembers([]string{"a@x.test", "B@x.test", "A@x.test", " b@x.test ", "", "c@x.test"})
	want := []string{"a@x.test", "B@x.test", "c@x.test"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("dedupeMembers = %v, want %v", got, want)
	}
}

func TestValidPosting(t *testing.T) {
	for _, ok := range []string{"", "open", "members"} {
		if err := validPosting(ok); err != nil {
			t.Errorf("validPosting(%q) = %v, want nil", ok, err)
		}
	}
	if err := validPosting("closed"); err == nil {
		t.Error("validPosting must refuse values outside open|members")
	}
}

func TestValidRouteType(t *testing.T) {
	for _, ok := range []string{"", "mailbox", "webhook", "remote", "group"} {
		if err := validRouteType(ok); err != nil {
			t.Errorf("validRouteType(%q) = %v, want nil", ok, err)
		}
	}
	if err := validRouteType("alias"); err == nil {
		t.Error("validRouteType must refuse unknown kinds")
	}
}

// A type=group listing is enriched by core, so the group view carries POSTING
// and MEMBERS columns; the bare listing must NOT grow headers it has no data
// for (posting/memberCount are absent outside type=group).
func TestPrintRouteListGroupView(t *testing.T) {
	n := int64(41)
	items := []coreapi.Route{{
		Address: "team@x.test", Domain: "x.test", DestinationType: "group",
		CreatedAt: 1, Posting: "members", MemberCount: &n,
	}}

	p, buf := testPrinter()
	printRouteList(p.out, p, items, true)
	out := buf.String()
	for _, want := range []string{"POSTING", "MEMBERS", "members", "41"} {
		if !strings.Contains(out, want) {
			t.Errorf("group view should contain %q:\n%s", want, out)
		}
	}

	buf.Reset()
	printRouteList(p.out, p, items, false)
	out = buf.String()
	if strings.Contains(out, "POSTING") || strings.Contains(out, "MEMBERS") {
		t.Errorf("bare view must not carry the group columns:\n%s", out)
	}
}

// --- the group archive switch (core#1143, shipped by core#1146) ---

// routeWrites records the last route write a fake core received.
type routeWrites struct {
	mu     sync.Mutex
	method string
	path   string
	body   map[string]any
}

func (rw *routeWrites) last() (string, string, map[string]any) {
	rw.mu.Lock()
	defer rw.mu.Unlock()
	return rw.method, rw.path, rw.body
}

// fakeRouteCore records each write and answers a group route. answer picks
// the archive core reports from the request body: nil leaves the field out,
// as a core without the switch does.
func fakeRouteCore(t *testing.T, answer func(body map[string]any) *bool) (*httptest.Server, *routeWrites) {
	t.Helper()
	rec := &routeWrites{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		body := map[string]any{}
		_ = json.Unmarshal(raw, &body)
		rec.mu.Lock()
		rec.method, rec.path, rec.body = r.Method, r.URL.Path, body
		rec.mu.Unlock()
		route := map[string]any{
			"address": "team@x.test", "domain": "x.test", "destinationType": "group",
			"mailboxId": nil, "webhookUrl": nil, "remoteAddress": nil, "paced": false,
			"createdAt": 1, "posting": "open", "memberCount": 2, "personaMailboxId": "01PERSONA",
		}
		if a := answer(body); a != nil {
			route["archive"] = *a
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(route)
	}))
	t.Cleanup(srv.Close)
	return srv, rec
}

// appliesArchive is a core with the switch that creates or updates a group:
// it reports what was asked, and on when nothing was.
func appliesArchive(body map[string]any) *bool {
	if v, ok := body["archive"].(bool); ok {
		return &v
	}
	on := true
	return &on
}

func runRouteCmd(t *testing.T, make func(*app) *cobra.Command, baseURL string, args ...string) error {
	t.Helper()
	cmd := make(domainTestApp(baseURL))
	cmd.SetArgs(args)
	cmd.SilenceUsage, cmd.SilenceErrors = true, true
	return cmd.Execute()
}

// No flag, no field: core's default (on) applies. Given, it is sent as given,
// and false reaches the body as false.
func TestRouteCreateSendsArchiveOnlyWhenGiven(t *testing.T) {
	srv, rec := fakeRouteCore(t, appliesArchive)
	if err := runRouteCmd(t, newRouteCreateCmd, srv.URL, "team@x.test", "--type", "group"); err != nil {
		t.Fatalf("create: %v", err)
	}
	method, path, body := rec.last()
	if method != http.MethodPost || !strings.HasSuffix(path, "/routes") {
		t.Fatalf("expected POST …/routes, got %s %s", method, path)
	}
	if v, present := body["archive"]; present {
		t.Fatalf("archive must be omitted without the flag, sent %v", v)
	}

	for _, tc := range []struct {
		flag string
		want bool
	}{{"--archive=false", false}, {"--archive", true}, {"--archive=true", true}} {
		srv, rec := fakeRouteCore(t, appliesArchive)
		if err := runRouteCmd(t, newRouteCreateCmd, srv.URL, "team@x.test", "--type", "group", tc.flag); err != nil {
			t.Fatalf("create %s: %v", tc.flag, err)
		}
		_, _, body := rec.last()
		if v, present := body["archive"]; !present || v != tc.want {
			t.Fatalf("%s: archive = %v (present=%v), want %v", tc.flag, v, present, tc.want)
		}
	}
}

// The switch is patchable alone, sent only when given, and rides beside
// --posting.
func TestRouteUpdatePatchesArchive(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want map[string]any
	}{
		{[]string{"team@x.test", "--archive=false"}, map[string]any{"archive": false}},
		{[]string{"team@x.test", "--archive"}, map[string]any{"archive": true}},
		{[]string{"team@x.test", "--posting", "members", "--archive=false"}, map[string]any{"posting": "members", "archive": false}},
		{[]string{"team@x.test", "--posting", "members"}, map[string]any{"posting": "members"}},
	} {
		srv, rec := fakeRouteCore(t, appliesArchive)
		if err := runRouteCmd(t, newRouteUpdateCmd, srv.URL, tc.args...); err != nil {
			t.Fatalf("update %v: %v", tc.args, err)
		}
		method, _, body := rec.last()
		if method != http.MethodPatch {
			t.Fatalf("%v: expected PATCH, got %s", tc.args, method)
		}
		if !reflect.DeepEqual(body, tc.want) {
			t.Fatalf("%v: patch = %v, want %v", tc.args, body, tc.want)
		}
	}
}

// A core without the switch (core#1146) strips archive and answers without
// it; the command fails and names the requirement. A re-create that converges
// on an existing group answers that group's own setting; the command fails
// with the update that changes it, and does not blame the core.
func TestRouteArchiveEchoErrors(t *testing.T) {
	oldCore := func(map[string]any) *bool { return nil }
	srv, _ := fakeRouteCore(t, oldCore)
	err := runRouteCmd(t, newRouteCreateCmd, srv.URL, "team@x.test", "--type", "group", "--archive=false")
	if err == nil || !strings.Contains(err.Error(), "core#1146 or later") {
		t.Fatalf("old core create: want the requirement named, got %v", err)
	}
	if strings.Contains(err.Error(), "routes update") {
		t.Fatalf("old core create: an update cannot fix an old core: %v", err)
	}

	srv, _ = fakeRouteCore(t, oldCore)
	err = runRouteCmd(t, newRouteUpdateCmd, srv.URL, "team@x.test", "--posting", "members", "--archive=false")
	if err == nil || !strings.Contains(err.Error(), "core#1146 or later") {
		t.Fatalf("old core update: want the requirement named, got %v", err)
	}

	existingOn := func(map[string]any) *bool { on := true; return &on }
	srv, _ = fakeRouteCore(t, existingOn)
	err = runRouteCmd(t, newRouteCreateCmd, srv.URL, "team@x.test", "--type", "group", "--archive=false")
	if err == nil {
		t.Fatal("converge create: want an error")
	}
	if !strings.Contains(err.Error(), "routes update team@x.test --archive=false") {
		t.Fatalf("converge create: want the update that changes it, got %v", err)
	}
	if strings.Contains(err.Error(), "core#") {
		t.Fatalf("converge create: must not blame the core: %v", err)
	}

	existingOff := func(map[string]any) *bool { off := false; return &off }
	srv, _ = fakeRouteCore(t, existingOff)
	err = runRouteCmd(t, newRouteCreateCmd, srv.URL, "team@x.test", "--type", "group", "--archive")
	if err == nil || !strings.Contains(err.Error(), "routes update team@x.test --archive=true") {
		t.Fatalf("converge create onto an archive-off group: got %v", err)
	}

	// Without the flag nothing was asked, so nothing is checked.
	srv, _ = fakeRouteCore(t, existingOff)
	if err := runRouteCmd(t, newRouteCreateCmd, srv.URL, "team@x.test", "--type", "group"); err != nil {
		t.Fatalf("create without --archive must not check it: %v", err)
	}
}

// --archive=true fails against a core without the switch as --archive=false
// does: the answer carries no archive, so the switch was never read, and on a
// non-group route a core with it would have refused the write with a 400.
// Both commands, on a group and on a mailbox route.
func TestRouteArchiveTrueOnAnOldCoreFails(t *testing.T) {
	oldCore := func(typ string) *httptest.Server {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			// Such a core strips archive, so archive alone is an empty patch.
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
			if typ == "group" {
				route["posting"], route["memberCount"], route["personaMailboxId"] = "open", 2, "01PERSONA"
			} else {
				route["mailboxId"] = "01MAILBOX"
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(route)
		}))
		t.Cleanup(srv.Close)
		return srv
	}
	for _, tc := range []struct {
		name string
		typ  string
		make func(*app) *cobra.Command
		args []string
	}{
		{"create group", "group", newRouteCreateCmd, []string{"team@x.test", "--type", "group", "--archive=true"}},
		{"create mailbox", "mailbox", newRouteCreateCmd, []string{"team@x.test", "--type", "mailbox", "--mailbox", "01MAILBOX", "--archive=true"}},
		{"update group", "group", newRouteUpdateCmd, []string{"team@x.test", "--archive=true", "--paced"}},
		{"update mailbox", "mailbox", newRouteUpdateCmd, []string{"team@x.test", "--archive", "--paced"}},
	} {
		err := runRouteCmd(t, tc.make, oldCore(tc.typ).URL, tc.args...)
		if err == nil || !strings.Contains(err.Error(), "core ignored archive=true") ||
			!strings.Contains(err.Error(), "core#1146 or later") {
			t.Fatalf("%s: want the ignored switch and the requirement named, got %v", tc.name, err)
		}
		if onlyGroups := strings.Contains(err.Error(), "applies only to group routes"); onlyGroups != (tc.typ != "group") {
			t.Fatalf("%s: group-only note = %t: %v", tc.name, onlyGroups, err)
		}
		if strings.Contains(err.Error(), "routes update") {
			t.Fatalf("%s: an update cannot fix an old core: %v", tc.name, err)
		}
	}
}

// The route writes take only fields the vendored contract declares, so a
// renamed or retired key fails here rather than being stripped by core.
func TestRouteWritesUseOnlyFieldsTheSnapshotDeclares(t *testing.T) {
	create := requestBodyProperties(t, "/api/v1/routes", "post")
	patch := requestBodyProperties(t, "/api/v1/routes/{address}", "patch")

	for _, args := range [][]string{
		{"team@x.test", "--type", "group", "--posting", "members", "--paced", "--archive=false"},
		{"hook@x.test", "--type", "webhook", "--webhook-url", "https://h.test/x", "--webhook-secret", "s"},
		{"a@x.test", "--type", "mailbox", "--mailbox", "01MBX"},
		{"r@x.test", "--type", "remote", "--remote", "r@elsewhere.test"},
	} {
		srv, rec := fakeRouteCore(t, appliesArchive)
		if err := runRouteCmd(t, newRouteCreateCmd, srv.URL, args...); err != nil {
			t.Fatalf("create %v: %v", args, err)
		}
		_, _, body := rec.last()
		assertBodyKeys(t, "POST /routes", body, create)
	}
	for _, args := range [][]string{
		{"team@x.test", "--paced", "--posting", "members", "--archive=false"},
		{"hook@x.test", "--type", "webhook", "--webhook-url", "https://h.test/x", "--clear-webhook-secret"},
		{"a@x.test", "--type", "mailbox", "--mailbox", "01MBX"},
		{"r@x.test", "--type", "remote", "--remote", "r@elsewhere.test"},
	} {
		srv, rec := fakeRouteCore(t, appliesArchive)
		if err := runRouteCmd(t, newRouteUpdateCmd, srv.URL, args...); err != nil {
			t.Fatalf("update %v: %v", args, err)
		}
		_, _, body := rec.last()
		assertBodyKeys(t, "PATCH /routes/:address", body, patch)
	}
}

// printRoute shows the switch where it shows posting, and only when core
// reported it: a non-group route, or a core without the switch, has no row.
func TestPrintRouteShowsArchiveOnlyWhenPresent(t *testing.T) {
	n := int64(2)
	base := coreapi.Route{Address: "team@x.test", Domain: "x.test", DestinationType: "group", Posting: "open", MemberCount: &n, CreatedAt: 1}

	p, buf := testPrinter()
	printRoute(p.out, p, &base)
	if strings.Contains(buf.String(), "Archive") {
		t.Fatalf("no archive reported, no row:\n%s", buf.String())
	}

	for _, tc := range []struct {
		archive bool
		want    string
	}{{false, "no"}, {true, "yes"}} {
		r := base
		v := tc.archive
		r.Archive = &v
		p, buf := testPrinter()
		printRoute(p.out, p, &r)
		var row string
		for _, line := range strings.Split(buf.String(), "\n") {
			if strings.Contains(line, "Archive") {
				row = line
			}
		}
		if row == "" || strings.Fields(row)[len(strings.Fields(row))-1] != tc.want {
			t.Fatalf("archive=%v: want an Archive row reading %q:\n%s", tc.archive, tc.want, buf.String())
		}
	}
}

// The group view gains an ARCHIVE column when the listing reports the switch;
// a listing from a core without it, and the bare view, do not.
func TestPrintRouteListArchiveColumn(t *testing.T) {
	n := int64(3)
	off := false
	items := []coreapi.Route{{
		Address: "team@x.test", Domain: "x.test", DestinationType: "group",
		CreatedAt: 1, Posting: "open", MemberCount: &n, Archive: &off,
	}}
	p, buf := testPrinter()
	printRouteList(p.out, p, items, true)
	out := buf.String()
	if !strings.Contains(out, "ARCHIVE") {
		t.Fatalf("group view should carry ARCHIVE:\n%s", out)
	}
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if f := strings.Fields(lines[len(lines)-1]); f[len(f)-1] != "no" {
		t.Fatalf("archive=false should read no:\n%s", out)
	}

	buf.Reset()
	printRouteList(p.out, p, items, false)
	if strings.Contains(buf.String(), "ARCHIVE") {
		t.Fatalf("bare view must not carry ARCHIVE:\n%s", buf.String())
	}

	buf.Reset()
	items[0].Archive = nil
	printRouteList(p.out, p, items, true)
	if strings.Contains(buf.String(), "ARCHIVE") {
		t.Fatalf("a listing without archive must not grow the column:\n%s", buf.String())
	}
}
