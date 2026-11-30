package cli

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"danny.vn/vngcloud/internal/core"
	"danny.vn/vngcloud/internal/endpoints"
	"danny.vn/vngcloud/internal/transport"
	"danny.vn/vngcloud/volume"
)

type resizeLimitTokens struct{ calls int }

func (s *resizeLimitTokens) Token(context.Context) (transport.Token, error) {
	s.calls++
	if s.calls >= 3 {
		return transport.Token{AccessToken: strings.Repeat("x", (1<<20)+1)}, nil
	}
	return transport.Token{AccessToken: "safe-token"}, nil
}
func (*resizeLimitTokens) Invalidate(string) {}

func TestResizeVolumeCredentialLimitBeforePutCLIClassification(t *testing.T) {
	var writes atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v2/project-1/volumes/volume-1":
			_, _ = w.Write([]byte(`{"data":{"uuid":"volume-1","status":"AVAILABLE","size":10,"volumeTypeId":"type-1"}}`))
		case "/v1/price":
			_, _ = w.Write([]byte(resizeQuoteJSON(100)))
		default:
			writes.Add(1)
			w.WriteHeader(http.StatusAccepted)
		}
	}))
	defer server.Close()
	cfg := core.NewTestConfig("hcm-3", "project-1", endpoints.Set{VServer: server.URL + "/", Portal: server.URL + "/", Billing: server.URL + "/"}, transport.New(transport.Config{HTTPClient: server.Client(), TokenSource: &resizeLimitTokens{}}))
	_, err := volume.New(cfg).ResizeVolume(context.Background(), &volume.ResizeVolumeInput{VolumeID: "volume-1", Size: 20, MaxPrice: 1000, NoWait: true})
	if writes.Load() != 0 || !errors.Is(err, transport.ErrCredentialLimit) || errors.Is(err, core.ErrNotSettled) || classify(err).Code != "InvalidResponse" || exitCode(err) != 1 {
		t.Fatalf("err=%v code=%s writes=%d", err, classify(err).Code, writes.Load())
	}
}
