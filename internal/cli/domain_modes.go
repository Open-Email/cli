package cli

import (
	"fmt"
	"strings"

	"github.com/Open-Email/cli/internal/coreapi"
	"github.com/spf13/cobra"
)

// A domain's two sending modes (core#1068). --bounce picks the RETURN PATH
// (not `compose --bounce`, which asks for a DSN): "default" rewrites the
// envelope sender to oe-bounce.<domain> so bounces come back to the
// platform, "sender" keeps it as submitted so they go to the sender's own
// systems. --dkim picks the signing key: "default" (the platform's, oe1/oe2),
// "key:<id>" (one of the account's own keys) or "set:<id>" (the platform's
// key under one of the account's selector sets). Anything but "default"
// needs the account's sending modes open.

const (
	bounceFlagUsage = "the return path, where the domain's bounces go: default (envelope sender rewritten to oe-bounce.<domain>, bounces come back here) or sender (envelope sender kept as submitted, bounces go to your own systems; needs sending modes and the account's SPF include)"
	dkimFlagUsage   = "which key signs the domain's mail: default (the platform key under oe1/oe2), key:<id> (one of the account's own DKIM keys, see accounts dkim-keys) or set:<id> (the platform key under one of the account's selector sets, see accounts selector-sets)"
)

// parseBounceFlag reads --bounce: default or sender.
func parseBounceFlag(raw string) (string, error) {
	switch v := strings.ToLower(strings.TrimSpace(raw)); v {
	case "default", "sender":
		return v, nil
	}
	return "", usageError(fmt.Errorf("--bounce must be default or sender, got %q", raw))
}

// parseDkimFlag reads --dkim: default, key:<id> or set:<id>. An id must have
// the exact shape core mints: core looks it up byte for byte, so a
// lower-cased one is a 404 there and a usage error here.
func parseDkimFlag(raw string) (*coreapi.DomainDkimMode, error) {
	v := strings.TrimSpace(raw)
	if strings.EqualFold(v, "default") {
		return &coreapi.DomainDkimMode{}, nil
	}
	kind, id, ok := strings.Cut(v, ":")
	if !ok || (kind != "key" && kind != "set") {
		return nil, usageError(fmt.Errorf("--dkim must be default, key:<id> or set:<id>, got %q", raw))
	}
	if !isULID(id) {
		list := "accounts dkim-keys list"
		if kind == "set" {
			list = "accounts selector-sets list"
		}
		return nil, usageError(fmt.Errorf("--dkim %s: %q is not an id (a 26-character upper-case ULID; openemail %s)", v, id, list))
	}
	if kind == "key" {
		return &coreapi.DomainDkimMode{Key: id}, nil
	}
	return &coreapi.DomainDkimMode{SelectorSet: id}, nil
}

func registerDomainModeCompletion(cmd *cobra.Command) {
	registerEnumFlagCompletion(cmd, "bounce", "default", "sender")
	_ = cmd.RegisterFlagCompletionFunc("dkim", func(_ *cobra.Command, _ []string, _ string) ([]string, cobra.ShellCompDirective) {
		return []string{"default", "key:", "set:"}, cobra.ShellCompDirectiveNoSpace | cobra.ShellCompDirectiveNoFileComp
	})
}

// bounceModeLine is the Bounce row of `domains get`.
func bounceModeLine(d *coreapi.Domain) string {
	switch d.Bounce {
	case "":
		return "not reported"
	case "default":
		return "default (bounces return here through oe-bounce." + d.Domain + ")"
	case "sender":
		return "sender (envelope sender kept; bounces go to the sender's own systems)"
	}
	return d.Bounce
}

// dkimModeLine is the DKIM row of `domains get`.
func dkimModeLine(d *coreapi.Domain) string {
	m := d.DKIM
	switch {
	case m == nil:
		return "not reported"
	case m.Key != "":
		return "key " + m.Key + " (the account's own key; accounts dkim-keys get " + m.Key + ")"
	case m.SelectorSet != "":
		return "selector set " + m.SelectorSet + " (accounts selector-sets get " + m.SelectorSet + ")"
	case m.IsDefault():
		return "default (the platform key under oe1 and oe2)"
	}
	return m.String()
}

// dkimModeShort is the DKIM column of `domains list`: the arm without the
// 26-character id, which `get` shows.
func dkimModeShort(m *coreapi.DomainDkimMode) string {
	if m == nil {
		return "-"
	}
	kind, _, _ := strings.Cut(m.String(), ":")
	return kind
}

// warnModeNotStored says so when a re-run of `domains create` asked for a
// mode core did not store: core judges the modes on a re-POST and then never
// writes them, answering 200 either way, so the response's modes are the
// only sign. A core that reports no mode gives nothing to compare.
func warnModeNotStored(a *app, d *coreapi.Domain, bounce string, dkim *coreapi.DomainDkimMode) {
	var want []string
	if bounce != "" && d.Bounce != "" && d.Bounce != bounce {
		want = append(want, "--bounce "+bounce)
	}
	if dkim != nil && d.DKIM != nil && d.DKIM.String() != dkim.String() {
		want = append(want, "--dkim "+dkim.String())
	}
	if len(want) == 0 {
		return
	}
	stored := "not reported"
	if d.DKIM != nil {
		stored = d.DKIM.String()
	}
	a.out.Warnf("%s already exists, and a re-run of create never changes its sending modes (bounce %s, dkim %s).",
		d.Domain, orDash(d.Bounce), stored)
	a.out.Msgf("  to change them: openemail domains update %s %s", d.Domain, strings.Join(want, " "))
}
