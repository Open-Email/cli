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
//     the address and domain create counters, allDay, and since the sync to
//     core 0094bc19 billingHold and the rest below) come back out. A field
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
		// Core 0094bc19: the billing tool's hold, which every account without
		// one carries as null, and the account limits added since b672cbde.
		{"Account billingHold", &Account{}, `{"billingHold":"card_required"}`},
		{"Account billingHold null", &Account{}, `{"billingHold":null,"sendHold":null}`},
		{"Account limits", &Account{}, `{"maxDomains":3,"sendRcptsPerMessage":20,` +
			`"recvMsgsPerHour":null,"forwardMsgsPerHour":0,` +
			`"mailboxForwardMsgsPerDay":50,"mailboxForwardMsgsPerHour":null,"webmailBranding":true}`},
		{"DomainTraffic window", &DomainTraffic{}, `{"range":"24h","bucketSeconds":60,` +
			`"from":"2026-12-06T08:00:00Z","to":"2026-12-06T09:00:00Z"}`},
		{"AccountTraffic bucketSeconds", &AccountTraffic{}, `{"range":"7d","bucketSeconds":86400}`},
		{"DomainEvents window", &DomainEvents{}, `{"from":"2026-12-06T08:00:00Z","to":"2026-12-06T09:00:00Z"}`},
		{"DNSRecordCheck inherited DMARC", &DNSRecordCheck{}, `{"ok":true,"found":[],"policy":"reject",` +
			`"inheritedFrom":"example.com","inheritedFound":["v=DMARC1; p=reject; sp=reject"]}`},
		{"PimCollection calendar properties", &PimCollection{}, `{"calendarOrder":"3",` +
			`"calendarTimezone":null,"defaultAlarmVeventDate":"","defaultAlarmVeventDatetime":"BEGIN:VALARM",` +
			`"defaultAlarmVtodoDate":null,"defaultAlarmVtodoDatetime":null}`},
		{"PimSharedWithMe calendar properties", &PimSharedWithMe{}, `{"calendarOrder":null,` +
			`"calendarTimezone":"BEGIN:VCALENDAR","defaultAlarmVeventDate":null}`},
		{"PimInstance allDay and details", &PimInstance{}, `{"allDay":true,` +
			`"details":{"summary":"Moved","description":null,"location":"Room 2",` +
			`"metadata":{"classification":"PRIVATE","links":["https://example.com/a"],` +
			`"conferences":[{"href":"https://meet.example.com/x","features":["VIDEO"]}]}}}`},
		{"ScheduledLegResult policy", &ScheduledLegResult{}, `{"status":"recipient_not_permitted",` +
			`"source":"address_list","list":"block","pattern":"*@*"}`},
		{"Suppression accountId", &Suppression{}, `{"reason":"complaint","accountId":"01JACCOUNT"}`},
		// Core 6efffe1a2 (core#1068 sending modes): the domain's two modes, the
		// account's gate and include, the selector-set alias's platform name,
		// and the password's stored hash format. dkim is a union of a string
		// and two objects, and all three arms come back out as core sent them.
		{"Domain modes default", &Domain{}, `{"bounce":"default","dkim":"default"}`},
		{"Domain dkim key", &Domain{}, `{"bounce":"sender","dkim":{"key":"01JKEY0000000000000000000A"}}`},
		{"Domain dkim selectorSet", &Domain{}, `{"dkim":{"selectorSet":"01JSET0000000000000000000A"}}`},
		{"Account sending modes", &Account{}, `{"sendingModes":true,"spfInclude":"spf.example.net"}`},
		{"Account spfInclude null", &Account{}, `{"sendingModes":false,"spfInclude":null}`},
		{"DNSRecordCheck reaches", &DNSRecordCheck{}, `{"kind":"dkim","type":"CNAME",` +
			`"name":"gm1._domainkey.example.com","value":"gm1._domainkey.example.net",` +
			`"reaches":"oe1.dkim.example.org","found":["gm1._domainkey.example.net"],"ok":false}`},
		{"Credential hashScheme", &Credential{}, `{"hashScheme":"imported:bcrypt"}`},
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
