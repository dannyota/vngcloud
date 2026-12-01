package volume

import (
	"context"
	"net/http"
	"testing"
)

func TestDeleteVolumeAcceptsScreened202Bodies(t *testing.T) {
	for _, body := range []string{"", "accepted", `"accepted"`, `[]`, `{"data":{}}`} {
		t.Run(body, func(t *testing.T) {
			c := newDecisionVolumeTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodDelete {
					w.WriteHeader(http.StatusAccepted)
					_, _ = w.Write([]byte(body))
					return
				}
				_, _ = w.Write([]byte(`{"data":{"uuid":"volume-1","status":"AVAILABLE","serverId":"","serverIdList":[]}}`))
			}))
			if _, err := c.DeleteVolume(context.Background(), &DeleteVolumeInput{VolumeID: "volume-1", NoWait: true}); err != nil {
				t.Fatalf("delete: %v", err)
			}
		})
	}
}
