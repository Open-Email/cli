package tui

import (
	"testing"

	"github.com/Open-Email/cli/internal/coreapi"
)

// The console's account detail shows the sending-modes gate and the SPF
// include beside the vanity-hostname gate (core#1068). A core that predates
// the gate reports nothing, which reads as such rather than as "no".
func TestAccountDetailShowsSendingModes(t *testing.T) {
	find := func(a coreapi.Account, key string) (string, bool) {
		for _, line := range accountsDesc().detail(a) {
			if line.k == key {
				return line.v, true
			}
		}
		return "", false
	}
	on, inc := true, "spf.provider.test"
	open := coreapi.Account{ID: "A", SendingModes: &on, SpfInclude: &inc}
	if v, ok := find(open, "sending modes"); !ok || v != "yes" {
		t.Errorf("sending modes = %q (present=%v); want yes", v, ok)
	}
	if v, ok := find(open, "spf include"); !ok || v != inc {
		t.Errorf("spf include = %q (present=%v); want %q", v, ok, inc)
	}
	if v, _ := find(coreapi.Account{ID: "A"}, "sending modes"); v != "not reported" {
		t.Errorf("sending modes for an older core = %q; want not reported", v)
	}
	if v, _ := find(coreapi.Account{ID: "A"}, "spf include"); v != "none" {
		t.Errorf("spf include unset = %q; want none", v)
	}
}

// The domain detail names both sending modes beside the MX host: where its
// bounces go and which key signs it, with the key or set id.
func TestDomainDetailShowsSendingModes(t *testing.T) {
	find := func(d coreapi.Domain, key string) string {
		for _, line := range domainsDesc().detail(d) {
			if line.k == key {
				return line.v
			}
		}
		return "(absent)"
	}
	d := coreapi.Domain{Domain: "customer.test", Bounce: "sender",
		DKIM: &coreapi.DomainDkimMode{SelectorSet: "01JSET0000000000000000000A"}}
	if v := find(d, "bounce"); v != "sender" {
		t.Errorf("bounce = %q; want sender", v)
	}
	if v := find(d, "dkim"); v != "set:01JSET0000000000000000000A" {
		t.Errorf("dkim = %q; want set:<id>", v)
	}
	old := coreapi.Domain{Domain: "customer.test"}
	if v := find(old, "bounce"); v != "not reported" {
		t.Errorf("bounce for an older core = %q", v)
	}
	if v := find(old, "dkim"); v != "not reported" {
		t.Errorf("dkim for an older core = %q", v)
	}
}
