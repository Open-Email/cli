package coreapi

import (
	"encoding/json"
	"reflect"
	"testing"
)

// The values core sends for the fields #82 named, decoded into the wire
// structs and encoded again the way `--json` prints them (Printer.Emit
// re-encodes the decoded struct). Two halves:
//
//   - The nullable enums (sendHold, receiveHold, deliveryState, webhookFormat,
//     whoami's scope) are a string or null on the wire, whatever the "object"
//     in their spec's null arm says (isNullSchema, contract_test.go). A *string
//     decodes both; a struct would refuse "paused" and fail the whole command.
//   - The fields core added (verifiedRecipientsOnly, the traffic byte split,
//     the address and domain create counters, allDay) come back out. A field
//     the struct lacks decodes past without an error, and is dropped from
//     --json, which is how the gap stayed quiet.
func TestCoreWireValuesRoundTrip(t *testing.T) {
	cases := []struct {
		name string
		into any
		body string
	}{
		{"Domain sendHold", &Domain{}, `{"sendHold":"paused"}`},
		{"Domain sendHold null", &Domain{}, `{"sendHold":null}`},
		{"Account sendHold", &Account{}, `{"sendHold":"disabled"}`},
		{"Account verifiedRecipientsOnly", &Account{}, `{"verifiedRecipientsOnly":true}`},
		{"Mailbox holds", &Mailbox{}, `{"sendHold":"paused","receiveHold":"disabled"}`},
		{"Mailbox holds null", &Mailbox{}, `{"sendHold":null,"receiveHold":null}`},
		{"Identity holds", &Identity{}, `{"sendHold":"disabled","receiveHold":"paused"}`},
		{"SendUsage sendHold", &SendUsage{}, `{"sendHold":"paused"}`},
		{"AccountSendUsage", &AccountSendUsage{}, `{"sendHold":"disabled",` +
			`"creates":{"mailboxes":1,"perDay":5,"addresses":3,"addressesPerDay":20,"domains":0,"domainsPerDay":null}}`},
		// A count core could not read this time is null, and stays null: 0
		// would claim nothing was created.
		{"AccountSendUsage unread counts", &AccountSendUsage{}, `{"sendHold":null,` +
			`"creates":{"mailboxes":0,"perDay":null,"addresses":null,"addressesPerDay":20,"domains":null,"domainsPerDay":2}}`},
		{"MessageMeta deliveryState", &MessageMeta{}, `{"deliveryState":"relayed"}`},
		{"MessageMeta deliveryState null", &MessageMeta{}, `{"deliveryState":null}`},
		{"ExpungedMessageMeta deliveryState", &ExpungedMessageMeta{}, `{"deliveryState":"failed"}`},
		{"PatchResult deliveryState", &PatchResult{}, `{"deliveryState":"queued"}`},
		{"Route webhookFormat", &Route{}, `{"webhookFormat":"reference"}`},
		{"Route webhookFormat null", &Route{}, `{"webhookFormat":null}`},
		{"WhoamiResult scope", &WhoamiResult{}, `{"scope":"read"}`},
		{"WhoamiResult scope null", &WhoamiResult{}, `{"scope":null}`},
		{"DomainTraffic bytes in and out", &DomainTraffic{}, `{` +
			`"totals":{"events":3,"bytes":300,"forwarded":1,"bytesIn":120,"bytesOut":90},` +
			`"series":[{"bucket":"2026-11-30T00:00:00Z","events":3,"bytes":300,"inbound":2,"outbound":1,"forwarded":1,"bytesIn":120,"bytesOut":90}]}`},
		{"AccountTraffic bytes in and out", &AccountTraffic{}, `{` +
			`"totals":{"events":5,"bytes":500,"forwarded":0,"bytesIn":400,"bytesOut":64},` +
			`"series":[{"bucket":"2026-11-30T00:00:00Z","events":5,"bytes":500,"inbound":4,"outbound":1,"forwarded":0,"bytesIn":400,"bytesOut":64}]}`},
		{"MessageInvitation allDay", &MessageInvitation{}, `{"allDay":true}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if err := json.Unmarshal([]byte(tc.body), tc.into); err != nil {
				t.Fatalf("decoding core's body failed: %v", err)
			}
			encoded, err := json.Marshal(tc.into)
			if err != nil {
				t.Fatal(err)
			}
			var sent, printed map[string]any
			if err := json.Unmarshal([]byte(tc.body), &sent); err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal(encoded, &printed); err != nil {
				t.Fatal(err)
			}
			for name, want := range sent {
				got, present := printed[name]
				if !present || !reflect.DeepEqual(got, want) {
					t.Errorf("%s: --json prints %v (present %v), core sent %v", name, got, present, want)
				}
			}
		})
	}
}
