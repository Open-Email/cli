package coreapi

import (
	"bytes"
	"encoding/json"
)

// DomainDkimMode is a domain's `dkim` field (core#1068): which key signs its
// outbound mail. On the wire it is a union, the string "default" or an
// object naming one id:
//
//	"default"                  the platform's key under oe1/oe2
//	{"key": "<dkimKeyId>"}     one of the account's own DKIM keys
//	{"selectorSet": "<id>"}    the platform's key under a selector set's aliases
//
// The zero value is "default". A shape this client does not know (a later
// core's fourth arm) is kept byte for byte so --json still prints what core
// sent, and String reports it as "unknown".
type DomainDkimMode struct {
	Key         string `json:"key,omitempty"`
	SelectorSet string `json:"selectorSet,omitempty"`
	// unknown holds core's bytes for a shape none of the three arms match.
	unknown json.RawMessage
}

// IsDefault reports the platform-key arm.
func (m DomainDkimMode) IsDefault() bool {
	return m.Key == "" && m.SelectorSet == "" && m.unknown == nil
}

// String is the CLI's one-word spelling of the mode, the same grammar the
// --dkim flag takes: "default", "key:<id>" or "set:<id>".
func (m DomainDkimMode) String() string {
	switch {
	case m.unknown != nil:
		return "unknown"
	case m.Key != "":
		return "key:" + m.Key
	case m.SelectorSet != "":
		return "set:" + m.SelectorSet
	default:
		return "default"
	}
}

// MarshalJSON writes the arm core reads: "default", {"key":..} or
// {"selectorSet":..}, or the bytes core sent for an unknown shape.
func (m DomainDkimMode) MarshalJSON() ([]byte, error) {
	switch {
	case m.unknown != nil:
		return m.unknown, nil
	case m.Key != "":
		return json.Marshal(map[string]string{"key": m.Key})
	case m.SelectorSet != "":
		return json.Marshal(map[string]string{"selectorSet": m.SelectorSet})
	default:
		return []byte(`"default"`), nil
	}
}

// UnmarshalJSON accepts every arm and never fails on a shape it does not
// know: refusing it would fail the whole command over one field.
func (m *DomainDkimMode) UnmarshalJSON(b []byte) error {
	*m = DomainDkimMode{}
	trimmed := bytes.TrimSpace(b)
	var s string
	if json.Unmarshal(trimmed, &s) == nil {
		if s != "default" {
			m.unknown = append(json.RawMessage(nil), trimmed...)
		}
		return nil
	}
	var obj map[string]json.RawMessage
	if json.Unmarshal(trimmed, &obj) == nil && len(obj) == 1 {
		var id string
		if raw, ok := obj["key"]; ok && json.Unmarshal(raw, &id) == nil && id != "" {
			m.Key = id
			return nil
		}
		if raw, ok := obj["selectorSet"]; ok && json.Unmarshal(raw, &id) == nil && id != "" {
			m.SelectorSet = id
			return nil
		}
	}
	m.unknown = append(json.RawMessage(nil), trimmed...)
	return nil
}
