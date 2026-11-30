package tagging

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
)

func TestSystemTagErrorsDoNotEchoInput(t *testing.T) {
	const canary = "canary98765"
	for _, tc := range []struct {
		name           string
		prefix, remove bool
	}{
		{"tag-prefix", true, false}, {"untag-prefix", true, true},
		{"tag-existing", false, false}, {"untag-existing", false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			key := canary
			if tc.prefix {
				key = "vng." + canary
			}
			c := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				writeJSON(t, w, tagsJSON(t, []Tag{{Key: key, Value: "true", SystemTag: true}}))
			}))
			var err error
			if tc.remove {
				_, err = c.UntagResource(context.Background(), &UntagResourceInput{ResourceID: canary, ResourceType: "SERVER", Key: key})
			} else {
				_, err = c.TagResource(context.Background(), &TagResourceInput{ResourceID: canary, ResourceType: "SERVER", Key: key, Value: "value"})
			}
			if !errors.Is(err, ErrSystemTag) {
				t.Fatalf("expected ErrSystemTag: %v", err)
			}
			for e := err; e != nil; e = errors.Unwrap(e) {
				if strings.Contains(e.Error(), canary) {
					t.Fatalf("error contains input: %v", e)
				}
			}
		})
	}
}
