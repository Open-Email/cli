package coreapi

import (
	"encoding/json"
	"testing"
)

// The `dkim` union (core#1068): every arm decodes, prints back as core sent
// it, and reads as the --dkim flag's grammar. A shape this client does not
// know is kept, never refused: a later core's fourth arm must not fail the
// whole command.
func TestDomainDkimModeArms(t *testing.T) {
	cases := []struct {
		body, str string
		isDefault bool
	}{
		{`"default"`, "default", true},
		{`{"key":"01JKEY0000000000000000000A"}`, "key:01JKEY0000000000000000000A", false},
		{`{"selectorSet":"01JSET0000000000000000000A"}`, "set:01JSET0000000000000000000A", false},
		{`"provider"`, "unknown", false},
		{`{"group":"01JGRP0000000000000000000A"}`, "unknown", false},
		{`{"key":"01JKEY0000000000000000000A","selectorSet":"01JSET0000000000000000000A"}`, "unknown", false},
	}
	for _, tc := range cases {
		var m DomainDkimMode
		if err := json.Unmarshal([]byte(tc.body), &m); err != nil {
			t.Fatalf("%s: decode failed: %v", tc.body, err)
		}
		if m.String() != tc.str || m.IsDefault() != tc.isDefault {
			t.Errorf("%s: String %q IsDefault %v, want %q %v", tc.body, m.String(), m.IsDefault(), tc.str, tc.isDefault)
		}
		out, err := json.Marshal(m)
		if err != nil {
			t.Fatal(err)
		}
		if string(out) != tc.body {
			t.Errorf("%s: re-encoded as %s", tc.body, out)
		}
	}
	// The zero value is the platform arm, and a Domain without the field
	// prints no dkim at all rather than claiming "default".
	if b, _ := json.Marshal(DomainDkimMode{}); string(b) != `"default"` {
		t.Errorf("zero value encodes as %s", b)
	}
	b, _ := json.Marshal(Domain{Domain: "example.com"})
	var printed map[string]any
	_ = json.Unmarshal(b, &printed)
	if _, ok := printed["dkim"]; ok {
		t.Errorf("a Domain core sent no dkim for prints one: %s", b)
	}
	if _, ok := printed["bounce"]; ok {
		t.Errorf("a Domain core sent no bounce for prints one: %s", b)
	}
}
