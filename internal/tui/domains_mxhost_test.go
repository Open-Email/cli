package tui

import (
	"testing"

	"github.com/Open-Email/cli/internal/coreapi"
)

// The console's domain detail names the MX host (core#1068) beside the alias,
// the other field that says where a domain's mail is pointed, and shows a
// dash for a domain without one.
func TestDomainDetailShowsMxHost(t *testing.T) {
	find := func(d coreapi.Domain) (string, bool) {
		for _, line := range domainsDesc().detail(d) {
			if line.k == "mx host" {
				return line.v, true
			}
		}
		return "", false
	}
	host := "mx.provider.test"
	if v, ok := find(coreapi.Domain{Domain: "customer.test", MxHost: &host}); !ok || v != host {
		t.Fatalf("mx host line = %q (present=%v); want %q", v, ok, host)
	}
	if v, ok := find(coreapi.Domain{Domain: "provider.test"}); !ok || v != "—" {
		t.Fatalf("mx host line for none = %q (present=%v); want a dash", v, ok)
	}
}
