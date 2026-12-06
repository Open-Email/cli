package cli

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

// `domains events --json` prints its own page object rather than core's body,
// so a field core puts at the top of the page reaches --json only if the
// command copies it. Core echoes an explicit window as `from` and `to`, and a
// cursor page keeps them: a --cursor that continues such a window must print
// them, and a page read by range, which carries none, must not invent them.
func TestDomainEventsJSONKeepsCoresWindow(t *testing.T) {
	cases := []struct {
		name     string
		body     string
		args     []string
		wantFrom any
		wantTo   any
	}{
		{
			name: "cursor continuing a window",
			body: `{"domain":"acme.dev","range":"24h","from":"2026-12-06T08:00:00Z","to":"2026-12-06T09:00:00Z",` +
				`"events":[],"nextCursor":"c2","estimated":false}`,
			args:     []string{"acme.dev", "--cursor", "c1"},
			wantFrom: "2026-12-06T08:00:00Z",
			wantTo:   "2026-12-06T09:00:00Z",
		},
		{
			name: "range",
			body: `{"domain":"acme.dev","range":"24h","events":[],"estimated":false}`,
			args: []string{"acme.dev"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet || r.URL.Path != "/api/v1/domains/acme.dev/events" {
					t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
					w.WriteHeader(http.StatusNotFound)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(tc.body))
			}))
			defer srv.Close()
			var out bytes.Buffer
			a := &app{apiURL: srv.URL, token: "oek_test", tokenSource: "flag",
				out: &Printer{json: true, out: &out, err: &bytes.Buffer{}}}
			cmd := newDomainEventsCmd(a)
			cmd.SetArgs(tc.args)
			cmd.SilenceErrors, cmd.SilenceUsage = true, true
			if err := cmd.Execute(); err != nil {
				t.Fatal(err)
			}
			var printed map[string]any
			if err := json.Unmarshal(out.Bytes(), &printed); err != nil {
				t.Fatalf("--json is not JSON: %v\n%s", err, out.String())
			}
			for key, want := range map[string]any{"from": tc.wantFrom, "to": tc.wantTo} {
				got, present := printed[key]
				if want == nil {
					if present {
						t.Errorf("%s = %v; core sent none, so --json must not print one", key, got)
					}
					continue
				}
				if got != want {
					t.Errorf("%s = %v (present %v); core sent %v", key, got, present, want)
				}
			}
		})
	}
}
