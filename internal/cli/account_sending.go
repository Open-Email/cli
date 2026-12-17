package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"strings"

	"github.com/Open-Email/cli/internal/coreapi"
	"github.com/spf13/cobra"
	"golang.org/x/term"
)

// The account half of core#1068's sending modes, for a provider whose
// customers' domains keep the provider's own sending records: the SPF include
// its domains name at their apex, its own DKIM keys, and its selector sets.
// An operator opens them with `accounts update <id> --sending-modes true`;
// each domain then picks its modes with `domains create|update --bounce` and
// `--dkim`. The sub-resources default to the key's own account, like
// `accounts retention`; a system key names the tenant with --account.

// sendingAccount is the account a sub-resource command acts on: --account
// when given (no whoami round trip), else the key's own account.
func sendingAccount(ctx context.Context, a *app, client *coreapi.Client, flagAccount string) (string, error) {
	if flagAccount != "" {
		return flagAccount, nil
	}
	id, _, err := suppressionScope(ctx, a, client, "")
	return id, err
}

// maxDkimPrivateKey is core's cap on the imported PEM (16384 characters; a
// PEM is ASCII, so bytes and characters agree).
const maxDkimPrivateKey = 16384

// --- the SPF include ---------------------------------------------------------

func newAccountSpfIncludeCmd(a *app) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "spf-include",
		Short: "Set or clear the SPF include the account's domains name in bounce mode sender",
		Long: "The hostname the account's domains authorize at their apex with\n" +
			"`include:<hostname>` in bounce mode sender (`domains update <domain>\n" +
			"--bounce sender`). Use the platform's SPF hostname directly or a provider\n" +
			"hostname whose SPF record authorizes the platform through an include or\n" +
			"redirect. `accounts sending-health <accountId>` checks the selected hostname.\n" +
			"Setting it needs the account's sending modes open (an operator's `accounts\n" +
			"update <accountId> --sending-modes true`) and a key minted without rights.\n" +
			"The stored value appears in `accounts get`.",
	}
	cmd.AddCommand(newSpfIncludeSetCmd(a), newSpfIncludeClearCmd(a))
	return cmd
}

func newSpfIncludeSetCmd(a *app) *cobra.Command {
	var account string
	cmd := &cobra.Command{
		Use:     "set <hostname>",
		Short:   "Set the account's SPF include",
		Example: "  openemail accounts spf-include set spf.provider.example",
		Long: "Store the hostname the account's domains name with `include:<hostname>`. Core\n" +
			"normalizes it (lowercase, no trailing dot) and prints the stored form. While a\n" +
			"domain is in bounce mode sender only the value already held is accepted\n" +
			"(409 spf_include_in_use): move those domains back to `--bounce default`\n" +
			"first. Setting the value already held succeeds.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			host := args[0]
			if strings.TrimSpace(host) == "" {
				return usageError(errors.New("pass the platform's SPF hostname or a provider hostname whose SPF record authorizes the platform"))
			}
			client, err := a.authedClient()
			if err != nil {
				return err
			}
			acc, err := sendingAccount(cmd.Context(), a, client, account)
			if err != nil {
				return err
			}
			res, err := client.SetAccountSpfInclude(cmd.Context(), acc, host)
			if err != nil {
				return err
			}
			a.out.Emit(res, func(w io.Writer) {
				a.out.Successf("SPF include for account %s set", acc)
				fmt.Fprintln(w, sanitizeCell(strOr(res.SpfInclude, "")))
				a.out.Msgf("  check it: openemail accounts sending-health %s", acc)
			})
			return nil
		},
	}
	accountFlag(cmd, &account)
	return cmd
}

func newSpfIncludeClearCmd(a *app) *cobra.Command {
	var account string
	cmd := &cobra.Command{
		Use:   "clear",
		Short: "Clear the account's SPF include",
		Long: "Remove the account's SPF include. Refused while any of its domains is in\n" +
			"bounce mode sender (409 spf_include_in_use): move those domains back to\n" +
			"`--bounce default` first.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			client, err := a.authedClient()
			if err != nil {
				return err
			}
			acc, err := sendingAccount(cmd.Context(), a, client, account)
			if err != nil {
				return err
			}
			res, err := client.ClearAccountSpfInclude(cmd.Context(), acc)
			if err != nil {
				return err
			}
			a.out.Emit(res, func(io.Writer) {
				a.out.Successf("SPF include for account %s cleared", acc)
			})
			return nil
		},
	}
	accountFlag(cmd, &account)
	return cmd
}

// --- sending health ----------------------------------------------------------

func newAccountSendingHealthCmd(a *app) *cobra.Command {
	return &cobra.Command{
		Use:     "sending-health <accountId>",
		Aliases: []string{"health"},
		Short:   "Check that the account's SPF include and selector-set chains reach the platform",
		Long: "Check the hostname the account uses as its SPF include. The platform's SPF\n" +
			"hostname needs one valid SPF record. A provider hostname needs one SPF record\n" +
			"that authorizes the platform through a positive include or an effective redirect.\n\n" +
			"Each selector set's two names under its target must lead, through CNAMEs, to\n" +
			"the paired oe1 and oe2 names within five hops. Keep those chains to four when\n" +
			"customer domains point at those names, since their own alias adds a hop.\n\n" +
			"LIVE is yes, no, or ? when the lookup failed (unknown, not broken). A reading\n" +
			"is reused for up to a minute; a fresh one spends the account's DNS check budget\n" +
			"(429 rate_limited past it). --json prints core's body unchanged.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			client, err := a.authedClient()
			if err != nil {
				return err
			}
			h, raw, err := client.GetAccountSendingHealth(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			a.out.EmitRaw(raw, func(w io.Writer) { printSendingHealth(w, a.out, h) })
			return nil
		},
	}
}

func printSendingHealth(w io.Writer, p *Printer, h *coreapi.SendingHealth) {
	fmt.Fprintf(w, "Checked %s\n\n", fmtEpoch(h.CheckedAt))
	if h.SpfInclude == nil {
		fmt.Fprintln(w, "SPF include: none set (openemail accounts spf-include set <hostname>)")
	} else {
		s := h.SpfInclude
		requirement := s.Expected
		if platform, ok := strings.CutPrefix(s.Expected, "include:"); ok {
			switch platform {
			case "":
				requirement = "platform SPF hostname is unconfigured"
			case s.Name:
				requirement = "one valid SPF record"
			default:
				requirement = s.Expected + " or effective redirect=" + platform
			}
		}
		fmt.Fprintln(w, "SPF include")
		printTable(w, p, []string{"NAME", "TYPE", "REQUIREMENT", "LIVE", "FOUND"}, [][]string{
			{s.Name, s.Type, requirement, boolYNUnknown(s.OK), joinFound(s.Found, " | ")},
		})
	}
	fmt.Fprintln(w)
	if len(h.SelectorSets) == 0 {
		fmt.Fprintln(w, "Selector sets: none (openemail accounts selector-sets create)")
		return
	}
	fmt.Fprintln(w, "Selector sets")
	rows := [][]string{}
	for _, set := range h.SelectorSets {
		for _, al := range set.Aliases {
			rows = append(rows, []string{set.ID, al.Selector, al.Name, orDash(al.Reaches), boolYNUnknown(al.OK), joinFound(al.Found, " -> ")})
		}
	}
	printTable(w, p, []string{"SET", "PLATFORM", "NAME", "MUST REACH", "LIVE", "CHAIN FOUND"}, rows)
}

func joinFound(found []string, sep string) string {
	if len(found) == 0 {
		return "-"
	}
	return strings.Join(found, sep)
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

// --- account DKIM keys -------------------------------------------------------

func newAccountDkimKeysCmd(a *app) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "dkim-keys",
		Short: "Import and manage the account's own DKIM signing keys",
		Long: "The account's own DKIM keys, for domains that sign with the provider's key\n" +
			"under the provider's own selector (`domains update <domain> --dkim key:<id>`).\n" +
			"Each such domain publishes the key's TXT record at\n" +
			"`<selector>._domainkey.<domain>`. Not the platform key (`admin dkim`), and not\n" +
			"API keys (`keys`). Importing needs the account's sending modes open.\n" +
			"Deleting needs no open sending modes. Both need a key minted without rights.\n" +
			"Keys are immutable and hold no private material on the way out.",
	}
	cmd.AddCommand(
		newDkimKeyImportCmd(a),
		newDkimKeyListCmd(a),
		newDkimKeyGetCmd(a),
		newDkimKeyDeleteCmd(a),
	)
	return cmd
}

// fileIsTerminal says whether an opened --private-key-file is a terminal
// (a path such as /dev/stdin, /dev/fd/0 or /dev/tty). A seam for tests.
var fileIsTerminal = func(f *os.File) bool {
	return term.IsTerminal(int(f.Fd()))
}

// readPrivateKeyFile reads the PEM to import from a file, or from a pipe with
// "-". Never from a terminal (a pasted key is echoed and stays in
// scrollback), never past core's cap, never trimmed (core takes LF or CRLF as
// written). Errors omit the argument in case it contains the PEM itself.
func readPrivateKeyFile(path string) (string, error) {
	if path == "" {
		return "", usageError(errors.New("pass --private-key-file <path> (or --private-key-file - to read a pipe)"))
	}
	var r io.Reader
	var terminal bool
	if path == "-" {
		r, terminal = os.Stdin, stdinIsTerminal()
	} else {
		f, err := os.Open(path)
		if err != nil {
			return "", privateKeyFileError("open", err)
		}
		defer f.Close()
		r, terminal = f, fileIsTerminal(f)
	}
	if terminal {
		return "", usageError(errors.New("refusing to read a private key from a terminal because it would be echoed and kept in scrollback. Pass --private-key-file <path>, or pipe it to --private-key-file -"))
	}
	b, err := io.ReadAll(io.LimitReader(r, maxDkimPrivateKey+1))
	if err != nil {
		return "", privateKeyFileError("read", err)
	}
	if len(b) > maxDkimPrivateKey {
		return "", usageError(fmt.Errorf("--private-key-file input exceeds the %d-character limit", maxDkimPrivateKey))
	}
	if len(b) == 0 {
		return "", usageError(errors.New("--private-key-file input is empty"))
	}
	return string(b), nil
}

func privateKeyFileError(action string, err error) error {
	var pathErr *os.PathError
	if errors.As(err, &pathErr) {
		err = pathErr.Err
	}
	return fmt.Errorf("%s --private-key-file: %w", action, err)
}

func newDkimKeyImportCmd(a *app) *cobra.Command {
	var account, keyFile string
	cmd := &cobra.Command{
		Use:   "import <selector>",
		Short: "Import a private key to sign the account's domains under selector",
		Example: "  openemail accounts dkim-keys import s2026 --private-key-file key.pem\n" +
			"  openssl genpkey -algorithm RSA -pkeyopt rsa_keygen_bits:2048 | openemail accounts dkim-keys import s2026 --private-key-file -",
		Long: "Import an RSA private key (1024 to 4096 bits) as an unencrypted PEM, PKCS#8\n" +
			"(BEGIN PRIVATE KEY) or PKCS#1 (BEGIN RSA PRIVATE KEY). Pass the key's file path\n" +
			"with --private-key-file or pass `-` to read from a pipe. The CLI refuses\n" +
			"terminal input and keeps the key out of its output. For an encrypted key,\n" +
			"first run `openssl pkey -in key.pem -out plain.pem`. A remote API must use\n" +
			"HTTPS. Local development on loopback can use HTTP.\n\n" +
			"The selector is the provider's own (oe1 and oe2 are the platform's), and\n" +
			"several keys may share one. Not retried after a 503: a replay could store a\n" +
			"second key, so list the keys before running it again. Prints the TXT record\n" +
			"each domain that signs with the key publishes.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if target, err := url.Parse(a.apiURL); err == nil && target.Scheme == "http" && !isLoopbackHost(target.Hostname()) {
				return usageError(errors.New("DKIM key import requires HTTPS for a remote API"))
			}
			pem, err := readPrivateKeyFile(keyFile)
			if err != nil {
				return err
			}
			client, err := a.authedClient()
			if err != nil {
				return err
			}
			acc, err := sendingAccount(cmd.Context(), a, client, account)
			if err != nil {
				return err
			}
			k, err := client.CreateAccountDkimKey(cmd.Context(), acc, args[0], pem)
			if err != nil {
				return err
			}
			a.out.Emit(k, func(w io.Writer) {
				a.out.Successf("Imported DKIM key %s (selector %s, %d bits)", k.ID, sanitizeCell(k.Selector), k.Bits)
				printAccountDkimKey(w, a.out, k)
				a.out.Msgf("  sign a domain with it: openemail domains update <domain> --dkim key:%s", k.ID)
			})
			return nil
		},
	}
	cmd.Flags().StringVar(&keyFile, "private-key-file", "", "file holding the unencrypted PEM private key, or - to read a pipe (never a terminal)")
	accountFlag(cmd, &account)
	return cmd
}

// printAccountDkimKey shows a key and the record to publish. The TXT value is
// printed whole, on a line of its own, unquoted and unsplit: quotes inside
// the value break the key, and splitting is the DNS host's job.
func printAccountDkimKey(w io.Writer, p *Printer, k *coreapi.AccountDkimKey) {
	printTable(w, p, []string{"FIELD", "VALUE"}, [][]string{
		{"ID", k.ID},
		{"Selector", k.Selector},
		{"Bits", fmt.Sprint(k.Bits)},
		{"Created", fmtEpoch(k.CreatedAt)},
		{"Record", "TXT " + k.Selector + "._domainkey.<domain>"},
	})
	fmt.Fprintln(w)
	fmt.Fprintln(w, sanitizeCell(k.PublicTxt))
	fmt.Fprintln(w)
	fmt.Fprintln(w, "Publish the value above at "+sanitizeCell(k.Selector)+"._domainkey.<domain> for each domain that signs with this key.")
	fmt.Fprintln(w, "A value over 255 characters goes in as several strings of ONE TXT record (most DNS hosts split it for you).")
	fmt.Fprintln(w, "Never add quotes inside the value: they break the key.")
}

func newDkimKeyListCmd(a *app) *cobra.Command {
	var account string
	cmd := &cobra.Command{
		Use:     "list",
		Aliases: []string{"ls"},
		Short:   "List the account's DKIM keys, oldest first",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			client, err := a.authedClient()
			if err != nil {
				return err
			}
			acc, err := sendingAccount(cmd.Context(), a, client, account)
			if err != nil {
				return err
			}
			keys, err := client.ListAccountDkimKeys(cmd.Context(), acc)
			if err != nil {
				return err
			}
			if keys == nil {
				keys = []coreapi.AccountDkimKey{}
			}
			a.out.Emit(map[string]any{"dkimKeys": keys}, func(w io.Writer) {
				if len(keys) == 0 {
					a.out.Msgf("No DKIM keys (openemail accounts dkim-keys import <selector> --private-key-file <path>)")
					return
				}
				rows := make([][]string, 0, len(keys))
				for _, k := range keys {
					rows = append(rows, []string{k.ID, k.Selector, fmt.Sprint(k.Bits), fmtEpoch(k.CreatedAt)})
				}
				printTable(w, a.out, []string{"ID", "SELECTOR", "BITS", "CREATED"}, rows)
			})
			return nil
		},
	}
	accountFlag(cmd, &account)
	return cmd
}

func newDkimKeyGetCmd(a *app) *cobra.Command {
	var account string
	cmd := &cobra.Command{
		Use:     "get <dkimKeyId>",
		Aliases: []string{"show"},
		Short:   "Show a DKIM key and the TXT record its domains publish",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			client, err := a.authedClient()
			if err != nil {
				return err
			}
			acc, err := sendingAccount(cmd.Context(), a, client, account)
			if err != nil {
				return err
			}
			k, err := client.GetAccountDkimKey(cmd.Context(), acc, args[0])
			if err != nil {
				return err
			}
			a.out.Emit(k, func(w io.Writer) { printAccountDkimKey(w, a.out, k) })
			return nil
		},
	}
	accountFlag(cmd, &account)
	return cmd
}

func newDkimKeyDeleteCmd(a *app) *cobra.Command {
	var account string
	var yes bool
	cmd := &cobra.Command{
		Use:     "delete <dkimKeyId>",
		Aliases: []string{"rm"},
		Short:   "Delete a DKIM key no domain names",
		Long: "Delete one of the account's DKIM keys. Refused while any domain names it\n" +
			"(409 dkim_key_in_use). Wait ten minutes after moving the last domain off it:\n" +
			"until then relays may still sign with it, and without it that mail would\n" +
			"leave unsigned.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			id := args[0]
			if !yes && !confirm(fmt.Sprintf("Delete DKIM key %s?", id)) {
				return usageError(errors.New("aborted (pass --yes to skip confirmation)"))
			}
			client, err := a.authedClient()
			if err != nil {
				return err
			}
			acc, err := sendingAccount(cmd.Context(), a, client, account)
			if err != nil {
				return err
			}
			if err := client.DeleteAccountDkimKey(cmd.Context(), acc, id); err != nil {
				return err
			}
			a.out.Emit(map[string]any{"deleted": true, "id": id}, func(io.Writer) {
				a.out.Successf("Deleted DKIM key %s", sanitizeCell(id))
			})
			return nil
		},
	}
	cmd.Flags().BoolVarP(&yes, "yes", "y", false, "skip the confirmation prompt")
	accountFlag(cmd, &account)
	return cmd
}

// --- selector sets -----------------------------------------------------------

func newAccountSelectorSetsCmd(a *app) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "selector-sets",
		Short: "Make and manage the account's selector sets (a provider's own DKIM selector names)",
		Long: "A selector set pairs the platform's two rotating DKIM selectors, oe1 and oe2,\n" +
			"with a provider's own names under one of its domains (the target). A customer\n" +
			"domain naming the set (`domains update <domain> --dkim set:<id>`) keeps a CNAME\n" +
			"at each `<alias>._domainkey.<domain>` to `<alias>._domainkey.<target>`, and the\n" +
			"provider publishes once, at each name under the target, a CNAME to the paired\n" +
			"platform name. Mail is signed with the platform's key under the provider's\n" +
			"names. `accounts sending-health <accountId>` checks the provider's half.\n" +
			"Making one needs the account's sending modes open. Deleting needs no open\n" +
			"sending modes. Both need a key minted without rights. Sets are immutable: to\n" +
			"change one, make a new set, move the domains, delete the old.",
	}
	cmd.AddCommand(
		newSelectorSetCreateCmd(a),
		newSelectorSetListCmd(a),
		newSelectorSetGetCmd(a),
		newSelectorSetDeleteCmd(a),
	)
	return cmd
}

func newSelectorSetCreateCmd(a *app) *cobra.Command {
	var account, target, oe1, oe2 string
	cmd := &cobra.Command{
		Use:     "create",
		Short:   "Make a selector set pairing oe1 and oe2 with the provider's own names",
		Example: "  openemail accounts selector-sets create --target provider.example --oe1 gm0 --oe2 gm1",
		Long: "Make a selector set. --oe1 is the provider's name that leads to the platform's\n" +
			"oe1, --oe2 the one that leads to oe2; the two must differ, and neither may be\n" +
			"oe1 or oe2 itself. --target is the provider's domain the names live under.\n\n" +
			"Every run makes a NEW set, even with the same values, and a create is not\n" +
			"retried after a 503: list the sets before running it again.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			for _, f := range []struct{ name, val string }{{"target", target}, {"oe1", oe1}, {"oe2", oe2}} {
				if strings.TrimSpace(f.val) == "" {
					return usageError(fmt.Errorf("pass --%s (a selector set needs --target, --oe1 and --oe2)", f.name))
				}
			}
			client, err := a.authedClient()
			if err != nil {
				return err
			}
			acc, err := sendingAccount(cmd.Context(), a, client, account)
			if err != nil {
				return err
			}
			s, err := client.CreateAccountSelectorSet(cmd.Context(), acc, target, oe1, oe2)
			if err != nil {
				return err
			}
			a.out.Emit(s, func(w io.Writer) {
				a.out.Successf("Created selector set %s", s.ID)
				printSelectorSet(w, a.out, s)
				a.out.Msgf("  sign a domain under it: openemail domains update <domain> --dkim set:%s", s.ID)
			})
			return nil
		},
	}
	cmd.Flags().StringVar(&target, "target", "", "the provider's domain the selector names live under, like provider.example")
	cmd.Flags().StringVar(&oe1, "oe1", "", "the provider's selector name that leads to the platform's oe1")
	cmd.Flags().StringVar(&oe2, "oe2", "", "the provider's selector name that leads to the platform's oe2")
	accountFlag(cmd, &account)
	return cmd
}

// printSelectorSet shows a set and the provider's half of each chain: the
// name under the target that must lead to the paired platform selector. The
// platform's exact names depend on the deployment, so they come from
// sending-health rather than being guessed here.
func printSelectorSet(w io.Writer, p *Printer, s *coreapi.AccountSelectorSet) {
	printTable(w, p, []string{"FIELD", "VALUE"}, [][]string{
		{"ID", s.ID},
		{"Target", s.Target},
		{"oe1 alias", s.Aliases.OE1},
		{"oe2 alias", s.Aliases.OE2},
		{"Created", fmtEpoch(s.CreatedAt)},
	})
	fmt.Fprintln(w)
	printTable(w, p, []string{"PLATFORM", "PROVIDER NAME (publish once)"}, [][]string{
		{"oe1", s.Aliases.OE1 + "._domainkey." + s.Target},
		{"oe2", s.Aliases.OE2 + "._domainkey." + s.Target},
	})
	fmt.Fprintln(w)
	fmt.Fprintln(w, "Each name above needs a CNAME that leads to the paired platform name;")
	fmt.Fprintln(w, "`openemail accounts sending-health <accountId>` names it and checks the chain.")
}

func newSelectorSetListCmd(a *app) *cobra.Command {
	var account string
	cmd := &cobra.Command{
		Use:     "list",
		Aliases: []string{"ls"},
		Short:   "List the account's selector sets, oldest first",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			client, err := a.authedClient()
			if err != nil {
				return err
			}
			acc, err := sendingAccount(cmd.Context(), a, client, account)
			if err != nil {
				return err
			}
			sets, err := client.ListAccountSelectorSets(cmd.Context(), acc)
			if err != nil {
				return err
			}
			if sets == nil {
				sets = []coreapi.AccountSelectorSet{}
			}
			a.out.Emit(map[string]any{"selectorSets": sets}, func(w io.Writer) {
				if len(sets) == 0 {
					a.out.Msgf("No selector sets (openemail accounts selector-sets create --target <domain> --oe1 <name> --oe2 <name>)")
					return
				}
				rows := make([][]string, 0, len(sets))
				for _, s := range sets {
					rows = append(rows, []string{s.ID, s.Target, s.Aliases.OE1, s.Aliases.OE2, fmtEpoch(s.CreatedAt)})
				}
				printTable(w, a.out, []string{"ID", "TARGET", "OE1", "OE2", "CREATED"}, rows)
			})
			return nil
		},
	}
	accountFlag(cmd, &account)
	return cmd
}

func newSelectorSetGetCmd(a *app) *cobra.Command {
	var account string
	cmd := &cobra.Command{
		Use:     "get <selectorSetId>",
		Aliases: []string{"show"},
		Short:   "Show a selector set and the names its provider publishes",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			client, err := a.authedClient()
			if err != nil {
				return err
			}
			acc, err := sendingAccount(cmd.Context(), a, client, account)
			if err != nil {
				return err
			}
			s, err := client.GetAccountSelectorSet(cmd.Context(), acc, args[0])
			if err != nil {
				return err
			}
			a.out.Emit(s, func(w io.Writer) { printSelectorSet(w, a.out, s) })
			return nil
		},
	}
	accountFlag(cmd, &account)
	return cmd
}

func newSelectorSetDeleteCmd(a *app) *cobra.Command {
	var account string
	var yes bool
	cmd := &cobra.Command{
		Use:     "delete <selectorSetId>",
		Aliases: []string{"rm"},
		Short:   "Delete a selector set no domain names",
		Long: "Delete one of the account's selector sets. Refused while any domain names it\n" +
			"(409 selector_set_in_use). Wait ten minutes after moving the last domain off\n" +
			"it: until then relays may still sign under its names, and without it that\n" +
			"mail would leave unsigned.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			id := args[0]
			if !yes && !confirm(fmt.Sprintf("Delete selector set %s?", id)) {
				return usageError(errors.New("aborted (pass --yes to skip confirmation)"))
			}
			client, err := a.authedClient()
			if err != nil {
				return err
			}
			acc, err := sendingAccount(cmd.Context(), a, client, account)
			if err != nil {
				return err
			}
			if err := client.DeleteAccountSelectorSet(cmd.Context(), acc, id); err != nil {
				return err
			}
			a.out.Emit(map[string]any{"deleted": true, "id": id}, func(io.Writer) {
				a.out.Successf("Deleted selector set %s", sanitizeCell(id))
			})
			return nil
		},
	}
	cmd.Flags().BoolVarP(&yes, "yes", "y", false, "skip the confirmation prompt")
	accountFlag(cmd, &account)
	return cmd
}
