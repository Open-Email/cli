package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/Open-Email/cli/internal/coreapi"
	"github.com/spf13/cobra"
)

func newDomainsCmd(a *app) *cobra.Command {
	cmd := &cobra.Command{
		Use:     "domains",
		Aliases: []string{"domain"},
		Short:   "Manage domains",
	}
	cmd.AddCommand(
		newDomainListCmd(a),
		newDomainCreateCmd(a),
		newDomainGetCmd(a),
		newDomainUpdateCmd(a),
		newDomainDNSCmd(a),
		newDomainHostnamesCmd(a),
		newDomainDeleteCmd(a),
		newDomainTrafficCmd(a),
		newDomainEventsCmd(a),
		newDomainDmarcCmd(a),
		newDomainDmarcSourcesCmd(a),
		newDomainDmarcReportsCmd(a),
		newEventWebhookCmd(a, eventWebhookDomain),
	)
	return cmd
}

func newDomainListCmd(a *app) *cobra.Command {
	var (
		all     bool
		counts  bool
		usage   bool
		account string
		limit   int
		cursor  string
	)
	cmd := &cobra.Command{
		Use:     "list",
		Aliases: []string{"ls"},
		Short:   "List domains",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if cmd.Flags().Changed("account") && account == "" {
				return usageError(errors.New("--account must not be empty"))
			}
			client, err := a.authedClient()
			if err != nil {
				return err
			}
			ctx := cmd.Context()
			opts := coreapi.ListDomainsOptions{
				AccountID:     account,
				MailboxCounts: counts,
				Usage:         usage,
				Limit:         limit,
				Cursor:        cursor,
			}
			var items []coreapi.Domain
			next := ""
			if all {
				items, err = coreapi.Depaginate(ctx, func(ctx context.Context, cur string) (coreapi.Page[coreapi.Domain], error) {
					pageOpts := opts
					pageOpts.Cursor = cur
					return client.ListDomainsWithOptions(ctx, pageOpts)
				})
			} else {
				var page coreapi.Page[coreapi.Domain]
				page, err = client.ListDomainsWithOptions(ctx, opts)
				items, next = page.Items, page.NextCursor
			}
			if err != nil {
				return err
			}
			a.out.Emit(map[string]any{"domains": items, "nextCursor": next}, func(w io.Writer) {
				// MX HOST is where to look before releasing a vanity mx hostname:
				// core refuses that (hostname_in_use) while any domain names it.
				headers := []string{"DOMAIN", "ENABLED", "RECEIVING", "SENDING", "FBL", "DMARC RUA", "ALIAS OF", "MX HOST"}
				if counts {
					headers = append(headers, "MAILBOXES")
				}
				if usage {
					headers = append(headers, "MAIL BYTES", "PIM BYTES")
				}
				rows := make([][]string, 0, len(items))
				for _, d := range items {
					row := []string{
						d.Domain, boolYN(d.Enabled), boolYN(d.Receiving), boolYN(d.Sending),
						boolYN(d.FBL), boolYN(d.DMARC), strOr(d.AliasOf, "—"), strOr(d.MxHost, "—"),
					}
					if counts {
						mc := "—"
						if d.MailboxCount != nil {
							mc = fmt.Sprintf("%d", *d.MailboxCount)
						}
						row = append(row, mc)
					}
					if usage {
						ub, pb := "—", "—"
						if d.UsedBytes != nil {
							ub = fmtBytes(*d.UsedBytes)
						}
						if d.PimBytes != nil {
							pb = fmtBytes(*d.PimBytes)
						}
						row = append(row, ub, pb)
					}
					rows = append(rows, row)
				}
				printTable(w, a.out, headers, rows)
				a.moreHint(next)
			})
			return nil
		},
	}
	cmd.Flags().BoolVar(&all, "all", false, "fetch every page")
	cmd.Flags().BoolVar(&counts, "counts", false, "include mailbox count per domain")
	cmd.Flags().BoolVar(&usage, "usage", false, "include sampled mail and PIM storage usage per domain")
	cmd.Flags().StringVar(&account, "account", "", "filter by account ID (system keys only)")
	cmd.Flags().IntVar(&limit, "limit", 0, "page size (1–200)")
	cmd.Flags().StringVar(&cursor, "cursor", "", "pagination cursor")
	return cmd
}

func newDomainCreateCmd(a *app) *cobra.Command {
	var (
		enabled, sendVerified, fbl, dmarc, platform bool
		jmap, dav, itip, sendOnly, receiveOnly      bool
		subaddressing                               bool
		aliasOf, account, mxHost                    string
	)
	cmd := &cobra.Command{
		Use:   "create <domain>",
		Short: "Create a domain",
		Long: "Create a domain. Booleans default to core's values when omitted " +
			"(enabled true; send-only/fbl/dmarc false); pass e.g. --send-only or --enabled=false to override.\n\n" +
			"Sending is EARNED, not set: publish the bounce and DKIM records and re-run this command. " +
			"--send-verified is the operator override for a platform domain that never onboards (system keys only; " +
			"ignored for account keys).\n\n" +
			"--send-only creates a SEND-ONLY domain: its mailboxes stay with another provider and only sending " +
			"moves here. The platform then treats the domain as external for delivery (mail from your own " +
			"mailboxes to it is relayed to its MX like any other address, group members there are forwards), " +
			"the MX record is left out of the DNS checklist, and mail reaching OpenEmail's MX for it directly is refused. " +
			"Flip it later with `domains update --send-only=false`.\n\n" +
			"--mx-host names a vanity MX hostname that ANOTHER domain of this account claims (its mx hostname, " +
			"`domains hostnames set <that-domain> mx <hostname>`), so one MX name serves many domains. The DNS " +
			"checklist then asks for an MX record pointing at it, with OpenEmail's MX host still accepted, and counts " +
			"it live once that claim is verified. Delivery follows the domain's receiving settings. With --send-only, " +
			"the checklist has no MX record. Existing DNS can prove control without a TXT record when every MX record names " +
			"the hostname and the claiming domain is eligible to lend proof. A re-run without --mx-host proves with the hostname the domain stores. " +
			"A re-run never changes it on a domain that exists; use `domains update --mx-host`.\n\n" +
			"System keys must choose ownership explicitly: --account <id> for a tenant domain, or " +
			"--platform for a platform domain owned by no account (operator-only; invisible to every tenant). " +
			"Account keys need neither — they always own what they create.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			client, err := a.authedClient()
			if err != nil {
				return err
			}
			if platform && cmd.Flags().Changed("account") {
				return usageError(errors.New("--account and --platform are mutually exclusive"))
			}
			in := coreapi.DomainCreateInput{
				Domain:        args[0],
				Enabled:       boolPtrIfChanged(cmd, "enabled", enabled),
				SendVerified:  boolPtrIfChanged(cmd, "send-verified", sendVerified),
				SendOnly:      boolPtrIfChanged(cmd, "send-only", sendOnly),
				ReceiveOnly:   boolPtrIfChanged(cmd, "receive-only", receiveOnly),
				FBL:           boolPtrIfChanged(cmd, "fbl", fbl),
				DMARC:         boolPtrIfChanged(cmd, "dmarc", dmarc),
				JMAP:          boolPtrIfChanged(cmd, "jmap", jmap),
				DAV:           boolPtrIfChanged(cmd, "dav", dav),
				ITIP:          boolPtrIfChanged(cmd, "itip", itip),
				Subaddressing: boolPtrIfChanged(cmd, "subaddressing", subaddressing),
				Platform:      platform,
			}
			if cmd.Flags().Changed("alias-of") {
				if aliasOf == "" {
					return usageError(errors.New("--alias-of must not be empty"))
				}
				in.AliasOf = &aliasOf
			}
			// A domain being created has no MX host to clear, so an empty one
			// means nothing; core would answer it 400 validation_failed.
			if cmd.Flags().Changed("mx-host") {
				if mxHost == "" {
					return usageError(errors.New("--mx-host must not be empty"))
				}
				in.MxHost = &mxHost
			}
			if cmd.Flags().Changed("account") {
				if account == "" {
					return usageError(errors.New("--account must not be empty"))
				}
				in.AccountID = &account
			}
			d, records, err := client.CreateDomain(cmd.Context(), in)
			if err != nil {
				// The refusal carries the record to publish. Render it instead of
				// a bare error code: a first-run customer's next action IS this
				// record, and deriving its name or the account token client-side
				// would duplicate platform config and drift.
				if rec, ok := coreapi.VerificationRecord(err); ok {
					a.out.Emit(map[string]any{"error": "domain_not_verified", "record": rec}, func(w io.Writer) {
						a.out.Warnf("%s is not verified yet.", args[0])
						fmt.Fprintln(w, "Publish this DNS record, then run the same command again:")
						fmt.Fprintln(w)
						printDNSRecords(w, a.out, []coreapi.DNSRecordCheck{{DNSRecord: rec}}, false)
						// Core's record stays the TXT whichever route failed, so the
						// MX route is the CLI's to name, and only for a hostname the
						// user typed: a re-run without the flag proves with the stored
						// one, which this side does not know.
						if in.MxHost != nil {
							fmt.Fprintln(w)
							fmt.Fprintf(w, "You can also prove control through existing DNS when every MX record of %s already names %s.\n", args[0], *in.MxHost)
							fmt.Fprintln(w, a.out.Dim("That proves control while "+*in.MxHost+" is claimed by another domain of this account whose own control is proven (its claim verified, or that domain not itself created through an MX proof)."))
							fmt.Fprintln(w, "Keep the current mail routing in place until the domain and its recipients are ready to receive here.")
						}
					})
					return errSilent
				}
				return err
			}
			a.out.Emit(map[string]any{"domain": d, "records": records}, func(w io.Writer) {
				a.out.Successf("Domain %s is verified", d.Domain)
				printDomain(w, a.out, d)
				printOnboardingNext(w, a.out, d, records)
			})
			return nil
		},
	}
	cmd.Flags().BoolVar(&enabled, "enabled", true, "domain is enabled")
	cmd.Flags().BoolVar(&sendVerified, "send-verified", false, "(system keys) mark the send records as already proven — for a platform domain that never onboards; account keys earn it from DNS and this flag is ignored")
	cmd.Flags().BoolVar(&sendOnly, "send-only", false, "SEND-ONLY domain: mailboxes stay with another provider, only sending moves here — the platform relays mail for it to its own MX, asks for no MX record, and refuses mail reaching OpenEmail's MX for it")
	cmd.Flags().BoolVar(&receiveOnly, "receive-only", false, "RECEIVE-ONLY domain: mail arrives here, outbound goes through another provider — the bounce and DKIM records leave the DNS checklist and the verdict, and sending is never activated. Mutually exclusive with --send-only")
	cmd.Flags().BoolVar(&fbl, "fbl", false, "FBL ingestion domain (parses DSN/ARF reports; mutually exclusive with alias)")
	cmd.Flags().BoolVar(&dmarc, "dmarc", false, "DMARC report-ingestion domain: swallows every local part and parses arriving aggregate (RUA) reports — NOT the _dmarc DNS record")
	cmd.Flags().BoolVar(&jmap, "jmap", false, "JMAP autodiscovery: adds the _jmap._tcp SRV record to this domain's DNS checklist")
	cmd.Flags().BoolVar(&dav, "dav", false, "CalDAV/CardDAV autodiscovery: adds the _caldavs._tcp/_carddavs._tcp SRV + TXT records to the checklist")
	cmd.Flags().BoolVar(&itip, "itip", true, "inbound iTIP auto-apply (on by default): file arriving invitations into the recipient's calendar and let CalDAV clients such as Apple Calendar invite through the server; --itip=false leaves arriving invitations as ordinary mail")
	cmd.Flags().BoolVar(&subaddressing, "subaddressing", true, "plus-addressing (on by default): mail to alice+anything@ reaches alice@, and alice+*@ is a permitted sender family; --subaddressing=false makes + an ordinary character on this domain")
	cmd.Flags().StringVar(&aliasOf, "alias-of", "", "make this domain an alias of another")
	cmd.Flags().StringVar(&mxHost, "mx-host", "", "vanity MX hostname another domain of this account claims (its mx hostname): the DNS checklist asks for an MX record pointing at it, and existing MX records that all name it can prove control without a TXT record. On a re-run for a domain that exists it is still checked and used to prove control, but never stored; change it with domains update --mx-host")
	cmd.Flags().StringVar(&account, "account", "", "owning account id (system keys; account keys always own their domains)")
	cmd.Flags().BoolVar(&platform, "platform", false, "platform domain owned by no account (system keys only; invisible to tenants)")
	if eagerProfileRole() != coreapi.PrincipalSystem {
		_ = cmd.Flags().MarkHidden("send-verified")
		_ = cmd.Flags().MarkHidden("account")
		_ = cmd.Flags().MarkHidden("platform")
	}
	return cmd
}

// newDomainDNSCmd exposes the health check. It REPORTS only: it never creates a
// domain and never activates sending — `domains create` (create-or-advance) is
// the single path that moves a domain's state, so there is one writer of it.
func newDomainDNSCmd(a *app) *cobra.Command {
	var force bool
	cmd := &cobra.Command{
		Use:   "dns <domain>",
		Short: "Show the DNS records a domain needs and whether each is live",
		Long: "Show the DNS records this domain needs (MX for receiving; the oe-bounce CNAME and both " +
			"DKIM CNAMEs for sending; a recommended DMARC; and the JMAP/DAV SRV records where enabled) " +
			"and whether each resolves.\n\n" +
			"The \"spf\" kind is that oe-bounce CNAME, not a TXT record at your apex: outbound mail " +
			"carries a return path inside the subdomain, so SPF is evaluated — and aligned — there.\n\n" +
			"Liveness is a resolver view, so it can lag your DNS provider by a few minutes. A verdict is " +
			"cached briefly; --force re-queries now. When DNS cannot be queried at all the records are " +
			"still listed with liveness shown as \"?\" — unknown, not missing.\n\n" +
			"This command only reports. To activate sending, publish the records and re-run " +
			"`openemail domains create <domain>`.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			client, err := a.authedClient()
			if err != nil {
				return err
			}
			res, err := client.CheckDomainDNS(cmd.Context(), args[0], force)
			if err != nil {
				return err
			}
			a.out.Emit(res, func(w io.Writer) {
				if res.ResolverUnavailable {
					a.out.Warnf("DNS could not be queried — liveness is unknown, not failing.")
				}
				printDNSRecords(w, a.out, res.Records, true)
				printDNSFindings(w, res.Records)
				if res.Cached {
					a.out.Msgf("%s", a.out.Dim("Cached verdict; pass --force to re-query."))
				}
			})
			return nil
		},
	}
	cmd.Flags().BoolVar(&force, "force", false, "bypass the cached verdict and re-query DNS now")
	return cmd
}

func newDomainGetCmd(a *app) *cobra.Command {
	return &cobra.Command{
		Use:     "get <domain>",
		Aliases: []string{"show"},
		Short:   "Show a domain",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			client, err := a.authedClient()
			if err != nil {
				return err
			}
			d, err := client.GetDomain(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			a.out.Emit(d, func(w io.Writer) { printDomain(w, a.out, d) })
			return nil
		},
	}
}

func newDomainUpdateCmd(a *app) *cobra.Command {
	var (
		enabled, fbl, dmarc   bool
		jmap, dav, itip       bool
		subaddressing         bool
		sendOnly, receiveOnly bool
		aliasOf, mxHost       string
		clearAlias            bool
		clearMxHost           bool
	)
	cmd := &cobra.Command{
		Use:   "update <domain>",
		Short: "Update a domain",
		Long: "Update a domain's own settings. Sending is earned from DNS (re-run `domains create`), and " +
			"holding or stopping it is an operator action: openemail admin hold domain <domain> --pause|--stop, " +
			"openemail admin verify-sending <domain>.\n\n" +
			"--mx-host points the DNS checklist's MX record at a vanity MX hostname that ANOTHER domain of this " +
			"account claims (its mx hostname); --clear-mx-host goes back to OpenEmail's MX host. A domain that claims " +
			"an mx hostname of its own cannot also name one: release its own first (`domains hostnames delete <domain> mx`). " +
			"Neither flag combines with --alias-of: make the domain an alias and set its MX host in two updates.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			client, err := a.authedClient()
			if err != nil {
				return err
			}
			if clearAlias && cmd.Flags().Changed("alias-of") {
				return usageError(errors.New("--clear-alias and --alias-of are mutually exclusive"))
			}
			if clearMxHost && cmd.Flags().Changed("mx-host") {
				return usageError(errors.New("--clear-mx-host and --mx-host are mutually exclusive"))
			}
			// Core refuses a body that makes the domain an alias and carries
			// mxHost at all, a null included (400 alias_mx_host_exclusive), so
			// nothing half-applies. Said here, before the request.
			if cmd.Flags().Changed("alias-of") && (clearMxHost || cmd.Flags().Changed("mx-host")) {
				return usageError(errors.New("--alias-of cannot be combined with --mx-host or --clear-mx-host: make the domain an alias and set its MX host in two updates"))
			}
			patch := map[string]any{}
			if cmd.Flags().Changed("enabled") {
				patch["enabled"] = enabled
			}
			// The owner's MODE: --send-only turns receiving off here (the domain's
			// own MX becomes the authority for its mail), --send-only=false turns
			// it back on.
			if cmd.Flags().Changed("send-only") {
				patch["sendOnly"] = sendOnly
			}
			// Its mirror: --receive-only stops asking for the send records (and
			// stops sending being activated), --receive-only=false asks again.
			if cmd.Flags().Changed("receive-only") {
				patch["receiveOnly"] = receiveOnly
			}
			if cmd.Flags().Changed("fbl") {
				patch["fbl"] = fbl
			}
			if cmd.Flags().Changed("dmarc") {
				patch["dmarc"] = dmarc
			}
			if cmd.Flags().Changed("jmap") {
				patch["jmap"] = jmap
			}
			if cmd.Flags().Changed("dav") {
				patch["dav"] = dav
			}
			if cmd.Flags().Changed("itip") {
				patch["itip"] = itip
			}
			if cmd.Flags().Changed("subaddressing") {
				patch["subaddressing"] = subaddressing
			}
			if clearAlias {
				patch["aliasOf"] = nil
			} else if cmd.Flags().Changed("alias-of") {
				if aliasOf == "" {
					return usageError(errors.New("--alias-of must not be empty; use --clear-alias to remove an alias"))
				}
				patch["aliasOf"] = aliasOf
			}
			if clearMxHost {
				patch["mxHost"] = nil
			} else if cmd.Flags().Changed("mx-host") {
				if mxHost == "" {
					return usageError(errors.New("--mx-host must not be empty; use --clear-mx-host to remove the MX host"))
				}
				patch["mxHost"] = mxHost
			}
			if len(patch) == 0 {
				return usageError(errors.New("nothing to update"))
			}
			d, err := client.UpdateDomain(cmd.Context(), args[0], patch)
			if err != nil {
				return err
			}
			a.out.Emit(d, func(w io.Writer) {
				a.out.Successf("Updated domain %s", d.Domain)
				printDomain(w, a.out, d)
			})
			return nil
		},
	}
	cmd.Flags().BoolVar(&enabled, "enabled", false, "set enabled")
	cmd.Flags().BoolVar(&sendOnly, "send-only", false, "make the domain SEND-ONLY: mailboxes stay with another provider, only sending is here — the platform relays mail for it to its own MX and drops the MX record from the DNS checklist. --send-only=false turns receiving here back on")
	cmd.Flags().BoolVar(&receiveOnly, "receive-only", false, "make the domain RECEIVE-ONLY: mail arrives here, outbound goes through another provider — the bounce and DKIM records leave the DNS checklist and the verdict. --receive-only=false asks for them again")
	cmd.Flags().BoolVar(&fbl, "fbl", false, "set the FBL ingestion flag")
	cmd.Flags().BoolVar(&dmarc, "dmarc", false, "set the DMARC report-ingestion flag (aggregate/RUA parsing — NOT the _dmarc DNS record)")
	cmd.Flags().BoolVar(&jmap, "jmap", false, "set JMAP autodiscovery (adds the _jmap._tcp SRV record to the DNS checklist)")
	cmd.Flags().BoolVar(&dav, "dav", false, "set CalDAV/CardDAV autodiscovery (adds the _caldavs._tcp/_carddavs._tcp SRV + TXT records)")
	cmd.Flags().BoolVar(&itip, "itip", false, "set inbound iTIP auto-apply: file arriving invitations into the recipient's calendar and let CalDAV clients such as Apple Calendar invite through the server (domains have it on unless switched off; --itip=false leaves arriving invitations as ordinary mail)")
	cmd.Flags().BoolVar(&subaddressing, "subaddressing", true, "set plus-addressing: whether mail to alice+anything@ reaches alice@ and alice+*@ may send (on by default); --subaddressing=false makes + an ordinary character on this domain")
	cmd.Flags().StringVar(&aliasOf, "alias-of", "", "make this domain an alias of another")
	cmd.Flags().BoolVar(&clearAlias, "clear-alias", false, "clear the alias (make it a normal domain)")
	cmd.Flags().StringVar(&mxHost, "mx-host", "", "point the DNS checklist's MX record at a vanity MX hostname another domain of this account claims (its mx hostname); refused while this domain claims an mx hostname of its own")
	cmd.Flags().BoolVar(&clearMxHost, "clear-mx-host", false, "clear the MX host: the DNS checklist asks for OpenEmail's MX host again")
	return cmd
}

func newDomainDeleteCmd(a *app) *cobra.Command {
	var yes bool
	cmd := &cobra.Command{
		Use:     "delete <domain>",
		Aliases: []string{"rm"},
		Short:   "Delete a domain (refused while routes/patterns/aliases reference it)",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			client, err := a.authedClient()
			if err != nil {
				return err
			}
			if !yes && !confirm(fmt.Sprintf("Delete domain %s?", args[0])) {
				return usageError(errors.New("aborted (pass --yes to skip confirmation)"))
			}
			if err := client.DeleteDomain(cmd.Context(), args[0]); err != nil {
				return err
			}
			a.out.Emit(map[string]any{"deleted": true, "domain": args[0]}, func(w io.Writer) {
				a.out.Successf("Deleted domain %s", args[0])
			})
			return nil
		},
	}
	cmd.Flags().BoolVarP(&yes, "yes", "y", false, "skip the confirmation prompt")
	return cmd
}

func newDomainTrafficCmd(a *app) *cobra.Command {
	var rng string
	cmd := &cobra.Command{
		Use:   "traffic <domain>",
		Short: "Show traffic aggregates for a domain (sampled estimates)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			client, err := a.authedClient()
			if err != nil {
				return err
			}
			tr, err := client.GetDomainTraffic(cmd.Context(), args[0], rng)
			if err != nil {
				return err
			}
			a.out.Emit(tr, func(w io.Writer) {
				a.out.Msgf("%s — %s (estimated, ~%dd retention)", a.out.Bold(tr.Domain), tr.Range, tr.RetentionDays)
				// See newAccountTrafficCmd: forwarded is a subset of outbound the
				// outcome table cannot otherwise show.
				a.out.Msgf("  total: %d events (%d forwarded), %s", tr.Totals.Events, tr.Totals.Forwarded, fmtBytes(tr.Totals.Bytes))
				rows := make([][]string, 0, len(tr.Rows))
				for _, r := range tr.Rows {
					rows = append(rows, []string{r.Outcome, r.RouteKind, fmt.Sprintf("%d", r.Events), fmtBytes(r.Bytes)})
				}
				printTable(w, a.out, []string{"OUTCOME", "ROUTE KIND", "EVENTS", "BYTES"}, rows)
			})
			return nil
		},
	}
	cmd.Flags().StringVar(&rng, "range", "24h", "time range: 1h|6h|24h|7d|30d")
	return cmd
}

func newDomainEventsCmd(a *app) *cobra.Command {
	var (
		rng, outcome, source, cursor string
		limit                        int
		all                          bool
	)
	cmd := &cobra.Command{
		Use:   "events <domain>",
		Short: "Browse the per-event traffic log for a domain (authoritative, near-real-time)",
		Long: "List individual traffic events (from/to/time/outcome/subject/detail), newest first, " +
			"from the durable Iceberg log — distinct from the sampled `traffic` aggregate and from the " +
			"live mailbox event stream. Updated within a few minutes of delivery.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			client, err := a.authedClient()
			if err != nil {
				return err
			}
			ctx := cmd.Context()
			domain := args[0]
			var events []coreapi.TrafficEvent
			next := ""
			// Core echoes an explicit window as From and To, and a cursor page
			// keeps them, so every page of one walk carries the same pair. The
			// page printed below is the command's own object, not core's body,
			// so the pair reaches --json only through these two.
			var from, to string
			window := func(de *coreapi.DomainEvents) {
				if from == "" && to == "" {
					from, to = de.From, de.To
				}
			}
			if all {
				events, err = coreapi.Depaginate(ctx, func(ctx context.Context, cur string) (coreapi.Page[coreapi.TrafficEvent], error) {
					de, e := client.GetDomainEvents(ctx, domain, rng, outcome, source, limit, cur)
					if e != nil {
						return coreapi.Page[coreapi.TrafficEvent]{}, e
					}
					window(de)
					return coreapi.Page[coreapi.TrafficEvent]{Items: de.Events, NextCursor: strOr(de.NextCursor, "")}, nil
				})
			} else {
				var de *coreapi.DomainEvents
				de, err = client.GetDomainEvents(ctx, domain, rng, outcome, source, limit, cursor)
				if err == nil {
					events, next = de.Events, strOr(de.NextCursor, "")
					window(de)
				}
			}
			if err != nil {
				return err
			}
			page := map[string]any{"events": events, "nextCursor": next}
			// Absent when a range was read, as core sends them.
			if from != "" {
				page["from"] = from
			}
			if to != "" {
				page["to"] = to
			}
			a.out.Emit(page, func(w io.Writer) {
				rows := make([][]string, 0, len(events))
				for _, e := range events {
					rows = append(rows, []string{
						fmtEpoch(e.EventTime), e.Source, e.Outcome,
						truncate(strOr(e.EnvelopeFrom, "—"), 24),
						truncate(strOr(e.EnvelopeTo, "—"), 24),
						truncate(strOr(e.Subject, "—"), 32),
						truncate(strOr(e.Detail, "—"), 20),
					})
				}
				printTable(w, a.out, []string{"TIME", "SOURCE", "OUTCOME", "FROM", "TO", "SUBJECT", "DETAIL"}, rows)
				a.moreHint(next)
			})
			return nil
		},
	}
	cmd.Flags().StringVar(&rng, "range", "24h", "time range: 1h|6h|24h|7d|30d")
	cmd.Flags().StringVar(&outcome, "outcome", "", "filter by outcome (e.g. delivered, bounced, relayed)")
	cmd.Flags().StringVar(&source, "source", "", "filter by source (e.g. inbound, outbound, relay, webhook)")
	cmd.Flags().IntVar(&limit, "limit", 0, "page size (1–200)")
	cmd.Flags().StringVar(&cursor, "cursor", "", "pagination cursor")
	cmd.Flags().BoolVar(&all, "all", false, "fetch every page")
	return cmd
}

func printDomain(w io.Writer, p *Printer, d *coreapi.Domain) {
	rows := [][]string{
		{"Domain", d.Domain},
		// One row per direction, each naming WHY when the answer is no: a domain
		// held for suspension, one that was never set up to send, and one whose
		// owner switched it off are three different next steps.
		{"Receiving", receiveMode(d)},
		{"Sending", sendingMode(d)},
		{"Enabled", boolYN(d.Enabled)},
		{"FBL", boolYN(d.FBL)},
		{"DMARC ingestion", boolYN(d.DMARC)},
		{"JMAP autodiscovery", boolYN(d.JMAP)},
		{"DAV autodiscovery", boolYN(d.DAV)},
		{"Inbound iTIP", boolYN(d.ITIP)},
		{"Plus-addressing", boolYN(d.Subaddressing)},
		{"Alias of", strOr(d.AliasOf, "—")},
		{"MX host", mxHostLine(d)},
		{"Account", strOr(d.AccountID, "platform (no account)")},
		{"Created", fmtEpoch(d.CreatedAt)},
	}
	if d.DNSStatus != nil {
		rows = append(rows, []string{"DNS", fmtDNS(d.DNSStatus)})
	}
	printTable(w, p, []string{"FIELD", "VALUE"}, rows)
}

func fmtDNS(s *coreapi.DNSStatus) string {
	part := func(name string, v *bool) string {
		if v == nil {
			return name + "=?"
		}
		return name + "=" + boolYN(*v)
	}
	out := fmt.Sprintf("%s %s %s %s", part("mx", s.MX), part("spf", s.SPF), part("dkim", s.DKIM), part("dmarc", s.DMARC))
	if s.JMAP != nil {
		out += " " + part("jmap", s.JMAP)
	}
	if s.DAV != nil {
		out += " " + part("dav", s.DAV)
	}
	return out
}

// printDNSRecords renders records as copy-pasteable rows. withLiveness adds the
// resolver verdict column; "?" there means UNKNOWN (the resolver could not be
// reached), which is deliberately distinct from a "no" the customer can fix.
func printDNSRecords(w io.Writer, p *Printer, records []coreapi.DNSRecordCheck, withLiveness bool) {
	head := []string{"KIND", "TYPE", "NAME", "VALUE", "REQUIRED"}
	if withLiveness {
		head = append(head, "LIVE")
	}
	rows := make([][]string, 0, len(records))
	var notes []string
	for _, r := range records {
		value := r.Value
		// MX and SRV carry their numeric fields outside `value`, exactly as a DNS
		// UI asks for them; show them so a row is usable as-is. An SRV needs all
		// FOUR — priority, weight, port, target — and dropping the weight made the
		// _jmap._tcp and _caldavs._tcp rows silently incomplete on a surface whose
		// whole promise is "publish exactly this".
		if r.Priority != nil {
			value = fmt.Sprintf("%d %s", *r.Priority, value)
		}
		if r.Weight != nil {
			value = fmt.Sprintf("%s weight %d", value, *r.Weight)
		}
		if r.Port != nil {
			value = fmt.Sprintf("%s (port %d)", value, *r.Port)
		}
		// Accept lists the other values core counts as live, so an alternate is
		// not trivia: a domain that claimed a vanity DAV hostname but still
		// publishes the platform target is LIVE while the VALUE column names a
		// host it has never published. Printing only the preferred target would
		// have the customer "fix" a working record. Usually core scores value ∪
		// accept, but not always: on an MX whose vanity hostname is not verified
		// yet only the accept values count, and only the record's purpose says
		// so. Hence every row with alternates gets its purpose under the table.
		if len(r.Accept) > 0 {
			value = fmt.Sprintf("%s [or %s]", value, strings.Join(r.Accept, ", "))
			if r.Purpose != "" {
				notes = append(notes, fmt.Sprintf("%s %s: %s", r.Kind, r.Name, r.Purpose))
			}
		}
		row := []string{r.Kind, r.Type, r.Name, value, boolYN(r.Required)}
		if withLiveness {
			row = append(row, boolYNUnknown(r.OK))
		}
		rows = append(rows, row)
	}
	printTable(w, p, head, rows)
	if len(notes) > 0 {
		fmt.Fprintln(w)
		for _, n := range notes {
			// Core's words, so sanitized as the table cells are.
			fmt.Fprintln(w, sanitizeCell(n))
		}
	}
}

// dnsFindings says, for each record that does not answer but has something
// published at its name, what DNS holds there instead. The LIVE column says
// "no" alike for a record that is missing and for one that is wrong, and the
// two need opposite fixes: publish the record, or change or delete what is
// there. Two DMARC records are why this exists: receivers apply DMARC only
// when a domain publishes exactly one (RFC 7489 §6.6.3), so with two neither
// is in effect, and the fix is to delete all but one. Reading only the table,
// a customer would publish the DMARC record and have three.
//
// Unknown liveness (`ok` absent: DNS could not be asked) and a record with
// nothing published say nothing here: the table already says "?" or "no".
//
// Every value printed is the customer's own DNS text, so each is sanitized
// like a table cell (sanitizeCell): a TXT record must not write escapes to the
// terminal, nor break the line.
func dnsFindings(records []coreapi.DNSRecordCheck) []string {
	var lines []string
	for _, r := range records {
		if r.OK == nil || *r.OK || len(r.Found) == 0 {
			continue
		}
		found := sanitizeCells(r.Found)
		name, value := sanitizeCell(r.Name), sanitizeCell(r.Value)
		if r.Kind == "dmarc" && len(found) > 1 {
			lines = append(lines, fmt.Sprintf(
				"%s publishes %d DMARC records (%s). Receivers apply DMARC only when there is exactly one, "+
					"so none of them is in effect: delete all but one, or merge them into one: %s",
				name, len(found), strings.Join(found, " | "), value))
			continue
		}
		lines = append(lines, fmt.Sprintf("%s holds %s, not %s", name, strings.Join(found, " | "), value))
	}
	return lines
}

// printDNSFindings prints dnsFindings under a records table, one "!" line
// each, and nothing at all when every record is live, missing or unknown.
func printDNSFindings(w io.Writer, records []coreapi.DNSRecordCheck) {
	lines := dnsFindings(records)
	if len(lines) == 0 {
		return
	}
	fmt.Fprintln(w)
	for _, line := range lines {
		fmt.Fprintf(w, "! %s\n", line)
	}
}

// printOnboardingNext tells the customer what is left. Sending is EARNED by
// publishing the oe-bounce CNAME + both DKIM CNAMEs and re-running create — it
// is not a flag they can set, so pointing at the records is the only honest
// next step.
func printOnboardingNext(w io.Writer, p *Printer, d *coreapi.Domain, records []coreapi.DNSRecordCheck) {
	if d.Sending || len(records) == 0 {
		return
	}
	var pending []coreapi.DNSRecordCheck
	for _, r := range records {
		if r.OK == nil || !*r.OK {
			pending = append(pending, r)
		}
	}
	if len(pending) == 0 {
		return
	}
	fmt.Fprintln(w)
	fmt.Fprintln(w, "Still to publish (re-run this command afterwards to activate sending):")
	printDNSRecords(w, p, pending, true)
	printDNSFindings(w, pending)
}

// receiveMode names what a "no" MEANS rather than printing a bare "no": a
// send-only domain sends from here while its inbound MX stays with another
// provider, and the platform relays mail for it there. A reader of `get` should
// not have to know that `no` is a mode and not a fault.
func receiveMode(d *coreapi.Domain) string {
	switch {
	case d.Receiving:
		return "yes"
	case !d.Enabled:
		return "no — domain disabled"
	}
	return "no — send-only (inbound MX elsewhere; mail for it is relayed there)"
}

// mxHostLine shows the vanity MX hostname the domain's MX guidance names. On a
// send-only domain it says why no MX record is asked for, so a hostname beside
// "receiving: no" does not read as a setting that failed. Core keeps it there,
// and a re-run of create still proves control with it.
func mxHostLine(d *coreapi.Domain) string {
	h := strOr(d.MxHost, "")
	switch {
	case h == "":
		return "—"
	case d.SendOnly:
		return h + " (no MX record is asked for while send-only)"
	}
	return h
}

// sendingMode is the same courtesy for the other direction, in the order a
// reader should hear them: the owner's off switch, then the operator's hold or
// stop, then the one state that is nobody's action — the send records were
// never proven, and the fix is DNS.
func sendingMode(d *coreapi.Domain) string {
	switch {
	case d.Sending:
		return "yes"
	case !d.Enabled:
		return "no — domain disabled"
	case hold(d.SendHold) == "disabled":
		return "no — DISABLED by operator (submissions refused permanently; queued mail bounced at the relay)"
	case hold(d.SendHold) == "paused":
		return "no — PAUSED by operator (submissions deferred; queued mail held, not bounced)"
	case d.ReceiveOnly:
		// The mirror of receiveMode's send-only line, and the reason the flag
		// exists: without it this domain reads "publish DNS" forever for records
		// it is never offered.
		return "no — receive-only (outbound goes through another provider; no send records are asked for)"
	case !d.SendVerified:
		return "no — send records not yet verified (publish the bounce + DKIM records, then re-run `domains create`)"
	}
	return "no"
}

// boolYNUnknown renders a tri-state liveness: nil is UNKNOWN (resolver
// unreachable), never conflated with a plain "no".
func boolYNUnknown(v *bool) string {
	if v == nil {
		return "?"
	}
	return boolYN(*v)
}
