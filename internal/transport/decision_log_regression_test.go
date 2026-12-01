package transport

import (
	"bytes"
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestDecisionLogUsesRouteNotResourcePath(t *testing.T) {
	var logs bytes.Buffer
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(`{}`)) }))
	defer server.Close()
	client := New(Config{Logger: slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})), DecisionRoutes: map[DecisionRouteID]DecisionRoute{"public.read": {Policy: PublicDecision, Match: func(DecisionTarget, *http.Request) bool { return true }}}})
	ctx, _ := WithCredentialScope(context.Background())
	url := server.URL + "/sensitive-resource"
	req := Request{URL: url, Operation: "Read", SkipAuth: true, Decision: &DecisionRequest{Route: "public.read", Method: http.MethodGet, URL: url}}
	if _, err := client.DoDecisionJSON(ctx, req, &struct{}{}); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(logs.String(), "sensitive-resource") || strings.Contains(logs.String(), "path=") || !strings.Contains(logs.String(), "method=GET") || !strings.Contains(logs.String(), "status=200") || !strings.Contains(logs.String(), "duration=") || !strings.Contains(logs.String(), "public.read") || !strings.Contains(logs.String(), "Read") {
		t.Fatalf("logs=%s", logs.String())
	}
	logs.Reset()
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	client.logRequest(ctx, req, httpReq, 0, false, 1, nil)
	if strings.Contains(logs.String(), "path=") || strings.Contains(logs.String(), "status=") || !strings.Contains(logs.String(), "method=GET") || !strings.Contains(logs.String(), "duration=") || !strings.Contains(logs.String(), "public.read") || !strings.Contains(logs.String(), "Read") {
		t.Fatalf("logs=%s", logs.String())
	}
}
