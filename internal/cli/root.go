package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/Open-Email/cli/internal/config"
	"github.com/Open-Email/cli/internal/coreapi"
	"github.com/spf13/cobra"
)

// Execute runs the CLI and returns the process exit code.
func Execute() int {
	// Ctrl-C must UNWIND rather than kill. `login` mints a key on the server a
	// moment before it has anywhere to store it, and a process that dies in that
	// window leaves a live credential nothing on this machine knows about — no
	// rollback, no message, nothing to revoke it by. Cancelling the context takes
	// every command out through its own error path, so the deferred cleanups run.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	// And a SECOND Ctrl-C must still kill: once the first has been delivered the
	// handler is unregistered, so an operation that ignores cancellation cannot
	// trap the person who wants out of it.
	go func() {
		<-ctx.Done()
		stop()
	}()

	a := &app{}
	root := newRootCmd(a)
	err := root.ExecuteContext(ctx)
	if err == nil {
		a.maybeNotifyUpdate()
		return 0
	}

	// An interrupt is not a failure that needs explaining: the person at the
	// keyboard asked for it, and "error: context canceled" reads as the CLI
	// blaming its own plumbing for what they just did. Anything that mattered on
	// the way out — a rolled back key, a warning — has already been printed by
	// the defers the cancellation released. 130 is what a shell reports for a
	// process ended by SIGINT; the update check is skipped because nobody
	// interrupts a command to be told about a new version.
	if ctx.Err() != nil && errors.Is(err, context.Canceled) {
		return 130
	}

	code := 1
	var ee *ExitError
	if errors.As(err, &ee) {
		code = ee.Code
	} else if coreapi.IsUnauthorized(err) {
		code = 4
	}
	a.printError(err)
	a.maybeNotifyUpdate()
	return code
}

func newRootCmd(a *app) *cobra.Command {
	root := &cobra.Command{
		Use:   "openemail",
		Short: "Command-line client for the OpenEmail platform",
		Long: "openemail is the command-line client for the OpenEmail platform.\n\n" +
			"Authenticate once with `openemail login`; the CLI mints its own account\n" +
			"API key, stores it in your OS keychain, and uses it for every command.",
		Version:       Version,
		SilenceUsage:  true,
		SilenceErrors: true,
		// Shape-check the positionals, then resolve config/profile/token, before
		// every command. The shape check goes first because it needs neither a
		// config file nor a network and its answer is exit 2 — the caller's
		// input, not the platform's state.
		PersistentPreRunE: func(cmd *cobra.Command, args []string) error {
			// A group's own RunE (rejectUnknownSubcommands) prints help or
			// refuses a stray word; neither needs a config file or a token,
			// and `openemail labels` must show its help even with a broken
			// config on disk.
			if cmd.HasSubCommands() {
				return nil
			}
			if err := checkArgKinds(cmd, args); err != nil {
				return err
			}
			return a.preRun()
		},
		// Root would otherwise refuse a stray first word inside cobra's Find,
		// before any RunE; ArbitraryArgs hands it to rejectUnknownSubcommands
		// so the root reads the same as every other group (exit 2, suggestions).
		Args: cobra.ArbitraryArgs,
	}
	root.SetVersionTemplate("openemail {{.Version}}\n")

	pf := root.PersistentFlags()
	pf.StringVar(&a.flagProfile, "profile", "", "config profile to use (env: OPENEMAIL_PROFILE)")
	pf.StringVar(&a.flagAPIURL, "api-url", "", "override the API base URL (env: OPENEMAIL_API_URL)")
	pf.StringVar(&a.flagConsoleURL, "console-url", "", "console origin that authorizes 'login' (env: OPENEMAIL_CONSOLE_URL)")
	pf.StringVar(&a.flagAPIKey, "api-key", "", "use this bearer token for one invocation (env: OPENEMAIL_API_KEY)")
	pf.BoolVar(&a.flagJSON, "json", false, "output machine-readable JSON")
	pf.BoolVar(&a.flagNoColor, "no-color", false, "disable color output")
	pf.BoolVar(&a.flagDebug, "debug", false, "print debug detail on errors")
	pf.BoolVar(&a.flagNoKeyring, "no-keyring", false, "store keys in a 0600 file instead of the OS keychain (env: OPENEMAIL_NO_KEYRING)")

	// Dynamic completion for --profile from the config's profile names.
	_ = root.RegisterFlagCompletionFunc("profile", func(_ *cobra.Command, _ []string, _ string) ([]string, cobra.ShellCompDirective) {
		cfg, err := config.Load()
		if err != nil {
			return nil, cobra.ShellCompDirectiveNoFileComp
		}
		names := make([]string, 0, len(cfg.Profiles))
		for name := range cfg.Profiles {
			names = append(names, name)
		}
		return names, cobra.ShellCompDirectiveNoFileComp
	})

	addCommandGroup(root, "auth", "Authentication & Session:",
		newLoginCmd(a),
		newLogoutCmd(a),
		newWhoamiCmd(a),
		newStatusCmd(a),
	)
	addCommandGroup(root, "mail", "Mail, Threads & Sending:",
		newMessagesCmd(a),
		newThreadsCmd(a),
		newSearchCmd(a),
		newLabelsCmd(a),
		newComposeCmd(a),
		newSendCmd(a),
		newTemplatesCmd(a),
	)
	addCommandGroup(root, "filtering", "Filtering, Forwarding & Lists:",
		newRulesCmd(a),
		newSieveCmd(a),
		newVacationCmd(a),
		newForwardingCmd(a),
		newSuppressionsCmd(a),
		newListsCmd(a),
		newPickupsCmd(a),
	)
	addCommandGroup(root, "pim", "Calendars, Contacts & Preferences:",
		newCalendarsCmd(a),
		newAddressbooksCmd(a),
		newPimCmd(a),
		newPrefsCmd(a),
	)
	addCommandGroup(root, "directory", "Directory & Tenant Management:",
		newMailboxesCmd(a),
		newIdentitiesCmd(a),
		newCredentialsCmd(a),
		newRoutesCmd(a),
		newPatternsCmd(a),
		newDomainsCmd(a),
		newAccountsCmd(a),
		newKeysCmd(a),
	)
	addCommandGroup(root, "tools", "Console, Live Stream & Operator Tools:",
		newUICmd(a),
		newWatchCmd(a),
		newDeliverCmd(a),
		newAPICmd(a),
		newAdminCmd(a),
		newUpgradeCmd(a),
		newVersionCmd(a),
	)
	// Decide admin-group help visibility now (see eagerProfileRole): --help skips
	// PersistentPreRunE, so this cannot wait until preRun.
	if a.adminCmd != nil {
		a.adminCmd.Hidden = eagerProfileRole() != coreapi.PrincipalSystem
	}
	rejectUnknownSubcommands(root)
	return root
}

func addCommandGroup(root *cobra.Command, id, title string, cmds ...*cobra.Command) {
	root.AddGroup(&cobra.Group{ID: id, Title: title})
	for _, c := range cmds {
		c.GroupID = id
		root.AddCommand(c)
	}
}

func registerEnumFlagCompletion(cmd *cobra.Command, flagName string, values ...string) {
	_ = cmd.RegisterFlagCompletionFunc(flagName, func(_ *cobra.Command, _ []string, _ string) ([]string, cobra.ShellCompDirective) {
		return values, cobra.ShellCompDirectiveNoFileComp
	})
}

// rejectUnknownSubcommands gives every command group a RunE, because cobra
// refuses an unknown subcommand only at the ROOT: `openemail labels get X`
// matched `labels`, found no `get` under it, and cobra's answer was the
// group's help text on stdout and exit 0 — a wrong command that reads as
// success to a script and as "so which of these did I get?" to a person.
// Making the group runnable changes nothing for the bare `openemail labels`
// (still its help) and turns the stray word into "unknown command", with
// cobra's own did-you-mean suggestions and the usage exit code.
func rejectUnknownSubcommands(c *cobra.Command) {
	for _, sub := range c.Commands() {
		rejectUnknownSubcommands(sub)
	}
	if !c.HasSubCommands() || c.Runnable() {
		return
	}
	c.RunE = func(cmd *cobra.Command, args []string) error {
		if len(args) == 0 {
			return cmd.Help()
		}
		msg := fmt.Sprintf("unknown command %q for %q", args[0], cmd.CommandPath())
		// The distance the root uses (cobra sets it lazily, and only there).
		if cmd.SuggestionsMinimumDistance <= 0 {
			cmd.SuggestionsMinimumDistance = 2
		}
		if s := cmd.SuggestionsFor(args[0]); len(s) > 0 {
			msg += "\n\nDid you mean this?\n\t" + strings.Join(s, "\n\t")
		}
		msg += fmt.Sprintf("\n\nRun '%s --help' for its commands", cmd.CommandPath())
		return usageError(errors.New(msg))
	}
}

func newVersionCmd(a *app) *cobra.Command {
	return &cobra.Command{
		Use:     "version",
		Short:   "Print the CLI version",
		Long:    "Print the installed openemail CLI version.",
		Example: "  openemail version\n  openemail version --json",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			a.out.Emit(map[string]string{"version": Version}, func(w io.Writer) {
				fmt.Fprintf(w, "openemail %s\n", Version)
			})
			return nil
		},
	}
}

// errorHint returns a one-line remedy for the errors whose bare name doesn't
// tell a user what to do next. Empty when the code speaks for itself.
// mailboxBearer is whether the request carried a mailbox app password, for the
// one code whose remedy depends on who is asking.
func errorHint(ae *coreapi.APIError, mailboxBearer bool) string {
	// The one hint keyed on the STATUS rather than the code: a 401 is the end of
	// a credential's life whatever core called it, and one of the ways it ends is
	// a CLI key lapsing from disuse — a death the platform schedules by itself,
	// which nothing else would ever tell the user about. Named as a possibility
	// rather than a diagnosis, because a mistyped or revoked key answers exactly
	// the same way and all three have the same fix.
	if ae.Status == 401 {
		return "this key is no longer valid — it may have been revoked, or it may have lapsed from disuse; run openemail login to get a new one"
	}
	addr, _ := ae.Extra["address"].(string)
	// The loop/consent refusals name the offending address in `target`, not
	// `address` — a different key because it is not always the one asked for.
	tgt, _ := ae.Extra["target"].(string)
	switch ae.Code {
	case "no_mail_store":
		return "this identity has no mail store — bind a mailbox delivery route to it before using mail features"
	case "grantee_has_no_mail_store":
		return "the recipient of this share needs a mail store — choose a mail-enabled identity, or bind a mailbox delivery route to the recipient first"
	case "notice_mailbox_no_mail_store":
		return "account notices need a mail store — choose a mail-enabled identity as the notice mailbox"
	case "address_taken":
		// Create-and-bind: the address is already routed to some mailbox.
		if addr != "" {
			return fmt.Sprintf("%s is already routed — choose another address, or delete its route to reassign it", addr)
		}
		return "that address is already routed — choose another, or delete its route to reassign it"
	case "address_not_routed":
		// The primary-address label must name a route to THIS mailbox first.
		if addr != "" {
			return fmt.Sprintf("bind it first: openemail routes create %s --type mailbox --mailbox <id>", addr)
		}
		return "bind the address to this mailbox first (openemail routes create … --type mailbox --mailbox <id>)"
	case "account_required":
		// The suspended listing is one account's, so a system key names it.
		if ae.Method == "GET" && ae.Path == "/identities" {
			return "the suspended listing is one account's: pass --account <id>"
		}
		// System keys must choose domain ownership explicitly (core refuses to
		// mint a tenant-invisible platform domain by omission).
		return "system keys must choose ownership: pass --account <id>, or --platform for a domain owned by no account"
	case "suspension_not_enabled":
		// Staged rollout: the writer is on for operators before owners.
		return "owner suspension is not enabled on this deployment yet; nothing was changed"
	case "not_suspendable":
		return "this is a platform identity, which belongs to no account and cannot be suspended"
	case "control_exclusive":
		return "suspended must be sent alone; change other mailbox fields with a separate `mailboxes update`"
	case "sending_not_writable":
		// Sending is earned from DNS, not set. Point at the loop that grants it.
		// "bounce record", not "SPF record": the spf KIND is the oe-bounce
		// CNAME now, and naming SPF here sends people hunting for an apex TXT
		// that is not in their instructions. Which records those are follows
		// the domain's sending modes (core#1068), so the hint names the list
		// rather than counting CNAMEs.
		return "sending is activated by DNS, not by a flag: publish the bounce and DKIM records its sending modes ask for (openemail domains dns <domain>), then re-run openemail domains create <domain>"
	case "domain_claimed_elsewhere":
		// The caller proved control, so core told them the truth rather than
		// hiding behind the anti-enumeration 409. There is no self-service move.
		return "you control this domain's DNS, but another account holds it here — contact support to have it transferred"
	// A domain's mxHost (core#1068): the vanity mx hostname of ANOTHER domain
	// of the account, named as this domain's MX guidance. Core answers one
	// code for every name it will not take, so the hint says what a name it
	// takes is rather than guessing which rule missed.
	case "mx_host_unavailable":
		return "an MX host must be the mx hostname ANOTHER domain of this account claims, within this key's domains — claim it on that domain first (openemail domains hostnames set <that-domain> mx <hostname>), then name it here"
	case "alias_mx_host_exclusive":
		return "a domain cannot be made an alias and given an MX host in one change — run the two as separate domains update commands"
	case "domain_has_mx_hostname":
		d := domainInPath(ae.Path, "<domain>")
		return fmt.Sprintf("%s claims an mx hostname of its own, so it cannot point at another domain's — release its own first: openemail domains hostnames delete %s mx", d, d)
	case "domain_uses_mx_host":
		d := domainInPath(ae.Path, "<domain>")
		return fmt.Sprintf("%s names another domain's mx hostname as its MX host — clear that first: openemail domains update %s --clear-mx-host", d, d)
	case "hostname_in_use":
		// Core names no domains here, on purpose, so the hint points at where
		// each domain's MX host is shown.
		return "other domains of this account name this mx hostname as their MX host — point them elsewhere first (openemail domains update <other-domain> --clear-mx-host, or --mx-host <another-hostname>); openemail domains list shows each domain's MX HOST"
	case "system_credentials_required":
		path := strings.Split(strings.Trim(strings.TrimPrefix(ae.Path, "/api/v1"), "/"), "/")
		if len(path) >= 2 && path[0] == "identities" {
			if ae.Method == "DELETE" && len(path) == 2 {
				return "immediate deletion needs a system key unless this mailbox was created with --ephemeral; omit --purge to keep its 7-day undo window"
			}
			if ae.Method == "POST" && len(path) == 3 && path[2] == "purge" {
				return "purging an already-deleted mailbox always needs a system key; an account key can restore it while its undo window is open"
			}
		}
	case "ephemeral_immutable":
		return "ephemeral is fixed at creation — choose --ephemeral when creating a new mailbox; an existing mailbox cannot be made disposable"
	case "ephemeral_requires_account":
		return "an ephemeral mailbox must belong to an account — with a system key, pass --account <id> when creating it"
	case "account_credentials_required":
		// The code names the credential the surface wants, and THREE callers
		// get it. A mailbox app password does on the account-only writes inside its
		// own mailbox's surface: outbound address lists (core#533), a login
		// password. Core's message already says which; the remedy is a
		// different key, held by whoever runs the account.
		if mailboxBearer {
			return "a mailbox app password cannot make this change — it needs an account key; ask the account's administrator, or sign in with one (openemail login)"
		}
		// A domain-restricted key on /domains: core answers it for a domain
		// outside the key's scope, and for a sending mode other than the
		// defaults (core#1068). The code does not say which, so the hint
		// names both.
		if strings.HasPrefix(apiPath(ae.Path), "/domains") {
			return "this key is restricted to specific domains: it cannot add a domain outside its scope, and it may ask only for the default sending modes (--bounce default, --dkim default). Use an unrestricted account key for another domain, or for --bounce sender, --dkim key: or --dkim set:"
		}
		// A domain-restricted key on an account-tier surface. Most directory
		// commands work with one, which is exactly why the few that do not read
		// as a bug rather than as the restriction doing its job.
		return "this key is restricted to specific domains — account-wide commands (accounts, audit, keys) need an unrestricted key"
	case "semantic_not_enabled":
		// ONE code, two different remedies, and the status is what separates
		// them — which is exactly the ambiguity a CLI should resolve rather
		// than pass through. Core collapses them on purpose (D36: authorization
		// has already passed, so the code leaks nothing), but "not enabled" is
		// unactionable when it could mean either the account's plan gate or
		// this mailbox's own switch.
		if ae.Status == 403 {
			return "this account does not have the semantic-search plan gate — an operator sets it: openemail accounts update <accountId> --semantic true (system key)"
		}
		return "either this mailbox has not opted in (openemail mailboxes update <id> --semantic true) or its account lacks the plan gate (openemail accounts get <accountId> — 'Semantic search'); check the account first, since the mailbox cannot opt in without it"
	case "semantic_mailboxes_opted_in":
		// Refusing to clear the gate under a mailbox that is still using it.
		// The remedy is an ORDER, not a flag, and the order is the point: the
		// tenant's opt-out is what deletes the embeddings.
		return "mailboxes on this account still have semantic search on — clearing the plan gate would leave paid-for embeddings running: opt each one out first (openemail mailboxes update <id> --semantic false, which deletes its embeddings)"
	case "semantic_capacity":
		// Not the caller's fault and not fixable by them.
		return "no vector shard is open for new mailboxes — an operator adds one; openemail api GET /system/vec shows the fan's state (system key)"
	case "semantic_misconfigured":
		// Deliberately distinguished from the transient sibling: core sends no
		// Retry-After here because retrying never resolves it.
		return "semantic search is not configured on this deployment — retrying will not help; openemail api GET /system/vec shows whether any shard is reachable (system key)"
	case "not_embedded":
		// `/similar` on a message the backfill has not reached. `semanticFloor`
		// rides the error, and it is the actionable half.
		if floor, ok := ae.Extra["semanticFloor"].(float64); ok && floor > 0 {
			return fmt.Sprintf("this message is older than the indexed window (indexed from %s) — reach further back with: openemail mailboxes update <id> --semantic-floor all", fmtEpoch(int64(floor)))
		}
		return "this message has not been embedded — it may predate the indexed window, or the backfill may still be running"
	case "verification_unavailable":
		// A resolver outage, not the customer's DNS. Retrying is the whole fix.
		return "DNS could not be queried just now — nothing was changed; try again shortly"
	case "destination_unverified":
		// The forwarding ceremony: an address has to answer a code before mail
		// may be pointed at it — by forward-all, a filter rule or a Sieve
		// redirect alike, and core answers all three with this one word.
		// `target` is the address that has not (or whose owner revoked it: the
		// same `add` re-runs the ceremony on an existing row).
		if tgt != "" {
			return fmt.Sprintf("%s has not confirmed it wants this mail — send it a code with `openemail forwarding add %s`, enter the code with `forwarding verify`, then point at it again", tgt, tgt)
		}
		return "that address has not confirmed it wants this mail — send it a code with `openemail forwarding add <address>`, enter the code with `forwarding verify`, then point at it again"
	case "destination_is_self":
		// The loop vocabulary below is core's, and the same four codes answer a
		// route, a pattern, a group member and a filter rule as answer a
		// forwarding destination — so these are worded for any of them. `target`
		// is the address core refused, which on a chain is the far end rather
		// than the one that was typed.
		return "that address already delivers where the mail starts — it would arrive back where it came from"
	case "destination_loops":
		// The `chain` field is printed above by Detail(), so name it rather than
		// repeating it.
		return "that address routes back here — the chain above is the loop; break it at one end before pointing anything at it"
	case "destination_chain_too_long":
		return "that address forwards on again, too many hops deep — point at the address the mail actually lands in"
	case "destination_not_permitted":
		// The mailbox's permitted-recipients allowlist, which is an operator
		// control: naming the remedy matters because nothing the user can run
		// changes it.
		return "an allowlist on this mailbox does not permit that address — an operator maintains it; have it added, or use an address already on it"
	case "destination_fans_out":
		// Consent, not routing: both halves of the ceremony are addressed to one
		// person, so an address that reaches several cannot hold either. Named
		// concretely, because "fans out" tells a user nothing about their own
		// address book.
		if tgt != "" {
			return fmt.Sprintf("%s reaches more than one recipient here (a group, an alias, a webhook, or a route that forwards on) — nobody there can answer the code, and the disable link would stop your forwarding for whoever clicked it first; name one person's address", tgt)
		}
		return "that address reaches more than one recipient here (a group, an alias, a webhook, or a route that forwards on) — nobody there can answer the code, and the disable link would stop your forwarding for whoever clicked it first; name one person's address"
	case "run_cooldown":
		// Core's wait between two runs of a source is an operator's setting
		// (pickup-run-wait-minutes), so the hint says only what core answered:
		// retryAfter, the same seconds as its Retry-After header.
		if ra, ok := ae.Extra["retryAfter"]; ok {
			seconds := 0
			switch v := ra.(type) {
			case float64:
				seconds = int(v)
			case int:
				seconds = v
			}
			if seconds > 0 {
				return fmt.Sprintf("pickup is on cooldown — please wait %s before fetching again", waitWords(seconds))
			}
		}
		return "pickup is on cooldown — please wait before fetching again"
	case "pickup_limit_reached":
		if lim, ok := ae.Extra["limit"]; ok {
			switch v := lim.(type) {
			case float64:
				return fmt.Sprintf("this mailbox has reached the limit of %d pickup sources", int(v))
			case int:
				return fmt.Sprintf("this mailbox has reached the limit of %d pickup sources", v)
			}
		}
		return "this mailbox has reached the maximum number of pickup sources"
	// core#1068 sending modes.
	case "sending_modes_disabled":
		return "this account's sending modes are not open: an operator opens them (openemail accounts update <accountId> --sending-modes true, with a system key); the default modes need nothing"
	case "sending_modes_in_use":
		return "domains of this account still use a sending mode: move each back first (openemail domains update <domain> --bounce default --dkim default); openemail domains list shows BOUNCE and DKIM"
	case "invalid_hostname":
		if strings.HasSuffix(apiPath(ae.Path), "/spf-include") {
			return "the SPF include must be a hostname such as spf.provider.example: at least two labels of letters, digits, hyphens and underscores, with no port, path or @"
		}
	case "spf_include_in_use":
		return "domains of this account are in bounce mode sender and name the include it holds: move them to --bounce default first (openemail domains update <domain> --bounce default), or keep the value they name"
	case "spf_include_required":
		return "bounce mode sender needs the account's SPF include: set it first (openemail accounts spf-include set <hostname>)"
	case "dkim_selector_reserved":
		return "oe1 and oe2 are the platform's own selectors: choose a selector of your own"
	case "invalid_dkim_key":
		return dkimKeyReasonHint(ae.Extra["reason"])
	case "dkim_key_limit_reached":
		return fmt.Sprintf("the account holds the most DKIM keys it may (%s): delete one no domain names (openemail accounts dkim-keys delete <dkimKeyId>)", limitWords(ae.Extra["limit"]))
	case "dkim_not_configured":
		return "this deployment cannot store DKIM keys (its key-encryption key is not set): nothing was stored; an operator must configure it"
	case "dkim_key_in_use":
		return "domains still sign with this key: move them off first (openemail domains update <domain> --dkim default), then wait ten minutes before deleting it"
	case "selector_set_limit_reached":
		return fmt.Sprintf("the account holds the most selector sets it may (%s): delete one no domain names (openemail accounts selector-sets delete <selectorSetId>)", limitWords(ae.Extra["limit"]))
	case "selector_set_in_use":
		return "domains still sign under this set: move them off first (openemail domains update <domain> --dkim default), then wait ten minutes before deleting it"
	case "dkim_key_unavailable":
		return "the account holds no DKIM key with that id: check it with openemail accounts dkim-keys list"
	case "selector_set_unavailable":
		return "the account holds no selector set with that id: check it with openemail accounts selector-sets list"
	case "alias_sending_modes_exclusive":
		return "a domain cannot be made an alias and given sending modes in one change: run the two as separate domains update commands"
	case "sending_records_not_live":
		return "publish the DNS records for the requested mode, then run the same update again"
	case "domain_transition_in_progress":
		// On a create core may have written the domain before its first
		// advance lost the race (core's own text says so): a re-run
		// advances it either way.
		if ae.Method == "POST" && apiPath(ae.Path) == "/domains" {
			return "the domain or its account changed while this ran: the domain may already be created. Run the same create again, which advances it"
		}
		return "the domain or its account changed while this ran, so nothing was written: run it again"
	case "credential_rights":
		// Core names a right or requires a key minted without rights. A null
		// requirement means Core has yet to classify the route for delegates.
		required, defined := ae.Extra["required"]
		right, _ := required.(string)
		switch {
		case right == "unrestricted" || (defined && required == nil):
			return "this operation needs a key minted without rights. Create one with openemail keys create (using an unrestricted account key or a system key)"
		case right != "":
			return fmt.Sprintf("use an account key with the %q right for this operation", right)
		}
	case "rate_limited":
		// Core's DNS budget always returns Retry-After: 60. Its identity
		// unavailable handler can return the same code on these routes with 5.
		if ae.Status == http.StatusTooManyRequests && ae.RetryAfterSeconds == 60 && !mailboxBearer && isDNSCheckBudgetRoute(ae.Method, ae.Path) {
			return fmt.Sprintf("the account's DNS check budget is spent for now. Try again in %s", waitWords(ae.RetryAfterSeconds))
		}
	case "source_is_self":
		return "cannot fetch from this mailbox itself — pickup is for consolidating mail from other mailboxes or external providers"
	case "duplicate_source":
		return "a pickup source for this server and username already exists on this mailbox"
	}
	return ""
}

// apiPath is a request path relative to /api/v1, whichever way it was kept.
func apiPath(path string) string {
	return "/" + strings.Trim(strings.TrimPrefix(path, "/api/v1"), "/")
}

func isDNSCheckBudgetRoute(method, path string) bool {
	parts := strings.Split(strings.TrimPrefix(apiPath(path), "/"), "/")
	switch method {
	case http.MethodGet:
		return len(parts) == 3 && parts[0] == "accounts" && parts[1] != "" && parts[2] == "sending-health"
	case http.MethodPatch:
		return len(parts) == 2 && parts[0] == "domains"
	case http.MethodPost:
		return len(parts) == 4 && parts[0] == "domains" && parts[1] != "" && parts[2] == "dns" && parts[3] == "check"
	}
	return false
}

// limitWords reads a cap core sent as a number.
func limitWords(v any) string {
	if f, ok := v.(float64); ok && f > 0 {
		return fmt.Sprintf("%d", int(f))
	}
	return "its cap"
}

// dkimKeyReasonHint turns invalid_dkim_key's reason into what to do about
// the file. Core's words, shortened; none repeats any part of the key.
func dkimKeyReasonHint(reason any) string {
	switch reason {
	case "not_pem":
		return "the file must hold exactly one PEM block, the private key's own"
	case "not_private_key":
		return "the PEM holds a public key, a certificate or a certificate request: pass the private key"
	case "encrypted":
		return "the key is passphrase-protected: decrypt it first, for example openssl pkey -in key.pem -out plain.pem"
	case "not_rsa":
		return "only RSA keys are taken (not EC, Ed25519 or DSA)"
	case "key_size":
		return "the key must have 1024 to 4096 bits"
	case "malformed_key":
		return "the key structure inside the PEM is broken: export the key again"
	case "unsupported_key":
		return "a plain RSA private key is needed (not RSASSA-PSS, OpenSSH, multi-prime, or parameters outside the signer's requirements)"
	case "inconsistent_key":
		return "the key's parts disagree, or a public key it carries is another key's: export the key again"
	}
	return "the key is not an unencrypted RSA private key of 1024 to 4096 bits in one PEM block"
}

// domainInPath returns the domain a /domains/<domain>/... request named, or
// fallback when the path names none.
func domainInPath(path, fallback string) string {
	parts := strings.Split(strings.Trim(strings.TrimPrefix(path, "/api/v1"), "/"), "/")
	if len(parts) >= 2 && parts[0] == "domains" && parts[1] != "" {
		return parts[1]
	}
	return fallback
}

// waitWords says a wait core answered in seconds: in seconds under two minutes,
// else in whole minutes, rounded up so a user who waits that long is never
// early.
func waitWords(seconds int) string {
	switch {
	case seconds == 1:
		return "1 second"
	case seconds < 120:
		return fmt.Sprintf("%d seconds", seconds)
	}
	return fmt.Sprintf("%d minutes", (seconds+59)/60)
}

func (a *app) printError(err error) {
	if errors.Is(err, errSilent) {
		return // the command already rendered its report; only the exit code matters
	}
	p := a.out
	if p == nil {
		p = newPrinter(a.flagJSON, a.flagNoColor)
	}
	if ae, ok := coreapi.AsAPIError(err); ok {
		// A 404 carries no message from core, so the subject line is the CLI's:
		// what it asked for, read off the path it asked on.
		subject, hints := "", []string(nil)
		if ae.Status == 404 && !ae.NoMailStore {
			subject, hints = describeNotFound(ae)
			if subject == "" && len(hints) == 0 {
				hints = []string{"(the resource does not exist, or is not accessible with this key)"}
			}
		}
		if subject != "" {
			fmt.Fprintf(os.Stderr, "%s %s: %s\n", p.paint(colRed, "error:"), sanitizeCell(ae.Error()), sanitizeCell(subject))
		} else {
			fmt.Fprintf(os.Stderr, "%s %s\n", p.paint(colRed, "error:"), sanitizeCell(ae.Error()))
		}
		if ae.Line > 0 {
			fmt.Fprintf(os.Stderr, "  at line %d, column %d\n", ae.Line, ae.Col)
		}
		if d := ae.Detail(); d != "" {
			fmt.Fprintln(os.Stderr, sanitizeBody(d))
		}
		for _, h := range hints {
			fmt.Fprintln(os.Stderr, p.Dim("  "+sanitizeCell(h)))
		}
		if h := errorHint(ae, isMailboxBearer(a.token)); h != "" {
			fmt.Fprintln(os.Stderr, p.Dim("  "+sanitizeCell(h)))
		}
		if a.flagDebug && len(ae.Body) > 0 {
			fmt.Fprintf(os.Stderr, "%s\n", p.Dim(sanitizeBody(string(ae.Body))))
		}
		return
	}
	fmt.Fprintf(os.Stderr, "%s %s\n", p.paint(colRed, "error:"), sanitizeBody(err.Error()))
}

// isMailboxBearer reports a mailbox app password (`oemp_…`, the prefix core
// mints them under) as opposed to an account or system API key (`oek_…`). Read
// off the token itself, so it holds however the key was supplied — a stored
// profile, --api-key or OPENEMAIL_API_KEY — and costs no request.
func isMailboxBearer(token string) bool {
	return strings.HasPrefix(token, "oemp_") && len(token) > len("oemp_")
}
