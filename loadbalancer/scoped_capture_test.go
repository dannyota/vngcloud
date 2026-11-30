package loadbalancer

import (
	"context"
	"net/http"
	"testing"

	"danny.vn/vngcloud/internal/testutil"
	"danny.vn/vngcloud/internal/transport"
)

func TestWriteQuoteDoesNotCapture(t *testing.T) {
	for _, op := range []string{"create", "resize"} {
		t.Run(op, func(t *testing.T) {
			var captures []transport.Capture
			var quotes int
			c := New(testutil.NewConfigWithCapture(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/v1/price" {
					quotes++
					_, _ = w.Write([]byte(`{"optimumPrice":400000}`))
					return
				}
				_, _ = w.Write([]byte(`{"data":{"uuid":"lb-1","packageId":"pkg-1","progressStatus":"CREATED"}}`))
			}), func(c transport.Capture) { captures = append(captures, c) }))
			withInstantSleep(c)
			if _, err := c.GetLoadBalancer(context.Background(), &GetLoadBalancerInput{LoadBalancerID: "lb-1"}); err != nil || len(captures) != 1 {
				t.Fatalf("standalone captures=%d err=%v", len(captures), err)
			}
			captures = nil
			if op == "create" {
				in := validCreateLoadBalancerInput()
				in.MaxPrice = 1
				_, _ = c.CreateLoadBalancer(context.Background(), in)
			} else {
				in := validResizeLoadBalancerInput()
				in.MaxPrice = 1
				_, _ = c.ResizeLoadBalancer(context.Background(), in)
			}
			if quotes != 1 || len(captures) != 0 {
				t.Fatalf("quotes=%d captures=%v", quotes, captures)
			}
		})
	}
}
