package compute

import (
	"encoding/json"
	"testing"

	"danny.vn/vngcloud/internal/transport"
)

func TestDeleteServerSelectorPinsEntireBody(t *testing.T) {
	for _, deleteVolumes := range []bool{false, true} {
		selector := deleteServerBodySelector(deleteVolumes)
		body, err := json.Marshal(deleteServerBody{DeleteAllVolume: deleteVolumes})
		if err != nil || selector.Slot.Kind != transport.JSONValue || selector.Slot.Name != "" || selector.Value != string(body) {
			t.Fatalf("selector=%+v body=%s err=%v", selector, body, err)
		}
	}
}
