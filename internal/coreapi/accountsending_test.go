package coreapi

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
)

// The account half of core#1068's sending modes: the SPF include, the
// account's own DKIM keys, its selector sets, and the sending-health reading.
// These pin the method, path and body of each call, which calls may be
// replayed after a 503, and that the reading's absent verdicts stay absent.

type sendingCall struct {
	method, path string
	body         map[string]any
}

func fakeSendingCore(t *testing.T, status int, answer string) (*httptest.Server, *[]sendingCall) {
	t.Helper()
	var mu sync.Mutex
	calls := []sendingCall{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var body map[string]any
		_ = json.Unmarshal(raw, &body)
		mu.Lock()
		calls = append(calls, sendingCall{r.Method, r.URL.EscapedPath(), body})
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(answer))
	}))
	t.Cleanup(srv.Close)
	return srv, &calls
}

const keyAnswer = `{"id":"01JKEY0000000000000000000A","selector":"s2026","bits":2048,` +
	`"publicKey":"MIIBIjAN","publicTxt":"v=DKIM1; k=rsa; p=MIIBIjAN","createdAt":1765800000}`
const setAnswer = `{"id":"01JSET0000000000000000000A","target":"provider.test",` +
	`"aliases":{"oe1":"gm0","oe2":"gm1"},"createdAt":1765800000}`

func TestAccountSendingModeCallsHitCoreRoutes(t *testing.T) {
	ctx := context.Background()
	const acc = "01JACC0000000000000000000A"
	cases := []struct {
		name     string
		answer   string
		call     func(c *Client) error
		method   string
		path     string
		wantBody map[string]any
	}{
		{"set include", `{"spfInclude":"spf.provider.test"}`, func(c *Client) error {
			got, err := c.SetAccountSpfInclude(ctx, acc, "spf.provider.test")
			if err == nil && (got.SpfInclude == nil || *got.SpfInclude != "spf.provider.test") {
				t.Errorf("set include decoded %+v", got)
			}
			return err
		}, "PUT", "/api/v1/accounts/" + acc + "/spf-include", map[string]any{"spfInclude": "spf.provider.test"}},
		{"clear include", `{"spfInclude":null}`, func(c *Client) error {
			got, err := c.ClearAccountSpfInclude(ctx, acc)
			if err == nil && got.SpfInclude != nil {
				t.Errorf("clear include decoded %v", *got.SpfInclude)
			}
			return err
		}, "DELETE", "/api/v1/accounts/" + acc + "/spf-include", nil},
		{"sending health", `{"checkedAt":1765800000,"spfInclude":null,"selectorSets":[]}`, func(c *Client) error {
			h, raw, err := c.GetAccountSendingHealth(ctx, acc)
			if err == nil && (h.CheckedAt != 1765800000 || h.SpfInclude != nil || len(raw) == 0) {
				t.Errorf("health decoded %+v raw %q", h, raw)
			}
			return err
		}, "GET", "/api/v1/accounts/" + acc + "/sending-health", nil},
		{"import key", keyAnswer, func(c *Client) error {
			k, err := c.CreateAccountDkimKey(ctx, acc, "s2026", "-----BEGIN PRIVATE KEY-----\nAAAA\n-----END PRIVATE KEY-----\n")
			if err == nil && (k.ID != "01JKEY0000000000000000000A" || k.Bits != 2048) {
				t.Errorf("key decoded %+v", k)
			}
			return err
		}, "POST", "/api/v1/accounts/" + acc + "/dkim-keys", map[string]any{
			"selector": "s2026", "privateKey": "-----BEGIN PRIVATE KEY-----\nAAAA\n-----END PRIVATE KEY-----\n",
		}},
		{"list keys", `{"dkimKeys":[` + keyAnswer + `]}`, func(c *Client) error {
			ks, err := c.ListAccountDkimKeys(ctx, acc)
			if err == nil && len(ks) != 1 {
				t.Errorf("keys decoded %+v", ks)
			}
			return err
		}, "GET", "/api/v1/accounts/" + acc + "/dkim-keys", nil},
		{"get key", keyAnswer, func(c *Client) error {
			_, err := c.GetAccountDkimKey(ctx, acc, "01JKEY0000000000000000000A")
			return err
		}, "GET", "/api/v1/accounts/" + acc + "/dkim-keys/01JKEY0000000000000000000A", nil},
		{"delete key", `{"deleted":true}`, func(c *Client) error {
			return c.DeleteAccountDkimKey(ctx, acc, "01JKEY0000000000000000000A")
		}, "DELETE", "/api/v1/accounts/" + acc + "/dkim-keys/01JKEY0000000000000000000A", nil},
		{"create set", setAnswer, func(c *Client) error {
			s, err := c.CreateAccountSelectorSet(ctx, acc, "provider.test", "gm0", "gm1")
			if err == nil && (s.Aliases.OE1 != "gm0" || s.Aliases.OE2 != "gm1") {
				t.Errorf("set decoded %+v", s)
			}
			return err
		}, "POST", "/api/v1/accounts/" + acc + "/selector-sets", map[string]any{
			"target": "provider.test", "aliases": map[string]any{"oe1": "gm0", "oe2": "gm1"},
		}},
		{"list sets", `{"selectorSets":[` + setAnswer + `]}`, func(c *Client) error {
			ss, err := c.ListAccountSelectorSets(ctx, acc)
			if err == nil && len(ss) != 1 {
				t.Errorf("sets decoded %+v", ss)
			}
			return err
		}, "GET", "/api/v1/accounts/" + acc + "/selector-sets", nil},
		{"get set", setAnswer, func(c *Client) error {
			_, err := c.GetAccountSelectorSet(ctx, acc, "01JSET0000000000000000000A")
			return err
		}, "GET", "/api/v1/accounts/" + acc + "/selector-sets/01JSET0000000000000000000A", nil},
		{"delete set", `{"deleted":true}`, func(c *Client) error {
			return c.DeleteAccountSelectorSet(ctx, acc, "01JSET0000000000000000000A")
		}, "DELETE", "/api/v1/accounts/" + acc + "/selector-sets/01JSET0000000000000000000A", nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv, calls := fakeSendingCore(t, 200, tc.answer)
			if err := tc.call(testClient(t, srv.URL)); err != nil {
				t.Fatalf("call: %v", err)
			}
			if len(*calls) != 1 {
				t.Fatalf("calls = %d; want 1", len(*calls))
			}
			got := (*calls)[0]
			if got.method != tc.method || got.path != tc.path {
				t.Errorf("%s %s; want %s %s", got.method, got.path, tc.method, tc.path)
			}
			if tc.wantBody == nil {
				if got.body != nil {
					t.Errorf("body %v; want none", got.body)
				}
				return
			}
			wb, _ := json.Marshal(tc.wantBody)
			gb, _ := json.Marshal(got.body)
			if string(wb) != string(gb) {
				t.Errorf("body %s; want %s", gb, wb)
			}
		})
	}
}

// Core accepts duplicates for both creates (two keys may share a selector,
// two sets may hold the same target and aliases), so a POST replayed after an
// edge 503 that core had already committed would mint a silent second key or
// set. Neither is retried. The include PUT replays to the same state and is.
func TestAccountSendingModeRetries(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name  string
		call  func(c *Client) error
		tries int32
	}{
		{"import key", func(c *Client) error {
			_, err := c.CreateAccountDkimKey(ctx, "ACC", "s1", "pem")
			return err
		}, 1},
		{"create set", func(c *Client) error {
			_, err := c.CreateAccountSelectorSet(ctx, "ACC", "provider.test", "gm0", "gm1")
			return err
		}, 1},
		{"set include", func(c *Client) error {
			_, err := c.SetAccountSpfInclude(ctx, "ACC", "spf.provider.test")
			return err
		}, 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var n int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				atomic.AddInt32(&n, 1)
				w.WriteHeader(503)
				_, _ = w.Write([]byte(`{"error":"temporary_failure"}`))
			}))
			defer srv.Close()
			if err := tc.call(testClient(t, srv.URL)); Status(err) != 503 {
				t.Fatalf("want 503, got %v", err)
			}
			if got := atomic.LoadInt32(&n); got < tc.tries || (tc.tries == 1 && got != 1) {
				t.Fatalf("attempts = %d; want %d", got, tc.tries)
			}
		})
	}
}

// The reading reports "unknown" by leaving ok out, which is not false; and a
// missing include is null, not an empty object. Both must survive the typed
// decode for the human view, which reads them.
func TestSendingHealthKeepsAbsentVerdicts(t *testing.T) {
	var h SendingHealth
	body := `{"checkedAt":1,"spfInclude":{"name":"spf.provider.test","type":"TXT",` +
		`"expected":"include:spf.platform.test","found":[]},"selectorSets":[{"id":"S","target":"provider.test",` +
		`"aliases":[{"selector":"oe1","alias":"gm0","name":"gm0._domainkey.provider.test","found":[]}]}]}`
	if err := json.Unmarshal([]byte(body), &h); err != nil {
		t.Fatal(err)
	}
	if h.SpfInclude == nil || h.SpfInclude.OK != nil {
		t.Errorf("spfInclude.ok absent must stay nil: %+v", h.SpfInclude)
	}
	a := h.SelectorSets[0].Aliases[0]
	if a.OK != nil || a.Reaches != "" {
		t.Errorf("alias ok/reaches absent must stay absent: %+v", a)
	}
}

// PATCH /domains answers 409 sending_records_not_live with the changed
// modes' records as the live check found them. The helper pulls them out the
// way VerificationRecord pulls the ownership record, reaches and all.
func TestSendingRecordsNotLiveCarriesTheRecords(t *testing.T) {
	srv, _ := fakeSendingCore(t, 409, `{"error":"sending_records_not_live","records":[`+
		`{"kind":"dkim","type":"CNAME","name":"gm0._domainkey.customer.test","value":"gm0._domainkey.provider.test",`+
		`"reaches":"oe1.dkim.platform.test","purpose":"p","required":true,"ok":false,"found":["x.test"]}]}`)
	_, err := testClient(t, srv.URL).UpdateDomain(context.Background(), "customer.test", map[string]any{"dkim": "default"})
	recs, ok := SendingRecordsNotLive(err)
	if !ok || len(recs) != 1 {
		t.Fatalf("records = %v (ok %v) from %v", recs, ok, err)
	}
	if recs[0].Reaches != "oe1.dkim.platform.test" || recs[0].OK == nil || *recs[0].OK || recs[0].Found[0] != "x.test" {
		t.Errorf("record decoded %+v", recs[0])
	}
	if _, ok := SendingRecordsNotLive(&APIError{Status: 409, Code: "domain_transition_in_progress"}); ok {
		t.Error("another 409 read as sending_records_not_live")
	}
}
