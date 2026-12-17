package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/spf13/cobra"

	"github.com/Open-Email/cli/internal/coreapi"
)

// A domain's mxHost (core#1068) points its MX guidance at the vanity MX
// hostname ANOTHER domain of the same account claims: a provider running one
// MX name for all its customers (mx.provider.com, the mx slot of a domain it
// holds) names it on each customer domain. These pin what goes on the wire for
// each flag, what the CLI refuses before asking, and where the value shows.

// mxHostCore is a fake core that counts requests and records the last body,
// answering every one with the given status and body.
type mxHostCore struct {
	mu    sync.Mutex
	calls int
	body  map[string]any
	raw   string
}

func fakeMxHostCore(t *testing.T, status int, answer string) (*httptest.Server, *mxHostCore) {
	t.Helper()
	rec := &mxHostCore{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		rec.mu.Lock()
		rec.calls++
		rec.raw = string(raw)
		rec.body = map[string]any{}
		_ = json.Unmarshal(raw, &rec.body)
		rec.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(answer))
	}))
	t.Cleanup(srv.Close)
	return srv, rec
}

const mxHostDomainAnswer = `{"domain":"customer.test","enabled":true,"sendOnly":true,"sendVerified":false,"sendHold":null,"aliasOf":null,"mxHost":"mx.provider.test","sending":false,"receiving":false,"records":[]}`

// bufferedApp is domainTestApp with stdout and stderr captured.
func bufferedApp(baseURL string, jsonMode bool) (*app, *bytes.Buffer, *bytes.Buffer) {
	var out, errb bytes.Buffer
	a := domainTestApp(baseURL)
	a.out = &Printer{json: jsonMode, out: &out, err: &errb}
	return a, &out, &errb
}

func runCmd(cmd *cobra.Command, args ...string) error {
	cmd.SetArgs(args)
	cmd.SilenceUsage, cmd.SilenceErrors = true, true
	return cmd.Execute()
}

// The gomailify shape: a customer domain created send-only with the provider's
// shared MX name. Both keys go on the wire, mxHost exactly as typed (core
// stores it lowercase without a trailing dot, so the CLI does not).
func TestDomainCreateMxHostBesideSendOnly(t *testing.T) {
	srv, rec := fakeMxHostCore(t, http.StatusOK, mxHostDomainAnswer)
	a, _, _ := bufferedApp(srv.URL, false)
	if err := runCmd(newDomainCreateCmd(a), "customer.test", "--mx-host", "mx.provider.test", "--send-only"); err != nil {
		t.Fatalf("create --mx-host --send-only: %v", err)
	}
	if got := rec.body["mxHost"]; got != "mx.provider.test" {
		t.Fatalf("mxHost = %v; want mx.provider.test (body %s)", got, rec.raw)
	}
	if got := rec.body["sendOnly"]; got != true {
		t.Fatalf("sendOnly = %v; want true beside mxHost (body %s)", got, rec.raw)
	}
}

// Without the flag nothing is asserted: a re-run of create is the onboarding
// advance, and core proves a re-run with the mxHost the domain already stores.
func TestDomainCreateOmitsMxHostByDefault(t *testing.T) {
	srv, rec := fakeMxHostCore(t, http.StatusOK, mxHostDomainAnswer)
	a, _, _ := bufferedApp(srv.URL, false)
	if err := runCmd(newDomainCreateCmd(a), "customer.test"); err != nil {
		t.Fatalf("create: %v", err)
	}
	if _, present := rec.body["mxHost"]; present {
		t.Fatalf("mxHost sent without --mx-host: %s", rec.raw)
	}
}

// An empty --mx-host on create has no meaning (there is nothing to clear on a
// domain being created), so it is a usage error and nothing is sent.
func TestDomainCreateRefusesEmptyMxHost(t *testing.T) {
	srv, rec := fakeMxHostCore(t, http.StatusOK, mxHostDomainAnswer)
	a, _, _ := bufferedApp(srv.URL, false)
	err := runCmd(newDomainCreateCmd(a), "customer.test", "--mx-host", "")
	var ee *ExitError
	if !errors.As(err, &ee) || ee.Code != 2 {
		t.Fatalf("want a usage error, got %v", err)
	}
	if !strings.Contains(err.Error(), "--mx-host") {
		t.Fatalf("usage error does not name the flag: %v", err)
	}
	if rec.calls != 0 {
		t.Fatalf("a refused flag still reached core (%d requests)", rec.calls)
	}
}

// With --mx-host the refusal has a second way out, and the customer of a
// provider will take that one: core keeps the TXT as the refusal's record, so
// the CLI says the MX route itself, naming the host that was typed.
func TestDomainCreateNotVerifiedNamesTheMXRoute(t *testing.T) {
	refusal := `{"error":"domain_not_verified","record":{"kind":"ownership","type":"TXT","name":"_openemail.customer.test","value":"openemail-verification=abc","purpose":"Prove you control this domain","required":true}}`

	srv, _ := fakeMxHostCore(t, http.StatusBadRequest, refusal)
	a, out, _ := bufferedApp(srv.URL, false)
	err := runCmd(newDomainCreateCmd(a), "customer.test", "--mx-host", "mx.provider.test")
	if !errors.Is(err, errSilent) {
		t.Fatalf("want the rendered refusal (errSilent), got %v", err)
	}
	got := out.String()
	// One MX record naming the host is enough (core ea47252d7): a backup MX
	// of the customer's own beside it does not stop the proof.
	for _, want := range []string{"_openemail.customer.test", "an MX record of customer.test already names mx.provider.test", "Keep the current mail routing in place"} {
		if !strings.Contains(got, want) {
			t.Fatalf("refusal output lacks %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "every MX record") {
		t.Fatalf("refusal output still asks for every MX record:\n%s", got)
	}

	// Without the flag the CLI knows no hostname, so it offers none.
	srv, _ = fakeMxHostCore(t, http.StatusBadRequest, refusal)
	a, out, _ = bufferedApp(srv.URL, false)
	if err := runCmd(newDomainCreateCmd(a), "customer.test"); !errors.Is(err, errSilent) {
		t.Fatalf("want the rendered refusal (errSilent), got %v", err)
	}
	if strings.Contains(out.String(), "MX record of customer.test") {
		t.Fatalf("MX route offered with no --mx-host:\n%s", out.String())
	}
}

// With --dkim set:<id> the refusal has a third way out (core ea47252d7): one
// of the set's aliases at the domain, published as a CNAME to the same alias
// under the set's target. The CLI knows only the id it was given, so it names
// the route by the set; with a key, or no --dkim, it offers nothing.
func TestDomainCreateNotVerifiedNamesTheDKIMRoute(t *testing.T) {
	refusal := `{"error":"domain_not_verified","record":{"kind":"ownership","type":"TXT","name":"_openemail.customer.test","value":"openemail-verification=abc","purpose":"Prove you control this domain","required":true}}`

	srv, _ := fakeMxHostCore(t, http.StatusBadRequest, refusal)
	a, out, _ := bufferedApp(srv.URL, false)
	err := runCmd(newDomainCreateCmd(a), "customer.test", "--dkim", "set:01HZY3B1G1Q2W3E4R5T6Y7V8Z9")
	if !errors.Is(err, errSilent) {
		t.Fatalf("want the rendered refusal (errSilent), got %v", err)
	}
	got := out.String()
	for _, want := range []string{"_openemail.customer.test", "selector set 01HZY3B1G1Q2W3E4R5T6Y7V8Z9", "customer.test as a CNAME to the same alias under the set's target", "proven by its own TXT record", "Keep the current mail routing in place"} {
		if !strings.Contains(got, want) {
			t.Fatalf("refusal output lacks %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "MX record of customer.test") {
		t.Fatalf("MX route offered with no --mx-host:\n%s", got)
	}

	for _, args := range [][]string{{"customer.test", "--dkim", "key:01HZY3B1G1Q2W3E4R5T6Y7V8ZA"}, {"customer.test", "--dkim", "default"}} {
		srv, _ = fakeMxHostCore(t, http.StatusBadRequest, refusal)
		a, out, _ = bufferedApp(srv.URL, false)
		if err := runCmd(newDomainCreateCmd(a), args...); !errors.Is(err, errSilent) {
			t.Fatalf("%v: want the rendered refusal (errSilent), got %v", args, err)
		}
		if strings.Contains(out.String(), "selector set") {
			t.Fatalf("%v: DKIM route offered without a selector set:\n%s", args, out.String())
		}
	}
}

// update --mx-host sets it, --clear-mx-host sends an explicit null, and each
// patch carries that one key and nothing else.
func TestDomainUpdateMxHostSetsAndClears(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want any
	}{
		{[]string{"customer.test", "--mx-host", "mx.provider.test"}, "mx.provider.test"},
		{[]string{"customer.test", "--clear-mx-host"}, nil},
	} {
		srv, rec := fakeMxHostCore(t, http.StatusOK, mxHostDomainAnswer)
		a, _, _ := bufferedApp(srv.URL, false)
		if err := runCmd(newDomainUpdateCmd(a), tc.args...); err != nil {
			t.Fatalf("update %v: %v", tc.args, err)
		}
		got, present := rec.body["mxHost"]
		if !present || got != tc.want {
			t.Fatalf("update %v: mxHost = %v (present=%v); want %v (body %s)", tc.args, got, present, tc.want, rec.raw)
		}
		if len(rec.body) != 1 {
			t.Fatalf("update %v: patch carries more than mxHost: %s", tc.args, rec.raw)
		}
	}
}

// The combinations with no single meaning are refused before anything is
// sent. Core answers a body that makes the domain an alias AND carries mxHost
// (a value or null) with 400 alias_mx_host_exclusive; the CLI says so first.
func TestDomainUpdateMxHostRefusesConflicts(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"customer.test", "--mx-host", ""}, "--clear-mx-host"},
		{[]string{"customer.test", "--mx-host", "mx.provider.test", "--clear-mx-host"}, "mutually exclusive"},
		{[]string{"customer.test", "--alias-of", "canonical.test", "--mx-host", "mx.provider.test"}, "two updates"},
		{[]string{"customer.test", "--alias-of", "canonical.test", "--clear-mx-host"}, "two updates"},
	} {
		srv, rec := fakeMxHostCore(t, http.StatusOK, mxHostDomainAnswer)
		a, _, _ := bufferedApp(srv.URL, false)
		err := runCmd(newDomainUpdateCmd(a), tc.args...)
		var ee *ExitError
		if !errors.As(err, &ee) || ee.Code != 2 {
			t.Fatalf("update %v: want a usage error, got %v", tc.args, err)
		}
		if !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("update %v: error %q lacks %q", tc.args, err, tc.want)
		}
		if rec.calls != 0 {
			t.Fatalf("update %v: a refused combination still reached core", tc.args)
		}
	}

	// Un-aliasing is not making an alias: core takes aliasOf null beside
	// mxHost, so the CLI does too.
	srv, rec := fakeMxHostCore(t, http.StatusOK, mxHostDomainAnswer)
	a, _, _ := bufferedApp(srv.URL, false)
	if err := runCmd(newDomainUpdateCmd(a), "customer.test", "--clear-alias", "--mx-host", "mx.provider.test"); err != nil {
		t.Fatalf("update --clear-alias --mx-host: %v", err)
	}
	if v, ok := rec.body["aliasOf"]; !ok || v != nil {
		t.Fatalf("aliasOf = %v (present=%v); want null (body %s)", v, ok, rec.raw)
	}
	if rec.body["mxHost"] != "mx.provider.test" {
		t.Fatalf("mxHost = %v; want mx.provider.test (body %s)", rec.body["mxHost"], rec.raw)
	}
}

// `get` names the MX host, and on a send-only domain says why it is not asked
// for yet rather than leaving a host beside "no MX" unexplained.
func TestPrintDomainShowsMxHost(t *testing.T) {
	render := func(d *coreapi.Domain) string {
		var buf bytes.Buffer
		printDomain(&buf, newPrinter(false, true), d)
		return buf.String()
	}
	host := "mx.provider.test"

	got := render(&coreapi.Domain{Domain: "customer.test", Enabled: true, Receiving: true, MxHost: &host})
	if !strings.Contains(got, "MX host") || !strings.Contains(got, host) {
		t.Fatalf("MX host row missing:\n%s", got)
	}
	if strings.Contains(got, "send-only") {
		t.Fatalf("a receiving domain's MX host carries the send-only note:\n%s", got)
	}

	got = render(&coreapi.Domain{Domain: "customer.test", Enabled: true, SendOnly: true, MxHost: &host})
	if !strings.Contains(got, host) || !strings.Contains(got, "no MX record is asked for while send-only") {
		t.Fatalf("send-only MX host not explained:\n%s", got)
	}

	got = render(&coreapi.Domain{Domain: "customer.test", Enabled: true, Receiving: true})
	if !strings.Contains(got, "MX host") {
		t.Fatalf("MX host row missing for a domain without one:\n%s", got)
	}
}

// `list` gains an MX HOST column (the place to find which domains name a
// hostname before releasing it), and --json carries the key on every row,
// null included.
func TestDomainListShowsMxHost(t *testing.T) {
	page := `{"domains":[` +
		`{"domain":"customer.test","enabled":true,"aliasOf":null,"mxHost":"mx.provider.test"},` +
		`{"domain":"provider.test","enabled":true,"aliasOf":null,"mxHost":null}` +
		`],"nextCursor":null}`

	srv, _ := fakeMxHostCore(t, http.StatusOK, page)
	a, out, _ := bufferedApp(srv.URL, false)
	if err := runCmd(newDomainListCmd(a)); err != nil {
		t.Fatalf("list: %v", err)
	}
	table := out.String()
	if !strings.Contains(table, "MX HOST") || !strings.Contains(table, "mx.provider.test") {
		t.Fatalf("MX HOST column missing:\n%s", table)
	}

	srv, _ = fakeMxHostCore(t, http.StatusOK, page)
	a, out, _ = bufferedApp(srv.URL, true)
	if err := runCmd(newDomainListCmd(a)); err != nil {
		t.Fatalf("list --json: %v", err)
	}
	var got struct {
		Domains []map[string]any `json:"domains"`
	}
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatalf("list --json is not JSON: %v\n%s", err, out.String())
	}
	if len(got.Domains) != 2 {
		t.Fatalf("want 2 domains, got %d", len(got.Domains))
	}
	if v, ok := got.Domains[0]["mxHost"]; !ok || v != "mx.provider.test" {
		t.Fatalf("row 0 mxHost = %v (present=%v)", v, ok)
	}
	if v, ok := got.Domains[1]["mxHost"]; !ok || v != nil {
		t.Fatalf("row 1 mxHost = %v (present=%v); want an explicit null", v, ok)
	}
}

// Each of core#1068's refusals has a next step a user cannot read off the bare
// code, and where the refused domain is in the path the hint names it.
func TestMxHostErrorHints(t *testing.T) {
	for _, tc := range []struct {
		ae   *coreapi.APIError
		want []string
	}{
		{&coreapi.APIError{Status: 400, Code: "mx_host_unavailable", Method: "POST", Path: "/domains"},
			[]string{"another domain", "domains hostnames set"}},
		{&coreapi.APIError{Status: 400, Code: "alias_mx_host_exclusive", Method: "PATCH", Path: "/domains/customer.test"},
			[]string{"two", "domains update"}},
		{&coreapi.APIError{Status: 409, Code: "domain_has_mx_hostname", Method: "PATCH", Path: "/domains/customer.test"},
			[]string{"domains hostnames delete customer.test mx"}},
		{&coreapi.APIError{Status: 409, Code: "domain_uses_mx_host", Method: "PUT", Path: "/domains/customer.test/hostnames/mx"},
			[]string{"domains update customer.test --clear-mx-host"}},
		{&coreapi.APIError{Status: 409, Code: "hostname_in_use", Method: "DELETE", Path: "/domains/provider.test/hostnames/mx"},
			[]string{"--clear-mx-host", "domains list"}},
	} {
		got := errorHint(tc.ae, false)
		if got == "" {
			t.Fatalf("%s has no hint", tc.ae.Code)
		}
		for _, want := range tc.want {
			if !strings.Contains(strings.ToLower(got), strings.ToLower(want)) {
				t.Fatalf("%s hint %q lacks %q", tc.ae.Code, got, want)
			}
		}
		if strings.Contains(got, " we ") || strings.Contains(got, " our ") {
			t.Fatalf("%s hint %q speaks in the first person", tc.ae.Code, got)
		}
	}
}

// On a re-POST core still judges the body's mxHost (mx_host_unavailable comes
// before the domain is looked up) and proves control with it, falling back to
// the stored one only when the body names none; only the stored value is left
// alone. Help that calls the flag "ignored" on a re-run sends a customer who
// typed a different host to read the proof as the stored one's.
func TestDomainCreateMxHostHelpSaysAReRunStillProvesWithIt(t *testing.T) {
	cmd := newDomainCreateCmd(&app{})
	usage := cmd.Flags().Lookup("mx-host").Usage
	if strings.Contains(strings.ToLower(usage), "ignored") {
		t.Fatalf("--mx-host usage calls the flag ignored on a re-run:\n%s", usage)
	}
	for _, want := range []string{"still checked", "prove control", "never stored", "domains update --mx-host"} {
		if !strings.Contains(usage, want) {
			t.Fatalf("--mx-host usage lacks %q:\n%s", want, usage)
		}
	}
	if !strings.Contains(cmd.Long, "A re-run without --mx-host proves with the hostname the domain stores.") {
		t.Fatalf("create help does not limit the stored-hostname proof to a re-run without the flag:\n%s", cmd.Long)
	}
	if !strings.Contains(cmd.Long, "when an MX record names the hostname") || strings.Contains(cmd.Long, "every MX record") {
		t.Fatalf("create help does not say one MX record naming the hostname is enough:\n%s", cmd.Long)
	}
	if strings.Contains(usage, "all name it") || !strings.Contains(usage, "an existing MX record naming it") {
		t.Fatalf("--mx-host usage does not say one MX record naming it is enough:\n%s", usage)
	}
	if !strings.Contains(cmd.Long, "With --dkim set:<id>, one of the set's aliases") {
		t.Fatalf("create help does not name the DKIM proof:\n%s", cmd.Long)
	}
	if strings.Contains(cmd.Long, "Re-runs prove with the hostname the domain stores.") {
		t.Fatalf("create help still says every re-run proves with the stored hostname:\n%s", cmd.Long)
	}
}

// While the vanity MX hostname's claim is pending, core offers it as the MX
// record's value and counts ONLY the accept values live, saying so in the
// record's purpose. The row then names exactly what the customer published
// beside LIVE=no, so the renderer has to print why, on both surfaces that show
// it: `domains dns` and create's "Still to publish".
func TestPrintDNSRecordsSaysAPendingVanityMXCountsOnlyThePlatformHost(t *testing.T) {
	const note = "mx.provider.test is not verified yet, so until it is only mx.open.email counts as live"
	records := []coreapi.DNSRecordCheck{
		{DNSRecord: coreapi.DNSRecord{
			Kind: "mx", Type: "MX", Name: "customer.test", Value: "mx.provider.test",
			Accept: []string{"mx.open.email"}, Priority: ptrInt32(10), Required: true,
			Purpose: "Receive mail for this domain (" + note + ")",
		}, OK: ptrBool(false), Found: []string{"mx.provider.test"}},
		{DNSRecord: coreapi.DNSRecord{
			Kind: "spf", Type: "CNAME", Name: "oe-bounce.customer.test", Value: "oe-bounce.open.email",
			Required: true, Purpose: "Authorize our relays to send as this domain",
		}, OK: ptrBool(false)},
	}

	out := renderRecords(t, records, true)
	if !strings.Contains(out, note) {
		t.Fatalf("dns check: the pending vanity MX row does not say only the platform host counts:\n%s", out)
	}
	if !strings.Contains(out, "mx customer.test") {
		t.Fatalf("dns check: the purpose does not name its record:\n%s", out)
	}
	// A row with no alternates keeps the table as the whole story: its purpose
	// is the same every time and says nothing about what counts as live.
	if strings.Contains(out, "Authorize our relays") {
		t.Fatalf("dns check: purpose printed for a row with no alternates:\n%s", out)
	}

	next := renderNext(t, &coreapi.Domain{Domain: "customer.test"}, records)
	if !strings.Contains(next, note) {
		t.Fatalf("create: \"Still to publish\" does not say only the platform host counts:\n%s", next)
	}
}
