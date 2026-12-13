package coreapi

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

// A domain's mxHost (core#1068) is the vanity MX hostname another domain of
// the same account claims, which this domain's MX guidance points at. Core
// always sends the key, as a string or as null; null is "none", the platform
// MX, and it has to survive a decode as nil rather than fail it.
func TestDomainDecodesMxHostStringAndNull(t *testing.T) {
	var set Domain
	if err := json.Unmarshal([]byte(`{"domain":"customer.test","mxHost":"mx.provider.test"}`), &set); err != nil {
		t.Fatalf("decode a set mxHost: %v", err)
	}
	if set.MxHost == nil || *set.MxHost != "mx.provider.test" {
		t.Fatalf("mxHost = %v; want mx.provider.test", set.MxHost)
	}

	var none Domain
	if err := json.Unmarshal([]byte(`{"domain":"customer.test","mxHost":null}`), &none); err != nil {
		t.Fatalf("decode a null mxHost: %v", err)
	}
	if none.MxHost != nil {
		t.Fatalf("null mxHost decoded as %q; want nil", *none.MxHost)
	}

	// --json re-encodes the decoded struct, so the key must come back out
	// whatever its value: a set host as itself, none as an explicit null.
	for _, tc := range []struct {
		d    Domain
		want any
	}{{set, "mx.provider.test"}, {none, nil}} {
		raw, err := json.Marshal(tc.d)
		if err != nil {
			t.Fatal(err)
		}
		var m map[string]any
		if err := json.Unmarshal(raw, &m); err != nil {
			t.Fatal(err)
		}
		got, present := m["mxHost"]
		if !present || got != tc.want {
			t.Fatalf("re-encoded mxHost = %v (present=%v); want %v", got, present, tc.want)
		}
	}
}

// POST /domains takes mxHost as an optional string. Unset, the key stays off
// the wire: the body is strict, and a re-POST (the onboarding loop) must not
// start asserting a value nobody chose.
func TestCreateDomainSendsMxHostOnlyWhenSet(t *testing.T) {
	var body map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		body = map[string]any{}
		_ = json.Unmarshal(raw, &body)
		_, _ = w.Write([]byte(`{"domain":"customer.test","mxHost":"mx.provider.test","sendOnly":true,"records":[]}`))
	}))
	defer srv.Close()
	c := testClient(t, srv.URL)

	host := "mx.provider.test"
	sendOnly := true
	d, _, err := c.CreateDomain(context.Background(), DomainCreateInput{Domain: "customer.test", MxHost: &host, SendOnly: &sendOnly})
	if err != nil {
		t.Fatal(err)
	}
	if got := body["mxHost"]; got != "mx.provider.test" {
		t.Fatalf("mxHost on the wire = %v; want mx.provider.test", got)
	}
	if got := body["sendOnly"]; got != true {
		t.Fatalf("sendOnly on the wire = %v; want true beside mxHost", got)
	}
	if d.MxHost == nil || *d.MxHost != "mx.provider.test" {
		t.Fatalf("created domain mxHost = %v", d.MxHost)
	}

	if _, _, err := c.CreateDomain(context.Background(), DomainCreateInput{Domain: "customer.test"}); err != nil {
		t.Fatal(err)
	}
	if _, present := body["mxHost"]; present {
		t.Fatalf("mxHost sent without being set: %v", body)
	}
}
