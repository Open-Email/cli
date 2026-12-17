package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math/big"
	"strconv"
	"strings"

	"github.com/Open-Email/cli/internal/coreapi"
	"github.com/spf13/cobra"
)

func newAccountsCmd(a *app) *cobra.Command {
	short := "Manage tenant accounts (system callers only for create/list)"
	if eagerProfileRole() != coreapi.PrincipalSystem {
		short = "Show tenant account details and sending usage, and manage sending modes"
	}
	cmd := &cobra.Command{
		Use:     "accounts",
		Aliases: []string{"account"},
		Short:   short,
	}
	createCmd := newAccountCreateCmd(a)
	listCmd := newAccountListCmd(a)
	updateCmd := newAccountUpdateCmd(a)
	restoreCmd := newAccountRestoreCmd(a)
	if eagerProfileRole() != coreapi.PrincipalSystem {
		createCmd.Hidden = true
		listCmd.Hidden = true
		updateCmd.Hidden = true
		restoreCmd.Hidden = true
	}
	cmd.AddCommand(
		createCmd,
		listCmd,
		newAccountGetCmd(a),
		updateCmd,
		newAccountTrafficCmd(a),
		newAccountUsageCmd(a),
		newAccountDeleteCmd(a),
		restoreCmd,
		newRetentionCmd(a, retentionAccount),
		newAccountSendingHealthCmd(a),
		newAccountSpfIncludeCmd(a),
		newAccountDkimKeysCmd(a),
		newAccountSelectorSetsCmd(a),
	)
	return cmd
}

func newAccountCreateCmd(a *app) *cobra.Command {
	var maxMailboxes int
	var withKey bool
	var keyName string
	cmd := &cobra.Command{
		Use:   "create <name>",
		Short: "Create a tenant account (system callers only)",
		Long: "Create a tenant account. A fresh account has no credentials — pass --with-key\n" +
			"to also mint its first account API key (the token prints ONCE).",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			client, err := a.authedClient()
			if err != nil {
				return err
			}
			var max *int64
			if cmd.Flags().Changed("max-mailboxes") {
				v := int64(maxMailboxes)
				max = &v
			}
			acc, err := client.CreateAccount(cmd.Context(), args[0], max)
			if err != nil {
				return err
			}
			if !withKey {
				a.out.Emit(acc, func(w io.Writer) {
					a.out.Successf("Created account %s", acc.ID)
					printAccount(w, a.out, acc)
				})
				return nil
			}
			key, kerr := client.CreateAPIKey(cmd.Context(), coreapi.CreateKeyOptions{Name: keyName, Role: coreapi.PrincipalAccount, AccountID: acc.ID})
			if kerr != nil {
				// The account exists; report the partial state loudly rather
				// than pretending the whole call failed.
				a.out.Emit(acc, func(w io.Writer) {
					a.out.Successf("Created account %s", acc.ID)
					printAccount(w, a.out, acc)
				})
				return fmt.Errorf("account created, but the key mint failed: %w — retry with `openemail keys create %s --account %s`", kerr, keyName, acc.ID)
			}
			out := struct {
				Account *coreapi.Account       `json:"account"`
				Key     *coreapi.CreatedAPIKey `json:"key"`
			}{acc, key}
			a.out.Emit(out, func(w io.Writer) {
				a.out.Successf("Created account %s", acc.ID)
				printAccount(w, a.out, acc)
				a.out.Successf("Created key %q (role %s)", key.Name, key.Role)
				a.out.Msgf("  token (shown once): %s", key.Token)
			})
			return nil
		},
	}
	cmd.Flags().IntVar(&maxMailboxes, "max-mailboxes", 0, "cap on mailboxes (omit = the platform default, MAX_MAILBOXES_DEFAULT)")
	cmd.Flags().BoolVar(&withKey, "with-key", false, "also mint the account's first API key and print its token")
	cmd.Flags().StringVar(&keyName, "key-name", "bootstrap", "name for the minted key (with --with-key)")
	return cmd
}

func newAccountListCmd(a *app) *cobra.Command {
	var (
		all    bool
		limit  int
		cursor string
	)
	cmd := &cobra.Command{
		Use:     "list",
		Aliases: []string{"ls"},
		Short:   "List accounts (system callers only)",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			client, err := a.authedClient()
			if err != nil {
				return err
			}
			ctx := cmd.Context()
			var items []coreapi.Account
			next := ""
			if all {
				items, err = coreapi.Depaginate(ctx, func(ctx context.Context, cur string) (coreapi.Page[coreapi.Account], error) {
					return client.ListAccounts(ctx, limit, cur)
				})
			} else {
				var page coreapi.Page[coreapi.Account]
				page, err = client.ListAccounts(ctx, limit, cursor)
				items, next = page.Items, page.NextCursor
			}
			if err != nil {
				return err
			}
			a.out.Emit(map[string]any{"accounts": items, "nextCursor": next}, func(w io.Writer) {
				rows := make([][]string, 0, len(items))
				for _, ac := range items {
					// SENDING is its own column rather than a suffix on NAME: a
					// list is where an operator scans for the disabled tenant, and
					// a marker buried in a name column is one they miss.
					sending := "enabled"
					switch hold(ac.SendHold) {
					case "disabled":
						sending = "DISABLED"
					case "paused":
						sending = "PAUSED"
					}
					rows = append(rows, []string{ac.ID, ac.Name, sending, int64Or(ac.MaxMailboxes, "default"), fmtEpoch(ac.CreatedAt), fmtAccountActivity(&ac)})
				}
				// LAST ACTIVITY is the dormancy sweep: the list is where an operator
				// looks for the tenant nobody has logged into, and that needs a
				// column to scan, not a detail to open per row.
				printTable(w, a.out, []string{"ID", "NAME", "SENDING", "MAX MAILBOXES", "CREATED", "LAST ACTIVITY"}, rows)
				a.moreHint(next)
			})
			return nil
		},
	}
	cmd.Flags().BoolVar(&all, "all", false, "fetch every page")
	cmd.Flags().IntVar(&limit, "limit", 0, "page size (1–200)")
	cmd.Flags().StringVar(&cursor, "cursor", "", "pagination cursor")
	return cmd
}

func newAccountGetCmd(a *app) *cobra.Command {
	return &cobra.Command{
		Use:   "get <accountId>",
		Short: "Show an account",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			client, err := a.authedClient()
			if err != nil {
				return err
			}
			acc, err := client.GetAccount(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			a.out.Emit(acc, func(w io.Writer) { printAccount(w, a.out, acc) })
			return nil
		},
	}
}

func newAccountDeleteCmd(a *app) *cobra.Command {
	var purge bool
	var yes bool
	cmd := &cobra.Command{
		Use:     "delete <account-id>",
		Aliases: []string{"rm"},
		Short:   "Delete an account (soft; purged after the grace window)",
		Long: "Delete a tenant account. This DESTROYS NOTHING immediately: the account is\n" +
			"fenced (its keys stop working, its mail defers, its sending holds) and every\n" +
			"byte survives until the grace window elapses. `accounts restore` undoes it.\n\n" +
			"--purge waives the window and starts the teardown at once. That is\n" +
			"IRREVERSIBLE and system-only.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			// Confirmation is required for --purge and only for --purge. The
			// ordinary delete is reversible for a day and prints how to undo it;
			// making the safe verb noisy trains people to type -y reflexively,
			// which is exactly what must not happen for the unsafe one.
			if purge && !yes {
				return usageError(fmt.Errorf(
					"refusing to purge %s without --yes: this is irreversible and takes effect immediately",
					args[0]))
			}
			client, err := a.authedClient()
			if err != nil {
				return err
			}
			res, err := client.DeleteAccount(cmd.Context(), args[0], purge)
			if err != nil {
				return err
			}
			a.out.Emit(res, func(w io.Writer) {
				if !res.Restorable {
					a.out.Successf("Purging account %s now — this cannot be undone", res.ID)
					return
				}
				a.out.Successf("Account %s scheduled for deletion", res.ID)
				printTable(w, a.out, []string{"FIELD", "VALUE"}, [][]string{
					{"Deleted", fmtEpoch(res.DeletedAt)},
					{"Purges", fmtEpoch(res.PurgeAt)},
				})
				a.out.Msgf("  undo: openemail accounts restore %s", res.ID)
			})
			return nil
		},
	}
	cmd.Flags().BoolVar(&purge, "purge", false, "waive the grace window and purge now (system only, irreversible)")
	cmd.Flags().BoolVarP(&yes, "yes", "y", false, "confirm --purge")
	if eagerProfileRole() != coreapi.PrincipalSystem {
		_ = cmd.Flags().MarkHidden("purge")
	}
	return cmd
}

func newAccountRestoreCmd(a *app) *cobra.Command {
	return &cobra.Command{
		Use:   "restore <account-id>",
		Short: "Cancel a pending account deletion",
		Long: "Undo a soft delete, while there is something to undo. Refused once the purge\n" +
			"has claimed the account (409 purge_in_progress) or finished (410).",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			client, err := a.authedClient()
			if err != nil {
				return err
			}
			acc, err := client.RestoreAccount(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			a.out.Emit(acc, func(w io.Writer) {
				a.out.Successf("Restored account %s", acc.ID)
				printAccount(w, a.out, acc)
			})
			return nil
		},
	}
}

// fmtAccountLifecycle states the deletion state as something an operator can
// act on. "Live" rather than a blank, because an empty cell in a status table
// reads as "unknown" — and the difference between a live account and one that
// vanishes tomorrow is the single most important row here.
func fmtAccountLifecycle(acc *coreapi.Account) string {
	if acc.PurgedAt != nil {
		return fmt.Sprintf("PURGED %s (this row is a tombstone)", fmtEpoch(*acc.PurgedAt))
	}
	if acc.DeletedAt != nil {
		if acc.PurgeAt != nil {
			return fmt.Sprintf("DELETING — purges %s (restore to cancel)", fmtEpoch(*acc.PurgeAt))
		}
		return "DELETING (restore to cancel)"
	}
	return "live"
}

func printAccount(w io.Writer, p *Printer, acc *coreapi.Account) {
	printTable(w, p, []string{"FIELD", "VALUE"}, [][]string{
		{"ID", acc.ID},
		{"Name", acc.Name},
		{"State", fmtAccountLifecycle(acc)},
		{"Sending", fmtAccountSendState(acc.SendHold)},
		{"Messages/day", fmtSendCap(acc.SendMsgsPerDay)},
		{"Recipients/day", fmtSendCap(acc.SendRcptsPerDay)},
		{"Messages/hour", fmtSendCap(acc.SendMsgsPerHour)},
		{"Recipients/hour", fmtSendCap(acc.SendRcptsPerHour)},
		// What each mailbox gets when it has no override of its own (core #555).
		{"Mailbox default msgs/day", fmtSendCap(acc.MailboxSendMsgsPerDay)},
		{"Mailbox default rcpts/day", fmtSendCap(acc.MailboxSendRcptsPerDay)},
		{"Mailbox default msgs/hour", fmtSendCap(acc.MailboxSendMsgsPerHour)},
		{"Mailbox default rcpts/hour", fmtSendCap(acc.MailboxSendRcptsPerHour)},
		{"Receives/day", fmtSendCap(acc.RecvMsgsPerDay)},
		{"Receive bytes/day", fmtByteCap(acc.RecvBytesPerDay)},
		{"Forwards/day (per domain)", fmtSendCap(acc.ForwardMsgsPerDay)},
		{"Max mailboxes", int64Or(acc.MaxMailboxes, "platform default")},
		// Velocity, not holdings: how fast the account may walk toward the
		// ceiling above. Core refuses past them with a 429 that drains.
		{"Mailbox creates/day", fmtSendCap(acc.MailboxCreatesPerDay)},
		{"Address creates/day", fmtSendCap(acc.AddressCreatesPerDay)},
		{"Domain creates/day", fmtSendCap(acc.DomainCreatesPerDay)},
		{"Storage pool", fmtStoragePool(acc.StorageLimitBytes)},
		{"Mail templates", fmtTemplateCeiling(acc.MaxMailTemplates)},
		{"Notice language", strOr(acc.NoticeLanguage, "en (default)")},
		{"Vanity hostnames", boolYN(acc.VanityHosts)},
		// The plan gate, not the state: "yes" means mailboxes MAY opt in, never
		// that any has. `mailboxes get` answers for a mailbox.
		{"Semantic search", boolYN(acc.Semantic)},
		// core#1068: the operator gate, and the include its domains name in
		// bounce mode sender. A core that predates the gate reports nothing,
		// which is not "no".
		{"Sending modes", fmtSendingModesGate(acc.SendingModes)},
		{"SPF include", strOr(acc.SpfInclude, "none")},
		{"Created", fmtEpoch(acc.CreatedAt)},
		// Any identity, any protocol — the stamp an offboarding decision reads,
		// and not credentials' lastUsedAt, which frontend caching under-reports.
		{"Last activity", fmtAccountActivity(acc)},
	})
}

// fmtSendingModesGate reads the operator gate: open, closed, or not reported
// by a core that predates it.
func fmtSendingModesGate(v *bool) string {
	if v == nil {
		return "not reported"
	}
	if *v {
		return "yes"
	}
	return "no (an operator opens it: accounts update <id> --sending-modes true)"
}

// fmtAccountSendState mirrors fmtSendState's reasoning — a freeze is something
// an operator DID, not a capability the account never had — and states the
// SCOPE, because the whole reason to reach for this rather than the per-mailbox
// freeze is that it covers mailboxes the tenant has not created yet.
//
// The two modes are spelled out rather than collapsed into "not sending",
// because what happens to the QUEUED mail differs and that is the thing an
// operator most needs to know before choosing. DISABLED (core's word for the
// freeze) is checked first: core resolves a row carrying both toward the
// freeze, so reporting the hold would describe behavior the tenant is not
// getting.
// fmtStoragePool is fmtSendCap for the pool: the same three states, but the
// configured one is bytes and an operator should not have to read 53687091200.
func fmtStoragePool(p *int64) string {
	if p == nil {
		return "platform default"
	}
	if *p == 0 {
		return "unlimited (metered)"
	}
	return fmtBytes(*p)
}

// fmtTemplateCeiling names the template ceiling's three states. Unlike the
// mailbox cap, null here is the PLATFORM DEFAULT and 0 is unlimited, the send
// caps' vocabulary (core templated-mail-design D1).
func fmtTemplateCeiling(p *int64) string {
	switch {
	case p == nil:
		return "platform default"
	case *p == 0:
		return "unlimited"
	default:
		return fmt.Sprintf("%d", *p)
	}
}

func fmtAccountSendState(sendHold *string) string {
	disabled, paused := hold(sendHold) == "disabled", hold(sendHold) == "paused"
	switch {
	case disabled:
		return "DISABLED (every mailbox on every domain; queued mail bounced at the relay)"
	case paused:
		return "PAUSED (every mailbox on every domain; queued mail held, not bounced)"
	}
	return "enabled"
}

func newAccountUpdateCmd(a *app) *cobra.Command {
	var (
		name                string
		maxMailboxes        string
		sendMsgs, sendRcpts string
		sendMsgsHour        string
		sendRcptsHour       string
		recvMsgs, recvBytes string
		forwardMsgs         string
		// The account's DEFAULTS for its mailboxes' own send caps (core #555):
		// what a mailbox with no override of its own gets, in front of the
		// platform number. Same three states.
		mboxSendMsgs, mboxSendRcpts         string
		mboxSendMsgsHour, mboxSendRcptsHour string
		mailboxCreates                      string
		addressCreates                      string
		domainCreates                       string
		vanityHosts                         string
		storageLimit                        string
		semantic                            string
		maxTemplates                        string
		noticeLanguage                      string
		sendingModes                        string
	)
	cmd := &cobra.Command{
		Use:     "update <accountId>",
		Aliases: []string{"patch"},
		Short:   "Update an account's name, caps, create velocity, storage pool, gates, template ceiling or notice language (system callers only)",
		Long: "Update a tenant account. Holding or stopping the tenant's outbound mail is an operator\n" +
			"action of its own: openemail admin hold account <id> --pause|--stop (and admin release).\n" +
			"Both cover every mailbox on every domain the account owns, queued relay backlog included,\n" +
			"and neither touches inbound.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			client, err := a.authedClient()
			if err != nil {
				return err
			}
			patch := map[string]any{}
			if cmd.Flags().Changed("name") {
				patch["name"] = name
			}
			if cmd.Flags().Changed("max-mailboxes") {
				v, perr := parseMaxMailboxesFlag(maxMailboxes)
				if perr != nil {
					return usageError(perr)
				}
				patch["maxMailboxes"] = v // nil marshals as JSON null = the platform default
			}
			// The account-tier VOLUME caps, which reuse the send-cap parser
			// because they share its three states exactly: "default" inherits the
			// platform number, "unlimited" is 0, anything else is the number.
			for _, f := range []struct {
				flag  string
				field string
				val   *string
			}{
				{"send-msgs-per-day", "sendMsgsPerDay", &sendMsgs},
				{"send-rcpts-per-day", "sendRcptsPerDay", &sendRcpts},
				// The BURST window: the same two axes over one hour.
				{"send-msgs-per-hour", "sendMsgsPerHour", &sendMsgsHour},
				{"send-rcpts-per-hour", "sendRcptsPerHour", &sendRcptsHour},
				// The inbound RECEIVE allowance (messages; bytes take a size,
				// below) and the inbound-driven FORWARD cap, per domain.
				{"recv-msgs-per-day", "recvMsgsPerDay", &recvMsgs},
				{"forward-msgs-per-day", "forwardMsgsPerDay", &forwardMsgs},
				// The account's defaults for its MAILBOXES' send caps (core #555):
				// a mailbox's own override, then these, then the platform number.
				{"mailbox-send-msgs-per-day", "mailboxSendMsgsPerDay", &mboxSendMsgs},
				{"mailbox-send-rcpts-per-day", "mailboxSendRcptsPerDay", &mboxSendRcpts},
				{"mailbox-send-msgs-per-hour", "mailboxSendMsgsPerHour", &mboxSendMsgsHour},
				{"mailbox-send-rcpts-per-hour", "mailboxSendRcptsPerHour", &mboxSendRcptsHour},
				// The create VELOCITY bounds: how many of each the account may
				// mint per rolling 24h, never how many it may hold
				// (--max-mailboxes is the ceiling). Same three states, and the
				// vetting presets stamp them too, so this is the per-tenant
				// override between presets.
				{"mailbox-creates-per-day", "mailboxCreatesPerDay", &mailboxCreates},
				{"address-creates-per-day", "addressCreatesPerDay", &addressCreates},
				{"domain-creates-per-day", "domainCreatesPerDay", &domainCreates},
			} {
				if !cmd.Flags().Changed(f.flag) {
					continue
				}
				v, perr := parseSendCapFlag(*f.val)
				if perr != nil {
					return usageError(fmt.Errorf("--%s: %w", f.flag, perr))
				}
				patch[f.field] = v // nil marshals as JSON null = drop the override
			}
			// The receive allowance's BYTES axis: a human size, like the pool.
			if cmd.Flags().Changed("recv-bytes-per-day") {
				v, perr := parseByteCapFlag("--recv-bytes-per-day", recvBytes)
				if perr != nil {
					return usageError(perr)
				}
				patch["recvBytesPerDay"] = v
			}
			// The account storage POOL. Same three states as the send caps, but a
			// separate parser because it takes a human size — nobody should have
			// to type 53687091200 to set 50 GiB.
			if cmd.Flags().Changed("storage-limit") {
				v, perr := parseStorageLimitFlag(storageLimit)
				if perr != nil {
					return usageError(perr)
				}
				patch["storageLimitBytes"] = v
			}
			// The vanity-hostname gate. A plain on/off rather than the two-flag
			// treatment the freeze gets: turning it OFF destroys nothing (it stops
			// new claims and leaves hostnames already serving a customer's clients
			// exactly where they are), so a mistyped value cannot cost anything.
			if cmd.Flags().Changed("vanity-hosts") {
				v, perr := parseBoolFlag("--vanity-hosts", vanityHosts)
				if perr != nil {
					return usageError(perr)
				}
				patch["vanityHosts"] = v
			}
			// The semantic-search PLAN GATE. On/off like --vanity-hosts, but the
			// asymmetry is the opposite way round and worth knowing before
			// typing it: turning it ON lets the tenant opt mailboxes in, which
			// spends a shared model budget and puts a derived copy of their mail
			// in a third store; turning it OFF is REFUSED (409
			// semantic_mailboxes_opted_in) while any mailbox is still opted in,
			// because paid-with-vectors does not silently become free. The
			// tenant opts out first — which deletes the embeddings — or the
			// account is deleted.
			if cmd.Flags().Changed("semantic") {
				v, perr := parseBoolFlag("--semantic", semantic)
				if perr != nil {
					return usageError(perr)
				}
				patch["semantic"] = v
			}
			// The template CEILING. The send caps' parser, because it shares
			// their three states exactly: "default" is null (the platform
			// number), "unlimited" is 0, anything else is the number. The
			// vetting presets set it too; this is the per-tenant override.
			if cmd.Flags().Changed("max-mail-templates") {
				v, perr := parseSendCapFlag(maxTemplates)
				if perr != nil {
					return usageError(perr)
				}
				patch["maxMailTemplates"] = v
			}
			// The language platform mail is written in for a recipient with no
			// identity here (an invitee, a forwarding destination). "default"
			// clears it back to English.
			if cmd.Flags().Changed("notice-language") {
				switch t := strings.TrimSpace(noticeLanguage); {
				case strings.EqualFold(t, "default") || t == "":
					patch["noticeLanguage"] = nil
				case isLanguageTag(t):
					patch["noticeLanguage"] = strings.ToLower(t)
				default:
					return usageError(fmt.Errorf("--notice-language %q is not a language tag (like de, fr or pt-br), or 'default' for English", noticeLanguage))
				}
			}
			// The sending-modes GATE (core#1068). Opening it lets the tenant
			// set its SPF include, import DKIM keys, make selector sets and
			// put its domains in those modes. Closing it is refused (409
			// sending_modes_in_use) while any domain still uses one; what the
			// account stored stays, inert.
			if cmd.Flags().Changed("sending-modes") {
				v, perr := parseBoolFlag("--sending-modes", sendingModes)
				if perr != nil {
					return usageError(perr)
				}
				patch["sendingModes"] = v
			}
			if len(patch) == 0 {
				return usageError(errors.New("nothing to update: pass --name, --max-mailboxes, --send-*-per-day, --*-creates-per-day, --storage-limit, --vanity-hosts, --semantic, --sending-modes, --max-mail-templates or --notice-language (to hold or stop sending: openemail admin hold account)"))
			}
			acc, err := client.UpdateAccount(cmd.Context(), args[0], patch)
			if err != nil {
				return err
			}
			a.out.Emit(acc, func(w io.Writer) {
				a.out.Successf("Updated account %s", acc.ID)
				printAccount(w, a.out, acc)
			})
			return nil
		},
	}
	cmd.Flags().StringVar(&name, "name", "", "rename the account")
	cmd.Flags().StringVar(&maxMailboxes, "max-mailboxes", "", "cap on mailboxes the account may HOLD: a positive number, or 'default' for the platform number (MAX_MAILBOXES_DEFAULT). Core has no unlimited value")
	cmd.Flags().StringVar(&sendMsgs, "send-msgs-per-day", "", "distinct messages this ACCOUNT may send per rolling 24h, across every mailbox on every domain it owns: a number, 'unlimited', or 'default' to drop the override")
	cmd.Flags().StringVar(&sendRcpts, "send-rcpts-per-day", "", "envelope recipients per rolling 24h for the whole account: a number, 'unlimited', or 'default'")
	cmd.Flags().StringVar(&sendMsgsHour, "send-msgs-per-hour", "", "the account's BURST cap: distinct messages per rolling hour across every mailbox: a number, 'unlimited', or 'default'")
	cmd.Flags().StringVar(&sendRcptsHour, "send-rcpts-per-hour", "", "envelope recipients per rolling hour for the whole account: a number, 'unlimited', or 'default'")
	cmd.Flags().StringVar(&recvMsgs, "recv-msgs-per-day", "", "inbound RECEIVE allowance: messages the account's addresses may receive per rolling 24h (over it inbound is deferred, never bounced): a number, 'unlimited', or 'default'")
	cmd.Flags().StringVar(&recvBytes, "recv-bytes-per-day", "", "inbound RECEIVE allowance in bytes per rolling 24h: a size like 100G, 'unlimited', or 'default'")
	cmd.Flags().StringVar(&forwardMsgs, "forward-msgs-per-day", "", "messages each of the account's DOMAINS may forward per rolling 24h (routes, taps, Sieve redirects): a number, 'unlimited', or 'default'")
	cmd.Flags().StringVar(&mboxSendMsgs, "mailbox-send-msgs-per-day", "", "DEFAULT daily message cap for every mailbox this account owns that has no override of its own (core #555): a number, 'unlimited', or 'default' for the platform number")
	cmd.Flags().StringVar(&mboxSendRcpts, "mailbox-send-rcpts-per-day", "", "default daily recipient cap for the account's mailboxes: a number, 'unlimited', or 'default'")
	cmd.Flags().StringVar(&mboxSendMsgsHour, "mailbox-send-msgs-per-hour", "", "default hourly (burst) message cap for the account's mailboxes: a number, 'unlimited', or 'default'")
	cmd.Flags().StringVar(&mboxSendRcptsHour, "mailbox-send-rcpts-per-hour", "", "default hourly recipient cap for the account's mailboxes: a number, 'unlimited', or 'default'")
	cmd.Flags().StringVar(&mailboxCreates, "mailbox-creates-per-day", "", "mailboxes this account may CREATE per rolling 24h (velocity, not the --max-mailboxes ceiling): a number, 'unlimited', or 'default' for the platform number (the sandbox and production access presets set it too)")
	cmd.Flags().StringVar(&addressCreates, "address-creates-per-day", "", "addresses this account may create per rolling 24h: a number, 'unlimited', or 'default'")
	cmd.Flags().StringVar(&domainCreates, "domain-creates-per-day", "", "domains this account may add per rolling 24h: a number, 'unlimited', or 'default'")
	cmd.Flags().StringVar(&storageLimit, "storage-limit", "", "account-wide storage POOL across every mailbox it owns: a size like 50G, 'unlimited' (metered — overage billed, never refused), or 'default' for the platform pool")
	cmd.Flags().StringVar(&vanityHosts, "vanity-hosts", "", "may this account claim VANITY HOSTNAMES (its own mail./smtp./webmail./dav. names): true|false. Gates claiming only — turning it off never revokes hostnames already serving clients")
	cmd.Flags().StringVar(&maxTemplates, "max-mail-templates", "", "stored mail templates this account may hold: a number, 'unlimited', or 'default' for the platform number (the sandbox and production access presets set it too)")
	cmd.Flags().StringVar(&noticeLanguage, "notice-language", "", "the language platform mail about this account is written in for recipients with no identity here: a tag like de, or 'default' for English")
	cmd.Flags().StringVar(&sendingModes, "sending-modes", "", "open SENDING MODES for this account (a system key only): true|false. Lets it set its SPF include, import DKIM keys, make selector sets, and put its domains in bounce mode sender or sign them with its own key or set. Closing is refused while any domain uses one")
	registerEnumFlagCompletion(cmd, "sending-modes", "true", "false")
	cmd.Flags().StringVar(&semantic, "semantic", "", "may this account's mailboxes enable SEMANTIC (meaning-based) search: true|false. The plan gate only — each mailbox still opts in for itself (openemail mailboxes update <id> --semantic true). Refused while a mailbox is still opted in")
	return cmd
}

// parseBoolFlag reads an explicit true/false string flag. Explicit rather than a
// bare bool because these are tri-state on the wire (absent = leave alone), and
// a bare `--flag` could only ever mean "true".
// parseStorageLimitFlag reads the pool's three states, accepting a human size
// for the configured one. It mirrors parseSendCapFlag's vocabulary exactly —
// 'default' drops the override, 'unlimited' is an explicit 0 — because an
// operator setting a plan tier reads these flags as one family and a divergence
// in what "default" means is the kind of thing found later, on a live account.
func parseStorageLimitFlag(s string) (*int64, error) {
	return parseByteCapFlag("--storage-limit", s)
}

// parseByteCapFlag reads a byte-sized cap's three states: 'default' drops the
// override (null), 'unlimited' is an explicit 0, anything else a human size.
func parseByteCapFlag(flag, s string) (*int64, error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "", "default":
		return nil, nil
	case "unlimited", "none":
		var zero int64
		return &zero, nil
	}
	n, err := parseCapBytes(s)
	if err != nil {
		return nil, fmt.Errorf("invalid %s %q: %w", flag, s, err)
	}
	return &n, nil
}

// parseCapBytes reads a byte-sized account cap ("50 GiB", "1.5GiB", "100G",
// "3000000000") using exact base-1024 integer scaling so the CLI flags accept
// the IEC strings `accounts get` prints (`fmtBytes`) as well as TUI sizes. Kept
// separate from `parseByteSize` (`rules.go`), which intentionally sticks to
// Sieve's integer k/m/g suffixes.
func parseCapBytes(s string) (int64, error) {
	t := strings.TrimSpace(strings.ToUpper(s))
	if t == "" || len(t) > 64 {
		return 0, fmt.Errorf("bad size %q (use e.g. 50GiB, 1.5GiB, or plain bytes)", s)
	}
	mult := int64(1)
units:
	for _, u := range []struct {
		mult     int64
		suffixes []string
	}{
		{1 << 10, []string{"KIB", "KB", "K"}},
		{1 << 20, []string{"MIB", "MB", "M"}},
		{1 << 30, []string{"GIB", "GB", "G"}},
		{1 << 40, []string{"TIB", "TB", "T"}},
		{1, []string{"B"}},
	} {
		for _, sfx := range u.suffixes {
			if strings.HasSuffix(t, sfx) {
				mult, t = u.mult, strings.TrimSpace(strings.TrimSuffix(t, sfx))
				break units
			}
		}
	}
	whole, frac, hasDot := strings.Cut(t, ".")
	if whole == "" || (hasDot && frac == "") {
		return 0, fmt.Errorf("bad size %q (use e.g. 50GiB, 1.5GiB, or plain bytes)", s)
	}
	for _, r := range whole + frac {
		if r < '0' || r > '9' {
			return 0, fmt.Errorf("bad size %q (use e.g. 50GiB, 1.5GiB, or plain bytes)", s)
		}
	}
	digits, _ := new(big.Int).SetString(whole+frac, 10)
	scaled := new(big.Int).Mul(digits, big.NewInt(mult))
	scale := new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(len(frac))), nil)
	quo, rem := new(big.Int).QuoRem(scaled, scale, new(big.Int))
	if rem.Sign() != 0 {
		return 0, fmt.Errorf("bad size %q: not a whole byte count", s)
	}
	if !quo.IsInt64() {
		return 0, fmt.Errorf("bad size %q: byte count overflows int64", s)
	}
	return quo.Int64(), nil
}

// fmtByteCap renders a byte-sized cap: the platform default, unlimited, or a size.
func fmtByteCap(p *int64) string {
	if p == nil {
		return "platform default"
	}
	if *p == 0 {
		return "unlimited"
	}
	return fmtBytes(*p)
}

func parseBoolFlag(flag, raw string) (bool, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "true", "yes", "on", "1":
		return true, nil
	case "false", "no", "off", "0":
		return false, nil
	default:
		return false, fmt.Errorf("%s must be true or false, got %q", flag, raw)
	}
}

func newAccountUsageCmd(a *app) *cobra.Command {
	return &cobra.Command{
		Use:     "send-usage <accountId>",
		Aliases: []string{"usage"},
		Short:   "Show an account's send-allowance usage for the current window",
		Long: "What the account has SENT and how many mailboxes it has MINTED in the rolling\n" +
			"24h window, plus the caps in force and whether sending is disabled.\n\n" +
			"`accounts traffic` shows what went out; this shows what is LEFT. When a tenant\n" +
			"reports an unexplained 429, this is usually where the reason is — the\n" +
			"per-mailbox reading looks healthy while the account total is exhausted.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			client, err := a.authedClient()
			if err != nil {
				return err
			}
			u, err := client.GetAccountSendUsage(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			a.out.Emit(u, func(w io.Writer) {
				printTable(w, a.out, []string{"FIELD", "VALUE"}, [][]string{
					{"Sending", fmtAccountSendState(u.SendHold)},
					{"Window", fmt.Sprintf("rolling %dh", u.WindowSeconds/3600)},
					{"Messages", fmt.Sprintf("%d of %s", u.Send.Messages, fmtSendLimit(u.Send.MsgsPerDay))},
					{"Recipients", fmt.Sprintf("%d of %s", u.Send.Recipients, fmtSendLimit(u.Send.RcptsPerDay))},
					{"Mailboxes created", fmt.Sprintf("%d of %s", u.Creates.Mailboxes, fmtSendLimit(u.Creates.PerDay))},
				})
				// Same surprise as the per-mailbox reading, one scope up — and
				// here it matters more, because this is the number someone
				// compares against a plan tier.
				a.out.Msgf("messages count distinct content — the same message sent to N people is 1 message, N recipients")
			})
			return nil
		},
	}
}

// parseMaxMailboxesFlag parses --max-mailboxes into the two states core
// distinguishes: a POSITIVE integer, or null for the platform default.
//
// Deliberately NOT parseSendCapFlag: that one has a third state, 0 for
// unlimited, and this cap does not. Core's column is `.positive().nullable()`
// and its create handler reads null as MAX_MAILBOXES_DEFAULT, so there is no
// way to spell "unlimited" on the wire. 'unlimited' is therefore REFUSED here
// rather than mapped to null: that mapping is what this parser used to do,
// and it quietly set the platform default (100) on an operator who asked for
// no cap at all.
func parseMaxMailboxesFlag(s string) (*int64, error) {
	t := strings.ToLower(strings.TrimSpace(s))
	switch t {
	case "", "default":
		return nil, nil
	case "unlimited", "none":
		return nil, fmt.Errorf("--max-mailboxes %q: core has no unlimited mailbox cap (null is the platform default, MAX_MAILBOXES_DEFAULT); pass a number, or 'default'", s)
	}
	n, err := strconv.ParseInt(t, 10, 64)
	if err != nil || n < 1 {
		return nil, fmt.Errorf("invalid mailbox cap %q: expected a positive number, or 'default' for the platform number", s)
	}
	return &n, nil
}

func newAccountTrafficCmd(a *app) *cobra.Command {
	var rng string
	cmd := &cobra.Command{
		Use:   "traffic <accountId>",
		Short: "Traffic aggregates across every domain this account owns (sampled estimates)",
		Long: "The cross-mailbox view. Per-domain and per-mailbox surfaces cannot see a tenant\n" +
			"spreading volume: fifty mailboxes each under their cap look healthy fifty times\n" +
			"over while the account total is fifty times the intended one. This is the one\n" +
			"place that is a single number.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			client, err := a.authedClient()
			if err != nil {
				return err
			}
			tr, err := client.GetAccountTraffic(cmd.Context(), args[0], rng)
			if err != nil {
				return err
			}
			a.out.Emit(tr, func(w io.Writer) {
				a.out.Msgf("%s — %s (estimated, ~%dd retention)", a.out.Bold(tr.AccountID), tr.Range, tr.RetentionDays)
				// Forwarded is the inbound-driven SUBSET of outbound, billed on its
				// own axis; the outcome table below cannot show it (route kind is
				// how a message matched, not why it left), so the total names it.
				a.out.Msgf("  total: %d events (%d forwarded), %s across %d domain(s)", tr.Totals.Events, tr.Totals.Forwarded, fmtBytes(tr.Totals.Bytes), len(tr.Domains))
				if tr.DomainsTruncated {
					// Never let a partial total read as a complete one — this is
					// the number someone decides to freeze an account on.
					a.out.Warnf("  this account holds more domains than one query covers; the totals above are PARTIAL")
				}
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
