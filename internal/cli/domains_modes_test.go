package cli

import (
	"bytes"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/Open-Email/cli/internal/coreapi"
)

// A domain's two sending modes (core#1068): `bounce` (default | sender, where
// its bounces go) and `dkim` (default | {key} | {selectorSet}, which key signs
// it). These pin the --bounce and --dkim grammar on the wire, what the CLI
// refuses before asking, the warning when a re-run of create asks for a mode
// it cannot change, where the modes show, and how `domains dns` renders the
// records the modes ask for.

const (
	modeKey = "01JKEY0000000000000000000A"
	modeSet = "01JSET0000000000000000000A"
)

func modeDomainAnswer(bounce, dkim string) string {
	return `{"domain":"customer.test","enabled":true,"sendOnly":true,"sendVerified":false,"sendHold":null,` +
		`"aliasOf":null,"mxHost":null,"bounce":"` + bounce + `","dkim":` + dkim + `,"sending":false,"receiving":false,"records":[]}`
}

func TestDomainCreateSendsModes(t *testing.T) {
	for _, tc := range []struct {
		args       []string
		bounce     any
		dkim       string
		answerDkim string
	}{
		{[]string{"--bounce", "sender", "--dkim", "set:" + modeSet}, "sender", `{"selectorSet":"` + modeSet + `"}`, `{"selectorSet":"` + modeSet + `"}`},
		{[]string{"--dkim", "key:" + modeKey}, nil, `{"key":"` + modeKey + `"}`, `{"key":"` + modeKey + `"}`},
		{[]string{"--bounce", "default", "--dkim", "default"}, "default", `"default"`, `"default"`},
	} {
		bounce := "default"
		if tc.bounce != nil {
			bounce = tc.bounce.(string)
		}
		srv, rec := fakeMxHostCore(t, http.StatusOK, modeDomainAnswer(bounce, tc.answerDkim))
		a, _, errb := bufferedApp(srv.URL, false)
		if err := runCmd(newDomainCreateCmd(a), append([]string{"customer.test"}, tc.args...)...); err != nil {
			t.Fatalf("create %v: %v", tc.args, err)
		}
		if got, ok := rec.body["bounce"]; tc.bounce == nil && ok || tc.bounce != nil && got != tc.bounce {
			t.Errorf("%v: bounce on the wire = %v (present=%v) (body %s)", tc.args, got, ok, rec.raw)
		}
		gotDkim, _ := json.Marshal(rec.body["dkim"])
		if string(gotDkim) != tc.dkim {
			t.Errorf("%v: dkim on the wire = %s; want %s", tc.args, gotDkim, tc.dkim)
		}
		if strings.Contains(errb.String(), "never changes") {
			t.Errorf("%v: a create core stored as asked warns: %s", tc.args, errb.String())
		}
	}

	// Neither flag: neither key, so a re-run (the onboarding loop) asserts no
	// mode nobody chose.
	srv, rec := fakeMxHostCore(t, http.StatusOK, modeDomainAnswer("default", `"default"`))
	a, _, _ := bufferedApp(srv.URL, false)
	if err := runCmd(newDomainCreateCmd(a), "customer.test"); err != nil {
		t.Fatal(err)
	}
	if _, ok := rec.body["bounce"]; ok {
		t.Errorf("bounce sent unasked: %s", rec.raw)
	}
	if _, ok := rec.body["dkim"]; ok {
		t.Errorf("dkim sent unasked: %s", rec.raw)
	}
}

func TestDomainModeFlagsRefusedBeforeAsking(t *testing.T) {
	for _, tc := range []struct {
		make     func(*app) *cobra.Command
		args     []string
		mentions string
	}{
		{newDomainCreateCmd, []string{"--bounce", "maybe"}, "--bounce"},
		{newDomainCreateCmd, []string{"--dkim", "mine"}, "--dkim"},
		{newDomainCreateCmd, []string{"--dkim", "key:"}, "--dkim"},
		// Core looks ids up byte for byte: a lower-cased id is a 404 there.
		{newDomainCreateCmd, []string{"--dkim", "key:" + strings.ToLower(modeKey)}, "ULID"},
		{newDomainCreateCmd, []string{"--dkim", "set:abc"}, "ULID"},
		// A platform domain belongs to no account, so it has no include, key
		// or set to name.
		{newDomainCreateCmd, []string{"--platform", "--bounce", "sender"}, "--platform"},
		{newDomainCreateCmd, []string{"--platform", "--dkim", "set:" + modeSet}, "--platform"},
		{newDomainUpdateCmd, []string{"--bounce", "maybe"}, "--bounce"},
		{newDomainUpdateCmd, []string{"--dkim", "key:x"}, "ULID"},
		// Core refuses either mode beside an alias set, whatever the values
		// (400 alias_sending_modes_exclusive).
		{newDomainUpdateCmd, []string{"--alias-of", "old.test", "--bounce", "default"}, "--alias-of"},
		{newDomainUpdateCmd, []string{"--alias-of", "old.test", "--dkim", "default"}, "--alias-of"},
	} {
		srv, rec := fakeMxHostCore(t, http.StatusOK, modeDomainAnswer("default", `"default"`))
		a, _, _ := bufferedApp(srv.URL, false)
		wantUsageError(t, runCmd(tc.make(a), append([]string{"customer.test"}, tc.args...)...), tc.mentions)
		if rec.calls != 0 {
			t.Errorf("%v reached core", tc.args)
		}
	}
}

func TestDomainUpdateSendsModes(t *testing.T) {
	srv, rec := fakeMxHostCore(t, http.StatusOK, modeDomainAnswer("sender", `{"selectorSet":"`+modeSet+`"}`))
	a, _, errb := bufferedApp(srv.URL, false)
	if err := runCmd(newDomainUpdateCmd(a), "customer.test", "--bounce", "sender", "--dkim", "set:"+modeSet); err != nil {
		t.Fatalf("update: %v", err)
	}
	if rec.raw != `{"bounce":"sender","dkim":{"selectorSet":"`+modeSet+`"}}` {
		t.Errorf("body %s", rec.raw)
	}
	// A mode write clears that kind's DNS verdict until the next check.
	if !strings.Contains(errb.String(), "domains dns customer.test") {
		t.Errorf("a mode change must point at domains dns: %s", errb.String())
	}

	// Un-aliasing is not making an alias: a null aliasOf rides beside a mode.
	srv, rec = fakeMxHostCore(t, http.StatusOK, modeDomainAnswer("default", `"default"`))
	a, _, _ = bufferedApp(srv.URL, false)
	if err := runCmd(newDomainUpdateCmd(a), "customer.test", "--clear-alias", "--dkim", "default"); err != nil {
		t.Fatalf("update --clear-alias --dkim default: %v", err)
	}
	if v, ok := rec.body["aliasOf"]; !ok || v != nil || rec.body["dkim"] != "default" {
		t.Errorf("body %s", rec.raw)
	}
}

// Core judges --bounce and --dkim on a re-POST and then never stores them,
// answering 200 either way. The CLI compares what came back with what was
// asked and says so, rather than exit 0 under "verified" with the old mode.
func TestDomainCreateReRunWarnsTheModeDidNotChange(t *testing.T) {
	srv, _ := fakeMxHostCore(t, http.StatusOK, modeDomainAnswer("default", `"default"`))
	a, _, errb := bufferedApp(srv.URL, false)
	if err := runCmd(newDomainCreateCmd(a), "customer.test", "--bounce", "sender", "--dkim", "set:"+modeSet); err != nil {
		t.Fatalf("create: %v", err)
	}
	msg := errb.String()
	for _, w := range []string{"warning:", "never changes", "domains update customer.test", "--bounce sender", "--dkim set:" + modeSet} {
		if !strings.Contains(msg, w) {
			t.Errorf("re-run warning lacks %q:\n%s", w, msg)
		}
	}

	// A core that predates the fields reports no mode: nothing to compare.
	srv, _ = fakeMxHostCore(t, http.StatusOK, mxHostDomainAnswer)
	a, _, errb = bufferedApp(srv.URL, false)
	if err := runCmd(newDomainCreateCmd(a), "customer.test", "--bounce", "sender"); err != nil {
		t.Fatalf("create: %v", err)
	}
	if strings.Contains(errb.String(), "never changes") {
		t.Errorf("warned with nothing reported: %s", errb.String())
	}
}

func TestDomainModesShowInGetAndList(t *testing.T) {
	render := func(d *coreapi.Domain) string {
		var buf bytes.Buffer
		printDomain(&buf, newPrinter(false, true), d)
		return buf.String()
	}
	got := render(&coreapi.Domain{Domain: "customer.test", Bounce: "sender", DKIM: &coreapi.DomainDkimMode{SelectorSet: modeSet}})
	for _, w := range []string{"Bounce", "sender", "DKIM", "selector set " + modeSet} {
		if !strings.Contains(got, w) {
			t.Errorf("get lacks %q:\n%s", w, got)
		}
	}
	got = render(&coreapi.Domain{Domain: "customer.test", Bounce: "default", DKIM: &coreapi.DomainDkimMode{Key: modeKey}})
	if !strings.Contains(got, "key "+modeKey) {
		t.Errorf("get lacks the key:\n%s", got)
	}
	got = render(&coreapi.Domain{Domain: "customer.test"})
	if !strings.Contains(got, "not reported") {
		t.Errorf("an older core's domain must read not reported:\n%s", got)
	}

	page := `{"domains":[` + modeDomainAnswer("sender", `{"selectorSet":"`+modeSet+`"}`) + `],"nextCursor":null}`
	srv, _ := fakeMxHostCore(t, http.StatusOK, page)
	a, out, _ := bufferedApp(srv.URL, false)
	if err := runCmd(newDomainListCmd(a)); err != nil {
		t.Fatalf("list: %v", err)
	}
	table := out.String()
	for _, w := range []string{"BOUNCE", "DKIM", "sender", "set"} {
		if !strings.Contains(table, w) {
			t.Errorf("list lacks %q:\n%s", w, table)
		}
	}
}

// `domains dns` for the new modes. The purposes carry the instructions a
// customer needs (add the include to the SPF record you have, publish the
// key as one TXT, the chain must reach the platform name), and the renderer
// used to print a purpose only beside `accept`.
func TestPrintDNSRecordsForSendingModes(t *testing.T) {
	ok, no := true, false
	pubTxt := "v=DKIM1; k=rsa; p=" + strings.Repeat("A", 380)
	records := []coreapi.DNSRecordCheck{
		{DNSRecord: coreapi.DNSRecord{Kind: "spf", Type: "TXT", Name: "customer.test",
			Value: "v=spf1 include:spf.provider.test ~all", Required: true,
			Purpose: "Add the include to the SPF record you already publish."}, OK: &no},
		{DNSRecord: coreapi.DNSRecord{Kind: "dkim", Type: "TXT", Name: "s2026._domainkey.customer.test",
			Value: pubTxt, Required: true, Purpose: "The account key's public half."}, OK: &ok},
		{DNSRecord: coreapi.DNSRecord{Kind: "dkim", Type: "CNAME", Name: "gm0._domainkey.customer.test",
			Value: "gm0._domainkey.provider.test", Reaches: "oe1.dkim.platform.test", Required: true,
			Purpose: "Leads to the platform's oe1."}, OK: &no, Found: []string{"gm0._domainkey.provider.test", "gm0.elsewhere.test"}},
		{DNSRecord: coreapi.DNSRecord{Kind: "dkim", Type: "CNAME", Name: "gm1._domainkey.provider.test",
			Value: "oe2.dkim.platform.test", Reaches: "oe2.dkim.platform.test", Required: true,
			Purpose: "The target's own alias."}, OK: &ok, Found: []string{"oe2.dkim.platform.test"}},
		{DNSRecord: coreapi.DNSRecord{Kind: "mx", Type: "MX", Name: "customer.test", Value: "mx.platform.test",
			Required: true, Purpose: "Receiving."}, OK: &ok},
	}
	var buf bytes.Buffer
	printDNSRecords(&buf, newPrinter(false, true), records, true)
	s := buf.String()
	for _, w := range []string{
		"Add the include to the SPF record you already publish.",
		"The account key's public half.",
		"Leads to the platform's oe1.",
		"must reach oe1.dkim.platform.test",
		"gm0._domainkey.provider.test -> gm0.elsewhere.test",
		"The target's own alias.",
	} {
		if !strings.Contains(s, w) {
			t.Errorf("dns view lacks %q:\n%s", w, s)
		}
	}
	// The key TXT is printed whole, unquoted and unsplit.
	if !strings.Contains(s, pubTxt) || strings.Contains(s, `"`+pubTxt) {
		t.Errorf("the key TXT must print whole and unquoted:\n%s", s)
	}
	// A record whose value is the platform name says it once.
	if strings.Contains(s, "must reach oe2.dkim.platform.test") {
		t.Errorf("reaches equal to value printed twice:\n%s", s)
	}
	// A plain record keeps no purpose line, as before.
	if strings.Contains(s, "Receiving.") {
		t.Errorf("a record with no mode guidance grew a purpose line:\n%s", s)
	}
}

func TestDomainDNSJSONKeepsReaches(t *testing.T) {
	body := `{"domain":"customer.test","checkedAt":1,"cached":false,"status":{},"records":[` +
		`{"kind":"dkim","type":"CNAME","name":"gm0._domainkey.customer.test","value":"gm0._domainkey.provider.test",` +
		`"reaches":"oe1.dkim.platform.test","purpose":"p","required":true,"found":[]}]}`
	srv, _ := fakeMxHostCore(t, http.StatusOK, body)
	a, out, _ := bufferedApp(srv.URL, true)
	if err := runCmd(newDomainDNSCmd(a), "customer.test"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), `"reaches": "oe1.dkim.platform.test"`) {
		t.Errorf("--json dropped reaches:\n%s", out.String())
	}
}

// --bounce on a domain is the RETURN PATH; `compose --bounce` is a different
// bool (deliver a DSN). The usage says which.
func TestDomainModeFlagHelp(t *testing.T) {
	for _, make := range []func(*app) *cobra.Command{newDomainCreateCmd, newDomainUpdateCmd} {
		cmd := make(domainTestApp("http://127.0.0.1:0"))
		if u := cmd.Flags().Lookup("bounce").Usage; !strings.Contains(u, "return path") {
			t.Errorf("%s --bounce usage must name the return path: %q", cmd.Name(), u)
		}
		u := cmd.Flags().Lookup("dkim").Usage
		for _, w := range []string{"default", "key:<id>", "set:<id>"} {
			if !strings.Contains(u, w) {
				t.Errorf("%s --dkim usage lacks %q: %q", cmd.Name(), w, u)
			}
		}
		for flag, want := range map[string][]string{"bounce": {"default", "sender"}, "dkim": {"default", "key:", "set:"}} {
			fn, ok := cmd.GetFlagCompletionFunc(flag)
			if !ok {
				t.Errorf("%s --%s has no completion", cmd.Name(), flag)
				continue
			}
			got, _ := fn(cmd, nil, "")
			if strings.Join(got, ",") != strings.Join(want, ",") {
				t.Errorf("%s --%s completes %v; want %v", cmd.Name(), flag, got, want)
			}
		}
	}
}

// The account's keys and sets are named on a domain with --dkim, and the
// commands that make them say how.
func TestKeyAndSetCreatesNameTheDomainFlag(t *testing.T) {
	srv, _ := fakeSendingCLICore(t, 201, importedKey)
	a, out, errb := bufferedApp(srv.URL, false)
	if err := runCmd(newAccountDkimKeysCmd(a), "import", "s2026", "--private-key-file", writeKeyFile(t, testPEM), "--account", sendAcc); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String()+errb.String(), "--dkim key:01JKEY0000000000000000000A") {
		t.Errorf("import must name --dkim key:<id>:\n%s%s", out.String(), errb.String())
	}

	srv, _ = fakeSendingCLICore(t, 201, setRow)
	a, out, errb = bufferedApp(srv.URL, false)
	if err := runCmd(newAccountSelectorSetsCmd(a), "create", "--target", "provider.test", "--oe1", "gm0", "--oe2", "gm1", "--account", sendAcc); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String()+errb.String(), "--dkim set:01JSET0000000000000000000A") {
		t.Errorf("create must name --dkim set:<id>:\n%s%s", out.String(), errb.String())
	}
}

// Completion stays static (no network): the gate's two values, and file
// completion kept on --private-key-file by registering nothing there.
func TestSendingModeCompletion(t *testing.T) {
	a := domainTestApp("http://127.0.0.1:0")
	update := newAccountUpdateCmd(a)
	fn, ok := update.GetFlagCompletionFunc("sending-modes")
	if !ok {
		t.Fatal("--sending-modes has no completion")
	}
	if got, _ := fn(update, nil, ""); strings.Join(got, ",") != "true,false" {
		t.Errorf("--sending-modes completes %v", got)
	}
	for _, c := range newAccountDkimKeysCmd(a).Commands() {
		if c.Name() != "import" {
			continue
		}
		if _, ok := c.GetFlagCompletionFunc("private-key-file"); ok {
			t.Error("--private-key-file must keep the shell's file completion")
		}
	}
}
