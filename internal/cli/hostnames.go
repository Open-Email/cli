package cli

import (
	"fmt"
	"io"
	"strings"

	"github.com/spf13/cobra"

	"github.com/Open-Email/cli/internal/coreapi"
)

// hostnameServices is the fixed set core defines. Listed here so `set` can
// refuse a typo locally with a useful message instead of a 404 from a path
// segment the server never matched.
var hostnameServices = []string{"mail", "smtp", "webmail", "dav", "mx"}

// newDomainHostnamesCmd is the vanity-hostname surface: a customer's own
// `mail.`/`smtp.`/`webmail.`/`dav.` names in front of the platform services.
//
// The shape mirrors what the feature actually is — a CLAIM, then a DNS change
// the customer makes, then a CHECK that decides whether anything is served. So
// `set` never reports success at serving; only `check` (or a later `list`) can.
func newDomainHostnamesCmd(a *app) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "hostnames",
		Short: "Vanity hostnames — the domain's own names for mail, smtp, webmail, dav and mx",
		Long: "Put a customer's OWN hostnames in front of the platform services: they publish one " +
			"CNAME per service and their users configure `mail.acme.com` rather than a platform " +
			"hostname. The `mx` slot is the exception: an MX target cannot be a CNAME (RFC 2181), " +
			"so that name is DELEGATED instead — publish the NS records the claim reports, and the " +
			"platform serves its addresses.\n\n" +
			"Claiming is not serving. A claim records that the hostname belongs to this domain (it " +
			"must be a strict subdomain of it); nothing is served until `hostnames check` sees the " +
			"CNAME (or, for mx, the NS delegation) actually pointing at the platform. A record that " +
			"is later removed stops being served on the next check.\n\n" +
			"One mx hostname can serve many domains: other domains of the same account name it with " +
			"`domains create|update <domain> --mx-host <hostname>`, and their DNS checklist then asks for " +
			"an MX record pointing at it. While any domain names it, the hostname cannot be released or " +
			"replaced; a domain that names one cannot claim an mx hostname of its own.",
	}
	cmd.AddCommand(
		newHostnamesListCmd(a),
		newHostnamesSetCmd(a),
		newHostnamesDeleteCmd(a),
		newHostnamesCheckCmd(a),
	)
	return cmd
}

func newHostnamesListCmd(a *app) *cobra.Command {
	return &cobra.Command{
		Use:   "list <domain>",
		Short: "Show every service slot, its hostname and the last check's verdict",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			client, err := a.authedClient()
			if err != nil {
				return err
			}
			res, err := client.ListDomainHostnames(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			a.out.Emit(res, func(w io.Writer) { printHostnames(w, a.out, res) })
			return nil
		},
	}
}

func newHostnamesSetCmd(a *app) *cobra.Command {
	return &cobra.Command{
		Use:   "set <domain> <service> <hostname>",
		Short: "Claim a hostname for one service (mail | smtp | webmail | dav | mx)",
		Long: "Claim a hostname for one service. It must be a STRICT subdomain of the domain — which is " +
			"what makes ownership self-evident, since the domain's own control was already proved.\n\n" +
			"The claim is CHECKED as it is recorded: a CNAME that is already published verifies on the " +
			"spot, and one that is not is reported as missing, with the record to publish. " +
			"`hostnames check` re-runs the same check later.\n\n" +
			"The mx slot is refused on a domain that names another domain's mx hostname as its MX host " +
			"(clear it first with `domains update <domain> --clear-mx-host`), and replacing an mx hostname " +
			"is refused while other domains name it.",
		Args: cobra.ExactArgs(3),
		RunE: func(cmd *cobra.Command, args []string) error {
			domain, service, hostname := args[0], strings.ToLower(args[1]), args[2]
			if !isHostnameService(service) {
				return fmt.Errorf("unknown service %q (want one of: %s)", service, strings.Join(hostnameServices, ", "))
			}
			client, err := a.authedClient()
			if err != nil {
				return err
			}
			res, err := client.SetDomainHostname(cmd.Context(), domain, service, hostname)
			if err != nil {
				return err
			}
			a.out.Emit(res, func(w io.Writer) {
				printHostnames(w, a.out, res)
				// Say what is left to do, in the customer's terms — read off the
				// verdict the claim came back with, so a customer who published
				// first is told they are done rather than told to publish.
				slot := slotFor(res, service)
				if slot == nil || (slot.Target == nil && len(slot.NsTargets) == 0) {
					return
				}
				switch {
				case slot.Status != nil && slot.Status.CF != nil && slot.Status.CF.Configured && !slot.Status.CF.Provisioned:
					a.out.Msgf("%s", a.out.Dim("We could not set this hostname up on our side — that is not your DNS. Try `hostnames check` again in a minute."))
				case slot.VerifiedAt != nil:
					a.out.Msgf("%s verified — nothing more to publish.", hostname)
				case len(slot.NsTargets) > 0:
					// The mx slot is a DELEGATION, not a CNAME (RFC 2181): the
					// customer hands us the NAME and we serve its addresses.
					for _, ns := range slot.NsTargets {
						a.out.Msgf("Publish: %s NS %s", hostname, ns)
					}
					a.out.Msgf("%s", a.out.Dim("NS records, not a CNAME — an MX target cannot be a CNAME. Publish ALL of them; a partial or mixed set will not verify."))
					a.out.Msgf("%s", a.out.Dim("Then run `openemail domains hostnames check "+domain+"`, and point your MX record at "+hostname+" once verified."))
				default:
					a.out.Msgf("Publish: %s CNAME %s", hostname, *slot.Target)
					// mail/smtp need a plain, unintercepted CNAME. That only ever
					// bites a customer on Cloudflare (proxied by default there), so
					// name that one case and say nothing for everyone else.
					if slot.DirectOnly {
						a.out.Msgf("%s", a.out.Dim("If your DNS is on Cloudflare: set it to DNS only (grey cloud) — a proxied record will not work."))
					}
					a.out.Msgf("%s", a.out.Dim("Then run `openemail domains hostnames check "+domain+"`."))
				}
			})
			return nil
		},
	}
}

func newHostnamesDeleteCmd(a *app) *cobra.Command {
	return &cobra.Command{
		Use:   "delete <domain> <service>",
		Short: "Release a service's vanity hostname",
		Long: "Release the hostname claimed for one service. For webmail and dav this also removes the " +
			"Cloudflare custom hostname, and the command FAILS if that removal fails — leaving a " +
			"hostname serving a domain OpenEmail no longer hosts would be worse than a retryable error.\n\n" +
			"An mx hostname that other domains of the account name as their MX host cannot be released " +
			"until they stop naming it (`domains update <domain> --clear-mx-host`, or --mx-host another one); " +
			"`domains list` shows each domain's MX host.",
		Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			service := strings.ToLower(args[1])
			if !isHostnameService(service) {
				return fmt.Errorf("unknown service %q (want one of: %s)", service, strings.Join(hostnameServices, ", "))
			}
			client, err := a.authedClient()
			if err != nil {
				return err
			}
			if err := client.DeleteDomainHostname(cmd.Context(), args[0], service); err != nil {
				return err
			}
			a.out.Emit(map[string]any{"deleted": true}, func(w io.Writer) {
				a.out.Msgf("Released the %s hostname for %s.", service, args[0])
			})
			return nil
		},
	}
}

func newHostnamesCheckCmd(a *app) *cobra.Command {
	var force bool
	cmd := &cobra.Command{
		Use:   "check <domain>",
		Short: "Re-check every claimed hostname and store the verdict",
		Long: "Re-resolve every claimed hostname and store the result. This is the only thing that makes " +
			"a hostname servable — and the only thing that un-makes it: a hostname whose CNAME no " +
			"longer points at the platform stops being served and stops being renewed.\n\n" +
			"Liveness is a resolver view, so it can lag your DNS provider by a few minutes. A verdict " +
			"is cached briefly; --force re-queries now.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			client, err := a.authedClient()
			if err != nil {
				return err
			}
			res, err := client.CheckDomainHostnames(cmd.Context(), args[0], force)
			if err != nil {
				return err
			}
			a.out.Emit(res, func(w io.Writer) { printHostnames(w, a.out, res) })
			return nil
		},
	}
	cmd.Flags().BoolVar(&force, "force", false, "bypass the cached verdict and re-check now")
	return cmd
}

func isHostnameService(s string) bool {
	for _, known := range hostnameServices {
		if s == known {
			return true
		}
	}
	return false
}

func slotFor(list *coreapi.DomainHostnameList, service string) *coreapi.DomainHostname {
	for i := range list.Hostnames {
		if list.Hostnames[i].Service == service {
			return &list.Hostnames[i]
		}
	}
	return nil
}

func printHostnames(w io.Writer, p *Printer, list *coreapi.DomainHostnameList) {
	rows := make([][]string, 0, len(list.Hostnames))
	for _, h := range list.Hostnames {
		hostname := "—"
		if h.Hostname != nil {
			hostname = *h.Hostname
		}
		target := "not offered"
		if h.Target != nil {
			target = *h.Target
		} else if len(h.NsTargets) > 0 {
			target = "NS: " + strings.Join(h.NsTargets, ", ")
		}
		rows = append(rows, []string{h.Service, hostname, target, hostnameState(h)})
	}
	printTable(w, p, []string{"SERVICE", "HOSTNAME", "TARGET", "STATE"}, rows)
	// The mx verdict carries a caveat the STATE column cannot: when the parent
	// zone could not be read, the delegation was confirmed from OUR side, which
	// proves it reaches us and nothing about what else is delegated beside us.
	// Said plainly, because "verified" otherwise reads as a stronger check than
	// the one that ran.
	if delegationFromResponder(list) {
		fmt.Fprintln(w)
		fmt.Fprintln(w, p.Dim("the mx delegation was read from our own nameservers, not from your parent zone — that proves the delegation reaches us, not that ours are the only nameservers listed there"))
	}
	// Said after the table rather than instead of it: an operator may have
	// provisioned rows with a system key on an account that cannot claim its
	// own, and those are exactly the rows worth still showing.
	if !list.CanClaim {
		fmt.Fprintln(w)
		fmt.Fprintln(w, p.Dim("custom hostnames are not enabled on this account — a claim will be refused"))
	}
}

// delegationFromResponder reports whether any slot's NS verdict came from the
// platform responder rather than the customer's parent zone (core's
// `delegationSource`) — the case where an `ok` is weaker than it looks.
func delegationFromResponder(list *coreapi.DomainHostnameList) bool {
	for _, h := range list.Hostnames {
		if h.Status != nil && h.Status.DelegationSource == "responder" {
			return true
		}
	}
	return false
}

// hostnameState collapses the row into the one thing an operator wants to read
// off a list: what is this hostname doing right now, and if not working, why.
//
// VerifiedAt is the authority — it is what the edges enumerate — and everything
// after it is the reason a verified hostname might still not be answering yet.
func hostnameState(h coreapi.DomainHostname) string {
	if h.Hostname == nil {
		return "unclaimed"
	}
	if h.VerifiedAt == nil {
		if h.Status == nil {
			return "claimed, not checked"
		}
		switch h.Status.CNAME {
		case "missing":
			return "CNAME not published"
		case "mismatch":
			return "CNAME points elsewhere"
		case "unknown":
			return "DNS unavailable"
		}
		switch h.Status.NS {
		case "missing":
			return "NS records not published"
		case "mismatch":
			return "NS records don't match ours"
		case "unknown":
			return "DNS unavailable"
		}
		// For mail and smtp a CAA block is what refuses verification. For mx it
		// is not (see below), so an unverified mx is not "blocked by CAA".
		if h.Status.CAA == "blocked" && (h.Service == "mail" || h.Service == "smtp") {
			return "blocked by CAA"
		}
		return "not verified"
	}
	state := "verified"
	if h.Status != nil {
		if h.Status.CF != nil {
			if !h.Status.CF.Configured {
				return "verified (not provisioned)"
			}
			// Not a pending state: nothing is being issued, and waiting will not
			// change that. Named for whose problem it is, because it is ours.
			if !h.Status.CF.Provisioned {
				return "setup FAILED on our side"
			}
			if !h.Status.CF.Ready {
				return "verified, certificate pending"
			}
			return "live"
		}
		switch h.Status.Certificate {
		case "live":
			return "live"
		case "pending":
			// Sampled from one node behind round-robin DNS, so this is expected
			// for a few minutes after verification and never on its own a fault.
			return "verified, certificate pending"
		}
		// mx only, display: is the platform responder answering for the name?
		switch h.Status.Resolution {
		case "ok":
			state = "live"
		case "none":
			state = "verified, propagating"
		}
		// mx only: a CAA block leaves verification alone and keeps the name out
		// of the certificate feed, so no new certificate is ordered and an
		// issued one lapses at expiry. A bare "live" would hide that until the
		// TLS handshakes start failing.
		if h.Service == "mx" && h.Status.CAA == "blocked" {
			state += ", CAA blocks new certificates"
		}
	}
	return state
}
