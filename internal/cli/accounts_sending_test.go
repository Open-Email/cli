package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/Open-Email/cli/internal/coreapi"

	"github.com/spf13/cobra"
)

// The account half of core#1068's sending modes: the operator gate on
// `accounts update`, the SPF include, the account's own DKIM keys, its
// selector sets and the sending-health reading. These pin what goes on the
// wire for each command, what the CLI refuses before asking, where the new
// account fields show, and that a private key never reaches the output.

const sendAcc = "01JACC0000000000000000000A"

type sendingCLICall struct {
	method, path, raw string
	body              map[string]any
}

type sendingCLICore struct {
	mu    sync.Mutex
	calls []sendingCLICall
}

func (c *sendingCLICore) n() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.calls)
}

func (c *sendingCLICore) last() sendingCLICall {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.calls[len(c.calls)-1]
}

func fakeSendingCLICore(t *testing.T, status int, answer string) (*httptest.Server, *sendingCLICore) {
	t.Helper()
	rec := &sendingCLICore{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var body map[string]any
		_ = json.Unmarshal(raw, &body)
		rec.mu.Lock()
		rec.calls = append(rec.calls, sendingCLICall{r.Method, r.URL.EscapedPath(), string(raw), body})
		rec.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(answer))
	}))
	t.Cleanup(srv.Close)
	return srv, rec
}

func wantUsageError(t *testing.T, err error, mentions string) {
	t.Helper()
	var ee *ExitError
	if !errors.As(err, &ee) || ee.Code != 2 {
		t.Fatalf("err = %v; want a usage error (exit 2)", err)
	}
	if mentions != "" && !strings.Contains(err.Error(), mentions) {
		t.Fatalf("err = %q; want it to mention %q", err, mentions)
	}
}

// --- the operator gate --------------------------------------------------------

func TestAccountUpdateSendingModesGate(t *testing.T) {
	for _, tc := range []struct {
		val  string
		want bool
	}{{"true", true}, {"false", false}} {
		srv, rec := fakeSendingCLICore(t, 200, `{"id":"`+sendAcc+`","name":"Acme","sendingModes":`+tc.val+`,"spfInclude":null}`)
		a, _, _ := bufferedApp(srv.URL, false)
		if err := runCmd(newAccountUpdateCmd(a), sendAcc, "--sending-modes", tc.val); err != nil {
			t.Fatalf("update --sending-modes %s: %v", tc.val, err)
		}
		got := rec.last()
		if got.method != "PATCH" || got.path != "/api/v1/accounts/"+sendAcc {
			t.Errorf("%s %s", got.method, got.path)
		}
		if v, ok := got.body["sendingModes"]; !ok || v != tc.want || len(got.body) != 1 {
			t.Errorf("body %v; want only sendingModes: %v", got.body, tc.want)
		}
	}

	srv, rec := fakeSendingCLICore(t, 200, `{}`)
	a, _, _ := bufferedApp(srv.URL, false)
	wantUsageError(t, runCmd(newAccountUpdateCmd(a), sendAcc, "--sending-modes", "maybe"), "--sending-modes")
	if rec.n() != 0 {
		t.Errorf("a bad value reached core")
	}

	cmd := newAccountUpdateCmd(a)
	usage := cmd.Flags().Lookup("sending-modes").Usage
	if !strings.Contains(usage, "system key") {
		t.Errorf("--sending-modes usage must say it takes a system key: %q", usage)
	}
	if err := runCmd(newAccountUpdateCmd(a), sendAcc); err == nil || !strings.Contains(err.Error(), "--sending-modes") {
		t.Errorf("the nothing-to-update message must list --sending-modes: %v", err)
	}
}

func TestPrintAccountShowsSendingModes(t *testing.T) {
	on, inc := true, "spf.provider.test"
	for _, tc := range []struct {
		acc   coreapi.Account
		wants []string
	}{
		{coreapi.Account{ID: sendAcc, SendingModes: &on, SpfInclude: &inc}, []string{"Sending modes", "yes", "SPF include", "spf.provider.test"}},
		{coreapi.Account{ID: sendAcc}, []string{"Sending modes", "not reported", "SPF include", "none"}},
	} {
		var out bytes.Buffer
		printAccount(&out, newPrinter(false, true), &tc.acc)
		for _, w := range tc.wants {
			if !strings.Contains(out.String(), w) {
				t.Errorf("printAccount lacks %q:\n%s", w, out.String())
			}
		}
	}
}

// --- the SPF include ----------------------------------------------------------

func TestSpfIncludeSetAndClear(t *testing.T) {
	srv, rec := fakeSendingCLICore(t, 200, `{"spfInclude":"spf.provider.test"}`)
	a, out, _ := bufferedApp(srv.URL, false)
	if err := runCmd(newAccountSpfIncludeCmd(a), "set", "SPF.Provider.test.", "--account", sendAcc); err != nil {
		t.Fatalf("set: %v", err)
	}
	got := rec.last()
	if got.method != "PUT" || got.path != "/api/v1/accounts/"+sendAcc+"/spf-include" {
		t.Errorf("%s %s", got.method, got.path)
	}
	// Core normalizes; the CLI sends what was typed.
	if got.raw != `{"spfInclude":"SPF.Provider.test."}` {
		t.Errorf("body %s", got.raw)
	}
	if !strings.Contains(out.String(), "spf.provider.test") {
		t.Errorf("set prints the stored form: %q", out.String())
	}

	srv, rec = fakeSendingCLICore(t, 200, `{"spfInclude":null}`)
	a, out, _ = bufferedApp(srv.URL, true)
	if err := runCmd(newAccountSpfIncludeCmd(a), "clear", "--account", sendAcc); err != nil {
		t.Fatalf("clear: %v", err)
	}
	if got := rec.last(); got.method != "DELETE" || got.path != "/api/v1/accounts/"+sendAcc+"/spf-include" || got.raw != "" {
		t.Errorf("%s %s %q", got.method, got.path, got.raw)
	}
	var printed map[string]any
	if json.Unmarshal(out.Bytes(), &printed) != nil {
		t.Fatalf("--json printed %q", out.String())
	}
	if v, ok := printed["spfInclude"]; !ok || v != nil {
		t.Errorf("--json clear must print spfInclude: null, got %v", printed)
	}

	a, _, _ = bufferedApp(srv.URL, false)
	wantUsageError(t, runCmd(newAccountSpfIncludeCmd(a), "set", "  ", "--account", sendAcc), "hostname")
}

// --- sending health -----------------------------------------------------------

const healthBody = `{"checkedAt":1765800000,` +
	`"spfInclude":{"name":"spf.provider.test","type":"TXT","expected":"include:spf.platform.test","ok":true,"found":["v=spf1 include:spf.platform.test ~all"]},` +
	`"selectorSets":[{"id":"01JSET0000000000000000000A","target":"provider.test","aliases":[` +
	`{"selector":"oe1","alias":"gm0","name":"gm0._domainkey.provider.test","reaches":"oe1.dkim.platform.test","ok":false,"found":["gm0.elsewhere.test"]},` +
	`{"selector":"oe2","alias":"gm1","name":"gm1._domainkey.provider.test","reaches":"oe2.dkim.platform.test","found":[]}]}],` +
	`"futureField":{"kept":true}}`

func TestSendingHealthJSONIsCoresBody(t *testing.T) {
	srv, rec := fakeSendingCLICore(t, 200, healthBody)
	a, out, _ := bufferedApp(srv.URL, true)
	if err := runCmd(newAccountSendingHealthCmd(a), sendAcc); err != nil {
		t.Fatalf("health: %v", err)
	}
	if got := rec.last(); got.method != "GET" || got.path != "/api/v1/accounts/"+sendAcc+"/sending-health" {
		t.Errorf("%s %s", got.method, got.path)
	}
	var want bytes.Buffer
	_ = json.Indent(&want, []byte(healthBody), "", "  ")
	if strings.TrimSpace(out.String()) != strings.TrimSpace(want.String()) {
		t.Errorf("--json must print core's body unchanged:\n%s", out.String())
	}
}

func TestSendingHealthHumanView(t *testing.T) {
	srv, _ := fakeSendingCLICore(t, 200, healthBody)
	a, out, _ := bufferedApp(srv.URL, false)
	if err := runCmd(newAccountSendingHealthCmd(a), sendAcc); err != nil {
		t.Fatalf("health: %v", err)
	}
	s := out.String()
	for _, w := range []string{
		"spf.provider.test", "include:spf.platform.test",
		"gm0._domainkey.provider.test", "oe1.dkim.platform.test", "gm0.elsewhere.test",
		"gm1._domainkey.provider.test",
	} {
		if !strings.Contains(s, w) {
			t.Errorf("health view lacks %q:\n%s", w, s)
		}
	}
	// The oe2 alias's ok is absent: unknown, never "no".
	for _, line := range strings.Split(s, "\n") {
		if strings.Contains(line, "gm1._domainkey") && !strings.Contains(line, "?") {
			t.Errorf("an absent ok must read as unknown: %q", line)
		}
	}

	srv, _ = fakeSendingCLICore(t, 200, `{"checkedAt":1765800000,"spfInclude":null,"selectorSets":[]}`)
	a, out, _ = bufferedApp(srv.URL, false)
	if err := runCmd(newAccountSendingHealthCmd(a), sendAcc); err != nil {
		t.Fatalf("health: %v", err)
	}
	if !strings.Contains(out.String(), "none set") || !strings.Contains(out.String(), "spf-include set") {
		t.Errorf("no include must say so and name the command: %q", out.String())
	}
	if cmd := newAccountSendingHealthCmd(a); len(cmd.Aliases) == 0 || cmd.Aliases[0] != "health" {
		t.Errorf("sending-health must answer to health: %v", cmd.Aliases)
	}
}

func TestSendingHealthWithPlatformSPFHostname(t *testing.T) {
	srv, _ := fakeSendingCLICore(t, 200, `{"checkedAt":1765800000,`+
		`"spfInclude":{"name":"spf.platform.test","type":"TXT","expected":"include:spf.platform.test","ok":true,"found":["v=spf1 -all"]},`+
		`"selectorSets":[]}`)
	a, out, _ := bufferedApp(srv.URL, false)
	if err := runCmd(newAccountSendingHealthCmd(a), sendAcc); err != nil {
		t.Fatalf("health: %v", err)
	}
	for _, want := range []string{"one valid SPF record", "yes", "v=spf1 -all"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("health view lacks %q:\n%s", want, out.String())
		}
	}
	if strings.Contains(out.String(), "include:spf.platform.test") {
		t.Errorf("health view prescribes a self-referential include:\n%s", out.String())
	}
}

// --- account DKIM keys --------------------------------------------------------

const testPEM = "-----BEGIN PRIVATE KEY-----\r\nMIIEvQIBADANBgkqhkiG9w0BAQEFAASCBKcwggSjAgEAAoIBAQC7SECRETBYTES\r\n-----END PRIVATE KEY-----\r\n"

const importedKey = `{"id":"01JKEY0000000000000000000A","selector":"s2026","bits":2048,` +
	`"publicKey":"MIIBIjAN","publicTxt":"v=DKIM1; k=rsa; p=MIIBIjAN","createdAt":1765800000}`

func writeKeyFile(t *testing.T, content string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "key.pem")
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestDkimKeyImportSendsTheFileAsIs(t *testing.T) {
	srv, rec := fakeSendingCLICore(t, 201, importedKey)
	a, out, errb := bufferedApp(srv.URL, false)
	path := writeKeyFile(t, testPEM)
	if err := runCmd(newAccountDkimKeysCmd(a), "import", "s2026", "--private-key-file", path, "--account", sendAcc); err != nil {
		t.Fatalf("import: %v", err)
	}
	got := rec.last()
	if got.method != "POST" || got.path != "/api/v1/accounts/"+sendAcc+"/dkim-keys" {
		t.Errorf("%s %s", got.method, got.path)
	}
	// Byte for byte: CRLF kept, nothing trimmed.
	if got.body["selector"] != "s2026" || got.body["privateKey"] != testPEM || len(got.body) != 2 {
		t.Errorf("body %v", got.body)
	}
	both := out.String() + errb.String()
	if strings.Contains(both, "SECRETBYTES") || strings.Contains(both, "PRIVATE KEY") {
		t.Errorf("the private key reached the output:\n%s", both)
	}
	for _, w := range []string{"v=DKIM1; k=rsa; p=MIIBIjAN", "s2026._domainkey.", "255", "quotes"} {
		if !strings.Contains(both, w) {
			t.Errorf("import output lacks %q:\n%s", w, both)
		}
	}
}

// Diagnostics can reflect the submitted key in both structured and raw output.
func TestDkimKeyImportRefusalNeverEchoesTheKey(t *testing.T) {
	srv, _ := fakeSendingCLICore(t, 400, `{"error":"invalid_dkim_key","reason":"encrypted",`+
		`"message":"SECRETBYTES","issues":[{"path":"privateKey","message":"SECRETBYTES"}],"input":"SECRETBYTES"}`)
	a, out, errb := bufferedApp(srv.URL, false)
	a.flagDebug = true
	path := writeKeyFile(t, testPEM)
	err := runCmd(newAccountDkimKeysCmd(a), "import", "s2026", "--private-key-file", path, "--account", sendAcc)
	if err == nil {
		t.Fatal("a 400 must fail the command")
	}
	stderr := captureStderr(t, func() { a.printError(err) })
	all := out.String() + errb.String() + stderr + err.Error()
	if strings.Contains(all, "SECRETBYTES") || strings.Contains(all, "BEGIN PRIVATE KEY") {
		t.Errorf("the private key reached the output:\n%s", all)
	}
	for _, want := range []string{"invalid_dkim_key", "passphrase-protected"} {
		if !strings.Contains(stderr, want) {
			t.Errorf("the refusal lacks %q: %q", want, stderr)
		}
	}
}

func TestDkimKeyImportDoesNotEchoFileArgument(t *testing.T) {
	srv, rec := fakeSendingCLICore(t, 201, importedKey)
	a, out, errb := bufferedApp(srv.URL, false)
	a.flagDebug = true
	err := runCmd(newAccountDkimKeysCmd(a), "import", "s2026", "--private-key-file", testPEM, "--account", sendAcc)
	if err == nil || !strings.Contains(err.Error(), "open --private-key-file") {
		t.Fatalf("expected a file error, got %v", err)
	}
	stderr := captureStderr(t, func() { a.printError(err) })
	if all := out.String() + errb.String() + stderr + err.Error(); strings.Contains(all, "SECRETBYTES") || strings.Contains(all, "BEGIN PRIVATE KEY") {
		t.Errorf("the private key reached the output: %q", all)
	}
	if rec.n() != 0 {
		t.Fatal("invalid file argument reached core")
	}
}

func TestDkimKeyImportRequiresHTTPSForRemoteAPI(t *testing.T) {
	a, _, _ := bufferedApp("http://api.example.invalid", false)
	err := runCmd(newAccountDkimKeysCmd(a), "import", "s2026", "--private-key-file", "missing.pem", "--account", sendAcc)
	wantUsageError(t, err, "requires HTTPS")
}

func captureStderr(t *testing.T, fn func()) string {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	orig := os.Stderr
	os.Stderr = w
	defer func() { os.Stderr = orig }()
	fn()
	_ = w.Close()
	b, _ := io.ReadAll(r)
	return string(b)
}

func TestDkimKeyImportRefusesBeforeAsking(t *testing.T) {
	srv, rec := fakeSendingCLICore(t, 201, importedKey)
	a, _, _ := bufferedApp(srv.URL, false)

	// No file named at all.
	wantUsageError(t, runCmd(newAccountDkimKeysCmd(a), "import", "s2026", "--account", sendAcc), "--private-key-file")

	// A terminal on stdin: a pasted key would be echoed and kept in scrollback.
	orig := stdinIsTerminal
	stdinIsTerminal = func() bool { return true }
	err := runCmd(newAccountDkimKeysCmd(a), "import", "s2026", "--private-key-file", "-", "--account", sendAcc)
	stdinIsTerminal = orig
	wantUsageError(t, err, "terminal")

	// Over core's cap: refused locally without printing key bytes.
	big := writeKeyFile(t, "-----BEGIN PRIVATE KEY-----\n"+strings.Repeat("SECRETBYTES", 2000)+"\n")
	err = runCmd(newAccountDkimKeysCmd(a), "import", "s2026", "--private-key-file", big, "--account", sendAcc)
	wantUsageError(t, err, "16384")
	if strings.Contains(err.Error(), "SECRETBYTES") {
		t.Errorf("the error carries key bytes: %v", err)
	}

	// A terminal named as a path (/dev/stdin, /dev/fd/0, /dev/tty): the
	// same echo and scrollback as "-", so the same refusal.
	origFile := fileIsTerminal
	fileIsTerminal = func(*os.File) bool { return true }
	err = runCmd(newAccountDkimKeysCmd(a), "import", "s2026", "--private-key-file", writeKeyFile(t, "-----BEGIN PRIVATE KEY-----\n"), "--account", sendAcc)
	fileIsTerminal = origFile
	wantUsageError(t, err, "terminal")

	// An empty file.
	empty := writeKeyFile(t, "")
	wantUsageError(t, runCmd(newAccountDkimKeysCmd(a), "import", "s2026", "--private-key-file", empty, "--account", sendAcc), "empty")

	// A missing file reports the flag and the underlying error.
	err = runCmd(newAccountDkimKeysCmd(a), "import", "s2026", "--private-key-file", filepath.Join(t.TempDir(), "nope.pem"), "--account", sendAcc)
	if err == nil || !strings.Contains(err.Error(), "--private-key-file") {
		t.Errorf("a missing file: %v", err)
	}

	if rec.n() != 0 {
		t.Errorf("%d refused imports reached core", rec.n())
	}
	// Never a value flag: the key would sit in argv, ps and shell history.
	cmd := newAccountDkimKeysCmd(a)
	for _, c := range cmd.Commands() {
		for _, name := range []string{"private-key", "key", "pem"} {
			if c.Flags().Lookup(name) != nil {
				t.Errorf("dkim-keys %s has a --%s value flag", c.Name(), name)
			}
		}
	}
}

func TestDkimKeyImportReadsAPipe(t *testing.T) {
	srv, rec := fakeSendingCLICore(t, 201, importedKey)
	a, _, _ := bufferedApp(srv.URL, false)
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	go func() { _, _ = w.Write([]byte(testPEM)); _ = w.Close() }()
	origIn, origTTY := os.Stdin, stdinIsTerminal
	os.Stdin, stdinIsTerminal = r, func() bool { return false }
	defer func() { os.Stdin, stdinIsTerminal = origIn, origTTY }()
	if err := runCmd(newAccountDkimKeysCmd(a), "import", "s2026", "--private-key-file", "-", "--account", sendAcc); err != nil {
		t.Fatalf("import from a pipe: %v", err)
	}
	if rec.last().body["privateKey"] != testPEM {
		t.Errorf("piped key arrived as %q", rec.last().body["privateKey"])
	}
}

func TestDkimKeyListGetDelete(t *testing.T) {
	srv, rec := fakeSendingCLICore(t, 200, `{"dkimKeys":[`+importedKey+`]}`)
	a, out, _ := bufferedApp(srv.URL, true)
	if err := runCmd(newAccountDkimKeysCmd(a), "list", "--account", sendAcc); err != nil {
		t.Fatalf("list: %v", err)
	}
	if rec.last().path != "/api/v1/accounts/"+sendAcc+"/dkim-keys" {
		t.Errorf("list path %s", rec.last().path)
	}
	var listed map[string]any
	if json.Unmarshal(out.Bytes(), &listed) != nil || listed["dkimKeys"] == nil {
		t.Errorf("--json list must be {\"dkimKeys\": [...]}: %s", out.String())
	}

	srv, rec = fakeSendingCLICore(t, 200, importedKey)
	a, out, _ = bufferedApp(srv.URL, false)
	if err := runCmd(newAccountDkimKeysCmd(a), "get", "01JKEY0000000000000000000A", "--account", sendAcc); err != nil {
		t.Fatalf("get: %v", err)
	}
	if rec.last().path != "/api/v1/accounts/"+sendAcc+"/dkim-keys/01JKEY0000000000000000000A" {
		t.Errorf("get path %s", rec.last().path)
	}
	if !strings.Contains(out.String(), "v=DKIM1; k=rsa; p=MIIBIjAN") {
		t.Errorf("get prints the record to publish: %s", out.String())
	}

	srv, rec = fakeSendingCLICore(t, 200, `{"deleted":true}`)
	a, out, _ = bufferedApp(srv.URL, true)
	wantUsageError(t, runCmd(newAccountDkimKeysCmd(a), "delete", "01JKEY0000000000000000000A", "--account", sendAcc), "--yes")
	if rec.n() != 0 {
		t.Fatal("an unconfirmed delete reached core")
	}
	if err := runCmd(newAccountDkimKeysCmd(a), "delete", "01JKEY0000000000000000000A", "--account", sendAcc, "-y"); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if got := rec.last(); got.method != "DELETE" || got.path != "/api/v1/accounts/"+sendAcc+"/dkim-keys/01JKEY0000000000000000000A" {
		t.Errorf("%s %s", got.method, got.path)
	}
	var del map[string]any
	_ = json.Unmarshal(out.Bytes(), &del)
	if del["deleted"] != true || del["id"] != "01JKEY0000000000000000000A" {
		t.Errorf("--json delete prints %s", out.String())
	}
}

// --- selector sets ------------------------------------------------------------

const setRow = `{"id":"01JSET0000000000000000000A","target":"provider.test","aliases":{"oe1":"gm0","oe2":"gm1"},"createdAt":1765800000}`

func TestSelectorSetCreateSendsCoresBody(t *testing.T) {
	srv, rec := fakeSendingCLICore(t, 201, setRow)
	a, out, _ := bufferedApp(srv.URL, true)
	if err := runCmd(newAccountSelectorSetsCmd(a), "create", "--target", "provider.test", "--oe1", "gm0", "--oe2", "gm1", "--account", sendAcc); err != nil {
		t.Fatalf("create: %v", err)
	}
	got := rec.last()
	if got.method != "POST" || got.path != "/api/v1/accounts/"+sendAcc+"/selector-sets" {
		t.Errorf("%s %s", got.method, got.path)
	}
	// Core's key is `aliases`; the runbook's draft said `selectors`.
	if got.raw != `{"target":"provider.test","aliases":{"oe1":"gm0","oe2":"gm1"}}` {
		t.Errorf("body %s", got.raw)
	}
	var printed map[string]any
	if json.Unmarshal(out.Bytes(), &printed) != nil || printed["id"] != "01JSET0000000000000000000A" {
		t.Errorf("--json create must be the flat set, so `jq -er .id` works: %s", out.String())
	}

	for _, args := range [][]string{
		{"create", "--oe1", "gm0", "--oe2", "gm1"},
		{"create", "--target", "provider.test", "--oe2", "gm1"},
		{"create", "--target", "provider.test", "--oe1", "gm0"},
	} {
		srv, rec = fakeSendingCLICore(t, 201, setRow)
		a, _, _ = bufferedApp(srv.URL, false)
		wantUsageError(t, runCmd(newAccountSelectorSetsCmd(a), append(args, "--account", sendAcc)...), "")
		if rec.n() != 0 {
			t.Errorf("%v reached core", args)
		}
	}
}

func TestSelectorSetListGetDelete(t *testing.T) {
	srv, rec := fakeSendingCLICore(t, 200, `{"selectorSets":[`+setRow+`]}`)
	a, out, _ := bufferedApp(srv.URL, false)
	if err := runCmd(newAccountSelectorSetsCmd(a), "list", "--account", sendAcc); err != nil {
		t.Fatalf("list: %v", err)
	}
	if rec.last().path != "/api/v1/accounts/"+sendAcc+"/selector-sets" {
		t.Errorf("list path %s", rec.last().path)
	}
	for _, w := range []string{"01JSET0000000000000000000A", "provider.test", "gm0", "gm1"} {
		if !strings.Contains(out.String(), w) {
			t.Errorf("list lacks %q: %s", w, out.String())
		}
	}

	srv, rec = fakeSendingCLICore(t, 200, setRow)
	a, out, _ = bufferedApp(srv.URL, false)
	if err := runCmd(newAccountSelectorSetsCmd(a), "get", "01JSET0000000000000000000A", "--account", sendAcc); err != nil {
		t.Fatalf("get: %v", err)
	}
	if rec.last().path != "/api/v1/accounts/"+sendAcc+"/selector-sets/01JSET0000000000000000000A" {
		t.Errorf("get path %s", rec.last().path)
	}
	// The reseller's half of each chain is what the set's owner publishes once.
	for _, w := range []string{"gm0._domainkey.provider.test", "gm1._domainkey.provider.test", "oe1", "oe2"} {
		if !strings.Contains(out.String(), w) {
			t.Errorf("get lacks %q: %s", w, out.String())
		}
	}

	srv, rec = fakeSendingCLICore(t, 200, `{"deleted":true}`)
	a, out, _ = bufferedApp(srv.URL, true)
	wantUsageError(t, runCmd(newAccountSelectorSetsCmd(a), "delete", "01JSET0000000000000000000A", "--account", sendAcc), "--yes")
	if rec.n() != 0 {
		t.Fatal("an unconfirmed delete reached core")
	}
	if err := runCmd(newAccountSelectorSetsCmd(a), "delete", "01JSET0000000000000000000A", "--account", sendAcc, "--yes"); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if got := rec.last(); got.method != "DELETE" {
		t.Errorf("%s %s", got.method, got.path)
	}
	var del map[string]any
	_ = json.Unmarshal(out.Bytes(), &del)
	if del["deleted"] != true || del["id"] != "01JSET0000000000000000000A" {
		t.Errorf("--json delete prints %s", out.String())
	}
}

// --- the strict bodies ----------------------------------------------------------

// Every new body is strict (additionalProperties false), so each key a command
// sends is checked against the vendored contract, the way the domain writes
// are.
func TestAccountSendingWritesUseOnlyFieldsTheStrictBodyAccepts(t *testing.T) {
	for _, tc := range []struct {
		path, method string
		run          func(a *app) error
		answer       string
	}{
		{"/api/v1/accounts/{accountId}", "patch", func(a *app) error {
			return runCmd(newAccountUpdateCmd(a), sendAcc, "--sending-modes", "true")
		}, `{"id":"` + sendAcc + `"}`},
		{"/api/v1/accounts/{accountId}/spf-include", "put", func(a *app) error {
			return runCmd(newAccountSpfIncludeCmd(a), "set", "spf.provider.test", "--account", sendAcc)
		}, `{"spfInclude":"spf.provider.test"}`},
		{"/api/v1/accounts/{accountId}/dkim-keys", "post", func(a *app) error {
			return runCmd(newAccountDkimKeysCmd(a), "import", "s1", "--private-key-file", writeKeyFile(t, testPEM), "--account", sendAcc)
		}, importedKey},
		{"/api/v1/accounts/{accountId}/selector-sets", "post", func(a *app) error {
			return runCmd(newAccountSelectorSetsCmd(a), "create", "--target", "provider.test", "--oe1", "gm0", "--oe2", "gm1", "--account", sendAcc)
		}, setRow},
	} {
		allowed := requestBodyProperties(t, tc.path, tc.method)
		srv, rec := fakeSendingCLICore(t, 200, tc.answer)
		a, _, _ := bufferedApp(srv.URL, false)
		if err := tc.run(a); err != nil {
			t.Fatalf("%s %s: %v", tc.method, tc.path, err)
		}
		assertBodyKeys(t, tc.method+" "+tc.path, rec.last().body, allowed)
		if tc.path == "/api/v1/accounts/{accountId}/selector-sets" {
			aliases, _ := rec.last().body["aliases"].(map[string]any)
			if len(aliases) != 2 || aliases["oe1"] == nil || aliases["oe2"] == nil {
				t.Errorf("aliases %v", aliases)
			}
		}
	}
}

// Core gates only the creates: deleting a key or a set needs no open
// sending modes (core's delete routes say so), so the help must not say it
// does, or a closed gate reads as stranding them.
func TestDkimKeysAndSetsHelpGateOnlyTheCreates(t *testing.T) {
	a, _, _ := bufferedApp("http://127.0.0.1:1", false)
	for _, cmd := range []*cobra.Command{newAccountDkimKeysCmd(a), newAccountSelectorSetsCmd(a)} {
		long := strings.Join(strings.Fields(cmd.Long), " ")
		if strings.Contains(strings.ToLower(long), "deleting need the account's sending modes") {
			t.Errorf("%s help says deleting needs the gate: %q", cmd.Name(), long)
		}
		if !strings.Contains(long, "Deleting needs no open sending modes") {
			t.Errorf("%s help does not say deleting needs no gate: %q", cmd.Name(), long)
		}
	}
}
