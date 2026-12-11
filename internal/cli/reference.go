package cli

import (
	"sort"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

// The command reference: the CLI's command tree as data, written to
// docs/reference.json by `make reference` (reference_test.go), so the website
// writes a page per command from what the binary actually takes instead of a
// hand-kept list that falls behind it. Every command a person can run is in
// it; hidden ones and the operator-only `admin` are not, since the docs are
// public. Nothing here depends on the machine it runs on: no profile, no
// environment, no clock.

// reference is the whole tree: the root's words, its global flags, the groups
// its help lists commands under, and every command.
type reference struct {
	Name        string             `json:"name"`
	Short       string             `json:"short"`
	Long        string             `json:"long,omitempty"`
	GlobalFlags []referenceFlag    `json:"globalFlags"`
	Groups      []referenceGroup   `json:"groups"`
	Commands    []referenceCommand `json:"commands"`
}

// referenceGroup is one heading of the root's help ("Directory & Tenant
// Management"), the order the CLI lists its commands in.
type referenceGroup struct {
	ID    string `json:"id"`
	Title string `json:"title"`
}

// referenceCommand is one command: what it is called and how it is typed,
// its words, its flags (its own, and those a group above it hands down), and
// the commands under it. Group names the root's group it is listed under, set
// on top-level commands only.
type referenceCommand struct {
	Name           string             `json:"name"`
	Path           string             `json:"path"`
	Usage          string             `json:"usage"`
	Aliases        []string           `json:"aliases,omitempty"`
	Group          string             `json:"group,omitempty"`
	Short          string             `json:"short"`
	Long           string             `json:"long,omitempty"`
	Example        string             `json:"example,omitempty"`
	Flags          []referenceFlag    `json:"flags,omitempty"`
	InheritedFlags []referenceFlag    `json:"inheritedFlags,omitempty"`
	Commands       []referenceCommand `json:"commands,omitempty"`
}

// referenceFlag is one flag as `--help` shows it: its name and letter, the
// kind of value it takes, its default, its words, and whether the command
// refuses to run without it.
type referenceFlag struct {
	Name      string `json:"name"`
	Shorthand string `json:"shorthand,omitempty"`
	Type      string `json:"type"`
	Default   string `json:"default,omitempty"`
	Usage     string `json:"usage"`
	Required  bool   `json:"required,omitempty"`
}

// buildReference walks the tree from root. The caller hides what the public
// docs must not show (the `admin` group) before it is called.
func buildReference(root *cobra.Command) reference {
	global := root.PersistentFlags()
	ref := reference{
		Name:        root.Name(),
		Short:       root.Short,
		Long:        root.Long,
		GlobalFlags: referenceFlagsOf(global, nil),
		Groups:      []referenceGroup{},
		Commands:    referenceCommandsOf(root, global),
	}
	for _, g := range root.Groups() {
		// The help's headings end in a colon ("Directory & Tenant Management:");
		// a page's heading does not.
		ref.Groups = append(ref.Groups, referenceGroup{ID: g.ID, Title: strings.TrimSuffix(strings.TrimSpace(g.Title), ":")})
	}
	return ref
}

// referenceCommandsOf lists the commands under parent a person can run, in
// cobra's order (by name). Cobra's own `help` and `completion` are added only
// when the CLI runs, so they are never in the tree this walks.
func referenceCommandsOf(parent *cobra.Command, global *pflag.FlagSet) []referenceCommand {
	var out []referenceCommand
	for _, c := range parent.Commands() {
		if c.Hidden || c.Deprecated != "" {
			continue
		}
		cmd := referenceCommand{
			Name:     c.Name(),
			Path:     c.CommandPath(),
			Usage:    c.UseLine(),
			Aliases:  c.Aliases,
			Short:    c.Short,
			Long:     c.Long,
			Example:  c.Example,
			Flags:    referenceFlagsOf(c.LocalNonPersistentFlags(), nil),
			Commands: referenceCommandsOf(c, global),
		}
		if parent.Parent() == nil {
			cmd.Group = c.GroupID
		}
		// A persistent flag a command declares for itself and its children is
		// its own too; the ones a group above it hands down are told apart, and
		// the root's are the global flags, documented once.
		cmd.Flags = append(cmd.Flags, referenceFlagsOf(c.PersistentFlags(), global)...)
		sort.Slice(cmd.Flags, func(i, j int) bool { return cmd.Flags[i].Name < cmd.Flags[j].Name })
		cmd.InheritedFlags = referenceFlagsOf(c.InheritedFlags(), global)
		out = append(out, cmd)
	}
	return out
}

// referenceFlagsOf lists set's visible flags in name order, leaving out any
// that skip names (the global flags, documented once on the root).
func referenceFlagsOf(set *pflag.FlagSet, skip *pflag.FlagSet) []referenceFlag {
	out := []referenceFlag{}
	set.VisitAll(func(f *pflag.Flag) {
		if f.Hidden || f.Deprecated != "" || f.Name == "help" {
			return
		}
		if skip != nil && skip.Lookup(f.Name) != nil {
			return
		}
		flag := referenceFlag{
			Name:      f.Name,
			Shorthand: f.Shorthand,
			Type:      f.Value.Type(),
			Usage:     f.Usage,
			Required:  isRequiredFlag(f),
		}
		// A default worth saying: an empty string, a false switch, a zero and
		// an empty list are the flag's absence.
		switch f.DefValue {
		case "", "false", "0", "[]":
		default:
			flag.Default = f.DefValue
		}
		out = append(out, flag)
	})
	return out
}

// isRequiredFlag reads cobra's MarkFlagRequired, which it keeps as an
// annotation on the flag.
func isRequiredFlag(f *pflag.Flag) bool {
	values, ok := f.Annotations[cobra.BashCompOneRequiredFlag]
	return ok && len(values) > 0 && values[0] == "true"
}
