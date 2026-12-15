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
