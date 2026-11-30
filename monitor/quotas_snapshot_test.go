package monitor

import (
	"context"
	"net/http"
	"testing"

	"danny.vn/vngcloud/internal/testutil"
)

func TestQuotaLifecycleReturnsIndependentLedgerResult(t *testing.T) {
	s := &lifecycleServer{kind: "sms", quota: func(int32) string { return lifecycleFixture(t, "sms", nil) }, send: func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusInternalServerError) }}
	c := New(testutil.NewRetryConfig(t, s.handler(t)))
	emailFakeClock(c)
	out, err := c.runQuotaLifecycle(context.Background(), quotaLifecycleInput{op: "monitor.test", kind: "sms", enabled: false})
	attempt := c.quotaAttempts["sms"]
	if err == nil || out == nil || attempt == nil || out.quota == nil || attempt.result.quota == nil {
		t.Fatalf("out=%+v err=%v attempt=%v", out, err, attempt != nil)
	}
	if out == &attempt.result || out.quota == attempt.result.quota {
		t.Fatal("returned result aliases retained ledger")
	}
	oldStage, oldID := out.stage, out.quota.ID
	attempt.result.stage = "changed"
	attempt.result.quota.ID = "changed"
	if out.stage != oldStage || out.quota.ID != oldID {
		t.Fatal("ledger mutation changed returned result")
	}
}
