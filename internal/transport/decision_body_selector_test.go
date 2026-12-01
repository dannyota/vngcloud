package transport

import "testing"

func TestWholeBodyJSONSelectorRejectsExtraFields(t *testing.T) {
	selector := SlotValue{Slot: RequestSlot{Kind: JSONValue}, Value: `{"deleteAllVolume":true}`}
	for _, tc := range []struct {
		name, body string
		want       bool
	}{
		{"exact", `{"deleteAllVolume":true}`, true},
		{"extra", `{"deleteAllVolume":true,"other":true}`, false},
		{"duplicate", `{"deleteAllVolume":true,"deleteAllVolume":true}`, false},
		{"different value", `{"deleteAllVolume":false}`, false},
		{"case change", `{"DeleteAllVolume":true}`, false},
		{"array", `[{"deleteAllVolume":true}]`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := matchJSONSelector(selector, []byte(tc.body)); got != tc.want {
				t.Fatalf("got %t want %t", got, tc.want)
			}
		})
	}
}
