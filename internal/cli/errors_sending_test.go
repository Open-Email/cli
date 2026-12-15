package cli

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/Open-Email/cli/internal/coreapi"
)

// core#1068's refusals, each with the next step its bare code does not say.

func TestSendingModeErrorHints(t *testing.T) {
	const acc = "01JACC0000000000000000000A"
	for _, tc := range []struct {
		ae   *coreapi.APIError
		want []string
	}{
		{&coreapi.APIError{Status: 403, Code: "sending_modes_disabled", Method: "PATCH", Path: "/domains/customer.test"},
			[]string{"--sending-modes true", "system key"}},
		{&coreapi.APIError{Status: 409, Code: "sending_modes_in_use", Method: "PATCH", Path: "/accounts/" + acc},
			[]string{"--bounce default", "--dkim default", "domains list"}},
		{&coreapi.APIError{Status: 400, Code: "invalid_hostname", Method: "PUT", Path: "/accounts/" + acc + "/spf-include"},
			[]string{"hostname", "two labels"}},
		{&coreapi.APIError{Status: 409, Code: "spf_include_in_use", Method: "DELETE", Path: "/accounts/" + acc + "/spf-include"},
			[]string{"bounce mode sender", "--bounce default"}},
		{&coreapi.APIError{Status: 409, Code: "spf_include_required", Method: "PATCH", Path: "/domains/customer.test"},
			[]string{"accounts spf-include set"}},
		{&coreapi.APIError{Status: 400, Code: "dkim_selector_reserved", Method: "POST", Path: "/accounts/" + acc + "/dkim-keys"},
			[]string{"oe1", "oe2", "your own"}},
		{&coreapi.APIError{Status: 409, Code: "dkim_key_limit_reached", Method: "POST", Path: "/accounts/" + acc + "/dkim-keys", Extra: map[string]any{"limit": float64(50)}},
			[]string{"50", "accounts dkim-keys delete"}},
		{&coreapi.APIError{Status: 503, Code: "dkim_not_configured", Method: "POST", Path: "/accounts/" + acc + "/dkim-keys"},
			[]string{"nothing was stored", "operator"}},
		{&coreapi.APIError{Status: 409, Code: "dkim_key_in_use", Method: "DELETE", Path: "/accounts/" + acc + "/dkim-keys/K"},
			[]string{"--dkim", "ten minutes"}},
		{&coreapi.APIError{Status: 409, Code: "selector_set_limit_reached", Method: "POST", Path: "/accounts/" + acc + "/selector-sets", Extra: map[string]any{"limit": float64(50)}},
			[]string{"50", "accounts selector-sets delete"}},
		{&coreapi.APIError{Status: 409, Code: "selector_set_in_use", Method: "DELETE", Path: "/accounts/" + acc + "/selector-sets/S"},
			[]string{"--dkim", "ten minutes"}},
		{&coreapi.APIError{Status: 400, Code: "dkim_key_unavailable", Method: "POST", Path: "/domains"},
			[]string{"accounts dkim-keys list"}},
		{&coreapi.APIError{Status: 400, Code: "selector_set_unavailable", Method: "POST", Path: "/domains"},
			[]string{"accounts selector-sets list"}},
		{&coreapi.APIError{Status: 400, Code: "alias_sending_modes_exclusive", Method: "PATCH", Path: "/domains/customer.test"},
			[]string{"two", "domains update"}},
		{&coreapi.APIError{Status: 409, Code: "sending_records_not_live", Method: "PATCH", Path: "/domains/customer.test"},
			[]string{"publish", "domains dns customer.test"}},
		{&coreapi.APIError{Status: 409, Code: "domain_transition_in_progress", Method: "PATCH", Path: "/domains/customer.test"},
			[]string{"nothing was written", "again"}},
		{&coreapi.APIError{Status: 403, Code: "credential_rights", Method: "POST", Path: "/accounts/" + acc + "/selector-sets", Extra: map[string]any{"required": "unrestricted"}},
			[]string{"without rights", "keys create"}},
		// The DNS check budget, on each route that spends it.
		{&coreapi.APIError{Status: 429, Code: "rate_limited", Method: "GET", Path: "/accounts/" + acc + "/sending-health"},
			[]string{"DNS check budget", "minute"}},
		{&coreapi.APIError{Status: 429, Code: "rate_limited", Method: "PATCH", Path: "/domains/customer.test"},
			[]string{"DNS check budget", "minute"}},
		{&coreapi.APIError{Status: 429, Code: "rate_limited", Method: "POST", Path: "/domains/customer.test/dns/check"},
			[]string{"DNS check budget", "minute"}},
		// A domain-scoped key on /domains: it may ask for the default modes
		// only, which the account-wide hint does not say.
		{&coreapi.APIError{Status: 403, Code: "account_credentials_required", Method: "PATCH", Path: "/domains/customer.test"},
			[]string{"default", "unrestricted"}},
		// The same code on a create also means the domain is outside the
		// key's scope, with no mode asked for: the hint names both causes.
		{&coreapi.APIError{Status: 403, Code: "account_credentials_required", Method: "POST", Path: "/domains"},
			[]string{"outside", "scope", "default", "unrestricted"}},
		// On a create core may have written the domain before the advance
		// lost its race: a re-run advances it.
		{&coreapi.APIError{Status: 409, Code: "domain_transition_in_progress", Method: "POST", Path: "/domains"},
			[]string{"may already", "again"}},
	} {
		got := errorHint(tc.ae, false)
		if got == "" {
			t.Errorf("%s %s has no hint", tc.ae.Code, tc.ae.Path)
			continue
		}
		for _, want := range tc.want {
			if !strings.Contains(strings.ToLower(got), strings.ToLower(want)) {
				t.Errorf("%s hint %q lacks %q", tc.ae.Code, got, want)
			}
		}
		if strings.Contains(got, " we ") || strings.Contains(got, " our ") {
			t.Errorf("%s hint %q speaks in the first person", tc.ae.Code, got)
		}
	}

	// A create never claims nothing was written: it may have been.
	if h := errorHint(&coreapi.APIError{Status: 409, Code: "domain_transition_in_progress", Method: "POST", Path: "/api/v1/domains"}, false); strings.Contains(h, "nothing was written") {
		t.Errorf("a create's transition says nothing was written: %q", h)
	}

	// The same codes elsewhere keep their old reading.
	if h := errorHint(&coreapi.APIError{Status: 403, Code: "account_credentials_required", Path: "/accounts/" + acc}, false); !strings.Contains(h, "account-wide commands") {
		t.Errorf("account_credentials_required on /accounts lost its hint: %q", h)
	}
	if h := errorHint(&coreapi.APIError{Status: 429, Code: "rate_limited", Method: "POST", Path: "/mailboxes/M/send"}, false); strings.Contains(h, "DNS") {
		t.Errorf("a send's rate limit reads as the DNS budget: %q", h)
	}
	if h := errorHint(&coreapi.APIError{Status: 400, Code: "invalid_hostname", Method: "PUT", Path: "/domains/customer.test/hostnames/mail"}, false); strings.Contains(h, "SPF") {
		t.Errorf("a vanity hostname's refusal reads as the SPF include's: %q", h)
	}
}

func TestInvalidDkimKeyHintNamesTheReason(t *testing.T) {
	for reason, want := range map[string]string{
		"not_pem":          "one PEM block",
		"not_private_key":  "public key",
		"encrypted":        "openssl pkey -in key.pem -out plain.pem",
		"not_rsa":          "RSA",
		"key_size":         "1024 to 4096",
		"malformed_key":    "broken",
		"unsupported_key":  "RSA",
		"inconsistent_key": "disagree",
	} {
		h := errorHint(&coreapi.APIError{Status: 400, Code: "invalid_dkim_key", Extra: map[string]any{"reason": reason}}, false)
		if !strings.Contains(h, want) {
			t.Errorf("reason %s: hint %q lacks %q", reason, h, want)
		}
	}
}

// 409 sending_records_not_live carries the changed modes' records as the
// live check found them. Detail() would print them as a Go map dump; the
// update renders them as the DNS table instead, and in --json emits
// {"error", "records"} on stdout, the shape create uses for its own refusal.
const notLiveBody = `{"error":"sending_records_not_live","records":[` +
	`{"kind":"dkim","type":"CNAME","name":"gm0._domainkey.customer.test","value":"gm0._domainkey.provider.test",` +
	`"reaches":"oe1.dkim.platform.test","purpose":"Leads to oe1.","required":true,"ok":false,"found":["gm0._domainkey.provider.test"]},` +
	`{"kind":"spf","type":"TXT","name":"customer.test","value":"v=spf1 include:spf.provider.test ~all",` +
	`"purpose":"Add the include to the SPF record you already publish.","required":true,"ok":false,"found":[]}]}`

func TestSendingRecordsNotLiveRendersTheRecords(t *testing.T) {
	srv, _ := fakeMxHostCore(t, http.StatusConflict, notLiveBody)
	a, out, errb := bufferedApp(srv.URL, false)
	err := runCmd(newDomainUpdateCmd(a), "customer.test", "--bounce", "sender", "--dkim", "set:"+modeSet)
	if err == nil {
		t.Fatal("a refused update must fail")
	}
	if err.Error() != "" {
		t.Errorf("the refusal is already rendered; the error must be silent: %q", err)
	}
	s := out.String()
	for _, w := range []string{"gm0._domainkey.customer.test", "must reach oe1.dkim.platform.test", "customer.test", "Add the include"} {
		if !strings.Contains(s, w) {
			t.Errorf("rendered refusal lacks %q:\n%s", w, s)
		}
	}
	if strings.Contains(s+errb.String(), "map[") {
		t.Errorf("records printed as a Go map:\n%s%s", s, errb.String())
	}
	if !strings.Contains(errb.String(), "nothing was changed") {
		t.Errorf("stderr must say nothing changed: %s", errb.String())
	}

	srv, _ = fakeMxHostCore(t, http.StatusConflict, notLiveBody)
	a, out, _ = bufferedApp(srv.URL, true)
	if err := runCmd(newDomainUpdateCmd(a), "customer.test", "--dkim", "set:"+modeSet); err == nil {
		t.Fatal("a refused update must fail in --json too")
	}
	var got struct {
		Error   string           `json:"error"`
		Records []map[string]any `json:"records"`
	}
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatalf("--json refusal is not JSON: %v\n%s", err, out.String())
	}
	if got.Error != "sending_records_not_live" || len(got.Records) != 2 || got.Records[0]["reaches"] != "oe1.dkim.platform.test" {
		t.Errorf("--json refusal = %s", out.String())
	}
}
