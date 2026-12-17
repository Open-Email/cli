package tui

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Open-Email/cli/internal/coreapi"
	tea "github.com/charmbracelet/bubbletea"
)

// The group archive switch (core#1143) in the console: the create and edit
// forms offer it beside posting, and the screens show it.

// archiveRouteCore records the last write's method and body and answers a
// group route. With answer nil the archive field is left out, as a core
// without the switch does; otherwise the group starts at answer and a write
// that sets archive applies it, as a core with the switch does.
func archiveRouteCore(t *testing.T, answer *bool) (*httptest.Server, *string, *map[string]any) {
	t.Helper()
	var method string
	body := map[string]any{}
	var stored *bool
	if answer != nil {
		v := *answer
		stored = &v
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			method = r.Method
			raw, _ := io.ReadAll(r.Body)
			body = map[string]any{}
			_ = json.Unmarshal(raw, &body)
			if v, ok := body["archive"].(bool); ok && stored != nil {
				stored = &v
			}
		}
		route := map[string]any{
			"address": "team@b.test", "domain": "b.test", "destinationType": "group",
			"mailboxId": nil, "webhookUrl": nil, "remoteAddress": nil, "paced": false,
			"createdAt": 1, "posting": "open", "memberCount": 2, "personaMailboxId": "01P",
		}
		if stored != nil {
			route["archive"] = *stored
		}
		_ = json.NewEncoder(w).Encode(route)
	}))
	t.Cleanup(srv.Close)
	return srv, &method, &body
}

// newGroupForm opens the Groups screen's create form with the address typed,
// focused on the field after posting: the archive switch.
func newGroupForm(t *testing.T, c *coreapi.Client) *formPane {
	t.Helper()
	p := routeFormPane(t.Context(), &Options{Client: c}, nil, "group").(*formPane)
	p.setSize(100, 80)
	p.init()
	p.form.GetFocusedField().Focus()
	p.form.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("team@b.test")})
	p.form.NextField() // posting
	p.form.NextField() // archive
	return p
}

// Left on, the create sends nothing and core's default applies; switched off,
// it sends archive:false.
func TestRouteFormCreateGroupArchive(t *testing.T) {
	srv, method, body := archiveRouteCore(t, boolPtr(true))
	c := newTestClient(t, srv.URL)
	p := newGroupForm(t, c)
	if view := p.view(); !strings.Contains(view, "Archive") {
		t.Fatalf("the group create form must offer the archive switch:\n%s", view)
	}
	if got := p.form.GetFocusedField().GetValue(); got != true {
		t.Fatalf("archive must open on (core's default), got %v", got)
	}
	if _, _, err := p.spec.submit(t.Context(), c); err != nil {
		t.Fatal(err)
	}
	if *method != http.MethodPost {
		t.Fatalf("want a POST, got %q", *method)
	}
	if v, present := (*body)["archive"]; present {
		t.Fatalf("archive left on must be omitted, sent %v", v)
	}

	srv, _, body = archiveRouteCore(t, boolPtr(false))
	c = newTestClient(t, srv.URL)
	p = newGroupForm(t, c)
	p.form.Update(tea.KeyMsg{Type: tea.KeyDown})
	if got := p.form.GetFocusedField().GetValue(); got != false {
		t.Fatalf("archive select = %v, want false", got)
	}
	if _, _, err := p.spec.submit(t.Context(), c); err != nil {
		t.Fatal(err)
	}
	if v, present := (*body)["archive"]; !present || v != false {
		t.Fatalf("archive switched off must send false, got %v (present=%v)", v, present)
	}

	// The client's echo check reaches the form: a core that ignores the
	// switch fails the submit instead of reporting a group created as asked.
	srv, _, _ = archiveRouteCore(t, nil)
	c = newTestClient(t, srv.URL)
	p = newGroupForm(t, c)
	p.form.Update(tea.KeyMsg{Type: tea.KeyDown})
	_, _, err := p.spec.submit(t.Context(), c)
	var na *coreapi.ArchiveNotAppliedError
	if !errors.As(err, &na) {
		t.Fatalf("an ignored archive=false must fail the submit, got %v", err)
	}
}

// A group edit opens on the prefetched switch, sends nothing when it is
// untouched, and sends the new value when it changes.
func TestRouteFormEditGroupArchive(t *testing.T) {
	srv, _, body := archiveRouteCore(t, boolPtr(false))
	c := newTestClient(t, srv.URL)
	edit := func() *formPane {
		lp := routeEditPane(t.Context(), &Options{Client: c}, coreapi.Route{Address: "team@b.test", DestinationType: "group"}).(*loaderPane)
		built, err := lp.build(t.Context(), c)
		if err != nil {
			t.Fatalf("prefetch: %v", err)
		}
		fp := built.(*formPane)
		fp.setSize(100, 80)
		fp.init()
		return fp
	}

	fp := edit()
	if view := fp.view(); !strings.Contains(view, "Archive") {
		t.Fatalf("the group edit form must offer the archive switch:\n%s", view)
	}
	if _, _, err := fp.spec.submit(t.Context(), c); err != nil {
		t.Fatal(err)
	}
	if v, present := (*body)["archive"]; present {
		t.Fatalf("an untouched archive must be omitted, sent %v", v)
	}

	fp = edit()
	fp.form.NextField() // target
	fp.form.NextField() // posting
	fp.form.NextField() // archive
	if got := fp.form.GetFocusedField().GetValue(); got != false {
		t.Fatalf("archive must open on the prefetched false, got %v", got)
	}
	fp.form.Update(tea.KeyMsg{Type: tea.KeyUp})
	if got := fp.form.GetFocusedField().GetValue(); got != true {
		t.Fatalf("archive select = %v, want true", got)
	}
	if _, _, err := fp.spec.submit(t.Context(), c); err != nil {
		t.Fatal(err)
	}
	if v, present := (*body)["archive"]; !present || v != true {
		t.Fatalf("a changed archive must be sent, got %v (present=%v)", v, present)
	}
}

// A group answered without the switch (a core that predates it) does not
// offer it on edit: the form cannot know what it would be changing.
func TestRouteFormEditOmitsArchiveTheCoreDidNotReport(t *testing.T) {
	srv, _, _ := archiveRouteCore(t, nil)
	c := newTestClient(t, srv.URL)
	lp := routeEditPane(t.Context(), &Options{Client: c}, coreapi.Route{Address: "team@b.test", DestinationType: "group"}).(*loaderPane)
	built, err := lp.build(t.Context(), c)
	if err != nil {
		t.Fatal(err)
	}
	fp := built.(*formPane)
	fp.setSize(100, 80)
	fp.init()
	if strings.Contains(fp.view(), "Archive") {
		t.Fatalf("no reported switch, no field:\n%s", fp.view())
	}
}

// The Groups screen reads the switch off the enriched listing; the Routes
// screen's group detail reads it off the single-route answer.
func TestGroupsAndRoutesScreensShowArchive(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("type") == "group" {
			_, _ = w.Write([]byte(`{"routes":[{"address":"team@b.test","domain":"b.test",` +
				`"destinationType":"group","mailboxId":null,"webhookUrl":null,"remoteAddress":null,` +
				`"paced":false,"createdAt":1,"posting":"open","memberCount":2,"archive":false}],"nextCursor":""}`))
			return
		}
		if strings.HasSuffix(r.URL.Path, "/members") {
			_, _ = w.Write([]byte(`{"members":[],"nextCursor":""}`))
			return
		}
		_, _ = w.Write([]byte(`{"address":"team@b.test","domain":"b.test","destinationType":"group",` +
			`"mailboxId":null,"webhookUrl":null,"remoteAddress":null,"paced":false,"createdAt":1,` +
			`"posting":"open","memberCount":0,"archive":false}`))
	}))
	defer srv.Close()
	c := newTestClient(t, srv.URL)

	g := groupsDesc()
	rows, _, err := g.fetch(context.Background(), c, "")
	if err != nil {
		t.Fatal(err)
	}
	archiveCol := -1
	for i, col := range g.columns {
		if col.title == "ARCHIVE" {
			archiveCol = i
		}
	}
	if archiveCol < 0 || len(rows[0].cells) != len(g.columns) || rows[0].cells[archiveCol] != "no" {
		t.Fatalf("groups ARCHIVE column: columns=%v cells=%v", g.columns, rows[0].cells)
	}
	if joined := kvString(g.detail(rows[0].item)); !strings.Contains(joined, "archive=no") {
		t.Fatalf("groups detail = %s", joined)
	}

	kvs, err := routesDesc().extra(context.Background(), c, coreapi.Route{Address: "team@b.test", DestinationType: "group"})
	if err != nil {
		t.Fatal(err)
	}
	if joined := kvString(kvs); !strings.Contains(joined, "archive=no") {
		t.Fatalf("routes group detail = %s", joined)
	}

	// Not reported (a core without the switch): a dash, never a guess.
	if got := archiveLabel(nil); got == "yes" || got == "no" {
		t.Fatalf("an unreported switch must not read as a value, got %q", got)
	}
}

func kvString(kvs []kv) string {
	joined := ""
	for _, e := range kvs {
		joined += e.k + "=" + e.v + ";"
	}
	return joined
}

func boolPtr(b bool) *bool { return &b }
