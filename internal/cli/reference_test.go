package cli

import (
	"bytes"
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"testing"
)

// updateReference writes docs/reference.json instead of checking it: what
// `make reference` runs after a command, a flag or its words change.
var updateReference = flag.Bool("update-reference", false, "write docs/reference.json from the command tree")

// referenceFile is the reference's place, from this package's folder.
var referenceFile = filepath.Join("..", "..", "docs", "reference.json")

// publicTree is the tree the docs show: the CLI's own, with the operator-only
// `admin` group hidden whatever profile this machine has (newRootCmd shows it
// to a system key, so a run on an operator's laptop would publish it).
func publicTree() reference {
	a := &app{}
	root := newRootCmd(a)
	if a.adminCmd != nil {
		a.adminCmd.Hidden = true
	}
	return buildReference(root)
}

// referenceJSON is the file's bytes: indented, nothing escaped that JSON
// does not need escaped, a newline at its end.
func referenceJSON(t *testing.T) []byte {
	t.Helper()
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(publicTree()); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// The file is the tree: a command, a flag or its words changed without
// `make reference` fails here, so the website's pages never say what the
// binary does not take.
func TestReferenceIsCurrent(t *testing.T) {
	want := referenceJSON(t)
	if *updateReference {
		if err := os.WriteFile(referenceFile, want, 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	got, err := os.ReadFile(referenceFile)
	if err != nil {
		t.Fatalf("read %s: %v (run `make reference`)", referenceFile, err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("%s is not the command tree: run `make reference` and commit it", referenceFile)
	}
}

// commandPaths lists every command's path in the reference.
func commandPaths(cmds []referenceCommand, into map[string]referenceCommand) {
	for _, c := range cmds {
		into[c.Path] = c
		commandPaths(c.Commands, into)
	}
}

// What the public docs must not show stays out, and what a person runs
// first is in.
func TestReferenceIsThePublicTree(t *testing.T) {
	paths := map[string]referenceCommand{}
	commandPaths(publicTree().Commands, paths)
	if _, ok := paths["openemail admin"]; ok {
		t.Fatal("the operator-only admin group is in the public reference")
	}
	for _, want := range []string{"openemail login", "openemail domains", "openemail messages", "openemail send"} {
		if _, ok := paths[want]; !ok {
			t.Errorf("%s is missing from the reference", want)
		}
	}
}

// The global flags are said once, on the root, never again on each command.
func TestReferenceSaysTheGlobalFlagsOnce(t *testing.T) {
	ref := publicTree()
	global := map[string]bool{}
	for _, f := range ref.GlobalFlags {
		global[f.Name] = true
	}
	if !global["json"] || !global["profile"] {
		t.Fatalf("global flags %v lack --json or --profile", ref.GlobalFlags)
	}
	paths := map[string]referenceCommand{}
	commandPaths(ref.Commands, paths)
	for path, c := range paths {
		for _, f := range append(append([]referenceFlag{}, c.Flags...), c.InheritedFlags...) {
			if global[f.Name] {
				t.Errorf("%s repeats the global flag --%s", path, f.Name)
			}
		}
	}
}
