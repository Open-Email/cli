package cli

import (
	"bytes"
	"strings"
	"testing"

	"github.com/Open-Email/cli/internal/coreapi"
)

func mxSlot(status *coreapi.HostnameCheckStatus) *coreapi.DomainHostnameList {
	host, verified := "mx.acme.dev", int64(1)
	return &coreapi.DomainHostnameList{
		Domain:   "acme.dev",
		CanClaim: true,
		Hostnames: []coreapi.DomainHostname{{
			Service: "mx", Domain: "acme.dev", Hostname: &host,
			NsTargets:  []string{"ns1.example", "ns2.example"},
			VerifiedAt: &verified, Status: status,
		}},
	}
}

// A delegation core could only read from its OWN responder proves the delegation
// REACHES us — not that ours are the only nameservers listed. The STATE column
// cannot hold that qualification, so the listing has to say it: an operator who
// reads "live" over a responder-sourced verdict believes a check that never ran.
func TestHostnamesSayWhenTheDelegationCameFromOurResponder(t *testing.T) {
	var buf bytes.Buffer
	p := newPrinter(false, true)
	printHostnames(&buf, p, mxSlot(&coreapi.HostnameCheckStatus{
		NS: "ok", DelegationSource: "responder", Resolution: "ok",
	}))
	if !strings.Contains(buf.String(), "not from your parent zone") {
		t.Fatalf("responder-sourced delegation went unqualified:\n%s", buf.String())
	}
}

// The parent zone IS the stronger reading — set equality against what the
// customer published — so qualifying it there would be noise that teaches an
// operator to skip the line in the case that matters.
func TestHostnamesStaySilentWhenTheParentZoneWasRead(t *testing.T) {
	var buf bytes.Buffer
	p := newPrinter(false, true)
	printHostnames(&buf, p, mxSlot(&coreapi.HostnameCheckStatus{
		NS: "ok", DelegationSource: "parent", Resolution: "ok",
	}))
	if strings.Contains(buf.String(), "parent zone") {
		t.Fatalf("parent-sourced delegation was qualified anyway:\n%s", buf.String())
	}
}

// CAA "blocked" means two different things by service (core#1069). For mail
// and smtp it refuses verification. For mx it leaves verification alone and
// keeps the name out of the certificate feed: no new certificate is ordered and
// an issued one lapses at expiry. So a verified mx must not read plain "live",
// and an unverified one must not read as refused by CAA.
func TestHostnameStateReadsCAAPerService(t *testing.T) {
	host, verified := "h.acme.dev", int64(1)
	for _, tc := range []struct {
		name     string
		h        coreapi.DomainHostname
		want     string
		wantNot  string
		contains string
	}{
		{
			name: "verified mx, CAA blocked",
			h: coreapi.DomainHostname{Service: "mx", Hostname: &host, VerifiedAt: &verified,
				Status: &coreapi.HostnameCheckStatus{NS: "ok", Resolution: "ok", CAA: "blocked"}},
			wantNot: "live", contains: "CAA",
		},
		{
			name: "verified mx, CAA blocked, still propagating",
			h: coreapi.DomainHostname{Service: "mx", Hostname: &host, VerifiedAt: &verified,
				Status: &coreapi.HostnameCheckStatus{NS: "ok", Resolution: "none", CAA: "blocked"}},
			wantNot: "verified, propagating", contains: "CAA",
		},
		{
			name: "verified mx, CAA ok",
			h: coreapi.DomainHostname{Service: "mx", Hostname: &host, VerifiedAt: &verified,
				Status: &coreapi.HostnameCheckStatus{NS: "ok", Resolution: "ok", CAA: "ok"}},
			want: "live",
		},
		{
			name: "unverified mx, CAA blocked",
			h: coreapi.DomainHostname{Service: "mx", Hostname: &host,
				Status: &coreapi.HostnameCheckStatus{NS: "ok", CAA: "blocked"}},
			want: "not verified",
		},
		{
			name: "unverified mail, CAA blocked",
			h: coreapi.DomainHostname{Service: "mail", Hostname: &host,
				Status: &coreapi.HostnameCheckStatus{CNAME: "ok", CAA: "blocked"}},
			want: "blocked by CAA",
		},
		{
			name: "unverified smtp, CAA blocked",
			h: coreapi.DomainHostname{Service: "smtp", Hostname: &host,
				Status: &coreapi.HostnameCheckStatus{CNAME: "ok", CAA: "blocked"}},
			want: "blocked by CAA",
		},
	} {
		got := hostnameState(tc.h)
		if tc.want != "" && got != tc.want {
			t.Errorf("%s: state %q, want %q", tc.name, got, tc.want)
		}
		if tc.wantNot != "" && got == tc.wantNot {
			t.Errorf("%s: state %q hides the CAA block", tc.name, got)
		}
		if tc.contains != "" && !strings.Contains(got, tc.contains) {
			t.Errorf("%s: state %q does not name %q", tc.name, got, tc.contains)
		}
	}
}
